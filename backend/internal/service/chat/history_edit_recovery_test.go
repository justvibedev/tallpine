package chat_test

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/config"
	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/httpd"
	"tallpine.eu/tallpine/backend/internal/ports"
	chatsvc "tallpine.eu/tallpine/backend/internal/service/chat"
	"tallpine.eu/tallpine/backend/internal/storage/sqlite/store"
)

func TestEditMessageAmbiguousApproximateFailureRemainsNavigableAcrossRestart(t *testing.T) {
	t.Parallel()

	h, _, driver := newEditHarness(t, true)
	ctx := context.Background()
	completeTurn(t, h, "A", "provider-turn-1")
	h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool { return len(s.Messages) == 2 })
	second := completeTurn(t, h, "B", "provider-turn-2")
	h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool { return len(s.Messages) == 4 })

	driver.fresh.mu.Lock()
	driver.fresh.sendErr = errors.New("provider unavailable")
	driver.fresh.mu.Unlock()
	failed, err := h.svc.EditMessage(ctx, testSession, second, ports.ChatUserMessage{
		Text: "B edited", ClientMessageID: "edit-b-failed-replay", Origin: domain.MessageOriginHuman,
	})
	if err == nil {
		t.Fatal("EditMessage succeeded after approximate provider send failure")
	}
	if failed.Turn.ID == "" {
		t.Fatalf("failed edit has no durable turn: %+v", failed)
	}
	failedSnapshot, err := h.svc.Snapshot(ctx, testSession)
	if err != nil {
		t.Fatalf("Snapshot failed edit: %v", err)
	}
	requireMessageTexts(t, failedSnapshot.Messages, []string{"A", "reply to A", "B edited"})
	requireBranchPoint(t, failedSnapshot, failed.Turn.ID, failed.SourceBranchID, "")

	if err := h.svc.Stop(ctx, testSession); err != nil {
		t.Fatalf("Stop before restart: %v", err)
	}
	record, found, err := h.st.GetSession(ctx, testSession)
	if err != nil || !found {
		t.Fatalf("GetSession: found=%v err=%v", found, err)
	}
	restartDriver := fakeDriver{conv: newFakeConversation()}
	restartDriver.resume = func(cfg ports.ChatResumeConfig) (ports.ChatConversation, error) {
		resumed := newFakeConversation()
		resumed.providerConversationID = cfg.ProviderConversationID
		return resumed, nil
	}
	restarted := chatsvc.New(chatsvc.Options{
		Store: h.st, Sessions: h.st,
		Reader: chatsvc.SnapshotReaderFunc(func(ctx context.Context, conversationID string) (chatsvc.ConversationRows, error) {
			snapshot, loadErr := h.st.LoadConversationSnapshot(ctx, conversationID)
			if loadErr != nil {
				return chatsvc.ConversationRows{}, loadErr
			}
			return chatsvc.ConversationRows{
				Conversation: snapshot.Conversation, ActiveBranch: snapshot.ActiveBranch,
				Turns: snapshot.Turns, Messages: snapshot.Messages,
				Activities: snapshot.Activities, BranchPoints: snapshot.BranchPoints,
				BranchedFromEarlierMessage: snapshot.BranchedFromEarlierMessage,
			}, nil
		}),
		Drivers: fakeRegistry{driver: restartDriver}, Log: slog.New(slog.DiscardHandler),
		NewID: func() string { return "failed-edit-restart-id" },
		Now:   func() time.Time { return h.clock },
	})
	t.Cleanup(func() { _ = restarted.Stop(context.Background(), testSession) })
	if _, err := restarted.Start(ctx, chatsvc.StartConfig{
		SessionID: testSession, ProjectID: testProject, Kind: domain.KindWorker,
		Harness: domain.HarnessCodex, WorkspacePath: t.TempDir(),
		ProviderConversationID: record.Metadata.ProviderConversationID,
	}); err != nil {
		t.Fatalf("Start after failed edit: %v", err)
	}
	restartedSnapshot, err := restarted.Snapshot(ctx, testSession)
	if err != nil {
		t.Fatalf("Snapshot after restart: %v", err)
	}
	if restartedSnapshot.ActiveBranch.ID != failed.ActiveBranchID {
		t.Fatalf("active branch after restart = %q, want %q", restartedSnapshot.ActiveBranch.ID, failed.ActiveBranchID)
	}
	requireMessageTexts(t, restartedSnapshot.Messages, []string{"A", "reply to A", "B edited"})
	requireBranchPoint(t, restartedSnapshot, failed.Turn.ID, failed.SourceBranchID, "")
}

