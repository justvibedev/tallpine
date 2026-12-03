package turnnotify

import (
	"context"
	"crypto/sha256"
	"fmt"
	"strings"
	"time"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
)

// ApplyActivitySignal forwards to the wrapped pipeline and, if it accepted the
// signal, updates the per-turn notification state.
func (o *Observer) ApplyActivitySignal(ctx context.Context, id domain.SessionID, s ports.ActivitySignal) error {
	defer o.trackFinishing(id, s)()
	if err := o.Next.ApplyActivitySignal(ctx, id, s); err != nil {
		return err
	}
	if nonInteractive(s.NativeEntrypoint) || o.isClosed() {
		return nil
	}
	o.watchToolCalls(id, s)
	// Before the subagent return: a child's permission dialog blocks the
	// whole session, and its tool traffic can be what ends the wait.
	if terminalInputWait(s) {
		o.terminalPrompt(ctx, id, s)
		return nil
	}
	if terminalInputResolved(s) {
		o.terminalPromptResolved(ctx, id, s)
	}
	if s.SubagentID != "" {
		return nil
	}
	switch {
	case s.Event == chatDisconnected:
		return nil
	case s.Event == "session-end" || (s.Valid && s.State == domain.ActivityExited):
		o.sessionEnded(ctx, id, s, s.FinalAssistantMessage)
	case s.Event == "user-prompt-submit" || s.Event == chatTurnStarted:
		o.turnStarted(ctx, id, s)
	case s.Event == chatReauth:
		o.authRequired(ctx, id, s)
	case s.Event == chatApprovalRequested || s.Event == chatInputRequested:
		o.inputRequired(ctx, id, s)
	case s.Event == chatApprovalResolved || s.Event == chatInputResolved:
		o.inputResolved(ctx, id, s)
	case s.Event == chatTurnCompleted:
		o.inputResolved(ctx, id, s)
		o.authRecovered(ctx, id, s)
		o.turnEnded(ctx, id, s, s.FinalAssistantMessage)
	case s.Event == "stop":
		if s.RunningSubagentIDs != nil && len(*s.RunningSubagentIDs) > 0 {
			return nil // a later Stop ends the turn for real
		}
		o.turnEnded(ctx, id, s, s.FinalAssistantMessage)
	}
	return nil
}

// ReportFiled suppresses idle nudges; a terminal/actionable report also
// suppresses the final-result fallback for this turn. A report can arrive
// before the observer saw the turn start (the daemon restarted mid-turn), so
// it opens the turn's state rather than being dropped; the next turn start
// clears it.
func (o *Observer) ReportFiled(r domain.ReportRecord) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	generation := ""
	if rec, found, err := o.Sessions.GetSession(ctx, r.SessionID); err == nil && found {
		generation = notificationGeneration(rec)
	}
	o.communicated(r.SessionID, r.State == domain.ReportDone || r.State == domain.ReportNeedsInput || r.State == domain.ReportStuck, generation)
}

// approvalCoverWindow bounds how long after a review_approved report a turn
// end still counts as the worker merely acknowledging it.
const approvalCoverWindow = 3 * time.Minute

