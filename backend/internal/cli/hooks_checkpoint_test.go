package cli

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/adapters/agent/activitydispatch"
	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/httpd/apitypes"
)

func TestHooks_ClaudeStopCarriesRunningSubagents(t *testing.T) {
	t.Setenv("TALLPINE_SESSION_ID", "tp-7")
	t.Setenv("TALLPINE_RUNTIME_LAUNCH_ID", "launch-3")
	cfg := setConfigEnv(t)
	srv, capture := activityServer(t, http.StatusOK, `{"ok":true}`)
	writeRunFileFor(t, cfg, srv)
	payload := `{"session_id":"native-main","background_tasks":[{"id":"child-1","type":"subagent","status":"running"},{"id":"shell-1","type":"bash","status":"running"}]}`
	_, _, err := executeCLI(t, Deps{
		In: strings.NewReader(payload), ProcessAlive: func(int) bool { return true },
	}, "hooks", "claude-code", "stop")
	if err != nil {
		t.Fatal(err)
	}
	var req apitypes.SetActivityRequest
	if err := json.Unmarshal([]byte(capture.body), &req); err != nil {
		t.Fatal(err)
	}
	if req.State != "idle" || req.RunningSubagentIDs == nil || len(*req.RunningSubagentIDs) != 1 || (*req.RunningSubagentIDs)[0] != "child-1" {
		t.Fatalf("Stop request = %+v", req)
	}
	_, _, err = executeCLI(t, Deps{
		In:           strings.NewReader(`{"session_id":"native-main","background_tasks":[]}`),
		ProcessAlive: func(int) bool { return true },
	}, "hooks", "claude-code", "stop")
	if err != nil {
		t.Fatal(err)
	}
	req = apitypes.SetActivityRequest{}
	if err := json.Unmarshal([]byte(capture.body), &req); err != nil {
		t.Fatal(err)
	}
	if req.RunningSubagentIDs == nil || len(*req.RunningSubagentIDs) != 0 {
		t.Fatalf("empty background snapshot lost: %+v", req)
	}
	_, _, err = executeCLI(t, Deps{
		In:           strings.NewReader(`{"session_id":"native-main"}`),
		ProcessAlive: func(int) bool { return true },
	}, "hooks", "claude-code", "stop")
	if err != nil {
		t.Fatal(err)
	}
	req = apitypes.SetActivityRequest{}
	if err := json.Unmarshal([]byte(capture.body), &req); err != nil {
		t.Fatal(err)
	}
	if req.RunningSubagentIDs != nil {
		t.Fatalf("unavailable task registry became an empty snapshot: %+v", req)
	}
	_, _, err = executeCLI(t, Deps{
		In:           strings.NewReader(`{"session_id":"native-main","agent_id":"child-1","background_tasks":[{"id":"child-2","type":"subagent"}]}`),
		ProcessAlive: func(int) bool { return true },
	}, "hooks", "claude-code", "subagent-stop")
	if err != nil {
		t.Fatal(err)
	}
	req = apitypes.SetActivityRequest{}
	if err := json.Unmarshal([]byte(capture.body), &req); err != nil {
		t.Fatal(err)
	}
	if req.SubagentID != "child-1" || req.RunningSubagentIDs == nil || len(*req.RunningSubagentIDs) != 1 || (*req.RunningSubagentIDs)[0] != "child-2" {
		t.Fatalf("SubagentStop parent snapshot = %+v", req)
	}
}

func TestHooks_ClaudeSubagentIdentityDoesNotBecomeMainConversation(t *testing.T) {
	t.Setenv("TALLPINE_SESSION_ID", "tp-7")
	t.Setenv("TALLPINE_RUNTIME_LAUNCH_ID", "launch-3")
	cfg := setConfigEnv(t)
	srv, capture := activityServer(t, http.StatusOK, `{"ok":true}`)
	writeRunFileFor(t, cfg, srv)
	for _, event := range []string{"subagent-start", "pre-tool-use", "subagent-stop"} {
		_, _, err := executeCLI(t, Deps{
			In:           strings.NewReader(`{"session_id":"native-main","agent_id":"child-1","tool_name":"Bash","last_assistant_message":"child answer"}`),
			ProcessAlive: func(int) bool { return true },
		}, "hooks", "claude-code", event)
		if err != nil {
			t.Fatal(err)
		}
		var req apitypes.SetActivityRequest
		if err := json.Unmarshal([]byte(capture.body), &req); err != nil {
			t.Fatal(err)
		}
		if req.SubagentID != "child-1" || req.AgentSessionID != "native-main" || req.LatestAssistantUpdate != "" {
			t.Fatalf("%s request = %+v", event, req)
		}
	}
}

