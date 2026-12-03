package cli

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"tallpine.eu/tallpine/backend/internal/adapters/agent/activitydispatch"
	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/httpd/apitypes"
	"tallpine.eu/tallpine/backend/internal/pricing"
)

type activityCapture struct {
	body string
	path string
	hits int
}

func TestClaudeSubmissionContextMatchesDurableNonce(t *testing.T) {
	t.Setenv("TALLPINE_SESSION_ID", "qa-1")
	t.Setenv("TALLPINE_RUNTIME_LAUNCH_ID", "launch-1")
	cfg := setConfigEnv(t)
	srv, capture := activityServer(t, http.StatusOK, `{"ok":true}`)
	writeRunFileFor(t, cfg, srv)
	previous := ""
	for i := 0; i < 2; i++ {
		stdout, _, err := executeCLI(t, Deps{
			In:           strings.NewReader(`{"session_id":"native","prompt_id":"same-running-prompt","prompt":"continue"}`),
			ProcessAlive: func(int) bool { return true },
		}, "hooks", "claude-code", "user-prompt-submit")
		if err != nil {
			t.Fatal(err)
		}
		var request apitypes.SetActivityRequest
		var output sessionStartHookOutput
		if err := json.Unmarshal([]byte(capture.body), &request); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal([]byte(stdout), &output); err != nil {
			t.Fatal(err)
		}
		if _, err := uuid.Parse(request.SubmissionID); err != nil {
			t.Fatal(err)
		}
		if request.SubmissionID == previous || output.HookSpecificOutput.HookEventName != "UserPromptSubmit" ||
			output.HookSpecificOutput.AdditionalContext != domain.NativeSubmissionContext(request.SubmissionID) {
			t.Fatalf("submission identity mismatch: request=%+v output=%+v", request, output)
		}
		previous = request.SubmissionID
	}
}

func TestClaudeHookReportsNativeEntrypoint(t *testing.T) {
	t.Setenv("TALLPINE_SESSION_ID", "qa-1")
	t.Setenv("TALLPINE_RUNTIME_LAUNCH_ID", "launch-1")
	cfg := setConfigEnv(t)
	srv, capture := activityServer(t, http.StatusOK, `{"ok":true}`)
	writeRunFileFor(t, cfg, srv)
	for _, tc := range []struct{ agent, env, want string }{
		{"claude-code", "sdk-cli", "sdk-cli"},
		{"claude-code", "cli", "cli"},
		{"claude-code", "", ""},
		// Only Claude defines this marker; other harnesses never forward it.
		{"codex", "sdk-cli", ""},
	} {
		t.Setenv("CLAUDE_CODE_ENTRYPOINT", tc.env)
		hits := capture.hits
		if _, _, err := executeCLI(t, Deps{
			In:           strings.NewReader(`{"session_id":"native-side"}`),
			ProcessAlive: func(int) bool { return true },
		}, "hooks", tc.agent, "session-end"); err != nil {
			t.Fatal(err)
		}
		if capture.hits != hits+1 {
			t.Fatalf("%s session-end posted %d activity requests, want 1", tc.agent, capture.hits-hits)
		}
		var request apitypes.SetActivityRequest
		if err := json.Unmarshal([]byte(capture.body), &request); err != nil {
			t.Fatal(err)
		}
		if request.Entrypoint != tc.want {
			t.Fatalf("%s entrypoint %q forwarded as %q, want %q", tc.agent, tc.env, request.Entrypoint, tc.want)
		}
	}
}

