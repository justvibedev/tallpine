package agent

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
)

func TestModelsCachesDiscoveredCatalogGlobally(t *testing.T) {
	cache := &fakeModelCache{}
	svc := newService([]ports.HarnessAgent{
		harnessAgent("codex", "Codex", nil),
	}, cache, successfulModelDiscoverer())

	first, err := svc.Models(context.Background(), "codex", "proj-1", false)
	if err != nil {
		t.Fatal(err)
	}
	if first.SelectionMode != ports.ModelSelectionCatalog || len(first.Models) == 0 || !first.AllowCustom {
		t.Fatalf("first catalog = %#v", first)
	}
	if cache.puts != 1 {
		t.Fatalf("cache puts = %d, want 1", cache.puts)
	}

	second, err := svc.Models(context.Background(), "codex", "proj-1", false)
	if err != nil {
		t.Fatal(err)
	}
	if cache.puts != 1 {
		t.Fatalf("cache puts after hit = %d, want 1", cache.puts)
	}
	if second.Source != first.Source || len(second.Models) != len(first.Models) {
		t.Fatalf("cached catalog = %#v, want %#v", second, first)
	}
}

func TestModelsReusesCacheWhileBinaryVersionMatches(t *testing.T) {
	cache := &fakeModelCache{}
	agent := &blockingSubsequentResolverAgent{
		started: make(chan struct{}),
		release: make(chan struct{}),
	}
	discoverer := &fakeModelDiscoverer{version: "v1", catalog: ports.AgentModelCatalog{
		SelectionMode: ports.ModelSelectionCatalog,
		Models:        []ports.AgentModelInfo{{ID: "model-one"}},
		AllowCustom:   true,
		Source:        "cli",
	}}
	svc := newService([]ports.HarnessAgent{{
		Harness: domain.AgentHarness("codex"),
		Name:    "Codex",
		Agent:   agent,
	}}, cache, discoverer)
	ctx, cancel := context.WithCancel(context.Background())
	svc.ctx = ctx
	t.Cleanup(func() {
		cancel()
		close(agent.release)
	})

	_, err := svc.Models(context.Background(), "codex", "proj-1", false)
	if err != nil {
		t.Fatal(err)
	}
	record := cache.records["codex\x00"]
	var old ports.AgentModelCatalog
	if err := json.Unmarshal([]byte(record.CatalogJSON), &old); err != nil {
		t.Fatal(err)
	}
	old.FetchedAt = time.Now().Add(-30 * 24 * time.Hour)
	data, err := json.Marshal(old)
	if err != nil {
		t.Fatal(err)
	}
	record.CatalogJSON = string(data)
	cache.records["codex\x00"] = record

	cached, err := svc.Models(context.Background(), "codex", "proj-1", false)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-agent.started:
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for background cache revalidation")
	}
	if discoverer.discoverCalls.Load() != 1 {
		t.Fatalf("discovery calls=%d, want cached result", discoverer.discoverCalls.Load())
	}
	if !cached.FetchedAt.Equal(old.FetchedAt) {
		t.Fatalf("FetchedAt=%s, want unchanged cached timestamp %s", cached.FetchedAt, old.FetchedAt)
	}
}

