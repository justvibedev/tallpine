package sessionmanager

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
)

func TestSendQueuesDuringInterfaceTransition(t *testing.T) {
	t.Parallel()

	manager, store, _, _, _ := newTransitionManager(t, domain.SessionModeTUI)
	now := time.Now()
	store.transitions["transition-1"] = domain.SessionInterfaceTransition{
		ID: "transition-1", SessionID: "session-1", SourceMode: domain.SessionModeTUI,
		TargetMode: domain.SessionModeChat, Policy: domain.SessionInterfaceTransitionDrain,
		Phase: domain.SessionInterfaceTransitionDraining, CreatedAt: now, UpdatedAt: now,
	}
	if err := manager.Send(context.Background(), "session-1", "CI failed on linux", nil); err != nil {
		t.Fatal(err)
	}
	messages, err := store.ListPendingSessionInterfaceTransitionMessages(context.Background(), "transition-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(messages) != 1 || messages[0].Message != "CI failed on linux" {
		t.Fatalf("queued messages = %+v", messages)
	}
	if messages[0].ClientMessageID == "" {
		t.Fatal("queued message has no durable idempotency key")
	}
}

func TestTransitionMessagesReturnToSourceAfterPreflightFailure(t *testing.T) {
	t.Parallel()

	manager, store, _, chat, _ := newTransitionManager(t, domain.SessionModeTUI)
	chat.preflightErr = ports.ErrChatDriverUnavailable
	chat.preflightStarted = make(chan struct{}, 1)
	chat.preflightRelease = make(chan struct{})

	transition, err := manager.StartInterfaceTransition(
		context.Background(), "session-1", domain.SessionModeChat,
		domain.SessionInterfaceTransitionDrain, domain.SessionInterfaceTransitionHistoryStrict)

	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-chat.preflightStarted:
	case <-time.After(time.Second):
		t.Fatal("preflight did not start")
	}
	if err := manager.Send(context.Background(), "session-1", "CI failed on linux", nil); err != nil {
		t.Fatal(err)
	}
	close(chat.preflightRelease)
	settled := awaitTransition(t, store, transition.ID)
	if settled.Phase != domain.SessionInterfaceTransitionFailed {
		t.Fatalf("phase = %q, want failed", settled.Phase)
	}

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		pending, listErr := store.ListPendingSessionInterfaceTransitionMessages(context.Background(), transition.ID)
		if listErr != nil {
			t.Fatal(listErr)
		}
		if len(pending) == 0 && len(store.messenger.msgs) == 1 {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("queued message was not returned to source: pending=%+v delivered=%+v",
		store.messages[transition.ID], store.messenger.msgs)
}

func TestTransitionMessageRetryUsesStableChatIdempotencyKey(t *testing.T) {
	t.Parallel()

	manager, store, _, chat, _ := newTransitionManager(t, domain.SessionModeChat)
	now := time.Now()
	transition := domain.SessionInterfaceTransition{
		ID: "transition-completed", SessionID: "session-1",
		SourceMode: domain.SessionModeTUI, TargetMode: domain.SessionModeChat,
		Policy:    domain.SessionInterfaceTransitionDrain,
		Phase:     domain.SessionInterfaceTransitionCompleted,
		CreatedAt: now, UpdatedAt: now, CompletedAt: now,
	}
	store.transitions[transition.ID] = transition
	if err := store.EnqueueSessionInterfaceTransitionMessage(
		context.Background(), transition.ID, "handoff-message-1", "review is ready", now, ports.MessageDeliveryOptions{},
	); err != nil {
		t.Fatal(err)
	}
	store.markMessageErr = errors.New("temporary acknowledgement failure")
	if err := manager.transition().DeliverAll(context.Background()); err == nil {
		t.Fatal("first delivery unexpectedly succeeded")
	}
	store.markMessageErr = nil
	if err := manager.transition().DeliverAll(context.Background()); err != nil {
		t.Fatalf("retry delivery: %v", err)
	}
	if fmt.Sprint(chat.relayIDs) != "[handoff-message-1 handoff-message-1]" {
		t.Fatalf("relay ids = %v", chat.relayIDs)
	}
	pending, err := store.ListPendingSessionInterfaceTransitionMessages(context.Background(), transition.ID)
	if err != nil || len(pending) != 0 {
		t.Fatalf("pending after retry = %+v err=%v", pending, err)
	}
}

