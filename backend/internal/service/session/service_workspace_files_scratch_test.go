package session

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/apperr"
	"tallpine.eu/tallpine/backend/internal/domain"
)

func TestListWorkspaceFilesScratchUsesFilesystem(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	writeWorkspaceFile(t, root, "README.md", "one\ntwo\n")
	writeWorkspaceFile(t, root, ".env", "TOKEN=secret\n")
	writeWorkspaceFile(t, root, "nested/task.txt", "do it")
	writeWorkspaceFile(t, root, ".git/config", "[core]\n")
	if err := os.WriteFile(filepath.Join(root, "image.bin"), []byte{0, 1, 2, 3}, 0o644); err != nil {
		t.Fatal(err)
	}
	st := newFakeStore()
	st.projects["scratch"] = domain.ProjectRecord{ID: "scratch", Kind: domain.ProjectKindScratch}
	st.sessions["scratch-1"] = domain.SessionRecord{
		ID:        "scratch-1",
		ProjectID: "scratch",
		Metadata:  domain.SessionMetadata{WorkspacePath: root},
	}

	got, err := (&Service{store: st}).ListWorkspaceFiles(context.Background(), "scratch-1")
	if err != nil {
		t.Fatal(err)
	}
	byPath := map[string]WorkspaceFileSummary{}
	var paths []string
	for _, file := range got.Files {
		paths = append(paths, file.Path)
		byPath[file.Path] = file
		if file.Status != WorkspaceFileAdded {
			t.Fatalf("%s status = %q, want added", file.Path, file.Status)
		}
	}
	wantPaths := []string{".env", "README.md", "image.bin", "nested/task.txt"}
	if strings.Join(paths, "|") != strings.Join(wantPaths, "|") {
		t.Fatalf("paths = %#v, want %#v", paths, wantPaths)
	}
	if byPath["README.md"].Additions != 0 || byPath["README.md"].Deletions != 0 {
		t.Fatalf("README counts = +%d -%d, want +0 -0", byPath["README.md"].Additions, byPath["README.md"].Deletions)
	}
	if byPath["nested/task.txt"].Additions != 0 {
		t.Fatalf("nested/task.txt additions = %d, want 0", byPath["nested/task.txt"].Additions)
	}
	if !byPath["image.bin"].Binary || byPath["image.bin"].Additions != 0 || byPath["image.bin"].Deletions != 0 {
		t.Fatalf("binary summary = %#v, want binary with zero counts", byPath["image.bin"])
	}
	if !byPath["README.md"].Editable || byPath["image.bin"].Editable {
		t.Fatalf("editable flags = README:%v image:%v, want true/false", byPath["README.md"].Editable, byPath["image.bin"].Editable)
	}
	if _, ok := byPath[".git/config"]; ok {
		t.Fatal(".git content should not be listed for scratch")
	}
}

func TestListWorkspaceFilesScratchStopsAtFileLimit(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	for i := 0; i < maxWorkspaceFiles+1; i++ {
		writeWorkspaceFile(t, root, fmt.Sprintf("file-%05d.txt", i), "content\n")
	}
	st := newFakeStore()
	st.projects["scratch"] = domain.ProjectRecord{ID: "scratch", Kind: domain.ProjectKindScratch}
	st.sessions["scratch-1"] = domain.SessionRecord{
		ID:        "scratch-1",
		ProjectID: "scratch",
		Metadata:  domain.SessionMetadata{WorkspacePath: root},
	}

	got, err := (&Service{store: st}).ListWorkspaceFiles(context.Background(), "scratch-1")
	if err != nil {
		t.Fatal(err)
	}
	if !got.Truncated {
		t.Fatal("Truncated = false, want true")
	}
	if len(got.Files) != maxWorkspaceFiles {
		t.Fatalf("file count = %d, want %d", len(got.Files), maxWorkspaceFiles)
	}
}

