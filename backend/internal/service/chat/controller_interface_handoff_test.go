package chat_test

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
	chatsvc "tallpine.eu/tallpine/backend/internal/service/chat"
)

func TestInterfaceHandoffRefreshesNativeHistoryUntilSettledBeforeStartingChat(t *testing.T) {
	t.Parallel()

	st := openStore(t)
	rec, found, err := st.GetSession(context.Background(), testSession)
	if err != nil || !found {
		t.Fatalf("load session: found=%v err=%v", found, err)
	}
	rec.Metadata.LatestUserPrompt = "Finish the work."
	rec.Metadata.LatestAssistantUpdate = "Settled answer."
	if err := st.UpdateSession(context.Background(), rec); err != nil {
		t.Fatalf("seed native replay checkpoint: %v", err)
	}
	conv := &convergingHistoryConversation{
		fakeConversation: newFakeConversation(),
		events: []ports.ChatEvent{
			{Kind: ports.ChatEventTurnStarted, ProviderEventID: "history-start", ProviderTurnID: "native-turn-1"},
			{
				Kind: ports.ChatEventUserMessageCompleted, ProviderEventID: "history-user",
				ProviderTurnID: "native-turn-1", ProviderItemID: "native-user-1", Text: "Finish the work.",
			},
			{
				Kind: ports.ChatEventMessageCompleted, ProviderEventID: "history-answer",
				ProviderTurnID: "native-turn-1", ProviderItemID: "native-answer-1", Text: "Settled answer.",
			},
			{
				Kind: ports.ChatEventTurnCompleted, ProviderEventID: "history-complete",
				ProviderTurnID: "native-turn-1", TurnState: domain.TurnStateCompleted,
			},
		},
	}
	var idMu sync.Mutex
	nextID := 0
	svc := chatsvc.New(chatsvc.Options{
		Store: st, Sessions: st,
		Drivers: fakeRegistry{driver: fakeDriver{conv: conv}},
		Log:     slog.New(slog.DiscardHandler),
		NewID: func() string {
			idMu.Lock()
			defer idMu.Unlock()
			nextID++
			return fmt.Sprintf("converging-history-%d", nextID)
		},
	})
	t.Cleanup(func() { _ = svc.Stop(context.Background(), testSession) })

	ctrl, err := svc.Start(context.Background(), chatsvc.StartConfig{
		SessionID: testSession, ProjectID: testProject, Harness: domain.HarnessCodex,
		WorkspacePath: t.TempDir(), ProviderConversationID: "thread-1", HistoryMode: ports.ChatHistoryRequired,
	})
	if err != nil {
		t.Fatalf("Start handoff: %v", err)
	}
	reads, refreshes := conv.historyAttempts()
	if reads != 1 || refreshes != 1 {
		t.Fatalf("history attempts = %d reads, %d refreshes; want one initial read followed by one refresh",
			reads, refreshes)
	}
	snapshot, err := st.LoadConversationSnapshot(context.Background(), ctrl.ConversationID())
	if err != nil {
		t.Fatalf("LoadConversationSnapshot: %v", err)
	}
	if len(snapshot.Messages) != 2 || snapshot.Messages[0].Text != "Finish the work." ||
		snapshot.Messages[1].Text != "Settled answer." {
		t.Fatalf("messages = %#v, want checkpoint prompt and settled native answer", snapshot.Messages)
	}
	if len(snapshot.Turns) != 1 || snapshot.Turns[0].State != domain.TurnStateCompleted {
		t.Fatalf("turns = %#v, want one completed native turn", snapshot.Turns)
	}
}

