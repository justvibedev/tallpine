package chat

import (
	"encoding/json"
	"fmt"
	"reflect"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/domain"
)

func TestChatHandoffTurnsCreditEachProviderAndKeepRequestsSentThroughTallpine(t *testing.T) {
	t.Parallel()

	marker := func(sequence int64, source, target domain.AgentHarness, branch string) domain.ConversationActivity {
		detail, err := json.Marshal(providerSwitchActivityDetail{
			Event: "provider_switch", SourceHarness: source, TargetHarness: target, BranchID: branch,
		})
		if err != nil {
			t.Fatal(err)
		}
		return domain.ConversationActivity{Sequence: sequence, Kind: domain.ActivityKindSystem, Detail: detail}
	}
	message := func(sequence int64, turn string, role domain.MessageRole, origin domain.MessageOrigin, text string) domain.ConversationMessage {
		return domain.ConversationMessage{Sequence: sequence, TurnID: turn, Role: role, Origin: origin, Text: text}
	}
	turns := []domain.ConversationTurn{
		{ID: "t1", BranchID: "root", State: domain.TurnStateCompleted},
		{ID: "t2", BranchID: "b-claude", State: domain.TurnStateCompleted},
		{ID: "t3", BranchID: "b-claude", State: domain.TurnStateCompleted},
		{ID: "t4", BranchID: "b-kiro", State: domain.TurnStateCompleted},
		// An edit's branch has no marker of its own.
		{ID: "t5", BranchID: "b-edited", State: domain.TurnStateCompleted},
	}
	messages := []domain.ConversationMessage{
		message(1, "t1", domain.MessageRoleUser, domain.MessageOriginHuman, "typed in the app"),
		message(2, "t1", domain.MessageRoleAssistant, domain.MessageOriginProvider, "codex answered"),
		message(4, "t2", domain.MessageRoleUser, domain.MessageOriginAutomation, "sent with tallpine send"),
		message(5, "t2", domain.MessageRoleAssistant, domain.MessageOriginProvider, "claude answered"),
		message(6, "t3", domain.MessageRoleUser, domain.MessageOriginDaemon, "review batch from the daemon"),
		message(7, "t3", domain.MessageRoleAssistant, domain.MessageOriginProvider, "claude handled the review"),
		message(9, "t4", domain.MessageRoleUser, domain.MessageOriginHuman, "typed after the second switch"),
		message(10, "t4", domain.MessageRoleAssistant, domain.MessageOriginProvider, "kiro answered"),
		message(11, "t5", domain.MessageRoleUser, domain.MessageOriginHuman, "an edited message"),
		message(12, "t5", domain.MessageRoleAssistant, domain.MessageOriginProvider, "kiro answered the edit"),
	}
	activities := []domain.ConversationActivity{
		{Sequence: 2, Kind: domain.ActivityKindSystem, Detail: []byte(`{"event":"something_else"}`)},
		marker(3, domain.HarnessCodex, domain.HarnessClaudeCode, "b-claude"),
		marker(8, domain.HarnessClaudeCode, domain.HarnessKiro, "b-kiro"),
	}

	got := chatHandoffTurns(turns, messages, activities)
	want := []domain.HandoffTurn{
		{UserRequest: "typed in the app", AgentResponse: "codex answered", Harness: domain.HarnessCodex, State: domain.TurnStateCompleted},
		{UserRequest: "sent with tallpine send", AgentResponse: "claude answered", Harness: domain.HarnessClaudeCode, State: domain.TurnStateCompleted},
		{UserRequest: "typed after the second switch", AgentResponse: "kiro answered", Harness: domain.HarnessKiro, State: domain.TurnStateCompleted},
		{UserRequest: "an edited message", AgentResponse: "kiro answered the edit", Harness: domain.HarnessKiro, State: domain.TurnStateCompleted},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("chatHandoffTurns =\n%+v\nwant\n%+v", got, want)
	}

	// A conversation that never switched cannot say who answered.
	unswitched := chatHandoffTurns(turns[:1], messages[:2], nil)
	if len(unswitched) != 1 || unswitched[0].Harness != "" {
		t.Fatalf("unswitched turns = %+v, want one uncredited turn", unswitched)
	}
}

func TestChatHandoffTurnsListUnfinishedTurnsAndLeaveOutWithdrawnOnes(t *testing.T) {
	t.Parallel()

	rolledBack := time.Date(2026, 11, 26, 9, 0, 0, 0, time.UTC)
	turns := []domain.ConversationTurn{
		{ID: "interrupted", State: domain.TurnStateInterrupted},
		{ID: "failed", State: domain.TurnStateFailed, ErrorMessage: "controller ended before the turn completed"},
		{ID: "running", State: domain.TurnStateRunning},
		{ID: "cancelled", State: domain.TurnStateCancelled},
		{ID: "rolled-back", State: domain.TurnStateInterrupted, RolledBackAt: &rolledBack},
		{ID: "delivered", State: domain.TurnStateCompleted, DeliveredInTurnID: "running"},
		{ID: "silent", State: domain.TurnStateCompleted},
	}
	user := func(sequence int64, turn string) domain.ConversationMessage {
		return domain.ConversationMessage{Sequence: sequence, TurnID: turn, Role: domain.MessageRoleUser, Origin: domain.MessageOriginHuman, Text: "ask " + turn}
	}
	reply := func(sequence int64, turn, text string, streaming bool) domain.ConversationMessage {
		return domain.ConversationMessage{Sequence: sequence, TurnID: turn, Role: domain.MessageRoleAssistant, Origin: domain.MessageOriginProvider, Text: text, Streaming: streaming}
	}
	messages := []domain.ConversationMessage{
		user(1, "interrupted"), reply(2, "interrupted", "half done", false),
		user(10, "failed"),
		user(20, "running"), reply(21, "running", "still typing", true),
		user(30, "cancelled"), user(40, "rolled-back"), user(50, "delivered"), user(60, "silent"),
	}
	activities := []domain.ConversationActivity{
		{Sequence: 3, TurnID: "interrupted", Kind: domain.ActivityKindReasoning, Summary: "Thinking"},
	}
	for index := range domain.HandoffToolCallLimit + 2 {
		activities = append(activities, domain.ConversationActivity{
			Sequence: int64(4 + index), TurnID: "interrupted", Kind: domain.ActivityKindCommand,
			Status: domain.ActivityStatusCompleted, Summary: fmt.Sprintf("Run %d", index),
		})
	}

	got := chatHandoffTurns(turns, messages, activities)
	if len(got) != 3 {
		t.Fatalf("turns = %+v, want the interrupted, failed and running turns only", got)
	}
	interrupted, failed, running := got[0], got[1], got[2]
	if interrupted.State != domain.TurnStateInterrupted || interrupted.AgentResponse != "half done" ||
		interrupted.ToolCallsOmitted != 2 || len(interrupted.ToolCalls) != domain.HandoffToolCallLimit ||
		interrupted.ToolCalls[0].Summary != "Run 2" {
		t.Fatalf("interrupted turn = %+v, want its partial output and its latest tool calls", interrupted)
	}
	if failed.State != domain.TurnStateFailed || failed.Error != "controller ended before the turn completed" || failed.AgentResponse != "" {
		t.Fatalf("failed turn = %+v, want it listed with its error", failed)
	}
	if running.State != domain.TurnStateRunning || running.AgentResponse != "still typing" {
		t.Fatalf("running turn = %+v, want the text it has streamed so far", running)
	}
}
