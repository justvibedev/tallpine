package sessionmanager

import (
	"context"
	"reflect"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/agentpolicy"
	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
	browsersvc "tallpine.eu/tallpine/backend/internal/service/browser"
)

type recordingBrowserAuthority struct {
	authority *browsersvc.Authority
	tokens    []string
}

func (r *recordingBrowserAuthority) Issue(id domain.SessionID) (string, string, error) {
	token, verifier, err := r.authority.Issue(id)
	if err == nil {
		r.tokens = append(r.tokens, token)
	}
	return token, verifier, err
}

// newChatManager mirrors newManager() with a chat launcher injected, so both
// branches can be exercised against the same fakes.
func newChatManager(chat ChatLauncher) (*Manager, *fakeStore, *fakeRuntime) {
	st := newFakeStore()
	st.projects["mer"] = domain.ProjectRecord{ID: "mer", Config: testRoleAgents()}
	rt := &fakeRuntime{}
	lookPath := func(string) (string, error) { return "/bin/true", nil }
	m := New(Deps{
		Runtime:   rt,
		Agents:    fakeAgents{},
		Workspace: &fakeWorkspace{},
		Store:     st,
		Messenger: &fakeMessenger{},
		Chat:      chat,
		Lifecycle: &fakeLCM{store: st},
		DataDir:   "/tallpine-test-data",
		LookPath:  lookPath,
	})
	return m, st, rt
}

const chatTestProject = domain.ProjectID("mer")

type fixedSessionModeDefaults domain.SessionMode

func (d fixedSessionModeDefaults) DefaultSessionMode(context.Context) domain.SessionMode {
	return domain.SessionMode(d)
}

// The load-bearing property of the split: exactly one controller starts. A chat
// spawn must not touch the terminal runtime, and a TUI spawn must not touch the
// chat launcher. Anything else means two writers on one conversation.

type recordingLauncher struct {
	preflightErr     error
	startErr         error
	turnErr          error
	live             bool
	beforeStart      func(ChatStart)
	afterReady       func()
	providerBoundary *domain.ConversationBranch
	liveReconnect    bool

	preflighted          []domain.AgentHarness
	preflightPermissions []ports.PermissionMode
	started              []ChatStart
	turns                []string
	// relayed is what arrived through Manager.Send rather than as an initial
	// prompt, kept separate so a test can tell the two apart.
	relayed             []string
	relayOptions        []ports.MessageDeliveryOptions
	relayIDs            []string
	stopped             []domain.SessionID
	backgroundHarnesses []domain.AgentHarness
	background          []ports.ChatStartConfig
	backgroundPrompts   []string
	armed               []domain.SessionID
	armPolicy           []domain.SessionInterfaceTransitionPolicy
	prepared            []domain.SessionID
	preparePolicy       []domain.SessionInterfaceTransitionPolicy
	aborted             []domain.SessionID

	// The asynchronous spawn path records the opening prompt instead of sending
	// it, then drains once the controller is live.
	queued   []string
	queueErr error
	drainErr error
	drained  []domain.SessionID
}

func (l *recordingLauncher) QueueChatPrompt(_ context.Context, _ domain.SessionID, text string) (string, error) {
	if l.queueErr != nil {
		return "", l.queueErr
	}
	l.queued = append(l.queued, text)
	return "turn-1", nil
}

func (l *recordingLauncher) DrainChatQueue(_ context.Context, id domain.SessionID) error {
	l.drained = append(l.drained, id)
	return l.drainErr
}

type historicalChatRestoreStore struct {
	*transitionStore
	conversation    domain.ConversationRecord
	activeBranch    domain.ConversationBranch
	conversationErr error
}

func (s *historicalChatRestoreStore) ConversationForSession(
	_ context.Context,
	id domain.SessionID,
) (domain.ConversationRecord, error) {
	if s.conversationErr != nil {
		return domain.ConversationRecord{}, s.conversationErr
	}
	if s.conversation.SessionID != id {
		return domain.ConversationRecord{}, domain.ErrNoConversation
	}
	return s.conversation, nil
}

func (s *historicalChatRestoreStore) ConversationBranch(
	_ context.Context,
	conversationID, branchID string,
) (domain.ConversationBranch, error) {
	if s.activeBranch.ConversationID != conversationID || s.activeBranch.ID != branchID {
		return domain.ConversationBranch{}, domain.ErrNoConversationBranch
	}
	return s.activeBranch, nil
}

func (l *recordingLauncher) SupportsChat(_ domain.AgentHarness) bool { return true }

