package tmux

import (
	"context"
	"errors"
	"os/exec"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/ports"
)

// -- Destroy tests --

func TestDestroyIsIdempotentWhenSessionMissing(t *testing.T) {
	r, fr := newTestRuntime(0)
	// First output feeds list-panes (which also errors here → no sids); fr.err
	// applies to every call, so the missing-session marker must also cover the
	// detach-on-destroy set-option, not just kill-session (both must be
	// tolerated as idempotent, see the fail-closed change in Destroy).
	fr.outputs = [][]byte{nil, []byte("can't find session: sess-1"), []byte("can't find session: sess-1")}
	fr.err = &exec.ExitError{}

	if err := r.Destroy(context.Background(), ports.RuntimeHandle{ID: "sess-1"}); err != nil {
		t.Fatalf("Destroy: %v", err)
	}
	if len(fr.calls) != 3 || fr.calls[0].args[0] != "list-panes" || fr.calls[1].args[0] != "set-option" || fr.calls[2].args[0] != "kill-session" {
		t.Fatalf("calls = %#v, want list-panes, set-option, then kill-session", fr.calls)
	}
}

func TestDestroyIsIdempotentWhenNoServer(t *testing.T) {
	r, fr := newTestRuntime(0)
	fr.outputs = [][]byte{nil, []byte("no server running on /tmp/tmux-1000/default"), []byte("no server running on /tmp/tmux-1000/default")}
	fr.err = &exec.ExitError{}

	if err := r.Destroy(context.Background(), ports.RuntimeHandle{ID: "sess-1"}); err != nil {
		t.Fatalf("Destroy no-server: %v", err)
	}
}

// Same teardown generosity for the tmux ≥ 3.4 absent-server wording.
func TestDestroyIsIdempotentWhenSocketAbsent(t *testing.T) {
	r, fr := newTestRuntime(0)
	fr.outputs = [][]byte{
		nil,
		[]byte("error connecting to /tmp/tmux-1000/default (No such file or directory)"),
		[]byte("error connecting to /tmp/tmux-1000/default (No such file or directory)"),
	}
	fr.err = &exec.ExitError{}

	if err := r.Destroy(context.Background(), ports.RuntimeHandle{ID: "sess-1"}); err != nil {
		t.Fatalf("Destroy socket-absent: %v", err)
	}
}

// The migration-deployment reboot case: every probe on both sockets hits the
// absent-socket text, and kill-session still resolves to "nothing to kill"
// instead of surfacing the probe failure.
func TestDestroyIsIdempotentWhenBothMigrationSocketsAbsent(t *testing.T) {
	r := New(Options{
		Binary:       "bundled-tmux-test",
		LegacyBinary: "system-tmux-test",
		SocketName:   "ao",
		Timeout:      time.Second,
	})
	absent := fakeRunnerResult{
		out: []byte("error connecting to /tmp/tmux-1000/missing (No such file or directory)"),
		err: &exec.ExitError{},
	}
	fr := &fakeRunnerSequence{results: []fakeRunnerResult{absent}} // repeated for every call
	r.runner = fr

	if err := r.Destroy(context.Background(), ports.RuntimeHandle{ID: "sess-1"}); err != nil {
		t.Fatalf("Destroy: %v", err)
	}
	sawKill := false
	for _, c := range fr.calls {
		// Socket-qualified argv carries the "-L <name>" prefix, so scan for the
		// subcommand instead of expecting it at args[0].
		for _, a := range c.args {
			if a == "kill-session" {
				sawKill = true
			}
		}
	}
	if !sawKill {
		t.Fatal("Destroy never reached kill-session")
	}
}

func TestDestroyReportsUnexpectedFailures(t *testing.T) {
	r, fr := newTestRuntime(0)
	fr.outputs = [][]byte{nil, nil, []byte("permission denied")}
	fr.err = &exec.ExitError{}

	if err := r.Destroy(context.Background(), ports.RuntimeHandle{ID: "sess-1"}); err == nil {
		t.Fatal("Destroy: got nil, want unexpected failure error")
	}
}

