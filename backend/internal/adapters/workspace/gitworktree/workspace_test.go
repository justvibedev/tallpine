package gitworktree

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
)

func TestCommandArgs(t *testing.T) {
	t.Parallel()

	repo := "/repo"
	path := "/managed/proj/sess"
	branch := "feature/test"

	cases := []struct {
		name string
		got  []string
		want []string
	}{
		{"check ref", checkRefFormatBranchArgs(repo, branch), []string{"-C", repo, "check-ref-format", "--branch", branch}},
		{"rev parse", revParseVerifyArgs(repo, "origin/main"), []string{"-C", repo, "rev-parse", "--verify", "--quiet", "origin/main"}},
		{"add existing", worktreeAddBranchArgs(repo, path, branch, false), []string{"-C", repo, "worktree", "add", path, branch}},
		{"create branch", branchCreateArgs(repo, branch, "origin/main"), []string{"-C", repo, "branch", branch, "origin/main"}},
		// --force is git's documented override for a registration whose directory
		// is gone, and is passed exactly once: `-f -f` would also override an
		// operator's `git worktree lock`.
		{"add existing forced", worktreeAddBranchArgs(repo, path, branch, true), []string{"-C", repo, "worktree", "add", "--force", path, branch}},
		// No --force: a dirty worktree must cause `git worktree remove` to fail so
		// the post-prune safety check surfaces the refusal instead of deleting
		// uncommitted agent work (review item RA).
		{"remove", worktreeRemoveArgs(repo, path), []string{"-C", repo, "worktree", "remove", path}},
		{"prune", worktreePruneArgs(repo), []string{"-C", repo, "worktree", "prune"}},
		{"list", worktreeListPorcelainArgs(repo), []string{"-C", repo, "worktree", "list", "--porcelain"}},
		{"status", statusPorcelainArgs(path), []string{"-C", path, "status", "--porcelain", "--untracked-files=all"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if !reflect.DeepEqual(tc.got, tc.want) {
				t.Fatalf("args = %#v, want %#v", tc.got, tc.want)
			}
		})
	}
}

func TestConfiguredBaseRefCandidates(t *testing.T) {
	t.Parallel()

	got := configuredBaseRefCandidates("main")
	want := []string{"origin/main", "refs/heads/main"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("candidates = %#v, want %#v", got, want)
	}

	got = configuredBaseRefCandidates("upstream/main")
	want = []string{"upstream/main"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("qualified candidates = %#v, want %#v", got, want)
	}
}

func TestParseWorktreePorcelain(t *testing.T) {
	t.Parallel()

	input := strings.Join([]string{
		"worktree /repo",
		"HEAD abc123",
		"branch refs/heads/main",
		"",
		"worktree /managed/proj/sess1",
		"HEAD def456",
		"branch refs/heads/feature/test",
		"",
		"worktree /managed/proj/sess2",
		"HEAD 789abc",
		"detached",
		"",
		"worktree /bare",
		"bare",
		"",
	}, "\n")

	recs, err := parseWorktreePorcelain(input)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(recs) != 4 {
		t.Fatalf("len = %d, want 4: %#v", len(recs), recs)
	}
	if recs[1].Path != "/managed/proj/sess1" || recs[1].Branch != "feature/test" {
		t.Fatalf("normal record = %#v", recs[1])
	}
	if !recs[2].Detached || recs[2].Branch != "" {
		t.Fatalf("detached record = %#v", recs[2])
	}
	if !recs[3].Bare {
		t.Fatalf("bare record = %#v", recs[3])
	}
}

func TestManagedPathSafety(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	ws, err := New(Options{ManagedRoot: root, RepoResolver: StaticRepoResolver{"proj": root}})
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	path, err := ws.managedPath(ports.WorkspaceConfig{ProjectID: "proj", SessionID: "sess"})
	if err != nil {
		t.Fatalf("managed path: %v", err)
	}
	if want := filepath.Join(ws.managedRoot, "proj", "sess"); path != want {
		t.Fatalf("path = %q, want %q", path, want)
	}
	if _, err := ws.validateManagedPath(filepath.Join(root, "..", "outside")); !errors.Is(err, ErrUnsafePath) {
		t.Fatalf("outside error = %v, want ErrUnsafePath", err)
	}
	if _, err := ws.validateManagedPath("relative/path"); !errors.Is(err, ErrUnsafePath) {
		t.Fatalf("relative error = %v, want ErrUnsafePath", err)
	}
}

