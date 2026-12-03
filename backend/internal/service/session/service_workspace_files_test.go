package session

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"tallpine.eu/tallpine/backend/internal/apperr"
	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
)

func TestListWorkspaceFilesReturnsTrackedAndUntrackedStatus(t *testing.T) {
	t.Parallel()

	repo := newWorkspaceRepo(t)
	writeWorkspaceFile(t, repo, "README.md", "goodbye\nupdated\n")
	if err := os.Remove(filepath.Join(repo, "src", "app.go")); err != nil {
		t.Fatal(err)
	}
	writeWorkspaceFile(t, repo, "notes.txt", "agent note\n")
	writeWorkspaceFile(t, repo, "node_modules/cache.txt", "ignored\n")
	st := newFakeStore()
	st.sessions["tp-1"] = domain.SessionRecord{
		ID:       "tp-1",
		Metadata: domain.SessionMetadata{WorkspacePath: repo},
		Activity: domain.Activity{State: domain.ActivityActive},
	}

	got, err := (&Service{store: st}).ListWorkspaceFiles(context.Background(), "tp-1")
	if err != nil {
		t.Fatal(err)
	}
	byPath := map[string]WorkspaceFileSummary{}
	for _, file := range got.Files {
		byPath[file.Path] = file
	}
	if got.SessionID != "tp-1" {
		t.Fatalf("session id = %q, want tp-1", got.SessionID)
	}
	if byPath["README.md"].Status != WorkspaceFileModified {
		t.Fatalf("README status = %q, want modified", byPath["README.md"].Status)
	}
	if byPath["src/app.go"].Status != WorkspaceFileDeleted {
		t.Fatalf("src/app.go status = %q, want deleted", byPath["src/app.go"].Status)
	}
	if byPath["notes.txt"].Status != WorkspaceFileAdded {
		t.Fatalf("notes.txt status = %q, want added", byPath["notes.txt"].Status)
	}
	if _, ok := byPath["node_modules/cache.txt"]; ok {
		t.Fatal("ignored file was listed")
	}
	if byPath["README.md"].Additions == 0 || byPath["README.md"].Deletions == 0 {
		t.Fatalf("README counts = +%d -%d, want non-zero diff counts", byPath["README.md"].Additions, byPath["README.md"].Deletions)
	}
}

func TestListWorkspaceFilesRepoUnavailableWrapsSentinel(t *testing.T) {
	t.Parallel()

	repo := newWorkspaceRepo(t)
	// Simulate a project whose source repository has been deleted from disk:
	// the worktree directory still exists, but its git metadata (and so the
	// owning repo's plumbing) is gone. Every git read against it must fail as
	// repository-unavailable rather than a raw 500.
	if err := os.RemoveAll(filepath.Join(repo, ".git")); err != nil {
		t.Fatal(err)
	}
	st := newFakeStore()
	st.sessions["tp-1"] = domain.SessionRecord{
		ID:       "tp-1",
		Metadata: domain.SessionMetadata{WorkspacePath: repo},
		Activity: domain.Activity{State: domain.ActivityActive},
	}

	_, err := (&Service{store: st}).ListWorkspaceFiles(context.Background(), "tp-1")
	if err == nil {
		t.Fatal("ListWorkspaceFiles succeeded with a missing repository")
	}
	if !errors.Is(err, ports.ErrWorkspaceRepoUnavailable) {
		t.Fatalf("error = %v, want errors.Is(ErrWorkspaceRepoUnavailable)", err)
	}
}

func TestListWorkspaceFilesClassifiesGitReadFailure(t *testing.T) {
	t.Parallel()

	repo := newWorkspaceRepo(t)
	if err := os.WriteFile(filepath.Join(repo, ".git", "index"), []byte("not a git index"), 0o600); err != nil {
		t.Fatal(err)
	}
	st := newFakeStore()
	st.sessions["tp-1"] = domain.SessionRecord{
		ID:       "tp-1",
		Metadata: domain.SessionMetadata{WorkspacePath: repo},
		Activity: domain.Activity{State: domain.ActivityActive},
	}

	_, err := (&Service{store: st}).ListWorkspaceFiles(context.Background(), "tp-1")
	if err == nil {
		t.Fatal("ListWorkspaceFiles succeeded with a corrupt Git index")
	}
	var apiErr *apperr.Error
	if !errors.As(err, &apiErr) {
		t.Fatalf("error = %v, want typed API error", err)
	}
	if apiErr.Code != "WORKSPACE_GIT_READ_FAILED" {
		t.Fatalf("error code = %q, want WORKSPACE_GIT_READ_FAILED", apiErr.Code)
	}
}

