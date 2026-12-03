package store_test

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/storage/sqlite/store"
)

func TestQueuedBatchReservationIsRecoverableAfterReconnect(t *testing.T) {
	s, session, conversation := conversationFixture(t)
	ctx := context.Background()
	for i, text := range []string{"first pending", "second pending"} {
		id := fmt.Sprintf("batch-%d", i)
		if created, err := s.AppendUserMessage(ctx, conversation, session, "gen-1",
			domain.ConversationMessage{ID: "message-" + id, Text: text,
				ClientMessageID: id, Origin: domain.MessageOriginAutomation}, id, histClock.Add(time.Duration(i)*time.Second)); err != nil || !created {
			t.Fatalf("append %s: created=%v err=%v", id, created, err)
		}
	}
	batch, err := s.ClaimQueuedBatch(ctx, conversation, false, 0, histClock.Add(time.Minute))
	if err != nil || len(batch) != 2 || batch[0].Text != "first pending" || batch[1].Text != "second pending" {
		t.Fatalf("claimed batch = %+v, %v", batch, err)
	}
	if _, err := s.NextQueuedTurn(ctx, conversation); !errors.Is(err, domain.ErrNoQueuedTurn) {
		t.Fatalf("reserved messages remained dispatchable: %v", err)
	}
	if err := s.FailReservedQueuedBatch(ctx, conversation, histClock.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	for _, queued := range batch {
		turn, err := s.TurnByID(ctx, queued.TurnID)
		if err != nil || turn.State != domain.TurnStateFailed || !strings.Contains(turn.ErrorMessage, "uncertain") {
			t.Fatalf("recovered turn = %+v, %v", turn, err)
		}
	}
	messages, err := s.ConversationMessages(ctx, conversation)
	if err != nil || !reflect.DeepEqual(texts(messages), []string{"first pending", "second pending"}) {
		t.Fatalf("retained source messages = %+v, %v", messages, err)
	}
}

// A Send can read the provisioning row just before the orchestrator's first
// controller moves the queue out of it. Appending there would accept a prompt
// that never drains or shows, so the append refuses and the caller looks again.
func TestQueuedAppendRefusesConversationTheSessionNoLongerHolds(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	seedProject(t, s, "rebound-chat")

	record := sampleRecord("rebound-chat")
	record.Kind = domain.KindOrchestrator
	record.Mode = domain.SessionModeChat
	record.ProvisionState = domain.SessionProvisionProvisioning
	orchestrator, err := s.CreateSession(ctx, record)
	if err != nil {
		t.Fatalf("create orchestrator: %v", err)
	}
	provisioning, err := s.CreateConversation(ctx, "provisioning-row", domain.ConversationScopeSession,
		"rebound-chat", orchestrator.ID, histClock)
	if err != nil {
		t.Fatalf("create provisioning conversation: %v", err)
	}
	if _, err := s.CreateProjectConversationAdoptingQueue(ctx, "project-row", "rebound-chat", orchestrator.ID,
		domain.ConversationActivity{}, histClock.Add(time.Second)); err != nil {
		t.Fatalf("open project conversation: %v", err)
	}

	created, err := s.AppendUserMessage(ctx, provisioning.ID, orchestrator.ID, "", domain.ConversationMessage{
		ID: "late-message", Text: "sent during start", Origin: domain.MessageOriginHuman,
	}, "late-turn", histClock.Add(2*time.Second))
	if !errors.Is(err, domain.ErrConversationRebound) || created {
		t.Fatalf("append to the moved-out row = created %v, %v; want ErrConversationRebound", created, err)
	}
}

func TestQueuedTurnPromotionReservationPreservesTheOtherQueueOrder(t *testing.T) {
	s, session, conversation := conversationFixture(t)
	ctx := context.Background()
	for i, text := range []string{"first queued", "second queued", "third queued"} {
		turnID := fmt.Sprintf("queued-%d", i+1)
		created, err := s.AppendUserMessage(ctx, conversation, session, "gen-1",
			domain.ConversationMessage{
				ID: turnID + "-message", Text: text, Origin: domain.MessageOriginHuman,
			}, turnID, histClock.Add(time.Duration(i)*time.Second))
		if err != nil || !created {
			t.Fatalf("append %s: created=%v err=%v", turnID, created, err)
		}
	}

	selected, err := s.ReserveQueuedTurnForPromotion(
		ctx, conversation, "queued-2", histClock.Add(time.Minute))
	if err != nil {
		t.Fatalf("reserve second queued turn: %v", err)
	}
	if selected.TurnID != "queued-2" || selected.Text != "second queued" {
		t.Fatalf("reserved = %+v, want queued-2 with its durable text", selected)
	}
	if _, err := s.ReserveQueuedTurnForPromotion(
		ctx, conversation, "queued-2", histClock.Add(2*time.Minute)); !errors.Is(err, store.ErrQueuedTurnNotAvailable) {
		t.Fatalf("second reservation error = %v, want ErrQueuedTurnNotAvailable", err)
	}

	next, err := s.NextQueuedTurn(ctx, conversation)
	if err != nil {
		t.Fatalf("next queued turn: %v", err)
	}
	if next.TurnID != "queued-1" {
		t.Fatalf("queue head = %q, want queued-1", next.TurnID)
	}
	if err := s.SettleTurnByID(ctx, "queued-1", domain.TurnStateCompleted, "", histClock); err != nil {
		t.Fatalf("remove queue head: %v", err)
	}
	next, err = s.NextQueuedTurn(ctx, conversation)
	if err != nil {
		t.Fatalf("next queued turn behind reservation: %v", err)
	}
	if next.TurnID != "queued-3" {
		t.Fatalf("queue behind reservation = %q, want queued-3", next.TurnID)
	}

	if err := s.ReleaseQueuedTurnPromotion(ctx, conversation, "queued-2"); err != nil {
		t.Fatalf("release reservation: %v", err)
	}
	next, err = s.NextQueuedTurn(ctx, conversation)
	if err != nil {
		t.Fatalf("next queued turn after release: %v", err)
	}
	if next.TurnID != "queued-2" {
		t.Fatalf("released queue head = %q, want queued-2 in its original order", next.TurnID)
	}
}

func TestReorderQueuedTurns(t *testing.T) {
	s, session, conversation := conversationFixture(t)
	ctx := context.Background()
	for i, text := range []string{"first queued", "second queued", "third queued"} {
		turnID := fmt.Sprintf("queued-%d", i+1)
		created, err := s.AppendUserMessage(ctx, conversation, session, "gen-1",
			domain.ConversationMessage{
				ID: turnID + "-message", Text: text, Origin: domain.MessageOriginHuman,
			}, turnID, histClock.Add(time.Duration(i)*time.Second))
		if err != nil || !created {
			t.Fatalf("append %s: created=%v err=%v", turnID, created, err)
		}
	}

	if err := s.ReorderQueuedTurns(ctx, conversation, []string{"queued-3", "queued-1", "queued-2"}); err != nil {
		t.Fatalf("reorder queued turns: %v", err)
	}
	next, err := s.NextQueuedTurn(ctx, conversation)
	if err != nil {
		t.Fatalf("next queued turn: %v", err)
	}
	if next.TurnID != "queued-3" || next.Text != "third queued" {
		t.Fatalf("queue head = %+v, want queued-3", next)
	}
}

func TestReorderQueuedTurnsRejectsInvalidOrder(t *testing.T) {
	s, session, conversation := conversationFixture(t)
	ctx := context.Background()
	for i, text := range []string{"first queued", "second queued"} {
		turnID := fmt.Sprintf("queued-%d", i+1)
		created, err := s.AppendUserMessage(ctx, conversation, session, "gen-1",
			domain.ConversationMessage{
				ID: turnID + "-message", Text: text, Origin: domain.MessageOriginHuman,
			}, turnID, histClock.Add(time.Duration(i)*time.Second))
		if err != nil || !created {
			t.Fatalf("append %s: created=%v err=%v", turnID, created, err)
		}
	}

	if err := s.ReorderQueuedTurns(ctx, conversation, []string{"queued-1", "missing"}); !errors.Is(err, store.ErrInvalidQueuedTurnOrder) {
		t.Fatalf("invalid reorder error = %v, want ErrInvalidQueuedTurnOrder", err)
	}
}

func TestUpdateQueuedTurnMessage(t *testing.T) {
	s, session, conversation := conversationFixture(t)
	ctx := context.Background()
	created, err := s.AppendUserMessage(ctx, conversation, session, "gen-1",
		domain.ConversationMessage{
			ID: "queued-1-message", Text: "first draft", Origin: domain.MessageOriginHuman,
		}, "queued-1", histClock)
	if err != nil || !created {
		t.Fatalf("append queued turn: created=%v err=%v", created, err)
	}

	if err := s.UpdateQueuedTurnMessage(ctx, conversation, "queued-1", "edited draft", "", 0, histClock.Add(time.Minute), domain.ConversationQueuedEditDelivery{}); err != nil {
		t.Fatalf("update queued turn message: %v", err)
	}

	page, err := s.LoadConversationSnapshotPage(ctx, conversation, 0, 10)
	if err != nil {
		t.Fatalf("load snapshot: %v", err)
	}
	if got := texts(page.Messages); len(got) != 1 || got[0] != "edited draft" {
		t.Fatalf("messages after edit = %#v, want [edited draft]", got)
	}
	if err := s.UpdateQueuedTurnMessage(ctx, conversation, "missing", "nope", "", 0, histClock.Add(2*time.Minute), domain.ConversationQueuedEditDelivery{}); !errors.Is(err, store.ErrQueuedTurnNotAvailable) {
		t.Fatalf("missing turn error = %v, want ErrQueuedTurnNotAvailable", err)
	}
}

func TestCancelQueuedTurnByIDHidesMessageFromSnapshot(t *testing.T) {
	s, session, conversation := conversationFixture(t)
	ctx := context.Background()
	created, err := s.AppendUserMessage(ctx, conversation, session, "gen-1",
		domain.ConversationMessage{
			ID: "queued-1-message", Text: "delete me", Origin: domain.MessageOriginHuman,
		}, "queued-1", histClock)
	if err != nil || !created {
		t.Fatalf("append queued turn: created=%v err=%v", created, err)
	}

	if err := s.CancelQueuedTurnByID(ctx, conversation, "queued-1", histClock.Add(time.Minute)); err != nil {
		t.Fatalf("cancel queued turn: %v", err)
	}

	page, err := s.LoadConversationSnapshotPage(ctx, conversation, 0, 10)
	if err != nil {
		t.Fatalf("load snapshot: %v", err)
	}
	if got := texts(page.Messages); len(got) != 0 {
		t.Fatalf("messages after cancel = %#v, want none in timeline", got)
	}
	for _, turn := range page.Turns {
		if turn.ID != "queued-1" {
			continue
		}
		if turn.State != domain.TurnStateCancelled {
			t.Fatalf("cancelled turn state = %q, want cancelled", turn.State)
		}
		return
	}
	t.Fatal("cancelled turn row disappeared")
}

func TestQueuedTurnRetainsNativeDeliveryContent(t *testing.T) {
	s, session, conversation := conversationFixture(t)
	ctx := context.Background()
	want := `[{"type":"image","data":"aW1hZ2U=","mimeType":"image/png"}]`
	created, err := s.AppendUserMessage(ctx, conversation, session, "gen-1", domain.ConversationMessage{
		ID:                  "native-message",
		Text:                "inspect this image",
		Origin:              domain.MessageOriginHuman,
		DeliveryContentJSON: want,
	}, "native-turn", histClock)
	if err != nil || !created {
		t.Fatalf("append native message: created=%v err=%v", created, err)
	}

	queued, err := s.NextQueuedTurn(ctx, conversation)
	if err != nil {
		t.Fatalf("NextQueuedTurn: %v", err)
	}
	if queued.DeliveryContentJSON != want {
		t.Fatalf("delivery content = %q, want %q", queued.DeliveryContentJSON, want)
	}
}
