package chat_test

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
	chatsvc "tallpine.eu/tallpine/backend/internal/service/chat"
	"tallpine.eu/tallpine/backend/internal/storage/sqlite/store"
)

func newEditHarnessWithControllerEnv(
	t *testing.T,
	supportsPromptReplay bool,
	prepare func(context.Context, domain.SessionControllerOwner, domain.AgentHarness) (map[string]string, error),
) (*harness, *historyRecorder, *editDriverState) {
	return newEditHarnessWithOptions(t, supportsPromptReplay,
		func(st *store.Store) chatsvc.Store { return st },
		func(reader chatsvc.SnapshotReader) chatsvc.SnapshotReader { return reader }, prepare)
}

func TestEditAndBranchActivationRotateControllerCredentialsAfterStoppingSource(t *testing.T) {
	t.Parallel()

	var mu sync.Mutex
	prepareCalls := 0
	var expectedStopped *chatsvc.Controller
	prepare := func(_ context.Context, _ domain.SessionControllerOwner, _ domain.AgentHarness) (map[string]string, error) {
		mu.Lock()
		defer mu.Unlock()
		prepareCalls++
		if expectedStopped != nil && expectedStopped.State() != ports.ChatControllerStopped {
			t.Fatalf("credential rotation %d ran while source state was %q", prepareCalls, expectedStopped.State())
		}
		return map[string]string{
			"TALLPINE_EDIT_TEST":          "yes",
			"TALLPINE_BROWSER_CAPABILITY": fmt.Sprintf("token-%d", prepareCalls),
		}, nil
	}
	h, _, driver := newEditHarnessWithControllerEnv(t, true, prepare)
	ctx := context.Background()
	first := completeTurn(t, h, "A", "provider-turn-1")
	h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool { return len(s.Messages) == 2 })

	mu.Lock()
	expectedStopped = h.ctrl
	mu.Unlock()
	edited, err := h.svc.EditMessage(ctx, testSession, first, ports.ChatUserMessage{
		Text: "A edited", ClientMessageID: "credential-edit", Origin: domain.MessageOriginHuman,
	})
	if err != nil {
		t.Fatalf("EditMessage: %v", err)
	}
	driver.mu.Lock()
	if got := driver.startConfigs[len(driver.startConfigs)-1].Env["TALLPINE_BROWSER_CAPABILITY"]; got != "token-2" {
		driver.mu.Unlock()
		t.Fatalf("edited controller capability = %q, want token-2", got)
	}
	driver.mu.Unlock()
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
		t.Fatalf("Controller after edit: %v", err)
	}
	mu.Lock()
	expectedStopped = current
	mu.Unlock()
	if _, err := h.svc.ActivateBranch(ctx, testSession, edited.SourceBranchID); err != nil {
		t.Fatalf("ActivateBranch: %v", err)
	}
	driver.mu.Lock()
	lastResume := driver.resumeCalls[len(driver.resumeCalls)-1]
	driver.mu.Unlock()
	if got := lastResume.Env["TALLPINE_BROWSER_CAPABILITY"]; got != "token-3" {
		t.Fatalf("activated controller capability = %q, want token-3", got)
	}
	mu.Lock()
	gotCalls := prepareCalls
	mu.Unlock()
	if gotCalls != 3 {
		t.Fatalf("credential rotations = %d, want initial start + edit + activation", gotCalls)
	}
}

