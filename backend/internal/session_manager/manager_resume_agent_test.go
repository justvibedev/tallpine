package sessionmanager

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
)

func TestResumeHarnessGateRejectsCodexMaintenance(t *testing.T) {
	t.Parallel()

	m, st, _, _ := newManager()
	st.sessions["mer-1"] = domain.SessionRecord{
		ID: "mer-1", ProjectID: "mer", Harness: domain.HarnessCodex,
	}
	gate := &rejectingHarnessUseGate{}
	m.SetHarnessUseGate(gate)

	if _, err := m.ResumeAgentWithMode(context.Background(), "mer-1"); !errors.Is(err, ErrHarnessInstallActive) {
		t.Fatalf("ResumeAgentWithMode error = %v, want ErrHarnessInstallActive", err)
	}
	if gate.harness != domain.HarnessCodex {
		t.Fatalf("gated harness = %q, want codex", gate.harness)
	}
}

func TestExitAgentStopsOnlyControllerAndPreservesSessionIdentity(t *testing.T) {
	t.Parallel()

	m, st, runtime, _ := newManager()
	st.sessions["mer-1"] = domain.SessionRecord{
		ID:        "mer-1",
		ProjectID: "mer",
		Kind:      domain.KindWorker,
		Harness:   domain.HarnessCodex,
		Activity:  domain.Activity{State: domain.ActivityIdle},
		Metadata: domain.SessionMetadata{
			WorkspacePath:   "/ws/mer-1",
			Branch:          "tp/mer-1",
			RuntimeHandleID: "tmux-mer-1",
			RuntimeLaunchID: "launch-current",
			AgentSessionID:  "native-thread-1",
		},
	}
	runtime.aliveByHandle = map[string]bool{"tmux-mer-1": true}
	var releasedAtDestroy string
	runtime.onDestroy = func(int, ports.RuntimeHandle) {
		releasedAtDestroy = st.sessions["mer-1"].Metadata.RuntimeReleasedLaunchID
	}

	got, err := m.ExitAgent(ctx, "mer-1")
	if err != nil {
		t.Fatalf("ExitAgent: %v", err)
	}
	if reason, _ := st.SessionAgentExitReason(ctx, "mer-1"); reason != domain.AgentExitUser {
		t.Fatalf("exit reason = %q, want user so restarts keep it stopped", reason)
	}
	if runtime.destroyed != 1 || !reflect.DeepEqual(runtime.destroyedIDs, []string{"tmux-mer-1"}) {
		t.Fatalf("runtime teardown = %d %v", runtime.destroyed, runtime.destroyedIDs)
	}
	if got.IsTerminated || got.Activity.State != domain.ActivityExited {
		t.Fatalf("exited session = %+v", got)
	}
	if got.Metadata.WorkspacePath != "/ws/mer-1" || got.Metadata.RuntimeHandleID != "tmux-mer-1" ||
		got.Metadata.RuntimeLaunchID != "launch-current" || got.Metadata.AgentSessionID != "native-thread-1" {
		t.Fatalf("exit changed resumable identity: %+v", got.Metadata)
	}
	// The release is recorded before the terminal goes, so the reaper never
	// sees the dead runtime as a crash and ends the session.
	if got.Metadata.RuntimeReleasedLaunchID != "launch-current" {
		t.Fatalf("released launch = %q, want launch-current", got.Metadata.RuntimeReleasedLaunchID)
	}
	if releasedAtDestroy != "launch-current" {
		t.Fatalf("released launch when the runtime was destroyed = %q, want it recorded first", releasedAtDestroy)
	}
}

