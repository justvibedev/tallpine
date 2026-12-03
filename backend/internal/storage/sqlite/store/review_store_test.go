package store_test

import (
	"context"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/domain"
)

func TestCreateReviewConversationClaimsChatMode(t *testing.T) {
	s, ctx, rec, now := sessionFixture(t)
	review := domain.Review{
		ID: "rev-chat", SessionID: rec.ID, ProjectID: rec.ProjectID,
		Harness: domain.ReviewerCodex, CreatedAt: now, UpdatedAt: now,
	}
	if err := s.UpsertReview(ctx, review); err != nil {
		t.Fatalf("upsert review: %v", err)
	}

	conversation, err := s.CreateReviewConversation(ctx, "conv-review", review.ID, rec.ProjectID, rec.ID, now)
	if err != nil {
		t.Fatalf("create reviewer conversation: %v", err)
	}
	if conversation.ReviewID != review.ID || conversation.SessionID != rec.ID {
		t.Fatalf("reviewer conversation = %+v", conversation)
	}

	got, ok, err := s.GetReviewByID(ctx, review.ID)
	if err != nil || !ok {
		t.Fatalf("get review after chat claim: ok=%v err=%v", ok, err)
	}
	if got.InterfaceMode != domain.ReviewerInterfaceChat {
		t.Fatalf("interface mode = %q, want chat", got.InterfaceMode)
	}

	// Engine refreshes omit the mode; they must not demote an established Chat
	// reviewer back to the legacy TUI surface.
	review.UpdatedAt = now.Add(time.Second)
	if err := s.UpsertReview(ctx, review); err != nil {
		t.Fatalf("refresh review: %v", err)
	}
	got, _, err = s.GetReviewByID(ctx, review.ID)
	if err != nil {
		t.Fatalf("get refreshed review: %v", err)
	}
	if got.InterfaceMode != domain.ReviewerInterfaceChat {
		t.Fatalf("refreshed interface mode = %q, want chat", got.InterfaceMode)
	}
	if claimed, err := s.ClaimReviewChatController(ctx, review.ID, "provider-1", "generation-1", now.Add(2*time.Second)); err != nil || !claimed {
		t.Fatalf("claim reviewer controller: claimed=%v err=%v", claimed, err)
	}
}

func TestRestoreReviewLaunchStateRecoversIdentifiersClearedForModeSwitch(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	seedProject(t, s, "review-rollback")
	session, err := s.CreateSession(ctx, sampleRecord("review-rollback"))
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	review := domain.Review{ID: "review-rollback", SessionID: session.ID, ProjectID: session.ProjectID,
		Harness: domain.ReviewerCodex, InterfaceMode: domain.ReviewerInterfaceChat,
		ReviewerHandleID: "review-chat:review-rollback", AgentSessionID: "provider-1",
		ReviewerLaunchID: "launch-1", ProviderConversationID: "provider-1", ControllerGeneration: "generation-1",
		ReviewerActivityState: domain.ActivityActive, CreatedAt: now, UpdatedAt: now}
	if err := s.UpsertReview(ctx, review); err != nil {
		t.Fatalf("upsert review: %v", err)
	}
	if ok, err := s.SetReviewInterfaceMode(ctx, review.ID, domain.ReviewerInterfaceTUI, now.Add(time.Second)); err != nil || !ok {
		t.Fatalf("switch to terminal: ok=%v err=%v", ok, err)
	}
	if ok, err := s.RestoreReviewLaunchState(ctx, review, now.Add(2*time.Second)); err != nil || !ok {
		t.Fatalf("restore previous launch: ok=%v err=%v", ok, err)
	}
	got, ok, err := s.GetReviewByID(ctx, review.ID)
	if err != nil || !ok {
		t.Fatalf("get restored review: ok=%v err=%v", ok, err)
	}
	if got.InterfaceMode != review.InterfaceMode || got.ReviewerHandleID != review.ReviewerHandleID || got.AgentSessionID != review.AgentSessionID || got.ProviderConversationID != review.ProviderConversationID || got.ControllerGeneration != review.ControllerGeneration || got.ReviewerLaunchID != review.ReviewerLaunchID {
		t.Fatalf("restored launch = %+v, want %+v", got, review)
	}
	recoverable, err := s.ListRecoverableChatReviews(ctx)
	if err != nil || len(recoverable) != 1 || recoverable[0].ID != review.ID {
		t.Fatalf("recoverable chats = %+v, err=%v", recoverable, err)
	}
}

