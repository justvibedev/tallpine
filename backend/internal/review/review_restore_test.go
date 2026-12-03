package review

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/domain"
)

func TestRestoreReviewerNoopsWithoutReviewHistory(t *testing.T) {
	store := &fakeStore{}
	launcher := &fakeLauncher{handle: "review-mer-1"}
	eng := newEngineForTest(store, fakeSessions{rec: liveWorker(), ok: true}, prAt("sha1"), fakeProjects{}, launcher)

	res, err := eng.RestoreReviewer(context.Background(), "mer-1")
	if err != nil {
		t.Fatalf("RestoreReviewer: %v", err)
	}
	if res.Restored || launcher.restored {
		t.Fatalf("expected no reviewer restore without review history: res=%+v launcher=%+v", res, launcher)
	}
}

func TestRestoreReviewerRestoresDeadReviewerFromHistory(t *testing.T) {
	store := &fakeStore{
		review: &domain.Review{ID: "rev-1", SessionID: "mer-1", Harness: domain.ReviewerCodex, ReviewerHandleID: "review-mer-1"},
		runs:   []domain.ReviewRun{{ID: "run-1", ReviewID: "rev-1", SessionID: "mer-1", Harness: domain.ReviewerCodex, PRURL: "https://github.com/o/r/pull/1", TargetSHA: "sha1", Status: domain.ReviewRunComplete, Verdict: domain.VerdictApproved}},
	}
	launcher := &fakeLauncher{alive: false, handle: "review-mer-1"}
	worker := liveWorker()
	worker.ReviewerHarness = domain.ReviewerCodex
	eng := newEngineForTest(store, fakeSessions{rec: worker, ok: true}, prAt("sha1"), fakeProjects{}, launcher)

	res, err := eng.RestoreReviewer(context.Background(), "mer-1")
	if err != nil {
		t.Fatalf("RestoreReviewer: %v", err)
	}
	if !res.Restored || res.ReviewerHandleID != "review-mer-1" || !launcher.restored {
		t.Fatalf("expected reviewer terminal restore: res=%+v launcher=%+v", res, launcher)
	}
	if launcher.gotSpec.ProjectID != "mer" || launcher.gotSpec.WorkerID != "mer-1" || launcher.gotSpec.Harness != domain.ReviewerCodex {
		t.Fatalf("restore spec = %+v", launcher.gotSpec)
	}
	if len(launcher.gotSpec.PreviousRuns) != 1 || launcher.gotSpec.PreviousRuns[0].ID != "run-1" {
		t.Fatalf("previous runs passed to restore = %+v", launcher.gotSpec.PreviousRuns)
	}
	if store.review.ReviewerHandleID != "review-mer-1" {
		t.Fatalf("stored reviewer handle = %q", store.review.ReviewerHandleID)
	}
}

func TestRestoreReviewerPassesPreviousReviewerHandle(t *testing.T) {
	store := &fakeStore{
		review: &domain.Review{ID: "rev-1", SessionID: "mer-1", Harness: domain.ReviewerCodex, ReviewerHandleID: "ptyhost-v1:review-mer-1"},
		runs:   []domain.ReviewRun{{ID: "run-1", ReviewID: "rev-1", SessionID: "mer-1", Harness: domain.ReviewerCodex, PRURL: "https://github.com/o/r/pull/1", TargetSHA: "sha1", Status: domain.ReviewRunComplete, Verdict: domain.VerdictApproved}},
	}
	launcher := &fakeLauncher{alive: false, handle: "ptyhost-v1:review-mer-1"}
	worker := liveWorker()
	worker.ReviewerHarness = domain.ReviewerCodex
	eng := newEngineForTest(store, fakeSessions{rec: worker, ok: true}, prAt("sha1"), fakeProjects{}, launcher)

	if _, err := eng.RestoreReviewer(context.Background(), "mer-1"); err != nil {
		t.Fatalf("RestoreReviewer: %v", err)
	}
	if !launcher.restored || launcher.gotSpec.PreviousHandleID != "ptyhost-v1:review-mer-1" {
		t.Fatalf("restore PreviousHandleID = %q (restored=%v), want the recorded reviewer handle", launcher.gotSpec.PreviousHandleID, launcher.restored)
	}
}