// A branch install rewrites the session's durable controller owner, including
// its agent-session identity (ActivateConversationBranchSession). The owner the
// next credential rotation expects must match it, or Session Manager's fence
// refuses the rotation and a second edit of the same prompt is reported
// uncertain while the source restore fails the same way and stops the session.
func TestRepeatedEditRotatesCredentialsAgainstDurableControllerOwner(t *testing.T) {
	t.Parallel()

	var mu sync.Mutex
	var st *store.Store
	type rotation struct{ expected, durable domain.SessionControllerOwner }
	var rotations []rotation
	prepare := func(ctx context.Context, expected domain.SessionControllerOwner, _ domain.AgentHarness) (map[string]string, error) {
		mu.Lock()
		current := st
		mu.Unlock()
		if current != nil {
			record, found, err := current.GetSession(ctx, testSession)
			if err != nil || !found {
				return nil, fmt.Errorf("GetSession: found=%v err=%w", found, err)
			}
			mu.Lock()
			rotations = append(rotations, rotation{expected: expected, durable: record.ControllerOwner()})
			mu.Unlock()
		}
		return map[string]string{"TALLPINE_BROWSER_CAPABILITY": "rotated"}, nil
	}
	h, _, driver := newEditHarnessWithControllerEnv(t, false, prepare)
	mu.Lock()
	st = h.st
	mu.Unlock()
	ctx := context.Background()
	first := completeTurn(t, h, "A", "provider-turn-1")
	h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool { return len(s.Messages) == 2 })
	edited, err := h.svc.EditMessage(ctx, testSession, first, ports.ChatUserMessage{
		Text: "banana", ClientMessageID: "repeat-edit-1", Origin: domain.MessageOriginHuman,
	})
	if err != nil {
		t.Fatalf("first EditMessage: %v", err)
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
	if _, err := h.svc.EditMessage(ctx, testSession, edited.Turn.ID, ports.ChatUserMessage{
		Text: "dog", ClientMessageID: "repeat-edit-2", Origin: domain.MessageOriginHuman,
	}); err != nil {
		t.Fatalf("second EditMessage: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(rotations) != 2 {
		t.Fatalf("credential rotations = %d, want one per edit", len(rotations))
	}
	second := rotations[1]
	if second.expected.AgentSessionID != second.durable.AgentSessionID ||
		second.expected.AgentSessionIDLaunchID != second.durable.AgentSessionIDLaunchID ||
		second.expected.ProviderConversationID != second.durable.ProviderConversationID ||
		second.expected.ControllerGeneration != second.durable.ControllerGeneration {
		t.Fatalf("second edit rotated credentials for a stale owner:\nexpected %#v\ndurable  %#v", second.expected, second.durable)
	}
}

func TestEditMessageReplaysDurableContextWhenNativeForkIsUnavailable(t *testing.T) {
	t.Parallel()

	h, _, driver := newEditHarness(t, true)
	ctx := context.Background()
	completeTurn(t, h, "A", "provider-turn-1")
	h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool { return len(s.Messages) == 2 })
	second, err := h.svc.Send(ctx, testSession, ports.ChatUserMessage{Text: "B", Origin: domain.MessageOriginHuman})
	if err != nil {
		t.Fatalf("Send B: %v", err)
	}
	h.conv.emit(
		ports.ChatEvent{Kind: ports.ChatEventTurnStarted, ProviderTurnID: "provider-turn-2"},
		ports.ChatEvent{Kind: ports.ChatEventMessageCompleted, ProviderTurnID: "provider-turn-2", ProviderItemID: "answer-b", Text: "answer B"},
		ports.ChatEvent{Kind: ports.ChatEventTurnCompleted, ProviderTurnID: "provider-turn-2", TurnState: domain.TurnStateCompleted},
	)
	h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool { return len(s.Messages) == 4 })

	if _, err := h.svc.EditMessage(ctx, testSession, second.ID, ports.ChatUserMessage{
		Text: "B edited", Origin: domain.MessageOriginHuman,
	}); err != nil {
		t.Fatalf("EditMessage: %v", err)
	}
	driver.mu.Lock()
	starts := append([]ports.ChatStartConfig(nil), driver.startConfigs...)
	driver.mu.Unlock()
	if len(starts) != 2 {
		t.Fatalf("start calls = %d, want initial plus replay", len(starts))
	}
	if starts[0].ProviderScopeID == "" {
		t.Fatalf("initial start has no provider scope: %#v", starts[0])
	}
	if starts[1].SystemPrompt != "preserved prompt" || starts[1].ProviderScopeID == "" ||
		starts[1].ProviderScopeID == starts[0].ProviderScopeID || !starts[1].ProviderIDsScoped {
		t.Fatalf("approximate start config = %#v", starts[1])
	}
	sent := driver.fresh.sentMessages()
	if len(sent) != 1 || len(sent[0].Content) != 1 || !strings.Contains(sent[0].Content[0].Text, "reply to A") || strings.Contains(sent[0].Content[0].Text, "answer B") {
		t.Fatalf("replay content = %#v", sent)
	}
}

