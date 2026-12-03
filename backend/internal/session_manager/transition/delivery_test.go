package transition

import (
	"context"
	"errors"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/domain"
)

func TestTransitionDeliveryWaitsForFirstTUISignal(t *testing.T) {
	t.Parallel()

	rec := domain.SessionRecord{
		ID: "session-1", ProjectID: "proj", Kind: domain.KindWorker,
		Harness: domain.HarnessClaudeCode, Mode: domain.SessionModeTUI,
		Activity: domain.Activity{State: domain.ActivityIdle, LastActivityAt: time.Now()},
	}
	store := &testStore{sessions: map[domain.SessionID]domain.SessionRecord{rec.ID: rec}}
	var engine Engine
	engine.Bind(testHost{store: store})

	// Longer than the normal idle-settle window: without the first-signal check,
	// this would incorrectly return ready.
	ctx, cancel := context.WithTimeout(context.Background(), 1200*time.Millisecond)
	defer cancel()
	_, err := engine.waitForDeliveryReady(ctx, "session-1", time.Time{})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("readiness error = %v, want deadline while target has not signalled", err)
	}

	rec.FirstSignalAt = time.Now()
	store.putSession(rec)
	readyCtx, readyCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer readyCancel()
	if _, err := engine.waitForDeliveryReady(readyCtx, "session-1", time.Time{}); err != nil {
		t.Fatalf("readiness after first signal: %v", err)
	}
}
