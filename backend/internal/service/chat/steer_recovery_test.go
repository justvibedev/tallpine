package chat_test

import (
	"context"
	"errors"
	"testing"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
	chatsvc "tallpine.eu/tallpine/backend/internal/service/chat"
	"tallpine.eu/tallpine/backend/internal/storage/sqlite/store"
)

func TestSteerOrSendSteersAndRecoversOneAtomicOutcome(t *testing.T) {
	t.Parallel()

	h, provider := steerHarness(t)
	msg := ports.ChatUserMessage{
		Text: "correct the active work", ClientMessageID: "atomic-steer-1",
		Origin: domain.MessageOriginHuman,
	}

	first, err := h.svc.SteerOrSend(context.Background(), testSession, msg, false)
	if err != nil {
		t.Fatalf("SteerOrSend: %v", err)
	}
	if !first.Steered || first.Steer.ProviderTurnID != "provider-turn-1" {
		t.Fatalf("result = %+v, want steered active turn", first)
	}
	recovered, err := h.svc.SteerOrSend(context.Background(), testSession,
		ports.ChatUserMessage{ClientMessageID: msg.ClientMessageID}, true)
	if err != nil {
		t.Fatalf("recover SteerOrSend: %v", err)
	}
	if !recovered.Steered || !recovered.Duplicate || recovered.Steer != first.Steer {
		t.Fatalf("recovered = %+v, want %+v", recovered, first)
	}
	if calls := provider.steers(); len(calls) != 1 {
		t.Fatalf("provider received %d steers, want one", len(calls))
	}
}

func TestSteerOrSendSendsWhenIdleAndRecoversWithoutRedispatch(t *testing.T) {
	t.Parallel()

	provider := newSteerRecorder()
	h := newHarnessWithConversation(t, provider)
	msg := ports.ChatUserMessage{
		Text: "start the next work", ClientMessageID: "atomic-send-1",
		Origin: domain.MessageOriginHuman,
	}

	first, err := h.svc.SteerOrSend(context.Background(), testSession, msg, false)
	if err != nil {
		t.Fatalf("SteerOrSend: %v", err)
	}
	if first.Steered || first.Turn.ID == "" || first.Turn.State != domain.TurnStateRunning {
		t.Fatalf("result = %+v, want running normal turn", first)
	}
	recovered, err := h.svc.SteerOrSend(context.Background(), testSession,
		ports.ChatUserMessage{ClientMessageID: msg.ClientMessageID}, true)
	if err != nil {
		t.Fatalf("recover SteerOrSend: %v", err)
	}
	if recovered.Steered || !recovered.Duplicate || recovered.Turn.ID != first.Turn.ID {
		t.Fatalf("recovered = %+v, want sent turn %s", recovered, first.Turn.ID)
	}
	for _, changed := range []ports.ChatUserMessage{
		{Text: "different work", ClientMessageID: msg.ClientMessageID, Origin: msg.Origin},
		{Text: msg.Text, ClientMessageID: msg.ClientMessageID, Origin: msg.Origin,
			Content: []ports.ChatContent{{Type: "image", Data: "aGVsbG8=", MIMEType: "image/png"}}},
		{Text: msg.Text, ClientMessageID: msg.ClientMessageID, Origin: msg.Origin, AuthoredByUser: true},
		{Text: msg.Text, ClientMessageID: msg.ClientMessageID, Origin: msg.Origin,
			Settings: ports.ChatTurnSettings{Model: "different-model"}},
	} {
		if _, err := h.svc.SteerOrSend(context.Background(), testSession, changed, false); !errors.Is(err, domain.ErrClientMessageConflict) {
			t.Fatalf("changed retry error = %v, want client message conflict", err)
		}
	}
	if calls := provider.sendCallCount(); calls != 1 {
		t.Fatalf("provider received %d sends, want one", calls)
	}
	if calls := provider.steers(); len(calls) != 0 {
		t.Fatalf("provider received %d steers, want none", len(calls))
	}
}