func TestReservedEditRecoversAfterControllerStopAndResume(t *testing.T) {
	t.Parallel()

	h, _, driver := newEditHarnessWithStore(t, false, func(st *store.Store) chatsvc.Store {
		return &loseEditReservationReplyStore{Store: st}
	})
	first := completeTurn(t, h, "original", "provider-turn-1")
	h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool { return len(s.Messages) == 2 })
	msg := ports.ChatUserMessage{Text: "replacement", ClientMessageID: "edit-stop-resume", Origin: domain.MessageOriginHuman}
	_, err := h.svc.EditMessage(context.Background(), testSession, first, msg)
	if !errors.Is(err, chatsvc.ErrEditDeliveryUncertain) {
		t.Fatalf("interrupted reservation = %v, want uncertain", err)
	}
	if driver.fresh.sendCallCount() != 0 {
		t.Fatal("replacement reached provider before interrupted reservation returned")
	}
	if err := h.svc.Stop(context.Background(), testSession); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.Start(context.Background(), chatsvc.StartConfig{
		SessionID: testSession, ProjectID: testProject, Harness: domain.HarnessCodex,
		WorkspacePath: t.TempDir(), ProviderConversationID: "thread-1",
	}); err != nil {
		t.Fatal(err)
	}
	result, err := h.svc.EditMessage(context.Background(), testSession, first, msg)
	if err != nil || result.Turn.ID == "" {
		t.Fatalf("retry after controller resume = %+v, %v; want one accepted replacement", result, err)
	}
	replay, err := h.svc.EditMessage(context.Background(), testSession, first, msg)
	if err != nil || replay != result || driver.fresh.sendCallCount() != 1 {
		t.Fatalf("receipt replay = %+v, %v; provider sends=%d", replay, err, driver.fresh.sendCallCount())
	}
}

func requireUncertainEditReplayAfterRestart(
	t *testing.T,
	h *harness,
	turnID string,
	msg ports.ChatUserMessage,
) {
	t.Helper()
	restarted, provider, driverCalls := restartEditServiceWithDriverCalls(t, h)
	startsBefore, resumesBefore := driverCalls.counts()
	_, err := restarted.EditMessage(context.Background(), testSession, turnID, msg)
	if !errors.Is(err, chatsvc.ErrEditDeliveryUncertain) {
		t.Fatalf("restart replay error = %v, want ErrEditDeliveryUncertain", err)
	}
	startsAfter, resumesAfter := driverCalls.counts()
	if startsAfter != startsBefore || resumesAfter != resumesBefore {
		t.Fatalf("restart replay reached driver: starts %d->%d resumes %d->%d",
			startsBefore, startsAfter, resumesBefore, resumesAfter)
	}
	if calls := provider.sendCallCount(); calls != 0 {
		t.Fatalf("restarted provider received %d sends for uncertain edit replay, want none", calls)
	}
}

