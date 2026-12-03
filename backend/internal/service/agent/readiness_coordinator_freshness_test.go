package agent

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
)

func TestReadinessCoordinatorSingleFlightAndCallerCancellation(t *testing.T) {
	t.Parallel()
	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	agent := &readinessTestAgent{
		resolve: func(ctx context.Context) (string, error) {
			once.Do(func() { close(started) })
			select {
			case <-release:
				return "/bin/codex", nil
			case <-ctx.Done():
				return "", ctx.Err()
			}
		},
		auth: func(context.Context) (ports.AgentAuthStatus, error) { return ports.AgentAuthStatusAuthorized, nil },
	}
	coordinator := newReadinessCoordinator(readinessCoordinatorConfig{
		Agents: []ports.HarnessAgent{readinessHarness("codex", "Codex", agent)},
		Factory: func() []ports.HarnessAgent {
			return []ports.HarnessAgent{readinessHarness("codex", "Codex", agent)}
		},
	})

	firstDone := make(chan error, 1)
	go func() {
		_, err := coordinator.Ensure(context.Background(), []string{"codex"}, domain.AgentReadinessPurposeLaunch)
		firstDone <- err
	}()
	<-started
	checking := coordinator.Snapshot()[0]
	if checking.Installation.Freshness != domain.AgentReadinessChecking || checking.Installation.ReasonCode != domain.AgentReadinessReasonChecking {
		t.Fatalf("checking snapshot = %#v", checking.Installation)
	}

	waiterCtx, cancel := context.WithCancel(context.Background())
	waiterDone := make(chan error, 1)
	go func() {
		_, err := coordinator.Ensure(waiterCtx, []string{"codex"}, domain.AgentReadinessPurposeLaunch)
		waiterDone <- err
	}()
	cancel()
	if err := <-waiterDone; !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled waiter error = %v, want context.Canceled", err)
	}
	close(release)
	if err := <-firstDone; err != nil {
		t.Fatalf("shared check failed after waiter canceled: %v", err)
	}
	if got := agent.resolveCalls.Load(); got != 1 {
		t.Fatalf("ResolveBinary calls = %d, want 1", got)
	}
}

func TestReadinessCoordinatorUsesPurposeSpecificFreshnessWindows(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 8, 28, 12, 0, 0, 0, time.UTC)
	agent := &readinessTestAgent{
		resolve: func(context.Context) (string, error) { return "/bin/codex", nil },
		auth:    func(context.Context) (ports.AgentAuthStatus, error) { return ports.AgentAuthStatusAuthorized, nil },
	}
	coordinator := newReadinessCoordinator(readinessCoordinatorConfig{
		Agents:     []ports.HarnessAgent{readinessHarness("codex", "Codex", agent)},
		Now:        func() time.Time { return now },
		DisplayTTL: 5 * time.Minute,
		LaunchTTL:  30 * time.Second,
	})
	if _, err := coordinator.Ensure(context.Background(), nil, domain.AgentReadinessPurposeDisplay); err != nil {
		t.Fatal(err)
	}
	now = now.Add(31 * time.Second)
	if _, err := coordinator.Ensure(context.Background(), nil, domain.AgentReadinessPurposeLaunch); err != nil {
		t.Fatal(err)
	}
	if got := agent.resolveCalls.Load(); got != 2 {
		t.Fatalf("launch checks after 31s = %d, want 2 total", got)
	}
	now = now.Add(31 * time.Second)
	if _, err := coordinator.Ensure(context.Background(), nil, domain.AgentReadinessPurposeDisplay); err != nil {
		t.Fatal(err)
	}
	if got := agent.resolveCalls.Load(); got != 2 {
		t.Fatalf("display checks inside 5m = %d, want cached result", got)
	}
	now = now.Add(5 * time.Minute)
	if _, err := coordinator.Ensure(context.Background(), nil, domain.AgentReadinessPurposeDisplay); err != nil {
		t.Fatal(err)
	}
	if got := agent.resolveCalls.Load(); got != 3 {
		t.Fatalf("display checks after 5m = %d, want recheck", got)
	}
}

