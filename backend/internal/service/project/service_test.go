package project_test

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"tallpine.eu/tallpine/backend/internal/apperr"
	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/gitdefault"
	"tallpine.eu/tallpine/backend/internal/service/project"
	"tallpine.eu/tallpine/backend/internal/storage/sqlite/sqlitetest"
)

// newManager builds a Manager over a real, isolated sqlite store cloned from a
// current migrated template — no in-memory store.
func newManager(t *testing.T) project.Manager {
	t.Helper()
	t.Setenv("GIT_CEILING_DIRECTORIES", os.TempDir())
	store, err := sqlitetest.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return newManagerWithoutClaude(store)
}

type failingProjectUpsertStore struct {
	project.Store
}

func (s failingProjectUpsertStore) UpsertProject(context.Context, domain.ProjectRecord) error {
	return errors.New("forced project upsert failure")
}

// gitRepo creates a real git repository in a fresh temp dir and returns its
// path. It pins the initial branch to `main` so default-branch detection is
// deterministic regardless of the host's init.defaultBranch.
func gitRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if out, err := exec.Command("git", "init", "-b", "main", dir).CombinedOutput(); err != nil {
		t.Fatalf("git unavailable: %v (%s)", err, out)
	}
	commitEmpty(t, dir)
	return dir
}

