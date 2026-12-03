package project_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"tallpine.eu/tallpine/backend/internal/apperr"
	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/service/project"
	"tallpine.eu/tallpine/backend/internal/storage/sqlite/sqlitetest"
)

// gitRepoOnBranch creates a real git repository whose initial branch is
// `branch`, used to exercise default-branch detection for non-`main` repos.
func gitRepoOnBranch(t *testing.T, branch string) string {
	t.Helper()
	dir := t.TempDir()
	if out, err := exec.Command("git", "init", "-b", branch, dir).CombinedOutput(); err != nil {
		t.Fatalf("git unavailable: %v (%s)", err, out)
	}
	commitEmpty(t, dir)
	return dir
}

// gitRepoWithOriginHead creates a repo whose remote default (origin/HEAD) points
// at defaultBranch while the working tree is checked out on featureBranch. This
// mirrors a user adding a project while sitting on a feature branch: detection
// must record the remote default, not the active branch.
func gitRepoWithOriginHead(t *testing.T, defaultBranch, featureBranch string) string {
	t.Helper()
	dir := t.TempDir()
	run := func(args ...string) {
		if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v (%s)", args, err, out)
		}
	}
	if out, err := exec.Command("git", "init", "-b", defaultBranch, dir).CombinedOutput(); err != nil {
		t.Fatalf("git unavailable: %v (%s)", err, out)
	}
	run("config", "user.email", "test@example.com")
	run("config", "user.name", "test")
	run("commit", "--allow-empty", "-m", "init")
	// Fabricate a remote-tracking default without a real remote: point
	// refs/remotes/origin/<defaultBranch> at HEAD, then set origin/HEAD to it.
	run("remote", "add", "origin", "https://example.invalid/project.git")
	run("update-ref", "refs/remotes/origin/"+defaultBranch, "HEAD")
	run("symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/"+defaultBranch)
	run("checkout", "-b", featureBranch)
	return dir
}

func TestManager_AddDerivesValidIDFromSpecialCharacterFolderName(t *testing.T) {
	ctx := context.Background()
	m := newManager(t)
	repo := filepath.Join(t.TempDir(), "Café (v2)+web")
	if out, err := exec.Command("git", "init", "-b", "main", repo).CombinedOutput(); err != nil {
		t.Fatalf("git unavailable: %v (%s)", err, out)
	}
	commitEmpty(t, repo)

	proj, err := m.Add(ctx, project.AddInput{Path: repo})
	if err != nil {
		t.Fatalf("Add without an explicit id: %v", err)
	}
	if proj.ID != "cafe-v2-web" {
		t.Fatalf("derived id = %q, want cafe-v2-web", proj.ID)
	}
}

func TestManager_AddDoesNotTreatCurrentBranchAsAutomaticDefault(t *testing.T) {
	ctx := context.Background()
	m := newManager(t)
	repo := gitRepoOnBranch(t, "master")

	proj, err := m.Add(ctx, project.AddInput{Path: repo, ProjectID: ptr("tp")})
	if err != nil {
		t.Fatalf("Add: %v", err)
	}
	// A lone local branch is not authoritative default-branch metadata.
	if proj.DefaultBranch != domain.DefaultBranchAuto {
		t.Fatalf("DefaultBranch = %q, want auto", proj.DefaultBranch)
	}
	if proj.Config != nil {
		t.Fatalf("automatic branch selection should not pin config, got %#v", proj.Config)
	}

	got, err := m.Get(ctx, "tp")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.Project == nil || got.Project.DefaultBranch != domain.DefaultBranchAuto {
		t.Fatalf("Get DefaultBranch = %#v, want auto", got.Project)
	}

	// An explicit config wins over detection.
	mainRepo := gitRepoOnBranch(t, "trunk")
	proj2, err := m.Add(ctx, project.AddInput{
		Path:      mainRepo,
		ProjectID: ptr("tp2"),
		Config:    &domain.ProjectConfig{DefaultBranch: "release"},
	})
	if err != nil {
		t.Fatalf("Add with config: %v", err)
	}
	if proj2.DefaultBranch != "release" {
		t.Fatalf("explicit DefaultBranch = %q, want release", proj2.DefaultBranch)
	}
}

