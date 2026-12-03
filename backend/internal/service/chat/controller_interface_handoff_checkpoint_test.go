package chat_test

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/lifecycle"
	"tallpine.eu/tallpine/backend/internal/ports"
	chatsvc "tallpine.eu/tallpine/backend/internal/service/chat"
)

func TestInterfaceHandoffRejectsSettledReplayBeforeLatestSessionCheckpoint(t *testing.T) {
	t.Parallel()

	st := openStore(t)
	rec, found, err := st.GetSession(context.Background(), testSession)
	if err != nil || !found {
		t.Fatalf("load session: found=%v err=%v", found, err)
	}
	rec.Metadata.LatestUserPrompt = "Run the final verification."
	rec.Metadata.LatestAssistantUpdate = "The final verification passed."
	if err := st.UpdateSession(context.Background(), rec); err != nil {
		t.Fatalf("seed native replay checkpoint: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	conv := &nativeHistoryConversation{
		fakeConversation: newFakeConversation(),
		// A provider may report a syntactically settled but stale prefix while its
		// on-disk transcript is still being flushed. Empty is the strongest form of
		// that failure: no replay event reaches the hook facts Tallpine already observed.
		events: nil,
		// Cancel a forbidden second read so the test fails quickly instead of
		// waiting the full 45s settle limit on a regression.
		onRead: func(reads int) {
			if reads == 2 {
				cancel()
			}
		},
	}
	svc := chatsvc.New(chatsvc.Options{
		Store: st, Sessions: st,
		Drivers: fakeRegistry{driver: fakeDriver{conv: conv}},
		Log:     slog.New(slog.DiscardHandler),
		NewID:   func() string { return fmt.Sprintf("checkpoint-%d", time.Now().UnixNano()) },
	})
	t.Cleanup(func() { _ = svc.Stop(context.Background(), testSession) })

	_, err = svc.Start(ctx, chatsvc.StartConfig{
		SessionID: testSession, ProjectID: testProject, Harness: domain.HarnessCodex,
		WorkspacePath: t.TempDir(), ProviderConversationID: "thread-1", HistoryMode: ports.ChatHistoryRequired,
	})
	if !errors.Is(err, ports.ErrChatHistoryUnsettled) {
		t.Fatalf("Start error = %v, want ErrChatHistoryUnsettled for stale settled replay", err)
	}
	if !ports.ChatHistoryMismatchOnlyUntrustedText(err) {
		t.Fatalf("Start mismatch = %v, want only untrusted legacy text dimensions", err)
	}
	if reads := conv.historyReads(); reads != 1 {
		t.Fatalf("immutable history reads = %d, want exactly one", reads)
	}
}

func TestInterfaceHandoffCheckpointHistoryPolicy(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name          string
		state         domain.ConversationCheckpointState
		policy        domain.SessionInterfaceTransitionHistoryPolicy
		wantMismatch  bool
		wantUntrusted bool
	}{
		{"explicit provider history ignores legacy text", domain.ConversationCheckpointLegacy, domain.SessionInterfaceTransitionHistoryProvider, false, false},
		{"strict coordination retains preceding human text", domain.ConversationCheckpointCoordination, domain.SessionInterfaceTransitionHistoryStrict, true, true},
		{"coordination text without trust requires consent to bypass", domain.ConversationCheckpointCoordination, domain.SessionInterfaceTransitionHistoryProvider, false, false},
		{"provider history cannot waive trusted text", domain.ConversationCheckpointComplete, domain.SessionInterfaceTransitionHistoryProvider, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := openStore(t)
			rec, found, err := st.GetSession(context.Background(), testSession)
			if err != nil || !found {
				t.Fatalf("load session: found=%v err=%v", found, err)
			}
			rec.Metadata.LatestUserPrompt = "user checkpoint absent from provider history"
			rec.Metadata.LatestAssistantUpdate = "assistant checkpoint absent from provider history"
			rec.Metadata.ConversationCheckpointState = tc.state
			if tc.state != domain.ConversationCheckpointLegacy {
				rec.Metadata.ConversationCheckpointGeneration = "terminal-generation"
				rec.Metadata.ConversationCheckpointNativeID = "thread-1"
			}
			if err := st.UpdateSession(context.Background(), rec); err != nil {
				t.Fatalf("seed checkpoint: %v", err)
			}
			conv := &nativeHistoryConversation{fakeConversation: newFakeConversation()}
			svc := chatsvc.New(chatsvc.Options{
				Store: st, Sessions: st,
				Drivers: fakeRegistry{driver: fakeDriver{conv: conv}},
				Log:     slog.New(slog.DiscardHandler),
				NewID:   func() string { return fmt.Sprintf("checkpoint-history-%d", time.Now().UnixNano()) },
			})
			t.Cleanup(func() { _ = svc.Stop(context.Background(), testSession) })
			ctrl, err := svc.Start(context.Background(), chatsvc.StartConfig{
				SessionID: testSession, ProjectID: testProject, Harness: domain.HarnessCodex,
				WorkspacePath: t.TempDir(), ProviderConversationID: "thread-1", HistoryMode: ports.ChatHistoryRequired,
				HistoryPolicy: tc.policy,
			})
			if !tc.wantMismatch {
				if err != nil || ctrl == nil {
					t.Fatalf("Start = %v, %v; want a live controller", ctrl, err)
				}
				return
			}
			if !errors.Is(err, ports.ErrChatHistoryUnsettled) {
				t.Fatalf("Start error = %v, want trusted checkpoint mismatch", err)
			}
			if ports.ChatHistoryMismatchOnlyUntrustedText(err) != tc.wantUntrusted {
				t.Fatalf("wrong checkpoint trust classification: %v", err)
			}
			if tc.wantUntrusted {
				return
			}
			dimensions := ports.ChatHistoryMismatchDimensions(err)
			if !slices.Contains(dimensions, ports.ChatHistoryMismatchTrustedUserText) ||
				!slices.Contains(dimensions, ports.ChatHistoryMismatchTrustedAssistantText) {
				t.Fatalf("trusted mismatch dimensions = %v", dimensions)
			}
		})
	}
}

