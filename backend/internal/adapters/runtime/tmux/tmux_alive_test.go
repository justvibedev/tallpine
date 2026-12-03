package tmux

import (
	"context"
	"errors"
	"os/exec"
	"reflect"
	"strings"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/ports"
)

func TestRestartRespawnsExistingPaneAndPreservesHandle(t *testing.T) {
	r, fr := newTestRuntime(0)
	handle := ports.RuntimeHandle{ID: "sess-1"}
	cfg := ports.RuntimeConfig{
		SessionID:     "sess-1",
		WorkspacePath: "/tmp/ws",
		Argv:          []string{"codex", "resume", "native-1"},
		Env:           map[string]string{"TALLPINE_SESSION_ID": "sess-1"},
	}

	got, err := r.Restart(context.Background(), handle, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if got != handle {
		t.Fatalf("Restart handle = %+v, want %+v", got, handle)
	}
	if len(fr.calls) != 2 {
		t.Fatalf("calls = %d, want respawn + liveness probe", len(fr.calls))
	}
	if args := fr.calls[0].args; len(args) < 6 || args[0] != "respawn-pane" || args[1] != "-k" || args[3] != "sess-1" || args[5] != "/tmp/ws" {
		t.Fatalf("respawn args = %#v", args)
	}
	if args := fr.calls[1].args; !reflect.DeepEqual(args, hasSessionArgs("sess-1")) {
		t.Fatalf("liveness args = %#v, want %#v", args, hasSessionArgs("sess-1"))
	}
}

func TestRestartRejectsMismatchedSessionHandle(t *testing.T) {
	r, fr := newTestRuntime(0)
	_, err := r.Restart(context.Background(), ports.RuntimeHandle{ID: "sess-1"}, ports.RuntimeConfig{
		SessionID:     "sess-2",
		WorkspacePath: "/tmp/ws",
		Argv:          []string{"codex"},
	})
	if err == nil || !strings.Contains(err.Error(), "does not match") {
		t.Fatalf("Restart error = %v, want handle mismatch", err)
	}
	if len(fr.calls) != 0 {
		t.Fatalf("runtime called after validation failure: %+v", fr.calls)
	}
}

func TestIsAliveAdoptsSessionFromLegacyDefaultSocket(t *testing.T) {
	r := New(Options{
		Binary:       "bundled-tmux-test",
		LegacyBinary: "system-tmux-test",
		SocketName:   "ao",
		Timeout:      time.Second,
	})
	fr := &fakeRunnerSequence{results: []fakeRunnerResult{
		{out: []byte("can't find session: sess-1"), err: &exec.ExitError{}},
		{},                    // legacy default-socket discovery
		{},                    // enforceDetachOnDestroy: set-option
		{out: []byte("on\n")}, // enforceDetachOnDestroy: show-options verify
		{},                    // first has-session call after discovery
		{},                    // cached second has-session call
	}}
	r.runner = fr
	handle := ports.RuntimeHandle{ID: "sess-1"}

	for i := 0; i < 2; i++ {
		alive, err := r.IsAlive(context.Background(), handle)
		if err != nil || !alive {
			t.Fatalf("IsAlive call %d = (%v, %v), want (true, nil)", i+1, alive, err)
		}
	}
	want := [][]string{
		append([]string{"-L", "ao"}, hasSessionArgs("sess-1")...),
		append([]string{"-L", "default"}, hasSessionArgs("sess-1")...),
		append([]string{"-L", "default"}, setDetachOnDestroyOnArgs("sess-1")...),
		append([]string{"-L", "default"}, showDetachOnDestroyArgs("sess-1")...),
		append([]string{"-L", "default"}, hasSessionArgs("sess-1")...),
		append([]string{"-L", "default"}, hasSessionArgs("sess-1")...),
	}
	wantBinaries := []string{
		"bundled-tmux-test",
		"system-tmux-test",
		"system-tmux-test",
		"system-tmux-test",
		"system-tmux-test",
		"system-tmux-test",
	}
	if len(fr.calls) != len(want) {
		t.Fatalf("calls = %d, want %d: %+v", len(fr.calls), len(want), fr.calls)
	}
	for i := range want {
		if fr.calls[i].name != wantBinaries[i] {
			t.Fatalf("call %d binary = %q, want %q", i, fr.calls[i].name, wantBinaries[i])
		}
		if !reflect.DeepEqual(fr.calls[i].args, want[i]) {
			t.Fatalf("call %d args = %#v, want %#v", i, fr.calls[i].args, want[i])
		}
	}
}

func TestIsAliveAdoptsLegacyDefaultSessionWhenNamedSocketDoesNotExist(t *testing.T) {
	r := New(Options{
		Binary:       "bundled-tmux-test",
		LegacyBinary: "system-tmux-test",
		SocketName:   "ao",
		Timeout:      time.Second,
	})
	fr := &fakeRunnerSequence{results: []fakeRunnerResult{
		{
			out: []byte("error connecting to /private/tmp/tmux-501/ao (No such file or directory)"),
			err: &exec.ExitError{},
		},
		{},                    // legacy default-socket discovery
		{},                    // enforceDetachOnDestroy: set-option
		{out: []byte("on\n")}, // enforceDetachOnDestroy: show-options verify
		{},                    // has-session on the adopted legacy socket
	}}
	r.runner = fr

	alive, err := r.IsAlive(context.Background(), ports.RuntimeHandle{ID: "sess-1"})
	if err != nil || !alive {
		t.Fatalf("IsAlive = (%v, %v), want (true, nil)", alive, err)
	}
	want := [][]string{
		append([]string{"-L", "ao"}, hasSessionArgs("sess-1")...),
		append([]string{"-L", "default"}, hasSessionArgs("sess-1")...),
		append([]string{"-L", "default"}, setDetachOnDestroyOnArgs("sess-1")...),
		append([]string{"-L", "default"}, showDetachOnDestroyArgs("sess-1")...),
		append([]string{"-L", "default"}, hasSessionArgs("sess-1")...),
	}
	wantBinaries := []string{"bundled-tmux-test", "system-tmux-test", "system-tmux-test", "system-tmux-test", "system-tmux-test"}
	if len(fr.calls) != len(want) {
		t.Fatalf("calls = %d, want %d: %+v", len(fr.calls), len(want), fr.calls)
	}
	for i := range want {
		if fr.calls[i].name != wantBinaries[i] {
			t.Fatalf("call %d binary = %q, want %q", i, fr.calls[i].name, wantBinaries[i])
		}
		if !reflect.DeepEqual(fr.calls[i].args, want[i]) {
			t.Fatalf("call %d args = %#v, want %#v", i, fr.calls[i].args, want[i])
		}
	}
}

func TestIsAliveKeepsAmbiguousNamedSocketFailureInNamedNamespace(t *testing.T) {
	r := New(Options{
		Binary:       "bundled-tmux-test",
		LegacyBinary: "system-tmux-test",
		SocketName:   "ao",
		Timeout:      time.Second,
	})
	connectionRefused := fakeRunnerResult{
		out: []byte("error connecting to /private/tmp/tmux-501/ao (Connection refused)"),
		err: &exec.ExitError{},
	}
	fr := &fakeRunnerSequence{results: []fakeRunnerResult{connectionRefused, connectionRefused}}
	r.runner = fr

	alive, err := r.IsAlive(context.Background(), ports.RuntimeHandle{ID: "sess-1"})
	if !errors.Is(err, ports.ErrRuntimeProbeInconclusive) {
		t.Fatalf("IsAlive err = %v, want ports.ErrRuntimeProbeInconclusive", err)
	}
	if alive {
		t.Fatal("alive = true, want false with inconclusive error")
	}
	if len(fr.calls) != 2 {
		t.Fatalf("calls = %d, want named discovery and named liveness probe", len(fr.calls))
	}
	for i, call := range fr.calls {
		if call.name != "bundled-tmux-test" {
			t.Fatalf("call %d binary = %q, want bundled-tmux-test", i, call.name)
		}
		if len(call.args) < 2 || call.args[0] != "-L" || call.args[1] != "ao" {
			t.Fatalf("call %d args = %#v, want named tallpine socket", i, call.args)
		}
	}
}

func TestIsAliveReportsMissingLegacyClientAsProbeInconclusive(t *testing.T) {
	r := New(Options{Binary: "bundled-tmux-test", SocketName: "ao", Timeout: time.Second})
	r.legacyBinary = ""
	fr := &fakeRunnerSequence{results: []fakeRunnerResult{
		{out: []byte("can't find session: sess-1"), err: &exec.ExitError{}},
	}}
	r.runner = fr

	alive, err := r.IsAlive(context.Background(), ports.RuntimeHandle{ID: "sess-1"})
	if !errors.Is(err, ports.ErrRuntimeProbeInconclusive) {
		t.Fatalf("IsAlive err = %v, want ports.ErrRuntimeProbeInconclusive", err)
	}
	if alive {
		t.Fatal("alive = true, want false with inconclusive error")
	}
	if len(fr.calls) != 1 {
		t.Fatalf("calls = %d, want only the private-socket probe", len(fr.calls))
	}
}

func TestIsAliveReportsIncompatibleLegacyClientAsProbeInconclusive(t *testing.T) {
	r := New(Options{
		Binary:       "bundled-tmux-test",
		LegacyBinary: "system-tmux-test",
		SocketName:   "ao",
		Timeout:      time.Second,
	})
	fr := &fakeRunnerSequence{results: []fakeRunnerResult{
		{out: []byte("can't find session: sess-1"), err: &exec.ExitError{}},
		{out: []byte("server exited unexpectedly"), err: &exec.ExitError{}},
	}}
	r.runner = fr

	alive, err := r.IsAlive(context.Background(), ports.RuntimeHandle{ID: "sess-1"})
	if !errors.Is(err, ports.ErrRuntimeProbeInconclusive) {
		t.Fatalf("IsAlive err = %v, want ports.ErrRuntimeProbeInconclusive", err)
	}
	if alive {
		t.Fatal("alive = true, want false with inconclusive error")
	}
	if !strings.Contains(err.Error(), "server exited unexpectedly") {
		t.Fatalf("IsAlive err = %v, want actionable legacy client failure", err)
	}
	if len(fr.calls) != 2 {
		t.Fatalf("calls = %d, want private then legacy probes only", len(fr.calls))
	}
}

func TestIsAliveReportsTransientLegacyConnectionAsProbeInconclusive(t *testing.T) {
	r := New(Options{
		Binary:       "bundled-tmux-test",
		LegacyBinary: "system-tmux-test",
		SocketName:   "ao",
		Timeout:      time.Second,
	})
	fr := &fakeRunnerSequence{results: []fakeRunnerResult{
		{out: []byte("can't find session: sess-1"), err: &exec.ExitError{}},
		{out: []byte("error connecting to /tmp/tmux-1000/default (Connection refused)"), err: &exec.ExitError{}},
	}}
	r.runner = fr

	alive, err := r.IsAlive(context.Background(), ports.RuntimeHandle{ID: "sess-1"})
	if !errors.Is(err, ports.ErrRuntimeProbeInconclusive) {
		t.Fatalf("IsAlive err = %v, want ports.ErrRuntimeProbeInconclusive", err)
	}
	if alive {
		t.Fatal("alive = true, want false with inconclusive error")
	}
	if len(fr.calls) != 2 {
		t.Fatalf("calls = %d, want private then legacy probes only", len(fr.calls))
	}
}

// -- IsAlive tests --

func TestIsAliveReturnsTrueOnExitZero(t *testing.T) {
	r, fr := newTestRuntime(0)
	fr.outputs = [][]byte{nil}

	alive, err := r.IsAlive(context.Background(), ports.RuntimeHandle{ID: "sess-1"})
	if err != nil {
		t.Fatalf("IsAlive: %v", err)
	}
	if !alive {
		t.Fatal("alive = false, want true")
	}
	if got, want := fr.calls[0].args, hasSessionArgs("sess-1"); !reflect.DeepEqual(got, want) {
		t.Fatalf("has-session args = %#v, want %#v", got, want)
	}
}

func TestIsAliveReturnsFalseNilOnCantFindSession(t *testing.T) {
	r, fr := newTestRuntime(0)
	fr.outputs = [][]byte{[]byte("can't find session: sess-1")}
	fr.err = &exec.ExitError{}

	alive, err := r.IsAlive(context.Background(), ports.RuntimeHandle{ID: "sess-1"})
	if err != nil {
		t.Fatalf("IsAlive: %v", err)
	}
	if alive {
		t.Fatal("alive = true, want false")
	}
}

// A conclusively absent server means the tmux runtime handle is gone, although
// the agent may still be alive as an orphan. Surface the infrastructure-level
// sentinel rather than a per-session false result: the reaper treats errors as
// failed probes, while explicit recovery paths may recreate the missing server.
func TestIsAliveReportsNoServerAsRuntimeUnavailable(t *testing.T) {
	r, fr := newTestRuntime(0)
	fr.outputs = [][]byte{[]byte("no server running on /tmp/tmux-1000/default")}
	fr.err = &exec.ExitError{}

	alive, err := r.IsAlive(context.Background(), ports.RuntimeHandle{ID: "sess-1"})
	if !errors.Is(err, ports.ErrRuntimeUnavailable) {
		t.Fatalf("IsAlive err = %v, want ports.ErrRuntimeUnavailable", err)
	}
	if alive {
		t.Fatal("alive = true, want false")
	}
}

// tmux ≥ 3.4 words an absent server "error connecting … (No such file or
// directory)" instead of "no server running". The socket file does not exist,
// so no server can be listening: this is the same conclusive server absence,
// and the recovery paths (boot reconcile, restore, restart) key off
// ErrRuntimeUnavailable.
func TestIsAliveReportsAbsentSocketAsRuntimeUnavailable(t *testing.T) {
	r, fr := newTestRuntime(0)
	fr.outputs = [][]byte{[]byte("error connecting to /tmp/tmux-1000/default (No such file or directory)")}
	fr.err = &exec.ExitError{}

	alive, err := r.IsAlive(context.Background(), ports.RuntimeHandle{ID: "sess-1"})
	if !errors.Is(err, ports.ErrRuntimeUnavailable) {
		t.Fatalf("IsAlive err = %v, want ports.ErrRuntimeUnavailable", err)
	}
	if alive {
		t.Fatal("alive = true, want false")
	}
}

// After a reboot both the private and the legacy server are gone. The session
// must come back as ErrRuntimeUnavailable, not ErrRuntimeProbeInconclusive:
// an inconclusive probe dead-ends boot reconciliation ("a failed probe is not
// proof of death: leave the session as-is") and leaves the session live-looking
// but unrecoverable — kill 500s, restore refuses. Connection refused (socket
// exists, no listener yet) stays inconclusive; see
// TestIsAliveKeepsAmbiguousNamedSocketFailureInNamedNamespace.
func TestIsAliveReportsUnavailableWhenBothSocketsAbsent(t *testing.T) {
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
	fr := &fakeRunnerSequence{results: []fakeRunnerResult{absent, absent, absent}}
	r.runner = fr

	alive, err := r.IsAlive(context.Background(), ports.RuntimeHandle{ID: "sess-1"})
	if !errors.Is(err, ports.ErrRuntimeUnavailable) {
		t.Fatalf("IsAlive err = %v, want ports.ErrRuntimeUnavailable", err)
	}
	if alive {
		t.Fatal("alive = true, want false")
	}
	if len(fr.calls) != 3 {
		t.Fatalf("calls = %d, want private probe, legacy probe, resolved private probe", len(fr.calls))
	}
	for i, wantBinary := range []string{"bundled-tmux-test", "system-tmux-test", "bundled-tmux-test"} {
		if fr.calls[i].name != wantBinary {
			t.Fatalf("call %d binary = %q, want %q", i, fr.calls[i].name, wantBinary)
		}
	}
}

// IsAlive must treat any non-"missing" non-zero exit as a probe error so the
// reaper never reads a transient failure as proof of death.
func TestIsAliveReportsOtherExitFailuresAsProbeErrors(t *testing.T) {
	r, fr := newTestRuntime(0)
	fr.outputs = [][]byte{[]byte("unexpected internal error")}
	fr.err = &exec.ExitError{}

	alive, err := r.IsAlive(context.Background(), ports.RuntimeHandle{ID: "sess-1"})
	if err == nil {
		t.Fatal("IsAlive: got nil, want probe error; failed probe must not read as dead")
	}
	if alive {
		t.Fatal("alive = true on probe failure")
	}
}

func TestIsChildAliveServerAbsence(t *testing.T) {
	for _, tc := range []struct {
		name, output string
		wantErr      bool
	}{
		{name: "absent server", output: "no server running on /tmp/tmux-1000/default"},
		{name: "missing socket is conclusive absence", output: "error connecting to /tmp/tmux-1000/default (No such file or directory)"},
		{name: "connection refused", output: "error connecting to /tmp/tmux-1000/default (Connection refused)", wantErr: true},
		{name: "protocol failure", output: "protocol version mismatch", wantErr: true},
		{name: "unexpected exit", output: "server exited unexpectedly", wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, fr := newTestRuntime(0)
			fr.outputs = [][]byte{[]byte(tc.output)}
			fr.err = &exec.ExitError{}
			alive, err := r.IsChildAlive(context.Background(), ports.RuntimeHandle{ID: "shell"})
			if alive || (err != nil) != tc.wantErr {
				t.Fatalf("IsChildAlive = %v, %v; want false, error=%v", alive, err, tc.wantErr)
			}
		})
	}
}

