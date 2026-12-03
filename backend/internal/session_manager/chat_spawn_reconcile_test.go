package sessionmanager

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
	browsersvc "tallpine.eu/tallpine/backend/internal/service/browser"
)

func TestReconcileLive_ChatReconnectPreservesActivity(t *testing.T) {
	t.Parallel()

	launcher := &recordingLauncher{liveReconnect: true}
	m, st, _ := newChatManager(launcher)
	m.browserCapabilities = browsersvc.NewAuthority()
	before := time.Unix(100, 0).UTC()
	m.clock = func() time.Time { return before.Add(time.Minute) }
	rec := domain.SessionRecord{ID: "mer-1", ProjectID: chatTestProject, Kind: domain.KindWorker,
		Harness: domain.HarnessCodex, Mode: domain.SessionModeChat,
		Activity: domain.Activity{State: domain.ActivityBlocked, LastActivityAt: before}, UpdatedAt: before,
		Metadata: domain.SessionMetadata{Branch: "tp/mer-1/root", WorkspacePath: "/ws/mer-1", ProviderConversationID: "thread-1"}}
	st.sessions[rec.ID] = rec
	if err := m.reconcileLive(context.Background(), rec); err != nil {
		t.Fatal(err)
	}
	if st.sessions[rec.ID].Activity != rec.Activity {
		t.Fatal("live reconnect reset activity")
	}
	if !st.sessions[rec.ID].UpdatedAt.Equal(before) {
		t.Fatalf("live reconnect changed recency from %s to %s", before, st.sessions[rec.ID].UpdatedAt)
	}
	if m.lcm.(*fakeLCM).completed != 0 {
		t.Fatal("live reconnect used the spawn lifecycle")
	}
}

func TestReconcileLive_ChatRelaunchesInExistingWorktree(t *testing.T) {
	t.Parallel()

	launcher := &recordingLauncher{}
	m, st, rt := newChatManager(launcher)
	ws := m.workspace.(*fakeWorkspace)
	lcm := m.lcm.(*fakeLCM)
	rec := domain.SessionRecord{
		ID: "mer-1", ProjectID: chatTestProject, Kind: domain.KindWorker,
		Harness: domain.HarnessCodex, Mode: domain.SessionModeChat,
		Metadata: domain.SessionMetadata{
			Branch: "tp/mer-1/root", WorkspacePath: "/ws/mer-1",
			ProviderConversationID: "thread-existing",
		},
	}
	st.sessions[rec.ID] = rec

	if err := m.reconcileLive(context.Background(), rec); err != nil {
		t.Fatalf("reconcileLive: %v", err)
	}
	if len(launcher.started) != 1 || launcher.started[0].ProviderConversationID != "thread-existing" {
		t.Fatalf("chat starts = %+v, want one native resume", launcher.started)
	}
	if rt.created != 0 {
		t.Fatalf("terminal runtime Create calls = %d, want 0 for Chat", rt.created)
	}
	if ws.stashCalls != 0 {
		t.Fatalf("StashUncommitted calls = %d, want 0", ws.stashCalls)
	}
	if lcm.terminated[rec.ID] != 0 || st.sessions[rec.ID].IsTerminated {
		t.Fatalf("chat session was terminated during in-place recovery: calls=%d row=%+v", lcm.terminated[rec.ID], st.sessions[rec.ID])
	}
	if len(ws.restoreConfigs) != 1 || ws.restoreConfigs[0].Path != rec.Metadata.WorkspacePath {
		t.Fatalf("Restore configs = %+v, want existing Chat worktree", ws.restoreConfigs)
	}
	// B190: a Chat provider may still be live and reconnected, so reconcile
	// must not let Restore fast-forward its worktree.
	if ws.restoreConfigs[0].RefreshOrchestrator {
		t.Fatal("Chat reconcile opted in to the orchestrator worktree refresh")
	}
}

