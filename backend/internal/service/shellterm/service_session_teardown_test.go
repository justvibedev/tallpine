package shellterm

import (
	"context"
	"errors"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/apperr"
	"tallpine.eu/tallpine/backend/internal/domain"
)

// TestOpenShellTerminalDoesNotAllocateGateForUnknownSession is the regression
// for the unbounded-growth bug: a stream of requests naming made-up session
// ids used to allocate a permanent gate map entry each time, before the
// session id was ever validated. The session must now be confirmed to exist
// before any gate state is touched, so an invalid id leaves the gate map
// untouched.
func TestOpenShellTerminalDoesNotAllocateGateForUnknownSession(t *testing.T) {
	sessions := &fakeSessionWorkspaceLocator{sessions: map[domain.SessionID]fakeSessionWorkspace{}}
	svc := newTestServiceWithSessions(newFakeShellRuntime(), &fakeShellTerminalStore{}, &fakeProjectRootLocator{}, sessions)

	for _, id := range []domain.SessionID{"ghost-1", "ghost-2", "ghost-3"} {
		if _, err := svc.OpenShellTerminal(context.Background(), OpenShellTerminalInput{SessionID: id}); err == nil {
			t.Fatalf("OpenShellTerminal(%s): want an error for an unknown session", id)
		}
	}

	if len(svc.gates) != 0 {
		t.Errorf("gates = %+v, want no entries allocated for sessions that never validated", svc.gates)
	}
}

// BeginSessionTeardown is what Session Manager calls before releasing a
// session's worktree (Kill, Cleanup, RetireForReplacement, save-and-teardown),
// so a shell terminal scoped to that session never survives pointed at a
// directory that is about to be removed.
func TestBeginSessionTeardownDestroysRuntimeAndDeletesRows(t *testing.T) {
	rt := newFakeShellRuntime()
	st := &fakeShellTerminalStore{records: []ShellTerminalRecord{
		{HandleID: "shellterm-1", SessionID: "portfolio-3", WorkingDir: "/ws/portfolio-3"},
		{HandleID: "shellterm-2", SessionID: "portfolio-3", WorkingDir: "/ws/portfolio-3"},
		{HandleID: "shellterm-other", SessionID: "other-session", WorkingDir: "/ws/other"},
	}}
	rt.aliveByHandle["shellterm-1"] = true
	rt.aliveByHandle["shellterm-2"] = true
	rt.aliveByHandle["shellterm-other"] = true
	svc := newTestService(rt, st, &fakeProjectRootLocator{})

	release, err := svc.BeginSessionTeardown(context.Background(), "portfolio-3")
	if err != nil {
		t.Fatalf("BeginSessionTeardown: %v", err)
	}
	release()

	if len(rt.destroyed) != 2 {
		t.Fatalf("destroyed = %v, want both of the session's shells torn down", rt.destroyed)
	}
	if len(st.records) != 1 || st.records[0].HandleID != "shellterm-other" {
		t.Fatalf("records = %+v, want only the other session's shell left", st.records)
	}
}

// A destroy error alone is not proof the shell survived — some runtimes error
// on an already-gone handle. When IsAlive confirms it is in fact dead, the row
// must still be cleaned up rather than left stranded.
func TestBeginSessionTeardownContinuesPastDestroyFailureWhenConfirmedDead(t *testing.T) {
	rt := newFakeShellRuntime()
	rt.destroyErr = errors.New("tmux: no such session")
	st := &fakeShellTerminalStore{records: []ShellTerminalRecord{
		{HandleID: "shellterm-1", SessionID: "portfolio-3"},
		{HandleID: "shellterm-2", SessionID: "portfolio-3"},
	}}
	svc := newTestService(rt, st, &fakeProjectRootLocator{})
	// rt.aliveByHandle has no entry for either handle, so IsAlive answers false:
	// confirmed dead despite the destroy error.

	release, err := svc.BeginSessionTeardown(context.Background(), "portfolio-3")
	if err != nil {
		t.Fatalf("BeginSessionTeardown: %v", err)
	}
	release()
	if len(st.records) != 0 {
		t.Errorf("records = %+v, want both rows deleted once IsAlive confirmed them dead", st.records)
	}
}