func TestHooks_CodexSubagentEventsCarryChildIdentity(t *testing.T) {
	t.Setenv("TALLPINE_SESSION_ID", "tp-7")
	t.Setenv("TALLPINE_RUNTIME_LAUNCH_ID", "launch-3")
	cfg := setConfigEnv(t)
	srv, capture := activityServer(t, http.StatusOK, `{"ok":true}`)
	writeRunFileFor(t, cfg, srv)
	for _, event := range []string{"subagent-start", "user-prompt-submit", "subagent-stop"} {
		_, _, err := executeCLI(t, Deps{
			In:           strings.NewReader(`{"session_id":"native-root","agent_id":"child-1","last_assistant_message":"child answer"}`),
			ProcessAlive: func(int) bool { return true },
		}, "hooks", "codex", event)
		if err != nil {
			t.Fatal(err)
		}
		var req apitypes.SetActivityRequest
		if err := json.Unmarshal([]byte(capture.body), &req); err != nil {
			t.Fatal(err)
		}
		if req.Event != event || req.SubagentID != "child-1" || req.AgentSessionID != "native-root" || req.LaunchID != "launch-3" ||
			req.LatestUserPrompt != "" || req.LatestAssistantUpdate != "" || req.ProviderTurnID != "" {
			t.Fatalf("%s request = %+v", event, req)
		}
	}
}

func TestHooks_CodexSpawnToolResultCarriesProvisionalChild(t *testing.T) {
	t.Setenv("TALLPINE_SESSION_ID", "tp-7")
	t.Setenv("TALLPINE_RUNTIME_LAUNCH_ID", "launch-3")
	cfg := setConfigEnv(t)
	srv, capture := activityServer(t, http.StatusOK, `{"ok":true}`)
	writeRunFileFor(t, cfg, srv)
	payload := `{"session_id":"native-root","tool_name":"spawn_agent","tool_use_id":"call-1","tool_response":"{\"task_name\":\"/root/worker\"}"}`
	_, _, err := executeCLI(t, Deps{
		In:           strings.NewReader(payload),
		ProcessAlive: func(int) bool { return true },
	}, "hooks", "codex", "post-tool-use")
	if err != nil {
		t.Fatal(err)
	}
	var req apitypes.SetActivityRequest
	if err := json.Unmarshal([]byte(capture.body), &req); err != nil {
		t.Fatal(err)
	}
	if req.Event != "subagent-spawn" || req.SubagentID != "call-1" || req.AgentSessionID != "native-root" || req.LaunchID != "launch-3" || req.State != "" {
		t.Fatalf("spawn request = %+v", req)
	}
	for _, payload := range []string{
		`{"tool_name":"spawn_agent","tool_use_id":"call-1","tool_response":"failed"}`,
		`{"tool_name":"spawn_agent","tool_use_id":"call-1","tool_response":"{\"task_name\":\"/root/worker\"}","agent_id":"child-1"}`,
		`{"tool_name":"collaborationspawn_agent","tool_use_id":"call-1","tool_response":"failed"}`,
		`{"tool_name":"collaborationspawn_agent","tool_use_id":"call-1","tool_response":"{\"task_name\":\"/root/worker\"}","agent_id":"child-1"}`,
		`{"tool_name":"exec_command","tool_use_id":"call-1","tool_response":"{\"task_name\":\"/root/worker\"}"}`,
	} {
		if got := activitydispatch.Facts("codex", "post-tool-use", []byte(payload)).SubagentID; got != "" {
			t.Fatalf("non-root successful spawn parsed as %q from %s", got, payload)
		}
	}
}