func TestRestoreReviewerFallsBackFromUnavailableChat(t *testing.T) {
	old := domain.Review{ID: "rev-1", SessionID: "mer-1", Harness: domain.ReviewerCodex,
		InterfaceMode: domain.ReviewerInterfaceChat, ProviderConversationID: "conv-1", AgentSessionID: "conv-1"}
	store := &fakeStore{review: &old, reviews: map[domain.ReviewerHarness]domain.Review{domain.ReviewerCodex: old}, runs: []domain.ReviewRun{{ID: "run-1", ReviewID: old.ID, SessionID: old.SessionID, Harness: old.Harness, Status: domain.ReviewRunRunning}}}
	launcher := &fakeLauncher{handle: "terminal-pane"}
	worker := liveWorker()
	worker.ReviewerHarness = domain.ReviewerCodex
	eng := newEngineForTest(store, fakeSessions{rec: worker, ok: true}, prAt("sha1"), fakeProjects{}, launcher)
	if _, err := eng.RestoreReviewer(context.Background(), worker.ID); err != nil {
		t.Fatalf("RestoreReviewer: %v", err)
	}
	if len(store.settledReviewIDs) != 1 || store.settledReviewIDs[0] != old.ID {
		t.Fatal("unavailable Chat work was not settled")
	}
	if store.runs[0].Status != domain.ReviewRunCancelled {
		t.Fatal("unavailable Chat left the review run running")
	}
	if !launcher.restored || launcher.gotSpec.InterfaceMode != domain.ReviewerInterfaceTUI || launcher.gotSpec.AgentSessionID != "" || launcher.gotSpec.RequireNativeHistory || store.review.InterfaceMode != domain.ReviewerInterfaceTUI {
		t.Fatalf("unavailable Chat was not restored as Terminal: spec=%+v review=%+v", launcher.gotSpec, store.review)
	}
}

func TestRestoreReviewerFailsRunningRunWhenNativeConversationIsUnavailable(t *testing.T) {
	store := &fakeStore{
		review: &domain.Review{
			ID: "rev-1", SessionID: "mer-1", Harness: domain.ReviewerClaudeCode,
			ReviewerHandleID: "review-mer-1", AgentSessionID: "missing-native",
		},
		runs: []domain.ReviewRun{{
			ID: "run-1", ReviewID: "rev-1", SessionID: "mer-1", Harness: domain.ReviewerClaudeCode,
			PRURL: "https://github.com/o/r/pull/1", TargetSHA: "sha1", Status: domain.ReviewRunRunning,
		}},
	}
	launcher := &fakeLauncher{alive: false, handle: "review-mer-1", restoreFallback: true}
	worker := liveWorker()
	worker.ReviewerHarness = domain.ReviewerClaudeCode
	eng := newEngineForTest(store, fakeSessions{rec: worker, ok: true}, prAt("sha1"), fakeProjects{}, launcher)

	res, err := eng.RestoreReviewer(context.Background(), "mer-1")
	if err != nil {
		t.Fatalf("RestoreReviewer: %v", err)
	}
	if !res.Restored || res.ReviewerHandleID != "review-mer-1" {
		t.Fatalf("restore result = %+v", res)
	}
	if got := store.runs[0]; got.Status != domain.ReviewRunFailed || !strings.Contains(got.Body, "retry") {
		t.Fatalf("run after fresh fallback = %+v, want retryable failure", got)
	}
	if store.review.ReviewerHandleID != "review-mer-1" {
		t.Fatalf("fresh idle reviewer handle = %q", store.review.ReviewerHandleID)
	}
}

