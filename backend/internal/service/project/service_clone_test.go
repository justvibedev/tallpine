package project_test

import (
	"context"
	"errors"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/adapters/workspace/gitworktree"
	"tallpine.eu/tallpine/backend/internal/ports"
	"tallpine.eu/tallpine/backend/internal/service/importer"
	"tallpine.eu/tallpine/backend/internal/service/project"
	"tallpine.eu/tallpine/backend/internal/storage/sqlite"
	"tallpine.eu/tallpine/backend/internal/storage/sqlite/sqlitetest"
)

func prepareClone(t *testing.T, m project.Manager, remoteURL string) project.ClonePreparationResult {
	t.Helper()
	prepared, err := m.PrepareClone(context.Background(), project.CloneInput{
		RemoteURL: remoteURL, DestinationParent: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("PrepareClone: %v", err)
	}
	return prepared
}

func cleanupPreparedClone(t *testing.T, m project.Manager, prepared project.ClonePreparationResult) {
	t.Helper()
	if err := m.CleanupPreparedClone(context.Background(), project.ClonePreparationCleanupInput{
		Path: prepared.Path, PreparationID: prepared.PreparationID,
	}); err != nil {
		t.Fatalf("CleanupPreparedClone: %v", err)
	}
	if _, err := os.Stat(prepared.Path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("prepared checkout still exists after cleanup: %v", err)
	}
}

func TestManager_CloneRegistersRepositoryAndPreservesOrigin(t *testing.T) {
	ctx := context.Background()
	m := newManager(t)
	source := gitRepo(t)
	remoteURL := (&url.URL{Scheme: "file", Path: source}).String()
	destinationParent := t.TempDir()

	cloned, err := m.Clone(ctx, project.CloneInput{
		RemoteURL:         remoteURL,
		DestinationParent: destinationParent,
		Name:              ptr("Cloned repository"),
	})
	if err != nil {
		t.Fatalf("Clone: %v", err)
	}
	wantPath := filepath.Join(destinationParent, filepath.Base(source))
	if cloned.Path != wantPath || cloned.Name != "Cloned repository" || cloned.Repo != remoteURL {
		t.Fatalf("Clone returned %#v, want path=%q name=%q repo=%q", cloned, wantPath, "Cloned repository", remoteURL)
	}
	if out, err := exec.Command("git", "-C", wantPath, "rev-parse", "--verify", "HEAD").CombinedOutput(); err != nil {
		t.Fatalf("cloned repository has no checkout: %v (%s)", err, out)
	}
	if listed, err := m.List(ctx); err != nil || len(listed) != 1 || listed[0].Path != wantPath {
		t.Fatalf("List after Clone = %#v, %v", listed, err)
	}
}

func TestManager_PrepareClonePreservesEmptyRepositoryForImportSetup(t *testing.T) {
	ctx := context.Background()
	m := newManager(t)
	emptySource := filepath.Join(t.TempDir(), "empty-repository")
	if out, err := exec.Command("git", "init", "-b", "main", emptySource).CombinedOutput(); err != nil {
		t.Fatalf("git init empty source: %v (%s)", err, out)
	}
	destinationParent := t.TempDir()
	emptyURL := (&url.URL{Scheme: "file", Path: emptySource}).String()

	prepared, err := m.PrepareClone(ctx, project.CloneInput{RemoteURL: emptyURL, DestinationParent: destinationParent})
	if err != nil {
		t.Fatalf("PrepareClone: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(prepared.Path) })
	if prepared.RemoteURL != emptyURL {
		t.Fatalf("PrepareClone remote URL = %q, want %q", prepared.RemoteURL, emptyURL)
	}
	if prepared.PreparationID == "" {
		t.Fatal("PrepareClone preparation ID is empty")
	}
	if _, err := os.Stat(filepath.Join(prepared.Path, ".git")); err != nil {
		t.Fatalf("prepared checkout missing .git: %v", err)
	}
	if listed, err := m.List(ctx); err != nil || len(listed) != 0 {
		t.Fatalf("List after PrepareClone = %#v, %v; preparation must not register", listed, err)
	}
	if err := m.CleanupPreparedClone(ctx, project.ClonePreparationCleanupInput{
		Path: prepared.Path, PreparationID: prepared.PreparationID,
	}); err != nil {
		t.Fatalf("CleanupPreparedClone: %v", err)
	}
	if _, err := os.Stat(prepared.Path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("prepared checkout still exists after cleanup: %v", err)
	}
}

func TestManager_PreparedCloneCanBeCleanedUpAfterAddFailure(t *testing.T) {
	ctx := context.Background()
	source := gitRepo(t)
	remoteURL := (&url.URL{Scheme: "file", Path: source}).String()

	t.Run("input validation", func(t *testing.T) {
		m := newManager(t)
		prepared := prepareClone(t, m, remoteURL)

		invalidID := "not a valid project id"
		_, err := m.Add(ctx, project.AddInput{Path: prepared.Path, ProjectID: &invalidID})
		wantCode(t, err, "INVALID_PROJECT_ID")
		cleanupPreparedClone(t, m, prepared)
	})

	t.Run("store failure", func(t *testing.T) {
		store, err := sqlitetest.Open(t.TempDir())
		if err != nil {
			t.Fatalf("open store: %v", err)
		}
		t.Cleanup(func() { _ = store.Close() })
		m := project.New(failingProjectUpsertStore{Store: store})
		prepared := prepareClone(t, m, remoteURL)

		_, err = m.Add(ctx, project.AddInput{Path: prepared.Path})
		wantCode(t, err, "PROJECT_ADD_FAILED")
		cleanupPreparedClone(t, m, prepared)
	})

	t.Run("clone registration failure", func(t *testing.T) {
		store, err := sqlitetest.Open(t.TempDir())
		if err != nil {
			t.Fatalf("open store: %v", err)
		}
		t.Cleanup(func() { _ = store.Close() })
		m := project.New(failingProjectUpsertStore{Store: store})
		destinationParent := t.TempDir()

		_, err = m.Clone(ctx, project.CloneInput{RemoteURL: remoteURL, DestinationParent: destinationParent})
		wantCode(t, err, "PROJECT_ADD_FAILED")
		clonePath := filepath.Join(destinationParent, filepath.Base(source))
		if _, err := os.Stat(clonePath); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("failed clone registration left checkout behind: %v", err)
		}
	})
}

func TestManager_CleanupPreparedCloneRejectsStalePreparationID(t *testing.T) {
	ctx := context.Background()
	m := newManager(t)
	source := gitRepo(t)
	prepared := prepareClone(t, m, (&url.URL{Scheme: "file", Path: source}).String())

	err := m.CleanupPreparedClone(ctx, project.ClonePreparationCleanupInput{
		Path: prepared.Path, PreparationID: "stale-preparation",
	})
	wantCode(t, err, "CLONE_PREPARATION_MISMATCH")
	if _, err := os.Stat(prepared.Path); err != nil {
		t.Fatalf("stale cleanup removed prepared checkout: %v", err)
	}
	cleanupPreparedClone(t, m, prepared)
}

func TestManager_AddPreparedCloneRejectsStalePreparationID(t *testing.T) {
	ctx := context.Background()
	m := newManager(t)
	source := gitRepo(t)
	prepared := prepareClone(t, m, (&url.URL{Scheme: "file", Path: source}).String())

	_, err := m.Add(ctx, project.AddInput{
		Path: prepared.Path, ClonePreparationID: "stale-preparation",
	})
	wantCode(t, err, "CLONE_PREPARATION_MISMATCH")
	if listed, listErr := m.List(ctx); listErr != nil || len(listed) != 0 {
		t.Fatalf("List after rejected preparation = %#v, %v; want no registration", listed, listErr)
	}
	cleanupPreparedClone(t, m, prepared)
}

func TestManager_CleanupPreparedClonePreservesRegisteredProject(t *testing.T) {
	ctx := context.Background()
	m := newManager(t)
	source := gitRepo(t)
	remoteURL := (&url.URL{Scheme: "file", Path: source}).String()
	destinationParent := t.TempDir()

	prepared, err := m.PrepareClone(ctx, project.CloneInput{RemoteURL: remoteURL, DestinationParent: destinationParent})
	if err != nil {
		t.Fatalf("PrepareClone: %v", err)
	}
	cloned, err := m.Add(ctx, project.AddInput{Path: prepared.Path, ClonePreparationID: prepared.PreparationID})
	if err != nil {
		t.Fatalf("Add: %v", err)
	}
	marker := filepath.Join(cloned.Path, ".git", ".tallpine-clone-prepared")
	if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("successful registration retained preparation marker: %v", err)
	}
	if err := os.WriteFile(marker, []byte(prepared.PreparationID), 0o600); err != nil {
		t.Fatalf("write stale marker: %v", err)
	}

	if err := m.CleanupPreparedClone(ctx, project.ClonePreparationCleanupInput{
		Path: cloned.Path, PreparationID: prepared.PreparationID,
	}); err != nil {
		t.Fatalf("CleanupPreparedClone: %v", err)
	}
	if _, err := os.Stat(cloned.Path); err != nil {
		t.Fatalf("registered project was removed: %v", err)
	}
	if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stale preparation marker still exists: %v", err)
	}
}

