package gitworktree

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"tallpine.eu/tallpine/backend/internal/ports"
)

func TestWorkspaceIntegrationWorktreeIncludeSeedsOnlyUntrackedMatches(t *testing.T) {
	t.Parallel()

	git := requireGit(t)
	tmp := t.TempDir()
	repo := setupOriginClone(t, git, filepath.Join(tmp, "root"))
	write := func(rel, body string) {
		t.Helper()
		p := filepath.Join(repo, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(".gitignore", ".env\nnode_modules/\n")
	write("tracked.env", "tracked")
	write(".env", "SECRET=1")
	write("node_modules/pkg/index.js", "module")
	write("other.log", "not listed")
	write("local.config.json", "untracked, not ignored")
	write(".worktreeinclude", ".env\nnode_modules/\ntracked.env\nmissing.txt\n*.nomatch\nlocal.config.json\n")
	runGit(t, git, repo, "add", ".gitignore", "tracked.env")
	runGit(t, git, repo, "commit", "-m", "track")
	runGit(t, git, repo, "push", "origin", "main")
	outside := filepath.Join(tmp, "outside.txt")
	if err := os.WriteFile(outside, []byte("outside"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(repo, "node_modules", "abs-link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../../../outside.txt", filepath.Join(repo, "node_modules", "pkg", "escape")); err != nil {
		t.Fatal(err)
	}

	ws, err := New(Options{Binary: git, ManagedRoot: filepath.Join(tmp, "managed"), RepoResolver: StaticRepoResolver{"proj": repo}})
	if err != nil {
		t.Fatal(err)
	}
	info, err := ws.Create(context.Background(), ports.WorkspaceConfig{ProjectID: "proj", SessionID: "sess", Branch: "tp/include", FreshBranch: true})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(info.Path, ".env")); err != nil || string(got) != "SECRET=1" {
		t.Fatalf(".env = %q, %v", got, err)
	}
	if got, err := os.ReadFile(filepath.Join(info.Path, "node_modules", "pkg", "index.js")); err != nil || string(got) != "module" {
		t.Fatalf("node_modules file = %q, %v", got, err)
	}
	if _, err := os.Lstat(filepath.Join(info.Path, "other.log")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unlisted file copied: %v", err)
	}
	for _, rel := range []string{"node_modules/abs-link", "node_modules/pkg/escape"} {
		if _, err := os.Lstat(filepath.Join(info.Path, filepath.FromSlash(rel))); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("escaping symlink %s was seeded: %v", rel, err)
		}
	}
	if _, err := os.Lstat(filepath.Join(info.Path, "local.config.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("untracked but not ignored file was seeded: %v", err)
	}
	// A tracked file comes from git, not from the manifest copy.
	if got, err := os.ReadFile(filepath.Join(info.Path, "tracked.env")); err != nil || string(got) != "tracked" {
		t.Fatalf("tracked.env = %q, %v", got, err)
	}
	if err := ws.Destroy(context.Background(), info); err != nil {
		t.Fatalf("destroy seeded worktree: %v", err)
	}
}

func TestWorkspaceIntegrationWorktreeIncludeAbsentManifestIsNoop(t *testing.T) {
	t.Parallel()

	git := requireGit(t)
	tmp := t.TempDir()
	repo := setupOriginClone(t, git, filepath.Join(tmp, "root"))
	if err := os.WriteFile(filepath.Join(repo, ".env"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	ws, err := New(Options{Binary: git, ManagedRoot: filepath.Join(tmp, "managed"), RepoResolver: StaticRepoResolver{"proj": repo}})
	if err != nil {
		t.Fatal(err)
	}
	info, err := ws.Create(context.Background(), ports.WorkspaceConfig{ProjectID: "proj", SessionID: "sess", Branch: "tp/none", FreshBranch: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(info.Path, ".env")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf(".env copied without a manifest: %v", err)
	}
}

func TestWorkspaceIntegrationWorktreeIncludeStopsOnCancelledContext(t *testing.T) {
	t.Parallel()

	git := requireGit(t)
	tmp := t.TempDir()
	repo := setupOriginClone(t, git, filepath.Join(tmp, "root"))
	for name, body := range map[string]string{".gitignore": ".env\n", ".env": "x", ".worktreeinclude": ".env\n"} {
		if err := os.WriteFile(filepath.Join(repo, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	ws, err := New(Options{Binary: git, ManagedRoot: filepath.Join(tmp, "managed"), RepoResolver: StaticRepoResolver{"proj": repo}})
	if err != nil {
		t.Fatal(err)
	}
	dest := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := ws.seedWorktreeInclude(ctx, repo, dest, false); !errors.Is(err, context.Canceled) {
		t.Fatalf("seed with cancelled ctx = %v, want context.Canceled", err)
	}
	if _, err := os.Lstat(filepath.Join(dest, ".env")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf(".env copied after cancellation: %v", err)
	}
}

func TestWorkspaceIntegrationWorktreeIncludeNeverOverwritesTrackedWorktreePaths(t *testing.T) {
	t.Parallel()

	git := requireGit(t)
	tmp := t.TempDir()
	repo := setupOriginClone(t, git, filepath.Join(tmp, "root"))
	outside := filepath.Join(tmp, "outside")
	if err := os.Mkdir(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "cfg.txt"), []byte("tracked"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(repo, "linked")); err != nil {
		t.Fatal(err)
	}
	runGit(t, git, repo, "add", "-f", "cfg.txt", "linked")
	runGit(t, git, repo, "commit", "-m", "track on session base")
	runGit(t, git, repo, "push", "origin", "main")
	// Diverge the main checkout: the same paths are now untracked and ignored there.
	runGit(t, git, repo, "reset", "--hard", "HEAD~1")
	if err := os.MkdirAll(filepath.Join(repo, "linked"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		"cfg.txt":          "local",
		"linked/secret":    "local secret",
		".gitignore":       "cfg.txt\nlinked/\n",
		".worktreeinclude": "cfg.txt\nlinked/\n",
	} {
		if err := os.WriteFile(filepath.Join(repo, filepath.FromSlash(name)), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	ws, err := New(Options{Binary: git, ManagedRoot: filepath.Join(tmp, "managed"), RepoResolver: StaticRepoResolver{"proj": repo}})
	if err != nil {
		t.Fatal(err)
	}
	info, err := ws.Create(context.Background(), ports.WorkspaceConfig{ProjectID: "proj", SessionID: "sess", Branch: "tp/diverged", FreshBranch: true})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(info.Path, "cfg.txt")); err != nil || string(got) != "tracked" {
		t.Fatalf("tracked cfg.txt = %q, %v; want untouched", got, err)
	}
	if _, err := os.Lstat(filepath.Join(outside, "secret")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("seed wrote through a tracked symlinked directory: %v", err)
	}
	if err := ws.Destroy(context.Background(), info); err != nil {
		t.Fatalf("destroy: %v", err)
	}
}
