package sessionmanager

import (
	"context"
	"time"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
)

type fakeLCM struct {
	store          *fakeStore
	completed      int
	prepared       []string
	cancelled      []string
	chatBoundaries []domain.ConversationBranch
	// terminated counts MarkTerminated calls per session id.
	terminated map[domain.SessionID]int
}

func (l *fakeLCM) PrepareLaunch(id domain.SessionID, launchID string) error {
	l.prepared = append(l.prepared, string(id)+":"+launchID)
	return nil
}
func (l *fakeLCM) CancelLaunch(id domain.SessionID, launchID string) {
	l.cancelled = append(l.cancelled, string(id)+":"+launchID)
}
func (l *fakeLCM) ReleaseLaunch(id domain.SessionID, launchID string) {
	l.cancelled = append(l.cancelled, string(id)+":"+launchID)
}
func (l *fakeLCM) MarkSpawned(_ context.Context, id domain.SessionID, metadata domain.SessionMetadata) error {
	l.completed++
	rec := l.store.sessions[id]
	rec.IsTerminated = false
	rec.Activity = domain.Activity{State: domain.ActivityIdle, LastActivityAt: time.Now()}
	rec.FirstSignalAt = time.Now()
	rec.Metadata = preserveCheckpointOnFakeMarkSpawned(rec.Metadata, metadata)
	l.store.sessions[id] = rec
	return nil
}

func (l *fakeLCM) MarkChatReconnected(_ context.Context, id domain.SessionID, metadata domain.SessionMetadata) error {
	rec := l.store.sessions[id]
	rec.Metadata = metadata
	if rec.AutomationRunID != nil {
		rec.AutomationLaunchCompleted = true
	}
	l.store.sessions[id] = rec
	return nil
}

func (l *fakeLCM) MarkChatSpawned(
	ctx context.Context,
	id domain.SessionID,
	metadata domain.SessionMetadata,
	boundary domain.ConversationBranch,
) error {
	l.chatBoundaries = append(l.chatBoundaries, boundary)
	return l.MarkSpawned(ctx, id, metadata)
}

// Production Lifecycle Manager merges launch handles into the existing row;
// launch metadata never replaces replay checkpoint provenance. Keep the shared
// session-manager fake faithful to that ownership boundary.
func preserveCheckpointOnFakeMarkSpawned(
	base, launched domain.SessionMetadata,
) domain.SessionMetadata {
	if launched.LatestUserPrompt == "" {
		launched.LatestUserPrompt = base.LatestUserPrompt
	}
	if launched.LatestAssistantUpdate == "" {
		launched.LatestAssistantUpdate = base.LatestAssistantUpdate
	}
	launched.ConversationCheckpointState = base.ConversationCheckpointState
	launched.ConversationCheckpointGeneration = base.ConversationCheckpointGeneration
	launched.ConversationCheckpointNativeID = base.ConversationCheckpointNativeID
	launched.ConversationCheckpointUnsettled = base.ConversationCheckpointUnsettled
	return launched
}

func (l *fakeLCM) ApplyActivitySignal(_ context.Context, id domain.SessionID, signal ports.ActivitySignal) error {
	rec, ok := l.store.sessions[id]
	if !ok {
		return ports.ErrSessionNotFound
	}
	if rec.IsTerminated || !signal.Valid {
		return nil
	}
	if signal.ExpectedRevision != nil && rec.Revision != *signal.ExpectedRevision {
		return nil
	}
	if signal.LaunchID != "" && signal.LaunchID != rec.Metadata.RuntimeLaunchID {
		return nil
	}
	if signal.ControllerGeneration != "" &&
		(domain.NormalizeSessionMode(rec.Mode) != domain.SessionModeChat ||
			signal.ControllerGeneration != rec.Metadata.ControllerGeneration) {
		return nil
	}
	rec.Activity = domain.Activity{State: signal.State, LastActivityAt: time.Now()}
	l.store.sessions[id] = rec
	return nil
}

type contendedActivityLCM struct {
	*fakeLCM
	calls  int
	before func(call int, id domain.SessionID, signal ports.ActivitySignal)
}

func (l *contendedActivityLCM) ApplyActivitySignal(ctx context.Context, id domain.SessionID, signal ports.ActivitySignal) error {
	l.calls++
	if l.before != nil {
		l.before(l.calls, id, signal)
	}
	return l.fakeLCM.ApplyActivitySignal(ctx, id, signal)
}

func (l *fakeLCM) CommitControllerEpoch(
	_ context.Context,
	id domain.SessionID,
	source, target domain.SessionMode,
	nativeConversationID string,
	_ bool,
) (bool, error) {
	return l.changeControllerEpoch(id, source, target, nativeConversationID, false)
}

func (l *fakeLCM) RestoreControllerEpoch(
	_ context.Context,
	id domain.SessionID,
	source, target domain.SessionMode,
	nativeConversationID string,
	_ bool,
) (bool, error) {
	return l.changeControllerEpoch(id, source, target, nativeConversationID, true)
}

