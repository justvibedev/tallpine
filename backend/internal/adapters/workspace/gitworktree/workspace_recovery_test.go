package gitworktree

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
)

func TestCreateReusesRegisteredWorktreeAtExpectedPath(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	repo := t.TempDir()
	ws, err := New(Options{ManagedRoot: root, RepoResolver: StaticRepoResolver{"proj": repo}})
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	path := filepath.Join(ws.managedRoot, "proj", "orchestrator", "proj-orchestrator")
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatalf("create registered worktree path: %v", err)
	}
	cfg := ports.WorkspaceConfig{
		ProjectID:     "proj",
		SessionID:     "proj-1",
		Kind:          domain.KindOrchestrator,
		SessionPrefix: "proj",
		Branch:        "tp/proj-orchestrator",
		BaseBranch:    "main",

		RefreshOrchestrator: true,
	}
	var merged atomic.Bool
	ws.run = func(_ context.Context, _ string, args ...string) ([]byte, error) {
		joined := strings.Join(args, " ")
		switch {
		case strings.Contains(joined, "check-ref-format"):
			return nil, nil
		case strings.Contains(joined, "worktree list --porcelain"):
			return []byte("worktree " + path + "\nbranch refs/heads/tp/proj-orchestrator\n"), nil
		case strings.Contains(joined, "rev-parse --verify --quiet"):
			return []byte("sha\n"), nil
		// B190: a reused orchestrator worktree is fast-forwarded when clean.
		case strings.Contains(joined, "fetch origin +refs/heads/main:refs/remotes/origin/main"):
			return nil, nil
		case strings.Contains(joined, "status --porcelain"):
			return nil, nil
		case strings.Contains(joined, "rev-list --count refs/remotes/origin/main..HEAD"):
			return []byte("0\n"), nil
		case strings.Contains(joined, "merge --ff-only --quiet refs/remotes/origin/main"):
			merged.Store(true)
			return nil, nil
		default:
			t.Errorf("unexpected git invocation: %v", args)
			return nil, errors.New("unexpected git invocation")
		}
	}

	info, err := ws.Create(context.Background(), cfg)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if info.Path != path || info.Branch != "tp/proj-orchestrator" {
		t.Fatalf("info = %#v, want path %q branch tp/proj-orchestrator", info, path)
	}
	if !merged.Load() {
		t.Fatal("reused clean orchestrator worktree was not fast-forwarded")
	}
}

// TestCreateRecreatesMissingRegisteredWorktreeWithForce covers Fix 3
// (issue #2775): a registration can survive in `git worktree list` after its
// directory is gone (a prior daemon or an out-of-band `rm -rf`). Create must
// not hand that dead path to the runtime; it must materialize a fresh worktree
// at the same path via `worktree add --force`, git's own override for a
// missing-but-registered path, without first removing or pruning anything.
func TestCreateRecreatesMissingRegisteredWorktreeWithForce(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	repo := t.TempDir()
	ws, err := New(Options{ManagedRoot: root, RepoResolver: StaticRepoResolver{"proj": repo}})
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	// Deliberately not created on disk: the registration is stale.
	path := filepath.Join(ws.managedRoot, "proj", "orchestrator", "proj-orchestrator")
	cfg := ports.WorkspaceConfig{
		ProjectID:     "proj",
		SessionID:     "proj-1",
		Kind:          domain.KindOrchestrator,
		SessionPrefix: "proj",
		Branch:        "tp/proj-orchestrator",
		BaseBranch:    "main",
	}

	// The stale registration is never cleared, so it stays in every listing:
	// `worktree add --force` re-registers the path itself.
	var calls []string
	ws.run = func(_ context.Context, _ string, args ...string) ([]byte, error) {
		joined := strings.Join(args, " ")
		calls = append(calls, joined)
		switch {
		case strings.Contains(joined, "check-ref-format"):
			return nil, nil
		case strings.Contains(joined, "worktree list --porcelain"):
			return []byte("worktree " + path + "\nbranch refs/heads/tp/proj-orchestrator\n"), nil
		case strings.Contains(joined, "rev-parse --verify --quiet refs/heads/tp/proj-orchestrator"):
			return nil, nil
		case strings.Contains(joined, "rev-parse --verify --quiet"):
			return []byte("sha\n"), nil
		case strings.Contains(joined, "worktree add --force "+path+" tp/proj-orchestrator"):
			return nil, nil
		default:
			t.Fatalf("unexpected git invocation: %v", args)
			return nil, nil
		}
	}

	info, err := ws.Create(context.Background(), cfg)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if info.Path != path || info.Branch != cfg.Branch {
		t.Fatalf("info = %#v, want path %q branch %q", info, path, cfg.Branch)
	}
	got := strings.Join(calls, "\n")
	if !strings.Contains(got, "worktree add --force "+path+" "+cfg.Branch) {
		t.Fatalf("Create did not recreate the missing worktree with --force:\n%s", got)
	}
	assertNoDestructiveRegistrationCleanup(t, "Create", got)
}

