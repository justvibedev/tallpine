package chat_test

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
	chatsvc "tallpine.eu/tallpine/backend/internal/service/chat"
)

func TestInterfaceHandoffTallpineHighWaterFallbackMustStayInItsTurn(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	st := openStore(t)
	now := time.Date(2026, 8, 26, 2, 0, 0, 0, time.UTC)
	conversation, err := st.CreateConversation(
		ctx, "high-water-turn-conversation", domain.ConversationScopeSession,
		testProject, testSession, now,
	)
	if err != nil {
		t.Fatalf("create conversation: %v", err)
	}
	if err := st.ClaimChatControllerGeneration(ctx, testSession, "chat-generation"); err != nil {
		t.Fatalf("claim generation: %v", err)
	}
	created, err := st.AppendUserMessage(
		ctx, conversation.ID, testSession, "chat-generation",
		domain.ConversationMessage{
			ID: "expected-user", Text: "expected user", Origin: domain.MessageOriginHuman,
			ClientMessageID: "expected-client",
		},
		"expected-turn", now,
	)
	if err != nil || !created {
		t.Fatalf("append user: created=%v err=%v", created, err)
	}
	if err := st.BindTurnToProvider(ctx, "expected-turn", "expected-provider-turn", now); err != nil {
		t.Fatalf("bind turn: %v", err)
	}
	if err := st.SettleAssistantMessage(
		ctx, conversation.ID, "expected-assistant-item", "expected-provider-turn",
		"repeated high water", "expected-assistant", now,
	); err != nil {
		t.Fatalf("settle assistant: %v", err)
	}
	if err := st.SettleTurn(
		ctx, conversation.ID, "expected-provider-turn", domain.TurnStateCompleted, "", now,
	); err != nil {
		t.Fatalf("settle turn: %v", err)
	}
	conv := &nativeHistoryConversation{
		fakeConversation: newFakeConversation(),
		events: []ports.ChatEvent{
			{Kind: ports.ChatEventTurnStarted, ProviderEventID: "older-start", ProviderTurnID: "older-provider-turn"},
			{Kind: ports.ChatEventUserMessageCompleted, ProviderEventID: "older-user", ProviderTurnID: "older-provider-turn", ProviderItemID: "older-user-item", Text: "older user"},
			{Kind: ports.ChatEventMessageCompleted, ProviderEventID: "older-assistant", ProviderTurnID: "older-provider-turn", ProviderItemID: "older-assistant-item", Text: "repeated high water"},
			{Kind: ports.ChatEventTurnCompleted, ProviderEventID: "older-complete", ProviderTurnID: "older-provider-turn", TurnState: domain.TurnStateCompleted},
			{Kind: ports.ChatEventTurnStarted, ProviderEventID: "expected-start", ProviderTurnID: "expected-provider-turn"},
			{Kind: ports.ChatEventUserMessageCompleted, ProviderEventID: "expected-replayed-user", ProviderTurnID: "expected-provider-turn", ProviderItemID: "expected-replayed-user-item", Text: "expected user"},
			{Kind: ports.ChatEventTurnCompleted, ProviderEventID: "expected-complete", ProviderTurnID: "expected-provider-turn", TurnState: domain.TurnStateCompleted},
		},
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
				Turns:        rows.Turns,
				Messages:     rows.Messages,
				Activities:   rows.Activities,
			}, nil
		}),
		Drivers: fakeRegistry{driver: fakeDriver{conv: conv}},
		Log:     slog.New(slog.DiscardHandler),
		NewID:   func() string { return fmt.Sprintf("high-water-turn-%d", time.Now().UnixNano()) },
	})
	t.Cleanup(func() { _ = svc.Stop(context.Background(), testSession) })

	_, err = svc.Start(ctx, chatsvc.StartConfig{
		SessionID: testSession, ProjectID: testProject, Harness: domain.HarnessCodex,
		WorkspacePath: t.TempDir(), ProviderConversationID: "thread-1", HistoryMode: ports.ChatHistoryRequired,
	})
	if !errors.Is(err, ports.ErrChatHistoryUnsettled) {
		t.Fatalf("Start error = %v, want Tallpine high-water mismatch from its completed turn", err)
	}
	if dimensions := ports.ChatHistoryMismatchDimensions(err); !slices.Contains(dimensions, ports.ChatHistoryMismatchTallpineHighWater) {
		t.Fatalf("mismatch dimensions = %v, want Tallpine high water", dimensions)
	}
}