func TestClaudeHookReportsItsProcess(t *testing.T) {
	t.Setenv("TALLPINE_SESSION_ID", "qa-1")
	t.Setenv("TALLPINE_RUNTIME_LAUNCH_ID", "launch-1")
	cfg := setConfigEnv(t)
	srv, capture := activityServer(t, http.StatusOK, `{"ok":true}`)
	writeRunFileFor(t, cfg, srv)
	for _, tc := range []struct {
		agent, env string
		want       int
	}{
		{"claude-code", "4242", 4242},
		{"claude-code", "", 0},
		{"claude-code", "not-a-pid", 0},
		{"claude-code", "1", 0},
		// Only Claude names the process running a hook.
		{"codex", "4242", 0},
	} {
		t.Setenv("CLAUDE_PID", tc.env)
		if _, _, err := executeCLI(t, Deps{
			In:           strings.NewReader(`{"session_id":"native-1"}`),
			ProcessAlive: func(int) bool { return true },
		}, "hooks", tc.agent, "stop"); err != nil {
			t.Fatal(err)
		}
		var request apitypes.SetActivityRequest
		if err := json.Unmarshal([]byte(capture.body), &request); err != nil {
			t.Fatal(err)
		}
		if request.ProcessID != tc.want {
			t.Fatalf("%s CLAUDE_PID %q forwarded as %d, want %d", tc.agent, tc.env, request.ProcessID, tc.want)
		}
	}
}

func TestClaudeSubmissionRetryReusesContextNonce(t *testing.T) {
	t.Setenv("TALLPINE_SESSION_ID", "qa-1")
	t.Setenv("TALLPINE_RUNTIME_LAUNCH_ID", "launch-1")
	cfg := setConfigEnv(t)
	var requests []apitypes.SetActivityRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request apitypes.SetActivityRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
		}
		requests = append(requests, request)
		w.Header().Set("Content-Type", "application/json")
		if len(requests) == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = io.WriteString(w, `{"code":"ACTIVITY_PROJECTION_BUSY","message":"retry","requestId":"nonce-retry"}`)
		} else {
			_, _ = io.WriteString(w, `{"ok":true}`)
		}
	}))
	defer srv.Close()
	writeRunFileFor(t, cfg, srv)
	stdout, _, err := executeCLI(t, Deps{
		In: strings.NewReader(`{"session_id":"native","prompt":"continue"}`), ProcessAlive: func(int) bool { return true },
	}, "hooks", "claude-code", "user-prompt-submit")
	if err != nil {
		t.Fatal(err)
	}
	var output sessionStartHookOutput
	if err := json.Unmarshal([]byte(stdout), &output); err != nil {
		t.Fatal(err)
	}
	if len(requests) != 2 || requests[0].SubmissionID == "" || requests[0].SubmissionID != requests[1].SubmissionID ||
		output.HookSpecificOutput.AdditionalContext != domain.NativeSubmissionContext(requests[0].SubmissionID) {
		t.Fatalf("retry changed submission identity: %+v", requests)
	}
}

// activityServer accepts POST /api/v1/sessions/{id}/activity and records what
// the CLI sent. It mirrors sendServer in send_test.go.
func activityServer(t *testing.T, status int, respBody string) (*httptest.Server, *activityCapture) {
	t.Helper()
	capture := &activityCapture{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || !strings.HasSuffix(r.URL.Path, "/activity") {
			http.NotFound(w, r)
			return
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Fatalf("read body: %v", err)
		}
		capture.body = string(body)
		capture.path = r.URL.Path
		capture.hits++
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, respBody)
	}))
	t.Cleanup(srv.Close)
	return srv, capture
}

func assertActivityRequest(t *testing.T, got, want apitypes.SetActivityRequest) {
	t.Helper()
	if got.ObservedAt.IsZero() {
		t.Fatal("hook omitted its observation time")
	}
	// The exact timestamp has a separate deterministic wire-contract test.
	got.ObservedAt = time.Time{}
	// Every hook names the agent that sent it; the value has its own test.
	if got.Harness == "" {
		t.Fatal("hook omitted the agent that sent it")
	}
	got.Harness = ""
	if got != want {
		t.Fatalf("body = %+v, want %+v", got, want)
	}
}

