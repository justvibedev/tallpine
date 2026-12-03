package transition

import (
	"context"
	"testing"

	"tallpine.eu/tallpine/backend/internal/domain"
)

func TestTransitionSagaAdmitRejectsChangedSession(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	tr := domain.SessionInterfaceTransition{
		ID: "admit-1", SessionID: "session-1", SourceMode: domain.SessionModeChat, TargetMode: domain.SessionModeTUI,
		Phase: domain.SessionInterfaceTransitionRequested, NativeConversationID: "native-1",
	}
	st := &testStore{
		sessions: map[domain.SessionID]domain.SessionRecord{
			"session-1": {ID: "session-1", ProjectID: "proj", Mode: domain.SessionModeTUI},
		},
		transitions: map[string]domain.SessionInterfaceTransition{tr.ID: tr},
	}
	var e Engine
	e.Bind(testHost{store: st})
	saga := &transitionSaga{e: &e, transition: tr}
	defer saga.cleanup()
	code, err := saga.admit(ctx)
	if err == nil || code != "SESSION_CHANGED" {
		t.Fatalf("admit = (%q, %v), want SESSION_CHANGED for a session no longer in the source mode", code, err)
	}
	saga = &transitionSaga{e: &e, transition: domain.SessionInterfaceTransition{ID: "admit-1", SessionID: "missing", SourceMode: domain.SessionModeTUI}}
	if code, err := saga.admit(ctx); err == nil || code != "SESSION_NOT_FOUND" {
		t.Fatalf("admit(missing) = (%q, %v), want SESSION_NOT_FOUND", code, err)
	}
}