func TestReconcileLive_StandaloneChatRelaunchesInExistingWorkspace(t *testing.T) {
	t.Parallel()

	launcher := &recordingLauncher{}
	m, st, rt := newChatManager(launcher)
	ws := m.workspace.(*fakeWorkspace)
	lcm := m.lcm.(*fakeLCM)
	rec := domain.SessionRecord{
		ID: "standalone-1", Kind: domain.KindWorker,
		Harness: domain.HarnessCodex, Mode: domain.SessionModeChat,
		Activity: domain.Activity{State: domain.ActivityActive},
		Metadata: domain.SessionMetadata{
			WorkspacePath:          "/ws/standalone-1",
			ProviderConversationID: "thread-existing",
		},
	}
	st.sessions[rec.ID] = rec

	if err := m.reconcileLive(context.Background(), rec); err != nil {
		t.Fatalf("reconcileLive: %v", err)
	}
	if len(launcher.started) != 1 || launcher.started[0].ProviderConversationID != "thread-existing" {
		t.Fatalf("chat starts = %+v, want one native resume", launcher.started)
	}
	if rt.created != 0 {
		t.Fatalf("terminal runtime Create calls = %d, want 0 for Chat", rt.created)
	}
	if lcm.terminated[rec.ID] != 0 || st.sessions[rec.ID].IsTerminated {
		t.Fatalf("standalone session was terminated during boot recovery: calls=%d row=%+v", lcm.terminated[rec.ID], st.sessions[rec.ID])
	}
	if len(ws.restoreConfigs) != 1 {
		t.Fatalf("Restore configs = %+v, want one standalone restore", ws.restoreConfigs)
	}
	got := ws.restoreConfigs[0]
	if got.ProjectID != "" || got.Branch != "" || got.Path != rec.Metadata.WorkspacePath {
		t.Fatalf("standalone restore config = %+v, want projectless branchless existing workspace", got)
	}
}

func TestReconcileLive_StandaloneChatFailureRemainsRecoverable(t *testing.T) {
	t.Parallel()

	launcher := &recordingLauncher{startErr: fmt.Errorf("read Codex version: exit status 127: %w", ports.ErrChatDriverIncompatible)}
	m, st, rt := newChatManager(launcher)
	ws := m.workspace.(*fakeWorkspace)
	lcm := m.lcm.(*fakeLCM)
	rec := domain.SessionRecord{
		ID: "standalone-1", Kind: domain.KindWorker,
		Harness: domain.HarnessCodex, Mode: domain.SessionModeChat,
		Activity: domain.Activity{State: domain.ActivityActive},
		Metadata: domain.SessionMetadata{
			WorkspacePath:          "/ws/standalone-1",
			ProviderConversationID: "thread-existing",
		},
	}
	st.sessions[rec.ID] = rec

	err := m.reconcileLive(context.Background(), rec)
	if !errors.Is(err, ports.ErrChatDriverIncompatible) {
		t.Fatalf("reconcileLive error = %v, want ErrChatDriverIncompatible", err)
	}
	got := st.sessions[rec.ID]
	if got.IsTerminated || got.Activity.State != domain.ActivityExited {
		t.Fatalf("failed standalone recovery = %+v, want live/exited", got)
	}
	if got.Metadata.ProviderConversationID != rec.Metadata.ProviderConversationID || got.Metadata.WorkspacePath != rec.Metadata.WorkspacePath {
		t.Fatalf("failed standalone recovery lost durable identity: %+v", got.Metadata)
	}
	if rt.created != 0 || rt.destroyed != 0 || ws.stashCalls != 0 || lcm.terminated[rec.ID] != 0 {
		t.Fatalf("failed standalone recovery tore down state: runtime=(%d,%d) stash=%d terminated=%d",
			rt.created, rt.destroyed, ws.stashCalls, lcm.terminated[rec.ID])
	}
}

func TestReconcileLive_ChatCompatibilityFailureLeavesNativeResumeRecoverable(t *testing.T) {
	t.Parallel()

	launcher := &recordingLauncher{startErr: fmt.Errorf("read Codex version: exit status 127: %w", ports.ErrChatDriverIncompatible)}
	m, st, rt := newChatManager(launcher)
	ws := m.workspace.(*fakeWorkspace)
	lcm := m.lcm.(*fakeLCM)
	rec := domain.SessionRecord{
		ID: "mer-1", ProjectID: chatTestProject, Kind: domain.KindWorker,
		Harness: domain.HarnessCodex, Mode: domain.SessionModeChat,
		Activity: domain.Activity{State: domain.ActivityActive},
		Metadata: domain.SessionMetadata{
			Branch: "tp/mer-1/root", WorkspacePath: "/ws/mer-1",
			ProviderConversationID: "01a03c61-23a9-7111-95e9-2bacb04eb064",
		},
	}
	st.sessions[rec.ID] = rec

	err := m.reconcileLive(context.Background(), rec)
	if !errors.Is(err, ports.ErrChatDriverIncompatible) {
		t.Fatalf("reconcileLive error = %v, want ErrChatDriverIncompatible", err)
	}
	got := st.sessions[rec.ID]
	if got.IsTerminated || got.Activity.State != domain.ActivityExited {
		t.Fatalf("failed Chat resume = %+v, want live/exited", got)
	}
	if got.Metadata.ProviderConversationID != rec.Metadata.ProviderConversationID {
		t.Fatalf("provider conversation id = %q, want preserved %q", got.Metadata.ProviderConversationID, rec.Metadata.ProviderConversationID)
	}
	if rt.created != 0 || rt.destroyed != 0 || ws.stashCalls != 0 || lcm.terminated[rec.ID] != 0 {
		t.Fatalf("failed Chat resume tore down state: runtime=(%d,%d) stash=%d terminated=%d",
			rt.created, rt.destroyed, ws.stashCalls, lcm.terminated[rec.ID])
	}

	launcher.startErr = nil
	if _, err := m.ResumeAgentWithMode(context.Background(), rec.ID); err != nil {
		t.Fatalf("ResumeAgentWithMode after dependency recovery: %v", err)
	}
}