func TestReadinessCoordinatorFailurePreservesKnownStateAndLaunchBypassesRetry(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 8, 28, 12, 0, 0, 0, time.UTC)
	var fail atomic.Bool
	agent := &readinessTestAgent{
		resolve: func(context.Context) (string, error) {
			if fail.Load() {
				return "", errors.New("secret token must not leak")
			}
			return "/bin/codex", nil
		},
		auth: func(context.Context) (ports.AgentAuthStatus, error) { return ports.AgentAuthStatusAuthorized, nil },
	}
	coordinator := newReadinessCoordinator(readinessCoordinatorConfig{
		Agents: []ports.HarnessAgent{readinessHarness("codex", "Codex", agent)},
		Factory: func() []ports.HarnessAgent {
			return []ports.HarnessAgent{readinessHarness("codex", "Codex", agent)}
		},
		Now:         func() time.Time { return now },
		DisplayTTL:  5 * time.Minute,
		LaunchTTL:   30 * time.Second,
		RetryDelays: []time.Duration{15 * time.Second, time.Minute, 5 * time.Minute},
	})
	initial, err := coordinator.Ensure(context.Background(), nil, domain.AgentReadinessPurposeLaunch)
	if err != nil {
		t.Fatal(err)
	}
	initialCheckedAt := initial[0].Installation.CheckedAt

	fail.Store(true)
	now = now.Add(31 * time.Second)
	failed, err := coordinator.Ensure(context.Background(), []string{"codex"}, domain.AgentReadinessPurposeLaunch)
	if err != nil {
		t.Fatal(err)
	}
	if failed[0].Installation.State != domain.AgentInstallationInstalled || failed[0].Installation.Freshness != domain.AgentReadinessStale {
		t.Fatalf("failed recheck installation = %#v, want stale installed", failed[0].Installation)
	}
	if failed[0].Installation.ReasonCode != domain.AgentReadinessReasonInstallCheckFailed {
		t.Fatalf("failure reason code = %q", failed[0].Installation.ReasonCode)
	}
	if failed[0].Installation.CheckedAt == nil || initialCheckedAt == nil || !failed[0].Installation.CheckedAt.Equal(*initialCheckedAt) {
		t.Fatalf("failure checkedAt = %v, want last successful %v", failed[0].Installation.CheckedAt, initialCheckedAt)
	}
	if failed[0].Installation.AttemptedAt == nil || !failed[0].Installation.AttemptedAt.Equal(now) {
		t.Fatalf("failure attemptedAt = %v, want latest attempt %v", failed[0].Installation.AttemptedAt, now)
	}
	if got := failed[0].Installation.Reason; got == "" || got == "secret token must not leak" {
		t.Fatalf("failure reason is not safe: %q", got)
	}

	before := agent.resolveCalls.Load()
	if _, err := coordinator.Ensure(context.Background(), []string{"codex"}, domain.AgentReadinessPurposeDisplay); err != nil {
		t.Fatal(err)
	}
	if agent.resolveCalls.Load() != before {
		t.Fatal("display ensure ignored retry delay")
	}
	if _, err := coordinator.Ensure(context.Background(), []string{"codex"}, domain.AgentReadinessPurposeLaunch); err != nil {
		t.Fatal(err)
	}
	if agent.resolveCalls.Load() != before+1 {
		t.Fatal("launch ensure did not bypass retry delay")
	}
}