// TestBeginSessionTeardownReturnsErrorAndKeepsRowWhenRuntimeStaysAlive is the
// regression for the bug where a Destroy error was logged and the row deleted
// anyway: a live PTY that survives Destroy must keep its row (still
// tracked/re-attachable) and must fail BeginSessionTeardown, so the caller
// knows not to remove the worktree out from under it.
func TestBeginSessionTeardownReturnsErrorAndKeepsRowWhenRuntimeStaysAlive(t *testing.T) {
	rt := newFakeShellRuntime()
	rt.destroyErr = errors.New("tmux: kill-session refused")
	st := &fakeShellTerminalStore{records: []ShellTerminalRecord{
		{HandleID: "shellterm-1", SessionID: "portfolio-3"},
	}}
	rt.aliveByHandle["shellterm-1"] = true // still alive despite the destroy error
	svc := newTestService(rt, st, &fakeProjectRootLocator{})

	release, err := svc.BeginSessionTeardown(context.Background(), "portfolio-3")
	if err == nil {
		t.Fatal("BeginSessionTeardown: want an error, the runtime is still alive")
	}
	if release != nil {
		t.Error("release should be nil on a failed Begin — the gate already released itself")
	}

	if len(st.records) != 1 || st.records[0].HandleID != "shellterm-1" {
		t.Fatalf("records = %+v, want the still-alive shell's row kept", st.records)
	}
}

func TestBeginSessionTeardownNoopWhenSessionHasNoShells(t *testing.T) {
	rt := newFakeShellRuntime()
	st := &fakeShellTerminalStore{records: []ShellTerminalRecord{
		{HandleID: "shellterm-other", SessionID: "other-session"},
	}}
	svc := newTestService(rt, st, &fakeProjectRootLocator{})

	release, err := svc.BeginSessionTeardown(context.Background(), "portfolio-3")
	if err != nil {
		t.Fatalf("BeginSessionTeardown: %v", err)
	}
	release()
	if len(rt.destroyed) != 0 {
		t.Errorf("destroyed = %v, want nothing torn down", rt.destroyed)
	}
	if len(st.records) != 1 {
		t.Errorf("records = %+v, want the unrelated shell left alone", st.records)
	}
}

// TestBeginSessionTeardownReleaseIsAcquisitionSpecific is the regression for
// the bug where releasing a session's gate was keyed by session id alone: a
// stray or duplicate release call for session X could unlock a DIFFERENT,
// still in-flight Begin for that same X. The release function Begin returns
// is now tied to that one acquisition — a stray call to an old release must
// not touch a newer acquisition's lock, even for the same session id.
func TestBeginSessionTeardownReleaseIsAcquisitionSpecific(t *testing.T) {
	rt := newFakeShellRuntime()
	st := &fakeShellTerminalStore{}
	svc := newTestService(rt, st, &fakeProjectRootLocator{})

	release1, err := svc.BeginSessionTeardown(context.Background(), "portfolio-3")
	if err != nil {
		t.Fatalf("Begin 1: %v", err)
	}
	release1()

	release2, err := svc.BeginSessionTeardown(context.Background(), "portfolio-3")
	if err != nil {
		t.Fatalf("Begin 2: %v", err)
	}

	// A stray repeat of the FIRST acquisition's release must not touch the
	// second, still in-flight acquisition's hold.
	release1()

	gate := svc.sessionGateFor("portfolio-3")
	if gateIsFree(gate) {
		t.Fatal("a stray release from an old acquisition freed a different, still-open acquisition's gate")
	}

	release2()
	if !gateIsFree(gate) {
		t.Fatal("the correct acquisition's release did not free the gate")
	}
}

// gateIsFree reports whether the gate can be taken right now, leaving it as it
// found it.
func gateIsFree(g *sessionGate) bool {
	select {
	case g.ch <- struct{}{}:
		<-g.ch
		return true
	default:
		return false
	}
}

// shrinkSessionGateWait makes a contended acquire give up quickly so tests
// need not wait out the production budget.
func shrinkSessionGateWait(t *testing.T, d time.Duration) {
	t.Helper()
	orig := sessionGateWaitTimeout
	sessionGateWaitTimeout = d
	t.Cleanup(func() { sessionGateWaitTimeout = orig })
}