func TestInterfaceHandoffTrustedCheckpointMayPrecedeLaterCompletedTurn(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name         string
		state        domain.ConversationCheckpointState
		assistant    string
		turnID       string
		emptyPrompt  bool
		unsettled    bool
		wantMismatch bool
	}{
		{name: "unidentified completed pair stays latest", state: domain.ConversationCheckpointComplete, assistant: "trusted checkpoint assistant", wantMismatch: true},
		{name: "identified completed pair", state: domain.ConversationCheckpointComplete, assistant: "trusted checkpoint assistant", turnID: "checkpoint-turn"},
		{name: "completed Codex prompt", state: domain.ConversationCheckpointComplete, turnID: "checkpoint-turn"},
		{name: "completed empty prompt identified", state: domain.ConversationCheckpointComplete, turnID: "checkpoint-turn", emptyPrompt: true},
		{name: "missing completed empty prompt", state: domain.ConversationCheckpointComplete, turnID: "missing-current-turn", emptyPrompt: true, wantMismatch: true},
		{name: "missing pending empty prompt", state: domain.ConversationCheckpointPrompt, turnID: "missing-current-turn", emptyPrompt: true, wantMismatch: true},
		{name: "pending empty prompt stays latest", state: domain.ConversationCheckpointPrompt, turnID: "checkpoint-turn", emptyPrompt: true, wantMismatch: true},
		{name: "old prompt-only checkpoint stays strict", state: domain.ConversationCheckpointComplete, wantMismatch: true},
		{name: "repeated prompt cannot stand in for missing current turn", state: domain.ConversationCheckpointComplete, turnID: "missing-current-turn", wantMismatch: true},
		{name: "pair cannot stand in for missing current turn", state: domain.ConversationCheckpointComplete, turnID: "missing-current-turn", assistant: "trusted checkpoint assistant", wantMismatch: true},
		{name: "pending prompt cannot match older turn", state: domain.ConversationCheckpointPrompt, wantMismatch: true},
		{name: "unmatched newer stop still blocks", state: domain.ConversationCheckpointComplete, unsettled: true, wantMismatch: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			st := openStore(t)
			rec, found, err := st.GetSession(context.Background(), testSession)
			if err != nil || !found {
				t.Fatalf("load session: found=%v err=%v", found, err)
			}
			// Tallpine may have no hook evidence at all for a later provider turn. In that case
			// the earlier coherent checkpoint still need not be the replay's final turn.
			// A later scoped Stop is covered separately and becomes a latest-turn gate.
			rec.Metadata.LatestUserPrompt = "trusted checkpoint user"
			if tt.emptyPrompt {
				rec.Metadata.LatestUserPrompt = ""
			}
			rec.Metadata.LatestAssistantUpdate = tt.assistant
			rec.Metadata.ConversationCheckpointState = tt.state
			rec.Metadata.ConversationCheckpointTurnID = tt.turnID
			rec.Metadata.ConversationCheckpointUnsettled = tt.unsettled
			rec.Metadata.ConversationCheckpointGeneration = "terminal-generation"
			rec.Metadata.ConversationCheckpointNativeID = "thread-1"
			if err := st.UpdateSession(context.Background(), rec); err != nil {
				t.Fatalf("seed trusted checkpoint: %v", err)
			}
			conv := &nativeHistoryConversation{
				fakeConversation: newFakeConversation(),
				events: []ports.ChatEvent{
					{Kind: ports.ChatEventTurnStarted, ProviderEventID: "checkpoint-start", ProviderTurnID: "checkpoint-turn"},
					{Kind: ports.ChatEventUserMessageCompleted, ProviderEventID: "checkpoint-user", ProviderTurnID: "checkpoint-turn", ProviderItemID: "checkpoint-user-item", Text: "trusted checkpoint user"},
					{Kind: ports.ChatEventMessageCompleted, ProviderEventID: "checkpoint-assistant", ProviderTurnID: "checkpoint-turn", ProviderItemID: "checkpoint-assistant-item", Text: "trusted checkpoint assistant"},
					{Kind: ports.ChatEventTurnCompleted, ProviderEventID: "checkpoint-complete", ProviderTurnID: "checkpoint-turn", TurnState: domain.TurnStateCompleted},
					{Kind: ports.ChatEventTurnStarted, ProviderEventID: "later-start", ProviderTurnID: "later-turn"},
					{Kind: ports.ChatEventUserMessageCompleted, ProviderEventID: "later-user", ProviderTurnID: "later-turn", ProviderItemID: "later-user-item", Text: "later prompt whose hook was lost"},
					{Kind: ports.ChatEventMessageCompleted, ProviderEventID: "later-assistant", ProviderTurnID: "later-turn", ProviderItemID: "later-assistant-item", Text: "later answer whose prompt hook was lost"},
					{Kind: ports.ChatEventTurnCompleted, ProviderEventID: "later-complete", ProviderTurnID: "later-turn", TurnState: domain.TurnStateCompleted},
				},
			}
			svc := chatsvc.New(chatsvc.Options{
				Store: st, Sessions: st,
				Drivers: fakeRegistry{driver: fakeDriver{conv: conv}},
				Log:     slog.New(slog.DiscardHandler),
				NewID:   func() string { return fmt.Sprintf("earlier-checkpoint-%d", time.Now().UnixNano()) },
			})
			t.Cleanup(func() { _ = svc.Stop(context.Background(), testSession) })

			ctrl, err := svc.Start(context.Background(), chatsvc.StartConfig{
				SessionID: testSession, ProjectID: testProject, Harness: domain.HarnessCodex,
				WorkspacePath: t.TempDir(), ProviderConversationID: "thread-1", HistoryMode: ports.ChatHistoryRequired,
				HistoryPolicy: domain.SessionInterfaceTransitionHistoryStrict,
			})
			if tt.wantMismatch {
				if !errors.Is(err, ports.ErrChatHistoryUnsettled) || ports.ChatHistoryMismatchOnlyUntrustedText(err) {
					t.Fatalf("unsafe earlier checkpoint should fail closed, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("Start with earlier trusted checkpoint: %v", err)
			}
			snapshot, err := st.LoadConversationSnapshot(context.Background(), ctrl.ConversationID())
			if err != nil {
				t.Fatalf("LoadConversationSnapshot: %v", err)
			}
			if len(snapshot.Turns) != 2 || len(snapshot.Messages) != 4 {
				t.Fatalf("replayed snapshot = %d turns, %d messages; want both completed turns", len(snapshot.Turns), len(snapshot.Messages))
			}
		})
	}
}

