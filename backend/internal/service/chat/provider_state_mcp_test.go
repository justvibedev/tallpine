package chat_test

import (
	"context"
	"errors"
	"testing"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
	chatsvc "tallpine.eu/tallpine/backend/internal/service/chat"
	"tallpine.eu/tallpine/backend/internal/storage/sqlite/store"
)

/* ---- MCP servers ------------------------------------------------------- */

// Servers are announced one at a time and re-announced every turn, so reports
// merge by name and keep first-seen order. A list that reshuffles between polls is
// unreadable.
func TestMCPServerReportsMergeByName(t *testing.T) {
	t.Parallel()

	h := newHarness(t)

	h.conv.emit(
		ports.ChatEvent{Kind: ports.ChatEventMCPServers,
			MCPServers: []ports.ChatMCPServer{{Name: "probe", Status: "starting"}}},
		ports.ChatEvent{Kind: ports.ChatEventMCPServers,
			MCPServers: []ports.ChatMCPServer{{Name: "github", Status: "failed",
				Error: "connection refused", FailureReason: "reauthenticationRequired"}}},
		ports.ChatEvent{Kind: ports.ChatEventMCPServers,
			MCPServers: []ports.ChatMCPServer{{Name: "probe", Status: "ready"}}},
	)

	snapshot := h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool {
		servers := s.Conversation.MCPServers
		return len(servers) == 2 && servers[0].Status == "ready"
	})
	servers := snapshot.Conversation.MCPServers
	if servers[0].Name != "probe" || servers[1].Name != "github" {
		t.Fatalf("order = %+v, want first-seen", servers)
	}
	// The classification is what makes a failure actionable.
	if servers[1].FailureReason != "reauthenticationRequired" {
		t.Errorf("failure reason = %q", servers[1].FailureReason)
	}
	if servers[1].Error != "connection refused" {
		t.Errorf("error = %q", servers[1].Error)
	}
}

// A driver whose provider cannot reload gets a permanent answer, so a client stops
// offering the control rather than retrying something that will never work.
func TestReloadMCPServersUnsupportedIsPermanent(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	_, err := h.svc.ReloadMCPServers(context.Background(), testSession)
	if !errors.Is(err, chatsvc.ErrMCPReloadUnsupported) {
		t.Fatalf("err = %v, want ErrMCPReloadUnsupported", err)
	}
}

// A reload tears down and re-establishes every tool the agent has, so it is
// refused mid-turn rather than pulling tools out from under work in flight.
func TestReloadMCPServersRefusedWhileBusy(t *testing.T) {
	t.Parallel()

	reloader := &mcpReloadRecorder{fakeConversation: newFakeConversation()}
	h := newHarnessWithConversation(t, reloader)

	if _, err := h.svc.Send(context.Background(), testSession, ports.ChatUserMessage{
		Text: "work", Origin: domain.MessageOriginHuman,
	}); err != nil {
		t.Fatalf("Send: %v", err)
	}

	if _, err := h.svc.ReloadMCPServers(context.Background(), testSession); !errors.Is(err, chatsvc.ErrTurnRunning) {
		t.Fatalf("err = %v, want ErrTurnRunning", err)
	}
	if reloader.calls() != 0 {
		t.Fatal("the reload reached the provider while a turn was running")
	}
}

// The servers a reload reports are merged into conversation state, so the outcome
// is durable rather than only being returned to whoever asked.
func TestReloadMCPServersRecordsWhatCameBack(t *testing.T) {
	t.Parallel()

	reloader := &mcpReloadRecorder{
		fakeConversation: newFakeConversation(),
		result: ports.ChatMCPReloadResult{
			Servers:       []ports.ChatMCPServer{{Name: "probe", Status: "ready"}},
			Authoritative: true,
		},
	}
	h := newHarnessWithConversation(t, reloader)

	servers, err := h.svc.ReloadMCPServers(context.Background(), testSession)
	if err != nil {
		t.Fatalf("ReloadMCPServers: %v", err)
	}
	if len(servers) != 1 || servers[0].Name != "probe" {
		t.Fatalf("servers = %+v", servers)
	}

	h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool {
		return len(s.Conversation.MCPServers) == 1 &&
			s.Conversation.MCPServers[0].Status == "ready"
	})
}

