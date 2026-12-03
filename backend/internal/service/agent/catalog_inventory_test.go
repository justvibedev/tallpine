package agent

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
)

func TestListReturnsInitialSupportedInventoryWithoutProbing(t *testing.T) {
	probed := false
	svc := NewWithAgents([]ports.HarnessAgent{
		{
			Harness: domain.AgentHarness("codex"),
			Name:    "Codex",
			Agent:   probeTrackingAgent{onProbe: func() { probed = true }},
		},
	})

	got, err := svc.List(context.Background())
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if probed {
		t.Fatal("List ran a live probe")
	}
	if len(got.Supported) != 1 || got.Supported[0].ID != "codex" {
		t.Fatalf("supported = %#v, want codex", got.Supported)
	}
	if len(got.Installed) != 0 || len(got.Authorized) != 0 {
		t.Fatalf("inventory = %#v, want only supported entries before refresh", got)
	}
	if got.Installed == nil {
		t.Fatal("Installed = nil, want empty slice")
	}
	if got.Authorized == nil {
		t.Fatal("Authorized = nil, want empty slice")
	}
}

func TestFindInstalledBinary_ResolvesWithoutRefreshingInventory(t *testing.T) {
	svc := NewWithAgents([]ports.HarnessAgent{
		harnessAgent("missing", "Missing", ports.ErrAgentBinaryNotFound),
		harnessAgent("codex", "Codex", nil),
	})

	got, ok := svc.FindInstalledBinary(context.Background())
	if !ok {
		t.Fatal("FindInstalledBinary() found no binary, want Codex")
	}
	if got.ID != "codex" || got.Label != "Codex" {
		t.Fatalf("FindInstalledBinary() = %#v, want Codex", got)
	}

	inventory, err := svc.List(context.Background())
	if err != nil {
		t.Fatalf("List() error = %v", err)
	}
	if len(inventory.Installed) != 1 || inventory.Installed[0].ID != "codex" || len(inventory.Authorized) != 0 {
		t.Fatalf("inventory = %#v, want coordinator installation snapshot without auth", inventory)
	}
}

func TestFindInstalledBinaryUsesPresenceResolverWithoutAuthOrNormalResolution(t *testing.T) {
	var normalResolveCalls atomic.Int32
	var presenceCalls atomic.Int32
	var authCalls atomic.Int32
	svc := NewWithAgents([]ports.HarnessAgent{
		{
			Harness: domain.AgentHarness("muse"),
			Name:    "Muse",
			Agent: startupPresenceAgent{
				fakeAgent:          fakeAgent{},
				normalResolveCalls: &normalResolveCalls,
				presenceCalls:      &presenceCalls,
				authCalls:          &authCalls,
			},
		},
	})

	got, ok := svc.FindInstalledBinary(context.Background())
	if !ok || got.ID != "muse" {
		t.Fatalf("FindInstalledBinary() = (%#v, %v), want Muse", got, ok)
	}
	if got := presenceCalls.Load(); got != 1 {
		t.Fatalf("presence resolver calls = %d, want 1", got)
	}
	if got := normalResolveCalls.Load(); got != 0 {
		t.Fatalf("normal resolver calls = %d, want 0", got)
	}
	if got := authCalls.Load(); got != 0 {
		t.Fatalf("auth calls = %d, want 0", got)
	}
}