func TestInterfaceHandoffRefreshesNativeHistoryUntilItReachesTheCheckpoint(t *testing.T) {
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

	conv := &convergingHistoryConversation{
		fakeConversation: newFakeConversation(),
		initialSettled:   true,
		// The first authoritative observation is internally settled but stale.
		// RefreshHistory performs the provider read that reaches Tallpine's checkpoint.
		initialEvents: nil,
		events: []ports.ChatEvent{
			{Kind: ports.ChatEventTurnStarted, ProviderEventID: "history-start", ProviderTurnID: "native-turn-1"},
			{
				Kind: ports.ChatEventUserMessageCompleted, ProviderEventID: "history-user",
				ProviderTurnID: "native-turn-1", ProviderItemID: "native-user-1",
				Text: "Run the final verification.",
			},
			{
				Kind: ports.ChatEventMessageCompleted, ProviderEventID: "history-answer",
				ProviderTurnID: "native-turn-1", ProviderItemID: "native-answer-1",
				Text: "The final verification passed.",
			},
			{
				Kind: ports.ChatEventTurnCompleted, ProviderEventID: "history-complete",
				ProviderTurnID: "native-turn-1", TurnState: domain.TurnStateCompleted,
			},
		},
	}
	svc := chatsvc.New(chatsvc.Options{
		Store: st, Sessions: st,
		Drivers: fakeRegistry{driver: fakeDriver{conv: conv}},
		Log:     slog.New(slog.DiscardHandler),
		NewID:   func() string { return fmt.Sprintf("checkpoint-refresh-%d", time.Now().UnixNano()) },
	})
	t.Cleanup(func() { _ = svc.Stop(context.Background(), testSession) })

	ctrl, err := svc.Start(context.Background(), chatsvc.StartConfig{
		SessionID: testSession, ProjectID: testProject, Harness: domain.HarnessCodex,
		WorkspacePath: t.TempDir(), ProviderConversationID: "thread-1", HistoryMode: ports.ChatHistoryRequired,
	})
	if err != nil {
		t.Fatalf("Start handoff: %v", err)
	}
	reads, refreshes := conv.historyAttempts()
	if reads != 1 || refreshes != 1 {
		t.Fatalf("history attempts = %d reads, %d refreshes; want one stale read followed by one refresh",
			reads, refreshes)
	}
	snapshot, err := st.LoadConversationSnapshot(context.Background(), ctrl.ConversationID())
	if err != nil {
		t.Fatalf("LoadConversationSnapshot: %v", err)
	}
	if len(snapshot.Messages) != 2 || snapshot.Messages[0].Text != "Run the final verification." ||
		snapshot.Messages[1].Text != "The final verification passed." {
		t.Fatalf("messages = %#v, want refreshed checkpoint transcript", snapshot.Messages)
	}
}

// A provider that rejects the replay outright must end the settle wait on the
// first refresh instead of polling until nativeHistorySettleLimit.
func TestInterfaceHandoffStopsPollingWhenProviderRejectsHistoryLoad(t *testing.T) {
	t.Parallel()

	st := openStore(t)
	conv := &rejectedHistoryConversation{fakeConversation: newFakeConversation()}
	svc := chatsvc.New(chatsvc.Options{
		Store: st, Sessions: st,
		Drivers: fakeRegistry{driver: fakeDriver{conv: conv}},
		Log:     slog.New(slog.DiscardHandler),
		NewID:   func() string { return fmt.Sprintf("load-rejected-%d", time.Now().UnixNano()) },
	})
	t.Cleanup(func() { _ = svc.Stop(context.Background(), testSession) })

	started := time.Now()
	_, err := svc.Start(context.Background(), chatsvc.StartConfig{
		SessionID: testSession, ProjectID: testProject, Harness: domain.HarnessClaudeCode,
		WorkspacePath: t.TempDir(), ProviderConversationID: "thread-1", HistoryMode: ports.ChatHistoryRequired,
	})
	if !errors.Is(err, ports.ErrChatHistoryLoadFailed) {
		t.Fatalf("Start error = %v, want ErrChatHistoryLoadFailed", err)
	}
	if got := conv.refreshes.Load(); got != 1 {
		t.Fatalf("refreshes = %d, want exactly one rejected provider observation", got)
	}
	if elapsed := time.Since(started); elapsed > 20*time.Second {
		t.Fatalf("settle wait took %v, want an early exit well under the 45s settle limit", elapsed)
	}
}

