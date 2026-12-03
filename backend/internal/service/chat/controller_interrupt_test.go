package chat_test

import (
	"context"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
	chatsvc "tallpine.eu/tallpine/backend/internal/service/chat"
	"tallpine.eu/tallpine/backend/internal/storage/sqlite/store"
)

// Stop is a brake. Releasing the queue when the user presses it would be the
// opposite of what the button says, so anything waiting is cancelled with the turn.
func TestInterruptCancelsWhatIsQueuedBehindTheTurn(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	ctx := context.Background()

	if _, err := h.svc.Send(ctx, testSession, ports.ChatUserMessage{
		Text: "running", ClientMessageID: "c1",
	}); err != nil {
		t.Fatalf("Send: %v", err)
	}
	h.conv.emit(ports.ChatEvent{Kind: ports.ChatEventTurnStarted, ProviderTurnID: "provider-turn-1"})
	h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool {
		return len(s.Turns) == 1 && s.Turns[0].State == domain.TurnStateRunning
	})
	if _, err := h.svc.Send(ctx, testSession, ports.ChatUserMessage{
		Text: "queued", ClientMessageID: "c2",
	}); err != nil {
		t.Fatalf("mid-turn Send: %v", err)
	}

	if err := h.svc.Interrupt(ctx, testSession); err != nil {
		t.Fatalf("Interrupt: %v", err)
	}
	h.conv.emit(ports.ChatEvent{
		Kind: ports.ChatEventTurnCompleted, ProviderTurnID: "provider-turn-1",
		TurnState: domain.TurnStateInterrupted,
	})

	snapshot := h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool {
		states := turnStateByText(t, s)
		return states["queued"].Terminal() && states["running"].Terminal()
	})
	states := turnStateByText(t, snapshot)
	if states["queued"] != domain.TurnStateInterrupted {
		t.Errorf("queued turn = %q; a message never dispatched did not fail, it was cancelled",
			states["queued"])
	}
	if got := h.conv.sentTexts(); len(got) != 1 {
		t.Fatalf("provider received %v; stop must not release the queue", got)
	}
}

// Stop appears the moment a message is sent, so a user can press it before the
// provider has acknowledged the turn — and a provider refuses to cancel a turn it
// does not yet consider active. Interrupt waits out that gap rather than handing
// back a failure in the exact moment someone realizes they sent the wrong thing.
func TestInterruptWaitsForTheProviderToAcknowledgeTheTurn(t *testing.T) {
	t.Parallel()

	conv := newInterruptRecorder()
	h := newHarnessWithConversation(t, conv)
	ctx := context.Background()

	if _, err := h.svc.Send(ctx, testSession, ports.ChatUserMessage{Text: "go", ClientMessageID: "c1"}); err != nil {
		t.Fatalf("Send: %v", err)
	}

	// The acknowledgement lands while Interrupt is already waiting.
	go func() {
		time.Sleep(150 * time.Millisecond)
		conv.markActive("provider-turn-1")
		conv.emit(ports.ChatEvent{Kind: ports.ChatEventTurnStarted, ProviderTurnID: "provider-turn-1"})
	}()

	if err := h.svc.Interrupt(ctx, testSession); err != nil {
		t.Fatalf("Interrupt raced the provider's acknowledgement: %v", err)
	}
	if got := conv.attemptCount(); got != 1 {
		t.Errorf("interrupt attempts = %d, want 1", got)
	}
}

// Interrupt can begin while Send still owns the dispatch lock. Once dispatch
// finishes, Stop must still wait for turn-started rather than treating the
// provider's early refusal as proof that the new turn is stale.
func TestInterruptWaitsForAcknowledgementAfterRacingDispatch(t *testing.T) {
	t.Parallel()

	conv := newBlockingDispatchConversation()
	h := newHarnessWithConversation(t, conv)
	ctx := context.Background()

	sendDone := make(chan error, 1)
	go func() {
		_, err := h.svc.Send(ctx, testSession, ports.ChatUserMessage{
			Text: "go", ClientMessageID: "dispatch-race",
		})
		sendDone <- err
	}()
	select {
	case <-conv.sendStarted:
	case <-time.After(4 * time.Second):
		t.Fatal("Send did not enter provider dispatch")
	}

	interruptDone := make(chan error, 1)
	go func() { interruptDone <- h.svc.Interrupt(ctx, testSession) }()
	close(conv.releaseSend)
	if err := <-sendDone; err != nil {
		t.Fatalf("Send: %v", err)
	}

	select {
	case <-conv.attempted:
		t.Fatal("Interrupt reached the provider before turn-started acknowledgement")
	case <-time.After(100 * time.Millisecond):
	}
	conv.markActive("provider-turn-1")
	conv.emit(ports.ChatEvent{Kind: ports.ChatEventTurnStarted, ProviderTurnID: "provider-turn-1"})
	if err := <-interruptDone; err != nil {
		t.Fatalf("Interrupt after acknowledgement: %v", err)
	}
}

