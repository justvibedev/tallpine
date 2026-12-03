package store_test

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/domain"
)

func TestProjectCRUDAndArchive(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	seedProject(t, s, "mer")

	got, ok, err := s.GetProject(ctx, "mer")
	if err != nil || !ok {
		t.Fatalf("get: ok=%v err=%v", ok, err)
	}
	if got.ID != "mer" || got.Path != "/tmp/mer" {
		t.Fatalf("project = %+v", got)
	}
	if list, _ := s.ListProjects(ctx); len(list) != 1 {
		t.Fatalf("active list = %d, want 1", len(list))
	}
	// archive hides from the active list but still resolves by id.
	if ok, err := s.ArchiveProject(ctx, "mer", time.Now().UTC()); err != nil || !ok {
		t.Fatalf("archive: ok=%v err=%v", ok, err)
	}
	if list, _ := s.ListProjects(ctx); len(list) != 0 {
		t.Fatalf("after archive, active list = %d, want 0", len(list))
	}
	if _, ok, _ := s.GetProject(ctx, "mer"); !ok {
		t.Fatal("archived project must still resolve by id")
	}
}

func TestImportWorkspaceProjectConflictsWithArchivedSameID(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	archivedAt := time.Now().UTC().Truncate(time.Second)
	if err := s.UpsertWorkspaceProject(ctx, domain.ProjectRecord{
		ID: "alpha", Path: "/tmp/target", RegisteredAt: time.Now().UTC().Truncate(time.Second),
	}, nil); err != nil {
		t.Fatalf("seed project: %v", err)
	}
	if ok, err := s.ArchiveProject(ctx, "alpha", archivedAt); err != nil || !ok {
		t.Fatalf("archive: ok=%v err=%v", ok, err)
	}

	err := s.ImportWorkspaceProject(ctx, domain.ProjectRecord{
		ID: "alpha", Path: "/tmp/source", RegisteredAt: time.Now().UTC().Truncate(time.Second),
	}, nil)
	var conflict *domain.ProjectImportConflictError
	if !errors.As(err, &conflict) {
		t.Fatalf("err = %v, want project import conflict", err)
	}
	if conflict.Conflict.Reason != domain.ProjectImportConflictSameIDArchivedTarget || conflict.Conflict.TargetPath != "/tmp/target" {
		t.Fatalf("conflict = %#v", conflict.Conflict)
	}
	got, ok, err := s.GetProject(ctx, "alpha")
	if err != nil || !ok {
		t.Fatalf("get project: ok=%v err=%v", ok, err)
	}
	if got.ArchivedAt.IsZero() || got.Path != "/tmp/target" {
		t.Fatalf("project = %+v, want archived target preserved", got)
	}
}

func TestProjectScratchKindAndArchivedCount(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()

	count, err := s.CountProjectsIncludingArchived(ctx)
	if err != nil {
		t.Fatalf("count initial: %v", err)
	}
	if count != 0 {
		t.Fatalf("initial project count = %d, want 0", count)
	}

	now := time.Now().UTC().Truncate(time.Second)
	if err := s.UpsertProject(ctx, domain.ProjectRecord{
		ID:           "scratch",
		DisplayName:  "Scratch",
		Path:         "/tallpine/scratch/default",
		Kind:         domain.ProjectKindScratch,
		RegisteredAt: now,
	}); err != nil {
		t.Fatalf("upsert scratch: %v", err)
	}

	got, ok, err := s.GetProject(ctx, "scratch")
	if err != nil || !ok {
		t.Fatalf("get scratch: ok=%v err=%v", ok, err)
	}
	if got.Kind != domain.ProjectKindScratch {
		t.Fatalf("kind = %q, want scratch", got.Kind)
	}

	if ok, err := s.ArchiveProject(ctx, "scratch", now.Add(time.Minute)); err != nil || !ok {
		t.Fatalf("archive scratch: ok=%v err=%v", ok, err)
	}
	if list, err := s.ListProjects(ctx); err != nil || len(list) != 0 {
		t.Fatalf("active projects = %#v, %v; want empty", list, err)
	}
	count, err = s.CountProjectsIncludingArchived(ctx)
	if err != nil {
		t.Fatalf("count after archive: %v", err)
	}
	if count != 1 {
		t.Fatalf("project count including archived = %d, want 1", count)
	}
}

func TestProjectConfigRoundTrips(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)

	// A config with mixed field kinds (scalar, map, list, nested) survives the
	// JSON round trip.
	cfg := domain.ProjectConfig{
		DefaultBranch:     "develop",
		Env:               map[string]string{"FOO": "bar"},
		Symlinks:          []string{".env"},
		PostCreate:        []string{"echo hi"},
		AgentRules:        "Run focused tests.",
		AgentRulesFile:    "docs/agent-rules.md",
		OrchestratorRules: "Keep workers unblocked.",
		AgentConfig:       domain.AgentConfig{Model: "claude-opus-4-5", Permissions: domain.PermissionModeAcceptEdits},
		Worker:            domain.RoleOverride{Harness: domain.HarnessCodex},
	}
	if err := s.UpsertProject(ctx, domain.ProjectRecord{
		ID: "cfg", Path: "/tmp/cfg", RegisteredAt: now, Config: cfg,
	}); err != nil {
		t.Fatalf("upsert with config: %v", err)
	}
	got, ok, err := s.GetProject(ctx, "cfg")
	if err != nil || !ok {
		t.Fatalf("get: ok=%v err=%v", ok, err)
	}
	if !reflect.DeepEqual(got.Config, cfg) {
		t.Fatalf("config = %#v, want %#v", got.Config, cfg)
	}

	// An unset config round-trips back to a zero value rather than an empty object.
	seedProject(t, s, "nocfg")
	got, _, _ = s.GetProject(ctx, "nocfg")
	if !got.Config.IsZero() {
		t.Fatalf("unset config = %#v, want zero", got.Config)
	}

	// Clearing replaces a previously-set config with a zero value.
	if err := s.UpsertProject(ctx, domain.ProjectRecord{
		ID: "cfg", Path: "/tmp/cfg", RegisteredAt: now, Config: domain.ProjectConfig{},
	}); err != nil {
		t.Fatalf("clear config: %v", err)
	}
	if got, _, _ := s.GetProject(ctx, "cfg"); !got.Config.IsZero() {
		t.Fatalf("cleared config = %#v, want zero", got.Config)
	}
}
