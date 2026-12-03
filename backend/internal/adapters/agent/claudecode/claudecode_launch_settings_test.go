package claudecode

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"tallpine.eu/tallpine/backend/internal/agentpolicy"
	"tallpine.eu/tallpine/backend/internal/brand"
	"tallpine.eu/tallpine/backend/internal/daemontoken"
	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
)

// An explicit Tallpine permission mode also rides as the flag-settings defaultMode,
// which suppresses Claude's "Make auto mode your default permission mode?"
// dialog for this session only. The default mode passes neither: its starting
// mode stays Claude's own resolution from the user's settings.
func TestLaunchAndRestoreGuardAutoDefaultNudgePerSession(t *testing.T) {
	tests := []struct {
		permission    ports.PermissionMode
		mode, consent string // consent: bypass-mode consent in the flag settings (B437)
	}{
		{ports.PermissionModeAcceptEdits, "acceptEdits", ""},
		{ports.PermissionModeAuto, "auto", ""},
		{ports.PermissionModeBypassPermissions, "bypassPermissions", `,"skipDangerousModePermissionPrompt":true`},
		{ports.PermissionModeDefault, "", ""},
		{"", "", ""},
	}
	for _, tt := range tests {
		t.Run(string(tt.permission), func(t *testing.T) {
			p := &Plugin{resolvedBinary: "claude"}
			launch, err := p.GetLaunchCommand(context.Background(), ports.LaunchConfig{Permissions: tt.permission})
			if err != nil {
				t.Fatal(err)
			}
			restore, ok, err := p.GetRestoreCommand(context.Background(), ports.RestoreConfig{
				Permissions: tt.permission,
				Session: ports.SessionRef{ID: "sess-1", Metadata: map[string]string{
					ports.MetadataKeyAgentSessionID: "claude-native-1",
				}},
			})
			if err != nil || !ok {
				t.Fatalf("restore: ok=%v err=%v", ok, err)
			}
			for name, cmd := range map[string][]string{"launch": launch, "restore": restore} {
				if tt.mode == "" {
					if contains(cmd, "--permission-mode") || strings.Contains(strings.Join(cmd, " "), "defaultMode") {
						t.Fatalf("%s %#v: default mode must defer to Claude's settings", name, cmd)
					}
					continue
				}
				guard := withHooksSettings(`{"permissions":{"defaultMode":"` + tt.mode + `"}` + tt.consent + `}`)
				if !containsSubsequence(cmd, []string{"--permission-mode", tt.mode, "--settings", guard}) {
					t.Fatalf("%s %#v: missing --permission-mode %s with --settings %s", name, cmd, tt.mode, guard)
				}
			}
		})
	}
}

