package importer

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"tallpine.eu/tallpine/backend/internal/gitdefault"
)

func TestValidateWorkspaceImportReadyChildrenContinue(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	gitRepoWithCommitWithOrigin(t, filepath.Join(root, "api"), "https://example.invalid/api.git")
	gitRepoWithCommitWithOrigin(t, filepath.Join(root, "web"), "https://example.invalid/web.git")
	svc := New()

	result, err := svc.Validate(ctx, ImportValidationInput{ImportKind: ImportKindWorkspace, Path: root})
	if err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if !result.IsValid || result.NextStep != ImportNextStepContinue || len(result.ChildRepos) != 2 {
		t.Fatalf("result = %#v, want ready workspace", result)
	}
	for _, child := range result.ChildRepos {
		if !child.IsRepo || !child.HasCommit || !child.HasOrigin || len(child.RequiredActions) != 0 {
			t.Fatalf("child = %#v, want ready repo", child)
		}
	}
}

func TestValidateWorkspaceImportOfGitRepoRequiresProjectChoice(t *testing.T) {
	ctx := context.Background()
	repo := gitRepoWithOrigin(t)
	svc := New()

	result, err := svc.Validate(ctx, ImportValidationInput{ImportKind: ImportKindWorkspace, Path: repo})
	if err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if !result.IsValid || result.NextStep != ImportNextStepChooseImportKind || result.Warning == "" {
		t.Fatalf("result = %#v, want project import choice", result)
	}
}

func TestValidateWorkspaceImportOfRootRepoWithoutOriginUsesChildRepos(t *testing.T) {
	ctx := context.Background()
	root := filepath.Join(t.TempDir(), "workspace")
	gitRepoWithCommitNoOrigin(t, root)
	child := filepath.Join(root, "child")
	gitRepoWithCommitWithOrigin(t, child, "https://example.invalid/child.git")
	svc := New()

	result, err := svc.Validate(ctx, ImportValidationInput{ImportKind: ImportKindWorkspace, Path: root})
	if err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if !result.IsValid || result.NextStep != ImportNextStepContinue || result.Warning != "" {
		t.Fatalf("result = %#v, want workspace import to continue", result)
	}
	if len(result.ChildRepos) != 1 || result.ChildRepos[0].RepoPath != child || !result.ChildRepos[0].HasOrigin {
		t.Fatalf("childRepos = %#v, want ready child repository", result.ChildRepos)
	}
}

func TestValidateWorkspaceImportReportsBareChildRepository(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	bare := filepath.Join(root, "bare")
	if out, err := exec.Command("git", "init", "--bare", bare).CombinedOutput(); err != nil {
		t.Fatalf("git init --bare: %v (%s)", err, out)
	}
	svc := New()

	result, err := svc.Validate(ctx, ImportValidationInput{ImportKind: ImportKindWorkspace, Path: root})
	if err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if result.IsValid || result.NextStep != ImportNextStepError || len(result.ChildRepos) != 1 {
		t.Fatalf("result = %#v, want blocked bare child", result)
	}
	if got := result.ChildRepos[0].BlockingErrors; len(got) != 1 || got[0] != "BARE_REPOSITORY" {
		t.Fatalf("blocking errors = %#v, want bare repository", got)
	}
}

func TestValidateWorkspaceImportPartialChildrenExposeMissingActions(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	unborn := filepath.Join(root, "unborn")
	if out, err := exec.Command("git", "init", "-b", "main", unborn).CombinedOutput(); err != nil {
		t.Fatalf("git init unborn: %v (%s)", err, out)
	}
	noRemote := gitRepoWithCommitWithOrigin(t, filepath.Join(root, "no-remote"), "")
	plain := filepath.Join(root, "plain")
	if err := os.Mkdir(plain, 0o755); err != nil {
		t.Fatal(err)
	}
	svc := New()

	result, err := svc.Validate(ctx, ImportValidationInput{ImportKind: ImportKindWorkspace, Path: root})
	if err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if !result.IsValid || result.NextStep != ImportNextStepPrepareGit || len(result.ChildRepos) != 2 {
		t.Fatalf("result = %#v, want workspace needing preparation", result)
	}
	byPath := childStatusByPath(result.ChildRepos)
	wantActions(t, byPath[unborn].RequiredActions, []string{GitPreparationActionCommit, GitPreparationActionSetRemote})
	wantActions(t, byPath[noRemote].RequiredActions, []string{GitPreparationActionSetRemote})
	if _, ok := byPath[plain]; ok {
		t.Fatalf("childRepos = %#v, plain folder must not be surfaced as a workspace repo", result.ChildRepos)
	}
}

