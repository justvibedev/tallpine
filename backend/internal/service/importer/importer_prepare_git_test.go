package importer

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"

	"tallpine.eu/tallpine/backend/internal/apperr"
)

func TestPrepareGitProjectImportCommitsExistingFolderContents(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("existing project\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	svc := New()

	result, err := svc.PrepareGit(ctx, GitPreparationInput{
		ImportKind:      ImportKindProject,
		Path:            root,
		ApprovedActions: []string{GitPreparationActionInit, GitPreparationActionCommit, GitPreparationActionCreateRemoteRepository},
		RemoteURL:       "https://example.invalid/existing.git",
	})
	if err != nil {
		t.Fatalf("PrepareGit: %v", err)
	}
	if result.Validation.NextStep != ImportNextStepContinue {
		t.Fatalf("validation = %#v, want continue", result.Validation)
	}
	if out, err := exec.Command("git", "-C", root, "show", "HEAD:README.md").CombinedOutput(); err != nil || string(out) != "existing project\n" {
		t.Fatalf("committed README = %q, %v", out, err)
	}
}

func TestPrepareGitRequiresApprovalBeforeMutation(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	svc := New()

	_, err := svc.PrepareGit(ctx, GitPreparationInput{
		ImportKind:      ImportKindProject,
		Path:            root,
		ApprovedActions: []string{GitPreparationActionInit},
		RemoteURL:       "https://example.invalid/repo.git",
	})
	wantCode(t, err, "IMPORT_ACTION_APPROVAL_REQUIRED")
	if _, err := os.Stat(filepath.Join(root, ".git")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("PrepareGit mutated without full approval: %v", err)
	}
}

func TestPrepareGitRejectsInvalidRemoteBeforeMutation(t *testing.T) {
	tests := []struct {
		name      string
		remoteURL string
		code      string
	}{
		{name: "malformed", remoteURL: "not a remote", code: "INVALID_GIT_URL"},
		{name: "hostless HTTPS", remoteURL: "https:///owner/repo.git", code: "INVALID_GIT_URL"},
		{name: "hostless SSH", remoteURL: "ssh:///owner/repo.git", code: "INVALID_GIT_URL"},
		{name: "hostless Git", remoteURL: "git:///owner/repo.git", code: "INVALID_GIT_URL"},
		{name: "HTTPS username", remoteURL: "https://token@github.com/acme/repository.git", code: "GIT_URL_CONTAINS_CREDENTIALS"},
		{name: "HTTPS password", remoteURL: "https://user:secret@github.com/acme/repository.git", code: "GIT_URL_CONTAINS_CREDENTIALS"},
		{name: "SSH password", remoteURL: "ssh://git:secret@github.com/acme/repository.git", code: "GIT_URL_CONTAINS_CREDENTIALS"},
		{name: "Git userinfo", remoteURL: "git://token@git.example.test/acme/repository.git", code: "GIT_URL_CONTAINS_CREDENTIALS"},
		{name: "file userinfo", remoteURL: "file://token@localhost/tmp/acme/repository.git", code: "GIT_URL_CONTAINS_CREDENTIALS"},
		{name: "access token query", remoteURL: "https://github.com/acme/repository.git?access_token=secret", code: "GIT_URL_CONTAINS_CREDENTIALS"},
		{name: "generic token query", remoteURL: "https://github.com/acme/repository.git?token=secret", code: "GIT_URL_CONTAINS_CREDENTIALS"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			svc := New()

			_, err := svc.PrepareGit(context.Background(), GitPreparationInput{
				ImportKind:      ImportKindProject,
				Path:            root,
				ApprovedActions: []string{GitPreparationActionInit, GitPreparationActionCommit, GitPreparationActionCreateRemoteRepository},
				RemoteURL:       tc.remoteURL,
			})
			wantCode(t, err, tc.code)
			if _, err := os.Stat(filepath.Join(root, ".git")); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("PrepareGit mutated before rejecting remote: %v", err)
			}
		})
	}
}

func TestValidImportRemoteURLPreservesSupportedCredentialFreeForms(t *testing.T) {
	for _, remoteURL := range []string{
		"https://github.com/acme/repository.git",
		"http://git.example.test/acme/repository.git",
		"ssh://git@github.com/acme/repository.git",
		"git://github.com/acme/repository.git",
		"git@github.com:acme/repository.git",
		"file:///tmp/acme/repository.git",
	} {
		t.Run(remoteURL, func(t *testing.T) {
			if err := validateImportRemoteURL(remoteURL); err != nil {
				t.Fatalf("validateImportRemoteURL(%q) = %v, want nil", remoteURL, err)
			}
		})
	}
}

