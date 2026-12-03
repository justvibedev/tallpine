package chat_test

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
	chatsvc "tallpine.eu/tallpine/backend/internal/service/chat"
	"tallpine.eu/tallpine/backend/internal/storage/sqlite/store"
)

func TestActivateBranchKeepsCapturedSourceIntakeFencedUntilClose(t *testing.T) {
	t.Parallel()

	h, _, driver := newEditHarness(t, false)
	ctx := context.Background()
	completeTurn(t, h, "A", "provider-turn-1")
	h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool { return len(s.Messages) == 2 })
	second := completeTurn(t, h, "B", "provider-turn-2")
	h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool { return len(s.Messages) == 4 })
	result, err := h.svc.EditMessage(ctx, testSession, second, ports.ChatUserMessage{
		Text: "B edited", Origin: domain.MessageOriginHuman,
	})
	if err != nil {
		t.Fatalf("EditMessage: %v", err)
	}

	captured, err := h.svc.Controller(testSession)
	if err != nil {
		t.Fatalf("Controller before activation: %v", err)
	}
	driver.mu.Lock()
	active := driver.resumed["thread-forked"]
	driver.mu.Unlock()
	active.emit(
		ports.ChatEvent{Kind: ports.ChatEventTurnStarted, ProviderTurnID: "provider-turn-201"},
		ports.ChatEvent{
			Kind: ports.ChatEventMessageCompleted, ProviderTurnID: "provider-turn-201",
			ProviderItemID: "edited-answer", Text: "edited answer",
		},
		ports.ChatEvent{
			Kind: ports.ChatEventTurnCompleted, ProviderTurnID: "provider-turn-201",
			TurnState: domain.TurnStateCompleted,
		},
	)
	h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool {
		return turnStateByText(t, s)["B edited"] == domain.TurnStateCompleted
	})
	closeStarted := make(chan struct{})
	closeRelease := make(chan struct{})
	active.mu.Lock()
	active.closeStarted = closeStarted
	active.closeEventsRelease = closeRelease
	active.mu.Unlock()

	activateDone := make(chan error, 1)
	go func() {
		_, activateErr := h.svc.ActivateBranch(ctx, testSession, result.SourceBranchID)
		activateDone <- activateErr
	}()
	select {
	case <-closeStarted:
	case err := <-activateDone:
		close(closeRelease)
		t.Fatalf("ActivateBranch returned before source close: %v", err)
	case <-time.After(3 * time.Second):
		close(closeRelease)
		t.Fatal("source close did not start after branch registry swap")
	}
	_, sendErr := captured.Send(ctx, ports.ChatUserMessage{
		Text: "stale captured send", ClientMessageID: "stale-captured-send",
		Origin: domain.MessageOriginHuman,
	})
	close(closeRelease)
	if !errors.Is(sendErr, chatsvc.ErrControllerHandoff) {
		t.Fatalf("captured source send = %v, want ErrControllerHandoff", sendErr)
	}
	if err := <-activateDone; err != nil {
		t.Fatalf("ActivateBranch: %v", err)
	}
}

