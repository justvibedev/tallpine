package sessionmanager

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
)

func TestSpawnRecordsDiffBaseForSingleRepoSessions(t *testing.T) {
	t.Parallel()

	m, st, _, ws := newManager()
	repo := newManagerGitRepo(t)
	cfg := testRoleAgents()
	cfg.DefaultBranch = "main"
	st.projects["mer"] = domain.ProjectRecord{ID: "mer", Path: repo, Config: cfg}
	ws.path = repo

	rec, _, _, err := m.Spawn(ctx, ports.SpawnConfig{ProjectID: "mer", Kind: domain.KindWorker})
	if err != nil {
		t.Fatal(err)
	}
	wantBase := strings.TrimSpace(runManagerGit(t, repo, "rev-parse", "main"))
	if rec.Metadata.DiffBaseSHA != wantBase || rec.Metadata.DiffBaseRef != "main" {
		t.Fatalf("spawn diff base = sha:%q ref:%q, want %s main", rec.Metadata.DiffBaseSHA, rec.Metadata.DiffBaseRef, wantBase)
	}
}

func TestSpawnAutoRecordsResolvedDiffBaseInsteadOfFeatureTip(t *testing.T) {
	t.Parallel()

	m, st, _, ws := newManager()
	repo := newManagerGitRepo(t)
	wantBase := strings.TrimSpace(runManagerGit(t, repo, "rev-parse", "main"))
	runManagerGit(t, repo, "switch", "-c", "feature/temporary")
	if err := os.WriteFile(filepath.Join(repo, "existing-feature.txt"), []byte("already here\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runManagerGit(t, repo, "add", "existing-feature.txt")
	runManagerGit(t, repo, "commit", "-m", "existing feature work")
	featureTip := strings.TrimSpace(runManagerGit(t, repo, "rev-parse", "HEAD"))

	st.projects["mer"] = domain.ProjectRecord{ID: "mer", Path: repo, Config: testRoleAgents()}
	ws.path = repo
	ws.baseRef = "refs/heads/main"
	rec, _, _, err := m.Spawn(ctx, ports.SpawnConfig{ProjectID: "mer", Kind: domain.KindWorker})
	if err != nil {
		t.Fatal(err)
	}
	if rec.Metadata.DiffBaseSHA != wantBase || rec.Metadata.DiffBaseRef != "refs/heads/main" {
		t.Fatalf("auto diff base = sha:%q ref:%q, want %s refs/heads/main", rec.Metadata.DiffBaseSHA, rec.Metadata.DiffBaseRef, wantBase)
	}
	if rec.Metadata.DiffBaseSHA == featureTip {
		t.Fatal("auto diff base incorrectly collapsed to the existing feature tip")
	}
}

func TestSpawnRecordsRemoteTrackingDiffBaseWhenLocalDefaultBranchLags(t *testing.T) {
	t.Parallel()

	m, st, _, ws := newManager()
	repo := newManagerGitRepo(t)
	localMain := strings.TrimSpace(runManagerGit(t, repo, "rev-parse", "HEAD"))
	runManagerGit(t, repo, "switch", "-c", "upstream-main")
	if err := os.WriteFile(filepath.Join(repo, "upstream.txt"), []byte("upstream\n"), 0o644); err != nil {
		t.Fatalf("write upstream file: %v", err)
	}
	runManagerGit(t, repo, "add", "upstream.txt")
	runManagerGit(t, repo, "commit", "-m", "upstream change")
	originMain := strings.TrimSpace(runManagerGit(t, repo, "rev-parse", "HEAD"))
	runManagerGit(t, repo, "update-ref", "refs/remotes/origin/main", originMain)
	runManagerGit(t, repo, "switch", "-c", "tp/work")
	runManagerGit(t, repo, "branch", "-f", "main", localMain)
	cfg := testRoleAgents()
	cfg.DefaultBranch = "main"
	st.projects["mer"] = domain.ProjectRecord{ID: "mer", Path: repo, Config: cfg}
	ws.path = repo

	rec, _, _, err := m.Spawn(ctx, ports.SpawnConfig{ProjectID: "mer", Kind: domain.KindWorker})
	if err != nil {
		t.Fatal(err)
	}
	if rec.Metadata.DiffBaseSHA != originMain || rec.Metadata.DiffBaseRef != "origin/main" {
		t.Fatalf("spawn diff base = sha:%q ref:%q, want %s origin/main", rec.Metadata.DiffBaseSHA, rec.Metadata.DiffBaseRef, originMain)
	}
}

func TestSpawn_DefaultsBranchFromSessionID(t *testing.T) {
	t.Parallel()

	m, st, _, _ := newManager()
	s, _, _, err := m.Spawn(ctx, ports.SpawnConfig{ProjectID: "mer", Kind: domain.KindWorker})
	if err != nil {
		t.Fatal(err)
	}
	// An empty SpawnConfig.Branch defaults to a unique per-session root branch
	// under a namespace that can also hold sibling PR branches.
	if got := st.sessions[s.ID].Metadata.Branch; got != "tp/mer-1/root" {
		t.Fatalf("default branch = %q, want tp/mer-1/root", got)
	}
	if !st.sessions[s.ID].AutoInjectReview {
		t.Fatal("automatic review injection must default to enabled")
	}
	if st.sessions[s.ID].AutoReviewEnabled {
		t.Fatal("auto review must default to disabled when project config does not enable it")
	}
}

func TestSpawn_FetchesDefaultBranchBeforeCreatingWorkerWorktree(t *testing.T) {
	t.Parallel()

	m, st, _, ws := newManager()
	cfg := testRoleAgents()
	cfg.DefaultBranch = "main"
	st.projects["mer"] = domain.ProjectRecord{ID: "mer", Path: "/repo/mer", Config: cfg}
	var calls []string
	ws.sharedLog = &calls

	if _, _, _, err := m.Spawn(ctx, ports.SpawnConfig{ProjectID: "mer", Kind: domain.KindWorker}); err != nil {
		t.Fatal(err)
	}

	if got, want := ws.fetches, []fetchDefaultBranchCall{{repoPath: "/repo/mer", remote: "origin", branch: "main", baseRef: "refs/remotes/origin/main"}}; !reflect.DeepEqual(got, want) {
		t.Fatalf("fetches = %#v, want %#v", got, want)
	}
	if got, want := ws.lastCfg.BaseRef, "refs/remotes/origin/main"; got != want {
		t.Fatalf("create base ref = %q, want %q", got, want)
	}
	if got, want := calls[:2], []string{"FetchDefaultBranch:origin/main", "Create"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("workspace call order = %#v, want %#v", calls, want)
	}
}

func TestSpawn_FetchesWorkspaceChildDefaultBranchesBeforeCreatingProject(t *testing.T) {
	t.Parallel()

	m, st, _, ws := newManager()
	st.projects["mer"] = domain.ProjectRecord{ID: "mer", Path: "/repo/mer", Kind: domain.ProjectKindWorkspace, Config: testRoleAgents()}
	st.workspaceRepo["mer"] = []domain.WorkspaceRepoRecord{{Name: "api", RelativePath: "api", DefaultBranch: "release/2026"}}

	if _, _, _, err := m.Spawn(ctx, ports.SpawnConfig{ProjectID: "mer", Kind: domain.KindWorker}); err != nil {
		t.Fatal(err)
	}
	want := []fetchDefaultBranchCall{
		{repoPath: "/repo/mer", remote: "origin", branch: "main", baseRef: "refs/remotes/origin/main"},
		{repoPath: filepath.Join("/repo/mer", "api"), remote: "origin", branch: "release/2026", baseRef: "refs/remotes/origin/release/2026"},
	}
	if !reflect.DeepEqual(ws.fetches, want) {
		t.Fatalf("fetches = %#v, want %#v", ws.fetches, want)
	}
	if got, want := ws.resolves[0], (resolveDefaultBranchCall{repoPath: "/repo/mer", configuredBranch: ""}); got != want {
		t.Fatalf("root resolution = %#v, want %#v", got, want)
	}
	if got, want := ws.lastProjectCfg.Repos[0].BaseRef, "refs/remotes/origin/release/2026"; got != want {
		t.Fatalf("child create base ref = %q, want %q", got, want)
	}
}

func TestSpawn_InfersEmptyWorkspaceChildDefaultBeforeFetchAndCreate(t *testing.T) {
	t.Parallel()

	m, st, _, ws := newManager()
	childPath := filepath.Join("/repo/mer", "api")
	st.projects["mer"] = domain.ProjectRecord{ID: "mer", Path: "/repo/mer", Kind: domain.ProjectKindWorkspace, Config: testRoleAgents()}
	st.workspaceRepo["mer"] = []domain.WorkspaceRepoRecord{{Name: "api", RelativePath: "api"}}
	ws.resolved = map[string]ports.WorkspaceDefaultBranch{
		childPath: {Remote: "origin", Branch: "dev", BaseRef: "refs/remotes/origin/dev"},
	}

	if _, _, _, err := m.Spawn(ctx, ports.SpawnConfig{ProjectID: "mer", Kind: domain.KindWorker}); err != nil {
		t.Fatal(err)
	}

	if got, want := ws.resolves[1], (resolveDefaultBranchCall{repoPath: childPath, configuredBranch: ""}); got != want {
		t.Fatalf("child resolution = %#v, want %#v", got, want)
	}
	if got, want := ws.fetches[1], (fetchDefaultBranchCall{repoPath: childPath, remote: "origin", branch: "dev", baseRef: "refs/remotes/origin/dev"}); got != want {
		t.Fatalf("child fetch = %#v, want %#v", got, want)
	}
	if got, want := ws.lastProjectCfg.Repos[0].BaseRef, "refs/remotes/origin/dev"; got != want {
		t.Fatalf("child create base ref = %q, want %q", got, want)
	}
	var persistedChildBase string
	for _, row := range st.worktrees["mer-1"] {
		if row.RepoName == "api" {
			persistedChildBase = row.BaseSHA
			break
		}
	}
	if got, want := persistedChildBase, "api-base"; got != want {
		t.Fatalf("persisted child BaseSHA = %q, want materializer result %q", got, want)
	}
}

func TestSpawn_SkipsNeedsInitWorkspaceChildrenDuringRefreshAndCreate(t *testing.T) {
	t.Parallel()

	m, st, _, ws := newManager()
	projectPath := t.TempDir()
	if err := os.Mkdir(filepath.Join(projectPath, "assets"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(projectPath, "unborn", ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	st.projects["mer"] = domain.ProjectRecord{ID: "mer", Path: projectPath, Kind: domain.ProjectKindWorkspace, Config: testRoleAgents()}
	st.workspaceRepo["mer"] = []domain.WorkspaceRepoRecord{
		{Name: "api", RelativePath: "api", DefaultBranch: "main", GitStatus: domain.GitStatusReady},
		{Name: "unborn", RelativePath: "unborn", GitStatus: domain.GitStatusNeedsInit},
		{Name: "assets", RelativePath: "assets", GitStatus: domain.GitStatusNeedsInit},
	}

	if _, _, _, err := m.Spawn(ctx, ports.SpawnConfig{ProjectID: "mer", Kind: domain.KindWorker}); err != nil {
		t.Fatal(err)
	}

	if got, want := len(ws.fetches), 2; got != want {
		t.Fatalf("fetch calls = %d, want root plus ready child (%d)", got, want)
	}
	if got, want := len(ws.lastProjectCfg.Repos), 1; got != want {
		t.Fatalf("materialized child configs = %d, want only ready child (%d)", got, want)
	}
	if got, want := ws.lastProjectCfg.Repos[0].Name, "api"; got != want {
		t.Fatalf("materialized child = %q, want %q", got, want)
	}
	if got, want := len(ws.lastProjectCfg.Assets), 1; got != want {
		t.Fatalf("materialized asset configs = %d, want %d", got, want)
	}
	if got, want := ws.lastProjectCfg.Assets[0].RelativePath, "assets"; got != want {
		t.Fatalf("materialized asset = %q, want %q", got, want)
	}
}

func TestRefreshDefaultBranchesUsesOneOverallFetchBudget(t *testing.T) {
	t.Parallel()

	m, st, _, ws := newManager()
	project := domain.ProjectRecord{ID: "mer", Path: "/repo/mer", Kind: domain.ProjectKindWorkspace, Config: testRoleAgents()}
	for i := 0; i < 5; i++ {
		name := fmt.Sprintf("child-%d", i)
		st.workspaceRepo["mer"] = append(st.workspaceRepo["mer"], domain.WorkspaceRepoRecord{Name: name, RelativePath: name, DefaultBranch: "main"})
	}
	m.defaultBranchRefreshTimeout = 25 * time.Millisecond
	ws.fetchFunc = func(ctx context.Context, _ string, _ ports.WorkspaceDefaultBranch) error {
		<-ctx.Done()
		return ctx.Err()
	}

	started := time.Now()
	baseRefs := m.refreshDefaultBranchesBestEffort(context.Background(), project)
	elapsed := time.Since(started)

	if elapsed > 250*time.Millisecond {
		t.Fatalf("workspace refresh took %s, want one shared 25ms budget", elapsed)
	}
	if got, want := len(ws.fetches), 6; got != want {
		t.Fatalf("fetch calls = %d, want root plus five children (%d)", got, want)
	}
	if got, want := len(baseRefs), 6; got != want {
		t.Fatalf("resolved base refs = %d, want root plus five children (%d)", got, want)
	}
}

func TestSpawn_FetchesQualifiedDefaultBranchRemote(t *testing.T) {
	t.Parallel()

	m, st, _, ws := newManager()
	cfg := testRoleAgents()
	cfg.DefaultBranch = "upstream/main"
	st.projects["mer"] = domain.ProjectRecord{ID: "mer", Path: "/repo/mer", Config: cfg}
	ws.resolved = map[string]ports.WorkspaceDefaultBranch{
		"/repo/mer": {Remote: "upstream", Branch: "main", BaseRef: "refs/remotes/upstream/main"},
	}

	if _, _, _, err := m.Spawn(ctx, ports.SpawnConfig{ProjectID: "mer", Kind: domain.KindWorker}); err != nil {
		t.Fatal(err)
	}

	if got, want := ws.resolves, []resolveDefaultBranchCall{{repoPath: "/repo/mer", configuredBranch: "upstream/main"}}; !reflect.DeepEqual(got, want) {
		t.Fatalf("resolutions = %#v, want %#v", got, want)
	}
	if got, want := ws.fetches, []fetchDefaultBranchCall{{repoPath: "/repo/mer", remote: "upstream", branch: "main", baseRef: "refs/remotes/upstream/main"}}; !reflect.DeepEqual(got, want) {
		t.Fatalf("fetches = %#v, want %#v", got, want)
	}
	if got, want := ws.lastCfg.BaseRef, "refs/remotes/upstream/main"; got != want {
		t.Fatalf("create base ref = %q, want %q", got, want)
	}
}

func TestSpawn_SlashDefaultBranchWithoutKnownRemoteFetchesFromOrigin(t *testing.T) {
	t.Parallel()

	m, st, _, ws := newManager()
	cfg := testRoleAgents()
	cfg.DefaultBranch = "release/2026"
	st.projects["mer"] = domain.ProjectRecord{ID: "mer", Path: "/repo/mer", Config: cfg}

	if _, _, _, err := m.Spawn(ctx, ports.SpawnConfig{ProjectID: "mer", Kind: domain.KindWorker}); err != nil {
		t.Fatal(err)
	}

	if got, want := ws.resolves, []resolveDefaultBranchCall{{repoPath: "/repo/mer", configuredBranch: "release/2026"}}; !reflect.DeepEqual(got, want) {
		t.Fatalf("resolutions = %#v, want %#v", got, want)
	}
	if got, want := ws.fetches, []fetchDefaultBranchCall{{repoPath: "/repo/mer", remote: "origin", branch: "release/2026", baseRef: "refs/remotes/origin/release/2026"}}; !reflect.DeepEqual(got, want) {
		t.Fatalf("fetches = %#v, want %#v", got, want)
	}
}

func TestSpawn_DefaultBranchFetchFailureDoesNotBlockWorkerSpawn(t *testing.T) {
	t.Parallel()

	m, st, _, ws := newManager()
	st.projects["mer"] = domain.ProjectRecord{ID: "mer", Path: "/repo/mer", Config: testRoleAgents()}
	ws.fetchErr = errors.New("network unavailable")

	if _, _, _, err := m.Spawn(ctx, ports.SpawnConfig{ProjectID: "mer", Kind: domain.KindWorker}); err != nil {
		t.Fatal(err)
	}
	if len(ws.fetches) != 1 {
		t.Fatalf("fetches = %d, want 1", len(ws.fetches))
	}
	if ws.lastCfg.Branch != "tp/mer-1/root" {
		t.Fatalf("created branch = %q, want tp/mer-1/root", ws.lastCfg.Branch)
	}
}

func TestSpawn_DefaultsBranchUnderDevNamespaceForDevDataDir(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	m, st, _, _ := newManager()
	m.dataDir = filepath.Join(home, ".tallpine", "dev", "data")

	worker, _, _, err := m.Spawn(ctx, ports.SpawnConfig{ProjectID: "mer", Kind: domain.KindWorker})
	if err != nil {
		t.Fatal(err)
	}
	if got := st.sessions[worker.ID].Metadata.Branch; got != "tp/dev/mer-1/root" {
		t.Fatalf("worker branch = %q, want tp/dev/mer-1/root", got)
	}

	orchestrator, _, _, err := m.Spawn(ctx, ports.SpawnConfig{ProjectID: "mer", Kind: domain.KindOrchestrator})
	if err != nil {
		t.Fatal(err)
	}
	if got := st.sessions[orchestrator.ID].Metadata.Branch; got != "tp/dev/mer-orchestrator" {
		t.Fatalf("orchestrator branch = %q, want tp/dev/mer-orchestrator", got)
	}
}

func TestSpawn_ExplicitBranchBypassesDevNamespace(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	m, st, _, _ := newManager()
	m.dataDir = filepath.Join(home, ".tallpine", "dev", "data")

	s, _, _, err := m.Spawn(ctx, ports.SpawnConfig{ProjectID: "mer", Kind: domain.KindWorker, Branch: "tp/custom"})
	if err != nil {
		t.Fatal(err)
	}
	if got := st.sessions[s.ID].Metadata.Branch; got != "tp/custom" {
		t.Fatalf("explicit branch = %q, want tp/custom", got)
	}
}

func TestSpawn_KeepsExplicitBranch(t *testing.T) {
	t.Parallel()

	m, st, _, _ := newManager()
	s, _, _, err := m.Spawn(ctx, ports.SpawnConfig{ProjectID: "mer", Kind: domain.KindWorker, Branch: "feature/x"})
	if err != nil {
		t.Fatal(err)
	}
	if got := st.sessions[s.ID].Metadata.Branch; got != "feature/x" {
		t.Fatalf("explicit branch = %q, want feature/x", got)
	}
}

func TestSpawn_ScratchUsesBranchlessWorkspace(t *testing.T) {
	t.Parallel()

	m, st, _, ws := newManager()
	st.projects["scratch"] = domain.ProjectRecord{ID: "scratch", Kind: domain.ProjectKindScratch, Config: testRoleAgents()}

	s, _, _, err := m.Spawn(ctx, ports.SpawnConfig{ProjectID: "scratch", Kind: domain.KindWorker})
	if err != nil {
		t.Fatalf("Spawn scratch: %v", err)
	}
	if s.Metadata.Branch != "" {
		t.Fatalf("scratch session branch = %q, want empty", s.Metadata.Branch)
	}
	if ws.lastCfg.Branch != "" || ws.lastCfg.BaseBranch != "" {
		t.Fatalf("workspace branch/base = %q/%q, want empty", ws.lastCfg.Branch, ws.lastCfg.BaseBranch)
	}
	if rows := st.worktrees[s.ID]; len(rows) != 0 {
		t.Fatalf("scratch spawn must not write session_worktrees rows, got %#v", rows)
	}
}

func TestSpawn_StandaloneUsesBranchlessWorkspaceWithoutProjectLookup(t *testing.T) {
	t.Parallel()

	m, st, _, ws := newManager()

	s, _, _, err := m.Spawn(ctx, ports.SpawnConfig{
		Kind:    domain.KindWorker,
		Harness: domain.HarnessCodex,
	})
	if err != nil {
		t.Fatalf("Spawn standalone: %v", err)
	}
	if s.ID != "standalone-1" || s.ProjectID != "" {
		t.Fatalf("standalone identity = %q project %q", s.ID, s.ProjectID)
	}
	if s.Metadata.Branch != "" || ws.lastCfg.Branch != "" || ws.lastCfg.BaseBranch != "" {
		t.Fatalf("standalone branch/session workspace = %q/%q/%q, want empty", s.Metadata.Branch, ws.lastCfg.Branch, ws.lastCfg.BaseBranch)
	}
	if rows := st.worktrees[s.ID]; len(rows) != 0 {
		t.Fatalf("standalone spawn must not write session_worktrees rows, got %#v", rows)
	}
}

func TestSpawn_ScratchRejectsExplicitBranchBeforeSessionRow(t *testing.T) {
	t.Parallel()

	m, st, _, _ := newManager()
	st.projects["scratch"] = domain.ProjectRecord{ID: "scratch", Kind: domain.ProjectKindScratch, Config: testRoleAgents()}

	_, _, _, err := m.Spawn(ctx, ports.SpawnConfig{ProjectID: "scratch", Kind: domain.KindWorker, Branch: "feature/x"})
	if !errors.Is(err, ErrScratchBranchUnsupported) {
		t.Fatalf("Spawn scratch explicit branch err = %v, want ErrScratchBranchUnsupported", err)
	}
	if len(st.sessions) != 0 {
		t.Fatalf("scratch explicit branch must not create a session row, got %d rows", len(st.sessions))
	}
}

// ---- SaveAndTeardownAll / RestoreAll tests ----

func TestOrchestratorWorkspaceBranchCollision(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name         string
		kind         domain.SessionKind
		explicit     bool
		wantFallback bool
	}{
		{name: "generated orchestrator branch", kind: domain.KindOrchestrator, wantFallback: true},
		{name: "explicit orchestrator branch", kind: domain.KindOrchestrator, explicit: true},
		{name: "worker branch", kind: domain.KindWorker},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, st, _, repo := newGitTaskPreparationManager(t)
			project := st.projects["mer"]
			branch := "tp/mer-orchestrator"
			occupied := filepath.Join(t.TempDir(), "occupied")
			runManagerGit(t, repo, "worktree", "add", "-b", branch, occupied, "main")
			runManagerGit(t, repo, "branch", branch+"-2", "main")
			dirtyPath := filepath.Join(occupied, "README.md")
			if err := os.WriteFile(dirtyPath, []byte("existing agent work\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			cfg := ports.SpawnConfig{ProjectID: "mer", Kind: tc.kind}
			if tc.explicit {
				cfg.Branch = branch
			}
			ws, _, err := m.createSessionWorkspace(ctx, project, cfg, "mer-1", branch, nil)
			if tc.wantFallback {
				if err != nil {
					t.Fatal(err)
				}
				if ws.Branch != branch+"-3" || ws.Path == occupied {
					t.Fatalf("new workspace = %+v", ws)
				}
				reused, _, err := m.createSessionWorkspace(ctx, project, cfg, "mer-2", branch, nil)
				if err != nil || reused.Path != ws.Path || reused.Branch != ws.Branch {
					t.Fatalf("reuse workspace = %+v, err = %v", reused, err)
				}
			} else if !errors.Is(err, ports.ErrWorkspaceBranchCheckedOutElsewhere) {
				t.Fatalf("error = %v, want branch conflict", err)
			}
			if got := strings.TrimSpace(runManagerGit(t, occupied, "branch", "--show-current")); got != branch {
				t.Fatalf("occupied branch changed to %q", got)
			}
			if content, err := os.ReadFile(dirtyPath); err != nil || string(content) != "existing agent work\n" {
				t.Fatalf("existing work changed: %q, %v", content, err)
			}
		})
	}
}