func TestPrepareGitRunsApprovedMissingActionsInOrder(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	svc := New()

	result, err := svc.PrepareGit(ctx, GitPreparationInput{
		ImportKind: ImportKindProject,
		Path:       root,
		ApprovedActions: []string{
			GitPreparationActionInit,
			GitPreparationActionCommit,
			GitPreparationActionCreateRemoteRepository,
		},
		RemoteURL: "https://example.invalid/repo.git",
	})
	if err != nil {
		t.Fatalf("PrepareGit: %v", err)
	}
	if result.Validation.NextStep != ImportNextStepContinue || !result.Validation.Root.HasCommit || !result.Validation.Root.HasOrigin {
		t.Fatalf("validation = %#v, want ready repository", result.Validation)
	}
	wantEventActions(t, result.Events, []string{
		GitPreparationActionInit,
		GitPreparationActionInit,
		GitPreparationActionInit,
		GitPreparationActionCommit,
		GitPreparationActionCommit,
		GitPreparationActionCommit,
		GitPreparationActionCreateRemoteRepository,
		GitPreparationActionCreateRemoteRepository,
		GitPreparationActionCreateRemoteRepository,
	})
	if out, err := exec.Command("git", "-C", root, "remote", "get-url", "origin").CombinedOutput(); err != nil || string(out) != "https://example.invalid/repo.git\n" {
		t.Fatalf("origin = %q, %v", out, err)
	}
}

func TestPrepareGitProjectImportCreatesPublicGitHubRepository(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	if out, err := exec.Command("git", "init", "-b", "main", root).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v (%s)", err, out)
	}
	if out, err := exec.Command("git", "-C", root, "-c", "user.email=tallpine@example.com", "-c", "user.name=Tallpine Test", "commit", "--allow-empty", "-m", "initial").CombinedOutput(); err != nil {
		t.Fatalf("git commit: %v (%s)", err, out)
	}
	var gotDir string
	var gotArgs []string
	originalGhOutput := importGhOutputFunc
	importGhOutputFunc = func(_ context.Context, dir string, args ...string) (string, error) {
		gotDir = dir
		gotArgs = append([]string(nil), args...)
		return "", nil
	}
	var gitCalls [][]string
	originalGitOutput := importGitOutputFunc
	importGitOutputFunc = func(ctx context.Context, dir string, args ...string) (string, error) {
		if len(args) > 0 && args[0] == "push" {
			gitCalls = append(gitCalls, append([]string(nil), args...))
			setTestUpstream(t, dir)
			return "", nil
		}
		if isImportGitMutation(args) {
			gitCalls = append(gitCalls, append([]string(nil), args...))
		}
		return originalGitOutput(ctx, dir, args...)
	}
	t.Cleanup(func() { importGhOutputFunc = originalGhOutput })
	t.Cleanup(func() { importGitOutputFunc = originalGitOutput })
	svc := New()

	private := false
	result, err := svc.PrepareGit(ctx, GitPreparationInput{
		ImportKind:      ImportKindProject,
		Path:            root,
		ApprovedActions: []string{GitPreparationActionCreateRemoteRepository},
		GitHubRepository: &GitHubRepositoryPreparation{
			Owner:   "octo",
			Name:    "project",
			Private: &private,
		},
	})
	if err != nil {
		t.Fatalf("PrepareGit: %v", err)
	}
	if result.Validation.NextStep != ImportNextStepContinue || !result.Validation.Root.HasOrigin {
		t.Fatalf("validation = %#v, want ready repository", result.Validation)
	}
	if gotDir != root {
		t.Fatalf("gh dir = %q, want %q", gotDir, root)
	}
	wantArgs := []string{"repo", "create", "octo/project", "--public"}
	wantActions(t, gotArgs, wantArgs)
	wantGitCalls := [][]string{
		{"remote", "add", "origin", "https://github.com/octo/project.git"},
		{"config", "--local", importGitHubRepositoryConfigKey, "octo/project"},
		{"push", "-u", "origin", "HEAD"},
	}
	if !reflect.DeepEqual(gitCalls, wantGitCalls) {
		t.Fatalf("git calls = %#v, want %#v", gitCalls, wantGitCalls)
	}
}