func TestHooks_StopReportsOnlyMainAssistantCheckpoint(t *testing.T) {
	t.Setenv("TALLPINE_SESSION_ID", "tp-7")
	t.Setenv("TALLPINE_RUNTIME_LAUNCH_ID", "launch-3")
	cfg := setConfigEnv(t)
	srv, capture := activityServer(t, http.StatusOK, `{"ok":true}`)
	writeRunFileFor(t, cfg, srv)

	payload := `{"prompt":"finish the regression test","last_assistant_message":"I updated the generation fence.","transcript_path":"/tmp/provider/session.jsonl"}`
	observedAt := time.Date(2026, 9, 13, 0, 0, 0, 0, time.UTC)
	_, _, err := executeCLI(t, Deps{
		In:           strings.NewReader(payload),
		Now:          func() time.Time { return observedAt },
		ProcessAlive: func(int) bool { return true },
	}, "hooks", "claude-code", "stop")
	if err != nil {
		t.Fatal(err)
	}
	var req apitypes.SetActivityRequest
	if err := json.Unmarshal([]byte(capture.body), &req); err != nil {
		t.Fatal(err)
	}
	if req.LatestUserPrompt != "" || req.LatestAssistantUpdate != "I updated the generation fence." {
		t.Fatalf("conversation facts = %#v", req)
	}
	if req.TranscriptPath != "/tmp/provider/session.jsonl" {
		t.Fatalf("transcript path = %q", req.TranscriptPath)
	}
	var wire struct {
		ObservedAt time.Time `json:"observedAt"`
	}
	if err := json.Unmarshal([]byte(capture.body), &wire); err != nil || !wire.ObservedAt.Equal(observedAt) {
		t.Fatalf("hook lost its pre-delivery observation time: %v err=%v", wire.ObservedAt, err)
	}
}

func TestHooks_CodexStopDoesNotReportClaudeAssistantCheckpoint(t *testing.T) {
	t.Setenv("TALLPINE_SESSION_ID", "tp-7")
	t.Setenv("TALLPINE_RUNTIME_LAUNCH_ID", "launch-3")
	cfg := setConfigEnv(t)
	srv, capture := activityServer(t, http.StatusOK, `{"ok":true}`)
	writeRunFileFor(t, cfg, srv)

	payload := `{"last_assistant_message":"Claude-only checkpoint field","transcript_path":"/tmp/provider/session.jsonl"}`
	_, _, err := executeCLI(t, Deps{
		In:           strings.NewReader(payload),
		ProcessAlive: func(int) bool { return true },
	}, "hooks", "codex", "stop")
	if err != nil {
		t.Fatal(err)
	}
	var req apitypes.SetActivityRequest
	if err := json.Unmarshal([]byte(capture.body), &req); err != nil {
		t.Fatal(err)
	}
	if req.LatestAssistantUpdate != "" {
		t.Fatalf("Codex Stop promoted Claude-only checkpoint = %q", req.LatestAssistantUpdate)
	}
}

func TestHooks_UserPromptSubmitReportsOnlyMainUserCheckpoint(t *testing.T) {
	t.Setenv("TALLPINE_SESSION_ID", "tp-7")
	t.Setenv("TALLPINE_RUNTIME_LAUNCH_ID", "launch-3")
	cfg := setConfigEnv(t)
	srv, capture := activityServer(t, http.StatusOK, `{"ok":true}`)
	writeRunFileFor(t, cfg, srv)

	payload := `{"prompt":"finish the regression test","last_assistant_message":"stale answer from the prior turn","transcript_path":"/tmp/provider/session.jsonl"}`
	_, _, err := executeCLI(t, Deps{
		In:           strings.NewReader(payload),
		ProcessAlive: func(int) bool { return true },
	}, "hooks", "claude-code", "user-prompt-submit")
	if err != nil {
		t.Fatal(err)
	}
	var req apitypes.SetActivityRequest
	if err := json.Unmarshal([]byte(capture.body), &req); err != nil {
		t.Fatal(err)
	}
	if req.LatestUserPrompt != "finish the regression test" || req.LatestAssistantUpdate != "" ||
		req.ConversationCheckpointOrigin != domain.ConversationCheckpointOriginHuman {
		t.Fatalf("conversation facts = %#v", req)
	}
}

func TestHooks_SubagentStopCannotReportMainConversationCheckpoint(t *testing.T) {
	t.Setenv("TALLPINE_SESSION_ID", "tp-7")
	t.Setenv("TALLPINE_RUNTIME_LAUNCH_ID", "launch-3")
	cfg := setConfigEnv(t)
	srv, capture := activityServer(t, http.StatusOK, `{"ok":true}`)
	writeRunFileFor(t, cfg, srv)

	payload := `{"session_id":"native-main","agent_id":"subagent-1","prompt":"subagent task","last_assistant_message":"subagent answer","transcript_path":"/tmp/provider/session.jsonl","agent_transcript_path":"/tmp/provider/subagent.jsonl"}`
	_, _, err := executeCLI(t, Deps{
		In:           strings.NewReader(payload),
		ProcessAlive: func(int) bool { return true },
	}, "hooks", "claude-code", "subagent-stop")
	if err != nil {
		t.Fatal(err)
	}
	var req apitypes.SetActivityRequest
	if err := json.Unmarshal([]byte(capture.body), &req); err != nil {
		t.Fatal(err)
	}
	if req.LatestUserPrompt != "" || req.LatestAssistantUpdate != "" {
		t.Fatalf("subagent conversation facts escaped onto the main checkpoint: %#v", req)
	}
}

