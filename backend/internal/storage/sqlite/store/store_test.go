package store_test

import (
	"context"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/storage/sqlite"
	"tallpine.eu/tallpine/backend/internal/storage/sqlite/sqlitetest"
)

func newTestStore(t *testing.T) *sqlite.Store {
	t.Helper()
	return sqlitetest.MustOpen(t)
}

func seedProject(t *testing.T, s *sqlite.Store, id string) {
	t.Helper()
	if err := s.UpsertProject(context.Background(), domain.ProjectRecord{
		ID: id, Path: "/tmp/" + id, RegisteredAt: time.Now().UTC().Truncate(time.Second),
	}); err != nil {
		t.Fatalf("seed project %s: %v", id, err)
	}
}

func sampleRecord(project string) domain.SessionRecord {
	now := time.Now().UTC().Truncate(time.Second)
	return domain.SessionRecord{
		ProjectID:        domain.ProjectID(project),
		Kind:             domain.KindWorker,
		Harness:          domain.HarnessClaudeCode,
		Activity:         domain.Activity{State: domain.ActivityActive, LastActivityAt: now},
		Metadata:         domain.SessionMetadata{Branch: "feat/x", WorkspacePath: "/ws"},
		AutoInjectReview: true,
		AutoInjectCI:     true,
		CreatedAt:        now,
		UpdatedAt:        now,
	}
}

func TestSubagentFactsPersistWithActivityProjection(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	seedProject(t, s, "mer")
	rec := sampleRecord("mer")
	rec.Metadata.RuntimeLaunchID = "launch-1"
	created, err := s.CreateSession(ctx, rec)
	if err != nil {
		t.Fatal(err)
	}
	created.Metadata.ClaudeActivityFacts = `{"launchId":"launch-1","parentState":"idle","children":{"child-1":{"running":true,"at":1}}}`
	created.Metadata.CodexActivityFacts = `{"launchId":"launch-2","parentState":"idle","children":{"child-2":{"running":true,"at":2}}}`
	if applied, err := s.UpdateSessionFromActivitySignal(ctx, created, created.Revision); err != nil || !applied {
		t.Fatalf("project facts: applied=%v err=%v", applied, err)
	}
	got, found, err := s.GetSession(ctx, created.ID)
	if err != nil || !found || got.Metadata.ClaudeActivityFacts != created.Metadata.ClaudeActivityFacts {
		t.Fatalf("persisted facts=%q found=%v err=%v", got.Metadata.ClaudeActivityFacts, found, err)
	}
	if got.Metadata.CodexActivityFacts != created.Metadata.CodexActivityFacts {
		t.Fatalf("Codex facts=%q, want %q", got.Metadata.CodexActivityFacts, created.Metadata.CodexActivityFacts)
	}
}

func TestTaskPreparationPromotionPreservesWorkspace(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	seedProject(t, s, "mer")
	prepared := sampleRecord("mer")
	prepared.IsTaskPreparation = true
	prepared.ProvisionState = domain.SessionProvisionProvisioning
	prepared.Metadata.WorkspacePath = ""
	created, err := s.CreateSession(ctx, prepared)
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := s.SetSessionProvisionedWorkspace(ctx, created.ID, "tp/mer-1/root", "/prepared", "/repo", created.UpdatedAt); err != nil || !ok {
		t.Fatalf("publish prepared workspace = %v, %v", ok, err)
	}

	visible := sampleRecord("mer")
	visible.Harness = domain.HarnessCodex
	visible.Metadata.Effort = "high"
	if ok, err := s.PromoteTaskPreparation(ctx, created.ID, visible); err != nil || !ok {
		t.Fatalf("promote preparation = %v, %v", ok, err)
	}
	got, ok, err := s.GetSession(ctx, created.ID)
	if err != nil || !ok {
		t.Fatalf("get promoted session = %v, %v", ok, err)
	}
	if got.IsTaskPreparation || got.Harness != domain.HarnessCodex || got.Metadata.Effort != "high" || got.Metadata.Branch != "tp/mer-1/root" || got.Metadata.WorkspacePath != "/prepared" {
		t.Fatalf("promoted session = %+v", got)
	}
}

