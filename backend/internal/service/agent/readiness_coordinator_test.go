package agent

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
)

func TestRecheckAgentLogsFailure(t *testing.T) {
	var logs lockedBuffer
	svc := NewWithDeps(Deps{Logger: slog.New(slog.NewTextHandler(&logs, nil))})
	svc.RecheckAgent("not-a-real-agent")
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) && !strings.Contains(logs.String(), "readiness recheck failed") {
		time.Sleep(time.Millisecond)
	}
	if !strings.Contains(logs.String(), "readiness recheck failed") {
		t.Fatalf("log = %q, want readiness failure", logs.String())
	}
}

type lockedBuffer struct {
	mu sync.Mutex
	bytes.Buffer
}

func (b *lockedBuffer) Write(data []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.Buffer.Write(data)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.Buffer.String()
}

type readinessTestAgent struct {
	resolveCalls atomic.Int32
	authCalls    atomic.Int32
	resolve      func(context.Context) (string, error)
	auth         func(context.Context) (ports.AgentAuthStatus, error)
}

type readinessWaitContext struct {
	context.Context
	waiting chan struct{}
	once    sync.Once
}

func (c *readinessWaitContext) Done() <-chan struct{} {
	c.once.Do(func() { close(c.waiting) })
	return c.Context.Done()
}

type blockingPresenceAgent struct {
	readinessTestAgent
	normalResolveCalls   atomic.Int32
	presenceCalls        atomic.Int32
	presenceStarted      chan struct{}
	presenceCompleted    atomic.Bool
	normalBeforePresence atomic.Bool
	releasePresence      chan struct{}
	startOnce            sync.Once
}

func (a *blockingPresenceAgent) ResolveBinary(context.Context) (string, error) {
	if !a.presenceCompleted.Load() {
		a.normalBeforePresence.Store(true)
	}
	a.normalResolveCalls.Add(1)
	return "", errors.New("normal Goose resolution failed")
}

