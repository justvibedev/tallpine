package sessionmanager

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"strings"
	"testing"

	"tallpine.eu/tallpine/backend/internal/agentpolicy"
	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
)

func TestEffectiveHarnessAndAgentConfig(t *testing.T) {
	t.Parallel()

	cfg := domain.ProjectConfig{
		AgentConfig:  domain.AgentConfig{Model: "base", Effort: "medium", Mode: "low", Permissions: domain.PermissionModeAuto},
		Worker:       domain.RoleOverride{Harness: domain.HarnessCodex, AgentConfig: domain.AgentConfig{Model: "worker", Effort: "high", Mode: "high"}},
		Orchestrator: domain.RoleOverride{Harness: domain.HarnessClaudeCode},
	}

	// Explicit harness always wins.
	if h := effectiveHarness(domain.AgentHarness("aider"), domain.KindWorker, cfg); h != domain.AgentHarness("aider") {
		t.Fatalf("explicit harness = %q, want aider", h)
	}
	// Empty harness falls back to the role override per kind.
	if h := effectiveHarness("", domain.KindWorker, cfg); h != domain.HarnessCodex {
		t.Fatalf("worker harness = %q, want codex", h)
	}
	if h := effectiveHarness("", domain.KindOrchestrator, cfg); h != domain.HarnessClaudeCode {
		t.Fatalf("orchestrator harness = %q, want claude-code", h)
	}

	// Role override merges over the base agent config (set fields win; unset keep base).
	got := effectiveAgentConfig(domain.HarnessCodex, domain.KindWorker, cfg)
	if got.Model != "worker" || got.Effort != "high" || got.Mode != "high" || got.Permissions != domain.PermissionModeAuto {
		t.Fatalf("merged worker config = %#v, want model=worker mode=high permissions=auto", got)
	}
	// Orchestrator has no agent-config override, so the base config is used as-is.
	if got := effectiveAgentConfig(domain.HarnessClaudeCode, domain.KindOrchestrator, cfg); got.Model != "base" {
		t.Fatalf("orchestrator config = %#v, want base", got)
	}
	// A role pinned to a harness this build no longer ships also drops the
	// project-level model/effort/mode that were tuned for it, so the fallback
	// harness is not launched with e.g. an opencode model id. Permissions stay.
	removed := domain.ProjectConfig{
		AgentConfig: domain.AgentConfig{Model: "opencode/model", Effort: "high", Mode: "low", Permissions: domain.PermissionModeAuto},
		Worker:      domain.RoleOverride{Harness: "opencode", AgentConfig: domain.AgentConfig{Model: "worker"}},
	}
	if got := effectiveAgentConfig(domain.FallbackHarness, domain.KindWorker, removed); got.Model != "" || got.Effort != "" || got.Mode != "" || got.Permissions != domain.PermissionModeAuto {
		t.Fatalf("removed-harness worker config = %#v, want model/effort/mode dropped and permissions kept", got)
	}
	// A launch harness that differs from the role's configured harness drops the
	// role's model/mode — they were tuned for the other agent — but keeps the
	// harness-neutral permissions.
	if got := effectiveAgentConfig(domain.AgentHarness("aider"), domain.KindWorker, cfg); got.Model != "" || got.Mode != "" || got.Permissions != domain.PermissionModeAuto {
		t.Fatalf("mismatched-harness worker config = %#v, want model/mode dropped, permissions=auto", got)
	}
	// A role override with no harness pinned is deliberately treated as
	// "applies to any harness", so its model/mode are inherited whichever
	// harness the session launches with. This is a behavior decision, not a
	// side effect: assert it across two unrelated harnesses so it cannot
	// silently flip back to the old drop-on-every-switch behavior.
	unpinned := domain.ProjectConfig{
		AgentConfig: domain.AgentConfig{Model: "base", Mode: "low"},
		Worker:      domain.RoleOverride{AgentConfig: domain.AgentConfig{Model: "worker", Mode: "high"}},
	}
	for _, harness := range []domain.AgentHarness{domain.AgentHarness("aider"), domain.HarnessCodex} {
		got := effectiveAgentConfig(harness, domain.KindWorker, unpinned)
		if got.Model != "worker" || got.Mode != "high" {
			t.Fatalf("unpinned worker config for %q = %#v, want model=worker mode=high", harness, got)
		}
	}
}

