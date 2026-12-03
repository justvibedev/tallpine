package importer

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestValidateProjectImportReadyRepositoryContinues(t *testing.T) {
	ctx := context.Background()
	repo := gitRepoWithOrigin(t)
	svc := New()

	result, err := svc.Validate(ctx, ImportValidationInput{ImportKind: ImportKindProject, Path: repo})
	if err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if !result.IsValid || result.NextStep != ImportNextStepContinue {
		t.Fatalf("result = %#v, want valid continue", result)
	}
	if !result.Root.IsRepo || !result.Root.HasCommit || !result.Root.HasOrigin || len(result.Root.RequiredActions) != 0 {
		t.Fatalf("root status = %#v, want ready git repo", result.Root)
	}
	if result.Warning != "" {
		t.Fatalf("warning = %q, want none", result.Warning)
	}
}

func TestValidateProjectImportPlainFolderNeedsPreparation(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	svc := New()

	result, err := svc.Validate(ctx, ImportValidationInput{ImportKind: ImportKindProject, Path: root})
	if err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if !result.IsValid || result.NextStep != ImportNextStepPrepareGit {
		t.Fatalf("result = %#v, want prepare_git", result)
	}
	wantActions(t, result.Root.RequiredActions, []string{GitPreparationActionInit, GitPreparationActionCommit})
	if _, err := os.Stat(filepath.Join(root, ".git")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Validate mutated git metadata: %v", err)
	}
}

func TestValidateProjectImportMissingPathReturnsBlockingError(t *testing.T) {
	ctx := context.Background()
	missing := filepath.Join(t.TempDir(), "missing")
	svc := New()

	result, err := svc.Validate(ctx, ImportValidationInput{ImportKind: ImportKindProject, Path: missing})
	if err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if result.IsValid || result.NextStep != ImportNextStepError {
		t.Fatalf("result = %#v, want invalid error", result)
	}
	wantActions(t, result.BlockingErrors, []string{"INVALID_PATH"})
	if _, err := os.Stat(missing); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Validate created missing path: %v", err)
	}
}

