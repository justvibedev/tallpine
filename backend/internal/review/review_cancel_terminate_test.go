package review

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/domain"
)

func TestCancelInterruptsReviewerAndCancelsRunningRuns(t *testing.T) {
	store := &fakeStore{
		review: &domain.Review{ID: "rev-1", SessionID: "mer-1", Harness: domain.ReviewerCodex, ReviewerHandleID: "review-mer-1"},
		runs: []domain.ReviewRun{
			{ID: "run-1", ReviewID: "rev-1", SessionID: "mer-1", PRURL: "https://github.com/o/r/pull/1", TargetSHA: "sha1", Status: domain.ReviewRunRunning},
			{ID: "run-2", ReviewID: "rev-1", SessionID: "mer-1", PRURL: "https://github.com/o/r/pull/2", TargetSHA: "sha2", Status: domain.ReviewRunComplete, Verdict: domain.VerdictApproved},
		},
	}
	launcher := &fakeLauncher{}
	prs := fakePRs{prs: []domain.PullRequest{
		{URL: "https://github.com/o/r/pull/1", Number: 1, HeadSHA: "sha1"},
		{URL: "https://github.com/o/r/pull/2", Number: 2, HeadSHA: "sha2"},
	}}
	eng := newEngineForTest(store, fakeSessions{rec: liveWorker(), ok: true}, prs, fakeProjects{}, launcher)

	res, err := eng.Cancel(context.Background(), "mer-1")
	if err != nil {
		t.Fatalf("Cancel: %v", err)
	}
	if !launcher.cancelled || launcher.cancelledHandle != "review-mer-1" {
		t.Fatalf("launcher cancel = %v handle=%q", launcher.cancelled, launcher.cancelledHandle)
	}
	if launcher.cancelledHarness != domain.ReviewerCodex {
		t.Fatalf("cancel harness = %q, want codex", launcher.cancelledHarness)
	}
	if len(res.CancelledRuns) != 1 || res.CancelledRuns[0].ID != "run-1" {
		t.Fatalf("cancelled runs = %+v", res.CancelledRuns)
	}
	if store.runs[0].Status != domain.ReviewRunCancelled || !strings.Contains(store.runs[0].Body, "cancelled") {
		t.Fatalf("run not marked cancelled: %+v", store.runs[0])
	}
	if store.runs[1].Status != domain.ReviewRunComplete {
		t.Fatalf("non-running run was changed: %+v", store.runs[1])
	}
	if store.listAllReviewRunHits != 1 {
		t.Fatalf("full review run list calls = %d, want 1 for final plan refresh only", store.listAllReviewRunHits)
	}
	if res.Reviews[0].Status == ReviewStateRunning {
		t.Fatalf("review state still running: %+v", res.Reviews[0])
	}
}