// assertNoDestructiveRegistrationCleanup pins the two cleanup mechanisms
// stale-registration recovery must not use (PR #3098 review, illegalcall):
// the repo-wide `git worktree prune`, which also drops sibling sessions'
// registrations, and `git worktree remove --force`, which is check-then-delete
// against an earlier os.Stat and deletes a live worktree, uncommitted agent work
// included, if the directory reappears in between.
func assertNoDestructiveRegistrationCleanup(t *testing.T, op, calls string) {
	t.Helper()
	if strings.Contains(calls, "worktree prune") {
		t.Fatalf("%s used repo-wide worktree prune to recover a stale registration:\n%s", op, calls)
	}
	if strings.Contains(calls, "worktree remove") {
		t.Fatalf("%s used worktree remove to recover a stale registration:\n%s", op, calls)
	}
}

// TestRestoreRecreatesMissingRegisteredWorktreeWithForce is the Restore
// counterpart: session_manager.RestoreAll relies on workspace.Restore to
// re-materialize a worktree whose directory disappeared, but Restore only
// exercised that path when the git registration was ALSO gone. The observed
// #2775 case (session tallpine-78) had a registration and DB row
// that survived a directory deletion, so Restore returned a handle to a
// missing directory and the tmux launch command's `cd <path> || exit` guard
// exited instantly with no diagnostic.
func TestRestoreRecreatesMissingRegisteredWorktreeWithForce(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	repo := t.TempDir()
	ws, err := New(Options{ManagedRoot: root, RepoResolver: StaticRepoResolver{"proj": repo}})
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	path := filepath.Join(ws.managedRoot, "proj", "orchestrator", "proj-orchestrator")
	cfg := ports.WorkspaceConfig{
		ProjectID:     "proj",
		SessionID:     "proj-1",
		Kind:          domain.KindOrchestrator,
		SessionPrefix: "proj",
		Branch:        "tp/proj-orchestrator",
		BaseBranch:    "main",
		Path:          path,
	}

	var calls []string
	ws.run = func(_ context.Context, _ string, args ...string) ([]byte, error) {
		joined := strings.Join(args, " ")
		calls = append(calls, joined)
		switch {
		case strings.Contains(joined, "check-ref-format"):
			return nil, nil
		case strings.Contains(joined, "worktree list --porcelain"):
			return []byte("worktree " + path + "\nbranch refs/heads/tp/proj-orchestrator\n"), nil
		case strings.Contains(joined, "rev-parse --verify --quiet refs/heads/tp/proj-orchestrator"):
			return nil, nil
		case strings.Contains(joined, "rev-parse --verify --quiet"):
			return []byte("sha\n"), nil
		case strings.Contains(joined, "worktree add --force "+path+" tp/proj-orchestrator"):
			return nil, nil
		default:
			t.Fatalf("unexpected git invocation: %v", args)
			return nil, nil
		}
	}

	info, err := ws.Restore(context.Background(), cfg)
	if err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if info.Path != path || info.Branch != cfg.Branch {
		t.Fatalf("info = %#v, want path %q branch %q", info, path, cfg.Branch)
	}
	got := strings.Join(calls, "\n")
	if !strings.Contains(got, "worktree add --force "+path+" "+cfg.Branch) {
		t.Fatalf("Restore did not recreate the missing worktree with --force:\n%s", got)
	}
	assertNoDestructiveRegistrationCleanup(t, "Restore", got)
}