func TestCreateAndActivateReviewConversationBranchClaimsReview(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	seedProject(t, s, "review-branch")
	session, err := s.CreateSession(ctx, sampleRecord("review-branch"))
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	review := domain.Review{ID: "review-branch", SessionID: session.ID, ProjectID: session.ProjectID,
		Harness: domain.ReviewerCodex, CreatedAt: now, UpdatedAt: now}
	if err := s.UpsertReview(ctx, review); err != nil {
		t.Fatalf("upsert review: %v", err)
	}
	conversation, err := s.CreateReviewConversation(ctx, "review-branch-conversation", review.ID, session.ProjectID, session.ID, now)
	if err != nil {
		t.Fatalf("create conversation: %v", err)
	}
	branch := domain.ConversationBranch{
		ID: "fresh-review-branch", ConversationID: conversation.ID, SessionID: session.ID,
		ParentBranchID: conversation.ActiveBranchID, ProviderConversationID: "fresh-provider",
		ProviderScopeID: "fresh-review-branch", ProviderIDsScoped: true, CreatedAt: now,
	}
	if err := s.CreateAndActivateReviewConversationBranch(ctx, review.ID, branch, "review-generation", now.Add(time.Second)); err != nil {
		t.Fatalf("activate review branch: %v", err)
	}
	got, ok, err := s.GetReviewByID(ctx, review.ID)
	if err != nil || !ok || got.ProviderConversationID != "fresh-provider" || got.ControllerGeneration != "review-generation" {
		t.Fatalf("review controller = %+v, ok=%v err=%v", got, ok, err)
	}
	active, err := s.ConversationBranch(ctx, conversation.ID, branch.ID)
	if err != nil || active.ProviderConversationID != "fresh-provider" {
		t.Fatalf("active branch = %+v, err=%v", active, err)
	}
}

func TestReviewProviderEventsUseReviewControllerFence(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	seedProject(t, s, "review-events")
	session, err := s.CreateSession(ctx, sampleRecord("review-events"))
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	review := domain.Review{ID: "review-events", SessionID: session.ID, ProjectID: session.ProjectID,
		Harness: domain.ReviewerCodex, CreatedAt: now, UpdatedAt: now}
	if err := s.UpsertReview(ctx, review); err != nil {
		t.Fatalf("upsert review: %v", err)
	}
	conversation, err := s.CreateReviewConversation(ctx, "review-events-conversation", review.ID, session.ProjectID, session.ID, now)
	if err != nil {
		t.Fatalf("create conversation: %v", err)
	}
	if claimed, err := s.ClaimReviewChatController(ctx, review.ID, "provider-1", "review-generation", now); err != nil || !claimed {
		t.Fatalf("claim reviewer controller: claimed=%v err=%v", claimed, err)
	}
	projected := 0
	project := func(context.Context) error { projected++; return nil }
	applied, err := s.ProjectReviewProviderEvent(ctx, conversation.ID, session.ID, review.ID,
		"review-generation", "event-1", "message.delta", `{}`, now, project)
	if err != nil || !applied || projected != 1 {
		t.Fatalf("review event: applied=%v projected=%d err=%v", applied, projected, err)
	}
	applied, err = s.ProjectReviewProviderEvent(ctx, conversation.ID, session.ID, review.ID,
		"stale-generation", "event-2", "message.delta", `{}`, now, project)
	if err != nil || applied || projected != 1 {
		t.Fatalf("stale review event: applied=%v projected=%d err=%v", applied, projected, err)
	}
	events, err := s.ProviderEventsSince(ctx, conversation.ID, 0, 10)
	if err != nil || len(events) != 1 {
		t.Fatalf("review event archive = %+v, err=%v", events, err)
	}
	if events[0].BranchID != conversation.ActiveBranchID {
		t.Fatalf("review event archived on branch %q, want the reviewer conversation's %q",
			events[0].BranchID, conversation.ActiveBranchID)
	}
}

