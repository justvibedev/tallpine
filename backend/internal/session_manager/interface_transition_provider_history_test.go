package sessionmanager

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
	"tallpine.eu/tallpine/backend/internal/storage/sqlite"
)

func TestInterfaceTransitionProviderHistoryRecoveryRequiresTypedLegacyFailure(t *testing.T) {
	t.Parallel()

	manager, store, runtime, baseChat, _ := newTransitionManager(t, domain.SessionModeTUI)
	chat := &checkpointAwareHistoryTransitionChat{transitionChat: baseChat, store: store}
	manager.chat = chat
	runtime.aliveByHandle = map[string]bool{"runtime-1": true}
	rec := store.sessions["session-1"]
	rec.Metadata.LatestUserPrompt = "poisoned user checkpoint"
	rec.Metadata.LatestAssistantUpdate = "poisoned assistant checkpoint"
	rec.Metadata.ConversationCheckpointState = domain.ConversationCheckpointLegacy
	store.sessions[rec.ID] = rec

	strict, err := manager.StartInterfaceTransition(context.Background(), "session-1", domain.SessionModeChat, domain.SessionInterfaceTransitionInterrupt, domain.SessionInterfaceTransitionHistoryStrict)

	if err != nil {
		t.Fatalf("start strict transition: %v", err)
	}
	strict = awaitTransition(t, store, strict.ID)
	if strict.ErrorCode != "TARGET_HISTORY_UNTRUSTED_TEXT_MISMATCH" {
		t.Fatalf("strict transition = %+v, want typed legacy mismatch", strict)
	}
	afterStrict := store.sessions["session-1"].Metadata
	if afterStrict.ConversationCheckpointState != domain.ConversationCheckpointLegacy ||
		afterStrict.LatestUserPrompt != "poisoned user checkpoint" ||
		afterStrict.LatestAssistantUpdate != "poisoned assistant checkpoint" {
		t.Fatalf("rollback checkpoint = %+v, want original poisoned legacy facts retained", afterStrict)
	}
	confirmRestoredNativeOwner := func() {
		rec := store.sessions["session-1"]
		rec.Metadata.AgentSessionIDLaunchID = rec.Metadata.RuntimeLaunchID
		store.sessions["session-1"] = rec
	}
	confirmRestoredNativeOwner()

	ordinaryRetry, err := manager.StartInterfaceTransition(context.Background(), "session-1", domain.SessionModeChat, domain.SessionInterfaceTransitionDrain, domain.SessionInterfaceTransitionHistoryStrict)

	if err != nil {
		t.Fatalf("start ordinary retry: %v", err)
	}
	ordinaryRetry = awaitTransition(t, store, ordinaryRetry.ID)
	if ordinaryRetry.ErrorCode != "TARGET_HISTORY_UNTRUSTED_TEXT_MISMATCH" {
		t.Fatalf("ordinary retry = %+v, want failure to remain closed", ordinaryRetry)
	}
	confirmRestoredNativeOwner()

	recovery, err := manager.StartInterfaceTransition(context.Background(), "session-1",
		domain.SessionModeChat, domain.SessionInterfaceTransitionDrain,
		domain.SessionInterfaceTransitionHistoryProvider)
	if err != nil {
		t.Fatalf("start provider-history recovery: %v", err)
	}
	recovery = awaitTransition(t, store, recovery.ID)
	if recovery.Phase != domain.SessionInterfaceTransitionCompleted ||
		recovery.HistoryPolicy != domain.SessionInterfaceTransitionHistoryProvider {
		t.Fatalf("provider-history recovery = %+v, want completed persisted recovery", recovery)
	}
	if got := fmt.Sprint(chat.policies); got != "[strict strict provider_history]" {
		t.Fatalf("target history policies = %s", got)
	}
}