func TestRestoreReviewerPreservesHookOwnedActivityStateAfterRestore(t *testing.T) {
	store := &fakeStore{
		review: &domain.Review{
			ID:                    "rev-1",
			SessionID:             "mer-1",
			Harness:               domain.ReviewerCodex,
			ReviewerHandleID:      "stale-pane",
			AgentSessionID:        "native-review-1",
			ReviewerActivityState: domain.ActivityIdle,
		},
		runs: []domain.ReviewRun{{
			ID: "run-1", ReviewID: "rev-1", SessionID: "mer-1", Harness: domain.ReviewerCodex,
			PRURL: "https://github.com/o/r/pull/1", TargetSHA: "sha1", Status: domain.ReviewRunComplete, Verdict: domain.VerdictApproved,
		}},
	}
	launcher := &fakeLauncher{
		alive:          false,
		handle:         "review-mer-1",
		agentSessionID: "native-review-2",
		onRestore: func(LaunchSpec) {
			// Simulate the relaunched reviewer reporting newer activity before the
			// restore finalization writes handle/native-id metadata.
			store.mutateReview(domain.ReviewerCodex, func(review *domain.Review) {
				review.ReviewerActivityState = domain.ActivityActive
			})
		},
	}
	worker := liveWorker()
	worker.ReviewerHarness = domain.ReviewerCodex
	eng := newEngineForTest(store, fakeSessions{rec: worker, ok: true}, prAt("sha1"), fakeProjects{}, launcher)

	res, err := eng.RestoreReviewer(context.Background(), "mer-1")
	if err != nil {
		t.Fatalf("RestoreReviewer: %v", err)
	}
	if !res.Restored {
		t.Fatalf("result = %+v, want restored reviewer", res)
	}
	if store.review.ReviewerHandleID != "review-mer-1" || store.review.AgentSessionID != "native-review-2" {
		t.Fatalf("review metadata = %+v, want restored reviewer metadata", store.review)
	}
	if store.review.ReviewerActivityState != domain.ActivityActive {
		t.Fatalf("review activity state = %q, want active hook state preserved", store.review.ReviewerActivityState)
	}
}

func TestRestoreReviewerClearsExitedActivityForRelaunchedReviewer(t *testing.T) {
	store := &fakeStore{
		review: &domain.Review{
			ID: "rev-1", SessionID: "mer-1", Harness: domain.ReviewerClaudeCode,
			AgentSessionID: "native-1", ReviewerActivityState: domain.ActivityExited,
		},
		runs: []domain.ReviewRun{{
			ID: "run-1", ReviewID: "rev-1", SessionID: "mer-1", Harness: domain.ReviewerClaudeCode,
			PRURL: "https://github.com/o/r/pull/1", TargetSHA: "sha1", Status: domain.ReviewRunComplete, Verdict: domain.VerdictApproved,
		}},
	}
	launcher := &fakeLauncher{alive: false, handle: "review-mer-1"}
	worker := liveWorker()
	worker.ReviewerHarness = domain.ReviewerClaudeCode
	eng := newEngineForTest(store, fakeSessions{rec: worker, ok: true}, prAt("sha1"), fakeProjects{}, launcher)

	if _, err := eng.RestoreReviewer(context.Background(), "mer-1"); err != nil {
		t.Fatalf("RestoreReviewer: %v", err)
	}
	if store.review.ReviewerHandleID != "review-mer-1" || store.review.ReviewerActivityState != domain.ActivityIdle {
		t.Fatalf("review = handle %q activity %q, want relaunched reviewer idle", store.review.ReviewerHandleID, store.review.ReviewerActivityState)
	}
}

func TestRestoreReviewerKeepsExitedActivityWhenRelaunchFails(t *testing.T) {
	store := &fakeStore{
		review: &domain.Review{
			ID: "rev-1", SessionID: "mer-1", Harness: domain.ReviewerClaudeCode,
			AgentSessionID: "native-1", ReviewerActivityState: domain.ActivityExited,
		},
		runs: []domain.ReviewRun{{ID: "run-1", ReviewID: "rev-1", SessionID: "mer-1", Harness: domain.ReviewerClaudeCode, Status: domain.ReviewRunComplete}},
	}
	launcher := &fakeLauncher{alive: false, spawnErr: errors.New("resume failed")}
	worker := liveWorker()
	worker.ReviewerHarness = domain.ReviewerClaudeCode
	eng := newEngineForTest(store, fakeSessions{rec: worker, ok: true}, prAt("sha1"), fakeProjects{}, launcher)

	if _, err := eng.RestoreReviewer(context.Background(), "mer-1"); err == nil {
		t.Fatal("RestoreReviewer succeeded, want relaunch failure")
	}
	if store.review.ReviewerActivityState != domain.ActivityExited {
		t.Fatalf("activity = %q, want exited after a failed relaunch", store.review.ReviewerActivityState)
	}
}