func TestInterfaceTransitionRequiresExplicitAdapterCapability(t *testing.T) {
	t.Parallel()

	manager, store, runtime, chat, _ := newTransitionManager(t, domain.SessionModeTUI)
	manager.agents = singleAgent{agent: fakeAgent{}}
	_, err := manager.StartInterfaceTransition(context.Background(), "session-1", domain.SessionModeChat, domain.SessionInterfaceTransitionDrain, domain.SessionInterfaceTransitionHistoryStrict)
	if !errors.Is(err, ErrInterfaceHandoffUnsupported) {
		t.Fatalf("error = %v, want ErrInterfaceHandoffUnsupported", err)
	}
	if len(store.transitions) != 0 || runtime.destroyed != 0 || chat.start.ProviderConversationID != "" {
		t.Fatal("unsupported handoff mutated session or controllers")
	}
}

func TestInterfaceTransitionRejectsAlreadySelectedModeWithoutMutation(t *testing.T) {
	t.Parallel()

	manager, store, runtime, chat, _ := newTransitionManager(t, domain.SessionModeTUI)
	_, err := manager.StartInterfaceTransition(context.Background(), "session-1", domain.SessionModeTUI, domain.SessionInterfaceTransitionDrain, domain.SessionInterfaceTransitionHistoryStrict)

	if !errors.Is(err, ErrInterfaceAlreadySelected) {
		t.Fatalf("error = %v, want ErrInterfaceAlreadySelected", err)
	}
	if len(store.transitions) != 0 || runtime.destroyed != 0 || chat.start.ProviderConversationID != "" {
		t.Fatal("already-selected request mutated session or controllers")
	}
}

func TestCancelInterfaceTransitionBeforeSourceStop(t *testing.T) {
	t.Parallel()

	manager, store, _, _, _ := newTransitionManager(t, domain.SessionModeTUI)
	now := time.Now()
	store.transitions["transition-1"] = domain.SessionInterfaceTransition{
		ID: "transition-1", SessionID: "session-1",
		SourceMode: domain.SessionModeTUI, TargetMode: domain.SessionModeChat,
		Policy: domain.SessionInterfaceTransitionDrain,
		Phase:  domain.SessionInterfaceTransitionDraining, CreatedAt: now, UpdatedAt: now,
	}
	if err := manager.CancelInterfaceTransition(context.Background(), "session-1"); err != nil {
		t.Fatalf("cancel transition: %v", err)
	}
	transition, _, _ := store.GetSessionInterfaceTransition(context.Background(), "transition-1")
	if transition.Phase != domain.SessionInterfaceTransitionCancelled || transition.Active() {
		t.Fatalf("cancelled transition = %+v", transition)
	}
	if got := store.sessions["session-1"].Mode; got != domain.SessionModeTUI {
		t.Fatalf("cancel changed mode to %q", got)
	}
}

func TestCancelInterfaceTransitionAfterSourceStoppingIsRefused(t *testing.T) {
	t.Parallel()

	manager, store, _, _, _ := newTransitionManager(t, domain.SessionModeTUI)
	now := time.Now()
	store.transitions["transition-1"] = domain.SessionInterfaceTransition{
		ID: "transition-1", SessionID: "session-1",
		SourceMode: domain.SessionModeTUI, TargetMode: domain.SessionModeChat,
		Policy: domain.SessionInterfaceTransitionDrain,
		Phase:  domain.SessionInterfaceTransitionSourceStopping, CreatedAt: now, UpdatedAt: now,
	}
	if err := manager.CancelInterfaceTransition(context.Background(), "session-1"); !errors.Is(err, ErrInterfaceTransitionNotCancellable) {
		t.Fatalf("cancel error = %v, want ErrInterfaceTransitionNotCancellable", err)
	}
	transition, _, _ := store.GetSessionInterfaceTransition(context.Background(), "transition-1")
	if transition.Phase != domain.SessionInterfaceTransitionSourceStopping {
		t.Fatalf("refused cancel changed phase to %q", transition.Phase)
	}
}