func TestPrepareGitStepwiseCompletesInThreeCalls(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	svc := New()
	request := GitPreparationInput{
		ImportKind: ImportKindProject,
		Path:       root,
		ApprovedActions: []string{
			GitPreparationActionInit,
			GitPreparationActionCommit,
			GitPreparationActionCreateRemoteRepository,
		},
		RemoteURL: "https://example.invalid/repo.git",
		Stepwise:  true,
	}

	for index, wantAction := range []string{GitPreparationActionInit, GitPreparationActionCommit, GitPreparationActionCreateRemoteRepository} {
		result, err := svc.PrepareGit(ctx, request)
		if err != nil {
			t.Fatalf("PrepareGit call %d: %v", index+1, err)
		}
		wantEventActions(t, result.Events, []string{wantAction, wantAction, wantAction})
		if index == 0 {
			if !result.Validation.Root.IsRepo || result.Validation.Root.HasCommit || result.Validation.Root.HasOrigin {
				t.Fatalf("first validation = %#v, want only git init complete", result.Validation)
			}
			wantActions(t, result.Validation.Root.RequiredActions, []string{GitPreparationActionCommit, GitPreparationActionCreateRemoteRepository})
		}
		if index < 2 && result.Validation.NextStep != ImportNextStepPrepareGit {
			t.Fatalf("call %d validation = %#v, want prepare_git", index+1, result.Validation)
		}
		if index == 2 && result.Validation.NextStep != ImportNextStepContinue {
			t.Fatalf("final validation = %#v, want continue", result.Validation)
		}
	}
}

func TestPrepareGitStepwiseValidatesFullApprovalBeforeMutation(t *testing.T) {
	root := t.TempDir()
	svc := New()

	_, err := svc.PrepareGit(context.Background(), GitPreparationInput{
		ImportKind:      ImportKindProject,
		Path:            root,
		ApprovedActions: []string{GitPreparationActionInit},
		RemoteURL:       "https://example.invalid/repo.git",
		Stepwise:        true,
	})
	if err == nil {
		t.Fatal("PrepareGit succeeded without approval for the full plan")
	}
	if _, statErr := os.Stat(filepath.Join(root, ".git")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("PrepareGit mutated before validating the full plan: %v", statErr)
	}
}