func isolatedPlainFolder(t *testing.T) string {
	t.Helper()
	base := t.TempDir()
	t.Setenv("GIT_CEILING_DIRECTORIES", base)
	dir := filepath.Join(base, "selected")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

func commitEmpty(t *testing.T, dir string) {
	t.Helper()
	if out, err := exec.Command("git", "-C", dir, "-c", "user.email=tallpine@example.com", "-c", "user.name=Tallpine Test", "commit", "--allow-empty", "-m", "initial").CombinedOutput(); err != nil {
		t.Fatalf("git commit: %v (%s)", err, out)
	}
}
func ptr(s string) *string { return &s }

// wantCode asserts err is an *apperr.Error carrying the given machine code.
func wantCode(t *testing.T, err error, code string) {
	t.Helper()
	var e *apperr.Error
	if !errors.As(err, &e) {
		t.Fatalf("error = %v, want *apperr.Error", err)
	}
	if e.Code != code {
		t.Fatalf("code = %q, want %q", e.Code, code)
	}
}

type fakeProjectTeardowner struct {
	projects []domain.ProjectID
	err      error
}

func (f *fakeProjectTeardowner) TeardownProject(_ context.Context, project domain.ProjectID) error {
	f.projects = append(f.projects, project)
	return f.err
}

func TestManager_AddListGetRemove(t *testing.T) {
	ctx := context.Background()
	m := newManager(t)
	repo := gitRepo(t)

	if got, err := m.List(ctx); err != nil || len(got) != 0 {
		t.Fatalf("List() = %v, %v; want empty", got, err)
	}

	proj, err := m.Add(ctx, project.AddInput{Path: repo, ProjectID: ptr("tp"), Name: ptr("Tallpine")})
	if err != nil {
		t.Fatalf("Add: %v", err)
	}
	if proj.ID != "tp" || proj.Name != "Tallpine" || proj.Path != repo || proj.DefaultBranch != domain.DefaultBranchAuto {
		t.Fatalf("Add returned %#v", proj)
	}

	list, err := m.List(ctx)
	if err != nil || len(list) != 1 || list[0].ID != "tp" {
		t.Fatalf("List() = %v, %v; want [tallpine]", list, err)
	}

	res, err := m.Get(ctx, "tp")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if res.Status != "ok" || res.Project == nil || res.Project.ID != "tp" {
		t.Fatalf("Get = %#v", res)
	}

	rm, err := m.Remove(ctx, "tp")
	if err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if rm.ProjectID != "tp" || rm.RemovedStorageDir {
		t.Fatalf("Remove = %#v", rm)
	}
	if list, _ := m.List(ctx); len(list) != 0 {
		t.Fatalf("active list after remove = %d, want 0", len(list))
	}
	_, err = m.Get(ctx, "tp")
	wantCode(t, err, "PROJECT_NOT_FOUND")

	_, err = m.Remove(ctx, "tp")
	wantCode(t, err, "PROJECT_NOT_FOUND")
}

func TestManager_RemoveTeardownsBeforeArchive(t *testing.T) {
	ctx := context.Background()
	store, err := sqlitetest.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	teardown := &fakeProjectTeardowner{}
	m := project.NewWithDeps(project.Deps{Store: store, Sessions: teardown})

	if _, err := m.Add(ctx, project.AddInput{Path: gitRepo(t), ProjectID: ptr("tp")}); err != nil {
		t.Fatalf("Add: %v", err)
	}
	if _, err := m.Remove(ctx, "tp"); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if len(teardown.projects) != 1 || teardown.projects[0] != "tp" {
		t.Fatalf("teardown projects = %#v, want [tallpine]", teardown.projects)
	}
	_, err = m.Get(ctx, "tp")
	wantCode(t, err, "PROJECT_NOT_FOUND")
}

func TestManager_RemoveDoesNotArchiveWhenTeardownFails(t *testing.T) {
	ctx := context.Background()
	store, err := sqlitetest.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	boom := errors.New("teardown failed")
	m := project.NewWithDeps(project.Deps{Store: store, Sessions: &fakeProjectTeardowner{err: boom}})

	if _, err := m.Add(ctx, project.AddInput{Path: gitRepo(t), ProjectID: ptr("tp")}); err != nil {
		t.Fatalf("Add: %v", err)
	}
	if _, err := m.Remove(ctx, "tp"); !errors.Is(err, boom) {
		t.Fatalf("Remove err = %v, want teardown failure", err)
	}
	if got, err := m.Get(ctx, "tp"); err != nil || got.Project == nil || got.Project.ID != "tp" {
		t.Fatalf("project after failed remove = %#v, %v; want still active", got, err)
	}
}

func TestManager_InitializeRepositoryRecovery(t *testing.T) {
	ctx := context.Background()
	m := newManager(t)

	t.Run("plain folder", func(t *testing.T) {
		dir := isolatedPlainFolder(t)
		if err := os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("keep me\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		result, err := m.InitializeRepository(ctx, project.InitializeRepositoryInput{Path: dir})
		if err != nil {
			t.Fatalf("InitializeRepository: %v", err)
		}
		if result.Path != dir {
			t.Fatalf("Path = %q, want %q", result.Path, dir)
		}
		if _, err := exec.Command("git", "-C", dir, "rev-parse", "--verify", "HEAD").CombinedOutput(); err != nil {
			t.Fatalf("expected initial commit: %v", err)
		}
		out, err := exec.Command("git", "-C", dir, "show", "HEAD:notes.txt").CombinedOutput()
		if err != nil {
			t.Fatalf("expected existing file in initial commit: %v (%s)", err, out)
		}
		if got := string(out); got != "keep me\n" {
			t.Fatalf("HEAD:notes.txt = %q, want %q", got, "keep me\n")
		}
		proj, err := m.Add(ctx, project.AddInput{Path: dir, ProjectID: ptr("plain")})
		if err != nil {
			t.Fatalf("Add after init: %v", err)
		}
		if proj.DefaultBranch != domain.DefaultBranchName {
			t.Fatalf("Tallpine-initialized default branch = %q, want %q", proj.DefaultBranch, domain.DefaultBranchName)
		}
	})

	t.Run("plain folder nested in parent repo initializes as separate repo root", func(t *testing.T) {
		configureCommitter(t)
		parent := filepath.Join(t.TempDir(), "parent")
		gitRepoWithCommitNoOrigin(t, parent)
		dir := filepath.Join(parent, "universe")
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}

		if _, err := m.InitializeRepository(ctx, project.InitializeRepositoryInput{Path: dir}); err != nil {
			t.Fatalf("InitializeRepository nested plain folder: %v", err)
		}
		if _, err := exec.Command("git", "-C", dir, "rev-parse", "--verify", "HEAD").CombinedOutput(); err != nil {
			t.Fatalf("expected nested folder initial commit: %v", err)
		}
		top, err := exec.Command("git", "-C", dir, "rev-parse", "--show-toplevel").CombinedOutput()
		if err != nil {
			t.Fatalf("git show-toplevel: %v (%s)", err, top)
		}
		want, err := filepath.EvalSymlinks(dir)
		if err != nil {
			t.Fatalf("EvalSymlinks: %v", err)
		}
		if got := strings.TrimSpace(string(top)); got != want {
			t.Fatalf("show-toplevel = %q, want %q", got, want)
		}
	})

	t.Run("unborn git repo", func(t *testing.T) {
		dir := t.TempDir()
		if out, err := exec.Command("git", "init", "-b", "trunk", dir).CombinedOutput(); err != nil {
			t.Fatalf("git init: %v (%s)", err, out)
		}
		if err := os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("unborn file\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := m.InitializeRepository(ctx, project.InitializeRepositoryInput{Path: dir}); err != nil {
			t.Fatalf("InitializeRepository unborn: %v", err)
		}
		if _, err := exec.Command("git", "-C", dir, "rev-parse", "--verify", "HEAD").CombinedOutput(); err != nil {
			t.Fatalf("expected initial commit: %v", err)
		}
		out, err := exec.Command("git", "-C", dir, "show", "HEAD:notes.txt").CombinedOutput()
		if err != nil {
			t.Fatalf("expected unborn repo file in initial commit: %v (%s)", err, out)
		}
		if got := string(out); got != "unborn file\n" {
			t.Fatalf("HEAD:notes.txt = %q, want %q", got, "unborn file\n")
		}
		marker, err := exec.Command("git", "-C", dir, "config", "--local", "--get", gitdefault.ManagedDefaultConfigKey).CombinedOutput()
		if err != nil {
			t.Fatalf("read managed default marker: %v (%s)", err, marker)
		}
		if got := strings.TrimSpace(string(marker)); got != "trunk" {
			t.Fatalf("managed default marker = %q, want trunk", got)
		}
	})

	t.Run("already committed repo", func(t *testing.T) {
		_, err := m.InitializeRepository(ctx, project.InitializeRepositoryInput{Path: gitRepo(t)})
		wantCode(t, err, "PROJECT_ALREADY_INITIALIZED")
	})

	t.Run("repo subdirectory initializes as separate repo root", func(t *testing.T) {
		repo := gitRepo(t)
		subdir := filepath.Join(repo, "nested")
		if err := os.Mkdir(subdir, 0o755); err != nil {
			t.Fatal(err)
		}
		if _, err := m.InitializeRepository(ctx, project.InitializeRepositoryInput{Path: subdir}); err != nil {
			t.Fatalf("InitializeRepository repo subdirectory: %v", err)
		}
		top, err := exec.Command("git", "-C", subdir, "rev-parse", "--show-toplevel").CombinedOutput()
		if err != nil {
			t.Fatalf("git show-toplevel: %v (%s)", err, top)
		}
		want, err := filepath.EvalSymlinks(subdir)
		if err != nil {
			t.Fatalf("EvalSymlinks: %v", err)
		}
		if got := strings.TrimSpace(string(top)); got != want {
			t.Fatalf("show-toplevel = %q, want %q", got, want)
		}
	})

	t.Run("bare repo is rejected", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "bare.git")
		if out, err := exec.Command("git", "init", "--bare", dir).CombinedOutput(); err != nil {
			t.Fatalf("git init --bare: %v (%s)", err, out)
		}
		_, err := m.InitializeRepository(ctx, project.InitializeRepositoryInput{Path: dir})
		wantCode(t, err, "PROJECT_BARE_REPOSITORY")
	})

	t.Run("unsupported git metadata is rejected", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, ".git"), []byte("gitdir: missing\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		_, err := m.InitializeRepository(ctx, project.InitializeRepositoryInput{Path: dir})
		wantCode(t, err, "UNSUPPORTED_GIT_REPO")
	})

	t.Run("broad setup paths are rejected before init", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("HOME", home)
		t.Setenv("USERPROFILE", home)
		paths := []string{
			home,
			filepath.Join(home, "Desktop"),
			filepath.Join(home, "Documents"),
			filepath.Join(home, "Downloads"),
			filepath.Join(home, ".tallpine"),
			filepath.Join(home, ".tallpine", "data"),
		}
		for _, path := range paths {
			if err := os.MkdirAll(path, 0o755); err != nil {
				t.Fatalf("mkdir %s: %v", path, err)
			}
			_, err := m.InitializeRepository(ctx, project.InitializeRepositoryInput{Path: path})
			wantCode(t, err, "PROJECT_SETUP_PATH_UNSAFE")
			if _, statErr := os.Lstat(filepath.Join(path, ".git")); !errors.Is(statErr, os.ErrNotExist) {
				t.Fatalf("unexpected .git after rejected broad path %s: %v", path, statErr)
			}
		}
	})

	t.Run("folder inside Tallpine-managed worktrees is rejected before init", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("HOME", home)
		t.Setenv("USERPROFILE", home)
		dir := filepath.Join(home, ".tallpine", "data", "worktrees", "project", "session")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}

		_, err := m.InitializeRepository(ctx, project.InitializeRepositoryInput{Path: dir})
		wantCode(t, err, "PROJECT_SETUP_PATH_UNSAFE")
		if _, statErr := os.Lstat(filepath.Join(dir, ".git")); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("unexpected .git after rejected Tallpine worktree setup: %v", statErr)
		}
	})

	t.Run("plain folder rolls back git init when staging fails", func(t *testing.T) {
		dir := isolatedPlainFolder(t)
		gitignore := []byte("node_modules/\n")
		if err := os.WriteFile(filepath.Join(dir, ".gitignore"), gitignore, 0o644); err != nil {
			t.Fatal(err)
		}
		restore := unreadable(t, filepath.Join(dir, ".gitignore"))
		_, err := m.InitializeRepository(ctx, project.InitializeRepositoryInput{Path: dir})
		wantCode(t, err, "GIT_ADD_FAILED")
		restore()
		if _, statErr := os.Lstat(filepath.Join(dir, ".git")); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf(".git still exists after rollback: %v", statErr)
		}
		got, readErr := os.ReadFile(filepath.Join(dir, ".gitignore"))
		if readErr != nil {
			t.Fatalf("read .gitignore after rollback: %v", readErr)
		}
		if string(got) != string(gitignore) {
			t.Fatalf(".gitignore after rollback = %q, want %q", got, gitignore)
		}
	})

	t.Run("plain folder with nested repo is rejected before init", func(t *testing.T) {
		dir := isolatedPlainFolder(t)
		nested := filepath.Join(dir, "packages", "foo")
		if out, err := exec.Command("git", "init", "-b", "main", nested).CombinedOutput(); err != nil {
			t.Fatalf("git init nested: %v (%s)", err, out)
		}

		_, err := m.InitializeRepository(ctx, project.InitializeRepositoryInput{Path: dir})
		wantCode(t, err, "PROJECT_NESTED_GIT_REPOSITORY")
		if _, statErr := os.Lstat(filepath.Join(dir, ".git")); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("unexpected .git after rejected nested repo setup: %v", statErr)
		}
	})

	t.Run("unborn repo with nested repo is rejected before staging", func(t *testing.T) {
		dir := t.TempDir()
		if out, err := exec.Command("git", "init", "-b", "main", dir).CombinedOutput(); err != nil {
			t.Fatalf("git init root: %v (%s)", err, out)
		}
		nested := filepath.Join(dir, "vendor", "child")
		if out, err := exec.Command("git", "init", "-b", "main", nested).CombinedOutput(); err != nil {
			t.Fatalf("git init nested: %v (%s)", err, out)
		}

		_, err := m.InitializeRepository(ctx, project.InitializeRepositoryInput{Path: dir})
		wantCode(t, err, "PROJECT_NESTED_GIT_REPOSITORY")
		out, lsErr := exec.Command("git", "-C", dir, "ls-files", "-s").CombinedOutput()
		if lsErr != nil {
			t.Fatalf("git ls-files: %v (%s)", lsErr, out)
		}
		if strings.Contains(string(out), "160000") {
			t.Fatalf("nested repo was staged as a gitlink:\n%s", out)
		}
	})
}