func TestCancelTargetsRunningReviewerHarness(t *testing.T) {
	store := &fakeStore{
		review: &domain.Review{ID: "rev-1", SessionID: "mer-1", Harness: domain.ReviewerCodex, ReviewerHandleID: "codex-pane"},
		reviews: map[domain.ReviewerHarness]domain.Review{
			domain.ReviewerCodex: {ID: "rev-1", SessionID: "mer-1", Harness: domain.ReviewerCodex, ReviewerHandleID: "codex-pane"},
			domain.ReviewerKiro:  {ID: "rev-open", SessionID: "mer-1", Harness: domain.ReviewerKiro, ReviewerHandleID: "opencode-pane"},
		},
		runs: []domain.ReviewRun{
			{ID: "run-open", ReviewID: "rev-open", SessionID: "mer-1", Harness: domain.ReviewerKiro, PRURL: "https://github.com/o/r/pull/1", TargetSHA: "sha1", Status: domain.ReviewRunRunning},
			{ID: "run-codex", ReviewID: "rev-1", SessionID: "mer-1", Harness: domain.ReviewerCodex, PRURL: "https://github.com/o/r/pull/2", TargetSHA: "sha2", Status: domain.ReviewRunComplete, Verdict: domain.VerdictApproved},
		},
	}
	worker := liveWorker()
	worker.ReviewerHarness = domain.ReviewerCodex
	launcher := &fakeLauncher{}
	eng := newEngineForTest(store, fakeSessions{rec: worker, ok: true}, prAt("sha1"), fakeProjects{}, launcher)

	res, err := eng.Cancel(context.Background(), "mer-1")
	if err != nil {
		t.Fatalf("Cancel: %v", err)
	}
	if launcher.cancelledHandle != "opencode-pane" || launcher.cancelledHarness != domain.ReviewerKiro {
		t.Fatalf("cancelled handle=%q harness=%q, want opencode pane", launcher.cancelledHandle, launcher.cancelledHarness)
	}
	if len(res.CancelledRuns) != 1 || res.CancelledRuns[0].ID != "run-open" {
		t.Fatalf("cancelled runs = %+v", res.CancelledRuns)
	}
	if store.runs[0].Status != domain.ReviewRunCancelled {
		t.Fatalf("opencode run not cancelled: %+v", store.runs[0])
	}
	if store.runs[1].Status != domain.ReviewRunComplete {
		t.Fatalf("codex run was changed: %+v", store.runs[1])
	}
}

func TestCancelDoesNotInterruptIdleReviewer(t *testing.T) {
	store := &fakeStore{
		review: &domain.Review{ID: "rev-1", SessionID: "mer-1", Harness: domain.ReviewerCodex, ReviewerHandleID: "review-mer-1"},
		runs: []domain.ReviewRun{{
			ID: "run-1", ReviewID: "rev-1", SessionID: "mer-1", Harness: domain.ReviewerCodex,
			PRURL: "https://github.com/o/r/pull/1", TargetSHA: "sha1", Status: domain.ReviewRunComplete, Verdict: domain.VerdictApproved,
		}},
	}
	launcher := &fakeLauncher{}
	eng := newEngineForTest(store, fakeSessions{rec: liveWorker(), ok: true}, prAt("sha1"), fakeProjects{}, launcher)

	res, err := eng.Cancel(context.Background(), "mer-1")
	if err != nil {
		t.Fatalf("Cancel: %v", err)
	}
	if launcher.cancelled {
		t.Fatalf("idle reviewer should not be interrupted: %+v", launcher)
	}
	if len(res.CancelledRuns) != 0 {
		t.Fatalf("cancelled runs = %+v, want none", res.CancelledRuns)
	}
	if res.ReviewerHandleID != "review-mer-1" {
		t.Fatalf("reviewer handle = %q, want review-mer-1", res.ReviewerHandleID)
	}
}

func TestCancelMarksRunsCancelledWhenReviewerHandleIsGone(t *testing.T) {
	store := &fakeStore{
		review: &domain.Review{ID: "rev-1", SessionID: "mer-1", Harness: domain.ReviewerCodex, ReviewerHandleID: "review-mer-1"},
		runs: []domain.ReviewRun{{
			ID: "run-1", ReviewID: "rev-1", SessionID: "mer-1",
			PRURL: "https://github.com/o/r/pull/1", TargetSHA: "sha1", Status: domain.ReviewRunRunning,
		}},
	}
	launcher := &fakeLauncher{cancelErr: errors.New("runtime: session not found")}
	eng := newEngineForTest(store, fakeSessions{rec: liveWorker(), ok: true}, prAt("sha1"), fakeProjects{}, launcher)

	res, err := eng.Cancel(context.Background(), "mer-1")
	if err != nil {
		t.Fatalf("Cancel: %v", err)
	}
	if !launcher.cancelled {
		t.Fatal("expected launcher cancellation to be attempted")
	}
	if got := store.runs[0]; got.Status != domain.ReviewRunCancelled {
		t.Fatalf("run not marked cancelled after stale handle: %+v", got)
	}
	if len(res.CancelledRuns) != 1 || res.CancelledRuns[0].ID != "run-1" {
		t.Fatalf("cancelled runs = %+v", res.CancelledRuns)
	}
}