func TestResumeAgent_RestartsRuntimeWithManagedGeneration(t *testing.T) {
	t.Parallel()

	baseRuntime := &fakeRuntime{aliveByHandle: map[string]bool{"tmux-mer-1": true}}
	runtime := &fakeRestartRuntime{fakeRuntime: baseRuntime}
	agent := supervisedLaunchAgent{launchArgvAgent{argv: []string{"codex", "resume", "agent-x"}}}
	m, st, ws := newExitedResumeManager(t, runtime, agent)
	lcm := m.lcm.(*fakeLCM)
	runtime.onRestart = func() {
		if !reflect.DeepEqual(lcm.prepared, []string{"mer-1:launch-new"}) {
			t.Fatalf("runtime restarted before lifecycle prepared generation: %v", lcm.prepared)
		}
	}

	result, err := m.ResumeAgentWithMode(ctx, "mer-1")
	if err != nil {
		t.Fatal(err)
	}
	if runtime.restarted != 1 || runtime.restartHandle.ID != "tmux-mer-1" {
		t.Fatalf("restart = %d handle=%+v", runtime.restarted, runtime.restartHandle)
	}
	if baseRuntime.created != 0 || baseRuntime.destroyed != 0 {
		t.Fatalf("tmux restart should not recreate runtime: created=%d destroyed=%d", baseRuntime.created, baseRuntime.destroyed)
	}
	if ws.lastCfg.SessionID != "" || len(ws.calls) != 0 {
		t.Fatalf("resume should not restore or recreate workspace: cfg=%+v calls=%v", ws.lastCfg, ws.calls)
	}
	wantArgv := []string{"/opt/tallpine", "agent-process", "supervise", "--session", "mer-1", "--launch", "launch-new", "--", "codex", "resume", "agent-x"}
	if !reflect.DeepEqual(baseRuntime.lastCfg.Argv, wantArgv) {
		t.Fatalf("resumed runtime argv = %#v, want %#v", baseRuntime.lastCfg.Argv, wantArgv)
	}
	if got := baseRuntime.lastCfg.Env[EnvRuntimeLaunchID]; got != "launch-new" {
		t.Fatalf("runtime launch env = %q, want launch-new", got)
	}
	got := st.sessions["mer-1"]
	if got.IsTerminated || got.Activity.State != domain.ActivityIdle {
		t.Fatalf("resumed session = %+v, want live idle", got)
	}
	if got.Metadata.RuntimeHandleID != "tmux-mer-1" || got.Metadata.RuntimeLaunchID != "launch-new" {
		t.Fatalf("resumed metadata = %+v", got.Metadata)
	}
	if got.Metadata.AgentSessionIDLaunchID != "launch-new" {
		t.Fatalf("native Codex resume identity launch = %q, want launch-new", got.Metadata.AgentSessionIDLaunchID)
	}
	if result.Mode != RestoreModeNative {
		t.Fatalf("resume mode = %q, want native", result.Mode)
	}
	if !reflect.DeepEqual(lcm.cancelled, []string{"mer-1:launch-new"}) {
		t.Fatalf("launch cleanup = %v, want new generation released", lcm.cancelled)
	}
}

func TestResumeAgent_FallsBackToRuntimeRecreateWithoutRestartCapability(t *testing.T) {
	t.Parallel()

	runtime := &fakeRuntime{aliveByHandle: map[string]bool{"tmux-mer-1": true}}
	agent := supervisedLaunchAgent{launchArgvAgent{argv: []string{"codex", "resume", "agent-x"}}}
	m, st, _ := newExitedResumeManager(t, runtime, agent)

	if _, err := m.ResumeAgentWithMode(ctx, "mer-1"); err != nil {
		t.Fatal(err)
	}
	if runtime.destroyed != 1 || runtime.created != 1 || !reflect.DeepEqual(runtime.destroyedIDs, []string{"tmux-mer-1"}) {
		t.Fatalf("fallback runtime lifecycle: created=%d destroyed=%d ids=%v", runtime.created, runtime.destroyed, runtime.destroyedIDs)
	}
	if got := st.sessions["mer-1"].Metadata.RuntimeHandleID; got != "h1" {
		t.Fatalf("fallback runtime handle = %q, want h1", got)
	}
}

func TestResumeAgent_RequiresLiveExitedSession(t *testing.T) {
	t.Parallel()

	runtime := &fakeRuntime{aliveByHandle: map[string]bool{"tmux-mer-1": true}}
	agent := supervisedLaunchAgent{launchArgvAgent{argv: []string{"codex", "resume", "agent-x"}}}
	m, st, _ := newExitedResumeManager(t, runtime, agent)

	rec := st.sessions["mer-1"]
	rec.Activity.State = domain.ActivityIdle
	st.sessions["mer-1"] = rec
	if _, err := m.ResumeAgentWithMode(ctx, "mer-1"); !errors.Is(err, ErrAgentNotExited) {
		t.Fatalf("idle resume error = %v, want ErrAgentNotExited", err)
	}

	rec.Activity.State = domain.ActivityExited
	rec.IsTerminated = true
	st.sessions["mer-1"] = rec
	if _, err := m.ResumeAgentWithMode(ctx, "mer-1"); !errors.Is(err, ErrTerminated) {
		t.Fatalf("terminated resume error = %v, want ErrTerminated", err)
	}
	if runtime.created != 0 || runtime.destroyed != 0 {
		t.Fatalf("invalid resume touched runtime: created=%d destroyed=%d", runtime.created, runtime.destroyed)
	}
}