// A complete inventory is a replacement, not another startup delta. Servers no
// longer present in configuration must not survive merely because they failed in
// an earlier provider generation.
func TestReloadMCPServersRemovesServersMissingFromAuthoritativeInventory(t *testing.T) {
	t.Parallel()

	reloader := &mcpReloadRecorder{
		fakeConversation: newFakeConversation(),
		result: ports.ChatMCPReloadResult{
			Servers:       []ports.ChatMCPServer{{Name: "still-enabled", Status: "ready"}},
			Authoritative: true,
		},
	}
	h := newHarnessWithConversation(t, reloader)
	reloader.emit(ports.ChatEvent{Kind: ports.ChatEventMCPServers, MCPServers: []ports.ChatMCPServer{
		{Name: "removed", Status: "failed"},
		{Name: "still-enabled", Status: "failed"},
	}})
	h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool {
		return len(s.Conversation.MCPServers) == 2
	})

	servers, err := h.svc.ReloadMCPServers(context.Background(), testSession)
	if err != nil {
		t.Fatalf("ReloadMCPServers: %v", err)
	}
	if len(servers) != 1 || servers[0].Name != "still-enabled" || servers[0].Status != "ready" {
		t.Fatalf("servers = %+v, want only the current ready server", servers)
	}
	h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool {
		servers := s.Conversation.MCPServers
		return len(servers) == 1 && servers[0].Name == "still-enabled" && servers[0].Status == "ready"
	})
}

func TestReloadMCPServersAuthoritativeEmptyClearsKnownServers(t *testing.T) {
	t.Parallel()

	reloader := &mcpReloadRecorder{
		fakeConversation: newFakeConversation(),
		result:           ports.ChatMCPReloadResult{Authoritative: true},
	}
	h := newHarnessWithConversation(t, reloader)
	reloader.emit(ports.ChatEvent{Kind: ports.ChatEventMCPServers,
		MCPServers: []ports.ChatMCPServer{{Name: "disabled", Status: "failed"}}})
	h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool {
		return len(s.Conversation.MCPServers) == 1
	})

	servers, err := h.svc.ReloadMCPServers(context.Background(), testSession)
	if err != nil {
		t.Fatalf("ReloadMCPServers: %v", err)
	}
	if len(servers) != 0 {
		t.Fatalf("servers = %+v, want authoritative empty", servers)
	}
	h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool {
		return len(s.Conversation.MCPServers) == 0
	})
}

func TestReloadMCPServersUnavailableInventoryRetainsKnownState(t *testing.T) {
	t.Parallel()

	reloader := &mcpReloadRecorder{fakeConversation: newFakeConversation()}
	h := newHarnessWithConversation(t, reloader)
	reloader.emit(ports.ChatEvent{Kind: ports.ChatEventMCPServers,
		MCPServers: []ports.ChatMCPServer{{Name: "unknown", Status: "failed"}}})
	h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool {
		return len(s.Conversation.MCPServers) == 1
	})

	servers, err := h.svc.ReloadMCPServers(context.Background(), testSession)
	if err != nil {
		t.Fatalf("ReloadMCPServers: %v", err)
	}
	if len(servers) != 1 || servers[0].Name != "unknown" || servers[0].Status != "failed" {
		t.Fatalf("servers = %+v, want retained state", servers)
	}
}

func TestReloadMCPServersKeepsStartupNotificationsFromCurrentReload(t *testing.T) {
	t.Parallel()

	reloader := &mcpReloadRecorder{
		fakeConversation: newFakeConversation(),
		result: ports.ChatMCPReloadResult{
			Servers:       []ports.ChatMCPServer{{Name: "still-enabled", Status: "ready"}},
			Authoritative: true,
		},
	}
	h := newHarnessWithConversation(t, reloader)
	reloader.onReload = func() {
		reloader.emit(ports.ChatEvent{Kind: ports.ChatEventMCPServers,
			MCPServers: []ports.ChatMCPServer{{Name: "still-enabled", Status: "failed"}}})
		// Make the race deterministic: the current reload's notification has been
		// applied before its authoritative inventory is reconciled.
		h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool {
			servers := s.Conversation.MCPServers
			return len(servers) == 2 && servers[1].Name == "still-enabled"
		})
	}
	reloader.emit(ports.ChatEvent{Kind: ports.ChatEventMCPServers,
		MCPServers: []ports.ChatMCPServer{{Name: "removed", Status: "failed"}}})
	h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool {
		return len(s.Conversation.MCPServers) == 1
	})

	if _, err := h.svc.ReloadMCPServers(context.Background(), testSession); err != nil {
		t.Fatalf("ReloadMCPServers: %v", err)
	}
	h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool {
		servers := s.Conversation.MCPServers
		return len(servers) == 1 && servers[0].Name == "still-enabled" && servers[0].Status == "failed"
	})
}
