package agent

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/ports"
)

func TestCatalogFreshnessUsesMachineLocalDateAndTimezone(t *testing.T) {
	lineIslands := time.FixedZone("LINT", 14*60*60)
	utcMinus12 := time.FixedZone("UTC-12", -12*60*60)
	last := time.Date(2026, 9, 7, 0, 30, 0, 0, lineIslands)
	if catalogNeedsRevalidation(last, time.Date(2026, 9, 7, 23, 59, 0, 0, lineIslands)) {
		t.Fatal("same local calendar day was stale")
	}
	if !catalogNeedsRevalidation(last, time.Date(2026, 9, 8, 0, 1, 0, 0, lineIslands)) {
		t.Fatal("midnight rollover did not stale catalog")
	}
	previousZone, previousOffset := last.Zone()
	if !catalogClockDiscontinuity(last, last.In(utcMinus12), previousZone, previousOffset) {
		t.Fatal("timezone move to a different machine-local date did not stale catalog")
	}
	sameOffsetDifferentZone := time.FixedZone("KIRITIMATI", 14*60*60)
	if !catalogClockDiscontinuity(last, last.In(sameOffsetDifferentZone), previousZone, previousOffset) {
		t.Fatal("timezone identity change with the same offset was not detected")
	}
}

func TestStartupPrefetchCreatesOneGlobalCatalogPerInstalledAgentWithoutAuthentication(t *testing.T) {
	discoverer := successfulModelDiscoverer()
	cache := &fakeModelCache{}
	svc := newService([]ports.HarnessAgent{
		harnessAuthAgent("codex", "Codex", ports.AgentAuthStatusUnauthorized, nil),
		harnessAgent("gemini", "Gemini", ports.ErrAgentBinaryNotFound),
	}, cache, discoverer)
	svc.prefetchModelCatalogs(context.Background(), false)
	deadline := time.Now().Add(time.Second)
	for (discoverer.discoverCalls.Load() < 1 || discoverer.active.Load() != 0) && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if got := discoverer.discoverCalls.Load(); got != 1 {
		t.Fatalf("discoveries = %d, want one global catalog for the installed agent", got)
	}
	if _, ok, err := cache.GetAgentModelCatalog(context.Background(), "codex", ""); err != nil || !ok {
		t.Fatalf("cached global codex catalog = (%v, %v), want persisted", ok, err)
	}
	if _, ok, err := cache.GetAgentModelCatalog(context.Background(), "gemini", ""); err != nil || ok {
		t.Fatalf("cached uninstalled gemini catalog = (%v, %v), want absent", ok, err)
	}
}

func TestStartupPrefetchDoesNotConsumeDiscoveryTimeoutWhileQueued(t *testing.T) {
	previousTimeout := modelCatalogLoadTimeout
	modelCatalogLoadTimeout = 35 * time.Millisecond
	t.Cleanup(func() { modelCatalogLoadTimeout = previousTimeout })
	discoverer := successfulModelDiscoverer()
	discoverer.delay = 20 * time.Millisecond
	svc := newService([]ports.HarnessAgent{
		harnessAuthAgent("codex", "Codex", ports.AgentAuthStatusAuthorized, nil),
		harnessAuthAgent("gemini", "Gemini", ports.AgentAuthStatusAuthorized, nil),
	}, &fakeModelCache{}, discoverer)

	svc.prefetchModelCatalogs(context.Background(), false)
	if got := discoverer.successfulCalls.Load(); got != 2 {
		t.Fatalf("successful discoveries = %d, want one global catalog per installed agent", got)
	}
}

func TestModelDiscoveryIsGloballyBoundedAtTwoAndDeduplicatedPerAgent(t *testing.T) {
	discoverer := successfulModelDiscoverer()
	discoverer.delay = 40 * time.Millisecond
	svc := newService([]ports.HarnessAgent{harnessAgent("codex", "Codex", nil)}, &fakeModelCache{}, discoverer)
	var wg sync.WaitGroup
	for _, projectID := range []string{"a", "a", "b", "c", "d"} {
		wg.Add(1)
		go func() { defer wg.Done(); _, _ = svc.Models(context.Background(), "codex", projectID, true) }()
	}
	wg.Wait()
	if got := discoverer.maxActive.Load(); got > 2 {
		t.Fatalf("max concurrent discoveries = %d, want <= 2", got)
	}
	if got := discoverer.discoverCalls.Load(); got != 1 {
		t.Fatalf("discoveries = %d, want one project-independent agent load", got)
	}
}