func (l *recordingLauncher) PreflightChat(
	_ context.Context,
	harness domain.AgentHarness,
	permissions ports.PermissionMode,
	_ agentpolicy.Decision,
) error {
	l.preflighted = append(l.preflighted, harness)
	l.preflightPermissions = append(l.preflightPermissions, permissions)
	return l.preflightErr
}

func prepareTestChatStart(ctx context.Context, cfg ChatStart) (ChatStart, error) {
	if cfg.PrepareControllerEnv == nil {
		return cfg, nil
	}
	env, err := cfg.PrepareControllerEnv(ctx, cfg.ExpectedControllerOwner, cfg.Harness)
	if err != nil {
		return cfg, err
	}
	cfg.Env = env
	return cfg, nil
}

func (l *recordingLauncher) StartChat(ctx context.Context, cfg ChatStart) (ChatStarted, error) {
	var err error
	cfg, err = prepareTestChatStart(ctx, cfg)
	if err != nil {
		return ChatStarted{}, err
	}
	l.started = append(l.started, cfg)
	if l.beforeStart != nil {
		l.beforeStart(cfg)
	}
	if l.startErr != nil {
		return ChatStarted{}, l.startErr
	}
	started := ChatStarted{
		LiveReconnect:          l.liveReconnect,
		ProviderConversationID: "thread-1",
		ControllerGeneration:   "gen-1",
		ProviderBoundary:       l.providerBoundary,
	}
	if cfg.ControllerGeneration != "" {
		started.ControllerGeneration = cfg.ControllerGeneration
	}
	if cfg.ControllerReady != nil {
		if _, err := cfg.ControllerReady(started); err != nil {
			return ChatStarted{}, err
		}
	}
	if l.afterReady != nil {
		l.afterReady()
	}
	return started, nil
}

func (l *recordingLauncher) StartChatTurn(_ context.Context, _ domain.SessionID, text string) (string, error) {
	l.turns = append(l.turns, text)
	return "turn-1", l.turnErr
}

func (l *recordingLauncher) RelaySessionChatTurn(_ context.Context, _ domain.SessionID, text, clientMessageID string, options ports.MessageDeliveryOptions) (string, error) {
	l.relayed = append(l.relayed, text)
	l.relayIDs = append(l.relayIDs, clientMessageID)
	l.relayOptions = append(l.relayOptions, options)
	return "turn-relay", l.turnErr
}

func (l *recordingLauncher) StopChat(_ context.Context, id domain.SessionID) error { //nolint:unparam

	l.stopped = append(l.stopped, id)
	return nil
}

func (l *recordingLauncher) HasLiveChatController(domain.SessionID) bool {
	return l.live
}

func (l *recordingLauncher) RunBackgroundTask(_ context.Context, harness domain.AgentHarness, cfg ports.ChatStartConfig, prompt string) (string, error) {
	l.backgroundHarnesses = append(l.backgroundHarnesses, harness)
	l.background = append(l.background, cfg)
	l.backgroundPrompts = append(l.backgroundPrompts, prompt)
	return "Generated title", nil
}

func (l *recordingLauncher) ArmChatHandoff(_ context.Context, id domain.SessionID, policy domain.SessionInterfaceTransitionPolicy) error {
	l.armed = append(l.armed, id)
	l.armPolicy = append(l.armPolicy, policy)
	return nil
}

func (l *recordingLauncher) PrepareChatHandoff(_ context.Context, id domain.SessionID, policy domain.SessionInterfaceTransitionPolicy) error {
	l.prepared = append(l.prepared, id)
	l.preparePolicy = append(l.preparePolicy, policy)
	return nil
}

func (l *recordingLauncher) AbortChatHandoff(id domain.SessionID) {
	l.aborted = append(l.aborted, id)
}

func TestChatSpawnPersistsResolvedEffort(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name     string
		override bool
		want     string
	}{
		{name: "project default", want: "high"},
		{name: "explicit provider default", override: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			launcher := &recordingLauncher{}
			m, st, _ := newChatManager(launcher)
			project := st.projects[string(chatTestProject)]
			project.Config.AgentConfig.Effort = "high"
			project.Config.Worker.Harness = domain.HarnessCodex
			st.projects[string(chatTestProject)] = project

			rec, _, _, err := m.Spawn(context.Background(), ports.SpawnConfig{
				ProjectID: chatTestProject, Kind: domain.KindWorker, Harness: domain.HarnessCodex,
				RequestedMode: domain.SessionModeChat, EffortOverride: tt.override,
			})
			if err != nil {
				t.Fatalf("Spawn: %v", err)
			}
			if rec.Metadata.Effort != tt.want || launcher.started[0].Effort != tt.want {
				t.Fatalf("effort metadata/start = %q/%q, want %q", rec.Metadata.Effort, launcher.started[0].Effort, tt.want)
			}
		})
	}
}