func capturedState(t *testing.T, capture *activityCapture) string {
	t.Helper()
	var req struct {
		State string `json:"state"`
	}
	if err := json.Unmarshal([]byte(capture.body), &req); err != nil {
		t.Fatalf("decode body: %v\nbody=%s", err, capture.body)
	}
	return req.State
}

func TestHooks_ReportsUsageTranscriptMetadata(t *testing.T) {
	t.Setenv("TALLPINE_SESSION_ID", "tp-7")
	t.Setenv("ANTHROPIC_BASE_URL", "")
	t.Setenv("CLAUDE_CODE_USE_BEDROCK", "")
	t.Setenv("CLAUDE_CODE_USE_VERTEX", "")
	cfg := setConfigEnv(t)
	srv, capture := activityServer(t, http.StatusOK, `{"ok":true,"sessionId":"tp-7","state":""}`)
	writeRunFileFor(t, cfg, srv)

	_, errOut, err := executeCLI(t, Deps{
		In: strings.NewReader(`{
			"session_id":"native-7",
			"transcript_path":"/home/user/.claude/projects/p/native-7.jsonl",
			"model":"claude-sonnet",
			"agent_id":"sub-2",
			"agent_transcript_path":"/home/user/.claude/projects/p/agent-sub-2.jsonl",
			"cli_version":"9.4.1"
		}`),
		ProcessAlive: func(int) bool { return true },
	}, "hooks", "claude-code", "subagent-stop")
	if err != nil {
		t.Fatalf("unexpected error: %v\nstderr=%s", err, errOut)
	}
	var req apitypes.SetActivityRequest
	if err := json.Unmarshal([]byte(capture.body), &req); err != nil {
		t.Fatalf("decode body: %v", err)
	}
	if req.AgentSessionID != "native-7" || req.Usage == nil {
		t.Fatalf("request = %+v", req)
	}
	if req.Usage.Harness != "claude-code" ||
		req.Usage.ProviderID != "anthropic" ||
		req.Usage.TranscriptPath != "/home/user/.claude/projects/p/native-7.jsonl" ||
		req.Usage.SubagentID != "sub-2" ||
		req.Usage.SubagentTranscriptPath != "/home/user/.claude/projects/p/agent-sub-2.jsonl" {
		t.Fatalf("usage metadata = %+v", req.Usage)
	}
	if strings.Contains(capture.body, "sourceCliVersion") {
		t.Fatalf("usage request retained obsolete CLI version metadata: %s", capture.body)
	}
}