func TestInterfaceHandoffPanePromptWithMissedHookCannotAcceptHistoryBeforeObservedStop(t *testing.T) {
	t.Parallel()

	st := openStore(t)
	changed, err := st.CommitSessionControllerEpoch(
		context.Background(), testSession, domain.SessionModeChat, domain.SessionModeTUI,
		"thread-1", time.Now().UTC(),
	)
	if err != nil || !changed {
		t.Fatalf("commit initial TUI mode: changed=%v err=%v", changed, err)
	}
	rec, found, err := st.GetSession(context.Background(), testSession)
	if err != nil || !found {
		t.Fatalf("load session: found=%v err=%v", found, err)
	}
	rec.Metadata.RuntimeLaunchID = "terminal-generation"
	rec.Metadata.AgentSessionID = "thread-1"
	rec.Metadata.AgentSessionIDLaunchID = "terminal-generation"
	rec.Metadata.LatestUserPrompt = "trusted checkpoint user"
	rec.Metadata.LatestAssistantUpdate = "trusted checkpoint assistant"
	rec.Metadata.ConversationCheckpointState = domain.ConversationCheckpointComplete
	rec.Metadata.ConversationCheckpointGeneration = "terminal-generation"
	rec.Metadata.ConversationCheckpointNativeID = "thread-1"
	if err := st.UpdateSession(context.Background(), rec); err != nil {
		t.Fatalf("seed trusted checkpoint: %v", err)
	}
	if changed, err := st.RecordSessionLatestUserPrompt(
		context.Background(), testSession, "later prompt whose hook was lost", time.Now().UTC(),
	); err != nil || !changed {
		t.Fatalf("record pane-delivered prompt: changed=%v err=%v", changed, err)
	}

	// Tallpine delivered another pane turn, but its UserPromptSubmit hook was missed.
	// The Stop still proves there is an unresolved completed boundary that
	// provider-history recovery must not waive.
	lifecycleManager := lifecycle.New(st, nil)
	if err := lifecycleManager.ApplyActivitySignal(context.Background(), testSession, ports.ActivitySignal{
		Valid: true, State: domain.ActivityIdle, Event: "stop",
		LaunchID: "terminal-generation", AgentSessionID: "thread-1",
		LatestAssistantUpdate: "later answer whose prompt hook was lost",
	}); err != nil {
		t.Fatalf("apply later Stop: %v", err)
	}
	// Another pane send is not a canonical provider prompt boundary. If its hook
	// is missed too, it must not erase the hard evidence established by Stop.
	if changed, err := st.RecordSessionLatestUserPrompt(
		context.Background(), testSession, "third prompt whose hook was also lost", time.Now().UTC(),
	); err != nil || !changed {
		t.Fatalf("record later pane-delivered prompt: changed=%v err=%v", changed, err)
	}
	changed, err = st.CommitSessionControllerEpoch(
		context.Background(), testSession, domain.SessionModeTUI, domain.SessionModeChat,
		"thread-1", time.Now().UTC(),
	)
	if err != nil || !changed {
		t.Fatalf("commit Chat mode: changed=%v err=%v", changed, err)
	}

	conv := &nativeHistoryConversation{
		fakeConversation: newFakeConversation(),
		events: []ports.ChatEvent{
			{Kind: ports.ChatEventTurnStarted, ProviderEventID: "checkpoint-start", ProviderTurnID: "checkpoint-turn"},
			{Kind: ports.ChatEventUserMessageCompleted, ProviderEventID: "checkpoint-user", ProviderTurnID: "checkpoint-turn", ProviderItemID: "checkpoint-user-item", Text: "trusted checkpoint user"},
			{Kind: ports.ChatEventMessageCompleted, ProviderEventID: "checkpoint-assistant", ProviderTurnID: "checkpoint-turn", ProviderItemID: "checkpoint-assistant-item", Text: "trusted checkpoint assistant"},
			{Kind: ports.ChatEventTurnCompleted, ProviderEventID: "checkpoint-complete", ProviderTurnID: "checkpoint-turn", TurnState: domain.TurnStateCompleted},
		},
	}
	svc := chatsvc.New(chatsvc.Options{
		Store: st, Sessions: st,
		Drivers: fakeRegistry{driver: fakeDriver{conv: conv}},
		Log:     slog.New(slog.DiscardHandler),
		NewID:   func() string { return fmt.Sprintf("missed-prompt-%d", time.Now().UnixNano()) },
	})
	t.Cleanup(func() { _ = svc.Stop(context.Background(), testSession) })

	_, err = svc.Start(context.Background(), chatsvc.StartConfig{
		SessionID: testSession, ProjectID: testProject, Harness: domain.HarnessCodex,
		WorkspacePath: t.TempDir(), ProviderConversationID: "thread-1", HistoryMode: ports.ChatHistoryRequired,
		HistoryPolicy: domain.SessionInterfaceTransitionHistoryProvider,
	})
	if !errors.Is(err, ports.ErrChatHistoryUnsettled) {
		t.Fatalf("Start error = %v, want replay to reject history ending before observed Stop", err)
	}
	if ports.ChatHistoryMismatchOnlyUntrustedText(err) {
		t.Fatalf("observed Stop mismatch was incorrectly recoverable: %v", err)
	}
}

