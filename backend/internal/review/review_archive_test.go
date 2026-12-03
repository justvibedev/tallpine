package review

import (
	"context"
	"errors"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/domain"
)

func (f *fakeStore) ArchiveReviewsBySession(_ context.Context, id domain.SessionID, now time.Time) error {
	for harness, review := range f.reviews {
		if review.SessionID == id {
			review.IsArchived = true
			review.ReviewerHandleID = ""
			review.ControllerGeneration = ""
			review.ReviewerLaunchID = ""
			review.ReviewerActivityState = domain.ActivityExited
			review.UpdatedAt = now
			f.reviews[harness] = review
		}
	}
	if f.review != nil && f.review.SessionID == id {
		f.review.IsArchived = true
		f.review.ReviewerHandleID = ""
		f.review.ControllerGeneration = ""
		f.review.ReviewerLaunchID = ""
		f.review.ReviewerActivityState = domain.ActivityExited
	}
	return nil
}

func TestArchiveReviewerHidesSurfaceAndPreservesHistoryUntilNewReview(t *testing.T) {
	for _, mode := range []domain.ReviewerInterfaceMode{domain.ReviewerInterfaceChat, domain.ReviewerInterfaceTUI} {
		t.Run(string(mode), func(t *testing.T) {
			ctx := context.Background()
			store := newSQLiteReviewStore(t)
			worker := liveWorker()
			worker.ReviewerHarness = domain.ReviewerCodex
			seedReviewWorker(t, store, worker)
			now := time.Now().UTC()
			review := domain.Review{ID: "archive-review", SessionID: worker.ID, ProjectID: worker.ProjectID, Harness: domain.ReviewerCodex,
				InterfaceMode: mode, ReviewerHandleID: "reviewer-pane", CreatedAt: now, UpdatedAt: now}
			if err := store.UpsertReview(ctx, review); err != nil {
				t.Fatal(err)
			}
			if mode == domain.ReviewerInterfaceChat {
				conversation, err := store.CreateReviewConversation(ctx, "archive-conversation", review.ID, worker.ProjectID, worker.ID, now)
				if err != nil {
					t.Fatal(err)
				}
				if claimed, err := store.ClaimReviewChatController(ctx, review.ID, "provider-1", "generation-1", now); err != nil || !claimed {
					t.Fatalf("claim: %v %v", claimed, err)
				}
				if created, err := store.AppendReviewUserMessage(ctx, conversation.ID, worker.ID, review.ID, "generation-1", domain.ConversationMessage{ID: "archive-message", Text: "Keep this history", Origin: domain.MessageOriginHuman}, "archive-turn", now); err != nil || !created {
					t.Fatalf("message: %v %v", created, err)
				}
				if err := store.BindTurnToProvider(ctx, "archive-turn", "provider-turn", now); err != nil {
					t.Fatal(err)
				}
				if err := store.UpsertActivity(ctx, conversation.ID, "provider-turn", domain.ConversationActivity{ID: "approval", Kind: domain.ActivityKindApproval, Status: domain.ActivityStatusPending, RequestID: "approval-1"}, now); err != nil {
					t.Fatal(err)
				}
			}
			complete := domain.ReviewRun{ID: "complete", ReviewID: review.ID, SessionID: worker.ID, Harness: review.Harness, PRURL: "https://github.com/o/r/pull/1", TargetSHA: "sha1", Status: domain.ReviewRunComplete, Verdict: domain.VerdictApproved, Body: "Saved verdict", CreatedAt: now}
			running := complete
			running.ID = "running"
			running.TargetSHA = "sha2"
			running.Status = domain.ReviewRunRunning
			running.Verdict = domain.VerdictNone
			running.Body = ""
			for _, run := range []domain.ReviewRun{complete, running} {
				if err := store.InsertReviewRun(ctx, run); err != nil {
					t.Fatal(err)
				}
			}
			launcher := &fakeLauncher{interfaceMode: mode, handle: "new-reviewer"}
			engine := newEngineForTest(store, fakeSessions{rec: worker, ok: true}, prAt("sha3"), fakeProjects{}, launcher)
			if err := engine.ArchiveReviewer(ctx, worker.ID); err != nil {
				t.Fatal(err)
			}
			saved, _, err := store.GetReviewByID(ctx, review.ID)
			if err != nil || !saved.IsArchived || saved.ControllerGeneration != "" || saved.ReviewerHandleID != "" {
				t.Fatalf("archived row: %+v, %v", saved, err)
			}
			list, err := engine.List(ctx, worker.ID)
			if err != nil || list.ReviewerSurface.ReviewID != "" || list.ReviewerHandleID != "" || len(list.Runs) != 2 {
				t.Fatalf("archived list: %+v, %v", list, err)
			}
			preserved, _, _ := store.GetReviewRun(ctx, complete.ID)
			cancelled, _, _ := store.GetReviewRun(ctx, running.ID)
			if preserved.Body != complete.Body || preserved.Verdict != complete.Verdict || preserved.Status != complete.Status || cancelled.Status != domain.ReviewRunCancelled {
				t.Fatalf("saved results: %+v %+v", preserved, cancelled)
			}
			if mode == domain.ReviewerInterfaceChat {
				snapshot, err := store.LoadConversationSnapshot(ctx, "archive-conversation")
				if err != nil || len(snapshot.Messages) != 1 || snapshot.Messages[0].Text != "Keep this history" || snapshot.Turns[0].State != domain.TurnStateFailed || snapshot.Activities[0].Status != domain.ActivityStatusFailed {
					t.Fatalf("saved conversation: %+v, %v", snapshot, err)
				}
				if claimed, err := store.ClaimReviewChatController(ctx, review.ID, "provider-1", "late-generation", now); err != nil || claimed {
					t.Fatalf("archived controller claimed: %v %v", claimed, err)
				}
			}
			// Simulate recovery with a fresh engine; archived reviewers must stay closed.
			nextLauncher := &fakeLauncher{interfaceMode: mode, handle: "new-reviewer"}
			if mode == domain.ReviewerInterfaceChat {
				nextLauncher.onSpawn = func(LaunchSpec) {
					if claimed, err := store.ClaimReviewChatController(ctx, review.ID, "provider-1", "new-generation", now); err != nil || !claimed {
						t.Fatalf("new review could not claim controller: %v %v", claimed, err)
					}
				}
			}
			next := newEngineForTest(store, fakeSessions{rec: worker, ok: true}, prAt("sha3"), fakeProjects{}, nextLauncher)
			if err := next.RecoverChatReviewers(ctx); err != nil {
				t.Fatal(err)
			}
			if _, err := next.RestoreReviewer(ctx, worker.ID); err != nil {
				t.Fatal(err)
			}
			if nextLauncher.spawned || nextLauncher.restored {
				t.Fatal("archived reviewer resurrected during recovery")
			}
			result, err := trigger(ctx, next, worker.ID, review.Harness, domain.AgentConfig{})
			if err != nil || !result.Created || result.ReviewerSurface.ReviewID != review.ID {
				t.Fatalf("new review: %+v, %v", result, err)
			}
			reopened, _, err := store.GetReviewByID(ctx, review.ID)
			if err != nil || reopened.IsArchived {
				t.Fatalf("reopened row: %+v, %v", reopened, err)
			}
		})
	}
}

