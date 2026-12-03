package gitworktree

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"tallpine.eu/tallpine/backend/internal/ports"
)

func TestWorkspaceIntegrationAutoUsesTallpineInitializedRemotelessDefault(t *testing.T) {
	t.Parallel()

	git := requireGit(t)
	tmp := t.TempDir()
	repo := filepath.Join(tmp, "repo")
	run(t, git, "init", "-b", "main", repo)
	runGit(t, git, repo, "config", "core.autocrlf", "false")
	runGit(t, git, repo, "config", "user.email", "tallpine@example.com")
	runGit(t, git, repo, "config", "user.name", "Tallpine Agents")
	runGit(t, git, repo, "config", "ao.defaultBranch", "main")
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("seed\n"), 0o644); err != nil {
		t.Fatalf("write seed: %v", err)
	}
	runGit(t, git, repo, "add", "README.md")
	runGit(t, git, repo, "commit", "-m", "seed")
	runGit(t, git, repo, "switch", "-c", "feature/temporary")

	ws, err := New(Options{
		Binary: git, ManagedRoot: filepath.Join(tmp, "managed"), RepoResolver: StaticRepoResolver{"proj": repo},
	})
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	ctx := context.Background()
	info, err := ws.Create(ctx, ports.WorkspaceConfig{ProjectID: "proj", SessionID: "sess", Branch: "tp/proj-1"})
	if err != nil {
		t.Fatalf("create in Tallpine-initialized repo: %v", err)
	}
	if got := gitOutput(t, git, info.Path, "merge-base", "HEAD", "refs/heads/main"); got != gitOutput(t, git, repo, "rev-parse", "refs/heads/main") {
		t.Fatalf("worktree base = %s, want Tallpine-recorded main", got)
	}
	if err := ws.Destroy(ctx, info); err != nil {
		t.Fatalf("destroy: %v", err)
	}
}

func TestWorkspaceIntegrationAutoUsesRequestedRemoteBranchWithoutRemoteHead(t *testing.T) {
	t.Parallel()

	git := requireGit(t)
	tmp := t.TempDir()
	repo := setupOriginClone(t, git, tmp)
	branch := "feature/resume"
	sha := gitOutput(t, git, repo, "rev-parse", "HEAD")
	runGit(t, git, repo, "update-ref", "refs/remotes/origin/"+branch, sha)
	runGit(t, git, repo, "symbolic-ref", "--delete", "refs/remotes/origin/HEAD")
	origin := gitOutput(t, git, repo, "remote", "get-url", "origin")
	runGit(t, git, origin, "update-ref", "--no-deref", "HEAD", sha)

	ws, err := New(Options{
		Binary: git, ManagedRoot: filepath.Join(tmp, "managed"), RepoResolver: StaticRepoResolver{"proj": repo},
	})
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	info, err := ws.Create(context.Background(), ports.WorkspaceConfig{
		ProjectID: "proj", SessionID: "sess", Branch: branch,
	})
	if err != nil {
		t.Fatalf("create from requested remote branch: %v", err)
	}
	if info.BaseRef != "refs/remotes/origin/"+branch {
		t.Fatalf("base ref = %q, want requested origin branch", info.BaseRef)
	}
	if got := gitOutput(t, git, info.Path, "rev-parse", "HEAD"); got != sha {
		t.Fatalf("worktree HEAD = %s, want requested remote SHA %s", got, sha)
	}
}

