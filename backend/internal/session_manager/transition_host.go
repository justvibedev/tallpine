package sessionmanager

import (
	"context"
	"log/slog"
	"time"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
	"tallpine.eu/tallpine/backend/internal/session_manager/transition"
)

// InterfaceTransitionStatus is the controller-facing view used by desktop and
// mobile to decide whether to draw the switch and to render any durable attempt.
type InterfaceTransitionStatus = transition.Status

// transition returns the Manager's interface-transition engine, binding it on
// first use so Managers built without New (tests) still get a usable engine.
func (m *Manager) transition() *transition.Engine {
	m.transitionOnce.Do(func() { m.transitionEngine.Bind(transitionHost{m}) })
	return &m.transitionEngine
}

// InterfaceTransitionStatus reports target availability plus the latest durable
// attempt. See transition.Engine.Status.
func (m *Manager) InterfaceTransitionStatus(ctx context.Context, id domain.SessionID) (InterfaceTransitionStatus, error) {
	return m.transition().Status(ctx, id)
}

// StartInterfaceTransition durably claims the session and starts the handoff in
// the background. See transition.Engine.Start.
func (m *Manager) StartInterfaceTransition(
	ctx context.Context,
	id domain.SessionID,
	target domain.SessionMode,
	policy domain.SessionInterfaceTransitionPolicy,
	historyPolicy domain.SessionInterfaceTransitionHistoryPolicy,
) (domain.SessionInterfaceTransition, error) {
	return m.transition().Start(ctx, id, target, policy, historyPolicy)
}

// CancelInterfaceTransition cancels only while the source controller is still
// intact. See transition.Engine.Cancel.
func (m *Manager) CancelInterfaceTransition(ctx context.Context, id domain.SessionID) error {
	return m.transition().Cancel(ctx, id)
}

// AcknowledgeInterfaceTransitionNotice records that a failed/recovered handoff
// notice has been seen. See transition.Engine.AcknowledgeNotice.
func (m *Manager) AcknowledgeInterfaceTransitionNotice(
	ctx context.Context,
	id domain.SessionID,
	transitionID string,
) (domain.SessionInterfaceTransition, error) {
	return m.transition().AcknowledgeNotice(ctx, id, transitionID)
}

func (m *Manager) startTransitionTarget(
	ctx context.Context,
	id domain.SessionID,
	transitionID string,
	fresh, requireNativeHistory bool,
	historyPolicy domain.SessionInterfaceTransitionHistoryPolicy,
) error {
	ctx, cancel := context.WithTimeout(ctx, interfaceTransitionStepLimit)
	defer cancel()
	rec, ok, err := m.store.GetSession(ctx, id)
	if err != nil {
		return err
	}
	if !ok {
		return ErrNotFound
	}
	project, err := m.loadProject(ctx, rec.ProjectID)
	if err != nil {
		return err
	}
	ws := workspaceInfo(rec)
	// A genuinely fresh target has nothing to replay. Every resumed TUI -> Chat
	// handoff must import native history before activation; rollback and ordinary
	// daemon restore deliberately use the normal context-resume policy.
	generation := ""
	if !fresh {
		generation, err = m.turnFallbackHandoffGeneration(ctx, rec, transitionID)
		if err != nil {
			return err
		}
	}
	_, err = m.relaunchSessionWithPolicyAndGeneration(
		ctx, "switch interface", rec, project, ws, nil,
		fresh, requireNativeHistory && !fresh, generation, historyPolicy, nil,
	)
	return err
}

func (m *Manager) turnFallbackHandoffGeneration(ctx context.Context, rec domain.SessionRecord, transitionID string) (string, error) {
	if store, ok := m.store.(interface {
		TurnFallbackHandoffGeneration(context.Context, domain.SessionID, domain.SessionControllerOwner, string) (string, error)
	}); ok {
		return store.TurnFallbackHandoffGeneration(ctx, rec.ID, rec.ControllerOwner(), transitionID)
	}
	return "", nil
}

// transitionHost is the Manager side of transition.Host. Every method reads the
// Manager's live fields, so tests that swap a dependency after New still reach
// the engine.
type transitionHost struct{ m *Manager }

var _ transition.Host = transitionHost{}

func (h transitionHost) Store() transition.SessionReader { return h.m.store }
func (h transitionHost) Logger() *slog.Logger            { return h.m.logger }
func (h transitionHost) Now() time.Time                  { return h.m.clock() }
func (h transitionHost) NewLaunchID() string             { return h.m.newLaunchID() }

func (h transitionHost) ChatSupported(harness domain.AgentHarness) bool {
	return h.m.chat != nil && h.m.chat.SupportsChat(harness)
}

func (h transitionHost) ChatAvailable() bool { return h.m.chat != nil }

func (h transitionHost) ChatHandoff() (transition.ChatHandoffLauncher, bool) {
	handoff, ok := h.m.chat.(transition.ChatHandoffLauncher)
	return handoff, ok
}

func (h transitionHost) PreflightTarget(ctx context.Context, rec domain.SessionRecord, tr domain.SessionInterfaceTransition) error {
	return h.m.preflightInterfaceTarget(ctx, rec, tr)
}

func (h transitionHost) PreflightAccountTarget(ctx context.Context, rec domain.SessionRecord, tr domain.SessionInterfaceTransition) error {
	return h.m.preflightAccountTarget(ctx, rec, tr)
}

func (h transitionHost) HandoffNativeConversationID(ctx context.Context, rec domain.SessionRecord) (string, error) {
	return h.m.handoffNativeConversationID(ctx, rec)
}