func TestReadinessCoordinatorUsesFreshAdapterInstances(t *testing.T) {
	t.Parallel()
	var generations atomic.Int32
	factory := func() []ports.HarnessAgent {
		generations.Add(1)
		a := &readinessTestAgent{
			resolve: func(context.Context) (string, error) { return "/bin/codex", nil },
			auth:    func(context.Context) (ports.AgentAuthStatus, error) { return ports.AgentAuthStatusAuthorized, nil },
		}
		return []ports.HarnessAgent{readinessHarness("codex", "Codex", a)}
	}
	coordinator := newReadinessCoordinator(readinessCoordinatorConfig{
		Agents:  factory(),
		Factory: factory,
	})
	if _, err := coordinator.Ensure(context.Background(), nil, domain.AgentReadinessPurposeLaunch); err != nil {
		t.Fatal(err)
	}
	coordinator.Invalidate("codex", readinessInvalidateInstallation)
	if _, err := coordinator.Ensure(context.Background(), nil, domain.AgentReadinessPurposeLaunch); err != nil {
		t.Fatal(err)
	}
	if generations.Load() != 3 {
		t.Fatalf("factory calls = %d, want metadata plus one fresh instance per check", generations.Load())
	}
}

func TestReadinessCoordinatorBoundsBatchConcurrency(t *testing.T) {
	t.Parallel()
	const workerLimit = 2
	var active atomic.Int32
	var maximum atomic.Int32
	started := make(chan struct{}, 6)
	release := make(chan struct{})
	agents := make([]ports.HarnessAgent, 0, 6)
	for _, id := range []string{"a", "b", "c", "d", "e", "f"} {
		testAgent := &readinessTestAgent{
			resolve: func(context.Context) (string, error) {
				current := active.Add(1)
				defer active.Add(-1)
				for {
					previous := maximum.Load()
					if current <= previous || maximum.CompareAndSwap(previous, current) {
						break
					}
				}
				started <- struct{}{}
				<-release
				return "/bin/agent", nil
			},
			auth: func(context.Context) (ports.AgentAuthStatus, error) {
				return ports.AgentAuthStatusAuthorized, nil
			},
		}
		agents = append(agents, readinessHarness(id, id, testAgent))
	}
	coordinator := newReadinessCoordinator(readinessCoordinatorConfig{Agents: agents, Workers: workerLimit})
	done := make(chan error, 1)
	go func() {
		_, err := coordinator.Ensure(context.Background(), nil, domain.AgentReadinessPurposeDisplay)
		done <- err
	}()
	<-started
	<-started
	select {
	case <-started:
		t.Fatal("more checks started than the configured worker limit")
	case <-time.After(20 * time.Millisecond):
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if got := maximum.Load(); got != workerLimit {
		t.Fatalf("maximum concurrent checks = %d, want %d", got, workerLimit)
	}
}

func TestReadinessCoordinatorClassifiesTimeouts(t *testing.T) {
	t.Parallel()
	agent := &readinessTestAgent{
		resolve: func(ctx context.Context) (string, error) {
			<-ctx.Done()
			return "", ctx.Err()
		},
		auth: func(context.Context) (ports.AgentAuthStatus, error) { return ports.AgentAuthStatusUnknown, nil },
	}
	coordinator := newReadinessCoordinator(readinessCoordinatorConfig{
		Agents:         []ports.HarnessAgent{readinessHarness("codex", "Codex", agent)},
		InstallTimeout: 10 * time.Millisecond,
	})

	items, err := coordinator.Ensure(context.Background(), nil, domain.AgentReadinessPurposeDisplay)
	if err != nil {
		t.Fatal(err)
	}
	if got := items[0].Installation.ReasonCode; got != domain.AgentReadinessReasonInstallCheckTimeout {
		t.Fatalf("installation reason code = %q, want install_check_timeout", got)
	}
	if items[0].Installation.AttemptedAt == nil || items[0].Installation.CheckedAt != nil {
		t.Fatalf("timeout timestamps = %#v", items[0].Installation)
	}
	if got := agent.authCalls.Load(); got != 0 {
		t.Fatalf("authentication checks = %d, want none after installation timeout", got)
	}
}

func TestReadinessCoordinatorClassifiesAuthenticationTimeout(t *testing.T) {
	t.Parallel()
	for _, id := range []string{"codex", "opencode-v2"} {
		t.Run(id, func(t *testing.T) {
			agent := &readinessTestAgent{
				resolve: func(context.Context) (string, error) { return "/bin/" + id, nil },
				auth: func(ctx context.Context) (ports.AgentAuthStatus, error) {
					<-ctx.Done()
					return ports.AgentAuthStatusUnknown, ctx.Err()
				},
			}
			coordinator := newReadinessCoordinator(readinessCoordinatorConfig{
				Agents:      []ports.HarnessAgent{readinessHarness(id, id, agent)},
				AuthTimeout: 10 * time.Millisecond,
			})

			items, err := coordinator.Ensure(context.Background(), nil, domain.AgentReadinessPurposeDisplay)
			if err != nil {
				t.Fatal(err)
			}
			if got := items[0].Authentication.ReasonCode; got != domain.AgentReadinessReasonAuthCheckTimeout {
				t.Fatalf("authentication reason code = %q, want auth_check_timeout", got)
			}
			if items[0].Authentication.State != domain.AgentAuthenticationUnknown || items[0].Authentication.Freshness != domain.AgentReadinessStale {
				t.Fatalf("authentication timeout snapshot = %#v", items[0].Authentication)
			}
		})
	}
}

func TestReadinessCoordinatorJoinCompletesChecksMissingFromInFlightWork(t *testing.T) {
	t.Parallel()
	started := make(chan struct{})
	release := make(chan struct{})
	agent := &readinessTestAgent{
		resolve: func(context.Context) (string, error) {
			close(started)
			<-release
			return "/bin/codex", nil
		},
		auth: func(context.Context) (ports.AgentAuthStatus, error) {
			return ports.AgentAuthStatusAuthorized, nil
		},
	}
	coordinator := newReadinessCoordinator(readinessCoordinatorConfig{
		Agents: []ports.HarnessAgent{readinessHarness("codex", "Codex", agent)},
	})

	presenceDone := make(chan error, 1)
	go func() {
		_, err := coordinator.EnsureInstallation(context.Background(), []string{"codex"}, domain.AgentReadinessPurposeLaunch)
		presenceDone <- err
	}()
	<-started

	fullDone := make(chan error, 1)
	go func() {
		_, err := coordinator.Ensure(context.Background(), []string{"codex"}, domain.AgentReadinessPurposeLaunch)
		fullDone <- err
	}()
	close(release)
	if err := <-presenceDone; err != nil {
		t.Fatal(err)
	}
	if err := <-fullDone; err != nil {
		t.Fatal(err)
	}
	if got := agent.resolveCalls.Load(); got != 1 {
		t.Fatalf("installation checks = %d, want shared check", got)
	}
	if got := agent.authCalls.Load(); got != 1 {
		t.Fatalf("authentication checks = %d, want follow-up auth check", got)
	}
}

func TestReadinessCoordinatorNormalWaitsForPresenceOnlyCheck(t *testing.T) {
	t.Parallel()
	agent := &blockingPresenceAgent{
		presenceStarted: make(chan struct{}),
		releasePresence: make(chan struct{}),
	}
	coordinator := newReadinessCoordinator(readinessCoordinatorConfig{
		Agents: []ports.HarnessAgent{readinessHarness("goose", "Goose", agent)},
	})
	coordinator.Invalidate("goose", readinessInvalidateInstallation)
	var releaseOnce sync.Once
	releasePresence := func() { releaseOnce.Do(func() { close(agent.releasePresence) }) }
	t.Cleanup(releasePresence)

	go func() {
		_, _ = coordinator.ensureMode(
			context.Background(),
			[]string{"goose"},
			domain.AgentReadinessPurposeLaunch,
			readinessInvalidateInstallation,
			true,
		)
	}()
	select {
	case <-agent.presenceStarted:
	case <-time.After(500 * time.Millisecond):
		t.Fatal("presence-only check did not start")
	}

	findWaiting := make(chan struct{})
	findDone := make(chan error, 1)
	go func() {
		_, err := coordinator.ensureOne(
			&readinessWaitContext{Context: context.Background(), waiting: findWaiting},
			"goose",
			domain.AgentReadinessPurposeLaunch,
			readinessInvalidateInstallation,
			true,
		)
		findDone <- err
	}()
	select {
	case <-findWaiting:
	case <-time.After(500 * time.Millisecond):
		t.Fatal("FindInstalled caller did not reach the presence wait")
	}

	normalWaiting := make(chan struct{})
	normalDone := make(chan error, 1)
	go func() {
		_, err := coordinator.ensureOne(
			&readinessWaitContext{Context: context.Background(), waiting: normalWaiting},
			"goose",
			domain.AgentReadinessPurposeDisplay,
			readinessInvalidateInstallation,
			false,
		)
		normalDone <- err
	}()
	select {
	case <-normalWaiting:
	case <-time.After(500 * time.Millisecond):
		t.Fatal("normal caller did not reach the presence wait")
	}

	releasePresence()
	findTimeout := time.After(500 * time.Millisecond)
	select {
	case err := <-findDone:
		if err != nil {
			t.Fatalf("FindInstalled presence check: %v", err)
		}
	case <-findTimeout:
		t.Fatal("FindInstalled presence check did not finish after release")
	}
	normalTimeout := time.After(500 * time.Millisecond)
	select {
	case err := <-normalDone:
		if err != nil {
			t.Fatalf("normal check: %v", err)
		}
	case <-normalTimeout:
		t.Fatal("normal check did not finish after presence release")
	}
	if got := agent.presenceCalls.Load(); got != 1 {
		t.Fatalf("presence checks = %d, want one shared check", got)
	}
	if got := agent.normalResolveCalls.Load(); got != 1 {
		t.Fatalf("normal Goose resolution calls = %d, want 1", got)
	}
	if agent.normalBeforePresence.Load() {
		t.Fatal("normal Goose resolution started before presence completion")
	}
}

func TestReadinessCoordinatorInvalidationDuringCheckRemainsStale(t *testing.T) {
	t.Parallel()
	started := make(chan struct{})
	release := make(chan struct{})
	var calls atomic.Int32
	agent := &readinessTestAgent{
		resolve: func(context.Context) (string, error) {
			if calls.Add(1) == 1 {
				close(started)
				<-release
			}
			return "/bin/codex", nil
		},
		auth: func(context.Context) (ports.AgentAuthStatus, error) {
			return ports.AgentAuthStatusAuthorized, nil
		},
	}
	coordinator := newReadinessCoordinator(readinessCoordinatorConfig{
		Agents: []ports.HarnessAgent{readinessHarness("codex", "Codex", agent)},
	})

	initialDone := make(chan error, 1)
	go func() {
		_, err := coordinator.Ensure(context.Background(), []string{"codex"}, domain.AgentReadinessPurposeLaunch)
		initialDone <- err
	}()
	<-started
	coordinator.Invalidate("codex", readinessInvalidateInstallation)
	recheckDone := make(chan error, 1)
	go func() {
		_, err := coordinator.Ensure(context.Background(), []string{"codex"}, domain.AgentReadinessPurposeLaunch)
		recheckDone <- err
	}()
	close(release)
	if err := <-initialDone; err != nil {
		t.Fatal(err)
	}
	if err := <-recheckDone; err != nil {
		t.Fatal(err)
	}
	if got := calls.Load(); got != 2 {
		t.Fatalf("installation checks = %d, want invalidation to trigger a second check", got)
	}
	if got := coordinator.Snapshot()[0].Installation.Freshness; got != domain.AgentReadinessFresh {
		t.Fatalf("installation freshness = %q, want fresh after recheck", got)
	}
}

func TestReadinessCoordinatorUsesConfiguredRetryBackoff(t *testing.T) {
	t.Parallel()
	daemonCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	now := time.Date(2026, 8, 28, 12, 0, 0, 0, time.UTC)
	agent := &readinessTestAgent{
		resolve: func(context.Context) (string, error) { return "", errors.New("probe failed") },
		auth:    func(context.Context) (ports.AgentAuthStatus, error) { return ports.AgentAuthStatusUnknown, nil },
	}
	delays := []time.Duration{15 * time.Second, time.Minute, 5 * time.Minute}
	coordinator := newReadinessCoordinator(readinessCoordinatorConfig{
		Agents:      []ports.HarnessAgent{readinessHarness("codex", "Codex", agent)},
		Context:     daemonCtx,
		Now:         func() time.Time { return now },
		RetryDelays: delays,
	})

	for attempt, wantDelay := range []time.Duration{delays[0], delays[1], delays[2], delays[2]} {
		if _, err := coordinator.Ensure(context.Background(), nil, domain.AgentReadinessPurposeLaunch); err != nil {
			t.Fatal(err)
		}
		coordinator.mu.Lock()
		gotDelay := coordinator.entries["codex"].nextRetryAt.Sub(now)
		coordinator.mu.Unlock()
		if gotDelay != wantDelay {
			t.Fatalf("attempt %d retry delay = %s, want %s", attempt+1, gotDelay, wantDelay)
		}
	}
}

func TestReadinessCoordinatorInvalidationTargetsOnlyRequiredObservation(t *testing.T) {
	t.Parallel()
	agent := &readinessTestAgent{
		resolve: func(context.Context) (string, error) { return "/bin/codex", nil },
		auth:    func(context.Context) (ports.AgentAuthStatus, error) { return ports.AgentAuthStatusAuthorized, nil },
	}
	coordinator := newReadinessCoordinator(readinessCoordinatorConfig{
		Agents: []ports.HarnessAgent{readinessHarness("codex", "Codex", agent)},
	})
	if _, err := coordinator.Ensure(context.Background(), nil, domain.AgentReadinessPurposeLaunch); err != nil {
		t.Fatal(err)
	}

	coordinator.Invalidate("codex", readinessInvalidateAuthentication)
	if _, err := coordinator.Ensure(context.Background(), nil, domain.AgentReadinessPurposeLaunch); err != nil {
		t.Fatal(err)
	}
	if got := agent.resolveCalls.Load(); got != 1 {
		t.Fatalf("installation checks = %d, want cached installation", got)
	}
	if got := agent.authCalls.Load(); got != 2 {
		t.Fatalf("authentication checks = %d, want targeted recheck", got)
	}
}

func TestReadinessCoordinatorRechecksAuthenticationAfterInstallTransition(t *testing.T) {
	t.Parallel()
	var installed atomic.Bool
	agent := &readinessTestAgent{
		resolve: func(context.Context) (string, error) {
			if !installed.Load() {
				return "", ports.ErrAgentBinaryNotFound
			}
			return "/bin/codex", nil
		},
		auth: func(context.Context) (ports.AgentAuthStatus, error) {
			return ports.AgentAuthStatusAuthorized, nil
		},
	}
	coordinator := newReadinessCoordinator(readinessCoordinatorConfig{
		Agents: []ports.HarnessAgent{readinessHarness("codex", "Codex", agent)},
	})

	initial, err := coordinator.Ensure(context.Background(), []string{"codex"}, domain.AgentReadinessPurposeLaunch)
	if err != nil {
		t.Fatal(err)
	}
	if got := initial[0].Installation.State; got != domain.AgentInstallationNotInstalled {
		t.Fatalf("initial installation state = %q, want not_installed", got)
	}
	if got := agent.authCalls.Load(); got != 0 {
		t.Fatalf("initial authentication checks = %d, want none", got)
	}

	installed.Store(true)
	coordinator.Invalidate("codex", readinessInvalidateInstallation)
	updated, err := coordinator.Ensure(context.Background(), []string{"codex"}, domain.AgentReadinessPurposeLaunch)
	if err != nil {
		t.Fatal(err)
	}
	if got := updated[0].Authentication.State; got != domain.AgentAuthenticationAuthorized {
		t.Fatalf("authentication state after install = %q, want authorized", got)
	}
	if got := agent.authCalls.Load(); got != 1 {
		t.Fatalf("authentication checks after install = %d, want 1", got)
	}
}