func TestManualRefreshBypassesPersistedRetryBackoff(t *testing.T) {
	now := time.Now().UTC()
	record := cachedModelRecord(t, "codex", "project-a", now.Add(-24*time.Hour), true)
	record.BinaryVersion = "v1"
	record.InputFingerprint = "v1"
	var catalog ports.AgentModelCatalog
	if err := json.Unmarshal([]byte(record.CatalogJSON), &catalog); err != nil {
		t.Fatal(err)
	}
	catalog.BinaryVersion = "v1"
	catalog.InputFingerprint = "v1"
	data, err := json.Marshal(catalog)
	if err != nil {
		t.Fatal(err)
	}
	record.CatalogJSON = string(data)
	record.RefreshState = "error"
	record.RetryCount = int64(modelCatalogMaxRetries + 1)
	cache := &fakeModelCache{records: map[string]ports.CachedAgentModelCatalog{"codex\x00": record}}
	discoverer := successfulModelDiscoverer()
	discoverer.err = errors.New("offline")
	svc := newService([]ports.HarnessAgent{harnessAgent("codex", "Codex", nil)}, cache, discoverer)
	if _, err := svc.RevalidateModels(context.Background(), "codex", "project-a"); err != nil {
		t.Fatal(err)
	}
	if discoverer.discoverCalls.Load() != 0 {
		t.Fatal("automatic revalidation bypassed retry backoff")
	}
	if _, err := svc.Models(context.Background(), "codex", "project-a", true); err != nil {
		t.Fatal(err)
	}
	if discoverer.discoverCalls.Load() != 1 {
		t.Fatal("manual refresh did not bypass retry backoff")
	}
	updated, ok, err := cache.GetAgentModelCatalog(context.Background(), "codex", "")
	if err != nil || !ok {
		t.Fatalf("updated cache = (%#v, %v, %v)", updated, ok, err)
	}
	if updated.RetryCount != 1 || updated.RetryAt.IsZero() {
		t.Fatalf("retry state = count:%d at:%s, want manual refresh to start a new retry sequence", updated.RetryCount, updated.RetryAt)
	}
}

func TestChangedInputsAndQueuedInvalidationBypassPersistedRetryBackoff(t *testing.T) {
	for _, tc := range []struct {
		name        string
		fingerprint string
		state       string
	}{
		{name: "changed fingerprint", fingerprint: "v2", state: "error"},
		{name: "queued invalidation", fingerprint: "v1", state: "queued"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			now := time.Now().UTC()
			record := cachedModelRecord(t, "codex", "project-a", now, true)
			record.BinaryVersion = "v1"
			record.InputFingerprint = "v1"
			record.RetryAt = now.Add(time.Hour)
			record.RefreshState = tc.state
			record.RetryCount = 1
			cache := &fakeModelCache{records: map[string]ports.CachedAgentModelCatalog{"codex\x00": record}}
			discoverer := successfulModelDiscoverer()
			discoverer.version = tc.fingerprint
			svc := newService([]ports.HarnessAgent{harnessAgent("codex", "Codex", nil)}, cache, discoverer)

			if _, err := svc.RevalidateModels(context.Background(), "codex", "project-a"); err != nil {
				t.Fatal(err)
			}
			if got := discoverer.discoverCalls.Load(); got != 1 {
				t.Fatalf("discoveries = %d, want changed or explicitly invalidated inputs to bypass backoff", got)
			}
		})
	}
}