func (h transitionHost) ResolveNativeConversationID(ctx context.Context, rec domain.SessionRecord) (string, error) {
	resolvedID, handoff, err := h.m.nativeConversationID(ctx, rec)
	if err == nil {
		resolvedID, err = h.m.persistedNativeConversationID(ctx, rec, resolvedID, handoff)
	}
	return resolvedID, err
}

func (h transitionHost) BeginTerminalInputDrain(rec domain.SessionRecord) (time.Time, func()) {
	return h.m.beginTerminalInputDrain(rec)
}

func (h transitionHost) PrepareSourceHandoff(ctx context.Context, rec domain.SessionRecord, policy domain.SessionInterfaceTransitionPolicy, lastTerminalInputAt time.Time) error {
	return h.m.prepareSourceHandoff(ctx, rec, policy, lastTerminalInputAt)
}

func (h transitionHost) AbortSourceHandoff(tr domain.SessionInterfaceTransition) {
	h.m.abortSourceHandoff(tr)
}

func (h transitionHost) StopControllerConclusive(rec domain.SessionRecord) error {
	return h.m.stopSourceControllerConclusive(rec)
}

func (h transitionHost) PrepareHandoffStorage(ctx context.Context, rec domain.SessionRecord, tr domain.SessionInterfaceTransition) error {
	m := h.m
	bridge, ok := m.agents.Agent(rec.Harness)
	if !ok || tr.NativeConversationID == "" || tr.AccountMove() {
		return nil
	}
	storageBridge, supported := bridge.(ports.AgentInterfaceHandoffStorageBridge)
	if !supported {
		return nil
	}
	project, projectErr := m.loadProject(ctx, rec.ProjectID)
	if projectErr != nil {
		return projectErr
	}
	env := m.runtimeEnv(rec.ID, rec.ProjectID, rec.IssueID, project.Config.Env)
	m.augmentAgentRuntimeEnv(bridge, env)
	return storageBridge.PrepareInterfaceHandoffStorage(ctx, ports.SessionRef{
		ID: string(rec.ID), WorkspacePath: rec.Metadata.WorkspacePath,
		Metadata: map[string]string{ports.MetadataKeyAgentSessionID: tr.NativeConversationID},
	}, tr.SourceMode, tr.TargetMode, tr.NativeConversationID, env)
}

func (h transitionHost) StartTarget(ctx context.Context, id domain.SessionID, transitionID string, fresh, requireNativeHistory bool, historyPolicy domain.SessionInterfaceTransitionHistoryPolicy) error {
	return h.m.startTransitionTarget(ctx, id, transitionID, fresh, requireNativeHistory, historyPolicy)
}

func (h transitionHost) DestroyRuntime(ctx context.Context, handle ports.RuntimeHandle) error {
	return h.m.runtime.Destroy(ctx, handle)
}

func (h transitionHost) Send(ctx context.Context, id domain.SessionID, message, clientMessageID string, options ports.MessageDeliveryOptions) error {
	return h.m.send(ctx, id, message, clientMessageID, options)
}

func (h transitionHost) Lifecycle() transition.ControllerEpochs {
	if h.m.lcm == nil {
		return nil
	}
	return h.m.lcm
}

func (h transitionHost) SetAccountOverride(id domain.SessionID, accountID string) {
	h.m.setAccountOverride(id, accountID)
}

func (h transitionHost) ClearAccountOverride(id domain.SessionID) { h.m.clearAccountOverride(id) }

func (h transitionHost) CommitSessionAccount(ctx context.Context, id domain.SessionID, harness domain.AgentHarness, accountID string) error {
	return h.m.agentAccounts.CommitSession(ctx, id, harness, accountID)
}

func (h transitionHost) SessionAccountID(ctx context.Context, id domain.SessionID, harness domain.AgentHarness) (string, bool, error) {
	if h.m.agentAccounts == nil {
		return "", false, nil
	}
	accountID, err := h.m.agentAccounts.SessionAccountID(ctx, id, harness)
	return accountID, true, err
}

func (h transitionHost) NotifyAccountMoved(harness domain.AgentHarness) {
	h.m.notifyAccountMoved(harness)
}

func (h transitionHost) MarkAccountSwitch(ctx context.Context, rec domain.SessionRecord, tr domain.SessionInterfaceTransition) {
	h.m.markAccountSwitch(ctx, rec, tr)
}

// BeginRecovery rebuilds the session's input/reaper fence before recovery
// serves or restores anything; it shares agentOpMu with every other operation.
func (h transitionHost) BeginRecovery(id domain.SessionID, transitionID string) (<-chan struct{}, string, bool) {
	m := h.m
	m.agentOpMu.Lock()
	operation := m.agentOperations[id]
	if operation != "" && operation != agentOperationInterfaceRecovery {
		if m.deferredInterfaceRecovery == nil {
			m.deferredInterfaceRecovery = make(map[domain.SessionID]string)
		}
		m.deferredInterfaceRecovery[id] = transitionID
		m.agentOpMu.Unlock()
		return nil, string(operation), false
	}
	m.agentOperations[id] = agentOperationInterfaceRecovery
	delete(m.deferredInterfaceRecovery, id)
	drained := m.inputDrained[id]
	m.agentOpMu.Unlock()
	return drained, "", true
}

func (h transitionHost) EndRecovery(id domain.SessionID) {
	h.m.endAgentOperation(id, agentOperationInterfaceRecovery)
}
