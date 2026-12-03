package session

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/apperr"
	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
)

func TestSpawnOrchestratorCleanRetiresActiveOrchestratorsBeforeSpawn(t *testing.T) {
	t.Parallel()

	st := newFakeStore()
	st.projects["mer"] = domain.ProjectRecord{ID: "mer"}
	// Two active orchestrators plus an unrelated worker and a terminated
	// orchestrator that must be left alone.
	st.sessions["mer-1"] = domain.SessionRecord{ID: "mer-1", ProjectID: "mer", Kind: domain.KindOrchestrator}
	st.sessions["mer-2"] = domain.SessionRecord{ID: "mer-2", ProjectID: "mer", Kind: domain.KindOrchestrator}
	st.sessions["mer-3"] = domain.SessionRecord{ID: "mer-3", ProjectID: "mer", Kind: domain.KindWorker}
	st.sessions["mer-4"] = domain.SessionRecord{ID: "mer-4", ProjectID: "mer", Kind: domain.KindOrchestrator, IsTerminated: true}

	fc := &fakeCommander{}
	svc := &Service{manager: fc, store: st}

	if _, err := svc.SpawnOrchestrator(context.Background(), "mer", true, "", ""); err != nil {
		t.Fatalf("SpawnOrchestrator: %v", err)
	}

	if len(fc.retired) != 2 {
		t.Fatalf("retired = %v, want the two active orchestrators", fc.retired)
	}
	if len(fc.sent) != 2 {
		t.Fatalf("retire notices = %v, want the two active orchestrators", fc.sent)
	}
	if !fc.spawned || fc.killsAtSpawn != 2 {
		t.Fatalf("spawn must run after both retirements: spawned=%v retirementsAtSpawn=%d", fc.spawned, fc.killsAtSpawn)
	}
	if len(fc.killed) != 0 {
		t.Fatalf("interactive Kill must not be used for replacement: killed=%v", fc.killed)
	}
}

func TestSpawnOrchestratorCleanContinuesWhenRetireNoticeFails(t *testing.T) {
	t.Parallel()

	st := newFakeStore()
	st.projects["mer"] = domain.ProjectRecord{ID: "mer"}
	st.sessions["mer-1"] = domain.SessionRecord{ID: "mer-1", ProjectID: "mer", Kind: domain.KindOrchestrator}
	fc := &fakeCommander{sendErr: errors.New("pane closed")}
	svc := &Service{manager: fc, store: st}

	if _, err := svc.SpawnOrchestrator(context.Background(), "mer", true, "", ""); err != nil {
		t.Fatalf("SpawnOrchestrator: %v", err)
	}
	if len(fc.retired) != 1 || fc.retired[0] != "mer-1" {
		t.Fatalf("retired = %v, want mer-1 despite retire notice failure", fc.retired)
	}
	if !fc.spawned {
		t.Fatal("replacement should still spawn when retire notice delivery fails")
	}
}

func TestSpawnOrchestratorCleanPreservesCancellationForReplacement(t *testing.T) {
	t.Parallel()

	st := newFakeStore()
	st.projects["mer"] = domain.ProjectRecord{ID: "mer"}
	st.sessions["mer-1"] = domain.SessionRecord{ID: "mer-1", ProjectID: "mer", Kind: domain.KindOrchestrator}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	fc := &fakeCommander{retireFunc: func(retireCtx context.Context, _ domain.SessionID) error {
		cancel()
		if err := retireCtx.Err(); err != nil {
			t.Fatalf("retirement must finish after request cancellation: %v", err)
		}
		return nil
	}}
	svc := &Service{manager: fc, store: st}
	if _, err := svc.SpawnOrchestrator(ctx, "mer", true, "", ""); err != nil {
		t.Fatal(err)
	}
	if fc.spawnCtx == nil || !errors.Is(fc.spawnCtx.Err(), context.Canceled) {
		t.Fatal("replacement spawn must receive the cancelled request context")
	}
}

