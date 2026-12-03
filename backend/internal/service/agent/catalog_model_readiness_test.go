package agent

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/adapters/agent/modelcatalog"
	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
)

var testModelDiscoverer ports.AgentModelDiscoverer = modelcatalog.Discoverer{}

// A picker opened for an agent that has never been discovered must not wait on
// a slow CLI: it gets the capability fallback at once, marked refreshing, and
// the discovered catalog is persisted in the background for the next read.
// The saved catalog is listed without readiness; an update waits for the
// startup readiness pass before it discovers.
func TestModelUpdateWaitsForStartupReadiness(t *testing.T) {
	now := time.Now().UTC()
	record := cachedModelRecord(t, "codex", "", now, false)
	cache := &fakeModelCache{records: map[string]ports.CachedAgentModelCatalog{"codex\x00": record}}
	discoverer := successfulModelDiscoverer()
	svc := newService([]ports.HarnessAgent{harnessAgent("codex", "Codex", nil)}, cache, discoverer)
	svc.readinessWarm = make(chan struct{})

	saved, err := svc.Models(context.Background(), "codex", "", false)
	if err != nil {
		t.Fatal(err)
	}
	if len(saved.Models) != 1 || saved.Models[0].ID != "cached-model" {
		t.Fatalf("saved read = %#v, want the cached catalog before readiness", saved)
	}

	done := make(chan ports.AgentModelCatalog, 1)
	go func() {
		refreshed, _ := svc.revalidateModels(context.Background(), "codex", "")
		done <- refreshed
	}()
	time.Sleep(50 * time.Millisecond)
	if got := discoverer.discoverCalls.Load(); got != 0 {
		t.Fatalf("discoveries before readiness = %d, want 0", got)
	}
	close(svc.readinessWarm)
	select {
	case refreshed := <-done:
		if len(refreshed.Models) != 1 || refreshed.Models[0].ID != "model-one" {
			t.Fatalf("update after readiness = %#v, want the discovered catalog", refreshed)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("update did not run after readiness finished")
	}
}

// Readiness that lasts through the whole wait limit must not eat into the
// discovery's own timeout: discovery still gets its full budget afterwards.
func TestModelUpdateKeepsFullDiscoveryBudgetAfterReadinessWait(t *testing.T) {
	previousWait, previousTimeout := modelUpdateReadinessWait, modelCatalogLoadTimeout
	modelUpdateReadinessWait = 60 * time.Millisecond
	modelCatalogLoadTimeout = 100 * time.Millisecond
	t.Cleanup(func() { modelUpdateReadinessWait, modelCatalogLoadTimeout = previousWait, previousTimeout })
	discoverer := successfulModelDiscoverer()
	discoverer.delay = 80 * time.Millisecond
	svc := newService([]ports.HarnessAgent{harnessAgent("codex", "Codex", nil)}, &fakeModelCache{}, discoverer)
	svc.readinessWarm = make(chan struct{}) // never finishes

	got, err := svc.revalidateModels(context.Background(), "codex", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Models) != 1 || got.Models[0].ID != "model-one" {
		t.Fatalf("catalog = %#v, want discovery to finish after the readiness wait", got)
	}
}

func TestModelRefreshBypassesStartupReadiness(t *testing.T) {
	for _, joinBackground := range []bool{false, true} {
		t.Run(fmt.Sprintf("joinBackground=%t", joinBackground), func(t *testing.T) {
			discoverer := successfulModelDiscoverer()
			svc := newService([]ports.HarnessAgent{harnessAgent("codex", "Codex", nil)}, &fakeModelCache{}, discoverer)
			svc.readinessWarm = make(chan struct{}) // never finishes
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			if joinBackground {
				// The first cache read starts a coalesced background load, which
				// must be woken when spawn asks for an explicit rediscovery.
				first, err := svc.Models(ctx, "codex", "", false)
				if err != nil || first.RefreshState != "refreshing" {
					t.Fatalf("first read = %#v, %v", first, err)
				}
			}
			got, err := svc.Models(ctx, "codex", "", true)
			if err != nil || len(got.Models) != 1 || got.Models[0].ID != "model-one" {
				t.Fatalf("explicit refresh = %#v, %v", got, err)
			}
			if calls := discoverer.discoverCalls.Load(); calls != 1 {
				t.Fatalf("discoveries = %d, want one coalesced discovery", calls)
			}
		})
	}
}

func TestModelRefreshIgnoresExpiredNotInstalledReadiness(t *testing.T) {
	now := time.Now().UTC()
	agent := &mutableInstallAgent{}
	discoverer := successfulModelDiscoverer()
	item := harnessAgent("gemini", "Gemini", nil)
	item.Agent = agent
	svc := newService([]ports.HarnessAgent{item}, &fakeModelCache{}, discoverer)
	svc.readiness.now = func() time.Time { return now }
	if _, err := svc.readiness.EnsureInstallation(context.Background(), []string{"gemini"}, domain.AgentReadinessPurposeDisplay); err != nil {
		t.Fatal(err)
	}
	agent.installed.Store(true)
	now = now.Add(svc.readiness.displayTTL + time.Second)
	got, err := svc.Models(context.Background(), "gemini", "", true)
	if err != nil || len(got.Models) != 1 || got.Models[0].ID != "model-one" {
		t.Fatalf("refresh after external install = %#v, %v", got, err)
	}
	if discoverer.discoverCalls.Load() != 1 {
		t.Fatal("expired not-installed observation blocked discovery")
	}
}

func TestModelUpdateSkipsAgentReadinessFoundNotInstalled(t *testing.T) {
	now := time.Now().UTC()
	record := cachedModelRecord(t, "gemini", "", now, false)
	cache := &fakeModelCache{records: map[string]ports.CachedAgentModelCatalog{"gemini\x00": record}}
	discoverer := successfulModelDiscoverer()
	svc := newService([]ports.HarnessAgent{harnessAgent("gemini", "Gemini", ports.ErrAgentBinaryNotFound)}, cache, discoverer)
	if _, err := svc.readiness.EnsureInstallation(context.Background(), []string{"gemini"}, domain.AgentReadinessPurposeDisplay); err != nil {
		t.Fatal(err)
	}

	got, err := svc.Models(context.Background(), "gemini", "", true)
	if err != nil {
		t.Fatal(err)
	}
	if discoverer.discoverCalls.Load() != 0 {
		t.Fatal("discovered an agent readiness found not installed")
	}
	if len(got.Models) != 1 || got.Models[0].ID != "cached-model" {
		t.Fatalf("catalog = %#v, want the saved catalog kept", got)
	}
}

func TestFirstModelsReadDoesNotWaitForSlowDiscovery(t *testing.T) {
	previousWait := modelCatalogFirstLoadWait
	modelCatalogFirstLoadWait = 20 * time.Millisecond
	t.Cleanup(func() { modelCatalogFirstLoadWait = previousWait })
	cache := &fakeModelCache{}
	discoverer := successfulModelDiscoverer()
	discoverer.delay = 300 * time.Millisecond
	svc := newService([]ports.HarnessAgent{harnessAgent("opencode", "OpenCode", nil)}, cache, discoverer)

	start := time.Now()
	first, err := svc.Models(context.Background(), "opencode", "proj-1", false)
	if err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(start); elapsed >= discoverer.delay {
		t.Fatalf("first read took %s, want it not to wait for discovery", elapsed)
	}
	if first.RefreshState != "refreshing" || first.Source != "manual" {
		t.Fatalf("first read = %#v, want the refreshing fallback", first)
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if _, ok, _ := cache.GetAgentModelCatalog(context.Background(), "opencode", ""); ok {
			got, err := svc.Models(context.Background(), "opencode", "proj-1", false)
			if err != nil {
				t.Fatal(err)
			}
			if len(got.Models) != 1 || got.Models[0].ID != "model-one" {
				t.Fatalf("read after discovery = %#v, want the discovered catalog", got)
			}
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("background discovery never persisted the catalog")
}

func TestFirstModelsReadReturnsFastDiscoveryDirectly(t *testing.T) {
	svc := newService([]ports.HarnessAgent{harnessAgent("codex", "Codex", nil)}, &fakeModelCache{}, successfulModelDiscoverer())

	got, err := svc.Models(context.Background(), "codex", "", false)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Models) != 1 || got.Models[0].ID != "model-one" {
		t.Fatalf("first read = %#v, want the discovered catalog without a placeholder", got)
	}
}

func TestModelsDiscoversWithoutProjectContext(t *testing.T) {
	discoverer := &fakeModelDiscoverer{catalog: ports.AgentModelCatalog{
		SelectionMode: ports.ModelSelectionCatalog,
		Models:        []ports.AgentModelInfo{{ID: "device/model"}},
		Source:        "cli",
	}}
	svc := newService([]ports.HarnessAgent{
		harnessAgent("opencode", "OpenCode", nil),
	}, nil, discoverer)

	got, err := svc.Models(context.Background(), "opencode", "proj-1", true)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Models) != 1 || discoverer.lastRequest.WorkingDir != "" || len(discoverer.lastRequest.Env) != 0 {
		t.Fatalf("catalog=%#v request=%#v, want device-wide discovery", got, discoverer.lastRequest)
	}
}

func TestGlobalModelDiscoveryUsesTallpineDirectoryWithoutProject(t *testing.T) {
	discoveryDir := filepath.Join(t.TempDir(), "model-discovery")
	svc := NewWithDeps(Deps{
		ModelDiscoveryDir: discoveryDir,
		ModelDiscoveryEnv: func(_ context.Context, agentID string) (map[string]string, error) {
			if agentID != "claude-code" {
				t.Fatalf("agent ID = %q, want claude-code", agentID)
			}
			return map[string]string{"CLAUDE_CONFIG_DIR": "/accounts/default"}, nil
		},
	})

	request, err := svc.modelDiscoveryRequest(context.Background(), "claude-code", "", "/usr/local/bin/claude")
	if err != nil {
		t.Fatal(err)
	}
	if request.WorkingDir != discoveryDir {
		t.Fatalf("working directory = %q, want %q", request.WorkingDir, discoveryDir)
	}
	if request.Env["CLAUDE_CONFIG_DIR"] != "/accounts/default" {
		t.Fatalf("discovery env = %v, want the new-session account", request.Env)
	}
	info, err := os.Stat(discoveryDir)
	if err != nil {
		t.Fatalf("stat model discovery directory: %v", err)
	}
	if got := info.Mode().Perm(); got != 0o700 {
		t.Fatalf("model discovery directory permissions = %o, want 700", got)
	}
}

// Model catalogs are device-wide: a picker opened in any project reads the one
// catalog per agent instead of waiting on a discovery of its own.
func TestModelsSharesOneDeviceCatalogAcrossProjects(t *testing.T) {
	cache := &fakeModelCache{}
	discoverer := successfulModelDiscoverer()
	svc := newService([]ports.HarnessAgent{harnessAgent("claude-code", "Claude Code", nil)}, cache, discoverer)

	for _, projectID := range []string{"proj-a", "proj-b", ""} {
		if _, err := svc.Models(context.Background(), "claude-code", projectID, false); err != nil {
			t.Fatal(err)
		}
	}
	if got := discoverer.discoverCalls.Load(); got != 1 {
		t.Fatalf("discoveries = %d, want one device-wide discovery", got)
	}
	if _, ok, err := cache.GetAgentModelCatalog(context.Background(), "claude-code", ""); err != nil || !ok {
		t.Fatalf("device catalog = found %v err %v, want persisted", ok, err)
	}
	for _, projectID := range []string{"proj-a", "proj-b"} {
		if _, ok, _ := cache.GetAgentModelCatalog(context.Background(), "claude-code", projectID); ok {
			t.Fatalf("cache wrote a project scope %s, want only the device catalog", projectID)
		}
	}
}

func TestModelsIgnoresUnknownProjectScope(t *testing.T) {
	svc := newService([]ports.HarnessAgent{
		harnessAgent("codex", "Codex", nil),
	}, nil, testModelDiscoverer)

	if _, err := svc.Models(context.Background(), "codex", "missing", false); err != nil {
		t.Fatalf("Models: project-independent lookup failed: %v", err)
	}
}

func TestModelsSerializeBinaryResolutionPerAdapter(t *testing.T) {
	agent := &concurrentResolverAgent{}
	svc := newService([]ports.HarnessAgent{{
		Harness: domain.AgentHarness("codex"),
		Name:    "Codex",
		Agent:   agent,
	}}, nil, testModelDiscoverer)

	start := make(chan struct{})
	errs := make(chan error, 8)
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, err := svc.Models(context.Background(), "codex", "", true)
			errs <- err
		}()
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if agent.overlap.Load() {
		t.Fatal("ResolveBinary calls overlapped for the same adapter")
	}
	if got := agent.calls.Load(); got != 1 {
		t.Fatalf("ResolveBinary calls = %d, want one coalesced model load", got)
	}
}
