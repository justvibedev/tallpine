package review

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/domain"
)

func TestListReturnsHandleAndRuns(t *testing.T) {
	store := &fakeStore{
		review: &domain.Review{ID: "rev-1", SessionID: "mer-1", Harness: domain.ReviewerClaudeCode, ReviewerHandleID: "review-mer-1", ReviewerActivityState: domain.ActivityIdle},
		runs:   []domain.ReviewRun{{ID: "run-1", SessionID: "mer-1", PRURL: "https://github.com/o/r/pull/1", TargetSHA: "sha1"}},
	}
	eng := newEngineForTest(store, fakeSessions{rec: liveWorker(), ok: true}, prAt("sha1"), fakeProjects{}, &fakeLauncher{})
	got, err := eng.List(context.Background(), "mer-1")
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if got.ReviewerHandleID != "review-mer-1" || got.ReviewerHarness != domain.ReviewerClaudeCode || got.ReviewerActivityState != domain.ActivityIdle || len(got.Runs) != 1 {
		t.Fatalf("list = %+v", got)
	}
}

func TestListMarksRunningReviewFailedWhenReviewerExited(t *testing.T) {
	store := &fakeStore{
		review: &domain.Review{ID: "rev-1", SessionID: "mer-1", Harness: domain.ReviewerKiro, ReviewerHandleID: "review-mer-1", ReviewerActivityState: domain.ActivityActive},
		runs: []domain.ReviewRun{{
			ID: "run-1", ReviewID: "rev-1", SessionID: "mer-1", Harness: domain.ReviewerKiro,
			PRURL: "https://github.com/o/r/pull/1", TargetSHA: "sha1", Status: domain.ReviewRunRunning,
		}},
	}
	launcher := &fakeLauncher{alive: false}
	eng := newEngineForTest(store, fakeSessions{rec: liveWorker(), ok: true}, prAt("sha1"), fakeProjects{}, launcher)

	got, err := eng.List(context.Background(), "mer-1")
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if !launcher.aliveChecked {
		t.Fatal("expected reviewer liveness probe")
	}
	if got.ReviewerActivityState != domain.ActivityExited {
		t.Fatalf("activity = %q, want exited", got.ReviewerActivityState)
	}
	if len(got.Runs) != 1 || got.Runs[0].Status != domain.ReviewRunFailed || got.Runs[0].Body != reviewerExitedBeforeSubmission {
		t.Fatalf("runs = %+v, want failed reviewer-exit result", got.Runs)
	}
}

func TestListDoesNotTreatReviewerProbeFailureAsExit(t *testing.T) {
	store := &fakeStore{
		review: &domain.Review{ID: "rev-1", SessionID: "mer-1", Harness: domain.ReviewerKiro, ReviewerHandleID: "review-mer-1", ReviewerActivityState: domain.ActivityActive},
		runs: []domain.ReviewRun{{
			ID: "run-1", ReviewID: "rev-1", SessionID: "mer-1", Harness: domain.ReviewerKiro,
			PRURL: "https://github.com/o/r/pull/1", TargetSHA: "sha1", Status: domain.ReviewRunRunning,
		}},
	}
	launcher := &fakeLauncher{aliveErr: errors.New("runtime probe unavailable")}
	eng := newEngineForTest(store, fakeSessions{rec: liveWorker(), ok: true}, prAt("sha1"), fakeProjects{}, launcher)

	got, err := eng.List(context.Background(), "mer-1")
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if got.ReviewerActivityState != domain.ActivityActive || len(got.Runs) != 1 || got.Runs[0].Status != domain.ReviewRunRunning {
		t.Fatalf("list = %+v, want unchanged active review", got)
	}
}

