package review

import (
	"context"
	"errors"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/domain"
)

// --- tests ---

func TestRecoverChatReviewersRequiresStoreRecoveryQuery(t *testing.T) {
	want := errors.New("recovery query unavailable")
	store := &fakeStore{recoverableReviewsErr: want}
	eng := newEngineForTest(store, fakeSessions{}, fakePRs{}, fakeProjects{}, &fakeLauncher{})

	if err := eng.RecoverChatReviewers(context.Background()); !errors.Is(err, want) {
		t.Fatalf("RecoverChatReviewers() error = %v, want %v", err, want)
	}
}

func TestReviewerOperationsWaitForStartupRecovery(t *testing.T) {
	for _, operation := range []string{"list", "auto_trigger"} {
		t.Run(operation, func(t *testing.T) {
			review := domain.Review{ID: "rev-1", SessionID: "mer-1", Harness: domain.ReviewerClaudeCode,
				InterfaceMode: domain.ReviewerInterfaceChat, ReviewerHandleID: "chat-review:rev-1", ReviewerActivityState: domain.ActivityActive}
			store := &fakeStore{review: &review, recoverableReviews: []domain.Review{review}, runs: []domain.ReviewRun{{ID: "running", ReviewID: review.ID,
				SessionID: review.SessionID, Harness: review.Harness, Status: domain.ReviewRunRunning,
				PRURL: "https://github.com/o/r/pull/1", TargetSHA: "sha1"}}}
			launcher := &fakeLauncher{interfaceMode: domain.ReviewerInterfaceChat, handle: review.ReviewerHandleID}
			recovered := make(chan struct{})
			eng := New(Deps{Store: store, Sessions: fakeSessions{rec: liveWorker(), ok: true}, PRs: prAt("sha1"),
				Projects: fakeProjects{}, Launcher: launcher, ChatRecoveryDone: recovered,
				Clock: func() time.Time { return time.Unix(0, 0).UTC() }})
			call := func(ctx context.Context) error {
				if operation == "list" {
					_, err := eng.List(ctx, review.SessionID)
					return err
				}
				_, err := eng.TriggerWithOptions(ctx, review.SessionID, TriggerOptions{Source: domain.ReviewTriggerAuto})
				return err
			}
			ctx, cancel := context.WithTimeout(context.Background(), 25*time.Millisecond)
			defer cancel()
			if err := call(ctx); !errors.Is(err, context.DeadlineExceeded) || store.runs[0].Status != domain.ReviewRunRunning || launcher.aliveChecked {
				t.Fatalf("recovery was mistaken for exit: err=%v run=%+v aliveChecked=%v", err, store.runs[0], launcher.aliveChecked)
			}
			if err := eng.RecoverChatReviewers(context.Background()); err != nil {
				t.Fatal(err)
			}
			close(recovered)
			if err := call(context.Background()); err != nil || store.runs[0].Status != domain.ReviewRunRunning || launcher.spawned {
				t.Fatalf("recovered reviewer lost running pass: err=%v run=%+v spawned=%v", err, store.runs[0], launcher.spawned)
			}
		})
	}
}

func TestTriggerSpawnsNewReviewerAndRecordsRunAfterLaunch(t *testing.T) {
	store := &fakeStore{}
	launcher := &fakeLauncher{handle: "review-mer-1"}
	eng := newEngineForTest(store, fakeSessions{rec: liveWorker(), ok: true}, prAt("sha1"), fakeProjects{cfg: domain.ProjectConfig{Env: map[string]string{"PROJECT_TOKEN": "review-value"}}}, launcher)

	res, err := trigger(context.Background(), eng, "mer-1", "", domain.AgentConfig{})
	if err != nil {
		t.Fatalf("Trigger: %v", err)
	}
	if !res.Created || res.ReviewerHandleID != "review-mer-1" {
		t.Fatalf("result = %+v", res)
	}
	if !launcher.spawned || launcher.notified {
		t.Fatalf("expected spawn (no live reviewer): %+v", launcher)
	}
	if res.Run.TargetSHA != "sha1" || res.Run.Status != domain.ReviewRunRunning || res.Run.Harness != domain.ReviewerClaudeCode {
		t.Fatalf("run = %+v", res.Run)
	}
	if launcher.gotSpec.RunID != res.Run.ID || launcher.gotSpec.BatchID != res.Run.BatchID {
		t.Fatalf("launch spec ids = batch %q run %q, want batch %q run %q", launcher.gotSpec.BatchID, launcher.gotSpec.RunID, res.Run.BatchID, res.Run.ID)
	}
	if launcher.gotSpec.ProjectEnv["PROJECT_TOKEN"] != "review-value" {
		t.Fatal("review launch did not receive current project environment")
	}
	if len(store.runs) != 1 || store.review == nil || store.review.ReviewerHandleID != "review-mer-1" {
		t.Fatalf("persisted review=%+v runs=%+v", store.review, store.runs)
	}
}

