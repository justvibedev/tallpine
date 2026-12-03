// Package transition switches a session between its Terminal and Chat
// controllers, and between agent accounts. It owns the durable transition saga,
// its in-memory workers, startup recovery and the queued-message outbox. The
// Session Manager supplies sessions and controllers through Host.
package transition

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
	"tallpine.eu/tallpine/backend/internal/session_manager/sessionerr"
)

// Engine runs interface and account transitions for one Manager. Its zero value
// is not usable; call Bind once before any other method.
type Engine struct {
	host Host

	runsMu sync.Mutex
	runs   map[domain.SessionID]*run

	// recoveryMu serializes startup and deferred recovery passes.
	recoveryMu sync.Mutex

	// deliveryWake drives the durable transition-message outbox. A
	// daemon-lifetime worker is started by StartDispatcher; terminal transition
	// paths also make one immediate delivery attempt so tests and in-process
	// callers do not depend on the boot worker.
	deliveryMu        sync.Mutex
	deliveryRunning   bool
	deliveryWake      chan struct{}
	deliveryAttemptMu sync.Mutex
}

type run struct {
	cancel context.CancelFunc
	done   chan struct{}
}

// Bind attaches the engine to its host and allocates its state.
func (e *Engine) Bind(host Host) {
	e.host = host
	e.runs = make(map[domain.SessionID]*run)
	e.deliveryWake = make(chan struct{}, 1)
}

// Live reports a transition worker still running in this process for id.
func (e *Engine) Live(id domain.SessionID) bool {
	e.runsMu.Lock()
	defer e.runsMu.Unlock()
	_, live := e.runs[id]
	return live
}

// Status is the controller-facing view used by desktop and mobile to decide
// whether to draw the switch and to render any durable attempt.
type Status struct {
	Supported  bool
	TargetMode domain.SessionMode
	ReasonCode string
	Reason     string
	Transition *domain.SessionInterfaceTransition
}

// Status reports target availability plus the latest durable attempt. It
// checks native-conversation readiness and preflights a Chat target without
// launching a Chat session, so a missing driver runtime does not leave the
// switch enabled. Launch-time auth and races can still fail after status.
func (e *Engine) Status(
	ctx context.Context,
	id domain.SessionID,
) (Status, error) {
	rec, ok, err := e.host.Store().GetSession(ctx, id)
	if err != nil {
		return Status{}, fmt.Errorf("interface transition status %s: %w", id, err)
	}
	if !ok {
		return Status{}, sessionerr.ErrNotFound
	}
	target := oppositeSessionMode(rec.Mode)
	status := Status{TargetMode: target}
	if rec.IsTerminated {
		status.ReasonCode = "SESSION_TERMINATED"
		status.Reason = "Terminated sessions must be restored before switching interfaces."
	} else if WorkspaceUnavailable(rec) {
		status.ReasonCode = "WORKSPACE_UNAVAILABLE"
		status.Reason = "This session's workspace was never set up. Retry start before switching interfaces."
	} else if target == domain.SessionModeChat && !e.host.ChatSupported(rec.Harness) {
		status.ReasonCode = "CHAT_UNSUPPORTED"
		status.Reason = fmt.Sprintf("%s does not support Chat UI.", rec.Harness)
	} else if target == domain.SessionModeChat {
		if err := e.host.PreflightTarget(ctx, rec, domain.SessionInterfaceTransition{TargetMode: target}); err != nil {
			status.ReasonCode = ErrorCode(err)
			status.Reason = err.Error()
		}
	}
	if status.ReasonCode == "" {
		if _, err := e.host.HandoffNativeConversationID(ctx, rec); err != nil {
			if errors.Is(err, ErrInterfaceHandoffUnsupported) {
				status.ReasonCode = "INTERFACE_HANDOFF_UNSUPPORTED"
			} else if errors.Is(err, ErrNativeConversationMissing) {
				status.ReasonCode = "NATIVE_SESSION_MISSING"
			} else {
				// Config-load or transcript-inspection blips must not hard-error
				// the polled status: report unverified so the client keeps
				// polling with the control disabled. Start still fails hard.
				status.ReasonCode = "NATIVE_SESSION_UNVERIFIED"
			}
			status.Reason = err.Error()
		} else {
			status.Supported = true
		}
	}
	if store, ok := e.store(); ok {
		latest, found, err := store.GetLatestSessionInterfaceTransition(ctx, id)
		if err != nil {
			return Status{}, err
		}
		if found {
			status.Transition = &latest
		}
	}
	return status, nil
}

