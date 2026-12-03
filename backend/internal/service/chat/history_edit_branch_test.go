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

func TestEditMessageForksBeforeMiddlePromptAndReusesStoredContent(t *testing.T) {
	t.Parallel()

	h, source, driver := newEditHarness(t, false)
	ctx := context.Background()
	first := completeTurn(t, h, "A", "provider-turn-1")
	_ = first
	h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool { return len(s.Messages) == 2 })
	second, err := h.svc.Send(ctx, testSession, ports.ChatUserMessage{
		Text: "B", Origin: domain.MessageOriginHuman, ClientMessageID: "original-b",
		Content: []ports.ChatContent{
			{Type: "resource", URI: ports.ChatInternalReplayResourceURI, MIMEType: "application/json", Text: `{"userSupplied":true}`},
			{Type: "resource", URI: ports.ChatInternalReplayResourceURI, MIMEType: "application/json", Text: `{"internal":true}`, Internal: true},
			{Type: "image", Data: "data:image/png;base64,AA==", MIMEType: "image/png", Name: "diagram.png"},
		},
	})
	if err != nil {
		t.Fatalf("Send B: %v", err)
	}
	h.conv.emit(
		ports.ChatEvent{Kind: ports.ChatEventTurnStarted, ProviderTurnID: "provider-turn-2"},
		ports.ChatEvent{Kind: ports.ChatEventMessageCompleted, ProviderTurnID: "provider-turn-2", ProviderItemID: "answer-b", Text: "answer B"},
		ports.ChatEvent{Kind: ports.ChatEventTurnCompleted, ProviderTurnID: "provider-turn-2", TurnState: domain.TurnStateCompleted},
	)
	h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool { return len(s.Messages) == 4 })

	result, err := h.svc.EditMessage(ctx, testSession, second.ID, ports.ChatUserMessage{
		Text: "B edited", ClientMessageID: "edit-b", Origin: domain.MessageOriginHuman,
	})
	if err != nil {
		t.Fatalf("EditMessage: %v", err)
	}
	if result.SourceBranchID == "" || result.ActiveBranchID == "" || result.SourceBranchID == result.ActiveBranchID {
		t.Fatalf("branch result = %+v", result)
	}
	if anchor := source.lastForkAnchor(); anchor == nil || *anchor != "provider-turn-1" {
		t.Fatalf("fork anchor = %#v", anchor)
	}
	if got := source.rollbackTargets(); len(got) != 0 {
		t.Fatalf("editing called rollback: %v", got)
	}
	driver.mu.Lock()
	replacement := driver.resumed["thread-forked"]
	resumes := append([]ports.ChatResumeConfig(nil), driver.resumeCalls...)
	driver.mu.Unlock()
	sent := replacement.sentMessages()
	if len(sent) != 1 || sent[0].Text != "B edited" || len(sent[0].Content) != 2 ||
		sent[0].Content[0].Text != `{"userSupplied":true}` ||
		sent[0].Content[1].Data != "data:image/png;base64,AA==" {
		t.Fatalf("replacement send = %#v", sent)
	}
	driver.mu.Lock()
	starts := append([]ports.ChatStartConfig(nil), driver.startConfigs...)
	driver.mu.Unlock()
	if len(resumes) != 1 || resumes[0].WorkspacePath == "" || resumes[0].Env["TALLPINE_EDIT_TEST"] != "yes" ||
		resumes[0].SystemPrompt != "preserved prompt" || resumes[0].ProviderScopeID == "" ||
		len(starts) != 1 || resumes[0].ProviderScopeID != starts[0].ProviderScopeID {
		t.Fatalf("resume config = %#v", resumes)
	}
	// The forked thread keeps the session's tool servers, such as Tallpine's own tallpine server.
	if got := resumes[0].MCPServers; len(got) != 1 || got[0].Name != "tp" || got[0].Command != "/opt/tallpine/bin/tallpine" ||
		len(got[0].Args) != 1 || got[0].Args[0] != "mcp" {
		t.Fatalf("fork resume MCPServers = %+v, want the start's tallpine server", got)
	}
	branch, err := h.st.ConversationBranch(ctx, h.ctrl.ConversationID(), result.ActiveBranchID)
	if err != nil || branch.ProviderScopeID == "" || branch.ProviderScopeID != resumes[0].ProviderScopeID || !branch.ProviderIDsScoped || !resumes[0].ProviderIDsScoped {
		t.Fatalf("native fork lost its durable replay namespace: branch=%+v err=%v", branch, err)
	}
}

