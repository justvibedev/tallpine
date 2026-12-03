package sessionmanager

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
	browsersvc "tallpine.eu/tallpine/backend/internal/service/browser"
)

// deferredBackground captures the asynchronous half so a test can inspect the
// state the API answered with before the background work runs.
func deferredBackground(m *Manager) *[]func() {
	deferred := &[]func(){}
	m.runBackground = func(work func()) { *deferred = append(*deferred, work) }
	return deferred
}

func asyncChatSpawnConfig(prompt string) ports.SpawnConfig {
	return ports.SpawnConfig{
		ProjectID:     chatTestProject,
		Kind:          domain.KindWorker,
		Harness:       domain.HarnessCodex,
		Prompt:        prompt,
		RequestedMode: domain.SessionModeChat,
		Async:         true,
	}
}

type blockingWorkspacePublishStore struct {
	*fakeStore
	entered chan context.Context
	release chan struct{}
}

type failReadyProvisionStore struct {
	*fakeStore
	failed bool
}

func (s *failReadyProvisionStore) SetSessionProvisionState(ctx context.Context, id domain.SessionID, state domain.SessionProvisionState, message string, now time.Time) (bool, error) {
	if state == domain.SessionProvisionReady && !s.failed {
		s.failed = true
		return false, errors.New("ready write failed")
	}
	return s.fakeStore.SetSessionProvisionState(ctx, id, state, message, now)
}

type countingHarnessUseGate struct{ active int }

func (g *countingHarnessUseGate) TryBeginHarnessUse(domain.AgentHarness) (func(), bool) {
	g.active++
	return func() { g.active-- }, true
}

func (s *blockingWorkspacePublishStore) SetSessionProvisionedWorkspace(
	ctx context.Context,
	id domain.SessionID,
	branch, workspacePath, workspaceRepoPath string,
	now time.Time,
) (bool, error) {
	s.entered <- ctx
	<-s.release
	return s.fakeStore.SetSessionProvisionedWorkspace(ctx, id, branch, workspacePath, workspaceRepoPath, now)
}

// The point of the asynchronous path: the caller gets an addressable session
// before the expensive work starts, and the opening prompt is already in the
// durable queue rather than waiting on a controller that does not exist.
func TestSpawnAsyncChat_AnswersBeforeWorkspaceAndController(t *testing.T) {
	t.Parallel()

	testAsyncChatAnswersBeforeWorkspaceAndController(t, domain.KindWorker)
}

func testAsyncChatAnswersBeforeWorkspaceAndController(t *testing.T, kind domain.SessionKind) {
	launcher := &recordingLauncher{}
	m, st, rt := newChatManager(launcher)
	m.browserCapabilities = browsersvc.NewAuthority()
	deferred := deferredBackground(m)
	ws := m.workspace.(*fakeWorkspace)

	cfg := asyncChatSpawnConfig("do the thing")
	cfg.Kind = kind
	if kind == domain.KindOrchestrator {
		cfg.RequestedMode = ""
	}
	rec, _, _, err := m.Spawn(context.Background(), cfg)
	if err != nil {
		t.Fatalf("spawn: %v", err)
	}
	if rec.Mode != domain.SessionModeChat || rec.ProvisionState != domain.SessionProvisionProvisioning {
		t.Fatalf("provision state = %q, want provisioning", rec.ProvisionState)
	}
	if rec.Metadata.WorkspacePath != "" {
		t.Fatalf("workspace path = %q, want none yet", rec.Metadata.WorkspacePath)
	}
	if ws.lastCfg.SessionID != "" {
		t.Fatal("workspace was created before the caller was answered")
	}
	if len(launcher.started) != 0 {
		t.Fatal("controller started before the caller was answered")
	}
	if got := launcher.queued; len(got) != 1 || got[0] != "do the thing" {
		t.Fatalf("queued = %v, want the opening prompt", got)
	}
	if rt.created != 0 {
		t.Fatal("chat spawn touched the terminal runtime")
	}

	if len(*deferred) != 1 {
		t.Fatalf("background work = %d, want 1", len(*deferred))
	}
	(*deferred)[0]()

	if ws.lastCfg.SessionID != rec.ID {
		t.Fatalf("workspace session = %q, want %q", ws.lastCfg.SessionID, rec.ID)
	}
	if len(launcher.started) != 1 {
		t.Fatalf("controllers started = %d, want 1", len(launcher.started))
	}
	if got := launcher.drained; len(got) != 1 || got[0] != rec.ID {
		t.Fatalf("drained = %v, want %q", got, rec.ID)
	}
	// The queue owns delivery. Sending the prompt again here would run the
	// user's brief twice.
	if len(launcher.turns) != 0 {
		t.Fatalf("prompt was also sent directly: %v", launcher.turns)
	}
	if got := st.sessions[rec.ID].ProvisionState; got != domain.SessionProvisionReady {
		t.Fatalf("provision state after start = %q, want ready", got)
	}
}

