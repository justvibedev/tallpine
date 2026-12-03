package tmux

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/domain"
)

// -- fakeRunner test seam --

type fakeRunner struct {
	calls   []runnerCall
	outputs [][]byte
	err     error
	hook    func(context.Context, int) error
}

type runnerCall struct {
	env  []string
	name string
	args []string
}

func (f *fakeRunner) Run(ctx context.Context, env []string, name string, args ...string) ([]byte, error) {
	f.calls = append(f.calls, runnerCall{env: append([]string(nil), env...), name: name, args: append([]string(nil), args...)})
	var out []byte
	if len(f.outputs) > 0 {
		out = f.outputs[0]
		f.outputs = f.outputs[1:]
	}
	if f.hook != nil {
		if err := f.hook(ctx, len(f.calls)); err != nil {
			return out, err
		}
	}
	if f.err != nil {
		return out, f.err
	}
	return out, nil
}

// -- reapSessions test seam --

// recordingReaper captures reapSessions calls instead of signaling real
// processes, so unit tests exercising Destroy never touch the host's process
// table.
type recordingReaper struct {
	pids   [][]int
	graces []time.Duration
}

func (rr *recordingReaper) reap(_ context.Context, pids []int, grace time.Duration) {
	rr.pids = append(rr.pids, append([]int(nil), pids...))
	rr.graces = append(rr.graces, grace)
}

// -- helpers --

func newTestRuntime(chunkSize int) (*Runtime, *fakeRunner) {
	fr := &fakeRunner{}
	r := New(Options{Binary: "tmux-test", Timeout: time.Second, Shell: "/bin/sh", ChunkSize: chunkSize})
	r.runner = fr
	r.enterDelay = 0                           // tests must not pay the real 300ms pre-Enter pause
	r.reapSessions = (&recordingReaper{}).reap // never signal real processes from unit tests
	return r, fr
}

// countCalls returns how many of fr's recorded calls invoked the given tmux
// subcommand (args[0]), e.g. "display-message" for pane cwd verification
// probes.
func countCalls(fr *fakeRunner, subcommand string) int {
	n := 0
	for _, c := range fr.calls {
		if len(c.args) > 0 && c.args[0] == subcommand {
			n++
		}
	}
	return n
}

// -- Options / New tests --

func TestNewDefaultsToPortableShell(t *testing.T) {
	t.Setenv("SHELL", "")
	r := New(Options{})
	if got := r.shell; got != "/bin/sh" {
		t.Fatalf("default shell = %q, want /bin/sh", got)
	}
}

func TestNewPicksUpShellFromEnv(t *testing.T) {
	t.Setenv("SHELL", "/bin/zsh")
	r := New(Options{})
	if got := r.shell; got != "/bin/zsh" {
		t.Fatalf("shell = %q, want /bin/zsh", got)
	}
}

func TestNewPrefersBundledTmuxFromEnv(t *testing.T) {
	t.Setenv("TALLPINE_TMUX_BINARY", "/opt/tallpine/resources/tmux/bin/tmux")
	r := New(Options{})
	if got := r.binary; got != "/opt/tallpine/resources/tmux/bin/tmux" {
		t.Fatalf("binary = %q, want bundled tmux", got)
	}
}

func TestNewExplicitBinaryOverridesBundledTmuxEnv(t *testing.T) {
	t.Setenv("TALLPINE_TMUX_BINARY", "/opt/tallpine/resources/tmux/bin/tmux")
	r := New(Options{Binary: "tmux-test"})
	if got := r.binary; got != "tmux-test" {
		t.Fatalf("binary = %q, want explicit option", got)
	}
}

func TestNewUsesAppOwnedTmuxSocketFromEnv(t *testing.T) {
	t.Setenv("TALLPINE_TMUX_SOCKET_NAME", "ao")
	r := New(Options{Binary: "tmux-test"})
	fr := &fakeRunner{}
	r.runner = fr

	if _, err := r.run(context.Background(), "list-sessions"); err != nil {
		t.Fatalf("run: %v", err)
	}
	if got, want := fr.calls[0].args, []string{"-L", "ao", "list-sessions"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("args = %#v, want %#v", got, want)
	}
}