func TestActivateBranchResumesWithoutSending(t *testing.T) {
	t.Parallel()

	h, _, driver := newEditHarness(t, false)
	first := completeTurn(t, h, "A", "provider-turn-1")
	h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool { return len(s.Messages) == 2 })
	result, err := h.svc.EditMessage(context.Background(), testSession, first, ports.ChatUserMessage{
		Text: "A edited", ClientMessageID: "edit-a", Origin: domain.MessageOriginHuman,
	})
	if err != nil {
		t.Fatalf("EditMessage: %v", err)
	}
	driver.fresh.emit(
		ports.ChatEvent{Kind: ports.ChatEventTurnStarted, ProviderTurnID: "provider-turn-101"},
		ports.ChatEvent{Kind: ports.ChatEventTurnCompleted, ProviderTurnID: "provider-turn-101", TurnState: domain.TurnStateCompleted},
	)
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		controller, controllerErr := h.svc.Controller(testSession)
		if controllerErr == nil && controller.State() == ports.ChatControllerReady {
			snapshot, snapshotErr := h.st.LoadConversationSnapshot(context.Background(), h.ctrl.ConversationID())
			if snapshotErr == nil && len(snapshot.Turns) == 1 && snapshot.Turns[0].State.Terminal() {
				break
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	active, err := h.svc.ActivateBranch(context.Background(), testSession, result.SourceBranchID)
	if err != nil {
		t.Fatalf("ActivateBranch: %v", err)
	}
	if active != result.SourceBranchID {
		t.Fatalf("active branch = %q, want %q", active, result.SourceBranchID)
	}
	driver.mu.Lock()
	root := driver.resumed["thread-1"]
	driver.mu.Unlock()
	if sent := root.sentTexts(); len(sent) != 0 {
		t.Fatalf("branch activation sent messages: %v", sent)
	}
}

func TestActivateBranchResumeFailureKeepsCurrentControllerActive(t *testing.T) {
	t.Parallel()

	h, _, driver := newEditHarness(t, false)
	ctx := context.Background()
	first := completeTurn(t, h, "A", "provider-turn-1")
	h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool { return len(s.Messages) == 2 })
	edited, err := h.svc.EditMessage(ctx, testSession, first, ports.ChatUserMessage{
		Text: "A edited", ClientMessageID: "edit-a-resume-failure", Origin: domain.MessageOriginHuman,
	})
	if err != nil {
		t.Fatalf("EditMessage: %v", err)
	}
	driver.fresh.emit(
		ports.ChatEvent{Kind: ports.ChatEventTurnStarted, ProviderTurnID: "provider-turn-101"},
		ports.ChatEvent{Kind: ports.ChatEventTurnCompleted, ProviderTurnID: "provider-turn-101", TurnState: domain.TurnStateCompleted},
	)
	h.awaitSnapshot(t, func(snapshot store.ConversationSnapshot) bool {
		for _, turn := range snapshot.Turns {
			if turn.ID == edited.Turn.ID {
				return turn.State.Terminal()
			}
		}
		return false
	})
	current, err := h.svc.Controller(testSession)
	if err != nil {
		t.Fatalf("Controller before activation: %v", err)
	}
	driver.mu.Lock()
	failedTargetResume := false
	recovered := newFakeConversation()
	recovered.providerConversationID = current.ProviderConversationID()
	recovered.turnSeq = 400
	driver.resumed[current.ProviderConversationID()] = recovered
	driver.beforeResume = func(cfg ports.ChatResumeConfig) error {
		if cfg.ProviderConversationID == "thread-1" && !failedTargetResume {
			failedTargetResume = true
			return errors.New("target resume failed")
		}
		return nil
	}
	driver.mu.Unlock()
	if _, err := h.svc.ActivateBranch(ctx, testSession, edited.SourceBranchID); err == nil {
		t.Fatal("ActivateBranch succeeded after target resume failure")
	}
	after, err := h.svc.Controller(testSession)
	afterProviderID := ""
	if after != nil {
		afterProviderID = after.ProviderConversationID()
	}
	if err != nil || after == current || afterProviderID != current.ProviderConversationID() {
		t.Fatalf("controller after resume failure = %p (%q), want recovered replacement for %p (%q), err=%v",
			after, afterProviderID, current, current.ProviderConversationID(), err)
	}
	conversation, err := h.st.ConversationForSession(ctx, testSession)
	if err != nil || conversation.ActiveBranchID != edited.ActiveBranchID {
		t.Fatalf("durable branch after resume failure = %q, want %q, err=%v",
			conversation.ActiveBranchID, edited.ActiveBranchID, err)
	}
	if _, err := h.svc.Send(ctx, testSession, ports.ChatUserMessage{
		Text: "continue edited branch", ClientMessageID: "continue-after-resume-failure", Origin: domain.MessageOriginHuman,
	}); err != nil {
		t.Fatalf("Send on retained controller: %v", err)
	}
}

