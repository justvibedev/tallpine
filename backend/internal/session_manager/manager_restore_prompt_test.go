package sessionmanager

import (
	"bytes"
	"errors"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"

	"tallpine.eu/tallpine/backend/internal/domain"
)

func TestRestore_WorkerKeepsArtifactOutputPrompt(t *testing.T) {
	t.Parallel()

	st := newFakeStore()
	st.projects["mer"] = domain.ProjectRecord{ID: "mer", Config: testRoleAgents()}
	st.sessions["mer-1"] = domain.SessionRecord{
		ID: "mer-1", ProjectID: "mer", Kind: domain.KindWorker, IsTerminated: true,
		RequestedOutput: domain.RequestedOutputArtifact,
		Metadata:        domain.SessionMetadata{WorkspacePath: "/ws/mer-1", Branch: "b", AgentSessionID: "agent-x"},
	}
	agent := &recordingAgent{}
	lookPath := func(string) (string, error) { return "/bin/true", nil }
	m := New(Deps{Runtime: &fakeRuntime{}, Agents: singleAgent{agent: agent}, Workspace: &fakeWorkspace{}, Store: st, Messenger: &fakeMessenger{}, Lifecycle: &fakeLCM{store: st}, DataDir: t.TempDir(), LookPath: lookPath})

	if _, err := m.RestoreWithMode(ctx, "mer-1"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(agent.lastRestore.SystemPrompt, "## Artifact Output") {
		t.Fatalf("restore system prompt missing artifact output section:\n%s", agent.lastRestore.SystemPrompt)
	}
}

// TestRestore_OrchestratorRederivesSystemPrompt: the system prompt is derived,
// not persisted, so a restored orchestrator must get its role instructions
// recomputed and handed to the agent's native resume command.
func TestRestore_OrchestratorRederivesSystemPrompt(t *testing.T) {
	t.Parallel()

	st := newFakeStore()
	cfg := testRoleAgents()
	cfg.OrchestratorRules = "Use workers for implementation."
	st.projects["mer"] = domain.ProjectRecord{ID: "mer", Config: cfg}
	st.sessions["mer-1"] = domain.SessionRecord{
		ID: "mer-1", ProjectID: "mer", Kind: domain.KindOrchestrator, IsTerminated: true,
		Metadata: domain.SessionMetadata{WorkspacePath: "/ws/mer-1", Branch: "b", AgentSessionID: "agent-x"},
	}
	agent := &recordingAgent{}
	dataDir := t.TempDir()
	lookPath := func(string) (string, error) { return "/bin/true", nil }
	m := New(Deps{Runtime: &fakeRuntime{}, Agents: singleAgent{agent: agent}, Workspace: &fakeWorkspace{}, Store: st, Messenger: &fakeMessenger{}, Lifecycle: &fakeLCM{store: st}, DataDir: dataDir, LookPath: lookPath})

	if _, err := m.RestoreWithMode(ctx, "mer-1"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(agent.lastRestore.SystemPrompt, "You are the human-facing orchestrator for project mer") {
		t.Fatalf("restore system prompt missing coordinator role:\n%s", agent.lastRestore.SystemPrompt)
	}
	if !strings.Contains(agent.lastRestore.SystemPrompt, "Use workers for implementation.") {
		t.Fatalf("restore system prompt missing project rules:\n%s", agent.lastRestore.SystemPrompt)
	}
	wantPath := filepath.Join(dataDir, "prompts", "mer-1", "system.md")
	if agent.lastRestore.SystemPromptFile != wantPath {
		t.Fatalf("restore system prompt file = %q, want %q", agent.lastRestore.SystemPromptFile, wantPath)
	}
}

func TestRestore_FallsBackToInlineWhenPromptFileUnavailable(t *testing.T) {
	t.Parallel()

	st := newFakeStore()
	st.sessions["mer-1"] = domain.SessionRecord{
		ID: "mer-1", ProjectID: "mer", Kind: domain.KindOrchestrator, Harness: domain.HarnessClaudeCode, IsTerminated: true,
		Metadata: domain.SessionMetadata{WorkspacePath: "/ws/mer-1", Branch: "b", AgentSessionID: "agent-x"},
	}
	agent := &recordingAgent{}
	dataDir := blockedDataDir(t)
	lookPath := func(string) (string, error) { return "/bin/true", nil }
	m := New(Deps{
		Runtime:   &fakeRuntime{},
		Agents:    singleAgent{agent: agent},
		Workspace: &fakeWorkspace{},
		Store:     st,
		Messenger: &fakeMessenger{},
		Lifecycle: &fakeLCM{store: st},
		DataDir:   dataDir,
		LookPath:  lookPath,
		Logger:    slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)),
	})

	if _, err := m.RestoreWithMode(ctx, "mer-1"); err != nil {
		t.Fatal(err)
	}
	if agent.lastRestore.SystemPrompt == "" {
		t.Fatal("SystemPrompt is empty, want inline prompt fallback")
	}
	if agent.lastRestore.SystemPromptFile != "" {
		t.Fatalf("SystemPromptFile = %q, want empty after write failure", agent.lastRestore.SystemPromptFile)
	}
}

