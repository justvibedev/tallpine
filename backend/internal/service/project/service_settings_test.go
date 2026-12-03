package project_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/agentpolicy/policytest"
	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/service/project"
	"tallpine.eu/tallpine/backend/internal/storage/sqlite/sqlitetest"
)

func TestManager_SetConfigRejectsScratchGitOnlyFields(t *testing.T) {
	ctx := context.Background()
	store, err := sqlitetest.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	m := project.NewWithDeps(project.Deps{Store: store})
	scratchPath := filepath.Join(t.TempDir(), "scratch", "default")
	if err := store.UpsertProject(ctx, domain.ProjectRecord{
		ID:           "scratch",
		Path:         scratchPath,
		DisplayName:  "Scratch",
		RegisteredAt: time.Now().UTC(),
		Kind:         domain.ProjectKindScratch,
	}); err != nil {
		t.Fatalf("seed legacy Scratch project: %v", err)
	}

	_, err = m.SetConfig(ctx, "scratch", project.SetConfigInput{Config: domain.ProjectConfig{DefaultBranch: "main"}})
	wantCode(t, err, "INVALID_PROJECT_CONFIG")

	_, err = m.SetConfig(ctx, "scratch", project.SetConfigInput{Config: domain.ProjectConfig{
		TrackerIntake: domain.TrackerIntakeConfig{Enabled: true, Assignee: "alice"},
	}})
	wantCode(t, err, "INVALID_PROJECT_CONFIG")

	_, err = m.SetConfig(ctx, "scratch", project.SetConfigInput{Config: domain.ProjectConfig{
		Reviewers: []domain.ReviewerConfig{{Harness: domain.ReviewerCodex}},
	}})
	wantCode(t, err, "INVALID_PROJECT_CONFIG")

	proj, err := m.SetConfig(ctx, "scratch", project.SetConfigInput{Config: domain.ProjectConfig{
		AgentConfig: domain.AgentConfig{Model: "gpt-5"},
		Worker:      domain.RoleOverride{Harness: domain.HarnessCodex},
	}})
	if err != nil {
		t.Fatalf("allowed SetConfig: %v", err)
	}
	if proj.DefaultBranch != "" || proj.Config == nil || proj.Config.AgentConfig.Model != "gpt-5" {
		t.Fatalf("scratch config result = %#v", proj)
	}
}

func TestManager_DefaultsWhenUnconfigured(t *testing.T) {
	ctx := context.Background()
	m := newManager(t)
	repo := gitRepo(t)

	if _, err := m.Add(ctx, project.AddInput{Path: repo, ProjectID: ptr("tp")}); err != nil {
		t.Fatalf("Add: %v", err)
	}

	// A remoteless project stays in automatic mode instead of deriving a default
	// from its current checkout. The empty config remains unpersisted.
	got, err := m.Get(ctx, "tp")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.Project == nil {
		t.Fatalf("Get returned no project: %#v", got)
	}
	if got.Project.DefaultBranch != domain.DefaultBranchAuto {
		t.Fatalf("default branch = %q, want %q", got.Project.DefaultBranch, domain.DefaultBranchAuto)
	}
	if got.Project.Agent != "claude-code" {
		t.Fatalf("default agent = %q, want claude-code", got.Project.Agent)
	}
	if got.Project.Config != nil {
		t.Fatalf("unconfigured project should omit config, got %#v", got.Project.Config)
	}

	list, err := m.List(ctx)
	if err != nil || len(list) != 1 {
		t.Fatalf("List = %v, %v", list, err)
	}
	if list[0].SessionPrefix != "tp" {
		t.Fatalf("default session prefix = %q, want derived 'tallpine'", list[0].SessionPrefix)
	}
}

