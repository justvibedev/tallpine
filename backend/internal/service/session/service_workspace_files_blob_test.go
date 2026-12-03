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
)

func TestGetWorkspaceFileBlobReturnsBothSides(t *testing.T) {
	t.Parallel()

	repo := newWorkspaceRepo(t)
	writeWorkspaceFile(t, repo, "docs/logo.png", pngBytes("before"))
	runGit(t, repo, "add", ".")
	runGit(t, repo, "commit", "-m", "add logo")
	writeWorkspaceFile(t, repo, "docs/logo.png", pngBytes("after"))
	st := newFakeStore()
	st.sessions["tp-1"] = domain.SessionRecord{ID: "tp-1", Metadata: domain.SessionMetadata{WorkspacePath: repo}}
	svc := &Service{store: st}

	before, err := svc.GetWorkspaceFileBlob(context.Background(), "tp-1", "docs/logo.png", WorkspaceBlobBefore)
	if err != nil {
		t.Fatal(err)
	}
	if string(before.Data) != pngBytes("before") || before.MediaType != "image/png" {
		t.Fatalf("before blob = %q (%s)", before.Data, before.MediaType)
	}
	after, err := svc.GetWorkspaceFileBlob(context.Background(), "tp-1", "docs/logo.png", WorkspaceBlobAfter)
	if err != nil {
		t.Fatal(err)
	}
	if string(after.Data) != pngBytes("after") || after.Path != "docs/logo.png" {
		t.Fatalf("after blob = %q (%s)", after.Data, after.Path)
	}
}

// gitWorkspaceBlob asks git for the object size before it asks for the bytes,
// so a blob past the limit is refused instead of buffered into memory.
func TestGitWorkspaceBlobRefusesOversizedObjectBeforeReadingIt(t *testing.T) {
	t.Parallel()

	repo := newWorkspaceRepo(t)
	writeWorkspaceFile(t, repo, "docs/logo.png", pngBytes(strings.Repeat("x", 4096)))
	runGit(t, repo, "add", ".")
	runGit(t, repo, "commit", "-m", "add logo")

	if _, err := gitWorkspaceBlob(context.Background(), repo, "HEAD", "docs/logo.png", 64); err == nil {
		t.Fatal("oversized blob: want error, got nil")
	} else {
		var e *apperr.Error
		if !errors.As(err, &e) || e.Kind != apperr.KindInvalid || e.Code != "WORKSPACE_BLOB_TOO_LARGE" {
			t.Fatalf("err = %v, want apperr.Invalid WORKSPACE_BLOB_TOO_LARGE", err)
		}
	}
	if _, err := gitWorkspaceBlob(context.Background(), repo, "HEAD", "docs/logo.png", 1<<20); err != nil {
		t.Fatalf("blob within the limit: %v", err)
	}
}

func TestGetWorkspaceFileBlobHasNoBeforeSideForAddedFile(t *testing.T) {
	t.Parallel()

	repo := newWorkspaceRepo(t)
	writeWorkspaceFile(t, repo, "docs/logo.png", pngBytes("new"))
	st := newFakeStore()
	st.sessions["tp-1"] = domain.SessionRecord{ID: "tp-1", Metadata: domain.SessionMetadata{WorkspacePath: repo}}
	svc := &Service{store: st}

	if _, err := svc.GetWorkspaceFileBlob(context.Background(), "tp-1", "docs/logo.png", WorkspaceBlobBefore); err == nil {
		t.Fatal("before blob for an added file: want error, got nil")
	} else {
		var e *apperr.Error
		if !errors.As(err, &e) || e.Kind != apperr.KindNotFound || e.Code != "WORKSPACE_BLOB_NOT_FOUND" {
			t.Fatalf("err = %v, want apperr.NotFound WORKSPACE_BLOB_NOT_FOUND", err)
		}
	}
	after, err := svc.GetWorkspaceFileBlob(context.Background(), "tp-1", "docs/logo.png", WorkspaceBlobAfter)
	if err != nil {
		t.Fatal(err)
	}
	if string(after.Data) != pngBytes("new") {
		t.Fatalf("after blob = %q", after.Data)
	}
}

func TestGetWorkspaceFileBlobHasNoAfterSideForDeletedFile(t *testing.T) {
	t.Parallel()

	repo := newWorkspaceRepo(t)
	writeWorkspaceFile(t, repo, "docs/logo.png", pngBytes("before"))
	runGit(t, repo, "add", ".")
	runGit(t, repo, "commit", "-m", "add logo")
	if err := os.Remove(filepath.Join(repo, "docs", "logo.png")); err != nil {
		t.Fatal(err)
	}
	st := newFakeStore()
	st.sessions["tp-1"] = domain.SessionRecord{ID: "tp-1", Metadata: domain.SessionMetadata{WorkspacePath: repo}}
	svc := &Service{store: st}

	before, err := svc.GetWorkspaceFileBlob(context.Background(), "tp-1", "docs/logo.png", WorkspaceBlobBefore)
	if err != nil {
		t.Fatal(err)
	}
	if string(before.Data) != pngBytes("before") {
		t.Fatalf("before blob = %q", before.Data)
	}
	if _, err := svc.GetWorkspaceFileBlob(context.Background(), "tp-1", "docs/logo.png", WorkspaceBlobAfter); err == nil {
		t.Fatal("after blob for a deleted file: want error, got nil")
	}
	detail, err := svc.GetWorkspaceFile(context.Background(), "tp-1", "docs/logo.png", "")
	if err != nil {
		t.Fatal(err)
	}
	if !detail.Deleted || detail.ImageMediaType != "image/png" {
		t.Fatalf("deleted = %v, imageMediaType = %q", detail.Deleted, detail.ImageMediaType)
	}
}