// A repo checked out on a feature branch must NOT report that branch as the
// project default — resolution must prefer the remote default (origin/HEAD), so a
// repo whose origin/HEAD is `main` stays on `main` even when HEAD is elsewhere.
func TestManager_AddPrefersOriginHeadOverCheckedOutBranch(t *testing.T) {
	ctx := context.Background()
	m := newManager(t)
	repo := gitRepoWithOriginHead(t, "main", "fix/pr-attachment")

	proj, err := m.Add(ctx, project.AddInput{Path: repo, ProjectID: ptr("tp")})
	if err != nil {
		t.Fatalf("Add: %v", err)
	}
	// Automatic mode resolves origin/HEAD to main — never the feature branch.
	if proj.DefaultBranch != domain.DefaultBranchName {
		t.Fatalf("DefaultBranch = %q, want %q (not the checked-out feature branch)",
			proj.DefaultBranch, domain.DefaultBranchName)
	}
}

// When origin/HEAD points at a non-main default (e.g. master), automatic mode
// reports that — not the feature branch the user happens to be on.
func TestManager_AddPrefersOriginHeadNonMain(t *testing.T) {
	ctx := context.Background()
	m := newManager(t)
	repo := gitRepoWithOriginHead(t, "master", "fix/pr-attachment")

	proj, err := m.Add(ctx, project.AddInput{Path: repo, ProjectID: ptr("tp")})
	if err != nil {
		t.Fatalf("Add: %v", err)
	}
	if proj.DefaultBranch != "master" {
		t.Fatalf("DefaultBranch = %q, want master (origin/HEAD), not feature branch", proj.DefaultBranch)
	}
}

func TestManager_Add_DisplayNameValidationAndTruncation(t *testing.T) {
	ctx := context.Background()
	m := newManager(t)
	repo := gitRepo(t)

	tooLong := strings.Repeat("a", 101)
	_, err := m.Add(ctx, project.AddInput{
		Path: repo,
		Name: &tooLong,
	})
	wantCode(t, err, "DISPLAY_NAME_TOO_LONG")

	valid24 := "yandex-direct-mcp-plugin"
	p24, err := m.Add(ctx, project.AddInput{
		Path: repo,
		Name: &valid24,
	})
	if err != nil {
		t.Fatalf("Add with 24-char name: %v", err)
	}
	if p24.Name != valid24 {
		t.Fatalf("Add name = %q, want %q", p24.Name, valid24)
	}

	base := t.TempDir()
	longName := strings.Repeat("r", 101)
	longPath := filepath.Join(base, longName)
	if err := os.Mkdir(longPath, 0o755); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("git", "init", "-b", "main", longPath).CombinedOutput(); err != nil {
		t.Fatalf("git unavailable: %v (%s)", err, out)
	}
	if out, err := exec.Command("git", "-C", longPath, "config", "user.email", "test@example.com").CombinedOutput(); err != nil {
		t.Fatalf("git config: %v (%s)", err, out)
	}
	if out, err := exec.Command("git", "-C", longPath, "config", "user.name", "test").CombinedOutput(); err != nil {
		t.Fatalf("git config: %v (%s)", err, out)
	}
	if out, err := exec.Command("git", "-C", longPath, "commit", "--allow-empty", "-m", "init").CombinedOutput(); err != nil {
		t.Fatalf("git commit: %v (%s)", err, out)
	}
	ptrunc, err := m.Add(ctx, project.AddInput{Path: longPath})
	if err != nil {
		t.Fatalf("Add with no explicit name and long basename: %v", err)
	}
	if got, want := utf8.RuneCountInString(ptrunc.Name), 100; got != want {
		t.Fatalf("truncated name runes = %d, want %d (name=%q)", got, want, ptrunc.Name)
	}
	if want := string([]rune(longName)[:100]); ptrunc.Name != want {
		t.Fatalf("truncated name = %q, want %q", ptrunc.Name, want)
	}
}