func TestResolveChatAgentConfigValidatesAndResetsDependentTuning(t *testing.T) {
	t.Parallel()

	m := &Manager{modelCatalog: tuningCatalog{catalog: ports.AgentModelCatalog{Models: []ports.AgentModelInfo{
		{ID: "old", Efforts: []string{"high"}},
		{ID: "new", Efforts: []string{"low"}},
	}}}}
	project := domain.ProjectConfig{Worker: domain.RoleOverride{AgentConfig: domain.AgentConfig{Model: "old", Effort: "high"}}}
	resolved, err := m.resolveAgentConfig(context.Background(), agentpolicy.Decision{}, ports.SpawnConfig{
		ProjectID: "p", Kind: domain.KindWorker, Harness: domain.HarnessCodex,
		AgentConfig: ports.AgentConfig{Model: "new"},
	}, project)
	if err != nil {
		t.Fatal(err)
	}
	if resolved.Model != "new" || resolved.Effort != "" {
		t.Fatalf("resolved = %#v, want new model with provider defaults", resolved)
	}
	resolved, err = m.resolveAgentConfig(context.Background(), agentpolicy.Decision{}, ports.SpawnConfig{
		ProjectID: "p", Kind: domain.KindWorker, Harness: domain.HarnessCodex,
		AgentConfig: ports.AgentConfig{Model: "old"}, EffortOverride: true,
	}, project)
	if err != nil || resolved.Effort != "" {
		t.Fatalf("explicit provider defaults did not clear role tuning: %#v, %v", resolved, err)
	}

	_, err = m.resolveAgentConfig(context.Background(), agentpolicy.Decision{}, ports.SpawnConfig{
		ProjectID: "p", Kind: domain.KindWorker, Harness: domain.HarnessCodex,
		AgentConfig: ports.AgentConfig{Model: "new", Effort: "high"},
	}, project)
	if !errors.Is(err, ports.ErrUnsupportedEffort) {
		t.Fatalf("error = %v, want ErrUnsupportedEffort", err)
	}

	resolved, err = m.resolveAgentConfig(context.Background(), agentpolicy.Decision{}, ports.SpawnConfig{
		ProjectID: "p", Kind: domain.KindWorker, Harness: domain.HarnessCodex,
		AgentConfig: ports.AgentConfig{Model: "custom"},
	}, project)
	if err != nil || resolved.Model != "custom" || resolved.Effort != "" {
		t.Fatalf("custom model with provider defaults = %#v, %v", resolved, err)
	}

	m.modelCatalog = tuningCatalog{err: errors.New("discovery failed")}
	resolved, err = m.resolveAgentConfig(context.Background(), agentpolicy.Decision{}, ports.SpawnConfig{
		ProjectID: "p", Kind: domain.KindWorker, Harness: domain.HarnessCodex,
		AgentConfig: ports.AgentConfig{Model: "new"},
	}, domain.ProjectConfig{})
	if err != nil || resolved.Model != "new" {
		t.Fatalf("provider defaults should survive discovery failure: %#v, %v", resolved, err)
	}
	_, err = m.resolveAgentConfig(context.Background(), agentpolicy.Decision{}, ports.SpawnConfig{
		ProjectID: "p", Kind: domain.KindWorker, Harness: domain.HarnessCodex,
		AgentConfig: ports.AgentConfig{Model: "new", Effort: "high"},
	}, domain.ProjectConfig{})
	if !errors.Is(err, ports.ErrModelCapabilitiesUnavailable) {
		t.Fatalf("error = %v, want ErrModelCapabilitiesUnavailable", err)
	}
}