func TestReconcileLive_ChatFailureAfterGenerationClaimLeavesSessionExited(t *testing.T) {
	t.Parallel()

	base := &recordingLauncher{}
	m, st, rt := newChatManager(base)
	launcher := &generationClaimFailureLauncher{
		recordingLauncher: base,
		store:             st,
		generation:        "claimed-generation",
		err:               errors.New("read native history: provider unavailable"),
	}
	m.chat = launcher
	ws := m.workspace.(*fakeWorkspace)
	lcm := m.lcm.(*fakeLCM)
	now := time.Date(2026, time.August, 27, 16, 54, 0, 0, time.UTC)
	rec := domain.SessionRecord{
		ID: "mer-1", ProjectID: chatTestProject, Kind: domain.KindWorker,
		Harness: domain.HarnessCodex, Mode: domain.SessionModeChat,
		Activity: domain.Activity{State: domain.ActivityActive}, UpdatedAt: now,
		Metadata: domain.SessionMetadata{
			Branch: "tp/mer-1/root", WorkspacePath: "/ws/mer-1",
			ProviderConversationID: "thread-existing", ControllerGeneration: "old-generation",
		},
	}
	st.sessions[rec.ID] = rec

	err := m.reconcileLive(context.Background(), rec)
	if err == nil || !strings.Contains(err.Error(), "read native history") {
		t.Fatalf("reconcileLive error = %v, want post-claim history failure", err)
	}
	got := st.sessions[rec.ID]
	if got.IsTerminated || got.Activity.State != domain.ActivityExited {
		t.Fatalf("post-claim Chat failure = %+v, want live/exited", got)
	}
	if got.Metadata.ControllerGeneration != "claimed-generation" {
		t.Fatalf("controller generation = %q, want claimed epoch retained as stale-signal fence", got.Metadata.ControllerGeneration)
	}
	if launcher.HasLiveChatController(rec.ID) {
		t.Fatal("failed post-claim launch unexpectedly published a live controller")
	}
	if got.Metadata.ProviderConversationID != rec.Metadata.ProviderConversationID || got.Metadata.WorkspacePath != rec.Metadata.WorkspacePath {
		t.Fatalf("post-claim failure lost native identity/worktree: %+v", got.Metadata)
	}
	if rt.created != 0 || rt.destroyed != 0 || ws.stashCalls != 0 || lcm.terminated[rec.ID] != 0 {
		t.Fatalf("post-claim Chat failure tore down state: runtime=(%d,%d) stash=%d terminated=%d",
			rt.created, rt.destroyed, ws.stashCalls, lcm.terminated[rec.ID])
	}
}

func TestRestoreTerminatedChatOrchestratorAfterCompatibilityRecoveryKeepsIdentity(t *testing.T) {
	t.Parallel()

	launcher := &recordingLauncher{startErr: fmt.Errorf("read Codex version: exit status 127: %w", ports.ErrChatDriverIncompatible)}
	m, st, rt := newChatManager(launcher)
	rec := domain.SessionRecord{
		ID: "mer-176", ProjectID: chatTestProject, Kind: domain.KindOrchestrator,
		Harness: domain.HarnessCodex, Mode: domain.SessionModeChat,
		IsTerminated: true, Activity: domain.Activity{State: domain.ActivityExited},
		Metadata: domain.SessionMetadata{
			Branch: "main", WorkspacePath: "/ws/mer-176",
			ProviderConversationID: "01a03c61-23a9-7111-95e9-2bacb04eb064",
		},
	}
	st.sessions[rec.ID] = rec

	if _, err := m.RestoreWithMode(context.Background(), rec.ID); !errors.Is(err, ports.ErrChatDriverIncompatible) {
		t.Fatalf("first RestoreWithMode error = %v, want ErrChatDriverIncompatible", err)
	}
	afterFailure := st.sessions[rec.ID]
	if !afterFailure.IsTerminated || afterFailure.Metadata.ProviderConversationID != rec.Metadata.ProviderConversationID ||
		afterFailure.Metadata.WorkspacePath != rec.Metadata.WorkspacePath {
		t.Fatalf("failed restore changed recoverable orchestrator: %+v", afterFailure)
	}

	launcher.startErr = nil
	result, err := m.RestoreWithMode(context.Background(), rec.ID)
	if err != nil {
		t.Fatalf("RestoreWithMode after dependency recovery: %v", err)
	}
	if result.Session.ID != rec.ID || result.Session.IsTerminated || result.Mode != RestoreModeNative {
		t.Fatalf("restored orchestrator = %+v mode=%q, want original live session with native resume", result.Session, result.Mode)
	}
	resumed := launcher.started[len(launcher.started)-1]
	if resumed.ProviderConversationID != rec.Metadata.ProviderConversationID || rt.created != 0 {
		t.Fatalf("restore continuity = provider %q runtime creates %d, want %q and no terminal runtime",
			resumed.ProviderConversationID, rt.created, rec.Metadata.ProviderConversationID)
	}
}

