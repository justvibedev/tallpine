package store_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/domain"
)

func TestCommitChatSpawnAtomicallyPublishesProviderBoundaryAndOwner(t *testing.T) {
	ctx := context.Background()
	s, session, conversation := seededChatConversation(t)
	committedAt := testNow.Add(time.Minute)
	session.Metadata.ProviderConversationID = "thread-fresh"
	session.Metadata.ControllerGeneration = "generation-fresh"
	session.Activity = domain.Activity{State: domain.ActivityIdle, LastActivityAt: committedAt}
	session.UpdatedAt = committedAt
	boundary := domain.ConversationBranch{
		ID: "fresh-provider-boundary", ConversationID: conversation.ID, SessionID: session.ID,
		ProviderConversationID: "thread-fresh", ParentBranchID: conversation.ActiveBranchID,
		ForkAfterSequence: conversation.LatestSequence, ProviderScopeID: "fresh-provider-boundary",
		CreatedAt: committedAt,
	}

	if err := s.CommitChatSpawn(ctx, session, boundary); err != nil {
		t.Fatalf("CommitChatSpawn: %v", err)
	}
	gotConversation, err := s.ConversationForSession(ctx, session.ID)
	if err != nil {
		t.Fatalf("ConversationForSession: %v", err)
	}
	if gotConversation.ActiveBranchID != boundary.ID {
		t.Fatalf("active branch = %q, want %q", gotConversation.ActiveBranchID, boundary.ID)
	}
	gotBoundary, err := s.ConversationBranch(ctx, conversation.ID, boundary.ID)
	if err != nil {
		t.Fatalf("ConversationBranch: %v", err)
	}
	if !gotBoundary.Active || gotBoundary.ProviderScopeID != boundary.ID ||
		gotBoundary.ProviderConversationID != boundary.ProviderConversationID {
		t.Fatalf("committed provider boundary = %+v", gotBoundary)
	}
	gotSession, found, err := s.GetSession(ctx, session.ID)
	if err != nil || !found {
		t.Fatalf("GetSession: found=%v err=%v", found, err)
	}
	if gotSession.Metadata.ProviderConversationID != boundary.ProviderConversationID ||
		gotSession.Metadata.ControllerGeneration != session.Metadata.ControllerGeneration {
		t.Fatalf("committed provider owner = handle %q generation %q",
			gotSession.Metadata.ProviderConversationID, gotSession.Metadata.ControllerGeneration)
	}
}

// Queued intake runs on the fresh provider, so it must share that provider's
// replay scope. Work the previous provider already received keeps its branch.
func TestCommitChatSpawnMovesOnlyUndispatchedIntakeToProviderBoundary(t *testing.T) {
	ctx := context.Background()
	s, session, conversation := seededChatConversation(t)
	rootID := conversation.ActiveBranchID
	appendTurn := func(owner domain.SessionID, generation, turnID, text string) {
		t.Helper()
		created, err := s.AppendUserMessage(ctx, conversation.ID, owner, generation, domain.ConversationMessage{
			ID: "message-" + turnID, Origin: domain.MessageOriginHuman, Text: text, ClientMessageID: "client-" + turnID,
		}, turnID, testNow)
		if err != nil || !created {
			t.Fatalf("AppendUserMessage %s: created=%v err=%v", turnID, created, err)
		}
	}
	appendTurn(session.ID, "generation-root", "turn-dispatched", "already sent")
	if err := s.BindTurnToProvider(ctx, "turn-dispatched", "provider-turn-root", testNow); err != nil {
		t.Fatalf("BindTurnToProvider: %v", err)
	}
	// A provisioning retry queues intake before its fresh controller exists.
	if _, err := s.SetSessionProvisionState(ctx, session.ID, domain.SessionProvisionProvisioning, "", testNow); err != nil {
		t.Fatalf("SetSessionProvisionState: %v", err)
	}
	appendTurn(session.ID, "", "turn-intake", "opening brief")

	committedAt := testNow.Add(time.Minute)
	session.ProvisionState = domain.SessionProvisionReady
	session.Metadata.ProviderConversationID = "thread-fresh"
	session.Metadata.ControllerGeneration = "generation-fresh"
	session.UpdatedAt = committedAt
	boundary := domain.ConversationBranch{
		ID: "fresh-provider-boundary", ConversationID: conversation.ID, SessionID: session.ID,
		ProviderConversationID: "thread-fresh", ParentBranchID: rootID,
		ForkAfterSequence: 3, ProviderScopeID: "fresh-provider-boundary", CreatedAt: committedAt,
	}
	if err := s.CommitChatSpawn(ctx, session, boundary); err != nil {
		t.Fatalf("CommitChatSpawn: %v", err)
	}

	snapshot, err := s.LoadConversationSnapshot(ctx, conversation.ID)
	if err != nil {
		t.Fatalf("LoadConversationSnapshot: %v", err)
	}
	want := map[string]string{"turn-dispatched": rootID, "turn-intake": boundary.ID}
	for _, turn := range snapshot.Turns {
		if branch, ok := want[turn.ID]; ok && turn.BranchID != branch {
			t.Fatalf("turn %s branch = %q, want %q", turn.ID, turn.BranchID, branch)
		}
		delete(want, turn.ID)
	}
	if len(want) != 0 {
		t.Fatalf("turns missing from the active timeline: %v", want)
	}
	visible := false
	for _, message := range snapshot.Messages {
		visible = visible || message.TurnID == "turn-intake"
	}
	if !visible {
		t.Fatalf("intake prompt hidden after the move: %+v", snapshot.Messages)
	}
}

