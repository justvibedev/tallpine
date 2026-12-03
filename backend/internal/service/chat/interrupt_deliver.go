package chat

import (
	"context"
	"errors"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
)

// Interrupt-to-deliver (B867).
//
// A relayed message that cannot be steered into the running turn waits for that
// turn to end. For an agent without a steering extension (Kiro over ACP) that
// can be the whole task: a 90-minute turn left an orchestrator's correction
// queued and unseen. The sender is told how long the turn has been running, and
// can opt in to interrupting it: the message is queued durably first, then the
// running turn is cancelled WITHOUT the Stop button's queue cancellation, and
// the interrupted turn releases the queue so the message runs next.

// takeRedeliverLocked consumes the interrupt-to-deliver flag once the
// interrupted turn has ended. While a turn is still pending the flag stays, so
// a drain attempted during the turn (a send's queued-ahead check) cannot spend
// it. Callers hold c.mu.
func (c *Controller) takeRedeliverLocked(busy bool) bool {
	if busy {
		return false
	}
	redeliver := c.redeliverQueued
	c.redeliverQueued = false
	return redeliver
}

// runningTurn is the durable row of the turn the controller is busy with, so a
// sender whose message queued behind it learns how long it has run. ok is false
// when nothing is running or the row cannot be read: the receipt then omits it.
func (c *Controller) runningTurn(ctx context.Context) (domain.ConversationTurn, bool) {
	c.mu.Lock()
	running := c.pendingTurnID != ""
	c.mu.Unlock()
	if !running {
		return domain.ConversationTurn{}, false
	}
	turns, err := c.store.ListVisibleRunningTurns(ctx, c.conversation.ID)
	if err != nil || len(turns) == 0 {
		return domain.ConversationTurn{}, false
	}
	return turns[0], true
}

// noteQueuedBehindTurn fills a queued receipt with the running turn's age and,
// when the sender asked for it, interrupts that turn so the queue (this
// message included) is delivered now instead of when the turn ends.
func (s *Service) noteQueuedBehindTurn(
	ctx context.Context,
	id domain.SessionID,
	controller *Controller,
	options ports.MessageDeliveryOptions,
	receipt *ports.MessageReceipt,
) {
	turn, running := controller.runningTurn(ctx)
	if !running {
		return
	}
	receipt.TurnRunningSince = turn.RequestedAt
	if turn.StartedAt != nil {
		receipt.TurnRunningSince = *turn.StartedAt
	}
	if !options.InterruptRunningTurn || !receipt.HeldUntil.IsZero() {
		// A usage-limit hold would keep the message back after the interrupt too;
		// cancelling the turn would only lose its work.
		return
	}
	err := controller.interrupt(ctx, true)
	switch {
	case err == nil:
		receipt.InterruptedTurn = true
		s.log.Info("chat send interrupted the running turn to deliver",
			"session", id, "turn", receipt.ID, "runningSince", receipt.TurnRunningSince)
	case errors.Is(err, ErrNoActiveTurn):
		// The turn ended meanwhile; its completion drains the queue as usual.
	default:
		s.log.Warn("chat send could not interrupt the running turn; left queued",
			"session", id, "turn", receipt.ID, "error", err)
	}
}