func TestCancelKeepsRunsRunningWhenReviewerCancelFailsAndHandleIsAlive(t *testing.T) {
	store := &fakeStore{
		review: &domain.Review{ID: "rev-1", SessionID: "mer-1", Harness: domain.ReviewerCodex, ReviewerHandleID: "review-mer-1"},
		runs: []domain.ReviewRun{{
			ID: "run-1", ReviewID: "rev-1", SessionID: "mer-1",
			PRURL: "https://github.com/o/r/pull/1", TargetSHA: "sha1", Status: domain.ReviewRunRunning,
		}},
	}
	launcher := &fakeLauncher{alive: true, cancelErr: errors.New("interrupt failed")}
	eng := newEngineForTest(store, fakeSessions{rec: liveWorker(), ok: true}, prAt("sha1"), fakeProjects{}, launcher)

	if _, err := eng.Cancel(context.Background(), "mer-1"); err == nil {
		t.Fatal("Cancel err = nil, want interrupt failure")
	}
	if got := store.runs[0]; got.Status != domain.ReviewRunRunning {
		t.Fatalf("run should remain running when reviewer is still alive: %+v", got)
	}
}

func TestSwitchReviewerRestartsLivePaneWhenOnlyConfigChanges(t *testing.T) {
	store := &fakeStore{
		review: &domain.Review{ID: "rev-1", SessionID: "mer-1", Harness: domain.ReviewerCodex, ReviewerHandleID: "codex-pane", AgentSessionID: "codex-native"},
		reviews: map[domain.ReviewerHarness]domain.Review{
			domain.ReviewerCodex: {ID: "rev-1", SessionID: "mer-1", Harness: domain.ReviewerCodex, ReviewerHandleID: "codex-pane", AgentSessionID: "codex-native"},
		},
		runs: []domain.ReviewRun{{ID: "codex-run", ReviewID: "rev-1", SessionID: "mer-1", Harness: domain.ReviewerCodex, PRURL: "https://github.com/o/r/pull/1", TargetSHA: "sha1", Status: domain.ReviewRunComplete, Verdict: domain.VerdictApproved}},
	}
	worker := liveWorker()
	worker.ReviewerHarness = domain.ReviewerCodex
	worker.ReviewerConfig = domain.AgentConfig{Model: "gpt-old"}
	launcher := &fakeLauncher{alive: true, handle: "codex-pane-2"}
	eng := newEngineForTest(store, fakeSessions{rec: worker, ok: true}, prAt("sha1"), fakeProjects{}, launcher)

	res, err := eng.SwitchReviewer(context.Background(), "mer-1", domain.ReviewerCodex, domain.AgentConfig{Model: "gpt-new"})
	if err != nil {
		t.Fatalf("SwitchReviewer: %v", err)
	}
	if !launcher.destroyed || launcher.destroyedHandle != "codex-pane" {
		t.Fatalf("expected active pane destroyed: %+v", launcher)
	}
	if !launcher.restored || launcher.gotSpec.AgentConfig.Model != "gpt-new" || launcher.gotSpec.AgentSessionID != "" {
		t.Fatalf("restore spec = %+v, want restarted with new config and no native session", launcher.gotSpec)
	}
	if len(store.agentSessionUpdates) != 1 || store.agentSessionUpdates[0].agentSessionID != "" {
		t.Fatalf("agent session updates = %+v, want cleared native session", store.agentSessionUpdates)
	}
	if res.ReviewerHandleID != "codex-pane-2" || res.ReviewerHarness != domain.ReviewerCodex {
		t.Fatalf("result = %+v", res)
	}
}

