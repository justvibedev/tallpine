package cli

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"tallpine.eu/tallpine/backend/internal/brand"
)

func capturedAgentSessionID(t *testing.T, capture *activityCapture) string {
	t.Helper()
	var req struct {
		AgentSessionID string `json:"agentSessionId"`
	}
	if err := json.Unmarshal([]byte(capture.body), &req); err != nil {
		t.Fatalf("decode body: %v\nbody=%s", err, capture.body)
	}
	return req.AgentSessionID
}

func TestHooks_ReviewerRoutesToReviewActivity(t *testing.T) {
	t.Setenv("TALLPINE_REVIEW_SESSION_ID", "review-7")
	t.Setenv("TALLPINE_REVIEW_WORKER_SESSION_ID", "worker-7")
	t.Setenv("TALLPINE_REVIEW_HARNESS", "codex")
	cfg := setConfigEnv(t)
	srv, capture := activityServer(t, http.StatusOK, `{"ok":true,"reviewSessionId":"review-7"}`)
	writeRunFileFor(t, cfg, srv)

	_, errOut, err := executeCLI(t, Deps{
		In:           strings.NewReader(`{"session_id":"codex-native-1"}`),
		ProcessAlive: func(int) bool { return true },
	}, "hooks", "codex", "session-start")
	if err != nil {
		t.Fatalf("unexpected error: %v\nstderr=%s", err, errOut)
	}
	if capture.path != "/api/v1/reviews/review-7/activity" {
		t.Fatalf("path = %q, want /api/v1/reviews/review-7/activity", capture.path)
	}
	if got := capturedAgentSessionID(t, capture); got != "codex-native-1" {
		t.Fatalf("agentSessionId = %q, want codex-native-1", got)
	}
}

func TestHooks_ReviewerActivityOmitsToolCorrelationFields(t *testing.T) {
	t.Setenv("TALLPINE_REVIEW_SESSION_ID", "review-7")
	t.Setenv("TALLPINE_REVIEW_WORKER_SESSION_ID", "worker-7")
	t.Setenv("TALLPINE_REVIEW_HARNESS", "claude-code")
	cfg := setConfigEnv(t)
	srv, capture := activityServer(t, http.StatusOK, `{"ok":true,"reviewSessionId":"review-7"}`)
	writeRunFileFor(t, cfg, srv)

	_, errOut, err := executeCLI(t, Deps{
		In:           strings.NewReader(`{"tool_name":"Bash","tool_use_id":"toolu_42","tool_response":"ok"}`),
		ProcessAlive: func(int) bool { return true },
	}, "hooks", "claude-code", "post-tool-use")
	if err != nil {
		t.Fatalf("unexpected error: %v\nstderr=%s", err, errOut)
	}
	if capture.path != "/api/v1/reviews/review-7/activity" {
		t.Fatalf("path = %q, want /api/v1/reviews/review-7/activity", capture.path)
	}
	var req map[string]any
	if err := json.Unmarshal([]byte(capture.body), &req); err != nil {
		t.Fatalf("decode body: %v\nbody=%s", err, capture.body)
	}
	if _, ok := req["toolName"]; ok {
		t.Fatalf("reviewer activity included toolName: body=%s", capture.body)
	}
	if _, ok := req["toolUseId"]; ok {
		t.Fatalf("reviewer activity included toolUseId: body=%s", capture.body)
	}
}

func TestHooks_ReviewerRoutingTakesPrecedenceOverWorkerSession(t *testing.T) {
	t.Setenv("TALLPINE_REVIEW_SESSION_ID", "review-7")
	t.Setenv("TALLPINE_REVIEW_WORKER_SESSION_ID", "worker-context-only")
	t.Setenv("TALLPINE_SESSION_ID", "worker-7")
	cfg := setConfigEnv(t)
	srv, capture := activityServer(t, http.StatusOK, `{"ok":true}`)
	writeRunFileFor(t, cfg, srv)

	_, errOut, err := executeCLI(t, Deps{
		In:           strings.NewReader(`{"session_id":"codex-native-1"}`),
		ProcessAlive: func(int) bool { return true },
	}, "hooks", "codex", "session-start")
	if err != nil {
		t.Fatalf("unexpected error: %v\nstderr=%s", err, errOut)
	}
	if capture.path != "/api/v1/reviews/review-7/activity" {
		t.Fatalf("path = %q, want reviewer route", capture.path)
	}
}