func TestTriggerPersistsChatModeBeforeCreatingReviewerConversation(t *testing.T) {
	ctx := context.Background()
	store := newSQLiteReviewStore(t)
	worker := liveWorker()
	seedReviewWorker(t, store, worker)
	var started ReviewerChatStart
	chat := sqliteReviewChatController{store: store, started: &started}
	launcher := NewLauncher(singleReviewerResolver{reviewer: chatReviewAdapter{}}, &fakeRuntime{}, t.TempDir(), WithReviewerChat(chat))
	eng := newEngineForTest(store, fakeSessions{rec: worker, ok: true}, prAt("sha1"), fakeProjects{}, launcher)

	result, err := trigger(ctx, eng, worker.ID, domain.ReviewerCodex, domain.AgentConfig{Model: "gpt-6-sol", Effort: "high"})
	if err != nil {
		t.Fatalf("Trigger: %v", err)
	}
	if started.BatchID == "" || started.BatchID != result.Run.BatchID {
		t.Fatalf("reviewer batch = %q, want %q", started.BatchID, result.Run.BatchID)
	}
	if started.Model != "gpt-6-sol" || started.Effort != "high" {
		t.Fatalf("reviewer Chat config: model=%q effort=%q", started.Model, started.Effort)
	}
	review, ok, err := store.GetReviewBySessionAndHarness(ctx, worker.ID, domain.ReviewerCodex)
	if err != nil || !ok {
		t.Fatalf("GetReviewBySessionAndHarness: ok=%v err=%v", ok, err)
	}
	if review.InterfaceMode != domain.ReviewerInterfaceChat {
		t.Fatalf("interface mode = %q, want chat", review.InterfaceMode)
	}
	if _, err := store.ConversationForReview(ctx, review.ID); err != nil {
		t.Fatalf("ConversationForReview: %v", err)
	}
}

func TestTriggerCanChooseTerminalForChatCapableReviewer(t *testing.T) {
	store := &fakeStore{}
	launcher := &fakeLauncher{interfaceMode: domain.ReviewerInterfaceChat, handle: "review-mer-1"}
	eng := newEngineForTest(store, fakeSessions{rec: liveWorker(), ok: true}, prAt("sha1"), fakeProjects{}, launcher)

	res, err := triggerWithSourceAndMode(context.Background(), eng, "mer-1", domain.ReviewerCodex, domain.AgentConfig{}, domain.ReviewTriggerManual, domain.ReviewerInterfaceTUI)
	if err != nil {
		t.Fatalf("TriggerWithSourceAndMode: %v", err)
	}
	if !res.Created || launcher.gotSpec.InterfaceMode != domain.ReviewerInterfaceTUI || store.review.InterfaceMode != domain.ReviewerInterfaceTUI {
		t.Fatalf("terminal mode was not launched and persisted: result=%+v spec=%+v review=%+v", res, launcher.gotSpec, store.review)
	}
}

func TestTriggerRejectsChatForTerminalOnlyReviewer(t *testing.T) {
	eng := newEngineForTest(&fakeStore{}, fakeSessions{rec: liveWorker(), ok: true}, prAt("sha1"), fakeProjects{}, &fakeLauncher{})
	if _, err := triggerWithSourceAndMode(context.Background(), eng, "mer-1", "", domain.AgentConfig{}, domain.ReviewTriggerManual, domain.ReviewerInterfaceChat); !errors.Is(err, ErrInvalid) {
		t.Fatalf("TriggerWithSourceAndMode error = %v, want invalid", err)
	}
}

