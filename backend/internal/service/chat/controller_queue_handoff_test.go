package chat_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
	chatsvc "tallpine.eu/tallpine/backend/internal/service/chat"
	"tallpine.eu/tallpine/backend/internal/storage/sqlite"
	"tallpine.eu/tallpine/backend/internal/storage/sqlite/store"
)

// Codex can start nested turns while the root turn is still working. A child
// completion is not conversation quiescence: dispatching queued automation at
// that point injects it into the still-running root and leaves the Tallpine turn minted
// for that automation with no matching provider lifecycle.
func TestNestedTurnCompletionDoesNotDrainQueueWhilePrimaryTurnRuns(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	ctx := context.Background()

	if _, err := h.svc.Send(ctx, testSession, ports.ChatUserMessage{
		Text: "root work", ClientMessageID: "c1", Origin: domain.MessageOriginHuman,
	}); err != nil {
		t.Fatalf("send root turn: %v", err)
	}
	h.conv.emit(ports.ChatEvent{
		Kind: ports.ChatEventTurnStarted, ProviderTurnID: "provider-turn-1",
		ProviderConversationID: "thread-1",
	})
	h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool {
		return turnStateByText(t, s)["root work"] == domain.TurnStateRunning
	})

	queued, err := h.svc.Send(ctx, testSession, ports.ChatUserMessage{
		Text: "queued automation", ClientMessageID: "c2", Origin: domain.MessageOriginAutomation,
	})
	if err != nil {
		t.Fatalf("queue automation: %v", err)
	}
	if queued.State != domain.TurnStateQueued {
		t.Fatalf("automation state = %q, want queued", queued.State)
	}

	h.conv.emit(
		ports.ChatEvent{
			Kind: ports.ChatEventTurnStarted, ProviderTurnID: "provider-child-1",
			ProviderConversationID: "child-thread-1",
		},
		ports.ChatEvent{
			Kind: ports.ChatEventTurnCompleted, ProviderTurnID: "provider-child-1",
			ProviderConversationID: "child-thread-1", TurnState: domain.TurnStateCompleted,
		},
		// This later root event is a deterministic barrier: once projected, the
		// child's afterProject hook (including any incorrect drain) has finished.
		ports.ChatEvent{
			Kind: ports.ChatEventActivityCompleted, ProviderTurnID: "provider-turn-1",
			ProviderItemID: "root-still-working", ActivityKind: domain.ActivityKindCommand,
			ActivityStatus: domain.ActivityStatusCompleted, Summary: "root continued",
		},
	)

	snapshot := h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool {
		for _, activity := range s.Activities {
			if activity.ProviderItemID == "root-still-working" {
				return true
			}
		}
		return false
	})
	states := turnStateByText(t, snapshot)
	if states["queued automation"] != domain.TurnStateQueued {
		t.Errorf("automation state after child completion = %q, want queued", states["queued automation"])
	}
	if got := h.conv.sentTexts(); len(got) != 1 {
		t.Fatalf("provider received %v; child completion must not drain queued automation", got)
	}
	if got := h.ctrl.State(); got != ports.ChatControllerBusy {
		t.Errorf("controller state after child completion = %q, want busy", got)
	}
	for _, signal := range h.activity.snapshot() {
		if signal.State == domain.ActivityIdle {
			t.Fatalf("child completion reported the session idle: %+v", signal)
		}
	}

	h.conv.emit(ports.ChatEvent{
		Kind: ports.ChatEventTurnCompleted, ProviderTurnID: "provider-turn-1",
		ProviderConversationID: "thread-1", TurnState: domain.TurnStateCompleted,
	})
	h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool {
		return turnStateByText(t, s)["queued automation"] == domain.TurnStateRunning
	})
	if got := h.conv.sentTexts(); len(got) != 2 || got[1] != "queued automation" {
		t.Fatalf("provider received %v, want automation only after root completion", got)
	}
	idleReported := false
	for _, signal := range h.activity.snapshot() {
		idleReported = idleReported || signal.State == domain.ActivityIdle
	}
	if !idleReported {
		t.Fatal("root completion did not report the session idle")
	}
}