// TestOpenShellTerminalAbortsWhenContextCancelledWaitingForGate: sync.Mutex.Lock
// is uninterruptible, so a teardown whose workspace.Destroy stalls used to park
// every waiter forever — an HTTP handler blocked there could not notice its
// client disconnecting or its deadline passing. A waiter must now abort on
// context cancellation instead of hanging.
func TestOpenShellTerminalAbortsWhenContextCancelledWaitingForGate(t *testing.T) {
	shrinkSessionGateWait(t, 10*time.Second) // long: cancellation must win, not the budget
	rt := newFakeShellRuntime()
	projects := &fakeProjectRootLocator{roots: map[domain.ProjectID]string{"portfolio": "/repos/portfolio"}}
	sessions := &fakeSessionWorkspaceLocator{sessions: map[domain.SessionID]fakeSessionWorkspace{
		"portfolio-3": {workspacePath: "", projectID: "portfolio"},
	}}
	svc := newTestServiceWithSessions(rt, &fakeShellTerminalStore{}, projects, sessions)

	release, err := svc.BeginSessionTeardown(context.Background(), "portfolio-3")
	if err != nil {
		t.Fatalf("BeginSessionTeardown: %v", err)
	}
	defer release()

	ctx, cancel := context.WithCancel(context.Background())
	reachedGate := make(chan struct{})
	svc.onSessionGateWait = func(domain.SessionID) { close(reachedGate) }

	openDone := make(chan error, 1)
	go func() {
		_, err := svc.OpenShellTerminal(ctx, OpenShellTerminalInput{ProjectID: "portfolio", SessionID: "portfolio-3"})
		openDone <- err
	}()

	select {
	case <-reachedGate:
	case <-time.After(2 * time.Second):
		t.Fatal("OpenShellTerminal never reached the gate")
	}
	cancel()

	select {
	case err := <-openDone:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("error = %v, want context.Canceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("OpenShellTerminal did not abort after its context was cancelled")
	}
}

// A gate held by a wedged teardown must eventually surface a retryable error
// rather than blocking the request forever.
func TestOpenShellTerminalGivesUpWaitingForAWedgedGate(t *testing.T) {
	shrinkSessionGateWait(t, 30*time.Millisecond)
	rt := newFakeShellRuntime()
	projects := &fakeProjectRootLocator{roots: map[domain.ProjectID]string{"portfolio": "/repos/portfolio"}}
	sessions := &fakeSessionWorkspaceLocator{sessions: map[domain.SessionID]fakeSessionWorkspace{
		"portfolio-3": {workspacePath: "", projectID: "portfolio"},
	}}
	svc := newTestServiceWithSessions(rt, &fakeShellTerminalStore{}, projects, sessions)

	release, err := svc.BeginSessionTeardown(context.Background(), "portfolio-3")
	if err != nil {
		t.Fatalf("BeginSessionTeardown: %v", err)
	}
	defer release() // never released before the open below gives up

	_, err = svc.OpenShellTerminal(context.Background(), OpenShellTerminalInput{ProjectID: "portfolio", SessionID: "portfolio-3"})

	var apiErr *apperr.Error
	if !errors.As(err, &apiErr) || apiErr.Kind != apperr.KindConflict {
		t.Fatalf("error = %v, want a conflict apierr the client can retry", err)
	}
}

func TestCloseShellTerminalAbortsWhenContextCancelledWaitingForGate(t *testing.T) {
	shrinkSessionGateWait(t, 10*time.Second)
	rt := newFakeShellRuntime()
	st := &fakeShellTerminalStore{}
	svc := newTestService(rt, st, &fakeProjectRootLocator{})

	release, err := svc.BeginSessionTeardown(context.Background(), "portfolio-3")
	if err != nil {
		t.Fatalf("BeginSessionTeardown: %v", err)
	}
	defer release()

	st.records = append(st.records, ShellTerminalRecord{HandleID: "shellterm-1", SessionID: "portfolio-3"})
	ctx, cancel := context.WithCancel(context.Background())
	reachedGate := make(chan struct{})
	svc.onSessionGateWait = func(domain.SessionID) { close(reachedGate) }

	closeDone := make(chan error, 1)
	go func() { closeDone <- svc.CloseShellTerminal(ctx, "shellterm-1") }()

	select {
	case <-reachedGate:
	case <-time.After(2 * time.Second):
		t.Fatal("CloseShellTerminal never reached the gate")
	}
	cancel()

	select {
	case err := <-closeDone:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("error = %v, want context.Canceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("CloseShellTerminal did not abort after its context was cancelled")
	}
}

// TestBeginSessionTeardownBlocksConcurrentOpenUntilEnd is the deterministic
// interleaving proof for the race the bug shipped with: a snapshot SELECT
// could miss a shell OpenShellTerminal inserted a moment later, right before
// the worktree was destroyed. BeginSessionTeardown now holds the session's
// gate across the whole teardown window, so a concurrent Open cannot
// interleave — it blocks until the release function unlocks the gate.
//
// The onSessionGateWait hook is what makes this deterministic rather than
// timing-based: without it, "openDone hasn't fired after 50ms" is equally
// consistent with "correctly blocked" and "goroutine never got scheduled yet"
// — a broken gate that didn't block at all could still pass by accident on a
// slow machine. Waiting on the hook first proves the goroutine actually
// reached gate.mu.Lock() before asserting it's stuck there.
func TestBeginSessionTeardownBlocksConcurrentOpenUntilEnd(t *testing.T) {
	rt := newFakeShellRuntime()
	st := &fakeShellTerminalStore{}
	projects := &fakeProjectRootLocator{roots: map[domain.ProjectID]string{"portfolio": "/repos/portfolio"}}
	sessions := &fakeSessionWorkspaceLocator{sessions: map[domain.SessionID]fakeSessionWorkspace{
		"portfolio-3": {workspacePath: "", projectID: "portfolio"},
	}}
	svc := newTestServiceWithSessions(rt, st, projects, sessions)

	release, err := svc.BeginSessionTeardown(context.Background(), "portfolio-3")
	if err != nil {
		t.Fatalf("BeginSessionTeardown: %v", err)
	}

	reachedGate := make(chan struct{})
	svc.onSessionGateWait = func(id domain.SessionID) {
		if id == "portfolio-3" {
			close(reachedGate)
		}
	}

	openDone := make(chan error, 1)
	go func() {
		_, err := svc.OpenShellTerminal(context.Background(), OpenShellTerminalInput{ProjectID: "portfolio", SessionID: "portfolio-3"})
		openDone <- err
	}()

	select {
	case <-reachedGate:
		// The goroutine is now blocked on (or about to call) gate.mu.Lock().
	case <-time.After(2 * time.Second):
		t.Fatal("OpenShellTerminal never reached the gate acquisition point")
	}

	select {
	case <-openDone:
		t.Fatal("OpenShellTerminal returned while the teardown gate was still held")
	case <-time.After(50 * time.Millisecond):
		// Having proven it reached the gate, "still not done" now means
		// "genuinely blocked" rather than "not scheduled yet".
	}

	release()

	select {
	case err := <-openDone:
		if err != nil {
			t.Fatalf("OpenShellTerminal after release: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("OpenShellTerminal did not unblock after release")
	}
}

// TestCloseShellTerminalBlocksUntilSessionTeardownReleases is the regression
// for the bug where CloseShellTerminal never took the session gate at all: it
// deleted a session-scoped shell's row directly, so a BeginSessionTeardown
// racing the same close could run its SELECT before the delete landed, see
// nothing to drain, and let Session Manager remove the worktree while the
// close's own Destroy call was still in flight or had failed. Close must now
// serialize against a teardown for the same session exactly like Open does.
func TestCloseShellTerminalBlocksUntilSessionTeardownReleases(t *testing.T) {
	rt := newFakeShellRuntime()
	st := &fakeShellTerminalStore{}
	svc := newTestService(rt, st, &fakeProjectRootLocator{})

	// Nothing scoped to the session yet, so Begin's own drain finds nothing and
	// succeeds trivially — it still holds the gate via the returned release.
	release, err := svc.BeginSessionTeardown(context.Background(), "portfolio-3")
	if err != nil {
		t.Fatalf("BeginSessionTeardown: %v", err)
	}

	// The row Close will target appears only now — standing in for a shell
	// that showed up while the session's gate was already held, which is
	// exactly the interleaving the gate exists to serialize against.
	st.records = append(st.records, ShellTerminalRecord{HandleID: "shellterm-1", SessionID: "portfolio-3"})
	rt.aliveByHandle["shellterm-1"] = true

	reachedGate := make(chan struct{})
	svc.onSessionGateWait = func(id domain.SessionID) {
		if id == "portfolio-3" {
			close(reachedGate)
		}
	}

	closeDone := make(chan error, 1)
	go func() {
		closeDone <- svc.CloseShellTerminal(context.Background(), "shellterm-1")
	}()

	select {
	case <-reachedGate:
	case <-time.After(2 * time.Second):
		t.Fatal("CloseShellTerminal never reached the gate acquisition point")
	}

	select {
	case <-closeDone:
		t.Fatal("CloseShellTerminal returned while the teardown gate was still held")
	case <-time.After(50 * time.Millisecond):
	}

	release()

	select {
	case err := <-closeDone:
		if err != nil {
			t.Fatalf("CloseShellTerminal after release: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("CloseShellTerminal did not unblock after release")
	}
}

// A shell with no session (opened from the topbar or /terminals) has no
// worktree teardown to race, so closing it must never touch the gate at all.
func TestCloseShellTerminalDoesNotGateStandaloneShells(t *testing.T) {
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
	if len(svc.gates) != 0 {
		t.Errorf("gates = %+v, want no gate allocated for a session-less shell", svc.gates)
	}
}