func TestSteerOrSendFallsBackWithoutLeavingAQueuedTurn(t *testing.T) {
	t.Parallel()

	h, provider := steerHarness(t)
	provider.failWith(ports.ErrChatNoSteerableTurn)
	msg := ports.ChatUserMessage{
		Text: "continue as the next turn", ClientMessageID: "atomic-race-1",
		Origin: domain.MessageOriginHuman,
	}

	result, err := h.svc.SteerOrSend(context.Background(), testSession, msg, false)
	if err != nil {
		t.Fatalf("SteerOrSend: %v", err)
	}
	if result.Steered || result.Turn.ID == "" || result.Turn.State != domain.TurnStateRunning {
		t.Fatalf("result = %+v, want definitive running fallback", result)
	}
	recovered, err := h.svc.SteerOrSend(context.Background(), testSession,
		ports.ChatUserMessage{ClientMessageID: msg.ClientMessageID}, true)
	if err != nil {
		t.Fatalf("recover SteerOrSend: %v", err)
	}
	if recovered.Steered || recovered.Turn.ID != result.Turn.ID || !recovered.Duplicate {
		t.Fatalf("recovered = %+v, want sent turn %s", recovered, result.Turn.ID)
	}
	if calls := provider.sendCallCount(); calls != 2 {
		t.Fatalf("provider send calls = %d, want initial turn plus one fallback", calls)
	}
}

// A retry with the same handle is the same guidance, not a second piece of it.
func TestSteerIsIdempotentOnTheClientHandle(t *testing.T) {
	t.Parallel()

	h, provider := steerHarness(t)
	ctx := context.Background()

	msg := ports.ChatUserMessage{Text: "narrow the search", ClientMessageID: "steer-retry"}
	first, err := h.svc.Steer(ctx, testSession, msg)
	if err != nil {
		t.Fatalf("first Steer: %v", err)
	}
	replayed, err := h.svc.Steer(ctx, testSession, msg)
	if err != nil {
		t.Fatalf("retried Steer: %v", err)
	}
	if replayed != first {
		t.Fatalf("replayed result = %+v, want original %+v", replayed, first)
	}
	if calls := provider.steers(); len(calls) != 1 {
		t.Fatalf("provider received %d steer attempts, want one", len(calls))
	}

	snapshot := h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool {
		return len(steerMarkers(s)) >= 1
	})
	if got := len(steerMarkers(snapshot)); got != 1 {
		t.Errorf("a retried steer produced %d timeline entries, want 1", got)
	}
}

func TestAcceptedSteerReplaysAfterControllerRestartWithoutProviderRedispatch(t *testing.T) {
	t.Parallel()

	h, provider := steerHarness(t)
	msg := ports.ChatUserMessage{Text: "narrow the search", ClientMessageID: "steer-restart"}

	first, err := h.svc.Steer(context.Background(), testSession, msg)
	if err != nil {
		t.Fatalf("first Steer: %v", err)
	}
	if calls := provider.steers(); len(calls) != 1 {
		t.Fatalf("original provider received %d steer attempts, want one", len(calls))
	}

	restartedProvider := newSteerRecorder()
	restarted := restartSteerService(t, h, restartedProvider)
	replayed, err := restarted.Steer(context.Background(), testSession, msg)
	if err != nil {
		t.Fatalf("Steer after restart: %v", err)
	}
	if replayed != first {
		t.Fatalf("replayed result = %+v, want original %+v", replayed, first)
	}
	if calls := restartedProvider.steers(); len(calls) != 0 {
		t.Fatalf("restarted provider received %d steer attempts, want none", len(calls))
	}
}

func TestReservedSteerStaysUncertainAcrossRetryAndRestart(t *testing.T) {
	t.Parallel()

	var flaky *failSteerCompletionStore
	h, provider := steerHarnessWithStore(t, func(st *store.Store) chatsvc.Store {
		flaky = &failSteerCompletionStore{Store: st}
		return flaky
	})
	msg := ports.ChatUserMessage{Text: "narrow the search", ClientMessageID: "steer-unknown"}

	_, err := h.svc.Steer(context.Background(), testSession, msg)
	if !errors.Is(err, chatsvc.ErrSteerDeliveryUncertain) {
		t.Fatalf("first Steer error = %v, want ErrSteerDeliveryUncertain", err)
	}
	_, err = h.svc.Steer(context.Background(), testSession, msg)
	if !errors.Is(err, chatsvc.ErrSteerDeliveryUncertain) {
		t.Fatalf("same-process retry error = %v, want ErrSteerDeliveryUncertain", err)
	}
	if calls := provider.steers(); len(calls) != 1 {
		t.Fatalf("provider received %d steer attempts after retry, want one", len(calls))
	}

	restartedProvider := newSteerRecorder()
	restarted := restartSteerService(t, h, restartedProvider)
	_, err = restarted.Steer(context.Background(), testSession, msg)
	if !errors.Is(err, chatsvc.ErrSteerDeliveryUncertain) {
		t.Fatalf("restart retry error = %v, want ErrSteerDeliveryUncertain", err)
	}
	if calls := restartedProvider.steers(); len(calls) != 0 {
		t.Fatalf("restarted provider received %d steer attempts, want none", len(calls))
	}
}