func TestPrepareGitStepwiseRetryResumesAtMissingAction(t *testing.T) {
	ctx := context.Background()
	repo := filepath.Join(t.TempDir(), "repo")
	if out, err := exec.Command("git", "init", "-b", "main", repo).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v (%s)", err, out)
	}
	hook := filepath.Join(repo, ".git", "hooks", "pre-commit")
	if err := os.WriteFile(hook, []byte("#!/bin/sh\nexit 1\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	svc := New()
	request := GitPreparationInput{
		ImportKind:      ImportKindProject,
		Path:            repo,
		ApprovedActions: []string{GitPreparationActionCommit, GitPreparationActionCreateRemoteRepository},
		RemoteURL:       "https://example.invalid/retry.git",
		Stepwise:        true,
	}

	failed, err := svc.PrepareGit(ctx, request)
	if err != nil {
		t.Fatalf("PrepareGit failed attempt: %v", err)
	}
	if len(failed.Events) != 3 || failed.Events[2].Action != GitPreparationActionCommit || failed.Events[2].State != GitPreparationEventError {
		t.Fatalf("events = %#v, want commit failure", failed.Events)
	}
	if err := os.WriteFile(hook, []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	retried, err := svc.PrepareGit(ctx, request)
	if err != nil {
		t.Fatalf("PrepareGit retry: %v", err)
	}
	wantEventActions(t, retried.Events, []string{
		GitPreparationActionCommit,
		GitPreparationActionCommit,
		GitPreparationActionCommit,
	})
	if retried.Validation.Root.HasOrigin {
		t.Fatalf("retry ran more than the failed commit step: %#v", retried.Validation)
	}
}

func TestPrepareGitDoesNotOverwriteExistingOrigin(t *testing.T) {
	ctx := context.Background()
	repo := gitRepoWithOrigin(t)
	svc := New()

	result, err := svc.PrepareGit(ctx, GitPreparationInput{
		ImportKind:      ImportKindProject,
		Path:            repo,
		ApprovedActions: []string{GitPreparationActionCreateRemoteRepository},
		RemoteURL:       "https://example.invalid/new.git",
	})
	if err != nil {
		t.Fatalf("PrepareGit: %v", err)
	}
	if len(result.Events) != 0 {
		t.Fatalf("events = %#v, want no missing actions", result.Events)
	}
	if out, err := exec.Command("git", "-C", repo, "remote", "get-url", "origin").CombinedOutput(); err != nil || string(out) != "https://example.invalid/original.git\n" {
		t.Fatalf("origin = %q, %v", out, err)
	}
}

func TestPrepareGitAddsOnlyMissingOriginToCommittedRepository(t *testing.T) {
	ctx := context.Background()
	repo := gitRepoWithCommitWithOrigin(t, t.TempDir(), "")
	headBefore, err := exec.Command("git", "-C", repo, "rev-parse", "HEAD").CombinedOutput()
	if err != nil {
		t.Fatalf("rev-parse HEAD: %v (%s)", err, headBefore)
	}
	svc := New()

	before, err := svc.Validate(ctx, ImportValidationInput{ImportKind: ImportKindProject, Path: repo})
	if err != nil {
		t.Fatalf("Validate: %v", err)
	}
	wantActions(t, before.Root.RequiredActions, nil)

	result, err := svc.PrepareGit(ctx, GitPreparationInput{
		ImportKind:      ImportKindProject,
		Path:            repo,
		ApprovedActions: []string{GitPreparationActionCreateRemoteRepository},
		RemoteURL:       "https://example.invalid/missing-origin.git",
	})
	if err != nil {
		t.Fatalf("PrepareGit: %v", err)
	}
	wantEventActions(t, result.Events, []string{
		GitPreparationActionCreateRemoteRepository,
		GitPreparationActionCreateRemoteRepository,
		GitPreparationActionCreateRemoteRepository,
	})
	headAfter, err := exec.Command("git", "-C", repo, "rev-parse", "HEAD").CombinedOutput()
	if err != nil {
		t.Fatalf("rev-parse HEAD after preparation: %v (%s)", err, headAfter)
	}
	if string(headAfter) != string(headBefore) {
		t.Fatalf("HEAD changed from %q to %q while adding origin", headBefore, headAfter)
	}
}

func TestPrepareGitSetsURLOnExistingOriginWithoutURL(t *testing.T) {
	ctx := context.Background()
	repo := gitRepoWithCommitWithOrigin(t, t.TempDir(), "")
	if out, err := exec.Command("git", "-C", repo, "config", "remote.origin.fetch", "+refs/heads/*:refs/remotes/origin/*").CombinedOutput(); err != nil {
		t.Fatalf("create origin without URL: %v (%s)", err, out)
	}
	svc := New()

	before, err := svc.Validate(ctx, ImportValidationInput{ImportKind: ImportKindProject, Path: repo})
	if err != nil {
		t.Fatalf("Validate: %v", err)
	}
	wantActions(t, before.Root.RequiredActions, nil)

	result, err := svc.PrepareGit(ctx, GitPreparationInput{
		ImportKind:      ImportKindProject,
		Path:            repo,
		ApprovedActions: []string{GitPreparationActionCreateRemoteRepository},
		RemoteURL:       "https://example.invalid/repaired.git",
	})
	if err != nil {
		t.Fatalf("PrepareGit: %v", err)
	}
	if result.Validation.NextStep != ImportNextStepContinue {
		t.Fatalf("validation = %#v, want continue", result.Validation)
	}
	if out, err := exec.Command("git", "-C", repo, "remote", "get-url", "origin").CombinedOutput(); err != nil || string(out) != "https://example.invalid/repaired.git\n" {
		t.Fatalf("origin = %q, %v", out, err)
	}
}

func TestPrepareGitGitHubRepositoryRepairsExistingOriginWithoutURL(t *testing.T) {
	ctx := context.Background()
	repo := gitRepoWithCommitWithOrigin(t, t.TempDir(), "")
	if out, err := exec.Command("git", "-C", repo, "config", "remote.origin.fetch", "+refs/heads/*:refs/remotes/origin/*").CombinedOutput(); err != nil {
		t.Fatalf("create origin without URL: %v (%s)", err, out)
	}
	var ghArgs []string
	originalGhOutput := importGhOutputFunc
	importGhOutputFunc = func(_ context.Context, _ string, args ...string) (string, error) {
		ghArgs = append([]string(nil), args...)
		return "", nil
	}
	var gitCalls [][]string
	originalGitOutput := importGitOutputFunc
	importGitOutputFunc = func(ctx context.Context, dir string, args ...string) (string, error) {
		if len(args) > 0 && args[0] == "push" {
			gitCalls = append(gitCalls, append([]string(nil), args...))
			setTestUpstream(t, dir)
			return "", nil
		}
		if isImportGitMutation(args) {
			gitCalls = append(gitCalls, append([]string(nil), args...))
		}
		return originalGitOutput(ctx, dir, args...)
	}
	t.Cleanup(func() { importGhOutputFunc = originalGhOutput })
	t.Cleanup(func() { importGitOutputFunc = originalGitOutput })
	svc := New()

	result, err := svc.PrepareGit(ctx, GitPreparationInput{
		ImportKind:      ImportKindProject,
		Path:            repo,
		ApprovedActions: []string{GitPreparationActionCreateRemoteRepository},
		GitHubRepository: &GitHubRepositoryPreparation{
			Owner: "octo",
			Name:  "repaired",
		},
	})
	if err != nil {
		t.Fatalf("PrepareGit: %v", err)
	}
	if result.Validation.NextStep != ImportNextStepContinue {
		t.Fatalf("validation = %#v, want continue", result.Validation)
	}
	wantActions(t, ghArgs, []string{"repo", "create", "octo/repaired", "--private"})
	wantGitCalls := [][]string{
		{"remote", "set-url", "origin", "https://github.com/octo/repaired.git"},
		{"config", "--local", importGitHubRepositoryConfigKey, "octo/repaired"},
		{"push", "-u", "origin", "HEAD"},
	}
	if !reflect.DeepEqual(gitCalls, wantGitCalls) {
		t.Fatalf("git calls = %#v, want %#v", gitCalls, wantGitCalls)
	}
	if out, err := exec.Command("git", "-C", repo, "remote", "get-url", "origin").CombinedOutput(); err != nil || string(out) != "https://github.com/octo/repaired.git\n" {
		t.Fatalf("origin = %q, %v", out, err)
	}
}

func TestPrepareGitGitHubRepositoryRetriesPushAfterPartialSuccess(t *testing.T) {
	ctx := context.Background()
	repo := gitRepoWithCommitWithOrigin(t, t.TempDir(), "")
	var ghCalls [][]string
	originalGhOutput := importGhOutputFunc
	importGhOutputFunc = func(_ context.Context, _ string, args ...string) (string, error) {
		ghCalls = append(ghCalls, append([]string(nil), args...))
		return "", nil
	}
	var gitCalls [][]string
	pushAttempts := 0
	originalGitOutput := importGitOutputFunc
	importGitOutputFunc = func(ctx context.Context, dir string, args ...string) (string, error) {
		if len(args) > 0 && args[0] == "push" {
			gitCalls = append(gitCalls, append([]string(nil), args...))
			pushAttempts++
			if pushAttempts == 1 {
				return "", errors.New("network failed")
			}
			setTestUpstream(t, dir)
			return "", nil
		}
		if isImportGitMutation(args) {
			gitCalls = append(gitCalls, append([]string(nil), args...))
		}
		return originalGitOutput(ctx, dir, args...)
	}
	t.Cleanup(func() { importGhOutputFunc = originalGhOutput })
	t.Cleanup(func() { importGitOutputFunc = originalGitOutput })
	svc := New()
	request := GitPreparationInput{
		ImportKind:      ImportKindProject,
		Path:            repo,
		ApprovedActions: []string{GitPreparationActionCreateRemoteRepository},
		GitHubRepository: &GitHubRepositoryPreparation{
			Owner: "octo",
			Name:  "partial",
		},
	}

	first, err := svc.PrepareGit(ctx, request)
	if err != nil {
		t.Fatalf("first PrepareGit: %v", err)
	}
	wantEventActions(t, first.Events, []string{
		GitPreparationActionCreateRemoteRepository,
		GitPreparationActionCreateRemoteRepository,
		GitPreparationActionCreateRemoteRepository,
	})
	if first.Events[2].State != GitPreparationEventError {
		t.Fatalf("first final event = %#v, want push error", first.Events[2])
	}
	if first.Validation.NextStep != ImportNextStepPrepareGit {
		t.Fatalf("first validation = %#v, want retryable prepare_git", first.Validation)
	}
	wantActions(t, first.Validation.Root.RequiredActions, []string{GitPreparationActionCreateRemoteRepository})

	second, err := svc.PrepareGit(ctx, request)
	if err != nil {
		t.Fatalf("second PrepareGit: %v", err)
	}
	if second.Validation.NextStep != ImportNextStepContinue {
		t.Fatalf("second validation = %#v, want continue", second.Validation)
	}
	if len(ghCalls) != 1 {
		t.Fatalf("gh calls = %#v, want repo creation only once", ghCalls)
	}
	wantActions(t, ghCalls[0], []string{"repo", "create", "octo/partial", "--private"})
	wantGitCalls := [][]string{
		{"remote", "add", "origin", "https://github.com/octo/partial.git"},
		{"config", "--local", importGitHubRepositoryConfigKey, "octo/partial"},
		{"push", "-u", "origin", "HEAD"},
		{"config", "--local", importGitHubRepositoryConfigKey, "octo/partial"},
		{"push", "-u", "origin", "HEAD"},
	}
	if !reflect.DeepEqual(gitCalls, wantGitCalls) {
		t.Fatalf("git calls = %#v, want %#v", gitCalls, wantGitCalls)
	}
}

func TestPrepareGitProjectImportCanRetryAfterCommitFailure(t *testing.T) {
	ctx := context.Background()
	repo := filepath.Join(t.TempDir(), "repo")
	if out, err := exec.Command("git", "init", "-b", "main", repo).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v (%s)", err, out)
	}
	hook := filepath.Join(repo, ".git", "hooks", "pre-commit")
	if err := os.WriteFile(hook, []byte("#!/bin/sh\nexit 1\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	svc := New()
	request := GitPreparationInput{
		ImportKind:      ImportKindProject,
		Path:            repo,
		ApprovedActions: []string{GitPreparationActionCommit, GitPreparationActionCreateRemoteRepository},
		RemoteURL:       "https://example.invalid/retry.git",
	}

	failed, err := svc.PrepareGit(ctx, request)
	if err != nil {
		t.Fatalf("PrepareGit failed attempt: %v", err)
	}
	if len(failed.Events) != 3 || failed.Events[2].Action != GitPreparationActionCommit || failed.Events[2].State != GitPreparationEventError {
		t.Fatalf("events = %#v, want commit failure", failed.Events)
	}
	wantActions(t, failed.Validation.Root.RequiredActions, []string{GitPreparationActionCommit})
	if importRemoteExists(repo, "origin") {
		t.Fatal("origin added after commit failure")
	}

	if err := os.WriteFile(hook, []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	retried, err := svc.PrepareGit(ctx, request)
	if err != nil {
		t.Fatalf("PrepareGit retry: %v", err)
	}
	if retried.Validation.NextStep != ImportNextStepContinue || !retried.Validation.Root.HasCommit || !retried.Validation.Root.HasOrigin {
		t.Fatalf("validation = %#v, want ready repository after retry", retried.Validation)
	}
}

func setTestUpstream(t *testing.T, dir string) {
	t.Helper()
	if out, err := exec.Command("git", "-C", dir, "config", "branch.main.remote", "origin").CombinedOutput(); err != nil {
		t.Fatalf("set branch remote: %v (%s)", err, out)
	}
	if out, err := exec.Command("git", "-C", dir, "config", "branch.main.merge", "refs/heads/main").CombinedOutput(); err != nil {
		t.Fatalf("set branch merge: %v (%s)", err, out)
	}
	if out, err := exec.Command("git", "-C", dir, "update-ref", "refs/remotes/origin/main", "HEAD").CombinedOutput(); err != nil {
		t.Fatalf("set remote-tracking ref: %v (%s)", err, out)
	}
}

func isImportGitMutation(args []string) bool {
	if len(args) == 0 {
		return false
	}
	return args[0] == "remote" || (args[0] == "config" && len(args) > 1 && args[1] == "--local")
}

func wantCode(t *testing.T, err error, code string) {
	t.Helper()
	var apiErr *apperr.Error
	if !errors.As(err, &apiErr) {
		t.Fatalf("error = %v, want *apperr.Error", err)
	}
	if apiErr.Code != code {
		t.Fatalf("code = %q, want %q", apiErr.Code, code)
	}
}