func TestListMarksRunningReviewFailedWhenNonActiveReviewerExited(t *testing.T) {
	// A fresh launch has no hook state yet and a finished turn reads idle; a
	// pane that dies in either state must not leave its pass running forever.
	for _, state := range []domain.ActivityState{"", domain.ActivityIdle, domain.ActivityWaitingInput} {
		t.Run(string(state), func(t *testing.T) {
			store := &fakeStore{
				review: &domain.Review{ID: "rev-1", SessionID: "mer-1", Harness: domain.ReviewerClaudeCode, ReviewerHandleID: "review-mer-1", ReviewerActivityState: state},
				runs: []domain.ReviewRun{{
					ID: "run-1", ReviewID: "rev-1", SessionID: "mer-1", Harness: domain.ReviewerClaudeCode,
					PRURL: "https://github.com/o/r/pull/1", TargetSHA: "sha1", Status: domain.ReviewRunRunning,
				}},
			}
			eng := newEngineForTest(store, fakeSessions{rec: liveWorker(), ok: true}, prAt("sha1"), fakeProjects{}, &fakeLauncher{alive: false})

			got, err := eng.List(context.Background(), "mer-1")
			if err != nil {
				t.Fatalf("List: %v", err)
			}
			if got.ReviewerActivityState != domain.ActivityExited {
				t.Fatalf("activity = %q, want exited", got.ReviewerActivityState)
			}
			if len(got.Runs) != 1 || got.Runs[0].Status != domain.ReviewRunFailed || got.Runs[0].Body != reviewerExitedBeforeSubmission {
				t.Fatalf("runs = %+v, want failed reviewer-exit result", got.Runs)
			}
		})
	}
}

func TestListFailsRunningReviewOfReviewerMarkedExited(t *testing.T) {
	// The session-end hook records exited without settling the passes, and a
	// lingering pane must not make the probe override that fact.
	store := &fakeStore{
		review: &domain.Review{ID: "rev-1", SessionID: "mer-1", Harness: domain.ReviewerClaudeCode, ReviewerHandleID: "review-mer-1", ReviewerActivityState: domain.ActivityExited},
		runs: []domain.ReviewRun{{
			ID: "run-1", ReviewID: "rev-1", SessionID: "mer-1", Harness: domain.ReviewerClaudeCode,
			PRURL: "https://github.com/o/r/pull/1", TargetSHA: "sha1", Status: domain.ReviewRunRunning,
		}},
	}
	eng := newEngineForTest(store, fakeSessions{rec: liveWorker(), ok: true}, prAt("sha1"), fakeProjects{}, &fakeLauncher{alive: true})

	got, err := eng.List(context.Background(), "mer-1")
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if got.ReviewerActivityState != domain.ActivityExited {
		t.Fatalf("activity = %q, want exited", got.ReviewerActivityState)
	}
	if len(got.Runs) != 1 || got.Runs[0].Status != domain.ReviewRunFailed || got.Runs[0].Body != reviewerExitedBeforeSubmission {
		t.Fatalf("runs = %+v, want failed reviewer-exit result", got.Runs)
	}
}

func TestListFailsRunOfLiveReviewerIdlePastGrace(t *testing.T) {
	now := time.Unix(0, 0).UTC()
	store := &fakeStore{
		review: &domain.Review{
			ID: "rev-1", SessionID: "mer-1", Harness: domain.ReviewerClaudeCode, ReviewerHandleID: "review-mer-1",
			ReviewerActivityState: domain.ActivityIdle, InterfaceMode: domain.ReviewerInterfaceTUI,
			UpdatedAt: now.Add(-reviewerIdleGrace),
		},
		runs: []domain.ReviewRun{{
			ID: "run-1", ReviewID: "rev-1", SessionID: "mer-1", Harness: domain.ReviewerClaudeCode,
			PRURL: "https://github.com/o/r/pull/1", TargetSHA: "sha1", Status: domain.ReviewRunRunning,
			CreatedAt: now.Add(-reviewerIdleGrace - time.Minute),
		}},
	}
	eng := newEngineForTest(store, fakeSessions{rec: liveWorker(), ok: true}, prAt("sha1"), fakeProjects{}, &fakeLauncher{alive: true})

	got, err := eng.List(context.Background(), "mer-1")
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(got.Runs) != 1 || got.Runs[0].Status != domain.ReviewRunFailed || got.Runs[0].Body != reviewerIdleWithoutSubmission {
		t.Fatalf("runs = %+v, want failed idle-reviewer result", got.Runs)
	}
	// The pane is alive and reusable, so it is not marked exited.
	if got.ReviewerActivityState != domain.ActivityIdle {
		t.Fatalf("activity = %q, want idle", got.ReviewerActivityState)
	}
}

