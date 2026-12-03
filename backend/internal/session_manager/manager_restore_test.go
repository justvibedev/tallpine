package sessionmanager

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"tallpine.eu/tallpine/backend/internal/adapters/workspace/scratch"
	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
)

func TestRestoreHarnessGateRejectsCodexMaintenance(t *testing.T) {
	t.Parallel()

	m, st, _, _ := newManager()
	st.sessions["mer-1"] = domain.SessionRecord{
		ID: "mer-1", ProjectID: "mer", Harness: domain.HarnessCodex, IsTerminated: true,
	}
	gate := &rejectingHarnessUseGate{}
	m.SetHarnessUseGate(gate)

	if _, err := m.RestoreWithMode(context.Background(), "mer-1"); !errors.Is(err, ErrHarnessInstallActive) {
		t.Fatalf("RestoreWithMode error = %v, want ErrHarnessInstallActive", err)
	}
	if gate.harness != domain.HarnessCodex {
		t.Fatalf("gated harness = %q, want codex", gate.harness)
	}
}

func TestRestore_RotatesSupervisedAgentGeneration(t *testing.T) {
	t.Parallel()

	st := newFakeStore()
	st.projects["mer"] = domain.ProjectRecord{ID: "mer", Config: testRoleAgents()}
	seedTerminal(st, "mer-1", domain.SessionMetadata{WorkspacePath: "/ws/mer-1", Branch: "b", AgentSessionID: "agent-x", RuntimeLaunchID: "launch-old"})
	rec := st.sessions["mer-1"]
	rec.Harness = domain.HarnessCodex
	st.sessions["mer-1"] = rec
	rt := &fakeRuntime{}
	agent := supervisedLaunchAgent{launchArgvAgent{argv: []string{"codex", "resume", "agent-x"}}}
	m := New(Deps{
		Runtime: rt, Agents: singleAgent{agent: agent}, Workspace: &fakeWorkspace{}, Store: st,
		Messenger: &fakeMessenger{}, Lifecycle: &fakeLCM{store: st},
		LookPath:    func(string) (string, error) { return "/bin/true", nil },
		Executable:  func() (string, error) { return "/opt/tallpine", nil },
		NewLaunchID: func() string { return "launch-new" },
	})

	result, err := m.RestoreWithMode(ctx, "mer-1")
	if err != nil {
		t.Fatal(err)
	}
	if result.Session.Metadata.RuntimeLaunchID != "launch-new" {
		t.Fatalf("restored launch id = %q, want launch-new", result.Session.Metadata.RuntimeLaunchID)
	}
	if result.Session.Metadata.AgentSessionIDLaunchID != "launch-new" {
		t.Fatalf("restored native identity launch = %q, want launch-new", result.Session.Metadata.AgentSessionIDLaunchID)
	}
	if got := rt.lastCfg.Env[EnvRuntimeLaunchID]; got != "launch-new" {
		t.Fatalf("restored launch env = %q, want launch-new", got)
	}
	wantArgv := []string{"/opt/tallpine", "agent-process", "supervise", "--session", "mer-1", "--launch", "launch-new", "--", "codex", "resume", "agent-x"}
	if !reflect.DeepEqual(rt.lastCfg.Argv, wantArgv) {
		t.Fatalf("restored runtime argv = %#v, want %#v", rt.lastCfg.Argv, wantArgv)
	}
}

func TestRestore_ReopensTerminal(t *testing.T) {
	t.Parallel()

	m, st, rt, _ := newManager()
	seedTerminal(st, "mer-1", domain.SessionMetadata{WorkspacePath: "/ws/mer-1", Branch: "b", AgentSessionID: "agent-x"})
	s, err := m.RestoreWithMode(ctx, "mer-1")
	if err != nil {
		t.Fatal(err)
	}
	if s.Session.Activity.State != domain.ActivityIdle {
		t.Fatalf("restored records idle, got %q", s.Session.Activity.State)
	}
	if rt.created != 1 {
		t.Fatal("restore should relaunch")
	}
}