func TestInterfaceTransitionProviderHistoryRecoveryRejectsNewerStrictSagaAtAdmission(t *testing.T) {
	t.Parallel()

	manager, store, runtime, chat, _ := newTransitionManager(t, domain.SessionModeTUI)
	runtime.aliveByHandle = map[string]bool{"runtime-1": true}
	now := time.Now().UTC()
	store.transitions["authorized-failure"] = domain.SessionInterfaceTransition{
		ID: "authorized-failure", SessionID: "session-1",
		SourceMode: domain.SessionModeTUI, TargetMode: domain.SessionModeChat,
		Policy:               domain.SessionInterfaceTransitionDrain,
		HistoryPolicy:        domain.SessionInterfaceTransitionHistoryStrict,
		Phase:                domain.SessionInterfaceTransitionFailed,
		NativeConversationID: "native-1",
		ErrorCode:            "TARGET_HISTORY_UNTRUSTED_TEXT_MISMATCH",
		CreatedAt:            now.Add(-time.Minute), UpdatedAt: now.Add(-time.Minute),
	}
	store.beforeCreate = func(domain.SessionInterfaceTransition) {
		store.mu.Lock()
		defer store.mu.Unlock()
		store.transitions["newer-strict-saga"] = domain.SessionInterfaceTransition{
			ID: "newer-strict-saga", SessionID: "session-1",
			SourceMode: domain.SessionModeTUI, TargetMode: domain.SessionModeChat,
			Policy:               domain.SessionInterfaceTransitionDrain,
			HistoryPolicy:        domain.SessionInterfaceTransitionHistoryStrict,
			Phase:                domain.SessionInterfaceTransitionCompleted,
			NativeConversationID: "native-1",
			CreatedAt:            now, UpdatedAt: now, CompletedAt: now,
		}
	}

	transition, err := manager.StartInterfaceTransition(context.Background(), "session-1",
		domain.SessionModeChat, domain.SessionInterfaceTransitionDrain,
		domain.SessionInterfaceTransitionHistoryProvider)
	if err == nil {
		settled := awaitTransition(t, store, transition.ID)
		t.Fatalf("stale provider-history consent started a recovery after a newer strict saga: %+v", settled)
	}
	if !errors.Is(err, ErrInterfaceProviderHistoryRecoveryUnavailable) {
		t.Fatalf("provider-history admission error = %v, want recovery unavailable", err)
	}
	if runtime.destroyed != 0 || chat.start.ProviderConversationID != "" {
		t.Fatalf("rejected stale recovery touched controllers: destroyed=%d chat=%+v",
			runtime.destroyed, chat.start)
	}
}

func TestInterfaceTransitionStrictRefreshesNativeIdentityAfterTerminalGate(t *testing.T) {
	t.Parallel()

	manager, store, runtime, chat, _ := newTransitionManager(t, domain.SessionModeTUI)
	useFastInterfaceTransitionTimings(manager)
	runtime.aliveByHandle = map[string]bool{"runtime-1": true}
	gate := &blockingTransitionInputGate{
		acquired: make(chan string, 1),
		release:  make(chan struct{}),
	}
	manager.SetTerminalInputGate(gate)
	t.Cleanup(func() {
		select {
		case <-gate.release:
		default:
			close(gate.release)
		}
	})

	transition, err := manager.StartInterfaceTransition(context.Background(), "session-1",
		domain.SessionModeChat, domain.SessionInterfaceTransitionDrain,
		domain.SessionInterfaceTransitionHistoryStrict)
	if err != nil {
		t.Fatalf("start strict transition: %v", err)
	}
	select {
	case <-gate.acquired:
	case <-time.After(time.Second):
		t.Fatal("transition did not acquire the terminal input gate")
	}
	rec := store.sessions["session-1"]
	rec.Metadata.AgentSessionID = "native-after-admission"
	rec.Metadata.AgentSessionIDLaunchID = rec.Metadata.RuntimeLaunchID
	store.sessions[rec.ID] = rec
	close(gate.release)

	settled := awaitTransition(t, store, transition.ID)
	if settled.Phase != domain.SessionInterfaceTransitionCompleted {
		t.Fatalf("strict transition = %+v, want current identity admitted", settled)
	}
	if settled.NativeConversationID != "native-after-admission" ||
		chat.start.ProviderConversationID != "native-after-admission" {
		t.Fatalf("strict transition resumed stale identity: transition=%q chat=%q",
			settled.NativeConversationID, chat.start.ProviderConversationID)
	}
}

