package store_test

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/storage/sqlite/store"
)

func activitySummaries(activities []domain.ConversationActivity) []string {
	out := make([]string, 0, len(activities))
	for _, activity := range activities {
		out = append(out, activity.Summary)
	}
	return out
}

func turnIDs(turns []domain.ConversationTurn) []string {
	out := make([]string, 0, len(turns))
	for _, turn := range turns {
		out = append(out, turn.ID)
	}
	return out
}

func TestProviderArchiveAndProjectionCommitAtomically(t *testing.T) {
	s, session, conversation := conversationFixture(t)
	ctx := context.Background()
	projectionErr := errors.New("projection failed")

	_, err := s.ProjectProviderEvent(ctx, conversation, session, "gen-1", "event-1", "activity.started", `{}`,
		histClock, func(txCtx context.Context) error {
			if err := s.UpsertActivity(txCtx, conversation, "", domain.ConversationActivity{
				ID: "activity-1", Kind: domain.ActivityKindCommand,
				Status: domain.ActivityStatusRunning, Summary: "go test",
			}, histClock); err != nil {
				return err
			}
			return projectionErr
		})
	if !errors.Is(err, projectionErr) {
		t.Fatalf("ProjectProviderEvent error = %v, want projection failure", err)
	}
	events, err := s.ProviderEventsSince(ctx, conversation, 0, 10)
	if err != nil || len(events) != 0 {
		t.Fatalf("rolled-back archive = %+v, %v; want none", events, err)
	}
	snapshot, err := s.LoadConversationSnapshot(ctx, conversation)
	if err != nil || len(snapshot.Activities) != 0 {
		t.Fatalf("rolled-back projection activities = %+v, %v; want none", snapshot.Activities, err)
	}
}

func TestStaleControllerGenerationDropsArchiveAndProjection(t *testing.T) {
	s, session, conversation := conversationFixture(t)
	ctx := context.Background()
	projected := 0

	applied, err := s.ProjectProviderEvent(ctx, conversation, session, "stale-generation", "event-1",
		"message.delta", `{}`, histClock, func(context.Context) error {
			projected++
			return nil
		})
	if err != nil {
		t.Fatalf("ProjectProviderEvent: %v", err)
	}
	if applied || projected != 0 {
		t.Fatalf("stale event applied=%v projection count=%d, want false/0", applied, projected)
	}
	events, err := s.ProviderEventsSince(ctx, conversation, 0, 10)
	if err != nil || len(events) != 0 {
		t.Fatalf("stale archive = %+v, %v; want none", events, err)
	}
}

func TestProviderEventIdentityDeduplicatesTheWholeProjection(t *testing.T) {
	s, session, conversation := conversationFixture(t)
	ctx := context.Background()
	projected := 0
	project := func(context.Context) error {
		projected++
		return nil
	}
	for range 2 {
		if _, err := s.ProjectProviderEvent(ctx, conversation, session, "gen-1", "provider-event-1", "turn.started", `{}`,
			histClock, project); err != nil {
			t.Fatalf("ProjectProviderEvent: %v", err)
		}
	}
	if projected != 1 {
		t.Fatalf("projection count = %d, want 1", projected)
	}
	events, err := s.ProviderEventsSince(ctx, conversation, 0, 10)
	if err != nil || len(events) != 1 {
		t.Fatalf("events = %+v, %v; want one", events, err)
	}
}

