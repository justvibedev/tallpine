package sessionmanager

import (
	"context"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
)

type fakeAgent struct{}

func (fakeAgent) GetConfigSpec(context.Context) (ports.ConfigSpec, error) {
	return ports.ConfigSpec{}, nil
}
func (fakeAgent) GetLaunchCommand(context.Context, ports.LaunchConfig) ([]string, error) {
	return []string{"launch"}, nil
}
func (fakeAgent) GetPromptDeliveryStrategy(context.Context, ports.LaunchConfig) (ports.PromptDeliveryStrategy, error) {
	return ports.PromptDeliveryInCommand, nil
}
func (fakeAgent) GetAgentHooks(context.Context, ports.WorkspaceHookConfig) error { return nil }
func (fakeAgent) GetRestoreCommand(_ context.Context, cfg ports.RestoreConfig) ([]string, bool, error) {
	if id := cfg.Session.Metadata[ports.MetadataKeyAgentSessionID]; id != "" {
		return []string{"resume", id}, true, nil
	}
	return nil, false, nil
}
func (fakeAgent) SessionInfo(context.Context, ports.SessionRef) (ports.SessionInfo, bool, error) {
	return ports.SessionInfo{}, false, nil
}

type nativeTerminatingAgent struct {
	fakeAgent
	wantID    string
	err       error
	calls     int
	sharedLog *[]string
}

func (a *nativeTerminatingAgent) TerminateNativeSession(_ context.Context, session ports.SessionRef) error {
	a.calls++
	if a.sharedLog != nil {
		*a.sharedLog = append(*a.sharedLog, "TerminateNativeSession")
	}
	if got := session.Metadata[ports.MetadataKeyAgentSessionID]; got != a.wantID {
		return fmt.Errorf("native id = %q, want %q", got, a.wantID)
	}
	return a.err
}

type launchArgvAgent struct {
	fakeAgent
	argv []string
}

type runtimePreparingAgent struct {
	launchArgvAgent
	got ports.WorkspaceHookConfig
}

func (a *runtimePreparingAgent) PrepareRuntimeLaunch(_ context.Context, cfg ports.WorkspaceHookConfig) error {
	a.got = cfg
	if cfg.Env != nil {
		cfg.Env["PROVIDER_RUNTIME_PREPARED"] = "1"
	}
	return nil
}

func (a launchArgvAgent) GetLaunchCommand(context.Context, ports.LaunchConfig) ([]string, error) {
	return a.argv, nil
}

func (a launchArgvAgent) GetRestoreCommand(context.Context, ports.RestoreConfig) ([]string, bool, error) {
	return a.argv, true, nil
}

type supervisedLaunchAgent struct{ launchArgvAgent }

func (supervisedLaunchAgent) ExitDetectionMode() ports.AgentExitDetectionMode {
	return ports.AgentExitDetectionSupervisor
}

// fakeAgents resolves every harness to the same fakeAgent.
type fakeAgents struct{}

func (fakeAgents) Agent(domain.AgentHarness) (ports.Agent, bool) { return fakeAgent{}, true }

// recordingAgent captures the LaunchConfig it is handed so a test can assert the
// session manager resolved and forwarded a project's agent config.
type recordingAgent struct {
	fakeAgent
	lastConfig   ports.AgentConfig
	lastLaunch   ports.LaunchConfig
	lastRestore  ports.RestoreConfig
	launchCalls  int
	restoreCalls int
}

type launchAuthAgent struct {
	*recordingAgent
	status     ports.AgentAuthStatus
	workingDir string
	env        map[string]string
}

func (a *launchAuthAgent) ValidateLaunchAuth(_ context.Context, workingDir string, env map[string]string) (ports.AgentAuthStatus, error) {
	a.workingDir = workingDir
	a.env = maps.Clone(env)
	return a.status, nil
}

func (a *recordingAgent) GetLaunchCommand(_ context.Context, cfg ports.LaunchConfig) ([]string, error) {
	a.launchCalls++
	a.lastConfig = cfg.Config
	a.lastLaunch = cfg
	return []string{"launch"}, nil
}