// The session's launch settings and the dialog guard go in one --settings
// flag, so neither is dropped for the other.
func TestLaunchSettingsShareOneSettingsFlagWithTheNudgeGuard(t *testing.T) {
	p := &Plugin{resolvedBinary: "claude"}
	cmd, err := p.GetLaunchCommand(context.Background(), ports.LaunchConfig{
		Permissions: ports.PermissionModeBypassPermissions,
		Config:      ports.AgentConfig{Launch: domain.AgentLaunchOptions{Ultracode: true, AutoCompactWindow: "1m"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	flags := 0
	for _, arg := range cmd {
		if arg == "--settings" {
			flags++
		}
	}
	want := withHooksSettings(`{"autoCompactEnabled":true,"autoCompactWindow":1000000,"permissions":{"defaultMode":"bypassPermissions"},"skipDangerousModePermissionPrompt":true,"ultracode":true}`)
	if flags != 1 || !containsSubsequence(cmd, []string{"--settings", want}) {
		t.Fatalf("launch %#v: want one --settings %s", cmd, want)
	}
}

// PreLaunch marks the dialog seen in the global config only for a launch in
// Tallpine's default mode whose user settings would make Claude offer it, and never
// touches the user's settings or permission mode.
func TestPreLaunchMarksAutoDefaultNudgeSeenOnlyWhenOffered(t *testing.T) {
	tests := []struct {
		name         string
		permission   ports.PermissionMode
		projectMode  ports.PermissionMode
		userSettings string
		wantSeen     bool
	}{
		{"default mode, user pins acceptEdits", ports.PermissionModeDefault, "", `{"permissions":{"defaultMode":"acceptEdits"}}`, true},
		{"project default mode, user pins bypass", "", ports.PermissionModeDefault, `{"permissions":{"defaultMode":"bypassPermissions"}}`, true},
		{"default mode, user already auto", ports.PermissionModeDefault, "", `{"permissions":{"defaultMode":"auto"}}`, false},
		{"default mode, user has no defaultMode", ports.PermissionModeDefault, "", `{"permissions":{"allow":["Read"]}}`, false},
		{"default mode, no user settings", ports.PermissionModeDefault, "", "", false},
		{"default mode, unparsable user settings", ports.PermissionModeDefault, "", `{not json`, false},
		{"explicit mode is guarded per session", ports.PermissionModeBypassPermissions, "", `{"permissions":{"defaultMode":"acceptEdits"}}`, false},
		{"explicit project mode is guarded per session", "", ports.PermissionModeAcceptEdits, `{"permissions":{"defaultMode":"default"}}`, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("CLAUDE_CONFIG_DIR", "")
			settingsPath := filepath.Join(home, ".claude", "settings.json")
			if tt.userSettings != "" {
				if err := os.MkdirAll(filepath.Dir(settingsPath), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(settingsPath, []byte(tt.userSettings), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			configPath := filepath.Join(home, ".claude.json")
			seed := `{"userID":"abc","hasCompletedOnboarding":true,"projects":{"/existing":{"hasTrustDialogAccepted":true}}}`
			if err := os.WriteFile(configPath, []byte(seed), 0o600); err != nil {
				t.Fatal(err)
			}
			workspace := filepath.Join(home, "worktree")

			err := (&Plugin{}).PreLaunch(context.Background(), ports.LaunchConfig{
				WorkspacePath: workspace,
				Permissions:   tt.permission,
				Config:        ports.AgentConfig{Permissions: tt.projectMode},
			})
			if err != nil {
				t.Fatal(err)
			}

			var root map[string]any
			data, err := os.ReadFile(configPath)
			if err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(data, &root); err != nil {
				t.Fatal(err)
			}
			if seen := root["hasSeenAutoDefaultNudge"] == true; seen != tt.wantSeen {
				t.Fatalf("hasSeenAutoDefaultNudge = %v, want %v", root["hasSeenAutoDefaultNudge"], tt.wantSeen)
			}
			projects := root["projects"].(map[string]any)
			if entry, _ := projects[workspace].(map[string]any); entry["hasTrustDialogAccepted"] != true {
				t.Fatalf("workspace not trusted: %v", projects)
			}
			if root["userID"] != "abc" || projects["/existing"] == nil {
				t.Fatalf("existing config dropped: %v", root)
			}
			if tt.userSettings != "" {
				after, err := os.ReadFile(settingsPath)
				if err != nil {
					t.Fatal(err)
				}
				if string(after) != tt.userSettings {
					t.Fatalf("user settings changed: %s", after)
				}
			}
		})
	}
}

// A workspace that is already trusted still gets the nudge flag, and a second
// PreLaunch with nothing left to record does not rewrite the config.
func TestPreLaunchMarksAutoDefaultNudgeSeenForTrustedWorkspace(t *testing.T) {
	dir := t.TempDir()
	configPath := filepath.Join(dir, ".claude.json")
	seed := `{"projects":{"/work":{"hasTrustDialogAccepted":true}}}`
	if err := os.WriteFile(configPath, []byte(seed), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := ensureClaudeLaunchConfigForOS(configPath, "/work", true, "linux"); err != nil {
		t.Fatal(err)
	}
	first, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(first), `"hasSeenAutoDefaultNudge": true`) {
		t.Fatalf("nudge flag not recorded: %s", first)
	}
	before, err := os.Stat(configPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := ensureClaudeLaunchConfigForOS(configPath, "/work", true, "linux"); err != nil {
		t.Fatal(err)
	}
	after, err := os.Stat(configPath)
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(before, after) {
		t.Fatal("config rewritten although nothing changed")
	}
}

// Claude reads its settings and its global config from one directory: a
// CLAUDE_CONFIG_DIR the launch environment sets, else the daemon's, else the
// home directory (with settings in ~/.claude). A non-empty legacy .config.json
// in the config directory is preferred over the global config path.
func TestClaudeLaunchConfigPathsFollowTheLaunchConfigDir(t *testing.T) {
	home := t.TempDir()
	daemonDir := filepath.Join(t.TempDir(), "daemon-claude")
	projectDir := filepath.Join(t.TempDir(), "project-claude")
	legacyDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(legacyDir, ".config.json"), []byte(`{"projects":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	emptyLegacyDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(emptyLegacyDir, ".config.json"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name         string
		daemon       string
		env          map[string]string
		wantSettings string
		wantGlobal   string
	}{
		{"home", "", nil, filepath.Join(home, ".claude", "settings.json"), filepath.Join(home, ".claude.json")},
		{"daemon config dir", daemonDir, nil, filepath.Join(daemonDir, "settings.json"), filepath.Join(daemonDir, ".claude.json")},
		{"launch config dir wins", daemonDir, map[string]string{"CLAUDE_CONFIG_DIR": projectDir},
			filepath.Join(projectDir, "settings.json"), filepath.Join(projectDir, ".claude.json")},
		{"launch clears the config dir", daemonDir, map[string]string{"CLAUDE_CONFIG_DIR": " "},
			filepath.Join(home, ".claude", "settings.json"), filepath.Join(home, ".claude.json")},
		{"launch home", "", map[string]string{"HOME": projectDir},
			filepath.Join(projectDir, ".claude", "settings.json"), filepath.Join(projectDir, ".claude.json")},
		{"legacy config", "", map[string]string{"CLAUDE_CONFIG_DIR": legacyDir},
			filepath.Join(legacyDir, "settings.json"), filepath.Join(legacyDir, ".config.json")},
		{"empty legacy config", "", map[string]string{"CLAUDE_CONFIG_DIR": emptyLegacyDir},
			filepath.Join(emptyLegacyDir, "settings.json"), filepath.Join(emptyLegacyDir, ".claude.json")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("HOME", home)
			t.Setenv("CLAUDE_CONFIG_DIR", tt.daemon)
			settings, global, err := claudeLaunchConfigPaths(tt.env)
			if err != nil {
				t.Fatal(err)
			}
			if settings != tt.wantSettings || global != tt.wantGlobal {
				t.Fatalf("paths = %q, %q; want %q, %q", settings, global, tt.wantSettings, tt.wantGlobal)
			}
		})
	}
}

// With a project CLAUDE_CONFIG_DIR, PreLaunch reads that directory's settings
// and records trust and the nudge flag in its .claude.json, creating the
// directory when Claude has not used it yet. The home and daemon configs are
// left alone.
func TestPreLaunchUsesTheLaunchClaudeConfigDir(t *testing.T) {
	home := t.TempDir()
	daemonDir := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", daemonDir)
	homeSeed := `{"userID":"home"}`
	if err := os.WriteFile(filepath.Join(home, ".claude.json"), []byte(homeSeed), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(daemonDir, "settings.json"), []byte(`{"permissions":{"defaultMode":"auto"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	workspace := filepath.Join(home, "worktree")
	readConfig := func(t *testing.T, path string) map[string]any {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var root map[string]any
		if err := json.Unmarshal(data, &root); err != nil {
			t.Fatal(err)
		}
		return root
	}

	projectDir := filepath.Join(t.TempDir(), "claude-profile")
	if err := os.MkdirAll(projectDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projectDir, "settings.json"), []byte(`{"permissions":{"defaultMode":"acceptEdits"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projectDir, ".claude.json"), []byte(`{"userID":"project"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	err := (&Plugin{}).PreLaunch(context.Background(), ports.LaunchConfig{
		WorkspacePath: workspace,
		Permissions:   ports.PermissionModeDefault,
		Env:           map[string]string{"CLAUDE_CONFIG_DIR": projectDir},
	})
	if err != nil {
		t.Fatal(err)
	}
	root := readConfig(t, filepath.Join(projectDir, ".claude.json"))
	if root["hasSeenAutoDefaultNudge"] != true || root["userID"] != "project" {
		t.Fatalf("project config = %v, want the nudge flag beside the existing keys", root)
	}
	if entry, _ := root["projects"].(map[string]any)[workspace].(map[string]any); entry["hasTrustDialogAccepted"] != true {
		t.Fatalf("workspace not trusted in the project config: %v", root)
	}
	if data, err := os.ReadFile(filepath.Join(home, ".claude.json")); err != nil || string(data) != homeSeed {
		t.Fatalf("home config changed: %s, %v", data, err)
	}
	if _, err := os.Stat(filepath.Join(daemonDir, ".claude.json")); !os.IsNotExist(err) {
		t.Fatalf("daemon config dir written: %v", err)
	}

	// A profile Claude has not used yet is created, trusted, and, since its
	// settings do not exist, left without the nudge flag.
	fresh := filepath.Join(t.TempDir(), "new-profile")
	if err := (&Plugin{}).PreLaunch(context.Background(), ports.LaunchConfig{
		WorkspacePath: workspace,
		Permissions:   ports.PermissionModeDefault,
		Env:           map[string]string{"CLAUDE_CONFIG_DIR": fresh},
	}); err != nil {
		t.Fatal(err)
	}
	root = readConfig(t, filepath.Join(fresh, ".claude.json"))
	if _, seen := root["hasSeenAutoDefaultNudge"]; seen {
		t.Fatalf("fresh profile got the nudge flag: %v", root)
	}
	if entry, _ := root["projects"].(map[string]any)[workspace].(map[string]any); entry["hasTrustDialogAccepted"] != true {
		t.Fatalf("workspace not trusted in the fresh profile: %v", root)
	}

	// Without a launch override the daemon's CLAUDE_CONFIG_DIR is used: its
	// settings already default to auto, so only trust is recorded.
	if err := (&Plugin{}).PreLaunch(context.Background(), ports.LaunchConfig{
		WorkspacePath: workspace,
		Permissions:   ports.PermissionModeDefault,
	}); err != nil {
		t.Fatal(err)
	}
	root = readConfig(t, filepath.Join(daemonDir, ".claude.json"))
	if _, seen := root["hasSeenAutoDefaultNudge"]; seen {
		t.Fatalf("daemon config got the nudge flag although settings default to auto: %v", root)
	}
	if entry, _ := root["projects"].(map[string]any)[workspace].(map[string]any); entry["hasTrustDialogAccepted"] != true {
		t.Fatalf("workspace not trusted in the daemon config: %v", root)
	}
}

func TestClaudeLaunchSettingsDenyDaemonTokenRead(t *testing.T) {
	runFile := filepath.Join(t.TempDir(), "running.json")
	args := claudeLaunchSettingsArgs(domain.AgentLaunchOptions{}, "", map[string]string{brand.Env("RUN_FILE"): runFile}, agentpolicy.Decision{})
	if len(args) != 2 || args[0] != "--settings" {
		t.Fatalf("args = %v", args)
	}
	want := "Read(/" + filepath.ToSlash(daemontoken.Path(runFile)) + ")"
	if runtime.GOOS != "windows" && !strings.Contains(want, "Read(//") {
		t.Fatalf("absolute path needs the double-slash form: %s", want)
	}
	if !strings.Contains(args[1], want) || !strings.Contains(args[1], `"deny"`) {
		t.Fatalf("settings %s lack deny rule %s", args[1], want)
	}
	if got := claudeLaunchSettingsArgs(domain.AgentLaunchOptions{}, "", nil, agentpolicy.Decision{}); strings.Contains(strings.Join(got, " "), "deny") {
		t.Fatalf("no run file must add no rule, got %v", got)
	}
}

func TestClaudeRestoreDeniesDaemonTokenReadWithoutProcessEnv(t *testing.T) {
	t.Setenv(brand.Env("RUN_FILE"), "")
	runFile := filepath.Join(t.TempDir(), "running.json")
	args := claudeLaunchSettingsArgs(domain.AgentLaunchOptions{}, "", map[string]string{brand.Env("RUN_FILE"): runFile}, agentpolicy.Decision{})
	if len(args) != 2 || !strings.Contains(args[1], "Read(//") {
		t.Fatalf("args = %v", args)
	}
}

func TestClaudeLaunchSettingsDenyTallpineStateReads(t *testing.T) {
	root := t.TempDir()
	runFile := filepath.Join(root, "running.json")
	cases := map[string]struct{ dataDir, wantData string }{
		"default data dir": {"", filepath.Join(root, "data")},
		"custom data dir":  {filepath.Join(root, "elsewhere"), filepath.Join(root, "elsewhere")},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			env := map[string]string{brand.Env("RUN_FILE"): runFile}
			if tc.dataDir != "" {
				env[brand.Env("DATA_DIR")] = tc.dataDir
			}
			args := claudeLaunchSettingsArgs(domain.AgentLaunchOptions{}, "", env, agentpolicy.Decision{})
			for _, p := range []string{
				daemontoken.Path(runFile),
				daemontoken.SessionKeyPath(daemontoken.Path(runFile)),
				filepath.Join(tc.wantData, "ao.db"),
				filepath.Join(tc.wantData, "ao.db-wal"),
				filepath.Join(tc.wantData, "github-pat.json"),
				filepath.Join(tc.wantData, "browser-runtime.key"),
				filepath.Join(root, "electron", "**"),
				filepath.Join(tc.wantData, "mobile", "**"),
			} {
				if want := claudeReadRule(p); !strings.Contains(args[1], want) {
					t.Errorf("settings %s lack deny rule %s", args[1], want)
				}
			}
		})
	}
}