func TestEditMessageRejectsReplayWhenFreshProviderNegotiatesFewerCapabilities(t *testing.T) {
	t.Parallel()

	h, _, driver := newEditHarness(t, true)
	ctx := context.Background()
	completeTurn(t, h, "A", "provider-turn-1")
	second := completeTurn(t, h, "B", "provider-turn-2")
	h.awaitSnapshot(t, func(snapshot store.ConversationSnapshot) bool {
		for _, turn := range snapshot.Turns {
			if turn.ID == second {
				return turn.State == domain.TurnStateCompleted
			}
		}
		return false
	})
	before, err := h.st.LoadConversationSnapshot(ctx, h.ctrl.ConversationID())
	if err != nil {
		t.Fatalf("LoadConversationSnapshot before edit: %v", err)
	}

	capabilities := driver.fresh.Capabilities()
	delete(capabilities, ports.ChatCapabilityEmbeddedContext)
	driver.fresh.setCapabilities(capabilities)

	edit := ports.ChatUserMessage{
		Text: "B edited", ClientMessageID: "fresh-capability-rejection", Origin: domain.MessageOriginHuman,
	}
	_, err = h.svc.EditMessage(ctx, testSession, second, edit)
	if !errors.Is(err, chatsvc.ErrForkUnsupported) {
		t.Fatalf("EditMessage error = %v, want ErrForkUnsupported", err)
	}
	driver.mu.Lock()
	startsAfterRejection := driver.startCalls
	driver.mu.Unlock()
	_, retryErr := h.svc.EditMessage(ctx, testSession, second, edit)
	if !errors.Is(retryErr, chatsvc.ErrForkUnsupported) {
		t.Fatalf("same-controller replay error = %v, want ErrForkUnsupported", retryErr)
	}
	driver.mu.Lock()
	startsAfterReplay := driver.startCalls
	driver.mu.Unlock()
	if startsAfterReplay != startsAfterRejection {
		t.Fatalf("same-controller replay started provider: calls %d -> %d", startsAfterRejection, startsAfterReplay)
	}
	after, snapshotErr := h.st.LoadConversationSnapshot(ctx, h.ctrl.ConversationID())
	if snapshotErr != nil {
		t.Fatalf("LoadConversationSnapshot after edit: %v", snapshotErr)
	}
	if after.ActiveBranch.ID != before.ActiveBranch.ID {
		t.Fatalf("active branch = %q, want source %q", after.ActiveBranch.ID, before.ActiveBranch.ID)
	}
	if sent := driver.fresh.sentMessages(); len(sent) != 0 {
		t.Fatalf("fresh provider received %d replay sends, want none: %#v", len(sent), sent)
	}
	branches, branchErr := h.st.ConversationBranches(ctx, h.ctrl.ConversationID())
	if branchErr != nil {
		t.Fatalf("ConversationBranches: %v", branchErr)
	}
	if len(branches) != 1 {
		t.Fatalf("branches = %d, want only source after capability refusal: %#v", len(branches), branches)
	}

	restarted, provider, driverCalls := restartEditServiceWithDriverCalls(t, h)
	startsBefore, resumesBefore := driverCalls.counts()
	_, restartErr := restarted.EditMessage(ctx, testSession, second, edit)
	if !errors.Is(restartErr, chatsvc.ErrForkUnsupported) {
		t.Fatalf("restart replay error = %v, want ErrForkUnsupported", restartErr)
	}
	startsAfter, resumesAfter := driverCalls.counts()
	if startsAfter != startsBefore || resumesAfter != resumesBefore {
		t.Fatalf("restart replay reached driver: starts %d->%d resumes %d->%d",
			startsBefore, startsAfter, resumesBefore, resumesAfter)
	}
	if sends := provider.sendCallCount(); sends != 0 {
		t.Fatalf("restart replay sent %d prompts, want none", sends)
	}
}

