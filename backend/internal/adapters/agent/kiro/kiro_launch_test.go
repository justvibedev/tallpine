package kiro

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
)

func TestGetLaunchCommandBuildsInteractiveArgv(t *testing.T) {
	plugin := &Plugin{resolvedBinary: "kiro-cli"}

	cmd, err := plugin.GetLaunchCommand(context.Background(), ports.LaunchConfig{
		Permissions: ports.PermissionModeBypassPermissions,
		Kind:        domain.KindWorker,
		Prompt:      "-fix this",
	})
	if err != nil {
		t.Fatal(err)
	}

	want := []string{
		"kiro-cli", "chat",
		"--v3", "--trust-workspace",
		"--agent", "tallpine",
		"--trust-all-tools",
	}
	if !reflect.DeepEqual(cmd, want) {
		t.Fatalf("unexpected command\nwant: %#v\n got: %#v", want, cmd)
	}
}

func TestGetLaunchCommandOrchestratorUsesInteractiveAgent(t *testing.T) {
	plugin := &Plugin{resolvedBinary: "kiro-cli"}

	cmd, err := plugin.GetLaunchCommand(context.Background(), ports.LaunchConfig{
		Kind:         domain.KindOrchestrator,
		SystemPrompt: "You are the human-facing coordinator.",
	})
	if err != nil {
		t.Fatal(err)
	}

	want := []string{
		"kiro-cli", "chat",
		"--v3", "--trust-workspace",
		"--agent", "tallpine",
	}
	if !reflect.DeepEqual(cmd, want) {
		t.Fatalf("unexpected command\nwant: %#v\n got: %#v", want, cmd)
	}
}

func TestGetLaunchCommandPromptlessWorkerStaysInteractive(t *testing.T) {
	plugin := &Plugin{resolvedBinary: "kiro-cli"}

	cmd, err := plugin.GetLaunchCommand(context.Background(), ports.LaunchConfig{})
	if err != nil {
		t.Fatal(err)
	}

	want := []string{
		"kiro-cli", "chat",
		"--v3", "--trust-workspace",
		"--agent", "tallpine",
	}
	if !reflect.DeepEqual(cmd, want) {
		t.Fatalf("unexpected command\nwant: %#v\n got: %#v", want, cmd)
	}
}

func TestGetLaunchCommandPromptedWorkerKeepsPromptOutOfArgv(t *testing.T) {
	plugin := &Plugin{resolvedBinary: "kiro-cli"}

	cmd, err := plugin.GetLaunchCommand(context.Background(), ports.LaunchConfig{
		Kind:         domain.KindWorker,
		Prompt:       "fix the failing test",
		SystemPrompt: "standing role instructions",
	})
	if err != nil {
		t.Fatal(err)
	}

	want := []string{
		"kiro-cli", "chat",
		"--v3", "--trust-workspace",
		"--agent", "tallpine",
	}
	if !reflect.DeepEqual(cmd, want) {
		t.Fatalf("unexpected command\nwant: %#v\n got: %#v", want, cmd)
	}
}

func TestGetLaunchCommandPromptedOrchestratorCarriesPrompt(t *testing.T) {
	plugin := &Plugin{resolvedBinary: "kiro-cli"}

	cmd, err := plugin.GetLaunchCommand(context.Background(), ports.LaunchConfig{
		Kind:   domain.KindOrchestrator,
		Prompt: "do the explicit task",
	})
	if err != nil {
		t.Fatal(err)
	}

	want := []string{
		"kiro-cli", "chat",
		"--v3", "--trust-workspace",
		"--agent", "tallpine",
		"--", "do the explicit task",
	}
	if !reflect.DeepEqual(cmd, want) {
		t.Fatalf("unexpected command\nwant: %#v\n got: %#v", want, cmd)
	}
}

