// Package turnnotify synthesizes worker-to-orchestrator reports from agent
// turn facts the daemon already receives: hook signals from Terminal UI
// sessions and the Chat controller's turn lifecycle. A worker that ends its
// turn and then goes quiet without running `tallpine report`, or whose agent session
// ends, would otherwise never tell its orchestrator anything.
package turnnotify

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
	reportsvc "tallpine.eu/tallpine/backend/internal/service/report"
)

// DefaultIdleDelay is how long a worker must stay idle after a turn ends,
// without a new prompt or a tallpine report, before the orchestrator is told.
var DefaultIdleDelay = domain.TurnFallbackDelay

const (
	// MaxExcerptCharacters bounds the quoted last assistant message.
	MaxExcerptCharacters = domain.TurnFallbackExcerptCharacters

	// KindTurnEnded labels the report message so the orchestrator can tell
	// synthesized notifications from worker-authored ones.
	KindTurnEnded = "turn_ended"
	// KindUsageLimited labels the report for a turn stopped by the provider's
	// usage limit, which resumes by itself after the reset.
	KindUsageLimited = "usage_limited"
	// KindExited labels the synthesized report for a worker that exited.
	KindExited = "exited"
	// KindStartFailed labels the synthesized report for a worker whose
	// background start gave up before its agent ran.
	KindStartFailed = "start_failed"
	// KindTerminalPrompt labels the plain message telling the orchestrator a
	// terminal worker stopped on a prompt. It is a message, not a needs-input
	// report: it holds no open wait that could outlive the prompt.
	KindTerminalPrompt = "terminal_prompt"
	// KindTerminalWait is the same for a wait that is not known to be a
	// permission prompt (a question, a login).
	KindTerminalWait = "terminal_wait"
	// KindAuthRequired labels the needs-input report for a worker whose agent
	// login expired.
	KindAuthRequired = "auth_required"
	// KindInputRequired labels the needs-input report for a worker whose agent
	// waits on an approval or a question.
	KindInputRequired = "input_required"

	// Chat controller lifecycle events (service/chat). They carry the
	// controller generation instead of a runtime launch id.
	chatTurnStarted   = "chat.turn.started"
	chatTurnCompleted = "chat.turn.completed"
	// chatReauth is the provider refusing the account (its login expired); the
	// session waits for input instead of ending a turn.
	chatReauth = "chat.account.reauth"
	// An approval or a question the agent put to the user; the matching
	// resolved event fires once nothing is pending any more.
	chatApprovalRequested = "chat.approval.requested"
	chatInputRequested    = "chat.input.requested"
	chatApprovalResolved  = "chat.approval.resolved"
	chatInputResolved     = "chat.input.resolved"
	// chatDisconnected is a lost attachment to a persistent provider, which is
	// not proof the agent stopped; a replacement controller may reattach.
	chatDisconnected = "chat.controller.disconnected"
)

// Applier is the activity pipeline being observed.
type Applier interface {
	ApplyActivitySignal(ctx context.Context, id domain.SessionID, s ports.ActivitySignal) error
}

// Sessions resolves the worker's identity.
type Sessions interface {
	GetSession(context.Context, domain.SessionID) (domain.SessionRecord, bool, error)
}

// Reports is the report service's create boundary.
type Reports interface {
	Create(context.Context, reportsvc.CreateInput) (domain.ReportRecord, error)
}

type stopper interface{ Stop() bool }

// Deps configures an Observer. Next and Sessions are required; Reports is
// required too but may be bound after construction with SetReports.
type Deps struct {
	Fallbacks FallbackStore
	Next      Applier
	Sessions  Sessions
	Reports   Reports
	IdleDelay time.Duration
	Log       *slog.Logger
	// AfterFunc schedules f after d; tests inject a fake clock.
	AfterFunc func(d time.Duration, f func()) stopper

	// NudgeDelay is how long a worker must stay idle after its turn ends, with
	// no report filed and no background job left running, before Tallpine nudges
	// the worker itself. Zero, or a nil Nudger, disables nudging.
	NudgeDelay time.Duration
	// NudgePoll is how often a worker still running a background job is
	// checked again, and NudgeMaxWait how long that waiting lasts at most.
	NudgePoll    time.Duration
	NudgeMaxWait time.Duration
	Nudger       Nudger
	// Jobs counts the worker's running background jobs; nil assumes none.
	Jobs Jobs
	// Now reads the clock; tests inject a fake one.
	Now func() time.Time
	// OrchestratorLive reports whether the worker's reports reach a live
	// orchestrator (its project's, or a parent's in another project); nil
	// assumes they do.
	OrchestratorLive func(context.Context, domain.ProjectID, domain.SessionID) bool
	// OrchestratorAwaits reports whether the worker's receiving orchestrator
	// is idle and waiting on it; a chat turn_ended then skips its quiet hold.
	// nil keeps the hold.
	OrchestratorAwaits func(context.Context, domain.SessionRecord) bool
}

