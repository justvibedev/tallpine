package chat_test

import (
	"context"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
	"tallpine.eu/tallpine/backend/internal/storage/sqlite/store"
)

// The composer tells the user a mid-turn message is queued until the agent
// finishes. That has to be true of the daemon, not just of the placeholder: a
// second turn/start against a busy provider is not a thing the agent can run.
func TestSendWhileBusyQueuesUntilTheTurnEnds(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	ctx := context.Background()

	if _, err := h.svc.Send(ctx, testSession, ports.ChatUserMessage{
		Text: "first", ClientMessageID: "c1", Origin: domain.MessageOriginHuman,
	}); err != nil {
		t.Fatalf("first Send: %v", err)
	}
	h.conv.emit(ports.ChatEvent{Kind: ports.ChatEventTurnStarted, ProviderTurnID: "provider-turn-1"})
	h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool {
		return len(s.Turns) == 1 && s.Turns[0].State == domain.TurnStateRunning
	})

	queued, err := h.svc.Send(ctx, testSession, ports.ChatUserMessage{
		Text: "second", ClientMessageID: "c2", Origin: domain.MessageOriginHuman,
	})
	if err != nil {
		t.Fatalf("mid-turn Send: %v", err)
	}
	if queued.State != domain.TurnStateQueued {
		t.Errorf("mid-turn send reported state %q, want queued", queued.State)
	}
	if queued.ProviderTurnID != "" {
		t.Errorf("mid-turn send claimed provider turn %q; it was never dispatched", queued.ProviderTurnID)
	}
	if got := h.conv.sentTexts(); len(got) != 1 {
		t.Fatalf("provider received %v; the second message must wait", got)
	}

	// The running turn ends, so the queued message goes out on its own.
	h.conv.emit(ports.ChatEvent{
		Kind: ports.ChatEventTurnCompleted, ProviderTurnID: "provider-turn-1",
		TurnState: domain.TurnStateCompleted,
	})

	snapshot := h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool {
		return turnStateByText(t, s)["second"] == domain.TurnStateRunning
	})
	states := turnStateByText(t, snapshot)
	if states["first"] != domain.TurnStateCompleted {
		t.Errorf("first turn = %q, want completed", states["first"])
	}
	if got := h.conv.sentTexts(); len(got) != 2 || got[1] != "second" {
		t.Fatalf("provider received %v, want the queued message dispatched second", got)
	}
}

// The cancellation belongs to the moment stop was pressed. A message typed after
// that is the user asking for new work, and must not be swept up by it.
func TestMessageTypedAfterStopIsStillDelivered(t *testing.T) {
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
		Text: "before stop", ClientMessageID: "c2",
	}); err != nil {
		t.Fatalf("Send before stop: %v", err)
	}

	if err := h.svc.Interrupt(ctx, testSession); err != nil {
		t.Fatalf("Interrupt: %v", err)
	}

	// The user changes their mind and types again while the interrupt lands.
	h.advance(time.Second)
	if _, err := h.svc.Send(ctx, testSession, ports.ChatUserMessage{
		Text: "after stop", ClientMessageID: "c3",
	}); err != nil {
		t.Fatalf("Send after stop: %v", err)
	}
	h.conv.emit(ports.ChatEvent{
		Kind: ports.ChatEventTurnCompleted, ProviderTurnID: "provider-turn-1",
		TurnState: domain.TurnStateInterrupted,
	})

	snapshot := h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool {
		return turnStateByText(t, s)["after stop"] == domain.TurnStateRunning
	})
	states := turnStateByText(t, snapshot)
	if states["before stop"] != domain.TurnStateInterrupted {
		t.Errorf("pre-stop message = %q, want interrupted", states["before stop"])
	}
	if got := h.conv.sentTexts(); len(got) != 2 || got[1] != "after stop" {
		t.Fatalf("provider received %v, want the post-stop message delivered", got)
	}
}

