package turnnotify

import (
	"context"
	"strings"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
	"tallpine.eu/tallpine/backend/internal/procmem"
)

// fakeTrees is a Jobs that also lists the session's process tree, as the
// daemon's ProcessJobs does.
type fakeTrees struct{ tree []procmem.Process }

func (f fakeTrees) RunningJobs(context.Context, domain.SessionRecord) (int, error) { return 0, nil }
func (f fakeTrees) ProcessTree(context.Context, domain.SessionRecord) ([]procmem.Process, error) {
	return f.tree, nil
}

// The Splitly run: the chat host runs kiro-cli, whose tool shell runs xcodebuild.
var splitlyTree = []procmem.Process{
	{PID: 100, PPID: 1, Command: "tallpine chat-host"},
	{PID: 200, PPID: 100, Command: "kiro-cli acp", CPUSeconds: 30},
	{PID: 250, PPID: 200, Command: "node mcp-server.js"},
	{PID: 300, PPID: 200, Command: "bash -c xcodebuild -scheme Splitly test"},
	{PID: 400, PPID: 300, Command: "xcodebuild -scheme Splitly test", CPUSeconds: 200},
}

// longHarness is a chat harness with a clock the test moves.
type longHarness struct {
	*harness
	now time.Time
}

func longToolHarness(state domain.ActivityState) *longHarness {
	h := &longHarness{harness: chatHarness()}
	r := h.sessions["w1"]
	r.Activity.State = state
	h.sessions["w1"] = r
	h.o.Jobs = fakeTrees{tree: splitlyTree}
	h.now = time.Date(2026, 11, 26, 8, 0, 0, 0, time.UTC)
	h.o.Now = func() time.Time { return h.now }
	return h
}

func (h *harness) tool(event, useID string) {
	_ = h.o.ApplyActivitySignal(context.Background(), "w1", ports.ActivitySignal{
		Valid: true, State: domain.ActivityActive, Event: event, ControllerGeneration: "g1",
		ToolUseID: useID, ToolName: "Run Command", ToolInput: "xcodebuild -scheme Splitly test",
	})
}

// B868: five tool calls ran over 10 minutes with no signal. A call still
// running after LongToolCallDelay tells the orchestrator once, with the
// command and the processes it runs.
func TestLongChatToolCallTellsTheOrchestratorOnce(t *testing.T) {
	h := longToolHarness(domain.ActivityActive)
	h.tool("pre-tool-use", "t1")
	h.tool("pre-tool-use", "t1") // a repeated started snapshot does not re-arm
	if len(h.pending) != 1 || h.delay != LongToolCallDelay {
		t.Fatalf("timers = %d (delay %v), want one of %v", len(h.pending), h.delay, LongToolCallDelay)
	}
	h.now = h.now.Add(6 * time.Minute)
	h.fire()
	h.tool("pre-tool-use", "t1")
	h.fire()
	if len(h.reports.got) != 1 {
		t.Fatalf("reports = %d, want 1", len(h.reports.got))
	}
	in := h.reports.got[0]
	msg := in.Message
	if !strings.HasPrefix(msg, "[auto] long_tool_call: ") || !in.Synthesized || !in.Immediate || in.Quiet {
		t.Fatalf("report = %+v", in)
	}
	for _, want := range []string{"worker w1's tool call has run for 6m0s", "command: xcodebuild -scheme Splitly test", "300 0s bash -c", "  400 3m20s xcodebuild", "kill"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("message lacks %q:\n%s", want, msg)
		}
	}
	for _, unwanted := range []string{"mcp-server", "chat-host"} {
		if strings.Contains(msg, unwanted) {
			t.Fatalf("message lists the agent's own process %q:\n%s", unwanted, msg)
		}
	}
	if len([]rune(msg)) > domain.MaxReportTextCharacters {
		t.Fatalf("message is %d runes", len([]rune(msg)))
	}
}