func TestOrchestratorManagedPath(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	ws, err := New(Options{ManagedRoot: root, RepoResolver: StaticRepoResolver{"proj": root}})
	if err != nil {
		t.Fatalf("new: %v", err)
	}

	t.Run("explicit prefix", func(t *testing.T) {
		cfg := ports.WorkspaceConfig{
			ProjectID:     "proj",
			SessionID:     "proj-1",
			Kind:          domain.KindOrchestrator,
			SessionPrefix: "tallpine-agents",
		}
		path, err := ws.managedPath(cfg)
		if err != nil {
			t.Fatalf("managed path: %v", err)
		}
		want := filepath.Join(ws.managedRoot, "proj", "orchestrator", "tallpine-agents-orchestrator")
		if path != want {
			t.Fatalf("path = %q, want %q", path, want)
		}
	})

	t.Run("prefix derived from project id", func(t *testing.T) {
		cfg := ports.WorkspaceConfig{
			ProjectID: "longprojectid123",
			SessionID: "longprojectid123-1",
			Kind:      domain.KindOrchestrator,
		}
		path, err := ws.managedPath(cfg)
		if err != nil {
			t.Fatalf("managed path: %v", err)
		}
		want := filepath.Join(ws.managedRoot, "longprojectid123", "orchestrator", "longprojecti-orchestrator")
		if path != want {
			t.Fatalf("path = %q, want %q", path, want)
		}
	})

	t.Run("short project id used as prefix", func(t *testing.T) {
		cfg := ports.WorkspaceConfig{
			ProjectID: "proj",
			SessionID: "proj-1",
			Kind:      domain.KindOrchestrator,
		}
		path, err := ws.managedPath(cfg)
		if err != nil {
			t.Fatalf("managed path: %v", err)
		}
		want := filepath.Join(ws.managedRoot, "proj", "orchestrator", "proj-orchestrator")
		if path != want {
			t.Fatalf("path = %q, want %q", path, want)
		}
	})
}

func TestDestroyRefusesStillRegisteredPathAndPreservesDirectory(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	repo := t.TempDir()
	ws, err := New(Options{ManagedRoot: root, RepoResolver: StaticRepoResolver{"proj": repo}})
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	path := filepath.Join(ws.managedRoot, "proj", "sess")
	if err := mkdirFile(path, "keep.txt"); err != nil {
		t.Fatalf("seed path: %v", err)
	}
	var removeArgs []string
	ws.run = func(_ context.Context, _ string, args ...string) ([]byte, error) {
		joined := strings.Join(args, " ")
		switch {
		case strings.Contains(joined, "worktree remove"):
			removeArgs = append([]string{}, args...)
			return []byte("locked"), errors.New("remove failed")
		case strings.Contains(joined, "worktree prune"):
			return nil, nil
		case strings.Contains(joined, "worktree list --porcelain"):
			return []byte("worktree " + path + "\nbranch refs/heads/feature/one\n"), nil
		default:
			return nil, nil
		}
	}
	err = ws.Destroy(context.Background(), ports.WorkspaceInfo{Path: path, ProjectID: "proj", SessionID: "sess", Branch: "feature/one"})
	if err == nil || !strings.Contains(err.Error(), "still registered") {
		t.Fatalf("destroy error = %v", err)
	}
	// The stub reports a clean `git status`, so the refusal must NOT be typed as
	// a dirty workspace — Kill/Cleanup would otherwise silently skip a refusal
	// that has a different cause (e.g. a locked worktree).
	if errors.Is(err, ports.ErrWorkspaceDirty) {
		t.Fatalf("destroy error = %v, want non-dirty refusal for clean status", err)
	}
	if _, statErr := os.Stat(filepath.Join(path, "keep.txt")); statErr != nil {
		t.Fatalf("expected directory to be preserved: %v", statErr)
	}
	// Belt-and-braces: --force must NEVER be passed to `git worktree remove` from
	// Destroy. If it ever is, dirty worktrees would be deleted instead of routed
	// to Skipped by the Session Manager's Cleanup (review item RA).
	for _, a := range removeArgs {
		if a == "--force" || a == "-f" {
			t.Fatalf("git worktree remove was called with %q; --force must never be passed", a)
		}
	}
}