type generationClaimFailureLauncher struct {
	*recordingLauncher
	store      *fakeStore
	generation string
	err        error
}

func (l *generationClaimFailureLauncher) StartChat(ctx context.Context, cfg ChatStart) (ChatStarted, error) {
	var prepareErr error
	cfg, prepareErr = prepareTestChatStart(ctx, cfg)
	if prepareErr != nil {
		return ChatStarted{}, prepareErr
	}
	l.started = append(l.started, cfg)
	rec := l.store.sessions[cfg.SessionID]
	rec.Metadata.ControllerGeneration = l.generation
	rec.UpdatedAt = rec.UpdatedAt.Add(time.Second)
	l.store.sessions[cfg.SessionID] = rec
	return ChatStarted{}, l.err
}

type recordingHibernator struct {
	*recordingLauncher
	calls []domain.SessionID
}

func (h *recordingHibernator) HibernateChat(_ context.Context, id domain.SessionID) (bool, error) {
	h.calls = append(h.calls, id)
	return true, nil
}

// A chat spawn must persist its mode and provider handle, start no runtime, and
// deliver the initial prompt as a turn.
func TestChatSpawnStartsControllerAndNoRuntime(t *testing.T) {
	t.Parallel()

	launcher := &recordingLauncher{}
	mgr, _, runtime := newChatManager(launcher)

	rec, _, _, err := mgr.Spawn(context.Background(), ports.SpawnConfig{
		ProjectID:     chatTestProject,
		Kind:          domain.KindOrchestrator,
		Harness:       domain.HarnessCodex,
		Prompt:        "coordinate the work",
		RequestedMode: domain.SessionModeChat,
	})
	if err != nil {
		t.Fatalf("Spawn: %v", err)
	}

	if rec.Mode != domain.SessionModeChat {
		t.Fatalf("mode = %q, want chat", rec.Mode)
	}
	if runtime.created != 0 {
		t.Fatalf("a chat spawn created %d terminal runtimes, want 0", runtime.created)
	}
	if len(launcher.started) != 1 {
		t.Fatalf("started %d controllers, want 1", len(launcher.started))
	}

	start := launcher.started[0]
	if start.WorkspacePath == "" {
		t.Error("controller started with no workspace path")
	}
	if start.DataDir != "/tallpine-test-data" {
		t.Errorf("controller data dir = %q, want manager-owned data dir", start.DataDir)
	}
	// The controller must receive the session env, which is what carries the
	// HookPATH pin in production and is how the agent's own shell commands find
	// `tallpine` — the mechanism an orchestrator delegates through.
	//
	// The PATH value itself is not asserted here: HookPATH deliberately declines
	// to pin when the running binary is not named "tp", which is always the case
	// under `go test`. That the pin works end to end was verified against a real
	// app-server with a fake `tallpine` on an injected PATH.
	if start.Env == nil {
		t.Error("controller started with no environment; the agent could not resolve `tallpine`")
	}
	if start.Env[EnvSessionID] == "" {
		t.Errorf("controller env missing %s; session-scoped hooks would not identify the session", EnvSessionID)
	}

	// The provider handle must be persisted, or a restart cannot resume.
	if rec.Metadata.ProviderConversationID != "thread-1" {
		t.Errorf("provider conversation id = %q", rec.Metadata.ProviderConversationID)
	}
	if rec.Metadata.ControllerGeneration != "gen-1" {
		t.Errorf("controller generation = %q", rec.Metadata.ControllerGeneration)
	}
	// A chat session has no agent pane; leaving these empty is what stops the
	// reaper probing for a terminal that never existed.
	if rec.Metadata.RuntimeHandleID != "" || rec.Metadata.RuntimeLaunchID != "" {
		t.Errorf("chat session carries runtime handles: handle=%q launch=%q",
			rec.Metadata.RuntimeHandleID, rec.Metadata.RuntimeLaunchID)
	}

	if len(launcher.turns) != 1 || launcher.turns[0] == "" {
		t.Fatalf("initial prompt was not delivered as a turn: %v", launcher.turns)
	}
}