// WorkspaceUnavailable reports a session whose start failed before its
// workspace existed. Neither controller can launch without one, so a switch
// would only fail and leave both stopped. A session still provisioning is not
// refused: its workspace is on the way.
func WorkspaceUnavailable(rec domain.SessionRecord) bool {
	return strings.TrimSpace(rec.Metadata.WorkspacePath) == "" && !rec.ProvisionState.IsProvisioning()
}

// Start durably claims the session and starts the handoff in the background.
// The caller gets the transition immediately; long-running drain mode
// therefore does not depend on an HTTP request timeout.
func (e *Engine) Start(
	ctx context.Context,
	id domain.SessionID,
	target domain.SessionMode,
	policy domain.SessionInterfaceTransitionPolicy,
	historyPolicy domain.SessionInterfaceTransitionHistoryPolicy,
) (domain.SessionInterfaceTransition, error) {
	if !target.Valid() {
		return domain.SessionInterfaceTransition{}, fmt.Errorf("target mode %q is invalid", target)
	}
	if !policy.Valid() {
		return domain.SessionInterfaceTransition{}, fmt.Errorf("transition policy %q is invalid", policy)
	}
	if !historyPolicy.Valid() {
		return domain.SessionInterfaceTransition{}, fmt.Errorf("transition history policy %q is invalid", historyPolicy)
	}
	store, ok := e.store()
	if !ok {
		return domain.SessionInterfaceTransition{}, ErrInterfaceHandoffUnsupported
	}
	rec, found, err := e.host.Store().GetSession(ctx, id)
	if err != nil {
		return domain.SessionInterfaceTransition{}, err
	}
	if !found {
		return domain.SessionInterfaceTransition{}, sessionerr.ErrNotFound
	}
	if rec.IsTerminated {
		return domain.SessionInterfaceTransition{}, sessionerr.ErrTerminated
	}
	source := domain.NormalizeSessionMode(rec.Mode)
	if target == source {
		return domain.SessionInterfaceTransition{}, fmt.Errorf("%w: session %s is already in %s mode",
			ErrInterfaceAlreadySelected, id, source)
	}
	if WorkspaceUnavailable(rec) {
		return domain.SessionInterfaceTransition{}, fmt.Errorf("%w: session %s", ErrInterfaceWorkspaceUnavailable, id)
	}
	nativeID, err := e.host.HandoffNativeConversationID(ctx, rec)
	if err != nil {
		return domain.SessionInterfaceTransition{}, err
	}
	expectedPredecessorID := ""
	if historyPolicy == domain.SessionInterfaceTransitionHistoryProvider {
		latest, found, latestErr := store.GetLatestSessionInterfaceTransition(ctx, id)
		if latestErr != nil {
			return domain.SessionInterfaceTransition{}, latestErr
		}
		if source != domain.SessionModeTUI || target != domain.SessionModeChat ||
			!providerHistoryRecoveryAuthorized(id, nativeID, latest, found) {
			return domain.SessionInterfaceTransition{}, ErrInterfaceProviderHistoryRecoveryUnavailable
		}
		expectedPredecessorID = latest.ID
	}
	now := e.host.Now()
	pending := domain.SessionInterfaceTransition{
		ID: e.host.NewLaunchID(), SessionID: id, SourceMode: source, TargetMode: target,
		Policy: policy, HistoryPolicy: historyPolicy, Phase: domain.SessionInterfaceTransitionRequested,
		NativeConversationID: nativeID, CreatedAt: now, UpdatedAt: now,
	}
	var transition domain.SessionInterfaceTransition
	var created bool
	if expectedPredecessorID != "" {
		var predecessorMatched bool
		transition, created, predecessorMatched, err = store.CreateSessionInterfaceTransitionAfter(
			ctx, pending, expectedPredecessorID,
		)
		if err == nil && !predecessorMatched {
			return domain.SessionInterfaceTransition{}, ErrInterfaceProviderHistoryRecoveryUnavailable
		}
	} else {
		transition, created, err = store.CreateSessionInterfaceTransition(ctx, pending)
	}
	if err != nil {
		return domain.SessionInterfaceTransition{}, err
	}
	if !created {
		return transition, ErrInterfaceTransitionInProgress
	}
	if err := e.Launch(ctx, transition); err != nil {
		return domain.SessionInterfaceTransition{}, err
	}
	return transition, nil
}