func TestRestoreRejectsUnauthorizedLaunchContext(t *testing.T) {
	t.Parallel()

	m, st, rt, _ := newManager()
	seedTerminal(st, "mer-1", domain.SessionMetadata{WorkspacePath: "/ws/mer-1", Branch: "b", AgentSessionID: "agent-x"})
	project := st.projects["mer"]
	project.Config.Env = map[string]string{"ANTHROPIC_BASE_URL": "https://gateway.example"}
	st.projects["mer"] = project
	agent := &launchAuthAgent{recordingAgent: &recordingAgent{}, status: ports.AgentAuthStatusUnauthorized}
	m.agents = singleAgent{agent: agent}

	_, err := m.RestoreWithMode(ctx, "mer-1")
	if !errors.Is(err, ports.ErrAgentAuthRequired) {
		t.Fatalf("restore error = %v, want ErrAgentAuthRequired", err)
	}
	if agent.workingDir != "/ws/mer-1" || agent.env["ANTHROPIC_BASE_URL"] != "https://gateway.example" {
		t.Fatalf("launch auth context = cwd %q env %#v", agent.workingDir, agent.env)
	}
	if rt.created != 0 {
		t.Fatalf("runtime created %d times after rejected auth", rt.created)
	}
}

func TestRestore_RestoresReviewerWithoutTerminating(t *testing.T) {
	t.Parallel()

	m, st, rt, _ := newManager()
	reviewer := &fakeReviewerTerminator{err: errors.New("reviewer still alive")}
	m.SetReviewerTerminator(reviewer)
	seedTerminal(st, "mer-1", domain.SessionMetadata{WorkspacePath: "/ws/mer-1", Branch: "b", AgentSessionID: "agent-x"})
	rec := st.sessions["mer-1"]
	rec.Kind = domain.KindWorker
	rec.Harness = domain.HarnessClaudeCode
	st.sessions["mer-1"] = rec

	if _, err := m.RestoreWithMode(ctx, "mer-1"); err != nil {
		t.Fatalf("RestoreWithMode: %v", err)
	}
	if rt.created != 1 {
		t.Fatalf("runtime created = %d, want 1", rt.created)
	}
	if len(reviewer.calls) != 0 {
		t.Fatalf("reviewer terminates = %v, want none", reviewer.calls)
	}
	if !reflect.DeepEqual(reviewer.restoreCalls, []domain.SessionID{"mer-1"}) {
		t.Fatalf("reviewer restores = %v, want [mer-1]", reviewer.restoreCalls)
	}
}

func TestRestore_ReviewerRestoreFailureLeavesWorkerRestored(t *testing.T) {
	t.Parallel()

	m, st, rt, _ := newManager()
	reviewer := &fakeReviewerTerminator{restoreErr: errors.New("reviewer unavailable")}
	m.SetReviewerTerminator(reviewer)
	seedTerminal(st, "mer-1", domain.SessionMetadata{WorkspacePath: "/ws/mer-1", Branch: "b", AgentSessionID: "agent-x"})
	rec := st.sessions["mer-1"]
	rec.Kind = domain.KindWorker
	rec.Harness = domain.HarnessClaudeCode
	st.sessions["mer-1"] = rec

	res, err := m.RestoreWithMode(ctx, "mer-1")
	if err != nil {
		t.Fatalf("RestoreWithMode: %v", err)
	}
	if res.Session.ID != "mer-1" || res.Session.IsTerminated {
		t.Fatalf("restore result session = %+v, want active mer-1", res.Session)
	}
	if rt.created != 1 {
		t.Fatalf("runtime created = %d, want 1", rt.created)
	}
	if !reflect.DeepEqual(reviewer.restoreCalls, []domain.SessionID{"mer-1"}) {
		t.Fatalf("reviewer restores = %v, want [mer-1]", reviewer.restoreCalls)
	}
	if st.sessions["mer-1"].IsTerminated {
		t.Fatal("worker session must remain restored when reviewer restore fails")
	}
}

