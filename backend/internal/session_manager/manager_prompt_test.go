package sessionmanager

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
)

func TestSpawn_InheritsChatOrchestratorPermissions(t *testing.T) {
	t.Parallel()

	m, st, rt, _ := newManager()
	st.sessions["mer-0"] = domain.SessionRecord{
		ID: "mer-0", ProjectID: "mer", Kind: domain.KindOrchestrator,
	}
	st.conversations["mer-0"] = domain.ConversationRecord{
		SessionID: "mer-0", Settings: domain.ConversationSettings{ApprovalMode: domain.PermissionModeBypassPermissions},
	}

	rec, _, _, err := m.Spawn(ctx, ports.SpawnConfig{
		ProjectID: "mer", Kind: domain.KindWorker, ParentSessionID: "mer-0",
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := rec.Harness; got != domain.HarnessClaudeCode {
		t.Fatalf("harness = %q, want claude-code", got)
	}
	if got := rt.lastCfg.Env[EnvPermissionMode]; got != string(domain.PermissionModeBypassPermissions) {
		t.Fatalf("worker permission environment = %q, want %q", got, domain.PermissionModeBypassPermissions)
	}
}

func TestSpawnAutomationAfterStartPromptFailureDoesNotCompleteLaunch(t *testing.T) {
	t.Parallel()

	st := newFakeStore()
	st.projects["mer"] = domain.ProjectRecord{ID: "mer", Config: testRoleAgents()}
	msg := &fakeMessenger{err: errors.New("delivery failed")}
	agent := &recordingAgent{}
	m := New(Deps{
		Runtime:   &fakeRuntime{},
		Agents:    singleAgent{agent: afterStartAgent{recordingAgent: agent}},
		Workspace: &fakeWorkspace{},
		Store:     st,
		Messenger: msg,
		Lifecycle: &fakeLCM{store: st},
		LookPath:  func(string) (string, error) { return "/bin/true", nil },
	})
	runID := domain.AutomationRunID("run-1")

	_, _, _, err := m.Spawn(ctx, ports.SpawnConfig{ProjectID: "mer", Kind: domain.KindWorker, Harness: domain.HarnessClaudeCode, Prompt: "do it", AutomationRunID: &runID})
	if err == nil || !strings.Contains(err.Error(), "deliver prompt") {
		t.Fatalf("Spawn error = %v, want prompt delivery failure", err)
	}
	var found bool
	for _, rec := range st.sessions {
		if rec.AutomationRunID == nil || *rec.AutomationRunID != runID {
			continue
		}
		found = true
		if rec.AutomationLaunchCompleted {
			t.Fatalf("automation launch was marked completed after failed prompt delivery: %#v", rec)
		}
	}
	if !found {
		t.Fatal("automation session row missing; want incomplete row for scheduler rollback")
	}
}

func TestSpawnAutomationChatMarksLaunchCompletedAfterPromptDelivery(t *testing.T) {
	t.Parallel()

	st := newFakeStore()
	st.projects["mer"] = domain.ProjectRecord{ID: "mer", Config: testRoleAgents()}
	chat := &recordingLauncher{}
	m := New(Deps{
		Runtime:   &fakeRuntime{},
		Agents:    fakeAgents{},
		Workspace: &fakeWorkspace{},
		Store:     st,
		Messenger: &fakeMessenger{},
		Lifecycle: &fakeLCM{store: st},
		Chat:      chat,
		LookPath:  func(string) (string, error) { return "/bin/true", nil },
	})
	runID := domain.AutomationRunID("run-chat")

	session, _, _, err := m.Spawn(ctx, ports.SpawnConfig{
		ProjectID: "mer", Kind: domain.KindWorker, Harness: domain.HarnessClaudeCode,
		RequestedMode: domain.SessionModeChat, Prompt: "do it", AutomationRunID: &runID,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(chat.turns) != 1 || chat.turns[0] != "do it" {
		t.Fatalf("chat turns = %v, want initial prompt", chat.turns)
	}
	rec := st.sessions[session.ID]
	if !rec.AutomationLaunchCompleted || !session.AutomationLaunchCompleted {
		t.Fatalf("automation launch completed store=%v returned=%v, want both true", rec.AutomationLaunchCompleted, session.AutomationLaunchCompleted)
	}
}

func TestSpawn_ReturnsFinalPromptByteMetrics(t *testing.T) {
	t.Parallel()

	m, _, _, _ := newManager()
	cfg := ports.SpawnConfig{ProjectID: "mer", Kind: domain.KindWorker, Harness: domain.HarnessClaudeCode}
	wantPrompt, wantSystemPrompt, err := m.buildSpawnTexts(ctx, cfg, "mer-1")
	if err != nil {
		t.Fatalf("buildSpawnTexts: %v", err)
	}
	if wantPrompt != "" {
		t.Fatalf("promptless spawn prompt = %q, want empty", wantPrompt)
	}
	if wantSystemPrompt == "" {
		t.Fatal("promptless spawn system prompt is empty")
	}

	_, promptBytes, systemPromptBytes, err := m.Spawn(ctx, cfg)
	if err != nil {
		t.Fatalf("Spawn: %v", err)
	}
	if promptBytes != len(wantPrompt) {
		t.Fatalf("promptBytes = %d, want %d", promptBytes, len(wantPrompt))
	}
	if systemPromptBytes != len(wantSystemPrompt) {
		t.Fatalf("systemPromptBytes = %d, want %d", systemPromptBytes, len(wantSystemPrompt))
	}
}

func TestSpawn_DeliversPromptAfterStartWhenAgentRequestsIt(t *testing.T) {
	t.Parallel()

	st := newFakeStore()
	st.projects["mer"] = domain.ProjectRecord{ID: "mer", Config: testRoleAgents()}
	rt := &fakeRuntime{}
	ws := &fakeWorkspace{}
	msg := &fakeMessenger{}
	agent := &recordingAgent{}
	m := New(Deps{
		Runtime:   rt,
		Agents:    singleAgent{agent: afterStartAgent{recordingAgent: agent}},
		Workspace: ws,
		Store:     st,
		Messenger: msg,
		Lifecycle: &fakeLCM{store: st},
		LookPath:  func(string) (string, error) { return "/bin/true", nil },
	})

	if _, _, _, err := m.Spawn(ctx, ports.SpawnConfig{ProjectID: "mer", Kind: domain.KindWorker, Prompt: "fix the button"}); err != nil {
		t.Fatal(err)
	}
	if agent.lastLaunch.Prompt != "" {
		t.Fatalf("launch prompt = %q, want empty for after-start delivery", agent.lastLaunch.Prompt)
	}
	if len(msg.msgs) != 1 || msg.msgs[0] != "fix the button" {
		t.Fatalf("delivered prompts = %#v, want one original prompt", msg.msgs)
	}
	if st.sessions["mer-1"].Metadata.Prompt != "fix the button" {
		t.Fatalf("stored prompt = %q, want original prompt", st.sessions["mer-1"].Metadata.Prompt)
	}
}

func TestSpawn_AfterStartPromptBuilderCombinesStandingInstructionsAndTaskOnce(t *testing.T) {
	t.Parallel()

	st := newFakeStore()
	st.projects["mer"] = domain.ProjectRecord{ID: "mer", Config: testRoleAgents()}
	rt := &fakeRuntime{}
	msg := &fakeMessenger{}
	recording := &recordingAgent{}
	agent := &composedAfterStartAgent{afterStartAgent: afterStartAgent{recordingAgent: recording}}
	m := New(Deps{
		Runtime: rt, Agents: singleAgent{agent: agent}, Workspace: &fakeWorkspace{}, Store: st,
		Messenger: msg, Lifecycle: &fakeLCM{store: st},
		LookPath: func(string) (string, error) { return "/bin/true", nil },
	})

	if _, _, _, err := m.Spawn(ctx, ports.SpawnConfig{ProjectID: "mer", Kind: domain.KindWorker, Prompt: "fix the button"}); err != nil {
		t.Fatal(err)
	}
	if agent.buildCalls != 1 {
		t.Fatalf("BuildAfterStartPrompt calls = %d, want 1", agent.buildCalls)
	}
	if len(msg.msgs) != 1 || !strings.HasPrefix(msg.msgs[0], "STANDING:\n") ||
		!strings.Contains(msg.msgs[0], "## Tallpine Worker Role") ||
		!strings.HasSuffix(msg.msgs[0], "TASK:\nfix the button") {
		t.Fatalf("delivered prompts = %#v, want one combined bootstrap turn", msg.msgs)
	}
	if recording.lastLaunch.Prompt != "" {
		t.Fatalf("launch prompt = %q, want empty for after-start delivery", recording.lastLaunch.Prompt)
	}
	if got := st.sessions["mer-1"].Metadata.Prompt; got != "fix the button" {
		t.Fatalf("stored prompt = %q, want original task", got)
	}
}

func TestSpawn_SelectsNativeModelBeforeTask(t *testing.T) {
	t.Parallel()

	st := newFakeStore()
	st.projects["mer"] = domain.ProjectRecord{ID: "mer", Config: testRoleAgents()}
	rt := &selectingRuntime{viewport: "model → opus"}
	msg := &fakeMessenger{}
	agent := selectingAfterStartAgent{afterStartAgent{recordingAgent: &recordingAgent{}}}
	m := New(Deps{Runtime: rt, Agents: singleAgent{agent: agent}, Workspace: &fakeWorkspace{}, Store: st,
		Messenger: msg, Lifecycle: &fakeLCM{store: st}, LookPath: func(string) (string, error) { return "/bin/true", nil }})
	m.SetModelCatalog(tuningCatalog{catalog: ports.AgentModelCatalog{Models: []ports.AgentModelInfo{{ID: "opus"}}}})
	_, _, _, err := m.Spawn(ctx, ports.SpawnConfig{ProjectID: "mer", Kind: domain.KindWorker,
		Prompt: "fix the button", AgentConfig: ports.AgentConfig{Model: "opus"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(msg.msgs) != 2 || msg.msgs[0] != "/model opus" || msg.msgs[1] != "fix the button" {
		t.Fatalf("delivered input = %#v", msg.msgs)
	}
}

func TestSpawn_UnconfirmedNativeModelPreventsTask(t *testing.T) {
	t.Parallel()

	st := newFakeStore()
	st.projects["mer"] = domain.ProjectRecord{ID: "mer", Config: testRoleAgents()}
	msg := &fakeMessenger{}
	agent := selectingAfterStartAgent{afterStartAgent{recordingAgent: &recordingAgent{}}}
	m := New(Deps{Runtime: &fakeRuntime{outputs: []string{"starting"}}, Agents: singleAgent{agent: agent},
		Workspace: &fakeWorkspace{}, Store: st, Messenger: msg, Lifecycle: &fakeLCM{store: st},
		LookPath: func(string) (string, error) { return "/bin/true", nil }})
	m.SetModelCatalog(tuningCatalog{catalog: ports.AgentModelCatalog{Models: []ports.AgentModelInfo{{ID: "opus"}}}})
	// Spawn waits for the native model confirmation that never comes. Cancel
	// as soon as the model command is delivered instead of racing a wall-clock
	// deadline against the delivery (which flaked under CPU load).
	deadline, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	msg.onSend = func(_ domain.SessionID, _ string) { cancel() }
	_, _, _, err := m.Spawn(deadline, ports.SpawnConfig{ProjectID: "mer", Kind: domain.KindWorker,
		Prompt: "fix the button", AgentConfig: ports.AgentConfig{Model: "opus"}})
	if err == nil {
		t.Fatal("spawn succeeded without native model confirmation")
	}
	if len(msg.msgs) != 1 || msg.msgs[0] != "/model opus" {
		t.Fatalf("delivered input = %#v; task should be held", msg.msgs)
	}
}

func TestPromptlessLaunchSelectsNativeModel(t *testing.T) {
	t.Parallel()

	for _, action := range []string{"spawn-worker", "spawn-orchestrator", "restore"} {
		t.Run(action, func(t *testing.T) {
			st := newFakeStore()
			st.projects["mer"] = domain.ProjectRecord{ID: "mer", Config: testRoleAgents()}
			rt := &selectingRuntime{viewport: "model → opus"}
			msg := &fakeMessenger{}
			agent := selectingInteractiveAgent{selectingAfterStartAgent{afterStartAgent{recordingAgent: &recordingAgent{}}}}
			m := New(Deps{Runtime: rt, Agents: singleAgent{agent: agent}, Workspace: &fakeWorkspace{}, Store: st,
				Messenger: msg, Lifecycle: &fakeLCM{store: st}, LookPath: func(string) (string, error) { return "/bin/true", nil }})
			m.SetModelCatalog(tuningCatalog{catalog: ports.AgentModelCatalog{Models: []ports.AgentModelInfo{{ID: "opus"}}}})
			if action == "restore" {
				st.sessions["mer-1"] = domain.SessionRecord{
					ID: "mer-1", ProjectID: "mer", Kind: domain.KindWorker, IsTerminated: true,
					Metadata: domain.SessionMetadata{WorkspacePath: "/ws/mer-1", Branch: "b", Model: "opus"},
				}
				if _, err := m.RestoreWithMode(ctx, "mer-1"); err != nil {
					t.Fatal(err)
				}
			} else {
				kind := domain.KindWorker
				if action == "spawn-orchestrator" {
					kind = domain.KindOrchestrator
				}
				if _, _, _, err := m.Spawn(ctx, ports.SpawnConfig{ProjectID: "mer", Kind: kind, AgentConfig: ports.AgentConfig{Model: "opus"}}); err != nil {
					t.Fatal(err)
				}
			}
			if len(msg.msgs) != 1 || msg.msgs[0] != "/model opus" {
				t.Fatalf("promptless launch input = %#v, want only model command", msg.msgs)
			}
		})
	}
}

func TestNativeModelConfirmationIgnoresRawScrollback(t *testing.T) {
	t.Parallel()

	rt := &selectingRuntime{fakeRuntime: fakeRuntime{outputs: []string{"model → opus"}}, viewport: "model → sonnet"}
	m := New(Deps{Runtime: rt})
	deadline, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancel()
	agent := selectingAfterStartAgent{}
	err := m.waitForAfterStartCommand(deadline, agent, ports.LaunchConfig{Config: ports.AgentConfig{Model: "opus"}}, ports.RuntimeHandle{})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("confirmation = %v, want timeout for stale raw scrollback", err)
	}
	if rt.outputCalls != 0 {
		t.Fatal("model confirmation read raw scrollback")
	}
}

func TestSpawn_AfterStartPromptWaitsForReadinessHint(t *testing.T) {
	t.Parallel()

	st := newFakeStore()
	st.projects["mer"] = domain.ProjectRecord{ID: "mer", Config: testRoleAgents()}
	rt := &fakeRuntime{outputs: []string{"booting", "agent Ready..."}}
	ws := &fakeWorkspace{}
	msg := &fakeMessenger{}
	agent := &recordingAgent{}
	m := New(Deps{
		Runtime: rt,
		Agents: singleAgent{agent: readinessAgent{
			afterStartAgent: afterStartAgent{recordingAgent: agent},
			hints: ports.PromptReadinessHints{
				Patterns:     []string{"Ready..."},
				PollInterval: time.Millisecond,
				Timeout:      time.Minute, // hang guard only: returns as soon as the hint shows (50ms was starved by a loaded CPU)
			},
		}},
		Workspace: ws,
		Store:     st,
		Messenger: msg,
		Lifecycle: &fakeLCM{store: st},
		LookPath:  func(string) (string, error) { return "/bin/true", nil },
	})

	if _, _, _, err := m.Spawn(ctx, ports.SpawnConfig{ProjectID: "mer", Kind: domain.KindWorker, Prompt: "fix the button"}); err != nil {
		t.Fatal(err)
	}
	if rt.outputCalls != 2 {
		t.Fatalf("GetOutput calls = %d, want 2", rt.outputCalls)
	}
	if len(msg.msgs) != 1 || msg.msgs[0] != "fix the button" {
		t.Fatalf("delivered prompts = %#v, want one original prompt", msg.msgs)
	}
}

func TestSpawn_AfterStartPromptFallsBackWhenReadinessTimesOut(t *testing.T) {
	t.Parallel()

	st := newFakeStore()
	st.projects["mer"] = domain.ProjectRecord{ID: "mer", Config: testRoleAgents()}
	rt := &fakeRuntime{outputs: []string{"still booting"}}
	ws := &fakeWorkspace{}
	msg := &fakeMessenger{}
	agent := &recordingAgent{}
	var logBuf bytes.Buffer
	m := New(Deps{
		Runtime: rt,
		Agents: singleAgent{agent: readinessAgent{
			afterStartAgent: afterStartAgent{recordingAgent: agent},
			hints: ports.PromptReadinessHints{
				Patterns:     []string{"Ready..."},
				PollInterval: time.Millisecond,
				Timeout:      time.Millisecond,
			},
		}},
		Workspace: ws,
		Store:     st,
		Messenger: msg,
		Lifecycle: &fakeLCM{store: st},
		LookPath:  func(string) (string, error) { return "/bin/true", nil },
		Logger:    slog.New(slog.NewTextHandler(&logBuf, nil)),
	})

	if _, _, _, err := m.Spawn(ctx, ports.SpawnConfig{ProjectID: "mer", Kind: domain.KindWorker, Prompt: "fix the button"}); err != nil {
		t.Fatal(err)
	}
	if rt.outputCalls == 0 {
		t.Fatal("GetOutput was not called")
	}
	if len(msg.msgs) != 1 || msg.msgs[0] != "fix the button" {
		t.Fatalf("delivered prompts = %#v, want fallback prompt delivery", msg.msgs)
	}
	logText := logBuf.String()
	if !strings.Contains(logText, "prompt readiness timed out") {
		t.Fatalf("log = %q, want readiness timeout warning", logText)
	}
	if !strings.Contains(logText, "falling back to after-start prompt delivery") {
		t.Fatalf("log = %q, want fallback delivery context", logText)
	}
	if !strings.Contains(logText, "sessionID=mer-1") {
		t.Fatalf("log = %q, want session id", logText)
	}
}

func TestPromptReadinessWaitTimeoutCapsNinetySecondsToSixtySecondRequest(t *testing.T) {
	t.Parallel()

	deadline := time.Now().Add(60 * time.Second)
	wait, ok := promptReadinessWaitTimeout(90*time.Second, deadline, true)
	if !ok {
		t.Fatal("prompt readiness budget unexpectedly exhausted")
	}
	if wait < 54*time.Second || wait > 55*time.Second {
		t.Fatalf("prompt readiness wait = %v, want approximately 55s with delivery reserve", wait)
	}
}

func TestSpawn_AfterStartPromptFailureCleansUpSpawn(t *testing.T) {
	t.Parallel()

	st := newFakeStore()
	st.projects["mer"] = domain.ProjectRecord{ID: "mer", Config: testRoleAgents()}
	rt := &fakeRuntime{}
	ws := &fakeWorkspace{}
	msg := &fakeMessenger{err: errors.New("pane unavailable")}
	agent := &recordingAgent{}
	lcm := &fakeLCM{store: st}
	m := New(Deps{
		Runtime:   rt,
		Agents:    singleAgent{agent: afterStartAgent{recordingAgent: agent}},
		Workspace: ws,
		Store:     st,
		Messenger: msg,
		Lifecycle: lcm,
		LookPath:  func(string) (string, error) { return "/bin/true", nil },
	})

	_, _, _, err := m.Spawn(ctx, ports.SpawnConfig{ProjectID: "mer", Kind: domain.KindWorker, Prompt: "fix the button"})
	if err == nil {
		t.Fatal("Spawn err = nil, want prompt delivery error")
	}
	if !strings.Contains(err.Error(), "deliver prompt") {
		t.Fatalf("Spawn err = %v, want deliver prompt context", err)
	}
	if rt.created != 1 || rt.destroyed != 1 {
		t.Fatalf("runtime created=%d destroyed=%d, want 1/1", rt.created, rt.destroyed)
	}
	if ws.destroyed != 1 {
		t.Fatalf("workspace destroyed=%d, want 1", ws.destroyed)
	}
	if got := lcm.terminated["mer-1"]; got != 1 {
		t.Fatalf("MarkTerminated calls = %d, want 1", got)
	}
	if rec := st.sessions["mer-1"]; !rec.IsTerminated || rec.Activity.State != domain.ActivityExited {
		t.Fatalf("session after failed prompt delivery = %#v, want terminated/exited", rec)
	}
	if rec := st.sessions["mer-1"]; rec.Metadata.WorkspacePath != "" || rec.Metadata.Branch != "" || rec.Metadata.RuntimeHandleID != "" {
		t.Fatalf("failed prompt delivery kept stale launch metadata: %#v", rec.Metadata)
	}
}

func TestSpawn_AfterStartPromptFailureCleansUpWorkspaceProjectRows(t *testing.T) {
	t.Parallel()

	st := newFakeStore()
	st.projects["mer"] = domain.ProjectRecord{
		ID:     "mer",
		Path:   "/repo/mer",
		Kind:   domain.ProjectKindWorkspace,
		Config: testRoleAgents(),
	}
	st.workspaceRepo["mer"] = []domain.WorkspaceRepoRecord{{Name: "api", RelativePath: "api"}}
	rt := &fakeRuntime{}
	ws := &fakeWorkspace{}
	msg := &fakeMessenger{err: errors.New("pane unavailable")}
	agent := &recordingAgent{}
	lcm := &fakeLCM{store: st}
	m := New(Deps{
		Runtime:   rt,
		Agents:    singleAgent{agent: afterStartAgent{recordingAgent: agent}},
		Workspace: ws,
		Store:     st,
		Messenger: msg,
		Lifecycle: lcm,
		LookPath:  func(string) (string, error) { return "/bin/true", nil },
	})

	_, _, _, err := m.Spawn(ctx, ports.SpawnConfig{ProjectID: "mer", Kind: domain.KindWorker, Prompt: "fix the button"})
	if err == nil || !strings.Contains(err.Error(), "deliver prompt") {
		t.Fatalf("Spawn err = %v, want deliver prompt failure", err)
	}
	if ws.projectDestroyed != 1 {
		t.Fatalf("workspace project destroy calls = %d, want 1", ws.projectDestroyed)
	}
	if ws.destroyed != 0 {
		t.Fatalf("single-workspace destroy calls = %d, want 0", ws.destroyed)
	}
	if rows := st.worktrees["mer-1"]; len(rows) != 0 {
		t.Fatalf("stale session worktree rows = %#v, want deleted", rows)
	}
	if rec := st.sessions["mer-1"]; !rec.IsTerminated || rec.Metadata.WorkspacePath != "" || rec.Metadata.Branch != "" || rec.Metadata.RuntimeHandleID != "" {
		t.Fatalf("session after failed prompt delivery = %#v, want terminated with workspace metadata cleared", rec)
	}
}

// TestSpawn_AfterStartPromptSuppressedTerminationFailsSpawn: if a session is
// gone by the time the after-start prompt is delivered, the Guard's Deliver
// suppresses — and deliverAfterStartPrompt must surface that as an error
// (not fold it into nil / report a successful spawn with no prompt). This is
// the case the Guard.Send wrapper used to swallow (see review on #2357).
func TestSpawn_AfterStartPromptSuppressedTerminationFailsSpawn(t *testing.T) {
	t.Parallel()

	base := newFakeStore()
	base.projects["mer"] = domain.ProjectRecord{ID: "mer", Config: testRoleAgents()}
	st := &terminatedOnReReadStore{fakeStore: base}
	rt := &fakeRuntime{}
	ws := &fakeWorkspace{}
	msg := &fakeMessenger{} // underlying messenger is fine; suppression comes from the guard's re-read
	agent := &recordingAgent{}
	lcm := &fakeLCM{store: base}
	m := New(Deps{
		Runtime:   rt,
		Agents:    singleAgent{agent: afterStartAgent{recordingAgent: agent}},
		Workspace: ws,
		Store:     st,
		Messenger: msg,
		Lifecycle: lcm,
		LookPath:  func(string) (string, error) { return "/bin/true", nil },
	})

	_, _, _, err := m.Spawn(ctx, ports.SpawnConfig{ProjectID: "mer", Kind: domain.KindWorker, Prompt: "fix the button"})
	if err == nil {
		t.Fatal("Spawn err = nil, want failure because the after-start prompt was suppressed (session terminated)")
	}
	// The suppressed termination must not have been folded into success: the
	// prompt was never delivered.
	if len(msg.msgs) != 0 {
		t.Fatalf("delivered prompts = %#v, want none (delivery was suppressed)", msg.msgs)
	}
}

func TestSpawn_InheritsAutoReviewFromProjectConfig(t *testing.T) {
	t.Parallel()

	m, st, _, _ := newManager()
	cfg := testRoleAgents()
	cfg.AutoReview = domain.BoolPtr(true)
	st.projects["mer"] = domain.ProjectRecord{ID: "mer", Path: "/repo/mer", Kind: domain.ProjectKindWorkspace, Config: cfg}

	s, _, _, err := m.Spawn(ctx, ports.SpawnConfig{ProjectID: "mer", Kind: domain.KindWorker})
	if err != nil {
		t.Fatal(err)
	}
	if !st.sessions[s.ID].AutoReviewEnabled {
		t.Fatal("auto review must be enabled when project config enables it")
	}
}

func TestPromptProjectContextOmitsAutomaticBranchSentinel(t *testing.T) {
	t.Parallel()

	automatic := promptProjectContext("mer", domain.ProjectRecord{ID: "mer"})
	if automatic.DefaultBranch != "" {
		t.Fatalf("automatic prompt default branch = %q, want omitted", automatic.DefaultBranch)
	}
	explicit := promptProjectContext("mer", domain.ProjectRecord{
		ID: "mer", Config: domain.ProjectConfig{DefaultBranch: "trunk"},
	})
	if explicit.DefaultBranch != "trunk" {
		t.Fatalf("explicit prompt default branch = %q, want trunk", explicit.DefaultBranch)
	}
}

func TestSpawn_ForwardsResolvedAgentConfigPermissions(t *testing.T) {
	t.Parallel()

	st := newFakeStore()
	st.projects["mer"] = domain.ProjectRecord{ID: "mer", Config: domain.ProjectConfig{
		AgentConfig: domain.AgentConfig{Permissions: domain.PermissionModeAuto},
		Worker: domain.RoleOverride{
			Harness:     domain.HarnessClaudeCode,
			AgentConfig: domain.AgentConfig{Permissions: domain.PermissionModeBypassPermissions},
		},
	}}
	agent := &recordingAgent{}
	lookPath := func(string) (string, error) { return "/bin/true", nil }
	m := New(Deps{Runtime: &fakeRuntime{}, Agents: singleAgent{agent: agent}, Workspace: &fakeWorkspace{}, Store: st, Messenger: &fakeMessenger{}, Lifecycle: &fakeLCM{store: st}, LookPath: lookPath})

	_, _, _, err := m.Spawn(ctx, ports.SpawnConfig{ProjectID: "mer", Kind: domain.KindWorker})
	if err != nil {
		t.Fatal(err)
	}

	if agent.lastLaunch.Config.Permissions != domain.PermissionModeBypassPermissions {
		t.Fatalf("launch config permissions = %q, want bypass", agent.lastLaunch.Config.Permissions)
	}
	if agent.lastLaunch.Permissions != domain.PermissionModeBypassPermissions {
		t.Fatalf("launch permissions = %q, want bypass", agent.lastLaunch.Permissions)
	}
}

func TestPromptOutputContainsMatchesAStyledPrompt(t *testing.T) {
	t.Parallel()

	// Kimi 2.2 draws its composer border and prompt in different colours.
	raw := "\x1b[34m│\x1b[39m > \x1b[7m \x1b[27m\r\n"
	if !promptOutputContains(raw, []string{"│ >"}) {
		t.Fatal("a prompt split by a colour code was not recognised")
	}
	if promptOutputContains("\x1b[34mloading…\x1b[39m", []string{"│ >"}) {
		t.Fatal("output without the prompt matched")
	}
}