func TestValidateProjectImportRejectsFilePath(t *testing.T) {
	path := filepath.Join(t.TempDir(), "README.md")
	if err := os.WriteFile(path, []byte("not a directory\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	svc := New()

	result, err := svc.Validate(context.Background(), ImportValidationInput{ImportKind: ImportKindProject, Path: path})
	if err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if result.IsValid || result.NextStep != ImportNextStepError {
		t.Fatalf("result = %#v, want path-not-directory error", result)
	}
	wantActions(t, result.BlockingErrors, []string{"PATH_NOT_DIRECTORY"})
}

func TestValidateProjectImportRejectsTallpineStatePath(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	statePath := filepath.Join(home, ".tallpine", "data")
	if err := os.MkdirAll(statePath, 0o750); err != nil {
		t.Fatal(err)
	}

	svc := New()
	result, err := svc.Validate(context.Background(), ImportValidationInput{ImportKind: ImportKindProject, Path: statePath})
	if err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if result.IsValid || result.NextStep != ImportNextStepError {
		t.Fatalf("result = %#v, want unsafe-path error", result)
	}
	wantActions(t, result.BlockingErrors, []string{"IMPORT_PATH_UNSAFE"})
}

func TestValidateProjectImportUnbornRepositoryNeedsCommitAndRemote(t *testing.T) {
	ctx := context.Background()
	repo := filepath.Join(t.TempDir(), "repo")
	if out, err := exec.Command("git", "init", "-b", "main", repo).CombinedOutput(); err != nil {
		t.Fatalf("git init unborn: %v (%s)", err, out)
	}
	svc := New()

	result, err := svc.Validate(ctx, ImportValidationInput{ImportKind: ImportKindProject, Path: repo})
	if err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if !result.IsValid || result.NextStep != ImportNextStepPrepareGit || !result.Root.IsRepo || result.Root.HasCommit {
		t.Fatalf("result = %#v, want unborn repo needing preparation", result)
	}
	wantActions(t, result.Root.RequiredActions, []string{GitPreparationActionCommit})
}

func TestValidateProjectImportParentWithChildReposChoosesImportKind(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	child := filepath.Join(root, "child")
	gitRepoWithCommitNoOrigin(t, child)
	svc := New()

	result, err := svc.Validate(ctx, ImportValidationInput{ImportKind: ImportKindProject, Path: root})
	if err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if !result.IsValid || result.NextStep != ImportNextStepChooseImportKind || len(result.ChildRepos) != 1 {
		t.Fatalf("result = %#v, want child repo choice", result)
	}
	if result.ChildRepos[0].RepoPath != child || !result.ChildRepos[0].IsRepo {
		t.Fatalf("childRepos = %#v, want direct child repo", result.ChildRepos)
	}
	if _, err := os.Stat(filepath.Join(root, ".git")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Validate mutated parent git metadata: %v", err)
	}
	if result.Warning != "" {
		t.Fatalf("warning = %q, want none when import kind must still be chosen", result.Warning)
	}
}

func TestValidateProjectImportRejectsDetachedHead(t *testing.T) {
	ctx := context.Background()
	repo := gitRepoWithOrigin(t)
	out, err := exec.Command("git", "-C", repo, "rev-parse", "HEAD").Output()
	if err != nil {
		t.Fatalf("rev-parse HEAD: %v", err)
	}
	if out, err := exec.Command("git", "-C", repo, "checkout", "--detach", strings.TrimSpace(string(out))).CombinedOutput(); err != nil {
		t.Fatalf("checkout --detach: %v (%s)", err, out)
	}
	svc := New()

	result, err := svc.Validate(ctx, ImportValidationInput{ImportKind: ImportKindProject, Path: repo})
	if err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if result.IsValid || result.NextStep != ImportNextStepError || len(result.BlockingErrors) != 1 || result.BlockingErrors[0] != "DETACHED_HEAD" {
		t.Fatalf("result = %#v, want detached-head error", result)
	}
}

func TestValidateProjectImportRejectsBareRepository(t *testing.T) {
	ctx := context.Background()
	repo := filepath.Join(t.TempDir(), "bare.git")
	if out, err := exec.Command("git", "init", "--bare", repo).CombinedOutput(); err != nil {
		t.Fatalf("git init --bare: %v (%s)", err, out)
	}
	svc := New()

	result, err := svc.Validate(ctx, ImportValidationInput{ImportKind: ImportKindProject, Path: repo})
	if err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if result.IsValid || result.NextStep != ImportNextStepError {
		t.Fatalf("result = %#v, want bare-repository error", result)
	}
	wantActions(t, result.BlockingErrors, []string{"BARE_REPOSITORY"})
}

func TestValidateProjectImportRootWithOriginAndChildReposWarnsProjectImport(t *testing.T) {
	ctx := context.Background()
	root := gitRepoWithOrigin(t)
	child := filepath.Join(root, "child")
	gitRepoWithCommitNoOrigin(t, child)
	svc := New()

	result, err := svc.Validate(ctx, ImportValidationInput{ImportKind: ImportKindProject, Path: root})
	if err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if !result.IsValid || result.NextStep != ImportNextStepContinue {
		t.Fatalf("result = %#v, want valid continue", result)
	}
	if len(result.ChildRepos) != 1 || result.ChildRepos[0].RepoPath != child {
		t.Fatalf("childRepos = %#v, want direct child repo", result.ChildRepos)
	}
	if result.Warning == "" {
		t.Fatal("warning = empty, want project import warning")
	}
	if got, want := result.Warning, "Selected folder has direct child repositories, but because the root repository already has an origin remote Tallpine will import it as a project, not a workspace."; got != want {
		t.Fatalf("warning = %q, want %q", got, want)
	}
}

func TestValidateProjectImportRootWithoutOriginAndChildReposDoesNotWarn(t *testing.T) {
	ctx := context.Background()
	root := filepath.Join(t.TempDir(), "repo")
	gitRepoWithCommitNoOrigin(t, root)
	child := filepath.Join(root, "child")
	gitRepoWithCommitNoOrigin(t, child)
	svc := New()

	result, err := svc.Validate(ctx, ImportValidationInput{ImportKind: ImportKindProject, Path: root})
	if err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if !result.IsValid || result.NextStep != ImportNextStepContinue {
		t.Fatalf("result = %#v, want continue", result)
	}
	if result.Warning != "" {
		t.Fatalf("warning = %q, want none without root origin", result.Warning)
	}
}

func gitRepoWithOrigin(t *testing.T) string {
	t.Helper()
	return gitRepoWithCommitWithOrigin(t, t.TempDir(), "https://example.invalid/original.git")
}

func gitRepoWithCommitNoOrigin(t *testing.T, dir string) {
	t.Helper()
	gitRepoWithCommitWithOrigin(t, dir, "")
}

func gitRepoWithCommitWithOrigin(t *testing.T, dir, origin string) string {
	t.Helper()
	if out, err := exec.Command("git", "init", "-b", "main", dir).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v (%s)", err, out)
	}
	if out, err := exec.Command("git", "-C", dir, "-c", "user.email=tallpine@example.com", "-c", "user.name=Tallpine Test", "commit", "--allow-empty", "-m", "initial").CombinedOutput(); err != nil {
		t.Fatalf("git commit: %v (%s)", err, out)
	}
	if origin != "" {
		if out, err := exec.Command("git", "-C", dir, "remote", "add", "origin", origin).CombinedOutput(); err != nil {
			t.Fatalf("git remote add: %v (%s)", err, out)
		}
	}
	return dir
}

func wantActions(t *testing.T, got, want []string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("actions = %#v, want %#v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("actions = %#v, want %#v", got, want)
		}
	}
}

func wantEventActions(t *testing.T, got []GitPreparationEvent, want []string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("events = %#v, want actions %#v", got, want)
	}
	for i := range want {
		if got[i].Action != want[i] {
			t.Fatalf("events = %#v, want actions %#v", got, want)
		}
	}
}
