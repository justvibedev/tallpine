package sessionmanager

import (
	"context"
	"strings"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/lifecycle"
	"tallpine.eu/tallpine/backend/internal/ports"
	"tallpine.eu/tallpine/backend/internal/storage/sqlite"
)

func TestSend_PaneFallbackCannotPairLostPromptHookWithPriorTrustedAssistant(t *testing.T) {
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
		Harness: domain.HarnessClaudeCode, Mode: domain.SessionModeTUI,
		Metadata: domain.SessionMetadata{
			WorkspacePath: "/ws/session-1", Branch: "tp/session-1",
			RuntimeHandleID: "runtime-1", RuntimeLaunchID: "terminal-generation",
			AgentSessionID: "native-1", AgentSessionIDLaunchID: "terminal-generation",
			LatestUserPrompt: "prior trusted prompt", LatestAssistantUpdate: "prior trusted answer",
			ConversationCheckpointState:      domain.ConversationCheckpointComplete,
			ConversationCheckpointGeneration: "terminal-generation",
			ConversationCheckpointNativeID:   "native-1",
		},
		Activity:      domain.Activity{State: domain.ActivityIdle, LastActivityAt: now},
		FirstSignalAt: now, CreatedAt: now, UpdatedAt: now,
	})
	if err != nil {
		t.Fatalf("seed session: %v", err)
	}

	lcm := lifecycle.New(st, nil)
	manager := New(Deps{
		Runtime: &fakeRuntime{}, Agents: singleAgent{agent: fakeAgent{}}, Workspace: &fakeWorkspace{},
		Store: st, Messenger: &fakeMessenger{}, Lifecycle: lcm,
	})
	if err := manager.SendWithOptions(ctx, created.ID, "new prompt whose UserPromptSubmit hook is lost", nil, ports.MessageDeliveryOptions{AuthoredByUser: true}); err != nil {
		t.Fatalf("send pane prompt: %v", err)
	}
	afterFallback, ok, err := st.GetSession(ctx, created.ID)
	if err != nil || !ok {
		t.Fatalf("read fallback checkpoint: ok=%v err=%v", ok, err)
	}
	checkpoint := afterFallback.Metadata
	if checkpoint.LatestUserPrompt != "new prompt whose UserPromptSubmit hook is lost" ||
		checkpoint.LatestAssistantUpdate != "" ||
		checkpoint.ConversationCheckpointState != domain.ConversationCheckpointLegacy ||
		checkpoint.ConversationCheckpointGeneration != "" ||
		checkpoint.ConversationCheckpointNativeID != "" {
		t.Fatalf("pane fallback checkpoint = %+v, want untrusted new prompt with prior assistant/provenance cleared", checkpoint)
	}

	// A delayed Stop from the old trusted turn must not borrow the new pane
	// prompt after its UserPromptSubmit hook was lost.
	if err := lcm.ApplyActivitySignal(ctx, created.ID, ports.ActivitySignal{
		Event: "stop", AgentSessionID: "native-1", LatestAssistantUpdate: "delayed prior answer",
		LaunchID: "terminal-generation", Valid: true, State: domain.ActivityIdle,
	}); err != nil {
		t.Fatalf("apply delayed prior Stop: %v", err)
	}
	afterDelayedStop, ok, err := st.GetSession(ctx, created.ID)
	if err != nil || !ok {
		t.Fatalf("read after delayed Stop: ok=%v err=%v", ok, err)
	}
	if afterDelayedStop.Metadata.LatestAssistantUpdate != "" ||
		afterDelayedStop.Metadata.ConversationCheckpointState != domain.ConversationCheckpointLegacy ||
		!afterDelayedStop.Metadata.ConversationCheckpointUnsettled {
		t.Fatalf("delayed Stop paired with pane fallback: %+v", afterDelayedStop.Metadata)
	}

	if err := lcm.ApplyActivitySignal(ctx, created.ID, ports.ActivitySignal{
		Event: "user-prompt-submit", AgentSessionID: "native-1",
		LatestUserPrompt: "later canonical prompt",
		LaunchID:         "terminal-generation", Valid: true, State: domain.ActivityActive,
	}); err != nil {
		t.Fatalf("apply later canonical UserPromptSubmit: %v", err)
	}
	if err := lcm.ApplyActivitySignal(ctx, created.ID, ports.ActivitySignal{
		Event: "stop", AgentSessionID: "native-1", LatestAssistantUpdate: "new trusted answer",
		LaunchID: "terminal-generation", Valid: true, State: domain.ActivityIdle,
	}); err != nil {
		t.Fatalf("apply canonical Stop: %v", err)
	}
	afterHooks, ok, err := st.GetSession(ctx, created.ID)
	if err != nil || !ok {
		t.Fatalf("read promoted checkpoint: ok=%v err=%v", ok, err)
	}
	promoted := afterHooks.Metadata
	// Hooks without native identities cannot repair the missing witness, even
	// after another prompt. Only transcript-backed admission can prove a pair.
	if promoted.LatestUserPrompt != "later canonical prompt" ||
		promoted.LatestAssistantUpdate != "" ||
		promoted.ConversationCheckpointState != domain.ConversationCheckpointPrompt ||
		promoted.ConversationCheckpointGeneration != "terminal-generation" ||
		promoted.ConversationCheckpointNativeID != "native-1" ||
		!promoted.ConversationCheckpointUnsettled ||
		!strings.Contains(promoted.NativeCheckpointEvidence, `"invalid":true`) {
		t.Fatalf("unproven canonical hooks certified completion: %+v", promoted)
	}
}

