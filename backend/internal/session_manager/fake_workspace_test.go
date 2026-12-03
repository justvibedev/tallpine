package sessionmanager

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
)

type nonEmptyWorkspace struct {
	ports.Workspace
}

func (w *nonEmptyWorkspace) Create(ctx context.Context, cfg ports.WorkspaceConfig) (ports.WorkspaceInfo, error) {
	info, err := w.Workspace.Create(ctx, cfg)
	if err != nil {
		return ports.WorkspaceInfo{}, err
	}
	if err := os.WriteFile(filepath.Join(info.Path, "provisioned.txt"), []byte("preserve"), 0o600); err != nil {
		return ports.WorkspaceInfo{}, err
	}
	return info, nil
}

func blockedDataDir(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "data")
	if err := os.WriteFile(path, []byte("not a directory"), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func requireNoPromptDir(t *testing.T, dataDir string, id domain.SessionID) {
	t.Helper()
	path := filepath.Join(dataDir, "prompts", string(id))
	if _, err := os.Stat(path); err == nil {
		t.Fatalf("prompt dir %s still exists", path)
	} else if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stat prompt dir %s: %v", path, err)
	}
}

type fakeWorkspace struct {
	// restoreHook, when set, runs at the top of Restore, so a test can pause a
	// restore before its worktree is attached.
	restoreHook func()
	createErr   error
	createCount int
	destroyErr  error
	destroyed   int
	// destroyReclaim, when set, is the reclaim outcome DestroyReclaim reports.
	destroyReclaim ports.WorkspaceReclaim
	// destroyReclaimByPath overrides destroyReclaim for one workspace path, so a
	// multi-repo test can have one repo still on disk while another is already
	// gone — the state a partly cleaned workspace project is actually in.
	destroyReclaimByPath map[string]ports.WorkspaceReclaim
	// destroyCtxErr records ctx.Err() as seen by Destroy, so a test can prove
	// teardown does not inherit a caller's cancellation.
	destroyCtxErr error
	// destroyHook runs at the top of Destroy, so a test can make teardown burn
	// real time against Kill's budget.
	destroyHook func()
	fetchErr    error
	fetches     []fetchDefaultBranchCall
	resolves    []resolveDefaultBranchCall
	resolved    map[string]ports.WorkspaceDefaultBranch
	fetchFunc   func(context.Context, string, ports.WorkspaceDefaultBranch) error
	fetchEnvs   [][]string
	// createRepoPath, when set, is returned as the RepoPath of a single-repo
	// Create so tests can assert it survives the spawn->teardown metadata round
	// trip (production Create resolves this path; the zero default keeps every
	// other test's behavior unchanged).
	createRepoPath string
	// baseRef is the authoritative ref returned with single-repo workspaces.
	// When empty, an explicit BaseBranch is echoed to match the real adapter.
	baseRef string
	// lastDestroyInfo records the WorkspaceInfo passed to the most recent Destroy
	// so tests can assert teardown fed it the persisted repo path.
	lastDestroyInfo   ports.WorkspaceInfo
	lastCfg           ports.WorkspaceConfig
	restoreConfigs    []ports.WorkspaceConfig
	projectErr        error
	projectDestroyed  int
	lastProjectCfg    ports.WorkspaceProjectConfig
	projectCreateInfo ports.WorkspaceProjectInfo
	// path, when set, is returned as the workspace path so provisioning tests
	// can point at a real temp directory.
	path string
	// stashRef is returned by StashUncommitted (empty means clean worktree).
	stashRef        string
	stashErr        error
	applyErr        error
	forceDestroyErr error
	// stashCalls counts StashUncommitted invocations.
	stashCalls int
	stashHook  func()
	// excludePatterns records patterns passed to AddExclude; addExcludeErr, when
	// set, is returned so best-effort handling can be exercised.
	excludePatterns []string
	addExcludeErr   error
	// calls records the sequence of workspace method calls for ordering assertions.
	calls []string
	// sharedLog, when non-nil, receives entries alongside calls so ordering
	// tests can compare workspace calls against store calls in one sequence.
	sharedLog *[]string
}

type resolveDefaultBranchCall struct {
	repoPath         string
	configuredBranch string
}

func (w *fakeWorkspace) ResolveDefaultBranch(_ context.Context, repoPath, configuredBranch string) (ports.WorkspaceDefaultBranch, error) {
	w.resolves = append(w.resolves, resolveDefaultBranchCall{repoPath: repoPath, configuredBranch: configuredBranch})
	if target, ok := w.resolved[repoPath]; ok {
		return target, nil
	}
	branch := configuredBranch
	if branch == "" {
		branch = "main"
	}
	return ports.WorkspaceDefaultBranch{
		Remote:  "origin",
		Branch:  branch,
		BaseRef: "refs/remotes/origin/" + branch,
	}, nil
}

