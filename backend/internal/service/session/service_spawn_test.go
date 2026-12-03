package session

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/apperr"
	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
)

// TestCleanupMapsManagerResult: the service forwards both reclaimed and
// skipped sessions, with non-nil slices so the wire shape stays stable.
func TestCleanupMapsManagerResult(t *testing.T) {
	t.Parallel()

	svc := &Service{manager: &fakeCommander{}}
	out, err := svc.Cleanup(context.Background(), "mer")
	if err != nil {
		t.Fatalf("Cleanup: %v", err)
	}
	if len(out.Cleaned) != 1 || out.Cleaned[0] != "mer-1" {
		t.Fatalf("cleaned = %#v", out.Cleaned)
	}
	if len(out.Skipped) != 1 || out.Skipped[0].SessionID != "mer-2" || out.Skipped[0].Reason != "workspace has uncommitted changes" {
		t.Fatalf("skipped = %#v", out.Skipped)
	}
}

func TestTeardownProjectKillsActiveSessionsThenCleansProject(t *testing.T) {
	t.Parallel()

	st := newFakeStore()
	st.sessions["mer-1"] = domain.SessionRecord{ID: "mer-1", ProjectID: "mer"}
	st.sessions["mer-2"] = domain.SessionRecord{ID: "mer-2", ProjectID: "mer", IsTerminated: true}
	st.sessions["other-1"] = domain.SessionRecord{ID: "other-1", ProjectID: "other"}
	fc := &fakeCommander{}
	svc := &Service{manager: fc, store: st}

	if err := svc.TeardownProject(context.Background(), "mer"); err != nil {
		t.Fatalf("TeardownProject: %v", err)
	}
	if len(fc.killed) != 1 || fc.killed[0] != "mer-1" {
		t.Fatalf("killed = %#v, want only mer-1", fc.killed)
	}
	if len(fc.cleanupProjects) != 1 || fc.cleanupProjects[0] != "mer" {
		t.Fatalf("cleanup projects = %#v, want [mer]", fc.cleanupProjects)
	}
}

// Project removal must tear live sessions down in parallel: the per-session
// cost (agent/runtime shutdown, controller teardown) dominates and is
// independent, which is exactly what makes removing a many-session project
// slow when kills run one after another. Stalling one session's kill must not
// delay the others.
func TestTeardownProjectKillsActiveSessionsConcurrently(t *testing.T) {
	t.Parallel()

	st := newFakeStore()
	st.sessions["mer-1"] = domain.SessionRecord{ID: "mer-1", ProjectID: "mer"}
	st.sessions["mer-2"] = domain.SessionRecord{ID: "mer-2", ProjectID: "mer"}
	st.sessions["other-1"] = domain.SessionRecord{ID: "other-1", ProjectID: "other"}
	mer1Entered := make(chan struct{})
	mer2Killed := make(chan struct{})
	releaseMer1 := make(chan struct{})
	fc := &fakeCommander{killFunc: func(id domain.SessionID) {
		switch id {
		case "mer-1":
			close(mer1Entered)
			<-releaseMer1
		case "mer-2":
			close(mer2Killed)
		}
	}}
	svc := &Service{manager: fc, store: st}

	done := make(chan error, 1)
	go func() { done <- svc.TeardownProject(context.Background(), "mer") }()

	select {
	case <-mer1Entered:
	case <-time.After(5 * time.Second):
		t.Fatal("kill of mer-1 never started")
	}
	select {
	case <-mer2Killed:
		// mer-2 was killed while mer-1's teardown was still blocked.
	case <-time.After(5 * time.Second):
		t.Fatal("kill of mer-2 waited for mer-1's teardown to finish; kills are serial, not parallel")
	}
	close(releaseMer1)
	if err := <-done; err != nil {
		t.Fatalf("TeardownProject: %v", err)
	}

	fc.killMu.Lock()
	killed := append([]domain.SessionID(nil), fc.killed...)
	fc.killMu.Unlock()
	if len(killed) != 2 {
		t.Fatalf("killed = %#v, want mer-1 and mer-2", killed)
	}
	for _, id := range killed {
		if id != "mer-1" && id != "mer-2" {
			t.Fatalf("unexpected session killed: %s", id)
		}
	}
	if len(fc.cleanupProjects) != 1 || fc.cleanupProjects[0] != "mer" {
		t.Fatalf("cleanup projects = %#v, want [mer]", fc.cleanupProjects)
	}
}