func TestManager_UpdateSettings(t *testing.T) {
	ctx := context.Background()
	t.Setenv("GIT_CEILING_DIRECTORIES", os.TempDir())
	store, err := sqlitetest.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	m := project.New(store)
	repo := gitRepo(t)

	if _, err := m.Add(ctx, project.AddInput{Path: repo, ProjectID: ptr("tp")}); err != nil {
		t.Fatalf("Add: %v", err)
	}

	cfg := domain.ProjectConfig{
		DefaultBranch:     "develop",
		Env:               map[string]string{"FOO": "bar"},
		AgentRules:        "Run focused tests.",
		OrchestratorRules: "Delegate implementation.",
		AgentConfig:       domain.AgentConfig{Model: "claude-opus-4-5"},
	}
	proj, err := m.UpdateSettings(ctx, "tp", project.UpdateSettingsInput{
		DisplayName: "  Tallpine Project  ",
		Config:      cfg,
	})
	if err != nil {
		t.Fatalf("UpdateSettings: %v", err)
	}
	if proj.Name != "Tallpine Project" || proj.Config == nil || proj.Config.AgentConfig.Model != "claude-opus-4-5" {
		t.Fatalf("returned project = %#v", proj)
	}
	if proj.DefaultBranch != "develop" {
		t.Fatalf("DefaultBranch = %q, want develop", proj.DefaultBranch)
	}

	// Both values persist and show up together on a fresh Get.
	got, err := m.Get(ctx, "tp")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.Project == nil || got.Project.Name != "Tallpine Project" || got.Project.Config == nil || got.Project.Config.Env["FOO"] != "bar" {
		t.Fatalf("Get project = %#v", got.Project)
	}
	if got.Project.Config.AgentRules != "Run focused tests." || got.Project.Config.OrchestratorRules != "Delegate implementation." {
		t.Fatalf("Get rules config = %#v", got.Project.Config)
	}

	// Invalid fields are rejected before either value is persisted.
	_, err = m.UpdateSettings(ctx, "tp", project.UpdateSettingsInput{
		DisplayName: "Should Not Persist",
		Config:      domain.ProjectConfig{AgentConfig: domain.AgentConfig{Permissions: "yolo"}},
	})
	wantCode(t, err, "INVALID_PROJECT_CONFIG")
	got, err = m.Get(ctx, "tp")
	if err != nil {
		t.Fatalf("Get after rejected update: %v", err)
	}
	if got.Project == nil || got.Project.Name != "Tallpine Project" || got.Project.Config == nil || got.Project.Config.AgentConfig.Model != "claude-opus-4-5" {
		t.Fatalf("project changed after rejected update = %#v", got.Project)
	}
	_, err = m.UpdateSettings(ctx, "tp", project.UpdateSettingsInput{DisplayName: "  ", Config: cfg})
	wantCode(t, err, "DISPLAY_NAME_REQUIRED")

	_, err = m.UpdateSettings(ctx, "tp", project.UpdateSettingsInput{
		DisplayName: strings.Repeat("x", 101),
		Config:      cfg,
	})
	wantCode(t, err, "DISPLAY_NAME_TOO_LONG")

	_, err = m.UpdateSettings(ctx, "missing", project.UpdateSettingsInput{DisplayName: "Missing", Config: cfg})
	wantCode(t, err, "PROJECT_NOT_FOUND")

	// Unchanged legacy display name that exceeds maxDisplayNameLen should not block updating config.
	legacyName := strings.Repeat("l", 110)
	if _, err := store.UpdateProjectSettings(ctx, "tp", legacyName, cfg); err != nil {
		t.Fatalf("UpdateProjectSettings: %v", err)
	}
	updatedWithLegacy, err := m.UpdateSettings(ctx, "tp", project.UpdateSettingsInput{
		DisplayName: legacyName,
		Config:      domain.ProjectConfig{DefaultBranch: "main"},
	})
	if err != nil {
		t.Fatalf("UpdateSettings with unchanged legacy name: %v", err)
	}
	if updatedWithLegacy.Name != legacyName || updatedWithLegacy.DefaultBranch != "main" {
		t.Fatalf("UpdateSettings result = %#v, want unchanged legacy name with new branch", updatedWithLegacy)
	}

	// A legacy name stored with surrounding whitespace must also hit the
	// exemption: the renderer seeds the settings field from project.name and
	// sends .trim(), so compare against the trimmed stored value.
	paddedLegacy := "  " + strings.Repeat("l", 110) + "  "
	if _, err := store.UpdateProjectSettings(ctx, "tp", paddedLegacy, cfg); err != nil {
		t.Fatalf("UpdateProjectSettings with padded legacy name: %v", err)
	}
	paddedUpdated, err := m.UpdateSettings(ctx, "tp", project.UpdateSettingsInput{
		DisplayName: strings.Repeat("l", 110),
		Config:      domain.ProjectConfig{DefaultBranch: "main"},
	})
	if err != nil {
		t.Fatalf("UpdateSettings with trimmed whitespace-padded legacy name: %v", err)
	}
	if paddedUpdated.Name != strings.Repeat("l", 110) || paddedUpdated.DefaultBranch != "main" {
		t.Fatalf("UpdateSettings result = %#v, want trimmed legacy name with new branch", paddedUpdated)
	}
}