func TestSpawnAsyncChatPreservesForegroundEffortDuringBackgroundTitle(t *testing.T) {
	t.Parallel()

	for _, prepared := range []bool{false, true} {
		name := "fresh"
		if prepared {
			name = "prepared"
		}
		t.Run(name, func(t *testing.T) {
			launcher := &recordingLauncher{}
			m, st, _ := newChatManager(launcher)
			m.dataDir = t.TempDir()
			m.browserCapabilities = browsersvc.NewAuthority()
			deferred := deferredBackground(m)
			project := st.projects[string(chatTestProject)]
			project.Config.AgentConfig.Effort = "high"
			project.Config.Worker.Harness = domain.HarnessCodex
			st.projects[string(chatTestProject)] = project

			cfg := asyncChatSpawnConfig("do the thing")
			if prepared {
				token, err := m.PrepareTaskWorkspace(context.Background(), project)
				if err != nil {
					t.Fatal(err)
				}
				(*deferred)[0]()
				cfg.TaskPreparation = token
			}
			rec, _, _, err := m.Spawn(context.Background(), cfg)
			if err != nil {
				t.Fatal(err)
			}
			if rec.Metadata.Effort != "high" {
				t.Fatalf("effort before controller start = %q, want high", rec.Metadata.Effort)
			}
			if _, err := m.RunBackgroundTask(context.Background(), rec.ID, "title only", "do the thing"); err != nil {
				t.Fatal(err)
			}
			if len(launcher.background) != 1 || launcher.background[0].Effort != "" {
				t.Fatalf("background title task = %#v, want provider-advertised effort", launcher.background)
			}
			if st.sessions[rec.ID].Metadata.Effort != "high" {
				t.Fatal("background task changed the foreground effort")
			}
		})
	}
}

func TestAsyncChatSpawnHoldsHarnessGateThroughControllerStart(t *testing.T) {
	t.Parallel()

	launcher := &recordingLauncher{}
	m, _, _ := newChatManager(launcher)
	m.browserCapabilities = browsersvc.NewAuthority()
	deferred := deferredBackground(m)
	gate := &countingHarnessUseGate{}
	m.SetHarnessUseGate(gate)

	if _, _, _, err := m.Spawn(context.Background(), asyncChatSpawnConfig("do the thing")); err != nil {
		t.Fatal(err)
	}
	if gate.active != 1 {
		t.Fatalf("harness uses before background start = %d, want 1", gate.active)
	}
	(*deferred)[0]()
	if len(launcher.started) != 1 || gate.active != 0 {
		t.Fatalf("controller starts = %d, harness uses after start = %d", len(launcher.started), gate.active)
	}
}

// A start that fails after the API answered must leave the session — and the
// messages queued into it — in place, with a reason the user can read.
func TestSpawnAsyncChat_FailedStartKeepsSessionAndReason(t *testing.T) {
	t.Parallel()

	launcher := &recordingLauncher{}
	m, st, _ := newChatManager(launcher)
	m.browserCapabilities = browsersvc.NewAuthority()
	deferred := deferredBackground(m)
	ws := m.workspace.(*fakeWorkspace)
	ws.createErr = errors.New("branch already checked out")

	rec, _, _, err := m.Spawn(context.Background(), asyncChatSpawnConfig("do the thing"))
	if err != nil {
		t.Fatalf("spawn: %v", err)
	}
	(*deferred)[0]()

	stored, ok := st.sessions[rec.ID]
	if !ok {
		t.Fatal("failed start deleted the session the user is looking at")
	}
	if stored.ProvisionState != domain.SessionProvisionFailed {
		t.Fatalf("provision state = %q, want failed", stored.ProvisionState)
	}
	if !strings.Contains(stored.ProvisionError, "branch already checked out") {
		t.Fatalf("provision error = %q, want the workspace failure", stored.ProvisionError)
	}
	if len(launcher.started) != 0 {
		t.Fatal("controller started despite the workspace failing")
	}
}

