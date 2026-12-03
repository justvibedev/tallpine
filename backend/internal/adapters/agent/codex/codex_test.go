package codex

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
	"tallpine.eu/tallpine/backend/internal/shellquote"
	"tallpine.eu/tallpine/backend/pkg/agentruntime"
)

func TestResolveCodexBinaryFindsLocalAppDataNPMShimOnWindows(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows install location")
	}
	localAppData := t.TempDir()
	t.Setenv("PATH", t.TempDir())
	t.Setenv("APPDATA", "")
	t.Setenv("LOCALAPPDATA", localAppData)
	t.Setenv("USERPROFILE", t.TempDir())
	want := filepath.Join(localAppData, "npm", "codex.cmd")
	if err := os.MkdirAll(filepath.Dir(want), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(want, []byte("@echo off\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := ResolveCodexBinary(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("ResolveCodexBinary() = %q, want %q", got, want)
	}
}

func TestInvalidateBinaryResolutionClearsCachedPath(t *testing.T) {
	p := &Plugin{resolvedBinary: "old-codex"}

	p.InvalidateBinaryResolution()

	if p.resolvedBinary != "" {
		t.Fatalf("resolvedBinary = %q, want empty after invalidation", p.resolvedBinary)
	}
}

func TestNativeConversationIDRequiresCapturedCodexThreadForTUI(t *testing.T) {
	p := &Plugin{}
	if id, ok, err := p.NativeConversationID(context.Background(), ports.SessionRef{
		ID: "tallpine-session-1", Metadata: map[string]string{},
	}, domain.SessionModeTUI, ""); err != nil || ok || id != "" {
		t.Fatalf("uncaptured TUI native id = %q ok=%v err=%v", id, ok, err)
	}
	tuiID, ok, err := p.NativeConversationID(context.Background(), ports.SessionRef{
		ID:       "tallpine-session-1",
		Metadata: map[string]string{ports.MetadataKeyAgentSessionID: "codex-thread-1"},
	}, domain.SessionModeTUI, "")
	if err != nil || !ok || tuiID != "codex-thread-1" {
		t.Fatalf("captured TUI native id = %q ok=%v err=%v", tuiID, ok, err)
	}
	chatID, ok, err := p.NativeConversationID(context.Background(), ports.SessionRef{},
		domain.SessionModeChat, tuiID)
	if err != nil || !ok || chatID != tuiID {
		t.Fatalf("Chat native id = %q ok=%v err=%v", chatID, ok, err)
	}
}

func TestCodexAuthStatusFromOutputRequiresAffirmativeEvidence(t *testing.T) {
	tests := []struct {
		name       string
		output     string
		wantStatus ports.AgentAuthStatus
		wantKnown  bool
	}{
		{name: "authorized", output: "Logged in using ChatGPT", wantStatus: ports.AgentAuthStatusAuthorized, wantKnown: true},
		{name: "unauthorized", output: "Not logged in", wantStatus: ports.AgentAuthStatusUnauthorized, wantKnown: true},
		{name: "unknown error", output: "unsupported subcommand on this version", wantStatus: ports.AgentAuthStatusUnknown, wantKnown: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			status, known := codexAuthStatusFromOutput([]byte(tt.output))
			if status != tt.wantStatus || known != tt.wantKnown {
				t.Fatalf("auth output = (%q, %v), want (%q, %v)", status, known, tt.wantStatus, tt.wantKnown)
			}
		})
	}
}