func TestEditMessageReportsUndispatchedReplayPreparationFailureAsRejected(t *testing.T) {
	t.Parallel()

	var failReplay atomic.Bool
	h, _, driver := newEditHarnessWithStoreAndReader(
		t,
		true,
		func(st *store.Store) chatsvc.Store { return st },
		func(reader chatsvc.SnapshotReader) chatsvc.SnapshotReader {
			return chatsvc.SnapshotReaderFunc(func(ctx context.Context, conversationID string) (chatsvc.ConversationRows, error) {
				if failReplay.Load() {
					return chatsvc.ConversationRows{}, errors.New("read replay transcript")
				}
				return reader.LoadConversationSnapshot(ctx, conversationID)
			})
		},
	)
	ctx := context.Background()
	completeTurn(t, h, "A", "provider-turn-1")
	h.awaitSnapshot(t, func(snapshot store.ConversationSnapshot) bool { return len(snapshot.Messages) == 2 })
	second := completeTurn(t, h, "B", "provider-turn-2")
	h.awaitSnapshot(t, func(snapshot store.ConversationSnapshot) bool { return len(snapshot.Messages) == 4 })
	failReplay.Store(true)

	edit := ports.ChatUserMessage{
		Text: "B edited", ClientMessageID: "replay-preparation-rejection", Origin: domain.MessageOriginHuman,
	}
	_, err := h.svc.EditMessage(ctx, testSession, second, edit)
	if !errors.Is(err, chatsvc.ErrEditDeliveryRejected) {
		t.Fatalf("first response error = %v, want ErrEditDeliveryRejected", err)
	}
	if errors.Is(err, chatsvc.ErrEditDeliveryUncertain) {
		t.Fatalf("first response error = %v, must not claim delivery uncertainty", err)
	}
	_, retryErr := h.svc.EditMessage(ctx, testSession, second, edit)
	if !errors.Is(retryErr, chatsvc.ErrEditDeliveryRejected) {
		t.Fatalf("same-ID replay error = %v, want ErrEditDeliveryRejected", retryErr)
	}
	driver.mu.Lock()
	startCalls := driver.startCalls
	driver.mu.Unlock()
	if startCalls != 1 {
		t.Fatalf("provider Start calls = %d, want no replacement provider start", startCalls)
	}
}

