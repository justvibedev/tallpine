package acp

import (
	"context"
	"io"
	"log/slog"
	"testing"

	acpsdk "github.com/coder/acp-go-sdk"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
)

// Under RequireAdvertisedOptions an optional setting the session does not
// offer is skipped rather than failing the launch: Kiro sends effort this way,
// and kiro-cli releases before 3.6 advertise no effort option at all.
func TestACPDriverRequireAdvertisedOptionsSkipsUnofferedOptional(t *testing.T) {
	withEffort := []acpsdk.SessionConfigOption{
		selectConfigOption("effortLevel", "Effort", "thought_level", "medium", "low", "medium", "high"),
	}
	withoutEffort := []acpsdk.SessionConfigOption{
		selectConfigOption("allow_all", "Allow all", "", "off", "on", "off"),
	}
	start := func(catalog []acpsdk.SessionConfigOption, effort string) (*fakeAgent, error) {
		agent := &fakeAgent{newConfig: catalog, setConfig: catalog}
		driver := New(Config{
			Harness:      domain.HarnessKiro,
			Capabilities: ports.ChatCapabilities{ports.ChatCapabilityStreaming: true},
			Probe:        func(context.Context) error { return nil },
			Launch:       func(context.Context, LaunchConfig) (Launch, error) { return Launch{Command: "fake"}, nil },
			SessionOptions: func(settings ports.ChatTurnSettings) []SessionOption {
				return []SessionOption{{ID: "effortLevel", Value: settings.Effort, Optional: true}}
			},
			RequireAdvertisedOptions: true,
		}, slog.New(slog.NewTextHandler(io.Discard, nil)))
		driver.useTestProcess(fakeSpawn(agent))
		conv, err := driver.Start(context.Background(), ports.ChatStartConfig{
			SessionID: domain.SessionID("sess1"), WorkspacePath: t.TempDir(), Effort: effort,
		})
		if err == nil {
			_ = conv.Close()
		}
		return agent, err
	}
	sent := func(agent *fakeAgent) (string, bool) {
		agent.mu.Lock()
		defer agent.mu.Unlock()
		value, ok := agent.options["effortLevel"]
		return value, ok
	}

	agent, err := start(withEffort, "high")
	if err != nil {
		t.Fatalf("offered effort: %v", err)
	}
	if value, _ := sent(agent); value != "high" {
		t.Fatalf("effortLevel = %q, want high", value)
	}
	for name, tc := range map[string]struct {
		catalog []acpsdk.SessionConfigOption
		effort  string
	}{
		"value not offered":     {withEffort, "max"},
		"option not advertised": {withoutEffort, "high"},
	} {
		agent, err := start(tc.catalog, tc.effort)
		if err != nil {
			t.Fatalf("%s: err = %v, want the optional setting skipped", name, err)
		}
		if value, ok := sent(agent); ok {
			t.Fatalf("%s: effortLevel = %q reached the agent", name, value)
		}
	}
}
