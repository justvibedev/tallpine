package store_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/domain"
)

func assertMessageTexts(t *testing.T, messages []domain.ConversationMessage, want []string) {
	t.Helper()
	got := make([]string, 0, len(messages))
	for _, message := range messages {
		got = append(got, message.Text)
	}
	if len(got) != len(want) {
		t.Fatalf("message texts = %#v, want %#v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("message texts = %#v, want %#v", got, want)
		}
	}
}

func TestConversationBranchSnapshotFollowsOnlyActiveLineage(t *testing.T) {
	ctx := context.Background()
	s, session, conversation := seededChatConversation(t)
	rootID := conversation.ActiveBranchID
	appendBranchPrompt(t, s, session, conversation, "generation-root", "a", "A")
	appendBranchPrompt(t, s, session, conversation, "generation-root", "b", "B")
	appendBranchPrompt(t, s, session, conversation, "generation-root", "c", "C")

	child := domain.ConversationBranch{
		ID: "branch-child", ConversationID: conversation.ID, SessionID: session.ID,
		ProviderConversationID: "thread-child", ParentBranchID: rootID,
		ForkAfterTurnID: "turn-a", ReplacedTurnID: "turn-b", ForkAfterSequence: 1,
		Strategy: domain.ConversationBranchStrategyApproximateContext, ReplayTruncated: true,
	}
	if err := s.CreateConversationBranch(ctx, child, testNow.Add(time.Minute)); err != nil {
		t.Fatalf("CreateConversationBranch child: %v", err)
	}
	activateTestBranch(t, s, session, conversation, child.ID, child.ProviderConversationID, "generation-child")
	appendBranchPrompt(t, s, session, conversation, "generation-child", "b-edited", "B edited")
	appendBranchPrompt(t, s, session, conversation, "generation-child", "c-edited", "C edited")
	if err := s.SettleTurnByID(ctx, "turn-c-edited", domain.TurnStateCompleted, "", testNow); err != nil {
		t.Fatal(err)
	}
	if settled, err := s.LatestVisibleUserTurnSettled(ctx, conversation.ID, session.ID); err != nil || !settled {
		t.Fatalf("latest turn on child branch settled = %v, %v", settled, err)
	}

	childSnapshot, err := s.LoadConversationSnapshot(ctx, conversation.ID)
	if err != nil {
		t.Fatalf("LoadConversationSnapshot child: %v", err)
	}
	assertMessageTexts(t, childSnapshot.Messages, []string{"A", "B edited", "C edited"})

	activateTestBranch(t, s, session, conversation, rootID, "thread-root", "generation-root-2")
	if settled, err := s.LatestVisibleUserTurnSettled(ctx, conversation.ID, session.ID); err != nil || settled {
		t.Fatalf("latest turn on root branch settled = %v, %v", settled, err)
	}
	rootSnapshot, err := s.LoadConversationSnapshot(ctx, conversation.ID)
	if err != nil {
		t.Fatalf("LoadConversationSnapshot root: %v", err)
	}
	assertMessageTexts(t, rootSnapshot.Messages, []string{"A", "B", "C"})
}

func TestConversationBranchSnapshotSupportsNestedLineage(t *testing.T) {
	ctx := context.Background()
	s, session, conversation := seededChatConversation(t)
	rootID := conversation.ActiveBranchID
	appendBranchPrompt(t, s, session, conversation, "generation-root", "a", "A")
	appendBranchPrompt(t, s, session, conversation, "generation-root", "b", "B")

	child := domain.ConversationBranch{
		ID: "branch-child", ConversationID: conversation.ID, SessionID: session.ID,
		ProviderConversationID: "thread-child", ParentBranchID: rootID,
		ForkAfterTurnID: "turn-a", ReplacedTurnID: "turn-b", ForkAfterSequence: 1,
	}
	if err := s.CreateConversationBranch(ctx, child, testNow.Add(time.Minute)); err != nil {
		t.Fatalf("CreateConversationBranch child: %v", err)
	}
	activateTestBranch(t, s, session, conversation, child.ID, child.ProviderConversationID, "generation-child")
	appendBranchPrompt(t, s, session, conversation, "generation-child", "b-edited", "B edited")
	appendBranchPrompt(t, s, session, conversation, "generation-child", "c-edited", "C edited")

	nested := domain.ConversationBranch{
		ID: "branch-nested", ConversationID: conversation.ID, SessionID: session.ID,
		ProviderConversationID: "thread-nested", ParentBranchID: child.ID,
		ForkAfterTurnID: "turn-b-edited", ReplacedTurnID: "turn-c-edited", ForkAfterSequence: 3,
	}
	if err := s.CreateConversationBranch(ctx, nested, testNow.Add(2*time.Minute)); err != nil {
		t.Fatalf("CreateConversationBranch nested: %v", err)
	}
	activateTestBranch(t, s, session, conversation, nested.ID, nested.ProviderConversationID, "generation-nested")
	appendBranchPrompt(t, s, session, conversation, "generation-nested", "c-nested", "C nested")

	snapshot, err := s.LoadConversationSnapshot(ctx, conversation.ID)
	if err != nil {
		t.Fatalf("LoadConversationSnapshot nested: %v", err)
	}
	assertMessageTexts(t, snapshot.Messages, []string{"A", "B edited", "C nested"})
}