// TestDestroyClassifiesDirtyWorktree covers the typed dirty refusal: when
// `git worktree remove` fails, the path stays registered, and `git status`
// reports uncommitted work, Destroy must wrap ports.ErrWorkspaceDirty so the
// Session Manager can preserve the workspace (Kill freed=false, Cleanup
// skipped-with-reason) instead of surfacing an opaque 500.
func TestDestroyClassifiesDirtyWorktree(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	repo := t.TempDir()
	ws, err := New(Options{ManagedRoot: root, RepoResolver: StaticRepoResolver{"proj": repo}})
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	path := filepath.Join(ws.managedRoot, "proj", "sess")
	if err := mkdirFile(path, "keep.txt"); err != nil {
		t.Fatalf("seed path: %v", err)
	}
	ws.run = func(_ context.Context, _ string, args ...string) ([]byte, error) {
		joined := strings.Join(args, " ")
		switch {
		case strings.Contains(joined, "worktree remove"):
			return []byte("contains modified or untracked files"), errors.New("remove failed")
		case strings.Contains(joined, "worktree prune"):
			return nil, nil
		case strings.Contains(joined, "worktree list --porcelain"):
			return []byte("worktree " + path + "\nbranch refs/heads/feature/one\n"), nil
		case strings.Contains(joined, "status --porcelain"):
			return []byte("?? keep.txt\n"), nil
		default:
			return nil, nil
		}
	}
	err = ws.Destroy(context.Background(), ports.WorkspaceInfo{Path: path, ProjectID: "proj", SessionID: "sess", Branch: "feature/one"})
	if !errors.Is(err, ports.ErrWorkspaceDirty) {
		t.Fatalf("destroy error = %v, want ports.ErrWorkspaceDirty", err)
	}
	if _, statErr := os.Stat(filepath.Join(path, "keep.txt")); statErr != nil {
		t.Fatalf("expected dirty worktree to be preserved: %v", statErr)
	}
}

func TestStashUncommittedClassifiesMissingManagedPathAsStale(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	repo := t.TempDir()
	ws, err := New(Options{ManagedRoot: root, RepoResolver: StaticRepoResolver{"proj": repo}})
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	path := filepath.Join(ws.managedRoot, "proj", "sess")

	_, err = ws.StashUncommitted(context.Background(), ports.WorkspaceInfo{Path: path, ProjectID: "proj", SessionID: "sess", Branch: "feature/one"})
	if !errors.Is(err, ports.ErrWorkspaceStale) {
		t.Fatalf("stash error = %v, want ports.ErrWorkspaceStale", err)
	}
}

func TestStashUncommittedClassifiesUnregisteredManagedPathAsStale(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	repo := t.TempDir()
	ws, err := New(Options{ManagedRoot: root, RepoResolver: StaticRepoResolver{"proj": repo}})
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	path := filepath.Join(ws.managedRoot, "proj", "sess")
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatalf("seed path: %v", err)
	}
	ws.run = func(_ context.Context, _ string, args ...string) ([]byte, error) {
		if strings.Contains(strings.Join(args, " "), "worktree list --porcelain") {
			return []byte("worktree " + repo + "\nbranch refs/heads/main\n"), nil
		}
		return nil, nil
	}

	_, err = ws.StashUncommitted(context.Background(), ports.WorkspaceInfo{Path: path, ProjectID: "proj", SessionID: "sess", Branch: "feature/one"})
	if !errors.Is(err, ports.ErrWorkspaceStale) {
		t.Fatalf("stash error = %v, want ports.ErrWorkspaceStale", err)
	}
}

func TestStashUncommittedClassifiesNotGitRepositoryAsStale(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	repo := t.TempDir()
	ws, err := New(Options{ManagedRoot: root, RepoResolver: StaticRepoResolver{"proj": repo}})
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	path := filepath.Join(ws.managedRoot, "proj", "sess")
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatalf("seed path: %v", err)
	}
	ws.run = func(_ context.Context, binary string, args ...string) ([]byte, error) {
		joined := strings.Join(args, " ")
		switch {
		case strings.Contains(joined, "worktree list --porcelain"):
			return []byte("worktree " + path + "\nbranch refs/heads/feature/one\n"), nil
		case strings.Contains(joined, "status --porcelain"):
			return nil, commandError{args: append([]string{binary}, args...), output: "fatal: not a git repository", err: errors.New("exit status 128")}
		default:
			return nil, nil
		}
	}

	_, err = ws.StashUncommitted(context.Background(), ports.WorkspaceInfo{Path: path, ProjectID: "proj", SessionID: "sess", Branch: "feature/one"})
	if !errors.Is(err, ports.ErrWorkspaceStale) {
		t.Fatalf("stash error = %v, want ports.ErrWorkspaceStale", err)
	}
}