func TestInterfaceHandoffImmutableBoundaryFailsBeforeReadingProviderHistory(t *testing.T) {
	st := openStore(t)
	rec, found, err := st.GetSession(context.Background(), testSession)
	if err != nil || !found {
		t.Fatalf("load session: found=%v err=%v", found, err)
	}
	rec.Metadata.ConversationCheckpointUnsettled = true
	if err := st.UpdateSession(context.Background(), rec); err != nil {
		t.Fatalf("seed unresolved boundary: %v", err)
	}

	conv := &convergingHistoryConversation{
		fakeConversation: newFakeConversation(),
		initialSettled:   true,
	}
	svc := chatsvc.New(chatsvc.Options{
		Store: st, Sessions: st,
		Drivers: fakeRegistry{driver: fakeDriver{conv: conv}},
		Log:     slog.New(slog.DiscardHandler),
		NewID:   func() string { return fmt.Sprintf("immutable-boundary-%d", time.Now().UnixNano()) },
	})
	t.Cleanup(func() { _ = svc.Stop(context.Background(), testSession) })

	ctx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
	defer cancel()
	_, err = svc.Start(ctx, chatsvc.StartConfig{
		SessionID: testSession, ProjectID: testProject, Harness: domain.HarnessCodex,
		WorkspacePath: t.TempDir(), ProviderConversationID: "thread-1", HistoryMode: ports.ChatHistoryRequired,
		HistoryPolicy: domain.SessionInterfaceTransitionHistoryProvider,
	})
	if !errors.Is(err, ports.ErrChatHistoryUnsettled) {
		t.Fatalf("Start error = %v, want immutable unresolved-boundary mismatch", err)
	}
	if ports.ChatHistoryMismatchOnlyUntrustedText(err) {
		t.Fatalf("immutable boundary was incorrectly recoverable: %v", err)
	}
	reads, refreshes := conv.historyAttempts()
	if reads != 0 || refreshes != 0 {
		t.Fatalf("history attempts = %d reads, %d refreshes; immutable boundary should fail before provider polling",
			reads, refreshes)
	}
}

