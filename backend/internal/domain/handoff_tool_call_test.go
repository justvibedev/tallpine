package domain

import (
	"strings"
	"testing"
)

func TestHandoffToolCallFromActivityReadsEveryDriversDetail(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name     string
		activity ConversationActivity
		want     HandoffToolCall
	}{
		{
			// Kiro and Claude over ACP: execute_bash with its output in detail.
			name: "acp command",
			activity: ConversationActivity{Kind: ActivityKindCommand, Status: ActivityStatusCompleted, Summary: "Run Command",
				Detail: []byte(`{"protocol":"acp","command":"cat splitly-task.md;\nls -la","input":{"command":"cat splitly-task.md"},"output":"# Splitly: task"}`)},
			want: HandoffToolCall{Kind: ActivityKindCommand, Status: ActivityStatusCompleted, Summary: "Run Command",
				Input: "cat splitly-task.md; ls -la", Output: "# Splitly: task"},
		},
		{
			// Codex: streamed output lives beside the detail, not in it.
			name: "codex command with streamed output",
			activity: ConversationActivity{Kind: ActivityKindCommand, Status: ActivityStatusFailed, Summary: "go test",
				Detail: []byte(`{"command":"go test ./..."}`), CommandOutput: "FAIL\n"},
			want: HandoffToolCall{Kind: ActivityKindCommand, Status: ActivityStatusFailed, Summary: "go test", Input: "go test ./...", Output: "FAIL"},
		},
		{
			name: "codex mcp tool",
			activity: ConversationActivity{Kind: ActivityKindMCPTool, Status: ActivityStatusCompleted, Summary: "github.search",
				Detail: []byte(`{"toolName":"search","arguments":{"q":"b874"},"result":{"items":[]}}`)},
			want: HandoffToolCall{Kind: ActivityKindMCPTool, Status: ActivityStatusCompleted, Summary: "github.search",
				Input: `{"q":"b874"}`, Output: `{"items":[]}`},
		},
		{
			name: "acp tool",
			activity: ConversationActivity{Kind: ActivityKindMCPTool, Status: ActivityStatusCompleted, Summary: "Read file",
				Detail: []byte(`{"protocol":"acp","input":{"path":"README.md"},"output":"hello"}`)},
			want: HandoffToolCall{Kind: ActivityKindMCPTool, Status: ActivityStatusCompleted, Summary: "Read file",
				Input: `{"path":"README.md"}`, Output: "hello"},
		},
		{
			name: "file change",
			activity: ConversationActivity{Kind: ActivityKindFileChange, Status: ActivityStatusCompleted, Summary: "Edited files",
				Detail: []byte(`{"files":[{"path":"a.go"},{"path":"b.go"}]}`)},
			want: HandoffToolCall{Kind: ActivityKindFileChange, Status: ActivityStatusCompleted, Summary: "Edited files", Input: "a.go, b.go"},
		},
		{
			name:     "error",
			activity: ConversationActivity{Kind: ActivityKindError, Summary: "Provider error", Detail: []byte(`{"message":"rate limited"}`)},
			want:     HandoffToolCall{Kind: ActivityKindError, Summary: "Provider error", Output: "rate limited"},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, ok := HandoffToolCallFromActivity(tt.activity)
			if !ok || got != tt.want {
				t.Fatalf("HandoffToolCallFromActivity = %+v, %v; want %+v", got, ok, tt.want)
			}
		})
	}

	for _, kind := range []ActivityKind{ActivityKindReasoning, ActivityKindPlan, ActivityKindUsage, ActivityKindSystem, ActivityKindApproval} {
		if _, ok := HandoffToolCallFromActivity(ConversationActivity{Kind: kind}); ok {
			t.Fatalf("%s read as a tool call", kind)
		}
	}

	long, _ := HandoffToolCallFromActivity(ConversationActivity{Kind: ActivityKindCommand,
		Detail: []byte(`{"command":"` + strings.Repeat("x", 1000) + `"}`), CommandOutput: strings.Repeat("y", 5000) + "tail"})
	if len([]rune(long.Input)) > handoffToolInputLimit || len([]rune(long.Output)) > handoffToolOutputLimit || !strings.HasSuffix(long.Output, "tail") {
		t.Fatalf("long tool call kept %d input and %d output runes, want both clipped and the output's end kept", len([]rune(long.Input)), len([]rune(long.Output)))
	}
}

func TestHandoffAssistantLabelNamesAnUnfinishedTurn(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		turn HandoffTurn
		want string
	}{
		{HandoffTurn{}, "Assistant"},
		{HandoffTurn{Harness: HarnessKiro, State: TurnStateCompleted}, "Assistant (kiro)"},
		{HandoffTurn{Harness: HarnessKiro, State: TurnStateInterrupted}, "Assistant (kiro, interrupted)"},
		{HandoffTurn{State: TurnStateFailed}, "Assistant (failed)"},
	} {
		if got := handoffAssistantLabel(tt.turn); got != tt.want {
			t.Fatalf("handoffAssistantLabel(%+v) = %q, want %q", tt.turn, got, tt.want)
		}
	}
}
