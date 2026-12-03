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

func (e *Engine) deliver(
	ctx context.Context,
	transition domain.SessionInterfaceTransition,
) error {
	e.deliveryAttemptMu.Lock()
	defer e.deliveryAttemptMu.Unlock()
	store, ok := e.store()
	if !ok {
		return ports.ErrChatUnsupported
	}
	ctx, cancel := context.WithTimeout(ctx, StepLimit)
	defer cancel()
	messages, err := store.ListPendingSessionInterfaceTransitionMessages(ctx, transition.ID)
	if err != nil {
		return fmt.Errorf("read transition %s messages: %w", transition.ID, err)
	}
	if len(messages) == 0 {
		return nil
	}
	rec, err := e.waitForDeliveryReady(ctx, transition.SessionID, time.Time{})
	if err != nil {
		return fmt.Errorf("wait to deliver transition %s messages: %w", transition.ID, err)
	}
	lastTerminalInputAt, releaseTerminalInput := e.host.BeginTerminalInputDrain(rec)
	if releaseTerminalInput != nil {
		defer releaseTerminalInput()
		// Closing the raw-input gate and rechecking readiness makes queued Tallpine
		// delivery the next instruction accepted by the TUI controller.
		if _, err := e.waitForDeliveryReady(ctx, transition.SessionID, lastTerminalInputAt); err != nil {
			return fmt.Errorf("recheck transition %s delivery readiness: %w", transition.ID, err)
		}
	}
	// These sends pass the unsent-draft check like any other. The input gate
	// held above means no keystroke can land meanwhile, and a refusal returns an
	// error that leaves the message pending in this durable outbox for the next
	// delivery attempt, so nothing is lost or concatenated.
	for _, message := range messages {
		if err := e.host.Send(ctx, transition.SessionID, message.Message, message.ClientMessageID, ports.MessageDeliveryOptions{AuthoredByUser: message.AuthoredByUser, SenderSessionID: message.SenderSessionID, InteractionAt: message.CreatedAt}); err != nil {
			return fmt.Errorf("deliver transition %s message %d: %w", transition.ID, message.ID, err)
		}
		if err := store.MarkSessionInterfaceTransitionMessageDelivered(ctx, message.ID, e.host.Now()); err != nil {
			return fmt.Errorf("acknowledge transition %s message %d: %w", transition.ID, message.ID, err)
		}
	}
	return nil
}

func (e *Engine) waitForDeliveryReady(
	ctx context.Context,
	id domain.SessionID,
	lastTerminalInputAt time.Time,
) (domain.SessionRecord, error) {
	ticker := time.NewTicker(Poll)
	defer ticker.Stop()
	idleSince := time.Time{}
	for {
		rec, ok, err := e.host.Store().GetSession(ctx, id)
		if err != nil {
			return domain.SessionRecord{}, err
		}
		if !ok {
			return domain.SessionRecord{}, sessionerr.ErrNotFound
		}
		if rec.IsTerminated || rec.Activity.State == domain.ActivityExited {
			return domain.SessionRecord{}, sessionerr.ErrTerminated
		}
		ready := rec.Activity.State == domain.ActivityIdle
		if domain.NormalizeSessionMode(rec.Mode) == domain.SessionModeTUI {
			// MarkSpawned intentionally clears FirstSignalAt. Waiting for a signal
			// prevents replaying a queued prompt into the TUI before its native
			// initialization/resume sequence has reached an input-ready state.
			ready = ready && !rec.FirstSignalAt.IsZero() && TUIIdleAfterInput(rec, lastTerminalInputAt)
		}
		if ready {
			if idleSince.IsZero() {
				idleSince = time.Now()
			} else if time.Since(idleSince) >= IdleSettle {
				return rec, nil
			}
		} else {
			idleSince = time.Time{}
		}
		select {
		case <-ctx.Done():
			return domain.SessionRecord{}, ctx.Err()
		case <-ticker.C:
		}
	}
}