func TestCommandOutputStopsChangingAfterTruncation(t *testing.T) {
	s, _, conversation := conversationFixture(t)
	ctx := context.Background()
	if err := s.UpsertActivity(ctx, conversation, "provider-turn-1", domain.ConversationActivity{
		ID:             "activity-output-cap",
		Kind:           domain.ActivityKindCommand,
		Status:         domain.ActivityStatusRunning,
		Summary:        "npm run dev",
		ProviderItemID: "exec-output-cap",
	}, histClock); err != nil {
		t.Fatalf("seed command activity: %v", err)
	}

	truncatedAt := histClock.Add(time.Second)
	found, err := s.AppendCommandOutput(ctx, conversation, "exec-output-cap",
		strings.Repeat("x", store.MaxCommandOutputChars+1), truncatedAt)
	if err != nil || !found {
		t.Fatalf("append output through cap: found=%v err=%v", found, err)
	}

	snapshot, err := s.LoadConversationSnapshot(ctx, conversation)
	if err != nil {
		t.Fatalf("load capped snapshot: %v", err)
	}
	if len(snapshot.Activities) != 1 {
		t.Fatalf("activities = %d, want 1", len(snapshot.Activities))
	}
	capped := snapshot.Activities[0]
	if len(capped.CommandOutput) != store.MaxCommandOutputChars || !capped.CommandOutputTruncated {
		t.Fatalf("capped output = %d chars truncated=%v, want %d/true",
			len(capped.CommandOutput), capped.CommandOutputTruncated, store.MaxCommandOutputChars)
	}
	cdcAfterCap, err := s.LatestSeq(ctx)
	if err != nil {
		t.Fatalf("read CDC head after cap: %v", err)
	}

	found, err = s.AppendCommandOutput(ctx, conversation, "exec-output-cap", "still running\n", truncatedAt.Add(time.Second))
	if err != nil || !found {
		t.Fatalf("append output after cap: found=%v err=%v", found, err)
	}
	snapshot, err = s.LoadConversationSnapshot(ctx, conversation)
	if err != nil {
		t.Fatalf("load snapshot after capped delta: %v", err)
	}
	after := snapshot.Activities[0]
	if after.CommandOutput != capped.CommandOutput || !after.CommandOutputTruncated {
		t.Fatalf("capped output changed after another delta: len=%d truncated=%v",
			len(after.CommandOutput), after.CommandOutputTruncated)
	}
	if after.Revision != capped.Revision {
		t.Errorf("revision after capped delta = %d, want unchanged %d", after.Revision, capped.Revision)
	}
	if !after.UpdatedAt.Equal(capped.UpdatedAt) {
		t.Errorf("updated_at after capped delta = %s, want unchanged %s", after.UpdatedAt, capped.UpdatedAt)
	}
	cdcAfterNoop, err := s.LatestSeq(ctx)
	if err != nil {
		t.Fatalf("read CDC head after capped delta: %v", err)
	}
	if cdcAfterNoop != cdcAfterCap {
		t.Errorf("CDC head after capped delta = %d, want unchanged %d", cdcAfterNoop, cdcAfterCap)
	}
}

func TestActivityStreamedTextStopsChangingAfterTruncation(t *testing.T) {
	s, _, conversation := conversationFixture(t)
	ctx := context.Background()
	if err := s.UpsertActivity(ctx, conversation, "provider-turn-1", domain.ConversationActivity{
		ID:             "activity-text-cap",
		Kind:           domain.ActivityKindReasoning,
		Status:         domain.ActivityStatusRunning,
		Summary:        "Reasoning",
		ProviderItemID: "reasoning-text-cap",
	}, histClock); err != nil {
		t.Fatalf("seed reasoning activity: %v", err)
	}

	truncatedAt := histClock.Add(time.Second)
	found, err := s.AppendActivityStreamedText(ctx, conversation, "reasoning-text-cap",
		strings.Repeat("x", store.MaxStreamedTextChars+1), truncatedAt)
	if err != nil || !found {
		t.Fatalf("append streamed text through cap: found=%v err=%v", found, err)
	}
	snapshot, err := s.LoadConversationSnapshot(ctx, conversation)
	if err != nil {
		t.Fatalf("load capped snapshot: %v", err)
	}
	if len(snapshot.Activities) != 1 {
		t.Fatalf("activities = %d, want 1", len(snapshot.Activities))
	}
	capped := snapshot.Activities[0]
	if len(capped.StreamedText) != store.MaxStreamedTextChars || !capped.StreamedTextTruncated {
		t.Fatalf("capped streamed text = %d chars truncated=%v, want %d/true",
			len(capped.StreamedText), capped.StreamedTextTruncated, store.MaxStreamedTextChars)
	}
	cdcAfterCap, err := s.LatestSeq(ctx)
	if err != nil {
		t.Fatalf("read CDC head after cap: %v", err)
	}

	found, err = s.AppendActivityStreamedText(ctx, conversation, "reasoning-text-cap",
		"still reasoning", truncatedAt.Add(time.Second))
	if err != nil || !found {
		t.Fatalf("append streamed text after cap: found=%v err=%v", found, err)
	}
	snapshot, err = s.LoadConversationSnapshot(ctx, conversation)
	if err != nil {
		t.Fatalf("load snapshot after capped delta: %v", err)
	}
	after := snapshot.Activities[0]
	if after.StreamedText != capped.StreamedText || !after.StreamedTextTruncated {
		t.Fatalf("capped streamed text changed after another delta: len=%d truncated=%v",
			len(after.StreamedText), after.StreamedTextTruncated)
	}
	if after.Revision != capped.Revision {
		t.Errorf("revision after capped delta = %d, want unchanged %d", after.Revision, capped.Revision)
	}
	if !after.UpdatedAt.Equal(capped.UpdatedAt) {
		t.Errorf("updated_at after capped delta = %s, want unchanged %s", after.UpdatedAt, capped.UpdatedAt)
	}
	cdcAfterNoop, err := s.LatestSeq(ctx)
	if err != nil {
		t.Fatalf("read CDC head after capped delta: %v", err)
	}
	if cdcAfterNoop != cdcAfterCap {
		t.Errorf("CDC head after capped delta = %d, want unchanged %d", cdcAfterNoop, cdcAfterCap)
	}
}