func TestAcceptedEditReplaysBeforeAnchorLookupAndRejectsChangedPayload(t *testing.T) {
	t.Parallel()

	h, _, driver := newEditHarness(t, false)
	ctx := context.Background()
	first := completeTurn(t, h, "A", "provider-turn-1")
	h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool { return len(s.Messages) == 2 })
	msg := ports.ChatUserMessage{
		Text: "A edited", ClientMessageID: "edit-replay", Origin: domain.MessageOriginHuman,
	}

	original, err := h.svc.EditMessage(ctx, testSession, first, msg)
	if err != nil {
		t.Fatalf("first EditMessage: %v", err)
	}
	if err := h.svc.Stop(ctx, testSession); err != nil {
		t.Fatalf("stop controller before replay: %v", err)
	}
	replayed, err := h.svc.EditMessage(ctx, testSession, first, msg)
	if err != nil {
		t.Fatalf("replayed EditMessage: %v", err)
	}
	if replayed != original {
		t.Fatalf("replayed result = %+v, want original %+v", replayed, original)
	}
	if sent := driver.fresh.sentTexts(); len(sent) != 1 || sent[0] != "A edited" {
		t.Fatalf("provider sends after replay = %v, want one", sent)
	}

	_, err = h.svc.EditMessage(ctx, testSession, first, ports.ChatUserMessage{
		Text: "different edit", ClientMessageID: msg.ClientMessageID,
		Origin: domain.MessageOriginHuman,
	})
	if !errors.Is(err, chatsvc.ErrEditIdempotencyConflict) {
		t.Fatalf("changed edit error = %v, want ErrEditIdempotencyConflict", err)
	}
	if sent := driver.fresh.sentTexts(); len(sent) != 1 {
		t.Fatalf("changed payload reached provider; sends=%v", sent)
	}
}

func TestAmbiguousEditSendFailureStaysUncertainWithoutProviderRedispatch(t *testing.T) {
	t.Parallel()

	h, _, driver := newEditHarness(t, false)
	ctx := context.Background()
	first := completeTurn(t, h, "A", "provider-turn-1")
	h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool { return len(s.Messages) == 2 })
	driver.fresh.mu.Lock()
	driver.fresh.sendErr = errors.New("provider unavailable")
	driver.fresh.mu.Unlock()
	msg := ports.ChatUserMessage{
		Text: "A edited", ClientMessageID: "edit-rejected", Origin: domain.MessageOriginHuman,
	}

	failed, err := h.svc.EditMessage(ctx, testSession, first, msg)
	if !errors.Is(err, chatsvc.ErrEditDeliveryUncertain) {
		t.Fatalf("first EditMessage error = %v, want ErrEditDeliveryUncertain", err)
	}
	if failed.ActiveBranchID == "" {
		t.Fatalf("failed edit did not identify its selected branch: %+v", failed)
	}
	if calls := driver.fresh.sendCallCount(); calls != 1 {
		t.Fatalf("provider send calls after ambiguous failure = %d, want one", calls)
	}
	driver.fresh.mu.Lock()
	driver.fresh.sendErr = nil
	driver.fresh.mu.Unlock()
	_, retryErr := h.svc.EditMessage(ctx, testSession, first, msg)
	if !errors.Is(retryErr, chatsvc.ErrEditDeliveryUncertain) {
		t.Fatalf("same-controller replay error = %v, want ErrEditDeliveryUncertain", retryErr)
	}
	if calls := driver.fresh.sendCallCount(); calls != 1 {
		t.Fatalf("provider send calls after same-id replay = %d, want one", calls)
	}
	restarted, restartedProvider := restartEditService(t, h)
	_, retryErr = restarted.EditMessage(ctx, testSession, first, msg)
	if !errors.Is(retryErr, chatsvc.ErrEditDeliveryUncertain) {
		t.Fatalf("restart replay error = %v, want ErrEditDeliveryUncertain", retryErr)
	}
	if calls := restartedProvider.sendCallCount(); calls != 0 {
		t.Fatalf("restarted provider received %d sends for uncertain edit replay, want none", calls)
	}
}