func TestInterfaceTransitionProviderHistoryRejectsNativeIdentityChangeAfterAdmission(t *testing.T) {
	t.Parallel()

	manager, store, runtime, chat, _ := newTransitionManager(t, domain.SessionModeTUI)
	useFastInterfaceTransitionTimings(manager)
	runtime.aliveByHandle = map[string]bool{"runtime-1": true}
	now := time.Now().Add(-time.Minute)
	store.transitions["failed-native-1"] = domain.SessionInterfaceTransition{
		ID: "failed-native-1", SessionID: "session-1",
		SourceMode: domain.SessionModeTUI, TargetMode: domain.SessionModeChat,
		Policy:               domain.SessionInterfaceTransitionDrain,
		HistoryPolicy:        domain.SessionInterfaceTransitionHistoryStrict,
		Phase:                domain.SessionInterfaceTransitionFailed,
		NativeConversationID: "native-1",
		ErrorCode:            "TARGET_HISTORY_UNTRUSTED_TEXT_MISMATCH",
		CreatedAt:            now, UpdatedAt: now, CompletedAt: now,
	}
	gate := &blockingTransitionInputGate{
		acquired: make(chan string, 1),
		release:  make(chan struct{}),
	}
	manager.SetTerminalInputGate(gate)
	t.Cleanup(func() {
		select {
		case <-gate.release:
		default:
			close(gate.release)
		}
	})

	transition, err := manager.StartInterfaceTransition(context.Background(), "session-1",
		domain.SessionModeChat, domain.SessionInterfaceTransitionDrain,
		domain.SessionInterfaceTransitionHistoryProvider)
	if err != nil {
		t.Fatalf("admit provider-history recovery: %v", err)
	}
	select {
	case <-gate.acquired:
	case <-time.After(time.Second):
		t.Fatal("transition did not acquire the terminal input gate")
	}
	rec := store.sessions["session-1"]
	rec.Metadata.AgentSessionID = "native-after-admission"
	rec.Metadata.AgentSessionIDLaunchID = rec.Metadata.RuntimeLaunchID
	store.sessions[rec.ID] = rec
	close(gate.release)

	settled := awaitTransition(t, store, transition.ID)
	if settled.Phase != domain.SessionInterfaceTransitionFailed ||
		settled.ErrorCode != "PROVIDER_HISTORY_RECOVERY_UNAVAILABLE" {
		t.Fatalf("identity-changed provider recovery = %+v, want rejected before source stop", settled)
	}
	if runtime.destroyed != 0 || chat.start.ProviderConversationID != "" {
		t.Fatalf("rejected provider recovery touched controllers: destroyed=%d chat=%+v",
			runtime.destroyed, chat.start)
	}
	current := store.sessions["session-1"]
	if current.Mode != domain.SessionModeTUI || current.Metadata.AgentSessionID != "native-after-admission" {
		t.Fatalf("rejected provider recovery overwrote current source identity: %+v", current)
	}
}

func TestInterfaceTransitionProviderHistoryRecoveryRejectsConsentAfterNativeIdentityChanges(t *testing.T) {
	t.Parallel()

	manager, store, runtime, chat, _ := newTransitionManager(t, domain.SessionModeTUI)
	now := time.Now()
	store.transitions["failed-before-clear"] = domain.SessionInterfaceTransition{
		ID: "failed-before-clear", SessionID: "session-1",
		SourceMode: domain.SessionModeTUI, TargetMode: domain.SessionModeChat,
		Policy:               domain.SessionInterfaceTransitionDrain,
		HistoryPolicy:        domain.SessionInterfaceTransitionHistoryStrict,
		Phase:                domain.SessionInterfaceTransitionFailed,
		NativeConversationID: "native-before-clear",
		ErrorCode:            "TARGET_HISTORY_UNTRUSTED_TEXT_MISMATCH",
		CreatedAt:            now, UpdatedAt: now, CompletedAt: now,
	}
	rec := store.sessions["session-1"]
	rec.Metadata.AgentSessionID = "native-after-clear"
	rec.Metadata.AgentSessionIDLaunchID = rec.Metadata.RuntimeLaunchID
	store.sessions[rec.ID] = rec

	beforeDestroyed := runtime.destroyed
	transition, err := manager.StartInterfaceTransition(context.Background(), rec.ID,
		domain.SessionModeChat, domain.SessionInterfaceTransitionDrain,
		domain.SessionInterfaceTransitionHistoryProvider)
	if err == nil {
		settled := awaitTransition(t, store, transition.ID)
		t.Fatalf("stale provider-history consent started transition: %+v", settled)
	}
	if !errors.Is(err, ErrInterfaceProviderHistoryRecoveryUnavailable) {
		t.Fatalf("provider-history request error = %v, want stale consent rejected", err)
	}
	if runtime.destroyed != beforeDestroyed || chat.start.ProviderConversationID != "" {
		t.Fatalf("rejected stale consent touched controllers: destroyed=%d chat=%+v",
			runtime.destroyed, chat.start)
	}
}