func TestManager_PrepareCloneCancellationLeavesNoCheckout(t *testing.T) {
	m := newManager(t)
	source := gitRepo(t)
	remoteURL := (&url.URL{Scheme: "file", Path: source}).String()
	destinationParent := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := m.PrepareClone(ctx, project.CloneInput{RemoteURL: remoteURL, DestinationParent: destinationParent})
	wantCode(t, err, "GIT_CLONE_CANCELLED")
	if _, err := os.Stat(filepath.Join(destinationParent, filepath.Base(source))); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("cancelled clone destination exists: %v", err)
	}
	if temporary, err := filepath.Glob(filepath.Join(destinationParent, ".tallpine-clone-*")); err != nil || len(temporary) != 0 {
		t.Fatalf("temporary clone directories = %#v, %v", temporary, err)
	}
}

func TestManager_PrepareCloneReportsRequestTimeout(t *testing.T) {
	m := newManager(t)
	source := gitRepo(t)
	remoteURL := (&url.URL{Scheme: "file", Path: source}).String()
	ctx, cancel := context.WithDeadline(context.Background(), time.Now())
	defer cancel()

	_, err := m.PrepareClone(ctx, project.CloneInput{RemoteURL: remoteURL, DestinationParent: t.TempDir()})
	wantCode(t, err, "GIT_CLONE_TIMED_OUT")
}

