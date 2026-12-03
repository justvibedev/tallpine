package session

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"tallpine.eu/tallpine/backend/internal/domain"
)

func TestWorkspaceFilesIncludeWorkspaceProjectChildRepoDiffs(t *testing.T) {
	t.Parallel()

	root := newWorkspaceRepo(t)
	rootBase := strings.TrimSpace(runGit(t, root, "rev-parse", "HEAD"))
	child := filepath.Join(root, "api")
	if err := os.MkdirAll(child, 0o755); err != nil {
		t.Fatal(err)
	}
	runGit(t, child, "init")
	runGit(t, child, "config", "user.email", "tallpine@example.com")
	runGit(t, child, "config", "user.name", "Tallpine Tests")
	writeWorkspaceFile(t, child, "service.go", "package api\n")
	runGit(t, child, "add", ".")
	runGit(t, child, "commit", "-m", "initial child")
	childBase := strings.TrimSpace(runGit(t, child, "rev-parse", "HEAD"))
	runGit(t, child, "switch", "-c", "tp/work")
	writeWorkspaceFile(t, child, "service.go", "package api\n\nfunc Added() {}\n")
	runGit(t, child, "add", "service.go")
	runGit(t, child, "commit", "-m", "child change")

	st := newFakeStore()
	st.projects["ws"] = domain.ProjectRecord{ID: "ws", Kind: domain.ProjectKindWorkspace}
	st.sessions["ws-1"] = domain.SessionRecord{
		ID:        "ws-1",
		ProjectID: "ws",
		Metadata:  domain.SessionMetadata{WorkspacePath: root},
	}
	st.worktrees["ws-1"] = []domain.SessionWorktreeRecord{
		{SessionID: "ws-1", RepoName: domain.RootWorkspaceRepoName, WorktreePath: root, BaseSHA: rootBase},
		{SessionID: "ws-1", RepoName: "api", WorktreePath: child, BaseSHA: childBase},
	}

	svc := &Service{store: st}
	paths, err := svc.WorkspaceWatchPaths(context.Background(), "ws-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(paths) != 2 || paths[0] != root || paths[1] != child {
		t.Fatalf("workspace watch paths = %v, want root and child repo", paths)
	}

	files, err := svc.ListWorkspaceFiles(context.Background(), "ws-1")
	if err != nil {
		t.Fatal(err)
	}
	byPath := map[string]WorkspaceFileSummary{}
	for _, file := range files.Files {
		byPath[file.Path] = file
	}
	childFile := byPath["api/service.go"]
	if childFile.Status != WorkspaceFileModified || childFile.Additions == 0 {
		t.Fatalf("child repo file = %#v, want modified with additions", childFile)
	}
	if _, ok := byPath["api/.git/HEAD"]; ok {
		t.Fatal("child .git internals must not be listed through the workspace root")
	}

	detail, err := svc.GetWorkspaceFile(context.Background(), "ws-1", "api/service.go", "")
	if err != nil {
		t.Fatal(err)
	}
	if detail.Path != "api/service.go" || !strings.Contains(detail.Diff, "+func Added() {}") {
		t.Fatalf("child repo detail = %#v diff:\n%s", detail, detail.Diff)
	}
	if detail.CompareMode != WorkspaceCompareBase || detail.CompareBaseSHA != childBase {
		t.Fatalf("child detail compare = mode:%q sha:%q, want base %s", detail.CompareMode, detail.CompareBaseSHA, childBase)
	}
	if detail.CompareBaseRef != "" {
		t.Fatalf("child detail compare ref = %q, want empty when only the recorded SHA is authoritative", detail.CompareBaseRef)
	}
}

