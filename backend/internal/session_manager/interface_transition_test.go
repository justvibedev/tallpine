package sessionmanager

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/lifecycle"
	"tallpine.eu/tallpine/backend/internal/ports"
)

type transitionStore struct {
	*fakeStore
	mu             sync.Mutex
	transitions    map[string]domain.SessionInterfaceTransition
	messages       map[string][]domain.SessionInterfaceTransitionMessage
	nextMessage    int64
	loseCancelCAS  bool
	activeErr      error
	messenger      *fakeMessenger
	markMessageErr error
	beforeCreate   func(domain.SessionInterfaceTransition)
}

type blockingRestoreLifecycle struct {
	*lifecycle.Manager
	restored chan struct{}
	release  chan struct{}
}

type transitionLifecycleStore struct {
	*transitionStore
}

func (s *transitionLifecycleStore) GetPR(context.Context, string) (domain.PullRequest, bool, error) {
	return domain.PullRequest{}, false, nil
}

func (s *transitionLifecycleStore) ListPRsBySession(context.Context, domain.SessionID) ([]domain.PullRequest, error) {
	return nil, nil
}

func (s *transitionLifecycleStore) ListPRReviews(context.Context, string) ([]domain.PullRequestReview, error) {
	return nil, nil
}

func (s *transitionLifecycleStore) ListPRComments(context.Context, string) ([]domain.PullRequestComment, error) {
	return nil, nil
}

func (s *transitionLifecycleStore) GetPRLastNudgeSignature(context.Context, string) (string, error) {
	return "", nil
}

func (s *transitionLifecycleStore) UpdatePRLastNudgeSignature(context.Context, string, string) error {
	return nil
}

func (s *transitionLifecycleStore) UpdateSessionFromActivitySignal(
	_ context.Context,
	rec domain.SessionRecord,
	expectedRevision int64,
) (bool, error) {
	current, ok := s.sessions[rec.ID]
	if !ok || current.Revision != expectedRevision {
		return false, nil
	}
	rec.Revision = expectedRevision + 1
	s.sessions[rec.ID] = rec
	return true, nil
}

func (s *transitionLifecycleStore) CommitSessionControllerEpoch(
	_ context.Context,
	id domain.SessionID,
	source, target domain.SessionMode,
	nativeConversationID string,
	_ time.Time,
) (bool, error) {
	return (&fakeLCM{store: s.fakeStore}).changeControllerEpoch(
		id, source, target, nativeConversationID, false,
	)
}

func (s *transitionLifecycleStore) RestoreSessionControllerEpoch(
	_ context.Context,
	id domain.SessionID,
	source, target domain.SessionMode,
	nativeConversationID string,
	_ time.Time,
) (bool, error) {
	return (&fakeLCM{store: s.fakeStore}).changeControllerEpoch(
		id, source, target, nativeConversationID, true,
	)
}

func (l *blockingRestoreLifecycle) RestoreControllerEpoch(
	ctx context.Context,
	id domain.SessionID,
	source, target domain.SessionMode,
	nativeConversationID string,
	startFresh bool,
) (bool, error) {
	changed, err := l.Manager.RestoreControllerEpoch(
		ctx, id, source, target, nativeConversationID, startFresh,
	)
	if err == nil && changed {
		close(l.restored)
		select {
		case <-ctx.Done():
			return false, ctx.Err()
		case <-l.release:
		}
	}
	return changed, err
}

func newTransitionStore() *transitionStore {
	return &transitionStore{
		fakeStore:   newFakeStore(),
		transitions: make(map[string]domain.SessionInterfaceTransition),
		messages:    make(map[string][]domain.SessionInterfaceTransitionMessage),
	}
}

func (s *transitionStore) CreateSessionInterfaceTransition(_ context.Context, rec domain.SessionInterfaceTransition) (domain.SessionInterfaceTransition, bool, error) {
	s.runBeforeCreate(rec)
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.createSessionInterfaceTransitionLocked(rec)
}