func TestHooks_InternalHandoffStopCannotReportAssistantCheckpoint(t *testing.T) {
	t.Setenv("TALLPINE_SESSION_ID", "tp-7")
	t.Setenv("TALLPINE_RUNTIME_LAUNCH_ID", "launch-3")
	cfg := setConfigEnv(t)
	srv, capture := activityServer(t, http.StatusOK, `{"ok":true}`)
	writeRunFileFor(t, cfg, srv)

	payload := `{"session_id":"native-main","prompt":"<ao-handoff-request switch-id=\"switch-1\">prepare context","last_assistant_message":"internal handoff submitted","transcript_path":"/tmp/provider/session.jsonl"}`
	_, _, err := executeCLI(t, Deps{
		In:           strings.NewReader(payload),
		ProcessAlive: func(int) bool { return true },
	}, "hooks", "claude-code", "stop")
	if err != nil {
		t.Fatal(err)
	}
	var req apitypes.SetActivityRequest
	if err := json.Unmarshal([]byte(capture.body), &req); err != nil {
		t.Fatal(err)
	}
	if req.LatestUserPrompt != "" || req.LatestAssistantUpdate != "" {
		t.Fatalf("internal handoff escaped onto the main checkpoint: %#v", req)
	}
}

func TestHooks_InternalContinuationStopCannotReportConversationCheckpoint(t *testing.T) {
	t.Setenv("TALLPINE_SESSION_ID", "tp-7")
	t.Setenv("TALLPINE_RUNTIME_LAUNCH_ID", "launch-3")
	cfg := setConfigEnv(t)
	srv, capture := activityServer(t, http.StatusOK, `{"ok":true}`)
	writeRunFileFor(t, cfg, srv)

	prompt := "Tallpine transferred the previous agent's context in hidden system instructions. Continue a clear, safe, already-authorized unfinished action; otherwise, acknowledge the current objective and wait for the user."
	payload := `{"session_id":"native-main","prompt":` + mustJSONString(t, prompt) + `,"last_assistant_message":"Tallpine continuation acknowledged","transcript_path":"/tmp/provider/session.jsonl"}`
	_, _, err := executeCLI(t, Deps{
		In:           strings.NewReader(payload),
		ProcessAlive: func(int) bool { return true },
	}, "hooks", "claude-code", "stop")
	if err != nil {
		t.Fatal(err)
	}
	var req apitypes.SetActivityRequest
	if err := json.Unmarshal([]byte(capture.body), &req); err != nil {
		t.Fatal(err)
	}
	if req.LatestUserPrompt != "" || req.LatestAssistantUpdate != "" ||
		req.ConversationCheckpointOrigin != domain.ConversationCheckpointOriginCoordination {
		t.Fatalf("internal continuation escaped onto the completed checkpoint: %#v", req)
	}
}

func TestHooks_NonSwitchingHarnessDoesNotReportConversationFacts(t *testing.T) {
	t.Setenv("TALLPINE_SESSION_ID", "tp-7")
	cfg := setConfigEnv(t)
	srv, capture := activityServer(t, http.StatusOK, `{"ok":true}`)
	writeRunFileFor(t, cfg, srv)

	payload := `{"prompt":"private kiro prompt","last_assistant_message":"private kiro response","transcript_path":"/tmp/kiro/session.jsonl"}`
	_, _, err := executeCLI(t, Deps{
		In:           strings.NewReader(payload),
		ProcessAlive: func(int) bool { return true },
	}, "hooks", "kiro", "stop")
	if err != nil {
		t.Fatal(err)
	}
	var req apitypes.SetActivityRequest
	if err := json.Unmarshal([]byte(capture.body), &req); err != nil {
		t.Fatal(err)
	}
	if req.LatestUserPrompt != "" || req.LatestAssistantUpdate != "" || req.TranscriptPath != "" {
		t.Fatalf("non-switching harness reported conversation facts: %#v", req)
	}
}

func mustJSONString(t *testing.T, value string) string {
	t.Helper()
	b, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