func TestConversationBranchSnapshotKeepsTheNarrowestNestedCutoff(t *testing.T) {
	ctx := context.Background()
	s, session, conversation := seededChatConversation(t)
	rootID := conversation.ActiveBranchID
	appendBranchPrompt(t, s, session, conversation, "generation-root", "a", "A")
	appendBranchPrompt(t, s, session, conversation, "generation-root", "b", "B")

	child := domain.ConversationBranch{
		ID: "branch-child", ConversationID: conversation.ID, SessionID: session.ID,
		ProviderConversationID: "thread-child", ParentBranchID: rootID,
		ForkAfterTurnID: "turn-a", ReplacedTurnID: "turn-b", ForkAfterSequence: 1,
	}
	if err := s.CreateConversationBranch(ctx, child, testNow.Add(time.Minute)); err != nil {
		t.Fatalf("CreateConversationBranch child: %v", err)
	}
	activateTestBranch(t, s, session, conversation, child.ID, child.ProviderConversationID, "generation-child")
	appendBranchPrompt(t, s, session, conversation, "generation-child", "b-edited", "B edited")

	// Editing A from the child branch cuts the entire lineage at sequence zero.
	// The child's older root cutoff must not widen that boundary and leak A back in.
	nested := domain.ConversationBranch{
		ID: "branch-nested", ConversationID: conversation.ID, SessionID: session.ID,
		ProviderConversationID: "thread-nested", ParentBranchID: child.ID,
		ReplacedTurnID: "turn-a", ForkAfterSequence: 0,
	}
	if err := s.CreateConversationBranch(ctx, nested, testNow.Add(2*time.Minute)); err != nil {
		t.Fatalf("CreateConversationBranch nested: %v", err)
	}
	activateTestBranch(t, s, session, conversation, nested.ID, nested.ProviderConversationID, "generation-nested")
	appendBranchPrompt(t, s, session, conversation, "generation-nested", "a-nested", "A nested")

	snapshot, err := s.LoadConversationSnapshot(ctx, conversation.ID)
	if err != nil {
		t.Fatalf("LoadConversationSnapshot nested: %v", err)
	}
	assertMessageTexts(t, snapshot.Messages, []string{"A nested"})
}

func TestConversationBranchPageDoesNotLeakSiblingAtBoundary(t *testing.T) {
	ctx := context.Background()
	s, session, conversation := seededChatConversation(t)
	rootID := conversation.ActiveBranchID
	appendBranchPrompt(t, s, session, conversation, "generation-root", "a", "A")
	appendBranchPrompt(t, s, session, conversation, "generation-root", "b", "B")
	appendBranchPrompt(t, s, session, conversation, "generation-root", "c", "C")
	child := domain.ConversationBranch{
		ID: "branch-child", ConversationID: conversation.ID, SessionID: session.ID,
		ProviderConversationID: "thread-child", ParentBranchID: rootID,
		ForkAfterTurnID: "turn-a", ReplacedTurnID: "turn-b", ForkAfterSequence: 1,
		Strategy: domain.ConversationBranchStrategyApproximateContext, ReplayTruncated: true,
	}
	if err := s.CreateConversationBranch(ctx, child, testNow.Add(time.Minute)); err != nil {
		t.Fatalf("CreateConversationBranch child: %v", err)
	}
	activateTestBranch(t, s, session, conversation, child.ID, child.ProviderConversationID, "generation-child")
	appendBranchPrompt(t, s, session, conversation, "generation-child", "b-edited", "B edited")
	appendBranchPrompt(t, s, session, conversation, "generation-child", "c-edited", "C edited")

	page, err := s.LoadConversationSnapshotPage(ctx, conversation.ID, 0, 2)
	if err != nil {
		t.Fatalf("LoadConversationSnapshotPage: %v", err)
	}
	assertMessageTexts(t, page.Messages, []string{"B edited", "C edited"})
	if page.ActiveBranch.ID != child.ID ||
		page.ActiveBranch.Strategy != domain.ConversationBranchStrategyApproximateContext ||
		!page.ActiveBranch.ReplayTruncated {
		t.Fatalf("page active branch = %+v", page.ActiveBranch)
	}
	older, err := s.LoadConversationSnapshotPage(ctx, conversation.ID, page.OldestSequence, 2)
	if err != nil {
		t.Fatalf("LoadConversationSnapshotPage older: %v", err)
	}
	assertMessageTexts(t, older.Messages, []string{"A"})
	if older.ActiveBranch.ID != child.ID || older.ActiveBranch.Strategy != child.Strategy {
		t.Fatalf("older page active branch = %+v", older.ActiveBranch)
	}
}