func TestChangedInputsStartANewRetrySequence(t *testing.T) {
	now := time.Now().UTC()
	record := cachedModelRecord(t, "codex", "project-a", now, true)
	record.BinaryVersion = "v1"
	record.InputFingerprint = "v1"
	record.RefreshState = "error"
	record.RetryCount = int64(modelCatalogMaxRetries + 1)
	cache := &fakeModelCache{records: map[string]ports.CachedAgentModelCatalog{"codex\x00": record}}
	discoverer := successfulModelDiscoverer()
	discoverer.version = "v2"
	discoverer.err = errors.New("offline")
	svc := newService([]ports.HarnessAgent{harnessAgent("codex", "Codex", nil)}, cache, discoverer)
	svc.now = func() time.Time { return now }

	if _, err := svc.RevalidateModels(context.Background(), "codex", "project-a"); err != nil {
		t.Fatal(err)
	}
	updated, ok, err := cache.GetAgentModelCatalog(context.Background(), "codex", "")
	if err != nil || !ok {
		t.Fatalf("updated cache = (%#v, %v, %v)", updated, ok, err)
	}
	if updated.RetryCount != 1 || updated.RetryAt.IsZero() {
		t.Fatalf("retry state = count:%d at:%s, want a new scheduled sequence", updated.RetryCount, updated.RetryAt)
	}
}

func TestEmptyModelDiscoveryPreservesRetrySequence(t *testing.T) {
	for _, reset := range []string{"manual refresh", "changed inputs"} {
		t.Run(reset, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			t.Cleanup(cancel)
			now := time.Now().UTC()
			cache := &fakeModelCache{}
			discoverer := &fakeModelDiscoverer{version: "v1", err: errors.New("offline")}
			svc := newService([]ports.HarnessAgent{harnessAgent("claude-code", "Claude Code", nil)}, cache, discoverer)
			svc.ctx = ctx
			svc.now = func() time.Time { return now }

			for attempt, delay := range []time.Duration{time.Minute, 5 * time.Minute, 15 * time.Minute, 0} {
				got, err := svc.RevalidateModels(ctx, "claude-code", "")
				if err != nil {
					t.Fatal(err)
				}
				if len(got.Models) != 0 || got.RefreshState != "error" || got.Warning != "offline" {
					t.Fatalf("failed empty discovery = %#v", got)
				}
				record, ok, err := cache.GetAgentModelCatalog(ctx, "claude-code", "")
				if err != nil || !ok {
					t.Fatalf("cached failure = (%#v, %v, %v)", record, ok, err)
				}
				if record.RetryCount != int64(attempt+1) || discoverer.discoverCalls.Load() != int32(attempt+1) {
					t.Fatalf("attempt %d: retry count = %d, discoveries = %d", attempt+1, record.RetryCount, discoverer.discoverCalls.Load())
				}
				if delay == 0 {
					if !record.RetryAt.IsZero() || got.RetryAt != nil || got.RefreshRecommended {
						t.Fatalf("exhausted discovery still recommends retry: %#v", got)
					}
				} else {
					wantRetryAt := now.Add(delay)
					if !record.RetryAt.Equal(wantRetryAt) || got.RetryAt == nil || !got.RetryAt.Equal(wantRetryAt) || !got.RefreshRecommended {
						t.Fatalf("attempt %d: retryAt = %v, want %s", attempt+1, got.RetryAt, wantRetryAt)
					}
				}
				// Automatic reads must respect both the backoff and the stop limit.
				if _, err := svc.RevalidateModels(ctx, "claude-code", ""); err != nil {
					t.Fatal(err)
				}
				if discoverer.discoverCalls.Load() != int32(attempt+1) {
					t.Fatal("automatic revalidation ignored retry backoff or exhaustion")
				}
				now = now.Add(delay)
			}

			var err error
			if reset == "manual refresh" {
				_, err = svc.Models(ctx, "claude-code", "", true)
			} else {
				discoverer.version = "v2"
				_, err = svc.RevalidateModels(ctx, "claude-code", "")
			}
			if err != nil {
				t.Fatal(err)
			}
			record, ok, err := cache.GetAgentModelCatalog(ctx, "claude-code", "")
			if err != nil || !ok {
				t.Fatalf("reset cache = (%#v, %v, %v)", record, ok, err)
			}
			if record.RetryCount != 1 || !record.RetryAt.Equal(now.Add(time.Minute)) || record.InputFingerprint != discoverer.version || discoverer.discoverCalls.Load() != 5 {
				t.Fatalf("%s did not restart the retry sequence: %#v", reset, record)
			}
		})
	}
}

