package transition

import (
	"errors"
	"time"
)

// Timings shared with the Manager's source drain and composer guard.
const (
	Poll             = 150 * time.Millisecond
	IdleSettle       = 750 * time.Millisecond
	StepLimit        = 45 * time.Second
	deliveryRetry    = 2 * time.Second
	deliveryIdlePoll = 30 * time.Second
)

// Sentinel errors; sessionmanager re-exports each under the same name.
var (
	// ErrInterfaceHandoffUnsupported means the harness has not proven that its
	// TUI resume identity and Chat protocol identity name the same conversation.
	ErrInterfaceHandoffUnsupported = errors.New("session: interface handoff unsupported")
	// ErrNativeConversationMissing means a supported harness has not yet exposed
	// the native id required to resume it through the other controller.
	ErrNativeConversationMissing = errors.New("session: native conversation id unavailable")
	// ErrNativeConversationUnverified means the stored native id belongs to an
	// older terminal generation and the currently visible TUI has not confirmed
	// that it resumed the same provider conversation yet.
	ErrNativeConversationUnverified = errors.New("session: native conversation id is not confirmed for the current terminal launch")
	// ErrInterfaceWorkspaceUnavailable means the session's start failed before
	// its workspace existed, so no controller can run there until it restarts.
	ErrInterfaceWorkspaceUnavailable = errors.New("session: workspace was never set up")
	// ErrInterfaceAlreadySelected makes a stale/double switch request an explicit
	// conflict instead of leaking a generic 500 after the first switch commits.
	ErrInterfaceAlreadySelected = errors.New("session: requested interface is already selected")
	// ErrInterfaceTransitionInProgress distinguishes TUI/Chat controller handoff
	// from a provider agent switch so the API can report the correct operation.
	ErrInterfaceTransitionInProgress = errors.New("session: interface transition already in progress")
	// ErrInterfaceTransitionNotFound distinguishes a missing handoff from a
	// missing session when DELETE is retried after the transition settled.
	ErrInterfaceTransitionNotFound = errors.New("session: interface transition not found")
	// ErrInterfaceTransitionNotCancellable protects the no-overlap invariant once
	// the source controller is already stopping or stopped.
	ErrInterfaceTransitionNotCancellable = errors.New("session: interface transition can no longer be cancelled")
	// ErrInterfaceTransitionNoticeNotAcknowledgeable rejects acknowledgements for
	// active/successful rows that have no failure or recovery notice to dismiss.
	ErrInterfaceTransitionNoticeNotAcknowledgeable = errors.New("session: interface transition has no acknowledgeable notice")
	// ErrInterfaceProviderHistoryRecoveryUnavailable rejects broad or stale
	// recovery requests. Tallpine permits provider authority only for the latest exact
	// TUI-to-Chat saga after it proved every mismatch was legacy text, including
	// the same explicit recovery saga after startup reconciliation interrupted it.
	ErrInterfaceProviderHistoryRecoveryUnavailable = errors.New("session: provider-history recovery is unavailable")

	ErrDrainQuiescenceUnverified = errors.New("Tallpine could not verify that the terminal was idle after the latest input. The source interface was left untouched; retry after the terminal settles")                //nolint:staticcheck // ST1005: error text starts with the product name
	ErrDrainDecisionPending      = errors.New("Tallpine found a provider decision waiting in Terminal. The source interface was left untouched; answer it in Terminal and retry, or choose Cancel request and switch") //nolint:staticcheck // ST1005: error text starts with the product name
)