func TestHooks_ReviewWorkerSessionIDDoesNotRouteWithoutReviewSessionID(t *testing.T) {
	t.Setenv("TALLPINE_REVIEW_WORKER_SESSION_ID", "worker-context-only")
	t.Setenv("TALLPINE_SESSION_ID", "")
	cfg := setConfigEnv(t)
	srv, capture := activityServer(t, http.StatusOK, `{"ok":true}`)
	writeRunFileFor(t, cfg, srv)

	_, errOut, err := executeCLI(t, Deps{
		In:           strings.NewReader(`{"session_id":"codex-native-1"}`),
		ProcessAlive: func(int) bool { return true },
	}, "hooks", "codex", "session-start")
	if err != nil {
		t.Fatalf("unexpected error: %v\nstderr=%s", err, errOut)
	}
	if capture.hits != 0 {
		t.Fatalf("review worker context routed unexpectedly: path=%q body=%s", capture.path, capture.body)
	}
}

func TestHooks_ReviewerPermissionRequestAnswersInsteadOfBlocking(t *testing.T) {
	// Claude Code ≥ 2.1.257 prompts on Bash commands its analyzer cannot verify
	// even when an allow rule matches (#4810). A headless reviewer has nobody to
	// answer, so the hook decides: the exact submit shapes are allowed, anything
	// else is denied, and no blocked activity is reported either way.
	// The shell literal, JSON-escaped for the hook payload; `it'\''s` is the
	// prompt's shell-escaped single quote.
	const submitJSON = `'{ \"reviews\": [ { \"runId\": \"run-1\", \"verdict\": \"approved\", \"body\": \"it'\\''s fine\" } ] }'`
	cases := []struct {
		name    string
		payload string
		want    string
	}{
		{"tallpine review submit pipe", `{"tool_name":"Bash","tool_input":{"command":"printf '%s' ` + submitJSON + ` | tallpine review submit --session worker-7 --reviews -"}}`, "allow"},
		{"gh api review post", `{"tool_name":"Bash","tool_input":{"command":"printf '%s' '{ \"event\": \"COMMENT\", \"body\": \"ok\" }' | gh api --method POST repos/acme/app/pulls/12/reviews --input - --jq '.id'"}}`, "allow"},
		{"other worker session", `{"tool_name":"Bash","tool_input":{"command":"printf '%s' '{}' | tallpine review submit --session worker-9 --reviews -"}}`, "deny"},
		{"unset worker session id", `{"tool_name":"Bash","tool_input":{"command":"printf '%s' '{}' | tallpine review submit --session worker-7 --reviews -"}}`, "deny"},
		{"command substitution in operand", `{"tool_name":"Bash","tool_input":{"command":"printf '%s' '{}'$(id) | tallpine review submit --session worker-7 --reviews -"}}`, "deny"},
		{"heredoc submit", `{"tool_name":"Bash","tool_input":{"command":"cat > /tmp/r.json <<'EOF'\n{}\nEOF\nao review submit --session worker-7 --reviews - < /tmp/r.json"}}`, "deny"},
		{"env inspection", `{"tool_name":"Bash","tool_input":{"command":"pip3 show pkg | sed -n 1p; cat \"$(pip3 show pkg)\" || python3 -c \"print(1)\""}}`, "deny"},
		{"non-bash tool", `{"tool_name":"Read","tool_input":{"file_path":"/etc/passwd"}}`, "deny"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("TALLPINE_REVIEW_SESSION_ID", "review-7")
			t.Setenv("TALLPINE_REVIEW_WORKER_SESSION_ID", "worker-7")
			t.Setenv(brand.Env("REVIEW_PRS"), "acme/app/12")
			if tc.name == "unset worker session id" {
				t.Setenv("TALLPINE_REVIEW_WORKER_SESSION_ID", "")
			}
			t.Setenv("TALLPINE_REVIEW_HARNESS", "claude-code")
			cfg := setConfigEnv(t)
			srv, capture := activityServer(t, http.StatusOK, `{"ok":true}`)
			writeRunFileFor(t, cfg, srv)

			out, errOut, err := executeCLI(t, Deps{
				In:           strings.NewReader(tc.payload),
				ProcessAlive: func(int) bool { return true },
			}, "hooks", "claude-code", "permission-request")
			if err != nil {
				t.Fatalf("unexpected error: %v\nstderr=%s", err, errOut)
			}
			if capture.hits != 0 {
				t.Fatalf("reviewer permission-request reported activity; body=%s", capture.body)
			}
			var res claudePermissionHookOutput
			if err := json.Unmarshal([]byte(out), &res); err != nil {
				t.Fatalf("decode hook output: %v\nout=%s", err, out)
			}
			if res.HookSpecificOutput.HookEventName != "PermissionRequest" {
				t.Fatalf("hookEventName = %q", res.HookSpecificOutput.HookEventName)
			}
			if got := res.HookSpecificOutput.Decision.Behavior; got != tc.want {
				t.Fatalf("behavior = %q, want %q\nout=%s", got, tc.want, out)
			}
			if tc.want == "deny" && res.HookSpecificOutput.Decision.Message == "" {
				t.Fatalf("deny carried no message: %s", out)
			}
		})
	}
}

