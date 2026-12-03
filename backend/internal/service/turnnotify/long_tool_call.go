package turnnotify

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
	"tallpine.eu/tallpine/backend/internal/procmem"
	reportsvc "tallpine.eu/tallpine/backend/internal/service/report"
)

// KindLongToolCall labels the notice that a Chat worker's tool call has run
// for LongToolCallDelay without a result while its turn is still going (B868).
const KindLongToolCall = "long_tool_call"

// LongToolCallDelay is how long one tool call may run before the orchestrator
// is told, once per call.
var LongToolCallDelay = 5 * time.Minute

// Bounds of the process listing in a long_tool_call notice.
const (
	maxTreeRows        = 10
	maxTreeCommandRune = 120
)

// ProcessTrees lists a session's process tree, roots first (depth-first). The
// daemon's ProcessJobs implements it beside Jobs.
type ProcessTrees interface {
	ProcessTree(ctx context.Context, rec domain.SessionRecord) ([]procmem.Process, error)
}

// toolWatch is one running Chat tool call the observer times.
type toolWatch struct {
	generation string
	name       string
	input      string
	started    time.Time
	timer      stopper
}

// watchToolCalls arms a timer when a Chat controller reports a tool call
// starting and disarms it when the call ends, the turn settles or the agent
// stops. Terminal sessions are left out: their tool hooks carry no command,
// and their terminal shows what runs.
func (o *Observer) watchToolCalls(id domain.SessionID, s ports.ActivitySignal) {
	o.mu.Lock()
	defer o.mu.Unlock()
	switch {
	case s.ControllerGeneration == "":
	case s.Event == "pre-tool-use" && s.ToolUseID != "" && s.SubagentID == "":
		if o.toolWatches[id] == nil {
			o.toolWatches[id] = map[string]*toolWatch{}
		}
		if _, armed := o.toolWatches[id][s.ToolUseID]; armed {
			return
		}
		w := &toolWatch{generation: s.ControllerGeneration, name: s.ToolName, input: s.ToolInput, started: o.Now()}
		w.timer = o.AfterFunc(LongToolCallDelay, func() { o.longToolCallDue(id, s.ToolUseID, w) })
		o.toolWatches[id][s.ToolUseID] = w
	case isToolEnd(s.Event):
		if w := o.toolWatches[id][s.ToolUseID]; w != nil {
			w.timer.Stop()
			delete(o.toolWatches[id], s.ToolUseID)
		}
	case s.Event == chatTurnStarted || s.Event == chatTurnCompleted || s.Event == chatDisconnected ||
		(s.Valid && s.State == domain.ActivityExited):
		o.dropToolWatchesLocked(id)
	}
}

func isToolEnd(event string) bool {
	return event == "post-tool-use" || event == "post-tool-use-failure"
}

// dropToolWatchesLocked disarms every timed tool call of a session. Caller
// holds o.mu.
func (o *Observer) dropToolWatchesLocked(id domain.SessionID) {
	for _, w := range o.toolWatches[id] {
		w.timer.Stop()
	}
	delete(o.toolWatches, id)
}

// longToolCallDue tells the worker's orchestrator that the call is still
// running. A session waiting on input then (an approval before the tool can
// run, say) is checked again one delay later; one otherwise not active is
// forgotten.
func (o *Observer) longToolCallDue(id domain.SessionID, useID string, w *toolWatch) {
	o.mu.Lock()
	current := o.toolWatches[id][useID] == w && !o.closed
	o.mu.Unlock()
	if !current {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	rec, ok, err := o.Sessions.GetSession(ctx, id)
	if err != nil || !ok || rec.IsTerminated || rec.Kind != domain.KindWorker ||
		domain.NormalizeSessionMode(rec.Mode) != domain.SessionModeChat || rec.Metadata.ControllerGeneration != w.generation {
		o.forgetToolWatch(id, useID, w)
		return
	}
	if rec.Activity.State.NeedsInput() {
		// Waiting on an approval or a question: the tool has not run yet.
		o.mu.Lock()
		if o.toolWatches[id][useID] == w {
			w.started = o.Now()
			w.timer = o.AfterFunc(LongToolCallDelay, func() { o.longToolCallDue(id, useID, w) })
		}
		o.mu.Unlock()
		return
	}
	if rec.Activity.State != domain.ActivityActive {
		// The turn settled without its end reaching the observer.
		o.forgetToolWatch(id, useID, w)
		return
	}
	// Once per call: the entry stays, so a repeated start cannot re-arm it.
	o.mu.Lock()
	reports := o.Reports
	o.mu.Unlock()
	if reports == nil || (o.OrchestratorLive != nil && !o.OrchestratorLive(ctx, rec.ProjectID, id)) {
		return
	}
	var tree []procmem.Process
	if trees, ok := o.Jobs.(ProcessTrees); ok {
		tree, _ = trees.ProcessTree(ctx, rec)
	}
	in := reportsvc.CreateInput{
		ID:        fmt.Sprintf("auto-long-tool:%x", sha256.Sum256([]byte(string(id)+"\x00"+w.generation+"\x00"+useID))),
		SessionID: id, Message: LongToolCallMessage(rec, w.name, w.input, o.Now().Sub(w.started), tree),
		Immediate: true, Synthesized: true,
	}
	if _, err := reports.Create(ctx, in); err != nil && !errors.Is(err, domain.ErrDuplicateReport) {
		o.Log.Warn("long tool call notice failed", "session", id, "err", err)
	}
}

func (o *Observer) forgetToolWatch(id domain.SessionID, useID string, w *toolWatch) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.toolWatches[id][useID] == w {
		delete(o.toolWatches[id], useID)
	}
}