// gitRepoWithOrigin creates a real git repo with an `origin` remote pointing
// at `originURL`. Used to assert project.Add captures the origin at add time.
func gitRepoWithOrigin(t *testing.T, originURL string) string {
	t.Helper()
	dir := gitRepo(t)
	if out, err := exec.Command("git", "-C", dir, "remote", "add", "origin", originURL).CombinedOutput(); err != nil {
		t.Fatalf("git remote add: %v (%s)", err, out)
	}
	return dir
}

// A linked worktree shares .git/config with the main checkout, so an agent can
// repoint `origin` at will. The stored origin (which authorizes PR claims) must
// therefore never follow the checkout's remote after registration.
func TestService_GetDoesNotFollowCheckoutRemote(t *testing.T) {
	ctx := context.Background()
	t.Setenv("GIT_CEILING_DIRECTORIES", os.TempDir())
	store, err := sqlitetest.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	svc := project.New(store)

	oldURL, newURL := "https://github.com/o/old.git", "https://github.com/o/new.git"
	dir := gitRepoWithOrigin(t, oldURL)
	if _, err := svc.Add(ctx, project.AddInput{Path: dir, ProjectID: ptr("p")}); err != nil {
		t.Fatalf("Add: %v", err)
	}
	if out, err := exec.Command("git", "-C", dir, "remote", "set-url", "origin", newURL).CombinedOutput(); err != nil {
		t.Fatalf("git remote set-url: %v (%s)", err, out)
	}
	res, err := svc.Get(ctx, "p")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	row, ok, err := store.GetProject(ctx, "p")
	if err != nil || !ok {
		t.Fatalf("GetProject: ok=%v err=%v", ok, err)
	}
	if res.Project.Repo != oldURL || row.RepoOriginURL != oldURL {
		t.Fatalf("Repo = %q, stored = %q, want registered %q", res.Project.Repo, row.RepoOriginURL, oldURL)
	}
}