func TestCommitChatSpawnRollsBackProviderBoundaryWhenOwnerWriteFails(t *testing.T) {
	ctx := context.Background()
	s, session, conversation := seededChatConversation(t)
	committedAt := testNow.Add(time.Minute)
	sourceHandle := session.Metadata.ProviderConversationID
	sourceGeneration := session.Metadata.ControllerGeneration
	session.Metadata.ProviderConversationID = "thread-fresh"
	session.Metadata.ControllerGeneration = "generation-fresh"
	// The sessions table rejects this during the final write, after the branch
	// insert and head move have run inside the same transaction.
	session.Activity = domain.Activity{State: domain.ActivityState("not-a-state"), LastActivityAt: committedAt}
	session.UpdatedAt = committedAt
	boundary := domain.ConversationBranch{
		ID: "failed-provider-boundary", ConversationID: conversation.ID, SessionID: session.ID,
		ProviderConversationID: "thread-fresh", ParentBranchID: conversation.ActiveBranchID,
		ForkAfterSequence: conversation.LatestSequence, ProviderScopeID: "failed-provider-boundary",
		CreatedAt: committedAt,
	}

	if err := s.CommitChatSpawn(ctx, session, boundary); err == nil {
		t.Fatal("CommitChatSpawn succeeded with an invalid lifecycle owner write")
	}
	gotConversation, err := s.ConversationForSession(ctx, session.ID)
	if err != nil {
		t.Fatalf("ConversationForSession: %v", err)
	}
	if gotConversation.ActiveBranchID != conversation.ActiveBranchID {
		t.Fatalf("active branch after rollback = %q, want source %q",
			gotConversation.ActiveBranchID, conversation.ActiveBranchID)
	}
	if _, err := s.ConversationBranch(ctx, conversation.ID, boundary.ID); !errors.Is(err, domain.ErrNoConversationBranch) {
		t.Fatalf("failed provider boundary lookup error = %v, want ErrNoConversationBranch", err)
	}
	gotSession, found, err := s.GetSession(ctx, session.ID)
	if err != nil || !found {
		t.Fatalf("GetSession: found=%v err=%v", found, err)
	}
	if gotSession.Metadata.ProviderConversationID != sourceHandle ||
		gotSession.Metadata.ControllerGeneration != sourceGeneration {
		t.Fatalf("provider owner after rollback = handle %q generation %q, want %q/%q",
			gotSession.Metadata.ProviderConversationID, gotSession.Metadata.ControllerGeneration,
			sourceHandle, sourceGeneration)
	}
}

func TestCommitChatSpawnRejectsProjectConversationReboundToAnotherSession(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	seedProject(t, s, "chat-rebind")
	source := sampleRecord("chat-rebind")
	source.Mode = domain.SessionModeChat
	source.Metadata.ProviderConversationID = "thread-source"
	source.Metadata.ControllerGeneration = "generation-source"
	source, err := s.CreateSession(ctx, source)
	if err != nil {
		t.Fatalf("Create source session: %v", err)
	}
	conversation, err := s.CreateConversation(ctx, "project-conversation",
		domain.ConversationScopeProject, source.ProjectID, source.ID, testNow)
	if err != nil {
		t.Fatalf("CreateConversation source: %v", err)
	}
	target := sampleRecord("chat-rebind")
	target.Mode = domain.SessionModeChat
	target, err = s.CreateSession(ctx, target)
	if err != nil {
		t.Fatalf("Create target session: %v", err)
	}
	if _, err := s.CreateConversation(ctx, "unused-project-conversation",
		domain.ConversationScopeProject, target.ProjectID, target.ID, testNow.Add(time.Minute)); err != nil {
		t.Fatalf("rebind project conversation: %v", err)
	}

	source.Metadata.ProviderConversationID = "thread-stale-target"
	source.Metadata.ControllerGeneration = "generation-stale-target"
	source.Activity = domain.Activity{State: domain.ActivityIdle, LastActivityAt: testNow.Add(2 * time.Minute)}
	source.UpdatedAt = testNow.Add(2 * time.Minute)
	boundary := domain.ConversationBranch{
		ID: "stale-provider-boundary", ConversationID: conversation.ID, SessionID: source.ID,
		ProviderConversationID: "thread-stale-target", ParentBranchID: conversation.ActiveBranchID,
		ProviderScopeID: "stale-provider-boundary", CreatedAt: testNow.Add(2 * time.Minute),
	}

	err = s.CommitChatSpawn(ctx, source, boundary)
	if err == nil || !strings.Contains(err.Error(), "no longer owned") {
		t.Fatalf("CommitChatSpawn error = %v, want project conversation owner mismatch", err)
	}
	gotConversation, err := s.ConversationForSession(ctx, target.ID)
	if err != nil {
		t.Fatalf("ConversationForSession target: %v", err)
	}
	if gotConversation.ActiveBranchID != conversation.ActiveBranchID {
		t.Fatalf("active branch after stale commit = %q, want source %q",
			gotConversation.ActiveBranchID, conversation.ActiveBranchID)
	}
	if _, err := s.ConversationBranch(ctx, conversation.ID, boundary.ID); !errors.Is(err, domain.ErrNoConversationBranch) {
		t.Fatalf("stale boundary lookup error = %v, want ErrNoConversationBranch", err)
	}
	gotSource, found, err := s.GetSession(ctx, source.ID)
	if err != nil || !found {
		t.Fatalf("GetSession source: found=%v err=%v", found, err)
	}
	if gotSource.Metadata.ProviderConversationID != "thread-source" ||
		gotSource.Metadata.ControllerGeneration != "generation-source" {
		t.Fatalf("stale source owner changed to %q/%q",
			gotSource.Metadata.ProviderConversationID, gotSource.Metadata.ControllerGeneration)
	}
}