// A call that ends, or a turn that settles, before the delay sends nothing.
func TestLongToolCallWatchEndsWithTheCallOrTurn(t *testing.T) {
	for _, end := range []string{"post-tool-use", "post-tool-use-failure", chatTurnCompleted, chatTurnStarted} {
		h := longToolHarness(domain.ActivityActive)
		h.tool("pre-tool-use", "t1")
		if strings.HasPrefix(end, "chat.") {
			h.chat(end, "g1", "", domain.ActivityActive)
		} else {
			h.tool(end, "t1")
		}
		h.fire()
		for _, r := range h.reports.got {
			if strings.Contains(r.Message, KindLongToolCall) {
				t.Fatalf("%s: long_tool_call sent after the call ended: %q", end, r.Message)
			}
		}
	}
}

// While the session waits on an approval the tool has not run yet: the watch
// is checked again a delay later instead of reporting.
func TestLongToolCallWaitsOutAnApproval(t *testing.T) {
	h := longToolHarness(domain.ActivityWaitingInput)
	h.tool("pre-tool-use", "t1")
	h.fire()
	if len(h.reports.got) != 0 || len(h.pending) != 1 {
		t.Fatalf("reports = %d, timers = %d; want none sent and one re-armed", len(h.reports.got), len(h.pending))
	}
	r := h.sessions["w1"]
	r.Activity.State = domain.ActivityActive
	h.sessions["w1"] = r
	h.fire()
	if len(h.reports.got) != 1 {
		t.Fatalf("reports = %d, want 1 once the tool runs", len(h.reports.got))
	}
}

// Terminal tool hooks and other controller generations are not watched.
func TestLongToolCallIgnoresTerminalAndStaleControllers(t *testing.T) {
	h := longToolHarness(domain.ActivityActive)
	_ = h.o.ApplyActivitySignal(context.Background(), "w1", ports.ActivitySignal{
		Valid: true, State: domain.ActivityActive, Event: "pre-tool-use", ToolUseID: "tui", ToolName: "Bash",
	})
	if len(h.pending) != 0 {
		t.Fatalf("terminal tool hook armed %d timers", len(h.pending))
	}
	_ = h.o.ApplyActivitySignal(context.Background(), "w1", ports.ActivitySignal{
		Valid: true, State: domain.ActivityActive, Event: "pre-tool-use", ToolUseID: "old", ToolName: "Run Command",
		ControllerGeneration: "g0",
	})
	h.fire()
	if len(h.reports.got) != 0 {
		t.Fatalf("stale controller's call reported: %+v", h.reports.got)
	}
}

// An MCP or file-change call runs no shell: the tree is the host, the agent
// and its MCP servers, whose pids would end the session if killed. None is
// listed and no kill advice is given.
func TestLongToolCallWithoutShellJobOffersNoPidToKill(t *testing.T) {
	h := longToolHarness(domain.ActivityActive)
	h.o.Jobs = fakeTrees{tree: splitlyTree[:3]} // chat host, kiro-cli, MCP server
	h.tool("pre-tool-use", "t1")
	h.fire()
	if len(h.reports.got) != 1 {
		t.Fatalf("reports = %d, want 1", len(h.reports.got))
	}
	msg := h.reports.got[0].Message
	for _, unwanted := range []string{"kill", "100 ", "200 ", "250 ", "processes"} {
		if strings.Contains(msg, unwanted) {
			t.Fatalf("message offers %q:\n%s", unwanted, msg)
		}
	}
	if !strings.Contains(msg, "No tool process was found") {
		t.Fatalf("message lacks the cancel-the-turn advice:\n%s", msg)
	}
}

// A turn that settled without its end reaching the observer forgets the watch
// instead of re-arming it forever.
func TestLongToolCallForgetsASettledTurn(t *testing.T) {
	h := longToolHarness(domain.ActivityIdle)
	h.tool("pre-tool-use", "t1")
	h.fire()
	if len(h.reports.got) != 0 || len(h.pending) != 0 {
		t.Fatalf("reports = %d, timers = %d; want none", len(h.reports.got), len(h.pending))
	}
}