func TestListKeepsRunOfLiveReviewerUntilIdleGraceElapses(t *testing.T) {
	now := time.Unix(0, 0).UTC()
	old := now.Add(-reviewerIdleGrace - time.Minute)
	tests := []struct {
		name      string
		state     domain.ActivityState
		mode      domain.ReviewerInterfaceMode
		idleSince time.Time
		runAt     time.Time
	}{
		{name: "idle within grace", state: domain.ActivityIdle, mode: domain.ReviewerInterfaceTUI, idleSince: now.Add(-time.Minute), runAt: old},
		{name: "run newer than grace", state: domain.ActivityIdle, mode: domain.ReviewerInterfaceTUI, idleSince: old, runAt: now.Add(-time.Minute)},
		{name: "active", state: domain.ActivityActive, mode: domain.ReviewerInterfaceTUI, idleSince: now, runAt: old},
		{name: "chat settles on turn end", state: domain.ActivityIdle, mode: domain.ReviewerInterfaceChat, idleSince: old, runAt: old},
		{name: "unknown idle time", state: domain.ActivityIdle, mode: domain.ReviewerInterfaceTUI, runAt: old},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			store := &fakeStore{
				review: &domain.Review{
					ID: "rev-1", SessionID: "mer-1", Harness: domain.ReviewerClaudeCode, ReviewerHandleID: "review-mer-1",
					ReviewerActivityState: tt.state, InterfaceMode: tt.mode, UpdatedAt: tt.idleSince,
				},
				runs: []domain.ReviewRun{{
					ID: "run-1", ReviewID: "rev-1", SessionID: "mer-1", Harness: domain.ReviewerClaudeCode,
					PRURL: "https://github.com/o/r/pull/1", TargetSHA: "sha1", Status: domain.ReviewRunRunning,
					CreatedAt: tt.runAt,
				}},
			}
			eng := newEngineForTest(store, fakeSessions{rec: liveWorker(), ok: true}, prAt("sha1"), fakeProjects{}, &fakeLauncher{alive: true})

			got, err := eng.List(context.Background(), "mer-1")
			if err != nil {
				t.Fatalf("List: %v", err)
			}
			if len(got.Runs) != 1 || got.Runs[0].Status != domain.ReviewRunRunning {
				t.Fatalf("runs = %+v, want the pass still running", got.Runs)
			}
		})
	}
}

func TestListReturnsActiveOneShotOverrideHandle(t *testing.T) {
	store := &fakeStore{
		review: &domain.Review{ID: "rev-1", SessionID: "mer-1", Harness: domain.ReviewerKiro, ReviewerHandleID: "opencode-pane"},
		runs: []domain.ReviewRun{{
			ID:        "run-1",
			SessionID: "mer-1",
			Harness:   domain.ReviewerKiro,
			PRURL:     "https://github.com/o/r/pull/1",
			TargetSHA: "sha1",
			Status:    domain.ReviewRunRunning,
		}},
	}
	worker := liveWorker()
	worker.ReviewerHarness = domain.ReviewerCodex
	eng := newEngineForTest(store, fakeSessions{rec: worker, ok: true}, prAt("sha1"), fakeProjects{}, &fakeLauncher{})

	got, err := eng.List(context.Background(), "mer-1")
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if got.ReviewerHandleID != "opencode-pane" || got.ReviewerHarness != domain.ReviewerKiro {
		t.Fatalf("list = %+v, want active opencode override handle", got)
	}
}

