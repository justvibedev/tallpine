package sessionmanager

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"tallpine.eu/tallpine/backend/internal/adapters/workspace/scratch"
	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
)

func TestSpawn_RejectsMissingRoleHarness(t *testing.T) {
	t.Parallel()

	st := newFakeStore()
	st.projects["mer"] = domain.ProjectRecord{ID: "mer"}
	m := New(Deps{
		Runtime: &fakeRuntime{}, Agents: fakeAgents{}, Workspace: &fakeWorkspace{}, Store: st,
		Messenger: &fakeMessenger{}, Lifecycle: &fakeLCM{store: st},
		LookPath: func(string) (string, error) { return "/bin/true", nil },
	})

	if _, _, _, err := m.Spawn(ctx, ports.SpawnConfig{ProjectID: "mer", Kind: domain.KindWorker}); !errors.Is(err, ErrMissingHarness) {
		t.Fatalf("worker err = %v, want ErrMissingHarness", err)
	}
	if len(st.sessions) != 0 {
		t.Fatalf("missing worker harness must not create a session row, got %d", len(st.sessions))
	}
	if _, _, _, err := m.Spawn(ctx, ports.SpawnConfig{ProjectID: "mer", Kind: domain.KindOrchestrator}); errors.Is(err, ErrMissingHarness) {
		// B239: an orchestrator with no configured agent uses the daemon default.
		t.Fatalf("orchestrator err = %v, want the default-harness fallback", err)
	}
}

// TestSpawn_RejectsMissingAgentBinary covers Bug 6: when the agent adapter
// returns an argv whose binary is not on PATH, Manager.Spawn must abort BEFORE
// runtime.Create rather than launching into an empty tmux pane that the
// reaper later mistakes for a live session.
func TestSpawn_RejectsMissingAgentBinary(t *testing.T) {
	t.Parallel()

	st := newFakeStore()
	st.projects["mer"] = domain.ProjectRecord{ID: "mer", Config: testRoleAgents()}
	rt := &fakeRuntime{}
	ws := &fakeWorkspace{}
	dataDir := t.TempDir()
	notFound := func(name string) (string, error) {
		if name == "tmux" {
			return "/bin/tmux", nil
		}
		return "", fmt.Errorf("exec: %q: not found", name)
	}
	m := New(Deps{Runtime: rt, Agents: fakeAgents{}, Workspace: ws, Store: st, Messenger: &fakeMessenger{}, Lifecycle: &fakeLCM{store: st}, DataDir: dataDir, LookPath: notFound})

	_, _, _, err := m.Spawn(ctx, ports.SpawnConfig{ProjectID: "mer", Kind: domain.KindWorker})
	if !errors.Is(err, ports.ErrAgentBinaryNotFound) {
		t.Fatalf("err = %v, want ports.ErrAgentBinaryNotFound", err)
	}
	if rt.created != 0 {
		t.Fatal("runtime.Create must NOT run when the agent binary is missing")
	}
	if ws.destroyed != 1 {
		t.Fatal("workspace must be torn down when the pre-launch binary check fails")
	}
	if rec, present := st.sessions["mer-1"]; present {
		t.Fatalf("seed row must be deleted before a runtime handle is live, got %+v", rec)
	}
	requireNoPromptDir(t, dataDir, "mer-1")
}