func TestFindInstalledBinaryKeepsNameOnlyGooseMatchUnknown(t *testing.T) {
	var normalResolveCalls atomic.Int32
	var presenceCalls atomic.Int32
	svc := NewWithAgents([]ports.HarnessAgent{{
		Harness: domain.AgentHarness("goose"),
		Name:    "Goose",
		Agent: identityPendingAgent{
			fakeAgent:          fakeAgent{err: ports.ErrAgentBinaryNotFound},
			normalResolveCalls: &normalResolveCalls,
			presenceCalls:      &presenceCalls,
		},
	}})

	if _, ok := svc.FindInstalledBinary(context.Background()); ok {
		t.Fatal("FindInstalledBinary() treated an unverified name match as installed")
	}
	if got := presenceCalls.Load(); got != 1 {
		t.Fatalf("startup presence calls = %d, want 1", got)
	}
	if got := normalResolveCalls.Load(); got != 0 {
		t.Fatalf("startup normal resolution calls = %d, want 0", got)
	}

	readiness, err := svc.CachedReadiness(context.Background())
	if err != nil {
		t.Fatalf("CachedReadiness: %v", err)
	}
	installation := readiness.Agents[0].Installation
	if installation.State != domain.AgentInstallationUnknown || installation.ReasonCode != domain.AgentReadinessReasonInstallIdentityPending {
		t.Fatalf("startup installation = %#v, want identity-pending unknown", installation)
	}

	inventory, err := svc.Refresh(context.Background())
	if err != nil {
		t.Fatalf("Refresh: %v", err)
	}
	if got := normalResolveCalls.Load(); got != 1 {
		t.Fatalf("fresh normal resolution calls = %d, want 1", got)
	}
	if len(inventory.Installed) != 0 {
		t.Fatalf("Pressly-only inventory Installed = %#v, want empty", inventory.Installed)
	}
}

func TestPresslyGooseDoesNotSatisfyStartupOrFreshInventory(t *testing.T) {
	var normalResolveCalls atomic.Int32
	var presenceCalls atomic.Int32
	// The Goose adapter's help-level Pressly classification is covered in its
	// own tests. Inject the resulting identity-unknown observation here so this
	// service contract cannot inspect host-wide fallback paths.
	pressly := identityPendingAgent{
		fakeAgent:          fakeAgent{err: ports.ErrAgentBinaryNotFound},
		normalResolveCalls: &normalResolveCalls,
		presenceCalls:      &presenceCalls,
	}
	svc := NewWithAgents([]ports.HarnessAgent{{
		Harness: domain.AgentHarness("goose"),
		Name:    "Goose",
		Agent:   pressly,
	}})
	if _, ok := svc.FindInstalledBinary(context.Background()); ok {
		t.Fatal("Pressly-only PATH match satisfied the process-free startup check")
	}
	if got := presenceCalls.Load(); got != 1 {
		t.Fatalf("startup presence calls = %d, want 1", got)
	}
	if got := normalResolveCalls.Load(); got != 0 {
		t.Fatalf("startup normal resolution calls = %d, want 0", got)
	}

	inventory, err := svc.Refresh(context.Background())
	if err != nil {
		t.Fatalf("Refresh: %v", err)
	}
	if got := normalResolveCalls.Load(); got != 1 {
		t.Fatalf("fresh normal resolution calls = %d, want 1", got)
	}
	if len(inventory.Installed) != 0 {
		t.Fatalf("Pressly-only fresh inventory Installed = %#v, want empty", inventory.Installed)
	}
}

func TestRefreshUsesNormalResolutionInsteadOfStartupPresenceShortcut(t *testing.T) {
	var normalResolveCalls atomic.Int32
	var presenceCalls atomic.Int32
	var authCalls atomic.Int32
	svc := NewWithAgents([]ports.HarnessAgent{{
		Harness: domain.AgentHarness("muse"),
		Name:    "Muse",
		Agent: startupPresenceAgent{
			fakeAgent:          fakeAgent{},
			normalResolveCalls: &normalResolveCalls,
			presenceCalls:      &presenceCalls,
			authCalls:          &authCalls,
		},
	}})

	if _, err := svc.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := normalResolveCalls.Load(); got != 1 {
		t.Fatalf("normal resolver calls = %d, want 1", got)
	}
	if got := presenceCalls.Load(); got != 0 {
		t.Fatalf("presence resolver calls = %d, want startup-only", got)
	}
	if got := authCalls.Load(); got != 0 {
		t.Fatalf("auth calls = %d, want none after install resolution failure", got)
	}
}

func TestRefreshReportsInstalledAgentsAndIgnoresDetectorErrors(t *testing.T) {
	svc := NewWithAgents([]ports.HarnessAgent{
		harnessAgent("codex", "Codex", nil),
		harnessAgent("missing", "Missing", ports.ErrAgentBinaryNotFound),
		harnessAgent("broken", "Broken", errors.New("unexpected detector failure")),
	})

	got, err := svc.Refresh(context.Background())
	if err != nil {
		t.Fatalf("Refresh: %v", err)
	}
	if len(got.Supported) != 3 {
		t.Fatalf("supported = %#v, want 3 agents", got.Supported)
	}
	if len(got.Installed) != 1 || got.Installed[0].ID != "codex" {
		t.Fatalf("installed = %#v, want only codex", got.Installed)
	}
}

