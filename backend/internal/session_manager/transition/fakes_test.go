package transition

import (
	"context"
	"sync"
	"time"

	"tallpine.eu/tallpine/backend/internal/domain"
)

// testStore is the slice of the durable store the engine tests touch:
// sessions plus the transition rows phase moves advance.
type testStore struct {
	Store
	mu          sync.Mutex
	sessions    map[domain.SessionID]domain.SessionRecord
	transitions map[string]domain.SessionInterfaceTransition
}

func (s *testStore) GetSession(_ context.Context, id domain.SessionID) (domain.SessionRecord, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.sessions[id]
	return rec, ok, nil
}

func (s *testStore) GetSessionInterfaceTransition(_ context.Context, id string) (domain.SessionInterfaceTransition, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tr, ok := s.transitions[id]
	return tr, ok, nil
}

func (s *testStore) AdvanceSessionInterfaceTransition(
	_ context.Context, id string, from, to domain.SessionInterfaceTransitionPhase,
	nativeID, code, detail string, at time.Time,
) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tr, ok := s.transitions[id]
	if !ok || tr.Phase != from {
		return false, nil
	}
	tr.Phase, tr.NativeConversationID, tr.ErrorCode, tr.ErrorDetail, tr.UpdatedAt = to, nativeID, code, detail, at
	s.transitions[id] = tr
	return true, nil
}

// testHost serves the engine from testStore; every other Host method is
// unused by these tests and panics through the nil embedded interface.
type testHost struct {
	Host
	store *testStore
}

func (h testHost) Store() SessionReader { return h.store }
func (h testHost) Now() time.Time       { return time.Now() }

func (h testHost) BeginTerminalInputDrain(domain.SessionRecord) (time.Time, func()) {
	return time.Time{}, nil
}

func (s *testStore) putSession(rec domain.SessionRecord) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sessions[rec.ID] = rec
}
