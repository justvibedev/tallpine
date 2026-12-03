package agent

import (
	"context"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/ports"
)

func TestPrefetchModelCatalogsRefreshesAllHarnessesWithBoundedConcurrency(t *testing.T) {
	old := time.Now().Add(-24 * time.Hour)
	cache := &fakeModelCache{records: map[string]ports.CachedAgentModelCatalog{
		"claude-code\x00": cachedModelRecord(t, "claude-code", "", old, false),
		"muse\x00":        cachedModelRecord(t, "muse", "", old, false),
		"codex\x00":       cachedModelRecord(t, "codex", "", old, false),
	}}
	discoverer := &fakeModelDiscoverer{delay: 10 * time.Millisecond, catalog: ports.AgentModelCatalog{
		SelectionMode: ports.ModelSelectionCatalog, Models: []ports.AgentModelInfo{{ID: "fresh-model"}}, Source: "cli",
	}}
	svc := newService([]ports.HarnessAgent{
		harnessAgent("claude-code", "Claude Code", nil),
		harnessAgent("muse", "Muse", nil),
		harnessAgent("codex", "Codex", nil),
	}, cache, discoverer)

	svc.prefetchModelCatalogs(context.Background(), false)
	if got := discoverer.discoverCalls.Load(); got != 3 {
		t.Fatalf("discovery calls = %d, want Claude, Muse and Codex refreshed", got)
	}
	if got := discoverer.maxActive.Load(); got > 2 {
		t.Fatalf("concurrent discoveries = %d, want at most two", got)
	}
}

func TestPrefetchModelCatalogsSuppressesRecentSuccessfulValidation(t *testing.T) {
	recent := time.Now()
	record := cachedModelRecord(t, "claude-code", "", recent, false)
	record.LastSuccessAt = recent
	record.RefreshState = "idle"
	cache := &fakeModelCache{records: map[string]ports.CachedAgentModelCatalog{
		"claude-code\x00": record,
	}}
	discoverer := &fakeModelDiscoverer{catalog: ports.AgentModelCatalog{
		SelectionMode: ports.ModelSelectionCatalog, Models: []ports.AgentModelInfo{{ID: "fresh-model"}}, Source: "cli",
	}}
	svc := newService([]ports.HarnessAgent{harnessAgent("claude-code", "Claude Code", nil)}, cache, discoverer)

	svc.prefetchModelCatalogs(context.Background(), false)
	if got := discoverer.discoverCalls.Load(); got != 0 {
		t.Fatalf("discovery calls = %d, want recent global catalog preserved", got)
	}
}

func TestWarmModelCatalogsStartsAsynchronously(t *testing.T) {
	old := time.Now().Add(-time.Hour)
	cache := &fakeModelCache{records: map[string]ports.CachedAgentModelCatalog{
		"muse\x00": cachedModelRecord(t, "muse", "", old, false),
	}}
	discoverer := &fakeModelDiscoverer{delay: 100 * time.Millisecond, catalog: ports.AgentModelCatalog{
		SelectionMode: ports.ModelSelectionCatalog, Models: []ports.AgentModelInfo{{ID: "fresh-model"}}, Source: "cli",
	}}
	svc := newService([]ports.HarnessAgent{harnessAgent("muse", "Muse", nil)}, cache, discoverer)

	started := time.Now()
	svc.WarmModelCatalogs(context.Background())
	if elapsed := time.Since(started); elapsed > 50*time.Millisecond {
		t.Fatalf("WarmModelCatalogs blocked for %s", elapsed)
	}
	deadline := time.Now().Add(time.Second)
	for discoverer.discoverCalls.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if discoverer.discoverCalls.Load() == 0 {
		t.Fatal("background warm did not start")
	}
	for discoverer.active.Load() != 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if discoverer.active.Load() != 0 {
		t.Fatal("background warm did not finish")
	}
}

