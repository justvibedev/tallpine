package chat_test

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
	chatsvc "tallpine.eu/tallpine/backend/internal/service/chat"
	"tallpine.eu/tallpine/backend/internal/storage/sqlite/store"
)

// historyRecorder is a provider double that CAN do the history operations, so a test
// can tell "the driver refuses" from "the driver does not offer this at all". The
// plain fakeConversation implements none of the three, which is what the unsupported
// paths exercise.
type historyRecorder struct {
	*fakeConversation

	mu           sync.Mutex
	rolledBack   []string
	titles       []string
	forkedTo     string
	rollbackErr  error
	setTitleErr  error
	forkErr      error
	forkAnchors  []*string
	echoRenameTo string
}

func newHistoryRecorder() *historyRecorder {
	return &historyRecorder{fakeConversation: newFakeConversation(), forkedTo: "thread-forked"}
}

func (h *historyRecorder) Rollback(_ context.Context, providerTurnID string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.rollbackErr != nil {
		return h.rollbackErr
	}
	h.rolledBack = append(h.rolledBack, providerTurnID)
	return nil
}

func (h *historyRecorder) Fork(_ context.Context, anchor *string) (string, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if anchor == nil {
		h.forkAnchors = append(h.forkAnchors, nil)
	} else {
		anchorCopy := *anchor
		h.forkAnchors = append(h.forkAnchors, &anchorCopy)
	}
	if h.forkErr != nil {
		return "", h.forkErr
	}
	return h.forkedTo, nil
}

func (h *historyRecorder) lastForkAnchor() *string {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.forkAnchors) == 0 {
		return nil
	}
	anchor := h.forkAnchors[len(h.forkAnchors)-1]
	if anchor == nil {
		return nil
	}
	anchorCopy := *anchor
	return &anchorCopy
}

// SetTitle records the name and, like the real provider, reports it back on the event
// stream. That echo is the only path by which a title reaches Tallpine's rows.
func (h *historyRecorder) SetTitle(_ context.Context, title string) error {
	h.mu.Lock()
	if h.setTitleErr != nil {
		err := h.setTitleErr
		h.mu.Unlock()
		return err
	}
	h.titles = append(h.titles, title)
	echo := h.echoRenameTo
	h.mu.Unlock()

	if echo == "" {
		echo = title
	}
	h.emit(ports.ChatEvent{Kind: ports.ChatEventThreadRenamed, Title: echo})
	return nil
}

func (h *historyRecorder) rollbackTargets() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.rolledBack...)
}

func (h *historyRecorder) setTitles() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.titles...)
}

// refusedError is what a driver returns when the provider itself declined. The
// service classifies it structurally, which is what keeps an ordinary "not right now"
// from surfacing as an internal failure.
type refusedError struct{ msg string }

func (e refusedError) Error() string     { return e.msg }
func (e refusedError) ChatRefusal() bool { return true }

// completeTurn sends a message and drives it to completion, leaving one settled turn.
func completeTurn(t *testing.T, h *harness, text, providerTurn string) string {
	t.Helper()
	turn, err := h.svc.Send(context.Background(), testSession, ports.ChatUserMessage{
		Text:   text,
		Origin: domain.MessageOriginHuman,
	})
	if err != nil {
		t.Fatalf("Send %q: %v", text, err)
	}
	h.conv.emit(
		ports.ChatEvent{Kind: ports.ChatEventTurnStarted, ProviderTurnID: providerTurn},
		ports.ChatEvent{
			Kind: ports.ChatEventMessageCompleted, ProviderTurnID: providerTurn,
			ProviderItemID: "msg-" + providerTurn, Text: "reply to " + text,
		},
		ports.ChatEvent{
			Kind: ports.ChatEventTurnCompleted, ProviderTurnID: providerTurn,
			TurnState: domain.TurnStateCompleted,
		},
	)
	return turn.ID
}

func requireMessageTexts(t *testing.T, messages []domain.ConversationMessage, want []string) {
	t.Helper()
	got := make([]string, 0, len(messages))
	for _, message := range messages {
		got = append(got, message.Text)
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("message texts = %#v, want %#v", got, want)
	}
}