func TestHistoricalChatHandoffRequiresLatestCompletedMatchingTransition(t *testing.T) {
	t.Parallel()

	const (
		sessionID = domain.SessionID("mer-248")
		provider  = "native-248"
	)
	newStore := func() *historicalChatRestoreStore {
		transitions := newTransitionStore()
		return &historicalChatRestoreStore{
			transitionStore: transitions,
			conversation: domain.ConversationRecord{
				ID: "project-conversation", Scope: domain.ConversationScopeProject,
				ProjectID: chatTestProject, SessionID: sessionID, ActiveBranchID: "old-root",
			},
			activeBranch: domain.ConversationBranch{
				ID: "old-root", ConversationID: "project-conversation",
				SessionID: "mer-88", ProviderConversationID: "native-88", Active: true,
			},
		}
	}
	record := domain.SessionRecord{
		ID: sessionID, ProjectID: chatTestProject, Kind: domain.KindOrchestrator,
		Harness: domain.HarnessCodex, Mode: domain.SessionModeChat, IsTerminated: true,
		Metadata: domain.SessionMetadata{ProviderConversationID: provider},
	}
	now := time.Date(2026, 8, 28, 7, 0, 0, 0, time.UTC)

	t.Run("matching latest transition reserves deterministic boundary", func(t *testing.T) {
		st := newStore()
		st.transitions["handoff-248"] = domain.SessionInterfaceTransition{
			ID: "handoff-248", SessionID: sessionID,
			SourceMode: domain.SessionModeTUI, TargetMode: domain.SessionModeChat,
			Phase: domain.SessionInterfaceTransitionCompleted, NativeConversationID: provider,
			CreatedAt: now, CompletedAt: now,
		}
		m := New(Deps{Store: st})
		got, err := m.prepareRecoveredChatProviderHandoff(context.Background(), record)
		if err != nil {
			t.Fatalf("prepareChatProviderHandoff: %v", err)
		}
		if got == nil || got.BoundaryID != "handoff-248:provider" {
			t.Fatalf("provider handoff = %+v, want deterministic handoff boundary", got)
		}
	})

	t.Run("newer transition prevents stale proof", func(t *testing.T) {
		st := newStore()
		st.transitions["matching-old"] = domain.SessionInterfaceTransition{
			ID: "matching-old", SessionID: sessionID,
			SourceMode: domain.SessionModeTUI, TargetMode: domain.SessionModeChat,
			Phase: domain.SessionInterfaceTransitionCompleted, NativeConversationID: provider,
			CreatedAt: now,
		}
		st.transitions["newer-other-provider"] = domain.SessionInterfaceTransition{
			ID: "newer-other-provider", SessionID: sessionID,
			SourceMode: domain.SessionModeTUI, TargetMode: domain.SessionModeChat,
			Phase: domain.SessionInterfaceTransitionCompleted, NativeConversationID: "native-other",
			CreatedAt: now.Add(time.Minute),
		}
		m := New(Deps{Store: st})
		got, err := m.prepareRecoveredChatProviderHandoff(context.Background(), record)
		if err != nil {
			t.Fatalf("prepareChatProviderHandoff: %v", err)
		}
		if got != nil {
			t.Fatalf("provider handoff = %+v, want no repair from stale transition proof", got)
		}
	})

	t.Run("current owner is never forked", func(t *testing.T) {
		st := newStore()
		st.transitions["handoff-current"] = domain.SessionInterfaceTransition{
			ID: "handoff-current", SessionID: sessionID,
			SourceMode: domain.SessionModeTUI, TargetMode: domain.SessionModeChat,
			Phase: domain.SessionInterfaceTransitionCompleted, NativeConversationID: provider,
			CreatedAt: now,
		}
		st.activeBranch.SessionID = sessionID
		st.activeBranch.ProviderConversationID = provider
		m := New(Deps{Store: st})
		got, err := m.prepareRecoveredChatProviderHandoff(context.Background(), record)
		if err != nil {
			t.Fatalf("prepareChatProviderHandoff: %v", err)
		}
		if got != nil {
			t.Fatalf("provider handoff = %+v, want ordinary idempotent resume", got)
		}
	})

	t.Run("matching proof cannot rebind a newer owner", func(t *testing.T) {
		st := newStore()
		st.transitions["handoff-no-owner"] = domain.SessionInterfaceTransition{
			ID: "handoff-no-owner", SessionID: sessionID,
			SourceMode: domain.SessionModeTUI, TargetMode: domain.SessionModeChat,
			Phase: domain.SessionInterfaceTransitionCompleted, NativeConversationID: provider,
			CreatedAt: now,
		}
		st.conversationErr = domain.ErrNoConversation
		m := New(Deps{Store: st})
		if _, err := m.prepareRecoveredChatProviderHandoff(context.Background(), record); !errors.Is(err, domain.ErrNoConversation) {
			t.Fatalf("prepareChatProviderHandoff error = %v, want current-owner proof failure", err)
		}
	})
}