func TestRestore_ScratchAllowsEmptyBranch(t *testing.T) {
	t.Parallel()

	m, st, rt, ws := newManager()
	st.projects["scratch"] = domain.ProjectRecord{ID: "scratch", Kind: domain.ProjectKindScratch, Config: testRoleAgents()}
	st.sessions["scratch-1"] = domain.SessionRecord{
		ID:           "scratch-1",
		ProjectID:    "scratch",
		Kind:         domain.KindWorker,
		Harness:      domain.HarnessClaudeCode,
		IsTerminated: true,
		Activity:     domain.Activity{State: domain.ActivityExited},
		Metadata:     domain.SessionMetadata{WorkspacePath: "/ws/scratch-1", Prompt: "continue"},
	}

	res, err := m.RestoreWithMode(ctx, "scratch-1")
	if err != nil {
		t.Fatalf("Restore scratch: %v", err)
	}
	s := res.Session
	if s.Metadata.Branch != "" {
		t.Fatalf("scratch restore branch = %q, want empty", s.Metadata.Branch)
	}
	if ws.lastCfg.Branch != "" {
		t.Fatalf("workspace restore branch = %q, want empty", ws.lastCfg.Branch)
	}
	if ws.lastCfg.Path != "/ws/scratch-1" {
		t.Fatalf("workspace restore path = %q, want stored scratch workspace path", ws.lastCfg.Path)
	}
	if rt.created != 1 {
		t.Fatalf("runtime created = %d, want 1", rt.created)
	}
}

func TestRestoreRecreatedWorkspaceRunsSetupOnce(t *testing.T) {
	t.Parallel()

	m, _, _, _ := newManager()
	managed := filepath.Join(t.TempDir(), "workspaces")
	adapter, err := scratch.New(scratch.Options{ManagedRoot: managed})
	if err != nil {
		t.Fatal(err)
	}
	m.workspace = adapter
	workspace := filepath.Join(managed, "scratch", "workers", "scratch-1")
	project := domain.ProjectRecord{ID: "scratch", Kind: domain.ProjectKindScratch, Path: t.TempDir(), Config: domain.ProjectConfig{PostCreate: []string{"echo setup >> setup-runs"}}}
	rec := domain.SessionRecord{ID: "scratch-1", ProjectID: "scratch", Kind: domain.KindWorker, Metadata: domain.SessionMetadata{WorkspacePath: workspace}}
	for i := 0; i < 2; i++ {
		if _, err := m.restoreSessionWorkspace(context.Background(), project, rec, false); err != nil {
			t.Fatalf("restore %d: %v", i+1, err)
		}
	}
	output, err := os.ReadFile(filepath.Join(workspace, "setup-runs"))
	if err != nil || strings.Count(string(output), "setup") != 1 {
		t.Fatalf("setup runs = %q, err = %v", output, err)
	}
}

