package chat

import (
	"context"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"tallpine.eu/tallpine/backend/internal/domain"
)

// Undelivered queued messages (B867).
//
// When a Chat controller ends for good (the worker is exited or killed, or its
// agent crashes), the messages still queued behind its turn never reach the
// agent. They are failed as "undelivered", and every session that sent one is
// told, so an orchestrator does not wait for a correction its worker never saw.
//
// Restarts Tallpine performs itself do not come through here: hibernation and
// its wake, a daemon restart that detaches a persistent host, and
// RestartChatAgent (which refuses while anything is queued) all keep the queue
// for the replacement controller, which delivers it. What remains is a
// controller that is gone with no replacement scheduled, so there is nothing to
// redeliver to; keeping the rows queued would only leave them waiting unseen.

// undeliveredExcerptRunes bounds how much of the lost message the notice quotes.
const undeliveredExcerptRunes = 200

// undeliveredNoticeTimeout bounds one notice delivery, which runs off the
// controller's event pump.
const undeliveredNoticeTimeout = 30 * time.Second

// UndeliveredSender delivers a Tallpine notice to a session (Chat or Terminal).
type UndeliveredSender func(ctx context.Context, to domain.SessionID, message string) error

// SetUndeliveredSender installs the notice path after daemon wiring has built
// the session service. Without it undelivered messages are only labelled.
func (s *Service) SetUndeliveredSender(send UndeliveredSender) {
	s.undeliveredSend.Store(&send)
}

// cleanupOwnedWork settles the ended controller's work and returns the queued
// messages it failed without delivering.
func (c *Controller) cleanupOwnedWork(ctx context.Context, now time.Time) ([]domain.UndeliveredMessage, error) {
	if c.reviewID != "" {
		_, err := c.store.CleanupOwnedReviewControllerWork(ctx, c.reviewID, c.conversation.ID, c.generation, now)
		return nil, err
	}
	_, undelivered, err := c.store.CleanupOwnedControllerWork(ctx, c.sessionID, c.conversation.ID, c.generation, now)
	return undelivered, err
}

func (c *Controller) holdUndelivered(messages []domain.UndeliveredMessage) {
	if len(messages) == 0 {
		return
	}
	c.mu.Lock()
	c.undeliveredHeld = append(c.undeliveredHeld, messages...)
	c.mu.Unlock()
}

// takeHeldUndelivered empties the hold whether or not its transaction
// committed: a rolled-back cleanup failed nothing and must announce nothing.
func (c *Controller) takeHeldUndelivered() []domain.UndeliveredMessage {
	c.mu.Lock()
	defer c.mu.Unlock()
	held := c.undeliveredHeld
	c.undeliveredHeld = nil
	return held
}

func (c *Controller) reportUndelivered(messages []domain.UndeliveredMessage) {
	if len(messages) > 0 && c.onUndelivered != nil {
		c.onUndelivered(c.sessionID, messages)
	}
}

// notifyUndelivered tells each sending session about its lost message. A
// message typed in the app has no sending session: its failed turn in the
// target's history is the record. Delivery runs in the background so a busy or
// slow sender cannot stall the ending controller.
func (s *Service) notifyUndelivered(target domain.SessionID, messages []domain.UndeliveredMessage) {
	for _, message := range messages {
		s.log.Warn("chat queued message undelivered: controller ended",
			"session", target, "turn", message.TurnID, "sender", message.SenderSessionID)
	}
	send := s.undeliveredSend.Load()
	if send == nil {
		return
	}
	now := s.now()
	for _, message := range messages {
		if message.SenderSessionID == "" || message.SenderSessionID == target {
			continue
		}
		go func(message domain.UndeliveredMessage) {
			ctx, cancel := context.WithTimeout(context.Background(), undeliveredNoticeTimeout)
			defer cancel()
			if err := (*send)(ctx, message.SenderSessionID, undeliveredNotice(target, message, now)); err != nil {
				s.log.Warn("chat undelivered-message notice failed",
					"session", target, "sender", message.SenderSessionID, "error", err)
			}
		}(message)
	}
}

// undeliveredNotice is a trusted [auto] line naming the target and how long the
// message waited. The sender's own words follow on a separate, quoted line so
// they never ride inside the trusted header.
func undeliveredNotice(target domain.SessionID, message domain.UndeliveredMessage, now time.Time) string {
	text := strings.TrimPrefix(message.Text, "[from "+string(message.SenderSessionID)+"] ")
	if utf8.RuneCountInString(text) > undeliveredExcerptRunes {
		text = string([]rune(text)[:undeliveredExcerptRunes]) + "…"
	}
	return fmt.Sprintf("[auto] undelivered: your message to %s (queued %s ago, turn %s) was never delivered: "+
		"its agent ended before it could take the message. Resend it if it still matters.\n"+
		"Undelivered message (first %d characters): %q",
		target, waitedFor(now.Sub(message.RequestedAt)), message.TurnID, undeliveredExcerptRunes, text)
}

func waitedFor(d time.Duration) string {
	if d < time.Minute {
		return "under a minute"
	}
	return strings.TrimSuffix(d.Round(time.Minute).String(), "0s")
}