func TestEditMessageKeepsReplacementPrivateUntilEditedPromptIsRecorded(t *testing.T) {
	t.Parallel()

	h, _, driver := newEditHarness(t, true)
	ctx := context.Background()
	completeTurn(t, h, "A", "provider-turn-1")
	h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool { return len(s.Messages) == 2 })
	second := completeTurn(t, h, "B", "provider-turn-2")
	h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool { return len(s.Messages) == 4 })

	sendStarted := make(chan struct{})
	releaseSend := make(chan struct{})
	var startedOnce sync.Once
	driver.fresh.mu.Lock()
	driver.fresh.onSend = func(providerTurnID string) {
		driver.fresh.emit(
			ports.ChatEvent{
				Kind: ports.ChatEventApprovalRequested, ProviderTurnID: providerTurnID,
				ProviderItemID: "replacement-approval", RequestID: "replacement-approval-request",
				ActivityKind: domain.ActivityKindCommand, ActivityStatus: domain.ActivityStatusPending,
				Summary: "Approve replacement",
			},
			ports.ChatEvent{
				Kind: ports.ChatEventInputRequested, ProviderTurnID: providerTurnID,
				ProviderItemID: "replacement-input", RequestID: "replacement-input-request",
				Input: &ports.ChatInputRequest{
					Mode: ports.ChatInputModeForm, Message: "Replacement input",
					Schema: map[string]any{"type": "object"},
				},
			},
		)
		startedOnce.Do(func() { close(sendStarted) })
		<-releaseSend
	}
	driver.fresh.mu.Unlock()

	type editOutcome struct {
		result chatsvc.EditMessageResult
		err    error
	}
	editDone := make(chan editOutcome, 1)
	go func() {
		result, err := h.svc.EditMessage(ctx, testSession, second, ports.ChatUserMessage{
			Text: "B edited", ClientMessageID: "edit-private-bootstrap", Origin: domain.MessageOriginHuman,
		})
		editDone <- editOutcome{result: result, err: err}
	}()
	select {
	case <-sendStarted:
	case <-time.After(3 * time.Second):
		close(releaseSend)
		t.Fatal("edited prompt did not reach the replacement provider")
	}

	concurrentDone := make(chan error, 1)
	go func() {
		_, err := h.svc.Send(ctx, testSession, ports.ChatUserMessage{
			Text: "unrelated prompt", ClientMessageID: "concurrent-during-edit", Origin: domain.MessageOriginHuman,
		})
		concurrentDone <- err
	}()
	select {
	case err := <-concurrentDone:
		if !errors.Is(err, chatsvc.ErrControllerHandoff) {
			close(releaseSend)
			t.Fatalf("concurrent send error = %v, want ErrControllerHandoff", err)
		}
	case <-time.After(250 * time.Millisecond):
		close(releaseSend)
		<-editDone
		<-concurrentDone
		t.Fatal("concurrent send reached the unpublished replacement controller")
	}

	close(releaseSend)
	outcome := <-editDone
	if outcome.err != nil {
		t.Fatalf("EditMessage: %v", outcome.err)
	}
	if got := driver.fresh.sentTexts(); len(got) != 1 || got[0] != "B edited" {
		t.Fatalf("replacement provider received %v, want only edited prompt", got)
	}
	snapshot := h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool {
		for _, activity := range s.Activities {
			if activity.RequestID == "replacement-input-request" {
				return true
			}
		}
		return false
	})
	if got := turnStateByText(t, snapshot)["B edited"]; got != domain.TurnStateRunning {
		t.Fatalf("replacement turn after source shutdown = %q, want running", got)
	}
	for _, requestID := range []string{"replacement-approval-request", "replacement-input-request"} {
		found := false
		for _, activity := range snapshot.Activities {
			if activity.RequestID != requestID {
				continue
			}
			found = true
			if activity.Status != domain.ActivityStatusPending {
				t.Errorf("replacement request %s status = %q, want pending", requestID, activity.Status)
			}
		}
		if !found {
			t.Errorf("replacement request %s is missing", requestID)
		}
	}
}