func requireBranchPoint(
	t *testing.T,
	snapshot chatsvc.Snapshot,
	turnID, previousBranchID, nextBranchID string,
) {
	t.Helper()
	for _, point := range snapshot.BranchPoints {
		if point.TurnID != turnID {
			continue
		}
		if point.PreviousBranchID != previousBranchID || point.NextBranchID != nextBranchID || point.Total != 2 {
			t.Fatalf("branch point for %s = %+v, want previous=%q next=%q total=2",
				turnID, point, previousBranchID, nextBranchID)
		}
		return
	}
	t.Fatalf("snapshot has no branch point for turn %s: %+v", turnID, snapshot.BranchPoints)
}

type editDriverState struct {
	mu           sync.Mutex
	startCalls   int
	startConfigs []ports.ChatStartConfig
	resumeCalls  []ports.ChatResumeConfig
	startErr     error
	resumeErr    error
	beforeResume func(ports.ChatResumeConfig) error
	// beforeStart runs, unlocked, before every start after the first.
	beforeStart func(ports.ChatStartConfig)
	// target, when set, is what the second start returns, wrapping fresh.
	target  func(*fakeConversation) ports.ChatConversation
	fresh   *fakeConversation
	resumed map[string]*fakeConversation
	// refusedMode is a permission mode the agent will not run in; onlyMode, when
	// set, is the one mode it runs in.
	refusedMode ports.PermissionMode
	onlyMode    ports.PermissionMode
}

func newEditHarness(t *testing.T, supportsPromptReplay bool) (*harness, *historyRecorder, *editDriverState) {
	return newEditHarnessWithStore(
		t, supportsPromptReplay, func(st *store.Store) chatsvc.Store { return st })
}

func newEditHarnessWithStore(
	t *testing.T,
	supportsPromptReplay bool,
	wrapStore func(*store.Store) chatsvc.Store,
) (*harness, *historyRecorder, *editDriverState) {
	return newEditHarnessWithStoreAndReader(
		t, supportsPromptReplay, wrapStore, func(reader chatsvc.SnapshotReader) chatsvc.SnapshotReader {
			return reader
		})
}

func newEditHarnessWithStoreAndReader(
	t *testing.T,
	supportsPromptReplay bool,
	wrapStore func(*store.Store) chatsvc.Store,
	wrapReader func(chatsvc.SnapshotReader) chatsvc.SnapshotReader,
) (*harness, *historyRecorder, *editDriverState) {
	return newEditHarnessWithOptions(t, supportsPromptReplay, wrapStore, wrapReader, nil)
}