func TestTriggerRejectsUnsupportedChatWithoutDestroyingOtherReviewer(t *testing.T) {
	old := domain.Review{ID: "rev-codex", SessionID: "mer-1", Harness: domain.ReviewerCodex, ReviewerHandleID: "codex-pane", InterfaceMode: domain.ReviewerInterfaceChat}
	store := &fakeStore{review: &old, reviews: map[domain.ReviewerHarness]domain.Review{domain.ReviewerCodex: old}, runs: []domain.ReviewRun{{ID: "run-1", SessionID: "mer-1", Harness: domain.ReviewerCodex, Status: domain.ReviewRunRunning}}}
	launcher := &fakeLauncher{alive: true}
	eng := newEngineForTest(store, fakeSessions{rec: liveWorker(), ok: true}, prAt("sha1"), fakeProjects{}, launcher)
	_, err := triggerWithSourceAndMode(context.Background(), eng, "mer-1", domain.ReviewerClaudeCode, domain.AgentConfig{}, domain.ReviewTriggerManual, domain.ReviewerInterfaceChat)
	if !errors.Is(err, ErrInvalid) {
		t.Fatalf("error = %v, want invalid", err)
	}
	if launcher.destroyed || store.runs[0].Status != domain.ReviewRunRunning || store.reviews[domain.ReviewerCodex].ReviewerHandleID != old.ReviewerHandleID {
		t.Fatalf("invalid request changed active reviewer: launcher=%+v review=%+v runs=%+v", launcher, store.reviews[domain.ReviewerCodex], store.runs)
	}
}

func TestTriggerFailedModeSwitchRestoresPreviousConversationAndPane(t *testing.T) {
	for _, tt := range []struct {
		name string
		old  domain.Review
		next domain.ReviewerInterfaceMode
	}{
		{name: "chat to terminal", old: domain.Review{ReviewerHandleID: "review-chat:rev-1", AgentSessionID: "conv-1", InterfaceMode: domain.ReviewerInterfaceChat, ProviderConversationID: "conv-1", ControllerGeneration: "generation-1"}, next: domain.ReviewerInterfaceTUI},
		{name: "terminal to chat", old: domain.Review{ReviewerHandleID: "terminal-pane", AgentSessionID: "native-1", InterfaceMode: domain.ReviewerInterfaceTUI}, next: domain.ReviewerInterfaceChat},
	} {
		t.Run(tt.name, func(t *testing.T) {
			old := tt.old
			old.ID, old.SessionID, old.Harness = "rev-1", "mer-1", domain.ReviewerCodex
			store := &fakeStore{review: &old, reviews: map[domain.ReviewerHarness]domain.Review{domain.ReviewerCodex: old}, runs: []domain.ReviewRun{{ID: "run-1", ReviewID: old.ID, SessionID: "mer-1", Harness: domain.ReviewerCodex, PRURL: "https://github.com/o/r/pull/1", TargetSHA: "sha1", Status: domain.ReviewRunRunning}}}
			launcher := &fakeLauncher{interfaceMode: domain.ReviewerInterfaceChat, alive: true, spawnErr: errors.New("launch failed")}
			eng := newEngineForTest(store, fakeSessions{rec: liveWorker(), ok: true}, prAt("sha1"), fakeProjects{}, launcher)
			if _, err := triggerWithSourceAndMode(context.Background(), eng, "mer-1", domain.ReviewerCodex, domain.AgentConfig{}, domain.ReviewTriggerManual, tt.next); err == nil {
				t.Fatal("expected launch failure")
			}
			if launcher.destroyed || store.runs[0].Status != domain.ReviewRunRunning {
				t.Fatalf("failed switch stopped prior run: launcher=%+v runs=%+v", launcher, store.runs)
			}
			got := store.reviews[domain.ReviewerCodex]
			if got.InterfaceMode != old.InterfaceMode || got.ReviewerHandleID != old.ReviewerHandleID || got.AgentSessionID != old.AgentSessionID || got.ProviderConversationID != old.ProviderConversationID || got.ControllerGeneration != old.ControllerGeneration || got.ReviewerLaunchID != old.ReviewerLaunchID {
				t.Fatalf("previous launch was not restored: got=%+v want=%+v", got, old)
			}
		})
	}
}

