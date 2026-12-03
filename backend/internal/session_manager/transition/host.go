package transition

import (
	"context"
	"log/slog"
	"time"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
)

// Host is what the engine needs from the Session Manager: the session store,
// the controllers it stops and starts, and the per-session gates it shares with
// every other session operation. The Manager implements it with an adapter, so
// each method is an existing Manager operation, not a copy of it.
type Host interface {
	// Store returns the Manager's session store. The engine type-asserts it to
	// Store for the durable transition rows, as the Manager did.
	Store() SessionReader
	Logger() *slog.Logger
	// Now is the Manager clock.
	Now() time.Time
	NewLaunchID() string

	// ChatSupported reports a configured Chat service that supports harness.
	ChatSupported(harness domain.AgentHarness) bool
	// ChatAvailable reports a configured Chat service.
	ChatAvailable() bool
	// ChatHandoff returns the Chat service's handoff fence, when it has one.
	ChatHandoff() (ChatHandoffLauncher, bool)

	// PreflightTarget checks the target interface can start for rec.
	PreflightTarget(ctx context.Context, rec domain.SessionRecord, transition domain.SessionInterfaceTransition) error
	// PreflightAccountTarget checks the target account of an account move.
	PreflightAccountTarget(ctx context.Context, rec domain.SessionRecord, transition domain.SessionInterfaceTransition) error
	// HandoffNativeConversationID resolves the native conversation id a switch
	// carries, failing when the harness cannot hand it over.
	HandoffNativeConversationID(ctx context.Context, rec domain.SessionRecord) (string, error)
	// ResolveNativeConversationID re-resolves the current native conversation
	// after drain and returns the id the target must resume.
	ResolveNativeConversationID(ctx context.Context, rec domain.SessionRecord) (string, error)

	// BeginTerminalInputDrain closes the raw terminal input gate. release is nil
	// when the session has no gate.
	BeginTerminalInputDrain(rec domain.SessionRecord) (lastInputAt time.Time, release func())
	// PrepareSourceHandoff quiesces the source controller.
	PrepareSourceHandoff(ctx context.Context, rec domain.SessionRecord, policy domain.SessionInterfaceTransitionPolicy, lastTerminalInputAt time.Time) error
	// AbortSourceHandoff reopens a fenced Chat source.
	AbortSourceHandoff(transition domain.SessionInterfaceTransition)
	// StopControllerConclusive stops rec's controller and proves it stopped.
	StopControllerConclusive(rec domain.SessionRecord) error
	// PrepareHandoffStorage lets the harness move native storage between
	// interfaces. It returns nil when the harness needs nothing.
	PrepareHandoffStorage(ctx context.Context, rec domain.SessionRecord, transition domain.SessionInterfaceTransition) error
	// StartTarget relaunches the session's committed controller.
	StartTarget(ctx context.Context, id domain.SessionID, transitionID string, fresh, requireNativeHistory bool, historyPolicy domain.SessionInterfaceTransitionHistoryPolicy) error
	// DestroyRuntime clears a runtime registration.
	DestroyRuntime(ctx context.Context, handle ports.RuntimeHandle) error
	// Send delivers one message to the session's live controller.
	Send(ctx context.Context, id domain.SessionID, message, clientMessageID string, options ports.MessageDeliveryOptions) error
	// Lifecycle returns the controller-epoch writer, or nil when none is wired.
	Lifecycle() ControllerEpochs

	SetAccountOverride(id domain.SessionID, accountID string)
	ClearAccountOverride(id domain.SessionID)
	// CommitSessionAccount binds the session to accountID.
	CommitSessionAccount(ctx context.Context, id domain.SessionID, harness domain.AgentHarness, accountID string) error
	// SessionAccountID returns the bound account; known is false when no
	// account registry is wired.
	SessionAccountID(ctx context.Context, id domain.SessionID, harness domain.AgentHarness) (accountID string, known bool, err error)
	NotifyAccountMoved(harness domain.AgentHarness)
	MarkAccountSwitch(ctx context.Context, rec domain.SessionRecord, transition domain.SessionInterfaceTransition)

	// BeginRecovery claims the session's exclusive operation slot for startup
	// recovery of transitionID. When another operation holds it, the recovery is
	// deferred behind that operation: claimed is false and blocking names it.
	// drained, when non-nil, closes once in-flight terminal input finished.
	BeginRecovery(id domain.SessionID, transitionID string) (drained <-chan struct{}, blocking string, claimed bool)
	// EndRecovery releases the slot BeginRecovery claimed.
	EndRecovery(id domain.SessionID)
}