func (l *fakeLCM) changeControllerEpoch(
	id domain.SessionID,
	source, target domain.SessionMode,
	nativeConversationID string,
	restore bool,
) (bool, error) {
	rec, ok := l.store.sessions[id]
	if !ok || rec.IsTerminated || domain.NormalizeSessionMode(rec.Mode) != source {
		return false, nil
	}
	rec.Mode = target
	rec.Metadata.RuntimeHandleID = ""
	rec.Metadata.RuntimeLaunchID = ""
	rec.Metadata.AgentSessionID = nativeConversationID
	rec.Metadata.ProviderConversationID = nativeConversationID
	rec.Metadata.ControllerGeneration = ""
	if !restore && target == domain.SessionModeTUI {
		rec.Metadata.LatestUserPrompt = ""
		rec.Metadata.LatestAssistantUpdate = ""
		rec.Metadata.ConversationCheckpointState = domain.ConversationCheckpointEmpty
		rec.Metadata.ConversationCheckpointGeneration = ""
		rec.Metadata.ConversationCheckpointNativeID = ""
		rec.Metadata.ConversationCheckpointUnsettled = false
	}
	rec.Activity = domain.Activity{State: domain.ActivityIdle, LastActivityAt: time.Now()}
	l.store.sessions[id] = rec
	return true, nil
}

// MarkTerminated mirrors the real lifecycle.Manager, which refuses to write on
// a dead context. The fake used to ignore ctx entirely, which hid the fact that
// Kill was recording terminal intent on its own expiring teardown budget.
func (l *fakeLCM) MarkTerminated(ctx context.Context, id domain.SessionID) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if l.terminated == nil {
		l.terminated = map[domain.SessionID]int{}
	}
	l.terminated[id]++
	rec := l.store.sessions[id]
	rec.IsTerminated = true
	rec.Activity = domain.Activity{State: domain.ActivityExited, LastActivityAt: time.Now()}
	l.store.sessions[id] = rec
	return nil
}

type fakePreviewLifecycle struct {
	stopped []domain.SessionID
	err     error
}

type fakeBrowserLifecycle struct {
	destroyed []domain.SessionID
	err       error
}

func (f *fakeBrowserLifecycle) DestroySession(_ context.Context, id domain.SessionID) error {
	f.destroyed = append(f.destroyed, id)
	return f.err
}

func (f *fakePreviewLifecycle) StopSession(_ context.Context, id domain.SessionID) error {
	f.stopped = append(f.stopped, id)
	return f.err
}

// TestKill_TerminatesIncompleteHandle: a session whose runtime handle or
// workspace path is missing is still terminated — the destroy steps are
// skipped, but the session moves to terminal state so it can be cleaned up
// from the dashboard.
// fakeShellTerminalCloser stands in for shellterm.Service in ordering tests:
// it records which sessions it was asked to begin/end teardown for, and —
// when sharedLog is set — appends into the same call sequence a fakeWorkspace
// (and fakeStore) logs into, so a test can assert shell terminals are drained
// BEFORE the worktree they point at is torn down, and the gate is released
// AFTER.
type fakeShellTerminalCloser struct {
	began     []domain.SessionID
	ended     []domain.SessionID
	err       error
	sharedLog *[]string
}

func (f *fakeShellTerminalCloser) BeginSessionTeardown(_ context.Context, id domain.SessionID) (func(), error) {
	f.began = append(f.began, id)
	if f.err != nil {
		return nil, f.err
	}
	if f.sharedLog != nil {
		*f.sharedLog = append(*f.sharedLog, "BeginSessionTeardown:"+string(id))
	}
	return func() {
		f.ended = append(f.ended, id)
		if f.sharedLog != nil {
			*f.sharedLog = append(*f.sharedLog, "EndSessionTeardown:"+string(id))
		}
	}, nil
}

type fakeReviewerTerminator struct {
	calls         []domain.SessionID
	bodies        []string
	teardownCalls []domain.SessionID
	restoreCalls  []domain.SessionID
	err           error
	teardownErr   error
	restoreErr    error
	sharedLog     *[]string
}

func (f *fakeReviewerTerminator) TerminateReviewer(_ context.Context, id domain.SessionID, body string) error {
	f.calls = append(f.calls, id)
	f.bodies = append(f.bodies, body)
	if f.sharedLog != nil {
		*f.sharedLog = append(*f.sharedLog, "TerminateReviewer:"+string(id))
	}
	return f.err
}

func (f *fakeReviewerTerminator) TeardownReviewerTerminal(_ context.Context, id domain.SessionID) error {
	f.teardownCalls = append(f.teardownCalls, id)
	if f.sharedLog != nil {
		*f.sharedLog = append(*f.sharedLog, "TeardownReviewerTerminal:"+string(id))
	}
	return f.teardownErr
}

func (f *fakeReviewerTerminator) RestoreReviewer(_ context.Context, id domain.SessionID) error {
	f.restoreCalls = append(f.restoreCalls, id)
	if f.sharedLog != nil {
		*f.sharedLog = append(*f.sharedLog, "RestoreReviewer:"+string(id))
	}
	return f.restoreErr
}

// newLifecycleManager builds a manager wired with a recording workspace fake
// for the shutdown lifecycle tests.
func newLifecycleManager() (*Manager, *fakeStore, *fakeRuntime, *fakeWorkspace) {
	st := newFakeStore()
	st.projects["mer"] = domain.ProjectRecord{ID: "mer", Config: testRoleAgents()}
	rt := &fakeRuntime{}
	ws := &fakeWorkspace{}
	lookPath := func(string) (string, error) { return "/bin/true", nil }
	m := New(Deps{
		Runtime:   rt,
		Agents:    fakeAgents{},
		Workspace: ws,
		Store:     st,
		Messenger: &fakeMessenger{},
		Lifecycle: &fakeLCM{store: st},
		LookPath:  lookPath,
	})
	return m, st, rt, ws
}