type turn struct {
	launchGeneration string
	gen              uint64
	reported         bool
	finalReported    bool
	// approvedAt is when a review_approved report was filed; a turn that ends
	// within approvalCoverWindow and did nothing else only acknowledges it.
	approvedAt time.Time
	notified   bool
	timer      stopper
	last       string

	// Nudge state. nudged covers this turn; nudges counts nudges sent since
	// the worker last reported or was given work by someone else, and
	// nudgePending marks that the next turn start is the nudge's own.
	nudged       bool
	limitUntil   time.Time // the turn ended on a usage limit until then
	limitAuto    bool
	nudgeTimer   stopper
	waitingSince time.Time
	waitedOnJob  bool
	nudges       int
	nudgePending bool

	// authReported marks that this auth-required episode already told the
	// orchestrator; a completed turn (the account works again) ends it.
	authReported bool
	hold         holdState // B362: turn_ended held back for the worker's own job
	// inputReported marks that this wait on an approval or question already
	// told the orchestrator; resolving it (or ending the turn) ends it.
	inputReported bool
}

// Observer wraps an Applier and turns Stop/SessionEnd facts into reports.
type Observer struct {
	Deps
	mu     sync.Mutex
	turns  map[domain.SessionID]*turn
	closed bool
	wake   chan struct{}
	// finishing holds turn-end text while its signal is being applied (B557).
	finishing map[domain.SessionID]string
	// jobHolds maps a held chat fallback row to when its worker's own job was
	// last seen running (B799).
	jobHolds map[string]time.Time
	// toolWatches times each running Chat tool call by tool-use id (B868).
	toolWatches map[domain.SessionID]map[string]*toolWatch
}

// Close stops all pending notifications and ignores later signals. The daemon
// calls it before detaching Chat controllers at shutdown: a provider stopping
// because this daemon is going away is not the worker's agent session ending.
func (o *Observer) Close() {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.closed = true
	o.wakePending()
	for id, t := range o.turns {
		o.cancel(t)
		delete(o.turns, id)
	}
	for id := range o.toolWatches {
		o.dropToolWatchesLocked(id)
	}
}

func (o *Observer) isClosed() bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.closed
}

// SetReports binds the report boundary after construction. The Chat service
// needs the observer before the report service (which reads Chat artifacts)
// exists; nothing is sent before the idle delay, long after wiring finishes.
func (o *Observer) SetReports(r Reports) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.Reports = r
}

// New constructs an Observer.
func New(d Deps) *Observer {
	if d.IdleDelay <= 0 {
		d.IdleDelay = DefaultIdleDelay
	}
	if d.Log == nil {
		d.Log = slog.Default()
	}
	if d.AfterFunc == nil {
		d.AfterFunc = func(dur time.Duration, f func()) stopper { return time.AfterFunc(dur, f) }
	}
	if d.NudgePoll <= 0 {
		d.NudgePoll = DefaultNudgePoll
	}
	if d.NudgeMaxWait <= 0 {
		d.NudgeMaxWait = DefaultNudgeMaxWait
	}
	if d.Now == nil {
		d.Now = time.Now
	}
	return &Observer{Deps: d, turns: map[domain.SessionID]*turn{}, wake: make(chan struct{}, 1), finishing: map[domain.SessionID]string{},
		toolWatches: map[domain.SessionID]map[string]*toolWatch{}}
}

// workerBusy reports whether the session is mid-turn, so a stale turn_ended
// must not claim it went idle.
func (o *Observer) workerBusy(id domain.SessionID) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	rec, ok, err := o.Sessions.GetSession(ctx, id)
	if err != nil || !ok {
		return false
	}
	return rec.Activity.State.IsBusy()
}