// The initial prompt is the user's task brief, so it must render as their message
// rather than as a system notice. Origin records who authored a message, not who
// delivered it to the provider.
func TestInitialPromptIsAttributedToTheUser(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	ctx := context.Background()

	if _, err := h.svc.StartChatTurn(ctx, testSession, "Explain the whole design system"); err != nil {
		t.Fatalf("StartChatTurn: %v", err)
	}

	snapshot := h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool {
		return len(s.Messages) >= 1
	})
	first := snapshot.Messages[0]
	if first.Origin != domain.MessageOriginHuman {
		t.Fatalf("initial prompt origin = %q, want %q — the daemon delivers it but the user wrote it",
			first.Origin, domain.MessageOriginHuman)
	}
	if first.Role != domain.MessageRoleUser {
		t.Errorf("initial prompt role = %q, want user", first.Role)
	}
}

// A relayed message is Tallpine carrying someone else's words: `tallpine send`, or an
// orchestrator writing to a worker. It must be attributed to automation, not
// passed off as something the user typed here — the timeline distinguishes the
// two structurally, and a reader should never have to infer it from a prefix.
func TestRelayedMessageIsAttributedToAutomation(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	ctx := context.Background()

	if _, err := h.svc.RelayChatTurn(ctx, testSession, "orchestrator: rebase onto main"); err != nil {
		t.Fatalf("RelayChatTurn: %v", err)
	}

	snapshot := h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool {
		return len(s.Messages) >= 1
	})
	msg := snapshot.Messages[0]
	if msg.Origin != domain.MessageOriginAutomation {
		t.Fatalf("relay origin = %q, want %q", msg.Origin, domain.MessageOriginAutomation)
	}
	if msg.Role != domain.MessageRoleUser {
		t.Errorf("relay role = %q; a relay is still an inbound request", msg.Role)
	}
	if got := h.conv.sentTexts(); len(got) != 1 || got[0] != "orchestrator: rebase onto main" {
		t.Fatalf("provider received %v, want the relayed text dispatched", got)
	}
	rec, ok, err := h.st.GetSession(ctx, testSession)
	if err != nil || !ok {
		t.Fatalf("get session: ok=%v err=%v", ok, err)
	}
	if !rec.Metadata.LatestUserPromptAt.IsZero() {
		t.Fatalf("automation advanced latest user prompt time to %s", rec.Metadata.LatestUserPromptAt)
	}
}

func TestUserAuthoredRelayAdvancesUserActivityWithoutChangingOrigin(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	ctx := context.Background()

	if _, err := h.svc.RelayUserAuthoredChatTurn(ctx, testSession, "move this control closer to the heading"); err != nil {
		t.Fatalf("RelayUserAuthoredChatTurn: %v", err)
	}

	snapshot := h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool {
		return len(s.Messages) >= 1
	})
	if got := snapshot.Messages[0].Origin; got != domain.MessageOriginAutomation {
		t.Fatalf("user-authored relay origin = %q, want %q", got, domain.MessageOriginAutomation)
	}
	rec, ok, err := h.st.GetSession(ctx, testSession)
	if err != nil || !ok {
		t.Fatalf("get session: ok=%v err=%v", ok, err)
	}
	if rec.Metadata.LatestUserPrompt != "move this control closer to the heading" || !rec.Metadata.LatestUserPromptAt.Equal(h.now()) {
		t.Fatalf("latest user prompt = %q at %s, want annotation at %s",
			rec.Metadata.LatestUserPrompt, rec.Metadata.LatestUserPromptAt, h.now())
	}
}

// A daemon that is killed never runs its own cleanup, so whatever the dead
// controller left in flight is still marked live on disk. The next controller to
// come up has to close it out: nothing else ever will, and until then the timeline
// claims a turn is running behind a controller that no longer exists. A message
// queued behind that turn never reached the provider, so it stays queued and is
// delivered exactly once by the next controller, even across another restart.
func TestStartSettlesWorkLeftByAKilledController(t *testing.T) {
	t.Parallel()

	testStartSettlesWorkLeftByAKilledController(t, false)
}

func TestStartSettlesQueuedWorkLeftByAKilledController(t *testing.T) {
	t.Parallel()

	testStartSettlesWorkLeftByAKilledController(t, true)
}