func TestRestore_PromptFileFailureBlocksFileOnlyHarness(t *testing.T) {
	t.Parallel()

	st := newFakeStore()
	st.sessions["mer-1"] = domain.SessionRecord{
		ID: "mer-1", ProjectID: "mer", Kind: domain.KindWorker, Harness: domain.HarnessKiro, IsTerminated: true,
		Metadata: domain.SessionMetadata{WorkspacePath: "/ws/mer-1", Branch: "b", AgentSessionID: "agent-x", Prompt: "do it"},
	}
	agent := &recordingAgent{}
	dataDir := blockedDataDir(t)
	lookPath := func(string) (string, error) { return "/bin/true", nil }
	m := New(Deps{
		Runtime:   &fakeRuntime{},
		Agents:    singleAgent{agent: agent},
		Workspace: &fakeWorkspace{},
		Store:     st,
		Messenger: &fakeMessenger{},
		Lifecycle: &fakeLCM{store: st},
		DataDir:   dataDir,
		LookPath:  lookPath,
	})

	_, err := m.RestoreWithMode(ctx, "mer-1")
	if err == nil {
		t.Fatal("Restore succeeded, want prompt-file error for file-only harness")
	}
	if !strings.Contains(err.Error(), "system prompt file") {
		t.Fatalf("Restore err = %v, want system prompt file error", err)
	}
}

