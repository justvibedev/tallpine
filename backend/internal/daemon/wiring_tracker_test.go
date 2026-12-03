package daemon

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/adapters/runtime/runtimeselect"
	"tallpine.eu/tallpine/backend/internal/config"
	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/lifecycle"
	"tallpine.eu/tallpine/backend/internal/ports"
	"tallpine.eu/tallpine/backend/internal/storage/sqlite/sqlitetest"
)

// TestStartSession_SpawnDoesNotPanicWhenNoTrackerToken is a regression test for
// issue #2685: when no tracker credentials are configured, the session service
// must tolerate a true-nil ports.Tracker so Spawn's issue-context guard fires
// instead of dereferencing a typed-nil *github.Tracker. The pre-fix wiring
// assigned the typed-nil return of newGitHubTracker directly, and
// `tallpine spawn --issue` panicked on the first lookup. The multi-tracker is now
// built once in Run and passed in (see newMultiTracker); this test exercises
// the service-side nil-guard directly.
func TestStartSession_SpawnDoesNotPanicWhenNoTrackerToken(t *testing.T) {
	t.Setenv("TALLPINE_GITHUB_TOKEN", "")
	t.Setenv("GITHUB_TOKEN", "")

	ctx := context.Background()
	store, err := sqlitetest.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	if err := store.UpsertProject(ctx, domain.ProjectRecord{ID: "mer", Path: "/repo/mer", RepoOriginURL: "https://github.com/acme/repo", RegisteredAt: time.Now()}); err != nil {
		t.Fatalf("UpsertProject: %v", err)
	}

	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	lcm := lifecycle.New(store, nil)
	cfg := config.Config{DataDir: t.TempDir()}
	rt := runtimeselect.New(nil, cfg.RunFilePath)
	messenger := newSessionMessenger(store, rt, log)
	agents, agentsErr := buildAgentResolver(config.DefaultAgent, log)
	if agentsErr != nil {
		t.Fatalf("buildAgentResolver: %v", agentsErr)
	}
	svc, _, _, err := startSession(context.Background(), cfg, rt, store, lcm, nil, messenger, nil, agents, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, log)
	if err != nil {
		t.Fatalf("startSession: %v", err)
	}

	// Spawn reaches withIssueContext (and the tracker guard) before the manager
	// tries to materialize a workspace. The manager may return an error from the
	// no-op runtime, but it must not panic — that is the regression.
	_, _, _, _ = svc.Spawn(ctx, ports.SpawnConfig{ProjectID: "mer", Kind: domain.KindWorker, IssueID: "107"})
}

// TestStartTrackerIntake_RunsEvenWithoutEnabledProjects is a regression test:
// startTrackerIntake used to scan projects once at call time and skip starting
// the observer loop entirely when none had intake enabled yet. Poll() itself
// already re-reads project config on every tick, so a project enabling
// intake after daemon boot was silently never picked up until a restart. With
// the TALLPINE_TRACKER_INTAKE gate on, the loop must still always start; Poll is what
// decides whether there's work to do.
func TestStartTrackerIntake_RunsEvenWithoutEnabledProjects(t *testing.T) {
	store, err := sqlitetest.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	lcm := lifecycle.New(store, nil)
	cfg := config.Config{DataDir: t.TempDir()}
	rt := runtimeselect.New(nil, cfg.RunFilePath)
	messenger := newSessionMessenger(store, rt, log)
	agents, agentsErr := buildAgentResolver(config.DefaultAgent, log)
	if agentsErr != nil {
		t.Fatalf("buildAgentResolver: %v", agentsErr)
	}
	svc, _, _, err := startSession(context.Background(), cfg, rt, store, lcm, nil, messenger, nil, agents, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, log)
	if err != nil {
		t.Fatalf("startSession: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := startTrackerIntake(ctx, config.Config{TrackerIntake: true}, store, svc, newMultiTracker(config.GitLabConfig{}, log), log)

	select {
	case <-done:
		t.Fatal("startTrackerIntake returned an already-closed channel; observer loop did not start")
	case <-time.After(20 * time.Millisecond):
	}

	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("observer did not stop after context cancellation")
	}
}

func TestStartTrackerIntake_GatedOff(t *testing.T) {
	enabled := domain.TrackerIntakeConfig{Enabled: true, Assignee: "octocat"}
	tests := []struct {
		name      string
		intake    []domain.TrackerIntakeConfig
		wantLevel string
		wantAttr  string
	}{
		{"no stranded project informs", []domain.TrackerIntakeConfig{{}}, "level=INFO", ""},
		{"one stranded project warns", []domain.TrackerIntakeConfig{{}, enabled}, "level=WARN", "projectsWithIntakeEnabled=1"},
		{"count reflects every stranded project", []domain.TrackerIntakeConfig{enabled, enabled, {}}, "level=WARN", "projectsWithIntakeEnabled=2"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			store, err := sqlitetest.Open(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = store.Close() })

			ctx := context.Background()
			for i, intake := range tc.intake {
				id := fmt.Sprintf("mer-%d", i)
				if err := store.UpsertProject(ctx, domain.ProjectRecord{
					ID:            id,
					Path:          "/repo/" + id,
					RepoOriginURL: "https://github.com/acme/repo",
					RegisteredAt:  time.Now(),
					Config:        domain.ProjectConfig{TrackerIntake: intake},
				}); err != nil {
					t.Fatalf("UpsertProject %s: %v", id, err)
				}
			}

			var logs strings.Builder
			logger := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))

			if done := startTrackerIntake(ctx, config.Config{}, store, nil, nil, logger); done != nil {
				t.Fatal("startTrackerIntake returned a non-nil channel while gated off")
			}

			out := logs.String()
			if !strings.Contains(out, tc.wantLevel) {
				t.Errorf("want %s in gated-off log, got:\n%s", tc.wantLevel, out)
			}
			if tc.wantAttr == "" {
				if strings.Contains(out, "projectsWithIntakeEnabled") {
					t.Errorf("gated-off log reported a stranded count with none stranded:\n%s", out)
				}
			} else if !strings.Contains(out, tc.wantAttr) {
				t.Errorf("want %s in gated-off log, got:\n%s", tc.wantAttr, out)
			}
		})
	}
}