func TestEditMessageFirstPromptStartsFreshConversation(t *testing.T) {
	t.Parallel()

	h, source, driver := newEditHarness(t, false)
	first := completeTurn(t, h, "A", "provider-turn-1")
	h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool { return len(s.Messages) == 2 })
	result, err := h.svc.EditMessage(context.Background(), testSession, first, ports.ChatUserMessage{
		Text: "A edited", ClientMessageID: "edit-a", Origin: domain.MessageOriginHuman,
	})
	if err != nil {
		t.Fatalf("EditMessage first: %v", err)
	}
	driver.mu.Lock()
	startCalls := driver.startCalls
	driver.mu.Unlock()
	if startCalls != 2 {
		t.Fatalf("driver Start calls = %d, want 2", startCalls)
	}
	if anchor := source.lastForkAnchor(); anchor != nil {
		t.Fatalf("first prompt forked existing provider history at %#v", anchor)
	}
	if sent := driver.fresh.sentTexts(); len(sent) != 1 || sent[0] != "A edited" {
		t.Fatalf("fresh provider sends = %v", sent)
	}
	branch, err := h.st.ConversationBranch(context.Background(), h.ctrl.ConversationID(), result.ActiveBranchID)
	if err != nil {
		t.Fatalf("ConversationBranch: %v", err)
	}
	if branch.ProviderScopeID == "" {
		t.Fatal("fresh first-prompt branch reused the source provider scope")
	}
}

func TestEditOfEditedFirstPromptDoesNotReplayExcludedSiblingHistory(t *testing.T) {
	t.Parallel()

	h, _, driver := newEditHarness(t, false)
	ctx := context.Background()
	first := completeTurn(t, h, "A", "provider-turn-1")
	h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool { return len(s.Messages) == 2 })
	firstEdit, err := h.svc.EditMessage(ctx, testSession, first, ports.ChatUserMessage{
		Text: "A edited", ClientMessageID: "edit-a-first", Origin: domain.MessageOriginHuman,
	})
	if err != nil {
		t.Fatalf("first EditMessage: %v", err)
	}
	firstFresh := driver.fresh
	firstFresh.emit(
		ports.ChatEvent{Kind: ports.ChatEventTurnStarted, ProviderTurnID: "provider-turn-101"},
		ports.ChatEvent{Kind: ports.ChatEventTurnCompleted, ProviderTurnID: "provider-turn-101", TurnState: domain.TurnStateCompleted},
	)
	h.awaitSnapshot(t, func(snapshot store.ConversationSnapshot) bool {
		for _, turn := range snapshot.Turns {
			if turn.ID == firstEdit.Turn.ID {
				return turn.State.Terminal()
			}
		}
		return false
	})
	secondEdit, err := h.svc.EditMessage(ctx, testSession, firstEdit.Turn.ID, ports.ChatUserMessage{
		Text: "A edited again", ClientMessageID: "edit-a-second", Origin: domain.MessageOriginHuman,
	})
	if err != nil {
		t.Fatalf("second EditMessage: %v", err)
	}
	branch, err := h.st.ConversationBranch(ctx, h.ctrl.ConversationID(), secondEdit.ActiveBranchID)
	if err != nil {
		t.Fatalf("ConversationBranch: %v", err)
	}
	if branch.Strategy != domain.ConversationBranchStrategyNative {
		t.Fatalf("second first-prompt edit strategy = %q, want native", branch.Strategy)
	}
	driver.mu.Lock()
	startCalls := driver.startCalls
	driver.mu.Unlock()
	if startCalls != 3 {
		t.Fatalf("provider starts = %d, want initial plus two exact first-prompt branches", startCalls)
	}
}

func TestEditMessageRefusesBusyControllerAndLeavesSourceActive(t *testing.T) {
	t.Parallel()

	h, source, driver := newEditHarness(t, false)
	turn, err := h.svc.Send(context.Background(), testSession, ports.ChatUserMessage{
		Text: "running", Origin: domain.MessageOriginHuman,
	})
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	conversation, err := h.st.ConversationForSession(context.Background(), testSession)
	if err != nil {
		t.Fatalf("ConversationForSession: %v", err)
	}
	_, err = h.svc.EditMessage(context.Background(), testSession, turn.ID, ports.ChatUserMessage{Text: "edited"})
	if !errors.Is(err, chatsvc.ErrTurnRunning) {
		t.Fatalf("EditMessage busy error = %v, want ErrTurnRunning", err)
	}
	after, err := h.st.ConversationForSession(context.Background(), testSession)
	if err != nil || after.ActiveBranchID != conversation.ActiveBranchID {
		t.Fatalf("active branch after busy refusal = %q, want %q, err=%v", after.ActiveBranchID, conversation.ActiveBranchID, err)
	}
	if anchor := source.lastForkAnchor(); anchor != nil {
		t.Fatalf("busy edit called Fork at %#v", anchor)
	}
	driver.mu.Lock()
	startCalls := driver.startCalls
	driver.mu.Unlock()
	if startCalls != 1 {
		t.Fatalf("busy edit started replacement provider; starts=%d", startCalls)
	}
}