// A clean replacement runs the retired orchestrator's Cleanup before the
// spawn extends the request's budget; the request used to die at its base
// budget while the Cleanup ran.
func TestSpawnOrchestratorCleanBudgetCoversTheRetiredOrchestratorsCleanup(t *testing.T) {
	t.Parallel()

	st := newFakeStore()
	st.projects["mer"] = domain.ProjectRecord{ID: "mer", Config: domain.ProjectConfig{PreRemove: []string{"make clean"}}}
	st.sessions["mer-1"] = domain.SessionRecord{ID: "mer-1", ProjectID: "mer", Kind: domain.KindOrchestrator}
	ctx, _, release := ports.NewSpawnRequestContext(context.Background(), 30*time.Millisecond)
	defer release()
	var spawnErr error
	fc := &fakeCommander{
		retireFunc: func(context.Context, domain.SessionID) error {
			time.Sleep(80 * time.Millisecond)
			return nil
		},
		spawnHook: func(ctx context.Context) { spawnErr = ctx.Err() },
	}
	svc := &Service{manager: fc, store: st}
	if _, err := svc.SpawnOrchestrator(ctx, "mer", true, "", ""); err != nil {
		t.Fatal(err)
	}
	if spawnErr != nil {
		t.Fatalf("replacement spawn context Err() = %v, want live after the retirement's Cleanup", spawnErr)
	}
}

// The spawn's own extension, from its own start, is not capped by the
// orchestrator start's earlier one.
func TestSpawnOrchestratorLeavesTheSpawnsOwnBudgetExtensionUncapped(t *testing.T) {
	t.Parallel()

	st := newFakeStore()
	st.projects["mer"] = domain.ProjectRecord{ID: "mer"}
	ctx, _, release := ports.NewSpawnRequestContext(context.Background(), 30*time.Millisecond)
	defer release()
	var spawnErr error
	fc := &fakeCommander{spawnHook: func(ctx context.Context) {
		ctx, cancel := ports.ExtendSpawnRequestBudget(ctx, 300*time.Millisecond)
		defer cancel()
		time.Sleep(100 * time.Millisecond)
		spawnErr = ctx.Err()
	}}
	svc := &Service{manager: fc, store: st}
	if _, err := svc.SpawnOrchestrator(ctx, "mer", false, "", ""); err != nil {
		t.Fatal(err)
	}
	if spawnErr != nil {
		t.Fatalf("spawn context Err() = %v, want live within the spawn's own extension", spawnErr)
	}
}

func TestSpawnOrchestratorCleanPreservesPersistedMode(t *testing.T) {
	t.Parallel()

	st := newFakeStore()
	st.projects["mer"] = domain.ProjectRecord{ID: "mer"}
	st.sessions["mer-1"] = domain.SessionRecord{
		ID: "mer-1", ProjectID: "mer", Kind: domain.KindOrchestrator,
		Mode: domain.SessionModeChat, CreatedAt: time.Unix(100, 0).UTC(),
	}
	fc := &fakeCommander{}
	svc := &Service{manager: fc, store: st}

	if _, err := svc.SpawnOrchestrator(context.Background(), "mer", true, "", ""); err != nil {
		t.Fatalf("SpawnOrchestrator: %v", err)
	}
	if fc.spawnedCfg.RequestedMode != domain.SessionModeChat {
		t.Fatalf("replacement mode = %q, want persisted chat", fc.spawnedCfg.RequestedMode)
	}
}

func TestSpawnOrchestratorCleanHonorsExplicitReplacementMode(t *testing.T) {
	t.Parallel()

	st := newFakeStore()
	st.projects["mer"] = domain.ProjectRecord{ID: "mer"}
	st.sessions["mer-1"] = domain.SessionRecord{
		ID: "mer-1", ProjectID: "mer", Kind: domain.KindOrchestrator,
		Mode: domain.SessionModeTUI, CreatedAt: time.Unix(100, 0).UTC(),
	}
	fc := &fakeCommander{}
	svc := &Service{manager: fc, store: st}

	if _, err := svc.SpawnOrchestrator(context.Background(), "mer", true, domain.SessionModeChat, ""); err != nil {
		t.Fatalf("SpawnOrchestrator: %v", err)
	}
	if fc.spawnedCfg.RequestedMode != domain.SessionModeChat {
		t.Fatalf("replacement mode = %q, want explicit chat", fc.spawnedCfg.RequestedMode)
	}
}

func TestSpawnOrchestratorUsesExplicitModeForNewProjectOrchestrator(t *testing.T) {
	t.Parallel()

	st := newFakeStore()
	st.projects["mer"] = domain.ProjectRecord{ID: "mer"}
	fc := &fakeCommander{}
	svc := &Service{manager: fc, store: st}

	if _, err := svc.SpawnOrchestrator(context.Background(), "mer", false, domain.SessionModeChat, ""); err != nil {
		t.Fatalf("SpawnOrchestrator: %v", err)
	}
	if !fc.spawnedCfg.Async {
		t.Fatal("orchestrator startup must publish a session before Chat launches")
	}
	if fc.spawnedCfg.RequestedMode != domain.SessionModeChat {
		t.Fatalf("requested mode = %q, want chat", fc.spawnedCfg.RequestedMode)
	}
}