// Launch fences a Chat source and starts the handoff worker for a freshly
// claimed transition.
func (e *Engine) Launch(ctx context.Context, transition domain.SessionInterfaceTransition) error {
	if transition.SourceMode == domain.SessionModeChat {
		handoff, ok := e.host.ChatHandoff()
		if !ok {
			err := ErrInterfaceHandoffUnsupported
			_ = e.finish(transition.ID, domain.SessionInterfaceTransitionFailed,
				"SOURCE_FENCE_FAILED", err.Error())
			return err
		}
		// This is the acceptance boundary visible to the caller. The transition
		// must not return while a Chat completion can still promote queued work;
		// target preflight and provider cancellation happen asynchronously later.
		if err := handoff.ArmChatHandoff(ctx, transition.SessionID, transition.Policy); err != nil {
			finishErr := e.finish(transition.ID,
				domain.SessionInterfaceTransitionFailed, "SOURCE_FENCE_FAILED", err.Error())
			if finishErr != nil {
				return errors.Join(err, fmt.Errorf("record source fence failure: %w", finishErr))
			}
			return err
		}
	}

	runCtx, cancel := context.WithCancel(context.Background())
	r := &run{cancel: cancel, done: make(chan struct{})}
	e.runsMu.Lock()
	e.runs[transition.SessionID] = r
	e.runsMu.Unlock()
	go e.run(runCtx, transition, r)
	return nil
}

func providerHistoryRecoveryAuthorized(
	sessionID domain.SessionID,
	nativeConversationID string,
	latest domain.SessionInterfaceTransition,
	found bool,
) bool {
	nativeConversationID = strings.TrimSpace(nativeConversationID)
	if !found || latest.SessionID != sessionID ||
		latest.SourceMode != domain.SessionModeTUI || latest.TargetMode != domain.SessionModeChat ||
		nativeConversationID == "" ||
		strings.TrimSpace(latest.NativeConversationID) != nativeConversationID {
		return false
	}
	if latest.Phase == domain.SessionInterfaceTransitionFailed &&
		latest.ErrorCode == "TARGET_HISTORY_UNTRUSTED_TEXT_MISMATCH" {
		return true
	}
	// Boot recovery deliberately restores the source controller instead of
	// continuing target startup. Retain only the explicit provider-history
	// consent carried by that exact interrupted saga so the user can retry it;
	// a strict or unrelated DAEMON_RESTARTED row must never manufacture consent.
	return latest.Phase == domain.SessionInterfaceTransitionRecovery &&
		latest.ErrorCode == "DAEMON_RESTARTED" &&
		latest.HistoryPolicy == domain.SessionInterfaceTransitionHistoryProvider
}

// Cancel cancels only while the source controller is still intact. Once
// source_stopping begins, finishing or rolling back is safer than reopening a
// controller whose process state is ambiguous.
func (e *Engine) Cancel(ctx context.Context, id domain.SessionID) error {
	store, ok := e.store()
	if !ok {
		return ErrInterfaceHandoffUnsupported
	}
	transition, found, err := store.GetActiveSessionInterfaceTransition(ctx, id)
	if err != nil {
		return err
	}
	if !found {
		return ErrInterfaceTransitionNotFound
	}
	switch transition.Phase {
	case domain.SessionInterfaceTransitionRequested,
		domain.SessionInterfaceTransitionPreflighting,
		domain.SessionInterfaceTransitionDraining:
	default:
		return ErrInterfaceTransitionNotCancellable
	}
	// Cancellation must win durably before it signals the in-memory worker. If
	// the worker crossed into source_stopping after our read, this CAS loses and
	// we refuse the cancellation instead of acknowledging it while proceeding to
	// tear down the source controller.
	moved, err := store.AdvanceSessionInterfaceTransition(
		ctx,
		transition.ID,
		transition.Phase,
		domain.SessionInterfaceTransitionCancelled,
		transition.NativeConversationID,
		"TRANSITION_CANCELLED",
		Detail(transition, "TRANSITION_CANCELLED", "The interface switch was cancelled."),
		e.host.Now(),
	)
	if err != nil {
		return err
	}
	if !moved {
		return ErrInterfaceTransitionNotCancellable
	}
	e.runsMu.Lock()
	r := e.runs[id]
	e.runsMu.Unlock()
	if r != nil {
		r.cancel()
	}
	e.Wake()
	return nil
}