func TestEditMessageForkFailureReopensSource(t *testing.T) {
	t.Parallel()

	h, source, _ := newEditHarness(t, false)
	first := completeTurn(t, h, "A", "provider-turn-1")
	_ = first
	h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool { return len(s.Messages) == 2 })
	second := completeTurn(t, h, "B", "provider-turn-2")
	h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool { return len(s.Messages) == 4 })
	source.mu.Lock()
	source.forkErr = errors.New("fork unavailable")
	source.mu.Unlock()
	conversation, err := h.st.ConversationForSession(context.Background(), testSession)
	if err != nil {
		t.Fatalf("ConversationForSession: %v", err)
	}
	if _, err := h.svc.EditMessage(context.Background(), testSession, second,
		ports.ChatUserMessage{Text: "B edited"}); err == nil {
		t.Fatal("EditMessage succeeded after provider fork failure")
	}
	after, err := h.st.ConversationForSession(context.Background(), testSession)
	if err != nil || after.ActiveBranchID != conversation.ActiveBranchID {
		t.Fatalf("active branch after fork failure = %q, want %q, err=%v", after.ActiveBranchID, conversation.ActiveBranchID, err)
	}
	if _, err := h.svc.Send(context.Background(), testSession, ports.ChatUserMessage{Text: "source reopened"}); err != nil {
		t.Fatalf("Send after fork failure: %v", err)
	}
}

func TestEditMessageExplicitRefusalRestoresSourceBranch(t *testing.T) {
	t.Parallel()

	h, _, driver := newEditHarness(t, false)
	ctx := context.Background()
	completeTurn(t, h, "A", "provider-turn-1")
	h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool { return len(s.Messages) == 2 })
	second := completeTurn(t, h, "B", "provider-turn-2")
	h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool { return len(s.Messages) == 4 })

	driver.mu.Lock()
	replacement := driver.resumed["thread-forked"]
	replacement.mu.Lock()
	replacement.sendErr = refusedError{msg: "provider declined edit"}
	replacement.mu.Unlock()
	driver.mu.Unlock()

	failed, err := h.svc.EditMessage(ctx, testSession, second, ports.ChatUserMessage{
		Text: "B edited", ClientMessageID: "edit-b-failed", Origin: domain.MessageOriginHuman,
	})
	if err == nil {
		t.Fatal("EditMessage succeeded after replacement send failure")
	}
	if !errors.Is(err, chatsvc.ErrProviderRefused) {
		t.Fatalf("EditMessage error = %v, want ErrProviderRefused", err)
	}
	if failed.ActiveBranchID == "" || failed.ActiveBranchID == failed.SourceBranchID {
		t.Fatalf("failed edit branch result = %+v", failed)
	}
	snapshot, err := h.svc.Snapshot(ctx, testSession)
	if err != nil {
		t.Fatalf("LoadConversationSnapshot failed branch: %v", err)
	}
	requireMessageTexts(t, snapshot.Messages, []string{"A", "reply to A", "B", "reply to B"})
	requireBranchPoint(t, snapshot, second, "", failed.ActiveBranchID)
	if snapshot.ActiveBranch.ID != failed.SourceBranchID {
		t.Fatalf("active branch after explicit refusal = %q, want source %q", snapshot.ActiveBranch.ID, failed.SourceBranchID)
	}
	if _, err := h.svc.Send(ctx, testSession, ports.ChatUserMessage{Text: "source remains usable"}); err != nil {
		t.Fatalf("Send on restored source: %v", err)
	}
}