func TestGenericEditBranchStartFailureStaysUncertainWithoutProviderRedispatch(t *testing.T) {
	t.Parallel()

	h, _, driver := newEditHarness(t, false)
	first := completeTurn(t, h, "A", "provider-turn-1")
	h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool { return len(s.Messages) == 2 })
	driver.mu.Lock()
	driver.startErr = errors.New("branch start transport failed")
	driver.mu.Unlock()
	msg := ports.ChatUserMessage{
		Text: "A edited", ClientMessageID: "edit-start-uncertain", Origin: domain.MessageOriginHuman,
	}

	_, err := h.svc.EditMessage(context.Background(), testSession, first, msg)
	if !errors.Is(err, chatsvc.ErrEditDeliveryUncertain) {
		t.Fatalf("first EditMessage error = %v, want ErrEditDeliveryUncertain", err)
	}
	driver.mu.Lock()
	startCalls := driver.startCalls
	resumeCalls := len(driver.resumeCalls)
	if resumeCalls != 1 || driver.resumeCalls[0].ProviderConversationID != "thread-1" {
		t.Fatalf("failed branch start must restore only the source controller: %+v", driver.resumeCalls)
	}
	driver.mu.Unlock()
	if startCalls != 2 || resumeCalls != 1 || driver.fresh.sendCallCount() != 0 {
		t.Fatalf("provider operations after branch start failure: starts=%d resumes=%d sends=%d",
			startCalls, resumeCalls, driver.fresh.sendCallCount())
	}
	_, err = h.svc.EditMessage(context.Background(), testSession, first, msg)
	if !errors.Is(err, chatsvc.ErrEditDeliveryUncertain) {
		t.Fatalf("same-controller replay error = %v, want ErrEditDeliveryUncertain", err)
	}
	driver.mu.Lock()
	startCalls = driver.startCalls
	resumeCalls = len(driver.resumeCalls)
	driver.mu.Unlock()
	if startCalls != 2 || resumeCalls != 1 || driver.fresh.sendCallCount() != 0 {
		t.Fatalf("same-id replay reached provider: starts=%d resumes=%d sends=%d",
			startCalls, resumeCalls, driver.fresh.sendCallCount())
	}
	requireUncertainEditReplayAfterRestart(t, h, first, msg)
}

func TestGenericEditBranchResumeFailureStaysUncertainWithoutProviderRedispatch(t *testing.T) {
	t.Parallel()

	h, source, driver := newEditHarness(t, false)
	completeTurn(t, h, "A", "provider-turn-1")
	h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool { return len(s.Messages) == 2 })
	second := completeTurn(t, h, "B", "provider-turn-2")
	h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool { return len(s.Messages) == 4 })
	driver.mu.Lock()
	driver.beforeResume = func(cfg ports.ChatResumeConfig) error {
		if cfg.ProviderConversationID == "thread-forked" {
			return errors.New("branch resume transport failed")
		}
		return nil
	}
	driver.mu.Unlock()
	msg := ports.ChatUserMessage{
		Text: "B edited", ClientMessageID: "edit-resume-uncertain", Origin: domain.MessageOriginHuman,
	}

	_, err := h.svc.EditMessage(context.Background(), testSession, second, msg)
	if !errors.Is(err, chatsvc.ErrEditDeliveryUncertain) {
		t.Fatalf("first EditMessage error = %v, want ErrEditDeliveryUncertain", err)
	}
	source.mu.Lock()
	forkCalls := len(source.forkAnchors)
	source.mu.Unlock()
	driver.mu.Lock()
	resumeCalls := len(driver.resumeCalls)
	if resumeCalls != 2 || driver.resumeCalls[0].ProviderConversationID != "thread-forked" || driver.resumeCalls[1].ProviderConversationID != "thread-1" {
		t.Fatalf("failed branch resume must restore the source controller: %+v", driver.resumeCalls)
	}
	driver.mu.Unlock()
	if forkCalls != 1 || resumeCalls != 2 {
		t.Fatalf("provider operations after branch resume failure: forks=%d resumes=%d", forkCalls, resumeCalls)
	}
	_, err = h.svc.EditMessage(context.Background(), testSession, second, msg)
	if !errors.Is(err, chatsvc.ErrEditDeliveryUncertain) {
		t.Fatalf("same-controller replay error = %v, want ErrEditDeliveryUncertain", err)
	}
	source.mu.Lock()
	forkCalls = len(source.forkAnchors)
	source.mu.Unlock()
	driver.mu.Lock()
	resumeCalls = len(driver.resumeCalls)
	driver.mu.Unlock()
	if forkCalls != 1 || resumeCalls != 2 {
		t.Fatalf("same-id replay reached provider: forks=%d resumes=%d", forkCalls, resumeCalls)
	}
	requireUncertainEditReplayAfterRestart(t, h, second, msg)
}