func TestClaudeHookUsageProviderHintUsesTrustedProcessRouting(t *testing.T) {
	tests := []struct {
		name    string
		baseURL string
		bedrock string
		vertex  string
		foundry string
		want    string
	}{
		{name: "default anthropic", want: "anthropic"},
		{name: "official anthropic api", baseURL: "https://api.anthropic.com/v1/messages", want: "anthropic"},
		{name: "official zai api", baseURL: "https://api.z.ai/api/anthropic", want: "zai"},
		{name: "bedrock precedence", baseURL: "https://custom.invalid", bedrock: "1", want: "bedrock"},
		{name: "vertex precedence", baseURL: "https://api.z.ai", vertex: "true", want: "vertex_ai"},
		// A route Tallpine cannot name is still a route. Reporting silence would make
		// it indistinguishable from "no hook has run", which is what lets the
		// legacy repairer fall back to the model that answered — and that
		// fallback would bill a proxied session at Anthropic list rates.
		{name: "conflicting flags", bedrock: "1", vertex: "1", want: pricing.UnidentifiedBillingRoute},
		{name: "unknown custom route", baseURL: "https://token:secret@custom.invalid/v1",
			want: pricing.UnidentifiedBillingRoute},
		{name: "foundry only", want: pricing.UnidentifiedBillingRoute, foundry: "1"},
		{name: "unparseable base url", baseURL: "://nonsense", want: pricing.UnidentifiedBillingRoute},
		{name: "non http scheme", baseURL: "ftp://example.com", want: pricing.UnidentifiedBillingRoute},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv("ANTHROPIC_BASE_URL", test.baseURL)
			t.Setenv("CLAUDE_CODE_USE_BEDROCK", test.bedrock)
			t.Setenv("CLAUDE_CODE_USE_VERTEX", test.vertex)
			t.Setenv("CLAUDE_CODE_USE_FOUNDRY", test.foundry)
			t.Setenv("ANTHROPIC_API_KEY", "credential-must-not-persist")
			got := activitydispatch.Facts("claude-code", "session-start", []byte(`{"transcript_path":"/tmp/transcript.jsonl"}`)).Usage
			stampClaudeRoute("claude-code", got)
			if got == nil || got.ProviderID != test.want {
				t.Fatalf("usage metadata = %+v, want provider %q", got, test.want)
			}
			encoded, err := json.Marshal(got)
			if err != nil {
				t.Fatal(err)
			}
			if test.baseURL != "" && strings.Contains(string(encoded), test.baseURL) ||
				strings.Contains(string(encoded), "credential-must-not-persist") || strings.Contains(string(encoded), "secret") {
				t.Fatalf("usage metadata persisted routing secret or URL: %s", encoded)
			}
		})
	}

	t.Setenv("ANTHROPIC_BASE_URL", "https://api.z.ai")
	codexUsage := activitydispatch.Facts("codex", "session-start", []byte(`{"transcript_path":"/tmp/rollout.jsonl"}`)).Usage
	stampClaudeRoute("codex", codexUsage)
	if got := codexUsage; got == nil || got.ProviderID != "" {
		t.Fatalf("Codex inherited Claude routing hint: %+v", got)
	}
}

func TestHooks_NotificationReportsBlocked(t *testing.T) {
	t.Setenv("TALLPINE_SESSION_ID", "tp-7")
	cfg := setConfigEnv(t)
	srv, capture := activityServer(t, http.StatusOK, `{"ok":true,"sessionId":"tp-7","state":"blocked"}`)
	writeRunFileFor(t, cfg, srv)

	_, errOut, err := executeCLI(t, Deps{
		In:           strings.NewReader(`{"notification_type":"permission_prompt"}`),
		ProcessAlive: func(int) bool { return true },
	}, "hooks", "claude-code", "notification")
	if err != nil {
		t.Fatalf("unexpected error: %v\nstderr=%s", err, errOut)
	}
	if capture.path != "/api/v1/sessions/tp-7/activity" {
		t.Errorf("path = %q, want /api/v1/sessions/tp-7/activity", capture.path)
	}
	if got := capturedState(t, capture); got != "blocked" {
		t.Errorf("state = %q, want blocked", got)
	}
}

func TestHooks_IdlePromptReportsIdle(t *testing.T) {
	t.Setenv("TALLPINE_SESSION_ID", "tp-7")
	cfg := setConfigEnv(t)
	srv, capture := activityServer(t, http.StatusOK, `{"ok":true,"sessionId":"tp-7","state":"idle"}`)
	writeRunFileFor(t, cfg, srv)

	_, errOut, err := executeCLI(t, Deps{
		In:           strings.NewReader(`{"notification_type":"idle_prompt"}`),
		ProcessAlive: func(int) bool { return true },
	}, "hooks", "claude-code", "notification")
	if err != nil {
		t.Fatalf("unexpected error: %v\nstderr=%s", err, errOut)
	}
	if got := capturedState(t, capture); got != "idle" {
		t.Errorf("state = %q, want idle (idle_prompt is not a blocking request)", got)
	}
}