func TestInterfaceHandoffAssistantOnlyCheckpointFailsClosedOnRepeatedText(t *testing.T) {
	t.Parallel()

	st := openStore(t)
	rec, found, err := st.GetSession(context.Background(), testSession)
	if err != nil || !found {
		t.Fatalf("load session: found=%v err=%v", found, err)
	}
	rec.Metadata.LatestAssistantUpdate = "Done."
	rec.Metadata.ConversationCheckpointState = domain.ConversationCheckpointComplete
	rec.Metadata.ConversationCheckpointGeneration = "terminal-generation"
	rec.Metadata.ConversationCheckpointNativeID = "thread-1"
	if err := st.UpdateSession(context.Background(), rec); err != nil {
		t.Fatalf("seed assistant-only checkpoint: %v", err)
	}

	conv := &nativeHistoryConversation{
		fakeConversation: newFakeConversation(),
		events: []ports.ChatEvent{
			{Kind: ports.ChatEventTurnStarted, ProviderEventID: "later-start", ProviderTurnID: "later-turn"},
			{Kind: ports.ChatEventUserMessageCompleted, ProviderEventID: "prior-user", ProviderTurnID: "later-turn", ProviderItemID: "prior-user-item", Text: "prior prompt"},
			{Kind: ports.ChatEventMessageCompleted, ProviderEventID: "prior-assistant", ProviderTurnID: "later-turn", ProviderItemID: "prior-assistant-item", Text: "Done."},
			{Kind: ports.ChatEventTurnCompleted, ProviderEventID: "later-complete", ProviderTurnID: "later-turn", TurnState: domain.TurnStateCompleted},
		},
	}
	svc := chatsvc.New(chatsvc.Options{
		Store: st, Sessions: st,
		Drivers: fakeRegistry{driver: fakeDriver{conv: conv}},
		Log:     slog.New(slog.DiscardHandler),
		NewID:   func() string { return fmt.Sprintf("assistant-checkpoint-%d", time.Now().UnixNano()) },
	})
	t.Cleanup(func() { _ = svc.Stop(context.Background(), testSession) })

	_, err = svc.Start(context.Background(), chatsvc.StartConfig{
		SessionID: testSession, ProjectID: testProject, Harness: domain.HarnessCodex,
		WorkspacePath: t.TempDir(), ProviderConversationID: "thread-1", HistoryMode: ports.ChatHistoryRequired,
		HistoryPolicy: domain.SessionInterfaceTransitionHistoryProvider,
	})
	if !errors.Is(err, ports.ErrChatHistoryUnsettled) {
		t.Fatalf("Start error = %v, want ambiguous assistant-only checkpoint to fail closed", err)
	}
	if ports.ChatHistoryMismatchOnlyUntrustedText(err) {
		t.Fatalf("ambiguous assistant-only checkpoint was incorrectly recoverable: %v", err)
	}
}