func TestInterfaceHandoffTallpineHighWaterAcceptsMappedReassignedTurn(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	st := openStore(t)
	now := time.Date(2026, 8, 26, 2, 30, 0, 0, time.UTC)
	conversation, err := st.CreateConversation(
		ctx, "high-water-reassigned-conversation", domain.ConversationScopeSession,
		testProject, testSession, now,
	)
	if err != nil {
		t.Fatalf("create conversation: %v", err)
	}
	if err := st.ClaimChatControllerGeneration(ctx, testSession, "chat-generation"); err != nil {
		t.Fatalf("claim generation: %v", err)
	}
	created, err := st.AppendUserMessage(
		ctx, conversation.ID, testSession, "chat-generation",
		domain.ConversationMessage{
			ID: "expected-user", Text: "expected user", Origin: domain.MessageOriginHuman,
			ClientMessageID: "expected-client",
		},
		"expected-turn", now,
	)
	if err != nil || !created {
		t.Fatalf("append user: created=%v err=%v", created, err)
	}
	if err := st.BindTurnToProvider(ctx, "expected-turn", "expected-provider-turn", now); err != nil {
		t.Fatalf("bind turn: %v", err)
	}
	if err := st.SettleAssistantMessage(
		ctx, conversation.ID, "expected-assistant-item", "expected-provider-turn",
		"reassigned high water", "expected-assistant", now,
	); err != nil {
		t.Fatalf("settle assistant: %v", err)
	}
	if err := st.SettleTurn(
		ctx, conversation.ID, "expected-provider-turn", domain.TurnStateCompleted, "", now,
	); err != nil {
		t.Fatalf("settle turn: %v", err)
	}

	conv := &nativeHistoryConversation{
		fakeConversation: newFakeConversation(),
		events: []ports.ChatEvent{
			{Kind: ports.ChatEventTurnStarted, ProviderEventID: "reassigned-start", ProviderTurnID: "reassigned-provider-turn"},
			{Kind: ports.ChatEventUserMessageCompleted, ProviderEventID: "reassigned-user", ProviderTurnID: "reassigned-provider-turn", ProviderItemID: "reassigned-user-item", ClientMessageID: "expected-client", Text: "expected user"},
			{Kind: ports.ChatEventMessageCompleted, ProviderEventID: "reassigned-assistant", ProviderTurnID: "reassigned-provider-turn", ProviderItemID: "expected-assistant-item", Text: "reassigned high water"},
			{Kind: ports.ChatEventTurnCompleted, ProviderEventID: "reassigned-complete", ProviderTurnID: "reassigned-provider-turn", TurnState: domain.TurnStateCompleted},
		},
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
				Turns:        rows.Turns,
				Messages:     rows.Messages,
				Activities:   rows.Activities,
			}, nil
		}),
		Drivers: fakeRegistry{driver: fakeDriver{conv: conv}},
		Log:     slog.New(slog.DiscardHandler),
		NewID:   func() string { return fmt.Sprintf("high-water-reassigned-%d", time.Now().UnixNano()) },
	})
	t.Cleanup(func() { _ = svc.Stop(context.Background(), testSession) })

	if _, err := svc.Start(ctx, chatsvc.StartConfig{
		SessionID: testSession, ProjectID: testProject, Harness: domain.HarnessCodex,
		WorkspacePath: t.TempDir(), ProviderConversationID: "thread-1", HistoryMode: ports.ChatHistoryRequired,
	}); err != nil {
		t.Fatalf("Start with mapped reassigned provider turn: %v", err)
	}
}