// QueueMessage holds a message for a session with an active transition in the
// durable outbox and returns its client message id. It returns "" when no
// transition is active, so the caller delivers the message itself.
func (e *Engine) QueueMessage(
	ctx context.Context,
	id domain.SessionID,
	message, clientMessageID string,
	options ports.MessageDeliveryOptions,
) (string, error) {
	store, ok := e.store()
	if !ok {
		return "", nil
	}
	transition, active, err := store.GetActiveSessionInterfaceTransition(ctx, id)
	if err != nil || !active {
		return "", err
	}
	if strings.TrimSpace(clientMessageID) == "" {
		clientMessageID = "interface-transition:" + e.host.NewLaunchID()
	}
	at := options.InteractionAt
	if at.IsZero() {
		at = e.host.Now()
	}
	if err := store.EnqueueSessionInterfaceTransitionMessage(
		ctx, transition.ID, clientMessageID, message, at, options,
	); err != nil {
		return "", err
	}
	return clientMessageID, nil
}

// settleMessages runs after every transition outcome, not only the
// happy path. The immediate attempt makes rollback/cancellation responsive;
// the daemon-lifetime worker retains responsibility after any transient error.
func (e *Engine) settleMessages(transition domain.SessionInterfaceTransition) {
	store, ok := e.store()
	if !ok {
		e.host.Logger().Error("interface transition: store does not support queued messages", "transitionID", transition.ID)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), StepLimit)
	current, ok, err := store.GetSessionInterfaceTransition(ctx, transition.ID)
	cancel()
	if err != nil {
		e.host.Logger().Error("interface transition: read terminal state for queued messages",
			"transitionID", transition.ID, "error", err)
		e.Wake()
		return
	}
	if !ok || !current.Phase.Terminal() {
		e.Wake()
		return
	}
	if err := e.deliver(context.Background(), current); err != nil {
		e.host.Logger().Error("interface transition: queued-message delivery deferred",
			"transitionID", transition.ID, "error", err)
	}
	e.Wake()
}

// DeliverAll delivers the queued messages of every settled transition.
func (e *Engine) DeliverAll(ctx context.Context) error {
	store, ok := e.store()
	if !ok {
		return nil
	}
	transitions, err := store.ListDeliverableSessionInterfaceTransitions(ctx)
	if err != nil {
		return err
	}
	var failures []error
	for _, transition := range transitions {
		if err := e.deliver(ctx, transition); err != nil {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}

// Wake asks the outbox worker for a delivery pass without blocking.
func (e *Engine) Wake() {
	select {
	case e.deliveryWake <- struct{}{}:
	default:
	}
}

// StartDispatcher starts one daemon-lifetime durable outbox
// worker. Reconcile supplies the daemon context, so shutdown bounds the worker;
// a periodic scan repairs crashes that happened after a transition became
// terminal but before its in-memory wake-up.
func (e *Engine) StartDispatcher(ctx context.Context) {
	if _, ok := e.store(); !ok {
		return
	}
	e.deliveryMu.Lock()
	if e.deliveryRunning {
		e.deliveryMu.Unlock()
		return
	}
	e.deliveryRunning = true
	e.deliveryMu.Unlock()

	go func() {
		defer func() {
			e.deliveryMu.Lock()
			e.deliveryRunning = false
			e.deliveryMu.Unlock()
		}()
		delay := time.Duration(0)
		for {
			timer := time.NewTimer(delay)
			select {
			case <-ctx.Done():
				if !timer.Stop() {
					select {
					case <-timer.C:
					default:
					}
				}
				return
			case <-e.deliveryWake:
				if !timer.Stop() {
					select {
					case <-timer.C:
					default:
					}
				}
			case <-timer.C:
			}
			if err := e.DeliverAll(ctx); err != nil {
				e.host.Logger().Error("interface transition: retry queued-message delivery", "error", err)
				delay = deliveryRetry
			} else {
				delay = deliveryIdlePoll
			}
		}
	}()
}
