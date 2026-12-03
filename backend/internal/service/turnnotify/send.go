package turnnotify

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"time"

	"tallpine.eu/tallpine/backend/internal/domain"
	reportsvc "tallpine.eu/tallpine/backend/internal/service/report"
)

func (o *Observer) send(id domain.SessionID, kind, last string) {
	o.sendWithID(id, kind, last, "")
}

// sendWithID is send with an explicit durable report id (empty derives one for
// exit notices only).
func (o *Observer) sendWithID(id domain.SessionID, kind, last, reportID string) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	rec, ok, err := o.Sessions.GetSession(ctx, id)
	if err != nil || !ok || rec.IsTerminated {
		return
	}
	o.mu.Lock()
	reports, closed := o.Reports, o.closed
	o.mu.Unlock()
	if closed {
		return
	}
	if reports == nil {
		o.Log.Warn("turn notification dropped: report service not bound", "session", id, "kind", kind)
		return
	}
	// A provider can emit both a stopped event and an end-of-stream signal.
	// Keep the same durable identity across retries of this launch's exit.
	if kind == KindExited {
		generation := rec.Metadata.RuntimeLaunchID
		if domain.NormalizeSessionMode(rec.Mode) == domain.SessionModeChat {
			generation = rec.Metadata.ControllerGeneration
		}
		if generation != "" {
			reportID = fmt.Sprintf("auto-exited:%x", sha256.Sum256([]byte(string(id)+"\x00"+generation)))
		}
	}
	// A plain turn end is an FYI: it rides the next real batch or waits out
	// the quiet window instead of waking an idle orchestrator (B192). A chat
	// turn end is definite, so its quiet window is short (B255): an unreported stop
	// surfaces within ChatQuietDelay without waking the orchestrator per turn.
	in := reportsvc.CreateInput{ID: reportID, SessionID: id, Message: Message(kind, rec, last), Immediate: true, Synthesized: true}
	in.Quiet, in.QuietFor = o.quietPolicy(ctx, kind, rec)
	if kind == KindAuthRequired || kind == KindInputRequired {
		// Actionable: the worker cannot proceed until someone renews its login.
		in.State, in.Note, in.Message = domain.ReportNeedsInput, in.Message, ""
	}
	_, err = reports.Create(ctx, in)
	if err != nil && !errors.Is(err, domain.ErrDuplicateReport) {
		o.Log.Warn("turn notification failed", "session", id, "kind", kind, "err", err)
	}
}
