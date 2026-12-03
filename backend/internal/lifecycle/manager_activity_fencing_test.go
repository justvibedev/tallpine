package lifecycle

import (
	"context"
	"reflect"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
)

func TestActivity_UntaggedTUIHookCannotMutateLaunchedRuntime(t *testing.T) {
	m, store, _ := newManager()
	rec := working("mer-1")
	rec.Mode = domain.SessionModeTUI
	rec.Metadata.RuntimeLaunchID = "launch-current"
	rec.Metadata.AgentSessionID = "native-current"
	rec.Metadata.AgentSessionIDLaunchID = "launch-current"
	rec.Metadata.LatestUserPrompt = "current prompt"
	rec.Metadata.LatestAssistantUpdate = "current answer"
	rec.Metadata.ConversationCheckpointState = domain.ConversationCheckpointComplete
	rec.Metadata.ConversationCheckpointGeneration = "launch-current"
	rec.Metadata.ConversationCheckpointNativeID = "native-current"
	store.sessions[rec.ID] = rec

	// Once a runtime launch owns the TUI session, an untagged legacy callback
	// cannot prove that it belongs to that generation. A delayed callback from a
	// prior launch must therefore be ignored in its entirety.
	if err := m.ApplyActivitySignal(ctx, rec.ID, ports.ActivitySignal{
		Valid: true, State: domain.ActivityIdle, Event: "stop",
		AgentSessionID: "native-old", LatestAssistantUpdate: "late untagged answer",
	}); err != nil {
		t.Fatalf("ApplyActivitySignal: %v", err)
	}
	if got := store.sessions[rec.ID]; !reflect.DeepEqual(got, rec) {
		t.Fatalf("untagged callback mutated launched runtime: got %+v, want %+v", got, rec)
	}
}

func TestActivity_SideHeadlessClaudeRunCannotHijackTUIIdentity(t *testing.T) {
	m, store, _ := newManager()
	rec := working("mer-1")
	rec.Mode = domain.SessionModeTUI
	rec.Harness = domain.HarnessClaudeCode
	rec.Metadata.RuntimeLaunchID = "launch-current"
	rec.Metadata.AgentSessionID = "native-main"
	rec.Metadata.AgentSessionIDLaunchID = "launch-current"
	rec.Metadata.NativeTranscriptPath = "/claude/projects/wt/native-main.jsonl"
	store.sessions[rec.ID] = rec

	// A summarizer's `claude -p` in the same worktree inherits TALLPINE_SESSION_ID and
	// the current TALLPINE_RUNTIME_LAUNCH_ID, so the generation fence accepts it. Its
	// sdk-cli entrypoint proves it is not the interactive runtime Tallpine launched:
	// its identity must not replace the main conversation and its SessionEnd
	// must not mark the live session exited (#6454).
	side := []ports.ActivitySignal{
		{Event: "session-start", LaunchID: "launch-current", AgentSessionID: "native-side",
			TranscriptPath: "/claude/projects/wt/native-side.jsonl", NativeEntrypoint: "sdk-cli"},
		{Valid: true, State: domain.ActivityActive, Event: "user-prompt-submit", LaunchID: "launch-current",
			AgentSessionID: "native-side", LatestUserPrompt: "Summarize this agent result", NativeEntrypoint: "sdk-cli"},
		{Valid: true, State: domain.ActivityIdle, Event: "stop", LaunchID: "launch-current",
			AgentSessionID: "native-side", LatestAssistantUpdate: "one line", NativeEntrypoint: "sdk-cli"},
		{Valid: true, State: domain.ActivityExited, Event: "session-end", LaunchID: "launch-current",
			AgentSessionID: "native-side", NativeEntrypoint: "sdk-cli"},
	}
	for _, s := range side {
		s.Timestamp = time.Now().Add(time.Hour)
		if err := m.ApplyActivitySignal(ctx, rec.ID, s); err != nil {
			t.Fatalf("ApplyActivitySignal(%s): %v", s.Event, err)
		}
	}
	if got := store.sessions[rec.ID]; !reflect.DeepEqual(got, rec) {
		t.Fatalf("headless side run mutated TUI session: got %+v, want %+v", got, rec)
	}

	// The interactive runtime's own hooks keep their existing semantics.
	if err := m.ApplyActivitySignal(ctx, rec.ID, ports.ActivitySignal{
		Valid: true, State: domain.ActivityIdle, Event: "stop", LaunchID: "launch-current",
		AgentSessionID: "native-main-cleared", NativeEntrypoint: "cli", Timestamp: time.Now().Add(2 * time.Hour),
	}); err != nil {
		t.Fatalf("ApplyActivitySignal(cli): %v", err)
	}
	got := store.sessions[rec.ID]
	if got.Metadata.AgentSessionID != "native-main-cleared" || got.Activity.State != domain.ActivityIdle {
		t.Fatalf("interactive runtime hook rejected: id=%q state=%q", got.Metadata.AgentSessionID, got.Activity.State)
	}
}