func TestRepairIncompleteProjectEditDoesNotTransferProviderOwnerToReboundSession(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	seedProject(t, s, "edit-rebind")

	sourceRecord := sampleRecord("edit-rebind")
	sourceRecord.Mode = domain.SessionModeChat
	sourceRecord.Kind = domain.KindOrchestrator
	sourceRecord.Harness = domain.HarnessClaudeCode
	sourceRecord.Metadata.ProviderConversationID = "claude-source-thread"
	sourceRecord.Metadata.ControllerGeneration = "claude-source-generation"
	source, err := s.CreateSession(ctx, sourceRecord)
	if err != nil {
		t.Fatalf("Create source session: %v", err)
	}
	conversation, err := s.CreateConversation(ctx, "edit-rebind-conversation",
		domain.ConversationScopeProject, source.ProjectID, source.ID, testNow)
	if err != nil {
		t.Fatalf("Create source conversation: %v", err)
	}
	seedBranchTurns(t, s, source, conversation)
	child := domain.ConversationBranch{
		ID: "abandoned-claude-edit", ConversationID: conversation.ID, SessionID: source.ID,
		ProviderConversationID: "claude-child-thread", ParentBranchID: conversation.ActiveBranchID,
		ReplacedTurnID: "turn-2", ForkAfterSequence: 2,
		ProviderScopeID: "claude-child-scope", Strategy: domain.ConversationBranchStrategyApproximateContext,
		CreatedAt: testNow.Add(2 * time.Minute),
	}
	if err := s.CreateAndActivateConversationBranch(ctx, source.ID, child,
		"claude-child-generation", child.CreatedAt); err != nil {
		t.Fatalf("CreateAndActivateConversationBranch: %v", err)
	}

	targetRecord := sampleRecord("edit-rebind")
	targetRecord.Mode = domain.SessionModeChat
	targetRecord.Kind = domain.KindOrchestrator
	targetRecord.Harness = domain.HarnessCodex
	target, err := s.CreateSession(ctx, targetRecord)
	if err != nil {
		t.Fatalf("Create target session: %v", err)
	}
	rebound, err := s.CreateConversation(ctx, "unused-edit-rebind-conversation",
		domain.ConversationScopeProject, target.ProjectID, target.ID, testNow.Add(3*time.Minute))
	if err != nil {
		t.Fatalf("rebind project conversation: %v", err)
	}
	if rebound.ID != conversation.ID {
		t.Fatalf("rebound conversation = %q, want %q", rebound.ID, conversation.ID)
	}

	repaired, restoredOwner, err := s.RepairIncompleteConversationEdit(
		ctx, target.ID, conversation.ID, testNow.Add(4*time.Minute))
	if err != nil {
		t.Fatalf("RepairIncompleteConversationEdit: %v", err)
	}
	if repaired.ID != conversation.ActiveBranchID || restoredOwner {
		t.Fatalf("repair = %+v restoredOwner=%v, want source branch without owner transfer",
			repaired, restoredOwner)
	}
	gotTarget, found, err := s.GetSession(ctx, target.ID)
	if err != nil || !found {
		t.Fatalf("GetSession target: found=%v err=%v", found, err)
	}
	if gotTarget.Metadata.ProviderConversationID != "" || gotTarget.Metadata.ControllerGeneration != "" {
		t.Fatalf("target inherited prior provider owner %q/%q",
			gotTarget.Metadata.ProviderConversationID, gotTarget.Metadata.ControllerGeneration)
	}
	gotConversation, err := s.ConversationForSession(ctx, target.ID)
	if err != nil || gotConversation.ActiveBranchID != conversation.ActiveBranchID {
		t.Fatalf("active branch after repair = %q, want source %q, err=%v",
			gotConversation.ActiveBranchID, conversation.ActiveBranchID, err)
	}
}