// A Chat -> TUI handoff waits for the root turn and everything already queued
// behind it. Nested Codex lifecycle must not make that drain look complete, nor
// may it release the accepted queue into a root turn that is still running.
func TestChatHandoffDrainWaitsForRootAfterNestedTurnCompletes(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	ctx := context.Background()

	if _, err := h.svc.Send(ctx, testSession, ports.ChatUserMessage{
		Text: "root work", ClientMessageID: "handoff-nested-1", Origin: domain.MessageOriginHuman,
	}); err != nil {
		t.Fatalf("send root turn: %v", err)
	}
	h.conv.emit(ports.ChatEvent{
		Kind: ports.ChatEventTurnStarted, ProviderTurnID: "provider-turn-1",
		ProviderConversationID: "thread-1",
	})
	h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool {
		return turnStateByText(t, s)["root work"] == domain.TurnStateRunning
	})
	if _, err := h.svc.Send(ctx, testSession, ports.ChatUserMessage{
		Text: "accepted queue", ClientMessageID: "handoff-nested-2", Origin: domain.MessageOriginAutomation,
	}); err != nil {
		t.Fatalf("queue accepted turn: %v", err)
	}

	done := make(chan error, 1)
	go func() {
		done <- h.svc.PrepareChatHandoff(ctx, testSession, domain.SessionInterfaceTransitionDrain)
	}()

	h.conv.emit(
		ports.ChatEvent{
			Kind: ports.ChatEventTurnStarted, ProviderTurnID: "provider-child-1",
			ProviderConversationID: "child-thread-1",
		},
		ports.ChatEvent{
			Kind: ports.ChatEventTurnCompleted, ProviderTurnID: "provider-child-1",
			ProviderConversationID: "child-thread-1", TurnState: domain.TurnStateCompleted,
		},
		ports.ChatEvent{
			Kind: ports.ChatEventActivityCompleted, ProviderTurnID: "provider-turn-1",
			ProviderItemID: "handoff-root-still-working", ActivityKind: domain.ActivityKindCommand,
			ActivityStatus: domain.ActivityStatusCompleted, Summary: "root continued",
		},
	)
	h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool {
		for _, activity := range s.Activities {
			if activity.ProviderItemID == "handoff-root-still-working" {
				return true
			}
		}
		return false
	})

	select {
	case err := <-done:
		t.Fatalf("handoff finished after child completion while root was active: %v", err)
	default:
	}
	if got := h.conv.sentTexts(); len(got) != 1 {
		t.Fatalf("provider received %v; nested completion released the accepted queue", got)
	}

	h.conv.emit(ports.ChatEvent{
		Kind: ports.ChatEventTurnCompleted, ProviderTurnID: "provider-turn-1",
		ProviderConversationID: "thread-1", TurnState: domain.TurnStateCompleted,
	})
	h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool {
		return turnStateByText(t, s)["accepted queue"] == domain.TurnStateRunning
	})
	select {
	case err := <-done:
		t.Fatalf("handoff finished before its accepted queue completed: %v", err)
	default:
	}

	h.conv.emit(ports.ChatEvent{
		Kind: ports.ChatEventTurnCompleted, ProviderTurnID: "provider-turn-2",
		ProviderConversationID: "thread-1", TurnState: domain.TurnStateCompleted,
	})
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("prepare handoff: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("handoff did not become quiescent after the root and accepted queue completed")
	}
}

func TestChatHandoffDrainFinishesAcceptedQueueAndClosesNewIntake(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	ctx := context.Background()

	if _, err := h.svc.Send(ctx, testSession, ports.ChatUserMessage{
		Text: "running", ClientMessageID: "handoff-1",
	}); err != nil {
		t.Fatalf("send running turn: %v", err)
	}
	h.conv.emit(ports.ChatEvent{Kind: ports.ChatEventTurnStarted, ProviderTurnID: "provider-turn-1"})
	h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool {
		return len(s.Turns) == 1 && s.Turns[0].State == domain.TurnStateRunning
	})
	if _, err := h.svc.Send(ctx, testSession, ports.ChatUserMessage{
		Text: "already queued", ClientMessageID: "handoff-2",
	}); err != nil {
		t.Fatalf("queue second turn: %v", err)
	}

	done := make(chan error, 1)
	go func() {
		done <- h.svc.PrepareChatHandoff(ctx, testSession, domain.SessionInterfaceTransitionDrain)
	}()
	// Completion of the first accepted turn must dispatch the accepted queue,
	// rather than declaring the source quiescent early.
	h.conv.emit(ports.ChatEvent{
		Kind: ports.ChatEventTurnCompleted, ProviderTurnID: "provider-turn-1",
		TurnState: domain.TurnStateCompleted,
	})
	h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool {
		return turnStateByText(t, s)["already queued"] == domain.TurnStateRunning
	})
	h.conv.emit(ports.ChatEvent{
		Kind: ports.ChatEventTurnCompleted, ProviderTurnID: "provider-turn-2",
		TurnState: domain.TurnStateCompleted,
	})
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("prepare handoff: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("handoff did not become quiescent after its accepted queue completed")
	}

	if _, err := h.svc.Send(ctx, testSession, ports.ChatUserMessage{
		Text: "too late", ClientMessageID: "handoff-3",
	}); !errors.Is(err, chatsvc.ErrControllerHandoff) {
		t.Fatalf("send after handoff gate = %v, want ErrControllerHandoff", err)
	}
	h.svc.AbortChatHandoff(testSession)
	if _, err := h.svc.Send(ctx, testSession, ports.ChatUserMessage{
		Text: "source reopened", ClientMessageID: "handoff-4",
	}); err != nil {
		t.Fatalf("send after aborting handoff: %v", err)
	}
}