func TestTriggerFailedPreviousPaneTeardownRestoresOldSurface(t *testing.T) {
	old := domain.Review{ID: "rev-1", SessionID: "mer-1", Harness: domain.ReviewerCodex,
		ReviewerHandleID: "terminal-pane", AgentSessionID: "native-1", InterfaceMode: domain.ReviewerInterfaceTUI}
	store := &fakeStore{review: &old, reviews: map[domain.ReviewerHarness]domain.Review{domain.ReviewerCodex: old},
		runs: []domain.ReviewRun{{ID: "run-1", ReviewID: old.ID, SessionID: "mer-1", Harness: domain.ReviewerCodex,
			PRURL: "https://github.com/o/r/pull/1", TargetSHA: "sha1", Status: domain.ReviewRunRunning}}}
	launcher := &fakeLauncher{interfaceMode: domain.ReviewerInterfaceChat, alive: true,
		handle: "review-chat:rev-1", destroyErr: errors.New("old pane still alive"), destroyErrCall: 1}
	eng := newEngineForTest(store, fakeSessions{rec: liveWorker(), ok: true}, prAt("sha1"), fakeProjects{}, launcher)
	if _, err := triggerWithSourceAndMode(context.Background(), eng, "mer-1", domain.ReviewerCodex, domain.AgentConfig{}, domain.ReviewTriggerManual, domain.ReviewerInterfaceChat); err == nil {
		t.Fatal("expected previous pane teardown failure")
	}
	got := store.reviews[domain.ReviewerCodex]
	if got.InterfaceMode != old.InterfaceMode || got.ReviewerHandleID != old.ReviewerHandleID || got.AgentSessionID != old.AgentSessionID || launcher.destroyCalls != 2 {
		t.Fatalf("failed teardown lost previous reviewer or replacement cleanup: review=%+v launcher=%+v", got, launcher)
	}
}

func TestTriggerFailedDeferredReviewerNotificationRestoresPreviousSurface(t *testing.T) {
	old := domain.Review{ID: "rev-1", SessionID: "mer-1", Harness: domain.ReviewerCodex,
		ReviewerHandleID: "chat-pane", AgentSessionID: "conv-1", InterfaceMode: domain.ReviewerInterfaceChat,
		ProviderConversationID: "conv-1", ControllerGeneration: "generation-1"}
	store := &fakeStore{review: &old, reviews: map[domain.ReviewerHarness]domain.Review{domain.ReviewerCodex: old},
		runs: []domain.ReviewRun{{ID: "run-1", ReviewID: old.ID, SessionID: "mer-1", Harness: domain.ReviewerCodex,
			PRURL: "https://github.com/o/r/pull/1", TargetSHA: "sha1", Status: domain.ReviewRunRunning}}}
	launcher := &fakeLauncher{interfaceMode: domain.ReviewerInterfaceChat, alive: true, handle: "replacement-pane",
		notifyErr: errors.New("replacement prompt failed")}
	eng := newEngineForTest(store, fakeSessions{rec: liveWorker(), ok: true}, prAt("sha1"), fakeProjects{}, launcher)
	if _, err := triggerWithSourceAndMode(context.Background(), eng, "mer-1", domain.ReviewerCodex, domain.AgentConfig{}, domain.ReviewTriggerManual, domain.ReviewerInterfaceTUI); err == nil {
		t.Fatal("expected deferred notification failure")
	}
	got := store.reviews[domain.ReviewerCodex]
	if got.InterfaceMode != old.InterfaceMode || got.ReviewerHandleID != old.ReviewerHandleID || got.ProviderConversationID != old.ProviderConversationID || got.ControllerGeneration != "" || got.ReviewerActivityState != domain.ActivityExited {
		t.Fatalf("previous surface was not restored: got=%+v want=%+v", got, old)
	}
	if launcher.destroyCalls != 2 || store.runs[0].Status != domain.ReviewRunFailed {
		t.Fatalf("replacement cleanup or run failure missing: launcher=%+v runs=%+v", launcher, store.runs)
	}
}

