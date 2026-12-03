package lifecycle

import (
	"context"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
)

func chatToolSession(state domain.ActivityState, at time.Time) (*fakeStore, *Manager) {
	st := newFakeStore()
	st.sessions["kiro-1"] = domain.SessionRecord{
		ID: "kiro-1", ProjectID: "p", Mode: domain.SessionModeChat, Harness: domain.HarnessKiro,
		Metadata:      domain.SessionMetadata{ControllerGeneration: "g1"},
		Activity:      domain.Activity{State: state, LastActivityAt: at},
		FirstSignalAt: at,
	}
	return st, New(st, nil)
}

func chatTool(event, useID string, at time.Time) ports.ActivitySignal {
	return ports.ActivitySignal{
		Valid: true, State: domain.ActivityActive, Event: event, Timestamp: at,
		ToolUseID: useID, ToolName: "Run Command", ControllerGeneration: "g1",
	}
}

// B868: a 90-minute Kiro turn kept lastActivityAt at its start while tool
// calls streamed. Each tool start and end of an active turn refreshes it.
func TestChatToolCallsRefreshLastActivityDuringActiveTurn(t *testing.T) {
	ctx := context.Background()
	start := time.Date(2026, 11, 26, 7, 57, 29, 0, time.UTC)
	st, m := chatToolSession(domain.ActivityActive, start)

	later := start.Add(12 * time.Minute)
	m.clock = func() time.Time { return later }
	if err := m.ApplyActivitySignal(ctx, "kiro-1", chatTool("pre-tool-use", "t1", later)); err != nil {
		t.Fatal(err)
	}
	if got := st.sessions["kiro-1"].Activity; got.State != domain.ActivityActive || !got.LastActivityAt.Equal(later) {
		t.Fatalf("activity after tool start = %+v, want active at %v", got, later)
	}
	if steps := m.Steps("kiro-1"); len(steps) != 1 || steps[0].Tool != "Run Command" || !steps[0].EndedAt.IsZero() {
		t.Fatalf("steps after tool start = %+v, want one running Run Command", steps)
	}

	// Within the refresh interval the stored time stays: no write per call.
	soon := later.Add(5 * time.Second)
	m.clock = func() time.Time { return soon }
	if err := m.ApplyActivitySignal(ctx, "kiro-1", chatTool("post-tool-use", "t1", soon)); err != nil {
		t.Fatal(err)
	}
	if got := st.sessions["kiro-1"].Activity.LastActivityAt; !got.Equal(later) {
		t.Fatalf("lastActivityAt = %v, want unchanged %v inside the refresh interval", got, later)
	}
	if steps := m.Steps("kiro-1"); len(steps) != 1 || steps[0].EndedAt.IsZero() {
		t.Fatalf("steps after tool end = %+v, want the call closed", steps)
	}
}

// A chat tool event never moves the state itself: one that arrives while the
// session waits on an approval, or after its turn settled, changes nothing.
func TestChatToolEventsDoNotChangeSettledOrWaitingState(t *testing.T) {
	ctx := context.Background()
	start := time.Date(2026, 11, 26, 8, 0, 0, 0, time.UTC)
	for _, state := range []domain.ActivityState{domain.ActivityIdle, domain.ActivityWaitingInput} {
		st, m := chatToolSession(state, start)
		later := start.Add(time.Minute)
		m.clock = func() time.Time { return later }
		for _, event := range []string{"pre-tool-use", "post-tool-use", "post-tool-use-failure"} {
			if err := m.ApplyActivitySignal(ctx, "kiro-1", chatTool(event, "t1", later)); err != nil {
				t.Fatal(err)
			}
			if got := st.sessions["kiro-1"].Activity; got.State != state || !got.LastActivityAt.Equal(start) {
				t.Fatalf("%s from %s left activity %+v, want it unchanged", event, state, got)
			}
		}
	}
}
