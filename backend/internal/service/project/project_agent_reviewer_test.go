package project_test

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/service/project"
	"tallpine.eu/tallpine/backend/internal/storage/sqlite/sqlitetest"
)

// B873: a Kiro-only project with no reviewer would review with Claude Code,
// a harness the owner never picked. A new project pins its worker's harness.
func TestAddPinsWorkerHarnessAsReviewerWhenInheritanceWouldFallBack(t *testing.T) {
	got := addWithRoleDefaults(t, domain.WorkflowDefaults{}, &domain.ProjectConfig{
		Worker:       domain.RoleOverride{Harness: domain.HarnessKiro},
		Orchestrator: domain.RoleOverride{Harness: domain.HarnessKiro},
	})
	if len(got.Reviewers) != 1 || got.Reviewers[0].Harness != domain.ReviewerKiro {
		t.Fatalf("reviewers = %+v, want kiro pinned", got.Reviewers)
	}
}

func TestAddLeavesReviewerUnsetWhenItAlreadyFollowsSomeonesChoice(t *testing.T) {
	cases := map[string]struct {
		app  domain.WorkflowDefaults
		cfg  domain.ProjectConfig
		want []domain.ReviewerConfig
	}{
		// Claude Code and Codex workers already inherit their own harness
		// (with the worker's model), so pinning would only lose that.
		"claude worker": {cfg: domain.ProjectConfig{Worker: domain.RoleOverride{Harness: domain.HarnessClaudeCode}}},
		"codex worker":  {cfg: domain.ProjectConfig{Worker: domain.RoleOverride{Harness: domain.HarnessCodex}}},
		// An app-wide reviewer default is a choice the owner made; the project keeps following it.
		"app default reviewer": {
			app: domain.WorkflowDefaults{ReviewerHarness: domain.ReviewerCodex},
			cfg: domain.ProjectConfig{Worker: domain.RoleOverride{Harness: domain.HarnessKiro}},
		},
		"caller picked reviewer": {
			cfg:  domain.ProjectConfig{Worker: domain.RoleOverride{Harness: domain.HarnessKiro}, Reviewers: []domain.ReviewerConfig{{Harness: domain.ReviewerCodex}}},
			want: []domain.ReviewerConfig{{Harness: domain.ReviewerCodex}},
		},
		"no worker": {},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			cfg := tc.cfg
			got := addWithRoleDefaults(t, tc.app, &cfg)
			if len(got.Reviewers) != len(tc.want) || (len(tc.want) > 0 && got.Reviewers[0].Harness != tc.want[0].Harness) {
				t.Fatalf("reviewers = %+v, want %+v", got.Reviewers, tc.want)
			}
		})
	}
}

// B873: `project get` printed "agent: claude-code" for a Kiro project because
// the field showed the daemon default, not the project's worker harness.
func TestGetAgentIsTheProjectsWorkerHarness(t *testing.T) {
	ctx := context.Background()
	store, err := sqlitetest.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := store.SetWorkflowDefaults(ctx, domain.WorkflowDefaults{}, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	m := project.NewWithDeps(project.Deps{Store: store, DefaultHarness: domain.HarnessCodex, Logger: slog.New(slog.DiscardHandler)})
	add := func(id string, cfg *domain.ProjectConfig) string {
		t.Helper()
		if _, err := m.Add(ctx, project.AddInput{Path: gitRepo(t), ProjectID: ptr(id), Config: cfg}); err != nil {
			t.Fatalf("Add %s: %v", id, err)
		}
		res, err := m.Get(ctx, domain.ProjectID(id))
		if err != nil || res.Project == nil {
			t.Fatalf("Get %s: %v %+v", id, err, res)
		}
		return res.Project.Agent
	}
	if got := add("kiro", &domain.ProjectConfig{Worker: domain.RoleOverride{Harness: domain.HarnessKiro}}); got != string(domain.HarnessKiro) {
		t.Fatalf("agent = %q, want kiro", got)
	}
	if got := add("bare", nil); got != string(domain.HarnessCodex) {
		t.Fatalf("agent = %q, want the daemon default for a project with no worker", got)
	}
}

func TestManager_GetUsesConfiguredDefaultHarness(t *testing.T) {
	ctx := context.Background()
	store, err := sqlitetest.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	// No app role defaults, so the project pins no worker and shows the
	// daemon's configured default.
	if err := store.SetWorkflowDefaults(ctx, domain.WorkflowDefaults{}, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	m := project.NewWithDeps(project.Deps{Store: store, DefaultHarness: domain.HarnessCodex})
	repo := gitRepo(t)

	if _, err := m.Add(ctx, project.AddInput{Path: repo, ProjectID: ptr("tp")}); err != nil {
		t.Fatalf("Add: %v", err)
	}

	got, err := m.Get(ctx, "tp")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.Project == nil {
		t.Fatalf("Get returned no project: %#v", got)
	}
	if got.Project.Agent != "codex" {
		t.Fatalf("default agent = %q, want codex", got.Project.Agent)
	}
}
