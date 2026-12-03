package shellterm

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/apperr"
)

const testAppRunID = "app-run-current"

func testLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// newTestService wires a service with deterministic ids so assertions can name
// exact handles instead of matching on a prefix. Session resolution is not
// under test here, so it is wired with an empty locator; tests that need it
// use newTestServiceWithSessions.
func newTestService(rt *fakeShellRuntime, st *fakeShellTerminalStore, projects ProjectRootLocator) *Service {
	return newTestServiceWithSessions(rt, st, projects, &fakeSessionWorkspaceLocator{})
}

func newTestServiceWithSessions(rt *fakeShellRuntime, st *fakeShellTerminalStore, projects ProjectRootLocator, sessions SessionWorkspaceLocator) *Service {
	svc := NewService(rt, st, projects, sessions, "/data/dir", testAppRunID, testLogger())
	var n int
	svc.newHandleID = func() (string, error) {
		n++
		return "shellterm-test" + string(rune('0'+n)), nil
	}
	svc.now = func() time.Time { return time.Date(2026, 7, 20, 12, 0, 0, 0, time.UTC) }
	return svc
}

func TestRenameShellTerminalUpdatesTitle(t *testing.T) {
	st := &fakeShellTerminalStore{records: []ShellTerminalRecord{
		{HandleID: "shellterm-1", Title: "portfolio", AppRunID: testAppRunID},
	}}
	svc := newTestService(newFakeShellRuntime(), st, &fakeProjectRootLocator{})

	term, err := svc.RenameShellTerminal(context.Background(), "shellterm-1", "  deploy logs  ")
	if err != nil {
		t.Fatalf("RenameShellTerminal: %v", err)
	}
	if term.Title != "deploy logs" {
		t.Errorf("returned title = %q, want the trimmed new title", term.Title)
	}
	if st.records[0].Title != "deploy logs" {
		t.Errorf("stored title = %q, want the trimmed new title", st.records[0].Title)
	}
}

func TestRenameShellTerminalRejectsEmptyTitle(t *testing.T) {
	st := &fakeShellTerminalStore{records: []ShellTerminalRecord{{HandleID: "shellterm-1", Title: "portfolio"}}}
	svc := newTestService(newFakeShellRuntime(), st, &fakeProjectRootLocator{})

	_, err := svc.RenameShellTerminal(context.Background(), "shellterm-1", "   ")

	var apiErr *apperr.Error
	if !errors.As(err, &apiErr) || apiErr.Kind != apperr.KindInvalid {
		t.Fatalf("error = %v, want an invalid apierr", err)
	}
	if st.records[0].Title != "portfolio" {
		t.Errorf("title changed to %q on a rejected rename", st.records[0].Title)
	}
}

func TestRenameShellTerminalReturnsNotFoundForUnknownHandle(t *testing.T) {
	svc := newTestService(newFakeShellRuntime(), &fakeShellTerminalStore{}, &fakeProjectRootLocator{})

	_, err := svc.RenameShellTerminal(context.Background(), "shellterm-ghost", "whatever")

	var apiErr *apperr.Error
	if !errors.As(err, &apiErr) || apiErr.Kind != apperr.KindNotFound {
		t.Fatalf("error = %v, want a not-found apierr", err)
	}
}

func TestCloseShellTerminalDestroysRuntimeAndDeletesRecord(t *testing.T) {
	rt := newFakeShellRuntime()
	st := &fakeShellTerminalStore{}
	svc := newTestService(rt, st, &fakeProjectRootLocator{})

	term, err := svc.OpenShellTerminal(context.Background(), OpenShellTerminalInput{})
	if err != nil {
		t.Fatalf("OpenShellTerminal: %v", err)
	}
	if err := svc.CloseShellTerminal(context.Background(), term.HandleID); err != nil {
		t.Fatalf("CloseShellTerminal: %v", err)
	}

	if len(st.records) != 0 {
		t.Errorf("records = %+v, want the row deleted", st.records)
	}
	if len(rt.destroyed) != 1 || rt.destroyed[0] != term.HandleID {
		t.Errorf("destroyed = %v, want %q", rt.destroyed, term.HandleID)
	}
}

func TestCloseShellTerminalReturnsNotFoundForUnknownHandle(t *testing.T) {
	svc := newTestService(newFakeShellRuntime(), &fakeShellTerminalStore{}, &fakeProjectRootLocator{})

	err := svc.CloseShellTerminal(context.Background(), "shellterm-missing")

	var apiErr *apperr.Error
	if !errors.As(err, &apiErr) || apiErr.Kind != apperr.KindNotFound {
		t.Fatalf("error = %v, want a not-found apierr", err)
	}
}

// TestCloseShellTerminalKeepsRowWhenRuntimeStaysAlive is the regression for
// the bug where CloseShellTerminal deleted the row BEFORE attempting Destroy,
// so a shell that survived (destroy failed and IsAlive confirms it) would
// vanish from tracking while still running. A later session teardown that
// scans for this session's shells would then find nothing and remove the
// worktree out from under it. The row must now be kept, and the caller told
// the close didn't actually take.
func TestCloseShellTerminalKeepsRowWhenRuntimeStaysAlive(t *testing.T) {
	rt := newFakeShellRuntime()
	st := &fakeShellTerminalStore{}
	svc := newTestService(rt, st, &fakeProjectRootLocator{})

	term, err := svc.OpenShellTerminal(context.Background(), OpenShellTerminalInput{})
	if err != nil {
		t.Fatalf("OpenShellTerminal: %v", err)
	}
	rt.destroyErr = errors.New("tmux: kill-session refused")
	// aliveByHandle already has term.HandleID from the open above: still alive
	// despite the destroy error.

	err = svc.CloseShellTerminal(context.Background(), term.HandleID)

	var apiErr *apperr.Error
	if !errors.As(err, &apiErr) || apiErr.Kind != apperr.KindConflict {
		t.Fatalf("error = %v, want a conflict apierr", err)
	}
	if len(st.records) != 1 || st.records[0].HandleID != term.HandleID {
		t.Fatalf("records = %+v, want the still-alive shell's row kept", st.records)
	}
}

func TestNextShellTerminalTitleKeepsExistingNumbersStable(t *testing.T) {
	terminals := []ShellTerminalRecord{{Title: "Terminal"}, {Title: "Terminal 3"}, {Title: "logs"}}
	if got := nextShellTerminalTitle(terminals); got != "Terminal 4" {
		t.Errorf("title = %q, want %q", got, "Terminal 4")
	}
}