func TestGenericEditBindFailureStaysUncertainWithoutProviderRedispatch(t *testing.T) {
	t.Parallel()

	var faults *failEditOperationStore
	h, _, driver := newEditHarnessWithStore(t, false, func(st *store.Store) chatsvc.Store {
		faults = &failEditOperationStore{Store: st}
		return faults
	})
	first := completeTurn(t, h, "A", "provider-turn-1")
	h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool { return len(s.Messages) == 2 })
	faults.mu.Lock()
	faults.bindErr = errors.New("bind provider turn failed")
	faults.mu.Unlock()
	msg := ports.ChatUserMessage{
		Text: "A edited", ClientMessageID: "edit-bind-uncertain", Origin: domain.MessageOriginHuman,
	}

	_, err := h.svc.EditMessage(context.Background(), testSession, first, msg)
	if !errors.Is(err, chatsvc.ErrEditDeliveryUncertain) {
		t.Fatalf("first EditMessage error = %v, want ErrEditDeliveryUncertain", err)
	}
	faults.mu.Lock()
	bindFailures := faults.bindFailures
	faults.mu.Unlock()
	if bindFailures != 1 || driver.fresh.sendCallCount() != 1 {
		t.Fatalf("provider operations after bind failure: binds=%d sends=%d",
			bindFailures, driver.fresh.sendCallCount())
	}
	_, err = h.svc.EditMessage(context.Background(), testSession, first, msg)
	if !errors.Is(err, chatsvc.ErrEditDeliveryUncertain) {
		t.Fatalf("same-controller replay error = %v, want ErrEditDeliveryUncertain", err)
	}
	faults.mu.Lock()
	bindFailures = faults.bindFailures
	faults.mu.Unlock()
	if bindFailures != 1 || driver.fresh.sendCallCount() != 1 {
		t.Fatalf("same-id replay repeated ambiguous bind/send: binds=%d sends=%d",
			bindFailures, driver.fresh.sendCallCount())
	}
	requireUncertainEditReplayAfterRestart(t, h, first, msg)
}

func TestGenericEditBranchInstallationFailureStaysUncertainWithoutProviderRedispatch(t *testing.T) {
	t.Parallel()

	var faults *failEditOperationStore
	h, _, driver := newEditHarnessWithStore(t, false, func(st *store.Store) chatsvc.Store {
		faults = &failEditOperationStore{Store: st}
		return faults
	})
	first := completeTurn(t, h, "A", "provider-turn-1")
	h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool { return len(s.Messages) == 2 })
	faults.mu.Lock()
	faults.branchInstallErr = errors.New("install branch failed")
	faults.mu.Unlock()
	msg := ports.ChatUserMessage{
		Text: "A edited", ClientMessageID: "edit-install-uncertain", Origin: domain.MessageOriginHuman,
	}

	_, err := h.svc.EditMessage(context.Background(), testSession, first, msg)
	if !errors.Is(err, chatsvc.ErrEditDeliveryUncertain) {
		t.Fatalf("first EditMessage error = %v, want ErrEditDeliveryUncertain", err)
	}
	faults.mu.Lock()
	installFailures := faults.branchInstallFailures
	faults.mu.Unlock()
	driver.mu.Lock()
	startCalls := driver.startCalls
	driver.mu.Unlock()
	if installFailures != 1 || startCalls != 2 || driver.fresh.sendCallCount() != 0 {
		t.Fatalf("provider operations after branch installation failure: installs=%d starts=%d sends=%d",
			installFailures, startCalls, driver.fresh.sendCallCount())
	}
	_, err = h.svc.EditMessage(context.Background(), testSession, first, msg)
	if !errors.Is(err, chatsvc.ErrEditDeliveryUncertain) {
		t.Fatalf("same-controller replay error = %v, want ErrEditDeliveryUncertain", err)
	}
	faults.mu.Lock()
	installFailures = faults.branchInstallFailures
	faults.mu.Unlock()
	driver.mu.Lock()
	startCalls = driver.startCalls
	driver.mu.Unlock()
	if installFailures != 1 || startCalls != 2 || driver.fresh.sendCallCount() != 0 {
		t.Fatalf("same-id replay repeated branch installation: installs=%d starts=%d sends=%d",
			installFailures, startCalls, driver.fresh.sendCallCount())
	}
	requireUncertainEditReplayAfterRestart(t, h, first, msg)
}

