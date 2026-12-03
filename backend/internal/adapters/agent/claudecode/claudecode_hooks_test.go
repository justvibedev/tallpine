package claudecode

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"tallpine.eu/tallpine/backend/internal/adapters/agent/hooksjson"
	"tallpine.eu/tallpine/backend/internal/ports"
)

// settingsFlagHooks returns the hooks of the one --settings document in argv.
func settingsFlagHooks(t *testing.T, cmd []string) map[string][]hooksjson.MatcherGroup {
	t.Helper()
	var doc string
	for i, arg := range cmd {
		if arg == "--settings" && i+1 < len(cmd) {
			doc = cmd[i+1]
		}
	}
	var settings struct {
		Hooks map[string][]hooksjson.MatcherGroup `json:"hooks"`
	}
	if err := json.Unmarshal([]byte(doc), &settings); err != nil || settings.Hooks == nil {
		t.Fatalf("no hooks in --settings of %#v (%v)", cmd, err)
	}
	return settings.Hooks
}

// Tallpine's hooks (PermissionRequest and the activity hooks) ride the --settings
// flag, which the agent cannot edit, and never the worktree's
// settings.local.json. Launch and restore both carry them.
func TestHooksRideTheSettingsFlagNotTheWorkspace(t *testing.T) {
	p := &Plugin{resolvedBinary: "claude"}
	workspace := t.TempDir()
	ctx := context.Background()
	if err := p.GetAgentHooks(ctx, ports.WorkspaceHookConfig{WorkspacePath: workspace, SessionID: "sess-1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(workspace, ".claude", "settings.local.json")); !os.IsNotExist(err) {
		t.Fatalf("GetAgentHooks must not write settings.local.json (err=%v)", err)
	}
	launch, err := p.GetLaunchCommand(ctx, ports.LaunchConfig{SessionID: "sess-1"})
	if err != nil {
		t.Fatal(err)
	}
	restore, ok, err := p.GetRestoreCommand(ctx, ports.RestoreConfig{
		Session: ports.SessionRef{ID: "sess-1", Metadata: map[string]string{ports.MetadataKeyAgentSessionID: "claude-native-1"}},
	})
	if err != nil || !ok {
		t.Fatalf("restore: ok=%v err=%v", ok, err)
	}
	for name, cmd := range map[string][]string{"launch": launch, "restore": restore} {
		if !strings.Contains(strings.Join(cmd, " "), `"disableAllHooks":false`) {
			t.Fatalf("%s: disableAllHooks not pinned false in --settings: %#v", name, cmd)
		}
		hooks := settingsFlagHooks(t, cmd)
		for _, spec := range claudeManagedHooks {
			if got := countClaudeHookCommand(hooks[spec.Event], spec.Command); got != 1 {
				t.Fatalf("%s: %s command %q count = %d, want 1", name, spec.Event, spec.Command, got)
			}
		}
		// SessionStart must fire on resume (and clear/compact/fork) as well as a
		// fresh startup, or a --resume relaunch never confirms the native session
		// id until the user types again (#4122).
		if m := matcherForCommand(hooks["SessionStart"], "tallpine hooks claude-code session-start"); m == nil || *m != "startup|resume|clear|compact|fork" {
			t.Fatalf("%s: SessionStart matcher = %v", name, m)
		}
		if m := matcherForCommand(hooks["PermissionRequest"], "tallpine hooks claude-code permission-request"); m != nil {
			t.Fatalf("%s: PermissionRequest matcher = %v, want none", name, m)
		}
	}
}

// A workspace an earlier version wrote hooks into must not run each hook twice
// (once from settings.local.json, once from --settings). GetAgentHooks strips
// Tallpine's copies and keeps the user's own hooks and settings.
func TestGetAgentHooksStripsLegacyLocalHooks(t *testing.T) {
	p := &Plugin{resolvedBinary: "claude"}
	workspace := t.TempDir()
	settingsPath := filepath.Join(workspace, ".claude", "settings.local.json")
	if err := os.MkdirAll(filepath.Dir(settingsPath), 0o755); err != nil {
		t.Fatal(err)
	}
	existing := `{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"my own stop hook","timeout":5},{"type":"command","command":"tallpine hooks claude-code stop","timeout":10}]}],` +
		`"PermissionRequest":[{"hooks":[{"type":"command","command":"tallpine hooks claude-code permission-request","timeout":10}]}]},"permissions":{"defaultMode":"plan"}}`
	if err := os.WriteFile(settingsPath, []byte(existing), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := p.GetAgentHooks(ctx, ports.WorkspaceHookConfig{WorkspacePath: workspace}); err != nil {
		t.Fatal(err)
	}
	if installed, err := p.AreHooksInstalled(ctx, workspace); err != nil || installed {
		t.Fatalf("AreHooksInstalled = (%v, %v), want (false, nil)", installed, err)
	}
	data, err := os.ReadFile(settingsPath)
	if err != nil {
		t.Fatal(err)
	}
	var config struct {
		Hooks       map[string][]hooksjson.MatcherGroup `json:"hooks"`
		Permissions json.RawMessage                     `json:"permissions"`
	}
	if err := json.Unmarshal(data, &config); err != nil {
		t.Fatal(err)
	}
	for _, spec := range claudeManagedHooks {
		if got := countClaudeHookCommand(config.Hooks[spec.Event], spec.Command); got != 0 {
			t.Fatalf("%s command %q count = %d, want 0", spec.Event, spec.Command, got)
		}
	}
	if countClaudeHookCommand(config.Hooks["Stop"], "my own stop hook") != 1 {
		t.Fatalf("user Stop hook not preserved: %#v", config.Hooks["Stop"])
	}
	if len(config.Permissions) == 0 {
		t.Fatalf("unrelated settings clobbered: %s", data)
	}
}

func TestUninstallHooksNoSettingsFile(t *testing.T) {
	p := &Plugin{resolvedBinary: "claude"}
	workspace := t.TempDir()
	if err := p.UninstallHooks(context.Background(), workspace); err != nil {
		t.Fatalf("uninstall with no settings file: %v", err)
	}
	if installed, err := p.AreHooksInstalled(context.Background(), workspace); err != nil || installed {
		t.Fatalf("AreHooksInstalled = (%v, %v), want (false, nil)", installed, err)
	}
}

func TestSessionInfoReadsHookMetadata(t *testing.T) {
	info, ok, err := (&Plugin{resolvedBinary: "claude"}).SessionInfo(context.Background(), ports.SessionRef{
		WorkspacePath: "/some/path",
		Metadata: map[string]string{
			ports.MetadataKeyAgentSessionID: "claude-native-1",
			ports.MetadataKeyTitle:          "Fix login redirect",
			ports.MetadataKeySummary:        "Updated the auth callback and tests.",
			"ignored":                       "not returned",
		},
	})
	if err != nil || !ok {
		t.Fatalf("SessionInfo = (ok=%v, err=%v), want ok", ok, err)
	}
	if info.AgentSessionID != "claude-native-1" {
		t.Fatalf("AgentSessionID = %q", info.AgentSessionID)
	}
	if info.Title != "Fix login redirect" {
		t.Fatalf("Title = %q", info.Title)
	}
	if info.Summary != "Updated the auth callback and tests." {
		t.Fatalf("Summary = %q", info.Summary)
	}
	if info.Metadata != nil {
		t.Fatalf("Metadata = %#v, want nil for Claude", info.Metadata)
	}
}

func TestSessionInfoFalseWhenNoHookMetadata(t *testing.T) {
	info, ok, err := (&Plugin{resolvedBinary: "claude"}).SessionInfo(context.Background(), ports.SessionRef{
		WorkspacePath: "/some/path",
		Metadata:      map[string]string{},
	})
	if err != nil {
		t.Fatalf("err = %v", err)
	}
	if ok {
		t.Fatalf("ok = true, want false")
	}
	if !reflect.DeepEqual(info, ports.SessionInfo{}) {
		t.Fatalf("info = %#v, want zero", info)
	}
}

// countClaudeHookCommand counts how many hook entries under one event register
// the given command — used to prove no duplicate Tallpine hooks.
func countClaudeHookCommand(groups []hooksjson.MatcherGroup, command string) int {
	count := 0
	for _, group := range groups {
		for _, hook := range group.Hooks {
			if hook.Command == command {
				count++
			}
		}
	}
	return count
}

// matcherForCommand returns the matcher on the group that registers the given
// command (nil if the group has no matcher).
func matcherForCommand(groups []hooksjson.MatcherGroup, command string) *string {
	for _, group := range groups {
		for _, hook := range group.Hooks {
			if hook.Command == command {
				return group.Matcher
			}
		}
	}
	return nil
}