func TestStashUncommittedOutsideManagedPathIsUnsafeNotStale(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	repo := t.TempDir()
	outside := t.TempDir()
	ws, err := New(Options{ManagedRoot: root, RepoResolver: StaticRepoResolver{"proj": repo}})
	if err != nil {
		t.Fatalf("new: %v", err)
	}

	_, err = ws.StashUncommitted(context.Background(), ports.WorkspaceInfo{Path: outside, ProjectID: "proj", SessionID: "sess", Branch: "feature/one"})
	if !errors.Is(err, ErrUnsafePath) {
		t.Fatalf("stash error = %v, want ErrUnsafePath", err)
	}
	if errors.Is(err, ports.ErrWorkspaceStale) {
		t.Fatalf("outside managed path must not be classified stale: %v", err)
	}
}

// TestAddWorktreeRefusesBranchCheckedOutElsewhere covers Bug 3 (a): if the
// requested branch is already checked out in another worktree of the same repo,
// Create must surface ports.ErrWorkspaceBranchCheckedOutElsewhere so the HTTP
// layer can render a typed 409 instead of leaking raw git stderr through a 500.
func TestAddWorktreeRefusesBranchCheckedOutElsewhere(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	repo := t.TempDir()
	ws, err := New(Options{ManagedRoot: root, RepoResolver: StaticRepoResolver{"proj": repo}})
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	otherPath := filepath.Join(root, "proj", "other")
	ws.run = func(_ context.Context, _ string, args ...string) ([]byte, error) {
		joined := strings.Join(args, " ")
		switch {
		case strings.Contains(joined, "check-ref-format"):
			return nil, nil
		case strings.Contains(joined, "worktree list --porcelain"):
			return []byte("worktree " + otherPath + "\nbranch refs/heads/feature/x\n"), nil
		case strings.Contains(joined, "rev-parse"):
			return []byte("commit"), nil
		default:
			t.Fatalf("unexpected git invocation: %v", args)
			return nil, nil
		}
	}
	_, err = ws.Create(context.Background(), ports.WorkspaceConfig{ProjectID: "proj", SessionID: "sess", Branch: "feature/x"})
	if !errors.Is(err, ports.ErrWorkspaceBranchCheckedOutElsewhere) {
		t.Fatalf("err = %v, want ports.ErrWorkspaceBranchCheckedOutElsewhere", err)
	}
	if !strings.Contains(err.Error(), strconv.Quote(otherPath)) {
		t.Fatalf("err = %v, want message to include conflicting path %q", err, otherPath)
	}
}

// TestCreateRejectsInvalidBranchName covers the residual of #152 Bug 3: a branch
// name rejected by `git check-ref-format` must surface
// ports.ErrWorkspaceBranchInvalid so the HTTP layer renders a typed 400 instead
// of leaking raw git stderr through a 500.
func TestCreateRejectsInvalidBranchName(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	repo := t.TempDir()
	ws, err := New(Options{ManagedRoot: root, RepoResolver: StaticRepoResolver{"proj": repo}})
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	ws.run = func(_ context.Context, _ string, args ...string) ([]byte, error) {
		joined := strings.Join(args, " ")
		if strings.Contains(joined, "check-ref-format") {
			return nil, errors.New("fatal: 'bad branch!!' is not a valid branch name")
		}
		t.Fatalf("no git beyond check-ref-format should run for an invalid branch: %v", args)
		return nil, nil
	}
	_, err = ws.Create(context.Background(), ports.WorkspaceConfig{ProjectID: "proj", SessionID: "sess", Branch: "bad branch!!"})
	if !errors.Is(err, ports.ErrWorkspaceBranchInvalid) {
		t.Fatalf("err = %v, want ports.ErrWorkspaceBranchInvalid", err)
	}
	if !strings.Contains(err.Error(), "bad branch!!") {
		t.Fatalf("err = %v, want message to include the rejected branch name", err)
	}
}