func TestTypedProviderEditRefusalDurablyReplaysWithoutProviderRedispatch(t *testing.T) {
	t.Parallel()

	h, _, driver := newEditHarness(t, false)
	ctx := context.Background()
	first := completeTurn(t, h, "A", "provider-turn-1")
	h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool { return len(s.Messages) == 2 })
	driver.fresh.mu.Lock()
	driver.fresh.sendErr = refusedError{msg: "provider declined the replacement"}
	driver.fresh.mu.Unlock()
	msg := ports.ChatUserMessage{
		Text: "A edited", ClientMessageID: "edit-provider-refused", Origin: domain.MessageOriginHuman,
	}

	_, err := h.svc.EditMessage(ctx, testSession, first, msg)
	if !errors.Is(err, chatsvc.ErrProviderRefused) {
		t.Fatalf("first EditMessage error = %v, want ErrProviderRefused", err)
	}
	if calls := driver.fresh.sendCallCount(); calls != 1 {
		t.Fatalf("provider send calls after refusal = %d, want one", calls)
	}
	driver.fresh.mu.Lock()
	driver.fresh.sendErr = nil
	driver.fresh.mu.Unlock()
	_, err = h.svc.EditMessage(ctx, testSession, first, msg)
	if !errors.Is(err, chatsvc.ErrProviderRefused) {
		t.Fatalf("same-controller replay error = %v, want ErrProviderRefused", err)
	}
	if calls := driver.fresh.sendCallCount(); calls != 1 {
		t.Fatalf("provider send calls after refusal replay = %d, want one", calls)
	}

	restarted, restartedProvider := restartEditService(t, h)
	_, err = restarted.EditMessage(ctx, testSession, first, msg)
	if !errors.Is(err, chatsvc.ErrProviderRefused) {
		t.Fatalf("restart replay error = %v, want ErrProviderRefused", err)
	}
	if calls := restartedProvider.sendCallCount(); calls != 0 {
		t.Fatalf("restarted provider received %d sends for refused edit replay, want none", calls)
	}
}

func TestAcceptedEditReplaysAfterControllerRestartWithoutProviderRedispatch(t *testing.T) {
	t.Parallel()

	h, _, driver := newEditHarness(t, false)
	first := completeTurn(t, h, "A", "provider-turn-1")
	h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool { return len(s.Messages) == 2 })
	msg := ports.ChatUserMessage{
		Text: "A edited", ClientMessageID: "edit-restart", Origin: domain.MessageOriginHuman,
	}
	original, err := h.svc.EditMessage(context.Background(), testSession, first, msg)
	if err != nil {
		t.Fatalf("first EditMessage: %v", err)
	}
	if sent := driver.fresh.sentTexts(); len(sent) != 1 {
		t.Fatalf("original provider sends = %v, want one", sent)
	}

	restarted, restartedProvider := restartEditService(t, h)
	replayed, err := restarted.EditMessage(context.Background(), testSession, first, msg)
	if err != nil {
		t.Fatalf("EditMessage after restart: %v", err)
	}
	if replayed != original {
		t.Fatalf("restart replay = %+v, want %+v", replayed, original)
	}
	if sent := restartedProvider.sentTexts(); len(sent) != 0 {
		t.Fatalf("restarted provider received edit replay: %v", sent)
	}
}