func TestActivateBranchSwitchesBetweenCompatibleApproximateProviderScopes(t *testing.T) {
	t.Parallel()

	h, _, driver := newEditHarness(t, true)
	ctx := context.Background()
	completeTurn(t, h, "A", "provider-turn-1")
	h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool { return len(s.Messages) == 2 })
	second := completeTurn(t, h, "B", "provider-turn-2")
	h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool { return len(s.Messages) == 4 })

	edited, err := h.svc.EditMessage(ctx, testSession, second, ports.ChatUserMessage{
		Text: "B edited", ClientMessageID: "edit-b", Origin: domain.MessageOriginHuman,
	})
	if err != nil {
		t.Fatalf("EditMessage: %v", err)
	}
	driver.fresh.emit(
		ports.ChatEvent{Kind: ports.ChatEventTurnStarted, ProviderTurnID: "provider-turn-101"},
		ports.ChatEvent{Kind: ports.ChatEventTurnCompleted, ProviderTurnID: "provider-turn-101", TurnState: domain.TurnStateCompleted},
	)
	h.awaitSnapshot(t, func(snapshot store.ConversationSnapshot) bool {
		for _, turn := range snapshot.Turns {
			if turn.ID == edited.Turn.ID {
				return turn.State.Terminal()
			}
		}
		return false
	})

	if _, err := h.svc.ActivateBranch(ctx, testSession, edited.SourceBranchID); err != nil {
		t.Fatalf("activate original branch: %v", err)
	}
	originalSnapshot, err := h.svc.Snapshot(ctx, testSession)
	if err != nil {
		t.Fatalf("Snapshot original branch: %v", err)
	}
	requireBranchPoint(t, originalSnapshot, second, "", edited.ActiveBranchID)
	resumedEdit := newFakeConversation()
	resumedEdit.providerConversationID = "thread-fresh"
	driver.mu.Lock()
	driver.resumed["thread-fresh"] = resumedEdit
	driver.mu.Unlock()
	if _, err := h.svc.ActivateBranch(ctx, testSession, edited.ActiveBranchID); err != nil {
		t.Fatalf("reactivate edited branch: %v", err)
	}
	editedSnapshot, err := h.svc.Snapshot(ctx, testSession)
	if err != nil {
		t.Fatalf("Snapshot edited branch: %v", err)
	}
	requireBranchPoint(t, editedSnapshot, edited.Turn.ID, edited.SourceBranchID, "")
	resumedOriginal := newFakeConversation()
	resumedOriginal.providerConversationID = "thread-1"
	driver.mu.Lock()
	driver.resumed["thread-1"] = resumedOriginal
	driver.mu.Unlock()
	if _, err := h.svc.ActivateBranch(ctx, testSession, edited.SourceBranchID); err != nil {
		t.Fatalf("reactivate original branch: %v", err)
	}
	originalSnapshot, err = h.svc.Snapshot(ctx, testSession)
	if err != nil {
		t.Fatalf("Snapshot original branch again: %v", err)
	}
	requireBranchPoint(t, originalSnapshot, second, "", edited.ActiveBranchID)
	resumedEditAgain := newFakeConversation()
	resumedEditAgain.providerConversationID = "thread-fresh"
	driver.mu.Lock()
	driver.resumed["thread-fresh"] = resumedEditAgain
	driver.mu.Unlock()
	if active, err := h.svc.ActivateBranch(ctx, testSession, edited.ActiveBranchID); err != nil {
		t.Fatalf("reactivate edited branch again: %v", err)
	} else if active != edited.ActiveBranchID {
		t.Fatalf("active branch = %q, want %q", active, edited.ActiveBranchID)
	}
	editedSnapshot, err = h.svc.Snapshot(ctx, testSession)
	if err != nil {
		t.Fatalf("Snapshot edited branch again: %v", err)
	}
	requireBranchPoint(t, editedSnapshot, edited.Turn.ID, edited.SourceBranchID, "")
}