func TestListFailsActiveReviewerRunPastPassDeadline(t *testing.T) {
	now := time.Unix(0, 0).UTC()
	deadline := 45 * time.Minute
	pr := "https://github.com/o/r/pull/1"
	tests := []struct {
		name     string
		deadline time.Duration
		mode     domain.ReviewerInterfaceMode
		runAt    time.Time
		wantFail bool
	}{
		{name: "terminal wedged past deadline", deadline: deadline, mode: domain.ReviewerInterfaceTUI, runAt: now.Add(-deadline), wantFail: true},
		{name: "chat wedged past deadline", deadline: deadline, mode: domain.ReviewerInterfaceChat, runAt: now.Add(-deadline - time.Minute), wantFail: true},
		{name: "long healthy review within deadline", deadline: deadline, mode: domain.ReviewerInterfaceTUI, runAt: now.Add(-deadline + time.Minute)},
		{name: "deadline off", mode: domain.ReviewerInterfaceTUI, runAt: now.Add(-24 * time.Hour)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			store := &fakeStore{
				review: &domain.Review{
					ID: "rev-1", SessionID: "mer-1", Harness: domain.ReviewerClaudeCode, ReviewerHandleID: "review-mer-1",
					ReviewerActivityState: domain.ActivityActive, InterfaceMode: tt.mode, UpdatedAt: now,
				},
				runs: []domain.ReviewRun{{
					ID: "run-1", ReviewID: "rev-1", SessionID: "mer-1", Harness: domain.ReviewerClaudeCode,
					PRURL: pr, TargetSHA: "sha1", Status: domain.ReviewRunRunning, CreatedAt: tt.runAt,
				}},
			}
			eng := newEngineForTest(store, fakeSessions{rec: liveWorker(), ok: true}, prAt("sha1"), fakeProjects{}, &fakeLauncher{alive: true})
			eng.passDeadline = tt.deadline

			got, err := eng.List(context.Background(), "mer-1")
			if err != nil {
				t.Fatalf("List: %v", err)
			}
			if !tt.wantFail {
				if got.Runs[0].Status != domain.ReviewRunRunning {
					t.Fatalf("run = %+v, want still running", got.Runs[0])
				}
				return
			}
			want := "reviewer did not submit a result within the 45m0s review deadline"
			if got.Runs[0].Status != domain.ReviewRunFailed || got.Runs[0].Body != want {
				t.Fatalf("run = %+v, want failed with %q", got.Runs[0], want)
			}
			// Only the pass is failed; the live reviewer is not marked exited.
			if got.ReviewerActivityState != domain.ActivityActive {
				t.Fatalf("activity = %q, want active", got.ReviewerActivityState)
			}
		})
	}
}

func TestManualTriggerReleasesHeadOfReviewerPastPassDeadline(t *testing.T) {
	now := time.Unix(0, 0).UTC()
	store := &fakeStore{
		review: &domain.Review{
			ID: "rev-1", SessionID: "mer-1", Harness: domain.ReviewerClaudeCode, ReviewerHandleID: "review-mer-1",
			ReviewerActivityState: domain.ActivityActive, InterfaceMode: domain.ReviewerInterfaceTUI, UpdatedAt: now.Add(-time.Hour),
		},
		runs: []domain.ReviewRun{{
			ID: "run-1", ReviewID: "rev-1", SessionID: "mer-1", Harness: domain.ReviewerClaudeCode,
			PRURL: "https://github.com/o/r/pull/1", TargetSHA: "sha1", Status: domain.ReviewRunRunning, CreatedAt: now.Add(-time.Hour),
		}},
	}
	eng := newEngineForTest(store, fakeSessions{rec: liveWorker(), ok: true}, prAt("sha1"), fakeProjects{}, &fakeLauncher{alive: true, handle: "review-mer-1"})
	eng.passDeadline = 45 * time.Minute

	res, err := eng.TriggerWithOptions(context.Background(), "mer-1", TriggerOptions{Source: domain.ReviewTriggerManual})
	if err != nil {
		t.Fatalf("TriggerWithOptions: %v", err)
	}
	if store.runs[0].Status != domain.ReviewRunFailed {
		t.Fatalf("wedged run = %+v, want failed", store.runs[0])
	}
	if !res.Created || len(store.runs) != 2 {
		t.Fatalf("overdue pass did not release the head: result=%+v runs=%+v", res, store.runs)
	}
}

