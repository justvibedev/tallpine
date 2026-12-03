package shellterm

import (
	"context"
	"errors"
	"os"
	"reflect"
	"testing"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
)

// The daemon may restart under a live app; the shells it left behind are still
// running and must come back as attachable tabs.
func TestListShellTerminalsForCurrentAppRunReturnsSurvivingTerminals(t *testing.T) {
	rt := newFakeShellRuntime()
	st := &fakeShellTerminalStore{}
	svc := newTestService(rt, st, &fakeProjectRootLocator{})
	term, err := svc.OpenShellTerminal(context.Background(), OpenShellTerminalInput{})
	if err != nil {
		t.Fatalf("OpenShellTerminal: %v", err)
	}

	// A fresh Service over the SAME store and runtime stands in for the daemon
	// coming back up within one app run.
	restarted := NewService(rt, st, &fakeProjectRootLocator{}, &fakeSessionWorkspaceLocator{}, "/data/dir", testAppRunID, testLogger())
	got, err := restarted.ListShellTerminalsForCurrentAppRun(context.Background())
	if err != nil {
		t.Fatalf("ListShellTerminalsForCurrentAppRun: %v", err)
	}
	if len(got) != 1 || got[0].HandleID != term.HandleID {
		t.Fatalf("terminals = %+v, want the surviving handle %q", got, term.HandleID)
	}
}

func TestListShellTerminalsForCurrentAppRunPrunesTerminalsWhoseShellExited(t *testing.T) {
	rt := newFakeShellRuntime()
	st := &fakeShellTerminalStore{}
	svc := newTestService(rt, st, &fakeProjectRootLocator{})
	term, err := svc.OpenShellTerminal(context.Background(), OpenShellTerminalInput{})
	if err != nil {
		t.Fatalf("OpenShellTerminal: %v", err)
	}
	delete(rt.aliveByHandle, term.HandleID) // the user typed `exit`

	got, err := svc.ListShellTerminalsForCurrentAppRun(context.Background())
	if err != nil {
		t.Fatalf("ListShellTerminalsForCurrentAppRun: %v", err)
	}
	if len(got) != 0 {
		t.Errorf("terminals = %+v, want the dead shell pruned", got)
	}
	if len(st.records) != 0 {
		t.Errorf("records = %+v, want the dead row deleted", st.records)
	}
}