func TestSwitchReviewerKeepsDefaultReviewerInheritanceWhenSavingConfig(t *testing.T) {
	store := &fakeStore{}
	worker := liveWorker()
	launcher := &fakeLauncher{handle: "review-mer-2"}
	projects := fakeProjects{cfg: domain.ProjectConfig{Reviewers: []domain.ReviewerConfig{{
		Harness: domain.ReviewerClaudeCode,
	}}}}
	eng := newEngineForTest(store, fakeSessions{rec: worker, ok: true}, prAt("sha1"), projects, launcher)

	res, err := eng.SwitchReviewer(context.Background(), "mer-1", "", domain.AgentConfig{Model: "claude-3.7"})
	if err != nil {
		t.Fatalf("SwitchReviewer: %v", err)
	}
	if len(store.reviewerConfigUpdates) != 1 {
		t.Fatalf("reviewer config updates = %+v, want one", store.reviewerConfigUpdates)
	}
	if got := store.reviewerConfigUpdates[0]; got.harness != "" || got.config.Model != "claude-3.7" {
		t.Fatalf("persisted reviewer config = %+v, want default reviewer + model", got)
	}
	if res.ReviewerHarness != domain.ReviewerClaudeCode {
		t.Fatalf("result reviewer harness = %q, want claude-code", res.ReviewerHarness)
	}
	worker.ReviewerHarness = store.reviewerConfigUpdates[0].harness
	worker.ReviewerConfig = store.reviewerConfigUpdates[0].config
	eng.projects = fakeProjects{cfg: domain.ProjectConfig{Reviewers: []domain.ReviewerConfig{{
		Harness: domain.ReviewerKiro,
	}}}}
	selected, selectedConfig, err := eng.reviewerSelection(context.Background(), worker)
	if err != nil {
		t.Fatalf("reviewerSelection after project change: %v", err)
	}
	if selected != domain.ReviewerKiro || selectedConfig.Model != "claude-3.7" {
		t.Fatalf("selection after project reviewer change = (%q, %+v), want inherited opencode config", selected, selectedConfig)
	}
}

func TestTerminateReviewerDestroysPaneAndCancelsRunningRuns(t *testing.T) {
	store := &fakeStore{
		review: &domain.Review{ID: "rev-1", SessionID: "mer-1", Harness: domain.ReviewerCodex, ReviewerHandleID: "review-mer-1"},
		runs: []domain.ReviewRun{{
			ID: "run-1", ReviewID: "rev-1", SessionID: "mer-1",
			Status: domain.ReviewRunRunning, Verdict: domain.VerdictNone,
		}},
	}
	launcher := &fakeLauncher{}
	eng := newEngineForTest(store, fakeSessions{rec: liveWorker(), ok: true}, prAt("sha1"), fakeProjects{}, launcher)

	res, err := eng.TerminateReviewer(context.Background(), "mer-1", "cancelled by worker termination")
	if err != nil {
		t.Fatalf("TerminateReviewer: %v", err)
	}
	if !launcher.destroyed || launcher.destroyedHandle != "review-mer-1" {
		t.Fatalf("launcher destroy = %v handle=%q", launcher.destroyed, launcher.destroyedHandle)
	}
	if launcher.cancelled {
		t.Fatal("TerminateReviewer must hard-destroy, not adapter-cancel")
	}
	if res.ReviewerHandleID != "review-mer-1" || len(res.CancelledRuns) != 1 {
		t.Fatalf("terminate result = %+v", res)
	}
	if store.runs[0].Status != domain.ReviewRunCancelled || store.runs[0].Body != "cancelled by worker termination" {
		t.Fatalf("run after terminate = %+v", store.runs[0])
	}
	if store.review.ReviewerHandleID != "" {
		t.Fatalf("reviewer handle after terminate = %q, want cleared", store.review.ReviewerHandleID)
	}
	list, err := eng.List(context.Background(), "mer-1")
	if err != nil {
		t.Fatalf("List after terminate: %v", err)
	}
	if list.ReviewerHandleID != "" {
		t.Fatalf("list reviewer handle after terminate = %q, want empty", list.ReviewerHandleID)
	}
}