func TestHooks_DottedProjectSessionIDReportsActivity(t *testing.T) {
	t.Setenv("TALLPINE_SESSION_ID", "acme.dev-2")
	cfg := setConfigEnv(t)
	srv, capture := activityServer(t, http.StatusOK, `{"ok":true}`)
	writeRunFileFor(t, cfg, srv)

	_, errOut, err := executeCLI(t, Deps{
		In:           strings.NewReader(`{}`),
		ProcessAlive: func(int) bool { return true },
	}, "hooks", "claude-code", "stop")
	if err != nil {
		t.Fatalf("unexpected error: %v\nstderr=%s", err, errOut)
	}
	if capture.path != "/api/v1/sessions/acme.dev-2/activity" {
		t.Fatalf("activity path = %q, want the dotted session's activity endpoint", capture.path)
	}
}

func TestHooks_SessionEndReportsExited(t *testing.T) {
	t.Setenv("TALLPINE_SESSION_ID", "tp-7")
	cfg := setConfigEnv(t)
	srv, capture := activityServer(t, http.StatusOK, `{"ok":true}`)
	writeRunFileFor(t, cfg, srv)

	_, _, err := executeCLI(t, Deps{
		In:           strings.NewReader(`{"reason":"logout"}`),
		ProcessAlive: func(int) bool { return true },
	}, "hooks", "claude-code", "session-end")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got := capturedState(t, capture); got != "exited" {
		t.Errorf("state = %q, want exited", got)
	}
}

func TestHooks_ThreadsRuntimeLaunchID(t *testing.T) {
	t.Setenv("TALLPINE_SESSION_ID", "tp-7")
	t.Setenv("TALLPINE_RUNTIME_LAUNCH_ID", "launch-3")
	cfg := setConfigEnv(t)
	srv, capture := activityServer(t, http.StatusOK, `{"ok":true}`)
	writeRunFileFor(t, cfg, srv)

	_, _, err := executeCLI(t, Deps{
		In:           strings.NewReader(`{}`),
		ProcessAlive: func(int) bool { return true },
	}, "hooks", "codex", "stop")
	if err != nil {
		t.Fatal(err)
	}
	var req apitypes.SetActivityRequest
	if err := json.Unmarshal([]byte(capture.body), &req); err != nil {
		t.Fatal(err)
	}
	if req.LaunchID != "launch-3" {
		t.Fatalf("launch id = %q, want launch-3", req.LaunchID)
	}
}

func TestHooks_PayloadLaunchIDFallbackWhenEnvUnset(t *testing.T) {
	t.Setenv("TALLPINE_SESSION_ID", "tp-7")
	cfg := setConfigEnv(t)
	srv, capture := activityServer(t, http.StatusOK, `{"ok":true}`)
	writeRunFileFor(t, cfg, srv)

	_, _, err := executeCLI(t, Deps{
		In:           strings.NewReader(`{"launch_id":"launch-from-payload"}`),
		ProcessAlive: func(int) bool { return true },
	}, "hooks", "claude-code", "permission-request")
	if err != nil {
		t.Fatal(err)
	}
	var req apitypes.SetActivityRequest
	if err := json.Unmarshal([]byte(capture.body), &req); err != nil {
		t.Fatal(err)
	}
	if req.LaunchID != "launch-from-payload" {
		t.Fatalf("launch id = %q, want launch-from-payload", req.LaunchID)
	}
	if got := capturedState(t, capture); got != "blocked" {
		t.Errorf("state = %q, want blocked", got)
	}
}

func TestHooks_StopReportsIdle(t *testing.T) {
	t.Setenv("TALLPINE_SESSION_ID", "tp-7")
	cfg := setConfigEnv(t)
	srv, capture := activityServer(t, http.StatusOK, `{"ok":true}`)
	writeRunFileFor(t, cfg, srv)

	_, _, err := executeCLI(t, Deps{
		In:           strings.NewReader(`{}`),
		ProcessAlive: func(int) bool { return true },
	}, "hooks", "claude-code", "stop")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got := capturedState(t, capture); got != "idle" {
		t.Errorf("state = %q, want idle", got)
	}
}