func TestOnlyManualModelRefreshPersistsLoadingState(t *testing.T) {
	for _, tc := range []struct {
		name     string
		refresh  func(*Service) (ports.AgentModelCatalog, error)
		wantPuts int
	}{
		{
			name: "automatic revalidation",
			refresh: func(svc *Service) (ports.AgentModelCatalog, error) {
				return svc.RevalidateModels(context.Background(), "codex", "project-a")
			},
			wantPuts: 1,
		},
		{
			name: "manual refresh",
			refresh: func(svc *Service) (ports.AgentModelCatalog, error) {
				return svc.Models(context.Background(), "codex", "project-a", true)
			},
			wantPuts: 2,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cache := &fakeModelCache{}
			discoverer := successfulModelDiscoverer()
			svc := newService([]ports.HarnessAgent{harnessAgent("codex", "Codex", nil)}, cache, discoverer)
			if _, err := svc.Models(context.Background(), "codex", "project-a", true); err != nil {
				t.Fatal(err)
			}
			cache.puts = 0

			if _, err := tc.refresh(svc); err != nil {
				t.Fatal(err)
			}
			if cache.puts != tc.wantPuts {
				t.Fatalf("cache updates = %d, want %d; automatic refresh must not publish a transient loading state", cache.puts, tc.wantPuts)
			}
		})
	}
}

func TestModelDiscoveryRetryBackoffStopsAfterBound(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	now := time.Now().UTC()
	record := cachedModelRecord(t, "codex", "project-a", now.Add(-24*time.Hour), true)
	record.BinaryVersion = "v1"
	record.InputFingerprint = "v1"
	var catalog ports.AgentModelCatalog
	if err := json.Unmarshal([]byte(record.CatalogJSON), &catalog); err != nil {
		t.Fatal(err)
	}
	catalog.BinaryVersion = "v1"
	catalog.InputFingerprint = "v1"
	data, err := json.Marshal(catalog)
	if err != nil {
		t.Fatal(err)
	}
	record.CatalogJSON = string(data)
	record.RefreshState = "error"
	record.RefreshError = "offline"
	record.RetryCount = int64(modelCatalogMaxRetries)
	record.RetryAt = now.Add(-time.Second)
	cache := &fakeModelCache{records: map[string]ports.CachedAgentModelCatalog{"codex\x00": record}}
	discoverer := successfulModelDiscoverer()
	discoverer.err = errors.New("offline")
	svc := newService([]ports.HarnessAgent{harnessAgent("codex", "Codex", nil)}, cache, discoverer)
	svc.ctx = ctx
	svc.now = func() time.Time { return now }
	got, err := svc.RevalidateModels(context.Background(), "codex", "project-a")
	if err != nil {
		t.Fatal(err)
	}
	record, ok, err := cache.GetAgentModelCatalog(context.Background(), "codex", "")
	if err != nil || !ok {
		t.Fatalf("cached failure = (%#v, %v, %v)", record, ok, err)
	}
	if record.RetryCount != int64(modelCatalogMaxRetries+1) {
		t.Fatalf("retry count = %d, want %d", record.RetryCount, modelCatalogMaxRetries+1)
	}
	if !record.RetryAt.IsZero() {
		t.Fatalf("retry remained scheduled after bound: %s", record.RetryAt)
	}
	if got.RetryAt != nil {
		t.Fatalf("response retryAt = %s after retry bound, want absent", got.RetryAt)
	}
	if got.RefreshRecommended {
		t.Fatal("final failed retry recommended another automatic refresh")
	}
	wire, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(wire), `"retryAt"`) {
		t.Fatalf("response serialized an absent retry time: %s", wire)
	}
	exhaustedCalls := discoverer.discoverCalls.Load()
	fingerprintRequests := discoverer.fingerprintRequests.Load()
	cached, err := svc.Models(context.Background(), "codex", "project-a", false)
	if err != nil {
		t.Fatal(err)
	}
	if cached.RefreshRecommended {
		t.Fatal("cached read recommended another refresh after retries were exhausted")
	}
	deadline := time.Now().Add(100 * time.Millisecond)
	for discoverer.fingerprintRequests.Load() == fingerprintRequests && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if discoverer.fingerprintRequests.Load() == fingerprintRequests {
		t.Fatal("cached read did not check whether exhausted discovery inputs changed")
	}
	if calls := discoverer.discoverCalls.Load(); calls != exhaustedCalls {
		t.Fatalf("discoveries = %d after exhausted cached read, want %d", calls, exhaustedCalls)
	}
}