func TestManager_ReaddAfterRemove(t *testing.T) {
	ctx := context.Background()
	m := newManager(t)
	repo := gitRepo(t)

	if _, err := m.Add(ctx, project.AddInput{Path: repo, ProjectID: ptr("tp")}); err != nil {
		t.Fatalf("first Add: %v", err)
	}
	if _, err := m.Remove(ctx, "tp"); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if _, err := m.Add(ctx, project.AddInput{Path: repo, ProjectID: ptr("tp2")}); err != nil {
		t.Fatalf("re-add same path after remove: %v", err)
	}

	otherRepo := gitRepo(t)
	if _, err := m.Remove(ctx, "tp2"); err != nil {
		t.Fatalf("Remove tp2: %v", err)
	}
	if _, err := m.Add(ctx, project.AddInput{Path: otherRepo, ProjectID: ptr("tp2")}); err != nil {
		t.Fatalf("re-add same id at different path after remove: %v", err)
	}
}
func TestManager_AddValidationAndConflicts(t *testing.T) {
	ctx := context.Background()
	m := newManager(t)

	_, err := m.Add(ctx, project.AddInput{Path: ""})
	wantCode(t, err, "PATH_REQUIRED")

	_, err = m.Add(ctx, project.AddInput{Path: t.TempDir()}) // exists but not a git repo
	wantCode(t, err, "NOT_A_GIT_REPO")

	configureCommitter(t)
	parent := filepath.Join(t.TempDir(), "parent")
	gitRepoWithCommitNoOrigin(t, parent)
	nestedPlain := filepath.Join(parent, "universe")
	if err := os.Mkdir(nestedPlain, 0o755); err != nil {
		t.Fatal(err)
	}
	_, err = m.Add(ctx, project.AddInput{Path: nestedPlain})
	wantCode(t, err, "NOT_A_GIT_REPO")

	unborn := t.TempDir()
	if out, err := exec.Command("git", "init", "-b", "main", unborn).CombinedOutput(); err != nil {
		t.Fatalf("git init unborn: %v (%s)", err, out)
	}
	_, err = m.Add(ctx, project.AddInput{Path: unborn})
	wantCode(t, err, "PROJECT_UNBORN")
	// An embedded ".." passes the id pattern but would yield an invalid git
	// branch (tp/a..b-1) at spawn time; reject it up front as a clear 400.
	_, err = m.Add(ctx, project.AddInput{Path: gitRepo(t), ProjectID: ptr("a..b")})
	wantCode(t, err, "INVALID_PROJECT_ID")

	repoA, repoB := gitRepo(t), gitRepo(t)
	if _, err := m.Add(ctx, project.AddInput{Path: repoA, ProjectID: ptr("shared")}); err != nil {
		t.Fatalf("seed add: %v", err)
	}
	_, err = m.Add(ctx, project.AddInput{Path: repoA, ProjectID: ptr("other")})
	wantCode(t, err, "PATH_ALREADY_REGISTERED")

	_, err = m.Add(ctx, project.AddInput{Path: repoB, ProjectID: ptr("shared")})
	wantCode(t, err, "ID_ALREADY_REGISTERED")
}

func TestManager_AddRejectsEquivalentRepositoryPaths(t *testing.T) {
	for _, aliasFirst := range []bool{false, true} {
		t.Run(fmt.Sprintf("alias-first=%v", aliasFirst), func(t *testing.T) {
			m := newManager(t)
			repo := gitRepo(t)
			alias := filepath.Join(t.TempDir(), "alias")
			if err := os.Symlink(repo, alias); err != nil {
				t.Skipf("symlink unavailable: %v", err)
			}
			first, second := repo, alias
			if aliasFirst {
				first, second = alias, repo
			}
			if _, err := m.Add(context.Background(), project.AddInput{Path: first, ProjectID: ptr("original")}); err != nil {
				t.Fatal(err)
			}
			_, err := m.Add(context.Background(), project.AddInput{Path: second, ProjectID: ptr("duplicate")})
			wantCode(t, err, "PATH_ALREADY_REGISTERED")
			var conflict *apperr.Error
			if !errors.As(err, &conflict) || conflict.Details["existingProjectId"] != "original" {
				t.Fatalf("conflict = %#v", err)
			}
			rows, err := m.List(context.Background())
			if err != nil || len(rows) != 1 {
				t.Fatalf("rows=%v err=%v", rows, err)
			}
		})
	}
}