// The spawn answered success before the agent started, so a start that gives
// up afterwards must be announced; otherwise the caller waits on a dead session.
func TestSpawnAsyncChat_FailedAgentStartIsAnnounced(t *testing.T) {
	t.Parallel()

	launcher := &recordingLauncher{startErr: errors.New("ACP session/new timed out after 1m0s")}
	m, st, _ := newChatManager(launcher)
	m.browserCapabilities = browsersvc.NewAuthority()
	deferred := deferredBackground(m)
	type announcement struct {
		id     domain.SessionID
		reason string
		state  domain.SessionProvisionState
	}
	var got []announcement
	m.SetStartFailureObserver(func(id domain.SessionID, reason string) {
		got = append(got, announcement{id, reason, st.sessions[id].ProvisionState})
	})

	rec, _, _, err := m.Spawn(context.Background(), asyncChatSpawnConfig("do the thing"))
	if err != nil {
		t.Fatalf("spawn: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("announced %d failures before the start ran", len(got))
	}
	(*deferred)[0]()

	if len(got) != 1 || got[0].id != rec.ID || !strings.Contains(got[0].reason, "session/new timed out") {
		t.Fatalf("announcements = %+v, want one for %s with the start error", got, rec.ID)
	}
	if got[0].state != domain.SessionProvisionFailed {
		t.Fatalf("provision state when announced = %q, want failed already recorded", got[0].state)
	}
}

func TestSpawnAsyncChat_SuccessfulStartIsNotAnnounced(t *testing.T) {
	t.Parallel()

	launcher := &recordingLauncher{}
	m, _, _ := newChatManager(launcher)
	m.browserCapabilities = browsersvc.NewAuthority()
	deferred := deferredBackground(m)
	announced := 0
	m.SetStartFailureObserver(func(domain.SessionID, string) { announced++ })

	if _, _, _, err := m.Spawn(context.Background(), asyncChatSpawnConfig("do the thing")); err != nil {
		t.Fatalf("spawn: %v", err)
	}
	(*deferred)[0]()
	if announced != 0 {
		t.Fatalf("announced %d failures for a start that succeeded", announced)
	}
}

func TestSpawnAsyncChat_DrainFailureLeavesRetryableSession(t *testing.T) {
	t.Parallel()

	launcher := &recordingLauncher{drainErr: errors.New("controller stopped before dispatch")}
	m, st, _ := newChatManager(launcher)
	m.browserCapabilities = browsersvc.NewAuthority()
	deferred := deferredBackground(m)
	rec, _, _, err := m.Spawn(context.Background(), asyncChatSpawnConfig("do the thing"))
	if err != nil {
		t.Fatal(err)
	}
	(*deferred)[0]()
	stored := st.sessions[rec.ID]
	if stored.ProvisionState != domain.SessionProvisionFailed || !strings.Contains(stored.ProvisionError, "controller stopped before dispatch") {
		t.Fatalf("drain failure left %+v, want failed session with retry reason", stored)
	}
	if len(launcher.stopped) != 1 || launcher.stopped[0] != rec.ID {
		t.Fatalf("stopped controllers = %v, want failed controller stopped", launcher.stopped)
	}
	if got := runningProvisionStep(stored.ProvisionSteps); got != domain.SessionProvisionStepAgent {
		t.Fatalf("failed step = %q, want agent", got)
	}
}

// recordingProvisionStepsStore keeps every checklist the start publishes.
type recordingProvisionStepsStore struct {
	*fakeStore
	published [][]domain.SessionProvisionStep
}

func (s *recordingProvisionStepsStore) SetSessionProvisionSteps(ctx context.Context, id domain.SessionID, steps []domain.SessionProvisionStep, now time.Time) error {
	s.published = append(s.published, append([]domain.SessionProvisionStep(nil), steps...))
	return s.fakeStore.SetSessionProvisionSteps(ctx, id, steps, now)
}

func runningProvisionStep(steps []domain.SessionProvisionStep) domain.SessionProvisionStepID {
	for _, step := range steps {
		if step.Status == domain.SessionProvisionStepRunning {
			return step.ID
		}
	}
	return ""
}

func TestSpawnOrchestratorPrefersAsyncChat(t *testing.T) {
	t.Parallel()

	testAsyncChatAnswersBeforeWorkspaceAndController(t, domain.KindOrchestrator)
}

func TestSpawnOrchestratorFallsBackToTerminalWhenChatUnsupported(t *testing.T) {
	t.Parallel()

	launcher := &recordingLauncher{preflightErr: ports.ErrChatUnsupported}
	m, _, rt := newChatManager(launcher)
	cfg := asyncChatSpawnConfig("")
	cfg.Kind = domain.KindOrchestrator
	cfg.RequestedMode = ""
	rec, _, _, err := m.Spawn(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	if rec.Mode != domain.SessionModeTUI || rt.created != 1 {
		t.Fatalf("mode/runtime = %s/%d", rec.Mode, rt.created)
	}
	if len(launcher.started) != 0 {
		t.Fatal("unsupported Chat launched a controller")
	}
}

func TestSpawnOrchestratorAsyncFailurePreservesSessionForRetry(t *testing.T) {
	t.Parallel()

	testResumeFailedAsyncChatSpawn(t, domain.KindOrchestrator)
}
