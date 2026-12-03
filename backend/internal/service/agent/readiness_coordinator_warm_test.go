package agent

import (
	"context"
	"sync"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
)

func TestReadinessCoordinatorWarmDoesNotBlock(t *testing.T) {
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
	returned := make(chan struct{})
	go func() {
		coordinator.Warm()
		close(returned)
	}()
	select {
	case <-returned:
	case <-time.After(100 * time.Millisecond):
		t.Fatal("Warm blocked on native readiness work")
	}
	<-started
	close(release)
}

func TestReadinessCoordinatorFindInstalledIsBoundedAndDoesNotWaitForAuth(t *testing.T) {
	t.Parallel()
	daemonCtx, cancelDaemon := context.WithCancel(context.Background())
	defer cancelDaemon()
	slowRelease := make(chan struct{})
	installed := &readinessTestAgent{
		resolve: func(context.Context) (string, error) { return "/bin/codex", nil },
		auth: func(context.Context) (ports.AgentAuthStatus, error) {
			<-slowRelease
			return ports.AgentAuthStatusAuthorized, nil
		},
	}
	slow := &readinessTestAgent{
		resolve: func(ctx context.Context) (string, error) {
			select {
			case <-slowRelease:
				return "", ports.ErrAgentBinaryNotFound
			case <-ctx.Done():
				return "", ctx.Err()
			}
		},
		auth: func(context.Context) (ports.AgentAuthStatus, error) { return ports.AgentAuthStatusUnknown, nil },
	}
	coordinator := newReadinessCoordinator(readinessCoordinatorConfig{
		Agents: []ports.HarnessAgent{
			readinessHarness("codex", "Codex", installed),
			readinessHarness("slow", "Slow", slow),
		},
		Context: daemonCtx,
		Workers: 2,
	})

	found, ok := coordinator.FindInstalled(context.Background(), domain.AgentReadinessPurposeLaunch)
	if !ok || found.ID != "codex" {
		t.Fatalf("FindInstalled() = (%#v, %v), want Codex", found, ok)
	}
	if got := installed.authCalls.Load(); got != 0 {
		t.Fatalf("authentication checks = %d, want none in startup presence path", got)
	}
	close(slowRelease)
}

func TestReadinessCoordinatorFindInstalledDoesNotStarveLaterHarnesses(t *testing.T) {
	t.Parallel()
	daemonCtx, cancelDaemon := context.WithCancel(context.Background())
	defer cancelDaemon()
	release := make(chan struct{})
	defer close(release)
	agents := make([]ports.HarnessAgent, 0, 5)
	for _, id := range []string{"a", "b", "c", "d"} {
		slow := &readinessTestAgent{
			resolve: func(ctx context.Context) (string, error) {
				select {
				case <-release:
					return "", ports.ErrAgentBinaryNotFound
				case <-ctx.Done():
					return "", ctx.Err()
				}
			},
			auth: func(context.Context) (ports.AgentAuthStatus, error) {
				return ports.AgentAuthStatusUnknown, nil
			},
		}
		agents = append(agents, readinessHarness(id, id, slow))
	}
	installed := &readinessTestAgent{
		resolve: func(context.Context) (string, error) { return "/bin/z", nil },
		auth: func(context.Context) (ports.AgentAuthStatus, error) {
			return ports.AgentAuthStatusAuthorized, nil
		},
	}
	agents = append(agents, readinessHarness("z", "Z", installed))
	coordinator := newReadinessCoordinator(readinessCoordinatorConfig{
		Agents: agents, Context: daemonCtx, Workers: 4,
	})

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	found, ok := coordinator.FindInstalled(ctx, domain.AgentReadinessPurposeLaunch)
	if !ok || found.ID != "z" {
		t.Fatalf("FindInstalled() = (%#v, %v), want Z", found, ok)
	}
}