func TestRefreshReportsAuthorizedInstalledAgents(t *testing.T) {
	svc := NewWithAgents([]ports.HarnessAgent{
		harnessAuthAgent("codex", "Codex", ports.AgentAuthStatusAuthorized, nil),
		harnessAuthAgent("fx", "fx", ports.AgentAuthStatusConfigured, nil),
		harnessAuthAgent("claude-code", "Claude Code", ports.AgentAuthStatusUnauthorized, nil),
		harnessAgent("opencode", "OpenCode", nil),
		harnessAuthAgent("broken-auth", "Broken Auth", ports.AgentAuthStatusAuthorized, errors.New("probe failed")),
	})

	got, err := svc.Refresh(context.Background())
	if err != nil {
		t.Fatalf("Refresh: %v", err)
	}
	if len(got.Supported) != 5 || len(got.Installed) != 5 {
		t.Fatalf("inventory = %#v, want supported=5 installed=5", got)
	}
	if len(got.Authorized) != 1 || got.Authorized[0].ID != "codex" {
		t.Fatalf("authorized = %#v, want only codex", got.Authorized)
	}

	byID := map[string]Info{}
	for _, info := range got.Installed {
		byID[info.ID] = info
	}
	if byID["codex"].AuthStatus != ports.AgentAuthStatusAuthorized {
		t.Fatalf("codex authStatus = %q", byID["codex"].AuthStatus)
	}
	if byID["fx"].AuthStatus != ports.AgentAuthStatusConfigured {
		t.Fatalf("fx authStatus = %q, want configured", byID["fx"].AuthStatus)
	}
	if byID["claude-code"].AuthStatus != ports.AgentAuthStatusUnauthorized {
		t.Fatalf("claude-code authStatus = %q", byID["claude-code"].AuthStatus)
	}
	if byID["opencode"].AuthStatus != ports.AgentAuthStatusUnknown {
		t.Fatalf("opencode authStatus = %q", byID["opencode"].AuthStatus)
	}
	if byID["broken-auth"].AuthStatus != ports.AgentAuthStatusUnknown {
		t.Fatalf("broken-auth authStatus = %q", byID["broken-auth"].AuthStatus)
	}
}