func TestCleanupOwnedReviewControllerWorkSettlesItsTurn(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	seedProject(t, s, "review-cleanup")
	session, err := s.CreateSession(ctx, sampleRecord("review-cleanup"))
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	review := domain.Review{
		ID: "review-cleanup", SessionID: session.ID, ProjectID: session.ProjectID,
		Harness: domain.ReviewerCodex, CreatedAt: now, UpdatedAt: now,
	}
	if err := s.UpsertReview(ctx, review); err != nil {
		t.Fatalf("upsert review: %v", err)
	}
	conversation, err := s.CreateReviewConversation(ctx, "review-cleanup-conversation", review.ID, session.ProjectID, session.ID, now)
	if err != nil {
		t.Fatalf("create conversation: %v", err)
	}
	if claimed, err := s.ClaimReviewChatController(ctx, review.ID, "provider-1", "review-generation", now); err != nil || !claimed {
		t.Fatalf("claim reviewer controller: claimed=%v err=%v", claimed, err)
	}
	if ok, err := s.SetReviewInterfaceMode(ctx, review.ID, domain.ReviewerInterfaceTUI, now.Add(time.Second)); err != nil || !ok {
		t.Fatalf("switch reviewer to terminal: ok=%v err=%v", ok, err)
	}
	switched, ok, err := s.GetReviewByID(ctx, review.ID)
	if err != nil || !ok || switched.ControllerGeneration != "review-generation" {
		t.Fatalf("switch cleared the old controller fence: review=%+v ok=%v err=%v", switched, ok, err)
	}
	created, err := s.AppendReviewUserMessage(ctx, conversation.ID, session.ID, review.ID, "review-generation", domain.ConversationMessage{
		ID: "review-message", Text: "Review the change", Origin: domain.MessageOriginHuman,
	}, "review-turn", now)
	if err != nil || !created {
		t.Fatalf("append review message: created=%v err=%v", created, err)
	}
	if err := s.BindTurnToProvider(ctx, "review-turn", "provider-turn", now); err != nil {
		t.Fatalf("bind turn: %v", err)
	}
	if err := s.UpsertActivity(ctx, conversation.ID, "provider-turn", domain.ConversationActivity{
		ID: "review-approval", Kind: domain.ActivityKindApproval, Status: domain.ActivityStatusPending,
		Summary: "Approve", RequestID: "request-1", ProviderItemID: "item-1",
	}, now); err != nil {
		t.Fatalf("upsert approval: %v", err)
	}

	owned, err := s.CleanupOwnedReviewControllerWork(ctx, review.ID, conversation.ID, "stale-generation", now.Add(time.Minute))
	if err != nil || owned {
		t.Fatalf("stale cleanup: owned=%v err=%v", owned, err)
	}
	owned, err = s.CleanupOwnedReviewControllerWork(ctx, review.ID, conversation.ID, "review-generation", now.Add(2*time.Minute))
	if err != nil || !owned {
		t.Fatalf("owned cleanup: owned=%v err=%v", owned, err)
	}
	snapshot, err := s.LoadConversationSnapshot(ctx, conversation.ID)
	if err != nil {
		t.Fatalf("load conversation: %v", err)
	}
	if len(snapshot.Turns) != 1 || snapshot.Turns[0].State != domain.TurnStateFailed {
		t.Fatalf("reviewer turns = %+v, want one failed turn", snapshot.Turns)
	}
	if len(snapshot.Activities) != 1 || snapshot.Activities[0].Status != domain.ActivityStatusFailed {
		t.Fatalf("reviewer activities = %+v, want one failed approval", snapshot.Activities)
	}
}

func TestReviewGettersMissing(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	if _, ok, err := s.GetReviewBySession(ctx, "mer-1"); err != nil || ok {
		t.Fatalf("missing review: ok=%v err=%v", ok, err)
	}
	if _, ok, err := s.GetReviewRunBySessionPRAndSHA(ctx, "mer-1", "pr1", "sha1"); err != nil || ok {
		t.Fatalf("missing run: ok=%v err=%v", ok, err)
	}
	if _, ok, err := s.GetReviewRun(ctx, "run-missing"); err != nil || ok {
		t.Fatalf("missing run by id: ok=%v err=%v", ok, err)
	}
}