func TestApproximateBranchScopePersistsAcrossServiceRestartAndSwitching(t *testing.T) {
	t.Parallel()

	h, _, driver := newEditHarness(t, true)
	ctx := context.Background()
	completeTurn(t, h, "A", "provider-turn-1")
	h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool { return len(s.Messages) == 2 })
	second := completeTurn(t, h, "B", "provider-turn-2")
	h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool { return len(s.Messages) == 4 })
	edited, err := h.svc.EditMessage(ctx, testSession, second, ports.ChatUserMessage{
		Text: "B edited", ClientMessageID: "edit-b-restart", Origin: domain.MessageOriginHuman,
	})
	if err != nil {
		t.Fatalf("EditMessage: %v", err)
	}
	driver.fresh.emit(
		ports.ChatEvent{Kind: ports.ChatEventTurnStarted, ProviderTurnID: "provider-turn-101"},
		ports.ChatEvent{Kind: ports.ChatEventTurnCompleted, ProviderTurnID: "provider-turn-101", TurnState: domain.TurnStateCompleted},
	)
	h.awaitSnapshot(t, func(snapshot store.ConversationSnapshot) bool {
		for _, turn := range snapshot.Turns {
			if turn.ID == edited.Turn.ID {
				return turn.State.Terminal()
			}
		}
		return false
	})
	activeBranch, err := h.st.ConversationBranch(ctx, h.ctrl.ConversationID(), edited.ActiveBranchID)
	if err != nil {
		t.Fatalf("ConversationBranch: %v", err)
	}
	if activeBranch.ProviderScopeID == "" {
		t.Fatal("approximate branch has no durable provider scope")
	}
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
	nextID := 0
	restarted := chatsvc.New(chatsvc.Options{
		Store: h.st, Sessions: h.st,
		Reader: chatsvc.SnapshotReaderFunc(func(ctx context.Context, conversationID string) (chatsvc.ConversationRows, error) {
			snapshot, err := h.st.LoadConversationSnapshot(ctx, conversationID)
			if err != nil {
				return chatsvc.ConversationRows{}, err
			}
			return chatsvc.ConversationRows{
				Conversation: snapshot.Conversation, ActiveBranch: snapshot.ActiveBranch,
				Turns: snapshot.Turns, Messages: snapshot.Messages,
				Activities: snapshot.Activities, BranchPoints: snapshot.BranchPoints,
				BranchedFromEarlierMessage: snapshot.BranchedFromEarlierMessage,
			}, nil
		}),
		Drivers: fakeRegistry{driver: restartDriver}, Log: slog.New(slog.DiscardHandler),
		NewID: func() string {
			nextID++
			return fmt.Sprintf("restart-edit-id-%d", nextID)
		},
		Now: func() time.Time { return h.clock },
	})
	t.Cleanup(func() { _ = restarted.Stop(context.Background(), testSession) })
	if _, err := restarted.Start(ctx, chatsvc.StartConfig{
		SessionID: testSession, ProjectID: testProject, Kind: domain.KindWorker,
		Harness: domain.HarnessCodex, WorkspacePath: t.TempDir(),
		ProviderConversationID: record.Metadata.ProviderConversationID,
	}); err != nil {
		t.Fatalf("Start after restart: %v", err)
	}
	restartedSnapshot, err := restarted.Snapshot(ctx, testSession)
	if err != nil {
		t.Fatalf("Snapshot after restart: %v", err)
	}
	if restartedSnapshot.ActiveBranch.ID != edited.ActiveBranchID ||
		restartedSnapshot.ActiveBranch.ProviderScopeID != activeBranch.ProviderScopeID {
		t.Fatalf("active branch after restart = %+v, want id=%q scope=%q",
			restartedSnapshot.ActiveBranch, edited.ActiveBranchID, activeBranch.ProviderScopeID)
	}
	if _, err := restarted.ActivateBranch(ctx, testSession, edited.SourceBranchID); err != nil {
		t.Fatalf("activate source after restart: %v", err)
	}
	if active, err := restarted.ActivateBranch(ctx, testSession, edited.ActiveBranchID); err != nil {
		t.Fatalf("reactivate edit after restart: %v", err)
	} else if active != edited.ActiveBranchID {
		t.Fatalf("active branch = %q, want %q", active, edited.ActiveBranchID)
	}
}