func TestListWorkspaceFilesTreatsStandaloneWorkerAsNonGitWorkspace(t *testing.T) {
	t.Parallel()

	workspace := t.TempDir()
	writeWorkspaceFile(t, workspace, "notes.txt", "standalone note\n")
	st := newFakeStore()
	st.sessions["standalone-1"] = domain.SessionRecord{
		ID:       "standalone-1",
		Kind:     domain.KindWorker,
		Metadata: domain.SessionMetadata{WorkspacePath: workspace},
	}

	got, err := (&Service{store: st}).ListWorkspaceFiles(context.Background(), "standalone-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Files) != 1 || got.Files[0].Path != "notes.txt" || got.Files[0].Status != WorkspaceFileAdded {
		t.Fatalf("standalone files = %#v, want added notes.txt", got.Files)
	}
}

func TestListWorkspaceFilesHidesTallpineManagedStandaloneFiles(t *testing.T) {
	t.Parallel()

	workspace := t.TempDir()
	writeWorkspaceFile(t, workspace, ".kimi/.gitignore", tallpineManagedGitignoreSentinel+"\n/.gitignore\n/AGENTS.md\n")
	writeWorkspaceFile(t, workspace, ".kimi/AGENTS.md", "Tallpine instructions\n")
	writeWorkspaceFile(t, workspace, ".kimi/draft.md", "agent-created work\n")
	writeWorkspaceFile(t, workspace, "notes.txt", "user work\n")
	st := newFakeStore()
	st.sessions["standalone-1"] = domain.SessionRecord{
		ID:       "standalone-1",
		Kind:     domain.KindWorker,
		Metadata: domain.SessionMetadata{WorkspacePath: workspace},
	}

	got, err := (&Service{store: st}).ListWorkspaceFiles(context.Background(), "standalone-1")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{".kimi/draft.md", "notes.txt"}
	if len(got.Files) != len(want) {
		t.Fatalf("standalone files = %#v, want user-created files %v", got.Files, want)
	}
	for i, path := range want {
		if got.Files[i].Path != path {
			t.Fatalf("standalone file[%d] = %q, want %q", i, got.Files[i].Path, path)
		}
	}
}

func TestListWorkspaceFilesHidesTallpineManagedStandaloneDirectoryContents(t *testing.T) {
	t.Parallel()

	workspace := t.TempDir()
	writeWorkspaceFile(t, workspace, ".tallpine/.gitignore", tallpineManagedGitignoreSentinel+"\n/.gitignore\n/hooks\n")
	writeWorkspaceFile(t, workspace, ".tallpine/hooks/run.sh", "#!/bin/sh\n")
	writeWorkspaceFile(t, workspace, "notes.txt", "user work\n")
	st := newFakeStore()
	st.sessions["standalone-1"] = domain.SessionRecord{
		ID:       "standalone-1",
		Kind:     domain.KindWorker,
		Metadata: domain.SessionMetadata{WorkspacePath: workspace},
	}

	got, err := (&Service{store: st}).ListWorkspaceFiles(context.Background(), "standalone-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Files) != 1 || got.Files[0].Path != "notes.txt" {
		t.Fatalf("standalone files = %#v, want only user-created notes.txt", got.Files)
	}
}

func TestListWorkspaceFilesHidesTallpineManagedCopilotProfile(t *testing.T) {
	t.Parallel()

	workspace := t.TempDir()
	writeWorkspaceFile(t, workspace, ".github/agents/tallpine-standalone-4.agent.md", "---\nname: tallpine-standalone-4\ntarget: github-copilot\n---\n\n"+tallpineManagedCopilotProfileSentinel+"\n\nTallpine instructions\n")
	writeWorkspaceFile(t, workspace, "result.md", "agent-created work\n")
	st := newFakeStore()
	st.sessions["standalone-4"] = domain.SessionRecord{
		ID:       "standalone-4",
		Kind:     domain.KindWorker,
		Metadata: domain.SessionMetadata{WorkspacePath: workspace},
	}

	got, err := (&Service{store: st}).ListWorkspaceFiles(context.Background(), "standalone-4")
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Files) != 1 || got.Files[0].Path != "result.md" {
		t.Fatalf("standalone files = %#v, want only agent-created result.md", got.Files)
	}
}