func TestWorkspaceIntegrationRequestedRemoteBranchKeepsDefaultComparisonBase(t *testing.T) {
	t.Parallel()

	git := requireGit(t)
	for _, tc := range []struct {
		name        string
		baseBranch  string
		wantBaseRef string
	}{
		{name: "automatic default", wantBaseRef: "refs/remotes/origin/main"},
		{name: "explicit default", baseBranch: "main", wantBaseRef: "origin/main"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tmp := t.TempDir()
			repo := setupOriginClone(t, git, tmp)
			branch := "feature/resume"
			defaultSHA, featureSHA := pushRemoteBranchCommit(t, git, repo, "main", branch)

			ws, err := New(Options{
				Binary: git, ManagedRoot: filepath.Join(tmp, "managed"), RepoResolver: StaticRepoResolver{"proj": repo},
			})
			if err != nil {
				t.Fatalf("new: %v", err)
			}
			info, err := ws.Create(context.Background(), ports.WorkspaceConfig{
				ProjectID: "proj", SessionID: "sess", Branch: branch, BaseBranch: tc.baseBranch,
			})
			if err != nil {
				t.Fatalf("create from requested remote branch: %v", err)
			}
			if info.BaseRef != tc.wantBaseRef {
				t.Fatalf("base ref = %q, want repository default %q", info.BaseRef, tc.wantBaseRef)
			}
			if got := gitOutput(t, git, info.Path, "rev-parse", "HEAD"); got != featureSHA {
				t.Fatalf("worktree HEAD = %s, want requested remote branch %s", got, featureSHA)
			}
			if got := gitOutput(t, git, info.Path, "merge-base", "HEAD", info.BaseRef); got != defaultSHA {
				t.Fatalf("comparison merge-base = %s, want repository default %s", got, defaultSHA)
			}
		})
	}
}

func TestWorkspaceIntegrationRemotelessRootUsesImportedDefaultBranch(t *testing.T) {
	t.Parallel()

	git := requireGit(t)
	tmp := t.TempDir()
	rootRepo := setupOriginCloneOnBranch(t, git, filepath.Join(tmp, "root"), "trunk")
	gitOutput(t, git, rootRepo, "remote", "remove", "origin")
	childRepo := setupOriginCloneOnBranch(t, git, filepath.Join(tmp, "child"), "dev")
	ws, err := New(Options{Binary: git, ManagedRoot: filepath.Join(tmp, "managed"), RepoResolver: StaticRepoResolver{"proj": rootRepo}})
	if err != nil {
		t.Fatal(err)
	}
	cfg := ports.WorkspaceProjectConfig{
		ProjectID: "proj", SessionID: "orch", Kind: "orchestrator", Branch: "tp/proj-orch",
		RootRepoPath: rootRepo,
		BaseBranch:   "trunk",
		Repos:        []ports.WorkspaceProjectRepoConfig{{Name: "api", RelativePath: "api", RepoPath: childRepo}},
	}
	info, err := ws.CreateWorkspaceProject(context.Background(), cfg)
	if err != nil {
		t.Fatalf("spawn with imported root default: %v", err)
	}
	defer func() {
		if err := ws.DestroyWorkspaceProject(context.Background(), info); err != nil {
			t.Errorf("destroy: %v", err)
		}
	}()
	if len(info.Worktrees) != 2 {
		t.Fatalf("worktrees = %d, want root and child", len(info.Worktrees))
	}
	for _, wt := range info.Worktrees {
		want := gitOutput(t, git, rootRepo, "rev-parse", "trunk")
		if wt.RepoName == "api" {
			want = gitOutput(t, git, childRepo, "rev-parse", "origin/dev")
		}
		if got := gitOutput(t, git, wt.Path, "rev-parse", "HEAD"); got != want {
			t.Errorf("%s HEAD = %s, want %s", wt.RepoName, got, want)
		}
	}
}

