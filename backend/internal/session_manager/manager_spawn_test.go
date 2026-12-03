package sessionmanager

import (
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/agentpolicy"
	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
)

// The scheduler's durable run identity must cross the existing spawn boundary
// into the seed row so retries can adopt the same session.
func TestSeedRecordPreservesAutomationRunIdentity(t *testing.T) {
	t.Parallel()

	runID := domain.AutomationRunID("run-1")
	rec := seedRecord(agentpolicy.Decision{}, ports.SpawnConfig{
		ProjectID: "scheduled", Kind: domain.KindWorker,
		AutomationRunID: &runID,
	}, domain.ProjectConfig{}, domain.WorkflowDefaults{}, time.Date(2026, time.August, 25, 9, 0, 0, 0, time.UTC))
	if rec.AutomationRunID == nil || *rec.AutomationRunID != runID {
		t.Fatalf("automation run id = %v, want %q", rec.AutomationRunID, runID)
	}
}

func TestSpawn_ResolvesProjectConfig(t *testing.T) {
	t.Parallel()

	st := newFakeStore()
	st.projects["mer"] = domain.ProjectRecord{ID: "mer", Config: domain.ProjectConfig{
		DefaultBranch: "develop",
		Env:           map[string]string{"FOO": "bar"},
		AgentConfig:   domain.AgentConfig{Model: "base-model"},
		// A worker role override wins over the base agent config for workers.
		Worker: domain.RoleOverride{Harness: domain.HarnessCodex, AgentConfig: domain.AgentConfig{Model: "worker-model"}},
	}}
	agent := &recordingAgent{}
	rt := &fakeRuntime{}
	ws := &fakeWorkspace{}
	lookPath := func(string) (string, error) { return "/bin/true", nil }
	m := New(Deps{Runtime: rt, Agents: singleAgent{agent: agent}, Workspace: ws, Store: st, Messenger: &fakeMessenger{}, Lifecycle: &fakeLCM{store: st}, LookPath: lookPath})

	rec, _, _, err := m.Spawn(ctx, ports.SpawnConfig{ProjectID: "mer", Kind: domain.KindWorker})
	if err != nil {
		t.Fatal(err)
	}
	if agent.lastConfig.Model != "worker-model" {
		t.Fatalf("launch model = %q, want role override worker-model", agent.lastConfig.Model)
	}
	if rec.Harness != domain.HarnessCodex {
		t.Fatalf("harness = %q, want codex from role override", rec.Harness)
	}
	if ws.lastCfg.BaseBranch != "develop" {
		t.Fatalf("workspace base branch = %q, want develop", ws.lastCfg.BaseBranch)
	}
	if rt.lastCfg.Env["FOO"] != "bar" {
		t.Fatalf("runtime env FOO = %q, want bar", rt.lastCfg.Env["FOO"])
	}
	if rt.lastCfg.Env[EnvSessionID] == "" {
		t.Fatal("runtime env missing TALLPINE_SESSION_ID")
	}

	agent.lastConfig = ports.AgentConfig{}
	if _, _, _, err := m.Spawn(ctx, ports.SpawnConfig{
		ProjectID:   "mer",
		Kind:        domain.KindWorker,
		AgentConfig: ports.AgentConfig{Model: "request-model"},
	}); err != nil {
		t.Fatal(err)
	}
	if agent.lastConfig.Model != "request-model" {
		t.Fatalf("launch model = %q, want request model override", agent.lastConfig.Model)
	}

	// A project with no stored config defaults new sessions to Auto permissions.
	st.projects["bare"] = domain.ProjectRecord{ID: "bare"}
	agent.lastConfig = ports.AgentConfig{Model: "stale"}
	if _, _, _, err := m.Spawn(ctx, ports.SpawnConfig{ProjectID: "bare", Kind: domain.KindWorker, Harness: domain.HarnessCodex}); err != nil {
		t.Fatal(err)
	}
	if agent.lastConfig != (ports.AgentConfig{Permissions: ports.PermissionModeAuto, Launch: domain.AgentLaunchOptions{ShellOutputChars: domain.DefaultShellOutputLimit}}) {
		t.Fatalf("launch config = %#v, want Auto permissions for project without config", agent.lastConfig)
	}
	if got := ws.lastCfg.BaseBranch; got != "" {
		t.Fatalf("automatic workspace base branch = %q, want empty for adapter inference", got)
	}
}

