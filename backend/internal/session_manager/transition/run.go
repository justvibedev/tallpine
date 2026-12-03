package transition

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
	"tallpine.eu/tallpine/backend/internal/session_manager/sessionerr"
)

func (e *Engine) run(
	ctx context.Context,
	transition domain.SessionInterfaceTransition,
	r *run,
) {
	defer e.settleMessages(transition)
	defer close(r.done)
	defer func() {
		e.runsMu.Lock()
		if current := e.runs[transition.SessionID]; current == r {
			delete(e.runs, transition.SessionID)
		}
		e.runsMu.Unlock()
	}()

	// Chat was armed synchronously before StartInterfaceTransition returned. TUI
	// installs its raw-input gate in admit because that gate is tied to this
	// worker's lifetime. Any failure before Chat stops must therefore reopen Chat
	// intake.
	saga := &transitionSaga{e: e, transition: transition, sourcePrepared: transition.SourceMode == domain.SessionModeChat}
	defer saga.cleanup()
	for _, phase := range []func(context.Context) (string, error){
		saga.admit, saga.preflight, saga.drain, saga.stopSource,
		saga.commitTarget, saga.startTarget, saga.commitAccount, saga.activate,
	} {
		if code, err := phase(ctx); err != nil {
			if !errors.Is(err, errTransitionHandled) {
				saga.fail(code, err)
			}
			return
		}
	}
}

func (e *Engine) move(
	id string,
	next domain.SessionInterfaceTransitionPhase,
	errorCode, errorDetail string,
) error {
	return e.moveWithNativeID(id, next, "", errorCode, errorDetail)
}

func (e *Engine) moveWithNativeID(
	id string,
	next domain.SessionInterfaceTransitionPhase,
	nativeConversationID string,
	errorCode, errorDetail string,
) error {
	store, ok := e.store()
	if !ok {
		return ports.ErrChatUnsupported
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for attempt := 0; attempt < 4; attempt++ {
		current, ok, err := store.GetSessionInterfaceTransition(ctx, id)
		if err != nil {
			return err
		}
		if !ok {
			return sessionerr.ErrNotFound
		}
		if current.Phase.Terminal() {
			return fmt.Errorf("transition %s is already %s", id, current.Phase)
		}
		if nativeConversationID == "" {
			nativeConversationID = current.NativeConversationID
		}
		moved, err := store.AdvanceSessionInterfaceTransition(ctx, id, current.Phase, next,
			nativeConversationID, errorCode, errorDetail, e.host.Now())
		if err != nil {
			return err
		}
		if moved {
			return nil
		}
	}
	return fmt.Errorf("transition %s changed concurrently", id)
}

func (e *Engine) finish(
	id string,
	phase domain.SessionInterfaceTransitionPhase,
	errorCode, errorDetail string,
) error {
	return e.move(id, phase, errorCode, errorDetail)
}

func (e *Engine) retainUnconfirmedTarget(transition domain.SessionInterfaceTransition, cause error) error {
	// Keep the durable input fence and startup-recovery record. Terminalizing the
	// saga would let ordinary restore adopt a target that never passed admission.
	if err := e.move(transition.ID, domain.SessionInterfaceTransitionTargetStarting,
		"TARGET_STOP_UNCONFIRMED", "Tallpine could not confirm the target controller stopped. Restart Tallpine to retry shutdown before restoring the original interface. "+cause.Error()); err != nil {
		e.host.Logger().Error("interface transition: retain unconfirmed target shutdown", "transition", transition.ID, "error", err)
		return fmt.Errorf("persist unconfirmed target for transition %s: %w", transition.ID, err)
	}
	return nil
}

func (e *Engine) stopTargetConclusive(ctx context.Context, transition domain.SessionInterfaceTransition) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	current, found, err := e.host.Store().GetSession(ctx, transition.SessionID)
	if err != nil {
		return fmt.Errorf("read failed target ownership: %w", err)
	}
	if !found || domain.NormalizeSessionMode(current.Mode) != transition.TargetMode {
		return errors.New("failed target ownership changed before shutdown")
	}
	if transition.TargetMode == domain.SessionModeChat && !e.host.ChatAvailable() {
		return errors.New("cannot confirm target shutdown without Chat service")
	}
	return e.host.StopControllerConclusive(current)
}