func TestManager_PrepareCloneDoesNotReclaimExistingCheckoutAfterRestart(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()
	store, err := sqlitetest.Open(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	m := project.New(store)
	source := gitRepo(t)
	remoteURL := (&url.URL{Scheme: "file", Path: source}).String()
	parent := t.TempDir()
	in := project.CloneInput{RemoteURL: remoteURL, DestinationParent: parent}
	prepared, err := m.PrepareClone(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	userFile := filepath.Join(prepared.Path, "keep.txt")
	if err := os.WriteFile(userFile, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("git", "-C", prepared.Path, "add", "keep.txt").CombinedOutput(); err != nil {
		t.Fatalf("stage user work: %v (%s)", err, out)
	}
	if out, err := exec.Command("git", "-C", prepared.Path, "-c", "user.name=User", "-c", "user.email=user@example.invalid", "commit", "-m", "User work").CombinedOutput(); err != nil {
		t.Fatalf("commit user work: %v (%s)", err, out)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = sqlite.OpenPreMigrated(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	m = project.New(store)

	_, err = m.PrepareClone(ctx, in)
	wantCode(t, err, "CLONE_DESTINATION_EXISTS")
	check, err := m.CheckCloneDestination(ctx, in)
	if err != nil || !check.Exists || !check.CanUseExisting {
		t.Fatalf("existing checkout should require explicit reuse: %+v, %v", check, err)
	}
	if got, err := os.ReadFile(userFile); err != nil || string(got) != "keep" {
		t.Fatalf("user file after refused preparation = %q, %v", got, err)
	}
	if listed, err := m.List(ctx); err != nil || len(listed) != 0 {
		t.Fatalf("projects before registration = %+v, %v", listed, err)
	}
	if _, err := m.Add(ctx, project.AddInput{Path: prepared.Path, ClonePreparationID: prepared.PreparationID}); err != nil {
		t.Fatalf("register clone with original ownership token: %v", err)
	}
	if listed, err := m.List(ctx); err != nil || len(listed) != 1 {
		t.Fatalf("projects after registration = %+v, %v", listed, err)
	}
	if got, err := os.ReadFile(userFile); err != nil || string(got) != "keep" {
		t.Fatalf("user file after registration = %q, %v", got, err)
	}

	otherParent := t.TempDir()
	in.DestinationParent = otherParent
	prepared, err = m.PrepareClone(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(prepared.Path, ".git", ".tallpine-clone-prepared")
	if out, err := exec.Command("git", "-C", prepared.Path, "remote", "set-url", "origin", "file:///different/repo").CombinedOutput(); err != nil {
		t.Fatalf("set mismatched origin: %v (%s)", err, out)
	}
	_, err = m.PrepareClone(ctx, in)
	wantCode(t, err, "CLONE_DESTINATION_EXISTS")
	if out, err := exec.Command("git", "-C", prepared.Path, "remote", "set-url", "origin", remoteURL).CombinedOutput(); err != nil {
		t.Fatalf("restore origin: %v (%s)", err, out)
	}
	if err := os.WriteFile(marker, []byte("arbitrary-marker"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err = m.PrepareClone(ctx, in)
	wantCode(t, err, "CLONE_DESTINATION_EXISTS")
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	_, err = m.PrepareClone(ctx, in)
	wantCode(t, err, "CLONE_DESTINATION_EXISTS")
	if _, err := os.Stat(prepared.Path); err != nil {
		t.Fatalf("refused checkout was modified or removed: %v", err)
	}
}

func TestManager_CloneRejectsUnsafeURLsAndExistingDestination(t *testing.T) {
	ctx := context.Background()
	m := newManager(t)
	destinationParent := t.TempDir()

	for _, tc := range []struct {
		name, remoteURL, code string
	}{
		{name: "plain path", remoteURL: "owner/repository", code: "INVALID_GIT_URL"},
		{name: "unsupported helper", remoteURL: "ext::sh -c exploit", code: "INVALID_GIT_URL"},
		{name: "embedded credential", remoteURL: "https://token@github.com/acme/repository.git", code: "GIT_URL_CONTAINS_CREDENTIALS"},
		{name: "credential query", remoteURL: "https://github.com/acme/repository.git?access_token=secret", code: "GIT_URL_CONTAINS_CREDENTIALS"},
		{name: "ssh password", remoteURL: "ssh://git:secret@github.com/acme/repository.git", code: "GIT_URL_CONTAINS_CREDENTIALS"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := m.Clone(ctx, project.CloneInput{RemoteURL: tc.remoteURL, DestinationParent: destinationParent})
			wantCode(t, err, tc.code)
		})
	}

	existing := filepath.Join(destinationParent, "repository")
	if err := os.Mkdir(existing, 0o755); err != nil {
		t.Fatal(err)
	}
	sentinel := filepath.Join(existing, "keep.txt")
	if err := os.WriteFile(sentinel, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := m.Clone(ctx, project.CloneInput{
		RemoteURL:         "https://github.com/acme/repository.git",
		DestinationParent: destinationParent,
	})
	wantCode(t, err, "CLONE_DESTINATION_EXISTS")
	if got, err := os.ReadFile(sentinel); err != nil || string(got) != "keep" {
		t.Fatalf("existing destination changed: %q, %v", got, err)
	}
}

func TestManager_CloneCleansUpFailedAndEmptyCheckouts(t *testing.T) {
	ctx := context.Background()
	m := newManager(t)
	destinationParent := t.TempDir()

	missing := filepath.Join(t.TempDir(), "missing-repository")
	missingURL := (&url.URL{Scheme: "file", Path: missing}).String()
	_, err := m.Clone(ctx, project.CloneInput{RemoteURL: missingURL, DestinationParent: destinationParent})
	wantCode(t, err, "GIT_CLONE_FAILED")
	if _, err := os.Stat(filepath.Join(destinationParent, "missing-repository")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("failed clone destination still exists: %v", err)
	}

	emptySource := filepath.Join(t.TempDir(), "empty-repository")
	if out, err := exec.Command("git", "init", "-b", "main", emptySource).CombinedOutput(); err != nil {
		t.Fatalf("git init empty source: %v (%s)", err, out)
	}
	emptyURL := (&url.URL{Scheme: "file", Path: emptySource}).String()
	_, err = m.Clone(ctx, project.CloneInput{RemoteURL: emptyURL, DestinationParent: destinationParent})
	wantCode(t, err, "CLONE_EMPTY_REPOSITORY")
	if _, err := os.Stat(filepath.Join(destinationParent, "empty-repository")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("empty clone destination still exists: %v", err)
	}
	if temporary, err := filepath.Glob(filepath.Join(destinationParent, ".tallpine-clone-*")); err != nil || len(temporary) != 0 {
		t.Fatalf("temporary clone directories = %#v, %v", temporary, err)
	}
}

func TestPrepareCloneCreatesDestinationParents(t *testing.T) {
	m := newManager(t)
	source := gitRepo(t)
	parent := filepath.Join(t.TempDir(), "Projects", "new folder")
	prepared, err := m.PrepareClone(context.Background(), project.CloneInput{
		RemoteURL: (&url.URL{Scheme: "file", Path: source}).String(), DestinationParent: parent,
	})
	if err != nil {
		t.Fatalf("PrepareClone: %v", err)
	}
	if prepared.Path != filepath.Join(parent, filepath.Base(source)) {
		t.Fatalf("unexpected clone path %q", prepared.Path)
	}
	if out, err := exec.Command("git", "-C", prepared.Path, "rev-parse", "--verify", "HEAD").CombinedOutput(); err != nil {
		t.Fatalf("clone missing commit: %v (%s)", err, out)
	}
}

func TestEmptyCloneOnboardingCreatesFirstWorkspace(t *testing.T) {
	for _, branch := range []string{"main", "trunk"} {
		t.Run(branch, func(t *testing.T) {
			ctx := context.Background()
			m := newManager(t)
			origin := filepath.Join(t.TempDir(), "empty.git")
			if out, err := exec.Command("git", "init", "--bare", "-b", branch, origin).CombinedOutput(); err != nil {
				t.Fatalf("init remote: %v (%s)", err, out)
			}
			prepared, err := m.PrepareClone(ctx, project.CloneInput{
				RemoteURL:         (&url.URL{Scheme: "file", Path: origin}).String(),
				DestinationParent: filepath.Join(t.TempDir(), "Projects"),
			})
			if err != nil {
				t.Fatalf("prepare clone: %v", err)
			}
			// Select the advertised unborn branch explicitly for Git versions that
			// do not negotiate an empty remote's HEAD during clone.
			if out, err := exec.Command("git", "-C", prepared.Path, "symbolic-ref", "HEAD", "refs/heads/"+branch).CombinedOutput(); err != nil {
				t.Fatalf("select initial branch: %v (%s)", err, out)
			}
			setup, err := importer.New().PrepareGit(ctx, importer.GitPreparationInput{
				ImportKind: importer.ImportKindProject, Path: prepared.Path,
				ApprovedActions:  []string{importer.GitPreparationActionCommit},
				InitialCommitMsg: "Start project",
			})
			if err != nil || setup.Validation.NextStep != importer.ImportNextStepContinue {
				t.Fatalf("prepare git: %#v, %v", setup, err)
			}
			registered, err := m.Add(ctx, project.AddInput{Path: prepared.Path, ClonePreparationID: prepared.PreparationID})
			if err != nil {
				t.Fatalf("register: %v", err)
			}
			if registered.DefaultBranch != branch {
				t.Fatalf("registered default = %q, want %q", registered.DefaultBranch, branch)
			}
			ws, err := gitworktree.New(gitworktree.Options{
				ManagedRoot: t.TempDir(), RepoResolver: gitworktree.StaticRepoResolver{registered.ID: registered.Path},
			})
			if err != nil {
				t.Fatal(err)
			}
			info, err := ws.Create(ctx, ports.WorkspaceConfig{ProjectID: registered.ID, SessionID: "first", Branch: "tp/first"})
			if err != nil {
				t.Fatalf("first workspace: %v", err)
			}
			if out, err := exec.Command("git", "-C", info.Path, "log", "-1", "--format=%s").CombinedOutput(); err != nil || strings.TrimSpace(string(out)) != "Start project" {
				t.Fatalf("first workspace commit: %s, %v", out, err)
			}
		})
	}
}

func TestCloneDestinationPreflightPreservesExistingFolders(t *testing.T) {
	m := newManager(t)
	ctx := context.Background()
	source := gitRepo(t)
	remoteURL := (&url.URL{Scheme: "file", Path: source}).String()
	parent := t.TempDir()
	in := project.CloneInput{RemoteURL: remoteURL, DestinationParent: parent}
	check, err := m.CheckCloneDestination(ctx, in)
	if err != nil || check.Exists || check.Path != filepath.Join(parent, filepath.Base(source)) {
		t.Fatalf("available destination: %+v, %v", check, err)
	}
	if err := os.MkdirAll(check.Path, 0o750); err != nil {
		t.Fatal(err)
	}
	keep := filepath.Join(check.Path, "keep.txt")
	if err := os.WriteFile(keep, []byte("do not change"), 0o600); err != nil {
		t.Fatal(err)
	}
	check, err = m.CheckCloneDestination(ctx, in)
	if err != nil || !check.Exists || check.CanUseExisting {
		t.Fatalf("conflicting folder: %+v, %v", check, err)
	}
	_, err = m.PrepareClone(ctx, in)
	wantCode(t, err, "CLONE_DESTINATION_EXISTS")
	if data, err := os.ReadFile(keep); err != nil || string(data) != "do not change" {
		t.Fatalf("existing content changed: %q, %v", data, err)
	}
}

func TestCloneDestinationPreflightRecognizesPreparedAndRegisteredCheckout(t *testing.T) {
	m := newManager(t)
	ctx := context.Background()
	source := gitRepo(t)
	remoteURL := (&url.URL{Scheme: "file", Path: source}).String()
	in := project.CloneInput{RemoteURL: remoteURL, DestinationParent: t.TempDir()}
	prepared, err := m.PrepareClone(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	check, err := m.CheckCloneDestination(ctx, in)
	if err != nil || !check.Exists || !check.CanUseExisting {
		t.Fatalf("prepared clone should require explicit reuse: %+v, %v", check, err)
	}
	if _, err := m.Add(ctx, project.AddInput{Path: prepared.Path, ClonePreparationID: prepared.PreparationID}); err != nil {
		t.Fatal(err)
	}
	check, err = m.CheckCloneDestination(ctx, in)
	if err != nil || !check.Exists || !check.CanUseExisting {
		t.Fatalf("registered checkout: %+v, %v", check, err)
	}
}

func TestPreparedCloneRegistrationRetryFindsRegisteredProject(t *testing.T) {
	m := newManager(t)
	source := gitRepo(t)
	prepared := prepareClone(t, m, (&url.URL{Scheme: "file", Path: source}).String())
	in := project.AddInput{Path: prepared.Path, ClonePreparationID: prepared.PreparationID}
	if _, err := m.Add(t.Context(), in); err != nil {
		t.Fatal(err)
	}
	_, err := m.Add(t.Context(), in)
	wantCode(t, err, "PATH_ALREADY_REGISTERED")
}

func TestKeepPreparedCloneReleasesCleanupOwnership(t *testing.T) {
	m := newManager(t)
	source := gitRepo(t)
	in := project.CloneInput{RemoteURL: (&url.URL{Scheme: "file", Path: source}).String(), DestinationParent: t.TempDir()}
	prepared, err := m.PrepareClone(t.Context(), in)
	if err != nil {
		t.Fatal(err)
	}
	cleanup := project.ClonePreparationCleanupInput{Path: prepared.Path, PreparationID: prepared.PreparationID, KeepCheckout: true}
	if err := m.CleanupPreparedClone(t.Context(), cleanup); err != nil {
		t.Fatal(err)
	}
	keep := filepath.Join(prepared.Path, "user-edit.txt")
	if err := os.WriteFile(keep, []byte("keep my work"), 0o600); err != nil {
		t.Fatal(err)
	}
	check, err := m.CheckCloneDestination(t.Context(), in)
	if err != nil || !check.Exists || !check.CanUseExisting {
		t.Fatalf("kept checkout must require explicit reuse: %+v, %v", check, err)
	}
	_, err = m.PrepareClone(t.Context(), in)
	wantCode(t, err, "CLONE_DESTINATION_EXISTS")
	cleanup.KeepCheckout = false
	if err := m.CleanupPreparedClone(t.Context(), cleanup); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(keep); err != nil || string(data) != "keep my work" {
		t.Fatalf("released checkout was modified: %q, %v", data, err)
	}
}