// A provider that refuses because the turn is genuinely gone must not strand the
// user: the durable row still says running — that is what the UI renders — so
// Interrupt reconciles it as interrupted instead of answering "nothing to stop"
// while the Working bar stays up.
func TestProviderRefusalReconcilesTheDurableTurnAsInterrupted(t *testing.T) {
	t.Parallel()

	conv := newInterruptRecorder() // never marks anything active
	h := newHarnessWithConversation(t, conv)
	ctx := context.Background()

	if _, err := h.svc.Send(ctx, testSession, ports.ChatUserMessage{Text: "go", ClientMessageID: "c1"}); err != nil {
		t.Fatalf("Send: %v", err)
	}
	h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool {
		return len(s.Turns) == 1 && s.Turns[0].State == domain.TurnStateRunning
	})

	if err := h.svc.Interrupt(ctx, testSession); err != nil {
		t.Fatalf("Interrupt: %v", err)
	}

	snapshot := h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool {
		return len(s.Turns) == 1 && s.Turns[0].State == domain.TurnStateInterrupted
	})
	if got := snapshot.Turns[0].ErrorMessage; got != "" {
		t.Errorf("interrupted turn error message = %q, want empty", got)
	}
	if !hasActivitySignal(h.activity.snapshot(), domain.ActivityIdle, "chat.interrupt.reconciled") {
		t.Errorf("no idle signal after reconciliation; signals = %v", h.activity.snapshot())
	}
}

// The recovery path must keep the same cutoff as the Stop request. The composer
// remains available while provider cancellation is pending, and a later prompt
// is new user intent rather than part of the queue that Stop was asked to clear.
func TestProviderRefusalPreservesMessageQueuedAfterStop(t *testing.T) {
	t.Parallel()

	conv := newBlockingInterruptRefusalConversation()
	t.Cleanup(conv.unblock)
	h := newHarnessWithConversation(t, conv)
	ctx := context.Background()

	if _, err := h.svc.Send(ctx, testSession, ports.ChatUserMessage{
		Text: "running", ClientMessageID: "c1",
	}); err != nil {
		t.Fatalf("Send running: %v", err)
	}
	conv.emit(ports.ChatEvent{Kind: ports.ChatEventTurnStarted, ProviderTurnID: "provider-turn-1"})
	h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool {
		return len(s.Turns) == 1 && s.Turns[0].State == domain.TurnStateRunning
	})
	if _, err := h.svc.Send(ctx, testSession, ports.ChatUserMessage{
		Text: "before stop", ClientMessageID: "c2",
	}); err != nil {
		t.Fatalf("Send before stop: %v", err)
	}

	interruptDone := make(chan error, 1)
	go func() { interruptDone <- h.svc.Interrupt(ctx, testSession) }()
	select {
	case <-conv.started:
	case <-time.After(4 * time.Second):
		t.Fatal("provider interrupt did not start")
	}

	h.advance(time.Second)
	if _, err := h.svc.Send(ctx, testSession, ports.ChatUserMessage{
		Text: "after stop", ClientMessageID: "c3",
	}); err != nil {
		t.Fatalf("Send after stop: %v", err)
	}
	conv.unblock()
	if err := <-interruptDone; err != nil {
		t.Fatalf("Interrupt: %v", err)
	}

	snapshot := h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool {
		states := turnStateByText(t, s)
		return states["before stop"] == domain.TurnStateInterrupted &&
			states["after stop"] != domain.TurnStateQueued
	})
	states := turnStateByText(t, snapshot)
	if got := states["after stop"]; got != domain.TurnStateRunning {
		t.Fatalf("post-stop message = %q, want running", got)
	}
	if got := conv.sentTexts(); len(got) != 2 || got[1] != "after stop" {
		t.Fatalf("provider received %v, want the post-stop message delivered", got)
	}
}