func TestActivitySignal_CASRetryPreservesCorrelatedPermissionPost(t *testing.T) {
	t.Parallel()

	dataDir := t.TempDir()
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Millisecond)
	baseStore, err := sqlite.Open(dataDir)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() {
		if err := baseStore.Close(); err != nil {
			t.Errorf("close store: %v", err)
		}
	})
	st := &activityProjectionBarrierStore{
		Store: baseStore, updateEntered: make(chan struct{}), releaseUpdate: make(chan struct{}),
		// The permission request is the first projection. Let it establish the
		// blocked row, then interleave the correlated post at the next CAS.
		skipUpdates: 1,
	}
	t.Cleanup(func() {
		select {
		case <-st.releaseUpdate:
		default:
			close(st.releaseUpdate)
		}
	})
	if err := st.UpsertProject(ctx, domain.ProjectRecord{
		ID: "proj", Path: "/repo", RegisteredAt: now,
	}); err != nil {
		t.Fatalf("seed project: %v", err)
	}
	created, err := st.CreateSession(ctx, domain.SessionRecord{
		ID: "session-1", ProjectID: "proj", Kind: domain.KindWorker,
		Harness: domain.HarnessClaudeCode, Mode: domain.SessionModeTUI,
		Metadata: domain.SessionMetadata{
			WorkspacePath: "/ws/session-1", Branch: "tp/session-1",
			RuntimeHandleID: "runtime-1", RuntimeLaunchID: "terminal-generation",
		},
		Activity:      domain.Activity{State: domain.ActivityActive, LastActivityAt: now},
		FirstSignalAt: now, CreatedAt: now, UpdatedAt: now,
	})
	if err != nil {
		t.Fatalf("seed session: %v", err)
	}

	lcm := lifecycle.New(st, nil)
	if err := lcm.ApplyActivitySignal(ctx, created.ID, ports.ActivitySignal{
		Event: "pre-tool-use", ToolName: "Bash", ToolUseID: "tool-1",
		LaunchID: "terminal-generation", Valid: true, State: domain.ActivityActive,
	}); err != nil {
		t.Fatalf("apply pre-tool-use: %v", err)
	}
	if err := lcm.ApplyActivitySignal(ctx, created.ID, ports.ActivitySignal{
		Event: "permission-request", ToolName: "Bash", ToolUseID: "tool-1",
		LaunchID: "terminal-generation", Valid: true, State: domain.ActivityBlocked,
	}); err != nil {
		t.Fatalf("apply permission request: %v", err)
	}
	blocked, ok, err := st.GetSession(ctx, created.ID)
	if err != nil || !ok || blocked.Activity.State != domain.ActivityBlocked {
		t.Fatalf("permission request did not block: session=%+v ok=%v err=%v", blocked, ok, err)
	}

	postDone := make(chan error, 1)
	go func() {
		postDone <- lcm.ApplyActivitySignal(ctx, created.ID, ports.ActivitySignal{
			Event: "post-tool-use", ToolName: "Bash", ToolUseID: "tool-1",
			LaunchID: "terminal-generation", Valid: true, State: domain.ActivityActive,
		})
	}()
	select {
	case <-st.updateEntered:
	case <-time.After(time.Second):
		t.Fatal("correlated post did not reach the storage barrier")
	}
	if changed, err := st.RecordSessionLatestUserPrompt(
		ctx, created.ID, "pane prompt during permission post", blocked.UpdatedAt.Add(time.Second),
	); err != nil || !changed {
		t.Fatalf("advance session revision: changed=%v err=%v", changed, err)
	}
	close(st.releaseUpdate)
	if err := <-postDone; err != nil {
		t.Fatalf("apply correlated post: %v", err)
	}

	after, ok, err := st.GetSession(ctx, created.ID)
	if err != nil || !ok {
		t.Fatalf("read session after CAS retry: ok=%v err=%v", ok, err)
	}
	if after.Activity.State != domain.ActivityActive {
		t.Fatalf("correlated permission post left activity %q, want active", after.Activity.State)
	}
	if after.Metadata.LatestUserPrompt != "pane prompt during permission post" ||
		after.Metadata.LatestAssistantUpdate != "" ||
		after.Metadata.ConversationCheckpointState != domain.ConversationCheckpointLegacy {
		t.Fatalf("CAS retry overwrote concurrent pane checkpoint: %+v", after.Metadata)
	}
}