func TestModelsRediscoversWhenBinaryVersionChanges(t *testing.T) {
	cache := &fakeModelCache{}
	discoverer := &fakeModelDiscoverer{version: "v1", catalog: ports.AgentModelCatalog{
		SelectionMode: ports.ModelSelectionCatalog,
		Models:        []ports.AgentModelInfo{{ID: "model-one"}},
		AllowCustom:   true,
		Source:        "cli",
	}}
	svc := newService([]ports.HarnessAgent{{
		Harness: domain.AgentHarness("codex"),
		Name:    "Codex",
		Agent:   &countingResolverAgent{},
	}}, cache, discoverer)

	if _, err := svc.Models(context.Background(), "codex", "proj-1", false); err != nil {
		t.Fatal(err)
	}
	discoverer.version = "v2"
	discoverer.catalog.Models = []ports.AgentModelInfo{{ID: "model-two"}}
	discoverer.catalog.FetchedAt = time.Time{}
	got, err := svc.Models(context.Background(), "codex", "proj-1", false)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Models) != 1 || got.Models[0].ID != "model-one" {
		t.Fatalf("cache-first catalog=%#v, want model-one while v2 validates", got)
	}
	deadline := time.Now().Add(time.Second)
	for {
		record, ok, cacheErr := cache.GetAgentModelCatalog(context.Background(), "codex", "")
		if cacheErr != nil {
			t.Fatal(cacheErr)
		}
		if ok && record.BinaryVersion == "v2" {
			break
		}
		if !time.Now().Before(deadline) {
			t.Fatal("timed out waiting for asynchronously refreshed v2 catalog")
		}
		time.Sleep(time.Millisecond)
	}
	got, err = svc.Models(context.Background(), "codex", "proj-1", false)
	if err != nil {
		t.Fatal(err)
	}
	if got.BinaryVersion != "v2" || len(got.Models) != 1 || got.Models[0].ID != "model-two" {
		t.Fatalf("catalog=%#v, want asynchronously refreshed v2 catalog", got)
	}
}

func TestModelsLeaderCancellationDoesNotCancelCoalescedLoad(t *testing.T) {
	agent := &blockingResolverAgent{started: make(chan struct{}), release: make(chan struct{})}
	svc := newService([]ports.HarnessAgent{{
		Harness: domain.AgentHarness("muse"),
		Name:    "Muse",
		Agent:   agent,
	}}, nil, successfulModelDiscoverer())

	leaderCtx, cancelLeader := context.WithCancel(context.Background())
	leaderErr := make(chan error, 1)
	go func() {
		_, err := svc.Models(leaderCtx, "muse", "proj-1", true)
		leaderErr <- err
	}()
	<-agent.started

	waiterResult := make(chan ports.AgentModelCatalog, 1)
	waiterErr := make(chan error, 1)
	go func() {
		catalog, err := svc.Models(context.Background(), "muse", "proj-1", true)
		waiterResult <- catalog
		waiterErr <- err
	}()
	cancelLeader()
	if err := <-leaderErr; !errors.Is(err, context.Canceled) {
		t.Fatalf("leader error = %v, want context canceled", err)
	}
	close(agent.release)
	if err := <-waiterErr; err != nil {
		t.Fatalf("coalesced waiter: %v", err)
	}
	if got := <-waiterResult; got.AgentID != "muse" || len(got.Models) == 0 {
		t.Fatalf("coalesced waiter catalog = %#v", got)
	}
}

func TestModelsReturnsDiscoveredCatalogWhenCacheWriteFails(t *testing.T) {
	cache := &fakeModelCache{putErr: errors.New("database unavailable")}
	svc := newService([]ports.HarnessAgent{
		harnessAgent("codex", "Codex", nil),
	}, cache, successfulModelDiscoverer())

	got, err := svc.Models(context.Background(), "codex", "", true)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Models) == 0 || got.SelectionMode != ports.ModelSelectionCatalog {
		t.Fatalf("catalog = %#v, want discovered models", got)
	}
	if !strings.Contains(got.Warning, "could not update the model cache") {
		t.Fatalf("warning = %q, want cache warning", got.Warning)
	}
}