func TestConversationSnapshotPagesCombinedTimelineBySequence(t *testing.T) {
	s, session, conversation := conversationFixture(t)
	ctx := context.Background()
	for i, text := range []string{"one", "two", "three", "four", "five"} {
		turnID := fmt.Sprintf("turn-page-%d", i+1)
		created, err := s.AppendUserMessage(ctx, conversation, session, "gen-1", domain.ConversationMessage{
			ID: turnID + "-message", Text: text, Origin: domain.MessageOriginHuman,
		}, turnID, histClock.Add(time.Duration(i)*time.Second))
		if err != nil || !created {
			t.Fatalf("append %s: created=%v err=%v", text, created, err)
		}
	}

	newest, err := s.LoadConversationSnapshotPage(ctx, conversation, 0, 2)
	if err != nil {
		t.Fatalf("newest page: %v", err)
	}
	if got := []string{newest.Messages[0].Text, newest.Messages[1].Text}; !reflect.DeepEqual(got, []string{"four", "five"}) {
		t.Fatalf("newest messages = %v", got)
	}
	if !newest.HasMoreBefore || newest.OldestSequence != 4 {
		t.Fatalf("newest cursor = (%d, %v), want (4, true)", newest.OldestSequence, newest.HasMoreBefore)
	}

	older, err := s.LoadConversationSnapshotPage(ctx, conversation, newest.OldestSequence, 2)
	if err != nil {
		t.Fatalf("older page: %v", err)
	}
	if got := []string{older.Messages[0].Text, older.Messages[1].Text}; !reflect.DeepEqual(got, []string{"two", "three"}) {
		t.Fatalf("older messages = %v", got)
	}
}