func TestInterfaceHandoffRoundTripRetiresTrustedTerminalCheckpointAfterChatTurn(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	st := openStore(t)
	now := time.Date(2026, 8, 26, 1, 0, 0, 0, time.UTC)
	rec, found, err := st.GetSession(ctx, testSession)
	if err != nil || !found {
		t.Fatalf("load session: found=%v err=%v", found, err)
	}
	// Terminal turn A was the trusted checkpoint used for the first TUI -> Chat
	// admission. It must not remain the text gate after Chat completes turn B and
	// hands the same native conversation back to Terminal.
	rec.Metadata.AgentSessionID = "thread-1"
	rec.Metadata.ProviderConversationID = "thread-1"
	rec.Metadata.LatestUserPrompt = "Terminal turn A"
	rec.Metadata.LatestAssistantUpdate = "Terminal answer A"
	rec.Metadata.ConversationCheckpointState = domain.ConversationCheckpointComplete
	rec.Metadata.ConversationCheckpointGeneration = "tui-generation-a"
	rec.Metadata.ConversationCheckpointNativeID = "thread-1"
	if err := st.UpdateSession(ctx, rec); err != nil {
		t.Fatalf("seed trusted Terminal checkpoint: %v", err)
	}

	conversation, err := st.CreateConversation(
		ctx, "round-trip-conversation", domain.ConversationScopeSession,
		testProject, testSession, now,
	)
	if err != nil {
		t.Fatalf("create Chat conversation: %v", err)
	}
	if err := st.ClaimChatControllerGeneration(ctx, testSession, "chat-generation-b"); err != nil {
		t.Fatalf("claim Chat generation: %v", err)
	}
	created, err := st.AppendUserMessage(
		ctx, conversation.ID, testSession, "chat-generation-b",
		domain.ConversationMessage{
			ID: "chat-user-b", Text: "Chat turn B", Origin: domain.MessageOriginHuman,
			ClientMessageID: "chat-client-b",
		},
		"chat-turn-b", now,
	)
	if err != nil || !created {
		t.Fatalf("append Chat turn B: created=%v err=%v", created, err)
	}
	if err := st.BindTurnToProvider(ctx, "chat-turn-b", "provider-turn-b", now); err != nil {
		t.Fatalf("bind Chat turn B: %v", err)
	}
	if err := st.SettleAssistantMessage(
		ctx, conversation.ID, "provider-assistant-b", "provider-turn-b",
		"Chat answer B", "chat-assistant-b", now,
	); err != nil {
		t.Fatalf("settle Chat answer B: %v", err)
	}
	if err := st.SettleTurn(
		ctx, conversation.ID, "provider-turn-b", domain.TurnStateCompleted, "", now,
	); err != nil {
		t.Fatalf("settle Chat turn B: %v", err)
	}

	changed, err := st.CommitSessionControllerEpoch(
		ctx, testSession, domain.SessionModeChat, domain.SessionModeTUI, "thread-1", now.Add(time.Second),
	)
	if err != nil || !changed {
		t.Fatalf("commit Chat -> TUI: changed=%v err=%v", changed, err)
	}
	changed, err = st.CommitSessionControllerEpoch(
		ctx, testSession, domain.SessionModeTUI, domain.SessionModeChat, "thread-1", now.Add(2*time.Second),
	)
	if err != nil || !changed {
		t.Fatalf("commit TUI -> Chat: changed=%v err=%v", changed, err)
	}

	provider := &nativeHistoryConversation{
		fakeConversation: newFakeConversation(),
		events: []ports.ChatEvent{
			{Kind: ports.ChatEventTurnStarted, ProviderEventID: "provider-start-b", ProviderTurnID: "provider-turn-b"},
			{Kind: ports.ChatEventUserMessageCompleted, ProviderEventID: "provider-user-b", ProviderTurnID: "provider-turn-b", ProviderItemID: "provider-user-item-b", Text: "Chat turn B"},
			{Kind: ports.ChatEventMessageCompleted, ProviderEventID: "provider-assistant-b", ProviderTurnID: "provider-turn-b", ProviderItemID: "provider-assistant-item-b", Text: "Chat answer B"},
			{Kind: ports.ChatEventTurnCompleted, ProviderEventID: "provider-complete-b", ProviderTurnID: "provider-turn-b", TurnState: domain.TurnStateCompleted},
		},
	}
	svc := chatsvc.New(chatsvc.Options{
		Store: st, Sessions: st,
		Drivers: fakeRegistry{driver: fakeDriver{conv: provider}},
		Log:     slog.New(slog.DiscardHandler),
		NewID:   func() string { return fmt.Sprintf("round-trip-%d", time.Now().UnixNano()) },
	})
	t.Cleanup(func() { _ = svc.Stop(context.Background(), testSession) })

	if _, err := svc.Start(ctx, chatsvc.StartConfig{
		SessionID: testSession, ProjectID: testProject, Harness: domain.HarnessCodex,
		WorkspacePath: t.TempDir(), ProviderConversationID: "thread-1", HistoryMode: ports.ChatHistoryRequired,
		HistoryPolicy: domain.SessionInterfaceTransitionHistoryStrict,
	}); err != nil {
		t.Fatalf("round-trip TUI -> Chat admission: %v", err)
	}
}