func TestResumeAgent_RestartFailureLeavesSessionExited(t *testing.T) {
	t.Parallel()

	baseRuntime := &fakeRuntime{aliveByHandle: map[string]bool{"tmux-mer-1": true}}
	runtime := &fakeRestartRuntime{fakeRuntime: baseRuntime, restartErr: errors.New("respawn failed")}
	agent := supervisedLaunchAgent{launchArgvAgent{argv: []string{"codex", "resume", "agent-x"}}}
	m, st, _ := newExitedResumeManager(t, runtime, agent)
	lcm := m.lcm.(*fakeLCM)

	if _, err := m.ResumeAgentWithMode(ctx, "mer-1"); err == nil || !strings.Contains(err.Error(), "respawn failed") {
		t.Fatalf("resume error = %v", err)
	}
	got := st.sessions["mer-1"]
	if got.IsTerminated || got.Activity.State != domain.ActivityExited || got.Metadata.RuntimeLaunchID != "launch-old" {
		t.Fatalf("failed resume changed session: %+v", got)
	}
	if !reflect.DeepEqual(lcm.cancelled, []string{"mer-1:launch-new"}) {
		t.Fatalf("failed launch cleanup = %v, want waiting hooks released", lcm.cancelled)
	}
}

func TestResumeAgent_RefusesTUIWhoseLaunchedAgentIsStillAlive(t *testing.T) {
	t.Parallel()

	baseRuntime := &fakeRuntime{aliveByHandle: map[string]bool{"tmux-mer-1": true}}
	runtime := &fakeRestartRuntime{fakeRuntime: baseRuntime}
	agent := supervisedLaunchAgent{launchArgvAgent{argv: []string{"claude", "--resume", "side-run"}}}
	m, st, _ := newExitedResumeManager(t, runtime, agent)
	// A side `claude -p` in the worktree reported SessionEnd under the current
	// launch, but the exact agent Tallpine launched is still running (#6454).
	delete(baseRuntime.exitedLaunches, "launch-old")
	before := st.sessions["mer-1"]

	if _, err := m.ResumeAgentWithMode(ctx, "mer-1"); !errors.Is(err, ErrAgentNotExited) {
		t.Fatalf("resume error = %v, want ErrAgentNotExited", err)
	}
	if runtime.restarted != 0 || baseRuntime.created != 0 || baseRuntime.destroyed != 0 {
		t.Fatalf("resume replaced a live agent: restarted=%d created=%d destroyed=%d",
			runtime.restarted, baseRuntime.created, baseRuntime.destroyed)
	}
	got := st.sessions["mer-1"]
	if got.Activity.State != domain.ActivityIdle {
		t.Fatalf("refused resume activity = %v, want %v", got.Activity.State, domain.ActivityIdle)
	}
	want := before
	want.Activity = got.Activity
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("refused resume mutated session beyond activity reconciliation: got %+v, want %+v", got, want)
	}
}

func TestResumeAgent_ReleasesInputGateAfterInterfaceTransitionRejection(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		activeErr  error
		transition domain.SessionInterfaceTransition
		wantError  string
	}{
		{
			name:      "transition lookup error",
			activeErr: errors.New("transition store unavailable"),
			wantError: "transition store unavailable",
		},
		{
			name: "active transition",
			transition: domain.SessionInterfaceTransition{
				ID: "transition-1", SessionID: "mer-1", Phase: domain.SessionInterfaceTransitionDraining,
			},
			wantError: ErrInterfaceTransitionInProgress.Error(),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			runtime := &fakeRuntime{aliveByHandle: map[string]bool{"tmux-mer-1": true}}
			agent := supervisedLaunchAgent{launchArgvAgent{argv: []string{"codex", "resume", "agent-x"}}}
			manager, store, _ := newExitedResumeManager(t, runtime, agent)
			transitionStore := newTransitionStore()
			transitionStore.projects = store.projects
			transitionStore.sessions = store.sessions
			transitionStore.activeErr = tt.activeErr
			if tt.transition.ID != "" {
				transitionStore.transitions[tt.transition.ID] = tt.transition
			}
			manager.store = transitionStore

			if _, err := manager.ResumeAgentWithMode(ctx, "mer-1"); err == nil || !strings.Contains(err.Error(), tt.wantError) {
				t.Fatalf("ResumeAgentWithMode error = %v, want %q", err, tt.wantError)
			}
			if manager.SessionMutationInProgress("mer-1") {
				t.Fatal("interface-transition rejection left input admission closed")
			}
		})
	}
}