func (a *blockingPresenceAgent) ResolveBinaryPresence(ctx context.Context) (string, error) {
	a.presenceCalls.Add(1)
	a.startOnce.Do(func() { close(a.presenceStarted) })
	select {
	case <-a.releasePresence:
		a.presenceCompleted.Store(true)
		return "", ports.ErrAgentBinaryIdentityUnknown
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func (a *readinessTestAgent) ResolveBinary(ctx context.Context) (string, error) {
	a.resolveCalls.Add(1)
	return a.resolve(ctx)
}

func (a *readinessTestAgent) AuthStatus(ctx context.Context) (ports.AgentAuthStatus, error) {
	a.authCalls.Add(1)
	return a.auth(ctx)
}

func (a *readinessTestAgent) GetConfigSpec(context.Context) (ports.ConfigSpec, error) {
	return ports.ConfigSpec{}, nil
}
func (a *readinessTestAgent) GetLaunchCommand(context.Context, ports.LaunchConfig) ([]string, error) {
	return nil, nil
}
func (a *readinessTestAgent) GetPromptDeliveryStrategy(context.Context, ports.LaunchConfig) (ports.PromptDeliveryStrategy, error) {
	return ports.PromptDeliveryInCommand, nil
}
func (a *readinessTestAgent) GetAgentHooks(context.Context, ports.WorkspaceHookConfig) error {
	return nil
}
func (a *readinessTestAgent) GetRestoreCommand(context.Context, ports.RestoreConfig) ([]string, bool, error) {
	return nil, false, nil
}
func (a *readinessTestAgent) SessionInfo(context.Context, ports.SessionRef) (ports.SessionInfo, bool, error) {
	return ports.SessionInfo{}, false, nil
}

func readinessHarness(id, label string, a ports.Agent) ports.HarnessAgent {
	return ports.HarnessAgent{
		Harness: domain.AgentHarness(id),
		Name:    label,
		Agent:   a,
	}
}

func TestReadinessCoordinatorStartsWithDeterministicUnknownSnapshots(t *testing.T) {
	t.Parallel()
	coordinator := newReadinessCoordinator(readinessCoordinatorConfig{
		Agents: []ports.HarnessAgent{
			readinessHarness("zeta", "Zeta", &readinessTestAgent{}),
			readinessHarness("alpha", "Alpha", &readinessTestAgent{}),
		},
	})

	got := coordinator.Snapshot()
	if len(got) != 2 || got[0].ID != "alpha" || got[1].ID != "zeta" {
		t.Fatalf("Snapshot() order = %#v, want alpha then zeta", got)
	}
	for _, item := range got {
		if item.Installation.State != domain.AgentInstallationUnknown || item.Authentication.State != domain.AgentAuthenticationUnknown {
			t.Fatalf("initial snapshot = %#v, want unknown observations", item)
		}
		if item.Installation.ReasonCode != domain.AgentReadinessReasonNotChecked || item.Authentication.ReasonCode != domain.AgentReadinessReasonNotChecked {
			t.Fatalf("initial reason codes = (%q, %q), want not_checked", item.Installation.ReasonCode, item.Authentication.ReasonCode)
		}
	}
}

func TestReadinessCoordinatorEnsureNormalizesInstalledAndAuthorized(t *testing.T) {
	t.Parallel()
	agent := &readinessTestAgent{
		resolve: func(context.Context) (string, error) { return "/bin/codex", nil },
		auth:    func(context.Context) (ports.AgentAuthStatus, error) { return ports.AgentAuthStatusAuthorized, nil },
	}
	coordinator := newReadinessCoordinator(readinessCoordinatorConfig{
		Agents: []ports.HarnessAgent{readinessHarness("codex", "Codex", agent)},
		Factory: func() []ports.HarnessAgent {
			return []ports.HarnessAgent{readinessHarness("codex", "Codex", agent)}
		},
	})

	got, err := coordinator.Ensure(context.Background(), []string{"codex", "codex"}, domain.AgentReadinessPurposeLaunch)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("Ensure() returned %d snapshots, want 1", len(got))
	}
	item := got[0]
	if item.Installation.State != domain.AgentInstallationInstalled || item.Installation.ReasonCode != domain.AgentReadinessReasonInstalled {
		t.Fatalf("installation = %#v", item.Installation)
	}
	if item.Authentication.State != domain.AgentAuthenticationAuthorized || item.Authentication.ReasonCode != domain.AgentReadinessReasonAuthorized {
		t.Fatalf("authentication = %#v", item.Authentication)
	}
	if item.EffectiveReadiness != domain.AgentReadinessReady {
		t.Fatalf("effective readiness = %q, want ready", item.EffectiveReadiness)
	}
	if agent.resolveCalls.Load() != 1 || agent.authCalls.Load() != 1 {
		t.Fatalf("probe calls = resolve %d auth %d, want one each", agent.resolveCalls.Load(), agent.authCalls.Load())
	}
}

func TestReadinessCoordinatorKeepsUnsupportedInstallationChecksDistinct(t *testing.T) {
	t.Parallel()
	// Expose the core agent contract without its optional binary resolver.
	agent := struct{ ports.Agent }{&readinessTestAgent{}}
	item := readinessHarness("custom", "Custom", agent)
	coordinator := newReadinessCoordinator(readinessCoordinatorConfig{
		Agents:  []ports.HarnessAgent{item},
		Factory: func() []ports.HarnessAgent { return []ports.HarnessAgent{item} },
	})
	got, err := coordinator.Ensure(context.Background(), []string{"custom"}, domain.AgentReadinessPurposeLaunch)
	if err != nil {
		t.Fatal(err)
	}
	installation := got[0].Installation
	if installation.State != domain.AgentInstallationUnknown || installation.Freshness != domain.AgentReadinessFresh || installation.ReasonCode != domain.AgentReadinessReasonInstallCheckUnsupported || installation.Reason != "Installation checks are not supported for this harness." {
		t.Fatalf("installation = %#v", installation)
	}
}

func TestReadinessCoordinatorNormalizesConfiguredAuthentication(t *testing.T) {
	t.Parallel()
	agent := &readinessTestAgent{
		resolve: func(context.Context) (string, error) { return "/bin/fx", nil },
		auth:    func(context.Context) (ports.AgentAuthStatus, error) { return ports.AgentAuthStatusConfigured, nil },
	}
	coordinator := newReadinessCoordinator(readinessCoordinatorConfig{
		Agents: []ports.HarnessAgent{readinessHarness("fx", "fx", agent)},
		Factory: func() []ports.HarnessAgent {
			return []ports.HarnessAgent{readinessHarness("fx", "fx", agent)}
		},
	})

	got, err := coordinator.Ensure(context.Background(), []string{"fx"}, domain.AgentReadinessPurposeLaunch)
	if err != nil {
		t.Fatal(err)
	}
	auth := got[0].Authentication
	if auth.State != domain.AgentAuthenticationConfigured || auth.Freshness != domain.AgentReadinessFresh || auth.ReasonCode != domain.AgentReadinessReasonAuthConfigured {
		t.Fatalf("authentication = %#v, want fresh configured observation", auth)
	}
	if auth.CheckedAt == nil || auth.AttemptedAt == nil {
		t.Fatalf("authentication timestamps = (%v, %v), want both populated", auth.CheckedAt, auth.AttemptedAt)
	}
	if got[0].EffectiveReadiness != domain.AgentReadinessUnknown {
		t.Fatalf("effective readiness = %q, want unknown", got[0].EffectiveReadiness)
	}
}

type accountReadinessAgent struct {
	readinessTestAgent
	status  ports.AgentAuthStatus
	account domain.AgentAccountIdentity
}

func (a *accountReadinessAgent) AuthStatusWithDiagnostics(context.Context) (ports.AgentAuthStatus, domain.AgentAccountIdentity, []domain.AgentAuthDiagnostic, error) {
	return a.status, a.account, nil, nil
}

func TestReadinessCoordinatorReportsSignedInAccount(t *testing.T) {
	t.Parallel()
	account := domain.AgentAccountIdentity{Email: " dev@example.com ", Organization: "Acme", Plan: "pro", Method: domain.AgentAccountMethodAccount}
	for _, tt := range []struct {
		status ports.AgentAuthStatus
		want   *domain.AgentAccountIdentity
	}{
		{ports.AgentAuthStatusAuthorized, &domain.AgentAccountIdentity{Email: "dev@example.com", Organization: "Acme", Plan: "pro", Method: domain.AgentAccountMethodAccount}},
		{ports.AgentAuthStatusConfigured, &domain.AgentAccountIdentity{Email: "dev@example.com", Organization: "Acme", Plan: "pro", Method: domain.AgentAccountMethodAccount}},
		{ports.AgentAuthStatusUnauthorized, nil},
	} {
		t.Run(string(tt.status), func(t *testing.T) {
			agent := &accountReadinessAgent{
				readinessTestAgent: readinessTestAgent{resolve: func(context.Context) (string, error) { return "/bin/claude", nil }},
				status:             tt.status, account: account,
			}
			coordinator := newReadinessCoordinator(readinessCoordinatorConfig{
				Agents: []ports.HarnessAgent{readinessHarness("claude-code", "Claude Code", agent)},
				Factory: func() []ports.HarnessAgent {
					return []ports.HarnessAgent{readinessHarness("claude-code", "Claude Code", agent)}
				},
			})
			got, err := coordinator.Ensure(context.Background(), []string{"claude-code"}, domain.AgentReadinessPurposeLaunch)
			if err != nil {
				t.Fatal(err)
			}
			if account := got[0].Authentication.Account; (account == nil) != (tt.want == nil) || account != nil && *account != *tt.want {
				t.Fatalf("account = %+v, want %+v", account, tt.want)
			}
		})
	}
}

type evidenceReadinessAgent struct {
	readinessTestAgent
}

func (a *evidenceReadinessAgent) AuthStatus(ctx context.Context) (ports.AgentAuthStatus, error) {
	ports.RecordAuthEvidence(ctx, domain.EnvironmentSource("GROK_API_KEY").WithMethod(domain.AgentAccountMethodAPIKey))
	return ports.AgentAuthStatusConfigured, nil
}

func TestReadinessCoordinatorShowsRecordedAuthEvidence(t *testing.T) {
	t.Parallel()
	agent := &evidenceReadinessAgent{readinessTestAgent{resolve: func(context.Context) (string, error) { return "/bin/grok", nil }}}
	coordinator := newReadinessCoordinator(readinessCoordinatorConfig{
		Agents: []ports.HarnessAgent{readinessHarness("grok", "Grok", agent)},
		Factory: func() []ports.HarnessAgent {
			return []ports.HarnessAgent{readinessHarness("grok", "Grok", agent)}
		},
	})
	got, err := coordinator.Ensure(context.Background(), []string{"grok"}, domain.AgentReadinessPurposeLaunch)
	if err != nil {
		t.Fatal(err)
	}
	want := domain.AgentAccountIdentity{Method: domain.AgentAccountMethodAPIKey, SourceKind: domain.AgentCredentialSourceEnvironment, Source: "GROK_API_KEY"}
	if account := got[0].Authentication.Account; account == nil || *account != want {
		t.Fatalf("account = %+v, want %+v", account, want)
	}
}

func TestReadinessCoordinatorRejectsInvalidPurposeAndUnknownAgent(t *testing.T) {
	t.Parallel()
	coordinator := newReadinessCoordinator(readinessCoordinatorConfig{
		Agents: []ports.HarnessAgent{readinessHarness("codex", "Codex", &readinessTestAgent{})},
	})
	if _, err := coordinator.Ensure(context.Background(), nil, domain.AgentReadinessPurpose("force")); err == nil {
		t.Fatal("invalid purpose error = nil")
	}
	if _, err := coordinator.Ensure(context.Background(), []string{"missing"}, domain.AgentReadinessPurposeDisplay); err == nil {
		t.Fatal("unknown agent error = nil")
	} else {
		var unsupported unsupportedAgentError
		if !errors.As(err, &unsupported) {
			t.Fatalf("unknown agent error = %T, want unsupportedAgentError", err)
		}
	}
}

// A credential Tallpine could not validate must sit between the two definite
// answers: it is not ready, so nothing renders green, and it is not not_ready,
// so nothing is blocked. The old behaviour collapsed it into authorized, which
// is how a revoked key rendered as a working agent.
func TestReadinessCoordinatorTreatsConfiguredAsUnverified(t *testing.T) {
	t.Parallel()
	agent := &readinessTestAgent{
		resolve: func(context.Context) (string, error) { return "/bin/claude", nil },
		auth: func(context.Context) (ports.AgentAuthStatus, error) {
			return ports.AgentAuthStatusConfigured, nil
		},
	}
	coordinator := newReadinessCoordinator(readinessCoordinatorConfig{
		Agents: []ports.HarnessAgent{readinessHarness("claude-code", "Claude Code", agent)},
	})

	items, err := coordinator.Ensure(context.Background(), nil, domain.AgentReadinessPurposeDisplay)
	if err != nil {
		t.Fatal(err)
	}
	if got := items[0].Authentication.State; got != domain.AgentAuthenticationConfigured {
		t.Fatalf("authentication state = %q, want %q", got, domain.AgentAuthenticationConfigured)
	}
	if got := items[0].Authentication.ReasonCode; got != domain.AgentReadinessReasonAuthConfigured {
		t.Fatalf("reason code = %q, want %q", got, domain.AgentReadinessReasonAuthConfigured)
	}
	if got := items[0].EffectiveReadiness; got != domain.AgentReadinessUnknown {
		t.Fatalf("effective readiness = %q, want %q — an unverified credential is neither ready nor blocked", got, domain.AgentReadinessUnknown)
	}
	// Recorded as an observation, not a failure, so it is not retried as one.
	if items[0].Authentication.CheckedAt == nil {
		t.Fatal("a configured verdict is a definite observation and must be marked checked")
	}
}

type diagnosticReadinessAgent struct{ accountReadinessAgent }

func (a *diagnosticReadinessAgent) AuthStatusWithDiagnostics(context.Context) (ports.AgentAuthStatus, domain.AgentAccountIdentity, []domain.AgentAuthDiagnostic, error) {
	return a.status, a.account, []domain.AgentAuthDiagnostic{domain.NewAgentAuthDiagnostic("native status", "probe_timeout")}, nil
}

func TestReadinessCoordinatorRetainsAuthDiagnosticWithoutInventingSignOut(t *testing.T) {
	a := &diagnosticReadinessAgent{accountReadinessAgent: accountReadinessAgent{status: ports.AgentAuthStatusUnknown}}
	c := newReadinessCoordinator(readinessCoordinatorConfig{})
	observation, failed := c.checkAuthentication(readinessHarness("test", "Test", a), domain.AgentReadinessPurposeDisplay)
	if !failed || len(observation.Diagnostics) != 1 || observation.Diagnostics[0].Code != "probe_timeout" {
		t.Fatalf("observation=%+v failed=%v", observation, failed)
	}
	checked := time.Now().Add(-time.Hour)
	previous := domain.AgentAuthenticationObservation{State: domain.AgentAuthenticationAuthorized, CheckedAt: &checked}
	preserveAuthenticationFailure(&previous, observation)
	if previous.State != domain.AgentAuthenticationAuthorized || previous.Freshness != domain.AgentReadinessStale || len(previous.Diagnostics) != 1 || previous.CheckedAt != &checked {
		t.Fatalf("previous=%+v", previous)
	}
}