func TestDestroyArgs(t *testing.T) {
	r, fr := newTestRuntime(0)
	fr.outputs = [][]byte{nil, nil, nil}

	if err := r.Destroy(context.Background(), ports.RuntimeHandle{ID: "sess-1"}); err != nil {
		t.Fatalf("Destroy: %v", err)
	}
	// list-panes discovers pane sessions; set-option re-asserts detach-on-destroy
	// (see setDetachOnDestroyOnArgs) for handles Create never ran on; kill-session
	// (exact-match target =<id>) tears the session down.
	if got, want := fr.calls[0].args, listPanePIDsArgs("sess-1"); !reflect.DeepEqual(got, want) {
		t.Fatalf("list-panes args = %#v, want %#v", got, want)
	}
	if got, want := fr.calls[1].args, setDetachOnDestroyOnArgs("sess-1"); !reflect.DeepEqual(got, want) {
		t.Fatalf("set-option args = %#v, want %#v", got, want)
	}
	if got, want := fr.calls[2].args, killSessionArgs("sess-1"); !reflect.DeepEqual(got, want) {
		t.Fatalf("destroy args = %#v, want %#v", got, want)
	}
}

// TestDestroyPreservesErrorAndRetryPathOnTransientKillSessionFailure pins
// "treat only confirmed absence as idempotent" for kill-session's own result,
// not just the pre-kill guard. A transient kill-session failure (connection
// refused here) does not prove the session actually died — the kill may not
// have run at all. Destroy must return that error rather than swallow it,
// because a caller reading nil as success could mark the session terminated
// and delete its worktree while the session, and its detach-on-destroy
// guard's target, might still be alive. It must also leave the cached socket
// mapping alone: this test runs Destroy on a legacy-adopted handle (so the
// socket is cached after the first call, see socketForSession) and confirms
// a second Destroy call goes straight back through the cached socket instead
// of re-running discovery from scratch, proving the retry path survived.
func TestDestroyPreservesErrorAndRetryPathOnTransientKillSessionFailure(t *testing.T) {
	r := New(Options{
		Binary:       "bundled-tmux-test",
		LegacyBinary: "system-tmux-test",
		SocketName:   "ao",
		Timeout:      time.Second,
	})
	fr := &fakeRunnerSequence{results: []fakeRunnerResult{
		{out: []byte("can't find session: sess-1"), err: &exec.ExitError{}}, // private probe: missing
		{},                    // legacy discovery: found
		{},                    // enforceDetachOnDestroy: set-option
		{out: []byte("on\n")}, // enforceDetachOnDestroy: verify
		{},                    // list-panes (first Destroy call)
		{},                    // pre-kill set-option (first Destroy call)
		{out: []byte("error connecting to /tmp/tmux-1000/default (Connection refused)"), err: &exec.ExitError{}}, // kill-session: transient
		{}, // list-panes (second Destroy call)
		{}, // pre-kill set-option (second Destroy call)
		{}, // kill-session (second Destroy call): succeeds
	}}
	r.runner = fr
	handle := ports.RuntimeHandle{ID: "sess-1"}

	err := r.Destroy(context.Background(), handle)
	if err == nil {
		t.Fatal("Destroy: got nil, want error on a transient kill-session failure")
	}
	if !strings.Contains(err.Error(), "sess-1") {
		t.Fatalf("Destroy err = %v, want it to name the session", err)
	}

	if err := r.Destroy(context.Background(), handle); err != nil {
		t.Fatalf("retry Destroy: %v, want nil (socket mapping must have survived the first failure)", err)
	}

	if len(fr.calls) != 10 {
		t.Fatalf("calls = %d, want 10 (4 discovery/enforcement calls once, plus 3 Destroy calls per attempt): %+v", len(fr.calls), fr.calls)
	}
	// The retry's three calls (list-panes, set-option, kill-session) must be
	// exactly that — no interleaved has-session probe, which would mean the
	// socket mapping was forgotten and adoption ran again from scratch.
	// Legacy-socket calls carry a "-L default" prefix (see runOnSocket), so the
	// subcommand is the third arg, not the first.
	retrySubcommands := []string{fr.calls[7].args[2], fr.calls[8].args[2], fr.calls[9].args[2]}
	want := []string{"list-panes", "set-option", "kill-session"}
	if !reflect.DeepEqual(retrySubcommands, want) {
		t.Fatalf("retry call subcommands = %#v, want %#v (socket mapping was not preserved)", retrySubcommands, want)
	}
}