func TestFetchDefaultBranchRefreshesRemoteTrackingRef(t *testing.T) {
	t.Parallel()

	git, tmp, repo, _, ws := newOriginWorkspace(t)
	// Exclude main from remote.origin.fetch. The explicit destination refspec
	// must still update origin/main instead of succeeding with only FETCH_HEAD.
	runGit(t, git, repo, "config", "remote.origin.fetch", "+refs/heads/restricted-only:refs/remotes/origin/restricted-only")
	originURL := gitOutput(t, git, repo, "remote", "get-url", "origin")
	updater := filepath.Join(tmp, "updater")
	run(t, git, "clone", originURL, updater)
	runGit(t, git, updater, "config", "user.email", "tallpine@example.com")
	runGit(t, git, updater, "config", "user.name", "Tallpine Agents")
	runGit(t, git, updater, "checkout", "-B", "main", "origin/main")
	if err := os.WriteFile(filepath.Join(updater, "fresh.txt"), []byte("fresh\n"), 0o644); err != nil {
		t.Fatalf("write fresh file: %v", err)
	}
	runGit(t, git, updater, "add", "fresh.txt")
	runGit(t, git, updater, "commit", "-m", "fresh")
	freshMain := gitOutput(t, git, updater, "rev-parse", "HEAD")
	runGit(t, git, updater, "push", "origin", "HEAD:main")

	staleOriginMain := gitOutput(t, git, repo, "rev-parse", "refs/remotes/origin/main")
	if staleOriginMain == freshMain {
		t.Fatal("test setup did not leave local origin/main stale")
	}
	target, err := ws.ResolveDefaultBranch(context.Background(), repo, "main")
	if err != nil {
		t.Fatalf("resolve default branch: %v", err)
	}
	if target.BaseRef != "refs/remotes/origin/main" {
		t.Fatalf("base ref = %q, want refs/remotes/origin/main", target.BaseRef)
	}
	if err := ws.FetchDefaultBranch(context.Background(), repo, target, nil); err != nil {
		t.Fatalf("fetch default branch: %v", err)
	}
	if got := gitOutput(t, git, repo, "rev-parse", "refs/remotes/origin/main"); got != freshMain {
		t.Fatalf("origin/main = %s, want refreshed %s", got, freshMain)
	}
}

func TestResolveDefaultBranchKeepsSlashBranchOnOriginWithoutMatchingRemote(t *testing.T) {
	t.Parallel()

	_, _, repo, _, ws := newOriginWorkspace(t)

	target, err := ws.ResolveDefaultBranch(context.Background(), repo, "release/2026")
	if err != nil {
		t.Fatalf("resolve slash branch: %v", err)
	}
	want := ports.WorkspaceDefaultBranch{Remote: "origin", Branch: "release/2026", BaseRef: "refs/remotes/origin/release/2026"}
	if target != want {
		t.Fatalf("target = %#v, want %#v", target, want)
	}
}

func TestResolveDefaultBranchFallsBackToLocalHeadWhenExplicitBranchHasNoRemoteTrackingRef(t *testing.T) {
	t.Parallel()

	git := requireGit(t)
	tmp := t.TempDir()
	repo := filepath.Join(tmp, "repo")
	run(t, git, "init", "-b", "main", repo)
	runGit(t, git, repo, "config", "user.email", "tallpine@example.com")
	runGit(t, git, repo, "config", "user.name", "Tallpine Agents")
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("seed\n"), 0o644); err != nil {
		t.Fatalf("write seed: %v", err)
	}
	runGit(t, git, repo, "add", "README.md")
	runGit(t, git, repo, "commit", "-m", "seed")
	runGit(t, git, repo, "remote", "add", "origin", "https://github.com/example/missing.git")

	ws, err := New(Options{Binary: git, ManagedRoot: filepath.Join(tmp, "managed"), RepoResolver: StaticRepoResolver{"proj": repo}})
	if err != nil {
		t.Fatalf("new: %v", err)
	}

	target, err := ws.ResolveDefaultBranch(context.Background(), repo, "main")
	if err != nil {
		t.Fatalf("resolve default branch: %v", err)
	}
	want := ports.WorkspaceDefaultBranch{Remote: "origin", Branch: "main", BaseRef: "refs/heads/main"}
	if target != want {
		t.Fatalf("target = %#v, want %#v", target, want)
	}
	if err := ws.FetchDefaultBranch(context.Background(), repo, target, nil); err != nil {
		t.Fatalf("fetch default branch local fallback: %v", err)
	}
}