func TestManager_ListIncludesOnlySummarySafeProjectConfig(t *testing.T) {
	ctx := context.Background()
	m := newManager(t)
	repo := gitRepo(t)

	cfg := domain.ProjectConfig{
		DefaultBranch: "develop",
		Env:           map[string]string{"GITHUB_TOKEN": "secret"},
		Orchestrator:  domain.RoleOverride{Harness: domain.HarnessCodex},
	}
	if _, err := m.Add(ctx, project.AddInput{Path: repo, ProjectID: ptr("tp"), Config: &cfg}); err != nil {
		t.Fatalf("Add: %v", err)
	}

	list, err := m.List(ctx)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(list) != 1 {
		t.Fatalf("List len = %d, want 1", len(list))
	}
	if list[0].OrchestratorAgent != domain.HarnessCodex {
		t.Fatalf("summary orchestrator agent = %q, want codex", list[0].OrchestratorAgent)
	}
}

func TestManager_CanonicalRepositoryConfigPersistence(t *testing.T) {
	ctx := context.Background()
	m := newManager(t)
	repo := gitRepo(t)
	if out, err := exec.Command("git", "-C", repo, "remote", "add", "origin", "https://gitlab.com/alice/repo").CombinedOutput(); err != nil {
		t.Fatalf("origin: %v %s", err, out)
	}
	// An unrelated remote must never enter durable claim trust automatically.
	if out, err := exec.Command("git", "-C", repo, "remote", "add", "upstream", "https://gitlab.com/unrelated/repo").CombinedOutput(); err != nil {
		t.Fatalf("upstream: %v %s", err, out)
	}
	added, err := m.Add(ctx, project.AddInput{Path: repo, ProjectID: ptr("fork")})
	if err != nil {
		t.Fatal(err)
	}
	if added.Config != nil && added.Config.CanonicalRepoURL != "" {
		t.Fatal("remote inferred as trusted upstream")
	}
	cfg := domain.ProjectConfig{CanonicalRepoURL: "https://gitlab.com/group/subgroup/repo", DefaultBranch: "main"}
	if _, err := m.SetConfig(ctx, "fork", project.SetConfigInput{Config: cfg}); err != nil {
		t.Fatal(err)
	}
	got, err := m.Get(ctx, "fork")
	if err != nil {
		t.Fatal(err)
	}
	if got.Project.Config == nil || got.Project.Config.CanonicalRepoURL != cfg.CanonicalRepoURL {
		t.Fatalf("stored config = %+v", got.Project.Config)
	}
	for _, target := range []string{"upstream"} {
		bad := domain.ProjectConfig{CanonicalRepoURL: target}
		if _, err := m.SetConfig(ctx, "fork", project.SetConfigInput{Config: bad}); err == nil {
			t.Fatalf("SetConfig accepted %s", target)
		}
		if _, err := m.UpdateSettings(ctx, "fork", project.UpdateSettingsInput{DisplayName: "Fork", Config: bad}); err == nil {
			t.Fatalf("UpdateSettings accepted %s", target)
		}
	}
	got, err = m.Get(ctx, "fork")
	if err != nil || got.Project.Config == nil || got.Project.Config.CanonicalRepoURL != cfg.CanonicalRepoURL {
		t.Fatalf("invalid write changed config: %+v %v", got.Project.Config, err)
	}
	if _, err := m.SetConfig(ctx, "fork", project.SetConfigInput{}); err != nil {
		t.Fatal(err)
	}
	got, err = m.Get(ctx, "fork")
	if err != nil || (got.Project.Config != nil && got.Project.Config.CanonicalRepoURL != "") {
		t.Fatalf("clear: %+v %v", got.Project.Config, err)
	}
}

