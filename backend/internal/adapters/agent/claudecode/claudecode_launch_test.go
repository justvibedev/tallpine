package claudecode

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/google/uuid"

	"tallpine.eu/tallpine/backend/internal/ports"
)

func TestGetLaunchCommandBypassWithPrompt(t *testing.T) {
	p := &Plugin{resolvedBinary: "claude"}

	cmd, err := p.GetLaunchCommand(context.Background(), ports.LaunchConfig{
		Permissions: ports.PermissionModeBypassPermissions,
		Prompt:      "-add a health check",
	})
	if err != nil {
		t.Fatal(err)
	}

	want := []string{
		"claude",
		"--permission-mode", "bypassPermissions", "--settings", bypassNudgeGuard,
		"--", "-add a health check",
	}
	if !reflect.DeepEqual(cmd, want) {
		t.Fatalf("unexpected command\nwant: %#v\n got: %#v", want, cmd)
	}
}

func TestGetLaunchCommandAvoidsTranscriptOfReusedTallpineSessionID(t *testing.T) {
	configDir := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", configDir)
	p := &Plugin{resolvedBinary: "claude"}
	derived := claudeSessionUUID("flash-1")

	sessionIDFlag := func(t *testing.T) string {
		t.Helper()
		cmd, err := p.GetLaunchCommand(context.Background(), ports.LaunchConfig{SessionID: "flash-1"})
		if err != nil {
			t.Fatal(err)
		}
		for i, arg := range cmd {
			if arg == "--session-id" && i+1 < len(cmd) {
				return cmd[i+1]
			}
		}
		t.Fatalf("no --session-id in %#v", cmd)
		return ""
	}

	if got := sessionIDFlag(t); got != derived {
		t.Fatalf("fresh launch session id = %q, want derived %q", got, derived)
	}

	project := filepath.Join(configDir, "projects", "-old-data-dir-flash-1")
	if err := os.MkdirAll(project, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(project, derived+".jsonl"), []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	got := sessionIDFlag(t)
	if got == derived {
		t.Fatalf("launch reused the derived id %q that already has a transcript", derived)
	}
	if _, err := uuid.Parse(got); err != nil {
		t.Fatalf("fallback session id %q is not a UUID: %v", got, err)
	}
}

func TestGetLaunchCommandMapsPermissionModes(t *testing.T) {
	tests := []struct {
		name        string
		permission  ports.PermissionMode
		want        []string
		notExpected string
	}{
		{"default omits flag (defers to settings.json)", ports.PermissionModeDefault, nil, "--permission-mode"},
		{"accept-edits", ports.PermissionModeAcceptEdits, []string{"--permission-mode", "acceptEdits"}, ""},
		{"auto", ports.PermissionModeAuto, []string{"--permission-mode", "auto"}, ""},
		{"bypass-permissions", ports.PermissionModeBypassPermissions, []string{"--permission-mode", "bypassPermissions"}, ""},
		{"empty omits permission flags", "", nil, "--permission-mode"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := &Plugin{resolvedBinary: "claude"}
			cmd, err := p.GetLaunchCommand(context.Background(), ports.LaunchConfig{
				Permissions: tt.permission,
			})
			if err != nil {
				t.Fatal(err)
			}
			if len(tt.want) > 0 && !containsSubsequence(cmd, tt.want) {
				t.Fatalf("command %#v does not contain %#v", cmd, tt.want)
			}
			if tt.notExpected != "" && contains(cmd, tt.notExpected) {
				t.Fatalf("command %#v unexpectedly contains %q", cmd, tt.notExpected)
			}
		})
	}
}