func TestSpawnOrchestratorPassesApprovalOverrideToSpawn(t *testing.T) {
	t.Parallel()

	st := newFakeStore()
	st.projects["mer"] = domain.ProjectRecord{ID: "mer"}
	fc := &fakeCommander{}
	svc := &Service{manager: fc, store: st}

	if _, err := svc.SpawnOrchestrator(context.Background(), "mer", false, domain.SessionModeChat, domain.PermissionModeBypassPermissions); err != nil {
		t.Fatalf("SpawnOrchestrator: %v", err)
	}
	if fc.spawnedCfg.AgentConfig.Permissions != domain.PermissionModeBypassPermissions {
		t.Fatalf("spawn permissions = %q, want bypass", fc.spawnedCfg.AgentConfig.Permissions)
	}
}

func TestSpawnOrchestratorCleanRetireNoticeIsBranchNeutral(t *testing.T) {
	t.Parallel()

	st := newFakeStore()
	st.projects["scratch"] = domain.ProjectRecord{ID: "scratch", Kind: domain.ProjectKindScratch}
	st.sessions["scratch-1"] = domain.SessionRecord{ID: "scratch-1", ProjectID: "scratch", Kind: domain.KindOrchestrator}
	fc := &fakeCommander{}
	svc := &Service{manager: fc, store: st}

	if _, err := svc.SpawnOrchestrator(context.Background(), "scratch", true, "", ""); err != nil {
		t.Fatalf("SpawnOrchestrator: %v", err)
	}
	if len(fc.sentMessages) != 1 {
		t.Fatalf("retire messages = %d, want 1", len(fc.sentMessages))
	}
	if strings.Contains(strings.ToLower(fc.sentMessages[0]), "branch") {
		t.Fatalf("retire notice must be branch-neutral, got %q", fc.sentMessages[0])
	}
}

// TestSpawnOrchestratorUnknownProjectReturns404 is the orchestrator-side guard
// for Bug 1: same pre-validation, same typed envelope.
func TestSpawnOrchestratorUnknownProjectReturns404(t *testing.T) {
	t.Parallel()

	st := newFakeStore()
	fc := &fakeCommander{}
	svc := &Service{manager: fc, store: st}

	_, err := svc.SpawnOrchestrator(context.Background(), "ghost", false, "", "")
	var e *apperr.Error
	if !errors.As(err, &e) || e.Kind != apperr.KindNotFound || e.Code != "PROJECT_NOT_FOUND" {
		t.Fatalf("err = %v, want apperr.NotFound PROJECT_NOT_FOUND", err)
	}
	if fc.spawned {
		t.Fatal("manager.Spawn must NOT be invoked for an unknown project")
	}
}

func TestSpawnGenericOrchestratorReturnsExistingActiveSession(t *testing.T) {
	t.Parallel()

	st := newFakeStore()
	st.projects["mer"] = domain.ProjectRecord{ID: "mer"}
	st.sessions["mer-orch"] = domain.SessionRecord{
		ID:        "mer-orch",
		ProjectID: "mer",
		Kind:      domain.KindOrchestrator,
		Harness:   domain.HarnessCodex,
	}
	fc := &fakeCommander{}
	svc := &Service{manager: fc, store: st}

	got, promptBytes, systemPromptBytes, err := svc.Spawn(context.Background(), ports.SpawnConfig{
		ProjectID:   "mer",
		Kind:        domain.KindOrchestrator,
		Harness:     domain.HarnessClaudeCode,
		Prompt:      "start another orchestrator",
		DisplayName: "duplicate",
	})
	if err != nil {
		t.Fatalf("Spawn: %v", err)
	}
	if got.ID != "mer-orch" {
		t.Fatalf("returned id = %q, want existing orchestrator mer-orch", got.ID)
	}
	if promptBytes != 0 || systemPromptBytes != 0 {
		t.Fatalf("prompt sizes = (%d, %d), want zero for reused session", promptBytes, systemPromptBytes)
	}
	if fc.spawned {
		t.Fatal("manager.Spawn must not be called when an active orchestrator already exists")
	}
}