func TestObsoleteRetryTimerDoesNotRunAfterManualRefreshSucceeds(t *testing.T) {
	previousDelay := modelCatalogRetryDelays[0]
	modelCatalogRetryDelays[0] = 80 * time.Millisecond
	t.Cleanup(func() { modelCatalogRetryDelays[0] = previousDelay })
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	cache := &fakeModelCache{}
	discoverer := successfulModelDiscoverer()
	discoverer.err = errors.New("offline")
	svc := newService([]ports.HarnessAgent{harnessAgent("codex", "Codex", nil)}, cache, discoverer)
	svc.ctx = ctx

	if _, err := svc.Models(context.Background(), "codex", "project-a", true); err != nil {
		t.Fatal(err)
	}
	discoverer.mu.Lock()
	discoverer.err = nil
	discoverer.mu.Unlock()
	if _, err := svc.Models(context.Background(), "codex", "project-a", true); err != nil {
		t.Fatal(err)
	}
	time.Sleep(2 * modelCatalogRetryDelays[0])
	if got := discoverer.discoverCalls.Load(); got != 2 {
		t.Fatalf("discoveries = %d, want obsolete retry timer to remain a no-op after success", got)
	}
	record, ok, err := cache.GetAgentModelCatalog(context.Background(), "codex", "")
	if err != nil || !ok || record.RefreshState != "idle" || record.RetryCount != 0 {
		t.Fatalf("fresh catalog state = (%#v, %v, %v), want successful manual refresh preserved", record, ok, err)
	}
}

func TestModelDiscoveryStopsOnServiceShutdown(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	discoverer := &cancelAwareModelDiscoverer{started: make(chan struct{})}
	svc := newService([]ports.HarnessAgent{harnessAgent("codex", "Codex", nil)}, nil, discoverer)
	svc.ctx = ctx
	done := make(chan error, 1)
	go func() { _, err := svc.Models(context.Background(), "codex", "project-a", true); done <- err }()
	<-discoverer.started
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("discovery did not stop on service shutdown")
	}
}

func TestRefreshTimeoutPersistsFailureInsteadOfLeavingRefreshing(t *testing.T) {
	previousTimeout := modelCatalogLoadTimeout
	modelCatalogLoadTimeout = 10 * time.Millisecond
	t.Cleanup(func() { modelCatalogLoadTimeout = previousTimeout })
	serviceCtx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	now := time.Now().UTC()
	record := cachedModelRecord(t, "codex", "", now, false)
	record.BinaryVersion = "v1"
	record.LastSuccessAt = now
	cache := &fakeModelCache{records: map[string]ports.CachedAgentModelCatalog{"codex\x00": record}}
	discoverer := &cancelAwareModelDiscoverer{started: make(chan struct{})}
	svc := newService([]ports.HarnessAgent{harnessAgent("codex", "Codex", nil)}, cache, discoverer)
	svc.ctx = serviceCtx

	if _, err := svc.Models(context.Background(), "codex", "project-a", true); err != nil {
		t.Fatal(err)
	}
	stored, ok, err := cache.GetAgentModelCatalog(context.Background(), "codex", "")
	if err != nil || !ok {
		t.Fatalf("cached timeout = (%#v, %v, %v)", stored, ok, err)
	}
	if stored.RefreshState != "error" || stored.RefreshError == "" {
		t.Fatalf("refresh state = (%q, %q), want durable error", stored.RefreshState, stored.RefreshError)
	}
}

func TestStartupPrefetchRecoversPersistedRefreshingCatalog(t *testing.T) {
	now := time.Now().UTC()
	record := cachedModelRecord(t, "codex", "", now, false)
	record.LastSuccessAt = now
	record.RefreshState = "refreshing"
	cache := &fakeModelCache{records: map[string]ports.CachedAgentModelCatalog{"codex\x00": record}}
	discoverer := successfulModelDiscoverer()
	svc := newService([]ports.HarnessAgent{harnessAgent("codex", "Codex", nil)}, cache, discoverer)

	svc.prefetchModelCatalogs(context.Background(), false)
	if got := discoverer.discoverCalls.Load(); got != 1 {
		t.Fatalf("discoveries = %d, want persisted refreshing state recovered", got)
	}
	stored, ok, err := cache.GetAgentModelCatalog(context.Background(), "codex", "")
	if err != nil || !ok || stored.RefreshState != "idle" {
		t.Fatalf("recovered cache = (%#v, %v, %v), want idle", stored, ok, err)
	}
}