func TestInterfaceTransitionProviderHistoryRecoverySurvivesDaemonRestart(t *testing.T) {
	t.Parallel()

	dataDir := t.TempDir()
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Millisecond)

	beforeRestart, err := sqlite.Open(dataDir)
	if err != nil {
		t.Fatalf("open pre-restart store: %v", err)
	}
	if err := beforeRestart.UpsertProject(ctx, domain.ProjectRecord{
		ID: "proj", Path: "/repo", RegisteredAt: now,
	}); err != nil {
		t.Fatalf("seed project: %v", err)
	}
	created, err := beforeRestart.CreateSession(ctx, domain.SessionRecord{
		ID: "session-1", ProjectID: "proj", Kind: domain.KindWorker,
		Harness: domain.HarnessClaudeCode, Mode: domain.SessionModeTUI,
		Metadata: domain.SessionMetadata{
			WorkspacePath: "/ws/session-1", Branch: "tp/session-1",
			RuntimeHandleID: "runtime-1", RuntimeLaunchID: "tui-generation-1",
			AgentSessionID: "native-1", AgentSessionIDLaunchID: "tui-generation-1",
		},
		Activity:      domain.Activity{State: domain.ActivityIdle, LastActivityAt: now},
		FirstSignalAt: now, CreatedAt: now, UpdatedAt: now,
	})
	if err != nil {
		t.Fatalf("seed session: %v", err)
	}
	_, inserted, err := beforeRestart.CreateSessionInterfaceTransition(ctx, domain.SessionInterfaceTransition{
		ID: "interrupted-provider-recovery", SessionID: created.ID,
		SourceMode: domain.SessionModeTUI, TargetMode: domain.SessionModeChat,
		Policy:               domain.SessionInterfaceTransitionDrain,
		HistoryPolicy:        domain.SessionInterfaceTransitionHistoryProvider,
		Phase:                domain.SessionInterfaceTransitionPreflighting,
		NativeConversationID: "native-1", CreatedAt: now, UpdatedAt: now,
	})
	if err != nil || !inserted {
		t.Fatalf("seed interrupted provider recovery: inserted=%v err=%v", inserted, err)
	}
	if err := beforeRestart.Close(); err != nil {
		t.Fatalf("close pre-restart store: %v", err)
	}

	afterRestart, err := sqlite.Open(dataDir)
	if err != nil {
		t.Fatalf("reopen durable store: %v", err)
	}
	t.Cleanup(func() {
		if err := afterRestart.Close(); err != nil {
			t.Errorf("close reopened store: %v", err)
		}
	})
	log := &[]string{}
	runtime := &transitionRuntime{fakeRuntime: &fakeRuntime{}, log: log}
	runtime.aliveByHandle = map[string]bool{"runtime-1": true}
	baseChat := &transitionChat{
		log: log, supportsChat: true,
		armed:   make(chan domain.SessionInterfaceTransitionPolicy, 1),
		aborted: make(chan struct{}, 1),
	}
	chat := &historyPolicyTransitionChat{transitionChat: baseChat}
	reconcileCtx, cancelReconcile := context.WithCancel(context.Background())
	t.Cleanup(cancelReconcile)
	restarted := New(Deps{
		Runtime: runtime, Agents: singleAgent{agent: transitionAgent{}}, Workspace: &fakeWorkspace{},
		Store: afterRestart, Messenger: &fakeMessenger{}, Chat: chat,
		Lifecycle:         &sqliteTransitionLifecycle{store: afterRestart},
		LookPath:          func(string) (string, error) { return "/bin/true", nil },
		NewLaunchID:       func() string { return "provider-retry-after-restart" },
		BackgroundContext: reconcileCtx,
	})
	useFastInterfaceTransitionTimings(restarted)

	if err := restarted.ReconcileStartupSafety(reconcileCtx); err != nil {
		t.Fatalf("reconcile startup safety: %v", err)
	}
	recovered, ok, err := afterRestart.GetLatestSessionInterfaceTransition(ctx, created.ID)
	if err != nil || !ok {
		t.Fatalf("read recovered transition: ok=%v err=%v", ok, err)
	}
	if recovered.Phase != domain.SessionInterfaceTransitionRecovery ||
		recovered.ErrorCode != "DAEMON_RESTARTED" ||
		recovered.HistoryPolicy != domain.SessionInterfaceTransitionHistoryProvider {
		t.Fatalf("recovered durable provider consent = %+v", recovered)
	}

	retry, err := restarted.StartInterfaceTransition(
		ctx,
		created.ID,
		domain.SessionModeChat,
		domain.SessionInterfaceTransitionDrain,
		domain.SessionInterfaceTransitionHistoryProvider,
	)
	if err != nil {
		t.Fatalf("restart provider-history recovery: %v", err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		settled, found, readErr := afterRestart.GetSessionInterfaceTransition(ctx, retry.ID)
		if readErr != nil {
			t.Fatalf("read restarted transition: %v", readErr)
		}
		if found && settled.Phase.Terminal() {
			if settled.Phase != domain.SessionInterfaceTransitionCompleted {
				t.Fatalf("restarted provider recovery = %+v", settled)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("restarted provider recovery did not settle: %+v", settled)
		}
		time.Sleep(5 * time.Millisecond)
	}
	if got := fmt.Sprint(chat.policies); got != "[provider_history]" {
		t.Fatalf("target history policies after restart = %s", got)
	}
}

func TestInterfaceTransitionProviderHistoryRecoveryDoesNotSurviveUnconsentedRestart(t *testing.T) {
	t.Parallel()

	manager, store, runtime, _, _ := newTransitionManager(t, domain.SessionModeTUI)
	now := time.Now()
	store.transitions["interrupted-strict-attempt"] = domain.SessionInterfaceTransition{
		ID: "interrupted-strict-attempt", SessionID: "session-1",
		SourceMode: domain.SessionModeTUI, TargetMode: domain.SessionModeChat,
		Policy:               domain.SessionInterfaceTransitionDrain,
		HistoryPolicy:        domain.SessionInterfaceTransitionHistoryStrict,
		Phase:                domain.SessionInterfaceTransitionPreflighting,
		NativeConversationID: "native-1", CreatedAt: now, UpdatedAt: now,
	}
	reconcileCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := manager.ReconcileStartupSafety(reconcileCtx); err != nil {
		t.Fatalf("reconcile startup safety: %v", err)
	}

	beforeDestroyed := runtime.destroyed
	_, err := manager.StartInterfaceTransition(
		context.Background(),
		"session-1",
		domain.SessionModeChat,
		domain.SessionInterfaceTransitionDrain,
		domain.SessionInterfaceTransitionHistoryProvider,
	)
	if !errors.Is(err, ErrInterfaceProviderHistoryRecoveryUnavailable) {
		t.Fatalf("unconsented post-restart provider recovery error = %v", err)
	}
	if runtime.destroyed != beforeDestroyed {
		t.Fatalf("rejected recovery touched source runtime: destroyed %d -> %d", beforeDestroyed, runtime.destroyed)
	}
}

func TestInterfaceTransitionProviderHistoryRecoveryRejectsGenericOrTrustedFailure(t *testing.T) {
	t.Parallel()

	manager, store, runtime, chat, _ := newTransitionManager(t, domain.SessionModeTUI)
	runtime.aliveByHandle = map[string]bool{"runtime-1": true}
	chat.startErr = &ports.ChatHistoryUnsettledError{Dimensions: []ports.ChatHistoryMismatchDimension{
		ports.ChatHistoryMismatchTrustedUserText,
	}}

	strict, err := manager.StartInterfaceTransition(context.Background(), "session-1", domain.SessionModeChat, domain.SessionInterfaceTransitionInterrupt, domain.SessionInterfaceTransitionHistoryStrict)

	if err != nil {
		t.Fatalf("start strict transition: %v", err)
	}
	strict = awaitTransition(t, store, strict.ID)
	if strict.ErrorCode != "TARGET_HISTORY_UNSETTLED" {
		t.Fatalf("trusted mismatch = %+v, want generic closed error code", strict)
	}
	beforeDestroyed := runtime.destroyed
	_, err = manager.StartInterfaceTransition(context.Background(), "session-1",
		domain.SessionModeChat, domain.SessionInterfaceTransitionDrain,
		domain.SessionInterfaceTransitionHistoryProvider)
	if !errors.Is(err, ErrInterfaceProviderHistoryRecoveryUnavailable) {
		t.Fatalf("provider-history request error = %v, want recovery unavailable", err)
	}
	if runtime.destroyed != beforeDestroyed {
		t.Fatalf("rejected provider recovery touched source runtime: destroyed %d -> %d", beforeDestroyed, runtime.destroyed)
	}
}