func TestListWorkspaceFilesTreatsMigratedScratchWorkerAsNonGitWorkspace(t *testing.T) {
	t.Parallel()

	workspace := t.TempDir()
	writeWorkspaceFile(t, workspace, "notes.txt", "migrated scratch note\n")
	st := newFakeStore()
	st.sessions["scratch-1"] = domain.SessionRecord{
		ID:       "scratch-1",
		Kind:     domain.KindWorker,
		Metadata: domain.SessionMetadata{WorkspacePath: workspace},
	}

	got, err := (&Service{store: st}).ListWorkspaceFiles(context.Background(), "scratch-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Files) != 1 || got.Files[0].Path != "notes.txt" || got.Files[0].Status != WorkspaceFileAdded {
		t.Fatalf("migrated scratch files = %#v, want added notes.txt", got.Files)
	}
}

func TestGetWorkspaceFileReturnsContentAndDiff(t *testing.T) {
	t.Parallel()

	repo := newWorkspaceRepo(t)
	writeWorkspaceFile(t, repo, "README.md", "goodbye\nupdated\n")
	st := newFakeStore()
	st.sessions["tp-1"] = domain.SessionRecord{ID: "tp-1", Metadata: domain.SessionMetadata{WorkspacePath: repo}}

	got, err := (&Service{store: st}).GetWorkspaceFile(context.Background(), "tp-1", "README.md", "")
	if err != nil {
		t.Fatal(err)
	}
	if got.Path != "README.md" {
		t.Fatalf("path = %q, want README.md", got.Path)
	}
	if got.Content != "goodbye\nupdated\n" {
		t.Fatalf("content = %q", got.Content)
	}
	if !strings.Contains(got.Diff, "-hello") || !strings.Contains(got.Diff, "+updated") {
		t.Fatalf("diff did not include expected old/new lines:\n%s", got.Diff)
	}
}

func TestGetWorkspaceFileReportsImageMediaType(t *testing.T) {
	t.Parallel()

	repo := newWorkspaceRepo(t)
	writeWorkspaceFile(t, repo, "docs/logo.png", pngBytes("before"))
	runGit(t, repo, "add", ".")
	runGit(t, repo, "commit", "-m", "add logo")
	writeWorkspaceFile(t, repo, "docs/logo.png", pngBytes("after"))
	st := newFakeStore()
	st.sessions["tp-1"] = domain.SessionRecord{ID: "tp-1", Metadata: domain.SessionMetadata{WorkspacePath: repo}}

	got, err := (&Service{store: st}).GetWorkspaceFile(context.Background(), "tp-1", "docs/logo.png", "")
	if err != nil {
		t.Fatal(err)
	}
	if !got.Binary || got.ImageMediaType != "image/png" {
		t.Fatalf("binary = %v, imageMediaType = %q, want true and image/png", got.Binary, got.ImageMediaType)
	}
	if got.Content != "" {
		t.Fatalf("content = %q, want empty for a binary file", got.Content)
	}
}

func TestGetWorkspaceFileLeavesTextFilesWithoutImageMediaType(t *testing.T) {
	t.Parallel()

	repo := newWorkspaceRepo(t)
	// An SVG is text, so it keeps its line diff instead of an image preview.
	writeWorkspaceFile(t, repo, "docs/icon.svg", "<svg></svg>\n")
	st := newFakeStore()
	st.sessions["tp-1"] = domain.SessionRecord{ID: "tp-1", Metadata: domain.SessionMetadata{WorkspacePath: repo}}

	got, err := (&Service{store: st}).GetWorkspaceFile(context.Background(), "tp-1", "docs/icon.svg", "")
	if err != nil {
		t.Fatal(err)
	}
	if got.ImageMediaType != "" {
		t.Fatalf("imageMediaType = %q, want empty for a text file", got.ImageMediaType)
	}
}