func assertIdleWithoutRetries(t *testing.T, cache *fakeModelCache, agentID string) {
	t.Helper()
	record, ok, _ := cache.GetAgentModelCatalog(context.Background(), agentID, "")
	if !ok {
		t.Fatal("no catalog record was stored")
	}
	if record.RefreshState != "idle" || record.RefreshError != "" || record.RetryCount != 0 || !record.RetryAt.IsZero() {
		t.Fatalf("record = state %q error %q retries %d retryAt %s, want idle with no retry scheduled",
			record.RefreshState, record.RefreshError, record.RetryCount, record.RetryAt)
	}
}

func TestSignInRequiredDiscoveryStoresAnIdlePlaceholderThatLoadsAfterSignIn(t *testing.T) {
	cache := &fakeModelCache{}
	discoverer := signInRequiredDiscoverer()
	svc := newService([]ports.HarnessAgent{harnessAgent("kiro", "Kiro", nil)}, cache, discoverer)

	got, err := svc.Models(context.Background(), "kiro", "", true)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Models) != 0 || got.Stale || got.RefreshState != "idle" || !strings.Contains(got.Warning, "Kiro is not signed in") {
		t.Fatalf("signed-out catalog = %#v, want an idle, non-stale placeholder with a sign-in warning", got)
	}
	assertIdleWithoutRetries(t, cache, "kiro")

	// The placeholder has never succeeded, so cache-first readers are told to
	// revalidate; that is how the models appear once the user signs in.
	read, err := svc.Models(context.Background(), "kiro", "", false)
	if err != nil {
		t.Fatal(err)
	}
	if !read.RefreshRecommended {
		t.Fatal("signed-out placeholder does not ask readers to revalidate")
	}
	if !strings.Contains(read.Warning, "Kiro is not signed in") {
		t.Fatalf("cache-first warning = %q, want the sign-in warning", read.Warning)
	}

	discoverer.signIn(ports.AgentModelInfo{ID: "model-one"})
	got, err = svc.RevalidateModels(context.Background(), "kiro", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Models) != 1 || got.Models[0].ID != "model-one" || got.Warning != "" {
		t.Fatalf("catalog after sign-in = %#v, want model-one", got)
	}
}

func TestSignInRequiredDiscoveryKeepsTheCachedCatalogAndRetryBudget(t *testing.T) {
	cache := &fakeModelCache{}
	discoverer := signInRequiredDiscoverer()
	discoverer.signIn(ports.AgentModelInfo{ID: "model-one"})
	svc := newService([]ports.HarnessAgent{harnessAgent("kiro", "Kiro", nil)}, cache, discoverer)
	if _, err := svc.Models(context.Background(), "kiro", "", true); err != nil {
		t.Fatal(err)
	}

	// An earlier ordinary failure leaves the cached list stale with its error.
	discoverer.mu.Lock()
	discoverer.err = errors.New("kiro model discovery timed out after 20s")
	discoverer.mu.Unlock()
	if failed, err := svc.Models(context.Background(), "kiro", "", true); err != nil || !failed.Stale {
		t.Fatalf("failed refresh = %#v, %v; want a stale cached catalog", failed, err)
	}

	discoverer.signOut()
	// More skipped attempts than the failure retry budget allows.
	for range modelCatalogMaxRetries + 2 {
		got, err := svc.Models(context.Background(), "kiro", "", true)
		if err != nil {
			t.Fatal(err)
		}
		if len(got.Models) != 1 || got.Models[0].ID != "model-one" || got.Stale || got.RefreshState != "idle" {
			t.Fatalf("signed-out refresh = %#v, want the cached model-one catalog, not stale", got)
		}
		assertIdleWithoutRetries(t, cache, "kiro")
	}
	// Cache-first reads show the sign-in state, not the earlier timeout.
	read, err := svc.Models(context.Background(), "kiro", "", false)
	if err != nil {
		t.Fatal(err)
	}
	if read.Stale || !strings.Contains(read.Warning, "Kiro is not signed in") || strings.Contains(read.Warning, "timed out") {
		t.Fatalf("cache-first read = stale %t warning %q, want the sign-in warning only", read.Stale, read.Warning)
	}

	discoverer.signIn(ports.AgentModelInfo{ID: "model-two"})
	got, err := svc.RevalidateModels(context.Background(), "kiro", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Models) != 1 || got.Models[0].ID != "model-two" {
		t.Fatalf("catalog after signing back in = %#v, want model-two", got)
	}
}