// A session/load that never returns must be cut off by the per-attempt bound
// and reported as a load failure while the settle budget is still live, instead
// of holding the transition for the whole nativeHistorySettleLimit.
func TestInterfaceHandoffBoundsStalledHistoryLoadAttempt(t *testing.T) {
	restore := chatsvc.SetNativeHistoryLoadAttemptLimit(200 * time.Millisecond)
	t.Cleanup(restore)
	st := openStore(t)
	conv := &stalledHistoryConversation{fakeConversation: newFakeConversation()}
	svc := chatsvc.New(chatsvc.Options{
		Store: st, Sessions: st,
		Drivers: fakeRegistry{driver: fakeDriver{conv: conv}},
		Log:     slog.New(slog.DiscardHandler),
		NewID:   func() string { return fmt.Sprintf("load-stalled-%d", time.Now().UnixNano()) },
	})
	t.Cleanup(func() { _ = svc.Stop(context.Background(), testSession) })

	started := time.Now()
	_, err := svc.Start(context.Background(), chatsvc.StartConfig{
		SessionID: testSession, ProjectID: testProject, Harness: domain.HarnessClaudeCode,
		WorkspacePath: t.TempDir(), ProviderConversationID: "thread-1", HistoryMode: ports.ChatHistoryRequired,
	})
	if !errors.Is(err, ports.ErrChatHistoryLoadFailed) {
		t.Fatalf("Start error = %v, want ErrChatHistoryLoadFailed", err)
	}
	if errors.Is(err, ports.ErrChatHistoryUnsettled) {
		t.Fatalf("Start error = %v, must not read as a retryable unsettled wait", err)
	}
	if got := conv.refreshes.Load(); got != 1 {
		t.Fatalf("refreshes = %d, want the single bounded attempt", got)
	}
	if !conv.refreshCtxDone.Load() {
		t.Fatal("refresh context never ended; the attempt bound did not cancel the load")
	}
	if elapsed := time.Since(started); elapsed > 5*time.Second {
		t.Fatalf("settle wait took %v, want the 200ms attempt bound, not the 45s settle limit", elapsed)
	}
}

func TestInterfaceHandoffImportsInterruptedUserOnlyNativeHistory(t *testing.T) {
	t.Parallel()

	st := openStore(t)
	conv := &nativeHistoryConversation{
		fakeConversation: newFakeConversation(),
		events: []ports.ChatEvent{
			{Kind: ports.ChatEventTurnStarted, ProviderEventID: "history-start", ProviderTurnID: "native-turn-1"},
			{
				Kind: ports.ChatEventUserMessageCompleted, ProviderEventID: "history-user",
				ProviderTurnID: "native-turn-1", ProviderItemID: "native-user-1",
				Text: "Tallpine transferred the previous agent's context in hidden system instructions.",
			},
			{
				Kind: ports.ChatEventTurnCompleted, ProviderEventID: "history-interrupted",
				ProviderTurnID: "native-turn-1", TurnState: domain.TurnStateInterrupted,
			},
		},
	}
	svc := chatsvc.New(chatsvc.Options{
		Store: st, Sessions: st,
		Drivers: fakeRegistry{driver: fakeDriver{conv: conv}},
		Log:     slog.New(slog.DiscardHandler),
		NewID:   func() string { return fmt.Sprintf("interrupted-history-%d", time.Now().UnixNano()) },
	})
	t.Cleanup(func() { _ = svc.Stop(context.Background(), testSession) })

	ctrl, err := svc.Start(context.Background(), chatsvc.StartConfig{
		SessionID: testSession, ProjectID: testProject, Harness: domain.HarnessCodex,
		WorkspacePath: t.TempDir(), ProviderConversationID: "thread-1", HistoryMode: ports.ChatHistoryRequired,
	})
	if err != nil {
		t.Fatalf("Start handoff: %v", err)
	}
	snapshot, err := st.LoadConversationSnapshot(context.Background(), ctrl.ConversationID())
	if err != nil {
		t.Fatalf("LoadConversationSnapshot: %v", err)
	}
	if len(snapshot.Messages) != 1 || snapshot.Messages[0].Text != conv.events[1].Text {
		t.Fatalf("messages = %#v, want preserved interrupted handoff prompt", snapshot.Messages)
	}
	if len(snapshot.Turns) != 1 || snapshot.Turns[0].State != domain.TurnStateInterrupted {
		t.Fatalf("turns = %#v, want one interrupted native turn", snapshot.Turns)
	}
}