// AcknowledgeNotice records that a failed/recovered handoff notice has been
// seen without deleting the transition's audit history. Both ids are checked
// so a stale client cannot accidentally dismiss a newer row or a transition
// owned by another session.
func (e *Engine) AcknowledgeNotice(
	ctx context.Context,
	id domain.SessionID,
	transitionID string,
) (domain.SessionInterfaceTransition, error) {
	store, ok := e.store()
	if !ok {
		return domain.SessionInterfaceTransition{}, ErrInterfaceHandoffUnsupported
	}
	transition, found, err := store.GetSessionInterfaceTransition(ctx, transitionID)
	if err != nil {
		return domain.SessionInterfaceTransition{}, err
	}
	if !found || transition.SessionID != id {
		return domain.SessionInterfaceTransition{}, ErrInterfaceTransitionNotFound
	}
	if transition.Phase != domain.SessionInterfaceTransitionFailed &&
		transition.Phase != domain.SessionInterfaceTransitionRecovery {
		return domain.SessionInterfaceTransition{}, ErrInterfaceTransitionNoticeNotAcknowledgeable
	}
	acknowledged, changed, err := store.AcknowledgeSessionInterfaceTransitionNotice(
		ctx, id, transitionID, e.host.Now(),
	)
	if err != nil {
		return domain.SessionInterfaceTransition{}, err
	}
	if !changed {
		return domain.SessionInterfaceTransition{}, ErrInterfaceTransitionNoticeNotAcknowledgeable
	}
	return acknowledged, nil
}

// HasActive reports a durable transition that has not settled for id.
func (e *Engine) HasActive(ctx context.Context, id domain.SessionID) (bool, error) {
	store, ok := e.store()
	if !ok {
		return false, nil
	}
	_, active, err := store.GetActiveSessionInterfaceTransition(ctx, id)
	return active, err
}

func oppositeSessionMode(mode domain.SessionMode) domain.SessionMode {
	if domain.NormalizeSessionMode(mode) == domain.SessionModeChat {
		return domain.SessionModeTUI
	}
	return domain.SessionModeChat
}

// ErrorCode maps a preflight or native-conversation error to its durable code.
func ErrorCode(err error) string {
	switch {
	case errors.Is(err, ports.ErrChatUnsupported), errors.Is(err, ErrInterfaceHandoffUnsupported):
		return "INTERFACE_HANDOFF_UNSUPPORTED"
	case errors.Is(err, ports.ErrChatDriverUnavailable), errors.Is(err, ports.ErrAgentBinaryNotFound):
		return "TARGET_UNAVAILABLE"
	case errors.Is(err, ports.ErrChatDriverIncompatible):
		return "TARGET_INCOMPATIBLE"
	case errors.Is(err, ports.ErrChatAuthRequired), errors.Is(err, ports.ErrAgentAuthRequired):
		return "TARGET_AUTH_REQUIRED"
	case errors.Is(err, ErrInterfaceProviderHistoryRecoveryUnavailable):
		return "PROVIDER_HISTORY_RECOVERY_UNAVAILABLE"
	case errors.Is(err, ErrNativeConversationMissing):
		return "NATIVE_SESSION_MISSING"
	case errors.Is(err, ErrNativeConversationUnverified):
		return "NATIVE_SESSION_UNVERIFIED"
	default:
		return "TARGET_PREFLIGHT_FAILED"
	}
}

// Detail words a failure for the user. An account move keeps its mode, so the
// shared texts about interfaces, and the "Cancel request and switch" action the
// account switch does not offer, are replaced.
func Detail(transition domain.SessionInterfaceTransition, code, detail string) string {
	if !transition.AccountMove() {
		return detail
	}
	switch code {
	case "DRAIN_QUIESCENCE_UNVERIFIED":
		return "Tallpine could not confirm that the terminal was idle, so the agent stays on its current account. Try again when it is idle."
	case "DRAIN_DECISION_PENDING":
		return "The agent is waiting for an answer in the terminal, so it stays on its current account. Answer it, then try again."
	case "TRANSITION_CANCELLED":
		return "The account switch was cancelled. The agent stays on its current account."
	case "SESSION_CHANGED":
		return "The session changed before the account switch could start. Try again."
	}
	return detail
}

// TUIIdleAfterInput proves that the idle fact was written after every terminal
// frame accepted before the drain gate closed. Merely observing an old idle row
// is unsafe: the PTY may still be processing input that arrived afterward.
func TUIIdleAfterInput(rec domain.SessionRecord, lastInputAt time.Time) bool {
	if rec.Activity.State != domain.ActivityIdle {
		return false
	}
	return lastInputAt.IsZero() || !rec.Activity.LastActivityAt.Before(lastInputAt)
}