func TestConversationSnapshotEditFloorFollowsActiveProviderBinding(t *testing.T) {
	ctx := context.Background()
	s, session, conversation := seededChatConversation(t)
	rootID := conversation.ActiveBranchID
	appendBranchPrompt(t, s, session, conversation, "generation-root", "a", "A")
	appendBranchPrompt(t, s, session, conversation, "generation-root", "b", "B")

	conversation, err := s.ConversationForSession(ctx, session.ID)
	if err != nil {
		t.Fatalf("ConversationForSession before boundary: %v", err)
	}
	boundary := domain.ConversationBranch{
		ID: "provider-boundary", ConversationID: conversation.ID, SessionID: session.ID,
		ProviderConversationID: "thread-next", ParentBranchID: rootID,
		ForkAfterSequence: conversation.LatestSequence, ProviderScopeID: "provider-boundary",
	}
	if err := s.CreateConversationBranch(ctx, boundary, testNow.Add(time.Minute)); err != nil {
		t.Fatalf("CreateConversationBranch boundary: %v", err)
	}
	activateTestBranch(t, s, session, conversation, boundary.ID, boundary.ProviderConversationID, "generation-next")
	appendBranchPrompt(t, s, session, conversation, "generation-next", "c", "C")

	snapshot, err := s.LoadConversationSnapshot(ctx, conversation.ID)
	if err != nil {
		t.Fatalf("LoadConversationSnapshot boundary: %v", err)
	}
	if snapshot.EditFloorSequence != boundary.ForkAfterSequence {
		t.Fatalf("full edit floor = %d, want provider boundary %d",
			snapshot.EditFloorSequence, boundary.ForkAfterSequence)
	}
	page, err := s.LoadConversationSnapshotPage(ctx, conversation.ID, 0, 2)
	if err != nil {
		t.Fatalf("LoadConversationSnapshotPage boundary: %v", err)
	}
	if page.EditFloorSequence != boundary.ForkAfterSequence {
		t.Fatalf("page edit floor = %d, want provider boundary %d",
			page.EditFloorSequence, boundary.ForkAfterSequence)
	}

	activateTestBranch(t, s, session, conversation, rootID, "thread-root", "generation-root-2")
	root, err := s.LoadConversationSnapshot(ctx, conversation.ID)
	if err != nil {
		t.Fatalf("LoadConversationSnapshot root: %v", err)
	}
	if root.EditFloorSequence != 0 {
		t.Fatalf("root edit floor = %d, want 0", root.EditFloorSequence)
	}
}

func TestConversationBranchPointDescribesSiblingNavigation(t *testing.T) {
	ctx := context.Background()
	s, session, conversation := seededChatConversation(t)
	rootID := conversation.ActiveBranchID
	appendBranchPrompt(t, s, session, conversation, "generation-root", "a", "A")
	appendBranchPrompt(t, s, session, conversation, "generation-root", "b", "B")

	for index, branchID := range []string{"branch-child-1", "branch-child-2"} {
		providerID := "thread-child-" + fmt.Sprint(index+1)
		branch := domain.ConversationBranch{
			ID: branchID, ConversationID: conversation.ID, SessionID: session.ID,
			ProviderConversationID: providerID, ParentBranchID: rootID,
			ForkAfterTurnID: "turn-a", ReplacedTurnID: "turn-b", ForkAfterSequence: 1,
		}
		if err := s.CreateConversationBranch(ctx, branch, testNow.Add(time.Duration(index+1)*time.Minute)); err != nil {
			t.Fatalf("CreateConversationBranch %s: %v", branchID, err)
		}
		activateTestBranch(t, s, session, conversation, branchID, providerID, "generation-"+branchID)
		replacement := "replacement-" + fmt.Sprint(index+1)
		appendBranchPrompt(t, s, session, conversation, "generation-"+branchID, replacement, "B edited")
		if err := s.UpdateConversationBranchReplacement(ctx, branchID, "turn-"+replacement); err != nil {
			t.Fatalf("UpdateConversationBranchReplacement %s: %v", branchID, err)
		}
	}

	snapshot, err := s.LoadConversationSnapshot(ctx, conversation.ID)
	if err != nil {
		t.Fatalf("LoadConversationSnapshot: %v", err)
	}
	var point *domain.ConversationBranchPoint
	for i := range snapshot.BranchPoints {
		if snapshot.BranchPoints[i].TurnID == "turn-replacement-2" {
			point = &snapshot.BranchPoints[i]
			break
		}
	}
	if point == nil {
		t.Fatalf("branch points = %+v", snapshot.BranchPoints)
		return
	}
	if point.Position != 3 || point.Total != 3 || point.PreviousBranchID != "branch-child-1" || point.NextBranchID != "" {
		t.Fatalf("active child branch point = %+v", *point)
	}

	activateTestBranch(t, s, session, conversation, rootID, "thread-root", "generation-root-2")
	snapshot, err = s.LoadConversationSnapshot(ctx, conversation.ID)
	if err != nil {
		t.Fatalf("LoadConversationSnapshot root: %v", err)
	}
	point = nil
	for i := range snapshot.BranchPoints {
		if snapshot.BranchPoints[i].TurnID == "turn-b" {
			point = &snapshot.BranchPoints[i]
			break
		}
	}
	if point == nil || point.Position != 1 || point.Total != 3 || point.PreviousBranchID != "" || point.NextBranchID != "branch-child-1" {
		t.Fatalf("root branch point = %+v, all = %+v", point, snapshot.BranchPoints)
	}
}