func TestInterfaceHandoffImportsOutcomeUnknownNativeHistoryAsRecovered(t *testing.T) {
	t.Parallel()

	st := openStore(t)
	conv := &nativeHistoryConversation{
		fakeConversation: newFakeConversation(),
		events: []ports.ChatEvent{
			{Kind: ports.ChatEventTurnStarted, ProviderEventID: "history-start", ProviderTurnID: "native-turn-1"},
			{
				Kind: ports.ChatEventUserMessageCompleted, ProviderEventID: "history-user",
				ProviderTurnID: "native-turn-1", ProviderItemID: "native-user-1",
				Text: "Historical work with no portable provider outcome.",
			},
			{
				Kind: ports.ChatEventMessageCompleted, ProviderEventID: "history-answer",
				ProviderTurnID: "native-turn-1", ProviderItemID: "native-answer-1",
				Text: "Partial or complete historical output.",
			},
			{
				Kind: ports.ChatEventActivityCompleted, ProviderEventID: "history-tool",
				ProviderTurnID: "native-turn-1", ProviderItemID: "native-tool-1",
				ActivityKind: domain.ActivityKindCommand, ActivityStatus: domain.ActivityStatusRecovered,
				Summary: "Historical command with no portable outcome",
			},
			{
				Kind: ports.ChatEventTurnCompleted, ProviderEventID: "history-recovered",
				ProviderTurnID: "native-turn-1", TurnState: domain.TurnStateRecovered,
			},
		},
	}
	svc := chatsvc.New(chatsvc.Options{
		Store: st, Sessions: st,
		Drivers: fakeRegistry{driver: fakeDriver{conv: conv}},
		Log:     slog.New(slog.DiscardHandler),
		NewID:   func() string { return fmt.Sprintf("recovered-history-%d", time.Now().UnixNano()) },
	})
	t.Cleanup(func() { _ = svc.Stop(context.Background(), testSession) })

	ctrl, err := svc.Start(context.Background(), chatsvc.StartConfig{
		SessionID: testSession, ProjectID: testProject, Harness: domain.HarnessCodex,
		WorkspacePath: t.TempDir(), ProviderConversationID: "thread-1", HistoryMode: ports.ChatHistoryRequired,
	})
	if err != nil {
		t.Fatalf("Start handoff: %v", err)
	}
	snapshot, err := st.LoadConversationSnapshot(context.Background(), ctrl.ConversationID())
	if err != nil {
		t.Fatalf("LoadConversationSnapshot: %v", err)
	}
	if len(snapshot.Turns) != 1 || snapshot.Turns[0].State != domain.TurnStateRecovered ||
		!snapshot.Turns[0].State.Terminal() {
		t.Fatalf("snapshot = turns %#v messages %#v activities %#v, want one terminal recovered native turn",
			snapshot.Turns, snapshot.Messages, snapshot.Activities)
	}
	if len(snapshot.Activities) != 1 || snapshot.Activities[0].Status != domain.ActivityStatusRecovered {
		t.Fatalf("activities = %#v, want one recovered historical activity", snapshot.Activities)
	}
}

func TestInterfaceHandoffRejectsAProviderWithoutNativeHistoryReplay(t *testing.T) {
	t.Parallel()

	st := openStore(t)
	conv := newFakeConversation()
	svc := chatsvc.New(chatsvc.Options{
		Store: st, Sessions: st,
		Drivers: fakeRegistry{driver: fakeDriver{conv: conv}},
		Log:     slog.New(slog.DiscardHandler),
		NewID:   func() string { return fmt.Sprintf("no-history-%d", time.Now().UnixNano()) },
	})

	_, err := svc.Start(context.Background(), chatsvc.StartConfig{
		SessionID: testSession, ProjectID: testProject, Harness: domain.HarnessCodex,
		WorkspacePath: t.TempDir(), ProviderConversationID: "thread-1", HistoryMode: ports.ChatHistoryRequired,
	})
	if !errors.Is(err, ports.ErrChatHistoryUnavailable) {
		t.Fatalf("Start error = %v, want ErrChatHistoryUnavailable", err)
	}
	if _, controllerErr := svc.Controller(testSession); !errors.Is(controllerErr, chatsvc.ErrNoController) {
		t.Fatalf("Controller error = %v, want no target controller after failed replay", controllerErr)
	}
}