// SessionReader is the part of the session store every transition step reads.
type SessionReader interface {
	GetSession(ctx context.Context, id domain.SessionID) (domain.SessionRecord, bool, error)
}

// Store is optional so the existing narrow Manager Store port and its many
// focused fakes do not grow methods unrelated to their tests. Production's
// SQLite store implements the full capability.
type Store interface {
	CreateSessionInterfaceTransition(context.Context, domain.SessionInterfaceTransition) (domain.SessionInterfaceTransition, bool, error)
	// CreateSessionInterfaceTransitionAfter atomically verifies the exact latest
	// terminal predecessor and claims the next transition. predecessorMatched is
	// false when another saga superseded the user's recovery consent.
	CreateSessionInterfaceTransitionAfter(context.Context, domain.SessionInterfaceTransition, string) (domain.SessionInterfaceTransition, bool, bool, error)
	GetSessionInterfaceTransition(context.Context, string) (domain.SessionInterfaceTransition, bool, error)
	GetActiveSessionInterfaceTransition(context.Context, domain.SessionID) (domain.SessionInterfaceTransition, bool, error)
	GetLatestSessionInterfaceTransition(context.Context, domain.SessionID) (domain.SessionInterfaceTransition, bool, error)
	ListActiveSessionInterfaceTransitions(context.Context) ([]domain.SessionInterfaceTransition, error)
	ListDeliverableSessionInterfaceTransitions(context.Context) ([]domain.SessionInterfaceTransition, error)
	AdvanceSessionInterfaceTransition(context.Context, string, domain.SessionInterfaceTransitionPhase, domain.SessionInterfaceTransitionPhase, string, string, string, time.Time) (bool, error)
	AcknowledgeSessionInterfaceTransitionNotice(context.Context, domain.SessionID, string, time.Time) (domain.SessionInterfaceTransition, bool, error)
	EnqueueSessionInterfaceTransitionMessage(context.Context, string, string, string, time.Time, ports.MessageDeliveryOptions) error
	ListPendingSessionInterfaceTransitionMessages(context.Context, string) ([]domain.SessionInterfaceTransitionMessage, error)
	MarkSessionInterfaceTransitionMessageDelivered(context.Context, int64, time.Time) error
}

// ChatHandoffLauncher is the Chat service's handoff fence.
type ChatHandoffLauncher interface {
	ArmChatHandoff(context.Context, domain.SessionID, domain.SessionInterfaceTransitionPolicy) error
	PrepareChatHandoff(context.Context, domain.SessionID, domain.SessionInterfaceTransitionPolicy) error
	AbortChatHandoff(domain.SessionID)
}

// ControllerEpochs commits and rolls back the session's controller mode.
type ControllerEpochs interface {
	CommitControllerEpoch(ctx context.Context, id domain.SessionID, source, target domain.SessionMode, nativeConversationID string, startFresh bool) (bool, error)
	RestoreControllerEpoch(ctx context.Context, id domain.SessionID, source, target domain.SessionMode, nativeConversationID string, startFresh bool) (bool, error)
}

// store returns the durable transition store, when the session store has one.
func (e *Engine) store() (Store, bool) {
	store, ok := e.host.Store().(Store)
	return store, ok
}