func TestIsChildAliveUsesPaneStatus(t *testing.T) {
	for _, tc := range []struct {
		name    string
		status  string
		alive   bool
		wantErr bool
	}{
		{name: "running", status: "0\n", alive: true},
		{name: "retained exit", status: "1\n"},
		{name: "another pane running", status: "1\n0\n", alive: true},
		{name: "all panes exited", status: "1\n1\n"},
		{name: "missing status", wantErr: true},
		{name: "invalid status", status: "unknown", wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, fr := newTestRuntime(0)
			fr.outputs = [][]byte{nil, []byte(tc.status)}
			alive, err := r.IsChildAlive(context.Background(), ports.RuntimeHandle{ID: "shell"})
			if alive != tc.alive || (err != nil) != tc.wantErr {
				t.Fatalf("child status %q = %v, %v; want alive %v, error %v", tc.status, alive, err, tc.alive, tc.wantErr)
			}
			if len(fr.calls) != 2 || !reflect.DeepEqual(fr.calls[1].args, []string{"list-panes", "-s", "-t", "=shell", "-F", "#{pane_dead}"}) {
				t.Fatalf("child probe calls = %v", fr.calls)
			}
		})
	}
}

func TestIsChildAlivePreservesProbeFailures(t *testing.T) {
	for _, failedCall := range []int{1, 2} {
		r, fr := newTestRuntime(0)
		probeErr := errors.New("runtime probe failed")
		fr.hook = func(_ context.Context, call int) error {
			if call == failedCall {
				return probeErr
			}
			return nil
		}
		alive, err := r.IsChildAlive(context.Background(), ports.RuntimeHandle{ID: "shell"})
		if alive || !errors.Is(err, probeErr) {
			t.Fatalf("probe failure at call %d = %v, %v; want original error", failedCall, alive, err)
		}
	}
}