func TestResolveAgentConfigValidatesAgainstSavedCatalogFirst(t *testing.T) {
	t.Parallel()

	spawn := ports.SpawnConfig{
		ProjectID: "p", Kind: domain.KindWorker, Harness: domain.HarnessClaudeCode,
		AgentConfig: ports.AgentConfig{Model: "sonnet", Effort: "high"}, EffortOverride: true,
	}
	var refreshes []bool
	m := &Manager{modelCatalog: refreshRecordingCatalog{refreshes: &refreshes, saved: ports.AgentModelCatalog{Models: []ports.AgentModelInfo{
		{ID: "sonnet", Efforts: []string{"high"}},
	}}}}
	if _, err := m.resolveAgentConfig(context.Background(), agentpolicy.Decision{}, spawn, domain.ProjectConfig{}); err != nil {
		t.Fatal(err)
	}
	if len(refreshes) != 1 || refreshes[0] {
		t.Fatalf("catalog reads = %v, want one saved read and no rediscovery", refreshes)
	}

	// A model the saved catalog does not list yet is checked against a live
	// rediscovery before the launch is rejected.
	refreshes = nil
	m = &Manager{modelCatalog: refreshRecordingCatalog{refreshes: &refreshes,
		saved: ports.AgentModelCatalog{Models: []ports.AgentModelInfo{{ID: "opus", Efforts: []string{"high"}}}},
		fresh: ports.AgentModelCatalog{Models: []ports.AgentModelInfo{{ID: "sonnet", Efforts: []string{"high"}}}},
	}}
	resolved, err := m.resolveAgentConfig(context.Background(), agentpolicy.Decision{}, spawn, domain.ProjectConfig{})
	if err != nil {
		t.Fatal(err)
	}
	if resolved.Effort != "high" || len(refreshes) != 2 || refreshes[0] || !refreshes[1] {
		t.Fatalf("resolved=%#v reads=%v, want a saved read then a rediscovery", resolved, refreshes)
	}
}

func TestResolveAgentConfigRediscoversUnusableSavedCatalog(t *testing.T) {
	t.Parallel()

	for _, state := range []string{"queued", "refreshing", "error"} {
		t.Run(state, func(t *testing.T) {
			var refreshes []bool
			m := &Manager{modelCatalog: refreshRecordingCatalog{refreshes: &refreshes,
				saved: ports.AgentModelCatalog{RefreshState: state, Models: []ports.AgentModelInfo{{ID: "sonnet"}}},
				fresh: ports.AgentModelCatalog{Models: []ports.AgentModelInfo{{ID: "bedrock-sonnet"}}},
			}}
			_, err := m.resolveAgentConfig(context.Background(), agentpolicy.Decision{}, ports.SpawnConfig{
				Harness: domain.HarnessClaudeCode, AgentConfig: ports.AgentConfig{Model: "sonnet"},
			}, domain.ProjectConfig{})
			if !errors.Is(err, ErrUnsupportedModel) {
				t.Fatalf("error = %v, want provider catalog to reject old model", err)
			}
			if len(refreshes) != 2 || refreshes[0] || !refreshes[1] {
				t.Fatalf("catalog reads = %v, want saved then fresh", refreshes)
			}
		})
	}
	for _, model := range []string{"sonnet", ""} {
		t.Run("new effort/model="+model, func(t *testing.T) {
			var refreshes []bool
			m := &Manager{modelCatalog: refreshRecordingCatalog{refreshes: &refreshes,
				saved: ports.AgentModelCatalog{Models: []ports.AgentModelInfo{{ID: "sonnet", IsDefault: true, Efforts: []string{"high"}}}},
				fresh: ports.AgentModelCatalog{Models: []ports.AgentModelInfo{{ID: "sonnet", IsDefault: true, Efforts: []string{"high", "max"}}}},
			}}
			resolved, err := m.resolveAgentConfig(context.Background(), agentpolicy.Decision{}, ports.SpawnConfig{
				Harness: domain.HarnessClaudeCode, AgentConfig: ports.AgentConfig{Model: model, Effort: "max"}, EffortOverride: true,
			}, domain.ProjectConfig{})
			if err != nil || resolved.Effort != "max" {
				t.Fatalf("new effort = %#v, %v", resolved, err)
			}
			if len(refreshes) != 2 || refreshes[0] || !refreshes[1] {
				t.Fatalf("catalog reads = %v, want saved then fresh", refreshes)
			}
		})
	}
}