// ApprovalReported records that a review_approved report was filed for the
// worker. It sets only the cover and does not mark the turn reported, so
// nudges and other notices are unaffected. The next turn end inside
// approvalCoverWindow that filed no report or message is not reported again.
func (o *Observer) ApprovalReported(r domain.ReportRecord) {
	if !r.Synthesized || !strings.HasPrefix(r.ID, domain.ReviewApprovedReportIDPrefix) || o.isClosed() {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	generation := ""
	if rec, found, err := o.Sessions.GetSession(ctx, r.SessionID); err == nil && found {
		generation = notificationGeneration(rec)
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	o.turnForGenerationLocked(r.SessionID, generation).approvedAt = o.Now()
}

// MessageSent records that sender delivered a `tallpine send` message to target.
// A worker that messaged its own project's orchestrator has already told it
// what it is doing (often while it waits on a background watcher), so the
// turn counts as reported for idle nudges. A later final result still gets a
// fallback notice. Messages to anyone else leave the turn silent.
func (o *Observer) MessageSent(ctx context.Context, sender, target domain.SessionID) {
	if o.isClosed() {
		return
	}
	if sender != target {
		// Someone handed the worker new work: its turn is no echo of the approval.
		o.mu.Lock()
		if t := o.turns[target]; t != nil {
			t.approvedAt = time.Time{}
		}
		o.mu.Unlock()
	}
	if sender == "" || sender == target {
		return
	}
	from, ok, err := o.Sessions.GetSession(ctx, sender)
	if err != nil || !ok || from.Kind != domain.KindWorker {
		return
	}
	to, ok, err := o.Sessions.GetSession(ctx, target)
	if err != nil || !ok || to.Kind != domain.KindOrchestrator || to.ProjectID != from.ProjectID {
		return
	}
	o.communicated(sender, false, notificationGeneration(from))
}

func (o *Observer) communicated(id domain.SessionID, final bool, generation string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	t := o.turnForGenerationLocked(id, generation)
	t.reported, t.approvedAt = true, time.Time{} // more than acknowledging an earlier approval
	// Later communication cannot undo a final report in this turn.
	t.finalReported = t.finalReported || final
	t.nudges, t.nudgePending = 0, false
	o.cancel(t)
}

func nonInteractive(entrypoint string) bool {
	switch strings.TrimSpace(entrypoint) {
	case "sdk-cli", "sdk-ts", "sdk-py":
		return true
	}
	return false
}

// workerGeneration identifies the live worker generation if the signal
// would be accepted by the lifecycle manager. Next cannot say whether it
// dropped a fenced signal, so the same fences apply here: terminated sessions
// are ignored, a Terminal UI signal must name the current runtime launch and
// carry no controller generation, and a Chat signal must come from the
// current controller generation (provider hooks inherited by a Chat process
// carry none). Orchestrators and reviewers never produce synthesized reports.
func (o *Observer) workerGeneration(ctx context.Context, id domain.SessionID, s ports.ActivitySignal) string {
	rec, ok, err := o.Sessions.GetSession(ctx, id)
	if err != nil || !ok || rec.Kind != domain.KindWorker || rec.IsTerminated {
		return ""
	}
	switch domain.NormalizeSessionMode(rec.Mode) {
	case domain.SessionModeTUI:
		if s.ControllerGeneration == "" && s.LaunchID == rec.Metadata.RuntimeLaunchID {
			return notificationGeneration(rec)
		}
	case domain.SessionModeChat:
		generation := strings.TrimSpace(s.ControllerGeneration)
		if generation != "" && generation == rec.Metadata.ControllerGeneration {
			return notificationGeneration(rec)
		}
	}
	return ""
}

func notificationGeneration(rec domain.SessionRecord) string {
	if domain.NormalizeSessionMode(rec.Mode) == domain.SessionModeChat {
		return "chat:" + rec.Metadata.ControllerGeneration
	}
	return "tui:" + rec.Metadata.RuntimeLaunchID
}

// turnForGenerationLocked scopes retained suppression and timers to a launch.
// An unknown generation (a failed report lookup) cannot invalidate known state.
func (o *Observer) turnForGenerationLocked(id domain.SessionID, generation string) *turn {
	t := o.turns[id]
	if t == nil {
		t = &turn{}
		o.turns[id] = t
	}
	if generation != "" {
		if t.launchGeneration != "" && t.launchGeneration != generation {
			o.cancel(t)
			// Keep the timer fence monotonic so old callbacks cannot match B.
			*t = turn{gen: t.gen}
		}
		t.launchGeneration = generation
	}
	return t
}

// cancel must be called with o.mu held.
func (o *Observer) cancel(t *turn) {
	t.gen++
	if t.timer != nil {
		t.timer.Stop()
		t.timer = nil
	}
	if t.nudgeTimer != nil {
		t.nudgeTimer.Stop()
		t.nudgeTimer = nil
	}
}

func (o *Observer) turnStarted(ctx context.Context, id domain.SessionID, s ports.ActivitySignal) {
	generation := o.workerGeneration(ctx, id, s)
	if generation == "" {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	t := o.turnForGenerationLocked(id, generation)
	o.cancel(t)
	t.reported, t.notified, t.last = false, false, ""
	t.finalReported = false
	t.nudged, t.waitingSince, t.waitedOnJob = false, time.Time{}, false
	t.hold = holdState{}
	if t.nudgePending {
		// This turn answers Tallpine's own nudge: it must not re-arm another one.
		t.nudgePending = false
	} else {
		t.nudges = 0
	}
}

func (o *Observer) turnEnded(ctx context.Context, id domain.SessionID, s ports.ActivitySignal, last string) {
	generation := o.workerGeneration(ctx, id, s)
	if generation == "" {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	durable := o.durableSignal(ctx, id, s)
	t := o.turnForGenerationLocked(id, generation)
	if durable {
		o.wakePending()
	}
	last = liveTurnText(s, last)
	// Chat turn ends are definite (ACP prompt completion) and each nudge is a
	// paid prompt, so only TUI workers get the idle-check nudge.
	nudge := !t.reported && !strings.HasPrefix(generation, "chat:") && o.nudging() && !t.nudged && t.nudges < maxNudgesPerEpisode
	if !t.approvedAt.IsZero() {
		covered := o.Now().Sub(t.approvedAt) <= approvalCoverWindow && s.UsageLimitPausedUntil.IsZero() && s.ContextThrash == ""
		t.approvedAt = time.Time{}
		if covered {
			return
		}
	}
	if t.finalReported || (t.reported && strings.TrimSpace(last) == "") || (t.notified && !nudge) {
		return
	}
	o.cancel(t)
	gen := t.gen
	if !t.notified {
		t.last, t.hold = strings.TrimSpace(last), holdState{}
		t.limitUntil, t.limitAuto = s.UsageLimitPausedUntil, s.UsageLimitAutoResume
		if !t.limitUntil.IsZero() {
			// The last message is earlier work, not why the turn stopped.
			t.last = ""
		}
		if !durable {
			t.timer = o.AfterFunc(o.IdleDelay, func() { o.idleElapsed(id, gen) })
		}
	}
	if nudge {
		t.waitingSince, t.waitedOnJob = time.Time{}, false
		t.nudgeTimer = o.AfterFunc(o.NudgeDelay, func() { o.nudgeDue(id, gen) })
	}
}

// authRequired tells the worker's orchestrator, once per episode, that the
// worker's agent cannot run until its login is renewed. The turn does not end
// (it waits for input), so no turn_ended follows and the orchestrator would
// otherwise never learn the worker is stuck.
func (o *Observer) authRequired(ctx context.Context, id domain.SessionID, s ports.ActivitySignal) {
	generation := o.workerGeneration(ctx, id, s)
	if generation == "" {
		return
	}
	o.mu.Lock()
	t := o.turnForGenerationLocked(id, generation)
	if t.authReported {
		o.mu.Unlock()
		return
	}
	t.authReported = true
	o.mu.Unlock()
	o.send(id, KindAuthRequired, "")
}

// inputRequired tells the worker's orchestrator, once per waiting episode,
// that the worker's agent is blocked on an approval or a question. Neither
// ends the turn, so no turn_ended would follow.
func (o *Observer) inputRequired(ctx context.Context, id domain.SessionID, s ports.ActivitySignal) {
	generation := o.workerGeneration(ctx, id, s)
	if generation == "" {
		return
	}
	o.mu.Lock()
	t := o.turnForGenerationLocked(id, generation)
	if t.inputReported {
		o.mu.Unlock()
		return
	}
	t.inputReported = true
	o.mu.Unlock()
	what := strings.TrimSpace(s.Waiting)
	if s.Event == chatApprovalRequested {
		what = approvalNotice(s, what)
	} else {
		what = questionNotice(s, what)
	}
	reportID := ""
	if rid := strings.TrimSpace(s.ApprovalRequestID); s.Event == chatApprovalRequested && rid != "" {
		// A restarted daemon replays the pending request into a fresh
		// observer; the stable id makes the report idempotent across that.
		reportID = fmt.Sprintf("auto-approval:%x", sha256.Sum256([]byte(string(id)+"\x00"+rid)))
	}
	o.sendWithID(id, KindInputRequired, what, reportID)
}

// inputResolved ends a waiting episode so a later wait reports again.
func (o *Observer) inputResolved(ctx context.Context, id domain.SessionID, s ports.ActivitySignal) {
	generation := o.workerGeneration(ctx, id, s)
	if generation == "" {
		return
	}
	o.mu.Lock()
	o.turnForGenerationLocked(id, generation).inputReported = false
	o.mu.Unlock()
}

// authRecovered ends an auth-required episode: a turn completed, so the
// account works again and a later failure is a new episode.
func (o *Observer) authRecovered(ctx context.Context, id domain.SessionID, s ports.ActivitySignal) {
	generation := o.workerGeneration(ctx, id, s)
	if generation == "" {
		return
	}
	o.mu.Lock()
	o.turnForGenerationLocked(id, generation).authReported = false
	o.mu.Unlock()
}

func (o *Observer) idleElapsed(id domain.SessionID, gen uint64) {
	// A durable row may have been committed after the timer was armed.
	if o.durablyCovered(id) {
		return
	}
	// A late Stop hook of the previous turn can arm this timer after the next
	// prompt began; a worker that is working is not idle. A worker paused on its
	// user (waiting_input) still counts as idle here: a TUI agent that ends its
	// turn with a question reaches waiting_input before this timer fires and
	// has no other path to the orchestrator.
	if o.workerBusy(id) {
		return
	}
	o.mu.Lock()
	t := o.turns[id]
	if o.closed || t == nil || t.gen != gen || t.finalReported || t.notified {
		o.mu.Unlock()
		return
	}
	if o.holdForOwnJob(id, t, gen) {
		o.mu.Unlock()
		return
	}
	// The pending nudge check shares this generation, so it stays armed.
	t.notified, t.timer = true, nil
	kind, last := turnEndKind(t.last)
	if !t.limitUntil.IsZero() {
		kind, last = KindUsageLimited, usageLimitDetail(t.limitUntil, t.limitAuto)
	}
	o.mu.Unlock()
	o.send(id, kind, last)
}

func (o *Observer) sessionEnded(ctx context.Context, id domain.SessionID, s ports.ActivitySignal, last string) {
	generation := o.workerGeneration(ctx, id, s)
	if generation == "" {
		return
	}
	intentional := s.IntentionalStop
	if s.LaunchID != "" {
		if rec, found, err := o.Sessions.GetSession(ctx, id); err == nil && found {
			intentional = intentional || rec.Metadata.RuntimeReleasedLaunchID == s.LaunchID
		}
	}
	// A committed completion owns this turn's result even after restart. Keep
	// its original deadline/text and retryable report intent instead of racing
	// it with a second exit report. Emitted/suppressed intents also own the result.
	durable := false
	if !intentional && o.Fallbacks != nil {
		var err error
		durable, err = o.Fallbacks.HasCurrentCompletedTurnFallback(ctx, id)
		if err != nil {
			o.Log.Warn("check exit completion notification", "session", id, "err", err)
			return
		}
	}
	o.mu.Lock()
	t := o.turnForGenerationLocked(id, generation)
	// An unexpected exit replaces the idle timer, but must still carry a
	// newer final result that earlier progress communication did not report.
	pendingFinal := t.timer != nil && t.last != "" && !t.finalReported
	skip := intentional || durable || t.finalReported || t.notified || (t.reported && !pendingFinal)
	o.cancel(t)
	t.notified = true
	if !skip && last == "" {
		last = t.last
	}
	o.mu.Unlock()
	if !skip {
		o.send(id, KindExited, last)
	}
}

// StartFailed tells the worker's orchestrator that the worker never started.
// The spawn already answered success, so without this the orchestrator waits
// on a worker that is not running. reason is the recorded start error.
func (o *Observer) StartFailed(id domain.SessionID, reason string) {
	if o.isClosed() {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	rec, ok, err := o.Sessions.GetSession(ctx, id)
	if err != nil || !ok || rec.Kind != domain.KindWorker || rec.IsTerminated {
		return
	}
	o.mu.Lock()
	if t := o.turns[id]; t != nil {
		o.cancel(t)
		delete(o.turns, id)
	}
	o.mu.Unlock()
	o.send(id, KindStartFailed, reason)
}