func TestConversationSnapshotKeepsHumanPromptFactOutsidePage(t *testing.T) {
	s, session, conversation := conversationFixture(t)
	ctx := context.Background()
	for _, origin := range []domain.MessageOrigin{domain.MessageOriginHuman, domain.MessageOriginAutomation} {
		turnID := "turn-" + string(origin)
		created, err := s.AppendUserMessage(ctx, conversation, session, "gen-1", domain.ConversationMessage{
			ID: "message-" + string(origin), Text: "finish the task", Origin: origin,
		}, turnID, histClock)
		if err != nil || !created {
			t.Fatalf("append %s: created=%v err=%v", origin, created, err)
		}
		if err := s.BindTurnToProvider(ctx, turnID, "provider-"+string(origin), histClock); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < store.DefaultConversationPageSize; i++ {
		providerID := "provider-human"
		if i == store.DefaultConversationPageSize-1 {
			providerID = "provider-automation"
		}
		if err := s.UpsertActivity(ctx, conversation, providerID, domain.ConversationActivity{
			ID: fmt.Sprintf("activity-%d", i), Kind: domain.ActivityKindCommand,
			Status: domain.ActivityStatusCompleted, Summary: "go test",
		}, histClock.Add(time.Duration(i+1)*time.Second)); err != nil {
			t.Fatal(err)
		}
	}
	for _, turnID := range []string{"turn-human", "turn-automation"} {
		if err := s.SettleTurnByID(ctx, turnID, domain.TurnStateFailed, "Usage limit reached; resets in 1 hour", histClock); err != nil {
			t.Fatal(err)
		}
	}

	page, err := s.LoadConversationSnapshotPage(ctx, conversation, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Messages) != 0 || len(page.Activities) != store.DefaultConversationPageSize || !page.HasMoreBefore {
		t.Fatalf("default page: messages=%d activities=%d hasMore=%v", len(page.Messages), len(page.Activities), page.HasMoreBefore)
	}
	whole, err := s.LoadConversationSnapshot(ctx, conversation)
	if err != nil {
		t.Fatal(err)
	}
	older, err := s.LoadConversationSnapshotPage(ctx, conversation, page.OldestSequence, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(whole.Messages) != 2 || len(older.Messages) != 2 {
		t.Fatalf("durable prompts: unbounded=%d older-page=%d", len(whole.Messages), len(older.Messages))
	}
	for name, snapshot := range map[string]store.ConversationSnapshot{"default page": page, "unbounded": whole, "older page": older} {
		if len(snapshot.Turns) != 2 {
			t.Fatalf("%s turns=%d, want both failed turns", name, len(snapshot.Turns))
		}
		for _, turn := range snapshot.Turns {
			wantHuman := turn.ID == "turn-human"
			if turn.State != domain.TurnStateFailed || turn.HasHumanPrompt != wantHuman {
				t.Errorf("%s turn=%s state=%s hasHumanPrompt=%v, want failed/%v", name, turn.ID, turn.State, turn.HasHumanPrompt, wantHuman)
			}
		}
	}
}

func TestProjectConversationPageStartsAtCurrentContextReset(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	seedProject(t, s, "project-reset")

	firstRecord := sampleRecord("project-reset")
	firstRecord.Kind = domain.KindOrchestrator
	firstRecord.Mode = domain.SessionModeChat
	first, err := s.CreateSession(ctx, firstRecord)
	if err != nil {
		t.Fatalf("create first orchestrator: %v", err)
	}
	conversation, err := s.CreateConversation(ctx, "project-reset-conversation", domain.ConversationScopeProject,
		"project-reset", first.ID, histClock)
	if err != nil {
		t.Fatalf("create project conversation: %v", err)
	}
	seedSettledHistoryTurn(t, s, conversation.ID, first.ID, "gen-1", histClock.Add(time.Second))
	if err := s.UpsertActivity(ctx, conversation.ID, "", domain.ConversationActivity{
		ID: "old-activity", Kind: domain.ActivityKindSystem, Status: domain.ActivityStatusCompleted,
		Summary: "old project activity", ProviderItemID: "old-project-history",
	}, histClock.Add(2*time.Second)); err != nil {
		t.Fatalf("append old activity: %v", err)
	}

	secondRecord := sampleRecord("project-reset")
	secondRecord.Kind = domain.KindOrchestrator
	secondRecord.Mode = domain.SessionModeChat
	second, err := s.CreateSession(ctx, secondRecord)
	if err != nil {
		t.Fatalf("create replacement orchestrator: %v", err)
	}
	rebound, err := s.CreateConversation(ctx, "unused-replacement-conversation", domain.ConversationScopeProject,
		"project-reset", second.ID, histClock.Add(3*time.Second))
	if err != nil {
		t.Fatalf("rebind project conversation: %v", err)
	}
	if rebound.ID != conversation.ID {
		t.Fatalf("rebound conversation = %q, want %q", rebound.ID, conversation.ID)
	}
	pending, err := s.LoadConversationSnapshotPage(ctx, conversation.ID, 0, 10)
	if err != nil {
		t.Fatalf("pending reset page: %v", err)
	}
	if len(pending.Messages) != 0 || len(pending.Activities) != 0 || len(pending.Turns) != 0 || pending.HasMoreBefore {
		t.Fatalf("pending reset page = messages %#v activities %#v turns %#v hasMore %v, want empty",
			pending.Messages, pending.Activities, pending.Turns, pending.HasMoreBefore)
	}
	if err := s.UpsertActivity(ctx, conversation.ID, "", domain.ConversationActivity{
		ID: "context-reset", Kind: domain.ActivityKindSystem, Status: domain.ActivityStatusCompleted,
		Summary:        "Started a fresh agent context.",
		ProviderItemID: domain.ConversationContextResetProviderItemID(second.ID),
	}, histClock.Add(4*time.Second)); err != nil {
		t.Fatalf("append reset boundary: %v", err)
	}
	if _, err := s.AppendUserMessage(ctx, conversation.ID, second.ID, "gen-2", domain.ConversationMessage{
		ID: "fresh-message", Text: "fresh orchestrator work", Origin: domain.MessageOriginHuman,
	}, "fresh-turn", histClock.Add(5*time.Second)); err != nil {
		t.Fatalf("append fresh message: %v", err)
	}

	page, err := s.LoadConversationSnapshotPage(ctx, conversation.ID, 0, 10)
	if err != nil {
		t.Fatalf("LoadConversationSnapshotPage: %v", err)
	}
	if got := texts(page.Messages); !reflect.DeepEqual(got, []string{"fresh orchestrator work"}) {
		t.Fatalf("page messages = %v", got)
	}
	if got := activitySummaries(page.Activities); len(got) != 0 {
		t.Fatalf("page activities = %v", got)
	}
	if got := turnIDs(page.Turns); !reflect.DeepEqual(got, []string{"fresh-turn"}) {
		t.Fatalf("page turns = %v", got)
	}
	if page.HasMoreBefore {
		t.Fatalf("page HasMoreBefore = true; old orchestrator history must not be pageable from replacement")
	}

	older, err := s.LoadConversationSnapshotPage(ctx, conversation.ID, page.OldestSequence, 10)
	if err != nil {
		t.Fatalf("older page: %v", err)
	}
	if len(older.Messages) != 0 || len(older.Activities) != 0 || older.HasMoreBefore {
		t.Fatalf("older page = messages %#v activities %#v hasMore %v, want empty at reset boundary",
			older.Messages, older.Activities, older.HasMoreBefore)
	}
	if older.ActiveBranch.ID != conversation.ActiveBranchID {
		t.Fatalf("older page active branch = %q, want %q", older.ActiveBranch.ID, conversation.ActiveBranchID)
	}
}

func TestProjectConversationFreshContextRebindWritesResetBoundaryAtomically(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	seedProject(t, s, "project-atomic-reset")

	firstRecord := sampleRecord("project-atomic-reset")
	firstRecord.Kind = domain.KindOrchestrator
	firstRecord.Mode = domain.SessionModeChat
	first, err := s.CreateSession(ctx, firstRecord)
	if err != nil {
		t.Fatalf("create first orchestrator: %v", err)
	}
	conversation, err := s.CreateConversation(ctx, "project-atomic-conversation", domain.ConversationScopeProject,
		"project-atomic-reset", first.ID, histClock)
	if err != nil {
		t.Fatalf("create project conversation: %v", err)
	}
	seedSettledHistoryTurn(t, s, conversation.ID, first.ID, "gen-1", histClock.Add(time.Second))

	secondRecord := sampleRecord("project-atomic-reset")
	secondRecord.Kind = domain.KindOrchestrator
	secondRecord.Mode = domain.SessionModeChat
	second, err := s.CreateSession(ctx, secondRecord)
	if err != nil {
		t.Fatalf("create replacement orchestrator: %v", err)
	}
	rebound, err := s.CreateProjectConversationWithContextReset(ctx, "unused-atomic-conversation",
		"project-atomic-reset", second.ID, domain.ConversationActivity{
			ID: "context-reset", Kind: domain.ActivityKindSystem, Status: domain.ActivityStatusCompleted,
			Summary:        "Agent context reset.",
			ProviderItemID: domain.ConversationContextResetProviderItemID(second.ID),
		}, histClock.Add(2*time.Second))
	if err != nil {
		t.Fatalf("atomic rebind: %v", err)
	}
	if rebound.ID != conversation.ID {
		t.Fatalf("rebound conversation = %q, want %q", rebound.ID, conversation.ID)
	}
	page, err := s.LoadConversationSnapshotPage(ctx, conversation.ID, 0, 10)
	if err != nil {
		t.Fatalf("LoadConversationSnapshotPage: %v", err)
	}
	if len(page.Messages) != 0 || len(page.Activities) != 0 || len(page.Turns) != 0 || page.HasMoreBefore {
		t.Fatalf("page after atomic reset = messages %#v activities %#v turns %#v hasMore %v, want empty",
			page.Messages, page.Activities, page.Turns, page.HasMoreBefore)
	}
}

func TestConversationSnapshotRetainsProviderCost(t *testing.T) {
	s, _, conversation := conversationFixture(t)
	cost := 1.25
	if err := s.RecordUsage(context.Background(), conversation, domain.ConversationUsage{
		ContextUsed:   25,
		ContextWindow: 100,
		Cost:          &cost,
		Currency:      "USD",
	}); err != nil {
		t.Fatalf("RecordUsage: %v", err)
	}

	snapshot, err := s.LoadConversationSnapshot(context.Background(), conversation)
	if err != nil {
		t.Fatalf("LoadConversationSnapshot: %v", err)
	}
	if snapshot.Conversation.Usage == nil || snapshot.Conversation.Usage.Cost == nil ||
		*snapshot.Conversation.Usage.Cost != cost || snapshot.Conversation.Usage.Currency != "USD" {
		t.Fatalf("usage = %#v", snapshot.Conversation.Usage)
	}
}