func TestRestore_WorkspaceProjectRestoresChildrenAndRecordsInventory(t *testing.T) {
	t.Parallel()

	m, st, rt, ws := newManager()
	st.projects["mer"] = domain.ProjectRecord{ID: "mer", Path: "/repo/mer", Kind: domain.ProjectKindWorkspace, Config: testRoleAgents()}
	st.workspaceRepo["mer"] = []domain.WorkspaceRepoRecord{{Name: "api", RelativePath: "services/api"}}
	seedTerminal(st, "mer-1", domain.SessionMetadata{WorkspacePath: "/ws/mer-1", Branch: "tp/mer-1", AgentSessionID: "agent-x"})

	if _, err := m.RestoreWithMode(ctx, "mer-1"); err != nil {
		t.Fatal(err)
	}
	wantCalls := []string{"Restore:__root__", "Restore:api"}
	if got := strings.Join(ws.calls, ","); got != strings.Join(wantCalls, ",") {
		t.Fatalf("restore calls = %v, want %v", ws.calls, wantCalls)
	}
	if rt.created != 1 {
		t.Fatalf("runtime.Create calls = %d, want 1", rt.created)
	}
	rows, err := st.ListSessionWorktrees(ctx, "mer-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatalf("workspace rows = %v, want root and child inventory", rows)
	}
	byRepo := map[string]domain.SessionWorktreeRecord{}
	for _, row := range rows {
		byRepo[row.RepoName] = row
	}
	if byRepo[domain.RootWorkspaceRepoName].State != "active" || byRepo["api"].State != "active" {
		t.Fatalf("row states = root:%q api:%q, want active inventory", byRepo[domain.RootWorkspaceRepoName].State, byRepo["api"].State)
	}
	if got := byRepo["api"].WorktreePath; got != filepath.Join("/ws/mer-1", "services", "api") {
		t.Fatalf("api worktree path = %q", got)
	}
}

func TestRestore_AppliesProjectAgentMode(t *testing.T) {
	t.Parallel()

	st := newFakeStore()
	st.projects["mer"] = domain.ProjectRecord{ID: "mer", Config: domain.ProjectConfig{AgentConfig: domain.AgentConfig{Model: "changed-model", Effort: "low", Mode: "restore-mode"}}}
	seedTerminal(st, "mer-1", domain.SessionMetadata{WorkspacePath: "/ws/mer-1", Branch: "b", AgentSessionID: "agent-x"})
	agent := &recordingAgent{}
	lookPath := func(string) (string, error) { return "/bin/true", nil }
	m := New(Deps{Runtime: &fakeRuntime{}, Agents: singleAgent{agent: agent}, Workspace: &fakeWorkspace{}, Store: st, Messenger: &fakeMessenger{}, Lifecycle: &fakeLCM{store: st}, LookPath: lookPath})

	if _, err := m.RestoreWithMode(ctx, "mer-1"); err != nil {
		t.Fatal(err)
	}
	if agent.lastConfig.Mode != "restore-mode" || agent.lastConfig.Model != "" || agent.lastConfig.Effort != "" {
		t.Fatalf("restore config = %+v, want project mode with provider-default model and effort", agent.lastConfig)
	}
}

// TestRestore_RefreshesModelFromSessionMetadata is the regression for the
// ChatUI ↔ TUI model-persistence bug (#4893). When TUI is rebuilt (from an
// interface transition or a daemon restore), the harness restore command must
// carry the model the user last selected in ChatUI — refreshed from the
// session's durable metadata — rather than silently reverting to the project
// configured default. It must also still resume the SAME conversation, never
// minting a new session.
func TestRestore_RefreshesModelFromSessionMetadata(t *testing.T) {
	t.Parallel()

	st := newFakeStore()
	// The project default would otherwise win; the session's own persisted model
	// (the ChatUI choice) must take precedence for the rebuild.
	st.projects["mer"] = domain.ProjectRecord{ID: "mer", Config: domain.ProjectConfig{AgentConfig: domain.AgentConfig{Model: "project-default-model"}}}
	seedTerminal(st, "mer-1", domain.SessionMetadata{
		WorkspacePath:  "/ws/mer-1",
		Branch:         "b",
		AgentSessionID: "agent-x",
		Model:          "5.6-luna",
	})
	agent := &recordingAgent{}
	lookPath := func(string) (string, error) { return "/bin/true", nil }
	m := New(Deps{Runtime: &fakeRuntime{}, Agents: singleAgent{agent: agent}, Workspace: &fakeWorkspace{}, Store: st, Messenger: &fakeMessenger{}, Lifecycle: &fakeLCM{store: st}, LookPath: lookPath})

	res, err := m.RestoreWithMode(ctx, "mer-1")
	if err != nil {
		t.Fatalf("RestoreWithMode: %v", err)
	}
	// The ChatUI model, not the project default, reaches the harness restore cmd.
	if agent.lastConfig.Model != "5.6-luna" {
		t.Fatalf("restore config model = %q, want the session's ChatUI choice 5.6-luna", agent.lastConfig.Model)
	}
	// History is preserved: the restore resumed the existing native conversation
	// (agent-x) rather than spawning a new session.
	if !reflect.DeepEqual(agent.lastRestore.Session.Metadata[ports.MetadataKeyAgentSessionID], "agent-x") {
		t.Fatalf("resume identity = %q, want agent-x (conversation must be preserved)", agent.lastRestore.Session.Metadata[ports.MetadataKeyAgentSessionID])
	}
	if res.Mode != RestoreModeNative {
		t.Fatalf("restore mode = %q, want native (no new session)", res.Mode)
	}
}

