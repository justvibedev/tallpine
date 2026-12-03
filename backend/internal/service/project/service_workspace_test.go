package project_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/gitdefault"
	"tallpine.eu/tallpine/backend/internal/service/project"
	"tallpine.eu/tallpine/backend/internal/storage/sqlite/sqlitetest"
)

func gitRepoWithCommit(t *testing.T, dir string) string {
	t.Helper()
	return gitRepoWithCommitWithOrigin(t, dir, "https://example.com/"+filepath.Base(dir)+".git")
}

func TestManager_AddWorkspaceInsideAncestorRepo(t *testing.T) {
	configureCommitter(t)
	ctx := context.Background()
	m := newManager(t)
	ancestor := t.TempDir()
	if out, err := exec.Command("git", "-C", ancestor, "init", "-b", "main").CombinedOutput(); err != nil {
		t.Fatalf("git init ancestor: %v (%s)", err, out)
	}
	commitEmpty(t, ancestor)
	parent := filepath.Join(ancestor, "universe")
	if err := os.MkdirAll(parent, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(parent, "package.json"), []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitRepoWithCommit(t, filepath.Join(parent, "api"))
	gitRepoWithCommit(t, filepath.Join(parent, "web"))
	proj, err := m.Add(ctx, project.AddInput{Path: parent, ProjectID: ptr("ws-ancestor"), AsWorkspace: true})
	if err != nil {
		t.Fatalf("Add workspace inside ancestor: %v", err)
	}
	if proj.Kind != domain.ProjectKindWorkspace {
		t.Fatalf("Kind = %q, want workspace", proj.Kind)
	}
	if proj.DefaultBranch != domain.DefaultBranchName {
		t.Fatalf("Tallpine-initialized workspace root default = %q, want %q", proj.DefaultBranch, domain.DefaultBranchName)
	}
	if len(proj.WorkspaceRepos) != 2 {
		t.Fatalf("expected 2 child repos, got %d", len(proj.WorkspaceRepos))
	}
	// Verify that a .git directory was created in the workspace parent (nested)
	if _, err := os.Stat(filepath.Join(parent, ".git")); err != nil {
		t.Fatalf("expected .git to exist in workspace parent (nested), but it does not: %v", err)
	}
	got, err := m.Get(ctx, "ws-ancestor")
	if err != nil {
		t.Fatalf("Get workspace: %v", err)
	}
	if got.Project == nil || got.Project.Kind != domain.ProjectKindWorkspace || len(got.Project.WorkspaceRepos) != 2 {
		t.Fatalf("Get = %#v", got)
	}
}

func TestManager_AddWorkspaceInitializesPlainParent(t *testing.T) {
	configureCommitter(t)
	ctx := context.Background()
	store, err := sqlitetest.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	m := project.New(store)
	parent := t.TempDir()
	if err := os.WriteFile(filepath.Join(parent, "package.json"), []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitRepoWithCommit(t, filepath.Join(parent, "cli"))
	apiRepo := gitRepoWithCommit(t, filepath.Join(parent, "api"))
	if out, err := exec.Command("git", "-C", apiRepo, "branch", "-m", "main", "dev").CombinedOutput(); err != nil {
		t.Fatalf("rename api branch: %v (%s)", err, out)
	}

	proj, err := m.Add(ctx, project.AddInput{Path: parent, ProjectID: ptr("ws"), AsWorkspace: true})
	if err != nil {
		t.Fatalf("Add workspace: %v", err)
	}
	if proj.Kind != domain.ProjectKindWorkspace {
		t.Fatalf("Kind = %q, want workspace", proj.Kind)
	}
	if len(proj.WorkspaceRepos) != 2 || proj.WorkspaceRepos[0].Name != "api" || proj.WorkspaceRepos[1].Name != "cli" {
		t.Fatalf("WorkspaceRepos = %#v", proj.WorkspaceRepos)
	}
	registeredRepos, err := store.ListWorkspaceRepos(ctx, "ws")
	if err != nil {
		t.Fatalf("list workspace repos: %v", err)
	}
	if len(registeredRepos) != 2 {
		t.Fatalf("registered workspace repos = %#v, want 2", registeredRepos)
	}
	if registeredRepos[0].Name != "api" || registeredRepos[0].DefaultBranch != "" {
		t.Fatalf("registered api repo = %#v, want no guessed local default branch", registeredRepos[0])
	}
	if registeredRepos[1].Name != "cli" || registeredRepos[1].DefaultBranch != "" {
		t.Fatalf("registered cli repo = %#v, want no guessed local default branch", registeredRepos[1])
	}
	ignored, err := os.ReadFile(filepath.Join(parent, ".gitignore"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"/api/", "/cli/", "node_modules/", "dist/"} {
		if !strings.Contains(string(ignored), want) {
			t.Fatalf(".gitignore missing %q:\n%s", want, ignored)
		}
	}
	out, err := exec.Command("git", "-C", parent, "ls-files", "-s").CombinedOutput()
	if err != nil {
		t.Fatalf("git ls-files: %v (%s)", err, out)
	}
	if strings.Contains(string(out), "160000") {
		t.Fatalf("parent tracked a child repo as a gitlink:\n%s", out)
	}
	if !strings.Contains(string(out), "package.json") || !strings.Contains(string(out), ".gitignore") {
		t.Fatalf("parent root files not committed:\n%s", out)
	}

	got, err := m.Get(ctx, "ws")
	if err != nil {
		t.Fatalf("Get workspace: %v", err)
	}
	if got.Project == nil || got.Project.Kind != domain.ProjectKindWorkspace || len(got.Project.WorkspaceRepos) != 2 {
		t.Fatalf("Get = %#v", got)
	}
}

func TestManager_AddWorkspaceDoesNotRequireChildDefaultCheckout(t *testing.T) {
	configureCommitter(t)
	ctx := context.Background()
	m := newManager(t)
	parent := t.TempDir()
	child := gitRepoWithCommit(t, filepath.Join(parent, "api"))
	if out, err := exec.Command("git", "-C", child, "checkout", "--detach").CombinedOutput(); err != nil {
		t.Fatalf("detach child HEAD: %v (%s)", err, out)
	}

	proj, err := m.Add(ctx, project.AddInput{Path: parent, ProjectID: ptr("ws-detached"), AsWorkspace: true})
	if err != nil {
		t.Fatalf("Add workspace with detached child: %v", err)
	}
	if len(proj.WorkspaceRepos) != 1 || proj.WorkspaceRepos[0].GitStatus != string(domain.GitStatusReady) {
		t.Fatalf("WorkspaceRepos = %#v, want detached child ready", proj.WorkspaceRepos)
	}
}

func TestManager_AddWorkspacePreservesTallpineInitializedChildDefaultBranchWithoutRemoteHead(t *testing.T) {
	configureCommitter(t)
	ctx := context.Background()
	store, err := sqlitetest.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	m := project.New(store)

	parent := t.TempDir()
	child := filepath.Join(parent, "temp")
	if out, err := exec.Command("git", "init", "-b", domain.DefaultBranchName, child).CombinedOutput(); err != nil {
		t.Fatalf("git init child: %v (%s)", err, out)
	}
	if err := os.WriteFile(filepath.Join(child, "README.md"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("git", "-C", child, "add", "-A").CombinedOutput(); err != nil {
		t.Fatalf("git add child: %v (%s)", err, out)
	}
	if out, err := exec.Command("git", "-C", child, "-c", "user.name=Tallpine", "-c", "user.email=tallpine@example.com", "commit", "--allow-empty", "-m", "initial commit").CombinedOutput(); err != nil {
		t.Fatalf("git commit child: %v (%s)", err, out)
	}
	if out, err := exec.Command("git", "-C", child, "config", "--local", gitdefault.ManagedDefaultConfigKey, domain.DefaultBranchName).CombinedOutput(); err != nil {
		t.Fatalf("git config managed default: %v (%s)", err, out)
	}
	if out, err := exec.Command("git", "-C", child, "remote", "add", "origin", "https://github.com/example/temp.git").CombinedOutput(); err != nil {
		t.Fatalf("git remote add origin: %v (%s)", err, out)
	}

	proj, err := m.Add(ctx, project.AddInput{Path: parent, ProjectID: ptr("ws-managed-default"), AsWorkspace: true})
	if err != nil {
		t.Fatalf("Add workspace: %v", err)
	}
	if len(proj.WorkspaceRepos) != 1 {
		t.Fatalf("WorkspaceRepos = %#v, want 1 child repo", proj.WorkspaceRepos)
	}
	registeredRepos, err := store.ListWorkspaceRepos(ctx, "ws-managed-default")
	if err != nil {
		t.Fatalf("list workspace repos: %v", err)
	}
	if len(registeredRepos) != 1 {
		t.Fatalf("registered workspace repos = %#v, want 1", registeredRepos)
	}
	if got := registeredRepos[0].DefaultBranch; got != domain.DefaultBranchName {
		t.Fatalf("registered child default branch = %q, want %q", got, domain.DefaultBranchName)
	}
}

func TestManager_AddWorkspaceAcceptsUnbornChildAsNeedsInit(t *testing.T) {
	configureCommitter(t)
	ctx := context.Background()
	m := newManager(t)
	parent := t.TempDir()
	child := filepath.Join(parent, "cli")
	if out, err := exec.Command("git", "init", "-b", "main", child).CombinedOutput(); err != nil {
		t.Fatalf("git init child: %v (%s)", err, out)
	}
	gitRepoWithCommit(t, filepath.Join(parent, "ready"))

	proj, err := m.Add(ctx, project.AddInput{Path: parent, ProjectID: ptr("ws"), AsWorkspace: true})
	if err != nil {
		t.Fatalf("Add workspace with unborn child: %v", err)
	}
	if len(proj.WorkspaceRepos) != 2 {
		t.Fatalf("expected 2 child repos, got %d", len(proj.WorkspaceRepos))
	}
	var foundNeedsInit, foundReady bool
	for _, r := range proj.WorkspaceRepos {
		switch r.GitStatus {
		case string(domain.GitStatusNeedsInit):
			foundNeedsInit = true
		case string(domain.GitStatusReady):
			foundReady = true
		}
	}
	if !foundNeedsInit {
		t.Fatalf("expected a needs_init child")
	}
	if !foundReady {
		t.Fatalf("expected a ready child")
	}
}

func TestManager_AddWorkspaceAcceptsChildWithoutOriginAsNeedsInit(t *testing.T) {
	configureCommitter(t)
	ctx := context.Background()
	m := newManager(t)
	parent := t.TempDir()
	gitRepoWithCommitNoOrigin(t, filepath.Join(parent, "api"))
	gitRepoWithCommit(t, filepath.Join(parent, "ready"))

	proj, err := m.Add(ctx, project.AddInput{Path: parent, ProjectID: ptr("ws"), AsWorkspace: true})
	if err != nil {
		t.Fatalf("Add workspace with originless child: %v", err)
	}
	if len(proj.WorkspaceRepos) != 2 {
		t.Fatalf("expected 2 child repos, got %d", len(proj.WorkspaceRepos))
	}
	var needsInitRepo *project.WorkspaceRepo
	for i := range proj.WorkspaceRepos {
		if proj.WorkspaceRepos[i].GitStatus == string(domain.GitStatusNeedsInit) {
			needsInitRepo = &proj.WorkspaceRepos[i]
			break
		}
	}
	if needsInitRepo == nil {
		t.Fatalf("expected a needs_init child")
		return
	}
	if needsInitRepo.Repo != "" {
		t.Fatalf("Repo = %q, want empty", needsInitRepo.Repo)
	}
}

// TestManager_AddWorkspaceAdoptsExistingParent verifies that when the parent is
// already a git repo, Add commits only .gitignore changes, preserves the prior
// commit history, and registers the children.
func TestManager_AddWorkspaceAdoptsExistingParent(t *testing.T) {
	configureCommitter(t)
	ctx := context.Background()
	m := newManager(t)

	parent := t.TempDir()
	// Parent is an existing repo with one commit and a pre-existing .gitignore.
	gitRepoWithCommit(t, parent)
	if err := os.WriteFile(filepath.Join(parent, ".gitignore"), []byte("*.log\n"), 0o644); err != nil {
		t.Fatalf("write .gitignore: %v", err)
	}
	if out, err := exec.Command("git", "-C", parent, "add", ".gitignore").CombinedOutput(); err != nil {
		t.Fatalf("git add .gitignore: %v (%s)", err, out)
	}
	if out, err := exec.Command("git", "-C", parent, "commit", "-m", "add gitignore").CombinedOutput(); err != nil {
		t.Fatalf("git commit .gitignore: %v (%s)", err, out)
	}

	gitRepoWithCommit(t, filepath.Join(parent, "api"))
	gitRepoWithCommit(t, filepath.Join(parent, "backend"))

	proj, err := m.Add(ctx, project.AddInput{Path: parent, ProjectID: ptr("ws2"), AsWorkspace: true})
	if err != nil {
		t.Fatalf("Add workspace: %v", err)
	}
	if proj.Kind != domain.ProjectKindWorkspace {
		t.Fatalf("Kind = %q, want workspace", proj.Kind)
	}
	if len(proj.WorkspaceRepos) != 2 {
		t.Fatalf("WorkspaceRepos = %#v, want 2", proj.WorkspaceRepos)
	}

	// Original .gitignore line must be preserved.
	ignored, err := os.ReadFile(filepath.Join(parent, ".gitignore"))
	if err != nil {
		t.Fatalf("read .gitignore: %v", err)
	}
	if !strings.Contains(string(ignored), "*.log") {
		t.Fatalf(".gitignore lost original line; got:\n%s", ignored)
	}
	for _, want := range []string{"/api/", "/backend/"} {
		if !strings.Contains(string(ignored), want) {
			t.Fatalf(".gitignore missing %q:\n%s", want, ignored)
		}
	}

	// Exactly one new commit must have been created, touching only .gitignore.
	logOut, err := exec.Command("git", "-C", parent, "log", "--format=%s").CombinedOutput()
	if err != nil {
		t.Fatalf("git log: %v (%s)", err, logOut)
	}
	lines := strings.Split(strings.TrimSpace(string(logOut)), "\n")
	// Expect: Tallpine workspace commit + "add gitignore" + "initial" = 3 commits.
	if len(lines) != 3 {
		t.Fatalf("expected 3 commits, got %d:\n%s", len(lines), logOut)
	}

	showOut, err := exec.Command("git", "-C", parent, "show", "--name-only", "--format=", "HEAD").CombinedOutput()
	if err != nil {
		t.Fatalf("git show HEAD: %v (%s)", err, showOut)
	}
	files := strings.TrimSpace(string(showOut))
	if files != ".gitignore" {
		t.Fatalf("HEAD touched files other than .gitignore: %q", files)
	}
}

func TestManager_AddWorkspaceAdoptsRemotelessUnbornParent(t *testing.T) {
	configureCommitter(t)
	ctx := context.Background()
	m := newManager(t)

	parent := t.TempDir()
	if out, err := exec.Command("git", "init", "-b", "trunk", parent).CombinedOutput(); err != nil {
		t.Fatalf("git init parent: %v (%s)", err, out)
	}
	gitRepoWithCommit(t, filepath.Join(parent, "api"))

	proj, err := m.Add(ctx, project.AddInput{Path: parent, ProjectID: ptr("local-root"), AsWorkspace: true})
	if err != nil {
		t.Fatalf("Add workspace with remoteless git-init parent: %v", err)
	}
	if proj.Repo != "" {
		t.Fatalf("root Repo = %q, want no remote", proj.Repo)
	}
	resolution, err := gitdefault.New("git", nil).Inspect(ctx, parent)
	if err != nil {
		t.Fatalf("resolve adopted root default: %v", err)
	}
	if resolution.Branch != "trunk" || resolution.Ref != "refs/heads/trunk" || resolution.Remote != "" {
		t.Fatalf("root resolution = %#v, want local trunk", resolution)
	}
}

// TestManager_AddWorkspaceRejectsWorktreeParent verifies that a linked worktree
// of another repository is rejected as a workspace parent.
func TestManager_AddWorkspaceRejectsWorktreeParent(t *testing.T) {
	configureCommitter(t)
	ctx := context.Background()
	m := newManager(t)

	base := t.TempDir()
	mainRepo := filepath.Join(base, "main")
	wtDir := filepath.Join(base, "wt")
	gitRepoWithCommit(t, mainRepo)

	// Create a linked worktree from the main repo.
	if out, err := exec.Command("git", "-C", mainRepo, "worktree", "add", wtDir).CombinedOutput(); err != nil {
		t.Fatalf("git worktree add: %v (%s)", err, out)
	}

	// Put a committed child repo inside the worktree dir.
	gitRepoWithCommit(t, filepath.Join(wtDir, "child"))

	_, err := m.Add(ctx, project.AddInput{Path: wtDir, ProjectID: ptr("wt"), AsWorkspace: true})
	wantCode(t, err, "WORKSPACE_PARENT_IS_WORKTREE")
}

// TestManager_AddWorkspaceAdoptsSeparateGitDirParent verifies that a parent repo
// created with `git init --separate-git-dir=<elsewhere>` (whose .git is a file,
// not a dir) is correctly identified as a standalone repo and NOT rejected as a
// linked worktree. Add with AsWorkspace must succeed and register the child.
func TestManager_AddWorkspaceAdoptsSeparateGitDirParent(t *testing.T) {
	configureCommitter(t)
	ctx := context.Background()
	m := newManager(t)

	base := t.TempDir()
	parent := filepath.Join(base, "parent")
	if err := os.MkdirAll(parent, 0o755); err != nil {
		t.Fatalf("mkdir parent: %v", err)
	}
	// The git directory lives outside the parent tree — this is the
	// separate-git-dir scenario. .git inside parent will be a file.
	separateGitDir := filepath.Join(base, "parent.git")
	if out, err := exec.Command("git", "init", "--separate-git-dir="+separateGitDir, "-b", "main", parent).CombinedOutput(); err != nil {
		t.Fatalf("git init --separate-git-dir: %v (%s)", err, out)
	}
	// Commit a file in the parent so the parent is a valid (non-bare) repo.
	if err := os.WriteFile(filepath.Join(parent, "README.md"), []byte("hello\n"), 0o644); err != nil {
		t.Fatalf("write readme: %v", err)
	}
	if out, err := exec.Command("git", "-C", parent, "add", "README.md").CombinedOutput(); err != nil {
		t.Fatalf("git add: %v (%s)", err, out)
	}
	if out, err := exec.Command("git", "-C", parent, "commit", "-m", "initial").CombinedOutput(); err != nil {
		t.Fatalf("git commit: %v (%s)", err, out)
	}

	// Put a committed child repo inside the parent.
	gitRepoWithCommit(t, filepath.Join(parent, "svc"))

	proj, err := m.Add(ctx, project.AddInput{Path: parent, ProjectID: ptr("sgd"), AsWorkspace: true})
	if err != nil {
		t.Fatalf("Add workspace with separate-git-dir parent: %v", err)
	}
	if proj.Kind != domain.ProjectKindWorkspace {
		t.Fatalf("Kind = %q, want workspace", proj.Kind)
	}
	if len(proj.WorkspaceRepos) != 1 || proj.WorkspaceRepos[0].Name != "svc" {
		t.Fatalf("WorkspaceRepos = %#v, want [{svc}]", proj.WorkspaceRepos)
	}
}

// TestManager_AddWorkspaceAcceptsWorktreeChildAsNeedsInit verifies that a
// child whose .git is a file (linked worktree) is accepted as needs_init.
func TestManager_AddWorkspaceAcceptsWorktreeChildAsNeedsInit(t *testing.T) {
	configureCommitter(t)
	ctx := context.Background()
	m := newManager(t)

	base := t.TempDir()
	parent := filepath.Join(base, "parent")
	if err := os.MkdirAll(parent, 0o755); err != nil {
		t.Fatalf("mkdir parent: %v", err)
	}
	// An external standalone repo used as the source for a worktree child.
	extRepo := filepath.Join(base, "ext")
	gitRepoWithCommit(t, extRepo)

	// child is a linked worktree of extRepo, placed inside parent.
	child := filepath.Join(parent, "child")
	if out, err := exec.Command("git", "-C", extRepo, "worktree", "add", child).CombinedOutput(); err != nil {
		t.Fatalf("git worktree add child: %v (%s)", err, out)
	}
	gitRepoWithCommit(t, filepath.Join(parent, "ready"))

	proj, err := m.Add(ctx, project.AddInput{Path: parent, ProjectID: ptr("wc"), AsWorkspace: true})
	if err != nil {
		t.Fatalf("Add workspace with worktree child: %v", err)
	}
	if len(proj.WorkspaceRepos) != 2 {
		t.Fatalf("expected 2 child repos, got %d", len(proj.WorkspaceRepos))
	}
	var foundNeedsInit bool
	for _, r := range proj.WorkspaceRepos {
		if r.GitStatus == string(domain.GitStatusNeedsInit) {
			foundNeedsInit = true
			break
		}
	}
	if !foundNeedsInit {
		t.Fatalf("expected a needs_init child")
	}
}

// TestManager_AddWorkspaceRejectsReservedChildName verifies that a child repo
// named __root__ is rejected to avoid a PK collision in session_worktrees.
func TestManager_AddWorkspaceRejectsReservedChildName(t *testing.T) {
	configureCommitter(t)
	ctx := context.Background()
	m := newManager(t)

	parent := t.TempDir()
	gitRepoWithCommit(t, filepath.Join(parent, domain.RootWorkspaceRepoName))

	_, err := m.Add(ctx, project.AddInput{Path: parent, ProjectID: ptr("res"), AsWorkspace: true})
	wantCode(t, err, "WORKSPACE_CHILD_RESERVED_NAME")
}

// TestManager_AddWorkspaceNonGitChildWithNestedRepo verifies that a non-git
// child folder containing a nested git repo is retained internally as an asset
// but omitted from the repository list. The child is gitignored in the parent,
// so the nested repo is never staged by git add -A and guardNoGitlinks never
// fires.
func TestManager_AddWorkspaceNonGitChildWithNestedRepo(t *testing.T) {
	configureCommitter(t)
	ctx := context.Background()
	m := newManager(t)

	parent := t.TempDir()
	// One direct committed child repo — valid on its own.
	gitRepoWithCommit(t, filepath.Join(parent, "app"))
	// A non-git child folder containing a nested git repo at depth 2.
	// detectWorkspaceChildren registers packages/ as needs_init; it gets
	// gitignored in the parent, so packages/foo is never staged as a gitlink.
	pkgs := filepath.Join(parent, "packages")
	if err := os.MkdirAll(pkgs, 0o755); err != nil {
		t.Fatalf("mkdir packages: %v", err)
	}
	gitRepoWithCommit(t, filepath.Join(pkgs, "foo"))

	proj, err := m.Add(ctx, project.AddInput{Path: parent, ProjectID: ptr("rbt"), AsWorkspace: true})
	if err != nil {
		t.Fatalf("Add workspace with non-git child: %v", err)
	}
	if len(proj.WorkspaceRepos) != 1 || proj.WorkspaceRepos[0].Name != "app" {
		t.Fatalf("WorkspaceRepos = %#v, want only the direct git repo", proj.WorkspaceRepos)
	}
	got, err := m.Get(ctx, "rbt")
	if err != nil {
		t.Fatalf("Get workspace: %v", err)
	}
	if got.Project == nil || len(got.Project.WorkspaceRepos) != 1 || got.Project.WorkspaceRepos[0].Name != "app" {
		t.Fatalf("Get WorkspaceRepos = %#v, want only the direct git repo", got.Project)
	}

	// Parent git repo and .gitignore must exist (no rollback).
	if _, statErr := os.Lstat(filepath.Join(parent, ".git")); statErr != nil {
		t.Fatalf(".git missing after successful init: %v", statErr)
	}
	if _, statErr := os.Lstat(filepath.Join(parent, ".gitignore")); statErr != nil {
		t.Fatalf(".gitignore missing after successful init: %v", statErr)
	}
}

// TestManager_AddWorkspaceConcurrentSamePath verifies that two goroutines racing
// on the same parent path result in exactly one success and one PATH_ALREADY_REGISTERED
// error. The -race detector will catch any unsynchronised access.
func TestManager_AddWorkspaceConcurrentSamePath(t *testing.T) {
	configureCommitter(t)
	ctx := context.Background()
	m := newManager(t)

	parent := t.TempDir()
	gitRepoWithCommit(t, filepath.Join(parent, "svc"))

	type result struct {
		proj project.Project
		err  error
	}
	results := make([]result, 2)
	var wg sync.WaitGroup
	wg.Add(2)
	for i := range results {
		go func() {
			defer wg.Done()
			p, err := m.Add(ctx, project.AddInput{Path: parent, ProjectID: ptr("con"), AsWorkspace: true})
			results[i] = result{p, err}
		}()
	}
	wg.Wait()

	successes, failures := 0, 0
	for _, r := range results {
		if r.err == nil {
			successes++
		} else {
			failures++
			wantCode(t, r.err, "PATH_ALREADY_REGISTERED")
		}
	}
	if successes != 1 || failures != 1 {
		t.Fatalf("expected 1 success and 1 PATH_ALREADY_REGISTERED; got successes=%d failures=%d (errors: %v %v)",
			successes, failures, results[0].err, results[1].err)
	}
}

// TestManager_AddWorkspaceRejectsBareParent verifies that a bare git repository
// is rejected as a workspace parent before any mutation occurs.
func TestManager_AddWorkspaceRejectsBareParent(t *testing.T) {
	configureCommitter(t)
	ctx := context.Background()
	m := newManager(t)

	base := t.TempDir()
	bareParent := filepath.Join(base, "bare.git")
	if out, err := exec.Command("git", "init", "--bare", bareParent).CombinedOutput(); err != nil {
		t.Fatalf("git init --bare: %v (%s)", err, out)
	}

	// Place a committed child repo inside the bare parent directory.
	gitRepoWithCommit(t, filepath.Join(bareParent, "child"))

	_, err := m.Add(ctx, project.AddInput{Path: bareParent, ProjectID: ptr("bare"), AsWorkspace: true})
	wantCode(t, err, "WORKSPACE_PARENT_BARE")
}