func TestTerminateReviewerWaitsForInFlightTriggerSpawn(t *testing.T) {
	spawnStarted := make(chan struct{})
	unblockSpawn := make(chan struct{})
	destroyCalled := make(chan string, 1)
	store := &fakeStore{}
	launcher := &fakeLauncher{
		handle:        "review-mer-1",
		spawnStarted:  spawnStarted,
		unblockSpawn:  unblockSpawn,
		destroyCalled: destroyCalled,
	}
	eng := newEngineForTest(store, fakeSessions{rec: liveWorker(), ok: true}, prAt("sha1"), fakeProjects{}, launcher)

	triggerDone := make(chan error, 1)
	go func() {
		_, err := trigger(context.Background(), eng, "mer-1", domain.ReviewerCodex, domain.AgentConfig{})
		triggerDone <- err
	}()
	<-spawnStarted

	terminateDone := make(chan error, 1)
	go func() {
		_, err := eng.TerminateReviewer(context.Background(), "mer-1", "cancelled by worker termination")
		terminateDone <- err
	}()

	select {
	case handleID := <-destroyCalled:
		t.Fatalf("TerminateReviewer destroyed %q before trigger spawn completed", handleID)
	case <-time.After(25 * time.Millisecond):
	}
	close(unblockSpawn)
	if err := <-triggerDone; err != nil {
		t.Fatalf("Trigger: %v", err)
	}
	if err := <-terminateDone; err != nil {
		t.Fatalf("TerminateReviewer: %v", err)
	}
	if handleID := <-destroyCalled; handleID != "review-mer-1" {
		t.Fatalf("destroyed handle = %q, want review-mer-1", handleID)
	}
	if store.review == nil || store.review.ReviewerHandleID != "" {
		t.Fatalf("review row after terminate = %+v, want cleared handle", store.review)
	}
	if len(store.runs) != 1 || store.runs[0].Status != domain.ReviewRunCancelled {
		t.Fatalf("runs after terminate = %+v, want cancelled trigger run", store.runs)
	}
}

func TestTerminateReviewerCancelsRunningRunsWithoutReviewerHandle(t *testing.T) {
	store := &fakeStore{
		review: &domain.Review{ID: "rev-1", SessionID: "mer-1", Harness: domain.ReviewerCodex},
		runs: []domain.ReviewRun{{
			ID: "run-1", ReviewID: "rev-1", SessionID: "mer-1",
			Status: domain.ReviewRunRunning, Verdict: domain.VerdictNone,
		}},
	}
	launcher := &fakeLauncher{}
	eng := newEngineForTest(store, fakeSessions{rec: liveWorker(), ok: true}, prAt("sha1"), fakeProjects{}, launcher)

	res, err := eng.TerminateReviewer(context.Background(), "mer-1", "")
	if err != nil {
		t.Fatalf("TerminateReviewer: %v", err)
	}
	if launcher.destroyed {
		t.Fatal("destroy should not run without a reviewer handle")
	}
	if len(res.CancelledRuns) != 1 {
		t.Fatalf("cancelled runs = %d, want 1", len(res.CancelledRuns))
	}
	if store.runs[0].Status != domain.ReviewRunCancelled || store.runs[0].Body != "cancelled by worker session lifecycle" {
		t.Fatalf("run after terminate = %+v", store.runs[0])
	}
}

func TestTerminateReviewerNoopsWhenNoReviewHistory(t *testing.T) {
	store := &fakeStore{}
	launcher := &fakeLauncher{}
	eng := newEngineForTest(store, fakeSessions{rec: liveWorker(), ok: true}, prAt("sha1"), fakeProjects{}, launcher)

	if _, err := eng.TerminateReviewer(context.Background(), "mer-1", ""); err != nil {
		t.Fatalf("TerminateReviewer: %v", err)
	}
	if launcher.destroyed {
		t.Fatal("destroy should not run without a reviewer handle")
	}
}