func TestTriggerFallsBackWhenPersistedChatIsUnavailable(t *testing.T) {
	old := domain.Review{ID: "rev-1", SessionID: "mer-1", Harness: domain.ReviewerCodex, InterfaceMode: domain.ReviewerInterfaceChat, ProviderConversationID: "conv-1", AgentSessionID: "conv-1"}
	store := &fakeStore{review: &old, reviews: map[domain.ReviewerHarness]domain.Review{domain.ReviewerCodex: old}}
	launcher := &fakeLauncher{handle: "terminal-pane"}
	eng := newEngineForTest(store, fakeSessions{rec: liveWorker(), ok: true}, prAt("sha1"), fakeProjects{}, launcher)
	res, err := triggerWithSourceAndMode(context.Background(), eng, "mer-1", domain.ReviewerCodex, domain.AgentConfig{}, domain.ReviewTriggerManual, "")
	if err != nil {
		t.Fatalf("TriggerWithSourceAndMode: %v", err)
	}
	if !res.Created || launcher.gotSpec.InterfaceMode != domain.ReviewerInterfaceTUI || launcher.gotSpec.AgentSessionID != "" || store.review.InterfaceMode != domain.ReviewerInterfaceTUI {
		t.Fatalf("persisted Chat was not downgraded: result=%+v spec=%+v review=%+v", res, launcher.gotSpec, store.review)
	}
}

func TestTriggerKeepsOldReviewerUntilReplacementStarts(t *testing.T) {
	old := domain.Review{ID: "rev-1", SessionID: "mer-1", Harness: domain.ReviewerCodex, ReviewerHandleID: "review-chat:rev-1", InterfaceMode: domain.ReviewerInterfaceChat}
	store := &fakeStore{
		review:  &old,
		reviews: map[domain.ReviewerHarness]domain.Review{domain.ReviewerCodex: old},
		runs:    []domain.ReviewRun{{ID: "run-1", ReviewID: old.ID, SessionID: "mer-1", Harness: domain.ReviewerCodex, PRURL: "https://github.com/o/r/pull/1", TargetSHA: "sha1", Status: domain.ReviewRunRunning}},
	}
	launcher := &fakeLauncher{interfaceMode: domain.ReviewerInterfaceChat, alive: true, handle: "review-mer-1"}
	launcher.onSpawn = func(LaunchSpec) {
		if launcher.destroyed {
			t.Fatal("old reviewer was destroyed before replacement launched")
		}
	}
	launcher.onNotify = func(_ string, _ LaunchSpec) {
		if !launcher.destroyed {
			t.Fatal("replacement reviewer received work before old reviewer was destroyed")
		}
	}
	eng := newEngineForTest(store, fakeSessions{rec: liveWorker(), ok: true}, prAt("sha1"), fakeProjects{}, launcher)
	res, err := triggerWithSourceAndMode(context.Background(), eng, "mer-1", domain.ReviewerCodex, domain.AgentConfig{}, domain.ReviewTriggerManual, domain.ReviewerInterfaceTUI)
	if err != nil {
		t.Fatalf("TriggerWithSourceAndMode: %v", err)
	}
	if !res.Created || launcher.gotSpec.InterfaceMode != domain.ReviewerInterfaceTUI || store.review.InterfaceMode != domain.ReviewerInterfaceTUI {
		t.Fatalf("terminal replacement not durable: result=%+v spec=%+v review=%+v", res, launcher.gotSpec, store.review)
	}
	if len(launcher.specs) == 0 || !launcher.specs[0].DeferInitialMessage {
		t.Fatalf("surface replacement should start idle until the old reviewer is stopped: %+v", launcher.specs)
	}
	if !launcher.destroyed || launcher.destroyedHandle != old.ReviewerHandleID {
		t.Fatalf("old reviewer was not destroyed after replacement launch: %+v", launcher)
	}
}