func TestListWorkspaceFilesScratchSkipsSymlinkEscapes(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	outside := t.TempDir()
	writeWorkspaceFile(t, root, "real.txt", "inside\n")
	writeWorkspaceFile(t, outside, "secret.txt", "outside\n")
	if err := os.Symlink(filepath.Join(root, "real.txt"), filepath.Join(root, "inside-link.txt")); err != nil {
		t.Skipf("creating inside symlink: %v", err)
	}
	if err := os.Symlink(filepath.Join(outside, "secret.txt"), filepath.Join(root, "outside-link.txt")); err != nil {
		t.Skipf("creating outside symlink: %v", err)
	}
	st := newFakeStore()
	st.projects["scratch"] = domain.ProjectRecord{ID: "scratch", Kind: domain.ProjectKindScratch}
	st.sessions["scratch-1"] = domain.SessionRecord{
		ID:        "scratch-1",
		ProjectID: "scratch",
		Metadata:  domain.SessionMetadata{WorkspacePath: root},
	}

	got, err := (&Service{store: st}).ListWorkspaceFiles(context.Background(), "scratch-1")
	if err != nil {
		t.Fatal(err)
	}
	byPath := map[string]WorkspaceFileSummary{}
	for _, file := range got.Files {
		byPath[file.Path] = file
	}
	if _, ok := byPath["inside-link.txt"]; !ok {
		t.Fatalf("inside symlink was not listed: %#v", got.Files)
	}
	if _, ok := byPath["outside-link.txt"]; ok {
		t.Fatalf("outside symlink escape was listed: %#v", got.Files)
	}
}

func TestGetWorkspaceFileScratchReturnsContentWithEmptyDiff(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	writeWorkspaceFile(t, root, "README.md", "one\ntwo\n")
	st := newFakeStore()
	st.projects["scratch"] = domain.ProjectRecord{ID: "scratch", Kind: domain.ProjectKindScratch}
	st.sessions["scratch-1"] = domain.SessionRecord{
		ID:        "scratch-1",
		ProjectID: "scratch",
		Metadata:  domain.SessionMetadata{WorkspacePath: root},
	}

	got, err := (&Service{store: st}).GetWorkspaceFile(context.Background(), "scratch-1", "README.md", "")
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != WorkspaceFileAdded {
		t.Fatalf("status = %q, want added", got.Status)
	}
	if got.Content != "one\ntwo\n" {
		t.Fatalf("content = %q", got.Content)
	}
	if got.Additions != 2 || got.Deletions != 0 {
		t.Fatalf("counts = +%d -%d, want +2 -0", got.Additions, got.Deletions)
	}
	if got.Diff != "" || got.DiffTruncated {
		t.Fatalf("scratch diff = %q truncated=%v, want empty", got.Diff, got.DiffTruncated)
	}
	if !got.Editable {
		t.Fatal("Editable = false, want true for a complete UTF-8 text file")
	}
}

func TestGetWorkspaceFileMarksOversizedTextAsNotEditable(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	writeWorkspaceFile(t, root, "large.yaml", strings.Repeat("a", maxWorkspaceFileBytes+1))
	st := newFakeStore()
	st.projects["scratch"] = domain.ProjectRecord{ID: "scratch", Kind: domain.ProjectKindScratch}
	st.sessions["scratch-1"] = domain.SessionRecord{ID: "scratch-1", ProjectID: "scratch", Metadata: domain.SessionMetadata{WorkspacePath: root}}

	got, err := (&Service{store: st}).GetWorkspaceFile(context.Background(), "scratch-1", "large.yaml", "")
	if err != nil {
		t.Fatal(err)
	}
	if got.Editable || !got.ContentTruncated {
		t.Fatalf("editable=%v truncated=%v, want false/true", got.Editable, got.ContentTruncated)
	}
}

func TestGetWorkspaceFileRejectsTraversal(t *testing.T) {
	t.Parallel()

	repo := newWorkspaceRepo(t)
	st := newFakeStore()
	st.sessions["tp-1"] = domain.SessionRecord{ID: "tp-1", Metadata: domain.SessionMetadata{WorkspacePath: repo}}

	_, err := (&Service{store: st}).GetWorkspaceFile(context.Background(), "tp-1", "../secrets.txt", "")
	var e *apperr.Error
	if !errors.As(err, &e) || e.Kind != apperr.KindInvalid || e.Code != "INVALID_WORKSPACE_PATH" {
		t.Fatalf("err = %v, want bad request INVALID_WORKSPACE_PATH", err)
	}
}

