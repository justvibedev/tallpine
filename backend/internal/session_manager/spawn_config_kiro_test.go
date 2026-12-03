package sessionmanager

import (
	"context"
	"errors"
	"strings"
	"testing"

	"tallpine.eu/tallpine/backend/internal/agentpolicy"
	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
)

// B869: `spawn --agent kiro --effort` and `review trigger --effort` failed with
// UNSUPPORTED_EFFORT. Kiro takes one level from a fixed set, so the request is
// checked against that set and never against the model catalog.
func TestResolveAgentConfigKiroEffort(t *testing.T) {
	t.Parallel()

	// A catalog that cannot answer proves Kiro effort never waits on one.
	m := &Manager{modelCatalog: tuningCatalog{err: errors.New("catalog unavailable")}}
	resolve := func(cfg ports.SpawnConfig, project domain.ProjectConfig) (ports.AgentConfig, error) {
		cfg.ProjectID, cfg.Kind, cfg.Harness = "p", domain.KindWorker, domain.HarnessKiro
		return m.resolveAgentConfig(context.Background(), agentpolicy.Decision{}, cfg, project)
	}
	for _, effort := range []string{"low", "medium", "high", "xhigh", "max"} {
		got, err := resolve(ports.SpawnConfig{
			AgentConfig: ports.AgentConfig{Model: "claude-sonnet-5.5", Effort: effort}, EffortOverride: true,
		}, domain.ProjectConfig{})
		if err != nil || got.Effort != effort {
			t.Fatalf("explicit %s = %q, %v; want accepted", effort, got.Effort, err)
		}
	}
	// An explicit level Kiro does not take still fails loudly, naming the set.
	_, err := resolve(ports.SpawnConfig{
		AgentConfig: ports.AgentConfig{Effort: "minimal"}, EffortOverride: true,
	}, domain.ProjectConfig{})
	if !errors.Is(err, ports.ErrUnsupportedEffort) || !strings.Contains(err.Error(), "low, medium, high, xhigh, max") {
		t.Fatalf("explicit minimal error = %v, want ErrUnsupportedEffort listing Kiro levels", err)
	}
	// A role default reaches the launch; one Kiro cannot take clears silently.
	role := func(effort string) domain.ProjectConfig {
		return domain.ProjectConfig{Worker: domain.RoleOverride{AgentConfig: domain.AgentConfig{Effort: effort}}}
	}
	if got, err := resolve(ports.SpawnConfig{}, role("high")); err != nil || got.Effort != "high" {
		t.Fatalf("inherited high = %q, %v; want kept", got.Effort, err)
	}
	if got, err := resolve(ports.SpawnConfig{}, role("minimal")); err != nil || got.Effort != "" {
		t.Fatalf("inherited minimal = %q, %v; want cleared", got.Effort, err)
	}
}