// TestDestroyFailsClosedWhenDetachOnDestroySettingFails pins the fail-closed
// requirement: if the detach-on-destroy guard cannot be confirmed for an
// unexpected reason (anything other than the session/server already being
// gone), Destroy must not reach kill-session. A session that dies with the
// guard still off can hand Tallpine's terminal, and its input, to one of the user's
// own tmux sessions (issue #4223) — proceeding on an unconfirmed guard would
// reopen exactly that gap. kill-session is configured here to succeed if
// called, so the assertion only passes if Destroy actually stopped short of
// it.
func TestDestroyFailsClosedWhenDetachOnDestroySettingFails(t *testing.T) {
	r, _ := newTestRuntime(0)
	fr := &fakeRunnerSelectiveErr{exitErrOn: "set-option", errOutput: []byte("permission denied")}
	r.runner = fr

	err := r.Destroy(context.Background(), ports.RuntimeHandle{ID: "sess-1"})
	if err == nil {
		t.Fatal("Destroy: got nil, want error when the detach-on-destroy set-option fails unexpectedly")
	}
	for _, c := range fr.calls {
		if len(c.args) > 0 && c.args[0] == "kill-session" {
			t.Fatal("Destroy reached kill-session despite an unconfirmed detach-on-destroy guard")
		}
	}
}

// TestDestroyFailsClosedWhenDetachOnDestroySettingConnectionRefused pins the
// narrower half of the fail-closed guard: "connection refused" (and the other
// transient wording in transientServerFailureOutput's protocol-mismatch /
// unexpected-exit cases) means the probe was inconclusive, not that the
// session or server is confirmed gone (see confirmedAbsentOutput). Treating
// it as safe would let a merely flaky set-option wave kill-session through
// with the guard unconfirmed, reopening the same terminal/input transfer
// risk.
func TestDestroyFailsClosedWhenDetachOnDestroySettingConnectionRefused(t *testing.T) {
	r, _ := newTestRuntime(0)
	fr := &fakeRunnerSelectiveErr{
		exitErrOn: "set-option",
		errOutput: []byte("error connecting to /tmp/tmux-1000/default (Connection refused)"),
	}
	r.runner = fr

	err := r.Destroy(context.Background(), ports.RuntimeHandle{ID: "sess-1"})
	if err == nil {
		t.Fatal("Destroy: got nil, want error when the detach-on-destroy set-option hits a transient connection failure")
	}
	for _, c := range fr.calls {
		if len(c.args) > 0 && c.args[0] == "kill-session" {
			t.Fatal("Destroy reached kill-session despite an unconfirmed detach-on-destroy guard (connection refused is not confirmed absence)")
		}
	}
}

// TestDestroyIsIdempotentWhenDetachOnDestroySettingReportsSessionMissing
// covers the other half of the fail-closed change: a set-option failure that
// definitively means the session is already gone (the same idempotent case
// kill-session itself tolerates) must not block teardown.
func TestDestroyIsIdempotentWhenDetachOnDestroySettingReportsSessionMissing(t *testing.T) {
	r, fr := newTestRuntime(0)
	// list-panes: no session, no panes. set-option: session missing. kill-session:
	// session missing too (the ordinary double-kill case).
	fr.outputs = [][]byte{nil, []byte("can't find session: sess-1"), []byte("can't find session: sess-1")}
	fr.err = &exec.ExitError{}

	if err := r.Destroy(context.Background(), ports.RuntimeHandle{ID: "sess-1"}); err != nil {
		t.Fatalf("Destroy: %v", err)
	}
	if len(fr.calls) != 3 || fr.calls[2].args[0] != "kill-session" {
		t.Fatalf("calls = %#v, want kill-session still attempted after a missing-session set-option", fr.calls)
	}
}

// TestDestroyIsIdempotentWhenDetachOnDestroySettingReportsNoSuchSession pins
// the wording real tmux (3.6a) prints when set-option targets a missing exact
// "=<id>:" session: "no such session: =<id>:", not "can't find session".
// Reading it as a hard failure made the reviewer launcher's stale-pane
// pre-clean fail on every first launch of a fresh review-<worker> handle.
func TestDestroyIsIdempotentWhenDetachOnDestroySettingReportsNoSuchSession(t *testing.T) {
	r, fr := newTestRuntime(0)
	fr.outputs = [][]byte{
		[]byte("can't find session: sess-1"), // list-panes
		[]byte("no such session: =sess-1:"),  // set-option detach-on-destroy
		[]byte("can't find session: sess-1"), // kill-session
	}
	fr.err = &exec.ExitError{}

	if err := r.Destroy(context.Background(), ports.RuntimeHandle{ID: "sess-1"}); err != nil {
		t.Fatalf("Destroy: %v, want nil for an already-gone session", err)
	}
	if len(fr.calls) != 3 || fr.calls[2].args[0] != "kill-session" {
		t.Fatalf("calls = %#v, want kill-session still attempted after a no-such-session set-option", fr.calls)
	}
}