func TestResolveChatAgentConfigValidatesClaudeEffort(t *testing.T) {
	t.Parallel()

	catalogCalls := 0
	m := &Manager{modelCatalog: tuningCatalog{calls: &catalogCalls, catalog: ports.AgentModelCatalog{Models: []ports.AgentModelInfo{
		{ID: "sonnet", IsDefault: true, Efforts: []string{"high"}},
	}}}}
	resolved, err := m.resolveAgentConfig(context.Background(), agentpolicy.Decision{}, ports.SpawnConfig{
		ProjectID: "p", Kind: domain.KindWorker, Harness: domain.HarnessClaudeCode,
		AgentConfig: ports.AgentConfig{Model: "sonnet", Effort: "high"}, EffortOverride: true,
	}, domain.ProjectConfig{})
	if err != nil {
		t.Fatal(err)
	}
	if resolved.Effort != "high" {
		t.Fatalf("Claude Code effort = %q, want high", resolved.Effort)
	}
	if catalogCalls != 1 {
		t.Fatalf("Claude Code model catalog calls = %d, want 1", catalogCalls)
	}

	resolved, err = m.resolveAgentConfig(context.Background(), agentpolicy.Decision{}, ports.SpawnConfig{
		ProjectID: "p", Kind: domain.KindWorker, Harness: domain.HarnessClaudeCode,
		AgentConfig: ports.AgentConfig{Model: "sonnet"}, EffortOverride: true,
	}, domain.ProjectConfig{Worker: domain.RoleOverride{AgentConfig: domain.AgentConfig{Effort: "high"}}})
	if err != nil || resolved.Effort != "" {
		t.Fatalf("explicit Claude provider default did not clear role tuning: %#v, %v", resolved, err)
	}
	if catalogCalls != 2 {
		t.Fatalf("provider default did not validate the selected model: %d catalog calls", catalogCalls)
	}
}

func TestResolveClaudeTUIAgentConfigRejectsUnsupportedEffort(t *testing.T) {
	t.Parallel()

	m := &Manager{modelCatalog: tuningCatalog{catalog: ports.AgentModelCatalog{Models: []ports.AgentModelInfo{
		{ID: "sonnet", IsDefault: true, Efforts: []string{"low", "high"}},
	}}}}

	_, err := m.resolveAgentConfig(context.Background(), agentpolicy.Decision{}, ports.SpawnConfig{
		ProjectID: "p", Kind: domain.KindWorker, Harness: domain.HarnessClaudeCode,
		RequestedMode:  domain.SessionModeTUI,
		AgentConfig:    ports.AgentConfig{Model: "sonnet", Effort: "max"},
		EffortOverride: true,
	}, domain.ProjectConfig{})
	if !errors.Is(err, ports.ErrUnsupportedEffort) {
		t.Fatalf("error = %v, want ErrUnsupportedEffort", err)
	}
}