func TestInterfaceHandoffTrustedCheckpointMustMatchOneCompletedTurn(t *testing.T) {
	t.Parallel()

	st := openStore(t)
	rec, found, err := st.GetSession(context.Background(), testSession)
	if err != nil || !found {
		t.Fatalf("load session: found=%v err=%v", found, err)
	}
	rec.Metadata.LatestUserPrompt = "latest trusted user"
	rec.Metadata.LatestAssistantUpdate = "repeated trusted assistant"
	rec.Metadata.ConversationCheckpointState = domain.ConversationCheckpointComplete
	rec.Metadata.ConversationCheckpointGeneration = "terminal-generation"
	rec.Metadata.ConversationCheckpointNativeID = "thread-1"
	if err := st.UpdateSession(context.Background(), rec); err != nil {
		t.Fatalf("seed trusted checkpoint: %v", err)
	}
	conv := &nativeHistoryConversation{
		fakeConversation: newFakeConversation(),
		events: []ports.ChatEvent{
			{Kind: ports.ChatEventTurnStarted, ProviderEventID: "older-start", ProviderTurnID: "older-turn"},
			{Kind: ports.ChatEventUserMessageCompleted, ProviderEventID: "older-user", ProviderTurnID: "older-turn", ProviderItemID: "older-user-item", Text: "older user"},
			{Kind: ports.ChatEventMessageCompleted, ProviderEventID: "older-assistant", ProviderTurnID: "older-turn", ProviderItemID: "older-assistant-item", Text: "repeated trusted assistant"},
			{Kind: ports.ChatEventTurnCompleted, ProviderEventID: "older-complete", ProviderTurnID: "older-turn", TurnState: domain.TurnStateCompleted},
			{Kind: ports.ChatEventTurnStarted, ProviderEventID: "latest-start", ProviderTurnID: "latest-turn"},
			{Kind: ports.ChatEventUserMessageCompleted, ProviderEventID: "latest-user", ProviderTurnID: "latest-turn", ProviderItemID: "latest-user-item", Text: "latest trusted user"},
			{Kind: ports.ChatEventTurnCompleted, ProviderEventID: "latest-complete", ProviderTurnID: "latest-turn", TurnState: domain.TurnStateCompleted},
		},
	}
	svc := chatsvc.New(chatsvc.Options{
		Store: st, Sessions: st,
		Drivers: fakeRegistry{driver: fakeDriver{conv: conv}},
		Log:     slog.New(slog.DiscardHandler),
		NewID:   func() string { return fmt.Sprintf("single-turn-checkpoint-%d", time.Now().UnixNano()) },
	})
	t.Cleanup(func() { _ = svc.Stop(context.Background(), testSession) })

	_, err = svc.Start(context.Background(), chatsvc.StartConfig{
		SessionID: testSession, ProjectID: testProject, Harness: domain.HarnessCodex,
		WorkspacePath: t.TempDir(), ProviderConversationID: "thread-1", HistoryMode: ports.ChatHistoryRequired,
		HistoryPolicy: domain.SessionInterfaceTransitionHistoryProvider,
	})
	if !errors.Is(err, ports.ErrChatHistoryUnsettled) {
		t.Fatalf("Start error = %v, want trusted checkpoint mismatch across completed turns", err)
	}
	if dimensions := ports.ChatHistoryMismatchDimensions(err); !slices.Contains(dimensions, ports.ChatHistoryMismatchTrustedAssistantText) {
		t.Fatalf("mismatch dimensions = %v, want trusted assistant text", dimensions)
	}
}