func TestTeardownProjectStopsOnKillError(t *testing.T) {
	t.Parallel()

	st := newFakeStore()
	st.sessions["mer-1"] = domain.SessionRecord{ID: "mer-1", ProjectID: "mer"}
	boom := errors.New("boom")
	fc := &fakeCommander{killErr: boom}
	svc := &Service{manager: fc, store: st}

	err := svc.TeardownProject(context.Background(), "mer")
	if !errors.Is(err, boom) {
		t.Fatalf("TeardownProject err = %v, want boom", err)
	}
	if len(fc.cleanupProjects) != 0 {
		t.Fatalf("cleanup projects = %#v, want none after kill failure", fc.cleanupProjects)
	}
}

// TestSpawnUnknownProjectReturns404 covers Bug 1: an HTTP spawn for an
// unregistered projectId must surface PROJECT_NOT_FOUND (apperr.NotFound)
// BEFORE any session row is created, so no orphan terminated row is left
// behind under `--include-terminated`.
func TestSpawnUnknownProjectReturns404(t *testing.T) {
	t.Parallel()

	st := newFakeStore()
	fc := &fakeCommander{}
	svc := &Service{manager: fc, store: st}

	_, _, _, err := svc.Spawn(context.Background(), ports.SpawnConfig{ProjectID: "ghost", Kind: domain.KindWorker})
	var e *apperr.Error
	if !errors.As(err, &e) || e.Kind != apperr.KindNotFound || e.Code != "PROJECT_NOT_FOUND" {
		t.Fatalf("err = %v, want apperr.NotFound PROJECT_NOT_FOUND", err)
	}
	if fc.spawned {
		t.Fatal("manager.Spawn must NOT be invoked for an unknown project")
	}
}

func TestSpawnStandaloneWorkerDoesNotRequireProject(t *testing.T) {
	t.Parallel()

	st := newFakeStore()
	fc := &fakeCommander{spawnRecord: domain.SessionRecord{
		ID: "standalone-1", Kind: domain.KindWorker, Harness: domain.HarnessCodex,
	}}
	svc := &Service{manager: fc, store: st}

	session, _, _, err := svc.Spawn(context.Background(), ports.SpawnConfig{
		Kind:    domain.KindWorker,
		Harness: domain.HarnessCodex,
		Prompt:  "Research release options",
	})
	if err != nil {
		t.Fatalf("Spawn standalone: %v", err)
	}
	if session.ID != "standalone-1" || session.ProjectID != "" {
		t.Fatalf("standalone session = %#v", session)
	}
	if fc.spawnedCfg.ProjectID != "" || fc.spawnedCfg.Kind != domain.KindWorker {
		t.Fatalf("manager config = %#v", fc.spawnedCfg)
	}
}

func TestSpawnStandaloneRejectsProjectFeatures(t *testing.T) {
	t.Parallel()

	for _, cfg := range []ports.SpawnConfig{
		{Kind: domain.KindOrchestrator, Harness: domain.HarnessCodex},
		{Kind: domain.KindWorker, Harness: domain.HarnessCodex, Branch: "feature/x"},
		{Kind: domain.KindWorker, Harness: domain.HarnessCodex, IssueID: "42"},
		{Kind: domain.KindWorker},
	} {
		fc := &fakeCommander{}
		svc := &Service{manager: fc, store: newFakeStore()}
		if _, _, _, err := svc.Spawn(context.Background(), cfg); err == nil {
			t.Fatalf("Spawn(%#v) succeeded, want validation error", cfg)
		}
		if fc.spawned {
			t.Fatalf("manager called for invalid standalone config %#v", cfg)
		}
	}
}

func TestSpawnBlocksDefinitelyMissingHarnessBeforeManager(t *testing.T) {
	t.Parallel()

	st := newFakeStore()
	st.projects["mer"] = domain.ProjectRecord{ID: "mer"}
	fc := &fakeCommander{}
	readiness := &fakeAgentReadiness{snapshot: domain.AgentReadinessSnapshot{
		ID: "codex", Installation: domain.AgentInstallationObservation{State: domain.AgentInstallationNotInstalled},
		Authentication: domain.AgentAuthenticationObservation{State: domain.AgentAuthenticationUnknown},
	}}
	svc := NewWithDeps(Deps{Manager: fc, Store: st, AgentReadiness: readiness})

	_, _, _, err := svc.Spawn(context.Background(), ports.SpawnConfig{ProjectID: "mer", Kind: domain.KindWorker, Harness: "codex"})
	var apiError *apperr.Error
	if !errors.As(err, &apiError) || apiError.Code != "AGENT_BINARY_NOT_FOUND" {
		t.Fatalf("Spawn error = %v, want AGENT_BINARY_NOT_FOUND", err)
	}
	if fc.spawnCalls != 0 {
		t.Fatal("manager.Spawn ran before a definitely-missing harness was blocked")
	}
	if readiness.calls != 1 || readiness.purpose != domain.AgentReadinessPurposeLaunch {
		t.Fatalf("readiness call = count %d purpose %q", readiness.calls, readiness.purpose)
	}
}

