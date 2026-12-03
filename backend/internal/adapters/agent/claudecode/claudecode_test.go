package claudecode

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"testing"

	"github.com/google/uuid"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
)

func TestResolveClaudeBinaryFindsLocalAppDataNPMShimOnWindows(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows install location")
	}
	localAppData := t.TempDir()
	t.Setenv("PATH", t.TempDir())
	t.Setenv("APPDATA", "")
	t.Setenv("LOCALAPPDATA", localAppData)
	t.Setenv("USERPROFILE", t.TempDir())
	want := filepath.Join(localAppData, "npm", "claude.cmd")
	if err := os.MkdirAll(filepath.Dir(want), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(want, []byte("@echo off\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := ResolveClaudeBinary(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("ResolveClaudeBinary() = %q, want %q", got, want)
	}
}

func TestNativeConversationIDUsesTheSameClaudeUUIDAcrossInterfaces(t *testing.T) {
	p := &Plugin{}
	tuiID, ok, err := p.NativeConversationID(context.Background(), ports.SessionRef{
		ID: "tallpine-session-1", Metadata: map[string]string{},
	}, domain.SessionModeTUI, "")
	if err != nil || !ok || tuiID != claudeSessionUUID("tallpine-session-1") {
		t.Fatalf("TUI native id = %q ok=%v err=%v", tuiID, ok, err)
	}
	chatID, ok, err := p.NativeConversationID(context.Background(), ports.SessionRef{
		ID: "tallpine-session-1", Metadata: map[string]string{ports.MetadataKeyAgentSessionID: "stale"},
	}, domain.SessionModeChat, tuiID)
	if err != nil || !ok || chatID != tuiID {
		t.Fatalf("Chat native id = %q ok=%v err=%v", chatID, ok, err)
	}
}

func TestWindowsNativeClaudeCandidatesForNPMShim(t *testing.T) {
	shim := filepath.Join("prefix", "claude.cmd")
	want := []string{
		filepath.Join("prefix", "claude.exe"),
		filepath.Join("prefix", "node_modules", "@anthropic-ai", "claude-code", "bin", "claude.exe"),
	}
	if got := windowsNativeClaudeCandidatesForShim(shim); !reflect.DeepEqual(got, want) {
		t.Fatalf("candidates = %#v, want %#v", got, want)
	}
}

func TestResolveNativeWindowsClaudeFindsNPMExecutable(t *testing.T) {
	prefix := t.TempDir()
	shim := filepath.Join(prefix, "claude.cmd")
	if err := os.WriteFile(shim, []byte("@echo off\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(prefix, "node_modules", "@anthropic-ai", "claude-code", "bin", "claude.exe")
	if err := os.MkdirAll(filepath.Dir(want), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(want, []byte("native claude"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := resolveNativeWindowsClaude(shim, "windows"); got != want {
		t.Fatalf("resolved binary = %q, want %q", got, want)
	}
	if got := resolveNativeWindowsClaude(shim, "linux"); got != shim {
		t.Fatalf("non-Windows resolution = %q, want unchanged shim %q", got, shim)
	}
}

func TestNativeConversationExistsRequiresPersistedClaudeTranscript(t *testing.T) {
	configDir := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", configDir)
	p := &Plugin{}
	id := claudeSessionUUID("tallpine-session-1")

	exists, err := p.NativeConversationExists(context.Background(), ports.SessionRef{}, id, nil)
	if err != nil {
		t.Fatal(err)
	}
	if exists {
		t.Fatal("reserved id without a transcript reported as persisted")
	}

	projectDir := filepath.Join(configDir, "projects", "-tmp-worktree")
	if err := os.MkdirAll(projectDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projectDir, id+".jsonl"), []byte("{\"type\":\"user\"}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	exists, err = p.NativeConversationExists(context.Background(), ports.SessionRef{}, id, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !exists {
		t.Fatal("persisted transcript was not found")
	}

	// Project/session env is the environment Claude itself receives and must win
	// over the daemon's ambient configuration directory.
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	exists, err = p.NativeConversationExists(context.Background(), ports.SessionRef{}, id,
		map[string]string{"CLAUDE_CONFIG_DIR": configDir})
	if err != nil || !exists {
		t.Fatalf("session env transcript lookup: exists=%v err=%v", exists, err)
	}
}

func TestNativeSessionConfigDirUsesRuntimeOverride(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "claude-profile")
	got, err := (&Plugin{}).NativeSessionConfigDir(context.Background(), map[string]string{
		claudeConfigDirEnv: dir,
	})
	if err != nil {
		t.Fatal(err)
	}
	if got != dir {
		t.Fatalf("config dir = %q, want %q", got, dir)
	}
}

func TestNativeSessionConfigDirExplicitEmptyIgnoresDaemonOverride(t *testing.T) {
	home := t.TempDir()
	t.Setenv(claudeConfigDirEnv, filepath.Join(t.TempDir(), "daemon-claude-profile"))

	got, err := (&Plugin{}).NativeSessionConfigDir(context.Background(), map[string]string{
		claudeConfigDirEnv: "",
		"HOME":             home,
	})
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(home, ".claude"); got != want {
		t.Fatalf("config dir = %q, want provider default %q", got, want)
	}
}

func TestLocateAndProbeNativeSessionTranscript(t *testing.T) {
	configDir := t.TempDir()
	sessionID := "019f9f7c-53c0-7f10-8d56-a8a979dd7001"
	transcript := filepath.Join(configDir, "projects", "encoded-workspace", sessionID+".jsonl")
	if err := os.MkdirAll(filepath.Dir(transcript), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(transcript, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	ref := ports.NativeSessionRef{NativeSessionID: sessionID, ConfigDir: configDir}
	p := &Plugin{}
	path, ok, err := p.LocateTranscript(context.Background(), ref)
	if err != nil || !ok {
		t.Fatalf("LocateTranscript = (%q, %v, %v), want transcript", path, ok, err)
	}
	if path != transcript {
		t.Fatalf("path = %q, want %q", path, transcript)
	}
	availability, err := p.ProbeNativeSession(context.Background(), ref)
	if err != nil {
		t.Fatal(err)
	}
	if availability != ports.NativeSessionAvailabilityAvailable {
		t.Fatalf("availability = %q, want available", availability)
	}

	ref.NativeSessionID = "019f9f7c-53c0-7f10-8d56-a8a979dd7002"
	availability, err = p.ProbeNativeSession(context.Background(), ref)
	if err != nil {
		t.Fatal(err)
	}
	if availability != ports.NativeSessionAvailabilityUnavailable {
		t.Fatalf("missing availability = %q, want unavailable", availability)
	}
}

func TestProbeNativeSessionUnknownWithoutConfigDir(t *testing.T) {
	availability, err := (&Plugin{}).ProbeNativeSession(context.Background(), ports.NativeSessionRef{
		NativeSessionID: "019f9f7c-53c0-7f10-8d56-a8a979dd7001",
	})
	if err != nil {
		t.Fatal(err)
	}
	if availability != ports.NativeSessionAvailabilityUnknown {
		t.Fatalf("availability = %q, want unknown", availability)
	}
}

func TestClaudeSessionUUIDDeterministicAndUnique(t *testing.T) {
	a1 := claudeSessionUUID("alpha")
	a2 := claudeSessionUUID("alpha")
	b := claudeSessionUUID("beta")
	if a1 != a2 {
		t.Fatalf("derivation not deterministic: %q != %q", a1, a2)
	}
	if a1 == b {
		t.Fatalf("distinct ids collided: both %q", a1)
	}
	if _, err := uuid.Parse(a1); err != nil {
		t.Fatalf("derived value is not a valid UUID: %q (%v)", a1, err)
	}
}

func TestManifestID(t *testing.T) {
	if got := New().Manifest().ID; got != "claude-code" {
		t.Fatalf("manifest id = %q, want claude-code", got)
	}
}

func contains(values []string, needle string) bool {
	for _, v := range values {
		if v == needle {
			return true
		}
	}
	return false
}

func containsSubsequence(values, needle []string) bool {
	if len(needle) == 0 {
		return true
	}
	for start := 0; start+len(needle) <= len(values); start++ {
		ok := true
		for i, w := range needle {
			if values[start+i] != w {
				ok = false
				break
			}
		}
		if ok {
			return true
		}
	}
	return false
}

// bypassNudgeGuard is the per-session flag-settings defaultMode that keeps
// Claude's auto-mode default dialog out of a bypassPermissions launch.
var bypassNudgeGuard = withHooksSettings(`{"permissions":{"defaultMode":"bypassPermissions"},"skipDangerousModePermissionPrompt":true}`)

// withHooksSettings adds Tallpine's hooks to an expected --settings document, as every
// Claude launch and restore now carries them in that flag layer.
func withHooksSettings(doc string) string {
	settings := map[string]any{}
	if err := json.Unmarshal([]byte(doc), &settings); err != nil {
		panic(err)
	}
	settings["hooks"] = claudeHooksSettings()
	settings["disableAllHooks"] = false
	encoded, _ := json.Marshal(settings)
	return string(encoded)
}
