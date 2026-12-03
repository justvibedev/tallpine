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

func TestWorkspaceIntegrationWorkspaceProjectUsesResolvedNonOriginSeed(t *testing.T) {
	t.Parallel()

	git := requireGit(t)
	tmp := t.TempDir()
	rootRepo := setupOriginClone(t, git, filepath.Join(tmp, "root"))
	childRepo := setupOriginClone(t, git, filepath.Join(tmp, "child"))
	branch := "tp/seeded"
	runGit(t, git, childRepo, "remote", "rename", "origin", "upstream")
	runGit(t, git, childRepo, "checkout", "-b", "seed-source")
	if err := os.WriteFile(filepath.Join(childRepo, "seed.txt"), []byte("from upstream\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, git, childRepo, "add", "seed.txt")
	runGit(t, git, childRepo, "commit", "-m", "seed requested branch")
	wantSeed := gitOutput(t, git, childRepo, "rev-parse", "HEAD")
	runGit(t, git, childRepo, "update-ref", "refs/remotes/upstream/"+branch, wantSeed)
	runGit(t, git, childRepo, "checkout", "main")
	ws, err := New(Options{Binary: git, ManagedRoot: filepath.Join(tmp, "managed"), RepoResolver: StaticRepoResolver{"proj": rootRepo}})
	if err != nil {
		t.Fatal(err)
	}
	info, err := ws.CreateWorkspaceProject(context.Background(), ports.WorkspaceProjectConfig{
		ProjectID: "proj", SessionID: "seeded", Kind: domain.KindWorker, Branch: branch,
		RootRepoPath: rootRepo, BaseBranch: "main",
		Repos: []ports.WorkspaceProjectRepoConfig{{Name: "api", RelativePath: "api", RepoPath: childRepo}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ws.DestroyWorkspaceProject(context.Background(), info) }()
	if got := gitOutput(t, git, info.Worktrees[1].Path, "rev-parse", "HEAD"); got != wantSeed {
		t.Fatalf("child HEAD = %q, want pre-resolved upstream seed %q", got, wantSeed)
	}
}

func TestWorkspaceIntegrationCancelledPreparedChildAddRollsBackEveryRepo(t *testing.T) {
	t.Parallel()

	git := requireGit(t)
	tmp := t.TempDir()
	rootRepo := setupOriginClone(t, git, filepath.Join(tmp, "root"))
	childRepo := setupOriginClone(t, git, filepath.Join(tmp, "child"))
	ws, err := New(Options{Binary: git, ManagedRoot: filepath.Join(tmp, "managed"), RepoResolver: StaticRepoResolver{"proj": rootRepo}})
	if err != nil {
		t.Fatal(err)
	}
	branch := "tp/prepared-cancelled-child"
	actualRun := ws.run
	ws.run = func(ctx context.Context, binary string, args ...string) ([]byte, error) {
		out, err := actualRun(ctx, binary, args...)
		if err == nil && strings.Contains(strings.Join(args, " "), "worktree add ") && strings.HasSuffix(strings.Join(args, " "), " "+branch) && strings.Contains(strings.Join(args, " "), childRepo) {
			return nil, context.Canceled
		}
		return out, err
	}
	info, err := ws.CreateWorkspaceProject(context.Background(), ports.WorkspaceProjectConfig{
		ProjectID: "proj", SessionID: "prepared-child", Kind: domain.KindWorker,
		Branch: branch, FreshBranch: true, RootRepoPath: rootRepo, BaseBranch: "main",
		Repos: []ports.WorkspaceProjectRepoConfig{{Name: "api", RelativePath: "api", RepoPath: childRepo, BaseBranch: "main"}},
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("create error = %v, want cancellation", err)
	}
	if len(info.Worktrees) != 0 {
		t.Fatalf("clean rollback returned live worktrees: %+v", info.Worktrees)
	}
	for _, repo := range []string{rootRepo, childRepo} {
		if output, err := exec.Command(git, "-C", repo, "show-ref", "--verify", "--quiet", "refs/heads/"+branch).CombinedOutput(); err == nil {
			t.Fatalf("prepared branch remains in %q: %s", repo, output)
		}
	}
}

func TestWorkspaceIntegrationCancelledPreparedChildPreservesDirtyPartial(t *testing.T) {
	t.Parallel()

	git := requireGit(t)
	tmp := t.TempDir()
	rootRepo := setupOriginClone(t, git, filepath.Join(tmp, "root"))
	childRepo := setupOriginClone(t, git, filepath.Join(tmp, "child"))
	// The parent can appear clean even while an ignored nested worktree holds
	// uncommitted user files. Its teardown must never follow a failed child.
	if err := os.WriteFile(filepath.Join(rootRepo, ".gitignore"), []byte("api/\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, git, rootRepo, "add", ".gitignore")
	runGit(t, git, rootRepo, "commit", "-m", "ignore child checkout")
	runGit(t, git, rootRepo, "push", "origin", "HEAD:main")
	ws, err := New(Options{Binary: git, ManagedRoot: filepath.Join(tmp, "managed"), RepoResolver: StaticRepoResolver{"proj": rootRepo}})
	if err != nil {
		t.Fatal(err)
	}
	branch := "tp/prepared-dirty-child"
	actualRun := ws.run
	ws.run = func(ctx context.Context, binary string, args ...string) ([]byte, error) {
		out, err := actualRun(ctx, binary, args...)
		joined := strings.Join(args, " ")
		if err == nil && strings.Contains(joined, "worktree add ") && strings.HasSuffix(joined, " "+branch) && strings.Contains(joined, childRepo) {
			path := filepath.Join(ws.managedRoot, "proj", "prepared-child", "api")
			if err := os.WriteFile(filepath.Join(path, "user.txt"), []byte("keep\n"), 0o644); err != nil {
				return nil, err
			}
			return nil, context.Canceled
		}
		return out, err
	}
	info, err := ws.CreateWorkspaceProject(context.Background(), ports.WorkspaceProjectConfig{
		ProjectID: "proj", SessionID: "prepared-child", Kind: domain.KindWorker,
		Branch: branch, FreshBranch: true, RootRepoPath: rootRepo, BaseBranch: "main",
		Repos: []ports.WorkspaceProjectRepoConfig{{Name: "api", RelativePath: "api", RepoPath: childRepo, BaseBranch: "main"}},
	})
	if !errors.Is(err, ports.ErrWorkspaceDirty) || len(info.Worktrees) != 2 || info.Worktrees[1].RepoName != "api" {
		t.Fatalf("dirty child rollback = (%+v, %v), want root and dirty child preserved", info, err)
	}
	if _, err := os.Stat(filepath.Join(info.Worktrees[1].Path, "user.txt")); err != nil {
		t.Fatalf("dirty child contents lost: %v", err)
	}
	if _, err := os.Stat(info.Worktrees[0].Path); err != nil {
		t.Fatalf("parent worktree removed after dirty child rollback: %v", err)
	}
	if info.Worktrees[1].CreationSHA == "" {
		t.Fatal("preserved child lost creation SHA cleanup fence")
	}
}

func TestWorkspaceIntegrationWorkspaceProjectInfersPerRepoDefaultBranches(t *testing.T) {
	t.Parallel()

	git := requireGit(t)
	tmp := t.TempDir()
	rootRepo := setupOriginCloneOnBranch(t, git, filepath.Join(tmp, "root"), "trunk")
	devChildRepo := setupOriginCloneOnBranch(t, git, filepath.Join(tmp, "dev-child"), "dev")
	mainChildRepo := setupOriginClone(t, git, filepath.Join(tmp, "main-child"))
	devDefaultSHA, devSessionSHA := pushRemoteBranchCommit(t, git, devChildRepo, "dev", "tp/proj-1")

	root := filepath.Join(tmp, "managed")
	ws, err := New(Options{Binary: git, ManagedRoot: root, RepoResolver: StaticRepoResolver{"proj": rootRepo}})
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	info, err := ws.CreateWorkspaceProject(context.Background(), ports.WorkspaceProjectConfig{
		ProjectID:    "proj",
		SessionID:    "sess",
		Kind:         "worker",
		Branch:       "tp/proj-1",
		RootRepoPath: rootRepo,
		Repos: []ports.WorkspaceProjectRepoConfig{
			{
				Name:         "api",
				RelativePath: "services/api",
				RepoPath:     devChildRepo,
			},
			{
				Name:         "web",
				RelativePath: "apps/web",
				RepoPath:     mainChildRepo,
			},
		},
	})
	if err != nil {
		t.Fatalf("create workspace project: %v", err)
	}
	if len(info.Worktrees) != 3 {
		t.Fatalf("worktrees = %d, want root and two children: %#v", len(info.Worktrees), info.Worktrees)
	}
	wantRefs := map[string]string{
		"__root__": "refs/heads/trunk",
		"api":      "refs/remotes/origin/dev",
		"web":      "refs/remotes/origin/main",
	}
	for _, wt := range info.Worktrees {
		if wt.BaseRef != wantRefs[wt.RepoName] {
			t.Fatalf("worktree %q base ref = %q, want %q", wt.RepoName, wt.BaseRef, wantRefs[wt.RepoName])
		}
		if got := gitOutput(t, git, wt.RepoPath, "rev-parse", wt.BaseRef); wt.BaseSHA != got {
			t.Fatalf("worktree %q base SHA = %q, want default SHA %q", wt.RepoName, wt.BaseSHA, got)
		}
	}
	devChildPath := filepath.Join(info.Root.Path, "services", "api")
	if _, err := os.Stat(filepath.Join(devChildPath, "README.md")); err != nil {
		t.Fatalf("dev child worktree missing seed file: %v", err)
	}
	devChildHead := gitOutput(t, git, devChildRepo, "rev-parse", "refs/heads/tp/proj-1")
	devChildBase := gitOutput(t, git, devChildRepo, "rev-parse", "origin/dev")
	if devChildBase != devDefaultSHA {
		t.Fatalf("dev child default = %s, want original default %s", devChildBase, devDefaultSHA)
	}
	if devChildHead != devSessionSHA {
		t.Fatalf("dev child branch seed = %s, want requested remote branch %s", devChildHead, devSessionSHA)
	}
	mainChildHead := gitOutput(t, git, mainChildRepo, "rev-parse", "refs/heads/tp/proj-1")
	mainChildBase := gitOutput(t, git, mainChildRepo, "rev-parse", "origin/main")
	if mainChildHead != mainChildBase {
		t.Fatalf("main child branch base = %s, want origin/main %s", mainChildHead, mainChildBase)
	}
	rootHead := gitOutput(t, git, rootRepo, "rev-parse", "refs/heads/tp/proj-1")
	rootBase := gitOutput(t, git, rootRepo, "rev-parse", "origin/trunk")
	if rootHead != rootBase {
		t.Fatalf("root branch base = %s, want origin/trunk %s", rootHead, rootBase)
	}
	if err := ws.DestroyWorkspaceProject(context.Background(), info); err != nil {
		t.Fatalf("destroy workspace project: %v", err)
	}
}

func TestWorkspaceIntegrationWorkspaceProjectCreateRecoversExistingPreparation(t *testing.T) {
	t.Parallel()

	git := requireGit(t)
	tmp := t.TempDir()
	rootRepo := setupOriginClone(t, git, filepath.Join(tmp, "root"))
	childRepo := setupOriginClone(t, git, filepath.Join(tmp, "child"))
	ws, err := New(Options{
		Binary: git, ManagedRoot: filepath.Join(tmp, "managed"),
		RepoResolver: StaticRepoResolver{"proj": rootRepo},
	})
	if err != nil {
		t.Fatal(err)
	}
	cfg := ports.WorkspaceProjectConfig{
		ProjectID: "proj", SessionID: "sess", Kind: "worker", Branch: "tp/prepared",
		RootRepoPath: rootRepo,
		Repos: []ports.WorkspaceProjectRepoConfig{{
			Name: "child", RelativePath: "child", RepoPath: childRepo,
		}},
	}
	first, err := ws.CreateWorkspaceProject(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	child := first.Worktrees[1]
	if err := ws.forceDestroyPath(context.Background(), child.RepoPath, child.Path); err != nil {
		t.Fatalf("simulate interrupted child creation: %v", err)
	}
	second, err := ws.CreateWorkspaceProject(context.Background(), cfg)
	if err != nil {
		t.Fatalf("recover existing preparation: %v", err)
	}
	if second.Root.Path != first.Root.Path || second.Root.Branch != first.Root.Branch {
		t.Fatalf("recovered root = %+v, want %+v", second.Root, first.Root)
	}
	if len(second.Worktrees) != len(first.Worktrees) {
		t.Fatalf("recovered worktrees = %d, want %d", len(second.Worktrees), len(first.Worktrees))
	}
	if _, err := os.Stat(child.Path); err != nil {
		t.Fatalf("missing child was not recreated: %v", err)
	}
	if err := ws.DestroyWorkspaceProject(context.Background(), second); err != nil {
		t.Fatal(err)
	}
}

func TestWorkspaceIntegrationDestroyWorkspaceProjectPreservesDirtyChild(t *testing.T) {
	t.Parallel()

	git := requireGit(t)
	tmp := t.TempDir()
	rootRepo := setupOriginClone(t, git, filepath.Join(tmp, "root"))
	childRepo := setupOriginClone(t, git, filepath.Join(tmp, "child"))
	ws, err := New(Options{Binary: git, ManagedRoot: filepath.Join(tmp, "managed"), RepoResolver: StaticRepoResolver{"proj": rootRepo}})
	if err != nil {
		t.Fatal(err)
	}
	info, err := ws.CreateWorkspaceProject(context.Background(), ports.WorkspaceProjectConfig{
		ProjectID: "proj", SessionID: "sess", Kind: "worker", Branch: "tp/dirty-child",
		RootRepoPath: rootRepo,
		Repos:        []ports.WorkspaceProjectRepoConfig{{Name: "child", RelativePath: "child", RepoPath: childRepo}},
	})
	if err != nil {
		t.Fatal(err)
	}
	dirtyFile := filepath.Join(info.Worktrees[1].Path, "user-change.txt")
	if err := os.WriteFile(dirtyFile, []byte("keep me"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := ws.DestroyWorkspaceProject(context.Background(), info); !errors.Is(err, ports.ErrWorkspaceDirty) {
		t.Fatalf("destroy dirty workspace project = %v, want ErrWorkspaceDirty", err)
	}
	if content, err := os.ReadFile(dirtyFile); err != nil || string(content) != "keep me" {
		t.Fatalf("dirty child was lost: %q, %v", content, err)
	}
}

func TestWorkspaceIntegrationWorkspaceProjectCopiesAssetsAndCleansSessionCopy(t *testing.T) {
	t.Parallel()

	git := requireGit(t)
	tmp := t.TempDir()
	rootRepo := setupOriginClone(t, git, filepath.Join(tmp, "root"))
	childRepo := setupOriginClone(t, git, filepath.Join(rootRepo, "api"))
	asset := filepath.Join(rootRepo, "notes")
	if err := os.MkdirAll(filepath.Join(asset, "nested"), 0o755); err != nil {
		t.Fatal(err)
	}
	sourceFile := filepath.Join(asset, "nested", "context.txt")
	if err := os.WriteFile(sourceFile, []byte("source context"), 0o640); err != nil {
		t.Fatal(err)
	}
	runGit(t, git, rootRepo, "add", "notes/nested/context.txt")
	runGit(t, git, rootRepo, "commit", "-m", "track workspace notes")
	runGit(t, git, rootRepo, "push", "origin", "main")
	if err := os.Mkdir(filepath.Join(asset, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(asset, ".git", "secret"), []byte("never copy"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("nested/context.txt", filepath.Join(asset, "latest")); err != nil {
		t.Fatal(err)
	}

	ws, err := New(Options{Binary: git, ManagedRoot: filepath.Join(tmp, "managed"), RepoResolver: StaticRepoResolver{"proj": rootRepo}})
	if err != nil {
		t.Fatal(err)
	}
	info, err := ws.CreateWorkspaceProject(context.Background(), ports.WorkspaceProjectConfig{
		ProjectID: "proj", SessionID: "sess", Kind: "worker", Branch: "tp/assets",
		RootRepoPath: rootRepo,
		Repos:        []ports.WorkspaceProjectRepoConfig{{Name: "api", RelativePath: "api", RepoPath: childRepo}},
		Assets:       []ports.WorkspaceProjectAssetConfig{{RelativePath: "notes", SourcePath: asset}},
	})
	if err != nil {
		t.Fatalf("create workspace project: %v", err)
	}
	copied, err := os.ReadFile(filepath.Join(info.Root.Path, "notes", "nested", "context.txt"))
	if err != nil || string(copied) != "source context" {
		t.Fatalf("copied asset = %q, %v", copied, err)
	}
	if target, err := os.Readlink(filepath.Join(info.Root.Path, "notes", "latest")); err != nil || target != "nested/context.txt" {
		t.Fatalf("copied symlink = %q, %v", target, err)
	}
	if _, err := os.Stat(filepath.Join(info.Root.Path, "notes", ".git")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("asset .git metadata was copied: %v", err)
	}
	if len(info.Worktrees) != 2 || info.Worktrees[1].RepoName != "api" {
		t.Fatalf("worktrees = %#v, want root and independent api child", info.Worktrees)
	}
	if _, err := os.Stat(filepath.Join(info.Root.Path, "api", "README.md")); err != nil {
		t.Fatalf("child worktree missing: %v", err)
	}
	if err := ws.DestroyWorkspaceProject(context.Background(), info); !errors.Is(err, ports.ErrWorkspaceDirty) {
		t.Fatalf("destroy workspace project with untracked asset = %v, want ErrWorkspaceDirty", err)
	}
	if _, err := os.Lstat(filepath.Join(info.Root.Path, "notes", "latest")); err != nil {
		t.Fatalf("untracked asset was deleted: %v", err)
	}
	if err := os.Remove(filepath.Join(info.Root.Path, "notes", "latest")); err != nil {
		t.Fatal(err)
	}
	if err := ws.DestroyWorkspaceProject(context.Background(), info); err != nil {
		t.Fatalf("destroy clean workspace project: %v", err)
	}
	if _, err := os.Stat(info.Root.Path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("session copy still exists after cleanup: %v", err)
	}
	if got, err := os.ReadFile(sourceFile); err != nil || string(got) != "source context" {
		t.Fatalf("source asset changed during lifecycle: %q, %v", got, err)
	}
}

func TestWorkspaceIntegrationWorkspaceProjectRepairsRemotelessRootDefault(t *testing.T) {
	t.Parallel()

	git := requireGit(t)
	for _, kind := range []domain.SessionKind{domain.KindWorker, domain.KindOrchestrator} {
		t.Run(string(kind), func(t *testing.T) {
			tmp := t.TempDir()
			rootRepo := filepath.Join(tmp, "root")
			run(t, git, "init", "-b", "trunk", rootRepo)
			runGit(t, git, rootRepo, "config", "user.email", "tallpine@example.com")
			runGit(t, git, rootRepo, "config", "user.name", "Tallpine Test")
			if err := os.WriteFile(filepath.Join(rootRepo, "README.md"), []byte("root\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			runGit(t, git, rootRepo, "add", "README.md")
			runGit(t, git, rootRepo, "commit", "-m", "initial")
			childRepo := setupOriginClone(t, git, filepath.Join(rootRepo, "api"))

			ws, err := New(Options{Binary: git, ManagedRoot: filepath.Join(tmp, "managed"), RepoResolver: StaticRepoResolver{"proj": rootRepo}})
			if err != nil {
				t.Fatal(err)
			}
			info, err := ws.CreateWorkspaceProject(context.Background(), ports.WorkspaceProjectConfig{
				ProjectID: "proj", SessionID: domain.SessionID("sess-" + string(kind)), Kind: kind, Branch: "tp/local-root-" + string(kind),
				RootRepoPath: rootRepo,
				Repos:        []ports.WorkspaceProjectRepoConfig{{Name: "api", RelativePath: "api", RepoPath: childRepo}},
			})
			if err != nil {
				t.Fatalf("create workspace project: %v", err)
			}
			defer func() { _ = ws.DestroyWorkspaceProject(context.Background(), info) }()
			if info.Root.BaseRef != "refs/heads/trunk" {
				t.Fatalf("root BaseRef = %q, want local trunk", info.Root.BaseRef)
			}
			if got := gitOutput(t, git, rootRepo, "config", "--local", "--get", "ao.defaultBranch"); got != "trunk" {
				t.Fatalf("recorded root default = %q, want trunk", got)
			}
			if len(info.Worktrees) != 2 || info.Worktrees[1].RepoName != "api" {
				t.Fatalf("worktrees = %#v, want repaired root and api child", info.Worktrees)
			}
		})
	}
}

func TestWorkspaceIntegrationWorkspaceProjectAssetCopyFailureRollsBackRoot(t *testing.T) {
	t.Parallel()

	git := requireGit(t)
	tmp := t.TempDir()
	rootRepo := setupOriginClone(t, git, filepath.Join(tmp, "root"))
	asset := filepath.Join(rootRepo, "notes")
	if err := os.Mkdir(asset, 0o755); err != nil {
		t.Fatal(err)
	}
	conflictingFile := filepath.Join(rootRepo, "conflict.txt")
	if err := os.WriteFile(conflictingFile, []byte("conflict"), 0o644); err != nil {
		t.Fatal(err)
	}
	ws, err := New(Options{Binary: git, ManagedRoot: filepath.Join(tmp, "managed"), RepoResolver: StaticRepoResolver{"proj": rootRepo}})
	if err != nil {
		t.Fatal(err)
	}
	_, err = ws.CreateWorkspaceProject(context.Background(), ports.WorkspaceProjectConfig{
		ProjectID: "proj", SessionID: "sess", Kind: "worker", Branch: "tp/assets-fail",
		RootRepoPath: rootRepo,
		Assets: []ports.WorkspaceProjectAssetConfig{
			{RelativePath: "notes", SourcePath: asset},
			{RelativePath: "notes", SourcePath: conflictingFile},
		},
	})
	if err == nil {
		t.Fatal("expected conflicting asset destination to fail")
	}
	rootPath := filepath.Join(tmp, "managed", "proj", "worker", "sess")
	if _, statErr := os.Stat(rootPath); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("root worktree was not rolled back: %v", statErr)
	}
}

func TestWorkspaceIntegrationRefreshesInferredChildBaseBeforeMaterialization(t *testing.T) {
	t.Parallel()

	git := requireGit(t)
	tmp := t.TempDir()
	rootRepo := setupOriginClone(t, git, filepath.Join(tmp, "root"))
	childRepo := setupOriginCloneOnBranch(t, git, filepath.Join(tmp, "child"), "dev")
	originURL := gitOutput(t, git, childRepo, "remote", "get-url", "origin")
	updater := filepath.Join(tmp, "child-updater")
	run(t, git, "clone", originURL, updater)
	runGit(t, git, updater, "config", "user.email", "tallpine@example.com")
	runGit(t, git, updater, "config", "user.name", "Tallpine Agents")
	runGit(t, git, updater, "checkout", "-B", "dev", "origin/dev")
	if err := os.WriteFile(filepath.Join(updater, "fresh-child.txt"), []byte("fresh\n"), 0o644); err != nil {
		t.Fatalf("write fresh child file: %v", err)
	}
	runGit(t, git, updater, "add", "fresh-child.txt")
	runGit(t, git, updater, "commit", "-m", "advance child dev")
	freshChild := gitOutput(t, git, updater, "rev-parse", "HEAD")
	runGit(t, git, updater, "push", "origin", "HEAD:dev")

	ws, err := New(Options{Binary: git, ManagedRoot: filepath.Join(tmp, "managed"), RepoResolver: StaticRepoResolver{"proj": rootRepo}})
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	childTarget, err := ws.ResolveDefaultBranch(context.Background(), childRepo, "")
	if err != nil {
		t.Fatalf("resolve inferred child default: %v", err)
	}
	if got, want := childTarget.BaseRef, "refs/remotes/origin/dev"; got != want {
		t.Fatalf("inferred child base ref = %q, want %q", got, want)
	}
	if err := ws.FetchDefaultBranch(context.Background(), childRepo, childTarget, nil); err != nil {
		t.Fatalf("refresh inferred child default: %v", err)
	}

	info, err := ws.CreateWorkspaceProject(context.Background(), ports.WorkspaceProjectConfig{
		ProjectID:    "proj",
		SessionID:    "sess-fresh-child",
		Kind:         "worker",
		Branch:       "tp/proj-fresh-child",
		RootRepoPath: rootRepo,
		BaseBranch:   "main",
		Repos: []ports.WorkspaceProjectRepoConfig{{
			Name:         "api",
			RelativePath: "services/api",
			RepoPath:     childRepo,
			BaseRef:      childTarget.BaseRef,
		}},
	})
	if err != nil {
		t.Fatalf("create workspace project: %v", err)
	}
	childWorktree := info.Worktrees[1]
	if got := gitOutput(t, git, childWorktree.Path, "rev-parse", "HEAD"); got != freshChild {
		t.Fatalf("child worktree HEAD = %s, want refreshed %s", got, freshChild)
	}
	if childWorktree.BaseSHA != freshChild {
		t.Fatalf("child BaseSHA = %s, want refreshed %s", childWorktree.BaseSHA, freshChild)
	}
}