func TestSteerClientHandleCannotBeReusedForDifferentGuidance(t *testing.T) {
	t.Parallel()

	h, provider := steerHarness(t)
	if _, err := h.svc.Steer(context.Background(), testSession, ports.ChatUserMessage{
		Text: "narrow the search", ClientMessageID: "steer-collision",
	}); err != nil {
		t.Fatalf("first Steer: %v", err)
	}
	_, err := h.svc.Steer(context.Background(), testSession, ports.ChatUserMessage{
		Text: "search everything", ClientMessageID: "steer-collision",
	})
	if !errors.Is(err, chatsvc.ErrSteerIdempotencyConflict) {
		t.Fatalf("changed retry error = %v, want ErrSteerIdempotencyConflict", err)
	}
	if calls := provider.steers(); len(calls) != 1 {
		t.Fatalf("provider received %d steer attempts, want one", len(calls))
	}
}

// A handoff refusal belongs to the original delivery handle. If the 409 response
// is lost, retrying after the source controller reopens or a new controller starts
// must replay that refusal rather than steering whichever turn happens to be live.
func TestSteerDuringInterfaceTransitionDurablyReplaysWithoutProviderDispatch(t *testing.T) {
	t.Parallel()

	h, provider := steerHarness(t)
	msg := ports.ChatUserMessage{
		Text: "guidance typed during the switch", ClientMessageID: "steer-handoff",
		Origin: domain.MessageOriginHuman,
	}
	if err := h.ctrl.ArmHandoff(
		context.Background(), domain.SessionInterfaceTransitionDrain); err != nil {
		t.Fatalf("ArmHandoff: %v", err)
	}

	_, err := h.svc.Steer(context.Background(), testSession, msg)
	if !errors.Is(err, chatsvc.ErrControllerHandoff) {
		t.Fatalf("Steer during handoff error = %v, want ErrControllerHandoff", err)
	}
	if calls := provider.steers(); len(calls) != 0 {
		t.Fatalf("provider received %d steers during handoff, want none", len(calls))
	}

	// Model a lost 409: the caller did not observe it and retries only after the
	// transition was abandoned. The durable result still wins over current state.
	h.svc.AbortChatHandoff(testSession)
	_, err = h.svc.Steer(context.Background(), testSession, msg)
	if !errors.Is(err, chatsvc.ErrControllerHandoff) {
		t.Fatalf("same-controller replay error = %v, want durable ErrControllerHandoff", err)
	}
	if calls := provider.steers(); len(calls) != 0 {
		t.Fatalf("provider received %d steers after handoff reopened, want none", len(calls))
	}

	restartedProvider := newSteerRecorder()
	restarted := restartSteerService(t, h, restartedProvider)
	_, err = restarted.Steer(context.Background(), testSession, msg)
	if !errors.Is(err, chatsvc.ErrControllerHandoff) {
		t.Fatalf("new-controller replay error = %v, want durable ErrControllerHandoff", err)
	}
	if calls := restartedProvider.steers(); len(calls) != 0 {
		t.Fatalf("new provider received %d steers for prior handoff refusal, want none", len(calls))
	}
}

func TestSteerOrSendIdleCrossSessionUsesAutomationOrigin(t *testing.T) {
	t.Parallel()

	provider := newSteerRecorder()
	h := newHarnessWithConversation(t, provider)

	_, err := h.svc.SteerOrSend(context.Background(), testSession, ports.ChatUserMessage{
		Text:              "[from worker-1] use the simpler approach",
		ClientMessageID:   "idle-cross-session-steer",
		Origin:            domain.MessageOriginHuman,
		SenderSessionID:   "worker-1",
		SenderProjectID:   "project-1",
		SenderDisplayName: "Backend worker",
	}, false)
	if err != nil {
		t.Fatalf("SteerOrSend: %v", err)
	}

	snapshot, err := h.st.LoadConversationSnapshot(context.Background(), h.ctrl.ConversationID())
	if err != nil {
		t.Fatalf("load snapshot: %v", err)
	}
	if len(snapshot.Messages) == 0 {
		t.Fatal("idle steer did not persist a message")
	}
	message := snapshot.Messages[len(snapshot.Messages)-1]
	if message.Origin != domain.MessageOriginAutomation {
		t.Fatalf("idle cross-session steer origin = %q, want automation", message.Origin)
	}
	if message.SenderSessionID != "worker-1" || message.SenderProjectID != "project-1" || message.SenderDisplayName != "Backend worker" {
		t.Fatalf("idle cross-session sender metadata = (%q, %q, %q)", message.SenderSessionID, message.SenderProjectID, message.SenderDisplayName)
	}
}