func TestActivity_LaunchTaggedTUIStopAfterChatEpochCannotMutateSession(t *testing.T) {
	m, store, _ := newManager()
	rec := working("mer-1")
	rec.Mode = domain.SessionModeChat
	rec.Metadata.RuntimeHandleID = ""
	rec.Metadata.RuntimeLaunchID = ""
	rec.Metadata.ProviderConversationID = "native-current"
	rec.Metadata.AgentSessionID = "native-current"
	rec.Metadata.LatestUserPrompt = "trusted terminal prompt"
	rec.Metadata.LatestAssistantUpdate = "trusted terminal answer"
	rec.Metadata.ConversationCheckpointState = domain.ConversationCheckpointComplete
	rec.Metadata.ConversationCheckpointGeneration = "tui-launch"
	rec.Metadata.ConversationCheckpointNativeID = "native-current"
	store.sessions[rec.ID] = rec

	if err := m.ApplyActivitySignal(ctx, rec.ID, ports.ActivitySignal{
		Valid: true, State: domain.ActivityIdle, Event: "stop", LaunchID: "tui-launch",
		AgentSessionID: "native-current", LatestAssistantUpdate: "late terminal stop",
	}); err != nil {
		t.Fatalf("ApplyActivitySignal: %v", err)
	}
	if got := store.sessions[rec.ID]; !reflect.DeepEqual(got, rec) {
		t.Fatalf("late TUI Stop mutated Chat owner: got %+v, want %+v", got, rec)
	}
}

func TestActivity_UntaggedTUIStopAfterChatEpochCannotMutateSession(t *testing.T) {
	m, store, _ := newManager()
	rec := working("mer-1")
	rec.Mode = domain.SessionModeChat
	rec.Metadata.RuntimeHandleID = ""
	rec.Metadata.RuntimeLaunchID = ""
	rec.Metadata.ProviderConversationID = "native-current"
	rec.Metadata.ControllerGeneration = "chat-current"
	rec.Metadata.AgentSessionID = "native-current"
	rec.Metadata.LatestUserPrompt = "trusted terminal prompt"
	rec.Metadata.LatestAssistantUpdate = "trusted terminal answer"
	rec.Metadata.ConversationCheckpointState = domain.ConversationCheckpointComplete
	rec.Metadata.ConversationCheckpointGeneration = "tui-launch"
	rec.Metadata.ConversationCheckpointNativeID = "native-current"
	store.sessions[rec.ID] = rec

	if err := m.ApplyActivitySignal(ctx, rec.ID, ports.ActivitySignal{
		Valid: true, State: domain.ActivityIdle, Event: "stop",
		AgentSessionID: "native-current", LatestAssistantUpdate: "late untagged terminal stop",
	}); err != nil {
		t.Fatalf("ApplyActivitySignal: %v", err)
	}
	if got := store.sessions[rec.ID]; !reflect.DeepEqual(got, rec) {
		t.Fatalf("untagged late TUI Stop mutated Chat owner: got %+v, want %+v", got, rec)
	}
}

func TestActivitySignalRejectsStaleChatControllerGenerationAcrossHandoff(t *testing.T) {
	ctx := context.Background()
	st := newFakeStore()
	st.sessions["mer-1"] = domain.SessionRecord{
		ID: "mer-1", ProjectID: "mer", Mode: domain.SessionModeChat,
		Metadata: domain.SessionMetadata{ControllerGeneration: "chat-generation-2"},
		Activity: domain.Activity{State: domain.ActivityIdle},
	}
	m := New(st, nil)

	if err := m.ApplyActivitySignal(ctx, "mer-1", ports.ActivitySignal{
		Valid: true, State: domain.ActivityActive, ControllerGeneration: "chat-generation-1",
	}); err != nil {
		t.Fatalf("stale signal: %v", err)
	}
	if got := st.sessions["mer-1"].Activity.State; got != domain.ActivityIdle {
		t.Fatalf("stale generation changed activity to %q", got)
	}

	if err := m.ApplyActivitySignal(ctx, "mer-1", ports.ActivitySignal{
		Valid: true, State: domain.ActivityActive, ControllerGeneration: "chat-generation-2",
	}); err != nil {
		t.Fatalf("current signal: %v", err)
	}
	if got := st.sessions["mer-1"].Activity.State; got != domain.ActivityActive {
		t.Fatalf("current generation left activity at %q", got)
	}

	rec := st.sessions["mer-1"]
	rec.Mode = domain.SessionModeTUI
	rec.Activity.State = domain.ActivityIdle
	st.sessions["mer-1"] = rec
	if err := m.ApplyActivitySignal(ctx, "mer-1", ports.ActivitySignal{
		Valid: true, State: domain.ActivityActive, ControllerGeneration: "chat-generation-2",
	}); err != nil {
		t.Fatalf("post-handoff stale signal: %v", err)
	}
	if got := st.sessions["mer-1"].Activity.State; got != domain.ActivityIdle {
		t.Fatalf("old Chat controller changed TUI activity to %q", got)
	}
}