// TestRestoreRecreatesOnRegisteredBranchNotCfgBranch is the regression test
// for the real #2775 case: session tallpine-78 had its worktree
// registered on a child branch (tp/tallpine-78/gh-pages-landing),
// not the root branch Tallpine would pass as cfg.Branch. When the directory is
// missing and Restore falls through to recreate the worktree, it must
// recreate it on the registration's OWN branch, not cfg.Branch: otherwise a
// session on a child branch is silently checked out on root instead, which
// looks to the agent like its work vanished.
func TestRestoreRecreatesOnRegisteredBranchNotCfgBranch(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	repo := t.TempDir()
	ws, err := New(Options{ManagedRoot: root, RepoResolver: StaticRepoResolver{"proj": repo}})
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	path := filepath.Join(ws.managedRoot, "proj", "orchestrator", "proj-orchestrator")
	const registeredBranch = "tp/proj-orchestrator/gh-pages-landing"
	// cfg.Branch deliberately differs from the stale registration's branch
	// (and is not a prefix of it, so a substring match on the recorded git
	// invocations cannot accidentally pass either way), mirroring how Tallpine
	// passes the session's root branch through Restore while the on-disk
	// worktree may have been registered on a child branch.
	cfg := ports.WorkspaceConfig{
		ProjectID:     "proj",
		SessionID:     "proj-1",
		Kind:          domain.KindOrchestrator,
		SessionPrefix: "proj",
		Branch:        "tp/proj-orchestrator/root",
		BaseBranch:    "main",
		Path:          path,
	}

	var calls []string
	ws.run = func(_ context.Context, _ string, args ...string) ([]byte, error) {
		joined := strings.Join(args, " ")
		calls = append(calls, joined)
		switch {
		case strings.Contains(joined, "check-ref-format"):
			return nil, nil
		case strings.Contains(joined, "worktree list --porcelain"):
			return []byte("worktree " + path + "\nbranch refs/heads/" + registeredBranch + "\n"), nil
		case strings.Contains(joined, "rev-parse --verify --quiet refs/heads/"+registeredBranch):
			return nil, nil
		case strings.Contains(joined, "rev-parse --verify --quiet"):
			return []byte("sha\n"), nil
		case strings.Contains(joined, "worktree add --force "+path+" "+registeredBranch):
			return nil, nil
		default:
			t.Fatalf("unexpected git invocation: %v", args)
			return nil, nil
		}
	}

	info, err := ws.Restore(context.Background(), cfg)
	if err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if info.Branch != registeredBranch {
		t.Fatalf("info.Branch = %q, want the registered branch %q (not cfg.Branch %q)", info.Branch, registeredBranch, cfg.Branch)
	}
	got := strings.Join(calls, "\n")
	if strings.Contains(got, "worktree add --force "+path+" "+cfg.Branch) {
		t.Fatalf("Restore recreated the worktree on cfg.Branch instead of the registered branch:\n%s", got)
	}
	if !strings.Contains(got, "worktree add --force "+path+" "+registeredBranch) {
		t.Fatalf("Restore did not recreate the worktree on the registered branch %q:\n%s", registeredBranch, got)
	}
}