func TestRestoreReviewerFailsRunningRunWhenTerminalRestoreErrors(t *testing.T) {
	store := &fakeStore{
		review: &domain.Review{
			ID: "rev-1", SessionID: "mer-1", Harness: domain.ReviewerClaudeCode,
			ReviewerHandleID: "review-mer-1", AgentSessionID: "native-1",
		},
		runs: []domain.ReviewRun{{
			ID: "run-1", ReviewID: "rev-1", SessionID: "mer-1", Harness: domain.ReviewerClaudeCode,
			Status: domain.ReviewRunRunning,
		}},
	}
	launcher := &fakeLauncher{alive: false, spawnErr: errors.New("resume failed")}
	worker := liveWorker()
	worker.ReviewerHarness = domain.ReviewerClaudeCode
	eng := newEngineForTest(store, fakeSessions{rec: worker, ok: true}, prAt("sha1"), fakeProjects{}, launcher)

	if _, err := eng.RestoreReviewer(context.Background(), "mer-1"); err == nil || !strings.Contains(err.Error(), "resume failed") {
		t.Fatalf("RestoreReviewer error = %v, want resume failure", err)
	}
	if got := store.runs[0]; got.Status != domain.ReviewRunFailed || !strings.Contains(got.Body, "resume failed") {
		t.Fatalf("run after restore error = %+v", got)
	}
}

func TestRestoreReviewerClaimsNewLaunchBeforeRestoreHooksWithFencedStore(t *testing.T) {
	ctx := context.Background()
	st := newSQLiteReviewStore(t)
	worker := liveWorker()
	worker.ReviewerHarness = domain.ReviewerCodex
	seedReviewWorker(t, st, worker)
	now := time.Now().UTC().Truncate(time.Second)
	if err := st.UpsertReview(ctx, domain.Review{
		ID:                    "rev-1",
		SessionID:             worker.ID,
		ProjectID:             worker.ProjectID,
		Harness:               domain.ReviewerCodex,
		PRURL:                 "https://github.com/o/r/pull/1",
		ReviewerHandleID:      "stale-pane",
		AgentSessionID:        "native-old",
		ReviewerLaunchID:      "launch-old",
		ReviewerActivityState: domain.ActivityIdle,
		CreatedAt:             now,
		UpdatedAt:             now,
	}); err != nil {
		t.Fatalf("upsert existing review: %v", err)
	}
	if err := st.InsertReviewRun(ctx, domain.ReviewRun{
		ID:        "run-1",
		ReviewID:  "rev-1",
		SessionID: worker.ID,
		Harness:   domain.ReviewerCodex,
		PRURL:     "https://github.com/o/r/pull/1",
		TargetSHA: "sha1",
		Status:    domain.ReviewRunComplete,
		Verdict:   domain.VerdictApproved,
		CreatedAt: now,
	}); err != nil {
		t.Fatalf("insert review run: %v", err)
	}
	launcher := &fakeLauncher{
		alive:          false,
		handle:         "review-mer-1",
		agentSessionID: "native-review-2",
		onRestore: func(spec LaunchSpec) {
			updated, err := st.UpdateReviewActivity(ctx, spec.ReviewSessionID, domain.ActivityActive, "native-review-2", spec.LaunchID)
			if err != nil {
				t.Fatalf("restore hook update: %v", err)
			}
			if !updated {
				t.Fatal("restore hook update rejected before restore completed")
			}
		},
	}
	eng := newEngineForTest(st, fakeSessions{rec: worker, ok: true}, prAt("sha1"), fakeProjects{}, launcher)

	res, err := eng.RestoreReviewer(ctx, worker.ID)
	if err != nil {
		t.Fatalf("RestoreReviewer: %v", err)
	}
	if !res.Restored {
		t.Fatalf("result = %+v, want restored reviewer", res)
	}
	got, ok, err := st.GetReviewBySessionAndHarness(ctx, worker.ID, domain.ReviewerCodex)
	if err != nil || !ok {
		t.Fatalf("get persisted review: ok=%v err=%v", ok, err)
	}
	if got.ReviewerLaunchID == "launch-old" || got.ReviewerLaunchID == "" {
		t.Fatalf("review launch id = %q, want claimed replacement generation", got.ReviewerLaunchID)
	}
	if got.ReviewerActivityState != domain.ActivityActive || got.AgentSessionID != "native-review-2" || got.ReviewerHandleID != "review-mer-1" {
		t.Fatalf("persisted review = %+v", got)
	}
}