func TestManager_SetPermissionsPreservesConfig(t *testing.T) {
	ctx := context.Background()
	m := newManager(t)
	if _, err := m.Add(ctx, project.AddInput{Path: gitRepo(t), ProjectID: ptr("tp")}); err != nil {
		t.Fatal(err)
	}
	cfg := domain.ProjectConfig{DefaultBranch: "develop", Env: map[string]string{"KEEP": "yes"}, AgentRules: "keep rules", AgentConfig: domain.AgentConfig{Model: "base", Permissions: domain.PermissionModeDefault}, Worker: domain.RoleOverride{AgentConfig: domain.AgentConfig{Model: "worker", Permissions: domain.PermissionModeAcceptEdits}}, Orchestrator: domain.RoleOverride{AgentConfig: domain.AgentConfig{Model: "orchestrator", Permissions: domain.PermissionModeBypassPermissions}}}
	if _, err := m.UpdateSettings(ctx, "tp", project.UpdateSettingsInput{DisplayName: "Keep name", Config: cfg}); err != nil {
		t.Fatal(err)
	}
	got, err := m.SetPermissions(ctx, "tp", project.SetPermissionsInput{Permissions: domain.PermissionModeAuto})
	if err != nil {
		t.Fatal(err)
	}
	cfg.AgentConfig.Permissions = domain.PermissionModeAuto
	cfg.Worker.AgentConfig.Permissions = ""
	cfg.Orchestrator.AgentConfig.Permissions = ""
	if got.Name != "Keep name" || got.Config == nil || !reflect.DeepEqual(*got.Config, cfg) {
		t.Fatalf("unexpected result: %#v config %#v", got, got.Config)
	}
	for _, tc := range []struct {
		id   string
		mode domain.PermissionMode
	}{{"missing", domain.PermissionModeAuto}, {"../bad", domain.PermissionModeAuto}, {"tp", ""}, {"tp", "invalid"}} {
		if _, err := m.SetPermissions(ctx, domain.ProjectID(tc.id), project.SetPermissionsInput{Permissions: tc.mode}); err == nil {
			t.Fatalf("accepted %#v", tc)
		}
	}
}

func TestManager_RememberPortablePermissions(t *testing.T) {
	m := newManager(t)
	ctx := context.Background()
	if _, err := m.Add(ctx, project.AddInput{Path: gitRepo(t), ProjectID: ptr("portable")}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		source domain.AgentHarness
		want   domain.PermissionMode
	}{{domain.HarnessCodex, domain.PermissionModeBypassPermissions}, {domain.HarnessClaudeCode, domain.PermissionModeDefault}, {"", domain.PermissionModeDefault}} {
		got, err := m.SetPermissions(ctx, "portable", project.SetPermissionsInput{SourceHarness: tc.source, Permissions: domain.PermissionModeDefault})
		if err != nil {
			t.Fatal(err)
		}
		if got.Config.AgentConfig.Permissions != tc.want {
			t.Fatalf("%s: got %q want %q", tc.source, got.Config.AgentConfig.Permissions, tc.want)
		}
	}
	if _, err := m.SetPermissions(ctx, "portable", project.SetPermissionsInput{SourceHarness: "unknown", Permissions: domain.PermissionModeAuto}); err == nil {
		t.Fatal("accepted unknown harness")
	}
}