// workspaceProjectRepoFake wires the git calls createWorkspaceProjectRepo makes
// for branch "feature/test" based on origin/main. worktreeList is the porcelain
// `worktree list` output the pre-check reads, and addResponses answers the
// `worktree add` invocations (the new branch itself is created by a separate
// `git branch`, which always succeeds here): the first matching key wins, an entry with a nil
// error succeeds. Every recorded call lands in *calls.
func workspaceProjectRepoFake(t *testing.T, ws *Workspace, output, worktreeList string, calls *[]string, addResponses func(joined string, binary string, args []string) ([]byte, error, bool)) {
	t.Helper()
	exitErr := exitStatusOne(t)
	ws.run = func(_ context.Context, binary string, args ...string) ([]byte, error) {
		joined := strings.Join(args, " ")
		*calls = append(*calls, joined)
		if out, err, ok := addResponses(joined, binary, args); ok {
			return out, err
		}
		switch {
		case strings.Contains(joined, "worktree list --porcelain"):
			return []byte(worktreeList), nil
		case strings.Contains(joined, "symbolic-ref --quiet --short refs/remotes/origin/HEAD"):
			return []byte("origin/main\n"), nil
		case strings.Contains(joined, "rev-parse --verify --quiet origin/feature/test"):
			return nil, commandError{args: append([]string{binary}, args...), err: exitErr}
		case strings.Contains(joined, "rev-parse --verify --quiet refs/heads/feature/test"):
			return nil, commandError{args: append([]string{binary}, args...), err: exitErr}
		case strings.Contains(joined, "rev-parse --verify --quiet origin/main"):
			return nil, nil
		case strings.Contains(joined, "rev-parse --verify origin/main"):
			return []byte("abc123\n"), nil
		case strings.HasSuffix(joined, " branch feature/test origin/main"):
			return nil, nil
		default:
			t.Fatalf("unexpected git invocation: %v", args)
			return nil, nil
		}
	}
}

// TestCreateWorkspaceProjectRepoAddsWithForceWhenRegistrationIsStale: the
// ordinary #2775 shape (a registration at the output path whose directory is
// gone) is recognised from the `worktree list` pre-check, so the very first add
// carries git's own `--force` override. Nothing repo-wide (`worktree prune`)
// and nothing destructive (`worktree remove`) is used to clear the registration
// first, so a sibling session's registration cannot be collateral.
func TestCreateWorkspaceProjectRepoAddsWithForceWhenRegistrationIsStale(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	repo := t.TempDir()
	output := filepath.Join(root, "proj", "orchestrator", "proj-orchestrator", "api")
	ws, err := New(Options{ManagedRoot: root, RepoResolver: StaticRepoResolver{"proj": repo}})
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	// output is registered but was never created on disk: the stale shape.
	worktreeList := "worktree " + repo + "\nbranch refs/heads/main\n\nworktree " + output + "\nbranch refs/heads/stale\n\n"

	var calls []string
	addAttempts := 0
	workspaceProjectRepoFake(t, ws, output, worktreeList, &calls, func(joined, _ string, _ []string) ([]byte, error, bool) {
		if strings.Contains(joined, "worktree add --force "+output+" feature/test") {
			addAttempts++
			return nil, nil, true
		}
		return nil, nil, false
	})

	baseSHA, err := ws.createWorkspaceProjectRepo(context.Background(), workspaceProjectRepo{
		name:       "api",
		repoPath:   repo,
		outputPath: output,
		baseRef:    "origin/main",
	}, "feature/test")
	if err != nil {
		t.Fatalf("createWorkspaceProjectRepo: %v", err)
	}
	if baseSHA != "abc123" {
		t.Fatalf("baseSHA = %q, want abc123", baseSHA)
	}
	if addAttempts != 1 {
		t.Fatalf("add attempts = %d, want 1 (the stale registration is known before the add)", addAttempts)
	}
	assertNoDestructiveRegistrationCleanup(t, "createWorkspaceProjectRepo", strings.Join(calls, "\n"))
}

