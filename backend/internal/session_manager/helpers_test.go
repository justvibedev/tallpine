package sessionmanager

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
)

var ctx = context.Background()

func newManager() (*Manager, *fakeStore, *fakeRuntime, *fakeWorkspace) {
	st := newFakeStore()
	st.projects["mer"] = domain.ProjectRecord{ID: "mer", Config: testRoleAgents()}
	rt := &fakeRuntime{}
	ws := &fakeWorkspace{}
	// Stub lookPath so the pre-launch agent-binary check passes; the fakeAgent
	// returns argv ["launch"] which is not a real binary on PATH.
	lookPath := func(string) (string, error) { return "/bin/true", nil }
	m := New(Deps{Runtime: rt, Agents: fakeAgents{}, Workspace: ws, Store: st, Messenger: &fakeMessenger{}, Lifecycle: &fakeLCM{store: st}, LookPath: lookPath})
	return m, st, rt, ws
}

func newManagerGitRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	runManagerGit(t, dir, "init")
	runManagerGit(t, dir, "config", "user.email", "tallpine@example.com")
	runManagerGit(t, dir, "config", "user.name", "Tallpine Tests")
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("hello\n"), 0o644); err != nil {
		t.Fatalf("write README: %v", err)
	}
	runManagerGit(t, dir, "add", ".")
	runManagerGit(t, dir, "commit", "-m", "initial")
	runManagerGit(t, dir, "branch", "-M", "main")
	return dir
}

func runManagerGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git -C %s %s: %v\n%s", dir, strings.Join(args, " "), err, out)
	}
	return string(out)
}

func seedTerminal(st *fakeStore, id domain.SessionID, meta domain.SessionMetadata) {
	st.sessions[id] = domain.SessionRecord{ID: id, ProjectID: "mer", Metadata: meta, IsTerminated: true, Activity: domain.Activity{State: domain.ActivityExited}}
}
func mkLive(id domain.SessionID) domain.SessionRecord {
	return domain.SessionRecord{ID: id, ProjectID: "mer", Metadata: domain.SessionMetadata{WorkspacePath: "/ws/" + string(id), RuntimeHandleID: "h1"}, Activity: domain.Activity{State: domain.ActivityActive}}
}

type rejectingHarnessUseGate struct {
	harness domain.AgentHarness
}

func (g *rejectingHarnessUseGate) TryBeginHarnessUse(harness domain.AgentHarness) (func(), bool) {
	g.harness = harness
	return nil, false
}

func newExitedResumeManager(t *testing.T, runtime runtimeController, agent ports.Agent) (*Manager, *fakeStore, *fakeWorkspace) {
	t.Helper()
	st := newFakeStore()
	st.projects["mer"] = domain.ProjectRecord{ID: "mer", Config: testRoleAgents()}
	st.sessions["mer-1"] = domain.SessionRecord{
		ID:        "mer-1",
		ProjectID: "mer",
		Kind:      domain.KindWorker,
		Harness:   domain.HarnessCodex,
		Activity:  domain.Activity{State: domain.ActivityExited},
		Metadata: domain.SessionMetadata{
			WorkspacePath:   "/ws/mer-1",
			Branch:          "tp/mer-1",
			RuntimeHandleID: "tmux-mer-1",
			RuntimeLaunchID: "launch-old",
			AgentSessionID:  "agent-x",
			Prompt:          "continue the task",
		},
	}
	ws := &fakeWorkspace{}
	m := New(Deps{
		Runtime: runtime, Agents: singleAgent{agent: agent}, Workspace: ws, Store: st,
		Messenger: &fakeMessenger{}, Lifecycle: &fakeLCM{store: st},
		DataDir:     t.TempDir(),
		LookPath:    func(string) (string, error) { return "/bin/true", nil },
		Executable:  func() (string, error) { return "/opt/tallpine", nil },
		NewLaunchID: func() string { return "launch-new" },
	})
	// The exited fixture's pane may survive, but its launched agent has exited.
	if fake, ok := runtime.(interface{ base() *fakeRuntime }); ok {
		if fake.base().exitedLaunches == nil {
			fake.base().exitedLaunches = map[string]bool{}
		}
		fake.base().exitedLaunches["launch-old"] = true
	}
	return m, st, ws
}

// pathPinManager builds a manager whose Executable dep is stubbed, plus a
// buffer capturing its log output, for the hook PATH pin tests.
func pathPinManager(executable func() (string, error)) (*Manager, *fakeStore, *fakeRuntime, *bytes.Buffer) {
	st := newFakeStore()
	st.projects["mer"] = domain.ProjectRecord{ID: "mer", Config: testRoleAgents()}
	rt := &fakeRuntime{}
	logBuf := &bytes.Buffer{}
	lookPath := func(string) (string, error) { return "/bin/true", nil }
	m := New(Deps{
		Runtime: rt, Agents: fakeAgents{}, Workspace: &fakeWorkspace{}, Store: st,
		Messenger: &fakeMessenger{}, Lifecycle: &fakeLCM{store: st},
		LookPath: lookPath, Executable: executable,
		Logger: slog.New(slog.NewTextHandler(logBuf, nil)),
	})
	return m, st, rt, logBuf
}

// newSendTestManager builds a Manager wired for Send confirmation tests with
// fast (millisecond) confirmation timings so no test waits real seconds. The
// returned messenger records every Send; the store is mutable so a test can
// flip Activity.State between polls.
func newSendTestManager(t *testing.T, agent ports.Agent, messenger ports.AgentMessenger, st *fakeStore) *Manager {
	t.Helper()
	rt := &fakeRuntime{}
	ws := &fakeWorkspace{}
	lcm := &fakeLCM{store: st}
	lookPath := func(string) (string, error) { return "/bin/true", nil }
	m := New(Deps{
		Runtime: rt, Agents: singleAgent{agent}, Workspace: ws, Store: st,
		Messenger: messenger, Lifecycle: lcm, LookPath: lookPath,
	})
	// Shrink the confirmation budget so the loop runs in milliseconds, not
	// seconds. m.sendConfirm is unexported; tests live in this package.
	m.sendConfirm = sendConfirmConfig{
		pollInterval:    time.Millisecond,
		attemptDeadline: 2 * time.Millisecond,
		maxAttempts:     3,
	}
	return m
}

// pastStartupGate marks a TUI session as having received its first hook
// callback so send-path tests exercise post-startup behavior.
func pastStartupGate(rec domain.SessionRecord) domain.SessionRecord {
	if rec.FirstSignalAt.IsZero() {
		rec.FirstSignalAt = time.Now()
	}
	return rec
}
