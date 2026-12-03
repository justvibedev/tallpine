package gitworktree

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
)

func TestWorkspaceIntegrationCreateRestoreDestroy(t *testing.T) {
	t.Parallel()

	_, _, _, _, ws := newOriginWorkspace(t)
	ctx := context.Background()
	cfg := ports.WorkspaceConfig{ProjectID: "proj", SessionID: "sess", Branch: "feature/one"}

	info, err := ws.Create(ctx, cfg)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if info.Path != filepath.Join(ws.managedRoot, "proj", "sess") || info.Branch != cfg.Branch || info.SessionID != cfg.SessionID || info.ProjectID != cfg.ProjectID {
		t.Fatalf("info = %#v", info)
	}
	if _, err := os.Stat(filepath.Join(info.Path, "README.md")); err != nil {
		t.Fatalf("created worktree missing seed file: %v", err)
	}

	restored, err := ws.Restore(ctx, cfg)
	if err != nil {
		t.Fatalf("restore registered: %v", err)
	}
	if restored.Path != info.Path || restored.Branch != cfg.Branch {
		t.Fatalf("restored = %#v", restored)
	}

	if err := ws.Destroy(ctx, info); err != nil {
		t.Fatalf("destroy: %v", err)
	}
	if _, err := os.Stat(info.Path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("path after destroy stat err = %v, want not exist", err)
	}

	restored, err = ws.Restore(ctx, cfg)
	if err != nil {
		t.Fatalf("restore after destroy: %v", err)
	}
	if restored.Path != info.Path || restored.Branch != cfg.Branch {
		t.Fatalf("restored after destroy = %#v", restored)
	}
	if err := ws.Destroy(ctx, restored); err != nil {
		t.Fatalf("destroy restored: %v", err)
	}
}

func TestWorkspaceIntegrationCancelledPreparedAddLeavesNoWorktreeOrBranch(t *testing.T) {
	t.Parallel()

	git := requireGit(t)
	tmp := t.TempDir()
	repo := setupOriginClone(t, git, filepath.Join(tmp, "repo"))
	ws, err := New(Options{Binary: git, ManagedRoot: filepath.Join(tmp, "managed"), RepoResolver: StaticRepoResolver{"proj": repo}})
	if err != nil {
		t.Fatal(err)
	}
	branch := "tp/prepared-cancelled"
	path := filepath.Join(ws.managedRoot, "proj", "prepared-cancelled")
	actualRun := ws.run
	ws.run = func(ctx context.Context, binary string, args ...string) ([]byte, error) {
		out, err := actualRun(ctx, binary, args...)
		if err == nil && strings.Contains(strings.Join(args, " "), "worktree add ") && strings.HasSuffix(strings.Join(args, " "), " "+branch) {
			return nil, context.Canceled // git succeeded immediately before cancellation surfaced
		}
		return out, err
	}
	_, err = ws.Create(context.Background(), ports.WorkspaceConfig{
		ProjectID: "proj", SessionID: "prepared-cancelled", Kind: domain.KindWorker,
		Branch: branch, FreshBranch: true, BaseBranch: "main",
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Create error = %v, want cancellation", err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("cancelled worktree remains at %q: %v", path, err)
	}
	if output, err := exec.Command(git, "-C", repo, "show-ref", "--verify", "--quiet", "refs/heads/"+branch).CombinedOutput(); err == nil {
		t.Fatalf("cancelled branch remains: %s", output)
	}
}

func TestWorkspaceIntegrationCancelledPreparedAddPreservesUnregisteredPartialDirectory(t *testing.T) {
	t.Parallel()

	git := requireGit(t)
	tmp := t.TempDir()
	repo := setupOriginClone(t, git, filepath.Join(tmp, "repo"))
	ws, err := New(Options{Binary: git, ManagedRoot: filepath.Join(tmp, "managed"), RepoResolver: StaticRepoResolver{"proj": repo}})
	if err != nil {
		t.Fatal(err)
	}
	branch := "tp/partial"
	path := filepath.Join(ws.managedRoot, "proj", "partial")
	actualRun := ws.run
	ws.run = func(ctx context.Context, binary string, args ...string) ([]byte, error) {
		if strings.Contains(strings.Join(args, " "), "worktree add ") && strings.HasSuffix(strings.Join(args, " "), " "+branch) {
			if err := os.MkdirAll(path, 0o755); err != nil {
				return nil, err
			}
			if err := os.WriteFile(filepath.Join(path, "partial.txt"), []byte("keep this\n"), 0o644); err != nil {
				return nil, err
			}
			seed := gitOutput(t, git, repo, "rev-parse", "main")
			runGit(t, git, repo, "update-ref", "refs/heads/"+branch, seed)
			return nil, context.Canceled
		}
		return actualRun(ctx, binary, args...)
	}
	info, err := ws.Create(context.Background(), ports.WorkspaceConfig{
		ProjectID: "proj", SessionID: "partial", Kind: domain.KindWorker,
		Branch: branch, FreshBranch: true, BaseBranch: "main",
	})
	if !errors.Is(err, ports.ErrWorkspaceDirty) || info.Path != path || info.BaseSHA == "" {
		t.Fatalf("partial create = (%+v, %v), want preserved path and creation SHA", info, err)
	}
	if err := ws.Destroy(context.Background(), info); !errors.Is(err, ports.ErrWorkspaceDirty) {
		t.Fatalf("Destroy unregistered partial worktree = %v, want preservation", err)
	}
	if _, err := os.Stat(filepath.Join(path, "partial.txt")); err != nil {
		t.Fatalf("partial user file disappeared: %v", err)
	}
	if err := os.Remove(filepath.Join(path, "partial.txt")); err != nil {
		t.Fatal(err)
	}
	if err := ws.Destroy(context.Background(), info); err != nil {
		t.Fatal(err)
	}
	if err := ws.DeletePreparedBranch(context.Background(), info); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("cleaned partial directory still exists: %v", err)
	}
}

