package tmux

import (
	"context"
	"errors"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/ports"
)

// -- env key validation --

func TestCreateRejectsInvalidEnvKeys(t *testing.T) {
	r, fr := newTestRuntime(0)
	_ = fr
	_, err := r.Create(context.Background(), ports.RuntimeConfig{
		SessionID:     "sess-1",
		WorkspacePath: "/tmp/ws",
		Argv:          []string{"echo", "hi"},
		Env:           map[string]string{"BAD KEY": "x"},
	})
	if err == nil || !strings.Contains(err.Error(), "invalid env key") {
		t.Fatalf("Create err = %v, want invalid env key", err)
	}
}

// -- Create tests --

func TestCreateIssuesNewSessionAndStatusOff(t *testing.T) {
	// new-session, display-message cwd verification, set-option status,
	// set-option mouse, set-option window-size, has-session (exit 0 = alive)
	r, fr := newTestRuntime(0)
	fr.outputs = [][]byte{nil, []byte("/tmp/ws\n"), nil, nil, nil, nil, nil}

	h, err := r.Create(context.Background(), ports.RuntimeConfig{
		SessionID:     "sess-1",
		WorkspacePath: "/tmp/ws",
		Argv:          []string{"echo", "hi"},
		Env:           map[string]string{"TALLPINE_SESSION_ID": "sess-1"},
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if h.ID != "sess-1" {
		t.Fatalf("handle ID = %q, want sess-1", h.ID)
	}
	// Expect 7 calls: new-session, display-message cwd verification,
	// set-option status, set-option mouse, set-option window-size,
	// set-option detach-on-destroy, has-session.
	if len(fr.calls) != 7 {
		t.Fatalf("calls = %d, want 7", len(fr.calls))
	}

	// Call 0: new-session
	if got := fr.calls[0].args[0]; got != "new-session" {
		t.Fatalf("call[0] = %q, want new-session", got)
	}
	// Check -s <id>, -c <cwd> are present.
	joined := strings.Join(fr.calls[0].args, " ")
	if !strings.Contains(joined, "-s sess-1") {
		t.Fatalf("new-session args missing -s sess-1: %v", fr.calls[0].args)
	}
	if !strings.Contains(joined, "-c /tmp/ws") {
		t.Fatalf("new-session args missing -c /tmp/ws: %v", fr.calls[0].args)
	}
	// Ensure -x and -y are set.
	if !strings.Contains(joined, "-x 220") || !strings.Contains(joined, "-y 50") {
		t.Fatalf("new-session args missing -x/-y: %v", fr.calls[0].args)
	}

	// Call 1: verify pane cwd.
	if got, want := fr.calls[1].args, paneCurrentPathArgs("sess-1"); !reflect.DeepEqual(got, want) {
		t.Fatalf("call[1] = %#v, want %#v", got, want)
	}

	// Call 2: set-option status off (plain target, pane-targeting does not use =).
	if got, want := fr.calls[2].args, setStatusOffArgs("sess-1"); !reflect.DeepEqual(got, want) {
		t.Fatalf("call[2] = %#v, want %#v", got, want)
	}

	// Call 3: set-option mouse on (enables wheel-scroll of the pane).
	if got, want := fr.calls[3].args, setMouseOnArgs("sess-1"); !reflect.DeepEqual(got, want) {
		t.Fatalf("call[3] = %#v, want %#v", got, want)
	}

	// Call 4: set-option window-size largest (multi-client sizing, see
	// setWindowSizeLargestArgs).
	if got, want := fr.calls[4].args, setWindowSizeLargestArgs("sess-1"); !reflect.DeepEqual(got, want) {
		t.Fatalf("call[4] = %#v, want %#v", got, want)
	}

	// Call 5: set-option detach-on-destroy on (attach client exits on destroy
	// even under a user `detach-on-destroy off`, see setDetachOnDestroyOnArgs).
	if got, want := fr.calls[5].args, setDetachOnDestroyOnArgs("sess-1"); !reflect.DeepEqual(got, want) {
		t.Fatalf("call[5] = %#v, want %#v", got, want)
	}

	// Call 6: has-session (IsAlive, uses exact-match target =sess-1).
	if got, want := fr.calls[6].args, hasSessionArgs("sess-1"); !reflect.DeepEqual(got, want) {
		t.Fatalf("call[6] = %#v, want %#v", got, want)
	}
}

func TestCreateLaunchCommandContainsKeepAliveShell(t *testing.T) {
	r, fr := newTestRuntime(0)
	fr.outputs = [][]byte{nil, []byte("/tmp/ws\n"), nil, nil, nil, nil, nil}

	_, err := r.Create(context.Background(), ports.RuntimeConfig{
		SessionID:     "sess-1",
		WorkspacePath: "/tmp/ws",
		Argv:          []string{"myagent", "--flag"},
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	// The launch command is the last argument to new-session (after shellPath -c).
	args := fr.calls[0].args
	launchCmd := args[len(args)-1]
	if !strings.Contains(launchCmd, `exec "${SHELL:-/bin/sh}" -i`) {
		t.Fatalf("launch command missing keep-alive shell: %q", launchCmd)
	}
	if !strings.HasPrefix(launchCmd, "cd '/tmp/ws' || ") {
		t.Fatalf("launch command missing cwd guard: %q", launchCmd)
	}
	if !strings.Contains(launchCmd, "'myagent'") {
		t.Fatalf("launch command missing quoted argv: %q", launchCmd)
	}
}

func TestCreateCommandTerminalExitsWhenCommandCompletes(t *testing.T) {
	r, fr := newTestRuntime(0)
	fr.outputs = [][]byte{nil, []byte("/tmp/ws\n"), nil, nil, nil, nil, nil}

	_, err := r.Create(context.Background(), ports.RuntimeConfig{
		SessionID:               "command-1",
		WorkspacePath:           "/tmp/ws",
		Argv:                    []string{"ao", "codex-login"},
		ExitOnCommandCompletion: true,
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	args := fr.calls[0].args
	launchCmd := args[len(args)-1]
	if !strings.HasSuffix(launchCmd, "; exit $?") {
		t.Fatalf("command terminal launch = %q, want command exit propagation", launchCmd)
	}
	if strings.Contains(launchCmd, `exec "${SHELL:-/bin/sh}" -i`) || strings.Contains(launchCmd, `exec cat >/dev/null`) {
		t.Fatalf("command terminal launch unexpectedly keeps the pane alive: %q", launchCmd)
	}
}

func TestCreateLaunchCommandExportsEnvVars(t *testing.T) {
	oldGetenv := getenv
	getenv = func(key string) string {
		if key == "PATH" {
			return "/usr/bin:/bin"
		}
		return ""
	}
	defer func() { getenv = oldGetenv }()

	r, fr := newTestRuntime(0)
	fr.outputs = [][]byte{nil, []byte("/tmp/ws\n"), nil, nil, nil, nil, nil}

	_, err := r.Create(context.Background(), ports.RuntimeConfig{
		SessionID:     "sess-1",
		WorkspacePath: "/tmp/ws",
		Argv:          []string{"myagent"},
		Env: map[string]string{
			"TALLPINE_SESSION_ID": "sess-1",
			"COLORTERM":           "ansi",
			"ODD":                 "can't",
			"PATH":                "/custom/bin:/usr/bin",
		},
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	args := fr.calls[0].args
	launchCmd := args[len(args)-1]
	// Env values travel in a sourced file, never in argv (see launch_envfile_test.go).
	envPath := strings.SplitN(strings.SplitN(launchCmd, ". '", 2)[1], "'", 2)[0]
	envBody, readErr := os.ReadFile(envPath)
	if readErr != nil {
		t.Fatalf("read launch env file: %v", readErr)
	}
	defer os.Remove(envPath)
	launchCmd += "\n" + string(envBody)
	for _, want := range []string{
		"unset NO_COLOR;",
		"export TALLPINE_SESSION_ID='sess-1';",
		"export COLORTERM='truecolor';",
		"export ODD='can'\\''t';",
		"export PATH='/custom/bin:/usr/bin';",
	} {
		if !strings.Contains(launchCmd, want) {
			t.Fatalf("launch command missing %q in: %q", want, launchCmd)
		}
	}
}

func TestBuildLaunchCommandPreservesExplicitNoColor(t *testing.T) {
	launchCmd := buildLaunchCommand(ports.RuntimeConfig{
		WorkspacePath: "/tmp/ws",
		Argv:          []string{"myagent"},
		Env:           map[string]string{"NO_COLOR": "1"},
	})

	if !strings.Contains(launchCmd, "export NO_COLOR='1';") {
		t.Fatalf("launch command does not preserve configured NO_COLOR: %q", launchCmd)
	}
	if strings.Contains(launchCmd, "unset NO_COLOR;") {
		t.Fatalf("launch command unsets configured NO_COLOR: %q", launchCmd)
	}
	if !strings.Contains(launchCmd, "export COLORTERM='truecolor';") {
		t.Fatalf("launch command does not advertise true color: %q", launchCmd)
	}
}

func TestCreateDestroysAndReturnsErrorWhenPaneCWDDoesNotMatch(t *testing.T) {
	r, fr := newTestRuntime(0)
	// new-session, then a stale pane cwd on every one of the paneCwdVerifyAttempts
	// retries: the pane never settles on the workspace, so Create must exhaust
	// all attempts and fail with the typed mismatch error.
	fr.outputs = [][]byte{nil}
	for i := 0; i < paneCwdVerifyAttempts; i++ {
		fr.outputs = append(fr.outputs, []byte("/deleted/shipit\n"))
	}

	_, err := r.Create(context.Background(), ports.RuntimeConfig{
		SessionID:     "sess-1",
		WorkspacePath: "/tmp/ws",
		Argv:          []string{"myagent"},
	})
	if err == nil || !strings.Contains(err.Error(), `started in "/deleted/shipit", want "/tmp/ws"`) {
		t.Fatalf("Create err = %v, want pane cwd mismatch", err)
	}
	if !errors.Is(err, ports.ErrRuntimeWorkspaceCwdMismatch) {
		t.Fatalf("Create err = %v, want wrapped ports.ErrRuntimeWorkspaceCwdMismatch", err)
	}
	if got := countCalls(fr, "display-message"); got != paneCwdVerifyAttempts {
		t.Fatalf("pane cwd verification attempts = %d, want %d", got, paneCwdVerifyAttempts)
	}
	if countCalls(fr, "kill-session") == 0 {
		t.Fatal("expected kill-session cleanup call when pane cwd verification fails")
	}
}

// TestVerifyPaneWorkingDirectoryKeepsMismatchErrorAfterLaterProbeFailure pins
// Fix 2's sticky-sentinel behavior: once an attempt has observed a genuine cwd
// mismatch, a later attempt that fails to even probe the pane (a transient
// tmux CLI error, not a mismatch) must not overwrite that classifiable error.
// Losing it would make the caller fall back to an opaque, unclassifiable
// error and regress the whole point of Fix 4 (mapping to a typed apierr).
func TestVerifyPaneWorkingDirectoryKeepsMismatchErrorAfterLaterProbeFailure(t *testing.T) {
	r, _ := newTestRuntime(0)
	fr := &fakeRunnerSequence{
		results: []fakeRunnerResult{
			{out: []byte("/deleted/shipit\n")},                // attempt 1: mismatch
			{err: errors.New("tmux: lost server connection")}, // attempt 2: probe failure
		},
	}
	r.runner = fr

	err := r.verifyPaneWorkingDirectory(context.Background(), "sess-1", "/tmp/ws")
	if err == nil {
		t.Fatal("verifyPaneWorkingDirectory: got nil, want error")
	}
	if !errors.Is(err, ports.ErrRuntimeWorkspaceCwdMismatch) {
		t.Fatalf("verifyPaneWorkingDirectory err = %v, want wrapped ports.ErrRuntimeWorkspaceCwdMismatch (the mismatch must survive the later probe failure)", err)
	}
}

// TestVerifyPaneWorkingDirectoryRetriesUntilMatch pins the retry behavior Fix 2
// depends on: buildLaunchCommand's `cd <workspace> || exit;` guard corrects a
// pane's cwd asynchronously, so the first sample right after `new-session` can
// still show the tmux server's (possibly poisoned) cwd even though the pane is
// about to land in the right place. Create must not fail on that stale first
// sample if a later sample matches.
func TestVerifyPaneWorkingDirectoryRetriesUntilMatch(t *testing.T) {
	r, fr := newTestRuntime(0)
	// new-session, then a stale sample, then a matching sample.
	fr.outputs = [][]byte{nil, []byte("/deleted/shipit\n"), []byte("/tmp/ws\n"), nil, nil, nil, nil}

	h, err := r.Create(context.Background(), ports.RuntimeConfig{
		SessionID:     "sess-1",
		WorkspacePath: "/tmp/ws",
		Argv:          []string{"myagent"},
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if h.ID != "sess-1" {
		t.Fatalf("handle ID = %q, want sess-1", h.ID)
	}
	if got := countCalls(fr, "display-message"); got != 2 {
		t.Fatalf("pane cwd verification attempts = %d, want 2 (stale then matching)", got)
	}
}

// TestVerifyPaneWorkingDirectoryHonorsCancellation ensures the retry loop's
// select on ctx.Done() actually aborts a pending retry instead of always
// sleeping out the full retry budget.
func TestVerifyPaneWorkingDirectoryHonorsCancellation(t *testing.T) {
	r, fr := newTestRuntime(0)
	fr.outputs = [][]byte{[]byte("/deleted/shipit\n")}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	err := r.verifyPaneWorkingDirectory(ctx, "sess-1", "/tmp/ws")
	if err == nil {
		t.Fatal("verifyPaneWorkingDirectory: got nil, want context cancellation error")
	}
	// The first attempt runs before the retry-delay select is reached, so one
	// verification call happens even though ctx is already canceled; the
	// second attempt's select must observe ctx.Done() rather than waiting out
	// paneCwdVerifyRetryDelay.
	if got := countCalls(fr, "display-message"); got != 1 {
		t.Fatalf("pane cwd verification attempts = %d, want 1 (canceled before the first retry)", got)
	}
}

func TestCreateDestroysAndReturnsErrorWhenNotAlive(t *testing.T) {
	// Every setup command succeeds; only the has-session liveness probe reports the
	// session as gone, so Create must fail on the liveness check specifically.
	r2, _ := newTestRuntime(0)
	fr3 := &fakeRunnerSelectiveErr{
		exitErrOn: "has-session",
		errOutput: []byte("can't find session: sess-1"),
	}
	r2.runner = fr3

	_, err := r2.Create(context.Background(), ports.RuntimeConfig{
		SessionID:     "sess-1",
		WorkspacePath: "/tmp/ws",
		Argv:          []string{"myagent"},
	})
	if err == nil {
		t.Fatal("Create: got nil, want error when session not alive after create")
	}
	// The failure must come from the liveness probe, not from an earlier setup
	// command. Without this the test would still pass if a newly inserted tmux
	// call took the injected error first — which is exactly what happened once.
	if !strings.Contains(err.Error(), "exited before ready") {
		t.Fatalf("Create err = %v, want the liveness-check failure (exited before ready)", err)
	}
	sawHasSession := false
	for _, c := range fr3.calls {
		if len(c.args) > 0 && c.args[0] == "has-session" {
			sawHasSession = true
		}
	}
	if !sawHasSession {
		t.Fatal("Create never reached the has-session liveness probe")
	}
	// Verify Destroy was called (kill-session).
	hasKill := false
	for _, c := range fr3.calls {
		if len(c.args) > 0 && c.args[0] == "kill-session" {
			hasKill = true
		}
	}
	if !hasKill {
		t.Fatal("expected kill-session cleanup call when session not alive")
	}
}

func TestPartialCreateCleanupFailureExposesRuntimeEffectEvidence(t *testing.T) {
	r := New(Options{Binary: "tmux-test", Shell: "/bin/sh", Timeout: time.Second})
	r.runner = &partialCreateFailureRunner{}
	r.reapSessions = (&recordingReaper{}).reap

	handle, err := r.Create(context.Background(), ports.RuntimeConfig{
		SessionID: "sess-partial", WorkspacePath: "/tmp/ws", Argv: []string{"codex"},
	})
	if handle.ID != "" || err == nil {
		t.Fatalf("Create partial = (%+v, %v), want empty direct handle and evidence error", handle, err)
	}
	var effect ports.RuntimeEffectError
	if !errors.As(err, &effect) {
		t.Fatalf("Create error %T does not implement RuntimeEffectError", err)
	}
	if effect.PossibleHandle().ID != "sess-partial" || effect.EffectOutcome() != ports.RuntimeEffectPossible || effect.CleanupOutcome() != ports.RuntimeCleanupFailed {
		t.Fatalf("Create effect evidence = handle %+v effect %q cleanup %q", effect.PossibleHandle(), effect.EffectOutcome(), effect.CleanupOutcome())
	}
}

// A "duplicate session" refusal proves the name belongs to a session this call
// did not start, so Create must report no effect and never offer it for cleanup.
func TestCreateDuplicateSessionReportsNoEffect(t *testing.T) {
	r := New(Options{Binary: "tmux-test", Shell: "/bin/sh", Timeout: time.Second, SocketName: "tallpine-test"})
	r.runner = duplicateSessionRunner{}
	r.reapSessions = (&recordingReaper{}).reap

	_, err := r.Create(context.Background(), ports.RuntimeConfig{
		SessionID: "sess-dup", WorkspacePath: "/tmp/ws", Argv: []string{"codex"},
	})
	var effect ports.RuntimeEffectError
	if err == nil || !errors.As(err, &effect) {
		t.Fatalf("Create err = %v, want a RuntimeEffectError", err)
	}
	if effect.EffectOutcome() != ports.RuntimeEffectNone {
		t.Fatalf("effect = %q, want %q for a duplicate session", effect.EffectOutcome(), ports.RuntimeEffectNone)
	}
}

// After a timed-out new-session the follow-up cleanup must stay on Tallpine's private
// socket: it must neither probe nor kill a same-named session on tmux's default
// socket.
func TestCreateTimeoutCleanupTargetsPrivateSocketOnly(t *testing.T) {
	fr := &fakeRunner{hook: func(_ context.Context, n int) error {
		if n == 1 {
			return context.DeadlineExceeded // new-session timed out
		}
		return nil
	}}
	r := New(Options{Binary: "tmux-test", Shell: "/bin/sh", Timeout: time.Second, SocketName: "tallpine-test"})
	r.runner = fr
	r.reapSessions = (&recordingReaper{}).reap

	_, err := r.Create(context.Background(), ports.RuntimeConfig{
		SessionID: "sess-slow", WorkspacePath: "/tmp/ws", Argv: []string{"codex"},
	})
	var effect ports.RuntimeEffectError
	if err == nil || !errors.As(err, &effect) || effect.EffectOutcome() != ports.RuntimeEffectPossible {
		t.Fatalf("Create err = %v, want a possible-effect failure", err)
	}
	if err := r.Destroy(context.Background(), effect.PossibleHandle()); err != nil {
		t.Fatalf("Destroy: %v", err)
	}
	for _, c := range fr.calls {
		if len(c.args) < 2 || c.args[0] != "-L" || c.args[1] != "tallpine-test" {
			t.Fatalf("tmux call %v is not pinned to the private socket", c.args)
		}
	}
	for _, c := range fr.calls {
		if len(c.args) > 2 && c.args[2] == "has-session" {
			t.Fatal("cleanup probed for the session instead of targeting the private socket directly")
		}
	}
}