func (w *fakeWorkspace) Create(_ context.Context, cfg ports.WorkspaceConfig) (ports.WorkspaceInfo, error) {
	w.createCount++
	if w.createErr != nil {
		return ports.WorkspaceInfo{}, w.createErr
	}
	if w.sharedLog != nil {
		*w.sharedLog = append(*w.sharedLog, "Create")
	}
	w.lastCfg = cfg
	path := w.path
	if path == "" {
		path = "/ws/" + string(cfg.SessionID)
	}
	baseRef := w.baseRef
	if baseRef == "" {
		baseRef = cfg.BaseBranch
	}
	return ports.WorkspaceInfo{Path: path, Branch: cfg.Branch, BaseRef: baseRef, SessionID: cfg.SessionID, ProjectID: cfg.ProjectID, RepoPath: w.createRepoPath}, nil
}
func (w *fakeWorkspace) CreateWorkspaceProject(_ context.Context, cfg ports.WorkspaceProjectConfig) (ports.WorkspaceProjectInfo, error) {
	if w.projectErr != nil {
		return ports.WorkspaceProjectInfo{}, w.projectErr
	}
	w.lastProjectCfg = cfg
	if len(w.projectCreateInfo.Worktrees) > 0 {
		return w.projectCreateInfo, nil
	}
	rootPath := w.path
	if rootPath == "" {
		rootPath = "/ws/" + string(cfg.SessionID)
	}
	branch := cfg.Branch
	rootBaseRef := cfg.BaseBranch
	if rootBaseRef == "" {
		rootBaseRef = "refs/remotes/origin/main"
	}
	root := ports.WorkspaceInfo{Path: rootPath, Branch: branch, BaseRef: rootBaseRef, SessionID: cfg.SessionID, ProjectID: cfg.ProjectID}
	out := ports.WorkspaceProjectInfo{
		Root: root,
		Worktrees: []ports.WorkspaceRepoInfo{{
			RepoName:  domain.RootWorkspaceRepoName,
			RepoPath:  cfg.RootRepoPath,
			Path:      rootPath,
			Branch:    branch,
			BaseSHA:   "root-base",
			BaseRef:   rootBaseRef,
			SessionID: cfg.SessionID,
			ProjectID: cfg.ProjectID,
		}},
	}
	for _, repo := range cfg.Repos {
		out.Worktrees = append(out.Worktrees, ports.WorkspaceRepoInfo{
			RepoName:     repo.Name,
			RepoPath:     repo.RepoPath,
			Path:         filepath.Join(rootPath, filepath.FromSlash(repo.RelativePath)),
			Branch:       branch,
			BaseSHA:      repo.Name + "-base",
			BaseRef:      "refs/remotes/origin/" + repo.Name,
			SessionID:    cfg.SessionID,
			ProjectID:    cfg.ProjectID,
			RelativePath: repo.RelativePath,
		})
	}
	return out, nil
}
func (w *fakeWorkspace) Destroy(ctx context.Context, info ports.WorkspaceInfo) error {
	w.lastDestroyInfo = info
	if w.destroyHook != nil {
		w.destroyHook()
	}
	w.destroyCtxErr = ctx.Err()
	if info.RepoPath != "" {
		entry := "Destroy:" + fakeWorkspaceRepoName(info)
		w.calls = append(w.calls, entry)
		if w.sharedLog != nil {
			*w.sharedLog = append(*w.sharedLog, entry)
		}
	}
	w.destroyed++
	return w.destroyErr
}