func newEditHarnessWithOptions(
	t *testing.T,
	supportsPromptReplay bool,
	wrapStore func(*store.Store) chatsvc.Store,
	wrapReader func(chatsvc.SnapshotReader) chatsvc.SnapshotReader,
	prepare func(context.Context, domain.SessionControllerOwner, domain.AgentHarness) (map[string]string, error),
) (*harness, *historyRecorder, *editDriverState) {
	t.Helper()
	st := openStore(t)
	source := newHistoryRecorder()
	if supportsPromptReplay {
		sourceCapabilities := productionCaps()
		sourceCapabilities[ports.ChatCapabilityPromptReplay] = true
		sourceCapabilities[ports.ChatCapabilityEmbeddedContext] = true
		source.setCapabilities(sourceCapabilities)
	}
	fresh := newFakeConversation()
	fresh.providerConversationID = "thread-fresh"
	fresh.turnSeq = 100
	if supportsPromptReplay {
		fresh.setCapabilities(source.Capabilities())
	}
	forked := newFakeConversation()
	forked.providerConversationID = "thread-forked"
	forked.turnSeq = 200
	root := newFakeConversation()
	root.providerConversationID = "thread-1"
	root.turnSeq = 300
	state := &editDriverState{
		fresh: fresh,
		resumed: map[string]*fakeConversation{
			"thread-forked": forked,
			"thread-1":      root,
		},
	}
	initial := ports.ChatConversation(source)
	if supportsPromptReplay {
		// Use the plain conversation for this scenario: historyRecorder implements
		// native fork, while the real Claude path does not.
		initial = source.fakeConversation
	}
	driver := fakeDriver{conv: initial}
	driver.supports = func(mode ports.PermissionMode) bool {
		state.mu.Lock()
		defer state.mu.Unlock()
		return (state.refusedMode == "" || mode != state.refusedMode) && (state.onlyMode == "" || mode == state.onlyMode)
	}
	driver.start = func(cfg ports.ChatStartConfig) (ports.ChatConversation, error) {
		state.mu.Lock()
		beforeStart := state.beforeStart
		first := state.startCalls == 0
		state.mu.Unlock()
		if beforeStart != nil && !first {
			beforeStart(cfg)
		}
		state.mu.Lock()
		defer state.mu.Unlock()
		state.startConfigs = append(state.startConfigs, cfg)
		state.startCalls++
		if state.startCalls == 1 {
			return initial, nil
		}
		if state.startErr != nil {
			return nil, state.startErr
		}
		if state.startCalls == 2 {
			if state.target != nil {
				return state.target(state.fresh), nil
			}
			return state.fresh, nil
		}
		freshBranch := newFakeConversation()
		freshBranch.providerConversationID = fmt.Sprintf("thread-fresh-%d", state.startCalls)
		freshBranch.turnSeq = state.startCalls * 100
		if supportsPromptReplay {
			freshBranch.setCapabilities(source.Capabilities())
		}
		state.fresh = freshBranch
		return freshBranch, nil
	}
	driver.resume = func(cfg ports.ChatResumeConfig) (ports.ChatConversation, error) {
		state.mu.Lock()
		state.resumeCalls = append(state.resumeCalls, cfg)
		if state.resumeErr != nil {
			state.mu.Unlock()
			return nil, state.resumeErr
		}
		beforeResume := state.beforeResume
		conv := state.resumed[cfg.ProviderConversationID]
		state.mu.Unlock()
		if beforeResume != nil {
			if err := beforeResume(cfg); err != nil {
				return nil, err
			}
		}
		if conv == nil {
			return nil, errors.New("unexpected provider conversation: " + cfg.ProviderConversationID)
		}
		return conv, nil
	}

	clock := time.Date(2026, 8, 9, 15, 0, 0, 0, time.UTC)
	activity := &recordingActivity{}
	var idMu sync.Mutex
	nextID := 0
	reader := chatsvc.SnapshotReaderFunc(func(ctx context.Context, conversationID string) (chatsvc.ConversationRows, error) {
		snapshot, err := st.LoadConversationSnapshot(ctx, conversationID)
		if err != nil {
			return chatsvc.ConversationRows{}, err
		}
		return chatsvc.ConversationRows{
			Conversation: snapshot.Conversation, ActiveBranch: snapshot.ActiveBranch,
			Turns: snapshot.Turns, Messages: snapshot.Messages,
			Activities: snapshot.Activities, BranchPoints: snapshot.BranchPoints,
			BranchedFromEarlierMessage: snapshot.BranchedFromEarlierMessage,
		}, nil
	})
	svc := chatsvc.New(chatsvc.Options{
		Store: wrapStore(st), Sessions: st,
		Reader:     wrapReader(reader),
		PageReader: boundedSnapshotReader(st),
		Drivers:    fakeRegistry{driver: driver},
		Log:        slog.New(slog.DiscardHandler),
		Activity:   activity,
		NewID: func() string {
			idMu.Lock()
			defer idMu.Unlock()
			nextID++
			return fmt.Sprintf("edit-id-%d", nextID)
		},
		Now: func() time.Time { return clock },
	})
	workspace := t.TempDir()
	ctrl, err := svc.Start(context.Background(), chatsvc.StartConfig{
		SessionID: testSession, ProjectID: testProject, Kind: domain.KindWorker,
		Harness: domain.HarnessCodex, WorkspacePath: workspace,
		Env:          map[string]string{"TALLPINE_EDIT_TEST": "yes", "TALLPINE_BROWSER_CAPABILITY": "stale"},
		SystemPrompt: "preserved prompt", PrepareControllerEnv: prepare,
		MCPServers: []ports.ChatMCPServerConfig{{Name: "tp", Type: "stdio", Command: "/opt/tallpine/bin/tallpine", Args: []string{"mcp"}}},
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	record, found, err := st.GetSession(context.Background(), testSession)
	if err != nil || !found {
		t.Fatalf("GetSession: found=%v err=%v", found, err)
	}
	record.Metadata.ProviderConversationID = "thread-1"
	record.Metadata.ControllerGeneration = ctrl.Generation()
	if err := st.UpdateSession(context.Background(), record); err != nil {
		t.Fatalf("UpdateSession provider controller: %v", err)
	}
	t.Cleanup(func() { _ = svc.Stop(context.Background(), testSession) })
	return &harness{
		svc: svc, st: st, conv: source.fakeConversation, ctrl: ctrl,
		activity: activity, clock: clock,
	}, source, state
}

type failEditCompletionStore struct{ chatsvc.Store }

type loseEditReservationReplyStore struct{ chatsvc.Store }

func (s *loseEditReservationReplyStore) ReserveEditDelivery(ctx context.Context, conversationID, clientID, request string, now time.Time) (domain.ConversationEditDelivery, bool, error) {
	delivery, created, err := s.Store.ReserveEditDelivery(ctx, conversationID, clientID, request, now)
	if err == nil && created {
		return delivery, false, context.Canceled
	}
	return delivery, created, err
}

func (s *failEditCompletionStore) CompleteEditDelivery(
	context.Context,
	string,
	string,
	string,
	string,
	domain.ConversationTurn,
	time.Time,
) error {
	return errors.New("injected edit completion failure")
}

type failEditOperationStore struct {
	chatsvc.Store

	mu                    sync.Mutex
	bindErr               error
	bindFailures          int
	branchInstallErr      error
	branchInstallFailures int
}

func (s *failEditOperationStore) BindPrimaryChatTurnToProvider(
	ctx context.Context,
	turnID, providerTurnID, generation string,
	now time.Time,
) error {
	s.mu.Lock()
	err := s.bindErr
	if err != nil {
		s.bindFailures++
	}
	s.mu.Unlock()
	if err != nil {
		return err
	}
	return s.Store.BindPrimaryChatTurnToProvider(ctx, turnID, providerTurnID, generation, now)
}

func (s *failEditOperationStore) CreateAndActivateConversationBranch(
	ctx context.Context,
	sessionID domain.SessionID,
	branch domain.ConversationBranch,
	generation string,
	now time.Time,
) error {
	s.mu.Lock()
	err := s.branchInstallErr
	if err != nil {
		s.branchInstallFailures++
	}
	s.mu.Unlock()
	if err != nil {
		return err
	}
	return s.Store.CreateAndActivateConversationBranch(ctx, sessionID, branch, generation, now)
}

type editRestartDriverCalls struct {
	mu      sync.Mutex
	starts  int
	resumes int
}

func (c *editRestartDriverCalls) counts() (starts, resumes int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.starts, c.resumes
}

func restartEditService(
	t *testing.T,
	h *harness,
) (*chatsvc.Service, *historyRecorder) {
	t.Helper()
	svc, provider, _ := restartEditServiceWithDriverCalls(t, h)
	return svc, provider
}

func restartEditServiceWithDriverCalls(
	t *testing.T,
	h *harness,
) (*chatsvc.Service, *historyRecorder, *editRestartDriverCalls) {
	t.Helper()
	controller, err := h.svc.Controller(testSession)
	if err != nil {
		t.Fatalf("Controller before restart: %v", err)
	}
	providerConversationID := controller.ProviderConversationID()
	if err := h.svc.Stop(context.Background(), testSession); err != nil {
		t.Fatalf("stop original edit service: %v", err)
	}
	provider := newHistoryRecorder()
	provider.providerConversationID = providerConversationID
	driverCalls := &editRestartDriverCalls{}
	driver := fakeDriver{conv: provider}
	driver.start = func(ports.ChatStartConfig) (ports.ChatConversation, error) {
		driverCalls.mu.Lock()
		driverCalls.starts++
		driverCalls.mu.Unlock()
		return provider, nil
	}
	driver.resume = func(ports.ChatResumeConfig) (ports.ChatConversation, error) {
		driverCalls.mu.Lock()
		driverCalls.resumes++
		driverCalls.mu.Unlock()
		return provider, nil
	}
	var (
		idMu sync.Mutex
		id   int
	)
	svc := chatsvc.New(chatsvc.Options{
		Store: h.st, Sessions: h.st,
		Drivers: fakeRegistry{driver: driver},
		Log:     slog.New(slog.DiscardHandler),
		NewID: func() string {
			idMu.Lock()
			defer idMu.Unlock()
			id++
			return fmt.Sprintf("restart-edit-%d", id)
		},
		Now: h.now,
	})
	if _, err := svc.Start(context.Background(), chatsvc.StartConfig{
		SessionID: testSession, ProjectID: testProject, Harness: domain.HarnessCodex,
		WorkspacePath: t.TempDir(), ProviderConversationID: providerConversationID,
	}); err != nil {
		t.Fatalf("restart edit service: %v", err)
	}
	t.Cleanup(func() { _ = svc.Stop(context.Background(), testSession) })
	return svc, provider, driverCalls
}