// A provider can publish completion just before its interrupt call reports that
// no active turn remains. If that completion commits first, reconciliation must
// not overwrite it or the queue transition it already performed.
func TestProviderRefusalDoesNotOverwriteCommittedCompletion(t *testing.T) {
	t.Parallel()

	conv := newCompletionBeforeRefusalConversation()
	t.Cleanup(conv.unblock)
	h := newHarnessWithConversation(t, conv)
	ctx := context.Background()

	if _, err := h.svc.Send(ctx, testSession, ports.ChatUserMessage{
		Text: "running", ClientMessageID: "c1",
	}); err != nil {
		t.Fatalf("Send running: %v", err)
	}
	conv.emit(ports.ChatEvent{Kind: ports.ChatEventTurnStarted, ProviderTurnID: "provider-turn-1"})
	h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool {
		return len(s.Turns) == 1 && s.Turns[0].State == domain.TurnStateRunning
	})
	if _, err := h.svc.Send(ctx, testSession, ports.ChatUserMessage{
		Text: "before stop", ClientMessageID: "c2",
	}); err != nil {
		t.Fatalf("Send before stop: %v", err)
	}

	interruptDone := make(chan error, 1)
	go func() { interruptDone <- h.svc.Interrupt(ctx, testSession) }()
	select {
	case <-conv.emitted:
	case <-time.After(4 * time.Second):
		t.Fatal("provider completion was not emitted")
	}
	h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool {
		states := turnStateByText(t, s)
		return states["running"] == domain.TurnStateCompleted &&
			states["before stop"] == domain.TurnStateInterrupted
	})

	conv.unblock()
	if err := <-interruptDone; err != nil {
		t.Fatalf("Interrupt: %v", err)
	}
	snapshot := h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool {
		return turnStateByText(t, s)["running"].Terminal()
	})
	if got := turnStateByText(t, snapshot)["running"]; got != domain.TurnStateCompleted {
		t.Fatalf("turn after committed completion = %q, want completed", got)
	}
}

// The #3749 desync: a turn is 'running' on disk while the in-memory controller
// has no pendingTurnID (a completed projection failed, or the daemon restarted
// mid-turn). The UI reads disk and shows "Working"; Stop must act on what the
// user sees rather than refuse with CHAT_NO_ACTIVE_TURN.
func TestInterruptReconcilesStaleRunningTurnOnDisk(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	ctx := context.Background()

	// Create the running turn directly in the store, bypassing the controller so
	// its pendingTurnID stays empty — the desynced state.
	const providerTurnID = "stale-running-turn"
	if err := h.st.AdoptProviderTurn(ctx, h.ctrl.ConversationID(), testSession,
		h.ctrl.Generation(), "stale-turn-id", providerTurnID, h.now()); err != nil {
		t.Fatalf("AdoptProviderTurn: %v", err)
	}
	h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool {
		return len(s.Turns) == 1 && s.Turns[0].State == domain.TurnStateRunning
	})

	if err := h.svc.Interrupt(ctx, testSession); err != nil {
		t.Fatalf("Interrupt: %v", err)
	}

	h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool {
		return len(s.Turns) == 1 && s.Turns[0].State == domain.TurnStateInterrupted
	})
	if !hasActivitySignal(h.activity.snapshot(), domain.ActivityIdle, "chat.interrupt.reconciled") {
		t.Errorf("no idle signal after reconciliation; signals = %v", h.activity.snapshot())
	}
}

// A root and a nested provider turn can both be durably running. The UI renders
// the oldest visible row first, but clearing only that row would merely reveal a
// second Working bar. Recovery cancels the visible root and settles the full
// visible running set.
func TestInterruptReconcilesAllVisibleRunningTurns(t *testing.T) {
	t.Parallel()

	conv := newInterruptRecorder()
	h := newHarnessWithConversation(t, conv)
	ctx := context.Background()

	if err := h.st.AdoptProviderTurn(ctx, h.ctrl.ConversationID(), testSession,
		h.ctrl.Generation(), "root-turn", "provider-root", h.now()); err != nil {
		t.Fatalf("AdoptProviderTurn root: %v", err)
	}
	h.advance(time.Second)
	if err := h.st.AdoptProviderTurn(ctx, h.ctrl.ConversationID(), testSession,
		h.ctrl.Generation(), "child-turn", "provider-child", h.now()); err != nil {
		t.Fatalf("AdoptProviderTurn child: %v", err)
	}
	h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool {
		return len(s.Turns) == 2 && s.Turns[0].State == domain.TurnStateRunning &&
			s.Turns[1].State == domain.TurnStateRunning
	})

	if err := h.svc.Interrupt(ctx, testSession); err != nil {
		t.Fatalf("Interrupt: %v", err)
	}
	snapshot := h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool {
		return len(s.Turns) == 2 && s.Turns[0].State.Terminal() && s.Turns[1].State.Terminal()
	})
	for _, turn := range snapshot.Turns {
		if turn.State != domain.TurnStateInterrupted {
			t.Errorf("turn %s = %q, want interrupted", turn.ProviderTurnID, turn.State)
		}
	}
	conv.activeMu.Lock()
	attempts := append([]string(nil), conv.attempts...)
	conv.activeMu.Unlock()
	if len(attempts) != 1 || attempts[0] != "provider-root" {
		t.Fatalf("provider interrupt attempts = %v, want visible root first", attempts)
	}
}