func TestConversationBranchPointFlattensRepeatedEditsOfAReplacement(t *testing.T) {
	ctx := context.Background()
	s, session, conversation := seededChatConversation(t)
	rootID := conversation.ActiveBranchID
	appendBranchPrompt(t, s, session, conversation, "generation-root", "a", "A")
	appendBranchPrompt(t, s, session, conversation, "generation-root", "b", "B")

	first := domain.ConversationBranch{
		ID: "branch-first", ConversationID: conversation.ID, SessionID: session.ID,
		ProviderConversationID: "thread-first", ParentBranchID: rootID,
		ForkAfterTurnID: "turn-a", ReplacedTurnID: "turn-b", ForkAfterSequence: 1,
	}
	if err := s.CreateConversationBranch(ctx, first, testNow.Add(time.Minute)); err != nil {
		t.Fatalf("CreateConversationBranch first: %v", err)
	}
	activateTestBranch(t, s, session, conversation, first.ID, first.ProviderConversationID, "generation-first")
	appendBranchPrompt(t, s, session, conversation, "generation-first", "b-first", "B first edit")
	if err := s.UpdateConversationBranchReplacement(ctx, first.ID, "turn-b-first"); err != nil {
		t.Fatalf("UpdateConversationBranchReplacement first: %v", err)
	}

	second := domain.ConversationBranch{
		ID: "branch-second", ConversationID: conversation.ID, SessionID: session.ID,
		ProviderConversationID: "thread-second", ParentBranchID: first.ID,
		ForkAfterTurnID: "turn-a", ReplacedTurnID: "turn-b-first", ForkAfterSequence: 1,
	}
	if err := s.CreateConversationBranch(ctx, second, testNow.Add(2*time.Minute)); err != nil {
		t.Fatalf("CreateConversationBranch second: %v", err)
	}
	activateTestBranch(t, s, session, conversation, second.ID, second.ProviderConversationID, "generation-second")
	appendBranchPrompt(t, s, session, conversation, "generation-second", "b-second", "B second edit")
	if err := s.UpdateConversationBranchReplacement(ctx, second.ID, "turn-b-second"); err != nil {
		t.Fatalf("UpdateConversationBranchReplacement second: %v", err)
	}

	snapshot, err := s.LoadConversationSnapshot(ctx, conversation.ID)
	if err != nil {
		t.Fatalf("LoadConversationSnapshot: %v", err)
	}
	points := make(map[string]domain.ConversationBranchPoint, len(snapshot.BranchPoints))
	for _, point := range snapshot.BranchPoints {
		points[point.TurnID] = point
	}
	if len(points) != 3 {
		t.Fatalf("branch points = %+v, want one three-way edit group", snapshot.BranchPoints)
	}
	if point := points["turn-b"]; point.Position != 1 || point.Total != 3 || point.NextBranchID != first.ID {
		t.Fatalf("original branch point = %+v", point)
	}
	if point := points["turn-b-first"]; point.Position != 2 || point.Total != 3 ||
		point.PreviousBranchID != rootID || point.NextBranchID != second.ID {
		t.Fatalf("first edit branch point = %+v", point)
	}
	if point := points["turn-b-second"]; point.Position != 3 || point.Total != 3 || point.PreviousBranchID != first.ID {
		t.Fatalf("second edit branch point = %+v", point)
	}
}