func TestSend_PaneFallbackWinsAgainstStaleLifecycleProjection(t *testing.T) {
	t.Parallel()

	dataDir := t.TempDir()
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Millisecond)
	baseStore, err := sqlite.Open(dataDir)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() {
		if err := baseStore.Close(); err != nil {
			t.Errorf("close store: %v", err)
		}
	})
	st := &activityProjectionBarrierStore{
		Store: baseStore, updateEntered: make(chan struct{}), releaseUpdate: make(chan struct{}),
	}
	t.Cleanup(func() {
		select {
		case <-st.releaseUpdate:
		default:
			close(st.releaseUpdate)
		}
	})
	if err := st.UpsertProject(ctx, domain.ProjectRecord{
		ID: "proj", Path: "/repo", RegisteredAt: now,
	}); err != nil {
		t.Fatalf("seed project: %v", err)
	}
	created, err := st.CreateSession(ctx, domain.SessionRecord{
		ID: "session-1", ProjectID: "proj", Kind: domain.KindWorker,
		Harness: domain.HarnessClaudeCode, Mode: domain.SessionModeTUI,
		Metadata: domain.SessionMetadata{
			WorkspacePath: "/ws/session-1", Branch: "tp/session-1",
			RuntimeHandleID: "runtime-1", RuntimeLaunchID: "terminal-generation",
			AgentSessionID: "native-1", AgentSessionIDLaunchID: "terminal-generation",
			LatestUserPrompt:                 "prior trusted prompt",
			ConversationCheckpointState:      domain.ConversationCheckpointPrompt,
			ConversationCheckpointGeneration: "terminal-generation",
			ConversationCheckpointNativeID:   "native-1",
		},
		Activity:      domain.Activity{State: domain.ActivityIdle, LastActivityAt: now},
		FirstSignalAt: now, CreatedAt: now, UpdatedAt: now,
	})
	if err != nil {
		t.Fatalf("seed session: %v", err)
	}

	lcm := lifecycle.New(st, nil)
	manager := New(Deps{
		Runtime: &fakeRuntime{}, Agents: singleAgent{agent: fakeAgent{}}, Workspace: &fakeWorkspace{},
		Store: st, Messenger: &fakeMessenger{}, Lifecycle: lcm,
	})
	hookDone := make(chan error, 1)
	go func() {
		hookDone <- lcm.ApplyActivitySignal(ctx, created.ID, ports.ActivitySignal{
			Event: "stop", AgentSessionID: "native-1", LatestAssistantUpdate: "stale prior answer",
			LaunchID: "terminal-generation", Valid: true, State: domain.ActivityIdle,
		})
	}()
	select {
	case <-st.updateEntered:
	case <-time.After(time.Second):
		t.Fatal("lifecycle projection did not reach the storage barrier")
	}

	if err := manager.SendWithOptions(ctx, created.ID, "pane prompt whose hook is lost", nil, ports.MessageDeliveryOptions{AuthoredByUser: true}); err != nil {
		t.Fatalf("send pane prompt: %v", err)
	}
	afterPane, ok, err := st.GetSession(ctx, created.ID)
	if err != nil || !ok {
		t.Fatalf("read pane fallback: ok=%v err=%v", ok, err)
	}
	if afterPane.Metadata.LatestUserPrompt != "pane prompt whose hook is lost" ||
		afterPane.Metadata.LatestAssistantUpdate != "" ||
		afterPane.Metadata.ConversationCheckpointState != domain.ConversationCheckpointLegacy {
		t.Fatalf("pane fallback before stale projection = %+v", afterPane.Metadata)
	}
	close(st.releaseUpdate)
	if err := <-hookDone; err != nil {
		t.Fatalf("apply stale Stop: %v", err)
	}

	afterRace, ok, err := st.GetSession(ctx, created.ID)
	if err != nil || !ok {
		t.Fatalf("read checkpoint after race: ok=%v err=%v", ok, err)
	}
	checkpoint := afterRace.Metadata
	if checkpoint.LatestUserPrompt != "pane prompt whose hook is lost" ||
		checkpoint.LatestAssistantUpdate != "" ||
		checkpoint.ConversationCheckpointState != domain.ConversationCheckpointLegacy ||
		checkpoint.ConversationCheckpointGeneration != "" ||
		checkpoint.ConversationCheckpointNativeID != "" ||
		!checkpoint.ConversationCheckpointUnsettled {
		t.Fatalf("stale lifecycle projection resurrected trusted checkpoint: %+v", checkpoint)
	}

	if err := lcm.ApplyActivitySignal(ctx, created.ID, ports.ActivitySignal{
		Event: "user-prompt-submit", AgentSessionID: "native-1", LatestUserPrompt: "later canonical prompt",
		LaunchID: "terminal-generation", Valid: true, State: domain.ActivityActive,
	}); err != nil {
		t.Fatalf("apply later canonical UserPromptSubmit: %v", err)
	}
	if err := lcm.ApplyActivitySignal(ctx, created.ID, ports.ActivitySignal{
		Event: "stop", AgentSessionID: "native-1", LatestAssistantUpdate: "later canonical answer",
		LaunchID: "terminal-generation", Valid: true, State: domain.ActivityIdle,
	}); err != nil {
		t.Fatalf("apply later canonical Stop: %v", err)
	}
	promoted, ok, err := st.GetSession(ctx, created.ID)
	if err != nil || !ok {
		t.Fatalf("read later canonical checkpoint: ok=%v err=%v", ok, err)
	}
	if promoted.Metadata.LatestUserPrompt != "later canonical prompt" ||
		promoted.Metadata.LatestAssistantUpdate != "" ||
		promoted.Metadata.ConversationCheckpointState != domain.ConversationCheckpointPrompt ||
		promoted.Metadata.ConversationCheckpointGeneration != "terminal-generation" ||
		promoted.Metadata.ConversationCheckpointNativeID != "native-1" ||
		!promoted.Metadata.ConversationCheckpointUnsettled ||
		!strings.Contains(promoted.Metadata.NativeCheckpointEvidence, `"invalid":true`) {
		t.Fatalf("unproven later canonical hooks certified completion: %+v", promoted.Metadata)
	}
}