func TestModelsKeepsFullerCacheWhenRefreshReturnsPartialCatalog(t *testing.T) {
	lastSuccessfulValidation := time.Now().Add(-modelCatalogTrustWindow - time.Hour)
	cached := ports.AgentModelCatalog{
		AgentID:       "opencode",
		SelectionMode: ports.ModelSelectionCatalog,
		Models: []ports.AgentModelInfo{
			{ID: "configured/model", Label: "Configured"},
			{ID: "cli/one", Label: "CLI one"},
			{ID: "cli/two", Label: "CLI two"},
		},
		AllowCustom: true,
		Source:      "cli",
		FetchedAt:   lastSuccessfulValidation,
		ValidatedAt: lastSuccessfulValidation,
	}
	data, err := json.Marshal(cached)
	if err != nil {
		t.Fatal(err)
	}
	cache := &fakeModelCache{records: map[string]ports.CachedAgentModelCatalog{
		"opencode\x00": {AgentID: "opencode", CatalogJSON: string(data)},
	}}
	discoverer := &fakeModelDiscoverer{
		catalog: ports.AgentModelCatalog{
			SelectionMode: ports.ModelSelectionCatalog,
			Models:        []ports.AgentModelInfo{{ID: "configured/model"}},
			AllowCustom:   true,
			Source:        "cli",
		},
		err: errors.New("transient model discovery failure"),
	}
	svc := newService([]ports.HarnessAgent{
		harnessAgent("opencode", "OpenCode", nil),
	}, cache, discoverer)

	got, err := svc.Models(context.Background(), "opencode", "", true)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Models) != 3 || !got.Stale || got.Warning == "" {
		t.Fatalf("catalog = %#v, want fuller stale cache", got)
	}
	if !got.ValidatedAt.Equal(lastSuccessfulValidation) {
		t.Fatalf("validatedAt = %s, want last successful validation %s", got.ValidatedAt, lastSuccessfulValidation)
	}
	if !got.RefreshRecommended {
		t.Fatal("failed refresh did not remain eligible for automatic retry")
	}
}

func TestClaudeModelsUsesMatchingProviderCache(t *testing.T) {
	validatedAt := time.Now()
	cached := ports.AgentModelCatalog{
		AgentID: "claude-code", SelectionMode: ports.ModelSelectionCatalog,
		Models: []ports.AgentModelInfo{{ID: "us.anthropic.claude-opus-v1", Efforts: []string{"high"}}},
		Source: "provider", FetchedAt: validatedAt, ValidatedAt: validatedAt,
	}
	data, err := json.Marshal(cached)
	if err != nil {
		t.Fatal(err)
	}
	cache := &fakeModelCache{records: map[string]ports.CachedAgentModelCatalog{
		"claude-code\x00": {
			AgentID: "claude-code", BinaryVersion: "same-fingerprint", CatalogJSON: string(data),
		},
	}}
	discoverer := &fakeModelDiscoverer{
		version: "same-fingerprint",
		catalog: ports.AgentModelCatalog{
			AgentID: "claude-code", SelectionMode: ports.ModelSelectionCatalog,
			Models: []ports.AgentModelInfo{}, Source: "manual",
		},
		err: errors.New("provider unavailable"),
	}
	svc := newService([]ports.HarnessAgent{harnessAgent("claude-code", "Claude Code", nil)}, cache, discoverer)

	got, err := svc.Models(context.Background(), "claude-code", "", false)
	if err != nil {
		t.Fatal(err)
	}
	if discoverer.discoverCalls.Load() != 0 {
		t.Fatalf("discovery calls = %d, want matching provider cache", discoverer.discoverCalls.Load())
	}
	if len(got.Models) != 1 || got.Models[0].ID != "us.anthropic.claude-opus-v1" || got.Stale {
		t.Fatalf("catalog = %#v, want fresh provider cache", got)
	}
}

func TestClaudeModelsRevalidationKeepsMatchingProviderCacheOnFailure(t *testing.T) {
	validatedAt := time.Now().Add(-24 * time.Hour)
	lastSuccessAt := validatedAt
	cached := ports.AgentModelCatalog{
		AgentID: "claude-code", SelectionMode: ports.ModelSelectionCatalog,
		Models:        []ports.AgentModelInfo{{ID: "us.anthropic.claude-opus-v1", Efforts: []string{"high"}}},
		Source:        "provider",
		FetchedAt:     validatedAt,
		ValidatedAt:   validatedAt,
		LastSuccessAt: &lastSuccessAt,
	}
	data, err := json.Marshal(cached)
	if err != nil {
		t.Fatal(err)
	}
	cache := &fakeModelCache{records: map[string]ports.CachedAgentModelCatalog{
		"claude-code\x00": {
			AgentID: "claude-code", BinaryVersion: "same-fingerprint", CatalogJSON: string(data),
			LastSuccessAt: lastSuccessAt,
		},
	}}
	discoverer := &fakeModelDiscoverer{
		version: "same-fingerprint",
		catalog: ports.AgentModelCatalog{
			AgentID: "claude-code", SelectionMode: ports.ModelSelectionCatalog,
			Models: []ports.AgentModelInfo{}, Source: "manual",
		},
		err: errors.New("provider unavailable"),
	}
	svc := newService([]ports.HarnessAgent{harnessAgent("claude-code", "Claude Code", nil)}, cache, discoverer)

	got, err := svc.RevalidateModels(context.Background(), "claude-code", "")
	if err != nil {
		t.Fatal(err)
	}
	if discoverer.discoverCalls.Load() != 1 {
		t.Fatalf("discovery calls = %d, want provider revalidation", discoverer.discoverCalls.Load())
	}
	if len(got.Models) != 1 || got.Models[0].ID != "us.anthropic.claude-opus-v1" || !got.Stale {
		t.Fatalf("catalog = %#v, want stale provider cache", got)
	}
}