func TestValidateWorkspaceImportRequiresInitializedChildRepo(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "plain"), 0o755); err != nil {
		t.Fatal(err)
	}
	svc := New()

	result, err := svc.Validate(ctx, ImportValidationInput{ImportKind: ImportKindWorkspace, Path: root})
	if err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if result.IsValid || result.NextStep != ImportNextStepError {
		t.Fatalf("result = %#v, want invalid workspace child repo requirement", result)
	}
	wantActions(t, result.BlockingErrors, []string{"WORKSPACE_CHILD_REPO_REQUIRED"})
}

func TestPrepareGitWorkspaceRunsPerRepositoryEvents(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	noRemote := gitRepoWithCommitWithOrigin(t, filepath.Join(root, "no-remote"), "")
	svc := New()

	result, err := svc.PrepareGit(ctx, GitPreparationInput{
		ImportKind: ImportKindWorkspace,
		Path:       root,
		Repositories: []GitRepositoryPreparationInput{
			{
				RepoPath:        noRemote,
				ApprovedActions: []string{GitPreparationActionSetRemote},
				RemoteURL:       "https://example.invalid/no-remote.git",
			},
		},
	})
	if err != nil {
		t.Fatalf("PrepareGit: %v", err)
	}
	if result.Validation.NextStep != ImportNextStepContinue {
		t.Fatalf("validation = %#v, want continue", result.Validation)
	}
	if len(result.Events) != 3 {
		t.Fatalf("events = %#v, want 3 state events", result.Events)
	}
	if result.Events[0].RepoPath != noRemote || result.Events[0].Action != GitPreparationActionSetRemote {
		t.Fatalf("first event = %#v, want noRemote set_remote", result.Events[0])
	}
	if result.Events[2].RepoPath != noRemote || result.Events[2].Action != GitPreparationActionSetRemote {
		t.Fatalf("last event = %#v, want noRemote set_remote complete", result.Events[2])
	}
}

func TestPrepareGitWorkspaceCanInitializeAnApprovedPlainChild(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	plain := filepath.Join(root, "plain")
	if err := os.Mkdir(plain, 0o755); err != nil {
		t.Fatal(err)
	}
	svc := New()

	result, err := svc.PrepareGit(ctx, GitPreparationInput{
		ImportKind: ImportKindWorkspace,
		Path:       root,
		Repositories: []GitRepositoryPreparationInput{{
			RepoPath: plain,
			ApprovedActions: []string{
				GitPreparationActionInit,
				GitPreparationActionCommit,
				GitPreparationActionSetRemote,
			},
			RemoteURL: "https://example.invalid/plain.git",
		}},
	})
	if err != nil {
		t.Fatalf("PrepareGit: %v", err)
	}
	if result.Validation.NextStep != ImportNextStepContinue {
		t.Fatalf("validation = %#v, want continue", result.Validation)
	}
	wantEventActions(t, result.Events, []string{
		GitPreparationActionInit, GitPreparationActionInit, GitPreparationActionInit,
		GitPreparationActionCommit, GitPreparationActionCommit, GitPreparationActionCommit,
		GitPreparationActionSetRemote, GitPreparationActionSetRemote, GitPreparationActionSetRemote,
	})
	status := inspectImportRepo(ctx, plain)
	if !status.IsRepo || !status.HasCommit || !status.HasOrigin {
		t.Fatalf("plain child status = %#v, want ready repository", status)
	}
}

func childStatusByPath(children []RepoGitStatus) map[string]RepoGitStatus {
	out := make(map[string]RepoGitStatus, len(children))
	for _, child := range children {
		out[child.RepoPath] = child
	}
	return out
}

func TestPrepareGitEmptyCloneRecordsInitialBranchForWorkspaceResolution(t *testing.T) {
	for _, branch := range []string{"main", "trunk"} {
		t.Run(branch, func(t *testing.T) {
			ctx := context.Background()
			origin := filepath.Join(t.TempDir(), "empty.git")
			repo := filepath.Join(t.TempDir(), "clone")
			for _, args := range [][]string{
				{"init", "--bare", "-b", branch, origin},
				{"clone", origin, repo},
				{"-C", repo, "symbolic-ref", "HEAD", "refs/heads/" + branch},
			} {
				if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
					t.Fatalf("git %v: %v (%s)", args, err, out)
				}
			}
			svc := New()
			result, err := svc.PrepareGit(ctx, GitPreparationInput{
				ImportKind: ImportKindProject, Path: repo,
				ApprovedActions:  []string{GitPreparationActionCommit},
				InitialCommitMsg: "Start my project",
			})
			if err != nil || result.Validation.NextStep != ImportNextStepContinue {
				t.Fatalf("PrepareGit: %#v, %v", result, err)
			}
			resolved, err := gitdefault.New("", nil).Resolve(ctx, ctx, repo)
			if err != nil || resolved.Branch != branch || resolved.Source != gitdefault.SourceTallpineInitialized {
				t.Fatalf("resolve prepared clone: %#v, %v", resolved, err)
			}
		})
	}
}
