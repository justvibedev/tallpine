package gitworktree

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func requireGit(t *testing.T) string {
	t.Helper()
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git not found")
	}
	return git
}

func setupOriginClone(t *testing.T, git, tmp string) string {
	t.Helper()
	origin := filepath.Join(tmp, "origin.git")
	seed := filepath.Join(tmp, "seed")
	repo := filepath.Join(tmp, "repo")
	run(t, git, "init", "--bare", origin)
	run(t, git, "init", seed)
	runGit(t, git, seed, "config", "core.autocrlf", "false")
	runGit(t, git, seed, "config", "user.email", "tallpine@example.com")
	runGit(t, git, seed, "config", "user.name", "Tallpine Agents")
	if err := os.WriteFile(filepath.Join(seed, "README.md"), []byte("seed\n"), 0o644); err != nil {
		t.Fatalf("write seed: %v", err)
	}
	runGit(t, git, seed, "add", "README.md")
	runGit(t, git, seed, "commit", "-m", "seed")
	runGit(t, git, seed, "branch", "-M", "main")
	runGit(t, git, seed, "remote", "add", "origin", origin)
	runGit(t, git, seed, "push", "-u", "origin", "main")
	runGit(t, git, origin, "symbolic-ref", "HEAD", "refs/heads/main")
	run(t, git, "clone", origin, repo)
	runGit(t, git, repo, "config", "core.autocrlf", "false")
	// A clone does not copy the seed's local identity, and CI runners have no
	// global git identity to fall back on, so commit/commit-tree in this repo's
	// worktrees would fail with "empty ident name". Set it on the clone; worktrees
	// inherit the common dir config.
	runGit(t, git, repo, "config", "user.email", "tallpine@example.com")
	runGit(t, git, repo, "config", "user.name", "Tallpine Agents")
	runGit(t, git, repo, "checkout", "main")
	runGit(t, git, repo, "reset", "--hard", "HEAD")
	return repo
}

func setupOriginCloneOnBranch(t *testing.T, git, tmp, branch string) string {
	t.Helper()
	repo := setupOriginClone(t, git, tmp)
	runGit(t, git, repo, "branch", "-m", "main", branch)
	runGit(t, git, repo, "push", "-u", "origin", branch)
	origin := gitOutput(t, git, repo, "remote", "get-url", "origin")
	runGit(t, git, origin, "symbolic-ref", "HEAD", "refs/heads/"+branch)
	runGit(t, git, repo, "remote", "set-head", "origin", branch)
	return repo
}

func pushRemoteBranchCommit(t *testing.T, git, repo, defaultBranch, branch string) (defaultSHA, branchSHA string) {
	t.Helper()
	defaultSHA = gitOutput(t, git, repo, "rev-parse", "refs/heads/"+defaultBranch)
	runGit(t, git, repo, "switch", "-c", branch)
	if err := os.WriteFile(filepath.Join(repo, "SESSION.md"), []byte("remote session work\n"), 0o644); err != nil {
		t.Fatalf("write session file: %v", err)
	}
	runGit(t, git, repo, "add", "SESSION.md")
	runGit(t, git, repo, "commit", "-m", "session work")
	runGit(t, git, repo, "push", "-u", "origin", branch)
	branchSHA = gitOutput(t, git, repo, "rev-parse", "HEAD")
	runGit(t, git, repo, "switch", defaultBranch)
	runGit(t, git, repo, "branch", "-D", branch)
	return defaultSHA, branchSHA
}

func gitOutput(t *testing.T, git, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command(git, append([]string{"-C", dir}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%s -C %s %s: %v\n%s", git, dir, strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

func runGit(t *testing.T, git, dir string, args ...string) {
	t.Helper()
	run(t, git, append([]string{"-C", dir}, args...)...)
}

func run(t *testing.T, binary string, args ...string) {
	t.Helper()
	cmd := exec.Command(binary, args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%s %s: %v\n%s", binary, strings.Join(args, " "), err, out)
	}
}

// newOriginWorkspace builds the standard fixture most integration tests
// start from: a real git binary, an origin clone registered as project
// "proj", and a Workspace managing worktrees under <tmp>/managed.
func newOriginWorkspace(t *testing.T) (git, tmp, repo, root string, ws *Workspace) {
	t.Helper()
	git = requireGit(t)
	tmp = t.TempDir()
	repo = setupOriginClone(t, git, tmp)
	root = filepath.Join(tmp, "managed")
	ws, err := New(Options{Binary: git, ManagedRoot: root, RepoResolver: StaticRepoResolver{"proj": repo}})
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	return git, tmp, repo, root, ws
}