func TestTriggerChatDoesNotResumeTerminalNativeSession(t *testing.T) {
	old := domain.Review{
		ID: "rev-1", SessionID: "mer-1", Harness: domain.ReviewerCodex,
		ReviewerHandleID: "review-mer-1", AgentSessionID: "tui-native-id",
		InterfaceMode: domain.ReviewerInterfaceTUI,
	}
	store := &fakeStore{
		review:  &old,
		reviews: map[domain.ReviewerHarness]domain.Review{domain.ReviewerCodex: old},
		runs:    []domain.ReviewRun{{ID: "run-1", ReviewID: old.ID, SessionID: "mer-1", Harness: domain.ReviewerCodex, PRURL: "https://github.com/o/r/pull/1", TargetSHA: "sha1", Status: domain.ReviewRunRunning}},
	}
	launcher := &fakeLauncher{interfaceMode: domain.ReviewerInterfaceChat, alive: true, handle: "review-chat:rev-1"}
	eng := newEngineForTest(store, fakeSessions{rec: liveWorker(), ok: true}, prAt("sha1"), fakeProjects{}, launcher)
	if _, err := triggerWithSourceAndMode(context.Background(), eng, "mer-1", domain.ReviewerCodex, domain.AgentConfig{}, domain.ReviewTriggerManual, domain.ReviewerInterfaceChat); err != nil {
		t.Fatalf("switch to Chat: %v", err)
	}
	if launcher.gotSpec.AgentSessionID != "" || launcher.gotSpec.ProviderConversationID != "" {
		t.Fatalf("Chat inherited Terminal identity: %+v", launcher.gotSpec)
	}
	if len(store.agentSessionUpdates) == 0 || store.agentSessionUpdates[0].agentSessionID != "" {
		t.Fatalf("Terminal identity was not cleared before Chat launch: %+v", store.agentSessionUpdates)
	}
}

func TestTriggerPreservesHookOwnedActivityStateAfterLaunch(t *testing.T) {
	store := &fakeStore{}
	launcher := &fakeLauncher{
		handle:         "review-mer-1",
		agentSessionID: "native-review-1",
		launchID:       "launch-1",
		onSpawn: func(LaunchSpec) {
			// Simulate a fast reviewer whose stop hook wins the race while Spawn
			// is still unwinding.
			store.mutateReview(domain.ReviewerClaudeCode, func(review *domain.Review) {
				review.ReviewerActivityState = domain.ActivityIdle
			})
		},
	}
	eng := newEngineForTest(store, fakeSessions{rec: liveWorker(), ok: true}, prAt("sha1"), fakeProjects{}, launcher)

	res, err := trigger(context.Background(), eng, "mer-1", "", domain.AgentConfig{})
	if err != nil {
		t.Fatalf("Trigger: %v", err)
	}
	if !res.Created {
		t.Fatalf("result = %+v, want created review run", res)
	}
	if store.review == nil {
		t.Fatal("review row not persisted")
	}
	if store.review.ReviewerHandleID != "review-mer-1" || store.review.AgentSessionID != "native-review-1" {
		t.Fatalf("review metadata = %+v, want launched reviewer metadata", store.review)
	}
	if store.review.ReviewerLaunchID != "launch-1" {
		t.Fatalf("review launch id = %q, want launch-1", store.review.ReviewerLaunchID)
	}
	if store.review.ReviewerActivityState != domain.ActivityIdle {
		t.Fatalf("review activity state = %q, want idle hook state preserved", store.review.ReviewerActivityState)
	}
}

func TestTriggerClaimsNewLaunchBeforeSpawnHooksWithFencedStore(t *testing.T) {
	ctx := context.Background()
	st := newSQLiteReviewStore(t)
	worker := liveWorker()
	seedReviewWorker(t, st, worker)
	now := time.Now().UTC().Truncate(time.Second)
	if err := st.UpsertReview(ctx, domain.Review{
		ID:                    "rev-1",
		SessionID:             worker.ID,
		ProjectID:             worker.ProjectID,
		Harness:               domain.ReviewerClaudeCode,
		PRURL:                 "https://github.com/o/r/pull/1",
		ReviewerHandleID:      "",
		AgentSessionID:        "native-old",
		ReviewerLaunchID:      "launch-old",
		ReviewerActivityState: domain.ActivityActive,
		CreatedAt:             now,
		UpdatedAt:             now,
	}); err != nil {
		t.Fatalf("upsert existing review: %v", err)
	}
	launcher := &fakeLauncher{
		handle:         "review-mer-1",
		agentSessionID: "native-review-2",
		onSpawn: func(spec LaunchSpec) {
			updated, err := st.UpdateReviewActivity(ctx, spec.ReviewSessionID, domain.ActivityIdle, "native-review-2", spec.LaunchID)
			if err != nil {
				t.Fatalf("spawn hook update: %v", err)
			}
			if !updated {
				t.Fatal("spawn hook update rejected before launch completed")
			}
		},
	}
	eng := newEngineForTest(st, fakeSessions{rec: worker, ok: true}, prAt("sha1"), fakeProjects{}, launcher)

	res, err := trigger(ctx, eng, worker.ID, "", domain.AgentConfig{})
	if err != nil {
		t.Fatalf("Trigger: %v", err)
	}
	if !res.Created {
		t.Fatalf("result = %+v, want created review run", res)
	}
	got, ok, err := st.GetReviewBySessionAndHarness(ctx, worker.ID, domain.ReviewerClaudeCode)
	if err != nil || !ok {
		t.Fatalf("get persisted review: ok=%v err=%v", ok, err)
	}
	if got.ReviewerLaunchID == "launch-old" || got.ReviewerLaunchID == "" {
		t.Fatalf("review launch id = %q, want claimed replacement generation", got.ReviewerLaunchID)
	}
	if got.ReviewerActivityState != domain.ActivityIdle || got.AgentSessionID != "native-review-2" || got.ReviewerHandleID != "review-mer-1" {
		t.Fatalf("persisted review = %+v", got)
	}
}