func TestProviderBoundaryRejectsSourceProviderBranchAndEdit(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	st := openStore(t)
	now := time.Date(2026, 8, 18, 14, 0, 0, 0, time.UTC)
	record, found, err := st.GetSession(ctx, testSession)
	if err != nil || !found {
		t.Fatalf("GetSession: found=%v err=%v", found, err)
	}
	record.Metadata.ProviderConversationID = "source-provider-thread"
	record.Metadata.ControllerGeneration = "source-generation"
	if err := st.UpdateSession(ctx, record); err != nil {
		t.Fatalf("seed source controller identity: %v", err)
	}
	conversation, err := st.CreateConversation(ctx, "provider-boundary-conversation",
		domain.ConversationScopeProject, testProject, testSession, now)
	if err != nil {
		t.Fatalf("CreateConversation: %v", err)
	}
	created, err := st.AppendUserMessage(ctx, conversation.ID, testSession, "source-generation",
		domain.ConversationMessage{
			ID: "source-message", Origin: domain.MessageOriginHuman, Text: "source task",
			ClientMessageID: "source-client-message",
		}, "source-turn", now)
	if err != nil || !created {
		t.Fatalf("AppendUserMessage: created=%v err=%v", created, err)
	}
	if err := st.BindTurnToProvider(ctx, "source-turn", "source-provider-turn", now); err != nil {
		t.Fatalf("BindTurnToProvider: %v", err)
	}
	conversation, err = st.ConversationForSession(ctx, testSession)
	if err != nil {
		t.Fatalf("reload source conversation: %v", err)
	}
	target := newHistoryRecorder()
	target.providerConversationID = "target-provider-thread"
	startCalls := 0
	resumeCalls := 0
	driver := fakeDriver{conv: target}
	driver.start = func(ports.ChatStartConfig) (ports.ChatConversation, error) {
		startCalls++
		if startCalls == 1 {
			return target, nil
		}
		return nil, errors.New("source-provider edit reached target driver")
	}
	driver.resume = func(ports.ChatResumeConfig) (ports.ChatConversation, error) {
		resumeCalls++
		return nil, errors.New("source-provider branch reached target driver")
	}
	nextID := 0
	svc := chatsvc.New(chatsvc.Options{
		Store: st, Sessions: st,
		Drivers: fakeRegistry{driver: driver},
		Log:     slog.New(slog.DiscardHandler),
		NewID: func() string {
			nextID++
			return fmt.Sprintf("provider-boundary-%d", nextID)
		},
		Now: func() time.Time { return now.Add(time.Minute) },
	})
	t.Cleanup(func() { _ = svc.Stop(context.Background(), testSession) })

	_, err = svc.Start(ctx, chatsvc.StartConfig{
		SessionID: testSession, ProjectID: testProject, Kind: domain.KindOrchestrator,
		Harness: domain.HarnessCodex, WorkspacePath: t.TempDir(),
		ProviderScopeID: "target-provider-boundary", ControllerGeneration: "target-generation",
		ControllerReady: func(started chatsvc.StartResult) (chatsvc.ControllerCommit, error) {
			if err := st.CreateAndActivateConversationBranch(ctx, testSession, domain.ConversationBranch{
				ID: "target-provider-boundary", ConversationID: conversation.ID, SessionID: testSession,
				ProviderConversationID: started.ProviderConversationID,
				ParentBranchID:         conversation.ActiveBranchID, ForkAfterSequence: conversation.LatestSequence,
				CreatedAt: now.Add(time.Minute),
			}, started.ControllerGeneration, now.Add(time.Minute)); err != nil {
				return chatsvc.ControllerCommit{}, err
			}
			committed := started.Conversation
			committed.ActiveBranchID = "target-provider-boundary"
			committed.UpdatedAt = now.Add(time.Minute)
			return chatsvc.ControllerCommit{Conversation: committed}, nil
		},
	})
	if err != nil {
		t.Fatalf("Start target controller: %v", err)
	}

	if _, err := svc.EditMessage(ctx, testSession, "source-turn", ports.ChatUserMessage{
		Text: "rewrite source task", Origin: domain.MessageOriginHuman,
	}); !errors.Is(err, chatsvc.ErrEditTurnInvalid) {
		t.Fatalf("source-provider edit error = %v, want ErrEditTurnInvalid", err)
	}
	if startCalls != 1 {
		t.Fatalf("driver starts = %d, want source-provider edit rejected before target driver", startCalls)
	}
	if _, err := svc.Rollback(ctx, testSession, "source-turn"); !errors.Is(err, chatsvc.ErrTurnProviderMismatch) {
		t.Fatalf("source-provider rollback error = %v, want ErrTurnProviderMismatch", err)
	}
	target.mu.Lock()
	rollbackCalls := append([]string(nil), target.rolledBack...)
	target.mu.Unlock()
	if len(rollbackCalls) != 0 {
		t.Fatalf("target provider rollback calls = %v, want source turn rejected before target driver", rollbackCalls)
	}

	if _, err := svc.ActivateBranch(ctx, testSession, conversation.ActiveBranchID); !errors.Is(err, chatsvc.ErrBranchProviderMismatch) {
		t.Fatalf("source-provider branch activation error = %v, want ErrBranchProviderMismatch", err)
	}
	if resumeCalls != 0 {
		t.Fatalf("driver resumes = %d, want source-provider branch rejected before target driver", resumeCalls)
	}
}
