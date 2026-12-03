package acp

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
)

func TestACPDriverConsumesLegacyKimiSelectorsOnSDK0135(t *testing.T) {
	agent := &legacyKimiAgent{}
	driver := New(Config{
		Harness:      domain.HarnessClaudeCode,
		Capabilities: ports.ChatCapabilities{ports.ChatCapabilityStreaming: true},
		Probe:        func(context.Context) error { return nil },
		Launch:       func(context.Context, LaunchConfig) (Launch, error) { return Launch{Command: "fake"}, nil },
		SessionOptions: func(settings ports.ChatTurnSettings) []SessionOption {
			if settings.Model == "" {
				return nil
			}
			return []SessionOption{{ID: "model", Value: settings.Model}}
		},
	}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	driver.useTestProcess(fakeLegacyKimiSpawn(agent))

	conv, err := driver.Start(context.Background(), ports.ChatStartConfig{
		WorkspacePath: t.TempDir(), Model: "kimi-code/kimi-for-coding",
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer conv.Close()

	options, err := conv.(ports.ChatConfigOptionController).ListConfigOptions(context.Background())
	if err != nil {
		t.Fatalf("ListConfigOptions: %v", err)
	}
	if len(options) != 2 || options[0].ID != "model" || options[0].Current.Select != "kimi-code/kimi-for-coding" ||
		options[1].ID != "mode" || options[1].Current.Select != "default" {
		t.Fatalf("legacy Kimi options = %#v, want model and default mode", options)
	}

	controller := conv.(ports.ChatConfigOptionController)
	if _, err := controller.SetConfigOption(context.Background(), "model", ports.ChatConfigOptionValue{
		Select: "kimi-code/kimi-for-coding",
	}); err != nil {
		t.Fatalf("SetConfigOption model: %v", err)
	}
	if _, err := controller.SetConfigOption(context.Background(), "mode", ports.ChatConfigOptionValue{
		Select: "default",
	}); err != nil {
		t.Fatalf("SetConfigOption mode: %v", err)
	}

	agent.mu.Lock()
	model, modelCalls := agent.model, agent.modelCalls
	mode, modeCalls, configCalls := agent.mode, agent.modeCalls, agent.configCalls
	agent.mu.Unlock()
	// Start finds the session already on the model and sends nothing; the explicit set does.
	if model != "kimi-code/kimi-for-coding" || modelCalls != 1 ||
		mode != "default" || modeCalls != 1 || configCalls != 0 {
		t.Fatalf("legacy setters: model=%q/%d mode=%q/%d config=%d",
			model, modelCalls, mode, modeCalls, configCalls)
	}
}

func TestACPDriverResolvesCLIModelToAdvertisedParameterizedLegacyChoice(t *testing.T) {
	agent := &legacyKimiAgent{
		currentModel: "auto",
		availableModels: []legacyModelInfo{
			{ModelID: "auto", Name: "Auto"},
			{ModelID: "composer-2.5[fast=false]", Name: "Composer 2.5"},
			{ModelID: "composer-2.5[fast=true]", Name: "Composer 2.5 Fast"},
		},
		rejectUnknownModel: true,
	}
	driver := New(Config{
		Harness:      domain.HarnessClaudeCode,
		Capabilities: ports.ChatCapabilities{ports.ChatCapabilityStreaming: true},
		Probe:        func(context.Context) error { return nil },
		Launch:       func(context.Context, LaunchConfig) (Launch, error) { return Launch{Command: "fake"}, nil },
		SessionOptions: func(settings ports.ChatTurnSettings) []SessionOption {
			if settings.Model == "" {
				return nil
			}
			return []SessionOption{{ID: "model", Value: settings.Model}}
		},
	}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	driver.useTestProcess(fakeLegacyKimiSpawn(agent))

	conv, err := driver.Start(context.Background(), ports.ChatStartConfig{
		WorkspacePath: t.TempDir(), Model: "composer-2.5",
	})
	if err != nil {
		t.Fatalf("Start with CLI model alias: %v", err)
	}
	defer conv.Close()

	agent.mu.Lock()
	model, calls := agent.model, agent.modelCalls
	agent.mu.Unlock()
	if model != "composer-2.5[fast=false]" || calls != 1 {
		t.Fatalf("legacy model setter = %q across %d calls, want advertised non-fast value", model, calls)
	}
}

func TestACPDriverRejectsNonFastAliasWhenOnlyFastParameterizedChoiceIsAdvertised(t *testing.T) {
	agent := &legacyKimiAgent{
		currentModel: "auto",
		availableModels: []legacyModelInfo{
			{ModelID: "auto", Name: "Auto"},
			{ModelID: "composer-2.5[fast=true]", Name: "Composer 2.5 Fast"},
		},
		rejectUnknownModel: true,
	}
	driver := New(Config{
		Harness:      domain.HarnessClaudeCode,
		Capabilities: ports.ChatCapabilities{ports.ChatCapabilityStreaming: true},
		Probe:        func(context.Context) error { return nil },
		Launch:       func(context.Context, LaunchConfig) (Launch, error) { return Launch{Command: "fake"}, nil },
		SessionOptions: func(settings ports.ChatTurnSettings) []SessionOption {
			if settings.Model == "" {
				return nil
			}
			return []SessionOption{{ID: "model", Value: settings.Model}}
		},
	}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	driver.useTestProcess(fakeLegacyKimiSpawn(agent))

	_, err := driver.Start(context.Background(), ports.ChatStartConfig{
		WorkspacePath: t.TempDir(), Model: "composer-2.5",
	})
	if !errors.Is(err, ports.ErrChatConfigOptionInvalid) {
		t.Fatalf("Start with unavailable non-fast alias: err = %v, want ErrChatConfigOptionInvalid", err)
	}
	agent.mu.Lock()
	calls := agent.modelCalls
	agent.mu.Unlock()
	if calls != 0 {
		t.Fatalf("legacy model setter called %d times, want 0", calls)
	}
}

func TestResolveLegacyModelChoiceDerivesParameterizedCursorAliases(t *testing.T) {
	tests := []struct {
		name      string
		requested string
		choice    string
	}{
		{
			name:      "fast",
			requested: "composer-2.5-fast",
			choice:    "composer-2.5[fast=true]",
		},
		{
			name:      "reasoning",
			requested: "gpt-5.5-medium",
			choice:    "gpt-5.5[context=272k,reasoning=medium,fast=false]",
		},
		{
			name:      "reasoning and fast",
			requested: "gpt-5.5-high-fast",
			choice:    "gpt-5.5[context=272k,reasoning=high,fast=true]",
		},
		{
			name:      "effort",
			requested: "gemini-3.6-flash-high",
			choice:    "gemini-3.6-flash[effort=high]",
		},
		{
			name:      "reasoning effort",
			requested: "gpt-5.5-low",
			choice:    "gpt-5.5[reasoning_effort=low,fast=false]",
		},
		{
			name:      "thinking with effort",
			requested: "claude-opus-5-thinking-high",
			choice:    "claude-opus-5[thinking=true,context=300k,effort=high,fast=false]",
		},
		{
			name:      "thinking after effort",
			requested: "claude-4.6-sonnet-medium-thinking",
			choice:    "claude-4.6-sonnet[thinking=true,context=1m,effort=medium,fast=false]",
		},
		{
			name:      "thinking without effort",
			requested: "claude-4.5-sonnet-thinking",
			choice:    "claude-4.5-sonnet[thinking=true,context=200k]",
		},
		{
			name:      "cursor-prefixed grok",
			requested: "cursor-grok-4.6-high-fast",
			choice:    "grok-4.6[effort=high,fast=true]",
		},
		{
			name:      "auto",
			requested: "auto",
			choice:    "default[]",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			choices := []ports.ChatConfigOptionChoice{{Value: tt.choice}}
			got, ok := resolveLegacyModelChoice(choices, tt.requested)
			if !ok || got != tt.choice {
				t.Fatalf("resolveLegacyModelChoice(%q) = %q, %v; want %q, true", tt.requested, got, ok, tt.choice)
			}
		})
	}
}

func TestResolveLegacyModelChoiceRejectsDroppedParameterizedSemantics(t *testing.T) {
	tests := []struct {
		name      string
		requested string
		choice    string
	}{
		{
			name:      "thinking variant is not non-thinking alias",
			requested: "claude-opus-5-high",
			choice:    "claude-opus-5[thinking=true,context=300k,effort=high,fast=false]",
		},
		{
			name:      "thinking without effort has no known alias",
			requested: "claude-opus-5",
			choice:    "claude-opus-5[thinking=true,context=300k,fast=false]",
		},
		{
			name:      "unknown semantic parameter",
			requested: "future-model",
			choice:    "future-model[quality=high,fast=false]",
		},
		{
			name:      "conflicting effort parameters",
			requested: "gpt-5.5-high",
			choice:    "gpt-5.5[reasoning=high,reasoning_effort=medium]",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			choices := []ports.ChatConfigOptionChoice{{Value: tt.choice}}
			if got, ok := resolveLegacyModelChoice(choices, tt.requested); ok {
				t.Fatalf("resolveLegacyModelChoice(%q) = %q, true; want rejection", tt.requested, got)
			}
		})
	}
}

func TestResolveLegacyModelChoiceDistinguishesThinkingVariants(t *testing.T) {
	choices := []ports.ChatConfigOptionChoice{
		{Value: "claude-opus-5[thinking=false,context=300k,effort=high,fast=false]"},
		{Value: "claude-opus-5[thinking=true,context=300k,effort=high,fast=false]"},
	}
	tests := []struct {
		requested string
		want      string
	}{
		{
			requested: "claude-opus-5-high",
			want:      choices[0].Value,
		},
		{
			requested: "claude-opus-5-thinking-high",
			want:      choices[1].Value,
		},
	}
	for _, tt := range tests {
		t.Run(tt.requested, func(t *testing.T) {
			got, ok := resolveLegacyModelChoice(choices, tt.requested)
			if !ok || got != tt.want {
				t.Fatalf("resolveLegacyModelChoice(%q) = %q, %v; want %q, true", tt.requested, got, ok, tt.want)
			}
		})
	}
}

func TestACPDriverRejectsLegacyModelAliasWithoutAdvertisedModelCatalog(t *testing.T) {
	agent := &legacyKimiAgent{
		currentModel: "auto",
		availableModels: []legacyModelInfo{
			{ModelID: "auto", Name: "Auto"},
			{ModelID: "composer-2.5[fast=false]", Name: "Composer 2.5"},
		},
		rejectUnknownModel: true,
	}
	driver := New(Config{
		Harness:      domain.HarnessClaudeCode,
		Capabilities: ports.ChatCapabilities{ports.ChatCapabilityStreaming: true},
		Probe:        func(context.Context) error { return nil },
		Launch:       func(context.Context, LaunchConfig) (Launch, error) { return Launch{Command: "fake"}, nil },
	}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	driver.useTestProcess(fakeLegacyKimiSpawn(agent))

	conv := startConversation(t, driver)

	conv.(*conversation).replaceConfigOptions(nil)
	_, err := conv.SendTurn(context.Background(), ports.ChatUserMessage{
		Text: "hello", Settings: ports.ChatTurnSettings{Model: "composer-2.5"},
	})
	if !errors.Is(err, ports.ErrChatConfigOptionInvalid) {
		t.Fatalf("SendTurn without advertised model catalog: err = %v, want ErrChatConfigOptionInvalid", err)
	}
	agent.mu.Lock()
	calls := agent.modelCalls
	agent.mu.Unlock()
	if calls != 0 {
		t.Fatalf("legacy model setter called %d times, want 0", calls)
	}
}

func TestACPDriverRejectsAmbiguousLegacyModelAlias(t *testing.T) {
	agent := &legacyKimiAgent{
		currentModel: "auto",
		availableModels: []legacyModelInfo{
			{ModelID: "composer-2.5[fast=false]", Name: "Composer 2.5"},
			{ModelID: "composer-2.5[context=1m,fast=false]", Name: "Composer 2.5 1M"},
		},
		rejectUnknownModel: true,
	}
	driver := New(Config{
		Harness:      domain.HarnessClaudeCode,
		Capabilities: ports.ChatCapabilities{ports.ChatCapabilityStreaming: true},
		Probe:        func(context.Context) error { return nil },
		Launch:       func(context.Context, LaunchConfig) (Launch, error) { return Launch{Command: "fake"}, nil },
	}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	driver.useTestProcess(fakeLegacyKimiSpawn(agent))

	_, err := driver.Start(context.Background(), ports.ChatStartConfig{
		WorkspacePath: t.TempDir(), Model: "composer-2.5",
	})
	if !errors.Is(err, ports.ErrChatConfigOptionInvalid) {
		t.Fatalf("Start with ambiguous model alias: err = %v, want ErrChatConfigOptionInvalid", err)
	}
	agent.mu.Lock()
	calls := agent.modelCalls
	agent.mu.Unlock()
	if calls != 0 {
		t.Fatalf("legacy model setter called %d times, want 0", calls)
	}
}
