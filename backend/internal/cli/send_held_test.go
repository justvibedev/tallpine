package cli

import (
	"strings"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/httpd/apitypes"
)

func TestDescribeSendOutcomeReportsUsageLimitHold(t *testing.T) {
	held := describeSendOutcome("w-1", apitypes.SendSessionMessageResponse{Outcome: "queued", HeldUntil: "2026-08-02T17:10:00Z"}, time.Now())
	if !strings.Contains(held, "held until ") || !strings.Contains(held, "by usage-limit pause") {
		t.Fatalf("held outcome = %q", held)
	}
	plain := describeSendOutcome("w-1", apitypes.SendSessionMessageResponse{Outcome: "queued"}, time.Now())
	if strings.Contains(plain, "held until") {
		t.Fatalf("plain queued outcome mentions a hold: %q", plain)
	}
}

// B867: a message queued behind a long Chat turn says how long that turn has
// been running and how to interrupt it, instead of the soft "after its
// current work".
func TestDescribeSendOutcomeReportsRunningTurnAge(t *testing.T) {
	now := time.Date(2026, 11, 26, 8, 10, 25, 0, time.UTC)
	queued := describeSendOutcome("w-1", apitypes.SendSessionMessageResponse{
		Outcome: "queued", DeliveryID: "t-1", TurnRunningSince: "2026-11-26T07:57:29Z"}, now)
	for _, want := range []string{"QUEUED, NOT delivered", "running for 13m", "--interrupt"} {
		if !strings.Contains(queued, want) {
			t.Fatalf("queued outcome = %q, want %q", queued, want)
		}
	}
	interrupted := describeSendOutcome("w-1", apitypes.SendSessionMessageResponse{
		Outcome: "queued", TurnRunningSince: "2026-11-26T06:40:00Z", InterruptedTurn: true}, now)
	for _, want := range []string{"interrupted its running turn", "running 1h30m", "delivered next"} {
		if !strings.Contains(interrupted, want) {
			t.Fatalf("interrupted outcome = %q, want %q", interrupted, want)
		}
	}
}