func TestStartRestoresSourceAfterCrashBeforeEditedPromptWasRecorded(t *testing.T) {
	t.Parallel()

	h, _, _ := newEditHarness(t, true)
	ctx := context.Background()
	completeTurn(t, h, "A", "provider-turn-1")
	h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool { return len(s.Messages) == 2 })
	second := completeTurn(t, h, "B", "provider-turn-2")
	h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool { return len(s.Messages) == 4 })

	conversation, err := h.st.ConversationForSession(ctx, testSession)
	if err != nil {
		t.Fatalf("ConversationForSession: %v", err)
	}
	anchor, err := h.st.ConversationEditAnchor(ctx, conversation.ID, second)
	if err != nil {
		t.Fatalf("ConversationEditAnchor: %v", err)
	}
	child := domain.ConversationBranch{
		ID: "crashed-empty-edit", ConversationID: conversation.ID, SessionID: testSession,
		ProviderConversationID: "thread-crashed-empty", ProviderScopeID: "crashed-empty-scope",
		ParentBranchID: anchor.SourceBranchID, ReplacedTurnID: second,
		ForkAfterSequence: anchor.ForkAfterSequence, Strategy: domain.ConversationBranchStrategyApproximateContext,
		ReplayCutoffSequence: anchor.ForkAfterSequence, CreatedAt: h.clock,
	}
	if err := h.st.CreateAndActivateConversationBranch(
		ctx, testSession, child, "crashed-empty-generation", h.clock); err != nil {
		t.Fatalf("CreateAndActivateConversationBranch: %v", err)
	}
	if err := h.svc.Stop(ctx, testSession); err != nil {
		t.Fatalf("Stop before restart: %v", err)
	}
	record, found, err := h.st.GetSession(ctx, testSession)
	if err != nil || !found {
		t.Fatalf("GetSession: found=%v err=%v", found, err)
	}

	var resumed ports.ChatResumeConfig
	restartDriver := fakeDriver{conv: newFakeConversation()}
	restartDriver.resume = func(cfg ports.ChatResumeConfig) (ports.ChatConversation, error) {
		resumed = cfg
		conv := newFakeConversation()
		conv.providerConversationID = cfg.ProviderConversationID
		return conv, nil
	}
	restarted := newRestartedEditService(t, h, restartDriver, "empty-edit-restart-id")
	if _, err := restarted.Start(ctx, chatsvc.StartConfig{
		SessionID: testSession, ProjectID: testProject, Kind: domain.KindWorker,
		Harness: domain.HarnessCodex, WorkspacePath: t.TempDir(),
		ProviderConversationID: record.Metadata.ProviderConversationID,
	}); err != nil {
		t.Fatalf("Start after empty edit crash: %v", err)
	}
	if resumed.ProviderConversationID != "thread-1" {
		t.Fatalf("resumed provider conversation = %q, want source thread-1", resumed.ProviderConversationID)
	}
	after, err := h.st.ConversationForSession(ctx, testSession)
	if err != nil || after.ActiveBranchID != anchor.SourceBranchID {
		t.Fatalf("active branch after recovery = %q, want source %q, err=%v",
			after.ActiveBranchID, anchor.SourceBranchID, err)
	}
	afterRecord, found, err := h.st.GetSession(ctx, testSession)
	if err != nil || !found || afterRecord.Metadata.ProviderConversationID != "thread-1" {
		t.Fatalf("session provider after recovery = %q, found=%v err=%v",
			afterRecord.Metadata.ProviderConversationID, found, err)
	}
}