func TestGetLaunchCommandSelectsPreparedCustomAgentForSystemPrompt(t *testing.T) {
	plugin := &Plugin{resolvedBinary: "kiro-cli"}
	workspace := t.TempDir()

	cmd, err := plugin.GetLaunchCommand(context.Background(), ports.LaunchConfig{
		Permissions:      ports.PermissionModeBypassPermissions,
		Prompt:           "-fix this",
		SystemPrompt:     "follow Tallpine rules",
		SystemPromptFile: filepath.Join(t.TempDir(), "system.md"),
		WorkspacePath:    workspace,
	})
	if err != nil {
		t.Fatal(err)
	}

	want := []string{
		"kiro-cli", "chat",
		"--v3", "--trust-workspace",
		"--agent", "tallpine",
		"--trust-all-tools",
	}
	if !reflect.DeepEqual(cmd, want) {
		t.Fatalf("unexpected command\nwant: %#v\n got: %#v", want, cmd)
	}
	if _, err := os.Stat(kiroAgentPath(workspace)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("launch wrote agent config, err = %v", err)
	}
}

func TestGetLaunchCommandDoesNotRewritePreparedAgentConfig(t *testing.T) {
	plugin := &Plugin{resolvedBinary: "kiro-cli"}
	workspace := t.TempDir()
	promptFile := kiroPromptFile(t, "standing Tallpine instructions")

	if err := plugin.GetAgentHooks(context.Background(), ports.WorkspaceHookConfig{
		Config:           ports.AgentConfig{Model: "project-model"},
		DataDir:          t.TempDir(),
		SessionID:        "sess-1",
		SystemPrompt:     "standing Tallpine instructions",
		SystemPromptFile: promptFile,
		WorkspacePath:    workspace,
	}); err != nil {
		t.Fatal(err)
	}

	cmd, err := plugin.GetLaunchCommand(context.Background(), ports.LaunchConfig{
		SystemPromptFile: promptFile,
		WorkspacePath:    workspace,
	})
	if err != nil {
		t.Fatal(err)
	}

	want := []string{
		"kiro-cli", "chat",
		"--v3", "--trust-workspace",
		"--agent", "tallpine",
	}
	if !reflect.DeepEqual(cmd, want) {
		t.Fatalf("unexpected command\nwant: %#v\n got: %#v", want, cmd)
	}
	var topLevel map[string]json.RawMessage
	data, err := os.ReadFile(kiroAgentPath(workspace))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &topLevel); err != nil {
		t.Fatal(err)
	}
	if got := string(topLevel["prompt"]); got != `"standing Tallpine instructions"` {
		t.Fatalf("agent prompt = %q, want inlined text", got)
	}
	var model string
	if err := json.Unmarshal(topLevel["model"], &model); err != nil {
		t.Fatalf("decode model from %s: %v", data, err)
	}
	if model != "project-model" {
		t.Fatalf("model = %q, want preserved model", model)
	}
}

func TestGetLaunchCommandMapsApprovalModes(t *testing.T) {
	tests := []struct {
		name        string
		permission  ports.PermissionMode
		want        []string
		notExpected []string
	}{
		{
			name:        "default",
			permission:  ports.PermissionModeDefault,
			notExpected: []string{"--trust-all-tools", "--trust-tools=fs_read,fs_write"},
		},
		{
			name:        "accept-edits",
			permission:  ports.PermissionModeAcceptEdits,
			notExpected: []string{"--trust-all-tools", "--trust-tools=fs_read,fs_write"},
		},
		{
			name:        "auto",
			permission:  ports.PermissionModeAuto,
			notExpected: []string{"--trust-all-tools"},
		},
		{
			name:       "bypass-permissions",
			permission: ports.PermissionModeBypassPermissions,
			want:       []string{"--trust-all-tools"},
		},
		{
			name:        "empty",
			permission:  "",
			notExpected: []string{"--trust-all-tools", "--trust-tools=fs_read,fs_write"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			plugin := &Plugin{resolvedBinary: "kiro-cli"}
			cmd, err := plugin.GetLaunchCommand(context.Background(), ports.LaunchConfig{
				Permissions: tt.permission,
			})
			if err != nil {
				t.Fatal(err)
			}
			if len(tt.want) > 0 && !containsSubsequence(cmd, tt.want) {
				t.Fatalf("command %#v does not contain %#v", cmd, tt.want)
			}
			for _, missing := range tt.notExpected {
				if contains(cmd, missing) {
					t.Fatalf("command %#v contains %q", cmd, missing)
				}
			}
		})
	}
}

func TestGetLaunchCommandCtxCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	plugin := &Plugin{}
	if _, err := plugin.GetLaunchCommand(ctx, ports.LaunchConfig{}); err == nil {
		t.Fatal("expected error from cancelled context, got nil")
	}
}

func TestGetPromptDeliveryStrategyIsInCommand(t *testing.T) {
	plugin := &Plugin{}

	got, err := plugin.GetPromptDeliveryStrategy(context.Background(), ports.LaunchConfig{})
	if err != nil {
		t.Fatal(err)
	}
	if got != ports.PromptDeliveryInCommand {
		t.Fatalf("unexpected strategy: %q", got)
	}
}

func TestGetPromptDeliveryStrategyPromptedWorkerIsAfterStart(t *testing.T) {
	plugin := &Plugin{}

	got, err := plugin.GetPromptDeliveryStrategy(context.Background(), ports.LaunchConfig{
		Kind:   domain.KindWorker,
		Prompt: "do this task",
	})
	if err != nil {
		t.Fatal(err)
	}
	if got != ports.PromptDeliveryAfterStart {
		t.Fatalf("unexpected strategy: %q", got)
	}
}

func TestGetPromptDeliveryStrategyOrchestratorUsesCustomAgent(t *testing.T) {
	plugin := &Plugin{resolvedBinary: "kiro-cli"}

	got, err := plugin.GetPromptDeliveryStrategy(context.Background(), ports.LaunchConfig{Kind: domain.KindOrchestrator})
	if err != nil {
		t.Fatal(err)
	}
	if got != ports.PromptDeliveryCustomAgent {
		t.Fatalf("unexpected strategy: %q", got)
	}
}

func TestGetPromptDeliveryStrategyPromptedOrchestratorUsesCommand(t *testing.T) {
	plugin := &Plugin{resolvedBinary: "kiro-cli"}

	got, err := plugin.GetPromptDeliveryStrategy(context.Background(), ports.LaunchConfig{
		Kind:   domain.KindOrchestrator,
		Prompt: "do this explicit task",
	})
	if err != nil {
		t.Fatal(err)
	}
	if got != ports.PromptDeliveryInCommand {
		t.Fatalf("unexpected strategy: %q", got)
	}
}

func TestPromptReadinessHints(t *testing.T) {
	hints, err := (&Plugin{}).PromptReadinessHints(context.Background(), ports.LaunchConfig{})
	if err != nil {
		t.Fatal(err)
	}
	if hints.Timeout <= 0 || len(hints.Patterns) == 0 {
		t.Fatalf("hints = %#v, want bounded readiness patterns", hints)
	}
}

func contains(values []string, needle string) bool {
	for _, value := range values {
		if value == needle {
			return true
		}
	}
	return false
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

func TestLaunchPinsV3WithModelEffort(t *testing.T) {
	p := &Plugin{resolvedBinary: "kiro-cli"}
	cmd, err := p.GetLaunchCommand(context.Background(), ports.LaunchConfig{
		Config: ports.AgentConfig{Model: "qwen3-coder-next", Effort: "high"},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"kiro-cli", "chat", "--v3", "--trust-workspace", "--agent", "tallpine", "--model", "qwen3-coder-next", "--effort", "high"}
	if !reflect.DeepEqual(cmd, want) {
		t.Fatalf("argv = %v, want %v", cmd, want)
	}
}