func TestCancelInterfaceTransitionDoesNotAcknowledgeALostStopBoundaryRace(t *testing.T) {
	t.Parallel()

	manager, store, _, _, _ := newTransitionManager(t, domain.SessionModeTUI)
	now := time.Now()
	store.transitions["transition-1"] = domain.SessionInterfaceTransition{
		ID: "transition-1", SessionID: "session-1",
		SourceMode: domain.SessionModeTUI, TargetMode: domain.SessionModeChat,
		Policy: domain.SessionInterfaceTransitionDrain,
		Phase:  domain.SessionInterfaceTransitionDraining, CreatedAt: now, UpdatedAt: now,
	}
	store.loseCancelCAS = true

	err := manager.CancelInterfaceTransition(context.Background(), "session-1")
	if !errors.Is(err, ErrInterfaceTransitionNotCancellable) {
		t.Fatalf("cancel error = %v, want ErrInterfaceTransitionNotCancellable", err)
	}
	transition, _, _ := store.GetSessionInterfaceTransition(context.Background(), "transition-1")
	if transition.Phase != domain.SessionInterfaceTransitionSourceStopping {
		t.Fatalf("phase = %q, want source_stopping", transition.Phase)
	}
}

func TestAcknowledgeInterfaceTransitionNoticePersistsAndIsIdempotent(t *testing.T) {
	t.Parallel()

	manager, store, _, _, _ := newTransitionManager(t, domain.SessionModeTUI)
	settledAt := time.Date(2026, 8, 13, 8, 0, 0, 0, time.UTC)
	store.transitions["transition-1"] = domain.SessionInterfaceTransition{
		ID: "transition-1", SessionID: "session-1",
		SourceMode: domain.SessionModeChat, TargetMode: domain.SessionModeTUI,
		Policy: domain.SessionInterfaceTransitionDrain,
		Phase:  domain.SessionInterfaceTransitionRecovery, ErrorCode: "DAEMON_RESTARTED",
		CreatedAt: settledAt.Add(-time.Minute), UpdatedAt: settledAt, CompletedAt: settledAt,
	}

	acknowledged, err := manager.AcknowledgeInterfaceTransitionNotice(
		context.Background(), "session-1", "transition-1",
	)
	if err != nil {
		t.Fatalf("acknowledge notice: %v", err)
	}
	if acknowledged.NoticeAcknowledgedAt.IsZero() {
		t.Fatal("notice acknowledgement was not persisted")
	}
	if !acknowledged.UpdatedAt.Equal(settledAt) {
		t.Fatalf("acknowledgement changed transition settlement time to %v", acknowledged.UpdatedAt)
	}

	again, err := manager.AcknowledgeInterfaceTransitionNotice(
		context.Background(), "session-1", "transition-1",
	)
	if err != nil {
		t.Fatalf("acknowledge notice again: %v", err)
	}
	if !again.NoticeAcknowledgedAt.Equal(acknowledged.NoticeAcknowledgedAt) {
		t.Fatalf("idempotent acknowledgement changed timestamp from %v to %v",
			acknowledged.NoticeAcknowledgedAt, again.NoticeAcknowledgedAt)
	}
}

func TestAcknowledgeInterfaceTransitionNoticeIsScopedToTerminalFailureNotice(t *testing.T) {
	t.Parallel()

	manager, store, _, _, _ := newTransitionManager(t, domain.SessionModeTUI)
	now := time.Now()
	store.transitions["transition-1"] = domain.SessionInterfaceTransition{
		ID: "transition-1", SessionID: "session-1",
		SourceMode: domain.SessionModeTUI, TargetMode: domain.SessionModeChat,
		Policy: domain.SessionInterfaceTransitionDrain,
		Phase:  domain.SessionInterfaceTransitionCompleted, CreatedAt: now, UpdatedAt: now,
	}

	if _, err := manager.AcknowledgeInterfaceTransitionNotice(
		context.Background(), "session-1", "transition-1",
	); !errors.Is(err, ErrInterfaceTransitionNoticeNotAcknowledgeable) {
		t.Fatalf("completed acknowledgement error = %v, want ErrInterfaceTransitionNoticeNotAcknowledgeable", err)
	}

	transition := store.transitions["transition-1"]
	transition.Phase = domain.SessionInterfaceTransitionFailed
	store.transitions["transition-1"] = transition
	if _, err := manager.AcknowledgeInterfaceTransitionNotice(
		context.Background(), "different-session", "transition-1",
	); !errors.Is(err, ErrInterfaceTransitionNotFound) {
		t.Fatalf("cross-session acknowledgement error = %v, want ErrInterfaceTransitionNotFound", err)
	}
}