func TestGetWorkspaceFileRejectsIntermediateSymlinkEscape(t *testing.T) {
	t.Parallel()

	repo := newWorkspaceRepo(t)
	outside := t.TempDir()
	writeWorkspaceFile(t, outside, "secret.txt", "outside workspace\n")
	linkWorkspaceDir(t, outside, filepath.Join(repo, "link"))
	st := newFakeStore()
	st.sessions["tp-1"] = domain.SessionRecord{ID: "tp-1", Metadata: domain.SessionMetadata{WorkspacePath: repo}}

	_, err := (&Service{store: st}).GetWorkspaceFile(context.Background(), "tp-1", "link/secret.txt", "")
	var e *apperr.Error
	if !errors.As(err, &e) || e.Kind != apperr.KindInvalid || e.Code != "INVALID_WORKSPACE_PATH" {
		t.Fatalf("err = %v, want bad request INVALID_WORKSPACE_PATH", err)
	}
}

func TestUpdateWorkspaceFileReplacesExistingTextWithOptimisticFingerprint(t *testing.T) {
	t.Parallel()

	repo := newWorkspaceRepo(t)
	writeWorkspaceFile(t, repo, "notes.txt", "before\n")
	st := newFakeStore()
	st.sessions["tp-1"] = domain.SessionRecord{ID: "tp-1", Metadata: domain.SessionMetadata{WorkspacePath: repo}}
	svc := &Service{store: st, workspaceCache: newWorkspaceCache(workspaceCacheTTL, time.Now)}

	before, err := svc.GetWorkspaceFile(context.Background(), "tp-1", "notes.txt", "")
	if err != nil {
		t.Fatal(err)
	}
	after, err := svc.UpdateWorkspaceFile(context.Background(), "tp-1", UpdateWorkspaceFileInput{
		Path:                    "notes.txt",
		Content:                 "after\n",
		ExpectedFileFingerprint: before.FileFingerprint,
	})
	if err != nil {
		t.Fatal(err)
	}
	if after.Content != "after\n" || after.FileFingerprint == before.FileFingerprint {
		t.Fatalf("updated detail = %#v", after)
	}
	data, err := os.ReadFile(filepath.Join(repo, "notes.txt"))
	if err != nil || string(data) != "after\n" {
		t.Fatalf("workspace content = %q err=%v", data, err)
	}
}

func TestUpdateWorkspaceFileRejectsStaleFingerprintWithoutWriting(t *testing.T) {
	t.Parallel()

	repo := newWorkspaceRepo(t)
	writeWorkspaceFile(t, repo, "notes.txt", "current\n")
	st := newFakeStore()
	st.sessions["tp-1"] = domain.SessionRecord{ID: "tp-1", Metadata: domain.SessionMetadata{WorkspacePath: repo}}
	svc := &Service{store: st, workspaceCache: newWorkspaceCache(workspaceCacheTTL, time.Now)}

	_, err := svc.UpdateWorkspaceFile(context.Background(), "tp-1", UpdateWorkspaceFileInput{
		Path:                    "notes.txt",
		Content:                 "replacement\n",
		ExpectedFileFingerprint: "stale",
	})
	var apiError *apperr.Error
	if !errors.As(err, &apiError) || apiError.Kind != apperr.KindConflict || apiError.Code != "WORKSPACE_FILE_STALE" {
		t.Fatalf("err = %v, want conflict WORKSPACE_FILE_STALE", err)
	}
	data, readErr := os.ReadFile(filepath.Join(repo, "notes.txt"))
	if readErr != nil || string(data) != "current\n" {
		t.Fatalf("workspace content = %q err=%v", data, readErr)
	}
}

func TestWorkspaceFileSizeDoesNotTreatTruncatedUTF8RuneAsBinary(t *testing.T) {
	t.Parallel()

	repo := t.TempDir()
	content := strings.Repeat("a", 8190) + "你tail"
	writeWorkspaceFile(t, repo, "translated.json", content)

	size, binary := workspaceFileSizeAndBinary(repo, "translated.json", WorkspaceFileModified)
	if binary {
		t.Fatal("valid UTF-8 file was classified as binary when the preview ended mid-rune")
	}
	if size != int64(len(content)) {
		t.Fatalf("size = %d, want %d", size, len(content))
	}
}