// A scheduled orchestrator must never be falsely linked to an unrelated
// interactive orchestrator. It stays retryable until the active one exits.
func TestSpawnAutomationOrchestratorConflictsWithUnrelatedActiveSession(t *testing.T) {
	t.Parallel()

	st := newFakeStore()
	st.projects["mer"] = domain.ProjectRecord{ID: "mer"}
	st.sessions["mer-orch"] = domain.SessionRecord{ID: "mer-orch", ProjectID: "mer", Kind: domain.KindOrchestrator}
	fc := &fakeCommander{}
	svc := &Service{manager: fc, store: st}
	runID := domain.AutomationRunID("run-1")

	_, _, _, err := svc.Spawn(context.Background(), ports.SpawnConfig{ProjectID: "mer", Kind: domain.KindOrchestrator, AutomationRunID: &runID})
	var apiError *apperr.Error
	if !errors.As(err, &apiError) || apiError.Kind != apperr.KindConflict || apiError.Code != "ORCHESTRATOR_ALREADY_ACTIVE" {
		t.Fatalf("Spawn error = %v, want ORCHESTRATOR_ALREADY_ACTIVE conflict", err)
	}
	if fc.spawned {
		t.Fatal("manager.Spawn must not run while another orchestrator is active")
	}
}

func TestSpawnGenericOrchestratorAllowsReplacementAfterTermination(t *testing.T) {
	t.Parallel()

	st := newFakeStore()
	st.projects["mer"] = domain.ProjectRecord{ID: "mer"}
	st.sessions["mer-old"] = domain.SessionRecord{
		ID:           "mer-old",
		ProjectID:    "mer",
		Kind:         domain.KindOrchestrator,
		IsTerminated: true,
	}
	fc := &fakeCommander{spawnRecord: domain.SessionRecord{
		ID:        "mer-new",
		ProjectID: "mer",
		Kind:      domain.KindOrchestrator,
		Harness:   domain.HarnessClaudeCode,
	}}
	svc := &Service{manager: fc, store: st}
	cfg := ports.SpawnConfig{
		ProjectID:   "mer",
		Kind:        domain.KindOrchestrator,
		Harness:     domain.HarnessClaudeCode,
		Branch:      "feature/orchestrator",
		Prompt:      "coordinate this project",
		DisplayName: "coordinator",
	}

	got, _, _, err := svc.Spawn(context.Background(), cfg)
	if err != nil {
		t.Fatalf("Spawn: %v", err)
	}
	if got.ID != "mer-new" {
		t.Fatalf("returned id = %q, want replacement mer-new", got.ID)
	}
	if fc.spawnCalls != 1 {
		t.Fatalf("manager.Spawn calls = %d, want 1", fc.spawnCalls)
	}
	if fc.spawnedCfg.ProjectID != cfg.ProjectID ||
		fc.spawnedCfg.Kind != cfg.Kind ||
		fc.spawnedCfg.Harness != cfg.Harness ||
		fc.spawnedCfg.Branch != cfg.Branch ||
		fc.spawnedCfg.Prompt != cfg.Prompt ||
		fc.spawnedCfg.DisplayName != cfg.DisplayName {
		t.Fatalf("spawn config = %#v, want request config %#v", fc.spawnedCfg, cfg)
	}
}

func TestSpawnGenericWorkerUnaffectedByActiveOrchestrator(t *testing.T) {
	t.Parallel()

	st := newFakeStore()
	st.projects["mer"] = domain.ProjectRecord{ID: "mer"}
	st.sessions["mer-orch"] = domain.SessionRecord{
		ID:        "mer-orch",
		ProjectID: "mer",
		Kind:      domain.KindOrchestrator,
	}
	fc := &fakeCommander{spawnRecord: domain.SessionRecord{
		ID:        "mer-worker",
		ProjectID: "mer",
		Kind:      domain.KindWorker,
	}}
	svc := &Service{manager: fc, store: st}

	got, _, _, err := svc.Spawn(context.Background(), ports.SpawnConfig{ProjectID: "mer", Kind: domain.KindWorker})
	if err != nil {
		t.Fatalf("Spawn: %v", err)
	}
	if got.ID != "mer-worker" || fc.spawnCalls != 1 {
		t.Fatalf("worker spawn = %#v, manager.Spawn calls = %d", got, fc.spawnCalls)
	}
}