func TestEndedRunNeedsNotice(t *testing.T) {
	tests := []struct {
		status domain.ReviewRunStatus
		body   string
		want   bool
	}{
		{domain.ReviewRunFailed, reviewerExitedBeforeSubmission, true},
		{domain.ReviewRunFailed, "launch failed", true},
		{domain.ReviewRunFailed, reviewRunSupersededReason, false},
		{domain.ReviewRunFailed, "reviewer Chat turn ended without submitting a result", true},
		{domain.ReviewRunCancelled, reviewerTerminalUnavailableReason, true},
		{domain.ReviewRunCancelled, reviewerChatUnavailableReason, true},
		{domain.ReviewRunCancelled, "cancelled by user", false},
		{domain.ReviewRunCancelled, "cancelled by worker session termination", false},
		{domain.ReviewRunComplete, "", false},
	}
	for _, tt := range tests {
		if got := EndedRunNeedsNotice(domain.ReviewRun{Status: tt.status, Body: tt.body}); got != tt.want {
			t.Errorf("EndedRunNeedsNotice(%s, %q) = %v, want %v", tt.status, tt.body, got, tt.want)
		}
	}
}

// A launch or restore that hangs while holding the worker lock, or a startup
// Chat recovery that never finishes, must not keep a pass alive past the
// deadline.
func TestFailOverdueRunsIgnoresBusyWorkerAndPendingChatRecovery(t *testing.T) {
	now := time.Unix(0, 0).UTC()
	store := &fakeStore{
		review: &domain.Review{ID: "rev-1", SessionID: "mer-1", Harness: domain.ReviewerClaudeCode, ReviewerHandleID: "review-mer-1",
			ReviewerActivityState: domain.ActivityActive, InterfaceMode: domain.ReviewerInterfaceChat},
		runs: []domain.ReviewRun{
			{ID: "overdue", ReviewID: "rev-1", SessionID: "mer-1", Harness: domain.ReviewerClaudeCode, PRURL: "https://github.com/o/r/pull/1",
				TargetSHA: "sha1", Status: domain.ReviewRunRunning, CreatedAt: now.Add(-time.Hour)},
			{ID: "fresh", ReviewID: "rev-1", SessionID: "mer-1", Harness: domain.ReviewerClaudeCode, PRURL: "https://github.com/o/r/pull/2",
				TargetSHA: "sha2", Status: domain.ReviewRunRunning, CreatedAt: now.Add(-time.Minute)},
		},
	}
	eng := New(Deps{Store: store, Sessions: fakeSessions{rec: liveWorker(), ok: true}, PRs: prAt("sha1"), Projects: fakeProjects{},
		Launcher: &fakeLauncher{alive: true}, ChatRecoveryDone: make(chan struct{}), PassDeadline: 45 * time.Minute,
		Clock: func() time.Time { return now }})
	unlock := eng.lockWorker("mer-1") // a restore stuck mid-way
	defer unlock()

	changed, err := eng.FailOverdueRuns(context.Background(), "mer-1")
	if err != nil || !changed {
		t.Fatalf("FailOverdueRuns changed=%v err=%v, want the overdue pass failed", changed, err)
	}
	if store.runs[0].Status != domain.ReviewRunFailed || !strings.Contains(store.runs[0].Body, "45m0s review deadline") {
		t.Fatalf("overdue run = %+v, want failed by the deadline", store.runs[0])
	}
	if store.runs[1].Status != domain.ReviewRunRunning {
		t.Fatalf("fresh run = %+v, want still running", store.runs[1])
	}
}

func TestReconcileSkipsWorkerBusyWithTriggerOrRestore(t *testing.T) {
	store := &fakeStore{
		review: &domain.Review{ID: "rev-1", SessionID: "mer-1", Harness: domain.ReviewerClaudeCode, ReviewerHandleID: "review-mer-1",
			ReviewerActivityState: domain.ActivityExited, InterfaceMode: domain.ReviewerInterfaceTUI},
		runs: []domain.ReviewRun{{ID: "run-1", ReviewID: "rev-1", SessionID: "mer-1", Harness: domain.ReviewerClaudeCode,
			PRURL: "https://github.com/o/r/pull/1", TargetSHA: "sha1", Status: domain.ReviewRunRunning, CreatedAt: time.Unix(0, 0).UTC()}},
	}
	eng := newEngineForTest(store, fakeSessions{rec: liveWorker(), ok: true}, prAt("sha1"), fakeProjects{}, &fakeLauncher{alive: false})
	unlock := eng.lockWorker("mer-1")
	if ok, err := eng.Reconcile(context.Background(), "mer-1"); err != nil || ok {
		t.Fatalf("Reconcile on a busy worker = %v, %v; want skipped without blocking", ok, err)
	}
	if store.runs[0].Status != domain.ReviewRunRunning {
		t.Fatalf("run = %+v, want untouched while the worker is busy", store.runs[0])
	}
	unlock()
	if ok, err := eng.Reconcile(context.Background(), "mer-1"); err != nil || !ok {
		t.Fatalf("Reconcile = %v, %v; want it to run once the worker is free", ok, err)
	}
	if store.runs[0].Status != domain.ReviewRunFailed || store.runs[0].Body != reviewerExitedBeforeSubmission {
		t.Fatalf("run = %+v, want failed for the exited reviewer", store.runs[0])
	}
}