// In the no-memory recovery path, provider cancellation happens under sendMu.
// A prompt submitted after Stop therefore waits for stale settlement and then
// starts as new work instead of replacing the recovery target.
func TestInterruptDurableFallbackPreservesPostStopSend(t *testing.T) {
	t.Parallel()

	conv := newBlockingInterruptRefusalConversation()
	t.Cleanup(conv.unblock)
	h := newHarnessWithConversation(t, conv)
	ctx := context.Background()

	if err := h.st.AdoptProviderTurn(ctx, h.ctrl.ConversationID(), testSession,
		h.ctrl.Generation(), "stale-turn", "provider-stale", h.now()); err != nil {
		t.Fatalf("AdoptProviderTurn: %v", err)
	}
	h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool {
		return len(s.Turns) == 1 && s.Turns[0].State == domain.TurnStateRunning
	})

	interruptDone := make(chan error, 1)
	go func() { interruptDone <- h.svc.Interrupt(ctx, testSession) }()
	select {
	case <-conv.started:
	case <-time.After(4 * time.Second):
		t.Fatal("durable fallback did not reach provider interrupt")
	}

	h.advance(time.Second)
	sendDone := make(chan error, 1)
	go func() {
		_, err := h.svc.Send(ctx, testSession, ports.ChatUserMessage{
			Text: "after stop", ClientMessageID: "post-stop-fallback",
		})
		sendDone <- err
	}()
	select {
	case err := <-sendDone:
		t.Fatalf("post-Stop Send crossed reconciliation lock early: %v", err)
	case <-time.After(100 * time.Millisecond):
	}

	conv.unblock()
	if err := <-interruptDone; err != nil {
		t.Fatalf("Interrupt: %v", err)
	}
	if err := <-sendDone; err != nil {
		t.Fatalf("post-Stop Send: %v", err)
	}
	snapshot := h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool {
		return len(s.Turns) == 2 && s.Turns[0].State == domain.TurnStateInterrupted &&
			s.Turns[1].State == domain.TurnStateRunning
	})
	if snapshot.Turns[0].ProviderTurnID != "provider-stale" {
		t.Fatalf("reconciled turn = %q, want provider-stale", snapshot.Turns[0].ProviderTurnID)
	}
	if got := conv.sentTexts(); len(got) != 1 || got[0] != "after stop" {
		t.Fatalf("provider received %v, want only post-Stop work", got)
	}
}

// When memory and disk agree there is nothing running, Interrupt must still
// answer ErrNoActiveTurn — the disk fallback must not invent work to stop.
func TestInterruptReturnsNoActiveTurnWhenNoRunningTurnAnywhere(t *testing.T) {
	t.Parallel()

	h := newHarness(t)

	err := h.svc.Interrupt(context.Background(), testSession)
	if !errorsIs(err, chatsvc.ErrNoActiveTurn) {
		t.Fatalf("err = %v, want ErrNoActiveTurn", err)
	}
}

// Reconciliation is still the user's brake: anything queued behind the stale
// turn is cancelled, not released into the provider.
func TestInterruptReconciliationCancelsQueuedTurns(t *testing.T) {
	t.Parallel()

	conv := newInterruptRecorder() // never marks anything active
	h := newHarnessWithConversation(t, conv)
	ctx := context.Background()

	if _, err := h.svc.Send(ctx, testSession, ports.ChatUserMessage{
		Text: "running", ClientMessageID: "c1",
	}); err != nil {
		t.Fatalf("Send running: %v", err)
	}
	h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool {
		return len(s.Turns) == 1 && s.Turns[0].State == domain.TurnStateRunning
	})
	if _, err := h.svc.Send(ctx, testSession, ports.ChatUserMessage{
		Text: "queued", ClientMessageID: "c2",
	}); err != nil {
		t.Fatalf("Send queued: %v", err)
	}

	if err := h.svc.Interrupt(ctx, testSession); err != nil {
		t.Fatalf("Interrupt: %v", err)
	}

	snapshot := h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool {
		states := turnStateByText(t, s)
		return states["running"] == domain.TurnStateInterrupted &&
			states["queued"] == domain.TurnStateInterrupted
	})
	states := turnStateByText(t, snapshot)
	if states["queued"] != domain.TurnStateInterrupted {
		t.Errorf("queued turn = %q, want interrupted (cancelled, not dispatched)", states["queued"])
	}
	if got := h.conv.sentTexts(); len(got) != 1 {
		t.Fatalf("provider received %v; reconciliation must not release the queue", got)
	}
}