func TestTriggerAlreadyReviewedHeadKeepsReviewerArchived(t *testing.T) {
	for _, mode := range []domain.ReviewerInterfaceMode{domain.ReviewerInterfaceChat, domain.ReviewerInterfaceTUI} {
		t.Run(string(mode), func(t *testing.T) {
			ctx := context.Background()
			store := newSQLiteReviewStore(t)
			worker := liveWorker()
			worker.ReviewerHarness = domain.ReviewerCodex
			seedReviewWorker(t, store, worker)
			now := time.Now().UTC()
			review := domain.Review{ID: "archive-review", SessionID: worker.ID, ProjectID: worker.ProjectID,
				Harness: domain.ReviewerCodex, InterfaceMode: mode, ReviewerHandleID: "old-pane", CreatedAt: now, UpdatedAt: now}
			if err := store.UpsertReview(ctx, review); err != nil {
				t.Fatal(err)
			}
			run := domain.ReviewRun{ID: "approved", ReviewID: review.ID, SessionID: worker.ID, Harness: review.Harness,
				PRURL: "https://github.com/o/r/pull/1", TargetSHA: "sha1", Status: domain.ReviewRunComplete,
				Verdict: domain.VerdictApproved, Body: "Saved verdict", CreatedAt: now}
			if err := store.InsertReviewRun(ctx, run); err != nil {
				t.Fatal(err)
			}
			launcher := &fakeLauncher{interfaceMode: mode, handle: "new-pane"}
			engine := newEngineForTest(store, fakeSessions{rec: worker, ok: true}, prAt("sha1"), fakeProjects{}, launcher)
			if err := engine.ArchiveReviewer(ctx, worker.ID); err != nil {
				t.Fatal(err)
			}
			result, err := trigger(ctx, engine, worker.ID, review.Harness, domain.AgentConfig{})
			if err != nil || result.Created || result.ReviewerSurface.ReviewID != "" || result.ReviewerHandleID != "" {
				t.Fatalf("no-op trigger reopened reviewer: %+v, %v", result, err)
			}
			if launcher.spawned || launcher.notified || len(result.Runs) != 1 || result.Runs[0].ID != run.ID {
				t.Fatalf("no-op launched work or changed history: launcher=%+v runs=%+v", launcher, result.Runs)
			}
			saved, _, err := store.GetReviewByID(ctx, review.ID)
			if err != nil || !saved.IsArchived || saved.ReviewerHandleID != "" || saved.ReviewerActivityState != domain.ActivityExited {
				t.Fatalf("archive flag lost: %+v, %v", saved, err)
			}
			list, err := engine.List(ctx, worker.ID)
			if err != nil || list.ReviewerSurface.ReviewID != "" || list.Runs[0].Body != run.Body {
				t.Fatalf("subsequent list reopened reviewer or lost verdict: %+v, %v", list, err)
			}
		})
	}
}