func TestInterfaceHandoffDoesNotAnchorReplayCheckpointOnFailedTurn(t *testing.T) {
	t.Parallel()

	st := openStore(t)
	now := time.Date(2026, 8, 19, 3, 0, 0, 0, time.UTC)
	existing, err := st.CreateConversation(context.Background(), "failed-anchor-conversation",
		domain.ConversationScopeSession, testProject, testSession, now)
	if err != nil {
		t.Fatalf("CreateConversation: %v", err)
	}
	if err := st.ClaimChatControllerGeneration(context.Background(), testSession, "old-generation"); err != nil {
		t.Fatalf("ClaimChatControllerGeneration: %v", err)
	}
	// An older completed Chat round trip that the provider will replay.
	created, err := st.AppendUserMessage(context.Background(), existing.ID, testSession, "old-generation",
		domain.ConversationMessage{
			ID: "settled-user", Text: "What changed?", Origin: domain.MessageOriginHuman,
			ClientMessageID: "settled-client-id",
		}, "settled-turn", now)
	if err != nil || !created {
		t.Fatalf("AppendUserMessage settled: created=%v err=%v", created, err)
	}
	if err := st.BindTurnToProvider(context.Background(), "settled-turn", "native-turn-1", now); err != nil {
		t.Fatalf("BindTurnToProvider settled: %v", err)
	}
	if err := st.SettleAssistantMessage(context.Background(), existing.ID,
		"native-answer-1", "native-turn-1", "Nothing is dirty.", "settled-answer", now); err != nil {
		t.Fatalf("SettleAssistantMessage settled: %v", err)
	}
	if err := st.SettleTurn(context.Background(), existing.ID, "native-turn-1",
		domain.TurnStateCompleted, "", now); err != nil {
		t.Fatalf("SettleTurn settled: %v", err)
	}
	// A newer failed Chat turn. Its synthetic auth-error answer lives on a dead
	// transcript branch: the provider forked the next TUI prompt from the entry
	// before this turn, so session/load never replays these items.
	later := now.Add(time.Minute)
	created, err = st.AppendUserMessage(context.Background(), existing.ID, testSession, "old-generation",
		domain.ConversationMessage{
			ID: "failed-user", Text: "Spawn a worker to fix the link behavior.", Origin: domain.MessageOriginHuman,
			ClientMessageID: "failed-client-id",
		}, "failed-turn", later)
	if err != nil || !created {
		t.Fatalf("AppendUserMessage failed turn: created=%v err=%v", created, err)
	}
	if err := st.BindTurnToProvider(context.Background(), "failed-turn", "native-turn-2", later); err != nil {
		t.Fatalf("BindTurnToProvider failed turn: %v", err)
	}
	if err := st.SettleAssistantMessage(context.Background(), existing.ID,
		"native-error-1", "native-turn-2",
		"Failed to authenticate: OAuth session expired and could not be refreshed", "failed-answer", later); err != nil {
		t.Fatalf("SettleAssistantMessage failed turn: %v", err)
	}
	if err := st.SettleTurn(context.Background(), existing.ID, "native-turn-2",
		domain.TurnStateFailed, "authentication_failed", later); err != nil {
		t.Fatalf("SettleTurn failed turn: %v", err)
	}

	// The user re-ran the request in the terminal after fixing auth; hooks
	// captured that newest round trip, and the provider replays it.
	rec, found, err := st.GetSession(context.Background(), testSession)
	if err != nil || !found {
		t.Fatalf("load session: found=%v err=%v", found, err)
	}
	rec.Metadata.LatestUserPrompt = "Spawn a worker to fix the link behavior in the terminal."
	rec.Metadata.LatestAssistantUpdate = "Worker spawned."
	if err := st.UpdateSession(context.Background(), rec); err != nil {
		t.Fatalf("seed native replay checkpoint: %v", err)
	}

	conv := &nativeHistoryConversation{
		fakeConversation: newFakeConversation(),
		events: []ports.ChatEvent{
			{Kind: ports.ChatEventTurnStarted, ProviderEventID: "history-start-1", ProviderTurnID: "native-turn-1"},
			{
				Kind: ports.ChatEventUserMessageCompleted, ProviderEventID: "history-user-1",
				ProviderTurnID: "native-turn-1", ProviderItemID: "history-item-1", Text: "What changed?",
			},
			{
				Kind: ports.ChatEventMessageCompleted, ProviderEventID: "history-answer-1",
				ProviderTurnID: "native-turn-1", ProviderItemID: "history-item-2", Text: "Nothing is dirty.",
			},
			{
				Kind: ports.ChatEventTurnCompleted, ProviderEventID: "history-complete-1",
				ProviderTurnID: "native-turn-1", TurnState: domain.TurnStateCompleted,
			},
			{Kind: ports.ChatEventTurnStarted, ProviderEventID: "history-start-2", ProviderTurnID: "native-turn-tui"},
			{
				Kind: ports.ChatEventUserMessageCompleted, ProviderEventID: "history-user-2",
				ProviderTurnID: "native-turn-tui", ProviderItemID: "history-item-3",
				Text: "Spawn a worker to fix the link behavior in the terminal.",
			},
			{
				Kind: ports.ChatEventMessageCompleted, ProviderEventID: "history-answer-2",
				ProviderTurnID: "native-turn-tui", ProviderItemID: "history-item-4", Text: "Worker spawned.",
			},
			{
				Kind: ports.ChatEventTurnCompleted, ProviderEventID: "history-complete-2",
				ProviderTurnID: "native-turn-tui", TurnState: domain.TurnStateCompleted,
			},
		},
	}
	var idMu sync.Mutex
	nextID := 0
	svc := chatsvc.New(chatsvc.Options{
		Store: st, Sessions: st,
		Reader: chatsvc.SnapshotReaderFunc(func(ctx context.Context, conversationID string) (chatsvc.ConversationRows, error) {
			rows, err := st.LoadConversationSnapshot(ctx, conversationID)
			if err != nil {
				return chatsvc.ConversationRows{}, err
			}
			return chatsvc.ConversationRows{
				Conversation: rows.Conversation,
				Turns:        rows.Turns,
				Messages:     rows.Messages,
				Activities:   rows.Activities,
			}, nil
		}),
		Drivers: fakeRegistry{driver: fakeDriver{conv: conv}},
		Log:     slog.New(slog.DiscardHandler),
		NewID: func() string {
			idMu.Lock()
			defer idMu.Unlock()
			nextID++
			return fmt.Sprintf("failed-anchor-%d", nextID)
		},
	})
	t.Cleanup(func() { _ = svc.Stop(context.Background(), testSession) })

	ctrl, err := svc.Start(context.Background(), chatsvc.StartConfig{
		SessionID: testSession, ProjectID: testProject, Harness: domain.HarnessCodex,
		WorkspacePath: t.TempDir(), ProviderConversationID: "thread-1", HistoryMode: ports.ChatHistoryRequired,
	})
	if err != nil {
		t.Fatalf("Start resume = %v, want success: a failed turn's never-replayed items must not gate the handoff", err)
	}
	snapshot, err := st.LoadConversationSnapshot(context.Background(), ctrl.ConversationID())
	if err != nil {
		t.Fatalf("LoadConversationSnapshot: %v", err)
	}
	// The failed turn stays durable in Tallpine's projection even though the provider
	// never replays it.
	var failedState domain.TurnState
	for _, turn := range snapshot.Turns {
		if turn.ProviderTurnID == "native-turn-2" {
			failedState = turn.State
		}
	}
	if failedState != domain.TurnStateFailed {
		t.Fatalf("failed turn state = %q, want preserved %q (turns = %#v)",
			failedState, domain.TurnStateFailed, snapshot.Turns)
	}
}