// DestroyReclaim makes the fake report reclaim outcomes like the real git
// worktree adapter. destroyReclaim is empty in every pre-existing test, which
// keeps them on the "a completed teardown released something" default.
func (w *fakeWorkspace) DestroyReclaim(ctx context.Context, info ports.WorkspaceInfo) (ports.WorkspaceReclaim, error) {
	err := w.Destroy(ctx, info)
	reclaim := w.destroyReclaim
	if override, ok := w.destroyReclaimByPath[info.Path]; ok {
		reclaim = override
	}
	if reclaim == "" {
		return ports.WorkspaceReclaimRemoved, err
	}
	return reclaim, err
}
func (w *fakeWorkspace) DestroyWorkspaceProject(context.Context, ports.WorkspaceProjectInfo) error {
	w.projectDestroyed++
	return w.destroyErr
}
func (w *fakeWorkspace) Restore(ctx context.Context, cfg ports.WorkspaceConfig) (ports.WorkspaceInfo, error) {
	if w.restoreHook != nil {
		w.restoreHook()
	}
	w.lastCfg = cfg
	w.restoreConfigs = append(w.restoreConfigs, cfg)
	if cfg.RepoPath != "" {
		entry := "Restore:" + fakeWorkspaceRepoName(ports.WorkspaceInfo{
			Path:      cfg.Path,
			SessionID: cfg.SessionID,
			RepoPath:  cfg.RepoPath,
		})
		w.calls = append(w.calls, entry)
		return ports.WorkspaceInfo{Path: cfg.Path, Branch: cfg.Branch, BaseRef: cfg.BaseRef, SessionID: cfg.SessionID, ProjectID: cfg.ProjectID, RepoPath: cfg.RepoPath}, nil
	}
	return w.Create(ctx, cfg)
}
func (w *fakeWorkspace) ForceDestroy(_ context.Context, info ports.WorkspaceInfo) error {
	entry := "ForceDestroy:" + string(info.SessionID)
	if info.RepoPath != "" {
		entry = "ForceDestroy:" + fakeWorkspaceRepoName(info)
	}
	w.calls = append(w.calls, entry)
	if w.sharedLog != nil {
		*w.sharedLog = append(*w.sharedLog, entry)
	}
	return w.forceDestroyErr
}
func (w *fakeWorkspace) StashUncommitted(_ context.Context, info ports.WorkspaceInfo) (string, error) {
	if w.stashHook != nil {
		w.stashHook()
	}
	w.stashCalls++
	entry := "StashUncommitted:" + string(info.SessionID)
	if info.RepoPath != "" {
		entry = "StashUncommitted:" + fakeWorkspaceRepoName(info)
	}
	w.calls = append(w.calls, entry)
	if w.sharedLog != nil {
		*w.sharedLog = append(*w.sharedLog, entry)
	}
	if w.stashErr != nil || w.stashRef == "" || info.RepoPath == "" {
		return w.stashRef, w.stashErr
	}
	return w.stashRef + "/" + fakeWorkspaceRepoName(info), nil
}
func (w *fakeWorkspace) ApplyPreserved(_ context.Context, info ports.WorkspaceInfo, ref string) error {
	entry := "ApplyPreserved:" + string(info.SessionID)
	if info.RepoPath != "" {
		entry = "ApplyPreserved:" + fakeWorkspaceRepoName(info) + ":" + ref
	}
	w.calls = append(w.calls, entry)
	return w.applyErr
}

func (w *fakeWorkspace) AddExclude(_ context.Context, info ports.WorkspaceInfo, patterns ...string) error {
	w.calls = append(w.calls, "AddExclude:"+string(info.SessionID))
	w.excludePatterns = append(w.excludePatterns, patterns...)
	return w.addExcludeErr
}

type loggingDestroyWorkspace struct {
	fakeWorkspace
	sharedLog *[]string
}

func (w *loggingDestroyWorkspace) Destroy(ctx context.Context, info ports.WorkspaceInfo) error {
	if w.sharedLog != nil {
		*w.sharedLog = append(*w.sharedLog, "Destroy:"+info.Path)
	}
	return w.fakeWorkspace.Destroy(ctx, info)
}

func fakeWorkspaceRepoName(info ports.WorkspaceInfo) string {
	if filepath.Base(info.Path) == string(info.SessionID) {
		return domain.RootWorkspaceRepoName
	}
	return filepath.Base(info.Path)
}

type cancelingCreateWorkspace struct {
	*fakeWorkspace
	cancel context.CancelFunc
}

func (w *cancelingCreateWorkspace) Create(context.Context, ports.WorkspaceConfig) (ports.WorkspaceInfo, error) {
	w.cancel()
	return ports.WorkspaceInfo{}, context.DeadlineExceeded
}

func seedNativeWorkspaceProject(st *fakeStore, id domain.SessionID, kind domain.SessionKind) domain.SessionRecord {
	st.projects["mer"] = domain.ProjectRecord{ID: "mer", Path: "/repos/mer", Kind: domain.ProjectKindWorkspace, Config: testRoleAgents()}
	st.workspaceRepo["mer"] = []domain.WorkspaceRepoRecord{{
		ProjectID: "mer", Name: "api", RelativePath: "api",
	}}
	rec := domain.SessionRecord{
		ID: id, ProjectID: "mer", Kind: kind,
		Metadata: domain.SessionMetadata{
			WorkspacePath: "/ws/" + string(id), Branch: "tp/" + string(id),
			RuntimeHandleID: "runtime-" + string(id), AgentSessionID: "native-7",
		},
		Activity: domain.Activity{State: domain.ActivityActive},
	}
	st.sessions[id] = rec
	st.worktrees[id] = []domain.SessionWorktreeRecord{
		{SessionID: id, RepoName: domain.RootWorkspaceRepoName, Branch: rec.Metadata.Branch, WorktreePath: rec.Metadata.WorkspacePath, State: "active"},
		{SessionID: id, RepoName: "api", Branch: rec.Metadata.Branch, WorktreePath: rec.Metadata.WorkspacePath + "/api", State: "active"},
	}
	return rec
}