func TestWorkspaceFileSectionsSplitByGitState(t *testing.T) {
	t.Parallel()

	repo := newWorkspaceRepo(t)
	base := strings.TrimSpace(runGit(t, repo, "rev-parse", "HEAD"))
	runGit(t, repo, "switch", "-c", "tp/work")

	// Committed since base.
	writeWorkspaceFile(t, repo, "committed.go", "package main\n")
	runGit(t, repo, "add", "committed.go")
	runGit(t, repo, "commit", "-m", "agent: add committed.go")

	// Partially staged: index differs from HEAD, worktree differs from index.
	writeWorkspaceFile(t, repo, "README.md", "hello\nstaged addition\n")
	runGit(t, repo, "add", "README.md")
	writeWorkspaceFile(t, repo, "README.md", "hello\nstaged addition\nunstaged addition\n")

	// Untracked.
	writeWorkspaceFile(t, repo, "scratch.txt", "untracked note\n")

	st := newFakeStore()
	st.sessions["tp-1"] = domain.SessionRecord{
		ID: "tp-1",
		Metadata: domain.SessionMetadata{
			Branch:        "tp/work",
			WorkspacePath: repo,
			DiffBaseSHA:   base,
			DiffBaseRef:   "main",
		},
	}

	files, err := (&Service{store: st}).ListWorkspaceFiles(context.Background(), "tp-1")
	if err != nil {
		t.Fatal(err)
	}

	staged := workspaceSectionPaths(files.Sections.Staged)
	if !staged["README.md"] {
		t.Fatalf("staged section = %v, want README.md", staged)
	}
	unstaged := workspaceSectionPaths(files.Sections.Unstaged)
	if !unstaged["README.md"] {
		t.Fatalf("unstaged section = %v, want README.md (partially staged file)", unstaged)
	}
	untracked := workspaceSectionPaths(files.Sections.Untracked)
	if !untracked["scratch.txt"] {
		t.Fatalf("untracked section = %v, want scratch.txt", untracked)
	}
	committed := workspaceSectionPaths(files.Sections.Committed)
	if !committed["committed.go"] {
		t.Fatalf("committed section = %v, want committed.go", committed)
	}
	if len(files.Commits) != 1 || files.Commits[0].Subject != "agent: add committed.go" {
		t.Fatalf("commits = %+v, want one commit for agent: add committed.go", files.Commits)
	}
	if len(files.Commits[0].Files) != 1 || files.Commits[0].Files[0].Path != "committed.go" || files.Commits[0].Files[0].Status != WorkspaceFileAdded || files.Commits[0].Files[0].Additions != 1 {
		t.Fatalf("commit files = %+v, want added committed.go with one addition", files.Commits[0].Files)
	}
	if files.Commits[0].Files[0].Editable {
		t.Fatal("historical commit file must not be editable")
	}
	if files.Summary.Files == 0 || files.Summary.Additions == 0 {
		t.Fatalf("summary = %+v, want non-zero files and additions", files.Summary)
	}
}

// TestWorkspaceFileDiffScopedToSection covers a partially staged file, where
// GetWorkspaceFile previously always returned the combined base..worktree
// diff no matter which section (Staged or Unstaged) the caller opened it
// from. Each section must resolve to its own diff: staged is index vs HEAD,
// unstaged is worktree vs index.
func TestWorkspaceFileDiffScopedToSection(t *testing.T) {
	t.Parallel()

	repo := newWorkspaceRepo(t)

	// Partially staged: index differs from HEAD, worktree differs from index.
	writeWorkspaceFile(t, repo, "README.md", "hello\nstaged addition\n")
	runGit(t, repo, "add", "README.md")
	writeWorkspaceFile(t, repo, "README.md", "hello\nstaged addition\nunstaged addition\n")

	st := newFakeStore()
	st.sessions["tp-1"] = domain.SessionRecord{
		ID:       "tp-1",
		Metadata: domain.SessionMetadata{WorkspacePath: repo},
	}
	svc := &Service{store: st}

	staged, err := svc.GetWorkspaceFile(context.Background(), "tp-1", "README.md", WorkspaceFileSectionStaged)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(staged.Diff, "+staged addition") || strings.Contains(staged.Diff, "+unstaged addition") {
		t.Fatalf("staged diff = %q, want only the staged hunk", staged.Diff)
	}

	unstaged, err := svc.GetWorkspaceFile(context.Background(), "tp-1", "README.md", WorkspaceFileSectionUnstaged)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(unstaged.Diff, "+unstaged addition") || strings.Contains(unstaged.Diff, "+staged addition") {
		t.Fatalf("unstaged diff = %q, want only the unstaged hunk", unstaged.Diff)
	}
}