func TestManager_AddAllocatesUniqueIDForCollidingDerivedIDs(t *testing.T) {
	configureCommitter(t)
	ctx := context.Background()
	store, err := sqlitetest.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	m := project.NewWithDeps(project.Deps{Store: store})

	t.Run("double collision", func(t *testing.T) {
		dir1 := gitRepoWithCommitNoOrigin(t, filepath.Join(t.TempDir(), "work", "app"))
		dir2 := gitRepoWithCommitNoOrigin(t, filepath.Join(t.TempDir(), "clients", "app"))

		p1, err := m.Add(ctx, project.AddInput{Path: dir1})
		if err != nil {
			t.Fatalf("first add: %v", err)
		}
		if p1.ID != "app" {
			t.Fatalf("first project id = %q, want %q", p1.ID, "app")
		}

		p2, err := m.Add(ctx, project.AddInput{Path: dir2})
		if err != nil {
			t.Fatalf("second add: %v", err)
		}
		if p2.ID != "app1" {
			t.Fatalf("second project id = %q, want %q", p2.ID, "app1")
		}
		if p2.Name != "app" {
			t.Fatalf("second project name = %q, want %q", p2.Name, "app")
		}
	})

	t.Run("triple collision", func(t *testing.T) {
		dir1 := gitRepoWithCommitNoOrigin(t, filepath.Join(t.TempDir(), "work", "svc"))
		dir2 := gitRepoWithCommitNoOrigin(t, filepath.Join(t.TempDir(), "clients", "svc"))
		dir3 := gitRepoWithCommitNoOrigin(t, filepath.Join(t.TempDir(), "extra", "svc"))

		p1, err := m.Add(ctx, project.AddInput{Path: dir1})
		if err != nil {
			t.Fatalf("first add: %v", err)
		}
		if p1.ID != "svc" {
			t.Fatalf("first project id = %q, want %q", p1.ID, "svc")
		}

		p2, err := m.Add(ctx, project.AddInput{Path: dir2})
		if err != nil {
			t.Fatalf("second add: %v", err)
		}
		if p2.ID != "svc1" {
			t.Fatalf("second project id = %q, want %q", p2.ID, "svc1")
		}

		p3, err := m.Add(ctx, project.AddInput{Path: dir3})
		if err != nil {
			t.Fatalf("third add: %v", err)
		}
		if p3.ID != "svc2" {
			t.Fatalf("third project id = %q, want %q", p3.ID, "svc2")
		}
		if p3.Name != "svc" {
			t.Fatalf("third project name = %q, want %q", p3.Name, "svc")
		}
	})

	t.Run("archived suffix reuse", func(t *testing.T) {
		dir1 := gitRepoWithCommitNoOrigin(t, filepath.Join(t.TempDir(), "work", "tool"))
		dir2 := gitRepoWithCommitNoOrigin(t, filepath.Join(t.TempDir(), "clients", "tool"))

		p1, err := m.Add(ctx, project.AddInput{Path: dir1})
		if err != nil {
			t.Fatalf("first add: %v", err)
		}
		if p1.ID != "tool" {
			t.Fatalf("first project id = %q, want %q", p1.ID, "tool")
		}

		p2, err := m.Add(ctx, project.AddInput{Path: dir2})
		if err != nil {
			t.Fatalf("second add: %v", err)
		}
		if p2.ID != "tool1" {
			t.Fatalf("second project id = %q, want %q", p2.ID, "tool1")
		}

		if ok, err := store.ArchiveProject(ctx, string(p2.ID), time.Now()); err != nil || !ok {
			t.Fatalf("archive project: ok=%v err=%v", ok, err)
		}

		dir3 := gitRepoWithCommitNoOrigin(t, filepath.Join(t.TempDir(), "extra", "tool"))
		p3, err := m.Add(ctx, project.AddInput{Path: dir3})
		if err != nil {
			t.Fatalf("third add after archive: %v", err)
		}
		if p3.ID != "tool2" {
			t.Fatalf("third project id = %q, want %q (should skip archived tool1)", p3.ID, "tool2")
		}
	})

	t.Run("explicit id collision still errors", func(t *testing.T) {
		dir1 := gitRepoWithCommitNoOrigin(t, filepath.Join(t.TempDir(), "work", "foo"))
		dir2 := gitRepoWithCommitNoOrigin(t, filepath.Join(t.TempDir(), "clients", "foo"))

		if _, err := m.Add(ctx, project.AddInput{Path: dir1, ProjectID: ptr("mine")}); err != nil {
			t.Fatalf("first add: %v", err)
		}
		_, err := m.Add(ctx, project.AddInput{Path: dir2, ProjectID: ptr("mine")})
		wantCode(t, err, "ID_ALREADY_REGISTERED")
	})
}

func TestManager_AddPopulatesRepoOriginURL(t *testing.T) {
	ctx := context.Background()

	for _, tc := range []struct {
		name    string
		setup   func(t *testing.T) string
		wantURL string
	}{
		{
			name:    "git repo with origin populates url",
			setup:   func(t *testing.T) string { return gitRepoWithOrigin(t, "https://github.com/o/r.git") },
			wantURL: "https://github.com/o/r.git",
		},
		{
			name:    "git repo without origin leaves url empty",
			setup:   func(t *testing.T) string { return gitRepo(t) },
			wantURL: "",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := newManager(t)
			path := tc.setup(t)
			proj, err := m.Add(ctx, project.AddInput{Path: path, ProjectID: ptr("p")})
			if err != nil {
				t.Fatalf("Add: %v", err)
			}
			if proj.Repo != tc.wantURL {
				t.Fatalf("Repo = %q, want %q", proj.Repo, tc.wantURL)
			}
		})
	}
}
