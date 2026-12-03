package codexappserver

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"tallpine.eu/tallpine/backend/internal/agentpolicy"
	"tallpine.eu/tallpine/backend/internal/contextwindow"
	"tallpine.eu/tallpine/backend/internal/ports"
)

// Chat must not be quietly stricter than the terminal path for the same setting.
// Tallpine's own tools that load agent pages ask this before they use the network.
func TestSandboxAllowsNetworkFollowsTheCodexSandbox(t *testing.T) {
	for _, tc := range []struct {
		name           string
		readOnly       bool
		disableNetwork bool
		launchMode     ports.PermissionMode
		turnMode       ports.PermissionMode
		want           bool
	}{
		{"full access at launch", false, false, ports.PermissionModeDefault, "", true},
		{"accept edits at launch", false, false, ports.PermissionModeAcceptEdits, "", true},
		{"auto at launch", false, false, ports.PermissionModeAuto, "", true},
		{"turn narrows full access", false, false, ports.PermissionModeDefault, ports.PermissionModeAcceptEdits, true},
		{"turn widens accept edits", false, false, ports.PermissionModeAcceptEdits, ports.PermissionModeDefault, true},
		{"read-only reviewer", true, false, ports.PermissionModeAcceptEdits, "", true},
		{"read-only background", true, true, ports.PermissionModeAcceptEdits, "", false},
		{"background cannot widen access", true, true, ports.PermissionModeAcceptEdits, ports.PermissionModeBypassPermissions, false},
	} {
		conv := &conversation{readOnly: tc.readOnly, disableNetwork: tc.disableNetwork, launchMode: tc.launchMode}
		if got := conv.SandboxAllowsNetwork(tc.turnMode); got != tc.want {
			t.Errorf("%s: SandboxAllowsNetwork = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestReadOnlyTurnCannotOverrideSandbox(t *testing.T) {
	params := map[string]any{}
	applyTurnSettings(params, ports.ChatTurnSettings{Approval: ports.PermissionModeAuto}, true, false, agentpolicy.Decision{}, "")
	if params["approvalPolicy"] != "never" || params["approvalsReviewer"] != "user" ||
		!reflect.DeepEqual(params["sandboxPolicy"], map[string]any{"type": "readOnly", "networkAccess": true}) {
		t.Fatalf("read-only turn settings = %#v", params)
	}
}

func TestBackgroundReadOnlySandboxPersistsAcrossTurnOverrides(t *testing.T) {
	d, srv := newTestDriver(t)
	conv, err := d.Start(context.Background(), ports.ChatStartConfig{
		WorkspacePath: "/tmp/ws", Permissions: ports.PermissionModeAuto,
		ReadOnly: true, DisableNetwork: true, Ephemeral: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conv.Close() }()
	start := srv.awaitFrame(func(f frame) bool { return f.Method == "thread/start" })
	var startParams map[string]any
	if err := json.Unmarshal(start.Params, &startParams); err != nil {
		t.Fatal(err)
	}
	if startParams["sandbox"] != "read-only" || startParams["approvalPolicy"] != "never" || startParams["approvalsReviewer"] != "user" || startParams["ephemeral"] != true {
		t.Fatalf("background thread settings = %#v", startParams)
	}
	if _, err := conv.SendTurn(context.Background(), ports.ChatUserMessage{Text: "Write a title", Settings: ports.ChatTurnSettings{Approval: ports.PermissionModeBypassPermissions}}); err != nil {
		t.Fatal(err)
	}
	turn := srv.awaitFrame(func(f frame) bool { return f.Method == "turn/start" })
	var turnParams map[string]any
	if err := json.Unmarshal(turn.Params, &turnParams); err != nil {
		t.Fatal(err)
	}
	if turnParams["approvalPolicy"] != "never" || turnParams["approvalsReviewer"] != "user" || !reflect.DeepEqual(turnParams["sandboxPolicy"], map[string]any{"type": "readOnly", "networkAccess": false}) {
		t.Fatalf("background turn settings = %#v", turnParams)
	}
}

func TestBackgroundRefusesNetworkPermissionAndApprovalRequests(t *testing.T) {
	for _, method := range []string{
		"item/permissions/requestApproval",
		"item/commandExecution/requestApproval",
		"item/fileChange/requestApproval",
		"item/tool/requestUserInput",
	} {
		t.Run(method, func(t *testing.T) {
			conv := &conversation{readOnly: true, disableNetwork: true}
			result, err := conv.handleServerRequest(context.Background(), serverRequest{
				Method: method, ID: json.RawMessage(`42`),
				Params: json.RawMessage(`{"threadId":"thread-1","turnId":"turn-1","permissions":{"network":{"enabled":true}},"availableDecisions":["accept","cancel"]}`),
			})
			if result != nil || err == nil || !strings.Contains(err.Error(), "does not permit") || len(conv.pending) != 0 {
				t.Fatalf("background request = %#v, %v, pending = %#v", result, err, conv.pending)
			}
		})
	}
}

// The per-turn shapes are not the same as the thread-level ones: a thread takes
// `sandbox: "workspace-write"`, a turn takes a tagged
// `sandboxPolicy: {type:"workspaceWrite"}`. Sending a thread's shape to a turn is
// rejected as a missing `type`, so this pins the difference.
func TestTurnSettingsUseTheTurnLevelWireShapes(t *testing.T) {
	d, srv := newTestDriver(t)
	conv, err := d.Start(context.Background(), ports.ChatStartConfig{WorkspacePath: "/tmp/ws"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() { _ = conv.Close() }()

	if _, err := conv.SendTurn(context.Background(), ports.ChatUserMessage{
		Text: "go",
		Settings: ports.ChatTurnSettings{
			Model: "gpt-5.6-terra", Effort: "high", Approval: ports.PermissionModeAcceptEdits,
		},
	}); err != nil {
		t.Fatalf("SendTurn: %v", err)
	}

	sent := srv.awaitFrame(func(f frame) bool { return f.Method == "turn/start" })
	var params struct {
		Model          string `json:"model"`
		Effort         string `json:"effort"`
		ApprovalPolicy string `json:"approvalPolicy"`
		SandboxPolicy  struct {
			Type string `json:"type"`
		} `json:"sandboxPolicy"`
	}
	if err := json.Unmarshal(sent.Params, &params); err != nil {
		t.Fatalf("decode turn/start params: %v: %s", err, sent.Params)
	}
	if params.Model != "gpt-5.6-terra" || params.Effort != "high" {
		t.Errorf("model/effort not forwarded: %+v", params)
	}
	if params.ApprovalPolicy != "on-request" {
		t.Errorf("approvalPolicy = %q, want on-request", params.ApprovalPolicy)
	}
	if params.SandboxPolicy.Type != "workspaceWrite" {
		t.Errorf("sandboxPolicy.type = %q; a turn needs the tagged shape", params.SandboxPolicy.Type)
	}
}

// A caller that chooses nothing must produce exactly the payload it did before
// per-turn settings existed: an empty field is not a value the provider has to
// interpret.
func TestNoTurnSettingsSendsNoSettingsFields(t *testing.T) {
	d, srv := newTestDriver(t)
	conv, err := d.Start(context.Background(), ports.ChatStartConfig{WorkspacePath: "/tmp/ws"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() { _ = conv.Close() }()

	if _, err := conv.SendTurn(context.Background(), ports.ChatUserMessage{Text: "go"}); err != nil {
		t.Fatalf("SendTurn: %v", err)
	}

	sent := srv.awaitFrame(func(f frame) bool { return f.Method == "turn/start" })
	var params map[string]json.RawMessage
	if err := json.Unmarshal(sent.Params, &params); err != nil {
		t.Fatalf("decode turn/start params: %v", err)
	}
	for _, key := range []string{"model", "effort", "approvalPolicy", "sandboxPolicy"} {
		if _, present := params[key]; present {
			t.Errorf("unset setting %q was sent anyway", key)
		}
	}
}

// The catalog is the provider's. Hidden models are dropped because offering one
// would fail, while the opened thread's effort is more specific than the generic
// model default returned by model/list.
func TestListModelsKeepsCatalogAndUsesThreadEffort(t *testing.T) {
	d, srv := newTestDriver(t)
	// Scripted before Start: the server goroutine reads this map, so writing it
	// afterwards would race the connection it is already serving.
	srv.reply("thread/start", `{"thread":{"id":"thread-1"},"model":"a","reasoningEffort":"xhigh","cwd":"/tmp/ws"}`)
	srv.reply("model/list", `{"data":[{"id":"a","displayName":"Model A","description":"first","isDefault":true,"hidden":false,"defaultReasoningEffort":"medium","supportedReasoningEfforts":[{"reasoningEffort":"low"},{"reasoningEffort":"xhigh"}]},{"id":"secret","displayName":"Hidden","isDefault":false,"hidden":true,"defaultReasoningEffort":"low","supportedReasoningEfforts":[]},{"id":"b","displayName":"Model B","isDefault":false,"hidden":false,"defaultReasoningEffort":"low","supportedReasoningEfforts":[]}]}`)

	conv, err := d.Start(context.Background(), ports.ChatStartConfig{WorkspacePath: "/tmp/ws"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() { _ = conv.Close() }()

	lister, ok := conv.(ports.ChatModelLister)
	if !ok {
		t.Fatal("conversation does not implement ChatModelLister")
	}

	models, err := lister.ListModels(context.Background())
	if err != nil {
		t.Fatalf("ListModels: %v", err)
	}
	if len(models) != 2 {
		t.Fatalf("got %d models, want the 2 visible ones: %+v", len(models), models)
	}
	if models[0].ID != "a" || models[1].ID != "b" {
		t.Errorf("provider order not preserved: %+v", models)
	}
	if !models[0].Default {
		t.Error("the provider's default was not carried through")
	}
	if got := models[0].Efforts; len(got) != 2 || got[0] != "low" || got[1] != "xhigh" {
		t.Errorf("efforts = %v, want [low xhigh]", got)
	}
	if models[0].DefaultEffort != "xhigh" {
		t.Errorf("default effort = %q, want the thread's xhigh", models[0].DefaultEffort)
	}
}

func TestListModelsUsesConfiguredThreadDefault(t *testing.T) {
	for _, configured := range []string{"nano", "custom-model"} {
		t.Run(configured, func(t *testing.T) {
			d, srv := newTestDriver(t)
			srv.reply("thread/start", `{"thread":{"id":"thread-1"},"model":"`+configured+`","cwd":"/tmp/ws"}`)
			srv.reply("model/list", `{"data":[{"id":"astra","isDefault":true},{"id":"nano","isDefault":false}]}`)
			conv, err := d.Start(context.Background(), ports.ChatStartConfig{WorkspacePath: "/tmp/ws"})
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = conv.Close() }()
			models, err := conv.(ports.ChatModelLister).ListModels(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			for _, model := range models {
				if model.Default != (model.ID == configured) {
					t.Errorf("model %q default = %v, configured thread model = %q", model.ID, model.Default, configured)
				}
			}
		})
	}
}

func TestDiscoverModelsReadsCatalogWithoutOpeningThread(t *testing.T) {
	d, srv := newTestDriver(t)
	srv.reply("model/list", `{"data":[{"id":"gpt-visible","displayName":"GPT Visible","isDefault":true,"hidden":false},{"id":"gpt-hidden","displayName":"GPT Hidden","hidden":true}]}`)

	models, err := d.DiscoverModels(context.Background(), "/tmp/ws", map[string]string{"CODEX_HOME": "/tmp/codex-home"})
	if err != nil {
		t.Fatalf("DiscoverModels: %v", err)
	}
	if len(models) != 1 || models[0].ID != "gpt-visible" || models[0].DisplayName != "GPT Visible" || !models[0].Default {
		t.Fatalf("models = %#v", models)
	}
	if srv.sentMethod("thread/start") {
		t.Fatal("model discovery opened a provider thread")
	}
}

func TestDiscoverModelsDrainsEveryModelListPage(t *testing.T) {
	d, srv := newTestDriver(t)
	srv.respondSequence("model/list",
		`{"data":[{"id":"gpt-first","displayName":"First"}],"nextCursor":"page-2"}`,
		`{"data":[{"id":"gpt-second","displayName":"Second"}]}`,
	)

	models, err := d.DiscoverModels(context.Background(), "/tmp/ws", nil)
	if err != nil {
		t.Fatalf("DiscoverModels: %v", err)
	}
	if len(models) != 2 {
		t.Fatalf("models = %#v, want two pages", models)
	}
	if got := []string{models[0].ID, models[1].ID}; !reflect.DeepEqual(got, []string{"gpt-first", "gpt-second"}) {
		t.Fatalf("model ids = %v, want both pages", got)
	}
	second := srv.awaitFrame(func(f frame) bool {
		if f.Method != "model/list" {
			return false
		}
		var params struct {
			Cursor string `json:"cursor"`
		}
		return json.Unmarshal(f.Params, &params) == nil && params.Cursor == "page-2"
	})
	if second.Method != "model/list" {
		t.Fatalf("second page request = %#v", second)
	}
}

// The on-demand quota read. The reply below is the verbatim account/rateLimits/read
// result from a live pro account, on ONE line: readFrame is line-delimited, so a
// pretty-printed reply hangs the test forever rather than failing it.
func TestReadRateLimitsFromProviderResult(t *testing.T) {
	d, srv := newTestDriver(t)
	srv.reply("account/rateLimits/read", `{"rateLimits":{"limitId":"codex","limitName":null,"primary":{"usedPercent":71,"windowDurationMins":10080,"resetsAt":4102444800},"secondary":null,"credits":{"hasCredits":false,"unlimited":false,"balance":"0"},"individualLimit":null,"spendControlReached":false,"planType":"pro","rateLimitReachedType":null},"rateLimitsByLimitId":{"codex_bengalfox":{"limitId":"codex_bengalfox","limitName":"GPT-5.3-Codex-Spark","primary":{"usedPercent":0,"windowDurationMins":10080,"resetsAt":4102444800},"secondary":null,"credits":null,"individualLimit":null,"spendControlReached":null,"planType":"pro","rateLimitReachedType":null}},"rateLimitResetCredits":{"availableCount":0,"credits":[]}}`)

	conv, err := d.Start(context.Background(), ports.ChatStartConfig{WorkspacePath: "/tmp/ws"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() { _ = conv.Close() }()

	reporter, ok := conv.(ports.ChatUsageReporter)
	if !ok {
		t.Fatal("conversation does not implement ChatUsageReporter")
	}

	limits, err := reporter.ReadRateLimits(context.Background())
	if err != nil {
		t.Fatalf("ReadRateLimits: %v", err)
	}
	if limits.PrimaryUsedPercent != 71 {
		t.Errorf("primary = %v, want 71", limits.PrimaryUsedPercent)
	}
	// The per-model rateLimitsByLimitId breakdown is deliberately not read: the
	// account-level window is what stops the next turn, and reading the finer table
	// would answer a question nobody asked with a much lower number.
	if limits.SecondaryUsedPercent >= 0 {
		t.Errorf("secondary = %v, want negative for a window this account lacks",
			limits.SecondaryUsedPercent)
	}
	if limits.PlanLabel != "pro" {
		t.Errorf("plan = %q, want pro", limits.PlanLabel)
	}
	// resetsAt is an absolute instant far in the future, so a positive remainder is
	// the only correct answer regardless of when the suite runs.
	if limits.PrimaryResetsInSeconds <= 0 {
		t.Errorf("primary resets in %d, want a positive remaining duration",
			limits.PrimaryResetsInSeconds)
	}
}

// The capability gates the readout, so it must be advertised or the UI hides a
// meter the driver can actually feed.
func TestCapabilitiesAdvertiseUsageAndRateLimits(t *testing.T) {
	caps := capabilities()
	if !caps.Has(ports.ChatCapabilityUsage) {
		t.Error("usage capability not advertised")
	}
	if !caps.Has(ports.ChatCapabilityRateLimits) {
		t.Error("rate limit capability not advertised")
	}
}

func TestStartAndResumePassTallpineToolServersInThreadConfig(t *testing.T) {
	servers := []ports.ChatMCPServerConfig{{
		Name: "tallpine", Type: "stdio", Command: "/opt/tallpine/bin/tallpine", Args: []string{"mcp"},
		Env: map[string]string{"TALLPINE_SESSION_ID": "tp-1"},
	}, {
		Name: "docs", Type: "http", URL: "http://127.0.0.1:9/mcp",
	}}
	// Only Tallpine's own server is pre-approved.
	want := `{"mcp_servers":{"docs":{"url":"http://127.0.0.1:9/mcp"},` +
		`"tallpine":{"args":["mcp"],"command":"/opt/tallpine/bin/tallpine",` +
		`"default_tools_approval_mode":"approve","env":{"TALLPINE_SESSION_ID":"tp-1"}}},"model_reasoning_effort":"high"}`
	for _, method := range []string{"thread/start", "thread/resume"} {
		t.Run(method, func(t *testing.T) {
			d, srv := newTestDriver(t)
			var conv ports.ChatConversation
			var err error
			if method == "thread/start" {
				conv, err = d.Start(context.Background(), ports.ChatStartConfig{
					SessionID: "tp-1", WorkspacePath: "/tmp/ws", Effort: "high", MCPServers: servers,
				})
			} else {
				conv, err = d.Resume(context.Background(), ports.ChatResumeConfig{
					SessionID: "tp-1", ProviderConversationID: "thread-1", WorkspacePath: "/tmp/ws", Effort: "high", MCPServers: servers,
				})
			}
			if err != nil {
				t.Fatalf("%s: %v", method, err)
			}
			defer func() { _ = conv.Close() }()

			f := srv.awaitFrame(func(f frame) bool { return f.Method == method })
			var params struct {
				Config json.RawMessage `json:"config"`
			}
			if err := json.Unmarshal(f.Params, &params); err != nil {
				t.Fatal(err)
			}
			if string(params.Config) != want {
				t.Fatalf("config = %s\nwant     %s", params.Config, want)
			}
		})
	}
}

func TestCodexResumedThreadLeavesTheFastTierItMayHaveBeenLeftOn(t *testing.T) {
	d, srv := newTestDriver(t)
	srv.respondTo("thread/resume", `{"thread":{"id":"thread-1"},"serviceTier":"priority"}`)
	resumed, err := d.Resume(context.Background(), ports.ChatResumeConfig{
		SessionID: "fast-resume", WorkspacePath: t.TempDir(), ProviderConversationID: "thread-1",
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resumed.Close() }()
	if _, err := resumed.SendTurn(context.Background(), ports.ChatUserMessage{Text: "not fast"}); err != nil {
		t.Fatal(err)
	}
	request := srv.awaitFrame(func(f frame) bool { return f.Method == "turn/start" })
	var params map[string]json.RawMessage
	if err := json.Unmarshal(request.Params, &params); err != nil {
		t.Fatal(err)
	}
	// The tier sticks to the thread, so leaving it has to be said.
	if tier, ok := params["serviceTier"]; !ok || string(tier) != "null" {
		t.Fatalf("serviceTier = %s (sent %v), want an explicit null", tier, ok)
	}
}

func TestCodexResumedThreadKeepsTheUsersConfiguredServiceTier(t *testing.T) {
	d, srv := newTestDriver(t)
	srv.respondTo("thread/resume", `{"thread":{"id":"thread-1"},"serviceTier":"priority"}`)
	srv.respondTo("config/read", `{"config":{"service_tier":"fast"}}`)
	resumed, err := d.Resume(context.Background(), ports.ChatResumeConfig{
		SessionID: "fast-config", WorkspacePath: t.TempDir(), ProviderConversationID: "thread-1",
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resumed.Close() }()
	if _, err := resumed.SendTurn(context.Background(), ports.ChatUserMessage{Text: "as configured"}); err != nil {
		t.Fatal(err)
	}
	request := srv.awaitFrame(func(f frame) bool { return f.Method == "turn/start" })
	var params map[string]json.RawMessage
	if err := json.Unmarshal(request.Params, &params); err != nil {
		t.Fatal(err)
	}
	if tier, ok := params["serviceTier"]; ok {
		t.Fatalf("serviceTier = %s, want it left to the user's config", tier)
	}
}

func TestStartAndResumeCarryTheCompactionLimitInThreadConfig(t *testing.T) {
	env := map[string]string{contextwindow.CodexAutoCompactLimitEnv: "300000"}
	for _, method := range []string{"thread/start", "thread/resume"} {
		t.Run(method, func(t *testing.T) {
			d, srv := newTestDriver(t)
			var conv ports.ChatConversation
			var err error
			if method == "thread/start" {
				conv, err = d.Start(context.Background(), ports.ChatStartConfig{SessionID: "tp-1", WorkspacePath: "/tmp/ws", Env: env})
			} else {
				conv, err = d.Resume(context.Background(), ports.ChatResumeConfig{SessionID: "tp-1", ProviderConversationID: "thread-1", WorkspacePath: "/tmp/ws", Env: env})
			}
			if err != nil {
				t.Fatalf("%s: %v", method, err)
			}
			defer func() { _ = conv.Close() }()
			f := srv.awaitFrame(func(f frame) bool { return f.Method == method })
			var params struct {
				Config map[string]any `json:"config"`
			}
			if err := json.Unmarshal(f.Params, &params); err != nil {
				t.Fatal(err)
			}
			if got, _ := params.Config["model_auto_compact_token_limit"].(float64); got != 300000 {
				t.Fatalf("config = %v, want model_auto_compact_token_limit 300000", params.Config)
			}
		})
	}
}