func TestWorkspaceIntegrationRecoveredPreparedBranchWithoutDurableSHAIsPreserved(t *testing.T) {
	t.Parallel()

	git := requireGit(t)
	tmp := t.TempDir()
	rootRepo := setupOriginClone(t, git, filepath.Join(tmp, "root"))
	childRepo := setupOriginClone(t, git, filepath.Join(tmp, "child"))
	ws, err := New(Options{Binary: git, ManagedRoot: filepath.Join(tmp, "managed"), RepoResolver: StaticRepoResolver{"proj": rootRepo}})
	if err != nil {
		t.Fatal(err)
	}
	cfg := ports.WorkspaceProjectConfig{
		ProjectID: "proj", SessionID: "prepared", Kind: domain.KindWorker,
		Branch: "tp/prepared", FreshBranch: true, RootRepoPath: rootRepo, BaseBranch: "main",
		Repos: []ports.WorkspaceProjectRepoConfig{{Name: "api", RelativePath: "api", RepoPath: childRepo, BaseBranch: "main"}},
	}
	first, err := ws.CreateWorkspaceProject(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	child := first.Worktrees[1]
	if child.CreationSHA == "" || child.CreationSHA != child.BaseSHA {
		t.Fatalf("initial child creation SHA = %q, diff base = %q", child.CreationSHA, child.BaseSHA)
	}
	if err := ws.forceDestroyPath(context.Background(), child.RepoPath, child.Path); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(childRepo, "later.txt"), []byte("later\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, git, childRepo, "add", "later.txt")
	runGit(t, git, childRepo, "commit", "-m", "advance default after interrupted preparation")
	runGit(t, git, childRepo, "update-ref", "refs/remotes/origin/main", gitOutput(t, git, childRepo, "rev-parse", "main"))
	second, err := ws.CreateWorkspaceProject(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	recoveredChild := second.Worktrees[1]
	if recoveredChild.CreationSHA != "" {
		t.Fatalf("recovered creation SHA = %q, want unknown without a durable record", recoveredChild.CreationSHA)
	}
	if recoveredChild.BaseSHA == child.BaseSHA {
		t.Fatalf("recovered comparison base did not advance: %+v", recoveredChild)
	}
	if err := ws.DestroyWorkspaceProject(context.Background(), second); err != nil {
		t.Fatal(err)
	}
	for _, row := range second.Worktrees {
		if err := ws.DeletePreparedBranch(context.Background(), ports.WorkspaceInfo{
			Branch: row.Branch, BaseSHA: row.CreationSHA, RepoPath: row.RepoPath, ProjectID: row.ProjectID,
		}); err != nil {
			t.Fatal(err)
		}
		if output, err := exec.Command(git, "-C", row.RepoPath, "show-ref", "--verify", "--quiet", "refs/heads/"+row.Branch).CombinedOutput(); err != nil {
			t.Fatalf("recovered branch %q was deleted without proof of its creation SHA: %v: %s", row.Branch, err, output)
		}
	}
}

func TestWorkspaceIntegrationMixedWorkspaceContentReachesEverySessionKind(t *testing.T) {
	t.Parallel()

	git := requireGit(t)
	tmp := t.TempDir()
	rootRepo := setupOriginClone(t, git, filepath.Join(tmp, "root"))
	childRepo := setupOriginClone(t, git, filepath.Join(tmp, "child"))
	if err := os.MkdirAll(filepath.Join(rootRepo, "docs"), 0o755); err != nil {
		t.Fatalf("create ordinary folder: %v", err)
	}
	if err := os.WriteFile(filepath.Join(rootRepo, "docs", "guide.md"), []byte("workspace guide\n"), 0o644); err != nil {
		t.Fatalf("write ordinary workspace file: %v", err)
	}
	runGit(t, git, rootRepo, "add", "docs/guide.md")
	runGit(t, git, rootRepo, "commit", "-m", "add workspace docs")
	runGit(t, git, rootRepo, "push", "origin", "HEAD:main")

	ws, err := New(Options{
		Binary: git, ManagedRoot: filepath.Join(tmp, "managed"),
		RepoResolver: StaticRepoResolver{"proj": rootRepo},
	})
	if err != nil {
		t.Fatalf("new: %v", err)
	}

	for _, kind := range []domain.SessionKind{domain.KindWorker, domain.KindOrchestrator} {
		t.Run(string(kind), func(t *testing.T) {
			info, err := ws.CreateWorkspaceProject(context.Background(), ports.WorkspaceProjectConfig{
				ProjectID: "proj", SessionID: domain.SessionID("mixed-" + kind), Kind: kind, Branch: "tp/mixed-" + string(kind),
				RootRepoPath: rootRepo,
				Repos: []ports.WorkspaceProjectRepoConfig{{
					Name: "api", RelativePath: "services/api", RepoPath: childRepo,
				}},
			})
			if err != nil {
				t.Fatalf("create mixed workspace: %v", err)
			}
			t.Cleanup(func() {
				if err := ws.DestroyWorkspaceProject(context.Background(), info); err != nil {
					t.Errorf("destroy mixed workspace: %v", err)
				}
			})
			for _, want := range []string{"docs/guide.md", "services/api/README.md"} {
				if _, err := os.Stat(filepath.Join(info.Root.Path, filepath.FromSlash(want))); err != nil {
					t.Errorf("%s session missing %s: %v", kind, want, err)
				}
			}
		})
	}
}

// TestWorkspaceIntegrationEnablesPerWorktreeConfig verifies the isolation
// prerequisite for worker instructions: a setting written with Git's explicit
// --worktree scope is visible only in the linked session worktree, not the
// human checkout's shared config.
func TestWorkspaceIntegrationEnablesPerWorktreeConfig(t *testing.T) {
	t.Parallel()

	git, _, repo, _, ws := newOriginWorkspace(t)

	info, err := ws.Create(context.Background(), ports.WorkspaceConfig{ProjectID: "proj", SessionID: "sess", Branch: "feature/config"})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	defer func() { _ = ws.Destroy(context.Background(), info) }()

	if got := strings.TrimSpace(string(outputGit(t, git, repo, "config", "--get", "extensions.worktreeConfig"))); got != "true" {
		t.Fatalf("extensions.worktreeConfig = %q, want true", got)
	}
	runGit(t, git, info.Path, "config", "--worktree", "ao.worker-setting", "session-only")
	if got := strings.TrimSpace(string(outputGit(t, git, info.Path, "config", "--get", "ao.worker-setting"))); got != "session-only" {
		t.Fatalf("worktree setting = %q, want session-only", got)
	}
	if _, err := exec.Command(git, "-C", repo, "config", "--get", "ao.worker-setting").Output(); err == nil {
		t.Fatal("worktree-scoped setting leaked into the human checkout")
	}
}

func outputGit(t *testing.T, git, dir string, args ...string) []byte {
	t.Helper()
	out, err := exec.Command(git, append([]string{"-C", dir}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("%s -C %s %s: %v\n%s", git, dir, strings.Join(args, " "), err, out)
	}
	return out
}
