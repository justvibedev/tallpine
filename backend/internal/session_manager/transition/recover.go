package transition

import (
	"context"
	"fmt"

	"tallpine.eu/tallpine/backend/internal/domain"
)

// RecoverInterrupted closes every durable handoff left
// active by a daemon exit. A TUI -> Chat transition whose mode commit landed is
// rolled back first: ordinary Chat restore is context-only and cannot satisfy
// the handoff's mandatory replay barrier. Explicit Resume can restore the source
// TUI, and a later retry performs native replay again idempotently. A failed
// target shutdown retains the same rollback obligation in either direction.
func (e *Engine) RecoverInterrupted(
	ctx context.Context,
) ([]domain.SessionInterfaceTransition, error) {
	return e.Recover(ctx, "")
}

// Recover runs one recovery pass. A nonempty transitionID is an exact
// startup-captured recovery obligation.
// Deferred recovery must never sweep handoffs started after the API opened.
func (e *Engine) Recover(ctx context.Context, transitionID string) ([]domain.SessionInterfaceTransition, error) {
	e.recoveryMu.Lock()
	defer e.recoveryMu.Unlock()
	store, ok := e.store()
	if !ok {
		return nil, nil
	}
	var active []domain.SessionInterfaceTransition
	var err error
	if transitionID == "" {
		active, err = store.ListActiveSessionInterfaceTransitions(ctx)
	} else {
		var transition domain.SessionInterfaceTransition
		var found bool
		transition, found, err = store.GetSessionInterfaceTransition(ctx, transitionID)
		if found && transition.Active() {
			active = append(active, transition)
		}
	}
	if err != nil {
		return nil, err
	}
	for i := range active {
		transition := &active[i]
		// Rebuild this session's input/reaper fence before serving or restoring
		// anything. An ambiguous target quarantines only its own session.
		drained, operation, claimed := e.host.BeginRecovery(transition.SessionID, transition.ID)
		if !claimed {
			e.host.Logger().Info("interface transition: recovery deferred behind exclusive operation", "sessionID", transition.SessionID, "operation", operation)
			continue
		}
		if drained != nil {
			select {
			case <-drained:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		detail, quarantined, err := e.recoverTarget(ctx, transition)
		if err != nil {
			return nil, err
		}
		if quarantined {
			continue
		}
		moved, err := store.AdvanceSessionInterfaceTransition(
			ctx,
			transition.ID,
			transition.Phase,
			domain.SessionInterfaceTransitionRecovery,
			transition.NativeConversationID,
			"DAEMON_RESTARTED",
			detail,
			e.host.Now(),
		)
		if err != nil {
			return nil, err
		}
		if !moved {
			// Deferred recovery runs after API admission. Cancellation may win
			// while the source is still intact; that durable result has no target
			// shutdown obligation and must not leave a permanent recovery fence.
			current, found, readErr := store.GetSessionInterfaceTransition(ctx, transition.ID)
			if readErr != nil {
				return nil, readErr
			}
			if found && current.Phase == domain.SessionInterfaceTransitionCancelled &&
				(transition.Phase == domain.SessionInterfaceTransitionRequested ||
					transition.Phase == domain.SessionInterfaceTransitionPreflighting ||
					transition.Phase == domain.SessionInterfaceTransitionDraining) {
				*transition = current
				e.host.EndRecovery(transition.SessionID)
				continue
			}
			return nil, fmt.Errorf("transition %s changed while recovering", transition.ID)
		}
		transition.Phase = domain.SessionInterfaceTransitionRecovery
		transition.ErrorCode = "DAEMON_RESTARTED"
		transition.ErrorDetail = detail
		transition.UpdatedAt = e.host.Now()
		transition.CompletedAt = transition.UpdatedAt
		e.host.EndRecovery(transition.SessionID)
	}
	return active, nil
}

// recoverTarget stops or rolls back a target left behind by the
// crashed transition and returns the recovery detail. quarantined is true when
// the target's shutdown could not be confirmed and the session stays fenced.
func (e *Engine) recoverTarget(ctx context.Context, transition *domain.SessionInterfaceTransition) (detail string, quarantined bool, err error) {
	detail = "The daemon restarted during the interface switch; Tallpine recovered the session from its last committed mode."
	if transition.AccountMove() {
		detail = "The daemon restarted during the account switch; the session stays on its committed account."
		switch transition.Phase {
		case domain.SessionInterfaceTransitionSourceStopped,
			domain.SessionInterfaceTransitionTargetStarting,
			domain.SessionInterfaceTransitionActivating:
			// A target may have started under the new account before its
			// binding committed. Stop it so nothing runs on an account the
			// session does not name; resume restarts it on the bound one.
			// A binding that already names the target is the commit, so the
			// running target is the session's agent and stays.
			rec, found, readErr := e.host.Store().GetSession(ctx, transition.SessionID)
			if readErr != nil {
				return "", false, readErr
			}
			committed := false
			if found {
				bound, known, bindErr := e.host.SessionAccountID(ctx, transition.SessionID, rec.Harness)
				if bindErr != nil {
					return "", false, bindErr
				}
				committed = known && bound == transition.TargetAccountID
			}
			if committed {
				detail = "The daemon restarted just after the account switch finished; the agent stays on its new account."
			} else if found && !rec.IsTerminated {
				if stopErr := e.stopTargetConclusive(ctx, *transition); stopErr != nil {
					if err := e.retainUnconfirmedTarget(*transition, stopErr); err != nil {
						return "", false, err
					}
					e.host.Logger().Error("account transition: session quarantined after unconfirmed target shutdown", "sessionID", transition.SessionID, "transition", transition.ID, "error", stopErr)
					return "", true, nil
				}
				detail = "The daemon restarted during the account switch; Tallpine stopped the agent and kept the session on its committed account. Resume it to continue."
			}
		}
	} else if (transition.SourceMode == domain.SessionModeTUI && transition.TargetMode == domain.SessionModeChat) ||
		transition.ErrorCode == "TARGET_STOP_UNCONFIRMED" {
		rec, found, readErr := e.host.Store().GetSession(ctx, transition.SessionID)
		if readErr != nil {
			return "", false, readErr
		}
		if found && !rec.IsTerminated && domain.NormalizeSessionMode(rec.Mode) == transition.TargetMode {
			if stopErr := e.stopTargetConclusive(ctx, *transition); stopErr != nil {
				if err := e.retainUnconfirmedTarget(*transition, stopErr); err != nil {
					return "", false, err
				}
				e.host.Logger().Error("interface transition: session quarantined after unconfirmed target shutdown", "sessionID", transition.SessionID, "transition", transition.ID, "error", stopErr)
				return "", true, nil
			}
			lcm := e.host.Lifecycle()
			if lcm == nil {
				return "", false, fmt.Errorf("recover transition %s: lifecycle manager is unavailable", transition.ID)
			}
			changed, rollbackErr := lcm.RestoreControllerEpoch(
				ctx,
				transition.SessionID,
				transition.TargetMode,
				transition.SourceMode,
				transition.NativeConversationID,
				transition.NativeConversationID == "",
			)
			if rollbackErr != nil {
				return "", false, fmt.Errorf("recover transition %s source mode: %w", transition.ID, rollbackErr)
			}
			if !changed {
				return "", false, fmt.Errorf("recover transition %s source mode: session changed", transition.ID)
			}
			if transition.SourceMode == domain.SessionModeTUI {
				detail = "The daemon restarted during the interface switch; Tallpine restored Terminal so native history can be replayed safely on retry."
			} else {
				detail = "The daemon restarted during the interface switch; Tallpine confirmed the failed Terminal controller stopped and restored Chat ownership."
			}
		}
	}
	return detail, false, nil
}
