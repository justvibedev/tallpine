package chat_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
	"tallpine.eu/tallpine/backend/internal/storage/sqlite/store"
)

// An approval must be stored pending, carry the provider's own decision list, and
// only resolve through a typed action.
func TestApprovalIsStoredPendingWithProviderDecisions(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	ctx := context.Background()

	if _, err := h.svc.Send(ctx, testSession, ports.ChatUserMessage{Text: "go", ClientMessageID: "c1"}); err != nil {
		t.Fatalf("Send: %v", err)
	}

	// The real captured shape: no decline on offer, plus a structured decision.
	h.conv.emit(ports.ChatEvent{
		Kind:           ports.ChatEventApprovalRequested,
		ProviderTurnID: "provider-turn-1",
		ProviderItemID: "0",
		RequestID:      "0",
		ActivityKind:   domain.ActivityKindCommand,
		ActivityStatus: domain.ActivityStatusPending,
		Summary:        "Run tallpine spawn",
		Decisions: []ports.ChatDecisionOption{
			{ID: "accept", Label: "Approve", Kind: ports.ChatDecisionAllowOnce},
			{ID: "acceptWithExecpolicyAmendment", Label: "Approve and remember this command", Kind: ports.ChatDecisionAllowAlways},
			{ID: "cancel", Label: "Cancel", Kind: ports.ChatDecisionRejectOnce},
		},
	})

	snapshot := h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool {
		return len(s.Activities) == 1
	})
	approval := snapshot.Activities[0]
	if approval.Kind != domain.ActivityKindApproval {
		t.Fatalf("kind = %q, want approval", approval.Kind)
	}
	if approval.Status != domain.ActivityStatusPending {
		t.Fatalf("status = %q, want pending", approval.Status)
	}
	if approval.RequestID != "0" {
		t.Fatalf("request id = %q; zero is a legitimate id and must survive", approval.RequestID)
	}

	var detail struct {
		Decisions []struct{ ID, Label, Kind string } `json:"decisions"`
	}
	if err := json.Unmarshal(approval.Detail, &detail); err != nil {
		t.Fatalf("detail not decodable: %v (%s)", err, approval.Detail)
	}
	if len(detail.Decisions) != 3 {
		t.Fatalf("stored %d decisions, want the provider's 3: %+v", len(detail.Decisions), detail.Decisions)
	}
	if detail.Decisions[0].Kind != string(ports.ChatDecisionAllowOnce) ||
		detail.Decisions[1].Kind != string(ports.ChatDecisionAllowAlways) ||
		detail.Decisions[2].Kind != string(ports.ChatDecisionRejectOnce) {
		t.Fatalf("stored decision kinds = %+v", detail.Decisions)
	}
	for _, d := range detail.Decisions {
		if d.ID == "decline" {
			t.Error("stored a decline option the provider never offered")
		}
	}

	// Resolving reaches the provider and then updates the row.
	if err := h.svc.Resolve(ctx, testSession, "0", ports.ChatDecision{ID: "accept"}); err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if _, ok := h.conv.decisionFor("0"); !ok {
		t.Error("decision never reached the provider")
	}
	resolved := h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool {
		return len(s.Activities) == 1 && s.Activities[0].Status == domain.ActivityStatusResolved
	})
	if resolved.Activities[0].Status != domain.ActivityStatusResolved {
		t.Fatalf("status = %q, want resolved", resolved.Activities[0].Status)
	}
	var resolvedDetail struct {
		Decision  string `json:"decision"`
		Decisions []struct {
			ID   string `json:"id"`
			Kind string `json:"kind"`
		} `json:"decisions"`
	}
	if err := json.Unmarshal(resolved.Activities[0].Detail, &resolvedDetail); err != nil {
		t.Fatalf("resolved detail not decodable: %v (%s)", err, resolved.Activities[0].Detail)
	}
	if resolvedDetail.Decision != "accept" {
		t.Fatalf("resolved decision = %q, want accept", resolvedDetail.Decision)
	}
	if len(resolvedDetail.Decisions) != 3 {
		t.Fatalf("resolved decision options = %d, want preserved 3", len(resolvedDetail.Decisions))
	}
	if !hasActivitySignal(h.activity.snapshot(), domain.ActivityWaitingInput, "chat.approval.requested") {
		t.Fatalf("activity signals = %v, want waiting_input on approval request", h.activity.snapshot())
	}
	if !hasActivitySignal(h.activity.snapshot(), domain.ActivityActive, "chat.approval.resolved") {
		t.Fatalf("activity signals = %v, want active after approval resolve", h.activity.snapshot())
	}
}