func TestListShellTerminalsPrunesWrappedCommandTerminalWorkspace(t *testing.T) {
	rt := newFakeShellRuntime()
	rt.handlePrefix = "ptyhost-v1:"
	st := &fakeShellTerminalStore{}
	svc := newTestService(rt, st, &fakeProjectRootLocator{})
	svc.dataDir = t.TempDir()
	term, err := svc.OpenCommandTerminal(context.Background(), OpenCommandTerminalInput{Argv: []string{"pi"}, Title: "Log in to Pi"})
	if err != nil {
		t.Fatal(err)
	}
	delete(rt.aliveByHandle, term.HandleID)

	if _, err := svc.ListShellTerminalsForCurrentAppRun(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(term.WorkingDir); !os.IsNotExist(err) {
		t.Fatalf("wrapped dead terminal workspace still exists after pruning: %v", err)
	}
}

// A probe ERROR is not proof of death — the same rule internal/terminal applies
// on attach. A transient runtime hiccup must not delete a working terminal.
func TestListShellTerminalsForCurrentAppRunKeepsTerminalWhenLivenessProbeErrors(t *testing.T) {
	rt := newFakeShellRuntime()
	st := &fakeShellTerminalStore{}
	svc := newTestService(rt, st, &fakeProjectRootLocator{})
	if _, err := svc.OpenShellTerminal(context.Background(), OpenShellTerminalInput{}); err != nil {
		t.Fatalf("OpenShellTerminal: %v", err)
	}
	rt.aliveErr = errors.New("tmux server unreachable")

	got, err := svc.ListShellTerminalsForCurrentAppRun(context.Background())
	if err != nil {
		t.Fatalf("ListShellTerminalsForCurrentAppRun: %v", err)
	}
	if len(got) != 1 {
		t.Errorf("terminals = %+v, want the row kept through a failed probe", got)
	}
	if len(st.records) != 1 {
		t.Errorf("records = %+v, want the row kept through a failed probe", st.records)
	}
}

// Abandoned transient commands are swept on the next launch, while current
// launch terminals are left alone. Durable user shells are covered below.
func TestReapShellTerminalsFromPreviousAppRunsDestroysOrphansOnly(t *testing.T) {
	rt := newFakeShellRuntime()
	st := &fakeShellTerminalStore{records: []ShellTerminalRecord{
		{HandleID: "shellterm-orphan1", AppRunID: "app-run-crashed", Transient: true, WorkingDir: "/a"},
		{HandleID: "shellterm-orphan2", AppRunID: "app-run-crashed", Transient: true, WorkingDir: "/b"},
		{HandleID: "shellterm-current", AppRunID: testAppRunID, WorkingDir: "/c"},
	}}
	svc := newTestService(rt, st, &fakeProjectRootLocator{})

	cleared, err := svc.ReapShellTerminalsFromPreviousAppRuns(context.Background())
	if err != nil {
		t.Fatalf("ReapShellTerminalsFromPreviousAppRuns: %v", err)
	}
	if cleared != 2 {
		t.Errorf("cleared = %d, want 2", cleared)
	}
	if len(rt.destroyed) != 2 {
		t.Errorf("destroyed = %v, want both orphaned PTYs torn down", rt.destroyed)
	}
	if len(st.records) != 1 || st.records[0].HandleID != "shellterm-current" {
		t.Errorf("records = %+v, want only the current run's shell kept", st.records)
	}
}

// One un-destroyable PTY must not wedge the sweep: the rows are cleared anyway,
// or every future boot would retry the same failure forever.
func TestReapShellTerminalsFromPreviousAppRunsClearsRowsWhenDestroyFails(t *testing.T) {
	rt := newFakeShellRuntime()
	rt.destroyErr = errors.New("tmux: no such session")
	st := &fakeShellTerminalStore{records: []ShellTerminalRecord{
		{HandleID: "shellterm-orphan", AppRunID: "app-run-crashed", Transient: true, WorkingDir: "/a"},
	}}
	svc := newTestService(rt, st, &fakeProjectRootLocator{})

	cleared, err := svc.ReapShellTerminalsFromPreviousAppRuns(context.Background())
	if err != nil {
		t.Fatalf("ReapShellTerminalsFromPreviousAppRuns: %v", err)
	}
	if cleared != 1 {
		t.Errorf("cleared = %d, want the row cleared despite the destroy failure", cleared)
	}
	if len(st.records) != 0 {
		t.Errorf("records = %+v, want cleared", st.records)
	}
}

// TestReapShellTerminalsFromPreviousAppRunsKeepsRowForConfirmedLiveOrphan is
// the boot-order regression: the old Reap bulk-deleted every orphan row after
// best-effort destroys, regardless of whether each one actually died. A shell
// that survived a crash independently of the daemon (its OS-level tmux/conpty
// session outlives the process) would then have its row wiped anyway —
// invisible to a later BeginSessionTeardown for the session it's scoped to,
// which would find nothing to drain and let that session's worktree be
// removed while the orphaned shell is still attached to it. Reap must keep
// that row instead, so the later teardown still sees it.
func TestReapShellTerminalsFromPreviousAppRunsKeepsRowForConfirmedLiveOrphan(t *testing.T) {
	rt := newFakeShellRuntime()
	rt.destroyErr = errors.New("tmux: kill-session refused")
	rt.aliveByHandle["shellterm-orphan-alive"] = true // survives the crash, still alive
	st := &fakeShellTerminalStore{records: []ShellTerminalRecord{
		{HandleID: "shellterm-orphan-alive", SessionID: "mer-1", AppRunID: "app-run-crashed", Transient: true, WorkingDir: "/a"},
		{HandleID: "shellterm-orphan-dead", AppRunID: "app-run-crashed", Transient: true, WorkingDir: "/b"},
	}}
	svc := newTestService(rt, st, &fakeProjectRootLocator{})

	cleared, err := svc.ReapShellTerminalsFromPreviousAppRuns(context.Background())
	if err != nil {
		t.Fatalf("ReapShellTerminalsFromPreviousAppRuns: %v", err)
	}
	if cleared != 1 {
		t.Errorf("cleared = %d, want only the confirmed-dead orphan counted", cleared)
	}
	if len(st.records) != 1 || st.records[0].HandleID != "shellterm-orphan-alive" {
		t.Fatalf("records = %+v, want the still-alive orphan's row kept", st.records)
	}

	// The row must still be there for a later teardown scan of its session to
	// find — proving Reap didn't just keep it by accident but that it stays
	// visible to exactly the query that matters.
	remaining, err := st.SelectShellTerminalsBySessionID(context.Background(), "mer-1")
	if err != nil {
		t.Fatalf("SelectShellTerminalsBySessionID: %v", err)
	}
	if len(remaining) != 1 || remaining[0].HandleID != "shellterm-orphan-alive" {
		t.Fatalf("session-scoped lookup after reap = %+v, want the surviving orphan visible", remaining)
	}
}

func TestDesktopRelaunchPreservesUserShells(t *testing.T) {
	for _, tc := range []struct {
		name, nextRun string
		probeErr      error
	}{
		{name: "daemon restart", nextRun: testAppRunID},
		{name: "desktop relaunch", nextRun: "next-launch"},
		{name: "unknown runtime", nextRun: "next-launch", probeErr: ports.ErrRuntimeProbeInconclusive},
		{name: "unavailable runtime", nextRun: "next-launch", probeErr: ports.ErrRuntimeUnavailable},
		{name: "failed probe", nextRun: "next-launch", probeErr: errors.New("temporarily unavailable")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			rt := newFakeShellRuntime()
			rt.handlePrefix = "ptyhost-v1:"
			st := &fakeShellTerminalStore{}
			projects := &fakeProjectRootLocator{roots: map[domain.ProjectID]string{"project-1": "/project"}}
			sessions := &fakeSessionWorkspaceLocator{sessions: map[domain.SessionID]fakeSessionWorkspace{
				"session-1": {workspacePath: "/worktree", projectID: "project-1"},
			}}
			svc := newTestServiceWithSessions(rt, st, projects, sessions)
			side, err := svc.OpenShellTerminal(ctx, OpenShellTerminalInput{SessionID: "session-1"})
			if err != nil {
				t.Fatal(err)
			}
			standalone, err := svc.OpenShellTerminal(ctx, OpenShellTerminalInput{ProjectID: "project-1"})
			if err != nil {
				t.Fatal(err)
			}
			side, err = svc.RenameShellTerminal(ctx, side.HandleID, "Build")
			if err != nil {
				t.Fatal(err)
			}
			want := []ShellTerminal{side, standalone}

			// Recreate the service just as boot does. The runtime and durable rows
			// belong to the shells, not to this service or desktop launch.
			svc = NewService(rt, st, projects, sessions, "/data/dir", tc.nextRun, testLogger())
			rt.aliveErr = tc.probeErr // The fake returns false alongside probe errors.
			if n, err := svc.ReapShellTerminalsFromPreviousAppRuns(ctx); err != nil || n != 0 {
				t.Fatalf("reap = %d, %v", n, err)
			}
			got, err := svc.ListShellTerminalsForCurrentAppRun(ctx)
			if err != nil || !reflect.DeepEqual(got, want) {
				t.Fatalf("restored = %+v, %v; want %+v", got, err, want)
			}
			if len(rt.destroyed) != 0 {
				t.Fatalf("destroyed user shells: %v", rt.destroyed)
			}
			next, err := svc.OpenShellTerminal(ctx, OpenShellTerminalInput{SessionID: "session-1"})
			if err != nil || next.Title != "Terminal 3" {
				t.Fatalf("next terminal = %+v, %v; want Terminal 3", next, err)
			}
			if err := svc.CloseShellTerminal(ctx, standalone.HandleID); err != nil {
				t.Fatal(err)
			}
			release, err := svc.BeginSessionTeardown(ctx, "session-1")
			if err != nil {
				t.Fatal(err)
			}
			release()
			if len(st.records) != 0 || len(rt.aliveByHandle) != 0 {
				t.Fatalf("cleanup left rows: %+v, runtimes: %v", st.records, rt.aliveByHandle)
			}
		})
	}
}