func TestSettleReviewChatWorkClearsOrphanedEpoch(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	seedProject(t, s, "review-cleanup")
	session, err := s.CreateSession(ctx, sampleRecord("review-cleanup"))
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	review := domain.Review{
		ID: "review-cleanup", SessionID: session.ID, ProjectID: session.ProjectID,
		Harness: domain.ReviewerCodex, CreatedAt: now, UpdatedAt: now,
	}
	if err := s.UpsertReview(ctx, review); err != nil {
		t.Fatalf("upsert review: %v", err)
	}
	conversation, err := s.CreateReviewConversation(ctx, "review-cleanup-conversation", review.ID, session.ProjectID, session.ID, now)
	if err != nil {
		t.Fatalf("create conversation: %v", err)
	}
	if claimed, err := s.ClaimReviewChatController(ctx, review.ID, "provider-1", "review-generation", now); err != nil || !claimed {
		t.Fatalf("claim reviewer controller: claimed=%v err=%v", claimed, err)
	}
	created, err := s.AppendReviewUserMessage(ctx, conversation.ID, session.ID, review.ID, "review-generation", domain.ConversationMessage{
		ID: "review-message", Text: "Review the change", Origin: domain.MessageOriginHuman,
	}, "review-turn", now)
	if err != nil || !created {
		t.Fatalf("append review message: created=%v err=%v", created, err)
	}
	if err := s.BindTurnToProvider(ctx, "review-turn", "provider-turn", now); err != nil {
		t.Fatalf("bind turn: %v", err)
	}
	if err := s.UpsertActivity(ctx, conversation.ID, "provider-turn", domain.ConversationActivity{
		ID: "review-approval", Kind: domain.ActivityKindApproval, Status: domain.ActivityStatusPending,
		Summary: "Approve", RequestID: "request-1", ProviderItemID: "item-1",
	}, now); err != nil {
		t.Fatalf("upsert approval: %v", err)
	}

	if err := s.SettleReviewChatWork(ctx, review.ID, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	got, ok, err := s.GetReviewByID(ctx, review.ID)
	if err != nil || !ok || got.ControllerGeneration != "" {
		t.Fatalf("old epoch remained: review=%+v err=%v", got, err)
	}
	snapshot, err := s.LoadConversationSnapshot(ctx, conversation.ID)
	if err != nil {
		t.Fatalf("load conversation: %v", err)
	}
	if len(snapshot.Turns) != 1 || snapshot.Turns[0].State != domain.TurnStateFailed {
		t.Fatalf("reviewer turns = %+v, want one failed turn", snapshot.Turns)
	}
	if len(snapshot.Activities) != 1 || snapshot.Activities[0].Status != domain.ActivityStatusFailed {
		t.Fatalf("reviewer activities = %+v, want one failed approval", snapshot.Activities)
	}
}

func TestReviewerChatCompletionSettlesOnlyItsUnsubmittedBatch(t *testing.T) {
	for _, tc := range []struct {
		name   string
		state  domain.TurnState
		stale  bool
		human  bool
		byID   bool
		errMsg string
	}{
		{name: "dispatch refused by id", state: domain.TurnStateFailed, byID: true, errMsg: "model claude-opus-5-5 is not available"},
		{name: "provider error", state: domain.TurnStateFailed, errMsg: "model claude-opus-5-5 is not available"},
		{name: "usage limit", state: domain.TurnStateFailed, errMsg: "You've hit your 5-hour limit · resets 9:20pm (Europe/Madrid)"},
		{name: "completed", state: domain.TurnStateCompleted},
		{name: "failed", state: domain.TurnStateFailed},
		{name: "interrupted", state: domain.TurnStateInterrupted},
		{name: "obsolete controller", state: domain.TurnStateCompleted, stale: true},
		{name: "human chat", state: domain.TurnStateCompleted, human: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newTestStore(t)
			ctx := context.Background()
			seedProject(t, s, "batch-review")
			session, err := s.CreateSession(ctx, sampleRecord("batch-review"))
			if err != nil {
				t.Fatal(err)
			}
			now := time.Now().UTC().Truncate(time.Second)
			review := domain.Review{ID: "batch-review", SessionID: session.ID, ProjectID: session.ProjectID, Harness: domain.ReviewerCodex, CreatedAt: now, UpdatedAt: now}
			if err := s.UpsertReview(ctx, review); err != nil {
				t.Fatal(err)
			}
			conversation, err := s.CreateReviewConversation(ctx, "batch-conversation", review.ID, session.ProjectID, session.ID, now)
			if err != nil {
				t.Fatal(err)
			}
			if ok, err := s.ClaimReviewChatController(ctx, review.ID, "provider", "generation", now); err != nil || !ok {
				t.Fatalf("claim: %v %v", ok, err)
			}
			for _, run := range []domain.ReviewRun{
				{ID: "missing", BatchID: "batch-1", Status: domain.ReviewRunRunning},
				{ID: "submitted", BatchID: "batch-1", Status: domain.ReviewRunComplete, Verdict: domain.VerdictApproved, Body: "submitted result"},
				{ID: "next", BatchID: "batch-2", Status: domain.ReviewRunRunning},
			} {
				run.ReviewID, run.SessionID, run.Harness, run.CreatedAt = review.ID, session.ID, domain.ReviewerCodex, now
				if err := s.InsertReviewRun(ctx, run); err != nil {
					t.Fatal(err)
				}
			}
			origin := domain.MessageOriginDaemon
			if tc.human {
				origin = domain.MessageOriginHuman
			}
			if ok, err := s.AppendReviewUserMessage(ctx, conversation.ID, session.ID, review.ID, "generation", domain.ConversationMessage{ID: "batch-message", ClientMessageID: "review-batch:batch-1", Text: "Review this batch", Origin: origin}, "batch-turn", now); err != nil || !ok {
				t.Fatalf("append: %v %v", ok, err)
			}
			if err := s.BindTurnToProvider(ctx, "batch-turn", "provider-turn", now); err != nil {
				t.Fatal(err)
			}
			if tc.stale {
				if ok, err := s.ClaimReviewChatController(ctx, review.ID, "provider", "replacement-generation", now); err != nil || !ok {
					t.Fatalf("replacement: %v %v", ok, err)
				}
			}
			if tc.byID {
				err = s.SettleTurnByID(ctx, "batch-turn", tc.state, tc.errMsg, now.Add(time.Second))
			} else {
				err = s.SettleTurn(ctx, conversation.ID, "provider-turn", tc.state, tc.errMsg, now.Add(time.Second))
			}
			if err != nil {
				t.Fatal(err)
			}
			missing, _, err := s.GetReviewRun(ctx, "missing")
			if err != nil {
				t.Fatal(err)
			}
			want := domain.ReviewRunFailed
			if tc.stale || tc.human {
				want = domain.ReviewRunRunning
			}
			if missing.Status != want {
				t.Fatalf("unsubmitted status = %s, want %s", missing.Status, want)
			}
			wantBody := wantUnsubmittedBody(tc.state, tc.errMsg)
			if want == domain.ReviewRunFailed && missing.Body != wantBody {
				t.Fatalf("failure explanation = %q, want %q", missing.Body, wantBody)
			}
			submitted, _, err := s.GetReviewRun(ctx, "submitted")
			if err != nil || submitted.Status != domain.ReviewRunComplete || submitted.Verdict != domain.VerdictApproved || submitted.Body != "submitted result" {
				t.Fatalf("submitted result changed: %+v %v", submitted, err)
			}
			next, _, err := s.GetReviewRun(ctx, "next")
			if err != nil || next.Status != domain.ReviewRunRunning {
				t.Fatalf("new batch changed: %+v %v", next, err)
			}
		})
	}
}

