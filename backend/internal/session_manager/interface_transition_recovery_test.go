package sessionmanager

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/lifecycle"
	"tallpine.eu/tallpine/backend/internal/ports"
	"tallpine.eu/tallpine/backend/internal/storage/sqlite"
)

func TestInterfaceTransitionRetriesAnAmbiguousSourceStopBeforeStartingTarget(t *testing.T) {
	t.Parallel()

	manager, store, runtime, _, log := newTransitionManager(t, domain.SessionModeTUI)
	runtime.stopErrors = []error{errors.New("tmux command timed out"), nil}
	runtime.aliveByHandle = map[string]bool{"runtime-1": true}

	transition, err := manager.StartInterfaceTransition(context.Background(), "session-1", domain.SessionModeChat, domain.SessionInterfaceTransitionDrain, domain.SessionInterfaceTransitionHistoryStrict)

	if err != nil {
		t.Fatal(err)
	}
	settled := awaitTransition(t, store, transition.ID)
	if settled.Phase != domain.SessionInterfaceTransitionCompleted {
		t.Fatalf("phase = %s, error = %s", settled.Phase, settled.ErrorDetail)
	}
	if got := fmt.Sprint(*log); got != "[stop:tui:runtime-1 stop:tui:runtime-1 start:chat]" {
		t.Fatalf("controller order = %s", got)
	}
}

func TestInterfaceTransitionDoesNotStartTargetWhenSourceStopRemainsAmbiguous(t *testing.T) {
	t.Parallel()

	manager, store, runtime, chat, _ := newTransitionManager(t, domain.SessionModeTUI)
	runtime.stopErrors = []error{errors.New("first stop failed"), errors.New("retry failed")}
	runtime.aliveByHandle = map[string]bool{"runtime-1": true}

	transition, err := manager.StartInterfaceTransition(context.Background(), "session-1", domain.SessionModeChat, domain.SessionInterfaceTransitionDrain, domain.SessionInterfaceTransitionHistoryStrict)

	if err != nil {
		t.Fatal(err)
	}
	settled := awaitTransition(t, store, transition.ID)
	if settled.Phase != domain.SessionInterfaceTransitionRecovery || settled.ErrorCode != "SOURCE_STOP_UNCERTAIN" {
		t.Fatalf("transition = %+v", settled)
	}
	if got := store.sessions["session-1"].Mode; got != domain.SessionModeTUI {
		t.Fatalf("mode = %s, want source TUI", got)
	}
	if chat.start.ProviderConversationID != "" {
		t.Fatalf("target Chat controller started with %q", chat.start.ProviderConversationID)
	}
}

func TestRecoverInterruptedTUIToChatRollsBackCommittedModeBeforeReconcile(t *testing.T) {
	t.Parallel()

	manager, store, _, _, _ := newTransitionManager(t, domain.SessionModeChat)
	now := time.Now()
	store.transitions["transition-1"] = domain.SessionInterfaceTransition{
		ID: "transition-1", SessionID: "session-1",
		SourceMode: domain.SessionModeTUI, TargetMode: domain.SessionModeChat,
		Policy:               domain.SessionInterfaceTransitionDrain,
		Phase:                domain.SessionInterfaceTransitionTargetStarting,
		NativeConversationID: "native-1",
		CreatedAt:            now,
		UpdatedAt:            now,
	}

	recovered, err := manager.transition().RecoverInterrupted(context.Background())
	if err != nil {
		t.Fatalf("recover interrupted transition: %v", err)
	}
	if len(recovered) != 1 || recovered[0].Phase != domain.SessionInterfaceTransitionRecovery {
		t.Fatalf("recovered transitions = %+v", recovered)
	}
	rec := store.sessions["session-1"]
	if rec.Mode != domain.SessionModeTUI {
		t.Fatalf("committed mode = %s, want source TUI until native replay can be required again", rec.Mode)
	}
	if rec.Metadata.AgentSessionID != "native-1" {
		t.Fatalf("source native conversation = %q, want native-1", rec.Metadata.AgentSessionID)
	}
}