// TestRestore_RefreshesEffortFromSessionMetadata is the effort sibling of the
// ChatUI ↔ TUI persistence bug above: a per-spawn or ChatUI-selected reasoning
// effort recorded on the session's durable metadata must reach the harness
// restore command for every effort-capable harness, not silently revert to the
// project default for everyone except Claude Code.
func TestRestore_RefreshesEffortFromSessionMetadata(t *testing.T) {
	t.Parallel()

	st := newFakeStore()
	// The project default would otherwise win; the session's own persisted
	// effort must take precedence for the rebuild.
	st.projects["mer"] = domain.ProjectRecord{ID: "mer", Config: domain.ProjectConfig{
		AgentConfig: domain.AgentConfig{Model: "project-default-model", Effort: "low"},
	}}
	st.sessions["mer-1"] = domain.SessionRecord{
		ID: "mer-1", ProjectID: "mer", Harness: domain.HarnessCodex, IsTerminated: true,
		Activity: domain.Activity{State: domain.ActivityExited},
		Metadata: domain.SessionMetadata{
			WorkspacePath:  "/ws/mer-1",
			Branch:         "b",
			AgentSessionID: "codex-native-1",
			Effort:         "high",
		},
	}
	agent := &recordingAgent{}
	lookPath := func(string) (string, error) { return "/bin/true", nil }
	m := New(Deps{Runtime: &fakeRuntime{}, Agents: singleAgent{agent: agent}, Workspace: &fakeWorkspace{}, Store: st, Messenger: &fakeMessenger{}, Lifecycle: &fakeLCM{store: st}, LookPath: lookPath})

	if _, err := m.RestoreWithMode(ctx, "mer-1"); err != nil {
		t.Fatal(err)
	}
	// The persisted effort, not the project default, reaches the harness restore cmd.
	if agent.lastConfig.Effort != "high" {
		t.Fatalf("restore config effort = %q, want the session's persisted effort high", agent.lastConfig.Effort)
	}
	// History is preserved: the restore resumed the existing native conversation
	// rather than spawning a new session.
	if !reflect.DeepEqual(agent.lastRestore.Session.Metadata[ports.MetadataKeyAgentSessionID], "codex-native-1") {
		t.Fatalf("resume identity = %q, want codex-native-1 (conversation must be preserved)", agent.lastRestore.Session.Metadata[ports.MetadataKeyAgentSessionID])
	}
}