func TestInterfaceHandoffProviderHistoryCannotWaiveTrustedCheckpointNativeIdentityMismatch(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		state     domain.ConversationCheckpointState
		assistant string
	}{
		{name: "pending prompt", state: domain.ConversationCheckpointPrompt},
		{name: "completed turn", state: domain.ConversationCheckpointComplete, assistant: "trusted answer"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			st := openStore(t)
			rec, found, err := st.GetSession(context.Background(), testSession)
			if err != nil || !found {
				t.Fatalf("load session: found=%v err=%v", found, err)
			}
			rec.Metadata.LatestUserPrompt = "trusted prompt from the prior native thread"
			rec.Metadata.LatestAssistantUpdate = tt.assistant
			rec.Metadata.ConversationCheckpointState = tt.state
			rec.Metadata.ConversationCheckpointGeneration = "terminal-generation"
			rec.Metadata.ConversationCheckpointNativeID = "thread-before-clear"
			if err := st.UpdateSession(context.Background(), rec); err != nil {
				t.Fatalf("seed trusted checkpoint: %v", err)
			}

			conv := &nativeHistoryConversation{fakeConversation: newFakeConversation()}
			conv.providerConversationID = "thread-after-clear"
			svc := chatsvc.New(chatsvc.Options{
				Store: st, Sessions: st,
				Drivers: fakeRegistry{driver: fakeDriver{conv: conv}},
				Log:     slog.New(slog.DiscardHandler),
				NewID:   func() string { return fmt.Sprintf("native-identity-%d", time.Now().UnixNano()) },
			})
			t.Cleanup(func() { _ = svc.Stop(context.Background(), testSession) })

			_, err = svc.Start(context.Background(), chatsvc.StartConfig{
				SessionID: testSession, ProjectID: testProject, Harness: domain.HarnessCodex,
				WorkspacePath: t.TempDir(), ProviderConversationID: "thread-after-clear",
				HistoryMode:   ports.ChatHistoryRequired,
				HistoryPolicy: domain.SessionInterfaceTransitionHistoryProvider,
			})
			if !errors.Is(err, ports.ErrChatHistoryUnsettled) {
				t.Fatalf("Start error = %v, want hard native-identity mismatch", err)
			}
			if ports.ChatHistoryMismatchOnlyUntrustedText(err) {
				t.Fatalf("native-identity mismatch was marked recoverable: %v", err)
			}
			if dimensions := ports.ChatHistoryMismatchDimensions(err); !slices.Contains(dimensions, ports.ChatHistoryMismatchNativeIdentity) {
				t.Fatalf("mismatch dimensions = %v, want native identity", dimensions)
			}
		})
	}
}