// TestCreateWorkspaceProjectRepoRecoveryRetriesOnExistingBranchForm covers
// the branch-already-created finding (PR #3098 review, illegalcall). When the
// registration goes stale only AFTER the pre-check, git rejects the plain add,
// but the new branch already exists by then: `git branch` creates it before the
// checkout, exactly as git's own `worktree add -b` does before validating the
// target path.
//
// The recovery must therefore retry on the existing-branch form
// `worktree add --force <path> <branch>`. A `--force -b` retry fails against
// real git with "a branch named 'feature/test' already exists" (exit 255).
func TestCreateWorkspaceProjectRepoRecoveryRetriesOnExistingBranchForm(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	repo := t.TempDir()
	output := filepath.Join(root, "proj", "orchestrator", "proj-orchestrator", "api")
	ws, err := New(Options{ManagedRoot: root, RepoResolver: StaticRepoResolver{"proj": repo}})
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	// The pre-check sees no registration at output, so the first add is plain.
	worktreeList := "worktree " + repo + "\nbranch refs/heads/main\n\n"

	// What refExists sees for a branch that does not exist yet.
	absentErr := exitStatusOne(t)

	var calls []string
	addAttempts := 0
	workspaceProjectRepoFake(t, ws, output, worktreeList, &calls, func(joined, binary string, args []string) ([]byte, error, bool) {
		switch {
		case strings.Contains(joined, "rev-parse --verify --quiet refs/heads/feature/test"):
			return nil, commandError{args: append([]string{binary}, args...), err: absentErr}, true
		case strings.Contains(joined, "worktree add "+output+" feature/test"):
			addAttempts++
			// The registration went stale after the pre-check.
			return nil, commandError{
				args:   append([]string{binary}, args...),
				output: "Preparing worktree (checking out 'feature/test')\nfatal: '" + output + "' is a missing but already registered worktree;\nuse 'add -f' to override, or 'prune' or 'remove' to clear",
				err:    errors.New("exit status 128"),
			}, true
		case strings.Contains(joined, "worktree add --force -b feature/test "+output+" origin/main"):
			addAttempts++
			// The form real git refuses once the branch exists.
			return nil, commandError{
				args:   append([]string{binary}, args...),
				output: "Preparing worktree (new branch 'feature/test')\nfatal: a branch named 'feature/test' already exists",
				err:    errors.New("exit status 255"),
			}, true
		case strings.Contains(joined, "worktree add --force "+output+" feature/test"):
			addAttempts++
			return nil, nil, true
		}
		return nil, nil, false
	})

	baseSHA, err := ws.createWorkspaceProjectRepo(context.Background(), workspaceProjectRepo{
		name:       "api",
		repoPath:   repo,
		outputPath: output,
		baseRef:    "origin/main",
	}, "feature/test")
	if err != nil {
		t.Fatalf("createWorkspaceProjectRepo: %v", err)
	}
	if baseSHA != "abc123" {
		t.Fatalf("baseSHA = %q, want abc123", baseSHA)
	}
	if addAttempts != 2 {
		t.Fatalf("add attempts = %d, want 2", addAttempts)
	}
	got := strings.Join(calls, "\n")
	if !strings.Contains(got, "worktree add --force "+output+" feature/test") {
		t.Fatalf("recovery did not retry on the existing-branch form:\n%s", got)
	}
	if strings.Contains(got, "worktree add --force -b feature/test") {
		t.Fatalf("recovery repeated the -b form, which real git refuses once the branch exists:\n%s", got)
	}
	assertNoDestructiveRegistrationCleanup(t, "createWorkspaceProjectRepo", got)
}

// TestAddNewBranchWorktreeRecoveryFailureReportsBothErrors pins the diagnostics
// on the recovery path. When the retry fails, the original error names the
// condition recovery was FOR ("is a missing but already registered worktree"),
// not why recovery failed. The failure that matters most is a lost race:
// another restore materialized the worktree at path first, so git refuses with
// "already exists" — reporting only the original sends the reader looking for a
// stale registration that is no longer there.
func TestAddNewBranchWorktreeRecoveryFailureReportsBothErrors(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	repo := t.TempDir()
	output := filepath.Join(root, "proj", "orchestrator", "proj-orchestrator", "api")
	ws, err := New(Options{ManagedRoot: root, RepoResolver: StaticRepoResolver{"proj": repo}})
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	// No registration at output, so the first add is plain and the recovery
	// below is reached only because the path went stale after the pre-check.
	worktreeList := "worktree " + repo + "\nbranch refs/heads/main\n\n"

	absentErr := exitStatusOne(t)
	var calls []string
	workspaceProjectRepoFake(t, ws, output, worktreeList, &calls, func(joined, binary string, args []string) ([]byte, error, bool) {
		switch {
		case strings.Contains(joined, "rev-parse --verify --quiet refs/heads/feature/test"):
			return nil, commandError{args: append([]string{binary}, args...), err: absentErr}, true
		case strings.Contains(joined, "worktree add "+output+" feature/test"):
			return nil, commandError{
				args:   append([]string{binary}, args...),
				output: "fatal: '" + output + "' is a missing but already registered worktree;\nuse 'add -f' to override, or 'prune' or 'remove' to clear",
				err:    errors.New("exit status 128"),
			}, true
		case strings.Contains(joined, "worktree add --force "+output+" feature/test"):
			// A concurrent restore won the race and materialized the worktree.
			return nil, commandError{
				args:   append([]string{binary}, args...),
				output: "fatal: '" + output + "' already exists",
				err:    errors.New("exit status 128"),
			}, true
		}
		return nil, nil, false
	})

	_, err = ws.createWorkspaceProjectRepo(context.Background(), workspaceProjectRepo{
		name:       "api",
		repoPath:   repo,
		outputPath: output,
		baseRef:    "origin/main",
	}, "feature/test")
	if err == nil {
		t.Fatal("createWorkspaceProjectRepo: want error when recovery fails, got nil")
	}
	if !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("error does not report why recovery failed:\n%v", err)
	}
	if !strings.Contains(err.Error(), "missing but already registered worktree") {
		t.Fatalf("error dropped the original failure:\n%v", err)
	}
}

