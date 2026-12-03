package merges

import (
	"context"
	"log/slog"
	"time"

	"tallpine.eu/tallpine/backend/internal/domain"
)

// heldRetry is how often a notice held for an exited orchestrator is retried;
// heldMaxAge is how long it is kept before it is dropped (the Inbox has it).
const (
	heldRetry  = 15 * time.Second
	heldMaxAge = 24 * time.Hour
)

// HeldPolicy holds merge notices for an orchestrator whose agent exited but
// was not terminated, like worker reports (B878): the notice is retried until
// the orchestrator is back, and after Grace it is also put in the owner's
// Inbox once. Without it a notice to an exited orchestrator is sent best
// effort and lost.
type HeldPolicy struct {
	// Held reports whether to is an orchestrator whose agent exited without
	// being terminated.
	Held func(ctx context.Context, to domain.SessionID) bool
	// Inbox records an owner notification, deduplicated by sourceKey.
	Inbox func(ctx context.Context, project domain.ProjectID, to domain.SessionID, sourceKey, body string) error
	Grace time.Duration
	// Now, After and Go are test seams; nil uses the real clock and a goroutine.
	Now   func() time.Time
	After func(time.Duration) <-chan time.Time
	Go    func(func())
}

// deliver sends t now, or holds it while its orchestrator is exited.
func (n *Notifier) deliver(ctx context.Context, project domain.ProjectID, prURL string, t Notice) {
	h := n.Held
	if h == nil || h.Held == nil || !h.Held(ctx, t.To) {
		err := n.Send(ctx, t.To, t.Text)
		if err == nil {
			return
		}
		if h == nil || h.Held == nil || !h.Held(ctx, t.To) {
			slog.Warn("merge notice: send", "to", t.To, "err", err)
			return
		}
	}
	ctx = context.WithoutCancel(ctx)
	run := h.Go
	if run == nil {
		run = func(f func()) { go f() }
	}
	run(func() { n.hold(ctx, project, prURL, t) })
}

// hold retries a held notice until its orchestrator is back, putting it in the
// Inbox once after the grace. A terminated orchestrator gets no retry: the
// notice goes to the Inbox instead.
func (n *Notifier) hold(ctx context.Context, project domain.ProjectID, prURL string, t Notice) {
	h := n.Held
	now, after := h.Now, h.After
	if now == nil {
		now = time.Now
	}
	if after == nil {
		after = time.After
	}
	start := now()
	inboxed := false
	inbox := func() {
		if inboxed || h.Inbox == nil {
			return
		}
		body := "Orchestrator " + string(t.To) + " has stopped (its agent exited), so this merge notice is waiting for it and will be delivered when it is reopened:\n" + t.Text
		if err := h.Inbox(ctx, project, t.To, "merge-held:"+string(t.To)+":"+prURL, body); err != nil {
			slog.Warn("merge notice: inbox", "to", t.To, "err", err)
			return
		}
		inboxed = true
	}
	for {
		wait := heldRetry
		if !inboxed {
			if left := h.Grace - now().Sub(start); left > 0 && left < wait {
				wait = left
			}
		}
		<-after(wait)
		if !h.Held(ctx, t.To) {
			err := n.Send(ctx, t.To, t.Text)
			if err == nil {
				return
			}
			slog.Warn("merge notice: send after hold", "to", t.To, "err", err)
			inbox()
			return
		}
		if now().Sub(start) >= h.Grace {
			inbox()
		}
		if now().Sub(start) >= heldMaxAge {
			slog.Warn("merge notice: dropped after waiting for an exited orchestrator", "to", t.To, "pr", prURL)
			return
		}
	}
}