// TestPersistChatModel is the regression for the ChatUI-side half of #4893. The
// manager must record a model the user picked in ChatUI onto the session's
// durable metadata before the next prompt routes, and a model-only write must
// never disturb the conversation identity or terminating state.
func TestPersistChatModel(t *testing.T) {
	t.Parallel()

	m, st, _, _ := newManager()
	st.sessions["mer-1"] = domain.SessionRecord{
		ID:        "mer-1",
		ProjectID: "mer",
		Kind:      domain.KindWorker,
		Harness:   domain.HarnessClaudeCode,
		Metadata: domain.SessionMetadata{
			WorkspacePath:   "/ws/mer-1",
			RuntimeHandleID: "h1",
			AgentSessionID:  "claude-native-1",
			Branch:          "tp/mer-1",
		},
		Activity: domain.Activity{State: domain.ActivityActive},
	}

	if err := m.PersistChatModel(ctx, "mer-1", "5.6-luna"); err != nil {
		t.Fatalf("PersistChatModel: %v", err)
	}
	rec := st.sessions["mer-1"]
	if rec.Metadata.Model != "5.6-luna" {
		t.Fatalf("persisted model = %q, want 5.6-luna", rec.Metadata.Model)
	}
	// The conversation/history and terminating state are untouched.
	if rec.Metadata.AgentSessionID != "claude-native-1" {
		t.Fatalf("resume identity changed to %q, want claude-native-1 preserved", rec.Metadata.AgentSessionID)
	}
	if rec.Metadata.RuntimeHandleID != "h1" {
		t.Fatalf("runtime handle changed to %q, want h1 preserved", rec.Metadata.RuntimeHandleID)
	}
	if rec.Activity.State != domain.ActivityActive || rec.IsTerminated {
		t.Fatalf("session state changed, want active and non-terminated: %+v", rec)
	}

	// Clearing the override lets a later TUI rebuild follow provider defaults.
	if err := m.PersistChatModel(ctx, "mer-1", ""); err != nil {
		t.Fatalf("PersistChatModel(empty): %v", err)
	}
	if st.sessions["mer-1"].Metadata.Model != "" {
		t.Fatalf("cleared model = %q, want provider default", st.sessions["mer-1"].Metadata.Model)
	}
}

func TestRestore_ForwardsManagerDataDir(t *testing.T) {
	t.Parallel()

	st := newFakeStore()
	st.projects["mer"] = domain.ProjectRecord{ID: "mer", Config: testRoleAgents()}
	seedTerminal(st, "mer-1", domain.SessionMetadata{WorkspacePath: "/ws/mer-1", Branch: "b", AgentSessionID: "agent-x"})
	agent := &recordingAgent{}
	dataDir := t.TempDir()
	m := New(Deps{
		Runtime:   &fakeRuntime{},
		Agents:    singleAgent{agent: agent},
		Workspace: &fakeWorkspace{},
		Store:     st,
		Messenger: &fakeMessenger{},
		Lifecycle: &fakeLCM{store: st},
		DataDir:   dataDir,
		LookPath:  func(string) (string, error) { return "/bin/true", nil },
	})

	if _, err := m.RestoreWithMode(ctx, "mer-1"); err != nil {
		t.Fatal(err)
	}
	if agent.lastRestore.DataDir != dataDir {
		t.Fatalf("restore config data dir = %q, want manager data dir %q", agent.lastRestore.DataDir, dataDir)
	}
}