// Claude fires StopFailure instead of Stop when an API error (usage limit,
// unknown model, expired login) ends the turn. It must report idle, tagged so
// lifecycle treats it as a turn boundary, and must not certify the error text
// as the turn's assistant answer.
func TestHooks_ClaudeStopFailureReportsIdle(t *testing.T) {
	t.Setenv("TALLPINE_SESSION_ID", "tp-7")
	cfg := setConfigEnv(t)
	srv, capture := activityServer(t, http.StatusOK, `{"ok":true}`)
	writeRunFileFor(t, cfg, srv)

	payload := `{"session_id":"native-1","hook_event_name":"StopFailure","error":"rate_limit","error_details":"429 usage limit","last_assistant_message":"API Error: usage limit reached"}`
	_, _, err := executeCLI(t, Deps{
		In:           strings.NewReader(payload),
		ProcessAlive: func(int) bool { return true },
	}, "hooks", "claude-code", "stop-failure")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	var req apitypes.SetActivityRequest
	if err := json.Unmarshal([]byte(capture.body), &req); err != nil {
		t.Fatal(err)
	}
	if req.State != "idle" || req.Event != "stop-failure" || req.AgentSessionID != "native-1" {
		t.Fatalf("request = %#v, want idle stop-failure for native-1", req)
	}
	if req.LatestAssistantUpdate != "" || req.LatestUserPrompt != "" {
		t.Fatalf("stop-failure reported conversation facts: %#v", req)
	}
}

func TestHooks_ClaudeCodePermissionRequestReportsBlocked(t *testing.T) {
	// claude-code installs the pre/post-tool-use trio, so a permission-request
	// blocked state can be correlated and cleared — it is the one harness that
	// reports blocked.
	t.Setenv("TALLPINE_SESSION_ID", "tp-7")
	cfg := setConfigEnv(t)
	srv, capture := activityServer(t, http.StatusOK, `{"ok":true}`)
	writeRunFileFor(t, cfg, srv)

	_, _, err := executeCLI(t, Deps{
		In:           strings.NewReader(`{"tool_name":"Bash"}`),
		ProcessAlive: func(int) bool { return true },
	}, "hooks", "claude-code", "permission-request")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got := capturedState(t, capture); got != "blocked" {
		t.Errorf("state = %q, want blocked", got)
	}
}

func TestHooks_PostToolUseCarriesCorrelationFields(t *testing.T) {
	// Tool-use signals must carry the event and the native tool identity so
	// lifecycle can clear a stale blocked only on the approved tool's post.
	t.Setenv("TALLPINE_SESSION_ID", "tp-7")
	cfg := setConfigEnv(t)
	srv, capture := activityServer(t, http.StatusOK, `{"ok":true}`)
	writeRunFileFor(t, cfg, srv)

	_, _, err := executeCLI(t, Deps{
		In:           strings.NewReader(`{"tool_name":"Bash","tool_use_id":"toolu_42","tool_response":"ok"}`),
		ProcessAlive: func(int) bool { return true },
	}, "hooks", "claude-code", "post-tool-use")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	var req apitypes.SetActivityRequest
	if err := json.Unmarshal([]byte(capture.body), &req); err != nil {
		t.Fatalf("decode body: %v\nbody=%s", err, capture.body)
	}
	want := apitypes.SetActivityRequest{State: "active", Event: "post-tool-use", ToolName: "Bash", ToolUseID: "toolu_42"}
	assertActivityRequest(t, req, want)
}