func (s *transitionStore) CreateSessionInterfaceTransitionAfter(
	_ context.Context,
	rec domain.SessionInterfaceTransition,
	expectedPredecessorID string,
) (domain.SessionInterfaceTransition, bool, bool, error) {
	s.runBeforeCreate(rec)
	s.mu.Lock()
	defer s.mu.Unlock()
	var latest domain.SessionInterfaceTransition
	found := false
	for _, existing := range s.transitions {
		if existing.SessionID == rec.SessionID && (!found || existing.CreatedAt.After(latest.CreatedAt)) {
			latest, found = existing, true
		}
	}
	if !found || latest.ID != expectedPredecessorID {
		return domain.SessionInterfaceTransition{}, false, false, nil
	}
	transition, created, err := s.createSessionInterfaceTransitionLocked(rec)
	return transition, created, true, err
}

func (s *transitionStore) runBeforeCreate(rec domain.SessionInterfaceTransition) {
	if s.beforeCreate != nil {
		hook := s.beforeCreate
		s.beforeCreate = nil
		hook(rec)
	}
}

func (s *transitionStore) createSessionInterfaceTransitionLocked(rec domain.SessionInterfaceTransition) (domain.SessionInterfaceTransition, bool, error) {
	for _, existing := range s.transitions {
		if existing.SessionID == rec.SessionID && existing.Active() {
			return existing, false, nil
		}
	}
	s.transitions[rec.ID] = rec
	return rec, true, nil
}

func (s *transitionStore) GetSessionInterfaceTransition(_ context.Context, id string) (domain.SessionInterfaceTransition, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.transitions[id]
	return rec, ok, nil
}

func (s *transitionStore) GetActiveSessionInterfaceTransition(_ context.Context, id domain.SessionID) (domain.SessionInterfaceTransition, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.activeErr != nil {
		return domain.SessionInterfaceTransition{}, false, s.activeErr
	}
	for _, rec := range s.transitions {
		if rec.SessionID == id && rec.Active() {
			return rec, true, nil
		}
	}
	return domain.SessionInterfaceTransition{}, false, nil
}

func (s *transitionStore) GetLatestSessionInterfaceTransition(_ context.Context, id domain.SessionID) (domain.SessionInterfaceTransition, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var latest domain.SessionInterfaceTransition
	found := false
	for _, rec := range s.transitions {
		if rec.SessionID == id && (!found || rec.CreatedAt.After(latest.CreatedAt)) {
			latest, found = rec, true
		}
	}
	return latest, found, nil
}

func (s *transitionStore) ListActiveSessionInterfaceTransitions(context.Context) ([]domain.SessionInterfaceTransition, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []domain.SessionInterfaceTransition
	for _, rec := range s.transitions {
		if rec.Active() {
			out = append(out, rec)
		}
	}
	return out, nil
}

func (s *transitionStore) ListDeliverableSessionInterfaceTransitions(context.Context) ([]domain.SessionInterfaceTransition, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []domain.SessionInterfaceTransition
	for _, rec := range s.transitions {
		if !rec.Phase.Terminal() {
			continue
		}
		for _, message := range s.messages[rec.ID] {
			if message.DeliveredAt.IsZero() {
				out = append(out, rec)
				break
			}
		}
	}
	return out, nil
}

func (s *transitionStore) AdvanceSessionInterfaceTransition(_ context.Context, id string, expected, next domain.SessionInterfaceTransitionPhase, nativeID, errorCode, errorDetail string, now time.Time) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.transitions[id]
	if !ok || rec.Phase != expected {
		return false, nil
	}
	if next == domain.SessionInterfaceTransitionCancelled && s.loseCancelCAS {
		rec.Phase = domain.SessionInterfaceTransitionSourceStopping
		s.transitions[id] = rec
		return false, nil
	}
	rec.Phase = next
	rec.NativeConversationID = nativeID
	rec.ErrorCode = errorCode
	rec.ErrorDetail = errorDetail
	rec.UpdatedAt = now
	if next.Terminal() {
		rec.CompletedAt = now
	}
	s.transitions[id] = rec
	return true, nil
}

func (s *transitionStore) AcknowledgeSessionInterfaceTransitionNotice(
	_ context.Context,
	sessionID domain.SessionID,
	transitionID string,
	now time.Time,
) (domain.SessionInterfaceTransition, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.transitions[transitionID]
	if !ok || rec.SessionID != sessionID ||
		(rec.Phase != domain.SessionInterfaceTransitionFailed && rec.Phase != domain.SessionInterfaceTransitionRecovery) {
		return domain.SessionInterfaceTransition{}, false, nil
	}
	if rec.NoticeAcknowledgedAt.IsZero() {
		rec.NoticeAcknowledgedAt = now
		s.transitions[transitionID] = rec
	}
	return rec, true, nil
}