func TestGetWorkspaceFileBlobReadsRenamedFileFromPreviousPath(t *testing.T) {
	t.Parallel()

	repo := newWorkspaceRepo(t)
	writeWorkspaceFile(t, repo, "docs/logo.png", pngBytes("before"))
	runGit(t, repo, "add", ".")
	runGit(t, repo, "commit", "-m", "add logo")
	runGit(t, repo, "mv", "docs/logo.png", "docs/brand.png")
	st := newFakeStore()
	st.sessions["tp-1"] = domain.SessionRecord{ID: "tp-1", Metadata: domain.SessionMetadata{WorkspacePath: repo}}

	before, err := (&Service{store: st}).GetWorkspaceFileBlob(context.Background(), "tp-1", "docs/brand.png", WorkspaceBlobBefore)
	if err != nil {
		t.Fatal(err)
	}
	if string(before.Data) != pngBytes("before") {
		t.Fatalf("before blob = %q", before.Data)
	}
}

func TestGetWorkspaceFileBlobTypesRenamedBeforeSideByItsOwnPath(t *testing.T) {
	t.Parallel()

	repo := newWorkspaceRepo(t)
	writeWorkspaceFile(t, repo, "docs/logo.png", pngBytes("before"))
	runGit(t, repo, "add", ".")
	runGit(t, repo, "commit", "-m", "add logo")
	runGit(t, repo, "mv", "docs/logo.png", "docs/logo.gif")
	st := newFakeStore()
	st.sessions["tp-1"] = domain.SessionRecord{ID: "tp-1", Metadata: domain.SessionMetadata{WorkspacePath: repo}}
	svc := &Service{store: st}

	// A rename that changes the extension must not type the historical bytes by
	// the new path: the controller sends nosniff, so a PNG labelled image/gif
	// never renders.
	before, err := svc.GetWorkspaceFileBlob(context.Background(), "tp-1", "docs/logo.gif", WorkspaceBlobBefore)
	if err != nil {
		t.Fatal(err)
	}
	if before.MediaType != "image/png" {
		t.Fatalf("before mediaType = %q, want image/png", before.MediaType)
	}
	after, err := svc.GetWorkspaceFileBlob(context.Background(), "tp-1", "docs/logo.gif", WorkspaceBlobAfter)
	if err != nil {
		t.Fatal(err)
	}
	if after.MediaType != "image/gif" {
		t.Fatalf("after mediaType = %q, want image/gif", after.MediaType)
	}
}

func TestGetWorkspaceFileBlobRejectsRenameFromANonImagePath(t *testing.T) {
	t.Parallel()

	repo := newWorkspaceRepo(t)
	writeWorkspaceFile(t, repo, "docs/logo.bin", pngBytes("before"))
	runGit(t, repo, "add", ".")
	runGit(t, repo, "commit", "-m", "add blob")
	runGit(t, repo, "mv", "docs/logo.bin", "docs/logo.png")
	st := newFakeStore()
	st.sessions["tp-1"] = domain.SessionRecord{ID: "tp-1", Metadata: domain.SessionMetadata{WorkspacePath: repo}}

	_, err := (&Service{store: st}).GetWorkspaceFileBlob(context.Background(), "tp-1", "docs/logo.png", WorkspaceBlobBefore)
	var e *apperr.Error
	if !errors.As(err, &e) || e.Kind != apperr.KindInvalid || e.Code != "UNSUPPORTED_WORKSPACE_BLOB" {
		t.Fatalf("err = %v, want apperr.Invalid UNSUPPORTED_WORKSPACE_BLOB", err)
	}
}

func TestGetWorkspaceFileBlobRejectsNonImagePaths(t *testing.T) {
	t.Parallel()

	repo := newWorkspaceRepo(t)
	st := newFakeStore()
	st.sessions["tp-1"] = domain.SessionRecord{ID: "tp-1", Metadata: domain.SessionMetadata{WorkspacePath: repo}}

	_, err := (&Service{store: st}).GetWorkspaceFileBlob(context.Background(), "tp-1", "README.md", WorkspaceBlobAfter)
	var e *apperr.Error
	if !errors.As(err, &e) || e.Kind != apperr.KindInvalid || e.Code != "UNSUPPORTED_WORKSPACE_BLOB" {
		t.Fatalf("err = %v, want apperr.Invalid UNSUPPORTED_WORKSPACE_BLOB", err)
	}
}

func TestGetWorkspaceFileBlobRejectsUnknownSide(t *testing.T) {
	t.Parallel()

	repo := newWorkspaceRepo(t)
	st := newFakeStore()
	st.sessions["tp-1"] = domain.SessionRecord{ID: "tp-1", Metadata: domain.SessionMetadata{WorkspacePath: repo}}

	_, err := (&Service{store: st}).GetWorkspaceFileBlob(context.Background(), "tp-1", "docs/logo.png", "sideways")
	var e *apperr.Error
	if !errors.As(err, &e) || e.Kind != apperr.KindInvalid || e.Code != "INVALID_WORKSPACE_BLOB_SIDE" {
		t.Fatalf("err = %v, want apperr.Invalid INVALID_WORKSPACE_BLOB_SIDE", err)
	}
}