func TestSignInOutsideTallpineReloadsACatalogThatLoadedEarlierTheSameDay(t *testing.T) {
	cache := &fakeModelCache{}
	discoverer := signInRequiredDiscoverer()
	discoverer.signIn(ports.AgentModelInfo{ID: "model-one"})
	svc := newService([]ports.HarnessAgent{harnessAgent("kiro", "Kiro", nil)}, cache, discoverer)
	noon := time.Date(2026, 9, 24, 12, 0, 0, 0, time.Local)
	svc.now = func() time.Time { return noon }

	// Models load in the morning, then the user signs out and a refresh is skipped.
	if _, err := svc.Models(context.Background(), "kiro", "", true); err != nil {
		t.Fatal(err)
	}
	discoverer.signOut()
	if _, err := svc.Models(context.Background(), "kiro", "", true); err != nil {
		t.Fatal(err)
	}

	// The user signs back in from a terminal; Tallpine's auth probe is never called.
	discoverer.signIn(ports.AgentModelInfo{ID: "model-two"})
	noon = noon.Add(time.Hour)
	read, err := svc.Models(context.Background(), "kiro", "", false)
	if err != nil {
		t.Fatal(err)
	}
	if !read.RefreshRecommended {
		t.Fatal("same-day catalog skipped for sign-in is not due for revalidation")
	}
	// The cache-first read revalidates in the background.
	deadline := time.Now().Add(5 * time.Second)
	for {
		got, err := svc.Models(context.Background(), "kiro", "", false)
		if err != nil {
			t.Fatal(err)
		}
		if len(got.Models) == 1 && got.Models[0].ID == "model-two" && got.Warning == "" {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("catalog after signing in outside Tallpine = %#v, want model-two without the sign-in warning", got)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestOrdinaryDiscoveryFailureStillSpendsTheRetryBudget(t *testing.T) {
	cache := &fakeModelCache{}
	discoverer := &fakeModelDiscoverer{version: "v1", err: errors.New("kiro model discovery: exit status 1")}
	svc := newService([]ports.HarnessAgent{harnessAgent("kiro", "Kiro", nil)}, cache, discoverer)
	if _, err := svc.Models(context.Background(), "kiro", "", true); err != nil {
		t.Fatal(err)
	}
	record, _, _ := cache.GetAgentModelCatalog(context.Background(), "kiro", "")
	if record.RefreshState != "error" || record.RetryCount != 1 {
		t.Fatalf("record = state %q retries %d, want an error with one retry spent", record.RefreshState, record.RetryCount)
	}
}

func TestStartupPrefetchIgnoresRetiredSettingsCatalog(t *testing.T) {
	old := time.Now().Add(-48 * time.Hour)
	retired := cachedModelRecord(t, "fx", "", old, false)
	retired.ProjectID = "@browse:all"
	cache := &fakeModelCache{records: map[string]ports.CachedAgentModelCatalog{
		"fx\x00@browse:all": retired,
	}}
	discoverer := successfulModelDiscoverer()
	svc := newService([]ports.HarnessAgent{harnessAgent("fx", "FX", nil)}, cache, discoverer)

	svc.prefetchModelCatalogs(context.Background(), true)

	if calls := discoverer.discoverCalls.Load(); calls != 1 {
		t.Fatalf("discoveries = %d, want only the shared global catalog warmed", calls)
	}
	if _, ok, _ := cache.GetAgentModelCatalog(context.Background(), "fx", ""); !ok {
		t.Fatal("missing shared catalog")
	}
}
