package transition

import (
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/domain"
)

func TestTUIIdleAfterInputRequiresANewerIdleFact(t *testing.T) {
	t.Parallel()

	inputAt := time.Date(2026, 8, 6, 12, 0, 0, 0, time.UTC)
	rec := domain.SessionRecord{Activity: domain.Activity{
		State: domain.ActivityIdle, LastActivityAt: inputAt.Add(-time.Millisecond),
	}}
	if TUIIdleAfterInput(rec, inputAt) {
		t.Fatal("an idle fact older than accepted terminal input was treated as drained")
	}
	rec.Activity.LastActivityAt = inputAt
	if !TUIIdleAfterInput(rec, inputAt) {
		t.Fatal("an idle fact at the terminal input barrier was not accepted")
	}
	rec.Activity.State = domain.ActivityActive
	if TUIIdleAfterInput(rec, inputAt) {
		t.Fatal("active work was treated as drained")
	}
}