// TestDestroyOnPrivateSocketIsIdempotentForNeverCreatedSession replays the
// reviewer-launch failure end to end: the handle exists on neither the private
// nor the legacy socket, so socketForSession falls back to the private socket,
// where set-option reports "no such session". Destroy must return nil so the
// caller can go on to Create, and must not cache a socket for the gone session.
func TestDestroyOnPrivateSocketIsIdempotentForNeverCreatedSession(t *testing.T) {
	r := New(Options{
		Binary:       "bundled-tmux-test",
		LegacyBinary: "system-tmux-test",
		SocketName:   "tallpine",
		Timeout:      time.Second,
	})
	const id = "review-tallpine-3"
	missing := fakeRunnerResult{out: []byte("can't find session: " + id), err: &exec.ExitError{}}
	noLegacyServer := fakeRunnerResult{out: []byte("no server running on /private/tmp/tmux-501/default"), err: &exec.ExitError{}}
	// An absent session is never cached, so each runForSession re-runs
	// discovery: private probe, then legacy probe, then the command itself.
	fr := &fakeRunnerSequence{results: []fakeRunnerResult{
		missing, noLegacyServer, missing, // list-panes
		missing, noLegacyServer, {out: []byte("no such session: =" + id + ":"), err: &exec.ExitError{}}, // pre-kill set-option
		missing, noLegacyServer, missing, // kill-session
	}}
	r.runner = fr

	if err := r.Destroy(context.Background(), ports.RuntimeHandle{ID: id}); err != nil {
		t.Fatalf("Destroy: %v, want nil for a session that never existed", err)
	}
	if len(fr.calls) != 9 ||
		fr.calls[5].name != "bundled-tmux-test" || fr.calls[5].args[2] != "set-option" ||
		fr.calls[8].name != "bundled-tmux-test" || fr.calls[8].args[2] != "kill-session" {
		t.Fatalf("calls = %+v, want set-option then kill-session on the private socket", fr.calls)
	}
	if _, cached := r.sessionSockets[id]; cached {
		t.Fatalf("sessionSockets[%q] cached after destroying an absent session", id)
	}
}

func TestEnforceDetachOnDestroyTreatsNoSuchSessionAsNothingToGuard(t *testing.T) {
	for _, tc := range []struct {
		name    string
		results []fakeRunnerResult
	}{
		{"set-option", []fakeRunnerResult{
			{out: []byte("no such session: =sess-1:"), err: &exec.ExitError{}},
		}},
		{"show-options", []fakeRunnerResult{
			{},
			{out: []byte("no such session: =sess-1:"), err: &exec.ExitError{}},
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, _ := newTestRuntime(0)
			fr := &fakeRunnerSequence{results: tc.results}
			r.runner = fr
			if err := r.enforceDetachOnDestroy(context.Background(), "", "sess-1"); err != nil {
				t.Fatalf("enforceDetachOnDestroy: %v, want nil when the session vanished", err)
			}
			if len(fr.calls) != len(tc.results) {
				t.Fatalf("calls = %+v, want %d", fr.calls, len(tc.results))
			}
		})
	}
}

func TestSessionMissingOutputWordings(t *testing.T) {
	for out, want := range map[string]bool{
		"can't find session: sess-1":                                true,
		"no such session: =sess-1:":                                 true,
		"session not found: sess-1":                                 true,
		"no server running on /tmp/tmux-501/vo":                     false,
		"error connecting to /tmp/tmux-501/vo (Connection refused)": false,
		"duplicate session: sess-1":                                 false,
	} {
		if got := sessionMissingOutput(out); got != want {
			t.Errorf("sessionMissingOutput(%q) = %v, want %v", out, got, want)
		}
	}
}

// Destroy must reap the pane sessions it discovered so a worker's backgrounded
// dev servers do not outlive the session.
func TestDestroyReapsDiscoveredPaneSessions(t *testing.T) {
	r, fr := newTestRuntime(0)
	// list-panes lists two pane pids (one per line, plus noise the parser must
	// drop); the best-effort set-option and kill-session then succeed.
	fr.outputs = [][]byte{[]byte("4242\n4243\n\n1\n"), nil, nil}
	reaper := &recordingReaper{}
	r.reapSessions = reaper.reap

	if err := r.Destroy(context.Background(), ports.RuntimeHandle{ID: "sess-1"}); err != nil {
		t.Fatalf("Destroy: %v", err)
	}
	if len(reaper.pids) != 1 {
		t.Fatalf("reaper called %d times, want 1", len(reaper.pids))
	}
	// pids <= 1 and blank lines are dropped; the real sids reach the reaper.
	if got, want := reaper.pids[0], []int{4242, 4243}; !reflect.DeepEqual(got, want) {
		t.Fatalf("reaped session ids = %#v, want %#v", got, want)
	}
	if reaper.graces[0] != r.reapGrace {
		t.Fatalf("reap grace = %v, want %v", reaper.graces[0], r.reapGrace)
	}
}

