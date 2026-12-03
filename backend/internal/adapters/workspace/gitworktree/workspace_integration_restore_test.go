package gitworktree

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"tallpine.eu/tallpine/backend/internal/ports"
)

func TestWorkspaceIntegrationRestoreExistingBranchDoesNotResolveDefault(t *testing.T) {
	t.Parallel()

	git := requireGit(t)
	tmp := t.TempDir()
	repo := setupOriginClone(t, git, tmp)
	ws, err := New(Options{
		Binary:       git,
		ManagedRoot:  filepath.Join(tmp, "managed"),
		RepoResolver: StaticRepoResolver{"proj": repo},
	})
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	ctx := context.Background()
	cfg := ports.WorkspaceConfig{ProjectID: "proj", SessionID: "sess", Branch: "feature/resume"}
	created, err := ws.Create(ctx, cfg)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if err := ws.Destroy(ctx, created); err != nil {
		t.Fatalf("destroy: %v", err)
	}

	// Simulate restoring after the repository's authoritative remote metadata
	// became unavailable. The session branch still exists locally, so restore
	// only needs to reattach it and must not attempt automatic default
	// resolution again.
	runGit(t, git, repo, "remote", "remove", "origin")
	runGit(t, git, repo, "checkout", "--detach") // a branch HEAD would now be the fallback default
	_, err = ws.Create(ctx, ports.WorkspaceConfig{ProjectID: "proj", SessionID: "probe", Branch: "feature/new"})
	if !errors.Is(err, ports.ErrWorkspaceDefaultBranchUnresolved) {
		t.Fatalf("Create without remote metadata error = %v, want ErrWorkspaceDefaultBranchUnresolved", err)
	}

	cfg.Path = created.Path
	cfg.BaseRef = created.BaseRef
	restored, err := ws.Restore(ctx, cfg)
	if err != nil {
		t.Fatalf("restore existing session branch: %v", err)
	}
	if restored.Path != created.Path || restored.Branch != created.Branch || restored.BaseRef != created.BaseRef {
		t.Fatalf("restored = %#v, want path %q branch %q base ref %q", restored, created.Path, created.Branch, created.BaseRef)
	}
	if got := gitOutput(t, git, restored.Path, "rev-parse", "--abbrev-ref", "HEAD"); got != created.Branch {
		t.Fatalf("restored branch = %q, want %q", got, created.Branch)
	}
}

func TestWorkspaceIntegrationDestroyRefusesLockedWorktree(t *testing.T) {
	t.Parallel()

	git, _, repo, _, ws := newOriginWorkspace(t)
	ctx := context.Background()
	info, err := ws.Create(ctx, ports.WorkspaceConfig{ProjectID: "proj", SessionID: "sess", Branch: "feature/lock"})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	runGit(t, git, repo, "worktree", "lock", info.Path)

	err = ws.Destroy(ctx, info)
	if !errors.Is(err, ports.ErrWorkspaceLocked) {
		t.Fatalf("destroy locked error = %v, want ports.ErrWorkspaceLocked", err)
	}
	if _, statErr := os.Stat(filepath.Join(info.Path, "README.md")); statErr != nil {
		t.Fatalf("locked worktree was not preserved: %v", statErr)
	}

	runGit(t, git, repo, "worktree", "unlock", info.Path)
	if err := ws.Destroy(ctx, info); err != nil {
		t.Fatalf("destroy after unlock: %v", err)
	}
}