func (a *recordingAgent) GetRestoreCommand(_ context.Context, cfg ports.RestoreConfig) ([]string, bool, error) {
	a.restoreCalls++
	a.lastConfig = cfg.Config
	a.lastRestore = cfg
	// Mirror real adapters: with no native agent-session id to resume, signal
	// "cannot restore" so the manager falls back to a fresh launch.
	if cfg.Session.Metadata[ports.MetadataKeyAgentSessionID] == "" {
		return nil, false, nil
	}
	return []string{"resume"}, true, nil
}

type afterStartAgent struct {
	*recordingAgent
}

type selectingAfterStartAgent struct{ afterStartAgent }

type selectingInteractiveAgent struct{ selectingAfterStartAgent }

func (selectingInteractiveAgent) PrepareNativeRestore(context.Context, ports.RestoreConfig) (ports.NativeRestoreInitialization, error) {
	return nil, ports.ErrNativeHistoryUnavailable
}

func (selectingAfterStartAgent) AfterStartCommand(_ context.Context, cfg ports.LaunchConfig) (string, error) {
	return "/model " + cfg.Config.Model, nil
}

func (selectingAfterStartAgent) AfterStartCommandApplied(cfg ports.LaunchConfig, output string) bool {
	return strings.Contains(output, "model → "+cfg.Config.Model)
}

func (a afterStartAgent) GetPromptDeliveryStrategy(context.Context, ports.LaunchConfig) (ports.PromptDeliveryStrategy, error) {
	return ports.PromptDeliveryAfterStart, nil
}

type readinessAgent struct {
	afterStartAgent
	hints ports.PromptReadinessHints
}

func (a readinessAgent) PromptReadinessHints(context.Context, ports.LaunchConfig) (ports.PromptReadinessHints, error) {
	return a.hints, nil
}

type composedAfterStartAgent struct {
	afterStartAgent
	buildCalls int
}

func (a *composedAfterStartAgent) BuildAfterStartPrompt(_ context.Context, cfg ports.LaunchConfig) (string, error) {
	a.buildCalls++
	return "STANDING:\n" + cfg.SystemPrompt + "\nTASK:\n" + cfg.Prompt, nil
}

type promptStrategyErrorAgent struct {
	*recordingAgent
	err error
}

func (a promptStrategyErrorAgent) GetPromptDeliveryStrategy(context.Context, ports.LaunchConfig) (ports.PromptDeliveryStrategy, error) {
	return "", a.err
}

type singleAgent struct{ agent ports.Agent }

func (s singleAgent) Agent(domain.AgentHarness) (ports.Agent, bool) { return s.agent, true }

type scratchHookAgent struct {
	fakeAgent
}

func (a *scratchHookAgent) GetAgentHooks(_ context.Context, cfg ports.WorkspaceHookConfig) error {
	dir := filepath.Join(cfg.WorkspacePath, ".claude")
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "settings.local.json"), []byte("{}"), 0o600)
}

func (a *scratchHookAgent) GetLaunchCommand(context.Context, ports.LaunchConfig) ([]string, error) {
	return []string{"missing-agent"}, nil
}

type scratchHookAfterStartAgent struct {
	scratchHookAgent
}

func (a *scratchHookAfterStartAgent) GetLaunchCommand(context.Context, ports.LaunchConfig) ([]string, error) {
	return []string{"agent"}, nil
}

func (a *scratchHookAfterStartAgent) GetPromptDeliveryStrategy(context.Context, ports.LaunchConfig) (ports.PromptDeliveryStrategy, error) {
	return ports.PromptDeliveryAfterStart, nil
}

type cleaningAgent struct {
	fakeAgent
	cleanupCalls   int
	cleanupConfigs []ports.WorkspaceHookConfig
	sharedLog      *[]string
}

func (a *cleaningAgent) CleanupWorkspace(_ context.Context, cfg ports.WorkspaceHookConfig) error {
	a.cleanupCalls++
	a.cleanupConfigs = append(a.cleanupConfigs, cfg)
	if a.sharedLog != nil {
		*a.sharedLog = append(*a.sharedLog, "CleanupWorkspace:"+cfg.WorkspacePath)
	}
	return nil
}

type hookErrorCleaningAgent struct {
	cleaningAgent
	hookErr error
}