func TestChatSpawnPersistsBrowserCapabilityBeforeControllerStart(t *testing.T) {
	t.Parallel()

	launcher := &recordingLauncher{}
	mgr, store, runtime := newChatManager(launcher)
	mgr.browserCapabilities = &scriptedBrowserCapabilities{issues: []browserCapabilityIssue{{
		token: "chat-token", verifier: "chat-verifier",
	}}}
	project := store.projects[string(chatTestProject)]
	project.Config.Env = map[string]string{
		EnvBrowserCapability:        "project-token",
		EnvBrowserRuntimeToken:      "runtime-secret",
		EnvBrowserRuntimeTokenStdin: "1",
	}
	store.projects[string(chatTestProject)] = project
	launcher.beforeStart = func(cfg ChatStart) {
		stored := store.sessions[cfg.SessionID]
		if got := stored.Metadata.BrowserCapabilityVerifier; got != "chat-verifier" {
			t.Fatalf("verifier at controller start = %q, want chat-verifier", got)
		}
	}

	rec, _, _, err := mgr.Spawn(context.Background(), ports.SpawnConfig{
		ProjectID:     chatTestProject,
		Kind:          domain.KindWorker,
		Harness:       domain.HarnessCodex,
		RequestedMode: domain.SessionModeChat,
	})
	if err != nil {
		t.Fatalf("Spawn: %v", err)
	}
	if runtime.created != 0 {
		t.Fatalf("Chat spawn created %d terminal runtimes", runtime.created)
	}
	start := launcher.started[0]
	if got := start.Env[EnvBrowserCapability]; got != "chat-token" {
		t.Fatalf("controller capability = %q, want issued token", got)
	}
	if start.Env[EnvBrowserRuntimeToken] != "" || start.Env[EnvBrowserRuntimeTokenStdin] != "" {
		t.Fatalf("browser runtime secrets reached Chat controller: token=%q stdin=%q",
			start.Env[EnvBrowserRuntimeToken], start.Env[EnvBrowserRuntimeTokenStdin])
	}
	if got := rec.Metadata.BrowserCapabilityVerifier; got != "chat-verifier" {
		t.Fatalf("committed verifier = %q, want chat-verifier", got)
	}
}

func TestChatStartsPassTheTallpineToolServerWithOnlyDaemonCoordinates(t *testing.T) {
	t.Parallel()

	launcher := &recordingLauncher{}
	mgr, store, _ := newChatManager(launcher)
	mgr.executable = func() (string, error) { return "/opt/tallpine/bin/tallpine", nil }
	mgr.runFilePath = "/tallpine-test/running.json"
	mgr.browserCapabilities = &scriptedBrowserCapabilities{issues: []browserCapabilityIssue{
		{token: "spawn-token", verifier: "spawn-verifier"}, {token: "restore-token", verifier: "restore-verifier"},
	}}
	project := store.projects[string(chatTestProject)]
	project.Config.Env = map[string]string{"PROJECT_TOKEN": "secret"}
	store.projects[string(chatTestProject)] = project
	ctx := context.Background()

	rec, _, _, err := mgr.Spawn(ctx, ports.SpawnConfig{
		ProjectID: chatTestProject, Kind: domain.KindWorker, Harness: domain.HarnessCodex, RequestedMode: domain.SessionModeChat,
	})
	if err != nil {
		t.Fatalf("Spawn: %v", err)
	}
	if _, err := mgr.Kill(ctx, rec.ID); err != nil {
		t.Fatalf("Kill: %v", err)
	}
	if _, err := mgr.RestoreWithMode(ctx, rec.ID); err != nil {
		t.Fatalf("RestoreWithMode: %v", err)
	}

	want := []ports.ChatMCPServerConfig{{
		Name: "tallpine", Type: "stdio", Command: "/opt/tallpine/bin/tallpine", Args: []string{"mcp"},
		Env: map[string]string{EnvSessionID: string(rec.ID), EnvRunFile: "/tallpine-test/running.json", EnvDataDir: mgr.dataDir},
	}}
	if mgr.dataDir == "" {
		t.Fatal("test manager has no data dir")
	}
	if len(launcher.started) != 2 || launcher.started[1].ProviderConversationID == "" {
		t.Fatalf("want a spawn and a resume, got %d starts", len(launcher.started))
	}
	for i, start := range launcher.started {
		// The agent's own env carries the capability; the tool server never does.
		if start.Env[EnvBrowserCapability] == "" || !reflect.DeepEqual(start.MCPServers, want) {
			t.Fatalf("start %d: MCPServers = %+v, want %+v", i, start.MCPServers, want)
		}
	}
}