func TestNativeConversationExistsRequiresActivePersistedCodexRollout(t *testing.T) {
	p := &Plugin{}
	id := "019fc430-1234-7abc-8def-0123456789ab"
	codexHome := t.TempDir()
	t.Setenv("CODEX_HOME", t.TempDir())
	env := map[string]string{"CODEX_HOME": codexHome}

	exists, err := p.NativeConversationExists(context.Background(), ports.SessionRef{}, id, env)
	if err != nil {
		t.Fatal(err)
	}
	if exists {
		t.Fatal("reserved Codex thread without a rollout reported as persisted")
	}

	activeDir := filepath.Join(codexHome, "sessions", "2026", "08", "08")
	if err := os.MkdirAll(activeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	rollout := filepath.Join(activeDir, "rollout-2026-08-08T10-00-00-"+id+".jsonl")
	if err := os.WriteFile(rollout, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	exists, err = p.NativeConversationExists(context.Background(), ports.SessionRef{}, id, env)
	if err != nil || exists {
		t.Fatalf("empty rollout: exists=%v err=%v", exists, err)
	}
	if err := os.WriteFile(rollout, []byte("{\"type\":\"session_meta\"}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	exists, err = p.NativeConversationExists(context.Background(), ports.SessionRef{}, id, env)
	if err != nil || !exists {
		t.Fatalf("active rollout: exists=%v err=%v", exists, err)
	}

	if err := os.Remove(rollout); err != nil {
		t.Fatal(err)
	}
	archivedDir := filepath.Join(codexHome, "archived_sessions")
	if err := os.MkdirAll(archivedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	archived := filepath.Join(archivedDir, "rollout-2026-08-08T10-00-00-"+id+".jsonl")
	if err := os.WriteFile(archived, []byte("{\"type\":\"session_meta\"}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	exists, err = p.NativeConversationExists(context.Background(), ports.SessionRef{}, id, env)
	if err != nil || exists {
		t.Fatalf("archived rollout: exists=%v err=%v", exists, err)
	}

	compressed := rollout + ".zst"
	if err := os.WriteFile(compressed, []byte("compressed"), 0o600); err != nil {
		t.Fatal(err)
	}
	exists, err = p.NativeConversationExists(context.Background(), ports.SessionRef{}, id, env)
	if err != nil || !exists {
		t.Fatalf("compressed active rollout: exists=%v err=%v", exists, err)
	}
}

// canonicalTempDir returns a t.TempDir() with symlinks resolved so the
// workspace trust flag collapses to a single predictable entry (macOS TempDir
// lives under a /var -> /private/var symlink).
func canonicalTempDir(t *testing.T) string {
	t.Helper()
	raw := t.TempDir()
	dir, err := filepath.EvalSymlinks(raw)
	if err != nil {
		if os.IsPermission(err) {
			return raw
		}
		t.Fatal(err)
	}
	return dir
}

// sessionHookFlags mirrors the `-c` hook config appendSessionHookFlags emits,
// asserted literally so accidental format drift fails loudly: Codex parses
// these values as TOML. The absolute Tallpine executable is load-bearing because
// Codex invokes hooks through a login shell, which may replace PATH.
func sessionHookFlags(t *testing.T) []string {
	t.Helper()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if !filepath.IsAbs(executable) {
		executable, err = filepath.Abs(executable)
		if err != nil {
			t.Fatal(err)
		}
	}
	if runtime.GOOS == "windows" {
		executable = `& "` + executable + `"`
	} else {
		executable = shellquote.Single(executable)
	}
	prefix := executable + " hooks codex "
	return []string{
		"-c", `hooks.SessionStart=[{hooks=[{type="command",command=` + agentruntime.CodexTOMLBasicString(prefix+"session-start") + `,timeout=5}]}]`,
		"-c", `hooks.UserPromptSubmit=[{hooks=[{type="command",command=` + agentruntime.CodexTOMLBasicString(prefix+"user-prompt-submit") + `,timeout=5}]}]`,
		"-c", `hooks.PermissionRequest=[{hooks=[{type="command",command=` + agentruntime.CodexTOMLBasicString(prefix+"permission-request") + `,timeout=5}]}]`,
		"-c", `hooks.PreToolUse=[{hooks=[{type="command",command=` + agentruntime.CodexTOMLBasicString(prefix+"pre-tool-use") + `,timeout=5}]}]`,
		"-c", `hooks.PostToolUse=[{matcher="^(spawn_agent|collaborationspawn_agent)$",hooks=[{type="command",command=` + agentruntime.CodexTOMLBasicString(prefix+"post-tool-use") + `,timeout=5}]}]`,
		"-c", `hooks.SubagentStart=[{hooks=[{type="command",command=` + agentruntime.CodexTOMLBasicString(prefix+"subagent-start") + `,timeout=5}]}]`,
		"-c", `hooks.SubagentStop=[{hooks=[{type="command",command=` + agentruntime.CodexTOMLBasicString(prefix+"subagent-stop") + `,timeout=5}]}]`,
		"-c", `hooks.Stop=[{hooks=[{type="command",command=` + agentruntime.CodexTOMLBasicString(prefix+"stop") + `,timeout=5}]}]`,
		"-c", `hooks.SessionEnd=[{hooks=[{type="command",command=` + agentruntime.CodexTOMLBasicString(prefix+"session-end") + `,timeout=5}]}]`,
		"-c", `hooks.PreCompact=[{hooks=[{type="command",command=` + agentruntime.CodexTOMLBasicString(prefix+"pre-compact") + `,timeout=5}]}]`,
		"-c", `hooks.PostCompact=[{hooks=[{type="command",command=` + agentruntime.CodexTOMLBasicString(prefix+"post-compact") + `,timeout=5}]}]`,
	}
}

func TestExitDetectionUsesTallpineProcessSupervisor(t *testing.T) {
	plugin := &Plugin{}
	if got := plugin.ExitDetectionMode(); got != ports.AgentExitDetectionSupervisor {
		t.Fatalf("exit detection mode = %q, want %q", got, ports.AgentExitDetectionSupervisor)
	}
}

func TestDetectTerminalActivityWaitsForIdleComposerFooter(t *testing.T) {
	startup := `
╭─────────────────────╮
│ >_ OpenAI Codex  │
│ model: gpt-5.6-sol low /model to change │
╭─────────────────────╯
⚠ MCP startup incomplete (failed: example)
`
	idle := startup + `
› Explain this codebase

gpt-5.6-sol low · ~/project
`
	if state, ok := (&Plugin{}).DetectTerminalActivity(startup); ok {
		t.Fatalf("startup activity = %q, want no prompt-readiness detection", state)
	}
	if state, ok := (&Plugin{}).DetectTerminalActivity(idle); !ok || state != domain.ActivityIdle {
		t.Fatalf("idle activity = (%q, %v), want (%q, true)", state, ok, domain.ActivityIdle)
	}
}

func TestComposerIsEmptyUsesCodexPromptMarker(t *testing.T) {
	if !(&Plugin{}).ComposerIsEmpty("› \x1b[2mExplain this codebase\x1b[0m\n\x1b[2mmodel · workspace\x1b[0m") {
		t.Fatal("dim placeholder should prove an empty Codex composer")
	}
}

func TestNativeSessionConfigDirUsesRuntimeOverride(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "codex-home")
	got, err := (&Plugin{}).NativeSessionConfigDir(context.Background(), map[string]string{
		codexHomeEnv: dir,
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
	t.Setenv(codexHomeEnv, filepath.Join(t.TempDir(), "daemon-codex-home"))

	got, err := (&Plugin{}).NativeSessionConfigDir(context.Background(), map[string]string{
		codexHomeEnv: "",
		"HOME":       home,
	})
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(home, ".codex"); got != want {
		t.Fatalf("config dir = %q, want provider default %q", got, want)
	}
}

func TestLocateAndProbeNativeSessionTranscript(t *testing.T) {
	configDir := t.TempDir()
	sessionID := "019f9f7c-53c0-7f10-8d56-a8a979dd7001"
	transcript := filepath.Join(configDir, "sessions", "2026", "08", "04", "rollout-2026-08-04T00-00-00-"+sessionID+".jsonl")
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
}

func TestArchivedTranscriptIsDiscoverableButNotResumable(t *testing.T) {
	configDir := t.TempDir()
	sessionID := "019f9f7c-53c0-7f10-8d56-a8a979dd7001"
	transcript := filepath.Join(configDir, "archived_sessions", "rollout-2026-08-04T00-00-00-"+sessionID+".jsonl")
	if err := os.MkdirAll(filepath.Dir(transcript), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(transcript, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	ref := ports.NativeSessionRef{NativeSessionID: sessionID, ConfigDir: configDir}
	p := &Plugin{}
	path, ok, err := p.LocateTranscript(context.Background(), ref)
	if err != nil || !ok || path != transcript {
		t.Fatalf("LocateTranscript = (%q, %v, %v), want archived transcript", path, ok, err)
	}
	availability, err := p.ProbeNativeSession(context.Background(), ref)
	if err != nil {
		t.Fatal(err)
	}
	if availability != ports.NativeSessionAvailabilityUnavailable {
		t.Fatalf("availability = %q, want unavailable for archived session", availability)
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

func TestResolveCodexBinaryFindsNVMInstallWhenPathIsSparse(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("NVM install discovery is Unix-specific")
	}
	home := t.TempDir()
	binDir := filepath.Join(home, ".nvm", "versions", "node", "v20.19.4", "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(binDir, "codex")
	if err := os.WriteFile(want, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("PATH", "")
	origFileExists := fileExists
	fileExists = func(path string) bool {
		return strings.HasPrefix(path, home+string(os.PathSeparator)) && origFileExists(path)
	}
	t.Cleanup(func() {
		fileExists = origFileExists
	})

	got, err := ResolveCodexBinary(context.Background())
	if err != nil {
		t.Fatalf("ResolveCodexBinary: %v", err)
	}
	if got != want {
		t.Fatalf("ResolveCodexBinary = %q, want %q", got, want)
	}
}

func TestResolveCodexBinaryPrefersNPMOverWindowsAppsExecutable(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows resolver only")
	}
	root := t.TempDir()
	appData := filepath.Join(root, "Roaming")
	npmDir := filepath.Join(appData, "npm")
	want := filepath.Join(npmDir, "node_modules", "@openai", "codex", "node_modules", "@openai", "codex-win32-x64", "vendor", "x86_64-pc-windows-msvc", "bin", "codex.exe")
	if err := os.MkdirAll(filepath.Dir(want), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(want, []byte("native codex"), 0o755); err != nil {
		t.Fatal(err)
	}
	shim := filepath.Join(npmDir, "codex.cmd")
	if err := os.WriteFile(shim, []byte("@echo off\r\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	windowsApps := filepath.Join(root, "WindowsApps", "OpenAI.Codex_1.0.0.0_x64__test", "app", "resources")
	if err := os.MkdirAll(windowsApps, 0o755); err != nil {
		t.Fatal(err)
	}
	blocked := filepath.Join(windowsApps, "codex.exe")
	if err := os.WriteFile(blocked, []byte("blocked codex"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("APPDATA", appData)
	t.Setenv("PATH", windowsApps)

	got, err := ResolveCodexBinary(context.Background())
	if err != nil {
		t.Fatalf("ResolveCodexBinary: %v", err)
	}
	if got != want {
		t.Fatalf("ResolveCodexBinary = %q, want %q", got, want)
	}
}

func containsSubsequence(values []string, needle []string) bool {
	if len(needle) == 0 {
		return true
	}

	for start := range values {
		if start+len(needle) > len(values) {
			return false
		}
		ok := true
		for offset, want := range needle {
			if values[start+offset] != want {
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

// An account home links its sessions folder to the computer's own, so the
// rollout of a conversation started on another account is visible through it.
func TestNativeConversationExistsFollowsALinkedSessionsFolder(t *testing.T) {
	p := &Plugin{}
	id := "019fc430-1234-7abc-8def-0123456789ab"
	shared := t.TempDir()
	activeDir := filepath.Join(shared, "sessions", "2026", "10", "17")
	if err := os.MkdirAll(activeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(activeDir, "rollout-2026-10-17T02-00-00-"+id+".jsonl"), []byte("{\"type\":\"session_meta\"}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	account := t.TempDir()
	if err := os.Symlink(filepath.Join(shared, "sessions"), filepath.Join(account, "sessions")); err != nil {
		t.Fatal(err)
	}
	exists, err := p.NativeConversationExists(context.Background(), ports.SessionRef{}, id, map[string]string{"CODEX_HOME": account})
	if err != nil || !exists {
		t.Fatalf("rollout through a linked sessions folder: exists=%v err=%v", exists, err)
	}
}