func (a *hookErrorCleaningAgent) GetAgentHooks(context.Context, ports.WorkspaceHookConfig) error {
	return a.hookErr
}

type envAugmentingAgent struct {
	fakeAgent
	key   string
	value string
}

func (a envAugmentingAgent) AugmentRuntimeEnv(env map[string]string, dataDir string) {
	env[a.key] = filepath.Join(dataDir, a.value)
}

// alwaysResumeAgent mimics Claude Code: it pins a deterministic session id, so
// GetRestoreCommand can resume any session even with no captured agentSessionId
// and no prompt.
type alwaysResumeAgent struct{ fakeAgent }

func (alwaysResumeAgent) GetRestoreCommand(_ context.Context, cfg ports.RestoreConfig) ([]string, bool, error) {
	return []string{"resume", cfg.Session.ID}, true, nil
}

// missingAgents resolves no harness, simulating a typo'd or unregistered agent.
type missingAgents struct{}

func (missingAgents) Agent(domain.AgentHarness) (ports.Agent, bool) { return nil, false }
func testRoleAgents() domain.ProjectConfig {
	return domain.ProjectConfig{
		Worker:       domain.RoleOverride{Harness: domain.HarnessClaudeCode},
		Orchestrator: domain.RoleOverride{Harness: domain.HarnessClaudeCode},
	}
}

// lostConversationAgent reserves a native id but reports that no conversation
// was ever persisted behind it — a session torn down before its first turn, or
// one whose switch away failed after the source had already stopped.
type lostConversationAgent struct{ *recordingAgent }

func (lostConversationAgent) NativeConversationExists(
	context.Context, ports.SessionRef, string, map[string]string,
) (bool, error) {
	return false, nil
}

type lostComposedAfterStartAgent struct{ *composedAfterStartAgent }

func (lostComposedAfterStartAgent) NativeConversationExists(
	context.Context, ports.SessionRef, string, map[string]string,
) (bool, error) {
	return false, nil
}

type lostDerivedConversationAgent struct {
	fakeAgent
	probedID string
}

func (*lostDerivedConversationAgent) GetRestoreCommand(
	context.Context, ports.RestoreConfig,
) ([]string, bool, error) {
	return []string{"resume", "derived-but-empty"}, true, nil
}

func (*lostDerivedConversationAgent) NativeConversationID(
	context.Context, ports.SessionRef, domain.SessionMode, string,
) (string, bool, error) {
	return "derived-but-empty", true, nil
}

func (a *lostDerivedConversationAgent) NativeConversationExists(
	_ context.Context, _ ports.SessionRef, conversationID string, _ map[string]string,
) (bool, error) {
	a.probedID = conversationID
	return false, nil
}

type preLaunchRecordingAgent struct {
	*recordingAgent
	preLaunch ports.LaunchConfig
}

func (a *preLaunchRecordingAgent) PreLaunch(_ context.Context, cfg ports.LaunchConfig) error {
	a.preLaunch = cfg
	a.preLaunch.Env = maps.Clone(cfg.Env)
	return nil
}

// signalingAgent is a fakeAgent that advertises BOTH a prompt-submit and a
// blocked activity signal, so Manager.Send runs confirmActive for its harness
// (see ports.SubmitActivitySignaler and ports.BlockedActivitySignaler).
type signalingAgent struct{ fakeAgent }

func (signalingAgent) EmitsSubmitActivity() bool  { return true }
func (signalingAgent) EmitsBlockedActivity() bool { return true }

type semanticSignalingAgent struct{ signalingAgent }

func (semanticSignalingAgent) EmitsSemanticMessageAcceptance() bool { return true }

type startupReadySignalingAgent struct{ fakeAgent }

func (startupReadySignalingAgent) FirstSignalProvesInputReady() bool { return true }

// submitOnlyAgent advertises a prompt-submit signal but NOT a blocked one — a
// harness like goose/opencode/agy that submits yet installs no permission hook.
// confirmActive must refuse to nudge it (it could Enter into a decision the
// harness cannot report).
type submitOnlyAgent struct{ fakeAgent }

func (submitOnlyAgent) EmitsSubmitActivity() bool  { return true }
func (submitOnlyAgent) EmitsBlockedActivity() bool { return false }