func TestHooks_EventWithoutToolIdentityOmitsIt(t *testing.T) {
	// Adapters whose payloads carry no tool fields (codex permission-request
	// payload here has tool_name only) still tag the event; missing identity
	// fields stay empty rather than inventing values.
	t.Setenv("TALLPINE_SESSION_ID", "tp-7")
	cfg := setConfigEnv(t)
	srv, capture := activityServer(t, http.StatusOK, `{"ok":true}`)
	writeRunFileFor(t, cfg, srv)

	_, _, err := executeCLI(t, Deps{
		In:           strings.NewReader(`{"tool_name":"Bash"}`),
		ProcessAlive: func(int) bool { return true },
	}, "hooks", "codex", "permission-request")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	var req apitypes.SetActivityRequest
	if err := json.Unmarshal([]byte(capture.body), &req); err != nil {
		t.Fatalf("decode body: %v\nbody=%s", err, capture.body)
	}
	want := apitypes.SetActivityRequest{State: "waiting_input", Event: "permission-request", ToolName: "Bash", ToolUseID: ""}
	assertActivityRequest(t, req, want)
}

func TestHooks_UntrackedEventIsNoOp(t *testing.T) {
	t.Setenv("TALLPINE_SESSION_ID", "tp-7")
	cfg := setConfigEnv(t)
	srv, capture := activityServer(t, http.StatusOK, `{}`)
	writeRunFileFor(t, cfg, srv)

	_, _, err := executeCLI(t, Deps{
		In:           strings.NewReader(`{"notification_type":"auth_success"}`),
		ProcessAlive: func(int) bool { return true },
	}, "hooks", "claude-code", "notification")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if capture.hits != 0 {
		t.Errorf("expected no daemon call for an untracked notification, got %d", capture.hits)
	}
}

// dsh's Claude-compatible hooks plugin posts Claude-shaped payloads with an
// empty transcript_path; each event must reach the daemon with the right state.
func TestHooks_DeepSeekEvents(t *testing.T) {
	tests := []struct {
		event, payload, state, subagent string
	}{
		{"user-prompt-submit", `{"session_id":"dsh-1","transcript_path":"","prompt":"go"}`, "active", ""},
		{"pre-tool-use", `{"session_id":"dsh-1","transcript_path":"","tool_name":"bash","tool_use_id":"c1"}`, "active", ""},
		{"post-tool-use", `{"session_id":"dsh-1","transcript_path":"","tool_name":"bash","tool_use_id":"c1"}`, "active", ""},
		{"stop", `{"session_id":"dsh-1","transcript_path":"","stop_hook_active":false}`, "idle", ""},
		{"subagent-start", `{"session_id":"dsh-child","agent_id":"child-1","agent_type":"general-purpose"}`, "", "child-1"},
		{"subagent-stop", `{"session_id":"dsh-child","agent_id":"child-1","agent_type":"general-purpose"}`, "", "child-1"},
	}
	for _, tt := range tests {
		t.Run(tt.event, func(t *testing.T) {
			t.Setenv("TALLPINE_SESSION_ID", "tp-9")
			t.Setenv("TALLPINE_RUNTIME_LAUNCH_ID", "launch-9")
			cfg := setConfigEnv(t)
			srv, capture := activityServer(t, http.StatusOK, `{"ok":true}`)
			writeRunFileFor(t, cfg, srv)
			_, _, err := executeCLI(t, Deps{In: strings.NewReader(tt.payload), ProcessAlive: func(int) bool { return true }},
				"hooks", "deepseek-harness", tt.event)
			if err != nil {
				t.Fatal(err)
			}
			var req apitypes.SetActivityRequest
			if err := json.Unmarshal([]byte(capture.body), &req); err != nil {
				t.Fatalf("no activity posted for %s: %v", tt.event, err)
			}
			if tt.subagent != "" && req.AgentSessionID != "" {
				t.Fatalf("child session id forwarded as main: %+v", req)
			}
			if tt.subagent == "" && req.AgentSessionID != "dsh-1" {
				t.Fatalf("main session id = %q", req.AgentSessionID)
			}
			if req.State != tt.state || req.SubagentID != tt.subagent || req.Event != tt.event || req.Harness != "deepseek-harness" {
				t.Fatalf("request = %+v", req)
			}
		})
	}
}