func TestGetLaunchCommandAppendsSystemPromptFromFile(t *testing.T) {
	dir := t.TempDir()
	promptFile := filepath.Join(dir, "system.md")
	if err := os.WriteFile(promptFile, []byte("You are an orchestrator.\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	p := &Plugin{resolvedBinary: "claude"}
	cmd, err := p.GetLaunchCommand(context.Background(), ports.LaunchConfig{
		SystemPromptFile: promptFile,
		Prompt:           "do the thing",
	})
	if err != nil {
		t.Fatal(err)
	}

	want := []string{
		"claude",
		"--settings", withHooksSettings(`{}`),
		"--append-system-prompt-file", promptFile,
		"--", "do the thing",
	}
	if !reflect.DeepEqual(cmd, want) {
		t.Fatalf("unexpected command\nwant: %#v\n got: %#v", want, cmd)
	}
}

func TestGetLaunchCommandSystemPromptFileTakesPrecedenceOverInline(t *testing.T) {
	promptFile := filepath.Join(t.TempDir(), "system.md")
	if err := os.WriteFile(promptFile, []byte("file instructions\n"), 0600); err != nil {
		t.Fatal(err)
	}

	p := &Plugin{resolvedBinary: "claude"}
	cmd, err := p.GetLaunchCommand(context.Background(), ports.LaunchConfig{
		SystemPrompt:     "inline instructions",
		SystemPromptFile: promptFile,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !containsSubsequence(cmd, []string{"--append-system-prompt-file", promptFile}) {
		t.Fatalf("command %#v does not use the system prompt file", cmd)
	}
	if contains(cmd, "inline instructions") {
		t.Fatalf("command %#v unexpectedly embeds the inline system prompt", cmd)
	}
}

func TestGetLaunchCommandInlineSystemPromptFallback(t *testing.T) {
	p := &Plugin{resolvedBinary: "claude"}
	cmd, err := p.GetLaunchCommand(context.Background(), ports.LaunchConfig{
		SystemPrompt: "inline instructions",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !containsSubsequence(cmd, []string{"--append-system-prompt", "inline instructions"}) {
		t.Fatalf("command %#v does not append the inline system prompt fallback", cmd)
	}
}

func TestGetLaunchCommandRejectsMissingSystemPromptFile(t *testing.T) {
	p := &Plugin{resolvedBinary: "claude"}
	_, err := p.GetLaunchCommand(context.Background(), ports.LaunchConfig{
		SystemPromptFile: filepath.Join(t.TempDir(), "does-not-exist.md"),
	})
	if err == nil {
		t.Fatal("expected error for missing system prompt file")
	}
}

func TestGetLaunchCommandInjectsSessionID(t *testing.T) {
	p := &Plugin{resolvedBinary: "claude"}
	cmd, err := p.GetLaunchCommand(context.Background(), ports.LaunchConfig{
		SessionID: "e0tt49",
		Prompt:    "do the thing",
	})
	if err != nil {
		t.Fatal(err)
	}
	wantUUID := claudeSessionUUID("e0tt49")
	if !containsSubsequence(cmd, []string{"--session-id", wantUUID}) {
		t.Fatalf("command %#v missing --session-id %q", cmd, wantUUID)
	}

	// No SessionID → no --session-id flag.
	cmd, err = p.GetLaunchCommand(context.Background(), ports.LaunchConfig{Prompt: "x"})
	if err != nil {
		t.Fatal(err)
	}
	if contains(cmd, "--session-id") {
		t.Fatalf("command %#v unexpectedly contains --session-id", cmd)
	}
}

func TestGetLaunchCommandUsesRequestedNativeSessionID(t *testing.T) {
	p := &Plugin{resolvedBinary: "claude"}
	requested := "019f9f7c-53c0-7f10-8d56-a8a979dd7001"
	cmd, err := p.GetLaunchCommand(context.Background(), ports.LaunchConfig{
		SessionID:       "stable-tallpine-session",
		NativeSessionID: requested,
		Prompt:          "continue",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !containsSubsequence(cmd, []string{"--session-id", requested}) {
		t.Fatalf("command %#v missing requested native session id", cmd)
	}
	if contains(cmd, claudeSessionUUID("stable-tallpine-session")) {
		t.Fatalf("command %#v used Tallpine-derived id despite explicit native id", cmd)
	}
}

func TestGetLaunchCommandRejectsInvalidRequestedNativeSessionID(t *testing.T) {
	p := &Plugin{resolvedBinary: "claude"}
	if _, err := p.GetLaunchCommand(context.Background(), ports.LaunchConfig{
		NativeSessionID: "not-a-uuid",
	}); err == nil {
		t.Fatal("expected invalid native session id error")
	}
}

func TestNewNativeSessionIDReturnsDistinctClaudeUUIDs(t *testing.T) {
	p := &Plugin{}
	first := p.NewNativeSessionID()
	second := p.NewNativeSessionID()
	if first == second {
		t.Fatalf("fresh native ids collided: %q", first)
	}
	if _, err := uuid.Parse(first); err != nil {
		t.Fatalf("first native id %q is not a UUID: %v", first, err)
	}
	if _, err := uuid.Parse(second); err != nil {
		t.Fatalf("second native id %q is not a UUID: %v", second, err)
	}
}

func TestGetLaunchCommandAppliesAgentConfig(t *testing.T) {
	p := &Plugin{resolvedBinary: "claude"}
	cmd, err := p.GetLaunchCommand(context.Background(), ports.LaunchConfig{
		Config: ports.AgentConfig{
			Model:       "claude-opus-4-5",
			Permissions: ports.PermissionModeAcceptEdits,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !containsSubsequence(cmd, []string{"--model", "claude-opus-4-5"}) {
		t.Fatalf("command %#v missing --model flag", cmd)
	}
	if !containsSubsequence(cmd, []string{"--permission-mode", "acceptEdits"}) {
		t.Fatalf("command %#v missing config-driven permission mode", cmd)
	}
}

func TestGetLaunchCommandExplicitPermissionsOverrideConfig(t *testing.T) {
	p := &Plugin{resolvedBinary: "claude"}
	cmd, err := p.GetLaunchCommand(context.Background(), ports.LaunchConfig{
		Permissions: ports.PermissionModeBypassPermissions,
		Config:      ports.AgentConfig{Permissions: ports.PermissionModeAcceptEdits},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !containsSubsequence(cmd, []string{"--permission-mode", "bypassPermissions"}) {
		t.Fatalf("explicit Permissions should win; got %#v", cmd)
	}
}

func TestGetLaunchCommandRejectsInvalidConfig(t *testing.T) {
	p := &Plugin{resolvedBinary: "claude"}
	if _, err := p.GetLaunchCommand(context.Background(), ports.LaunchConfig{
		Config: ports.AgentConfig{Permissions: "yolo"},
	}); err == nil {
		t.Fatal("expected error for invalid permission mode")
	}
}

func TestGetLaunchCommandEmitsToolAllowlist(t *testing.T) {
	p := &Plugin{resolvedBinary: "claude"}

	cmd, err := p.GetLaunchCommand(context.Background(), ports.LaunchConfig{
		AllowedTools:    []string{"Read", "Grep", "Bash(git diff:*)"},
		DisallowedTools: []string{"Edit", "Write", "Bash(git push:*)"},
	})
	if err != nil {
		t.Fatal(err)
	}

	// Each list is one comma-joined value so a rule with spaces stays intact.
	if !containsSubsequence(cmd, []string{"--allowedTools", "Read,Grep,Bash(git diff:*)"}) {
		t.Fatalf("missing joined --allowedTools value; got %#v", cmd)
	}
	if !containsSubsequence(cmd, []string{"--disallowedTools", "Edit,Write,Bash(git push:*)"}) {
		t.Fatalf("missing joined --disallowedTools value; got %#v", cmd)
	}
}

func TestGetLaunchCommandOmitsToolFlagsWhenUnset(t *testing.T) {
	p := &Plugin{resolvedBinary: "claude"}

	cmd, err := p.GetLaunchCommand(context.Background(), ports.LaunchConfig{Prompt: "do it"})
	if err != nil {
		t.Fatal(err)
	}
	if contains(cmd, "--allowedTools") || contains(cmd, "--disallowedTools") {
		t.Fatalf("unrestricted launch should emit no tool flags; got %#v", cmd)
	}
}