func TestEditMessageUndispatchedAttemptRestoresSourceBranch(t *testing.T) {
	t.Parallel()

	h, _, _ := newEditHarness(t, false)
	ctx := context.Background()
	completeTurn(t, h, "A", "provider-turn-1")
	h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool { return len(s.Messages) == 2 })
	second, err := h.svc.Send(ctx, testSession, ports.ChatUserMessage{
		Text: "B", ClientMessageID: "duplicate-edit-delivery", Origin: domain.MessageOriginHuman,
	})
	if err != nil {
		t.Fatalf("Send B: %v", err)
	}
	h.conv.emit(
		ports.ChatEvent{Kind: ports.ChatEventTurnStarted, ProviderTurnID: "provider-turn-2"},
		ports.ChatEvent{Kind: ports.ChatEventMessageCompleted, ProviderTurnID: "provider-turn-2", ProviderItemID: "answer-b", Text: "reply to B"},
		ports.ChatEvent{Kind: ports.ChatEventTurnCompleted, ProviderTurnID: "provider-turn-2", TurnState: domain.TurnStateCompleted},
	)
	h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool { return len(s.Messages) == 4 })

	failed, err := h.svc.EditMessage(ctx, testSession, second.ID, ports.ChatUserMessage{
		Text: "B edited", ClientMessageID: "duplicate-edit-delivery", Origin: domain.MessageOriginHuman,
	})
	if err == nil {
		t.Fatal("EditMessage accepted an attempt that was never dispatched")
	}
	if failed.Turn.ID != "" {
		t.Fatalf("undispatched edit turn = %+v, want empty", failed.Turn)
	}
	snapshot, err := h.svc.Snapshot(ctx, testSession)
	if err != nil {
		t.Fatalf("Snapshot after undispatched edit: %v", err)
	}
	if snapshot.ActiveBranch.ID != failed.SourceBranchID {
		t.Fatalf("active branch after undispatched edit = %q, want source %q", snapshot.ActiveBranch.ID, failed.SourceBranchID)
	}
	requireMessageTexts(t, snapshot.Messages, []string{"A", "reply to A", "B", "reply to B"})
	if _, err := h.svc.Send(ctx, testSession, ports.ChatUserMessage{Text: "source remains usable"}); err != nil {
		t.Fatalf("Send on restored source: %v", err)
	}
}

func TestEditMessageRejectsMalformedStoredContentBeforeFork(t *testing.T) {
	t.Parallel()

	h, source, driver := newEditHarness(t, false)
	created, err := h.st.AppendUserMessage(context.Background(), h.ctrl.ConversationID(), testSession,
		h.ctrl.Generation(), domain.ConversationMessage{
			ID: "legacy-message", Text: "legacy", Origin: domain.MessageOriginHuman,
			ClientMessageID: "legacy-client", DeliveryContentJSON: `{broken`,
		}, "legacy-turn", h.now())
	if err != nil || !created {
		t.Fatalf("AppendUserMessage legacy: created=%v err=%v", created, err)
	}
	msg := ports.ChatUserMessage{
		Text: "edited", ClientMessageID: "edit-invalid-content", Origin: domain.MessageOriginHuman,
	}
	_, err = h.svc.EditMessage(context.Background(), testSession, "legacy-turn", msg)
	if !errors.Is(err, chatsvc.ErrEditTurnInvalid) {
		t.Fatalf("EditMessage malformed content error = %v, want ErrEditTurnInvalid", err)
	}
	_, err = h.svc.EditMessage(context.Background(), testSession, "legacy-turn", msg)
	if !errors.Is(err, chatsvc.ErrEditTurnInvalid) {
		t.Fatalf("same-controller replay error = %v, want ErrEditTurnInvalid", err)
	}
	source.mu.Lock()
	forkCalls := len(source.forkAnchors)
	source.mu.Unlock()
	driver.mu.Lock()
	startCalls := driver.startCalls
	resumeCalls := len(driver.resumeCalls)
	driver.mu.Unlock()
	if forkCalls != 0 || startCalls != 1 || resumeCalls != 0 || source.sendCallCount() != 0 {
		t.Fatalf("provider calls after pre-provider rejection: forks=%d starts=%d resumes=%d sends=%d",
			forkCalls, startCalls, resumeCalls, source.sendCallCount())
	}

	restarted, restartedProvider := restartEditService(t, h)
	_, err = restarted.EditMessage(context.Background(), testSession, "legacy-turn", msg)
	if !errors.Is(err, chatsvc.ErrEditTurnInvalid) {
		t.Fatalf("restart replay error = %v, want ErrEditTurnInvalid", err)
	}
	if calls := restartedProvider.sendCallCount(); calls != 0 {
		t.Fatalf("restarted provider received %d sends for validation rejection, want none", calls)
	}
}