func TestActivitySignalFencesChatByControllerGenerationDespiteStaleRuntimeMetadata(t *testing.T) {
	ctx := context.Background()
	st := newFakeStore()
	st.sessions["mer-1"] = domain.SessionRecord{
		ID: "mer-1", ProjectID: "mer", Mode: domain.SessionModeChat,
		Metadata: domain.SessionMetadata{
			RuntimeHandleID:                  "stale-tui-runtime",
			RuntimeLaunchID:                  "stale-tui-generation",
			ControllerGeneration:             "chat-generation",
			AgentSessionID:                   "native-current",
			LatestUserPrompt:                 "trusted terminal prompt",
			LatestAssistantUpdate:            "trusted terminal answer",
			ConversationCheckpointState:      domain.ConversationCheckpointComplete,
			ConversationCheckpointGeneration: "stale-tui-generation",
			ConversationCheckpointNativeID:   "native-current",
		},
		Activity: domain.Activity{State: domain.ActivityIdle},
	}
	m := New(st, nil)

	for _, signal := range []ports.ActivitySignal{
		{Valid: true, State: domain.ActivityActive, LaunchID: "stale-tui-generation"},
		{Valid: true, State: domain.ActivityActive, ControllerGeneration: "foreign-generation"},
		{Valid: true, State: domain.ActivityIdle, Event: "stop", LaunchID: "stale-tui-generation", AgentSessionID: "native-current", LatestAssistantUpdate: "late terminal answer"},
	} {
		if err := m.ApplyActivitySignal(ctx, "mer-1", signal); err != nil {
			t.Fatalf("reject non-owner signal: %v", err)
		}
		if got := st.sessions["mer-1"].Activity.State; got != domain.ActivityIdle {
			t.Fatalf("non-owner signal changed activity to %q", got)
		}
		if got := st.sessions["mer-1"].Metadata.LatestAssistantUpdate; got != "trusted terminal answer" {
			t.Fatalf("non-owner signal changed checkpoint to %q", got)
		}
	}

	for _, state := range []domain.ActivityState{domain.ActivityActive, domain.ActivityIdle} {
		if err := m.ApplyActivitySignal(ctx, "mer-1", ports.ActivitySignal{
			Valid: true, State: state, ControllerGeneration: "chat-generation",
		}); err != nil {
			t.Fatalf("apply current Chat signal %q: %v", state, err)
		}
		if got := st.sessions["mer-1"].Activity.State; got != state {
			t.Fatalf("current Chat signal left activity at %q, want %q", got, state)
		}
	}
}

func TestActivitySignalRetryPreservesCursorPermissionCorrelation(t *testing.T) {
	st := &activityRevisionConflictStore{fakeStore: newFakeStore()}
	seedSignaled(st.fakeStore, "mer-1", domain.ActivityActive)
	m := New(st, nil)
	mustApply(t, m, "mer-1", sig(domain.ActivityBlocked, "before-shell-execution", "git push", ""))

	// Finishing the approved tool removes its in-memory correlation before the
	// durable write. A revision miss must restore that correlation for the retry,
	// or the real completion is suppressed and the UI remains stuck on approval.
	st.conflictNext = true
	mustApply(t, m, "mer-1", sig(domain.ActivityActive, "after-shell-execution", "git push", ""))
	if st.conflictNext {
		t.Fatal("test did not exercise a conflicting activity projection")
	}
	if got := stateOf(st.fakeStore, "mer-1"); got != domain.ActivityActive {
		t.Fatalf("state after approved tool and revision retry = %q, want active", got)
	}
}

func TestScopedPostAgentRefreshesIdleProofWithoutStateTransition(t *testing.T) {
	for _, tc := range []struct {
		name, launch, native string
		newer, wantAdvance   bool
	}{
		{"completed turn", "launch-1", "native-1", true, true},
		{"unscoped hook", "", "native-1", true, false},
		{"stale generation", "launch-old", "native-1", true, false},
		{"missing native identity", "launch-1", "", true, false},
		{"duplicate boundary", "launch-1", "native-1", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, st, _ := newManager()
			at := time.Now().Add(-time.Minute)
			rec := domain.SessionRecord{ID: "mer-1", ProjectID: "mer", Harness: domain.AgentHarness("vibe"), Mode: domain.SessionModeTUI,
				Activity: domain.Activity{State: domain.ActivityIdle, LastActivityAt: at}, FirstSignalAt: at,
				Metadata: domain.SessionMetadata{RuntimeLaunchID: "launch-1", AgentSessionID: "native-1", AgentSessionIDLaunchID: "launch-1"}}
			st.sessions["mer-1"] = rec
			observed := at
			if tc.newer {
				observed = at.Add(time.Second)
			}
			err := m.ApplyActivitySignal(ctx, "mer-1", ports.ActivitySignal{Valid: true, State: domain.ActivityIdle, Event: "post-agent", LaunchID: tc.launch, AgentSessionID: tc.native, Timestamp: observed})
			if err != nil {
				t.Fatal(err)
			}
			got := st.sessions["mer-1"].Activity
			if got.State != domain.ActivityIdle {
				t.Fatalf("state = %q", got.State)
			}
			want := at
			if tc.wantAdvance {
				want = observed
			}
			if !got.LastActivityAt.Equal(want) {
				t.Fatalf("idle proof = %v, want %v", got.LastActivityAt, want)
			}
		})
	}
}