func TestResolveAgentConfigDeepSeekEffort(t *testing.T) {
	t.Parallel()

	m := &Manager{}
	resolve := func(effort string) (ports.AgentConfig, error) {
		return m.resolveAgentConfig(context.Background(), agentpolicy.Decision{}, ports.SpawnConfig{
			ProjectID: "p", Kind: domain.KindWorker, Harness: domain.HarnessDeepSeek,
			AgentConfig: ports.AgentConfig{Effort: effort}, EffortOverride: true,
		}, domain.ProjectConfig{})
	}
	got, err := resolve("high")
	if err != nil || got.Effort != "high" {
		t.Fatalf("high = %q, %v; want accepted", got.Effort, err)
	}
	if _, err := resolve("bogus"); !errors.Is(err, ports.ErrUnsupportedEffort) {
		t.Fatalf("bogus error = %v, want ErrUnsupportedEffort", err)
	}
	for _, v := range []string{"medium", "xhigh", "none", "minimal"} {
		if got, err := resolve(v); err != nil || got.Effort != v {
			t.Fatalf("%s = %q, %v; want accepted", v, got.Effort, err)
		}
	}
	for _, v := range []string{"medium", "xhigh", "bogus"} {
		got, err := m.resolveAgentConfig(context.Background(), agentpolicy.Decision{}, ports.SpawnConfig{
			ProjectID: "p", Kind: domain.KindWorker, Harness: domain.HarnessDeepSeek,
			AgentConfig: ports.AgentConfig{Effort: v},
		}, domain.ProjectConfig{})
		if err != nil {
			t.Fatalf("inherited %s failed the spawn: %v", v, err)
		}
		if v == "bogus" && got.Effort != "" {
			t.Fatalf("inherited bogus effort = %q, want cleared", got.Effort)
		}
	}
}

func TestResolveAgentConfigRejectsExplicitEffortForUnsupportedHarness(t *testing.T) {
	t.Parallel()

	m := &Manager{}
	harness := domain.AgentHarness("other")
	// A flagged explicit effort override must fail loudly instead of being
	// silently discarded: the caller asked for something the harness cannot honor.
	_, err := m.resolveAgentConfig(context.Background(), agentpolicy.Decision{}, ports.SpawnConfig{
		ProjectID: "p", Kind: domain.KindWorker, Harness: harness,
		AgentConfig: ports.AgentConfig{Effort: "high"}, EffortOverride: true,
	}, domain.ProjectConfig{})
	if !errors.Is(err, ports.ErrUnsupportedEffort) || !strings.Contains(err.Error(), "only supported for codex, claude-code, deepseek-harness and kiro") {
		t.Fatalf("override error = %v, want ErrUnsupportedEffort with support hint", err)
	}
	// Unflagged request-carried effort still clears silently.
	resolved, err := m.resolveAgentConfig(context.Background(), agentpolicy.Decision{}, ports.SpawnConfig{
		ProjectID: "p", Kind: domain.KindWorker, Harness: harness,
		AgentConfig: ports.AgentConfig{Effort: "high"},
	}, domain.ProjectConfig{})
	if err != nil || resolved.Effort != "" {
		t.Fatalf("unflagged = %q, %v; want silent clear", resolved.Effort, err)
	}
}

func TestResolveClaudeModelWithoutEffortStillRequiresCatalog(t *testing.T) {
	t.Parallel()

	m := &Manager{modelCatalog: tuningCatalog{err: errors.New("gateway does not list models")}}

	_, err := m.resolveAgentConfig(context.Background(), agentpolicy.Decision{}, ports.SpawnConfig{
		ProjectID: "p", Kind: domain.KindWorker, Harness: domain.HarnessClaudeCode,
		AgentConfig: ports.AgentConfig{Model: "provider/model-vNext"},
	}, domain.ProjectConfig{Worker: domain.RoleOverride{AgentConfig: domain.AgentConfig{
		Model: "sonnet", Effort: "high",
	}}})
	if !errors.Is(err, ports.ErrModelCapabilitiesUnavailable) {
		t.Fatalf("error = %v, want ErrModelCapabilitiesUnavailable", err)
	}
}