// TestAddWorktreeReportsBranchNotFetched covers Bug 3 (b): if no local head,
// no origin remote-tracking branch, no default branch ref, and no tag of the
// same name is reachable, Create must surface ports.ErrWorkspaceBranchNotFetched
// so the HTTP layer can render a typed 400 with a `git fetch` suggestion.
func TestAddWorktreeReportsBranchNotFetched(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	repo := t.TempDir()
	ws, err := New(Options{ManagedRoot: root, RepoResolver: StaticRepoResolver{"proj": repo}})
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	// Build a real exit-1 error so refExists treats every probe as "absent".
	exitOne := exitStatusOne(t)
	ws.run = func(_ context.Context, _ string, args ...string) ([]byte, error) {
		joined := strings.Join(args, " ")
		switch {
		case strings.Contains(joined, "check-ref-format"):
			return nil, nil
		case strings.Contains(joined, "worktree list --porcelain"):
			return nil, nil
		case strings.Contains(joined, "rev-parse"):
			return nil, commandError{args: args, err: exitOne}
		default:
			t.Fatalf("unexpected git invocation: %v", args)
			return nil, nil
		}
	}
	_, err = ws.Create(context.Background(), ports.WorkspaceConfig{
		ProjectID: "proj", SessionID: "sess", Branch: "feature/missing", BaseBranch: "main",
	})
	if !errors.Is(err, ports.ErrWorkspaceBranchNotFetched) {
		t.Fatalf("err = %v, want ports.ErrWorkspaceBranchNotFetched", err)
	}
}

func TestResolveWorktreeRefsInfersRepoDefaultBranchWhenUnset(t *testing.T) {
	t.Parallel()

	ws, err := New(Options{ManagedRoot: t.TempDir(), RepoResolver: StaticRepoResolver{"proj": t.TempDir()}})
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	exitOne := exitStatusOne(t)
	ws.run = func(_ context.Context, _ string, args ...string) ([]byte, error) {
		joined := strings.Join(args, " ")
		switch {
		case strings.HasSuffix(joined, " remote"):
			return []byte("origin\n"), nil
		case strings.Contains(joined, "config --get checkout.defaultRemote"):
			return nil, commandError{args: args, err: exitOne}
		case strings.Contains(joined, "ls-remote --symref -- origin HEAD"):
			return []byte("ref: refs/heads/master\tHEAD\nabc123\tHEAD\n"), nil
		case strings.Contains(joined, "check-ref-format --branch master"):
			return nil, nil
		case strings.Contains(joined, " fetch "):
			return nil, nil
		case strings.Contains(joined, "symbolic-ref refs/remotes/origin/HEAD refs/remotes/origin/master"):
			return nil, nil
		case strings.Contains(joined, "refs/remotes/origin/master"):
			return []byte("sha\n"), nil
		case strings.Contains(joined, "rev-parse --verify"):
			return nil, commandError{args: args, err: exitOne}
		default:
			return nil, nil
		}
	}
	refs, err := ws.resolveWorktreeRefs(context.Background(), context.Background(), "/repo/child", "tp/work", "")
	if err != nil {
		t.Fatalf("resolveWorktreeRefs err = %v", err)
	}
	if refs.seedRef != "refs/remotes/origin/master" || refs.baseRef != "refs/remotes/origin/master" {
		t.Fatalf("refs = %#v, want child default for both seed and base", refs)
	}
}

func mkdirFile(dir, name string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, name), []byte("data"), 0o644)
}

func exitStatusOne(t *testing.T) error {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=TestGitWorktreeExitStatusOneHelper")
	cmd.Env = append(os.Environ(), "GO_WANT_GITWORKTREE_EXIT_STATUS_ONE=1")
	err := cmd.Run()
	if err == nil {
		t.Fatal("expected exit error")
	}
	return err
}

func TestGitWorktreeExitStatusOneHelper(t *testing.T) {
	t.Parallel()

	if os.Getenv("GO_WANT_GITWORKTREE_EXIT_STATUS_ONE") != "1" {
		return
	}
	os.Exit(1)
}
