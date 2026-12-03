package chat_test

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
	"tallpine.eu/tallpine/backend/internal/storage/sqlite/store"
)

// B867 field case: an orchestrator's correction queued behind a Kiro worker's
// 90-minute turn, the worker was exited, and the queued turn failed "controller
// ended before the turn completed" with nobody told. The sender must hear that
// its message was never delivered, and the target's history must say so.

type noticeRecorder struct {
	mu      sync.Mutex
	notices map[domain.SessionID][]string
}

func (r *noticeRecorder) send(_ context.Context, to domain.SessionID, message string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.notices[to] = append(r.notices[to], message)
	return nil
}

func (r *noticeRecorder) to(id domain.SessionID) []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.notices[id]...)
}

func queueBehindUnsteerableTurn(t *testing.T) (*harness, *cancelOnlyConversation, *noticeRecorder) {
	t.Helper()
	h, conv := newCancelOnlyHarness(t)
	notices := &noticeRecorder{notices: map[domain.SessionID][]string{}}
	h.svc.SetUndeliveredSender(notices.send)
	long := "fix the failing build first: " + strings.Repeat("x", 300)
	receipt, err := h.svc.RelaySessionChatTurnReceipt(context.Background(), testSession,
		"[from orch-1] "+long, "", ports.MessageDeliveryOptions{SenderSessionID: "orch-1"})
	if err != nil || receipt.Outcome != ports.MessageQueued {
		t.Fatalf("relay = %+v, %v; want queued", receipt, err)
	}
	// A message typed in the app has no sending session to notify.
	if _, err := h.svc.Send(context.Background(), testSession, ports.ChatUserMessage{
		Text: "typed by the owner", ClientMessageID: "owner-1", Origin: domain.MessageOriginHuman,
	}); err != nil {
		t.Fatalf("owner Send: %v", err)
	}
	return h, conv, notices
}

func assertUndelivered(t *testing.T, h *harness, notices *noticeRecorder) {
	t.Helper()
	snapshot := h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool {
		for _, turn := range s.Turns {
			if turn.State == domain.TurnStateQueued || turn.State == domain.TurnStateRunning {
				return false
			}
		}
		return len(notices.to("orch-1")) > 0
	})
	undelivered := 0
	for _, turn := range snapshot.Turns {
		if strings.HasPrefix(turn.ErrorMessage, "undelivered:") {
			undelivered++
		}
	}
	if undelivered != 2 {
		t.Fatalf("turns = %+v, want both queued messages labelled undelivered", snapshot.Turns)
	}
	got := notices.to("orch-1")
	if len(got) != 1 {
		t.Fatalf("notices to orch-1 = %q, want one", got)
	}
	for _, want := range []string{"[auto] undelivered:", string(testSession), "queued under a minute ago",
		`"fix the failing build first: xxx`, "…\""} {
		if !strings.Contains(got[0], want) {
			t.Fatalf("notice = %q, want %q", got[0], want)
		}
	}
	if strings.Contains(got[0], "[from orch-1]") || strings.Contains(got[0], strings.Repeat("x", 200)) {
		t.Fatalf("notice = %q, want the excerpt without the relay prefix, cut to 200 characters", got[0])
	}
	time.Sleep(50 * time.Millisecond)
	if extra := notices.to(testSession); len(extra) != 0 {
		t.Fatalf("notices to the target = %q, want none", extra)
	}
}

// The worker is exited: Stop ends the provider stream.
func TestQueuedMessageLostWhenTheWorkerExitsNotifiesItsSender(t *testing.T) {
	t.Parallel()

	h, _, notices := queueBehindUnsteerableTurn(t)
	if err := h.svc.Stop(context.Background(), testSession); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	assertUndelivered(t, h, notices)
}

// The provider reports its own stop: cleanup runs inside the projection
// transaction, and the notice follows its commit.
func TestQueuedMessageLostWhenTheProviderStopsNotifiesItsSender(t *testing.T) {
	t.Parallel()

	h, conv, notices := queueBehindUnsteerableTurn(t)
	conv.emit(ports.ChatEvent{Kind: ports.ChatEventControllerState, ControllerState: ports.ChatControllerStopped})
	assertUndelivered(t, h, notices)
}