func TestTaskPreparationBaseWriteCannotOverwritePromotedSession(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	seedProject(t, s, "mer")
	prepared := sampleRecord("mer")
	prepared.IsTaskPreparation = true
	prepared.ProvisionState = domain.SessionProvisionProvisioning
	prepared.Metadata.WorkspacePath = ""
	created, err := s.CreateSession(ctx, prepared)
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := s.SetTaskPreparationBase(ctx, created.ID, "base-sha", "refs/heads/main"); err != nil || !ok {
		t.Fatalf("record hidden preparation base = %v, %v", ok, err)
	}
	visible := sampleRecord("mer")
	visible.Harness = domain.HarnessCodex
	visible.DisplayName = "Visible task"
	visible.Metadata.Model = "codex-model"
	if ok, err := s.PromoteTaskPreparation(ctx, created.ID, visible); err != nil || !ok {
		t.Fatalf("promote preparation = %v, %v", ok, err)
	}
	if ok, err := s.SetTaskPreparationBase(ctx, created.ID, "late-sha", "refs/heads/old"); err != nil || ok {
		t.Fatalf("late preparation base write = %v, %v, want fenced no-op", ok, err)
	}
	got, ok, err := s.GetSession(ctx, created.ID)
	if err != nil || !ok {
		t.Fatalf("read promoted session = %v, %v", ok, err)
	}
	if got.Harness != visible.Harness || got.DisplayName != visible.DisplayName || got.Metadata.Model != visible.Metadata.Model || got.Metadata.DiffBaseSHA != "base-sha" || got.Metadata.DiffBaseRef != "refs/heads/main" {
		t.Fatalf("late preparation write changed promoted session: %+v", got)
	}
}

func TestProvisionedWorkspaceRejectsTerminatedSession(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	seedProject(t, s, "mer")
	rec := sampleRecord("mer")
	rec.ProvisionState = domain.SessionProvisionProvisioning
	created, err := s.CreateSession(ctx, rec)
	if err != nil {
		t.Fatal(err)
	}
	created.IsTerminated = true
	if err := s.UpdateSession(ctx, created); err != nil {
		t.Fatal(err)
	}
	updated, err := s.SetSessionProvisionedWorkspace(ctx, created.ID, "tp/mer-1/root", "/late", "/repo", created.UpdatedAt)
	if err != nil {
		t.Fatal(err)
	}
	if updated {
		t.Fatal("terminated session accepted a late workspace publication")
	}
}

func TestProvisionedWorkspaceRetainsLateFailedWorktree(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	seedProject(t, s, "mer")
	rec := sampleRecord("mer")
	rec.ProvisionState = domain.SessionProvisionFailed
	rec.IsTerminated = true
	rec.Metadata.WorkspacePath = ""
	created, err := s.CreateSession(ctx, rec)
	if err != nil {
		t.Fatal(err)
	}
	updated, err := s.SetSessionProvisionedWorkspace(ctx, created.ID, "tp/mer-1/root", "/dirty-partial", "/repo", created.UpdatedAt)
	if err != nil || !updated {
		t.Fatalf("retain late failed worktree = (%v, %v)", updated, err)
	}
	stored, ok, err := s.GetSession(ctx, created.ID)
	if err != nil || !ok || stored.Metadata.WorkspacePath != "/dirty-partial" || !stored.IsTerminated {
		t.Fatalf("failed session lost dirty worktree: %+v, exists=%v, err=%v", stored, ok, err)
	}
	updated, err = s.SetSessionProvisionedWorkspace(ctx, created.ID, "tp/other", "/other", "/repo", created.UpdatedAt)
	if err != nil || updated {
		t.Fatalf("late worktree replaced retained path = (%v, %v)", updated, err)
	}
}

func TestDeleteTaskPreparationRemovesItsCDC(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	seedProject(t, s, "mer")
	prepared := sampleRecord("mer")
	prepared.IsTaskPreparation = true
	created, err := s.CreateSession(ctx, prepared)
	if err != nil {
		t.Fatal(err)
	}
	if deleted, err := s.DeleteTaskPreparation(ctx, created.ID); err != nil || !deleted {
		t.Fatalf("delete preparation = %v, %v", deleted, err)
	}
	if _, ok, err := s.GetSession(ctx, created.ID); err != nil || ok {
		t.Fatalf("get deleted preparation = %v, %v", ok, err)
	}
}