func TestChatHandoffInterruptArmBlocksCompletionFromPromotingQueue(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	ctx := context.Background()

	if _, err := h.svc.Send(ctx, testSession, ports.ChatUserMessage{
		Text: "run the dev server", ClientMessageID: "handoff-arm-1",
	}); err != nil {
		t.Fatalf("send running turn: %v", err)
	}
	h.conv.emit(ports.ChatEvent{Kind: ports.ChatEventTurnStarted, ProviderTurnID: "provider-turn-1"})
	h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool {
		return len(s.Turns) == 1 && s.Turns[0].State == domain.TurnStateRunning
	})
	if _, err := h.svc.Send(ctx, testSession, ports.ChatUserMessage{
		Text: "touch /tmp/tp3945-queued-ran", ClientMessageID: "handoff-arm-2",
	}); err != nil {
		t.Fatalf("queue second turn: %v", err)
	}
	// Once intake is fenced, eventual cancellation must cover the whole queue
	// rather than trusting wall-clock ordering. A host clock correction cannot
	// make an older accepted command look newer than the handoff cutoff.
	h.advance(-time.Hour)

	// Session Manager performs this fast step before returning the accepted
	// transition and before target preflight. It is a reversible dispatch fence:
	// the active turn can finish, but its completion must not release the queue.
	if err := h.svc.ArmChatHandoff(ctx, testSession, domain.SessionInterfaceTransitionInterrupt); err != nil {
		t.Fatalf("arm interrupt handoff: %v", err)
	}
	h.conv.emit(ports.ChatEvent{
		Kind: ports.ChatEventTurnCompleted, ProviderTurnID: "provider-turn-1",
		TurnState: domain.TurnStateInterrupted,
	})
	fenced := h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool {
		states := turnStateByText(t, s)
		return states["run the dev server"].Terminal()
	})
	if got := turnStateByText(t, fenced)["touch /tmp/tp3945-queued-ran"]; got != domain.TurnStateQueued {
		t.Fatalf("queued command while target preflights = %q, want reversibly fenced", got)
	}
	if got := h.conv.sentTexts(); len(got) != 1 {
		t.Fatalf("provider received %v before handoff preparation; armed completion released the queue", got)
	}

	// Target preflight has now succeeded. Preparation makes the fence durable
	// before touching the provider and remains independent of clock movement.
	if err := h.svc.PrepareChatHandoff(ctx, testSession, domain.SessionInterfaceTransitionInterrupt); err != nil {
		t.Fatalf("prepare armed handoff: %v", err)
	}
	if err := h.svc.Stop(ctx, testSession); err != nil {
		t.Fatalf("stop source controller: %v", err)
	}

	if got := h.conv.sentTexts(); len(got) != 1 {
		t.Fatalf("provider received %v; the queued command crossed the armed handoff", got)
	}
	snapshot, err := h.st.LoadConversationSnapshot(ctx, h.ctrl.ConversationID())
	if err != nil {
		t.Fatalf("load stopped conversation: %v", err)
	}
	if got := turnStateByText(t, snapshot)["touch /tmp/tp3945-queued-ran"]; got != domain.TurnStateInterrupted {
		t.Fatalf("queued command = %q, want interrupted without provider dispatch", got)
	}
}