func TestStartLinksDurableEditedPromptAfterCrashBeforeBranchLink(t *testing.T) {
	t.Parallel()

	h, _, _ := newEditHarness(t, true)
	ctx := context.Background()
	completeTurn(t, h, "A", "provider-turn-1")
	h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool { return len(s.Messages) == 2 })
	second := completeTurn(t, h, "B", "provider-turn-2")
	h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool { return len(s.Messages) == 4 })

	conversation, err := h.st.ConversationForSession(ctx, testSession)
	if err != nil {
		t.Fatalf("ConversationForSession: %v", err)
	}
	anchor, err := h.st.ConversationEditAnchor(ctx, conversation.ID, second)
	if err != nil {
		t.Fatalf("ConversationEditAnchor: %v", err)
	}
	child := domain.ConversationBranch{
		ID: "crashed-linked-edit", ConversationID: conversation.ID, SessionID: testSession,
		ProviderConversationID: "thread-crashed-linked", ProviderScopeID: "crashed-linked-scope",
		ParentBranchID: anchor.SourceBranchID, ReplacedTurnID: second,
		ForkAfterSequence: anchor.ForkAfterSequence, Strategy: domain.ConversationBranchStrategyApproximateContext,
		ReplayCutoffSequence: anchor.ForkAfterSequence, CreatedAt: h.clock,
	}
	const replacementTurnID = "durable-unlinked-edit-turn"
	if err := h.st.CreateAndActivateConversationBranch(
		ctx, testSession, child, "crashed-linked-generation", h.clock); err != nil {
		t.Fatalf("CreateAndActivateConversationBranch: %v", err)
	}
	created, err := h.st.AppendUserMessage(ctx, conversation.ID, testSession,
		"crashed-linked-generation", domain.ConversationMessage{
			ID: "durable-unlinked-edit-message", Text: "B edited", Origin: domain.MessageOriginHuman,
			ClientMessageID: "durable-unlinked-edit-client",
		}, replacementTurnID, h.clock)
	if err != nil || !created {
		t.Fatalf("AppendUserMessage: created=%v err=%v", created, err)
	}
	if err := h.svc.Stop(ctx, testSession); err != nil {
		t.Fatalf("Stop before restart: %v", err)
	}
	record, found, err := h.st.GetSession(ctx, testSession)
	if err != nil || !found {
		t.Fatalf("GetSession: found=%v err=%v", found, err)
	}

	var resumed ports.ChatResumeConfig
	restartDriver := fakeDriver{conv: newFakeConversation()}
	restartDriver.resume = func(cfg ports.ChatResumeConfig) (ports.ChatConversation, error) {
		resumed = cfg
		conv := newFakeConversation()
		conv.providerConversationID = cfg.ProviderConversationID
		return conv, nil
	}
	restarted := newRestartedEditService(t, h, restartDriver, "linked-edit-restart-id")
	if _, err := restarted.Start(ctx, chatsvc.StartConfig{
		SessionID: testSession, ProjectID: testProject, Kind: domain.KindWorker,
		Harness: domain.HarnessCodex, WorkspacePath: t.TempDir(),
		ProviderConversationID: record.Metadata.ProviderConversationID,
	}); err != nil {
		t.Fatalf("Start after unlinked edit crash: %v", err)
	}
	if resumed.ProviderConversationID != child.ProviderConversationID {
		t.Fatalf("resumed provider conversation = %q, want child %q",
			resumed.ProviderConversationID, child.ProviderConversationID)
	}
	repaired, err := h.st.ConversationBranch(ctx, conversation.ID, child.ID)
	if err != nil || repaired.ReplacementTurnID != replacementTurnID || !repaired.Active {
		t.Fatalf("repaired child = %+v, err=%v", repaired, err)
	}
}

func newRestartedEditService(
	t *testing.T,
	h *harness,
	driver ports.ChatDriver,
	newID string,
) *chatsvc.Service {
	t.Helper()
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
		Drivers: fakeRegistry{driver: driver}, Log: slog.New(slog.DiscardHandler),
		NewID: func() string { return newID },
		Now:   func() time.Time { return h.clock },
	})
	t.Cleanup(func() { _ = restarted.Stop(context.Background(), testSession) })
	return restarted
}

func TestEditMessageClosesSourceWriterBeforeResumingNativeFork(t *testing.T) {
	t.Parallel()

	h, source, driver := newEditHarness(t, false)
	ctx := context.Background()
	completeTurn(t, h, "A", "provider-turn-1")
	h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool { return len(s.Messages) == 2 })
	second := completeTurn(t, h, "B", "provider-turn-2")
	h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool { return len(s.Messages) == 4 })

	driver.mu.Lock()
	driver.beforeResume = func(ports.ChatResumeConfig) error {
		select {
		case _, open := <-source.events:
			if !open {
				return nil
			}
			return errors.New("source writer emitted an unexpected event during handoff")
		default:
			return fmt.Errorf("%w: forked thread already has an active writer", ports.ErrChatResumeFailed)
		}
	}
	driver.mu.Unlock()

	if _, err := h.svc.EditMessage(ctx, testSession, second, ports.ChatUserMessage{
		Text: "B edited", Origin: domain.MessageOriginHuman,
	}); err != nil {
		t.Fatalf("EditMessage: %v", err)
	}
}