func TestSpawn_MissingBinaryPreservesNonEmptyScratchWorkspaceForRetry(t *testing.T) {
	t.Parallel()

	st := newFakeStore()
	st.projects["scratch"] = domain.ProjectRecord{
		ID:     "scratch",
		Kind:   domain.ProjectKindScratch,
		Config: testRoleAgents(),
	}
	store := &maxSessionNumStore{fakeStore: st}
	workspace, err := scratch.New(scratch.Options{ManagedRoot: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	notFound := func(name string) (string, error) {
		if name == "tmux" {
			return "/bin/tmux", nil
		}
		return "", fmt.Errorf("exec: %q: not found", name)
	}
	m := New(Deps{
		Runtime:   &fakeRuntime{},
		Agents:    singleAgent{agent: &scratchHookAgent{}},
		Workspace: workspace,
		Store:     store,
		Messenger: &fakeMessenger{},
		Lifecycle: &fakeLCM{store: st},
		DataDir:   t.TempDir(),
		LookPath:  notFound,
	})

	_, _, _, err = m.Spawn(ctx, ports.SpawnConfig{ProjectID: "scratch", Kind: domain.KindOrchestrator})
	if !errors.Is(err, ports.ErrAgentBinaryNotFound) {
		t.Fatalf("first spawn err = %v, want ErrAgentBinaryNotFound", err)
	}
	failed, ok := st.sessions["scratch-1"]
	if !ok {
		t.Fatal("failed scratch spawn row was deleted")
	}
	if !failed.IsTerminated {
		t.Fatal("failed scratch spawn row must be terminated")
	}
	if failed.Metadata.WorkspacePath == "" {
		t.Fatal("failed scratch spawn must retain its preserved workspace path")
	}
	if _, err := os.Stat(filepath.Join(failed.Metadata.WorkspacePath, ".claude", "settings.local.json")); err != nil {
		t.Fatalf("preserved hook file: %v", err)
	}

	_, _, _, err = m.Spawn(ctx, ports.SpawnConfig{ProjectID: "scratch", Kind: domain.KindOrchestrator})
	if !errors.Is(err, ports.ErrAgentBinaryNotFound) {
		t.Fatalf("retry err = %v, want ErrAgentBinaryNotFound", err)
	}
	if errors.Is(err, ports.ErrWorkspaceDirty) {
		t.Fatalf("retry reused preserved workspace: %v", err)
	}
	if _, ok := st.sessions["scratch-2"]; !ok {
		t.Fatal("retry did not allocate a fresh scratch session")
	}
}

func TestSpawn_EarlyFailurePreservesNonEmptyScratchWorkspace(t *testing.T) {
	t.Parallel()

	st := newFakeStore()
	config := testRoleAgents()
	config.Symlinks = []string{"../invalid"}
	st.projects["scratch"] = domain.ProjectRecord{
		ID:     "scratch",
		Kind:   domain.ProjectKindScratch,
		Config: config,
	}
	store := &maxSessionNumStore{fakeStore: st}
	baseWorkspace, err := scratch.New(scratch.Options{ManagedRoot: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	workspace := &nonEmptyWorkspace{Workspace: baseWorkspace}
	m := New(Deps{
		Runtime:   &fakeRuntime{},
		Agents:    fakeAgents{},
		Workspace: workspace,
		Store:     store,
		Messenger: &fakeMessenger{},
		Lifecycle: &fakeLCM{store: st},
		DataDir:   t.TempDir(),
	})

	_, _, _, err = m.Spawn(ctx, ports.SpawnConfig{ProjectID: "scratch", Kind: domain.KindOrchestrator})
	if err == nil || !strings.Contains(err.Error(), "provision") {
		t.Fatalf("Spawn err = %v, want provisioning failure", err)
	}
	failed, ok := st.sessions["scratch-1"]
	if !ok {
		t.Fatal("failed early scratch spawn row was deleted")
	}
	if !failed.IsTerminated {
		t.Fatal("failed early scratch spawn row must be terminated")
	}
	if failed.Metadata.WorkspacePath == "" {
		t.Fatal("failed early scratch spawn must retain its preserved workspace path")
	}
	if _, err := os.Stat(filepath.Join(failed.Metadata.WorkspacePath, "provisioned.txt")); err != nil {
		t.Fatalf("preserved workspace file: %v", err)
	}
}

func TestSpawn_ValidatesBinaryAfterEnvPrefix(t *testing.T) {
	t.Parallel()

	st := newFakeStore()
	st.projects["mer"] = domain.ProjectRecord{ID: "mer", Config: testRoleAgents()}
	rt := &fakeRuntime{}
	ws := &fakeWorkspace{}
	lookedUp := []string{}
	lookPath := func(name string) (string, error) {
		lookedUp = append(lookedUp, name)
		switch name {
		case "tmux":
			return "/bin/tmux", nil
		case "opencode":
			return "/usr/local/bin/opencode", nil
		default:
			return "", fmt.Errorf("exec: %q: not found", name)
		}
	}
	agent := launchArgvAgent{argv: []string{"env", "OPENCODE_CONFIG=/tmp/tallpine/opencode.json", "opencode", "--agent", "tallpine-mer-1"}}
	m := New(Deps{Runtime: rt, Agents: singleAgent{agent: agent}, Workspace: ws, Store: st, Messenger: &fakeMessenger{}, Lifecycle: &fakeLCM{store: st}, LookPath: lookPath})

	if _, _, _, err := m.Spawn(ctx, ports.SpawnConfig{ProjectID: "mer", Kind: domain.KindWorker}); err != nil {
		t.Fatalf("Spawn: %v", err)
	}
	wantLookups := []string{"opencode"}
	if runtime.GOOS == "darwin" {
		wantLookups = []string{"tmux", "opencode"}
	}
	if !reflect.DeepEqual(lookedUp, wantLookups) {
		t.Fatalf("lookups = %#v, want %#v", lookedUp, wantLookups)
	}
	if rt.created != 1 {
		t.Fatalf("runtime.Create calls = %d, want 1", rt.created)
	}
	if !reflect.DeepEqual(rt.lastCfg.Argv, agent.argv) {
		t.Fatalf("runtime argv = %#v, want original argv %#v", rt.lastCfg.Argv, agent.argv)
	}
}

func TestSpawn_RejectsMissingBinaryAfterEnvPrefix(t *testing.T) {
	t.Parallel()

	st := newFakeStore()
	st.projects["mer"] = domain.ProjectRecord{ID: "mer", Config: testRoleAgents()}
	rt := &fakeRuntime{}
	ws := &fakeWorkspace{}
	lookedUp := []string{}
	lookPath := func(name string) (string, error) {
		lookedUp = append(lookedUp, name)
		if name == "tmux" {
			return "/bin/tmux", nil
		}
		return "", fmt.Errorf("exec: %q: not found", name)
	}
	agent := launchArgvAgent{argv: []string{"env", "OPENCODE_CONFIG=/tmp/tallpine/opencode.json", "opencode", "--agent", "tallpine-mer-1"}}
	m := New(Deps{Runtime: rt, Agents: singleAgent{agent: agent}, Workspace: ws, Store: st, Messenger: &fakeMessenger{}, Lifecycle: &fakeLCM{store: st}, LookPath: lookPath})

	_, _, _, err := m.Spawn(ctx, ports.SpawnConfig{ProjectID: "mer", Kind: domain.KindWorker})
	if !errors.Is(err, ports.ErrAgentBinaryNotFound) {
		t.Fatalf("err = %v, want ports.ErrAgentBinaryNotFound", err)
	}
	wantLookups := []string{"opencode"}
	if runtime.GOOS == "darwin" {
		wantLookups = []string{"tmux", "opencode"}
	}
	if !reflect.DeepEqual(lookedUp, wantLookups) {
		t.Fatalf("lookups = %#v, want %#v", lookedUp, wantLookups)
	}
	if rt.created != 0 {
		t.Fatal("runtime.Create must NOT run when the env-prefixed agent binary is missing")
	}
	if ws.destroyed != 1 {
		t.Fatal("workspace must be torn down when the pre-launch binary check fails")
	}
	if rec, present := st.sessions["mer-1"]; present {
		t.Fatalf("seed row must be deleted before a runtime handle is live, got %+v", rec)
	}
}

func TestSpawn_RejectsEnvPrefixWithoutBinary(t *testing.T) {
	t.Parallel()

	st := newFakeStore()
	st.projects["mer"] = domain.ProjectRecord{ID: "mer", Config: testRoleAgents()}
	rt := &fakeRuntime{}
	ws := &fakeWorkspace{}
	agent := launchArgvAgent{argv: []string{"env", "OPENCODE_CONFIG=/tmp/tallpine/opencode.json"}}
	m := New(Deps{
		Runtime: rt, Agents: singleAgent{agent: agent}, Workspace: ws, Store: st,
		Messenger: &fakeMessenger{}, Lifecycle: &fakeLCM{store: st},
		LookPath: func(name string) (string, error) {
			if name == "tmux" {
				return "/bin/tmux", nil
			}
			return "/bin/" + name, nil
		},
	})

	_, _, _, err := m.Spawn(ctx, ports.SpawnConfig{ProjectID: "mer", Kind: domain.KindWorker})
	if !errors.Is(err, ports.ErrAgentBinaryNotFound) {
		t.Fatalf("err = %v, want ports.ErrAgentBinaryNotFound", err)
	}
	if rt.created != 0 {
		t.Fatal("runtime.Create must NOT run when env-prefixed argv has no binary")
	}
	if ws.destroyed != 1 {
		t.Fatal("workspace must be torn down when env-prefixed argv has no binary")
	}
}

func TestSpawn_RejectsMissingTmuxBeforeSessionRow(t *testing.T) {
	if runtime.GOOS == "windows" || runtime.GOOS == "linux" {
		t.Skip("Windows and Linux use native PTY host, not tmux")
	}
	t.Setenv("TALLPINE_TMUX_BINARY", "")
	st := newFakeStore()
	st.projects["mer"] = domain.ProjectRecord{ID: "mer", Config: testRoleAgents()}
	rt := &fakeRuntime{}
	ws := &fakeWorkspace{}
	lookPath := func(name string) (string, error) {
		if name == "tmux" {
			return "", fmt.Errorf("exec: %q: not found", name)
		}
		return "/bin/true", nil
	}
	m := New(Deps{Runtime: rt, Agents: fakeAgents{}, Workspace: ws, Store: st, Messenger: &fakeMessenger{}, Lifecycle: &fakeLCM{store: st}, LookPath: lookPath})

	_, _, _, err := m.Spawn(ctx, ports.SpawnConfig{ProjectID: "mer", Kind: domain.KindWorker})
	if !errors.Is(err, ports.ErrRuntimePrerequisite) || !strings.Contains(err.Error(), "tmux required") {
		t.Fatalf("err = %v, want missing tmux prerequisite", err)
	}
	if len(st.sessions) != 0 {
		t.Fatalf("no session row should be created before runtime prerequisites pass, got %d", len(st.sessions))
	}
	if ws.lastCfg.SessionID != "" || ws.destroyed != 0 {
		t.Fatal("workspace must not be created when tmux is missing")
	}
	if rt.created != 0 {
		t.Fatal("runtime must not be created when tmux is missing")
	}
}

func TestValidateRuntimePrerequisites_AllowsConfiguredBundledTmux(t *testing.T) {
	if runtime.GOOS == "windows" || runtime.GOOS == "linux" {
		t.Skip("Windows and Linux use native PTY host, not tmux")
	}
	bundled := filepath.Join(t.TempDir(), "resources", "tmux", "bin", "tmux")
	t.Setenv("TALLPINE_TMUX_BINARY", bundled)
	m := &Manager{
		executable: func() (string, error) { return "", errors.New("unexpected executable lookup") },
		lookPath: func(name string) (string, error) {
			if name == bundled {
				return bundled, nil
			}
			return "", fmt.Errorf("exec: %q: not found", name)
		},
	}
	if err := m.validateRuntimePrerequisites(); err != nil {
		t.Fatalf("validateRuntimePrerequisites() = %v, want configured bundled tmux accepted", err)
	}
}

func TestSpawn_RejectsUnknownHarness(t *testing.T) {
	t.Parallel()

	st := newFakeStore()
	rt := &fakeRuntime{}
	ws := &fakeWorkspace{}
	m := New(Deps{Runtime: rt, Agents: missingAgents{}, Workspace: ws, Store: st, Messenger: &fakeMessenger{}, Lifecycle: &fakeLCM{store: st}, LookPath: func(string) (string, error) { return "/bin/true", nil }})

	_, _, _, err := m.Spawn(ctx, ports.SpawnConfig{ProjectID: "mer", Kind: domain.KindWorker, Harness: "bogus"})
	if !errors.Is(err, ErrUnknownHarness) {
		t.Fatalf("err = %v, want ErrUnknownHarness", err)
	}
	// The harness is rejected before any durable state is created — no seed row,
	// no worktree — so an unknown harness never leaves an orphan behind.
	if len(st.sessions) != 0 {
		t.Fatalf("no session row should be created, got %d", len(st.sessions))
	}
	if ws.lastCfg.SessionID != "" || ws.destroyed != 0 {
		t.Fatal("workspace must not be created for an unknown harness")
	}
	if rt.created != 0 {
		t.Fatal("runtime must not be created for an unknown harness")
	}
}

func TestSpawn_RejectsUnsupportedClaudeTUIEffortBeforeSessionRow(t *testing.T) {
	t.Parallel()

	m, st, rt, ws := newManager()
	m.SetModelCatalog(tuningCatalog{catalog: ports.AgentModelCatalog{Models: []ports.AgentModelInfo{
		{ID: "sonnet", IsDefault: true, Efforts: []string{"low", "high"}},
	}}})

	_, _, _, err := m.Spawn(ctx, ports.SpawnConfig{
		ProjectID:     "mer",
		Kind:          domain.KindWorker,
		Harness:       domain.HarnessClaudeCode,
		RequestedMode: domain.SessionModeTUI,
		AgentConfig: ports.AgentConfig{
			Model: "sonnet", Effort: "max",
		},
		EffortOverride: true,
	})
	if !errors.Is(err, ports.ErrUnsupportedEffort) {
		t.Fatalf("err = %v, want ErrUnsupportedEffort", err)
	}
	if len(st.sessions) != 0 {
		t.Fatalf("no session row should be created, got %d", len(st.sessions))
	}
	if ws.lastCfg.SessionID != "" || ws.destroyed != 0 {
		t.Fatal("workspace must not be created for an unsupported Claude effort")
	}
	if rt.created != 0 {
		t.Fatal("runtime must not be created for an unsupported Claude effort")
	}
}

func TestSpawn_RejectsExplicitEffortForUnsupportedHarnessBeforeSessionRow(t *testing.T) {
	t.Parallel()

	m, st, rt, ws := newManager()
	m.SetModelCatalog(tuningCatalog{catalog: ports.AgentModelCatalog{Models: []ports.AgentModelInfo{
		{ID: "gemini-2.5-pro", IsDefault: true, Efforts: []string{"low", "high"}},
	}}})

	// TUI is the default session mode: an explicit --effort for a harness that
	// cannot honor it must fail before any durable state exists, not ride
	// along unused while the CLI reports success.
	_, _, _, err := m.Spawn(ctx, ports.SpawnConfig{
		ProjectID:     "mer",
		Kind:          domain.KindWorker,
		Harness:       domain.AgentHarness("droid"),
		RequestedMode: domain.SessionModeTUI,
		AgentConfig: ports.AgentConfig{
			Model: "gemini-2.5-pro", Effort: "high",
		},
		EffortOverride: true,
	})
	if !errors.Is(err, ports.ErrUnsupportedEffort) {
		t.Fatalf("err = %v, want ErrUnsupportedEffort", err)
	}
	if len(st.sessions) != 0 {
		t.Fatalf("no session row should be created, got %d", len(st.sessions))
	}
	if ws.lastCfg.SessionID != "" || ws.destroyed != 0 {
		t.Fatal("workspace must not be created for an unsupported harness effort")
	}
	if rt.created != 0 {
		t.Fatal("runtime must not be created for an unsupported harness effort")
	}
}

func TestSpawn_RejectsFreshClaudeAuthInWorkspaceLaunchContext(t *testing.T) {
	t.Parallel()

	m, st, rt, ws := newManager()
	project := st.projects["mer"]
	project.Config.Env = map[string]string{"CLAUDE_CODE_USE_BEDROCK": "1", "AWS_PROFILE": "project-profile"}
	st.projects["mer"] = project
	agent := &launchAuthAgent{recordingAgent: &recordingAgent{}, status: ports.AgentAuthStatusUnauthorized}
	m.agents = singleAgent{agent: agent}

	_, _, _, err := m.Spawn(ctx, ports.SpawnConfig{
		ProjectID: "mer", Kind: domain.KindWorker, Harness: domain.HarnessClaudeCode,
		RequestedMode: domain.SessionModeTUI,
	})
	if !errors.Is(err, ports.ErrAgentAuthRequired) {
		t.Fatalf("err = %v, want ErrAgentAuthRequired", err)
	}
	if agent.workingDir != "/ws/mer-1" {
		t.Fatalf("auth cwd = %q, want session workspace", agent.workingDir)
	}
	if agent.env["CLAUDE_CODE_USE_BEDROCK"] != "1" || agent.env["AWS_PROFILE"] != "project-profile" {
		t.Fatalf("auth env = %#v, want merged project launch environment", agent.env)
	}
	if rt.created != 0 {
		t.Fatal("runtime was created after a rejected fresh credential")
	}
	if len(st.sessions) != 0 || ws.destroyed != 1 {
		t.Fatalf("rejected launch cleanup: sessions=%d destroyed=%d, want 0/1", len(st.sessions), ws.destroyed)
	}
}

// PreLaunch prepares the provider config the launched process will read, so
// it gets the same launch environment (for example a project
// CLAUDE_CONFIG_DIR) the runtime starts the agent with.
func TestSpawn_PreLaunchReceivesTheLaunchEnvironment(t *testing.T) {
	t.Parallel()

	m, st, _, _ := newManager()
	project := st.projects["mer"]
	project.Config.Env = map[string]string{"CLAUDE_CONFIG_DIR": "/profiles/work"}
	st.projects["mer"] = project
	agent := &preLaunchRecordingAgent{recordingAgent: &recordingAgent{}}
	m.agents = singleAgent{agent: agent}

	if _, _, _, err := m.Spawn(ctx, ports.SpawnConfig{
		ProjectID: "mer", Kind: domain.KindWorker, Harness: domain.HarnessClaudeCode,
		RequestedMode: domain.SessionModeTUI,
	}); err != nil {
		t.Fatalf("Spawn: %v", err)
	}
	if agent.preLaunch.WorkspacePath != "/ws/mer-1" || agent.preLaunch.Env["CLAUDE_CONFIG_DIR"] != "/profiles/work" ||
		agent.preLaunch.Env[EnvSessionID] != "mer-1" {
		t.Fatalf("PreLaunch config = %#v, want the session workspace and launch environment", agent.preLaunch)
	}
}