func TestFailedReviewLaunchKeepsArchivedReviewerHidden(t *testing.T) {
	for _, mode := range []domain.ReviewerInterfaceMode{domain.ReviewerInterfaceChat, domain.ReviewerInterfaceTUI} {
		t.Run(string(mode), func(t *testing.T) {
			ctx := context.Background()
			store := newSQLiteReviewStore(t)
			worker := liveWorker()
			worker.ReviewerHarness = domain.ReviewerCodex
			seedReviewWorker(t, store, worker)
			now := time.Now().UTC()
			old := domain.Review{ID: "rev-1", SessionID: worker.ID, ProjectID: worker.ProjectID, Harness: domain.ReviewerCodex,
				InterfaceMode: mode, IsArchived: true, ReviewerActivityState: domain.ActivityExited, CreatedAt: now, UpdatedAt: now}
			if err := store.UpsertReview(ctx, old); err != nil {
				t.Fatal(err)
			}
			launcher := &fakeLauncher{interfaceMode: mode, spawnErr: errors.New("launch failed")}
			if mode == domain.ReviewerInterfaceChat {
				launcher.onSpawn = func(LaunchSpec) {
					if claimed, err := store.ClaimReviewChatController(ctx, old.ID, "provider-1", "new-generation", now); err != nil || !claimed {
						t.Fatalf("launch could not claim controller: %v %v", claimed, err)
					}
				}
			}
			engine := newEngineForTest(store, fakeSessions{rec: worker, ok: true}, prAt("sha1"), fakeProjects{}, launcher)
			if _, err := trigger(ctx, engine, worker.ID, old.Harness, domain.AgentConfig{}); err == nil {
				t.Fatal("expected launch failure")
			}
			saved, _, err := store.GetReviewByID(ctx, old.ID)
			if err != nil || !saved.IsArchived || reviewerSurface(saved).ReviewID != "" || saved.ControllerGeneration != "" {
				t.Fatalf("failed trigger reopened archive: %+v, %v", saved, err)
			}
		})
	}
}