func TestNewUsesSystemTmuxForLegacyDefaultSocket(t *testing.T) {
	binDir := t.TempDir()
	systemTmux := filepath.Join(binDir, "tmux")
	if err := os.WriteFile(systemTmux, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	bundledTmux := filepath.Join(t.TempDir(), "bundled-tmux")
	if err := os.WriteFile(bundledTmux, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir)
	t.Setenv("TALLPINE_TMUX_BINARY", bundledTmux)
	t.Setenv("TALLPINE_TMUX_SOCKET_NAME", "ao")

	r := New(Options{})
	if got := r.binary; got != bundledTmux {
		t.Fatalf("binary = %q, want bundled tmux %q", got, bundledTmux)
	}
	if got := r.legacyBinary; got != systemTmux {
		t.Fatalf("legacy binary = %q, want system tmux %q", got, systemTmux)
	}
}

func TestNewLeavesLegacyTmuxUnavailableWithoutSystemTmux(t *testing.T) {
	bundledTmux := filepath.Join(t.TempDir(), "bundled-tmux")
	if err := os.WriteFile(bundledTmux, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", t.TempDir())
	t.Setenv("TALLPINE_TMUX_BINARY", bundledTmux)
	t.Setenv("TALLPINE_TMUX_SOCKET_NAME", "ao")

	r := New(Options{})
	if got := r.legacyBinary; got != "" {
		t.Fatalf("legacy binary = %q, want unavailable", got)
	}
}

// TestExecRunnerRunsFromStableDir is the direct regression test for Fix 1:
// execRunner.Run must pin cmd.Dir to os.TempDir() rather than inheriting
// whatever the daemon process's own cwd happens to be. The first tmux CLI
// call auto-starts the persistent tmux server, which then keeps that cwd for
// its entire lifetime (issue #2775); without this pin a daemon started from a
// Squirrel/ShipIt staging directory permanently poisons the server once that
// staging directory is deleted by the next auto-update. This runs the real
// execRunner (not the fakeRunner test seam every other test in this file
// uses), so it is the only test that would catch a regression here.
func TestExecRunnerRunsFromStableDir(t *testing.T) {
	out, err := (execRunner{}).Run(context.Background(), nil, "sh", "-c", "pwd")
	if err != nil {
		t.Fatalf("execRunner.Run: %v", err)
	}
	got := strings.TrimSpace(string(out))

	// Resolve symlinks on both sides: macOS reports os.TempDir() under
	// /var/folders/... but pwd (and everything else) sees the real path under
	// /private/var/folders/..., so a raw string comparison would spuriously
	// fail there.
	gotResolved, err := filepath.EvalSymlinks(got)
	if err != nil {
		t.Fatalf("resolve pwd output %q: %v", got, err)
	}
	wantResolved, err := filepath.EvalSymlinks(os.TempDir())
	if err != nil {
		t.Fatalf("resolve os.TempDir() %q: %v", os.TempDir(), err)
	}
	if gotResolved != wantResolved {
		t.Fatalf("execRunner ran from %q, want os.TempDir() %q", got, os.TempDir())
	}
}

// TestExecRunnerFallsBackWhenTempDirMissing pins the guard on Fix 1's pin.
// os.TempDir() returns $TMPDIR without checking it exists, so a stale or bogus
// TMPDIR would otherwise set cmd.Dir to a dead path and fail EVERY tmux command
// with "chdir <dir>: no such file or directory" — the same dead-cwd failure
// #2775 was about, just moved. Run must degrade to a directory that exists.
func TestExecRunnerFallsBackWhenTempDirMissing(t *testing.T) {
	t.Setenv("TMPDIR", filepath.Join(t.TempDir(), "deleted-by-an-update"))
	if _, err := os.Stat(os.TempDir()); !os.IsNotExist(err) {
		t.Fatalf("precondition: os.TempDir() %q should not exist, stat err = %v", os.TempDir(), err)
	}

	out, err := (execRunner{}).Run(context.Background(), nil, "sh", "-c", "pwd")
	if err != nil {
		t.Fatalf("execRunner.Run with a missing TMPDIR: %v", err)
	}
	got := strings.TrimSpace(string(out))
	if info, err := os.Stat(got); err != nil || !info.IsDir() {
		t.Fatalf("execRunner ran from %q, want an existing directory (stat err = %v)", got, err)
	}
}

// -- command builder tests --

func TestCommandBuilders(t *testing.T) {
	if got, want := newSessionArgs("sess-1", "/tmp/ws", "/bin/sh", `echo hi; exec "${SHELL:-/bin/sh}" -i`),
		[]string{"new-session", "-d", "-s", "sess-1", "-x", "220", "-y", "50", "-c", "/tmp/ws", "/bin/sh", "-c", `echo hi; exec "${SHELL:-/bin/sh}" -i`}; !reflect.DeepEqual(got, want) {
		t.Fatalf("newSessionArgs = %#v, want %#v", got, want)
	}
	if got, want := respawnPaneArgs("sess-1", "/tmp/ws", "/bin/sh", "echo hi"),
		[]string{"respawn-pane", "-k", "-t", "sess-1", "-c", "/tmp/ws", "/bin/sh", "-c", "echo hi"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("respawnPaneArgs = %#v, want %#v", got, want)
	}
	// set-option uses pane-targeting (no = prefix).
	if got, want := setStatusOffArgs("sess-1"), []string{"set-option", "-t", "sess-1", "status", "off"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("setStatusOffArgs = %#v, want %#v", got, want)
	}
	if got, want := setWindowSizeLargestArgs("sess-1"), []string{"set-option", "-t", "sess-1", "window-size", "largest"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("setWindowSizeLargestArgs = %#v, want %#v", got, want)
	}
	if got, want := paneCurrentPathArgs("sess-1"), []string{"display-message", "-p", "-t", "sess-1", "#{pane_current_path}"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("paneCurrentPathArgs = %#v, want %#v", got, want)
	}
	if got, want := setMouseOnArgs("sess-1"), []string{"set-option", "-t", "sess-1", "mouse", "on"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("setMouseOnArgs = %#v, want %#v", got, want)
	}
	// set-option uses the exact-match target `=<id>:`, unlike the plain targets
	// above: this call can run long after creation, when the session may
	// already be gone, and a plain target then risks silently re-targeting an
	// unrelated session sharing the name prefix (see setDetachOnDestroyOnArgs).
	if got, want := setDetachOnDestroyOnArgs("sess-1"), []string{"set-option", "-t", "=sess-1:", "detach-on-destroy", "on"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("setDetachOnDestroyOnArgs = %#v, want %#v", got, want)
	}
	if got, want := showDetachOnDestroyArgs("sess-1"), []string{"show-options", "-t", "=sess-1:", "-v", "detach-on-destroy"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("showDetachOnDestroyArgs = %#v, want %#v", got, want)
	}
	// kill-session and has-session use exact-match prefix =.
	if got, want := killSessionArgs("sess-1"), []string{"kill-session", "-t", "=sess-1"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("killSessionArgs = %#v, want %#v", got, want)
	}
	if got, want := hasSessionArgs("sess-1"), []string{"has-session", "-t", "=sess-1"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("hasSessionArgs = %#v, want %#v", got, want)
	}
	if got, want := panePIDArgs("sess-1"), []string{"display-message", "-p", "-t", "sess-1", "#{pane_pid}"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("panePIDArgs = %#v, want %#v", got, want)
	}
	// list-panes reaps whole-session (-s) with exact-match target and prints pane pids.
	if got, want := listPanePIDsArgs("sess-1"), []string{"list-panes", "-s", "-t", "=sess-1", "-F", "#{pane_pid}"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("listPanePIDsArgs = %#v, want %#v", got, want)
	}
	if got, want := sendKeysLiteralArgs("sess-1", "hello"), []string{"send-keys", "-t", "sess-1", "-l", "hello"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("sendKeysLiteralArgs = %#v, want %#v", got, want)
	}
	if got, want := sendEnterArgs("sess-1"), []string{"send-keys", "-t", "sess-1", "Enter"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("sendEnterArgs = %#v, want %#v", got, want)
	}
	if got, want := sendInterruptArgs("sess-1"), []string{"send-keys", "-t", "sess-1", "C-c"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("sendInterruptArgs = %#v, want %#v", got, want)
	}
	if got, want := capturePaneArgs("sess-1", 10), []string{"capture-pane", "-t", "sess-1", "-p", "-S", "-10"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("capturePaneArgs = %#v, want %#v", got, want)
	}
	if got, want := capturePaneStyledArgs("sess-1", 10), []string{"capture-pane", "-e", "-t", "sess-1", "-p", "-S", "-10"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("capturePaneStyledArgs = %#v, want %#v", got, want)
	}
}

// -- session name sanitization --

func TestSessionNameSanitizesSpecialChars(t *testing.T) {
	got, err := tmuxSessionName("repo/issue#42.1")
	if err != nil {
		t.Fatalf("tmuxSessionName: %v", err)
	}
	if !sessionIDPattern.MatchString(got) {
		t.Fatalf("sanitized id %q fails pattern", got)
	}
	if !strings.HasPrefix(got, "repo-issue-42-1-") {
		t.Fatalf("sanitized id = %q, want readable prefix", got)
	}
	if got == "repo/issue#42.1" {
		t.Fatal("sanitized id still contains raw unsafe characters")
	}
}

func TestSessionNamePassesThroughShortConforming(t *testing.T) {
	if got := SessionName("myproj-1"); got != "myproj-1" {
		t.Fatalf("SessionName = %q, want unchanged", got)
	}
}

func TestSessionNameMatchesCreateNaming(t *testing.T) {
	long := domain.SessionID(strings.Repeat("x", 60) + "-1")
	viaCreate, err := tmuxSessionName(long)
	if err != nil {
		t.Fatalf("tmuxSessionName: %v", err)
	}
	if got := SessionName(string(long)); got != viaCreate {
		t.Fatalf("SessionName = %q, but Create uses %q", got, viaCreate)
	}
	if SessionName(string(long)) == string(long) {
		t.Fatal("expected long id to be sanitised to a different name")
	}
}

// fakeRunnerSelectiveErr returns an exec.ExitError (carrying errOutput) for the
// call whose tmux subcommand is exitErrOn, and succeeds for every other call.
// Matching on the subcommand rather than a call index is deliberate: Create's
// command sequence grows over time, and an index would silently retarget the
// injected failure onto whichever command was inserted before the intended one.
type fakeRunnerSelectiveErr struct {
	calls     []runnerCall
	exitErrOn string
	errOutput []byte
}

func (f *fakeRunnerSelectiveErr) Run(_ context.Context, env []string, name string, args ...string) ([]byte, error) {
	f.calls = append(f.calls, runnerCall{env: append([]string(nil), env...), name: name, args: append([]string(nil), args...)})
	if len(args) > 0 && args[0] == f.exitErrOn {
		return f.errOutput, &exec.ExitError{}
	}
	if len(args) > 0 && args[0] == "display-message" {
		return []byte("/tmp/ws\n"), nil
	}
	return nil, nil
}

// fakeRunnerResult is one scripted response for fakeRunnerSequence: either out
// bytes (success) or err (failure).
type fakeRunnerResult struct {
	out []byte
	err error
}

// fakeRunnerSequence returns each result in results in order for successive
// Run calls, repeating the last result once results is exhausted. It ignores
// which tmux subcommand was invoked, which is enough for tests that only
// care about a fixed sequence of successes/failures across retries.
type fakeRunnerSequence struct {
	calls   []runnerCall
	results []fakeRunnerResult
}

func (f *fakeRunnerSequence) Run(_ context.Context, env []string, name string, args ...string) ([]byte, error) {
	f.calls = append(f.calls, runnerCall{env: append([]string(nil), env...), name: name, args: append([]string(nil), args...)})
	idx := len(f.calls) - 1
	if idx >= len(f.results) {
		idx = len(f.results) - 1
	}
	res := f.results[idx]
	return res.out, res.err
}

type partialCreateFailureRunner struct {
	statusFailed bool
}

func (r *partialCreateFailureRunner) Run(_ context.Context, _ []string, _ string, args ...string) ([]byte, error) {
	if len(args) == 0 {
		return nil, nil
	}
	switch args[0] {
	case "display-message":
		return []byte("/tmp/ws\n"), nil
	case "set-option":
		if !r.statusFailed {
			r.statusFailed = true
			return nil, errors.New("set status response lost")
		}
	case "list-panes":
		return []byte("4242\n"), nil
	case "kill-session":
		return nil, errors.New("cleanup failed")
	}
	return nil, nil
}

func TestRuntime_ServerPID(t *testing.T) {
	t.Run("parses the server pid tmux reports", func(t *testing.T) {
		r, fr := newTestRuntime(0)
		r.socketName = "ao"
		fr.outputs = [][]byte{[]byte("54321\n")}
		pid, ok := r.ServerPID(context.Background())
		if !ok || pid != 54321 {
			t.Fatalf("ServerPID() = %d, %v, want 54321, true", pid, ok)
		}
	})

	t.Run("false on a runner error", func(t *testing.T) {
		r, fr := newTestRuntime(0)
		fr.err = errors.New("no server running")
		pid, ok := r.ServerPID(context.Background())
		if ok || pid != 0 {
			t.Fatalf("ServerPID() = %d, %v, want 0, false", pid, ok)
		}
	})

	t.Run("false on unparseable output", func(t *testing.T) {
		r, fr := newTestRuntime(0)
		r.socketName = "ao"
		fr.outputs = [][]byte{[]byte("not-a-pid\n")}
		pid, ok := r.ServerPID(context.Background())
		if ok || pid != 0 {
			t.Fatalf("ServerPID() = %d, %v, want 0, false", pid, ok)
		}
	})

	// Without a private socket tmux answers from the machine default server,
	// which is the user's own tmux: claiming it bills their shells, editors
	// and anything else they run there as Tallpine memory.
	t.Run("false without a private socket, never asking tmux", func(t *testing.T) {
		r, fr := newTestRuntime(0)
		fr.outputs = [][]byte{[]byte("54321\n")}
		pid, ok := r.ServerPID(context.Background())
		if ok || pid != 0 {
			t.Fatalf("ServerPID() = %d, %v, want 0, false", pid, ok)
		}
		if n := countCalls(fr, "display-message"); n != 0 {
			t.Fatalf("display-message calls = %d, want 0", n)
		}
	})
}

func TestCommandTimeoutFromEnv(t *testing.T) {
	oldGetenv := getenv
	defer func() { getenv = oldGetenv }()
	for _, tc := range []struct {
		name, value string
		want        time.Duration
	}{
		{"unset", "", defaultTimeout},
		{"valid", "30s", 30 * time.Second},
		{"padded", " 1m ", time.Minute},
		{"invalid falls back", "soon", defaultTimeout},
		{"zero falls back", "0s", defaultTimeout},
		{"negative falls back", "-5s", defaultTimeout},
	} {
		t.Run(tc.name, func(t *testing.T) {
			getenv = func(key string) string {
				if key == "TALLPINE_TMUX_COMMAND_TIMEOUT" {
					return tc.value
				}
				return ""
			}
			if got := New(Options{Binary: "tmux-test", Shell: "/bin/sh"}).timeout; got != tc.want {
				t.Fatalf("timeout = %s, want %s", got, tc.want)
			}
		})
	}
	getenv = func(key string) string {
		if key == "TALLPINE_TMUX_COMMAND_TIMEOUT" {
			return "30s"
		}
		return ""
	}
	if got := New(Options{Binary: "tmux-test", Shell: "/bin/sh", Timeout: time.Second}).timeout; got != time.Second {
		t.Fatalf("explicit Options.Timeout = %s, want it to win over the env", got)
	}
}

// duplicateSessionRunner fails new-session the way tmux does for a taken name.
type duplicateSessionRunner struct{}

func (duplicateSessionRunner) Run(_ context.Context, _ []string, _ string, args ...string) ([]byte, error) {
	if slices.Contains(args, "new-session") {
		return []byte("duplicate session: sess-dup"), &exec.ExitError{}
	}
	return nil, nil
}