func TestSpawnProjectClaudeGatewayTreatsGlobalUnauthorizedAsAdvisory(t *testing.T) {
	t.Parallel()

	st := newFakeStore()
	st.projects["mer"] = domain.ProjectRecord{
		ID: "mer",
		Config: domain.ProjectConfig{Env: map[string]string{
			"ANTHROPIC_BASE_URL": "https://gateway.example",
			"ANTHROPIC_API_KEY":  "project-fixture-key",
		}},
	}
	fc := &fakeCommander{}
	readiness := &fakeAgentReadiness{snapshot: domain.AgentReadinessSnapshot{
		ID: "claude-code", Installation: domain.AgentInstallationObservation{State: domain.AgentInstallationInstalled},
		Authentication: domain.AgentAuthenticationObservation{
			State: domain.AgentAuthenticationUnauthorized, Freshness: domain.AgentReadinessFresh,
		},
	}}
	svc := NewWithDeps(Deps{Manager: fc, Store: st, AgentReadiness: readiness})

	if _, _, _, err := svc.Spawn(context.Background(), ports.SpawnConfig{ProjectID: "mer", Kind: domain.KindWorker, Harness: domain.HarnessClaudeCode}); err != nil {
		t.Fatalf("Spawn: %v", err)
	}
	if fc.spawnCalls != 1 {
		t.Fatalf("manager.Spawn calls = %d, want project-aware launch to remain authoritative", fc.spawnCalls)
	}
}

func TestSpawnStillRejectsFreshUnauthorizedCodexAccount(t *testing.T) {
	t.Parallel()

	st := newFakeStore()
	st.projects["mer"] = domain.ProjectRecord{ID: "mer"}
	fc := &fakeCommander{}
	readiness := &fakeAgentReadiness{snapshot: domain.AgentReadinessSnapshot{
		ID: "codex", Installation: domain.AgentInstallationObservation{State: domain.AgentInstallationInstalled},
		Authentication: domain.AgentAuthenticationObservation{
			State: domain.AgentAuthenticationUnauthorized, Freshness: domain.AgentReadinessFresh,
		},
	}}
	svc := NewWithDeps(Deps{Manager: fc, Store: st, AgentReadiness: readiness})

	_, _, _, err := svc.Spawn(context.Background(), ports.SpawnConfig{ProjectID: "mer", Kind: domain.KindWorker, Harness: domain.HarnessCodex})
	var apiError *apperr.Error
	if !errors.As(err, &apiError) || apiError.Code != "CODEX_ACCOUNT_AUTH_UNVERIFIED" {
		t.Fatalf("Spawn error = %v, want CODEX_ACCOUNT_AUTH_UNVERIFIED", err)
	}
	if fc.spawnCalls != 0 {
		t.Fatalf("manager.Spawn calls = %d, want fresh unauthorized Codex account blocked", fc.spawnCalls)
	}
}

// The readiness gate reads the computer's own Codex login. A task that will run
// on a saved account does not use that login, so its state is not a reason to
// refuse; the launch checks the account it runs on.
func TestSpawnOnASavedCodexAccountIgnoresTheComputersLogin(t *testing.T) {
	t.Parallel()

	st := newFakeStore()
	st.projects["mer"] = domain.ProjectRecord{ID: "mer"}
	fc := &fakeCommander{}
	readiness := &fakeAgentReadiness{snapshot: domain.AgentReadinessSnapshot{
		ID: "codex", Installation: domain.AgentInstallationObservation{State: domain.AgentInstallationInstalled},
		Authentication: domain.AgentAuthenticationObservation{
			State: domain.AgentAuthenticationUnauthorized, Freshness: domain.AgentReadinessFresh,
		},
	}}
	svc := NewWithDeps(Deps{Manager: fc, Store: st, AgentReadiness: readiness})
	var asked []string
	svc.SetComputerLoginCheck(func(_ context.Context, harness domain.AgentHarness, accountID string) bool {
		asked = append(asked, string(harness)+":"+accountID)
		return false
	})

	if _, _, _, err := svc.Spawn(context.Background(), ports.SpawnConfig{ProjectID: "mer", Kind: domain.KindWorker, Harness: domain.HarnessCodex}); err != nil {
		t.Fatalf("Spawn: %v", err)
	}
	if fc.spawnCalls != 1 || len(asked) != 1 || asked[0] != "codex:" {
		t.Fatalf("spawn calls = %d, asked %v; want the saved default to launch", fc.spawnCalls, asked)
	}
}

