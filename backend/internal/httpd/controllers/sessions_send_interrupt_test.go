package controllers_test

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/httpd/controllers"
	"tallpine.eu/tallpine/backend/internal/ports"
)

// B867: `tallpine send --interrupt` reaches the delivery options, and a message
// queued behind a running Chat turn reports when that turn started and whether
// it was interrupted.
func TestSessionsAPI_SendPassesInterruptAndReportsTheRunningTurn(t *testing.T) {
	svc := newFakeSessionService()
	started := time.Date(2026, 11, 26, 7, 57, 29, 0, time.FixedZone("EET", 2*3600))
	svc.sendReceipt = ports.MessageReceipt{
		Outcome: ports.MessageQueued, ID: "turn-8", TurnRunningSince: started, InterruptedTurn: true,
	}
	srv := newSessionTestServer(t, svc)

	body, status, _ := doRequest(t, srv, "POST", "/api/v1/sessions/tp-1/send", `{"message":"stop","interrupt":true}`)
	if status != http.StatusOK {
		t.Fatalf("send = %d, want 200; body=%s", status, body)
	}
	if !svc.sentDeliveryOptions.InterruptRunningTurn {
		t.Fatal("send dropped the interrupt request")
	}
	var got controllers.SendSessionMessageResponse
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatalf("decode %s: %v", body, err)
	}
	if got.TurnRunningSince != "2026-11-26T05:57:29Z" || !got.InterruptedTurn {
		t.Fatalf("response = %+v, want the running turn's UTC start and interruptedTurn", got)
	}
}