func TestRefreshDoesNotWaitForSlowAgentProbe(t *testing.T) {
	svc := NewWithAgents([]ports.HarnessAgent{
		harnessAgent("codex", "Codex", nil),
		{
			Harness: domain.AgentHarness("slow"),
			Name:    "Slow",
			Agent:   fakeAgent{delay: time.Minute},
		},
	})
	svc.readiness.installTimeout = 20 * time.Millisecond

	start := time.Now()
	got, err := svc.Refresh(context.Background())
	if err != nil {
		t.Fatalf("Refresh: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Fatalf("List took %s, want bounded by slow probe timeout", elapsed)
	}
	if len(got.Supported) != 2 {
		t.Fatalf("supported = %#v, want both agents", got.Supported)
	}
	if len(got.Installed) != 1 || got.Installed[0].ID != "codex" {
		t.Fatalf("installed = %#v, want only codex", got.Installed)
	}
}

func TestListRanksAgentsByRetainedSessionUsage(t *testing.T) {
	older := time.Date(2026, time.August, 18, 10, 0, 0, 0, time.UTC)
	newer := older.Add(24 * time.Hour)
	svc := NewWithAgents([]ports.HarnessAgent{
		harnessAgent("claude-code", "Claude Code", nil),
		harnessAgent("codex", "Codex", nil),
		harnessAgent("goose", "Goose", nil),
	})
	svc.sessions = fakeSessionUsageLookup{records: []domain.SessionRecord{
		{Harness: domain.AgentHarness("claude-code"), CreatedAt: newer},
		{Harness: domain.AgentHarness("codex"), CreatedAt: older},
		{Harness: domain.AgentHarness("codex"), CreatedAt: newer},
	}}

	got, err := svc.List(context.Background())
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if ids := []string{got.Supported[0].ID, got.Supported[1].ID, got.Supported[2].ID}; !reflect.DeepEqual(ids, []string{"codex", "claude-code", "goose"}) {
		t.Fatalf("supported order = %v, want frequency then unused fallback", ids)
	}
	if got.Supported[0].UsageCount != 2 || got.Supported[0].LastUsedAt == nil || !got.Supported[0].LastUsedAt.Equal(newer) {
		t.Fatalf("codex usage = %#v, want count 2 and latest use %s", got.Supported[0], newer)
	}
	if got.Supported[2].UsageCount != 0 || got.Supported[2].LastUsedAt != nil {
		t.Fatalf("unused agent usage = %#v, want empty usage metadata", got.Supported[2])
	}
}

func TestListReturnsSessionUsageReadFailure(t *testing.T) {
	svc := NewWithAgents([]ports.HarnessAgent{harnessAgent("codex", "Codex", nil)})
	svc.sessions = fakeSessionUsageLookup{err: errors.New("database unavailable")}

	_, err := svc.List(context.Background())
	if err == nil || !strings.Contains(err.Error(), "list sessions for agent usage") {
		t.Fatalf("List error = %v, want session usage context", err)
	}
}

func TestRefreshUsesSeparateTimeoutForAuthProbe(t *testing.T) {
	svc := NewWithAgents([]ports.HarnessAgent{
		{
			Harness: domain.AgentHarness("claude-code"),
			Name:    "Claude Code",
			Agent: fakeAuthAgent{
				fakeAgent: fakeAgent{},
				status:    ports.AgentAuthStatusAuthorized,
				authDelay: 75 * time.Millisecond,
			},
		},
	})
	svc.readiness.installTimeout = 20 * time.Millisecond
	svc.readiness.authTimeout = 200 * time.Millisecond

	got, err := svc.Refresh(context.Background())
	if err != nil {
		t.Fatalf("Refresh: %v", err)
	}
	if len(got.Authorized) != 1 || got.Authorized[0].ID != "claude-code" {
		t.Fatalf("authorized = %#v, want claude-code", got.Authorized)
	}
}

func TestRefreshForcesFreshReadinessChecks(t *testing.T) {
	probes := 0
	svc := NewWithAgents([]ports.HarnessAgent{
		{
			Harness: domain.AgentHarness("codex"),
			Name:    "Codex",
			Agent:   probeTrackingAgent{onProbe: func() { probes++ }},
		},
	})

	if _, err := svc.Refresh(context.Background()); err != nil {
		t.Fatalf("first Refresh: %v", err)
	}
	if _, err := svc.Refresh(context.Background()); err != nil {
		t.Fatalf("second Refresh: %v", err)
	}
	if probes != 2 {
		t.Fatalf("probes = %d, want 2", probes)
	}
}

func TestRefreshFreshDetectsManualInstallWithoutInvalidation(t *testing.T) {
	agent := &mutableInstallAgent{}
	svc := NewWithAgents([]ports.HarnessAgent{{
		Harness: domain.AgentHarness("codex"),
		Name:    "Codex",
		Agent:   agent,
	}})

	initial, err := svc.Refresh(context.Background())
	if err != nil {
		t.Fatalf("Refresh: %v", err)
	}
	if len(initial.Installed) != 0 {
		t.Fatalf("initial Installed = %#v, want empty", initial.Installed)
	}

	agent.installed.Store(true)
	fresh, err := svc.RefreshFresh(context.Background())
	if err != nil {
		t.Fatalf("RefreshFresh: %v", err)
	}
	if len(fresh.Installed) != 1 || fresh.Installed[0].ID != "codex" {
		t.Fatalf("fresh Installed = %#v, want codex", fresh.Installed)
	}
}

func TestProbeBypassesRefreshRateLimitForOneAgent(t *testing.T) {
	probes := 0
	svc := NewWithAgents([]ports.HarnessAgent{
		{
			Harness: domain.AgentHarness("codex"),
			Name:    "Codex",
			Agent:   probeTrackingAgent{fakeAgent: fakeAgent{}, onProbe: func() { probes++ }},
		},
		harnessAgent("missing", "Missing", ports.ErrAgentBinaryNotFound),
	})

	if _, err := svc.Refresh(context.Background()); err != nil {
		t.Fatalf("Refresh: %v", err)
	}
	got, err := svc.Probe(context.Background(), "codex")
	if err != nil {
		t.Fatalf("Probe: %v", err)
	}
	if !got.Supported || !got.Installed || got.Agent.ID != "codex" {
		t.Fatalf("Probe = %#v, want supported installed codex", got)
	}
	if probes != 1 {
		t.Fatalf("probes = %d, want launch probe to reuse a launch-fresh snapshot", probes)
	}
	listed, err := svc.List(context.Background())
	if err != nil {
		t.Fatalf("List after Probe: %v", err)
	}
	if len(listed.Installed) != 1 || listed.Installed[0].ID != "codex" {
		t.Fatalf("installed after Probe = %#v, want codex", listed.Installed)
	}
}

func TestProbeRechecksCachedUnauthorizedAuthentication(t *testing.T) {
	status := ports.AgentAuthStatusUnauthorized
	agent := &mutableAuthAgent{status: &status}
	svc := NewWithAgents([]ports.HarnessAgent{{
		Harness: domain.AgentHarness("codex"),
		Name:    "Codex",
		Agent:   agent,
	}})

	initial, err := svc.EnsureAgentReadiness(context.Background(), "codex", domain.AgentReadinessPurposeLaunch)
	if err != nil {
		t.Fatalf("EnsureAgentReadiness: %v", err)
	}
	if initial.Authentication.State != domain.AgentAuthenticationUnauthorized {
		t.Fatalf("initial authentication = %q, want unauthorized", initial.Authentication.State)
	}

	status = ports.AgentAuthStatusAuthorized
	got, err := svc.Probe(context.Background(), "codex")
	if err != nil {
		t.Fatalf("Probe: %v", err)
	}
	if got.Agent.AuthStatus != ports.AgentAuthStatusAuthorized {
		t.Fatalf("Probe authStatus = %q, want authorized", got.Agent.AuthStatus)
	}
	if calls := agent.authCalls.Load(); calls != 2 {
		t.Fatalf("authentication checks = %d, want fresh check after cached unauthorized", calls)
	}
}

func TestProbeReportsUnsupportedAndMissingAgent(t *testing.T) {
	svc := NewWithAgents([]ports.HarnessAgent{
		harnessAgent("missing", "Missing", ports.ErrAgentBinaryNotFound),
	})

	missing, err := svc.Probe(context.Background(), "missing")
	if err != nil {
		t.Fatalf("Probe missing: %v", err)
	}
	if !missing.Supported || missing.Installed {
		t.Fatalf("Probe missing = %#v, want supported but not installed", missing)
	}

	unsupported, err := svc.Probe(context.Background(), "unknown")
	if err != nil {
		t.Fatalf("Probe unknown: %v", err)
	}
	if unsupported.Supported || unsupported.Installed || unsupported.Agent.ID != "unknown" {
		t.Fatalf("Probe unknown = %#v, want unsupported unknown", unsupported)
	}
}

func TestResolveAgentBinaryUsesRequestedAdapter(t *testing.T) {
	t.Parallel()

	svc := NewWithAgents([]ports.HarnessAgent{harnessAgent("codex", "Codex", nil)})

	path, err := svc.ResolveAgentBinary(context.Background(), "codex")
	if err != nil {
		t.Fatalf("ResolveAgentBinary(codex): %v", err)
	}
	if path != "agent" {
		t.Fatalf("ResolveAgentBinary(codex) = %q, want adapter-resolved path", path)
	}
}

func TestInvalidateAgentInstallationInvalidatesAdapterBinary(t *testing.T) {
	adapter := &invalidatingAgent{}
	svc := NewWithAgents([]ports.HarnessAgent{{
		Harness: domain.HarnessCodex,
		Name:    "Codex",
		Agent:   adapter,
	}})

	svc.InvalidateAgentInstallation(string(domain.HarnessCodex))

	if got := adapter.calls.Load(); got != 1 {
		t.Fatalf("binary invalidation calls = %d, want 1", got)
	}
}