func TestManager_GetUpdateRemoveErrors(t *testing.T) {
	ctx := context.Background()
	m := newManager(t)

	_, err := m.Get(ctx, "nope")
	wantCode(t, err, "PROJECT_NOT_FOUND")

	_, err = m.Get(ctx, domain.ProjectID("bad/id"))
	wantCode(t, err, "INVALID_PROJECT_ID")

	_, err = m.Remove(ctx, "nope")
	wantCode(t, err, "PROJECT_NOT_FOUND")

	repo := gitRepo(t)
	if _, err := m.Add(ctx, project.AddInput{Path: repo, ProjectID: ptr("p")}); err != nil {
		t.Fatalf("seed: %v", err)
	}
}

func configureCommitter(t *testing.T) {
	t.Helper()
	t.Setenv("GIT_AUTHOR_NAME", "Tallpine Test")
	t.Setenv("GIT_AUTHOR_EMAIL", "tallpine@example.com")
	t.Setenv("GIT_COMMITTER_NAME", "Tallpine Test")
	t.Setenv("GIT_COMMITTER_EMAIL", "tallpine@example.com")
}

func gitRepoWithCommitNoOrigin(t *testing.T, dir string) string {
	t.Helper()
	return gitRepoWithCommitWithOrigin(t, dir, "")
}

func gitRepoWithCommitWithOrigin(t *testing.T, dir, origin string) string {
	t.Helper()
	if out, err := exec.Command("git", "init", "-b", "main", dir).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v (%s)", err, out)
	}
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("hello\n"), 0o644); err != nil {
		t.Fatalf("write readme: %v", err)
	}
	if out, err := exec.Command("git", "-C", dir, "add", "README.md").CombinedOutput(); err != nil {
		t.Fatalf("git add: %v (%s)", err, out)
	}
	if out, err := exec.Command("git", "-C", dir, "commit", "-m", "initial").CombinedOutput(); err != nil {
		t.Fatalf("git commit: %v (%s)", err, out)
	}
	if origin != "" {
		if out, err := exec.Command("git", "-C", dir, "remote", "add", "origin", origin).CombinedOutput(); err != nil {
			t.Fatalf("git remote add: %v (%s)", err, out)
		}
	}
	return dir
}