func TestChatSpawnCommitsReservedProviderBoundaryWithLifecycleOwner(t *testing.T) {
	t.Parallel()

	boundary := &domain.ConversationBranch{
		ID: "fresh-provider-boundary", ConversationID: "project-conversation", SessionID: "mer-1",
		ProviderConversationID: "thread-1", ParentBranchID: "source-provider-boundary",
		ProviderScopeID: "fresh-provider-boundary",
	}
	launcher := &recordingLauncher{providerBoundary: boundary}
	mgr, _, _ := newChatManager(launcher)
	lcm := mgr.lcm.(*fakeLCM)

	if _, _, _, err := mgr.Spawn(context.Background(), ports.SpawnConfig{
		ProjectID: chatTestProject, Kind: domain.KindOrchestrator, Harness: domain.HarnessCodex,
		RequestedMode: domain.SessionModeChat,
	}); err != nil {
		t.Fatalf("Spawn: %v", err)
	}
	if len(lcm.chatBoundaries) != 1 || lcm.chatBoundaries[0].ID != boundary.ID {
		t.Fatalf("lifecycle Chat boundaries = %+v, want %q", lcm.chatBoundaries, boundary.ID)
	}
	if lcm.completed != 1 {
		t.Fatalf("completed lifecycle launches = %d, want 1 atomic Chat commit", lcm.completed)
	}
}

func TestChatSpawnAppliesRequestAgentConfigOverProjectDefaults(t *testing.T) {
	t.Parallel()

	launcher := &recordingLauncher{}
	mgr, store, _ := newChatManager(launcher)
	project := store.projects[string(chatTestProject)]
	project.Config.AgentConfig.Model = "project-model"
	store.projects[string(chatTestProject)] = project

	_, _, _, err := mgr.Spawn(context.Background(), ports.SpawnConfig{
		ProjectID:     chatTestProject,
		Kind:          domain.KindWorker,
		Harness:       domain.HarnessCodex,
		AgentConfig:   ports.AgentConfig{Model: "request-model"},
		RequestedMode: domain.SessionModeChat,
	})
	if err != nil {
		t.Fatalf("Spawn: %v", err)
	}
	if len(launcher.started) != 1 {
		t.Fatalf("started %d controllers, want 1", len(launcher.started))
	}
	if got := launcher.started[0].Model; got != "request-model" {
		t.Fatalf("controller model = %q, want request-model", got)
	}
}

type deadlineConsumingChatLauncher struct {
	*recordingLauncher
	cancel context.CancelFunc
}

func (l *deadlineConsumingChatLauncher) StartChatTurn(_ context.Context, _ domain.SessionID, text string) (string, error) {
	l.turns = append(l.turns, text)
	l.cancel()
	return "", context.DeadlineExceeded
}

func (l *deadlineConsumingChatLauncher) StopChat(ctx context.Context, id domain.SessionID) error {
	l.stopped = append(l.stopped, id)
	<-ctx.Done()
	return ctx.Err()
}

func (l *deadlineConsumingChatLauncher) QueueChatPrompt(_ context.Context, _ domain.SessionID, _ string) (string, error) {
	return "", nil
}

func (l *deadlineConsumingChatLauncher) DrainChatQueue(_ context.Context, _ domain.SessionID) error {
	return nil
}

type hookRecordingAgent struct {
	fakeAgent
	hookErr   error
	hookCalls []ports.WorkspaceHookConfig
}

func (a *hookRecordingAgent) GetAgentHooks(_ context.Context, cfg ports.WorkspaceHookConfig) error {
	a.hookCalls = append(a.hookCalls, cfg)
	return a.hookErr
}

// TestChatSpawnWritesCommandCodeSessionStartHook drives a fresh Chat spawn
// through the real Command Code adapter and asserts the workspace actually
// receives the managed hooks (SessionStart for the TUI lifecycle plus
// PreToolUse/PostToolUse/Stop for activity). The SessionStart hook itself
// never fires under `cmd acp` (issue #6784); Chat standing instructions ride
// the first prompt preamble instead, so this asserts hook installation — not
// Chat delivery.
type suggestionRecordingLauncher struct {
	*recordingLauncher
	source domain.SessionID
	turn   string
}

func (l *suggestionRecordingLauncher) RunPromptSuggestionTask(ctx context.Context, id domain.SessionID, turn string, harness domain.AgentHarness, cfg ports.ChatStartConfig, prompt string) (string, error) {
	l.source, l.turn = id, turn
	return l.RunBackgroundTask(ctx, harness, cfg, prompt)
}

type queuedReceiptLauncher struct {
	*recordingLauncher
	receipt ports.MessageReceipt
}

func (l queuedReceiptLauncher) RelaySessionChatTurnReceipt(context.Context, domain.SessionID, string, string, ports.MessageDeliveryOptions) (ports.MessageReceipt, error) {
	return l.receipt, nil
}
