package report

import (
	"context"
	"fmt"
	"strings"
	"time"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
)

// heldTarget reports whether target is an orchestrator whose agent exited
// without being terminated. Its work is held for it (domain.PickOrchestrator)
// and delivery to it fails and backs off until it is relaunched (B878).
func heldTarget(target domain.SessionRecord) bool {
	return target.Activity.State == domain.ActivityExited && !target.IsTerminated
}

// holdForTarget marks a batch held for an exited orchestrator. Until the
// batch is older than NoOrchestratorGrace, its retry is capped at that
// deadline so surfaceHeld runs on time. Once the grace has passed, the held
// reports are put in the owner's Inbox, the same safety net as a project with
// no orchestrator, but the batch stays pending: the orchestrator still gets it
// when it is relaunched.
func (c *Coordinator) holdForTarget(ctx context.Context, target domain.SessionRecord, batch *PreparedBatch) {
	if c.notifier == nil || !batch.hasDeliverable() {
		return
	}
	deadline := oldestReport(batch.Reports).Add(NoOrchestratorGrace)
	now := c.now().UTC()
	if now.Before(deadline) {
		batch.retryCap = deadline
		return
	}
	var body strings.Builder
	fmt.Fprintf(&body, "Orchestrator %s has stopped (its agent exited), so these reports are waiting for it. They will be delivered to it when it is reopened; reopen it to let it act on them:", target.ID)
	appendReportLines(&body, *batch)
	first := batch.Reports[0]
	newest := first.ID
	for _, r := range batch.Reports[1:] {
		if r.ID > newest {
			newest = r.ID
		}
	}
	// One Inbox entry per held set: retries of the same batch upsert it, and a
	// report that joins later gets a new entry that lists it.
	if err := c.notifier.Notify(ctx, ports.NotificationIntent{
		Type: domain.NotificationNeedsInput, SessionID: first.SessionID, ProjectID: batch.ProjectID,
		CreatedAt: now, SourceKey: "report-held:" + string(target.ID) + ":" + newest,
		SessionDisplayName: first.SessionDisplayName,
		Body:               body.String(),
	}); err != nil {
		c.log.Warn("could not put reports held for an exited orchestrator in the Inbox", "project", batch.ProjectID, "orchestrator", target.ID, "error", err)
	}
}

// capRetry bounds a backoff retry time by the batch's retry cap, if any.
func (b PreparedBatch) capRetry(at time.Time) time.Time {
	if !b.retryCap.IsZero() && b.retryCap.Before(at) {
		return b.retryCap
	}
	return at
}

// appendReportLines lists the batch's live (not superseded) reports, one per
// line, for an Inbox notice.
func appendReportLines(body *strings.Builder, batch PreparedBatch) {
	for _, r := range coalesceReports(batch.Reports, batch.Superseded) {
		if _, superseded := batch.Superseded[r.ID]; superseded {
			continue
		}
		fmt.Fprintf(body, "\n- %s (%s): %s", reportSessionLink(r), r.State, strings.TrimSpace(r.Note))
	}
}