// LongToolCallMessage renders the notice. The tool label, its command and the
// process listing all come from the worker's side, so they ride in its frame.
func LongToolCallMessage(rec domain.SessionRecord, name, input string, elapsed time.Duration, tree []procmem.Process) string {
	var b strings.Builder
	rows := processRows(tree)
	fmt.Fprintf(&b, "[auto] %s: worker %s's tool call has run for %s with no result and its turn is still going. ",
		KindLongToolCall, rec.ID, elapsed.Round(time.Minute))
	// Only the tool's own shell jobs are offered for killing: the agent, its
	// chat host and its MCP servers would end the session, not the call.
	if rows != "" {
		b.WriteString("If it is stuck, kill the stuck command's pid listed below: the tool call then fails and the agent continues.\n")
	} else {
		b.WriteString("No tool process was found to stop; if it is stuck, cancel or restart the worker's turn instead.\n")
	}
	var data strings.Builder
	fmt.Fprintf(&data, "tool: %s\n", truncate(strings.TrimSpace(name), maxToolNameCharacters))
	if input = strings.TrimSpace(input); input != "" {
		fmt.Fprintf(&data, "command: %s\n", truncate(input, 300))
	}
	if rows != "" {
		data.WriteString("processes (pid, cpu, command):\n" + rows)
	}
	room := domain.MaxReportTextCharacters - utf8.RuneCountInString(b.String())
	b.WriteString(framedWithin(rec, strings.TrimRight(data.String(), "\n"), room))
	return truncate(b.String(), domain.MaxReportTextCharacters)
}

// processRows renders the tool's own processes: the shell jobs below the agent
// and what they run, indented by depth. Without a job it lists nothing: the
// rest of the tree is the agent itself.
func processRows(tree []procmem.Process) string {
	byPID := make(map[int]procmem.Process, len(tree))
	for _, p := range tree {
		byPID[p.PID] = p
	}
	depth := func(p procmem.Process) int {
		d := 0
		for parent, ok := byPID[p.PPID]; ok && d < len(tree); parent, ok = byPID[parent.PPID] {
			d++
		}
		return d
	}
	jobs := jobProcesses(tree, byPID)
	if len(jobs) == 0 {
		return ""
	}
	var b strings.Builder
	base := depth(jobs[0])
	for i, p := range jobs {
		if i == maxTreeRows {
			fmt.Fprintf(&b, "… %d more\n", len(jobs)-i)
			break
		}
		indent := max(depth(p)-base, 0)
		fmt.Fprintf(&b, "%s%d %s %s\n", strings.Repeat("  ", indent), p.PID,
			time.Duration(p.CPUSeconds*float64(time.Second)).Round(time.Second), truncate(p.Command, maxTreeCommandRune))
	}
	return b.String()
}

// jobProcesses keeps, in tree order, every process at or below a shell that
// runs under a non-shell (the agent's tool shells, see countShellJobs).
func jobProcesses(tree []procmem.Process, byPID map[int]procmem.Process) []procmem.Process {
	inJob := map[int]bool{}
	var out []procmem.Process
	for _, p := range tree {
		parent, ok := byPID[p.PPID]
		if (ok && inJob[parent.PID]) || (isShell(p.Command) && ok && !isShell(parent.Command)) {
			inJob[p.PID] = true
			out = append(out, p)
		}
	}
	return out
}