func TestRestoreReviewerUsesSelectedHarnessSessionAndKillsOtherActivePane(t *testing.T) {
	store := &fakeStore{
		review: &domain.Review{ID: "rev-1", SessionID: "mer-1", Harness: domain.ReviewerCodex, ReviewerHandleID: "codex-pane", AgentSessionID: "codex-native"},
		reviews: map[domain.ReviewerHarness]domain.Review{
			domain.ReviewerCodex: {ID: "rev-1", SessionID: "mer-1", Harness: domain.ReviewerCodex, ReviewerHandleID: "codex-pane", AgentSessionID: "codex-native"},
			domain.ReviewerKiro:  {ID: "rev-open", SessionID: "mer-1", ProjectID: "mer", Harness: domain.ReviewerKiro, AgentSessionID: "opencode-native"},
		},
		runs: []domain.ReviewRun{
			{ID: "codex-run", ReviewID: "rev-1", SessionID: "mer-1", Harness: domain.ReviewerCodex, PRURL: "https://github.com/o/r/pull/1", TargetSHA: "sha1", Status: domain.ReviewRunComplete, Verdict: domain.VerdictApproved},
			{ID: "opencode-run", ReviewID: "rev-1", SessionID: "mer-1", Harness: domain.ReviewerKiro, PRURL: "https://github.com/o/r/pull/1", TargetSHA: "sha1", Status: domain.ReviewRunComplete, Verdict: domain.VerdictApproved},
		},
	}
	worker := liveWorker()
	worker.ReviewerHarness = domain.ReviewerKiro
	launcher := &fakeLauncher{alive: true, handle: "opencode-pane", agentSessionID: "opencode-native"}
	eng := newEngineForTest(store, fakeSessions{rec: worker, ok: true}, prAt("sha1"), fakeProjects{}, launcher)

	res, err := eng.RestoreReviewer(context.Background(), "mer-1")
	if err != nil {
		t.Fatalf("RestoreReviewer: %v", err)
	}
	if !res.Restored || res.ReviewerHandleID != "opencode-pane" || !launcher.restored {
		t.Fatalf("expected opencode reviewer restore: res=%+v launcher=%+v", res, launcher)
	}
	if !launcher.destroyed || launcher.destroyedHandle != "codex-pane" {
		t.Fatalf("expected active codex pane to be destroyed: %+v", launcher)
	}
	if launcher.gotSpec.Harness != domain.ReviewerKiro || launcher.gotSpec.AgentSessionID != "opencode-native" {
		t.Fatalf("restore spec = %+v", launcher.gotSpec)
	}
	if len(launcher.gotSpec.PreviousRuns) != 1 || launcher.gotSpec.PreviousRuns[0].ID != "opencode-run" {
		t.Fatalf("previous runs = %+v, want only opencode history", launcher.gotSpec.PreviousRuns)
	}
	if store.review.Harness != domain.ReviewerKiro || store.review.ReviewerHandleID != "opencode-pane" || store.review.AgentSessionID != "opencode-native" {
		t.Fatalf("active review row = %+v, want restored opencode", store.review)
	}
}

func TestRestoreReviewerSkipsIdleRestoreForNonReusableReviewer(t *testing.T) {
	store := &fakeStore{
		review: &domain.Review{ID: "rev-1", SessionID: "mer-1", Harness: domain.ReviewerCodex, ReviewerHandleID: "review-mer-1"},
		runs:   []domain.ReviewRun{{ID: "run-1", ReviewID: "rev-1", SessionID: "mer-1", Harness: domain.ReviewerCodex, PRURL: "https://github.com/o/r/pull/1", TargetSHA: "sha1", Status: domain.ReviewRunComplete, Verdict: domain.VerdictApproved}},
	}
	launcher := &fakeLauncher{alive: false, handle: "review-mer-1", reusableSet: true, reusable: false}
	worker := liveWorker()
	worker.ReviewerHarness = domain.ReviewerCodex
	eng := newEngineForTest(store, fakeSessions{rec: worker, ok: true}, prAt("sha1"), fakeProjects{}, launcher)

	res, err := eng.RestoreReviewer(context.Background(), "mer-1")
	if err != nil {
		t.Fatalf("RestoreReviewer: %v", err)
	}
	if res.Restored || launcher.restored {
		t.Fatalf("a one-shot reviewer must not be restored idle: res=%+v launcher=%+v", res, launcher)
	}
}