func (e *Engine) rollback(
	transition domain.SessionInterfaceTransition,
	sourceRuntimeHandle ports.RuntimeHandle,
	modeChanged, accountStarting bool,
	code string,
	cause error,
) {
	ctx, cancel := context.WithTimeout(context.Background(), StepLimit)
	defer cancel()
	if accountStarting {
		// The target may be running under the new account. Stop it before the
		// source restarts under the old one, which the binding still names.
		if stopErr := e.stopTargetConclusive(ctx, transition); stopErr != nil {
			_ = e.retainUnconfirmedTarget(transition, errors.Join(cause, stopErr))
			return
		}
		e.host.ClearAccountOverride(transition.SessionID)
	}
	if modeChanged {
		// A target may have partially started. Stop whatever its committed mode can
		// identify before restoring the old writer. A detached event stream is not
		// proof that a persistent provider host stopped.
		if stopErr := e.stopTargetConclusive(ctx, transition); stopErr != nil {
			_ = e.retainUnconfirmedTarget(transition, errors.Join(cause, stopErr))
			return
		}
		lcm := e.host.Lifecycle()
		if lcm == nil {
			_ = e.finish(transition.ID, domain.SessionInterfaceTransitionRecovery,
				"RECOVERY_REQUIRED", cause.Error()+"; rollback mode: lifecycle manager is unavailable")
			return
		}
		changed, err := lcm.RestoreControllerEpoch(ctx, transition.SessionID,
			transition.TargetMode, transition.SourceMode, transition.NativeConversationID,
			transition.NativeConversationID == "")
		if err != nil || !changed {
			detail := cause.Error()
			if err != nil {
				detail += "; rollback mode: " + err.Error()
			}
			_ = e.finish(transition.ID, domain.SessionInterfaceTransitionRecovery,
				"RECOVERY_REQUIRED", detail)
			return
		}
	}
	// A conclusive liveness probe can prove the source process exited even when
	// its first teardown timed out. Clear any stale runtime registration using
	// the handle captured before the controller epoch erased it, or rollback can
	// fail to recreate the TUI with "session already exists" on ConPTY.
	if transition.SourceMode != domain.SessionModeChat && sourceRuntimeHandle.ID != "" {
		if err := e.host.DestroyRuntime(ctx, sourceRuntimeHandle); err != nil {
			_ = e.finish(transition.ID, domain.SessionInterfaceTransitionRecovery,
				"RECOVERY_REQUIRED", cause.Error()+"; source runtime cleanup: "+err.Error())
			return
		}
	}
	// A fresh relaunch drops the provider id only in memory. When the epoch never
	// committed, a Chat source still owns that id durably, so it must resume it:
	// a fresh start would present an owner the database does not hold. A Chat
	// whose controller never started holds no id, so it can only start fresh.
	fresh := transition.NativeConversationID == "" &&
		(modeChanged || transition.SourceMode != domain.SessionModeChat ||
			!e.chatHoldsProviderConversation(ctx, transition.SessionID))
	if err := e.host.StartTarget(
		ctx,
		transition.SessionID,
		transition.ID,
		fresh,
		false,
		domain.SessionInterfaceTransitionHistoryStrict,
	); err != nil {
		_ = e.finish(transition.ID, domain.SessionInterfaceTransitionRecovery,
			"RECOVERY_REQUIRED", cause.Error()+"; source restore: "+err.Error())
		return
	}
	_ = e.finish(transition.ID, domain.SessionInterfaceTransitionFailed, code, cause.Error())
}

// chatHoldsProviderConversation reports whether the session durably holds a
// provider conversation id. A read failure counts as holding one, so rollback
// keeps resuming instead of starting fresh on uncertain evidence.
func (e *Engine) chatHoldsProviderConversation(ctx context.Context, id domain.SessionID) bool {
	rec, found, err := e.host.Store().GetSession(ctx, id)
	if err != nil || !found {
		return true
	}
	return strings.TrimSpace(rec.Metadata.ProviderConversationID) != ""
}