// B318: a usage-limited reviewer turn whose live settle did not own the run
// (obsolete controller generation) is settled again by a history replay with no
// cause. The replay must not blank the limit, or the pass is reported failed
// with the generic body and never retried after the reset.
func TestReviewerChatReplaySettleKeepsUsageLimit(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	seedProject(t, s, "batch-review")
	session, err := s.CreateSession(ctx, sampleRecord("batch-review"))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	review := domain.Review{ID: "batch-review", SessionID: session.ID, ProjectID: session.ProjectID, Harness: domain.ReviewerCodex, CreatedAt: now, UpdatedAt: now}
	if err := s.UpsertReview(ctx, review); err != nil {
		t.Fatal(err)
	}
	conversation, err := s.CreateReviewConversation(ctx, "batch-conversation", review.ID, session.ProjectID, session.ID, now)
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := s.ClaimReviewChatController(ctx, review.ID, "provider", "generation", now); err != nil || !ok {
		t.Fatalf("claim: %v %v", ok, err)
	}
	run := domain.ReviewRun{ID: "missing", BatchID: "batch-1", Status: domain.ReviewRunRunning, ReviewID: review.ID, SessionID: session.ID, Harness: domain.ReviewerCodex, CreatedAt: now}
	if err := s.InsertReviewRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.AppendReviewUserMessage(ctx, conversation.ID, session.ID, review.ID, "generation", domain.ConversationMessage{ID: "batch-message", ClientMessageID: "review-batch:batch-1", Text: "Review this batch", Origin: domain.MessageOriginDaemon}, "batch-turn", now); err != nil || !ok {
		t.Fatalf("append: %v %v", ok, err)
	}
	if err := s.BindTurnToProvider(ctx, "batch-turn", "provider-turn", now); err != nil {
		t.Fatal(err)
	}
	const limit = "You've hit your 5-hour limit · resets 9:20pm (Europe/Madrid)"
	// The live completion arrives while a replacement controller owns the review.
	if ok, err := s.ClaimReviewChatController(ctx, review.ID, "provider", "replacement-generation", now); err != nil || !ok {
		t.Fatalf("replacement: %v %v", ok, err)
	}
	if err := s.SettleTurn(ctx, conversation.ID, "provider-turn", domain.TurnStateFailed, limit, now.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if got, _, err := s.GetReviewRun(ctx, "missing"); err != nil || got.Status != domain.ReviewRunRunning {
		t.Fatalf("run = %+v, %v, want still running", got, err)
	}
	// The original generation is current again when the replay re-settles the turn.
	if ok, err := s.ClaimReviewChatController(ctx, review.ID, "provider", "generation", now); err != nil || !ok {
		t.Fatalf("reclaim: %v %v", ok, err)
	}
	if err := s.SettleTurn(ctx, conversation.ID, "provider-turn", domain.TurnStateFailed, "", now.Add(2*time.Second)); err != nil {
		t.Fatal(err)
	}
	got, _, err := s.GetReviewRun(ctx, "missing")
	if err != nil || got.Status != domain.ReviewRunFailed || got.Body != "reviewer usage limit: "+limit {
		t.Fatalf("run = %+v, %v, want failed with the usage-limit body", got, err)
	}
}

// A reviewer's activity hook stamps updated_at while a trigger is launching it;
// the trigger's closing upsert carries the older trigger time and must not undo it.
func TestUpsertReviewNeverLowersUpdatedAt(t *testing.T) {
	s, ctx, rec, _ := sessionFixture(t)
	start := time.Now().UTC().Truncate(time.Second)
	review := domain.Review{ID: "rev-1", SessionID: rec.ID, ProjectID: rec.ProjectID, Harness: domain.ReviewerClaudeCode, ReviewerLaunchID: "launch-1", CreatedAt: start, UpdatedAt: start}
	if err := s.UpsertReview(ctx, review); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.UpdateReviewActivity(ctx, review.ID, domain.ActivityActive, "", "launch-1"); err != nil || !ok {
		t.Fatalf("hook: %v %v", ok, err)
	}
	hooked, _, err := s.GetReviewBySessionAndHarness(ctx, rec.ID, domain.ReviewerClaudeCode)
	if err != nil {
		t.Fatal(err)
	}
	// The hook's CURRENT_TIMESTAMP is later than the trigger's (earlier) time.
	review.UpdatedAt = start.Add(-time.Hour)
	if err := s.UpsertReview(ctx, review); err != nil {
		t.Fatal(err)
	}
	got, _, err := s.GetReviewBySessionAndHarness(ctx, rec.ID, domain.ReviewerClaudeCode)
	if err != nil {
		t.Fatal(err)
	}
	if !got.UpdatedAt.Equal(hooked.UpdatedAt) {
		t.Fatalf("updated_at = %v, want the hook's %v kept", got.UpdatedAt, hooked.UpdatedAt)
	}
	review.UpdatedAt = hooked.UpdatedAt.Add(time.Minute)
	if err := s.UpsertReview(ctx, review); err != nil {
		t.Fatal(err)
	}
	if got, _, _ = s.GetReviewBySessionAndHarness(ctx, rec.ID, domain.ReviewerClaudeCode); !got.UpdatedAt.Equal(review.UpdatedAt) {
		t.Fatalf("updated_at = %v, want a newer upsert applied (%v)", got.UpdatedAt, review.UpdatedAt)
	}
}

func TestReviewBatchDispatchedReflectsProviderBinding(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	seedProject(t, s, "batch-review")
	session, err := s.CreateSession(ctx, sampleRecord("batch-review"))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	review := domain.Review{ID: "batch-review", SessionID: session.ID, ProjectID: session.ProjectID, Harness: domain.ReviewerCodex, CreatedAt: now, UpdatedAt: now}
	if err := s.UpsertReview(ctx, review); err != nil {
		t.Fatal(err)
	}
	conversation, err := s.CreateReviewConversation(ctx, "batch-conversation", review.ID, session.ProjectID, session.ID, now)
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := s.ClaimReviewChatController(ctx, review.ID, "provider", "generation", now); err != nil || !ok {
		t.Fatalf("claim: %v %v", ok, err)
	}
	check := func(want bool, when string) {
		t.Helper()
		if got, err := s.ReviewBatchDispatched(ctx, review.ID, "batch-1"); err != nil || got != want {
			t.Fatalf("%s: dispatched = %v, %v, want %v", when, got, err, want)
		}
	}
	check(false, "no turn yet")
	if ok, err := s.AppendReviewUserMessage(ctx, conversation.ID, session.ID, review.ID, "generation", domain.ConversationMessage{ID: "m", ClientMessageID: "review-batch:batch-1", Text: "Review", Origin: domain.MessageOriginDaemon}, "batch-turn", now); err != nil || !ok {
		t.Fatalf("append: %v %v", ok, err)
	}
	check(false, "queued, not bound")
	if err := s.BindTurnToProvider(ctx, "batch-turn", "provider-turn", now); err != nil {
		t.Fatal(err)
	}
	check(true, "bound to a provider turn")
}

// A batch queued behind another turn of the same reviewer conversation (a reused
// reviewer still on the superseded head) is waiting, not lost.
func TestReviewBatchDispatchedCountsQueueBehindRunningTurn(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	seedProject(t, s, "batch-review")
	session, err := s.CreateSession(ctx, sampleRecord("batch-review"))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	review := domain.Review{ID: "batch-review", SessionID: session.ID, ProjectID: session.ProjectID, Harness: domain.ReviewerCodex, CreatedAt: now, UpdatedAt: now}
	if err := s.UpsertReview(ctx, review); err != nil {
		t.Fatal(err)
	}
	conversation, err := s.CreateReviewConversation(ctx, "batch-conversation", review.ID, session.ProjectID, session.ID, now)
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := s.ClaimReviewChatController(ctx, review.ID, "provider", "generation", now); err != nil || !ok {
		t.Fatalf("claim: %v %v", ok, err)
	}
	for _, b := range []struct{ batch, turn string }{{"batch-0", "turn-0"}, {"batch-1", "turn-1"}} {
		msg := domain.ConversationMessage{ID: "m-" + b.batch, ClientMessageID: "review-batch:" + b.batch, Text: "Review", Origin: domain.MessageOriginDaemon}
		if ok, err := s.AppendReviewUserMessage(ctx, conversation.ID, session.ID, review.ID, "generation", msg, b.turn, now); err != nil || !ok {
			t.Fatalf("append %s: %v %v", b.batch, ok, err)
		}
	}
	dispatched := func(batch string) bool {
		t.Helper()
		got, err := s.ReviewBatchDispatched(ctx, review.ID, batch)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if dispatched("batch-1") {
		t.Fatal("batch-1 reported dispatched with nothing in flight")
	}
	if err := s.BindTurnToProvider(ctx, "turn-0", "provider-0", now); err != nil {
		t.Fatal(err)
	}
	if !dispatched("batch-0") || !dispatched("batch-1") {
		t.Fatal("a batch queued behind a running turn must count as in flight")
	}
}