func TestRecoverInterruptedClaudeTUIToChatPreservesPoisonedCheckpointThroughResumeSessionStart(t *testing.T) {
	t.Parallel()

	dataDir := t.TempDir()
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Millisecond)

	st, err := sqlite.Open(dataDir)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Errorf("close store: %v", err)
		}
	})
	if err := st.UpsertProject(ctx, domain.ProjectRecord{
		ID: "proj", Path: "/repo", RegisteredAt: now,
	}); err != nil {
		t.Fatalf("seed project: %v", err)
	}
	created, err := st.CreateSession(ctx, domain.SessionRecord{
		ID: "session-1", ProjectID: "proj", Kind: domain.KindWorker,
		Harness: domain.HarnessClaudeCode, Mode: domain.SessionModeChat,
		Metadata: domain.SessionMetadata{
			WorkspacePath: "/ws/session-1", Branch: "tp/session-1",
			AgentSessionID: "native-1", ProviderConversationID: "native-1",
			LatestUserPrompt:            "poisoned user checkpoint",
			LatestAssistantUpdate:       "poisoned assistant checkpoint",
			ConversationCheckpointState: domain.ConversationCheckpointLegacy,
		},
		Activity:      domain.Activity{State: domain.ActivityIdle, LastActivityAt: now},
		FirstSignalAt: now, CreatedAt: now, UpdatedAt: now,
	})
	if err != nil {
		t.Fatalf("seed session: %v", err)
	}
	_, inserted, err := st.CreateSessionInterfaceTransition(ctx, domain.SessionInterfaceTransition{
		ID: "interrupted-target-start", SessionID: created.ID,
		SourceMode: domain.SessionModeTUI, TargetMode: domain.SessionModeChat,
		Policy:               domain.SessionInterfaceTransitionDrain,
		HistoryPolicy:        domain.SessionInterfaceTransitionHistoryStrict,
		Phase:                domain.SessionInterfaceTransitionTargetStarting,
		NativeConversationID: "native-1", CreatedAt: now, UpdatedAt: now,
	})
	if err != nil || !inserted {
		t.Fatalf("seed interrupted transition: inserted=%v err=%v", inserted, err)
	}

	lcm := lifecycle.New(st, nil)
	log := &[]string{}
	runtime := &transitionRuntime{fakeRuntime: &fakeRuntime{}, log: log}
	baseChat := &transitionChat{
		log: log, supportsChat: true,
		armed:   make(chan domain.SessionInterfaceTransitionPolicy, 1),
		aborted: make(chan struct{}, 1),
	}
	chat := &historyPolicyTransitionChat{transitionChat: baseChat}
	reconcileCtx, cancelReconcile := context.WithCancel(context.Background())
	t.Cleanup(cancelReconcile)
	manager := New(Deps{
		Runtime: runtime, Agents: singleAgent{agent: transitionAgent{}}, Workspace: &fakeWorkspace{},
		Store: st, Messenger: &fakeMessenger{}, Chat: chat, Lifecycle: lcm,
		LookPath:          func(string) (string, error) { return "/bin/true", nil },
		NewLaunchID:       func() string { return "claude-resume-generation" },
		BackgroundContext: reconcileCtx,
	})
	useFastInterfaceTransitionTimings(manager)

	if err := manager.ReconcileStartupSafety(reconcileCtx); err != nil {
		t.Fatalf("reconcile startup safety: %v", err)
	}
	if err := manager.ReconcileBackground(reconcileCtx); err != nil {
		t.Fatalf("reconcile background: %v", err)
	}
	stopped, ok, err := st.GetSession(ctx, created.ID)
	if err != nil || !ok || stopped.Activity.State != domain.ActivityExited || stopped.Metadata.RuntimeLaunchID != "" {
		t.Fatalf("startup must leave the interrupted source stopped: session=%+v err=%v", stopped, err)
	}
	if _, err := manager.ResumeAgentWithMode(ctx, created.ID); err != nil {
		t.Fatalf("explicitly resume source: %v", err)
	}
	relaunched, ok, err := st.GetSession(ctx, created.ID)
	if err != nil || !ok {
		t.Fatalf("read relaunched source: ok=%v err=%v", ok, err)
	}
	if relaunched.Mode != domain.SessionModeTUI ||
		relaunched.Metadata.RuntimeLaunchID != "claude-resume-generation" {
		t.Fatalf("relaunched source = %+v", relaunched)
	}
	if relaunched.Metadata.AgentSessionIDLaunchID != "claude-resume-generation" {
		t.Fatalf("resumed native identity launch = %q, want exact Claude resume generation",
			relaunched.Metadata.AgentSessionIDLaunchID)
	}

	if err := lcm.ApplyActivitySignal(ctx, created.ID, ports.ActivitySignal{
		Event: "session-start", AgentSessionID: "native-1",
		LaunchID: "claude-resume-generation", Valid: true, State: domain.ActivityIdle,
	}); err != nil {
		t.Fatalf("apply Claude resume SessionStart: %v", err)
	}
	afterSessionStart, ok, err := st.GetSession(ctx, created.ID)
	if err != nil || !ok {
		t.Fatalf("read resumed session: ok=%v err=%v", ok, err)
	}
	checkpoint := afterSessionStart.Metadata
	if checkpoint.ConversationCheckpointState != domain.ConversationCheckpointLegacy ||
		checkpoint.LatestUserPrompt != "poisoned user checkpoint" ||
		checkpoint.LatestAssistantUpdate != "poisoned assistant checkpoint" {
		t.Fatalf("checkpoint after exact Claude resume SessionStart = %+v, want poison retained", checkpoint)
	}

	retry, err := manager.StartInterfaceTransition(ctx, created.ID, domain.SessionModeChat,
		domain.SessionInterfaceTransitionDrain, domain.SessionInterfaceTransitionHistoryStrict)
	if err != nil {
		t.Fatalf("start ordinary strict retry: %v", err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		settled, found, readErr := st.GetSessionInterfaceTransition(ctx, retry.ID)
		if readErr != nil {
			t.Fatalf("read strict retry: %v", readErr)
		}
		if found && settled.Phase.Terminal() {
			if settled.ErrorCode != "TARGET_HISTORY_UNTRUSTED_TEXT_MISMATCH" {
				t.Fatalf("ordinary strict retry = %+v, want poisoned checkpoint to remain closed", settled)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("ordinary strict retry did not settle: %+v", settled)
		}
		time.Sleep(5 * time.Millisecond)
	}
}