func TestChatHandoffInterruptAbortAfterPreflightFailureResumesFencedQueue(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	ctx := context.Background()

	if _, err := h.svc.Send(ctx, testSession, ports.ChatUserMessage{
		Text: "run the dev server", ClientMessageID: "handoff-abort-1",
	}); err != nil {
		t.Fatalf("send running turn: %v", err)
	}
	h.conv.emit(ports.ChatEvent{Kind: ports.ChatEventTurnStarted, ProviderTurnID: "provider-turn-1"})
	h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool {
		return len(s.Turns) == 1 && s.Turns[0].State == domain.TurnStateRunning
	})
	if _, err := h.svc.Send(ctx, testSession, ports.ChatUserMessage{
		Text: "queued work survives preflight", ClientMessageID: "handoff-abort-2",
	}); err != nil {
		t.Fatalf("queue second turn: %v", err)
	}
	if err := h.svc.ArmChatHandoff(ctx, testSession, domain.SessionInterfaceTransitionInterrupt); err != nil {
		t.Fatalf("arm interrupt handoff: %v", err)
	}

	// Completion while target preflight is running cannot dispatch the queue.
	h.conv.emit(ports.ChatEvent{
		Kind: ports.ChatEventTurnCompleted, ProviderTurnID: "provider-turn-1",
		TurnState: domain.TurnStateCompleted,
	})
	h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool {
		states := turnStateByText(t, s)
		return states["run the dev server"] == domain.TurnStateCompleted &&
			states["queued work survives preflight"] == domain.TurnStateQueued
	})
	if got := h.conv.sentTexts(); len(got) != 1 {
		t.Fatalf("provider received %v while target preflight was fenced", got)
	}

	// A failed target preflight reopens the source and explicitly resumes the
	// queue; there may be no later completion event to trigger this drain.
	h.svc.AbortChatHandoff(testSession)
	h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool {
		return turnStateByText(t, s)["queued work survives preflight"] == domain.TurnStateRunning
	})
	if got := h.conv.sentTexts(); len(got) != 2 || got[1] != "queued work survives preflight" {
		t.Fatalf("provider received %v after abort, want preserved queue to resume", got)
	}
}

func TestChatHandoffInterruptCompletionDuringProviderCancellationCannotPromoteQueue(t *testing.T) {
	t.Parallel()

	provider := &completionOnInterruptConversation{fakeConversation: newFakeConversation()}
	h := newHarnessWithConversation(t, provider)
	ctx := context.Background()

	if _, err := h.svc.Send(ctx, testSession, ports.ChatUserMessage{
		Text: "run the dev server", ClientMessageID: "handoff-during-1",
	}); err != nil {
		t.Fatalf("send running turn: %v", err)
	}
	provider.emit(ports.ChatEvent{Kind: ports.ChatEventTurnStarted, ProviderTurnID: "provider-turn-1"})
	h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool {
		return len(s.Turns) == 1 && s.Turns[0].State == domain.TurnStateRunning
	})
	if _, err := h.svc.Send(ctx, testSession, ports.ChatUserMessage{
		Text: "touch /tmp/tp3945-queued-ran", ClientMessageID: "handoff-during-2",
	}); err != nil {
		t.Fatalf("queue second turn: %v", err)
	}

	if err := h.svc.PrepareChatHandoff(ctx, testSession, domain.SessionInterfaceTransitionInterrupt); err != nil {
		t.Fatalf("prepare interrupt handoff: %v", err)
	}
	if err := h.svc.Stop(ctx, testSession); err != nil {
		t.Fatalf("stop source controller: %v", err)
	}
	if got := provider.sentTexts(); len(got) != 1 {
		t.Fatalf("provider received %v; ACP-style completion promoted the queue", got)
	}
}

func TestChatHandoffInterruptDoesNotWaitForTurnCompletion(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	ctx := context.Background()

	if _, err := h.svc.Send(ctx, testSession, ports.ChatUserMessage{
		Text: "run the dev server", ClientMessageID: "handoff-interrupt-1",
	}); err != nil {
		t.Fatalf("send running turn: %v", err)
	}
	h.conv.emit(ports.ChatEvent{Kind: ports.ChatEventTurnStarted, ProviderTurnID: "provider-turn-1"})
	h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool {
		return len(s.Turns) == 1 && s.Turns[0].State == domain.TurnStateRunning
	})
	if _, err := h.svc.Send(ctx, testSession, ports.ChatUserMessage{
		Text: "queued behind it", ClientMessageID: "handoff-interrupt-2",
	}); err != nil {
		t.Fatalf("queue second turn: %v", err)
	}

	done := make(chan error, 1)
	go func() {
		done <- h.svc.PrepareChatHandoff(ctx, testSession, domain.SessionInterfaceTransitionInterrupt)
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("prepare interrupt handoff: %v", err)
		}
	case <-time.After(250 * time.Millisecond):
		// Unblock the old implementation before failing so the test leaves no
		// handoff goroutine behind. A force switch must not need this completion.
		h.conv.emit(ports.ChatEvent{
			Kind: ports.ChatEventTurnCompleted, ProviderTurnID: "provider-turn-1",
			TurnState: domain.TurnStateInterrupted,
		})
		<-done
		t.Fatal("interrupt handoff waited for the running turn to report completion")
	}

	snapshot := h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool {
		return turnStateByText(t, s)["queued behind it"].Terminal()
	})
	if got := turnStateByText(t, snapshot)["queued behind it"]; got != domain.TurnStateInterrupted {
		t.Fatalf("queued turn = %q, want interrupted before the source controller stops", got)
	}
	// Codex may deliver turn/completed after turn/interrupt has already answered.
	// The armed dispatch gate must still make that late completion a no-op for the
	// queue.
	h.conv.emit(ports.ChatEvent{
		Kind: ports.ChatEventTurnCompleted, ProviderTurnID: "provider-turn-1",
		TurnState: domain.TurnStateInterrupted,
	})
	if err := h.svc.Stop(ctx, testSession); err != nil {
		t.Fatalf("stop armed controller: %v", err)
	}
	if got := h.conv.sentTexts(); len(got) != 1 {
		t.Fatalf("provider received %v; late completion promoted an interrupted queue", got)
	}
}

