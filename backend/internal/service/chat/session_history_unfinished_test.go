package chat_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
	"tallpine.eu/tallpine/backend/internal/storage/sqlite/store"
)

// B874: a Kiro worker's only turn ran for 90 minutes and ended interrupted, and
// the message queued behind it failed. History said "session has 0" turns.
// Both must be listed with their state, the interrupted turn with the text it
// streamed and the tools it ran; a completed turn lists its tool calls too.
func TestSessionHistoryListsInterruptedAndFailedTurnsWithTheirToolCalls(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	ctx := context.Background()
	start := func(text, providerTurn string, turns int) {
		t.Helper()
		if _, err := h.svc.Send(ctx, testSession, ports.ChatUserMessage{Text: text, Origin: domain.MessageOriginHuman}); err != nil {
			t.Fatalf("Send %q: %v", text, err)
		}
		h.conv.emit(ports.ChatEvent{Kind: ports.ChatEventTurnStarted, ProviderTurnID: providerTurn})
		h.awaitSnapshot(t, func(snapshot store.ConversationSnapshot) bool {
			return len(snapshot.Turns) == turns && snapshot.Turns[turns-1].State == domain.TurnStateRunning
		})
	}
	waitSettled := func(turns int) {
		t.Helper()
		h.awaitSnapshot(t, func(snapshot store.ConversationSnapshot) bool {
			if len(snapshot.Turns) != turns || h.ctrl.State() != ports.ChatControllerReady {
				return false
			}
			for _, turn := range snapshot.Turns {
				if !turn.State.Terminal() {
					return false
				}
			}
			return true
		})
	}
	// The detail an ACP driver (Kiro, Claude) writes for execute_bash.
	command := []byte(`{"protocol":"acp","toolKind":"execute","command":"git status","input":{"command":"git status"},"output":"On branch main"}`)

	start("build Splitly", "provider-turn-1", 1)
	h.conv.emit(
		ports.ChatEvent{Kind: ports.ChatEventMessageDelta, ProviderTurnID: "provider-turn-1", ProviderItemID: "m1", Delta: "Scaffolding the "},
		ports.ChatEvent{Kind: ports.ChatEventActivityStarted, ProviderTurnID: "provider-turn-1", ProviderItemID: "tool-1",
			ActivityKind: domain.ActivityKindCommand, ActivityStatus: domain.ActivityStatusRunning, Summary: "Run Command", Detail: command},
		ports.ChatEvent{Kind: ports.ChatEventActivityCompleted, ProviderTurnID: "provider-turn-1", ProviderItemID: "tool-1",
			ActivityKind: domain.ActivityKindCommand, ActivityStatus: domain.ActivityStatusCompleted, Summary: "Run Command", Detail: command},
		ports.ChatEvent{Kind: ports.ChatEventMessageDelta, ProviderTurnID: "provider-turn-1", ProviderItemID: "m1", Delta: "project"},
	)
	h.awaitSnapshot(t, func(snapshot store.ConversationSnapshot) bool {
		return len(snapshot.Messages) == 2 && snapshot.Messages[1].Text == "Scaffolding the project" && len(snapshot.Activities) == 1 &&
			snapshot.Activities[0].Status == domain.ActivityStatusCompleted
	})
	if err := h.svc.Interrupt(ctx, testSession); err != nil {
		t.Fatalf("Interrupt: %v", err)
	}
	h.conv.emit(ports.ChatEvent{Kind: ports.ChatEventTurnCompleted, ProviderTurnID: "provider-turn-1", TurnState: domain.TurnStateInterrupted})
	waitSettled(1)

	start("status update please", "provider-turn-2", 2)
	h.conv.emit(
		ports.ChatEvent{Kind: ports.ChatEventTurnCompleted, ProviderTurnID: "provider-turn-2", TurnState: domain.TurnStateFailed,
			Err: errors.New("controller ended before the turn completed")},
	)
	waitSettled(2)

	completeTurn(t, h, "say hi", "provider-turn-3")
	waitSettled(3)

	history, total, err := h.svc.SessionHistory(ctx, testSession, 0, 10)
	if err != nil || total != 3 || len(history) != 3 {
		t.Fatalf("history = %+v (total %d), %v; want 3 turns", history, total, err)
	}
	completed, failed, interrupted := history[0], history[1], history[2]
	if completed.UserRequest != "say hi" || completed.State != domain.TurnStateCompleted || completed.AgentResponse != "reply to say hi" {
		t.Fatalf("newest turn = %+v, want the completed turn", completed)
	}
	if failed.UserRequest != "status update please" || failed.State != domain.TurnStateFailed ||
		!strings.Contains(failed.Error, "controller ended before the turn completed") {
		t.Fatalf("failed turn = %+v, want it listed with its error", failed)
	}
	if interrupted.UserRequest != "build Splitly" || interrupted.State != domain.TurnStateInterrupted ||
		interrupted.AgentResponse != "Scaffolding the project" {
		t.Fatalf("interrupted turn = %+v, want it listed with its partial output", interrupted)
	}
	want := domain.HandoffToolCall{Kind: domain.ActivityKindCommand, Status: domain.ActivityStatusCompleted,
		Summary: "Run Command", Input: "git status", Output: "On branch main"}
	if len(interrupted.ToolCalls) != 1 || interrupted.ToolCalls[0] != want {
		t.Fatalf("interrupted turn tool calls = %+v, want [%+v]", interrupted.ToolCalls, want)
	}
}

// A controller that dies mid-turn leaves the turn to the orphan settlement,
// which marks it failed without settling its streamed messages. History must
// still show what the turn streamed.
func TestSessionHistoryShowsTheStreamedTextOfAnOrphanSettledTurn(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	ctx := context.Background()
	if _, err := h.svc.Send(ctx, testSession, ports.ChatUserMessage{Text: "build Splitly", Origin: domain.MessageOriginHuman}); err != nil {
		t.Fatalf("Send: %v", err)
	}
	h.conv.emit(
		ports.ChatEvent{Kind: ports.ChatEventTurnStarted, ProviderTurnID: "provider-turn-1"},
		ports.ChatEvent{Kind: ports.ChatEventMessageDelta, ProviderTurnID: "provider-turn-1", ProviderItemID: "m1", Delta: "Half way there"},
	)
	h.awaitSnapshot(t, func(snapshot store.ConversationSnapshot) bool {
		return len(snapshot.Messages) == 2 && snapshot.Messages[1].Streaming && snapshot.Messages[1].Text == "Half way there"
	})
	if err := h.st.SettleOrphanedRunningTurns(ctx, testSession, time.Now()); err != nil {
		t.Fatalf("SettleOrphanedRunningTurns: %v", err)
	}
	snapshot := h.awaitSnapshot(t, func(snapshot store.ConversationSnapshot) bool {
		return len(snapshot.Turns) == 1 && snapshot.Turns[0].State == domain.TurnStateFailed
	})
	if !snapshot.Messages[1].Streaming {
		t.Fatal("the orphan settlement settled the streamed message; this test no longer covers an unsettled one")
	}

	history, _, err := h.svc.SessionHistory(ctx, testSession, 0, 10)
	if err != nil || len(history) != 1 || history[0].State != domain.TurnStateFailed || history[0].AgentResponse != "Half way there" {
		t.Fatalf("history = %+v, %v; want the failed turn with the text it streamed", history, err)
	}
}