func TestInterfaceHandoffReportsUnsettledHistoryWhenContextEndsBeforeRefresh(t *testing.T) {
	t.Parallel()

	st := openStore(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	conv := &convergingHistoryConversation{
		fakeConversation: newFakeConversation(),
		// End the request only after native history import is reached. A tiny
		// wall-clock deadline here used to expire during SQLite setup under the
		// race runner and test ClaimChatControllerGeneration instead.
		onRead: cancel,
	}
	svc := chatsvc.New(chatsvc.Options{
		Store: st, Sessions: st,
		Drivers: fakeRegistry{driver: fakeDriver{conv: conv}},
		Log:     slog.New(slog.DiscardHandler),
		NewID:   func() string { return fmt.Sprintf("unsettled-%d", time.Now().UnixNano()) },
	})
	_, err := svc.Start(ctx, chatsvc.StartConfig{
		SessionID: testSession, ProjectID: testProject, Harness: domain.HarnessCodex,
		WorkspacePath: t.TempDir(), ProviderConversationID: "thread-1", HistoryMode: ports.ChatHistoryRequired,
	})
	if !errors.Is(err, ports.ErrChatHistoryUnsettled) {
		t.Fatalf("Start error = %v, want ErrChatHistoryUnsettled", err)
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Start error = %v, want context cancellation cause", err)
	}
	reads, refreshes := conv.historyAttempts()
	if reads != 1 || refreshes != 0 {
		t.Fatalf("history attempts = %d reads, %d refreshes; want cancellation before refresh",
			reads, refreshes)
	}
}

func TestInterfaceHandoffRejectsUnsettledImmutableHistoryWithoutRereading(t *testing.T) {
	t.Parallel()

	st := openStore(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	conv := &nativeHistoryConversation{
		fakeConversation: newFakeConversation(),
		err:              ports.ErrChatHistoryUnsettled,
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
		NewID:   func() string { return fmt.Sprintf("immutable-unsettled-%d", time.Now().UnixNano()) },
	})
	_, err := svc.Start(ctx, chatsvc.StartConfig{
		SessionID: testSession, ProjectID: testProject, Harness: domain.HarnessCodex,
		WorkspacePath: t.TempDir(), ProviderConversationID: "thread-1", HistoryMode: ports.ChatHistoryRequired,
	})
	if !errors.Is(err, ports.ErrChatHistoryUnsettled) {
		t.Fatalf("Start error = %v, want ErrChatHistoryUnsettled", err)
	}
	if reads := conv.historyReads(); reads != 1 {
		t.Fatalf("immutable history reads = %d, want exactly one", reads)
	}
}

func TestSlowNativeHistoryDoesNotBlockOtherControllerLookups(t *testing.T) {
	st := openStore(t)
	conv := &blockingHistoryConversation{
		fakeConversation: newFakeConversation(),
		started:          make(chan struct{}),
		release:          make(chan struct{}),
	}
	svc := chatsvc.New(chatsvc.Options{
		Store: st, Sessions: st,
		Reader: chatsvc.SnapshotReaderFunc(func(ctx context.Context, conversationID string) (chatsvc.ConversationRows, error) {
			rows, err := st.LoadConversationSnapshot(ctx, conversationID)
			if err != nil {
				return chatsvc.ConversationRows{}, err
			}
			return chatsvc.ConversationRows{
				Conversation: rows.Conversation,
				Turns:        rows.Turns, Messages: rows.Messages, Activities: rows.Activities,
			}, nil
		}),
		Drivers: fakeRegistry{driver: fakeDriver{conv: conv}},
		Log:     slog.New(slog.DiscardHandler),
		NewID:   func() string { return fmt.Sprintf("lock-id-%d", time.Now().UnixNano()) },
	})
	workspace := t.TempDir()
	startDone := make(chan error, 1)
	go func() {
		_, err := svc.Start(context.Background(), chatsvc.StartConfig{
			SessionID: testSession, ProjectID: testProject, Harness: domain.HarnessCodex,
			WorkspacePath: workspace, ProviderConversationID: "thread-1",
		})
		startDone <- err
	}()
	select {
	case <-conv.started:
	case <-time.After(time.Second):
		t.Fatal("native history import did not start")
	}

	lookupDone := make(chan error, 1)
	go func() {
		_, err := svc.Controller(domain.SessionID("another-session"))
		lookupDone <- err
	}()
	select {
	case err := <-lookupDone:
		if !errors.Is(err, chatsvc.ErrNoController) {
			t.Fatalf("Controller error = %v, want ErrNoController", err)
		}
	case <-time.After(250 * time.Millisecond):
		t.Fatal("a slow native history import blocked an unrelated controller lookup")
	}

	close(conv.release)
	if err := <-startDone; err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() { _ = svc.Stop(context.Background(), testSession) })
}