func TestProjectEnvInjectsReviewerPromptCacheTTL(t *testing.T) {
	e := &Engine{projects: fakeProjects{}}
	env, err := e.projectEnv(context.Background(), "p", domain.ReviewerClaudeCode)
	if err != nil || env[domain.EnvPromptCacheTTL] != "5m" {
		t.Fatalf("claude reviewer env = %v, %v", env, err)
	}
	env, _ = e.projectEnv(context.Background(), "p", domain.ReviewerCodex)
	if _, ok := env[domain.EnvPromptCacheTTL]; ok {
		t.Fatal("codex reviewer must not get the claude TTL variable")
	}
	e = &Engine{projects: fakeProjects{cfg: domain.ProjectConfig{PromptCacheTTL: map[string]string{"reviewer": "1h"}}}}
	env, _ = e.projectEnv(context.Background(), "p", domain.ReviewerClaudeCode)
	if env[domain.EnvPromptCacheTTL] != "1h" {
		t.Fatalf("configured ttl: %v", env)
	}
}

func TestProjectEnvKeepsInheritedPromptCacheTTL(t *testing.T) {
	t.Setenv(domain.EnvPromptCacheTTL, "30m")
	e := &Engine{projects: fakeProjects{}}
	env, _ := e.projectEnv(context.Background(), "p", domain.ReviewerClaudeCode)
	if _, ok := env[domain.EnvPromptCacheTTL]; ok {
		t.Fatalf("inherited env must win, got %v", env)
	}
}

func TestCheckModelPolicyRefusesAstra(t *testing.T) {
	e := &Engine{projects: fakeProjects{}}
	if err := e.checkModelPolicy(context.Background(), "p", "gpt-6-astra"); err == nil {
		t.Fatal("astra must be refused for reviewers")
	}
	e = &Engine{projects: fakeProjects{cfg: domain.ProjectConfig{Models: domain.ModelPolicy{Allowlist: []string{"gpt-6-astra"}}}}}
	if err := e.checkModelPolicy(context.Background(), "p", "gpt-6-astra"); err != nil {
		t.Fatal(err)
	}
}

func TestUsageLimitPausedUntil(t *testing.T) {
	created := time.Date(2026, 11, 1, 18, 0, 0, 0, time.UTC)
	run := domain.ReviewRun{Status: domain.ReviewRunFailed, CreatedAt: created,
		Body: ReviewerUsageLimitPrefix + "You've hit your 5-hour limit · resets 9:20pm (Europe/Madrid)"}
	until, ok := UsageLimitPausedUntil(run)
	if want := time.Date(2026, 11, 1, 20, 20, 0, 0, time.UTC); !ok || !until.Equal(want) {
		t.Fatalf("until=%v ok=%v, want %v", until, ok, want)
	}
	if !IsUnsubmittedReviewerFailure(run.Body) {
		t.Fatal("usage-limit failure must count as unsubmitted so it is retried")
	}
	run.Body = "reviewer turn ended without submitting a result"
	if _, ok := UsageLimitPausedUntil(run); ok {
		t.Fatal("ordinary failure reported as usage limited")
	}
}