func TestListAppliesPassDeadlineToChatReviewerWithoutHandle(t *testing.T) {
	now := time.Unix(0, 0).UTC()
	store := &fakeStore{
		review: &domain.Review{ID: "rev-1", SessionID: "mer-1", Harness: domain.ReviewerClaudeCode,
			ReviewerActivityState: domain.ActivityActive, InterfaceMode: domain.ReviewerInterfaceChat},
		runs: []domain.ReviewRun{{ID: "run-1", ReviewID: "rev-1", SessionID: "mer-1", Harness: domain.ReviewerClaudeCode,
			PRURL: "https://github.com/o/r/pull/1", TargetSHA: "sha1", Status: domain.ReviewRunRunning, CreatedAt: now.Add(-time.Hour)}},
	}
	eng := newEngineForTest(store, fakeSessions{rec: liveWorker(), ok: true}, prAt("sha1"), fakeProjects{}, &fakeLauncher{alive: true})
	eng.passDeadline = 45 * time.Minute

	got, err := eng.List(context.Background(), "mer-1")
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if got.Runs[0].Status != domain.ReviewRunFailed {
		t.Fatalf("run = %+v, want the deadline to fail a Chat pass like a terminal one", got.Runs[0])
	}
}

func TestIdleGraceIsConfigurable(t *testing.T) {
	now := time.Unix(0, 0).UTC()
	tests := []struct {
		name     string
		grace    time.Duration
		idleFor  time.Duration
		wantFail bool
	}{
		{name: "default grace elapsed", idleFor: reviewerIdleGrace, wantFail: true},
		{name: "longer grace for background work", grace: 30 * time.Minute, idleFor: 20 * time.Minute},
		{name: "longer grace elapsed", grace: 30 * time.Minute, idleFor: 30 * time.Minute, wantFail: true},
		{name: "idle expiry off", grace: -1, idleFor: 24 * time.Hour},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			store := &fakeStore{
				review: &domain.Review{ID: "rev-1", SessionID: "mer-1", Harness: domain.ReviewerClaudeCode, ReviewerHandleID: "review-mer-1",
					ReviewerActivityState: domain.ActivityIdle, InterfaceMode: domain.ReviewerInterfaceTUI, UpdatedAt: now.Add(-tt.idleFor)},
				runs: []domain.ReviewRun{{ID: "run-1", ReviewID: "rev-1", SessionID: "mer-1", Harness: domain.ReviewerClaudeCode,
					PRURL: "https://github.com/o/r/pull/1", TargetSHA: "sha1", Status: domain.ReviewRunRunning, CreatedAt: now.Add(-tt.idleFor - time.Minute)}},
			}
			eng := New(Deps{Store: store, Sessions: fakeSessions{rec: liveWorker(), ok: true}, PRs: prAt("sha1"), Projects: fakeProjects{},
				Launcher: &fakeLauncher{alive: true}, IdleGrace: tt.grace, Clock: func() time.Time { return now }})

			got, err := eng.List(context.Background(), "mer-1")
			if err != nil {
				t.Fatalf("List: %v", err)
			}
			if failed := got.Runs[0].Status == domain.ReviewRunFailed; failed != tt.wantFail {
				t.Fatalf("run = %+v, want failed=%v", got.Runs[0], tt.wantFail)
			}
		})
	}
}
