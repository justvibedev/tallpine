package chat_test

import (
	"context"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
)

// B868: the tool calls of a running Chat turn reach lifecycle as tool starts
// and ends, once per call however often the provider re-sends a started
// snapshot (ACP sends pending, then in_progress). A call left open when the
// turn ends is closed before the turn's idle signal.
func TestChatToolCallsReportedAsToolStartsAndEnds(t *testing.T) {
	t.Parallel()
	conv := newFakeConversation()
	conv.onSend = func(providerTurnID string) {
		conv.emit(ports.ChatEvent{Kind: ports.ChatEventTurnStarted, ProviderTurnID: providerTurnID})
	}
	h := newHarnessWithConversation(t, conv)
	turn, err := h.svc.Send(context.Background(), testSession, ports.ChatUserMessage{Text: "build it", ClientMessageID: "c1"})
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	waitSignal(t, h.activity, "chat.turn.started")
	tid := turn.ProviderTurnID
	command := func(kind ports.ChatEventKind, id string, status domain.ActivityStatus) ports.ChatEvent {
		return ports.ChatEvent{
			Kind: kind, ProviderTurnID: tid, ProviderItemID: id, ActivityKind: domain.ActivityKindCommand,
			ActivityStatus: status, Summary: "Run Command", Detail: []byte(`{"command":"xcodebuild -scheme Splitly test"}`),
		}
	}
	conv.emit(command(ports.ChatEventActivityStarted, "t1", domain.ActivityStatusPending))
	conv.emit(command(ports.ChatEventActivityStarted, "t1", domain.ActivityStatusRunning))
	conv.emit(ports.ChatEvent{Kind: ports.ChatEventActivityStarted, ProviderTurnID: tid, ProviderItemID: "r1",
		ActivityKind: domain.ActivityKindReasoning, Summary: "Thinking"})
	conv.emit(ports.ChatEvent{Kind: ports.ChatEventActivityStarted, ProviderTurnID: "other-turn", ProviderItemID: "x1",
		ActivityKind: domain.ActivityKindCommand, Summary: "Run Command"})
	conv.emit(command(ports.ChatEventActivityCompleted, "t1", domain.ActivityStatusCompleted))
	conv.emit(command(ports.ChatEventActivityStarted, "t2", domain.ActivityStatusRunning))
	conv.emit(ports.ChatEvent{Kind: ports.ChatEventTurnCompleted, ProviderTurnID: tid, TurnState: domain.TurnStateCompleted})
	waitSignal(t, h.activity, "chat.turn.completed")

	type step struct{ event, id, name, input string }
	var got []step
	for _, s := range h.activity.snapshot() {
		switch s.Event {
		case "pre-tool-use", "post-tool-use", "post-tool-use-failure":
			if s.State != domain.ActivityActive {
				t.Fatalf("tool signal state = %q, want active", s.State)
			}
			got = append(got, step{s.Event, s.ToolUseID, s.ToolName, s.ToolInput})
		case "chat.turn.completed":
			got = append(got, step{event: s.Event})
		}
	}
	const cmd = "xcodebuild -scheme Splitly test"
	want := []step{
		{"pre-tool-use", "t1", "Run Command", cmd},
		{"post-tool-use", "t1", "Run Command", cmd},
		{"pre-tool-use", "t2", "Run Command", cmd},
		{"post-tool-use-failure", "t2", "Run Command", ""},
		{event: "chat.turn.completed"},
	}
	if len(got) != len(want) {
		t.Fatalf("signals = %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("signal %d = %+v, want %+v (all %+v)", i, got[i], want[i], got)
		}
	}
}

func waitSignal(t *testing.T, activity *recordingActivity, event string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		for _, s := range activity.snapshot() {
			if s.Event == event {
				return
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("no %s signal", event)
}