func TestSpawnInvalidatesReadinessAfterTypedLaunchFailure(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name             string
		err              error
		wantInstallation bool
		wantAuth         bool
	}{
		{name: "binary missing", err: ports.ErrAgentBinaryNotFound, wantInstallation: true},
		{name: "auth required", err: ports.ErrChatAuthRequired, wantAuth: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			st := newFakeStore()
			st.projects["mer"] = domain.ProjectRecord{ID: "mer"}
			fc := &fakeCommander{spawnErr: tt.err}
			readiness := &fakeAgentReadiness{snapshot: domain.AgentReadinessSnapshot{
				ID: "codex", Installation: domain.AgentInstallationObservation{State: domain.AgentInstallationInstalled},
				Authentication: domain.AgentAuthenticationObservation{State: domain.AgentAuthenticationAuthorized},
			}}
			svc := NewWithDeps(Deps{Manager: fc, Store: st, AgentReadiness: readiness})

			_, _, _, _ = svc.Spawn(context.Background(), ports.SpawnConfig{ProjectID: "mer", Kind: domain.KindWorker, Harness: "codex"})
			if got := len(readiness.installationInvalidated) == 1; got != tt.wantInstallation {
				t.Fatalf("installation invalidated = %v, want %v", got, tt.wantInstallation)
			}
			if got := len(readiness.authInvalidated) == 1; got != tt.wantAuth {
				t.Fatalf("auth invalidated = %v, want %v", got, tt.wantAuth)
			}
			if len(readiness.rechecks) != 1 || readiness.rechecks[0] != "codex" {
				t.Fatalf("rechecks = %#v, want codex", readiness.rechecks)
			}
		})
	}
}

// A spawn whose request budget runs out before it extends it (its project's
// Setup steps) timed out; it is not a cancellation by the client.
func TestSpawnReportsTimeoutWhenTheBaseRequestBudgetRunsOut(t *testing.T) {
	t.Parallel()

	st := newFakeStore()
	st.projects["mer"] = domain.ProjectRecord{ID: "mer"}
	svc := NewWithDeps(Deps{Manager: &fakeCommander{spawnWaitsForCtx: true}, Store: st, Clock: func() time.Time { return time.Unix(1700000000, 0).UTC() }})
	ctx, _, release := ports.NewSpawnRequestContext(context.Background(), 20*time.Millisecond)
	defer release()

	_, _, _, err := svc.Spawn(ctx, ports.SpawnConfig{ProjectID: "mer", Kind: domain.KindWorker, Harness: domain.HarnessCodex})
	var e *apperr.Error
	if !errors.As(err, &e) || e.Code != "SPAWN_TIMEOUT" {
		t.Fatalf("Spawn error = %v, want SPAWN_TIMEOUT", err)
	}
	for _, hint := range []string{"heavy load", "TALLPINE_SPAWN_TIMEOUT", "TALLPINE_TMUX_COMMAND_TIMEOUT"} {
		if !strings.Contains(e.Message, hint) {
			t.Fatalf("SPAWN_TIMEOUT message %q missing hint %q", e.Message, hint)
		}
	}
}

func TestDelegateTaskPassesAttachmentsToSpawnConfig(t *testing.T) {
	t.Parallel()

	st := newFakeStore()
	st.projects["mer"] = domain.ProjectRecord{ID: "mer"}
	fc := &fakeCommander{}
	svc := NewWithDeps(Deps{Manager: fc, Store: st})
	// This test only inspects the worker spawn. Keep asynchronous title
	// refinement from issuing a second Spawn against the recording fake.
	svc.runBackground = func(func()) {}

	_, err := svc.DelegateTask(context.Background(), DelegateTaskInput{
		ProjectID:      "mer",
		Brief:          "Use the attached image.",
		RequestedAgent: domain.HarnessCodex,
		Attachments: []ports.SpawnAttachment{
			{Ext: ".png", Data: []byte{1, 2, 3}},
		},
	})
	if err != nil {
		t.Fatalf("DelegateTask: %v", err)
	}
	if !fc.spawned {
		t.Fatal("DelegateTask did not call Spawn")
	}
	if fc.spawnedCfg.ProjectID != "mer" || fc.spawnedCfg.Kind != domain.KindWorker {
		t.Fatalf("spawned cfg identity = %#v", fc.spawnedCfg)
	}
	if fc.spawnedCfg.Harness != domain.HarnessCodex || fc.spawnedCfg.Prompt != "Use the attached image." {
		t.Fatalf("spawned cfg fields = %#v", fc.spawnedCfg)
	}
	if len(fc.spawnedCfg.Attachments) != 1 {
		t.Fatalf("attachments = %#v, want one", fc.spawnedCfg.Attachments)
	}
	if got := fc.spawnedCfg.Attachments[0]; got.Ext != ".png" || string(got.Data) != "\x01\x02\x03" {
		t.Fatalf("attachment = %#v, want decoded png", got)
	}
}