func TestInterfaceHandoffDoesNotAnchorReplayBeforeProviderCoordinationBoundary(t *testing.T) {
	t.Parallel()

	st := openStore(t)
	now := time.Date(2026, 8, 23, 17, 0, 0, 0, time.UTC)
	existing, err := st.CreateConversation(context.Background(), "provider-boundary-conversation",
		domain.ConversationScopeSession, testProject, testSession, now)
	if err != nil {
		t.Fatalf("CreateConversation: %v", err)
	}
	if err := st.ClaimChatControllerGeneration(context.Background(), testSession, "old-generation"); err != nil {
		t.Fatalf("ClaimChatControllerGeneration: %v", err)
	}

	// This completed turn belongs to the provider that owned the session before
	// the provider handoff. The new provider receives it through hidden handoff
	// instructions, so its native thread cannot replay the old provider IDs.
	created, err := st.AppendUserMessage(context.Background(), existing.ID, testSession, "old-generation",
		domain.ConversationMessage{
			ID: "old-provider-user", Text: "Finish the earlier task.", Origin: domain.MessageOriginHuman,
			ClientMessageID: "old-provider-client",
		}, "old-provider-turn", now)
	if err != nil || !created {
		t.Fatalf("AppendUserMessage old provider: created=%v err=%v", created, err)
	}
	if err := st.BindTurnToProvider(context.Background(), "old-provider-turn", "old-provider-turn-id", now); err != nil {
		t.Fatalf("BindTurnToProvider old provider: %v", err)
	}
	if err := st.SettleAssistantMessage(context.Background(), existing.ID,
		"old-provider-answer-id", "old-provider-turn-id", "Earlier work finished.", "old-provider-answer", now); err != nil {
		t.Fatalf("SettleAssistantMessage old provider: %v", err)
	}
	if err := st.SettleTurn(context.Background(), existing.ID, "old-provider-turn-id",
		domain.TurnStateCompleted, "", now); err != nil {
		t.Fatalf("SettleTurn old provider: %v", err)
	}

	// The first native turn in the replacement provider is Tallpine's handoff marker.
	// It is a durable boundary even when the provider rejected that turn.
	boundaryAt := now.Add(time.Minute)
	created, err = st.AppendUserMessage(context.Background(), existing.ID, testSession, "old-generation",
		domain.ConversationMessage{
			ID:     "coordination-user",
			Text:   "Tallpine transferred the previous agent's context in hidden system instructions. Continue the task.",
			Origin: domain.MessageOriginDaemon, ClientMessageID: "coordination-client",
		}, "coordination-turn", boundaryAt)
	if err != nil || !created {
		t.Fatalf("AppendUserMessage coordination: created=%v err=%v", created, err)
	}
	if err := st.BindTurnToProvider(context.Background(), "coordination-turn", "new-provider-boundary", boundaryAt); err != nil {
		t.Fatalf("BindTurnToProvider coordination: %v", err)
	}
	if err := st.SettleTurn(context.Background(), existing.ID, "new-provider-boundary",
		domain.TurnStateFailed, "unsupported model", boundaryAt); err != nil {
		t.Fatalf("SettleTurn coordination: %v", err)
	}

	rec, found, err := st.GetSession(context.Background(), testSession)
	if err != nil || !found {
		t.Fatalf("load session: found=%v err=%v", found, err)
	}
	rec.Metadata.LatestUserPrompt = "Run the current provider check."
	if err := st.UpdateSession(context.Background(), rec); err != nil {
		t.Fatalf("seed native replay checkpoint: %v", err)
	}

	conv := &nativeHistoryConversation{
		fakeConversation: newFakeConversation(),
		events: []ports.ChatEvent{
			{Kind: ports.ChatEventTurnStarted, ProviderEventID: "boundary-start", ProviderTurnID: "new-provider-boundary"},
			{
				Kind: ports.ChatEventUserMessageCompleted, ProviderEventID: "boundary-user",
				ProviderTurnID: "new-provider-boundary", ProviderItemID: "boundary-item",
				Text: "Tallpine transferred the previous agent's context in hidden system instructions. Continue the task.",
			},
			{
				Kind: ports.ChatEventTurnCompleted, ProviderEventID: "boundary-complete",
				ProviderTurnID: "new-provider-boundary", TurnState: domain.TurnStateFailed,
			},
			{Kind: ports.ChatEventTurnStarted, ProviderEventID: "current-start", ProviderTurnID: "new-provider-turn"},
			{
				Kind: ports.ChatEventUserMessageCompleted, ProviderEventID: "current-user",
				ProviderTurnID: "new-provider-turn", ProviderItemID: "current-user-item",
				Text: "Run the current provider check.",
			},
			{
				Kind: ports.ChatEventMessageCompleted, ProviderEventID: "current-answer",
				ProviderTurnID: "new-provider-turn", ProviderItemID: "current-answer-item",
				Text: "The current provider check passed.",
			},
			{
				Kind: ports.ChatEventTurnCompleted, ProviderEventID: "current-complete",
				ProviderTurnID: "new-provider-turn", TurnState: domain.TurnStateCompleted,
			},
		},
	}
	conv.providerConversationID = "new-provider-thread"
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
		NewID:   func() string { return fmt.Sprintf("provider-boundary-%d", time.Now().UnixNano()) },
	})
	t.Cleanup(func() { _ = svc.Stop(context.Background(), testSession) })

	if _, err := svc.Start(context.Background(), chatsvc.StartConfig{
		SessionID: testSession, ProjectID: testProject, Harness: domain.HarnessCodex,
		WorkspacePath: t.TempDir(), ProviderConversationID: "new-provider-thread", HistoryMode: ports.ChatHistoryRequired,
	}); err != nil {
		t.Fatalf("Start resume = %v, want success after the replacement-provider boundary", err)
	}
}