// TestWorkspaceIntegrationDestroyDirtyWorktree proves the two halves of the
// dirty-teardown contract against real git:
//
//  1. A worktree whose only untracked files are covered by a self-ignoring
//     .gitignore (the shape agent adapters install for their hook files) is
//     clean in git's eyes, so Destroy succeeds without --force.
//  2. Real uncommitted work makes Destroy refuse with ports.ErrWorkspaceDirty
//     and preserves the worktree.
func TestWorkspaceIntegrationDestroyDirtyWorktree(t *testing.T) {
	t.Parallel()

	_, _, _, _, ws := newOriginWorkspace(t)
	ctx := context.Background()
	info, err := ws.Create(ctx, ports.WorkspaceConfig{ProjectID: "proj", SessionID: "sess", Branch: "feature/dirty"})
	if err != nil {
		t.Fatalf("create: %v", err)
	}

	// Tallpine-managed hook files behind a self-ignoring .gitignore: invisible to git
	// status, so they must not block teardown.
	hookDir := filepath.Join(info.Path, ".codex")
	if err := os.MkdirAll(hookDir, 0o750); err != nil {
		t.Fatalf("mkdir hook dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(hookDir, "hooks.json"), []byte("{}\n"), 0o600); err != nil {
		t.Fatalf("write hooks.json: %v", err)
	}
	if err := os.WriteFile(filepath.Join(hookDir, ".gitignore"), []byte(".gitignore\nhooks.json\n"), 0o600); err != nil {
		t.Fatalf("write .gitignore: %v", err)
	}

	// Real agent work must keep blocking teardown, typed as ErrWorkspaceDirty.
	wip := filepath.Join(info.Path, "wip.txt")
	if err := os.WriteFile(wip, []byte("uncommitted\n"), 0o600); err != nil {
		t.Fatalf("write wip: %v", err)
	}
	err = ws.Destroy(ctx, info)
	if !errors.Is(err, ports.ErrWorkspaceDirty) {
		t.Fatalf("destroy dirty error = %v, want ports.ErrWorkspaceDirty", err)
	}
	if _, statErr := os.Stat(wip); statErr != nil {
		t.Fatalf("dirty worktree was not preserved: %v", statErr)
	}

	// With the real work gone, only the ignored Tallpine files remain — git considers
	// the worktree clean and Destroy succeeds without --force.
	if err := os.Remove(wip); err != nil {
		t.Fatalf("remove wip: %v", err)
	}
	if err := ws.Destroy(ctx, info); err != nil {
		t.Fatalf("destroy with ignored-only files: %v", err)
	}
	if _, err := os.Stat(info.Path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("path after destroy stat err = %v, want not exist", err)
	}
}

// TestWorkspaceIntegrationRestoreRecreatesSiblingsIndependently is the
// real-git regression test for the sibling-registration-wipe finding on
// pruneIfWorktreeDirMissing (PR #3098 review, illegalcall): two sessions in
// the SAME repo each have their worktree directory deleted out of band (their
// git registrations survive, exactly the #2775 shape). Restoring the first
// must not touch the second's registration.
//
// Verified against real git before the fix: with two worktrees on distinct
// branches both missing their directories, a single `git worktree prune`
// removed BOTH stale registrations at once. So restoring session A pruned
// session B's registration as a side effect, and session B's later Restore
// then found no record and fell back to whatever branch its caller passed
// instead of the branch it was actually on: the exact "recreated on the
// wrong branch" bug recreateBranch exists to prevent, reintroduced for every
// sibling session that never asked to be touched by A's restore.
func TestWorkspaceIntegrationRestoreRecreatesSiblingsIndependently(t *testing.T) {
	t.Parallel()

	_, _, _, _, ws := newOriginWorkspace(t)
	ctx := context.Background()

	infoA, err := ws.Create(ctx, ports.WorkspaceConfig{ProjectID: "proj", SessionID: "sess-a", Branch: "child-a"})
	if err != nil {
		t.Fatalf("create A: %v", err)
	}
	infoB, err := ws.Create(ctx, ports.WorkspaceConfig{ProjectID: "proj", SessionID: "sess-b", Branch: "child-b"})
	if err != nil {
		t.Fatalf("create B: %v", err)
	}

	// Simulate the out-of-band deletion #2775 hit: the directory is gone, the
	// git registration (and, in production, Tallpine's DB row) is not.
	if err := os.RemoveAll(infoA.Path); err != nil {
		t.Fatalf("remove A dir: %v", err)
	}
	if err := os.RemoveAll(infoB.Path); err != nil {
		t.Fatalf("remove B dir: %v", err)
	}

	// cfg.Branch is deliberately wrong for both restores: if either recreates
	// on cfg.Branch instead of its own registration's branch, this test
	// catches it (same shape as TestRestoreRecreatesOnRegisteredBranchNotCfgBranch,
	// but against real git instead of the fake runner, since this bug lives in
	// git's own prune semantics).
	restoredA, err := ws.Restore(ctx, ports.WorkspaceConfig{ProjectID: "proj", SessionID: "sess-a", Branch: "wrong-branch-a", Path: infoA.Path})
	if err != nil {
		t.Fatalf("restore A: %v", err)
	}
	if restoredA.Branch != "child-a" {
		t.Fatalf("restored A branch = %q, want child-a", restoredA.Branch)
	}

	// The finding's assertion: B's registration must have survived A's restore.
	restoredB, err := ws.Restore(ctx, ports.WorkspaceConfig{ProjectID: "proj", SessionID: "sess-b", Branch: "wrong-branch-b", Path: infoB.Path})
	if err != nil {
		t.Fatalf("restore B: %v", err)
	}
	if restoredB.Branch != "child-b" {
		t.Fatalf("restored B branch = %q, want child-b (A's restore must not have wiped B's registration)", restoredB.Branch)
	}

	if err := ws.Destroy(ctx, restoredA); err != nil {
		t.Fatalf("destroy A: %v", err)
	}
	if err := ws.Destroy(ctx, restoredB); err != nil {
		t.Fatalf("destroy B: %v", err)
	}
}

// TestWorkspaceIntegrationRestoreLockedMissingWorktreeIsTypedError is the
// real-git regression test for the locked-worktree finding on
// pruneIfWorktreeDirMissing (PR #3098 review, illegalcall): `git worktree
// prune` deliberately leaves a locked registration in place even when its
// directory is gone, and both `git worktree add` and
// `git worktree remove --force` at that path then fail with an opaque
// "missing but locked worktree" git error. pruneIfWorktreeDirMissing must
// detect the lock itself from the registration and fail with the typed
// ports.ErrWorkspaceLocked before ever calling git to add or remove, rather
// than relaying that opaque failure downstream.
func TestWorkspaceIntegrationRestoreLockedMissingWorktreeIsTypedError(t *testing.T) {
	t.Parallel()

	git, _, repo, _, ws := newOriginWorkspace(t)
	ctx := context.Background()
	info, err := ws.Create(ctx, ports.WorkspaceConfig{ProjectID: "proj", SessionID: "sess-locked", Branch: "child-locked"})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	runGit(t, git, repo, "worktree", "lock", info.Path)
	if err := os.RemoveAll(info.Path); err != nil {
		t.Fatalf("remove dir: %v", err)
	}

	// Wrap the real runner (still executes real git for every call) to catch
	// whether Restore ever attempts `worktree add` at the locked path: it must
	// not, since attempting it is exactly the opaque failure this fix avoids.
	var attemptedAdd bool
	ws.run = func(ctx context.Context, binary string, args ...string) ([]byte, error) {
		joined := strings.Join(args, " ")
		if strings.Contains(joined, "worktree add") && strings.Contains(joined, info.Path) {
			attemptedAdd = true
		}
		return runCommand(ctx, binary, args...)
	}

	_, restoreErr := ws.Restore(ctx, ports.WorkspaceConfig{ProjectID: "proj", SessionID: "sess-locked", Branch: "child-locked", Path: info.Path})
	if !errors.Is(restoreErr, ports.ErrWorkspaceLocked) {
		t.Fatalf("restore locked-missing error = %v, want ports.ErrWorkspaceLocked", restoreErr)
	}
	if attemptedAdd {
		t.Fatal("Restore attempted `git worktree add` at a locked, missing worktree path")
	}

	// Clean up: unlock so TempDir teardown (and, defensively, any leftover
	// registration) does not leave a locked path behind.
	runGit(t, git, repo, "worktree", "unlock", info.Path)
}

// TestWorkspaceIntegrationRestoreDoesNotDestroyWorktreeRecreatedMidRecovery is
// the real-git regression test for the concurrent-restore finding on stale
// registration recovery (PR #3098 review, illegalcall). The "this registration's
// directory is missing" observation and the recovery that acts on it cannot be
// one atomic step, and RestoreWithMode has no per-session restore guard, so a
// second restore of the same session can recreate the worktree in between. The
// earlier fix recovered with `git worktree remove --force <path>`, which in that
// window deletes a live worktree and every uncommitted file in it. Recovery now
// goes through `git worktree add --force`, git's own override for a
// missing-but-registered path, which git refuses outright when the directory
// exists and is non-empty: the losing restore fails loudly and the winner's work
// survives.
//
// The interleaving is forced deterministically rather than raced: the hooked
// runner recreates the worktree and writes an uncommitted sentinel file just
// before the first registration-mutating git command Restore issues, which is
// exactly the window the finding describes.
func TestWorkspaceIntegrationRestoreDoesNotDestroyWorktreeRecreatedMidRecovery(t *testing.T) {
	t.Parallel()

	git, _, repo, _, ws := newOriginWorkspace(t)
	ctx := context.Background()
	info, err := ws.Create(ctx, ports.WorkspaceConfig{ProjectID: "proj", SessionID: "sess", Branch: "child"})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	// The out-of-band deletion #2775 hit: directory gone, registration intact.
	if err := os.RemoveAll(info.Path); err != nil {
		t.Fatalf("remove dir: %v", err)
	}

	sentinel := filepath.Join(info.Path, "AGENT_WORK.txt")
	raced := false
	ws.run = func(ctx context.Context, binary string, args ...string) ([]byte, error) {
		joined := strings.Join(args, " ")
		mutatesRegistration := strings.Contains(joined, "worktree add") ||
			strings.Contains(joined, "worktree remove") ||
			strings.Contains(joined, "worktree prune")
		if !raced && mutatesRegistration {
			raced = true
			// Stand in for the concurrent restore that wins the race: it
			// recreates the worktree at the same path, and its agent
			// immediately has uncommitted work there.
			runGit(t, git, repo, "worktree", "add", "--force", info.Path, "child")
			if err := os.WriteFile(sentinel, []byte("uncommitted agent work\n"), 0o644); err != nil {
				t.Fatalf("write sentinel: %v", err)
			}
		}
		return runCommand(ctx, binary, args...)
	}

	restored, restoreErr := ws.Restore(ctx, ports.WorkspaceConfig{ProjectID: "proj", SessionID: "sess", Branch: "child", Path: info.Path})
	if !raced {
		t.Fatal("Restore issued no registration-mutating git command, so the race window was never forced")
	}
	if _, err := os.Stat(sentinel); err != nil {
		t.Fatalf("uncommitted work in the concurrently recreated worktree did not survive stale-registration recovery: %v", err)
	}
	// Losing the race must not be reported as success for a worktree this
	// restore did not materialize.
	if restoreErr == nil && restored.Path != info.Path {
		t.Fatalf("restored = %#v, want a handle to the live worktree at %q", restored, info.Path)
	}
}

// TestWorkspaceIntegrationAddNewBranchRecoversStaleRegistration is the real-git
// regression test for the branch-already-created finding (PR #3098 review,
// illegalcall): `git worktree add -b <branch> <path> <base>` creates
// refs/heads/<branch> BEFORE it validates <path>, so an attempt that fails on a
// stale registration still leaves the branch behind. Retrying the same `-b`
// form with --force therefore never recovered, it failed with "a branch named
// ... already exists", leaving the stray ref and no worktree.
//
// The fake runner could not catch this: it modelled the failed `-b` invocation
// as side-effect-free, so the `--force -b` retry "succeeded" there while real
// git refused it. This drives real git instead, at the same entry point both
// callers use (force=false against a path git already has a registration for:
// createWorkspaceProjectRepo's shape before its pre-check existed, and
// addWorktree's shape when the registration goes stale after its pre-check).
//
// Verified to fail on the previous commit with
// `fatal: a branch named 'child-new' already exists`.
func TestWorkspaceIntegrationAddNewBranchRecoversStaleRegistration(t *testing.T) {
	t.Parallel()

	git, _, repo, _, ws := newOriginWorkspace(t)
	ctx := context.Background()

	// A registration whose directory is gone: the #2775 shape.
	info, err := ws.Create(ctx, ports.WorkspaceConfig{ProjectID: "proj", SessionID: "sess", Branch: "child-old"})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if err := os.RemoveAll(info.Path); err != nil {
		t.Fatalf("remove dir: %v", err)
	}

	// force=false is what a caller passes when its own pre-check did not see the
	// registration go stale, so this exercises the recovery, not the pre-check.
	if err := ws.addNewBranchWorktree(ctx, repo, "child-new", info.Path, "origin/main", false); err != nil {
		t.Fatalf("addNewBranchWorktree over a stale registration: %v", err)
	}

	if _, err := os.Stat(filepath.Join(info.Path, "README.md")); err != nil {
		t.Fatalf("recovered worktree was not materialized: %v", err)
	}
	out, err := exec.Command(git, "-C", info.Path, "rev-parse", "--abbrev-ref", "HEAD").Output()
	if err != nil {
		t.Fatalf("rev-parse recovered worktree: %v", err)
	}
	if got := strings.TrimSpace(string(out)); got != "child-new" {
		t.Fatalf("recovered worktree branch = %q, want child-new", got)
	}
	// The branch must sit on the requested base, i.e. the retry produced what
	// the `-b` form would have, not some other ref.
	head, err := exec.Command(git, "-C", repo, "rev-parse", "refs/heads/child-new").Output()
	if err != nil {
		t.Fatalf("rev-parse child-new: %v", err)
	}
	base, err := exec.Command(git, "-C", repo, "rev-parse", "origin/main").Output()
	if err != nil {
		t.Fatalf("rev-parse origin/main: %v", err)
	}
	if strings.TrimSpace(string(head)) != strings.TrimSpace(string(base)) {
		t.Fatalf("child-new = %s, want origin/main %s", head, base)
	}
}