// TestRestore_FallbackLaunchCarriesSystemPrompt: when the agent has no native
// session to resume, the fresh-launch fallback must carry the re-derived
// system prompt alongside the persisted task prompt.
func TestRestore_FallbackLaunchCarriesSystemPrompt(t *testing.T) {
	t.Parallel()

	st := newFakeStore()
	st.sessions["mer-1"] = domain.SessionRecord{
		ID: "mer-1", ProjectID: "mer", Kind: domain.KindOrchestrator, IsTerminated: true,
		Metadata: domain.SessionMetadata{WorkspacePath: "/ws/mer-1", Branch: "b", Prompt: "kick off"},
	}
	agent := &recordingAgent{}
	dataDir := t.TempDir()
	lookPath := func(string) (string, error) { return "/bin/true", nil }
	m := New(Deps{Runtime: &fakeRuntime{}, Agents: singleAgent{agent: agent}, Workspace: &fakeWorkspace{}, Store: st, Messenger: &fakeMessenger{}, Lifecycle: &fakeLCM{store: st}, DataDir: dataDir, LookPath: lookPath})

	if _, err := m.RestoreWithMode(ctx, "mer-1"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(agent.lastLaunch.SystemPrompt, "You are the human-facing orchestrator for project mer") {
		t.Fatalf("fallback launch system prompt missing coordinator role:\n%s", agent.lastLaunch.SystemPrompt)
	}
	wantPath := filepath.Join(dataDir, "prompts", "mer-1", "system.md")
	if agent.lastLaunch.SystemPromptFile != wantPath {
		t.Fatalf("fallback launch system prompt file = %q, want %q", agent.lastLaunch.SystemPromptFile, wantPath)
	}
	if agent.lastLaunch.Prompt != "kick off" {
		t.Fatalf("fallback launch prompt = %q, want persisted task prompt", agent.lastLaunch.Prompt)
	}
}

func TestRestore_FallbackLaunchDeliversPromptAfterStartWhenAgentRequestsIt(t *testing.T) {
	t.Parallel()

	st := newFakeStore()
	st.projects["mer"] = domain.ProjectRecord{ID: "mer", Config: testRoleAgents()}
	st.sessions["mer-1"] = domain.SessionRecord{
		ID: "mer-1", ProjectID: "mer", Kind: domain.KindWorker, IsTerminated: true,
		Metadata: domain.SessionMetadata{WorkspacePath: "/ws/mer-1", Branch: "b", Prompt: "continue the task"},
	}
	rt := &fakeRuntime{}
	msg := &fakeMessenger{}
	recording := &recordingAgent{}
	agent := &composedAfterStartAgent{afterStartAgent: afterStartAgent{recordingAgent: recording}}
	m := New(Deps{
		Runtime:   rt,
		Agents:    singleAgent{agent: agent},
		Workspace: &fakeWorkspace{},
		Store:     st,
		Messenger: msg,
		Lifecycle: &fakeLCM{store: st},
		LookPath:  func(string) (string, error) { return "/bin/true", nil },
	})

	if _, err := m.RestoreWithMode(ctx, "mer-1"); err != nil {
		t.Fatal(err)
	}
	if agent.buildCalls != 1 {
		t.Fatalf("BuildAfterStartPrompt calls = %d, want 1", agent.buildCalls)
	}
	if recording.lastLaunch.Prompt != "" {
		t.Fatalf("fallback launch prompt = %q, want empty for after-start delivery", recording.lastLaunch.Prompt)
	}
	if len(msg.msgs) != 1 || !strings.HasPrefix(msg.msgs[0], "STANDING:\n") ||
		!strings.Contains(msg.msgs[0], "## Tallpine Worker Role") ||
		!strings.HasSuffix(msg.msgs[0], "TASK:\ncontinue the task") {
		t.Fatalf("delivered prompts = %#v, want one combined fallback turn", msg.msgs)
	}
	if rt.created != 1 {
		t.Fatalf("runtime.Create = %d, want 1", rt.created)
	}
}

func TestRestore_NativeAfterStartAgentResumesPassively(t *testing.T) {
	t.Parallel()

	st := newFakeStore()
	st.projects["mer"] = domain.ProjectRecord{ID: "mer", Config: testRoleAgents()}
	st.sessions["mer-1"] = domain.SessionRecord{
		ID: "mer-1", ProjectID: "mer", Kind: domain.KindWorker, IsTerminated: true,
		Metadata: domain.SessionMetadata{
			WorkspacePath: "/ws/mer-1", Branch: "b", AgentSessionID: "native-1", Prompt: "continue the task",
		},
	}
	rt := &fakeRuntime{}
	msg := &fakeMessenger{}
	recording := &recordingAgent{}
	agent := &composedAfterStartAgent{afterStartAgent: afterStartAgent{recordingAgent: recording}}
	m := New(Deps{
		Runtime: rt, Agents: singleAgent{agent: agent}, Workspace: &fakeWorkspace{}, Store: st,
		Messenger: msg, Lifecycle: &fakeLCM{store: st},
		LookPath: func(string) (string, error) { return "/bin/true", nil },
	})

	res, err := m.RestoreWithMode(ctx, "mer-1")
	if err != nil {
		t.Fatal(err)
	}
	if res.Mode != RestoreModeNative {
		t.Fatalf("restore mode = %q, want %q", res.Mode, RestoreModeNative)
	}
	if recording.restoreCalls != 1 || recording.launchCalls != 0 {
		t.Fatalf("adapter calls = restore %d launch %d, want restore 1 launch 0", recording.restoreCalls, recording.launchCalls)
	}
	if agent.buildCalls != 0 {
		t.Fatalf("BuildAfterStartPrompt calls = %d, want 0 for passive native resume", agent.buildCalls)
	}
	if len(msg.msgs) != 0 {
		t.Fatalf("delivered prompts = %#v, want no new user turn for passive native resume", msg.msgs)
	}
}

func TestRestore_CodexWithoutAgentSessionIDFallsBackToSavedPrompt(t *testing.T) {
	t.Parallel()

	st := newFakeStore()
	st.sessions["mer-1"] = domain.SessionRecord{
		ID: "mer-1", ProjectID: "mer", Kind: domain.KindWorker, Harness: domain.HarnessCodex, IsTerminated: true,
		Metadata: domain.SessionMetadata{WorkspacePath: "/ws/mer-1", Branch: "b", Prompt: "continue the task"},
	}
	rt := &fakeRuntime{}
	agent := &recordingAgent{}
	m := New(Deps{
		Runtime:   rt,
		Agents:    singleAgent{agent: agent},
		Workspace: &fakeWorkspace{},
		Store:     st,
		Messenger: &fakeMessenger{},
		Lifecycle: &fakeLCM{store: st},
		LookPath:  func(string) (string, error) { return "/bin/true", nil },
	})

	res, err := m.RestoreWithMode(ctx, "mer-1")
	if err != nil {
		t.Fatalf("Restore err = %v, want fallback launch", err)
	}
	if res.Mode != RestoreModeSavedPrompt {
		t.Fatalf("restore mode = %q, want %q", res.Mode, RestoreModeSavedPrompt)
	}
	if agent.restoreCalls != 1 {
		t.Fatalf("GetRestoreCommand calls = %d, want 1", agent.restoreCalls)
	}
	if agent.launchCalls != 1 {
		t.Fatalf("GetLaunchCommand calls = %d, want 1", agent.launchCalls)
	}
	if agent.lastLaunch.Prompt != "continue the task" {
		t.Fatalf("fallback launch prompt = %q, want saved prompt", agent.lastLaunch.Prompt)
	}
	if rt.created != 1 {
		t.Fatalf("runtime.Create = %d, want 1", rt.created)
	}
	if st.sessions["mer-1"].IsTerminated {
		t.Fatal("session must be live after fallback launch")
	}
}

func TestRestore_ClaudeCodeWithoutRestoreCommandFallsBackToSavedPrompt(t *testing.T) {
	t.Parallel()

	st := newFakeStore()
	st.sessions["mer-1"] = domain.SessionRecord{
		ID: "mer-1", ProjectID: "mer", Kind: domain.KindWorker, Harness: domain.HarnessClaudeCode, IsTerminated: true,
		Metadata: domain.SessionMetadata{WorkspacePath: "/ws/mer-1", Branch: "b", Prompt: "continue the task"},
	}
	rt := &fakeRuntime{}
	agent := &recordingAgent{}
	m := New(Deps{
		Runtime:   rt,
		Agents:    singleAgent{agent: agent},
		Workspace: &fakeWorkspace{},
		Store:     st,
		Messenger: &fakeMessenger{},
		Lifecycle: &fakeLCM{store: st},
		LookPath:  func(string) (string, error) { return "/bin/true", nil },
	})

	if _, err := m.RestoreWithMode(ctx, "mer-1"); err != nil {
		t.Fatalf("Restore err = %v, want fallback launch", err)
	}
	if agent.restoreCalls != 1 {
		t.Fatalf("GetRestoreCommand calls = %d, want 1", agent.restoreCalls)
	}
	if agent.launchCalls != 1 {
		t.Fatalf("GetLaunchCommand calls = %d, want 1", agent.launchCalls)
	}
	if agent.lastLaunch.Prompt != "continue the task" {
		t.Fatalf("fallback launch prompt = %q, want saved prompt", agent.lastLaunch.Prompt)
	}
	if rt.created != 1 {
		t.Fatalf("runtime.Create = %d, want 1", rt.created)
	}
	if st.sessions["mer-1"].IsTerminated {
		t.Fatal("session must be live after fallback launch")
	}
}

// TestRestore_PromptlessOrchestratorResumesViaAdapter locks the orchestrator
// fix: a promptless session with no captured agentSessionId is still restorable
// when the adapter can resume it (Claude pins a deterministic --session-id).
// Before the fix the metadata-only guard rejected it with ErrNotResumable, so
// every boot abandoned the orchestrator and spawned a fresh one.
func TestRestore_PromptlessOrchestratorResumesViaAdapter(t *testing.T) {
	t.Parallel()

	st := newFakeStore()
	st.sessions["mer-1"] = domain.SessionRecord{
		ID: "mer-1", ProjectID: "mer", Kind: domain.KindOrchestrator, IsTerminated: true,
		// No AgentSessionID, no Prompt: exactly how orchestrators are persisted.
		Metadata: domain.SessionMetadata{WorkspacePath: "/ws/mer-1", Branch: "tp/mer-orchestrator"},
		Activity: domain.Activity{State: domain.ActivityExited},
	}
	rt := &fakeRuntime{}
	lookPath := func(string) (string, error) { return "/bin/true", nil }
	m := New(Deps{Runtime: rt, Agents: singleAgent{agent: alwaysResumeAgent{}}, Workspace: &fakeWorkspace{}, Store: st, Messenger: &fakeMessenger{}, Lifecycle: &fakeLCM{store: st}, LookPath: lookPath})

	if _, err := m.RestoreWithMode(ctx, "mer-1"); err != nil {
		t.Fatalf("promptless orchestrator must restore via adapter resume, got err = %v", err)
	}
	if rt.created != 1 {
		t.Fatalf("runtime.Create = %d, want 1 (resumed)", rt.created)
	}
	if st.sessions["mer-1"].IsTerminated {
		t.Error("orchestrator must be live after restore")
	}
}

// TestRestore_PromptlessUnresumableRelaunchesFresh covers the genuine-reboot
// case: a promptless session whose adapter cannot resume (no native session id,
// no captured AgentSessionID) must be relaunched fresh via GetLaunchCommand
// in the SAME id. The orchestrator is the canonical example: after a reboot
// where tmux is truly gone, RestoreAll must recover it in place rather than
// abandon it and mint a new one (which caused the id-increment bug).
func TestRestore_PromptlessUnresumableRelaunchesFresh(t *testing.T) {
	t.Parallel()

	st := newFakeStore()
	st.sessions["mer-1"] = domain.SessionRecord{
		ID: "mer-1", ProjectID: "mer", Kind: domain.KindOrchestrator, IsTerminated: true,
		// No AgentSessionID, no Prompt: exactly how an orchestrator is persisted.
		Metadata: domain.SessionMetadata{WorkspacePath: "/ws/mer-1", Branch: "tp/mer-orchestrator"},
		Activity: domain.Activity{State: domain.ActivityExited},
	}
	rt := &fakeRuntime{}
	lookPath := func(string) (string, error) { return "/bin/true", nil }
	// fakeAgents resolves to fakeAgent, whose GetRestoreCommand returns ok=false
	// without an agentSessionId, and GetLaunchCommand returns a valid argv.
	m := New(Deps{Runtime: rt, Agents: fakeAgents{}, Workspace: &fakeWorkspace{}, Store: st, Messenger: &fakeMessenger{}, Lifecycle: &fakeLCM{store: st}, LookPath: lookPath})

	if _, err := m.RestoreWithMode(ctx, "mer-1"); err != nil {
		t.Fatalf("promptless unresumable session must relaunch fresh, got err = %v", err)
	}
	if rt.created != 1 {
		t.Fatalf("runtime.Create = %d, want 1 (fresh launch)", rt.created)
	}
	if st.sessions["mer-1"].IsTerminated {
		t.Error("session must be live after fresh relaunch")
	}
}

// TestRestore_PromptlessWorkerNotResumable is the RED test for the promptless-worker
// fix: a KindWorker session with no prompt and no captured AgentSessionID (so the
// adapter returns ok=false) must NOT be blank-relaunched. The session had no task
// to replay and no native id to resume from, so relaunching fresh would silently
// drop its work. Restore must return ErrNotResumable and leave the session terminated
// (runtime.Create must NOT be called).
func TestRestore_PromptlessWorkerNotResumable(t *testing.T) {
	t.Parallel()

	st := newFakeStore()
	st.sessions["mer-1"] = domain.SessionRecord{
		ID: "mer-1", ProjectID: "mer", Kind: domain.KindWorker, IsTerminated: true,
		// No AgentSessionID, no Prompt: promptless worker with no resume handle.
		Metadata: domain.SessionMetadata{WorkspacePath: "/ws/mer-1", Branch: "tp/mer-1/root"},
		Activity: domain.Activity{State: domain.ActivityExited},
	}
	rt := &fakeRuntime{}
	lookPath := func(string) (string, error) { return "/bin/true", nil }
	// fakeAgents resolves to fakeAgent, whose GetRestoreCommand returns ok=false
	// when there is no AgentSessionID. With a KindWorker and empty Prompt, this
	// must produce ErrNotResumable instead of a blank relaunch.
	m := New(Deps{Runtime: rt, Agents: fakeAgents{}, Workspace: &fakeWorkspace{}, Store: st, Messenger: &fakeMessenger{}, Lifecycle: &fakeLCM{store: st}, LookPath: lookPath})

	_, err := m.RestoreWithMode(ctx, "mer-1")
	if !errors.Is(err, ErrNotResumable) {
		t.Fatalf("promptless unresumable worker must return ErrNotResumable, got %v", err)
	}
	if rt.created != 0 {
		t.Fatalf("runtime.Create = %d, want 0 (must not relaunch a promptless worker)", rt.created)
	}
	if !st.sessions["mer-1"].IsTerminated {
		t.Error("session must remain terminated after ErrNotResumable")
	}
}

// A reserved-but-empty conversation id must not gate restore. Resuming it fails
// with "No conversation found" on every attempt, while the session's workspace
// still holds its branch and commits — so the session relaunches fresh into that
// workspace instead of being stranded.
func TestRestore_LostNativeConversationRelaunchesFresh(t *testing.T) {
	t.Parallel()

	st := newFakeStore()
	st.sessions["mer-1"] = domain.SessionRecord{
		ID: "mer-1", ProjectID: "mer", Kind: domain.KindWorker, IsTerminated: true,
		// An id was reserved, but no prompt was saved: without the probe this
		// resumes into a conversation that does not exist.
		Metadata: domain.SessionMetadata{WorkspacePath: "/ws/mer-1", Branch: "tp/mer-1/root", AgentSessionID: "reserved-but-empty"},
		Activity: domain.Activity{State: domain.ActivityExited},
	}
	rec := &recordingAgent{}
	agent := lostConversationAgent{recordingAgent: rec}
	rt := &fakeRuntime{}
	lookPath := func(string) (string, error) { return "/bin/true", nil }
	m := New(Deps{Runtime: rt, Agents: singleAgent{agent: agent}, Workspace: &fakeWorkspace{}, Store: st, Messenger: &fakeMessenger{}, Lifecycle: &fakeLCM{store: st}, LookPath: lookPath})

	res, err := m.RestoreWithMode(ctx, "mer-1")
	if err != nil {
		t.Fatalf("restore with a lost conversation: %v", err)
	}
	if res.Mode == RestoreModeNative {
		t.Errorf("restore mode = %q, want a fresh relaunch rather than a doomed --resume", res.Mode)
	}
	if rt.created != 1 {
		t.Errorf("runtime.Create = %d, want 1: the workspace holds real work", rt.created)
	}
}

func TestRestore_PromptlessLostNativeConversationDeliversStandingInstructions(t *testing.T) {
	t.Parallel()

	st := newFakeStore()
	st.projects["mer"] = domain.ProjectRecord{ID: "mer", Config: testRoleAgents()}
	st.sessions["mer-1"] = domain.SessionRecord{
		ID: "mer-1", ProjectID: "mer", Kind: domain.KindWorker, IsTerminated: true,
		Metadata: domain.SessionMetadata{
			WorkspacePath: "/ws/mer-1", Branch: "tp/mer-1/root", AgentSessionID: "reserved-but-empty",
		},
		Activity: domain.Activity{State: domain.ActivityExited},
	}
	recording := &recordingAgent{}
	composed := &composedAfterStartAgent{afterStartAgent: afterStartAgent{recordingAgent: recording}}
	agent := lostComposedAfterStartAgent{composedAfterStartAgent: composed}
	msg := &fakeMessenger{}
	m := New(Deps{
		Runtime: &fakeRuntime{}, Agents: singleAgent{agent: agent}, Workspace: &fakeWorkspace{}, Store: st,
		Messenger: msg, Lifecycle: &fakeLCM{store: st},
		LookPath: func(string) (string, error) { return "/bin/true", nil },
	})

	res, err := m.RestoreWithMode(ctx, "mer-1")
	if err != nil {
		t.Fatal(err)
	}
	if res.Mode != RestoreModeFresh {
		t.Fatalf("restore mode = %q, want %q", res.Mode, RestoreModeFresh)
	}
	if composed.buildCalls != 1 {
		t.Fatalf("BuildAfterStartPrompt calls = %d, want 1", composed.buildCalls)
	}
	if recording.lastLaunch.Prompt != "" {
		t.Fatalf("fresh launch prompt = %q, want empty for after-start delivery", recording.lastLaunch.Prompt)
	}
	if len(msg.msgs) != 1 || !strings.HasPrefix(msg.msgs[0], "STANDING:\n") ||
		!strings.Contains(msg.msgs[0], "## Tallpine Worker Role") ||
		!strings.HasSuffix(msg.msgs[0], "TASK:\n") {
		t.Fatalf("delivered prompts = %#v, want one instruction-only bootstrap turn", msg.msgs)
	}
}

func TestRestore_LostDerivedNativeConversationRelaunchesFresh(t *testing.T) {
	t.Parallel()

	st := newFakeStore()
	st.sessions["mer-1"] = domain.SessionRecord{
		ID: "mer-1", ProjectID: "mer", Kind: domain.KindWorker, IsTerminated: true,
		Metadata: domain.SessionMetadata{WorkspacePath: "/ws/mer-1", Branch: "tp/mer-1/root"},
		Activity: domain.Activity{State: domain.ActivityExited},
	}
	agent := &lostDerivedConversationAgent{}
	rt := &fakeRuntime{}
	lookPath := func(string) (string, error) { return "/bin/true", nil }
	m := New(Deps{Runtime: rt, Agents: singleAgent{agent: agent}, Workspace: &fakeWorkspace{}, Store: st, Messenger: &fakeMessenger{}, Lifecycle: &fakeLCM{store: st}, LookPath: lookPath})

	res, err := m.RestoreWithMode(ctx, "mer-1")
	if err != nil {
		t.Fatalf("restore with a lost derived conversation: %v", err)
	}
	if res.Mode == RestoreModeNative {
		t.Errorf("restore mode = %q, want a fresh relaunch rather than a doomed --resume", res.Mode)
	}
	if agent.probedID != "derived-but-empty" {
		t.Errorf("probed conversation id = %q, want derived-but-empty", agent.probedID)
	}
	if rt.created != 1 {
		t.Errorf("runtime.Create = %d, want 1: the workspace holds real work", rt.created)
	}
}

// TestRestore_WorkerPointsAtCurrentOrchestrator: a restored worker's
// coordination hint must reference the orchestrator active at restore time,
// not the one from its original spawn.
func TestRestore_WorkerPointsAtCurrentOrchestrator(t *testing.T) {
	t.Parallel()

	st := newFakeStore()
	st.sessions["mer-9"] = domain.SessionRecord{ID: "mer-9", ProjectID: "mer", Kind: domain.KindOrchestrator}
	st.sessions["mer-1"] = domain.SessionRecord{
		ID: "mer-1", ProjectID: "mer", Kind: domain.KindWorker, IsTerminated: true,
		Metadata: domain.SessionMetadata{WorkspacePath: "/ws/mer-1", Branch: "b", AgentSessionID: "agent-x"},
	}
	agent := &recordingAgent{}
	lookPath := func(string) (string, error) { return "/bin/true", nil }
	m := New(Deps{Runtime: &fakeRuntime{}, Agents: singleAgent{agent: agent}, Workspace: &fakeWorkspace{}, Store: st, Messenger: &fakeMessenger{}, Lifecycle: &fakeLCM{store: st}, LookPath: lookPath})

	if _, err := m.RestoreWithMode(ctx, "mer-1"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(agent.lastRestore.SystemPrompt, `tallpine send --session mer-9`) {
		t.Fatalf("restore system prompt missing current orchestrator contact:\n%s", agent.lastRestore.SystemPrompt)
	}
}