func TestRestoreTerminatedChatOrchestratorPassesProvenProviderBoundary(t *testing.T) {
	t.Parallel()

	const sessionID = domain.SessionID("mer-248")
	st := &historicalChatRestoreStore{
		transitionStore: newTransitionStore(),
		conversation: domain.ConversationRecord{
			ID: "project-conversation", Scope: domain.ConversationScopeProject,
			ProjectID: chatTestProject, SessionID: sessionID, ActiveBranchID: "old-root",
		},
		activeBranch: domain.ConversationBranch{
			ID: "old-root", ConversationID: "project-conversation",
			SessionID: "mer-88", ProviderConversationID: "native-88", Active: true,
		},
	}
	st.projects["mer"] = domain.ProjectRecord{ID: "mer", Config: testRoleAgents()}
	rec := domain.SessionRecord{
		ID: sessionID, ProjectID: chatTestProject, Kind: domain.KindOrchestrator,
		Harness: domain.HarnessCodex, Mode: domain.SessionModeChat, IsTerminated: true,
		Activity: domain.Activity{State: domain.ActivityExited},
		Metadata: domain.SessionMetadata{
			Branch: "tp/orchestrator", WorkspacePath: "/ws/mer-248",
			ProviderConversationID: "native-248",
		},
	}
	st.sessions[sessionID] = rec
	st.transitions["handoff-248"] = domain.SessionInterfaceTransition{
		ID: "handoff-248", SessionID: sessionID,
		SourceMode: domain.SessionModeTUI, TargetMode: domain.SessionModeChat,
		Phase:                domain.SessionInterfaceTransitionCompleted,
		NativeConversationID: rec.Metadata.ProviderConversationID,
		CreatedAt:            time.Now().UTC(), CompletedAt: time.Now().UTC(),
	}
	providerErr := errors.New("provider unavailable")
	launcher := &recordingLauncher{startErr: providerErr}
	m := New(Deps{
		Runtime: &fakeRuntime{}, Agents: fakeAgents{}, Workspace: &fakeWorkspace{},
		Store: st, Messenger: &fakeMessenger{}, Chat: launcher,
		Lifecycle: &fakeLCM{store: st.fakeStore}, DataDir: "/tallpine-test-data",
	})

	if _, err := m.RestoreWithMode(context.Background(), sessionID); !errors.Is(err, providerErr) {
		t.Fatalf("RestoreWithMode error = %v, want provider failure", err)
	}
	if len(launcher.started) != 1 {
		t.Fatalf("Chat starts = %d, want 1", len(launcher.started))
	}
	start := launcher.started[0]
	if start.ProviderConversationID != "native-248" || start.ProviderHandoff == nil || start.ProviderHandoff.BoundaryID != "handoff-248:provider" {
		t.Fatalf("historical restore start = provider %q handoff %+v",
			start.ProviderConversationID, start.ProviderHandoff)
	}
	if got := st.sessions[sessionID]; !got.IsTerminated || got.Metadata.ProviderConversationID != "native-248" {
		t.Fatalf("failed provider resume changed terminated target: %+v", got)
	}
}