func TestManager_SetPermissions_PolicyForbidsBypass(t *testing.T) {
	ctx := context.Background()
	engine, _ := policytest.Engine(t, map[string]map[string]any{"permissionCap": {"max": "auto"}})
	store, err := sqlitetest.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	m := project.NewWithDeps(project.Deps{Store: store, Policy: engine})
	if _, err := m.Add(ctx, project.AddInput{Path: gitRepo(t), ProjectID: ptr("capped")}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.SetPermissions(ctx, "capped", project.SetPermissionsInput{Permissions: domain.PermissionModeBypassPermissions}); err == nil {
		t.Fatal("bypass must not be remembered under a policy cap")
	}
	// Codex "default" is full access; under a cap it must not be promoted to bypass.
	got, err := m.SetPermissions(ctx, "capped", project.SetPermissionsInput{SourceHarness: domain.HarnessCodex, Permissions: domain.PermissionModeDefault})
	if err != nil {
		t.Fatal(err)
	}
	if got.Config.AgentConfig.Permissions != domain.PermissionModeDefault {
		t.Fatalf("remembered %q under cap", got.Config.AgentConfig.Permissions)
	}
}

// TestManager_UpdateSettings_PersistsSkillsOfferOff covers "don't ask again for
// this project" and re-enabling it from Settings > Skills: both go through the
// ordinary project settings update and survive a fresh Get.
func TestManager_UpdateSettings_PersistsSkillsOfferOff(t *testing.T) {
	ctx := context.Background()
	t.Setenv("GIT_CEILING_DIRECTORIES", os.TempDir())
	store, err := sqlitetest.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	m := project.New(store)
	if _, err := m.Add(ctx, project.AddInput{Path: gitRepo(t), ProjectID: ptr("tp")}); err != nil {
		t.Fatalf("Add: %v", err)
	}
	for _, off := range []bool{true, false} {
		if _, err := m.UpdateSettings(ctx, "tp", project.UpdateSettingsInput{DisplayName: "Tallpine", Config: domain.ProjectConfig{SkillsOfferOff: off}}); err != nil {
			t.Fatalf("UpdateSettings(off=%v): %v", off, err)
		}
		got, err := m.Get(ctx, "tp")
		// An all-default config is stored as none, which reads as "offer on".
		stored := got.Project != nil && got.Project.Config != nil && got.Project.Config.SkillsOfferOff
		if err != nil || got.Project == nil || stored != off {
			t.Fatalf("off=%v: Get = %#v, %v", off, got.Project, err)
		}
	}
}

func TestManager_UpdateSettingsKeepsLegacyOverCapRules(t *testing.T) {
	ctx := context.Background()
	t.Setenv("GIT_CEILING_DIRECTORIES", os.TempDir())
	store, err := sqlitetest.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	m := project.New(store)
	if _, err := m.Add(ctx, project.AddInput{Path: gitRepo(t), ProjectID: ptr("tp")}); err != nil {
		t.Fatalf("Add: %v", err)
	}
	legacy := strings.Repeat("x", domain.MaxAgentRulesBytes+10)
	row, _, _ := store.GetProject(ctx, "tp")
	row.Config.AgentRules = legacy
	if err := store.UpsertProject(ctx, row); err != nil {
		t.Fatal(err)
	}

	// An unrelated change keeps the legacy rules and succeeds.
	if _, err := m.UpdateSettings(ctx, "tp", project.UpdateSettingsInput{DisplayName: "Renamed", Config: domain.ProjectConfig{AgentRules: legacy, DefaultBranch: "develop"}}); err != nil {
		t.Fatalf("unrelated update blocked by legacy rules: %v", err)
	}
	// Growing them is refused.
	if _, err := m.SetConfig(ctx, "tp", project.SetConfigInput{Config: domain.ProjectConfig{AgentRules: legacy + "y"}}); err == nil {
		t.Fatal("grown over-cap rules accepted")
	}
}