func TestChatHandoffInterruptDoesNotReachProviderUntilQueueCancellationSucceeds(t *testing.T) {
	t.Parallel()

	provider := newInterruptRecorder()
	var flakyStore *failFirstQueueCancellationStore
	h := newHarnessWithConversationAndStore(t, provider, func(st *sqlite.Store) chatsvc.Store {
		flakyStore = &failFirstQueueCancellationStore{Store: st}
		return flakyStore
	})
	ctx := context.Background()

	if _, err := h.svc.Send(ctx, testSession, ports.ChatUserMessage{
		Text: "run the dev server", ClientMessageID: "handoff-race-1",
	}); err != nil {
		t.Fatalf("send running turn: %v", err)
	}
	provider.emit(ports.ChatEvent{Kind: ports.ChatEventTurnStarted, ProviderTurnID: "provider-turn-1"})
	provider.markActive("provider-turn-1")
	h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool {
		return len(s.Turns) == 1 && s.Turns[0].State == domain.TurnStateRunning
	})
	if _, err := h.svc.Send(ctx, testSession, ports.ChatUserMessage{
		Text: "queued behind it", ClientMessageID: "handoff-race-2",
	}); err != nil {
		t.Fatalf("queue second turn: %v", err)
	}

	if err := h.svc.ArmChatHandoff(ctx, testSession, domain.SessionInterfaceTransitionInterrupt); err != nil {
		t.Fatalf("arm reversible handoff fence: %v", err)
	}
	if got := flakyStore.callCount(); got != 0 {
		t.Fatalf("queue cancellation calls during reversible arm = %d, want 0", got)
	}
	if err := h.svc.PrepareChatHandoff(ctx, testSession, domain.SessionInterfaceTransitionInterrupt); err == nil {
		t.Fatal("first handoff preparation error = nil, want injected queue cancellation failure")
	}
	if got := provider.attemptCount(); got != 0 {
		t.Fatalf("provider interrupt attempts = %d before durable queue cancellation, want 0", got)
	}

	// Preparation aborts the reversible fence after a local-store failure. A
	// caller may re-arm and retry; provider I/O begins only after the durable queue
	// is terminal.
	if err := h.svc.ArmChatHandoff(ctx, testSession, domain.SessionInterfaceTransitionInterrupt); err != nil {
		t.Fatalf("re-arm handoff after preparation failure: %v", err)
	}
	if err := h.svc.PrepareChatHandoff(ctx, testSession, domain.SessionInterfaceTransitionInterrupt); err != nil {
		t.Fatalf("prepare armed interrupt handoff: %v", err)
	}
	if got := flakyStore.callCount(); got != 2 {
		t.Fatalf("queue cancellation calls = %d, want one failed arm and one successful retry", got)
	}
	if got := provider.attemptCount(); got != 1 {
		t.Fatalf("provider interrupt attempts = %d, want 1 after queue cancellation", got)
	}
	snapshot := h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool {
		return turnStateByText(t, s)["queued behind it"].Terminal()
	})
	if got := turnStateByText(t, snapshot)["queued behind it"]; got != domain.TurnStateInterrupted {
		t.Fatalf("queued turn = %q, want interrupted before provider cancellation", got)
	}
}

func TestChatHandoffTreatsMissingControllerAsAlreadyQuiescent(t *testing.T) {
	t.Parallel()

	svc := chatsvc.New(chatsvc.Options{})
	if err := svc.PrepareChatHandoff(
		context.Background(), "missing-controller", domain.SessionInterfaceTransitionDrain,
	); err != nil {
		t.Fatalf("prepare missing controller: %v", err)
	}
}