func TestRestore_RefusesLiveSession(t *testing.T) {
	t.Parallel()

	m, st, _, _ := newManager()
	st.sessions["mer-1"] = mkLive("mer-1")
	if _, err := m.RestoreWithMode(ctx, "mer-1"); !errors.Is(err, ErrNotRestorable) {
		t.Fatalf("want ErrNotRestorable, got %v", err)
	}
}
func TestRestore_ForwardsResolvedAgentConfigPermissions(t *testing.T) {
	t.Parallel()

	st := newFakeStore()
	st.projects["mer"] = domain.ProjectRecord{ID: "mer", Config: domain.ProjectConfig{
		AgentConfig: domain.AgentConfig{Permissions: domain.PermissionModeBypassPermissions},
	}}
	st.sessions["mer-1"] = domain.SessionRecord{
		ID:           "mer-1",
		ProjectID:    "mer",
		Kind:         domain.KindWorker,
		IsTerminated: true,
		Metadata:     domain.SessionMetadata{Branch: "tp/mer-1", WorkspacePath: "/tmp/ws", AgentSessionID: "native-1"},
	}
	agent := &recordingAgent{}
	m := New(Deps{Runtime: &fakeRuntime{}, Agents: singleAgent{agent: agent}, Workspace: &fakeWorkspace{}, Store: st, Messenger: &fakeMessenger{}, Lifecycle: &fakeLCM{store: st}, LookPath: func(string) (string, error) { return "/bin/true", nil }})

	_, err := m.RestoreWithMode(ctx, "mer-1")
	if err != nil {
		t.Fatal(err)
	}

	if agent.lastRestore.Config.Permissions != domain.PermissionModeBypassPermissions {
		t.Fatalf("restore config permissions = %q, want bypass", agent.lastRestore.Config.Permissions)
	}
	if agent.lastRestore.Permissions != domain.PermissionModeBypassPermissions {
		t.Fatalf("restore permissions = %q, want bypass", agent.lastRestore.Permissions)
	}
}

// TestRestore_RefusesIncompleteHandle covers Bug 2: a terminated row whose
// spawn failed before the workspace landed (no WorkspacePath, no Branch) must
// fail Restore with ErrIncompleteHandle — the same typed sentinel Kill returns
// for the same shape — so the HTTP layer surfaces a typed 409 instead of an
// opaque 500.
func TestRestore_RefusesIncompleteHandle(t *testing.T) {
	t.Parallel()

	m, st, _, _ := newManager()
	// Seed a terminated row with no workspace and no branch (the post-failure
	// shape of a Spawn that died before workspace.Create succeeded).
	st.sessions["mer-1"] = domain.SessionRecord{
		ID:           "mer-1",
		ProjectID:    "mer",
		IsTerminated: true,
		Metadata:     domain.SessionMetadata{Prompt: "do it"},
	}
	if _, err := m.RestoreWithMode(ctx, "mer-1"); !errors.Is(err, ErrIncompleteHandle) {
		t.Fatalf("want ErrIncompleteHandle, got %v", err)
	}
}

func TestRestoreRetainsSpawnPermissionsAfterProjectChange(t *testing.T) {
	t.Parallel()

	for _, permission := range []domain.PermissionMode{"", domain.PermissionModeDefault} {
		st := newFakeStore()
		st.projects["mer"] = domain.ProjectRecord{ID: "mer", Config: testRoleAgents()}
		agent := &recordingAgent{}
		m := New(Deps{Runtime: &fakeRuntime{}, Agents: singleAgent{agent: agent}, Workspace: &fakeWorkspace{}, Store: st, Messenger: &fakeMessenger{}, Lifecycle: &fakeLCM{store: st}, LookPath: func(string) (string, error) { return "/bin/true", nil }})
		rec, _, _, err := m.Spawn(ctx, ports.SpawnConfig{ProjectID: "mer", Kind: domain.KindWorker, AgentConfig: ports.AgentConfig{Permissions: permission}})
		if err != nil {
			t.Fatal(err)
		}
		want := permission
		if want == "" {
			want = domain.PermissionModeAuto
		}
		if rec.Metadata.Permissions != want {
			t.Fatalf("spawn pin=%q want %q", rec.Metadata.Permissions, want)
		}
		project := st.projects["mer"]
		project.Config.AgentConfig.Permissions = domain.PermissionModeBypassPermissions
		st.projects["mer"] = project
		rec.Metadata.AgentSessionID = "native-1"
		seedTerminal(st, rec.ID, rec.Metadata)
		if _, err := m.RestoreWithMode(ctx, rec.ID); err != nil {
			t.Fatal(err)
		}
		if agent.lastRestore.Permissions != want || agent.lastRestore.Config.Permissions != want {
			t.Fatalf("restore=%#v want %q", agent.lastRestore, want)
		}
	}
}