func TestGhTokenSourcePrefersTallpineGitHubToken(t *testing.T) {
	t.Setenv("TALLPINE_GITHUB_TOKEN", "tallpine-token")
	t.Setenv("GITHUB_TOKEN", "github-token")
	token, err := (&ghTokenSource{}).Token(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if token != "tallpine-token" {
		t.Fatalf("token = %q, want TALLPINE_GITHUB_TOKEN", token)
	}
}

func TestGhTokenSourceFallsBackToGITHUBToken(t *testing.T) {
	t.Setenv("TALLPINE_GITHUB_TOKEN", "")
	t.Setenv("GITHUB_TOKEN", "github-token")
	token, err := (&ghTokenSource{}).Token(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if token != "github-token" {
		t.Fatalf("token = %q, want GITHUB_TOKEN", token)
	}
}

// TestWiring_NewMultiTracker_NeverTypedNilWhenNoGitHubToken verifies the
// typed-nil guard from issue #2685 at the multi-tracker wiring level. With no
// GitHub token the GitHub slot is lazily constructed, so newMultiTracker must
// return a truly non-nil, usable ports.Tracker — never a typed-nil (non-nil
// interface wrapping a nil pointer), which would bypass the session service's
// `tracker == nil` guard and panic on first call.
func TestWiring_NewMultiTracker_NeverTypedNilWhenNoGitHubToken(t *testing.T) {
	t.Setenv("TALLPINE_GITHUB_TOKEN", "")
	t.Setenv("GITHUB_TOKEN", "")

	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	tracker := newMultiTracker(config.GitLabConfig{}, log)
	if tracker == nil {
		t.Fatal("newMultiTracker = nil, want non-nil: the GitHub slot is lazily constructed and always present")
	}
	// With no credentials the lazy GitHub adapter fails to resolve, so an
	// error from Preflight is fine — it just must not panic.
	_ = tracker.Preflight(context.Background())
}

// TestWiring_NewMultiTracker_ReturnsNonNilWhenGitHubHasToken verifies the
// degrade-gracefully pattern: when only the GitHub tracker can construct
// (GitLab token missing), the multi-tracker still returns a non-nil
// ports.Tracker that serves GitHub issue lookups.
func TestWiring_NewMultiTracker_ReturnsNonNilWhenGitHubHasToken(t *testing.T) {
	t.Setenv("TALLPINE_GITHUB_TOKEN", "gh-test-token")
	t.Setenv("TALLPINE_GITLAB_TOKEN", "")
	t.Setenv("GITLAB_TOKEN", "")

	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	tracker := newMultiTracker(config.GitLabConfig{}, log)
	if tracker == nil {
		t.Fatal("newMultiTracker = nil, want non-nil when GitHub token is available")
	}
}
