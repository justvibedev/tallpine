package kiro

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"tallpine.eu/tallpine/backend/internal/ports"
)

func TestGetAgentHooksInstallsKiroHooks(t *testing.T) {
	plugin := &Plugin{resolvedBinary: "kiro-cli"}
	workspace := t.TempDir()
	promptFile := kiroPromptFile(t, "standing Tallpine instructions")
	hooksDir := filepath.Join(workspace, kiroHooksDirName, kiroAgentsDirName)
	if err := os.MkdirAll(hooksDir, 0o755); err != nil {
		t.Fatal(err)
	}
	hooksPath := filepath.Join(hooksDir, kiroAgentFileName)
	existing := `{"name":"stale","hooks":[{"name":"mine","trigger":"Stop","action":{"type":"command","command":"custom stop hook"}}]}`
	if err := os.WriteFile(hooksPath, []byte(existing), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg := ports.WorkspaceHookConfig{
		DataDir:          t.TempDir(),
		SessionID:        "sess-1",
		SystemPrompt:     "standing Tallpine instructions",
		SystemPromptFile: promptFile,
		WorkspacePath:    workspace,
	}
	if err := plugin.GetAgentHooks(context.Background(), cfg); err != nil {
		t.Fatal(err)
	}
	// A second install must not duplicate Tallpine hook commands.
	if err := plugin.GetAgentHooks(context.Background(), cfg); err != nil {
		t.Fatal(err)
	}

	data, err := os.ReadFile(hooksPath)
	if err != nil {
		t.Fatal(err)
	}
	var topLevel map[string]json.RawMessage
	if err := json.Unmarshal(data, &topLevel); err != nil {
		t.Fatal(err)
	}
	var name string
	if err := json.Unmarshal(topLevel["name"], &name); err != nil {
		t.Fatalf("decode name from %s: %v", data, err)
	}
	if name != kiroAgentName {
		t.Fatalf("name = %q, want %q", name, kiroAgentName)
	}
	var prompt string
	if err := json.Unmarshal(topLevel["prompt"], &prompt); err != nil {
		t.Fatalf("decode prompt from %s: %v", data, err)
	}
	// v3 rejects absolute file:// prompt URIs, so the text is inlined.
	if prompt != "standing Tallpine instructions" {
		t.Fatalf("prompt = %q, want inlined system prompt", prompt)
	}

	var config kiroHookFile
	if err := json.Unmarshal(data, &config); err != nil {
		t.Fatal(err)
	}
	for _, spec := range kiroManagedHooks {
		if count := countKiroHookCommand(config.Hooks, spec.Command); count != 0 {
			t.Fatalf("%s managed hook leaked into agent profile (v3 ignores it): %#v", spec.Event, config.Hooks)
		}
	}
	// Regression B243: v3 only loads standalone .kiro/hooks/*.json.
	sdata, err := os.ReadFile(kiroStandaloneHooksPath(workspace))
	if err != nil {
		t.Fatal(err)
	}
	var standalone struct {
		Version string          `json:"version"`
		Hooks   []kiroHookEntry `json:"hooks"`
	}
	if err := json.Unmarshal(sdata, &standalone); err != nil {
		t.Fatal(err)
	}
	if standalone.Version != "v1" {
		t.Fatalf("standalone version = %q, want v1", standalone.Version)
	}
	for _, spec := range kiroManagedHooks {
		if count := countKiroHookCommand(standalone.Hooks, spec.Command); count != 1 {
			t.Fatalf("%s command count = %d, want 1 in %#v", spec.Event, count, standalone.Hooks)
		}
		for _, h := range standalone.Hooks {
			if h.Action.Command == spec.Command && (h.Trigger != spec.Event || h.Action.Type != "command" || !strings.HasPrefix(h.Name, kiroHookNamePrefix)) {
				t.Fatalf("bad entry shape: %#v", h)
			}
		}
	}
	if countKiroHookCommand(config.Hooks, "custom stop hook") != 1 {
		t.Fatalf("existing stop hook was not preserved: %#v", config.Hooks)
	}
}

func TestGetAgentHooksCreatesNamedKiroAgentFile(t *testing.T) {
	plugin := &Plugin{resolvedBinary: "kiro-cli"}
	workspace := t.TempDir()
	hooksPath := kiroAgentPath(workspace)
	promptFile := kiroPromptFile(t, "exact orchestrator system prompt")

	cfg := ports.WorkspaceHookConfig{
		DataDir:          t.TempDir(),
		SessionID:        "sess-1",
		SystemPrompt:     "exact orchestrator system prompt",
		SystemPromptFile: promptFile,
		WorkspacePath:    workspace,
	}
	if err := plugin.GetAgentHooks(context.Background(), cfg); err != nil {
		t.Fatal(err)
	}

	data, err := os.ReadFile(hooksPath)
	if err != nil {
		t.Fatal(err)
	}
	var topLevel map[string]json.RawMessage
	if err := json.Unmarshal(data, &topLevel); err != nil {
		t.Fatal(err)
	}
	var name string
	if err := json.Unmarshal(topLevel["name"], &name); err != nil {
		t.Fatalf("decode name from %s: %v", data, err)
	}
	if name != kiroAgentName {
		t.Fatalf("name = %q, want %q", name, kiroAgentName)
	}
	var config kiroHookFile
	if err := json.Unmarshal(data, &config); err != nil {
		t.Fatal(err)
	}
	if config.Prompt == nil || *config.Prompt != "exact orchestrator system prompt" {
		t.Fatalf("prompt = %#v, want inlined system prompt", config.Prompt)
	}
}

func TestGetAgentHooksRequiresSystemPromptFile(t *testing.T) {
	plugin := &Plugin{resolvedBinary: "kiro-cli"}
	err := plugin.GetAgentHooks(context.Background(), ports.WorkspaceHookConfig{
		SessionID:     "sess-1",
		SystemPrompt:  "standing Tallpine instructions",
		WorkspacePath: t.TempDir(),
	})
	if err == nil {
		t.Fatal("expected error for system prompt without prompt file")
	}
	if !strings.Contains(err.Error(), "system prompt file required") {
		t.Fatalf("err = %v, want system prompt file required", err)
	}
}

func TestGetAgentHooksWritesConfiguredModel(t *testing.T) {
	plugin := &Plugin{resolvedBinary: "kiro-cli"}
	workspace := t.TempDir()
	hooksPath := kiroAgentPath(workspace)
	promptFile := kiroPromptFile(t, "standing Tallpine instructions")

	cfg := ports.WorkspaceHookConfig{
		Config:           ports.AgentConfig{Model: "claude-sonnet-4-5"},
		DataDir:          t.TempDir(),
		SessionID:        "sess-1",
		SystemPrompt:     "standing Tallpine instructions",
		SystemPromptFile: promptFile,
		WorkspacePath:    workspace,
	}
	if err := plugin.GetAgentHooks(context.Background(), cfg); err != nil {
		t.Fatal(err)
	}

	data, err := os.ReadFile(hooksPath)
	if err != nil {
		t.Fatal(err)
	}
	var topLevel map[string]json.RawMessage
	if err := json.Unmarshal(data, &topLevel); err != nil {
		t.Fatal(err)
	}
	var model string
	if err := json.Unmarshal(topLevel["model"], &model); err != nil {
		t.Fatalf("decode model from %s: %v", data, err)
	}
	if model != "claude-sonnet-4-5" {
		t.Fatalf("model = %q, want configured model", model)
	}
}

func TestGetAgentHooksOverwritesStaleConfiguredModel(t *testing.T) {
	plugin := &Plugin{resolvedBinary: "kiro-cli"}
	workspace := t.TempDir()
	hooksPath := kiroAgentPath(workspace)
	promptFile := kiroPromptFile(t, "standing Tallpine instructions")
	if err := os.MkdirAll(filepath.Dir(hooksPath), 0o755); err != nil {
		t.Fatal(err)
	}
	existing := `{"name":"tallpine","model":"stale-model","tools":["custom"]}`
	if err := os.WriteFile(hooksPath, []byte(existing), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg := ports.WorkspaceHookConfig{
		Config:           ports.AgentConfig{Model: "project-model"},
		DataDir:          t.TempDir(),
		SessionID:        "sess-1",
		SystemPrompt:     "standing Tallpine instructions",
		SystemPromptFile: promptFile,
		WorkspacePath:    workspace,
	}
	if err := plugin.GetAgentHooks(context.Background(), cfg); err != nil {
		t.Fatal(err)
	}

	data, err := os.ReadFile(hooksPath)
	if err != nil {
		t.Fatal(err)
	}
	var topLevel map[string]json.RawMessage
	if err := json.Unmarshal(data, &topLevel); err != nil {
		t.Fatal(err)
	}
	var model string
	if err := json.Unmarshal(topLevel["model"], &model); err != nil {
		t.Fatalf("decode model from %s: %v", data, err)
	}
	if model != "project-model" {
		t.Fatalf("model = %q, want project override", model)
	}
	var tools []string
	if err := json.Unmarshal(topLevel["tools"], &tools); err != nil {
		t.Fatalf("decode tools from %s: %v", data, err)
	}
	if !reflect.DeepEqual(tools, []string{"custom"}) {
		t.Fatalf("tools = %#v, want preserved custom tools", tools)
	}
}

func TestGetAgentHooksClearsStaleModelWhenConfigRemoved(t *testing.T) {
	plugin := &Plugin{resolvedBinary: "kiro-cli"}
	workspace := t.TempDir()
	hooksPath := kiroAgentPath(workspace)
	promptFile := kiroPromptFile(t, "standing Tallpine instructions")
	if err := os.MkdirAll(filepath.Dir(hooksPath), 0o755); err != nil {
		t.Fatal(err)
	}
	existing := `{"name":"tallpine","model":"stale-model","tools":["custom"]}`
	if err := os.WriteFile(hooksPath, []byte(existing), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg := ports.WorkspaceHookConfig{
		DataDir:          t.TempDir(),
		SessionID:        "sess-1",
		SystemPrompt:     "standing Tallpine instructions",
		SystemPromptFile: promptFile,
		WorkspacePath:    workspace,
	}
	if err := plugin.GetAgentHooks(context.Background(), cfg); err != nil {
		t.Fatal(err)
	}

	data, err := os.ReadFile(hooksPath)
	if err != nil {
		t.Fatal(err)
	}
	var topLevel map[string]json.RawMessage
	if err := json.Unmarshal(data, &topLevel); err != nil {
		t.Fatal(err)
	}
	if _, ok := topLevel["model"]; ok {
		t.Fatalf("model still present in %s, want cleared when config has no model", data)
	}
	var tools []string
	if err := json.Unmarshal(topLevel["tools"], &tools); err != nil {
		t.Fatalf("decode tools from %s: %v", data, err)
	}
	if !reflect.DeepEqual(tools, []string{"custom"}) {
		t.Fatalf("tools = %#v, want preserved custom tools", tools)
	}
}

func TestUninstallHooksRemovesKiroHooks(t *testing.T) {
	plugin := &Plugin{resolvedBinary: "kiro-cli"}
	workspace := t.TempDir()
	hooksPath := kiroAgentPath(workspace)

	ctx := context.Background()
	cfg := ports.WorkspaceHookConfig{DataDir: t.TempDir(), SessionID: "sess-1", WorkspacePath: workspace}

	// Pre-seed a user's own stop hook; it must survive uninstall.
	if err := os.MkdirAll(filepath.Dir(hooksPath), 0o755); err != nil {
		t.Fatal(err)
	}
	existing := `{"hooks":[{"name":"mine","trigger":"Stop","action":{"type":"command","command":"custom stop hook"}}]}`
	if err := os.WriteFile(hooksPath, []byte(existing), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := plugin.GetAgentHooks(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	if installed, err := plugin.AreHooksInstalled(ctx, workspace); err != nil || !installed {
		t.Fatalf("AreHooksInstalled after install = (%v, %v), want (true, nil)", installed, err)
	}

	if err := plugin.UninstallHooks(ctx, workspace); err != nil {
		t.Fatal(err)
	}
	if installed, err := plugin.AreHooksInstalled(ctx, workspace); err != nil || installed {
		t.Fatalf("AreHooksInstalled after uninstall = (%v, %v), want (false, nil)", installed, err)
	}

	data, err := os.ReadFile(hooksPath)
	if err != nil {
		t.Fatal(err)
	}
	var config kiroHookFile
	if err := json.Unmarshal(data, &config); err != nil {
		t.Fatal(err)
	}
	for _, spec := range kiroManagedHooks {
		if got := countKiroHookCommand(config.Hooks, spec.Command); got != 0 {
			t.Fatalf("%s command %q count = %d after uninstall, want 0", spec.Event, spec.Command, got)
		}
	}
	if countKiroHookCommand(config.Hooks, "custom stop hook") != 1 {
		t.Fatalf("user stop hook not preserved: %#v", config.Hooks)
	}
}

func TestAreHooksInstalledMissingFile(t *testing.T) {
	plugin := &Plugin{resolvedBinary: "kiro-cli"}
	workspace := t.TempDir()
	installed, err := plugin.AreHooksInstalled(context.Background(), workspace)
	if err != nil {
		t.Fatal(err)
	}
	if installed {
		t.Fatal("AreHooksInstalled = true for missing file, want false")
	}
}

func countKiroHookCommand(entries []kiroHookEntry, command string) int {
	n := 0
	for _, e := range entries {
		if e.Action.Command == command {
			n++
		}
	}
	return n
}

func TestKiroHooksFlatArrayAndMigrateLegacyObject(t *testing.T) {
	plugin := &Plugin{resolvedBinary: "kiro-cli"}
	ws := t.TempDir()
	path := kiroAgentPath(ws)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	legacy := `{"hooks":{"stop":[{"command":"tallpine hooks kiro stop"},{"command":"mine","timeout_ms":5000}],"agentSpawn":[{"command":"tallpine hooks kiro session-start"}]}}`
	if err := os.WriteFile(path, []byte(legacy), 0o644); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := plugin.GetAgentHooks(context.Background(), ports.WorkspaceHookConfig{WorkspacePath: ws}); err != nil {
			t.Fatal(err)
		}
	}
	data, _ := os.ReadFile(path)
	var top map[string]json.RawMessage
	if err := json.Unmarshal(data, &top); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(strings.TrimSpace(string(top["hooks"])), "[") {
		t.Fatalf("hooks not an array: %s", top["hooks"])
	}
	var cfg kiroHookFile
	if err := json.Unmarshal(data, &cfg); err != nil {
		t.Fatal(err)
	}
	if len(cfg.Hooks) != 1 {
		t.Fatalf("hooks = %#v", cfg.Hooks)
	}
	for _, h := range cfg.Hooks {
		if h.Action.Command == "mine" && h.Trigger != "Stop" {
			t.Errorf("user hook trigger = %q, want Stop", h.Trigger)
		}
	}
	if !strings.Contains(string(data), `"timeout_ms": 5000`) {
		t.Errorf("legacy timeout_ms dropped:\n%s", data)
	}
	for _, h := range cfg.Hooks {
		_ = h
	}
}

func TestKiroAgentPermissionRulesAndSteering(t *testing.T) {
	plugin := &Plugin{resolvedBinary: "kiro-cli"}
	type rule struct {
		Capability string   `json:"capability"`
		Match      []string `json:"match"`
		Effect     string   `json:"effect"`
	}
	allows := func(rules []rule, capability string) bool {
		for _, r := range rules {
			if (r.Capability == capability || r.Capability == "all") && r.Effect == "allow" {
				return true
			}
		}
		return false
	}
	cases := []struct {
		mode                    ports.PermissionMode
		read, write, shell, all bool
	}{
		{ports.PermissionModeDefault, true, false, false, false},
		{ports.PermissionModeAcceptEdits, true, true, false, false},
		{ports.PermissionModeAuto, true, true, true, false},
		{ports.PermissionModeBypassPermissions, true, true, true, true},
	}
	for _, c := range cases {
		ws := t.TempDir()
		// Stale legacy fields must be dropped.
		if err := os.MkdirAll(filepath.Dir(kiroAgentPath(ws)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(kiroAgentPath(ws), []byte(`{"allowedTools":["x"],"toolsSettings":{"a":1}}`), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := plugin.GetAgentHooks(context.Background(), ports.WorkspaceHookConfig{
			WorkspacePath: ws, Config: ports.AgentConfig{Permissions: c.mode},
		}); err != nil {
			t.Fatal(err)
		}
		data, _ := os.ReadFile(kiroAgentPath(ws))
		var top struct {
			Permissions struct {
				Rules []rule `json:"rules"`
			} `json:"permissions"`
			Resources []string                   `json:"resources"`
			Raw       map[string]json.RawMessage `json:"-"`
		}
		if err := json.Unmarshal(data, &top); err != nil {
			t.Fatal(err)
		}
		if len(top.Permissions.Rules) == 0 {
			t.Fatalf("%s: no permissions rules in %s", c.mode, data)
		}
		r := top.Permissions.Rules
		if allows(r, "fs_read") != c.read || allows(r, "fs_write") != c.write || allows(r, "shell") != c.shell {
			t.Errorf("%s: rules = %#v", c.mode, r)
		}
		if got := len(r) == 1 && r[0].Capability == "all"; got != c.all {
			t.Errorf("%s: allow-all = %v", c.mode, got)
		}
		if strings.Contains(string(data), "allowedTools") || strings.Contains(string(data), "toolsSettings") {
			t.Errorf("%s: legacy fields kept: %s", c.mode, data)
		}
		for _, r := range r {
			for _, m := range r.Match {
				if m == "git *" || m == "gh *" || m == "tallpine *" || m == "tp *" || m == "go *" {
					t.Errorf("%s: bare wildcard grant %q", c.mode, m)
				}
				if strings.HasPrefix(m, "python") || strings.HasPrefix(m, "npx") || m == "npm *" || m == "go *" || m == "make *" {
					t.Errorf("%s: interpreter/runner grant %q", c.mode, m)
				}
				if m == "./**" || m == "cp *" || m == "mv *" || m == "cat *" {
					t.Errorf("%s: undocumented/unscoped match %q", c.mode, m)
				}
			}
			if (r.Capability == "fs_read" || r.Capability == "fs_write") && (len(r.Match) != 1 || r.Match[0] != "**") {
				t.Errorf("%s: fs match = %v, want [**]", c.mode, r.Match)
			}
		}
		if len(top.Resources) != 2 || top.Resources[0] != "file://AGENTS.md" {
			t.Errorf("%s: resources = %v", c.mode, top.Resources)
		}
	}
}