func TestSpawnGenericOrchestratorSerializesConcurrentRequests(t *testing.T) {
	t.Parallel()

	st := newFakeStore()
	st.projects["mer"] = domain.ProjectRecord{ID: "mer"}
	fc := &fakeCommander{}
	fc.spawnFunc = func(cfg ports.SpawnConfig) domain.SessionRecord {
		rec := domain.SessionRecord{
			ID:        "mer-orch",
			ProjectID: cfg.ProjectID,
			Kind:      domain.KindOrchestrator,
			Harness:   cfg.Harness,
		}
		st.sessions[rec.ID] = rec
		return rec
	}
	svc := &Service{manager: fc, store: st}
	cfg := ports.SpawnConfig{ProjectID: "mer", Kind: domain.KindOrchestrator, Harness: domain.HarnessCodex}

	start := make(chan struct{})
	results := make(chan domain.Session, 2)
	errs := make(chan error, 2)
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			session, _, _, err := svc.Spawn(context.Background(), cfg)
			results <- session
			errs <- err
		}()
	}
	close(start)
	wg.Wait()
	close(results)
	close(errs)

	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent Spawn: %v", err)
		}
	}
	for session := range results {
		if session.ID != "mer-orch" {
			t.Fatalf("returned id = %q, want mer-orch", session.ID)
		}
	}
	if fc.spawnCalls != 1 {
		t.Fatalf("manager.Spawn calls = %d, want 1", fc.spawnCalls)
	}
	if len(st.sessions) != 1 {
		t.Fatalf("session count = %d, want 1", len(st.sessions))
	}
}

// TestSpawnOrchestratorNoCleanReturnsExistingWhenActiveExists is the RED test
// for the idempotency fix: when an active orchestrator already exists and
// clean=false, SpawnOrchestrator must return that orchestrator without minting
// a second one. Before the fix this test fails because a duplicate is spawned.
func TestSpawnOrchestratorNoCleanReturnsExistingWhenActiveExists(t *testing.T) {
	t.Parallel()

	st := newFakeStore()
	st.projects["mer"] = domain.ProjectRecord{ID: "mer"}
	// Pre-load an active orchestrator.
	st.sessions["mer-1"] = domain.SessionRecord{ID: "mer-1", ProjectID: "mer", Kind: domain.KindOrchestrator}

	fc := &fakeCommander{}
	svc := &Service{manager: fc, store: st}

	got, err := svc.SpawnOrchestrator(context.Background(), "mer", false, "", "")
	if err != nil {
		t.Fatalf("SpawnOrchestrator: %v", err)
	}
	// Must return the existing orchestrator, not a newly minted one.
	if got.ID != "mer-1" {
		t.Fatalf("returned id = %q, want existing orchestrator mer-1", got.ID)
	}
	// Must NOT have called manager.Spawn (no duplicate created).
	if fc.spawned {
		t.Fatal("manager.Spawn must NOT be called when an active orchestrator already exists")
	}
	// Must NOT have killed anything.
	if len(fc.killed) != 0 {
		t.Fatalf("no kills expected with clean=false, got %v", fc.killed)
	}
	// Exactly one session in the store (no duplicate).
	if len(st.sessions) != 1 {
		t.Fatalf("session count = %d, want 1 (no duplicate)", len(st.sessions))
	}
}

// TestSpawnOrchestratorNoCleanSpawnsWhenNoneExists: clean=false spawns a new
// orchestrator when no active one exists for the project.
func TestSpawnOrchestratorNoCleanSpawnsWhenNoneExists(t *testing.T) {
	t.Parallel()

	st := newFakeStore()
	st.projects["mer"] = domain.ProjectRecord{ID: "mer"}
	// No active orchestrator present.

	fc := &fakeCommander{}
	svc := &Service{manager: fc, store: st}

	got, err := svc.SpawnOrchestrator(context.Background(), "mer", false, "", "")
	if err != nil {
		t.Fatalf("SpawnOrchestrator: %v", err)
	}
	if !fc.spawned {
		t.Fatal("manager.Spawn must be called when no active orchestrator exists")
	}
	if len(fc.killed) != 0 {
		t.Fatalf("no kills expected with clean=false, got %v", fc.killed)
	}
	if got.ID == "" {
		t.Fatal("returned session must have an id")
	}
}

func TestSpawnOrchestratorVerifiesReplacementHarness(t *testing.T) {
	t.Parallel()

	st := newFakeStore()
	st.projects["mer"] = domain.ProjectRecord{
		ID:     "mer",
		Config: domain.ProjectConfig{Orchestrator: domain.RoleOverride{Harness: domain.HarnessCodex}},
	}
	fc := &fakeCommander{
		spawnRecord: domain.SessionRecord{
			ID:        "mer-9",
			ProjectID: "mer",
			Kind:      domain.KindOrchestrator,
			Harness:   domain.HarnessClaudeCode,
			Metadata:  domain.SessionMetadata{Branch: "tp/mer-orchestrator"},
		},
	}
	svc := &Service{manager: fc, store: st}

	_, err := svc.SpawnOrchestrator(context.Background(), "mer", false, "", "")
	if err == nil || !strings.Contains(err.Error(), `uses harness "claude-code", want "codex"`) {
		t.Fatalf("SpawnOrchestrator err = %v, want harness verification failure", err)
	}
}