// -- reap tests --

// The reap used to sleep the whole grace before rechecking, and Destroy blocks
// the shell-terminal DELETE handler, so closing a plain terminal took the full
// 5s no matter how fast the shell exited. Polling must return as soon as the
// pane session is empty.
func TestReapPaneSessionsReturnsAsSoonAsSessionsAreEmpty(t *testing.T) {
	grace := 3 * time.Second
	var signals []string
	calls := 0
	hasProcesses := func(context.Context, []int) bool {
		calls++
		// Alive for the SIGTERM check, gone by the first poll.
		return calls == 1
	}

	start := time.Now()
	reapPaneSessions(context.Background(), []int{4242}, grace,
		func(_ context.Context, _ []int, sig string) bool { signals = append(signals, sig); return true },
		hasProcesses,
	)
	elapsed := time.Since(start)

	if elapsed >= grace {
		t.Fatalf("reap took %v, want well under the %v grace", elapsed, grace)
	}
	if !reflect.DeepEqual(signals, []string{"-TERM"}) {
		t.Fatalf("signals = %#v, want just -TERM: a process that already exited must not be SIGKILLed", signals)
	}
}

// The grace still exists for what it was added for (issue #2523): a dev server
// a worker backgrounded gets the full window to release its ports, and is only
// then forced.
func TestReapPaneSessionsSigkillsSurvivorsAfterGrace(t *testing.T) {
	grace := 150 * time.Millisecond
	var signals []string

	start := time.Now()
	reapPaneSessions(context.Background(), []int{4242}, grace,
		func(_ context.Context, _ []int, sig string) bool { signals = append(signals, sig); return true },
		func(context.Context, []int) bool { return true },
	)
	elapsed := time.Since(start)

	if elapsed < grace {
		t.Fatalf("reap took %v, want at least the %v grace before forcing", elapsed, grace)
	}
	if !reflect.DeepEqual(signals, []string{"-TERM", "-KILL"}) {
		t.Fatalf("signals = %#v, want -TERM then -KILL", signals)
	}
}

// An empty pane list means there is nothing to reap; signalling anything there
// would be pkill against no session at all.
func TestReapPaneSessionsIgnoresEmptyPidList(t *testing.T) {
	called := false
	reapPaneSessions(context.Background(), nil, time.Second,
		func(context.Context, []int, string) bool { called = true; return true },
		func(context.Context, []int) bool { return true },
	)
	if called {
		t.Fatal("no pane sessions should mean no signals sent")
	}
}

// Regression: macOS pkill/pgrep have no `-s` (session id) matcher — it is a
// Linux procps extension — so every signal and probe failed with a usage error
// and the probe's conservative "assume survivors" kept the full grace running.
// The reap accomplished nothing and cost 5s on every close.
func TestReapPaneSessionsSkipsWaitWhenSessionMatcherUnsupported(t *testing.T) {
	grace := 3 * time.Second
	probed := false

	start := time.Now()
	reapPaneSessions(context.Background(), []int{4242}, grace,
		func(context.Context, []int, string) bool { return false },
		func(context.Context, []int) bool { probed = true; return true },
	)
	elapsed := time.Since(start)

	if elapsed >= grace {
		t.Fatalf("reap took %v; a platform that cannot signal by session id must not wait out the grace", elapsed)
	}
	if probed {
		t.Fatal("no point probing for survivors when the matcher itself is unsupported")
	}
}

func TestIsUnsupportedMatcher(t *testing.T) {
	if isUnsupportedMatcher(nil) {
		t.Fatal("a successful match is supported")
	}
	if isUnsupportedMatcher(exitCodeErr(t, 1)) {
		t.Fatal("exit 1 means nothing matched, which is a supported outcome")
	}
	if !isUnsupportedMatcher(exitCodeErr(t, 2)) {
		t.Fatal("exit 2 is a usage error: the matcher is unsupported")
	}
	if !isUnsupportedMatcher(errors.New("exec: \"pkill\": executable file not found")) {
		t.Fatal("a missing pkill is equally unusable")
	}
}

func exitCodeErr(t *testing.T, code int) error {
	t.Helper()
	err := exec.Command("sh", "-c", "exit "+strconv.Itoa(code)).Run()
	if err == nil {
		t.Fatalf("sh -c 'exit %d' should fail", code)
	}
	return err
}