func TestWorkspaceIntegrationCanonicalBaseRefAvoidsRemoteNameCollision(t *testing.T) {
	t.Parallel()

	git := requireGit(t)
	tmp := t.TempDir()
	repo := setupOriginClone(t, git, filepath.Join(tmp, "repo"))
	originURL := gitOutput(t, git, repo, "remote", "get-url", "origin")

	collisionUpdater := filepath.Join(tmp, "collision-updater")
	run(t, git, "clone", originURL, collisionUpdater)
	runGit(t, git, collisionUpdater, "config", "user.email", "tallpine@example.com")
	runGit(t, git, collisionUpdater, "config", "user.name", "Tallpine Agents")
	runGit(t, git, collisionUpdater, "checkout", "-b", "upstream/main", "origin/main")
	if err := os.WriteFile(filepath.Join(collisionUpdater, "collision.txt"), []byte("origin collision\n"), 0o644); err != nil {
		t.Fatalf("write collision file: %v", err)
	}
	runGit(t, git, collisionUpdater, "add", "collision.txt")
	runGit(t, git, collisionUpdater, "commit", "-m", "origin collision branch")
	collisionSHA := gitOutput(t, git, collisionUpdater, "rev-parse", "HEAD")
	runGit(t, git, collisionUpdater, "push", "origin", "HEAD:refs/heads/upstream/main")
	runGit(t, git, repo, "fetch", "origin", "+refs/heads/upstream/main:refs/remotes/origin/upstream/main")

	upstreamBare := filepath.Join(tmp, "upstream.git")
	run(t, git, "init", "--bare", upstreamBare)
	upstreamUpdater := filepath.Join(tmp, "upstream-updater")
	run(t, git, "clone", originURL, upstreamUpdater)
	runGit(t, git, upstreamUpdater, "config", "user.email", "tallpine@example.com")
	runGit(t, git, upstreamUpdater, "config", "user.name", "Tallpine Agents")
	runGit(t, git, upstreamUpdater, "checkout", "-B", "main", "origin/main")
	if err := os.WriteFile(filepath.Join(upstreamUpdater, "upstream.txt"), []byte("configured upstream\n"), 0o644); err != nil {
		t.Fatalf("write upstream file: %v", err)
	}
	runGit(t, git, upstreamUpdater, "add", "upstream.txt")
	runGit(t, git, upstreamUpdater, "commit", "-m", "configured upstream main")
	upstreamSHA := gitOutput(t, git, upstreamUpdater, "rev-parse", "HEAD")
	runGit(t, git, upstreamUpdater, "remote", "add", "upstream-target", upstreamBare)
	runGit(t, git, upstreamUpdater, "push", "upstream-target", "HEAD:main")
	runGit(t, git, repo, "remote", "add", "upstream", upstreamBare)

	ws, err := New(Options{Binary: git, ManagedRoot: filepath.Join(tmp, "managed"), RepoResolver: StaticRepoResolver{"proj": repo}})
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	target, err := ws.ResolveDefaultBranch(context.Background(), repo, "upstream/main")
	if err != nil {
		t.Fatalf("resolve qualified default: %v", err)
	}
	if got, want := target.BaseRef, "refs/remotes/upstream/main"; got != want {
		t.Fatalf("qualified base ref = %q, want %q", got, want)
	}
	if err := ws.FetchDefaultBranch(context.Background(), repo, target, nil); err != nil {
		t.Fatalf("fetch qualified default: %v", err)
	}
	info, err := ws.Create(context.Background(), ports.WorkspaceConfig{
		ProjectID:  "proj",
		SessionID:  "sess-upstream",
		Branch:     "tp/proj-upstream",
		BaseBranch: "upstream/main",
		BaseRef:    target.BaseRef,
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if got := gitOutput(t, git, info.Path, "rev-parse", "HEAD"); got != upstreamSHA {
		t.Fatalf("worktree HEAD = %s, want configured upstream %s (origin collision was %s)", got, upstreamSHA, collisionSHA)
	}
}