func TestMemcodeModelsRevalidatePreviouslyEmptyCatalogInBackground(t *testing.T) {
	oldCatalog := ports.AgentModelCatalog{AgentID: "memcode", SelectionMode: ports.ModelSelectionCatalog, Models: []ports.AgentModelInfo{}, Source: "manual"}
	data, err := json.Marshal(oldCatalog)
	if err != nil {
		t.Fatal(err)
	}
	cache := &fakeModelCache{records: map[string]ports.CachedAgentModelCatalog{
		"memcode\x00": {AgentID: "memcode", BinaryVersion: "old", CatalogJSON: string(data)},
	}}
	discoverer := &fakeModelDiscoverer{version: "native-picker-v1", catalog: ports.AgentModelCatalog{
		AgentID: "memcode", SelectionMode: ports.ModelSelectionCatalog,
		Models: []ports.AgentModelInfo{{ID: "sonnet"}, {ID: "opus"}}, Source: "official-catalog",
	}}
	svc := newService([]ports.HarnessAgent{harnessAgent("memcode", "Memcode", nil)}, cache, discoverer)
	got, err := svc.Models(context.Background(), "memcode", "", false)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Models) != 0 {
		t.Fatalf("catalog = %#v, want cached result on first read", got)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		cached, ok, err := svc.cachedCatalog(context.Background(), "memcode", "")
		if err != nil {
			t.Fatal(err)
		}
		if ok && len(cached.Catalog.Models) == 2 && cached.Catalog.Source == "official-catalog" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("background refresh did not replace the old catalog")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestClaudeModelsRejectProviderCacheWhenCredentialFingerprintChanges(t *testing.T) {
	cached := ports.AgentModelCatalog{
		AgentID: "claude-code", SelectionMode: ports.ModelSelectionCatalog,
		Models: []ports.AgentModelInfo{{ID: "us.anthropic.claude-opus-v1"}}, Source: "provider",
	}
	data, err := json.Marshal(cached)
	if err != nil {
		t.Fatal(err)
	}
	cache := &fakeModelCache{records: map[string]ports.CachedAgentModelCatalog{
		"claude-code\x00": {
			AgentID: "claude-code", BinaryVersion: "credential-a", CatalogJSON: string(data),
		},
	}}
	discoverer := &fakeModelDiscoverer{
		version: "credential-b",
		catalog: ports.AgentModelCatalog{
			AgentID: "claude-code", SelectionMode: ports.ModelSelectionCatalog,
			Models: []ports.AgentModelInfo{}, Source: "manual",
		},
		err: errors.New("provider unavailable"),
	}
	svc := newService([]ports.HarnessAgent{harnessAgent("claude-code", "Claude Code", nil)}, cache, discoverer)

	// The cache is served at once while the credential inputs are checked in
	// the background; it reports itself refreshing so open views re-read it.
	got, err := svc.Models(context.Background(), "claude-code", "", false)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Models) != 1 || got.Models[0].ID != "us.anthropic.claude-opus-v1" || got.RefreshState != "refreshing" {
		t.Fatalf("first read = %#v, want the cached catalog marked refreshing", got)
	}
	// A later read returns the catalog rediscovered for the current credential.
	deadline := time.Now().Add(5 * time.Second)
	for {
		got, err = svc.Models(context.Background(), "claude-code", "", false)
		if err != nil {
			t.Fatal(err)
		}
		if len(got.Models) == 0 && got.Source == "manual" && got.Stale {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("catalog = %#v, want current-credential fallback after the background check", got)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestGlobalModelsNeverBorrowAnotherScopesCatalog(t *testing.T) {
	project := cachedModelRecord(t, "cursor", "project-a", time.Now().Add(-time.Hour), false)
	project.ProjectID = "project-a"
	cache := &fakeModelCache{records: map[string]ports.CachedAgentModelCatalog{"cursor\x00project-a": project}}
	discoverer := &fakeModelDiscoverer{
		catalog: ports.AgentModelCatalog{AgentID: "cursor", SelectionMode: ports.ModelSelectionCatalog, Models: []ports.AgentModelInfo{{ID: "cursor/global"}}, Source: "catalog"},
	}
	svc := newService([]ports.HarnessAgent{harnessAgent("cursor", "Cursor", nil)}, cache, discoverer)
	// Older builds wrote per-project rows. They are never read: the device
	// catalog discovers its own instead of showing a leftover project row.
	got, err := svc.Models(context.Background(), "cursor", "", false)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Models) != 1 || got.Models[0].ID != "cursor/global" {
		t.Fatalf("global read = %#v, want its own discovery", got)
	}
}

func TestModelsUsesGlobalCacheWhenDiscoveryFails(t *testing.T) {
	newer := cachedModelRecord(t, "cursor", "", time.Now().Add(-time.Hour), false)
	var newerCatalog ports.AgentModelCatalog
	if err := json.Unmarshal([]byte(newer.CatalogJSON), &newerCatalog); err != nil {
		t.Fatal(err)
	}
	newerCatalog.Models = []ports.AgentModelInfo{{ID: "cursor/latest", Label: "Latest"}}
	newerData, err := json.Marshal(newerCatalog)
	if err != nil {
		t.Fatal(err)
	}
	newer.CatalogJSON = string(newerData)

	cache := &fakeModelCache{records: map[string]ports.CachedAgentModelCatalog{
		"cursor\x00": newer,
	}}
	discoverer := &fakeModelDiscoverer{err: errors.New("cursor model discovery timed out after 20s")}
	svc := newService([]ports.HarnessAgent{harnessAgent("cursor", "Cursor", nil)}, cache, discoverer)

	got, err := svc.Models(context.Background(), "cursor", "project-c", true)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Models) != 1 || got.Models[0].ID != "cursor/latest" || !got.Stale {
		t.Fatalf("catalog = %#v, want newest agent-wide cache marked stale", got)
	}
	if !strings.Contains(got.Warning, "timed out") {
		t.Fatalf("warning = %q, want discovery failure", got.Warning)
	}
	stored, exists, err := cache.GetAgentModelCatalog(context.Background(), "cursor", "")
	if err != nil || !exists || stored.RefreshState != "error" {
		t.Fatalf("global fallback = (%#v, %v, %v), want durable retryable stale cache", stored, exists, err)
	}
}

func TestModelsFingerprintsTheSameInputsDiscoveryReads(t *testing.T) {
	discoverer := &fakeModelDiscoverer{version: "v1", catalog: ports.AgentModelCatalog{
		SelectionMode: ports.ModelSelectionCatalog,
		Models:        []ports.AgentModelInfo{{ID: "opus"}},
		Source:        "official-aliases",
	}}
	svc := newService([]ports.HarnessAgent{
		harnessAgent("claude-code", "Claude Code", nil),
	}, &fakeModelCache{}, discoverer)

	if _, err := svc.Models(context.Background(), "claude-code", "proj-1", false); err != nil {
		t.Fatal(err)
	}
	// Fingerprinting and discovery must use the same inputs.
	fingerprinted := discoverer.lastFingerprintRequest.Load()
	if fingerprinted == nil {
		t.Fatal("catalog fingerprint was never requested")
		return
	}
	if !reflect.DeepEqual(*fingerprinted, discoverer.lastRequest) {
		t.Fatalf("fingerprint request = %#v, want the discovery request %#v", *fingerprinted, discoverer.lastRequest)
	}
	if fingerprinted.WorkingDir != "" || len(fingerprinted.Env) != 0 {
		t.Fatalf("fingerprint request = %#v, want no project inputs", *fingerprinted)
	}
}

func TestModelsAsksClientsToRevalidateAnAgedCatalog(t *testing.T) {
	cache := &fakeModelCache{}
	discoverer := &blockingSubsequentModelDiscoverer{
		fakeModelDiscoverer: &fakeModelDiscoverer{version: "v1", catalog: ports.AgentModelCatalog{
			SelectionMode: ports.ModelSelectionCatalog,
			Models:        []ports.AgentModelInfo{{ID: "model-one"}},
			Source:        "cli",
		}},
		started: make(chan struct{}),
		release: make(chan struct{}),
	}
	defer close(discoverer.release)
	svc := newService([]ports.HarnessAgent{
		harnessAgent("opencode", "OpenCode", nil),
	}, cache, discoverer)

	fresh, err := svc.Models(context.Background(), "opencode", "proj-1", false)
	if err != nil {
		t.Fatal(err)
	}
	// Just discovered: nothing to revalidate, so the client must not be nudged.
	if fresh.RefreshRecommended {
		t.Fatal("a freshly discovered catalog asked for revalidation")
	}

	record := cache.records["opencode\x00"]
	var aged ports.AgentModelCatalog
	if err := json.Unmarshal([]byte(record.CatalogJSON), &aged); err != nil {
		t.Fatal(err)
	}
	aged.ValidatedAt = time.Now().Add(-modelCatalogTrustWindow - time.Hour)
	lastSuccess := time.Now().Add(-24 * time.Hour)
	aged.LastSuccessAt = &lastSuccess
	data, err := json.Marshal(aged)
	if err != nil {
		t.Fatal(err)
	}
	record.CatalogJSON = string(data)
	cache.records["opencode\x00"] = record
	discoverer.mu.Lock()
	discoverer.catalog.Models = []ports.AgentModelInfo{{ID: "model-two"}}
	discoverer.mu.Unlock()

	// A CLI-backed catalog can drift with no change to the binary or its config,
	// so an aged cache hit is what replaces the manual "Refresh models" button.
	stale, err := svc.Models(context.Background(), "opencode", "proj-1", false)
	if err != nil {
		t.Fatal(err)
	}
	if !stale.RefreshRecommended {
		t.Fatalf("catalog validated %s ago did not ask for revalidation", time.Since(aged.ValidatedAt))
	}
	if len(stale.Models) != 1 || stale.Models[0].ID != "model-one" {
		t.Fatalf("models = %#v, want the cached catalog served immediately", stale.Models)
	}
	select {
	case <-discoverer.started:
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for background cache revalidation")
	}
	if discoverer.discoverCalls.Load() != 1 {
		t.Fatalf("discovery calls = %d before releasing revalidation, want the cached catalog served immediately", discoverer.discoverCalls.Load())
	}
}

func TestRevalidateModelsRediscoversAnAgedCatalog(t *testing.T) {
	cache := &fakeModelCache{}
	discoverer := &fakeModelDiscoverer{version: "v1", catalog: ports.AgentModelCatalog{
		SelectionMode: ports.ModelSelectionCatalog,
		Models:        []ports.AgentModelInfo{{ID: "model-one"}},
		Source:        "cli",
	}}
	svc := newService([]ports.HarnessAgent{
		harnessAgent("opencode", "OpenCode", nil),
	}, cache, discoverer)

	if _, err := svc.Models(context.Background(), "opencode", "proj-1", false); err != nil {
		t.Fatal(err)
	}
	discoverer.catalog.Models = []ports.AgentModelInfo{{ID: "model-two"}}
	discoverer.catalog.FetchedAt = time.Time{}

	got, err := svc.RevalidateModels(context.Background(), "opencode", "proj-1")
	if err != nil {
		t.Fatal(err)
	}
	if discoverer.discoverCalls.Load() != 2 {
		t.Fatalf("discovery calls = %d, want initial load plus revalidation", discoverer.discoverCalls.Load())
	}
	if len(got.Models) != 1 || got.Models[0].ID != "model-two" {
		t.Fatalf("revalidated catalog = %#v, want model-two", got)
	}
	if got.RefreshRecommended {
		t.Fatal("revalidated catalog still recommends refresh")
	}
}