func TestResolvingOneOfMultipleApprovalsKeepsWaitingInput(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	ctx := context.Background()
	if _, err := h.svc.Send(ctx, testSession, ports.ChatUserMessage{Text: "go", ClientMessageID: "c1"}); err != nil {
		t.Fatalf("Send: %v", err)
	}
	for _, requestID := range []string{"approval-1", "approval-2"} {
		h.conv.emit(ports.ChatEvent{
			Kind: ports.ChatEventApprovalRequested, ProviderTurnID: "provider-turn-1",
			ProviderItemID: requestID, RequestID: requestID, Summary: "Approve " + requestID,
			Decisions: []ports.ChatDecisionOption{{ID: "accept", Label: "Approve", Kind: ports.ChatDecisionAllowOnce}},
		})
	}
	h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool {
		return len(s.Activities) == 2 &&
			s.Activities[0].Status == domain.ActivityStatusPending &&
			s.Activities[1].Status == domain.ActivityStatusPending
	})

	if err := h.svc.Resolve(ctx, testSession, "approval-1", ports.ChatDecision{ID: "accept"}); err != nil {
		t.Fatalf("Resolve first: %v", err)
	}
	if got := countActivitySignals(h.activity.snapshot(), domain.ActivityActive, "chat.approval.resolved"); got != 0 {
		t.Fatalf("active resolution signals after first approval = %d, want 0 while another approval is pending", got)
	}

	if err := h.svc.Resolve(ctx, testSession, "approval-2", ports.ChatDecision{ID: "accept"}); err != nil {
		t.Fatalf("Resolve second: %v", err)
	}
	if got := countActivitySignals(h.activity.snapshot(), domain.ActivityActive, "chat.approval.resolved"); got != 1 {
		t.Fatalf("active resolution signals after final approval = %d, want 1", got)
	}
}

func TestProviderResolutionKeepsWaitingInputUntilFinalApproval(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	ctx := context.Background()
	if _, err := h.svc.Send(ctx, testSession, ports.ChatUserMessage{Text: "go", ClientMessageID: "c1"}); err != nil {
		t.Fatalf("Send: %v", err)
	}
	for _, requestID := range []string{"approval-1", "approval-2"} {
		h.conv.emit(ports.ChatEvent{
			Kind: ports.ChatEventApprovalRequested, ProviderTurnID: "provider-turn-1",
			ProviderItemID: requestID, RequestID: requestID, Summary: "Approve " + requestID,
		})
	}
	h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool { return len(s.Activities) == 2 })

	h.conv.emit(ports.ChatEvent{Kind: ports.ChatEventApprovalResolved, RequestID: "approval-1"})
	h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool {
		return s.Activities[0].Status == domain.ActivityStatusResolved
	})
	if got := countActivitySignals(h.activity.snapshot(), domain.ActivityActive, "chat.approval.resolved"); got != 0 {
		t.Fatalf("active provider-resolution signals after first approval = %d, want 0", got)
	}

	h.conv.emit(ports.ChatEvent{Kind: ports.ChatEventApprovalResolved, RequestID: "approval-2"})
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if got := countActivitySignals(h.activity.snapshot(), domain.ActivityActive, "chat.approval.resolved"); got == 1 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("active provider-resolution signals after final approval = %d, want 1",
		countActivitySignals(h.activity.snapshot(), domain.ActivityActive, "chat.approval.resolved"))
}

func TestApprovalAndQuestionSignalsCarryWhatTheyWaitFor(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	ctx := context.Background()
	if _, err := h.svc.Send(ctx, testSession, ports.ChatUserMessage{Text: "go", ClientMessageID: "c1"}); err != nil {
		t.Fatalf("Send: %v", err)
	}
	h.conv.emit(ports.ChatEvent{
		Kind: ports.ChatEventApprovalRequested, ProviderTurnID: "provider-turn-1",
		ProviderItemID: "a1", RequestID: "a1", Summary: "bash",
		Detail:    []byte(`{"reason":"committing writes the git index","rawCommand":"git commit"}`),
		Decisions: []ports.ChatDecisionOption{{ID: "accept", Kind: ports.ChatDecisionAllowOnce}},
	})
	h.conv.emit(ports.ChatEvent{
		Kind: ports.ChatEventInputRequested, ProviderTurnID: "provider-turn-1",
		RequestID: "q1", Summary: "Which database?", Input: &ports.ChatInputRequest{Message: "Which database?"},
	})
	deadline := time.Now().Add(5 * time.Second)
	for {
		var approval, question string
		for _, s := range h.activity.snapshot() {
			switch s.Event {
			case "chat.approval.requested":
				approval = s.ToolName + "|" + s.Waiting
			case "chat.input.requested":
				question = s.Waiting
			}
		}
		if approval == "bash|committing writes the git index" && question == "Which database?" {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("approval %q question %q", approval, question)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