func TestReadinessCoordinatorWarmFinishesPresenceBeforeAuthentication(t *testing.T) {
	t.Parallel()
	installDone := make(chan struct{})
	authStarted := make(chan struct{})
	authRelease := make(chan struct{})
	agent := &readinessTestAgent{
		resolve: func(context.Context) (string, error) {
			select {
			case <-installDone:
			default:
				close(installDone)
			}
			return "/bin/codex", nil
		},
		auth: func(context.Context) (ports.AgentAuthStatus, error) {
			close(authStarted)
			<-authRelease
			return ports.AgentAuthStatusAuthorized, nil
		},
	}
	coordinator := newReadinessCoordinator(readinessCoordinatorConfig{
		Agents: []ports.HarnessAgent{readinessHarness("codex", "Codex", agent)},
	})
	coordinator.Warm()
	<-installDone
	<-authStarted

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	found, ok := coordinator.FindInstalled(ctx, domain.AgentReadinessPurposeLaunch)
	if !ok || found.ID != "codex" {
		t.Fatalf("FindInstalled() while auth is running = (%#v, %v), want cached Codex presence", found, ok)
	}
	close(authRelease)
}

func TestReadinessCoordinatorWarmSignalsAfterInstallationAndAuthentication(t *testing.T) {
	t.Parallel()
	installStarted := make(chan struct{})
	installRelease := make(chan struct{})
	authStarted := make(chan struct{})
	authRelease := make(chan struct{})
	agent := &readinessTestAgent{
		resolve: func(context.Context) (string, error) {
			close(installStarted)
			<-installRelease
			return "/bin/codex", nil
		},
		auth: func(context.Context) (ports.AgentAuthStatus, error) {
			close(authStarted)
			<-authRelease
			return ports.AgentAuthStatusAuthorized, nil
		},
	}
	coordinator := newReadinessCoordinator(readinessCoordinatorConfig{
		Agents: []ports.HarnessAgent{readinessHarness("codex", "Codex", agent)},
	})
	done := coordinator.Warm()
	<-installStarted
	select {
	case <-done:
		t.Fatal("warm completed before installation check")
	default:
	}
	close(installRelease)
	<-authStarted
	select {
	case <-done:
		t.Fatal("warm completed before authentication check")
	default:
	}
	close(authRelease)
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("warm completion was not signaled")
	}
}

func TestEnsureInstallationReadinessSeesExternalInstallWithoutAuthChecks(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	now := time.Unix(1_000, 0)
	installed := false
	agent := &readinessTestAgent{
		resolve: func(context.Context) (string, error) {
			mu.Lock()
			defer mu.Unlock()
			if !installed {
				return "", ports.ErrAgentBinaryNotFound
			}
			return "/usr/local/bin/codex", nil
		},
		auth: func(context.Context) (ports.AgentAuthStatus, error) { return ports.AgentAuthStatusAuthorized, nil },
	}
	coordinator := newReadinessCoordinator(readinessCoordinatorConfig{
		Agents: []ports.HarnessAgent{readinessHarness("codex", "Codex", agent)},
		Factory: func() []ports.HarnessAgent {
			return []ports.HarnessAgent{readinessHarness("codex", "Codex", agent)}
		},
		Now: func() time.Time {
			mu.Lock()
			defer mu.Unlock()
			return now
		},
	})
	svc := &Service{readiness: coordinator}
	state := func() domain.AgentInstallationState {
		got, err := svc.EnsureInstallationReadiness(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		return got.Agents[0].Installation.State
	}
	if got := state(); got != domain.AgentInstallationNotInstalled {
		t.Fatalf("first pass = %q, want not_installed", got)
	}
	// The user installs Codex outside Tallpine; the next periodic pass is hours later.
	mu.Lock()
	installed = true
	now = now.Add(6 * time.Hour)
	mu.Unlock()
	if got := state(); got != domain.AgentInstallationInstalled {
		t.Fatalf("later pass = %q, want installed", got)
	}
	if calls := agent.authCalls.Load(); calls != 0 {
		t.Fatalf("auth checks = %d, want none from an installation refresh", calls)
	}
}