func TestEditCompletionGapStaysUncertainAcrossRetryAndControllerRestart(t *testing.T) {
	t.Parallel()

	var flaky *failEditCompletionStore
	h, _, driver := newEditHarnessWithStore(t, false, func(st *store.Store) chatsvc.Store {
		flaky = &failEditCompletionStore{Store: st}
		return flaky
	})
	first := completeTurn(t, h, "A", "provider-turn-1")
	h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool { return len(s.Messages) == 2 })
	msg := ports.ChatUserMessage{
		Text: "A edited", ClientMessageID: "edit-uncertain", Origin: domain.MessageOriginHuman,
	}

	_, err := h.svc.EditMessage(context.Background(), testSession, first, msg)
	if !errors.Is(err, chatsvc.ErrEditDeliveryUncertain) {
		t.Fatalf("completion gap error = %v, want ErrEditDeliveryUncertain", err)
	}
	_, err = h.svc.EditMessage(context.Background(), testSession, first, msg)
	if !errors.Is(err, chatsvc.ErrEditDeliveryUncertain) {
		t.Fatalf("same-controller retry error = %v, want ErrEditDeliveryUncertain", err)
	}
	if sent := driver.fresh.sentTexts(); len(sent) != 1 {
		t.Fatalf("provider received %d sends after uncertain retry, want one", len(sent))
	}

	restarted, restartedProvider := restartEditService(t, h)
	_, err = restarted.EditMessage(context.Background(), testSession, first, msg)
	if !errors.Is(err, chatsvc.ErrEditDeliveryUncertain) {
		t.Fatalf("restart retry error = %v, want ErrEditDeliveryUncertain", err)
	}
	if sent := restartedProvider.sentTexts(); len(sent) != 0 {
		t.Fatalf("restarted provider received uncertain edit replay: %v", sent)
	}
}

func TestCompletedEditRepairsReceiptAfterControllerRestart(t *testing.T) {
	t.Parallel()

	h, _, driver := newEditHarnessWithStore(t, false, func(st *store.Store) chatsvc.Store {
		return &failEditCompletionStore{Store: st}
	})
	first := completeTurn(t, h, "original", "provider-turn-1")
	h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool { return len(s.Messages) == 2 })
	msg := ports.ChatUserMessage{Text: "replacement", ClientMessageID: "edit-completion-recovery", Origin: domain.MessageOriginHuman}
	result, err := h.svc.EditMessage(context.Background(), testSession, first, msg)
	if !errors.Is(err, chatsvc.ErrEditDeliveryUncertain) {
		t.Fatalf("lost completion = %v", err)
	}
	driver.fresh.emit(ports.ChatEvent{Kind: ports.ChatEventTurnCompleted,
		ProviderTurnID: result.Turn.ProviderTurnID, TurnState: domain.TurnStateCompleted})
	h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool {
		for _, turn := range s.Turns {
			if turn.ID == result.Turn.ID {
				return turn.State == domain.TurnStateCompleted
			}
		}
		return false
	})
	restarted, provider := restartEditService(t, h)
	recovered, err := restarted.EditMessage(context.Background(), testSession, first, msg)
	if err != nil || recovered.Turn.ID != result.Turn.ID || recovered.ActiveBranchID != result.ActiveBranchID {
		t.Fatalf("completed edit recovery = %+v, %v; want original turn %s", recovered, err, result.Turn.ID)
	}
	if driver.fresh.sendCallCount() != 1 || provider.sendCallCount() != 0 {
		t.Fatal("receipt recovery dispatched a second replacement")
	}
}

func TestMissingEditTurnReplaysOriginalHTTPStatusAfterRestart(t *testing.T) {
	t.Parallel()

	h, _, _ := newEditHarness(t, false)
	check := func(svc *chatsvc.Service) {
		t.Helper()
		router := httpd.NewRouterWithControl(config.Config{}, slog.New(slog.DiscardHandler), nil,
			httpd.APIDeps{ConversationsDeps: httpd.ConversationsDeps{Conversations: svc}}, httpd.ControlDeps{})
		request := httptest.NewRequest(http.MethodPost,
			"http://127.0.0.1:3101/api/v1/sessions/"+string(testSession)+"/conversation/turns/missing/edit",
			strings.NewReader(`{"text":"replacement","clientMessageId":"missing-turn-replay"}`))
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		router.ServeHTTP(response, request)
		if response.Code != http.StatusNotFound || !strings.Contains(response.Body.String(), `"code":"CHAT_EDIT_TURN_INVALID"`) {
			t.Errorf("missing edit response = %d %s, want 404 CHAT_EDIT_TURN_INVALID", response.Code, response.Body.String())
		}
	}
	check(h.svc)
	check(h.svc)
	restarted, provider := restartEditService(t, h)
	check(restarted)
	if calls := provider.sendCallCount(); calls != 0 {
		t.Fatalf("missing edit dispatched %d provider requests", calls)
	}
}