func TestWorkspaceFilesAheadReportsPushCount(t *testing.T) {
	t.Parallel()

	remote := t.TempDir()
	runGit(t, remote, "init", "--bare")

	repo := newWorkspaceRepo(t)
	runGit(t, repo, "remote", "add", "origin", remote)
	runGit(t, repo, "push", "-u", "origin", "HEAD")
	writeWorkspaceFile(t, repo, "ahead.go", "package main\n")
	runGit(t, repo, "add", "ahead.go")
	runGit(t, repo, "commit", "-m", "local ahead commit")

	st := newFakeStore()
	st.sessions["tp-1"] = domain.SessionRecord{ID: "tp-1", Metadata: domain.SessionMetadata{WorkspacePath: repo}}

	files, err := (&Service{store: st}).ListWorkspaceFiles(context.Background(), "tp-1")
	if err != nil {
		t.Fatal(err)
	}
	if files.Ahead == nil || *files.Ahead != 1 {
		t.Fatalf("ahead = %v, want 1", files.Ahead)
	}
	if files.Behind == nil || *files.Behind != 0 {
		t.Fatalf("behind = %v, want 0", files.Behind)
	}
}

func TestWorkspaceFilesBehindReportsPullCount(t *testing.T) {
	t.Parallel()

	remote := t.TempDir()
	runGit(t, remote, "init", "--bare")

	repo := newWorkspaceRepo(t)
	runGit(t, repo, "remote", "add", "origin", remote)
	writeWorkspaceFile(t, repo, "upstream.go", "package main\n")
	runGit(t, repo, "add", "upstream.go")
	runGit(t, repo, "commit", "-m", "upstream commit")
	runGit(t, repo, "push", "-u", "origin", "HEAD")
	// Simulate a session worktree that hasn't picked up the commit its
	// tracking ref already knows the remote has.
	runGit(t, repo, "reset", "--hard", "HEAD~1")

	st := newFakeStore()
	st.sessions["tp-1"] = domain.SessionRecord{ID: "tp-1", Metadata: domain.SessionMetadata{WorkspacePath: repo}}

	files, err := (&Service{store: st}).ListWorkspaceFiles(context.Background(), "tp-1")
	if err != nil {
		t.Fatal(err)
	}
	if files.Ahead == nil || *files.Ahead != 0 {
		t.Fatalf("ahead = %v, want 0", files.Ahead)
	}
	if files.Behind == nil || *files.Behind != 1 {
		t.Fatalf("behind = %v, want 1", files.Behind)
	}
}

func TestWorkspaceFilesAheadBehindNilWithoutUpstream(t *testing.T) {
	t.Parallel()

	repo := newWorkspaceRepo(t)
	st := newFakeStore()
	st.sessions["tp-1"] = domain.SessionRecord{ID: "tp-1", Metadata: domain.SessionMetadata{WorkspacePath: repo}}

	files, err := (&Service{store: st}).ListWorkspaceFiles(context.Background(), "tp-1")
	if err != nil {
		t.Fatal(err)
	}
	if files.Ahead != nil || files.Behind != nil {
		t.Fatalf("ahead/behind = %v/%v, want nil/nil without a configured upstream", files.Ahead, files.Behind)
	}
}

func TestAppendWorkspaceFilesWithCapEnforcesGlobalLimit(t *testing.T) {
	t.Parallel()

	existing := make([]WorkspaceFileSummary, maxWorkspaceFiles-1)
	added := []WorkspaceFileSummary{{Path: "one.go"}, {Path: "two.go"}}

	got, truncated := appendWorkspaceFilesWithCap(existing, added, false)
	if len(got) != maxWorkspaceFiles || !truncated {
		t.Fatalf("len,truncated = %d,%v; want %d,true", len(got), truncated, maxWorkspaceFiles)
	}
	if got[len(got)-1].Path != "one.go" {
		t.Fatalf("last appended path = %q, want one.go", got[len(got)-1].Path)
	}
}

func TestWorkspaceBaseRefCandidatesPreferRemoteDefault(t *testing.T) {
	t.Parallel()

	got := workspaceBaseRefCandidates("main")
	want := []string{"origin/main", "refs/remotes/origin/main", "main"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("workspace base candidates = %#v, want %#v", got, want)
	}

	got = workspaceBaseRefCandidates("")
	if len(got) != 0 {
		t.Fatalf("empty workspace base candidates = %#v, want none rather than a guessed main", got)
	}
}
