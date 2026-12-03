package acp

import (
	"context"
	"testing"

	acpsdk "github.com/coder/acp-go-sdk"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
)

// chargeHook reads a test charge from meta["charge"], standing in for a
// binding's TurnUsage or InfoTurnUsage.
func chargeHook(meta map[string]any, _ string) []domain.ModelUsage {
	credits, ok := meta["charge"].(float64)
	if !ok {
		return nil
	}
	return []domain.ModelUsage{{Model: "m", Credits: credits, Turns: 1}}
}

func chargeInfo(charge float64) acpsdk.SessionUpdate {
	return acpsdk.SessionUpdate{SessionInfoUpdate: &acpsdk.SessionSessionInfoUpdate{
		SessionUpdate: "session_info_update", Meta: map[string]any{"charge": charge},
	}}
}

// turnCharges collects the per-turn model usage a turn emits until it completes.
func turnCharges(t *testing.T, conv ports.ChatConversation) []domain.ModelUsage {
	t.Helper()
	var models []domain.ModelUsage
	for {
		event := nextEvent(t, conv.Events())
		if event.Kind == ports.ChatEventUsage && event.Usage != nil {
			models = append(models, event.Usage.ModelUsage...)
		}
		if event.Kind == ports.ChatEventTurnCompleted {
			return models
		}
	}
}

// A turn charged by a live session_info_update (Kiro's turn_completion) is
// recorded once, even when the prompt response also carries a charge; the next
// turn without that notification falls back to the response hook.
func TestInfoTurnUsageChargesTurnOnceAndResetsPerTurn(t *testing.T) {
	agent := &fakeAgent{}
	sendInfo := true
	agent.customPrompt = func(ctx context.Context, params acpsdk.PromptRequest) (acpsdk.PromptResponse, error) {
		agent.mu.Lock()
		send := sendInfo
		agent.mu.Unlock()
		if send {
			if err := agent.conn.SessionUpdate(ctx, acpsdk.SessionNotification{SessionId: params.SessionId, Update: chargeInfo(2.5)}); err != nil {
				return acpsdk.PromptResponse{}, err
			}
		}
		return acpsdk.PromptResponse{StopReason: acpsdk.StopReasonEndTurn, Meta: map[string]any{"charge": float64(9)}}, nil
	}
	cfg := fakeConfig(ports.ChatCapabilityUsage)
	cfg.TurnUsage = chargeHook
	cfg.InfoTurnUsage = chargeHook
	driver := newDriverWith(cfg, agent)
	conv := startHelloTurn(t, driver)
	if got := turnCharges(t, conv); len(got) != 1 || got[0].Credits != 2.5 || got[0].Turns != 1 {
		t.Fatalf("first turn charges = %+v, want one 2.5 credit row", got)
	}

	agent.mu.Lock()
	sendInfo = false
	agent.mu.Unlock()
	ref, err := conv.SendTurn(context.Background(), ports.ChatUserMessage{Text: "again"})
	if err != nil {
		t.Fatal(err)
	}
	if err := conv.(ports.ChatDeferredTurnStarter).StartDeferredTurn(ref.ProviderTurnID); err != nil {
		t.Fatal(err)
	}
	if got := turnCharges(t, conv); len(got) != 1 || got[0].Credits != 9 {
		t.Fatalf("second turn charges = %+v, want the response's 9 credits", got)
	}
}

// Replayed history was charged when it ran live: session/load must not charge
// its turn-completion notifications again on every resume.
func TestInfoTurnUsageSkipsReplayedHistory(t *testing.T) {
	userID := "11111111-1111-4111-8111-111111111111"
	user := acpsdk.UpdateUserMessageText("Inspect the repository")
	user.UserMessageChunk.MessageId = &userID
	agent := &fakeAgent{
		capabilities: &acpsdk.AgentCapabilities{LoadSession: true},
		loadUpdates:  []acpsdk.SessionUpdate{user, chargeInfo(4)},
	}
	cfg := fakeConfig(ports.ChatCapabilityUsage)
	cfg.InfoTurnUsage = chargeHook
	driver := newDriverWith(cfg, agent)
	conv, err := driver.Resume(context.Background(), ports.ChatResumeConfig{
		ProviderConversationID: "provider-session-1",
		WorkspacePath:          t.TempDir(),
	})
	if err != nil {
		t.Fatalf("Resume: %v", err)
	}
	defer conv.Close()
	history, err := conv.(ports.ChatHistoryReader).ReadHistory(context.Background())
	if err != nil {
		t.Fatalf("ReadHistory: %v", err)
	}
	sawUser := false
	for _, event := range history {
		if event.Kind == ports.ChatEventUserMessageCompleted {
			sawUser = true
		}
		if event.Usage != nil && len(event.Usage.ModelUsage) > 0 {
			t.Fatalf("replay charged credits again: %+v", event.Usage.ModelUsage)
		}
	}
	if !sawUser {
		t.Fatal("replay did not run; the test proves nothing")
	}
}