func TestResolveClaudeModelWithoutEffortRejectsUnknownAndAcceptsCoveredStaleCatalog(t *testing.T) {
	t.Parallel()

	cfg := ports.SpawnConfig{
		ProjectID: "p", Kind: domain.KindWorker, Harness: domain.HarnessClaudeCode,
		RequestedMode: domain.SessionModeTUI, AgentConfig: ports.AgentConfig{Model: "provider/old"},
	}
	m := &Manager{modelCatalog: tuningCatalog{catalog: ports.AgentModelCatalog{
		CustomModelEntry: ports.CustomModelEntryDirect,
		Models:           []ports.AgentModelInfo{{ID: "provider/current"}},
	}}}
	if _, err := m.resolveAgentConfig(context.Background(), agentpolicy.Decision{}, cfg, domain.ProjectConfig{}); !errors.Is(err, ErrUnsupportedModel) {
		t.Fatalf("unknown model error = %v, want ErrUnsupportedModel", err)
	}

	var refreshes []bool
	m.modelCatalog = refreshRecordingCatalog{refreshes: &refreshes, saved: ports.AgentModelCatalog{
		CustomModelEntry: ports.CustomModelEntryDirect,
		Models:           []ports.AgentModelInfo{{ID: "provider/old", Efforts: []string{"high"}}},
		Stale:            true,
		RefreshState:     "error",
	}, fresh: ports.AgentModelCatalog{}}
	got, err := m.resolveAgentConfig(context.Background(), agentpolicy.Decision{}, cfg, domain.ProjectConfig{})
	if err != nil || got.Model != "provider/old" {
		t.Fatalf("stale catalog resolution = %+v, %v; want covered saved model", got, err)
	}
	if !reflect.DeepEqual(refreshes, []bool{false}) {
		t.Fatalf("refreshes = %v, want only the saved catalog read", refreshes)
	}
}

func TestResolveClaudeModelMissingFromStaleRefreshedCatalogIsUnavailable(t *testing.T) {
	t.Parallel()

	cfg := ports.SpawnConfig{
		ProjectID: "p", Kind: domain.KindWorker, Harness: domain.HarnessClaudeCode,
		RequestedMode: domain.SessionModeTUI, AgentConfig: ports.AgentConfig{Model: "provider/new"},
	}
	stale := ports.AgentModelCatalog{
		CustomModelEntry: ports.CustomModelEntryDirect,
		Models:           []ports.AgentModelInfo{{ID: "provider/old"}},
		Stale:            true, RefreshState: "error",
	}
	var refreshes []bool
	m := &Manager{modelCatalog: refreshRecordingCatalog{refreshes: &refreshes, saved: stale, fresh: stale}}
	_, err := m.resolveAgentConfig(context.Background(), agentpolicy.Decision{}, cfg, domain.ProjectConfig{})
	if !errors.Is(err, ports.ErrModelCapabilitiesUnavailable) || errors.Is(err, ErrUnsupportedModel) {
		t.Fatalf("error = %v, want ErrModelCapabilitiesUnavailable only", err)
	}
}

func TestResolveCodexTUIAgentConfigFallsBackWhenCatalogCannotValidate(t *testing.T) {
	t.Parallel()

	cfg := ports.SpawnConfig{ProjectID: "p", Kind: domain.KindWorker, Harness: domain.HarnessCodex,
		AgentConfig: domain.AgentConfig{Model: "gpt-custom", Effort: "xhigh"}}
	unvalidated := domain.AgentConfig{Model: "gpt-custom", Effort: "xhigh"}
	for name, catalog := range map[string]tuningCatalog{
		"lookup failed":   {err: errors.New("not logged in")},
		"stale":           {catalog: ports.AgentModelCatalog{Stale: true, Models: []ports.AgentModelInfo{{ID: "gpt-custom", Efforts: []string{"xhigh"}}}}},
		"custom model":    {catalog: ports.AgentModelCatalog{Models: []ports.AgentModelInfo{{ID: "gpt-5", Efforts: []string{"low"}}}}},
		"unlisted effort": {catalog: ports.AgentModelCatalog{Models: []ports.AgentModelInfo{{ID: "gpt-custom", Efforts: []string{"low"}}}}},
	} {
		t.Run(name, func(t *testing.T) {
			m := &Manager{modelCatalog: catalog, logger: slog.New(slog.DiscardHandler)}
			got, err := m.resolveTUIAgentConfig(context.Background(), agentpolicy.Decision{}, cfg, domain.ProjectConfig{}, unvalidated)
			if err != nil || got != unvalidated {
				t.Fatalf("got %+v, %v; want unvalidated launch", got, err)
			}
		})
	}
}