func TestModelCatalogServesPersistedModelsDuringBlockedRefresh(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cache := &fakeModelCache{records: map[string]ports.CachedAgentModelCatalog{
		"fx\x00": cachedModelRecord(t, "fx", "", time.Now(), false),
	}}
	discoverer := &blockingSubsequentModelDiscoverer{
		fakeModelDiscoverer: successfulModelDiscoverer(),
		started:             make(chan struct{}), release: make(chan struct{}),
	}
	// The persisted catalog came from an earlier daemon process.
	discoverer.discoverCalls.Store(1)
	svc := newService([]ports.HarnessAgent{harnessAgent("fx", "FX", nil)}, cache, discoverer)
	svc.ctx = ctx
	svc.sessions = forbiddenCatalogSessionLookup{}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = svc.ModelCatalog(ctx, "fx", "", true)
	}()
	defer func() { close(discoverer.release); <-done }()
	select {
	case <-discoverer.started:
	case <-time.After(5 * time.Second):
		t.Fatal("refresh did not start")
	}
	readCtx, stopRead := context.WithTimeout(ctx, time.Second)
	defer stopRead()
	got, err := svc.ModelCatalog(readCtx, "fx", "", false)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Models) != 1 || got.Models[0].ID != "cached-model" {
		t.Fatalf("catalog = %#v, want persisted models before refresh completes", got)
	}
}

func TestSettingsAndTaskModelsSharePersistentCatalog(t *testing.T) {
	for _, agentID := range []string{"fx", "opencode", "qwen"} {
		t.Run(agentID, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			cache := &fakeModelCache{}
			discoverer := successfulModelDiscoverer()
			svc := newService([]ports.HarnessAgent{harnessAgent(agentID, agentID, nil)}, cache, discoverer)
			svc.ctx = ctx
			if _, err := svc.Models(ctx, agentID, "", true); err != nil {
				t.Fatal(err)
			}
			// Settings must read the task catalog saved by a previous daemon,
			// even when no Settings-specific catalog has ever been discovered.
			restarted := newService(svc.agents, cache, discoverer)
			restarted.ctx = ctx
			restarted.sessions = forbiddenCatalogSessionLookup{}
			got, err := restarted.ModelCatalog(ctx, agentID, "", false)
			if err != nil {
				t.Fatal(err)
			}
			if len(got.Models) != 1 || got.Models[0].ID != "model-one" {
				t.Fatalf("Settings models = %#v", got.Models)
			}
			if calls := discoverer.discoverCalls.Load(); calls != 1 {
				t.Fatalf("discoveries = %d, want the persisted task catalog reused", calls)
			}
			discoverer.mu.Lock()
			discoverer.catalog.Models = []ports.AgentModelInfo{{ID: "refreshed-model"}}
			discoverer.mu.Unlock()
			if _, err := restarted.ModelCatalog(ctx, agentID, "", true); err != nil {
				t.Fatal(err)
			}
			got, err = svc.Models(ctx, agentID, "", false)
			if err != nil {
				t.Fatal(err)
			}
			if len(got.Models) != 1 || got.Models[0].ID != "refreshed-model" {
				t.Fatalf("task models after Settings refresh = %#v", got.Models)
			}
			if _, ok, _ := cache.GetAgentModelCatalog(ctx, agentID, "@browse:all"); ok {
				t.Fatal("Settings created a separate browsing catalog")
			}
		})
	}
}

func TestModelCatalogInputsChangedUsesTheFingerprintEnv(t *testing.T) {
	discoverer := &fakeModelDiscoverer{version: "v1"}
	var full, readOnly int
	svc := newService([]ports.HarnessAgent{
		harnessAgent("claude-code", "Claude Code", nil),
	}, &fakeModelCache{}, discoverer)
	svc.modelDiscoveryEnv = func(context.Context, string) (map[string]string, error) {
		full++
		return map[string]string{"K": "full"}, nil
	}
	svc.fingerprintEnv = func(context.Context, string) (map[string]string, error) {
		readOnly++
		return map[string]string{"K": "ro"}, nil
	}
	if svc.modelCatalogInputsChanged(context.Background(), "claude-code", "", "v1") {
		t.Fatal("fingerprint unchanged, want false")
	}
	if full != 0 || readOnly != 1 {
		t.Fatalf("full=%d readOnly=%d, want the read-only env only", full, readOnly)
	}
	if got := discoverer.lastFingerprintRequest.Load(); got == nil || got.Env["K"] != "ro" {
		t.Fatalf("fingerprint request = %+v, want read-only env", got)
	}
}