func (s *transitionStore) EnqueueSessionInterfaceTransitionMessage(_ context.Context, transitionID, clientMessageID, message string, now time.Time, opts ports.MessageDeliveryOptions) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.nextMessage++
	s.messages[transitionID] = append(s.messages[transitionID], domain.SessionInterfaceTransitionMessage{
		ID: s.nextMessage, TransitionID: transitionID, ClientMessageID: clientMessageID,
		Message: message, CreatedAt: now, SenderSessionID: opts.SenderSessionID, AuthoredByUser: opts.AuthoredByUser,
	})
	return nil
}

func (s *transitionStore) ListPendingSessionInterfaceTransitionMessages(_ context.Context, transitionID string) ([]domain.SessionInterfaceTransitionMessage, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []domain.SessionInterfaceTransitionMessage
	for _, message := range s.messages[transitionID] {
		if message.DeliveredAt.IsZero() {
			out = append(out, message)
		}
	}
	return out, nil
}

func (s *transitionStore) MarkSessionInterfaceTransitionMessageDelivered(_ context.Context, id int64, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.markMessageErr != nil {
		return s.markMessageErr
	}
	for transitionID, messages := range s.messages {
		for i := range messages {
			if messages[i].ID == id {
				messages[i].DeliveredAt = now
				s.messages[transitionID] = messages
				return nil
			}
		}
	}
	return nil
}

func newTransitionManager(t *testing.T, mode domain.SessionMode) (*Manager, *transitionStore, *transitionRuntime, *transitionChat, *[]string) {
	t.Helper()
	store := newTransitionStore()
	store.projects["proj"] = domain.ProjectRecord{ID: "proj", Path: "/repo"}
	metadata := domain.SessionMetadata{
		WorkspacePath: "/ws/session-1", Branch: "tp/session-1", AgentSessionID: "native-1",
	}
	if mode == domain.SessionModeChat {
		metadata.ProviderConversationID = "native-1"
		metadata.ControllerGeneration = "old-chat-generation"
		metadata.RuntimeHandleID = ""
	} else {
		metadata.RuntimeHandleID = "runtime-1"
		metadata.RuntimeLaunchID = "old-tui-generation"
		metadata.AgentSessionIDLaunchID = "old-tui-generation"
	}
	store.sessions["session-1"] = domain.SessionRecord{
		ID: "session-1", ProjectID: "proj", Kind: domain.KindWorker,
		Harness: domain.HarnessClaudeCode, Mode: mode, Metadata: metadata,
		Activity:      domain.Activity{State: domain.ActivityIdle, LastActivityAt: time.Now()},
		FirstSignalAt: time.Now(),
	}
	log := &[]string{}
	runtime := &transitionRuntime{fakeRuntime: &fakeRuntime{}, log: log}
	chat := &transitionChat{
		log: log, supportsChat: true,
		armed:   make(chan domain.SessionInterfaceTransitionPolicy, 1),
		aborted: make(chan struct{}, 1),
	}
	messenger := &fakeMessenger{}
	store.messenger = messenger
	counter := 0
	manager := New(Deps{
		Runtime: runtime, Agents: singleAgent{agent: transitionAgent{}}, Workspace: &fakeWorkspace{},
		Store: store, Messenger: messenger, Chat: chat,
		Lifecycle: &fakeLCM{store: store.fakeStore}, LookPath: func(string) (string, error) { return "/bin/true", nil },
		NewLaunchID: func() string { counter++; return fmt.Sprintf("generation-%d", counter) },
	})
	return manager, store, runtime, chat, log
}

func useFastInterfaceTransitionTimings(manager *Manager) {
	manager.interfaceTransition = interfaceTransitionConfig{
		pollInterval:   time.Millisecond,
		idleSettle:     5 * time.Millisecond,
		staleIdleLimit: 60 * time.Millisecond,
	}
}

func awaitTransition(t *testing.T, store *transitionStore, id string) domain.SessionInterfaceTransition {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		transition, ok, err := store.GetSessionInterfaceTransition(context.Background(), id)
		if err != nil {
			t.Fatal(err)
		}
		if ok && transition.Phase.Terminal() {
			return transition
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("interface transition did not settle")
	return domain.SessionInterfaceTransition{}
}