func TestReviewerPermissionDecision_BindsGhReviewPostToTheRunsPRs(t *testing.T) {
	post := func(path, body string) string {
		cmd := "printf '%s' '" + body + "' | gh api --method POST repos/" + path + "/reviews --input - --jq '.id'"
		b, _ := json.Marshal(map[string]any{"tool_name": "Bash", "tool_input": map[string]string{"command": cmd}})
		return string(b)
	}
	const allowed = "acme/app/12,acme/other/3"
	cases := []struct {
		name, payload, want string
	}{
		{"COMMENT on the run's PR", post("acme/app/pulls/12", `{"event":"COMMENT","body":"it'\''s ok"}`), "allow"},
		{"REQUEST_CHANGES on a queued PR", post("acme/other/pulls/3", `{"event":"REQUEST_CHANGES","body":"x"}`), "allow"},
		{"case-insensitive owner", post("Acme/App/pulls/12", `{"event":"COMMENT"}`), "allow"},
		{"cross-repo", post("victim-org/prod-infra/pulls/7", `{"event":"COMMENT","body":"x"}`), "deny"},
		{"other PR number", post("acme/app/pulls/13", `{"event":"COMMENT"}`), "deny"},
		{"APPROVE", post("acme/app/pulls/12", `{"event":"APPROVE","body":"lgtm"}`), "deny"},
		{"case-variant event override", post("acme/app/pulls/12", `{"event":"APPROVE","Event":"COMMENT"}`), "deny"},
		{"duplicate event key", post("acme/app/pulls/12", `{"event":"APPROVE","event":"COMMENT"}`), "deny"},
		{"no event", post("acme/app/pulls/12", `{"body":"x"}`), "deny"},
		{"invalid json", post("acme/app/pulls/12", `not json`), "deny"},
		{"chained", `{"tool_name":"Bash","tool_input":{"command":"printf '%s' '{\"event\":\"COMMENT\"}' | gh api --method POST repos/acme/app/pulls/12/reviews --input - --jq '.id'; id"}}`, "deny"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := reviewerPermissionDecision([]byte(tc.payload), "worker-7", allowed).HookSpecificOutput.Decision.Behavior
			if got != tc.want {
				t.Fatalf("behavior = %q, want %q", got, tc.want)
			}
		})
	}
	if got := reviewerPermissionDecision([]byte(post("acme/app/pulls/12", `{"event":"COMMENT"}`)), "worker-7", "").HookSpecificOutput.Decision.Behavior; got != "deny" {
		t.Fatalf("unset PR list allowed a post: %q", got)
	}
}

// A DeepSeek subagent event carries the CHILD's session id. The worker path
// drops it (it would replace the main resume id); the reviewer path always
// forwarded it, and a refactor must not change that.
func TestHooks_ReviewerKeepsDeepSeekSubagentSessionID(t *testing.T) {
	t.Setenv("TALLPINE_REVIEW_SESSION_ID", "review-7")
	t.Setenv("TALLPINE_REVIEW_WORKER_SESSION_ID", "worker-7")
	cfg := setConfigEnv(t)
	srv, capture := activityServer(t, http.StatusOK, `{"ok":true,"reviewSessionId":"review-7"}`)
	writeRunFileFor(t, cfg, srv)

	_, errOut, err := executeCLI(t, Deps{
		In:           strings.NewReader(`{"session_id":"child-sess","agent_id":"ds-child"}`),
		ProcessAlive: func(int) bool { return true },
	}, "hooks", "deepseek-harness", "subagent-start")
	if err != nil {
		t.Fatalf("unexpected error: %v\nstderr=%s", err, errOut)
	}
	if capture.path != "/api/v1/reviews/review-7/activity" {
		t.Fatalf("path = %q", capture.path)
	}
	if got := capturedAgentSessionID(t, capture); got != "child-sess" {
		t.Fatalf("reviewer agentSessionId = %q, want child-sess (raw payload id)", got)
	}
}
