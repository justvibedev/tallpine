package chat_test

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
	"tallpine.eu/tallpine/backend/internal/storage/sqlite/store"
)

// B867: Kiro's ACP driver has no steering extension, so a relayed correction
// waits behind the running turn, which ran 90 minutes in the field. The sender
// must learn how long that turn has run, and may opt in to interrupting it so
// the queue (the correction included) is delivered at once.

// cancelOnlyConversation is a provider like Kiro: it cancels a turn but cannot
// take guidance into one.
type cancelOnlyConversation struct {
	*fakeConversation
	interrupts atomic.Int32
	// refuseRepeat plays ACP refusing a second session/cancel in flight.
	refuseRepeat atomic.Bool
}

func (c *cancelOnlyConversation) Interrupt(context.Context, string) error {
	if c.interrupts.Add(1) > 1 && c.refuseRepeat.Load() {
		return errors.New("ACP session/cancel is already in progress")
	}
	return nil
}

func newCancelOnlyHarness(t *testing.T) (*harness, *cancelOnlyConversation) {
	t.Helper()
	conv := &cancelOnlyConversation{fakeConversation: newFakeConversation()}
	if conv.Capabilities().Has(ports.ChatCapabilitySteer) {
		t.Fatal("fixture must not steer")
	}
	h := newHarnessWithConversation(t, conv)
	startBusyTurn(t, h, conv)
	return h, conv
}

func TestRelayQueuedBehindAnUnsteerableTurnReportsItsAge(t *testing.T) {
	t.Parallel()

	h, conv := newCancelOnlyHarness(t)
	receipt, err := h.svc.RelaySessionChatTurnReceipt(context.Background(), testSession,
		"[from orch-1] fix the build first", "", ports.MessageDeliveryOptions{SenderSessionID: "orch-1"})
	if err != nil {
		t.Fatalf("RelaySessionChatTurnReceipt: %v", err)
	}
	if receipt.Outcome != ports.MessageQueued || receipt.ID == "" {
		t.Fatalf("receipt = %+v, want queued", receipt)
	}
	if receipt.TurnRunningSince.IsZero() {
		t.Fatalf("receipt = %+v, want the running turn's start time", receipt)
	}
	if receipt.InterruptedTurn || conv.interrupts.Load() != 0 {
		t.Fatalf("receipt = %+v interrupts = %d; nothing asked for an interrupt", receipt, conv.interrupts.Load())
	}
}

func TestRelayWithInterruptCancelsTheTurnAndDeliversTheQueue(t *testing.T) {
	t.Parallel()

	h, conv := newCancelOnlyHarness(t)
	ctx := context.Background()
	// Queued earlier without an interrupt: the interrupt must not cancel it,
	// unlike the Stop button.
	if _, err := h.svc.RelaySessionChatTurnReceipt(ctx, testSession,
		"[from orch-1] earlier note", "", ports.MessageDeliveryOptions{SenderSessionID: "orch-1"}); err != nil {
		t.Fatalf("earlier relay: %v", err)
	}
	receipt, err := h.svc.RelaySessionChatTurnReceipt(ctx, testSession,
		"[from orch-1] stop, the spec changed", "",
		ports.MessageDeliveryOptions{SenderSessionID: "orch-1", InterruptRunningTurn: true})
	if err != nil {
		t.Fatalf("RelaySessionChatTurnReceipt: %v", err)
	}
	if receipt.Outcome != ports.MessageQueued || !receipt.InterruptedTurn || receipt.TurnRunningSince.IsZero() {
		t.Fatalf("receipt = %+v, want queued with the running turn interrupted", receipt)
	}
	if got := conv.interrupts.Load(); got != 1 {
		t.Fatalf("provider interrupts = %d, want 1", got)
	}

	conv.emit(ports.ChatEvent{
		Kind: ports.ChatEventTurnCompleted, ProviderTurnID: "provider-turn-1",
		TurnState: domain.TurnStateInterrupted,
	})
	// Without the redelivery an interrupted turn holds the queue: nothing more
	// reaches the provider and this wait times out.
	h.awaitSnapshot(t, func(store.ConversationSnapshot) bool { return len(conv.sentTexts()) > 1 })
	later := strings.Join(conv.sentTexts()[1:], "\n")
	for _, want := range []string{"earlier note", "stop, the spec changed"} {
		if !strings.Contains(later, want) {
			sent := conv.sentTexts()
			t.Fatalf("provider turns = %q, want %q delivered after the interrupt", sent, want)
		}
	}
}

// A Stop already pending on the turn keeps its meaning: what was queued before
// it is cancelled, and the interrupting message, sent after it, is delivered.
// Holds whether the provider accepts the second cancel or refuses it.
func TestRelayWithInterruptKeepsAPendingStop(t *testing.T) {
	t.Parallel()

	for _, refuse := range []bool{false, true} {
		t.Run(map[bool]string{false: "accepted", true: "refused"}[refuse], func(t *testing.T) {
			t.Parallel()
			h, conv := newCancelOnlyHarness(t)
			conv.refuseRepeat.Store(refuse)
			ctx := context.Background()
			if _, err := h.svc.RelaySessionChatTurnReceipt(ctx, testSession,
				"[from orch-1] before stop", "", ports.MessageDeliveryOptions{SenderSessionID: "orch-1"}); err != nil {
				t.Fatalf("earlier relay: %v", err)
			}
			if err := h.svc.Interrupt(ctx, testSession); err != nil {
				t.Fatalf("Stop: %v", err)
			}
			h.advance(time.Second) // the next message is sent after the Stop
			if _, err := h.svc.RelaySessionChatTurnReceipt(ctx, testSession,
				"[from orch-1] after stop", "",
				ports.MessageDeliveryOptions{SenderSessionID: "orch-1", InterruptRunningTurn: true}); err != nil {
				t.Fatalf("interrupting relay: %v", err)
			}
			conv.emit(ports.ChatEvent{
				Kind: ports.ChatEventTurnCompleted, ProviderTurnID: "provider-turn-1",
				TurnState: domain.TurnStateInterrupted,
			})
			h.awaitSnapshot(t, func(store.ConversationSnapshot) bool { return len(conv.sentTexts()) > 1 })
			later := strings.Join(conv.sentTexts()[1:], "\n")
			if !strings.Contains(later, "after stop") || strings.Contains(later, "before stop") {
				t.Fatalf("provider turns after Stop = %q, want only the message sent after it", conv.sentTexts())
			}
		})
	}
}