func TestRestoreRefusesNonEmptyUnregisteredPath(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	repo := t.TempDir()
	ws, err := New(Options{ManagedRoot: root, RepoResolver: StaticRepoResolver{"proj": repo}})
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	ws.run = func(context.Context, string, ...string) ([]byte, error) {
		return []byte("worktree " + repo + "\nbranch refs/heads/main\n"), nil
	}
	path := filepath.Join(ws.managedRoot, "proj", "sess")
	if err := mkdirFile(path, "keep.txt"); err != nil {
		t.Fatalf("seed path: %v", err)
	}
	_, err = ws.Restore(context.Background(), ports.WorkspaceConfig{ProjectID: "proj", SessionID: "sess", Branch: "feature/one"})
	if err == nil || !strings.Contains(err.Error(), "path exists and is not a registered worktree") {
		t.Fatalf("restore error = %v", err)
	}
}

func TestRestoreWithRepoPathMovesStrayPathAside(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	repo := t.TempDir()
	ws, err := New(Options{ManagedRoot: root, RepoResolver: StaticRepoResolver{"proj": repo}})
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	path := filepath.Join(ws.managedRoot, "proj", "sess", "api")
	if err := mkdirFile(path, "keep.txt"); err != nil {
		t.Fatalf("seed path: %v", err)
	}
	var addPath string
	ws.run = func(_ context.Context, _ string, args ...string) ([]byte, error) {
		joined := strings.Join(args, " ")
		switch {
		case strings.Contains(joined, "worktree list --porcelain"):
			return []byte("worktree " + repo + "\nbranch refs/heads/main\n"), nil
		case strings.Contains(joined, "check-ref-format"):
			return nil, nil
		case strings.Contains(joined, "rev-parse"):
			return []byte("commit"), nil
		case strings.Contains(joined, "worktree add"):
			if len(args) >= 2 {
				addPath = args[len(args)-2]
			}
			if addPath == "" {
				t.Fatalf("could not find worktree add path in args: %v", args)
			}
			return nil, nil
		default:
			t.Fatalf("unexpected git invocation: %v", args)
			return nil, nil
		}
	}

	info, err := ws.Restore(context.Background(), ports.WorkspaceConfig{
		ProjectID:  "proj",
		SessionID:  "proj-1",
		Branch:     "tp/proj-1",
		BaseBranch: "main",
		RepoPath:   repo,
		Path:       path,
	})
	if err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if info.Path != path || addPath != path {
		t.Fatalf("restored path=%q addPath=%q, want %q", info.Path, addPath, path)
	}
	if _, err := os.Stat(filepath.Join(path+".stray", "keep.txt")); err != nil {
		t.Fatalf("stray path was not preserved: %v", err)
	}
	if _, err := os.Stat(filepath.Join(path, "keep.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("original path still has stray file: %v", err)
	}
}