func TestEditMessageNativeForkDoesNotPublishSourceExitBeforeReplacementTurn(t *testing.T) {
	t.Parallel()

	h, _, _ := newEditHarness(t, false)
	ctx := context.Background()
	completeTurn(t, h, "A", "provider-turn-1")
	h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool { return len(s.Messages) == 2 })
	second := completeTurn(t, h, "B", "provider-turn-2")
	h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool { return len(s.Messages) == 4 })

	if _, err := h.svc.EditMessage(ctx, testSession, second, ports.ChatUserMessage{
		Text: "B edited", Origin: domain.MessageOriginHuman,
	}); err != nil {
		t.Fatalf("EditMessage: %v", err)
	}
	for _, signal := range h.activity.snapshot() {
		if signal.ControllerGeneration == h.ctrl.Generation() &&
			signal.State == domain.ActivityExited && signal.Event == "chat.controller.stopped" {
			t.Fatalf("successful native edit published source exit: %+v", signal)
		}
	}
}

func TestEditMessageRestoresSourceAfterRequestCancellationDuringClose(t *testing.T) {
	t.Parallel()

	h, source, driver := newEditHarness(t, false)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	completeTurn(t, h, "A", "provider-turn-1")
	h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool { return len(s.Messages) == 2 })
	second := completeTurn(t, h, "B", "provider-turn-2")
	h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool { return len(s.Messages) == 4 })

	closeStarted := make(chan struct{})
	closeRelease := make(chan struct{})
	source.mu.Lock()
	source.onClose = cancel
	source.closeStarted = closeStarted
	source.closeEventsRelease = closeRelease
	source.mu.Unlock()
	driver.mu.Lock()
	driver.beforeResume = func(cfg ports.ChatResumeConfig) error {
		if cfg.ProviderConversationID == "thread-forked" {
			return errors.New("replacement resume unavailable")
		}
		return nil
	}
	driver.mu.Unlock()

	editDone := make(chan error, 1)
	go func() {
		_, editErr := h.svc.EditMessage(ctx, testSession, second, ports.ChatUserMessage{
			Text: "B edited", Origin: domain.MessageOriginHuman,
		})
		editDone <- editErr
	}()
	select {
	case <-closeStarted:
	case <-time.After(3 * time.Second):
		close(closeRelease)
		t.Fatal("source close did not start")
	}
	// Leave the provider stream open long enough for the canceled request to win
	// on the buggy path. The corrected path is detached and remains in recovery.
	time.Sleep(75 * time.Millisecond)
	close(closeRelease)
	editErr := <-editDone
	if editErr == nil || !strings.Contains(editErr.Error(), "replacement resume unavailable") {
		t.Fatalf("EditMessage error = %v, want replacement resume failure", editErr)
	}
	if errors.Is(editErr, context.Canceled) {
		t.Fatalf("post-close recovery reused canceled request context: %v", editErr)
	}
	restored, err := h.svc.Controller(testSession)
	if err != nil {
		t.Fatalf("restored source controller: %v", err)
	}
	if got := restored.ProviderConversationID(); got != "thread-1" {
		t.Fatalf("restored provider conversation = %q, want thread-1", got)
	}
}

func TestEditMessageReportsExitWhenReplacementAndRecoveryBothFail(t *testing.T) {
	t.Parallel()

	h, _, driver := newEditHarness(t, false)
	ctx := context.Background()
	completeTurn(t, h, "A", "provider-turn-1")
	h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool { return len(s.Messages) == 2 })
	second := completeTurn(t, h, "B", "provider-turn-2")
	h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool { return len(s.Messages) == 4 })
	driver.mu.Lock()
	driver.beforeResume = func(cfg ports.ChatResumeConfig) error {
		return fmt.Errorf("resume %s unavailable", cfg.ProviderConversationID)
	}
	driver.mu.Unlock()

	if _, err := h.svc.EditMessage(ctx, testSession, second, ports.ChatUserMessage{
		Text: "B edited", Origin: domain.MessageOriginHuman,
	}); err == nil {
		t.Fatal("EditMessage succeeded when replacement and recovery both failed")
	}
	for _, signal := range h.activity.snapshot() {
		if signal.ControllerGeneration == h.ctrl.Generation() &&
			signal.State == domain.ActivityExited && signal.Event == "chat.controller.stopped" {
			return
		}
	}
	t.Fatalf("unrecoverable native edit did not publish source exit: %+v", h.activity.snapshot())
}