func TestWorkspaceProjectChildRepoRecomputesBaseAfterRebase(t *testing.T) {
	t.Parallel()

	root := newWorkspaceRepo(t)
	rootBase := strings.TrimSpace(runGit(t, root, "rev-parse", "HEAD"))
	child := filepath.Join(root, "api")
	if err := os.MkdirAll(child, 0o755); err != nil {
		t.Fatal(err)
	}
	runGit(t, child, "init")
	runGit(t, child, "config", "user.email", "tallpine@example.com")
	runGit(t, child, "config", "user.name", "Tallpine Tests")
	writeWorkspaceFile(t, child, "service.go", "package api\n")
	runGit(t, child, "add", ".")
	runGit(t, child, "commit", "-m", "initial child")
	runGit(t, child, "branch", "-M", "main")
	oldChildBase := strings.TrimSpace(runGit(t, child, "rev-parse", "HEAD"))
	runGit(t, child, "switch", "-c", "tp/work")
	writeWorkspaceFile(t, child, "agent.go", "package api\n\nfunc Agent() {}\n")
	runGit(t, child, "add", "agent.go")
	runGit(t, child, "commit", "-m", "agent change")
	runGit(t, child, "switch", "main")
	writeWorkspaceFile(t, child, "baseonly.go", "package api\n\nfunc BaseOnly() {}\n")
	runGit(t, child, "add", "baseonly.go")
	runGit(t, child, "commit", "-m", "base moved")
	newChildBase := strings.TrimSpace(runGit(t, child, "rev-parse", "HEAD"))
	runGit(t, child, "switch", "tp/work")
	runGit(t, child, "rebase", "main")

	st := newFakeStore()
	st.projects["ws"] = domain.ProjectRecord{ID: "ws", Kind: domain.ProjectKindWorkspace}
	st.sessions["ws-1"] = domain.SessionRecord{
		ID:        "ws-1",
		ProjectID: "ws",
		Metadata:  domain.SessionMetadata{WorkspacePath: root},
	}
	st.worktrees["ws-1"] = []domain.SessionWorktreeRecord{
		{SessionID: "ws-1", RepoName: domain.RootWorkspaceRepoName, WorktreePath: root, BaseSHA: rootBase},
		{SessionID: "ws-1", RepoName: "api", WorktreePath: child, BaseSHA: oldChildBase, BaseRef: "refs/heads/main"},
	}

	files, err := (&Service{store: st}).ListWorkspaceFiles(context.Background(), "ws-1")
	if err != nil {
		t.Fatal(err)
	}
	byPath := map[string]WorkspaceFileSummary{}
	for _, file := range files.Files {
		byPath[file.Path] = file
	}
	if byPath["api/agent.go"].Status != WorkspaceFileAdded {
		t.Fatalf("api/agent.go status = %q, want added", byPath["api/agent.go"].Status)
	}
	if got := byPath["api/baseonly.go"]; got.Status != WorkspaceFileUnmodified || got.Additions != 0 || got.Deletions != 0 {
		t.Fatalf("api/baseonly.go = %#v, want unmodified after recomputing child base", got)
	}

	detail, err := (&Service{store: st}).GetWorkspaceFile(context.Background(), "ws-1", "api/agent.go", "")
	if err != nil {
		t.Fatal(err)
	}
	if detail.CompareMode != WorkspaceCompareBase || detail.CompareBaseSHA != newChildBase || detail.CompareBaseRef != "refs/heads/main" {
		t.Fatalf("child detail compare = mode:%q sha:%q ref:%q, want base %s refs/heads/main", detail.CompareMode, detail.CompareBaseSHA, detail.CompareBaseRef, newChildBase)
	}
}

func TestWorkspaceProjectCompareModeStaysBaseWithPartialFallback(t *testing.T) {
	t.Parallel()

	root := newWorkspaceRepo(t)
	rootBase := strings.TrimSpace(runGit(t, root, "rev-parse", "HEAD"))
	runGit(t, root, "switch", "-c", "tp/work")
	writeWorkspaceFile(t, root, "root.go", "package main\n")
	runGit(t, root, "add", "root.go")
	runGit(t, root, "commit", "-m", "root change")
	child := filepath.Join(root, "api")
	if err := os.MkdirAll(child, 0o755); err != nil {
		t.Fatal(err)
	}
	runGit(t, child, "init")
	runGit(t, child, "config", "user.email", "tallpine@example.com")
	runGit(t, child, "config", "user.name", "Tallpine Tests")
	writeWorkspaceFile(t, child, "scratch.go", "package api\n")
	runGit(t, child, "add", ".")
	runGit(t, child, "commit", "-m", "initial child")
	writeWorkspaceFile(t, child, "scratch.go", "package api\n\nfunc Dirty() {}\n")

	st := newFakeStore()
	st.projects["ws"] = domain.ProjectRecord{ID: "ws", Kind: domain.ProjectKindWorkspace, Config: domain.ProjectConfig{DefaultBranch: "missing-main"}}
	st.sessions["ws-1"] = domain.SessionRecord{
		ID:        "ws-1",
		ProjectID: "ws",
		Metadata:  domain.SessionMetadata{WorkspacePath: root},
	}
	st.worktrees["ws-1"] = []domain.SessionWorktreeRecord{
		{SessionID: "ws-1", RepoName: domain.RootWorkspaceRepoName, WorktreePath: root, BaseSHA: rootBase},
		{SessionID: "ws-1", RepoName: "api", WorktreePath: child, BaseSHA: "missing-base"},
	}

	files, err := (&Service{store: st}).ListWorkspaceFiles(context.Background(), "ws-1")
	if err != nil {
		t.Fatal(err)
	}
	if files.CompareMode != WorkspaceCompareBase {
		t.Fatalf("workspace compare mode = %q, want base when at least one repo resolved", files.CompareMode)
	}
	if files.CompareBaseSHA != "" {
		t.Fatalf("workspace compare sha = %q, want empty for mixed repo bases", files.CompareBaseSHA)
	}
}