func TestResolveClaudeTUIAgentConfigStillRequiresCatalog(t *testing.T) {
	t.Parallel()

	m := &Manager{modelCatalog: tuningCatalog{err: errors.New("not logged in")}, logger: slog.New(slog.DiscardHandler)}
	cfg := ports.SpawnConfig{ProjectID: "p", Kind: domain.KindWorker, Harness: domain.HarnessClaudeCode,
		AgentConfig: domain.AgentConfig{Model: "opus", Effort: "high"}}
	if _, err := m.resolveTUIAgentConfig(context.Background(), agentpolicy.Decision{}, cfg, domain.ProjectConfig{}, cfg.AgentConfig); !errors.Is(err, ports.ErrModelCapabilitiesUnavailable) {
		t.Fatalf("err = %v, want ErrModelCapabilitiesUnavailable", err)
	}
}

func TestResolveCodexTUIAgentConfigFallsBackWhenCatalogLookupTimesOut(t *testing.T) {
	t.Parallel()

	cfg := ports.SpawnConfig{ProjectID: "p", Kind: domain.KindWorker, Harness: domain.HarnessCodex,
		AgentConfig: domain.AgentConfig{Model: "gpt-custom", Effort: "xhigh"}}
	m := &Manager{modelCatalog: tuningCatalog{err: fmt.Errorf("codex model/list: %w", context.DeadlineExceeded)}, logger: slog.New(slog.DiscardHandler)}
	got, err := m.resolveTUIAgentConfig(context.Background(), agentpolicy.Decision{}, cfg, domain.ProjectConfig{}, cfg.AgentConfig)
	if err != nil || got != cfg.AgentConfig {
		t.Fatalf("got %+v, %v; want unvalidated launch", got, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	m.modelCatalog = tuningCatalog{err: context.Canceled}
	if _, err := m.resolveTUIAgentConfig(ctx, agentpolicy.Decision{}, cfg, domain.ProjectConfig{}, cfg.AgentConfig); err == nil {
		t.Fatal("cancelled spawn launched")
	}
}

// A configured family alias has no capabilities of its own; it must accept
// exactly the efforts of the family's newest concrete model.
func TestResolveClaudeFamilyAliasUsesNewestModelEfforts(t *testing.T) {
	t.Parallel()

	models := []ports.AgentModelInfo{
		{ID: "opus", Label: "Opus", IsDefault: true},
		{ID: "sonnet", Label: "Sonnet"},
		{ID: "haiku", Label: "Haiku"},
		{ID: "fable", Label: "Fable"},
		{ID: "claude-opus-4-1", Label: "Claude Opus 4.1", Efforts: []string{"low", "medium"}},
		{ID: "claude-opus-5-5", Label: "Claude Opus 5.5", Efforts: []string{"low", "medium", "high", "xhigh", "max"}},
		{ID: "claude-sonnet-5-5", Label: "Claude Sonnet 5.5", Efforts: []string{"low", "medium", "high"}},
		{ID: "claude-haiku-4-5-20251001", Label: "Claude Haiku 4.5", Efforts: []string{"low"}},
		{ID: "claude-fable-5-1", Label: "Claude Fable 5.1", Efforts: []string{"medium", "high", "max"}},
	}
	m := &Manager{modelCatalog: tuningCatalog{catalog: ports.AgentModelCatalog{Models: models}}}
	all := []string{"low", "medium", "high", "xhigh", "max"}
	cases := map[string][]string{
		"opus":             {"low", "medium", "high", "xhigh", "max"},
		"opus[1m]":         nil,
		"sonnet":           {"low", "medium", "high"},
		"haiku":            {"low"},
		"fable":            {"medium", "high", "max"},
		"claude-opus-5-5":  {"low", "medium", "high", "xhigh", "max"},
		"claude-opus-4-1":  {"low", "medium"},
		"claude-fable-5-1": {"medium", "high", "max"},
	}
	for model, allowed := range cases {
		for _, effort := range all {
			_, err := m.resolveAgentConfig(context.Background(), agentpolicy.Decision{}, ports.SpawnConfig{
				ProjectID: "p", Kind: domain.KindWorker, Harness: domain.HarnessClaudeCode,
				AgentConfig:    ports.AgentConfig{Model: model, Effort: effort},
				EffortOverride: true,
			}, domain.ProjectConfig{})
			want := containsString(allowed, effort)
			if model == "opus[1m]" {
				continue // not in catalog: rejected before effort is checked
			}
			if want && err != nil {
				t.Errorf("model %q effort %q: unexpected error %v", model, effort, err)
			}
			if !want && !errors.Is(err, ports.ErrUnsupportedEffort) {
				t.Errorf("model %q effort %q: error = %v, want ErrUnsupportedEffort", model, effort, err)
			}
		}
	}
}

func TestResolveClaudeFamilyAliasesAcceptedWhenCatalogListsConcreteModels(t *testing.T) {
	t.Parallel()

	efforts := []string{"low", "high"}
	m := &Manager{modelCatalog: tuningCatalog{catalog: ports.AgentModelCatalog{
		Models: []ports.AgentModelInfo{
			{ID: "claude-fable-5-1", Label: "Fable 5.1", Efforts: efforts},
			{ID: "claude-opus-5-5", Label: "Opus 5.5", Efforts: efforts},
			{ID: "claude-sonnet-5-5", Label: "Sonnet 5.5", Efforts: efforts},
			{ID: "claude-haiku-5-5", Label: "Haiku 5.5", Efforts: efforts},
		},
	}}}
	for _, alias := range domain.ClaudeFamilyAliases {
		resolved, err := m.resolveAgentConfig(context.Background(), agentpolicy.Decision{}, ports.SpawnConfig{
			ProjectID: "p", Kind: domain.KindWorker, Harness: domain.HarnessClaudeCode,
			AgentConfig: ports.AgentConfig{Model: alias},
		}, domain.ProjectConfig{})
		if err != nil {
			t.Fatalf("alias %q error = %v", alias, err)
		}
		if resolved.Model != alias {
			t.Fatalf("alias %q resolved to %q", alias, resolved.Model)
		}
	}
}

func TestResolveClaudeFamilyAliasesAcceptedWhenFamilyModelsHaveNoEfforts(t *testing.T) {
	t.Parallel()

	m := &Manager{modelCatalog: tuningCatalog{catalog: ports.AgentModelCatalog{
		Models: []ports.AgentModelInfo{
			{ID: "claude-fable-5-1", Label: "Fable 5.1"},
			{ID: "claude-opus-5-5", Label: "Opus 5.5"},
			{ID: "claude-sonnet-5-5", Label: "Sonnet 5.5"},
			{ID: "claude-haiku-5-5", Label: "Haiku 5.5"},
		},
	}}}
	aliases := append(append([]string{}, domain.ClaudeFamilyAliases...), "sonnet[1m]")
	for _, alias := range aliases {
		resolved, err := m.resolveAgentConfig(context.Background(), agentpolicy.Decision{}, ports.SpawnConfig{
			ProjectID: "p", Kind: domain.KindWorker, Harness: domain.HarnessClaudeCode,
			AgentConfig: ports.AgentConfig{Model: alias},
		}, domain.ProjectConfig{})
		if err != nil {
			t.Fatalf("alias %q error = %v", alias, err)
		}
		if resolved.Model != alias {
			t.Fatalf("alias %q resolved to %q", alias, resolved.Model)
		}
	}
}