func TestDesktopRelaunchPrunesExitedShellAndHost(t *testing.T) {
	rt := newFakeShellRuntime()
	rt.aliveByHandle["shell-exited"] = true
	rt.childExited = true
	st := &fakeShellTerminalStore{records: []ShellTerminalRecord{{HandleID: "shell-exited", AppRunID: "previous"}}}
	svc := newTestService(rt, st, &fakeProjectRootLocator{})
	if n, err := svc.ReapShellTerminalsFromPreviousAppRuns(context.Background()); err != nil || n != 1 {
		t.Fatalf("reap = %d, %v", n, err)
	}
	if len(st.records) != 0 || !reflect.DeepEqual(rt.destroyed, []string{"shell-exited"}) || rt.aliveByHandle["shell-exited"] {
		t.Fatalf("rows = %+v, destroyed = %v", st.records, rt.destroyed)
	}
}

func TestReapContinuesAfterDurableShellDeleteError(t *testing.T) {
	rt := newFakeShellRuntime()
	rt.aliveByHandle["auth"] = true
	st := &fakeShellTerminalStore{
		records: []ShellTerminalRecord{
			{HandleID: "exited-shell", AppRunID: "previous"},
			{HandleID: "auth", AppRunID: "previous", Transient: true},
		},
		deleteErrByHandle: map[string]error{"exited-shell": errors.New("delete failed")},
	}
	svc := newTestService(rt, st, nil)
	if _, err := svc.ReapShellTerminalsFromPreviousAppRuns(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(rt.destroyed, []string{"exited-shell", "auth"}) || rt.aliveByHandle["auth"] {
		t.Fatalf("later auth runtime was not cleaned: destroyed=%v, alive=%v", rt.destroyed, rt.aliveByHandle)
	}
	if len(st.records) != 1 || st.records[0].HandleID != "exited-shell" {
		t.Fatalf("records = %+v, want only the failed delete retained for retry", st.records)
	}
	st.deleteErrByHandle = nil
	if _, err := svc.ReapShellTerminalsFromPreviousAppRuns(context.Background()); err != nil || len(st.records) != 0 {
		t.Fatalf("retry: err=%v, records=%+v", err, st.records)
	}
}

func TestShellReconciliationPreservesUncertainChildOrHost(t *testing.T) {
	for _, tc := range []struct {
		name          string
		childProbeErr error
		destroyErr    error
		hostProbeErr  error
	}{
		{name: "unknown child", childProbeErr: ports.ErrRuntimeProbeInconclusive},
		{name: "child probe unavailable", childProbeErr: ports.ErrRuntimeUnavailable},
		{name: "child probe error", childProbeErr: errors.New("status failed")},
		{name: "host survives teardown", destroyErr: errors.New("kill failed")},
		{name: "host teardown unknown", destroyErr: errors.New("kill failed"), hostProbeErr: ports.ErrRuntimeProbeInconclusive},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rt := newFakeShellRuntime()
			rt.childExited, rt.childProbeErr = true, tc.childProbeErr
			rt.destroyErr, rt.aliveErr = tc.destroyErr, tc.hostProbeErr
			handleID := "ptyhost-v1:shell-exited"
			rt.aliveByHandle[handleID] = true
			st := &fakeShellTerminalStore{records: []ShellTerminalRecord{{HandleID: handleID, AppRunID: "previous"}}}
			svc := newTestService(rt, st, &fakeProjectRootLocator{})
			if count, err := svc.ReapShellTerminalsFromPreviousAppRuns(context.Background()); err != nil || count != 0 {
				t.Fatalf("reap = %d, %v; want preserved runtime", count, err)
			}
			listed, err := svc.ListShellTerminalsForCurrentAppRun(context.Background())
			if err != nil || len(listed) != 1 || len(st.records) != 1 {
				t.Fatalf("list = %v, %v; rows = %v", listed, err, st.records)
			}
			if tc.childProbeErr != nil && len(rt.destroyed) != 0 {
				t.Fatalf("inconclusive child probe destroyed runtime: %v", rt.destroyed)
			}
			// A later conclusive retry must finish cleanup without losing the
			// handle needed to stop the host retained by the failed attempt.
			rt.childProbeErr, rt.destroyErr, rt.aliveErr = nil, nil, nil
			listed, err = svc.ListShellTerminalsForCurrentAppRun(context.Background())
			if err != nil || len(listed) != 0 || len(st.records) != 0 || rt.aliveByHandle[handleID] {
				t.Fatalf("retry list = %v, %v; rows = %v", listed, err, st.records)
			}
		})
	}
}