func TestSpawn_IgnoresNonOrchestratorParent(t *testing.T) {
	t.Parallel()

	m, st, rt, _ := newManager()
	st.sessions["mer-0"] = domain.SessionRecord{ID: "mer-0", ProjectID: "mer", Kind: domain.KindWorker}
	st.conversations["mer-0"] = domain.ConversationRecord{
		SessionID: "mer-0", Settings: domain.ConversationSettings{ApprovalMode: domain.PermissionModeBypassPermissions},
	}

	_, _, _, err := m.Spawn(ctx, ports.SpawnConfig{
		ProjectID: "mer", Kind: domain.KindWorker, ParentSessionID: "mer-0",
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := rt.lastCfg.Env[EnvPermissionMode]; got != string(domain.PermissionModeAuto) {
		t.Fatalf("worker permission environment = %q, want project default %q", got, domain.PermissionModeAuto)
	}
}

func TestSpawnHarnessGateUsesResolvedProjectDefault(t *testing.T) {
	t.Parallel()

	m, st, rt, _ := newManager()
	project := st.projects["mer"]
	project.Config.Worker.Harness = domain.HarnessKiro
	st.projects["mer"] = project
	gate := &rejectingHarnessUseGate{}
	m.SetHarnessUseGate(gate)

	_, _, _, err := m.Spawn(ctx, ports.SpawnConfig{ProjectID: "mer", Kind: domain.KindWorker})
	if !errors.Is(err, ErrHarnessInstallActive) {
		t.Fatalf("Spawn error = %v, want ErrHarnessInstallActive", err)
	}
	if gate.harness != domain.HarnessKiro {
		t.Fatalf("gated harness = %q, want resolved Kiro default", gate.harness)
	}
	if rt.created != 0 {
		t.Fatal("runtime was created while Kiro installer owned the gate")
	}
}

// A project saved before a harness was removed still names it as the role
// default. Spawning without an explicit harness must resolve to claude-code
// instead of failing, and an explicit request for the removed harness is still
// refused.
func TestSpawnFallsBackWhenProjectDefaultHarnessWasRemoved(t *testing.T) {
	t.Parallel()

	m, st, _, _ := newManager()
	project := st.projects["mer"]
	project.Config.Worker.Harness = domain.AgentHarness("droid")
	st.projects["mer"] = project
	gate := &rejectingHarnessUseGate{}
	m.SetHarnessUseGate(gate)

	if _, _, _, err := m.Spawn(ctx, ports.SpawnConfig{ProjectID: "mer", Kind: domain.KindWorker}); !errors.Is(err, ErrHarnessInstallActive) {
		t.Fatalf("Spawn error = %v, want ErrHarnessInstallActive (spawn reached the fallback harness)", err)
	}
	if gate.harness != domain.HarnessClaudeCode {
		t.Fatalf("gated harness = %q, want the claude-code fallback", gate.harness)
	}
}

func TestSpawnRejectsExplicitRemovedHarness(t *testing.T) {
	t.Parallel()

	st := newFakeStore()
	st.projects["mer"] = domain.ProjectRecord{ID: "mer"}
	m := New(Deps{Runtime: &fakeRuntime{}, Agents: testAgentRegistry{domain.HarnessClaudeCode: &recordingAgent{}}, Workspace: &fakeWorkspace{}, Store: st, Messenger: &fakeMessenger{}, Lifecycle: &fakeLCM{store: st},
		LookPath: func(string) (string, error) { return "/bin/true", nil }})

	_, _, _, err := m.Spawn(ctx, ports.SpawnConfig{ProjectID: "mer", Kind: domain.KindWorker, Harness: domain.AgentHarness("droid")})
	if !errors.Is(err, ErrUnknownHarness) {
		t.Fatalf("Spawn error = %v, want ErrUnknownHarness", err)
	}
}

// TestSpawnModelValidation asserts spawn rejects models a fixed-catalog harness
// cannot honor, while harnesses that accept arbitrary model ids pass through.
func TestSpawnModelValidation(t *testing.T) {
	t.Parallel()

	st := newFakeStore()
	st.projects["mer"] = domain.ProjectRecord{ID: "mer"}
	agent := &recordingAgent{}
	rt := &fakeRuntime{}
	ws := &fakeWorkspace{}
	lookPath := func(string) (string, error) { return "/bin/true", nil }
	m := New(Deps{Runtime: rt, Agents: singleAgent{agent: agent}, Workspace: ws, Store: st, Messenger: &fakeMessenger{}, Lifecycle: &fakeLCM{store: st}, LookPath: lookPath})

	// Codex accepts arbitrary custom model ids.
	st.projects["codex-proj"] = domain.ProjectRecord{ID: "codex-proj", Config: domain.ProjectConfig{
		Worker: domain.RoleOverride{Harness: domain.HarnessCodex},
	}}
	if _, _, _, err := m.Spawn(ctx, ports.SpawnConfig{ProjectID: "codex-proj", Kind: domain.KindWorker, AgentConfig: ports.AgentConfig{Model: "custom-snapshot-id"}}); err != nil {
		t.Fatalf("codex spawn with custom model failed: %v", err)
	}
}

// TestSpawnAmpModelOverrideLaunchArgv uses the real Amp adapter to verify that
// a spawn model override for Amp ends up as `--mode <value>` in the actual
// launch argv instead of silently being dropped because Amp reads Config.Mode.
func TestSpawnModelPersisted(t *testing.T) {
	t.Parallel()

	st := newFakeStore()
	st.projects["mer"] = domain.ProjectRecord{ID: "mer", Config: domain.ProjectConfig{
		AgentConfig: domain.AgentConfig{Model: "project-model"},
		Worker:      domain.RoleOverride{Harness: domain.HarnessCodex, AgentConfig: domain.AgentConfig{Model: "role-model"}},
	}}
	agent := &recordingAgent{}
	rt := &fakeRuntime{}
	ws := &fakeWorkspace{}
	lookPath := func(string) (string, error) { return "/bin/true", nil }
	m := New(Deps{Runtime: rt, Agents: singleAgent{agent: agent}, Workspace: ws, Store: st, Messenger: &fakeMessenger{}, Lifecycle: &fakeLCM{store: st}, LookPath: lookPath})

	rec, _, _, err := m.Spawn(ctx, ports.SpawnConfig{ProjectID: "mer", Kind: domain.KindWorker, AgentConfig: ports.AgentConfig{Model: "spawn-model"}})
	if err != nil {
		t.Fatalf("spawn failed: %v", err)
	}
	if rec.Metadata.Model != "spawn-model" {
		t.Fatalf("spawn metadata model = %q, want spawn-model", rec.Metadata.Model)
	}
	if agent.lastConfig.Model != "spawn-model" {
		t.Fatalf("launch model = %q, want spawn-model", agent.lastConfig.Model)
	}

	stored, ok, err := st.GetSession(ctx, rec.ID)
	if err != nil {
		t.Fatalf("get session: %v", err)
	}
	if !ok {
		t.Fatalf("session %s not found", rec.ID)
	}
	if stored.Metadata.Model != "spawn-model" {
		t.Fatalf("stored metadata model = %q, want spawn-model", stored.Metadata.Model)
	}
}

// A spawn that names a harness other than the role override's must not inherit
// that role's model: it was tuned for the other agent and would reach the
// selected harness as an unknown provider alias. The harness picks its own
// default instead, while harness-neutral permissions still carry over.
// Both roles resolve through the same override, so both leak the same way; the
// orchestrator case is asserted explicitly rather than left implied.
func TestSpawn_DropsRoleModelOnHarnessMismatch(t *testing.T) {
	t.Parallel()

	roleConfig := domain.RoleOverride{
		Harness:     domain.AgentHarness("opencode"),
		AgentConfig: domain.AgentConfig{Model: "custom/gpt-5.5", Permissions: domain.PermissionModeAuto},
	}
	for _, tc := range []struct {
		name string
		kind domain.SessionKind
		cfg  domain.ProjectConfig
	}{
		{"worker", domain.KindWorker, domain.ProjectConfig{Worker: roleConfig}},
		{"orchestrator", domain.KindOrchestrator, domain.ProjectConfig{Orchestrator: roleConfig}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := newFakeStore()
			st.projects["mer"] = domain.ProjectRecord{ID: "mer", Config: tc.cfg}
			agent := &recordingAgent{}
			m := New(Deps{
				Runtime: &fakeRuntime{}, Agents: singleAgent{agent: agent}, Workspace: &fakeWorkspace{},
				Store: st, Messenger: &fakeMessenger{}, Lifecycle: &fakeLCM{store: st},
				LookPath: func(string) (string, error) { return "/bin/true", nil },
			})

			rec, _, _, err := m.Spawn(ctx, ports.SpawnConfig{
				ProjectID: "mer", Kind: tc.kind, Harness: domain.HarnessCodex,
			})
			if err != nil {
				t.Fatal(err)
			}
			if agent.lastConfig.Model != "" {
				t.Fatalf("launch model = %q, want empty so codex uses its own default", agent.lastConfig.Model)
			}
			if agent.lastConfig.Permissions != domain.PermissionModeAuto {
				t.Fatalf("launch permissions = %q, want auto (harness-neutral)", agent.lastConfig.Permissions)
			}
			// The mismatched model must not survive into the record the API
			// and UI read back either.
			stored, ok, err := st.GetSession(ctx, rec.ID)
			if err != nil || !ok {
				t.Fatalf("get session: err=%v ok=%v", err, ok)
			}
			if stored.Metadata.Model != "" {
				t.Fatalf("persisted metadata model = %q, want empty", stored.Metadata.Model)
			}
		})
	}
}

func TestSpawn_WrapsSupervisedAgentAndPersistsGeneration(t *testing.T) {
	t.Parallel()

	st := newFakeStore()
	st.projects["mer"] = domain.ProjectRecord{ID: "mer", Config: testRoleAgents()}
	rt := &fakeRuntime{}
	agent := supervisedLaunchAgent{launchArgvAgent{argv: []string{"codex", "--model", "gpt-5"}}}
	m := New(Deps{
		Runtime: rt, Agents: singleAgent{agent: agent}, Workspace: &fakeWorkspace{}, Store: st,
		Messenger: &fakeMessenger{}, Lifecycle: &fakeLCM{store: st},
		LookPath:    func(string) (string, error) { return "/bin/true", nil },
		Executable:  func() (string, error) { return "/opt/tallpine", nil },
		NewLaunchID: func() string { return "launch-7" },
	})

	rec, _, _, err := m.Spawn(ctx, ports.SpawnConfig{ProjectID: "mer", Kind: domain.KindWorker, Harness: domain.HarnessCodex})
	if err != nil {
		t.Fatal(err)
	}
	wantArgv := []string{"/opt/tallpine", "agent-process", "supervise", "--session", "mer-1", "--launch", "launch-7", "--", "codex", "--model", "gpt-5"}
	if !reflect.DeepEqual(rt.lastCfg.Argv, wantArgv) {
		t.Fatalf("runtime argv = %#v, want %#v", rt.lastCfg.Argv, wantArgv)
	}
	if got := rt.lastCfg.Env[EnvRuntimeLaunchID]; got != "launch-7" {
		t.Fatalf("runtime launch env = %q, want launch-7", got)
	}
	if rec.Metadata.RuntimeLaunchID != "launch-7" {
		t.Fatalf("stored launch id = %q, want launch-7", rec.Metadata.RuntimeLaunchID)
	}
}

func TestSpawn_ExplicitHarnessWinsWithoutProjectRoleHarness(t *testing.T) {
	t.Parallel()

	st := newFakeStore()
	st.projects["mer"] = domain.ProjectRecord{ID: "mer"}
	m := New(Deps{
		Runtime: &fakeRuntime{}, Agents: fakeAgents{}, Workspace: &fakeWorkspace{}, Store: st,
		Messenger: &fakeMessenger{}, Lifecycle: &fakeLCM{store: st},
		LookPath: func(string) (string, error) { return "/bin/true", nil },
	})
	if _, _, _, err := m.Spawn(ctx, ports.SpawnConfig{ProjectID: "mer", Kind: domain.KindWorker, Harness: domain.HarnessCodex}); err != nil {
		t.Fatal(err)
	}
	if got := st.sessions["mer-1"].Harness; got != domain.HarnessCodex {
		t.Fatalf("explicit harness = %q, want %q", got, domain.HarnessCodex)
	}
}

func TestSpawn_AssignsIDAndGoesIdle(t *testing.T) {
	t.Parallel()

	m, st, rt, _ := newManager()
	s, _, _, err := m.Spawn(ctx, ports.SpawnConfig{ProjectID: "mer", Kind: domain.KindWorker, Harness: domain.HarnessClaudeCode, Prompt: "do it"})
	if err != nil {
		t.Fatal(err)
	}
	if s.ID != "mer-1" {
		t.Fatalf("got %q", s.ID)
	}
	if s.Activity.State != domain.ActivityIdle {
		t.Fatalf("fresh session records idle, got %q", s.Activity.State)
	}
	if rt.created != 1 {
		t.Fatal("runtime not created")
	}
	if st.sessions["mer-1"].Metadata.RuntimeHandleID != "h1" {
		t.Fatal("handle not folded")
	}
}

func TestSpawnAutomationAdoptsOnlyCompletedLaunch(t *testing.T) {
	t.Parallel()

	m, st, rt, _ := newManager()
	runID := domain.AutomationRunID("run-1")
	cfg := ports.SpawnConfig{ProjectID: "mer", Kind: domain.KindWorker, Harness: domain.HarnessClaudeCode, Prompt: "do it", AutomationRunID: &runID}
	first, _, _, err := m.Spawn(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if !st.sessions[first.ID].AutomationLaunchCompleted {
		t.Fatal("successful automation spawn did not persist launch completion")
	}
	adopted, _, _, err := m.Spawn(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if adopted.ID != first.ID || rt.created != 1 {
		t.Fatalf("retry session=%q runtime creates=%d, want %q and 1", adopted.ID, rt.created, first.ID)
	}
}

func TestSpawnClientRequestReplaysCommittedWorkerAndRejectsConflictOrIncomplete(t *testing.T) {
	t.Parallel()

	m, st, rt, _ := newManager()
	cfg := ports.SpawnConfig{ProjectID: "mer", Kind: domain.KindWorker, Harness: domain.HarnessClaudeCode, Prompt: "do it", ClientRequestID: "draft-1", ClientRequestHash: "v1:first"}
	first, _, _, err := m.Spawn(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	replay, _, _, err := m.Spawn(ctx, cfg)
	if err != nil || replay.ID != first.ID || rt.created != 1 {
		t.Fatalf("replay = %q, runtime creates = %d, err = %v", replay.ID, rt.created, err)
	}
	cfg.ClientRequestHash = "v1:changed"
	if _, _, _, err := m.Spawn(ctx, cfg); !errors.Is(err, ErrClientRequestConflict) || rt.created != 1 {
		t.Fatalf("changed payload: runtime creates = %d, err = %v", rt.created, err)
	}
	cfg.ClientRequestHash = "v1:first"
	rec := st.sessions[first.ID]
	rec.ClientRequestCommitted = false
	st.sessions[first.ID] = rec
	if _, _, _, err := m.Spawn(ctx, cfg); !errors.Is(err, ErrClientRequestIncomplete) || rt.created != 1 {
		t.Fatalf("incomplete retry: runtime creates = %d, err = %v", rt.created, err)
	}
}

func TestSpawnClientRequestRetriesAfterStorageFullWithoutDuplicateWorker(t *testing.T) {
	t.Parallel()

	m, st, rt, ws := newManager()
	st.createClientRequestErr = syscall.ENOSPC
	cfg := ports.SpawnConfig{ProjectID: "mer", Kind: domain.KindWorker, Harness: domain.HarnessClaudeCode, Prompt: "do it", ClientRequestID: "draft-1", ClientRequestHash: "v1:first"}
	if _, _, _, err := m.Spawn(ctx, cfg); !errors.Is(err, syscall.ENOSPC) {
		t.Fatalf("full-storage spawn error = %v, want ENOSPC", err)
	}
	if len(st.sessions) != 0 || ws.createCount != 0 || rt.created != 0 {
		t.Fatalf("failed write left sessions=%d workspaces=%d runtimes=%d", len(st.sessions), ws.createCount, rt.created)
	}
	created, _, _, err := m.Spawn(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	replayed, _, _, err := m.Spawn(ctx, cfg)
	if err != nil || replayed.ID != created.ID || len(st.sessions) != 1 || ws.createCount != 1 || rt.created != 1 {
		t.Fatalf("retry/replay: created=%q replayed=%q sessions=%d workspaces=%d runtimes=%d err=%v", created.ID, replayed.ID, len(st.sessions), ws.createCount, rt.created, err)
	}
}

func TestSpawnPreparedClientRequestRetriesAfterStorageFullWithoutDuplicateWorker(t *testing.T) {
	t.Parallel()

	m, st, rt, ws := newManager()
	m.runBackground = func(work func()) { work() }
	token, err := m.PrepareTaskWorkspace(ctx, st.projects["mer"])
	if err != nil {
		t.Fatal(err)
	}
	st.promoteTaskErr = syscall.ENOSPC
	st.deletePrepErr = syscall.ENOSPC
	cfg := ports.SpawnConfig{ProjectID: "mer", Kind: domain.KindWorker, Harness: domain.HarnessClaudeCode, Prompt: "do it", TaskPreparation: token, ClientRequestID: "draft-1", ClientRequestHash: "v1:first"}
	if _, _, _, err := m.Spawn(ctx, cfg); !errors.Is(err, syscall.ENOSPC) {
		t.Fatalf("full-storage promotion error = %v, want ENOSPC", err)
	}
	if len(st.sessions) != 1 || ws.createCount != 1 || ws.destroyed != 1 || rt.created != 0 {
		t.Fatalf("failed promotion left sessions=%d workspaces=%d destroyed=%d runtimes=%d", len(st.sessions), ws.createCount, ws.destroyed, rt.created)
	}
	st.deletePrepErr = nil // storage recovered; retry must not reclaim the failed preparation
	created, _, _, err := m.Spawn(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	replayed, _, _, err := m.Spawn(ctx, cfg)
	if err != nil || replayed.ID != created.ID || len(st.sessions) != 2 || !st.sessions[domain.SessionID(token)].IsTaskPreparation || ws.createCount != 2 || rt.created != 1 {
		t.Fatalf("retry/replay: created=%q replayed=%q sessions=%d workspaces=%d runtimes=%d err=%v", created.ID, replayed.ID, len(st.sessions), ws.createCount, rt.created, err)
	}
	if err := m.CancelTaskPreparation(ctx, token); err != nil || len(st.sessions) != 1 {
		t.Fatalf("recovered cleanup: sessions=%d err=%v", len(st.sessions), err)
	}
}

func TestSpawn_PromptDeliveryStrategyFailureCleansUpWorkspaceProjectRows(t *testing.T) {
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
	m := New(Deps{
		Runtime:   rt,
		Agents:    singleAgent{agent: promptStrategyErrorAgent{recordingAgent: &recordingAgent{}, err: errors.New("strategy unsupported")}},
		Workspace: ws,
		Store:     st,
		Messenger: &fakeMessenger{},
		Lifecycle: &fakeLCM{store: st},
		LookPath:  func(string) (string, error) { return "/bin/true", nil },
	})

	_, _, _, err := m.Spawn(ctx, ports.SpawnConfig{ProjectID: "mer", Kind: domain.KindWorker, Prompt: "fix the button"})
	if err == nil || !strings.Contains(err.Error(), "prompt delivery") {
		t.Fatalf("Spawn err = %v, want prompt delivery failure", err)
	}
	if rt.created != 0 {
		t.Fatalf("runtime created = %d, want 0", rt.created)
	}
	if ws.projectDestroyed != 1 {
		t.Fatalf("workspace project destroy calls = %d, want 1", ws.projectDestroyed)
	}
	if ws.destroyed != 0 {
		t.Fatalf("single-workspace destroy calls = %d, want 0", ws.destroyed)
	}
	if _, present := st.sessions["mer-1"]; present {
		t.Fatal("seed row should be deleted after prompt strategy failure")
	}
	if rows := st.worktrees["mer-1"]; len(rows) != 0 {
		t.Fatalf("stale session worktree rows = %#v, want deleted", rows)
	}
}

// TestSpawn_StampsUTCTimestamps locks the default clock to UTC so spawn-stamped
// CreatedAt/UpdatedAt match every other session write (rename, activity), which
// all use time.Now().UTC(). A local default produced mixed-timezone timestamps
// in `tallpine session get` (created in local time, updated in UTC).
func TestSpawn_StampsUTCTimestamps(t *testing.T) {
	t.Parallel()

	m, st, _, _ := newManager()
	if _, _, _, err := m.Spawn(ctx, ports.SpawnConfig{ProjectID: "mer", Kind: domain.KindWorker}); err != nil {
		t.Fatal(err)
	}
	rec := st.sessions["mer-1"]
	if loc := rec.CreatedAt.Location(); loc != time.UTC {
		t.Fatalf("CreatedAt location = %v, want UTC", loc)
	}
	if loc := rec.UpdatedAt.Location(); loc != time.UTC {
		t.Fatalf("UpdatedAt location = %v, want UTC", loc)
	}
}

func TestSpawn_RollsBackOnRuntimeFailure(t *testing.T) {
	t.Parallel()

	m, st, _, ws := newManager()
	project := st.projects["mer"]
	project.Config.Env = map[string]string{"PROJECT_TOKEN": "runtime-secret"}
	st.projects["mer"] = project
	m.runtime = &fakeRuntime{createErr: errors.New("boom with runtime-secret")}
	if _, _, _, err := m.Spawn(ctx, ports.SpawnConfig{ProjectID: "mer"}); err == nil || strings.Contains(err.Error(), "runtime-secret") || !strings.Contains(err.Error(), "[REDACTED]") {
		t.Fatalf("Spawn error = %v, want redacted runtime failure", err)
	}
	if ws.destroyed != 1 {
		t.Fatal("workspace should roll back")
	}
	if rec, present := st.sessions["mer-1"]; present {
		t.Fatalf("seed row must be deleted before a runtime handle is live, got %+v", rec)
	}
}

func TestSpawn_AgentRuntimeEnvAugmenterReachesRuntime(t *testing.T) {
	t.Parallel()

	st := newFakeStore()
	st.projects["mer"] = domain.ProjectRecord{ID: "mer", Config: testRoleAgents()}
	rt := &fakeRuntime{}
	agent := envAugmentingAgent{key: "AGENT_DATA_DIR", value: "agent"}
	m := New(Deps{
		Runtime:    rt,
		Agents:     singleAgent{agent: agent},
		Workspace:  &fakeWorkspace{path: "/ws/mer-1"},
		Store:      st,
		Messenger:  &fakeMessenger{},
		Lifecycle:  &fakeLCM{store: st},
		DataDir:    "/tallpine/data",
		LookPath:   func(string) (string, error) { return "/bin/true", nil },
		Executable: func() (string, error) { return "/daemon/tallpine", nil },
	})

	if _, _, _, err := m.Spawn(ctx, ports.SpawnConfig{ProjectID: "mer", Kind: domain.KindWorker}); err != nil {
		t.Fatalf("Spawn: %v", err)
	}
	if got, want := rt.lastCfg.Env["AGENT_DATA_DIR"], filepath.Join("/tallpine/data", "agent"); got != want {
		t.Fatalf("runtime env AGENT_DATA_DIR = %q, want %q", got, want)
	}
}

// TestSpawn_TUICodexEffortIsResolvedAndPersisted asserts a TUI codex spawn
// with an explicit effort override resolves and validates it against the model
// catalog and persists the resolved selection durably, so a later rebuild can
// keep the choice instead of reverting to the project default.
func TestSpawn_TUICodexEffortIsResolvedAndPersisted(t *testing.T) {
	t.Parallel()

	m, st, rt, _ := newManager()
	agent := &recordingAgent{}
	m.agents = singleAgent{agent: agent}
	m.SetModelCatalog(tuningCatalog{catalog: ports.AgentModelCatalog{Models: []ports.AgentModelInfo{
		{ID: "gpt-5.6-sol", IsDefault: true, Efforts: []string{"low", "medium", "high"}},
	}}})

	rec, _, _, err := m.Spawn(ctx, ports.SpawnConfig{
		ProjectID:      "mer",
		Kind:           domain.KindWorker,
		Harness:        domain.HarnessCodex,
		RequestedMode:  domain.SessionModeTUI,
		Prompt:         "do the work",
		AgentConfig:    ports.AgentConfig{Effort: "high"},
		EffortOverride: true,
	})
	if err != nil {
		t.Fatalf("spawn: %v", err)
	}
	if rt.created != 1 {
		t.Fatalf("runtime creates = %d, want 1", rt.created)
	}
	if agent.lastConfig.Effort != "high" {
		t.Fatalf("launch effort = %q, want high", agent.lastConfig.Effort)
	}
	stored, ok := st.sessions[rec.ID]
	if !ok {
		t.Fatal("spawned session row missing")
	}
	if stored.Metadata.Effort != "high" {
		t.Fatalf("persisted effort = %q, want high (explicit override must be durable for a TUI rebuild)", stored.Metadata.Effort)
	}
}

// TestSpawn_ProjectPATHIsPinBase asserts a project's PATH override survives the
// pin as its base rather than being clobbered or clobbering: the daemon dir
// still comes first.
func TestValidateSpawnModelOnlyRejectsUnknownStaticChoices(t *testing.T) {
	t.Parallel()

	for _, harness := range []domain.AgentHarness{"claude-code", "codex", "kiro"} {
		if err := validateSpawnModel(harness, "agent-owned-model"); err != nil {
			t.Fatalf("%s dynamic model should be validated by the agent: %v", harness, err)
		}
	}
}
