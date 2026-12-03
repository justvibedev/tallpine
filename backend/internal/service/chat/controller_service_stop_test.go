package chat_test

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/lifecycle"
	"tallpine.eu/tallpine/backend/internal/ports"
	chatsvc "tallpine.eu/tallpine/backend/internal/service/chat"
	"tallpine.eu/tallpine/backend/internal/storage/sqlite/store"
)

func TestServiceStopRetainsControllerUntilItsEventStreamActuallyEnds(t *testing.T) {
	base := newFakeConversation()
	h := newHarnessWithConversation(t, &stuckConversation{
		fakeConversation: base,
		closeErr:         errors.New("provider close failed"),
	})

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	if err := h.svc.Stop(ctx, testSession); err == nil {
		t.Fatal("Stop error = nil, want provider close failure or deadline")
	}
	if _, err := h.svc.Controller(testSession); err != nil {
		t.Fatalf("controller was forgotten while its stream was still live: %v", err)
	}
	if !h.svc.HasLiveChatController(testSession) {
		t.Fatal("live-controller guard cleared before the provider stream ended")
	}

	base.closeOnce.Do(func() { close(base.events) })
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if _, err := h.svc.Controller(testSession); errors.Is(err, chatsvc.ErrNoController) {
			if h.svc.HasLiveChatController(testSession) {
				t.Fatal("live-controller guard remained set after registry release")
			}
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("controller registry did not release the stopped stream")
}

func TestServiceStopTerminatesPersistentConversation(t *testing.T) {
	t.Parallel()

	provider := &terminatingConversation{fakeConversation: newFakeConversation()}
	h := newHarnessWithConversation(t, provider)
	if err := h.svc.Stop(context.Background(), testSession); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if !provider.terminated.Load() {
		t.Fatal("explicit session stop detached persistent conversation instead of terminating it")
	}
}

func TestServiceStopAllRetainsControllerUntilItsEventStreamActuallyEnds(t *testing.T) {
	base := newFakeConversation()
	h := newHarnessWithConversation(t, &stuckConversation{
		fakeConversation: base,
		closeErr:         errors.New("provider close failed"),
	})

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	h.svc.StopAll(ctx)
	if _, err := h.svc.Controller(testSession); err != nil {
		t.Fatalf("controller was forgotten while its stream was still live: %v", err)
	}
	if !h.svc.HasLiveChatController(testSession) {
		t.Fatal("live-controller guard cleared before the provider stream ended")
	}

	base.closeOnce.Do(func() { close(base.events) })
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if _, err := h.svc.Controller(testSession); errors.Is(err, chatsvc.ErrNoController) {
			if h.svc.HasLiveChatController(testSession) {
				t.Fatal("live-controller guard remained set after registry release")
			}
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("controller registry did not release the stopped stream")
}

func TestServiceStopAllClosesHealthyControllerAfterStuckStreamExhaustsShutdownContext(t *testing.T) {
	st := openStore(t)
	now := time.Date(2026, 9, 14, 15, 0, 0, 0, time.UTC)
	healthyRecord, err := st.CreateSession(context.Background(), domain.SessionRecord{
		ProjectID: testProject, Kind: domain.KindOrchestrator, Harness: domain.HarnessCodex,
		Mode: domain.SessionModeChat, CreatedAt: now, UpdatedAt: now,
	})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	stuckSession := testSession
	healthySession := healthyRecord.ID
	if stuckSession >= healthySession {
		t.Fatalf("stuck session %s must sort before healthy session %s so StopAll hits the stuck stream first", stuckSession, healthySession)
	}

	stuckBase := newFakeConversation()
	stuckBase.providerConversationID = "stuck-thread"
	stuck := &stuckConversation{fakeConversation: stuckBase, closeErr: errors.New("provider close failed")}
	healthy := newFakeConversation()
	healthy.providerConversationID = "healthy-thread"
	var healthyClosed atomic.Bool
	healthy.onClose = func() { healthyClosed.Store(true) }

	var nextID atomic.Int32
	svc := chatsvc.New(chatsvc.Options{
		Store: st, Sessions: st,
		Drivers: fakeRegistry{driver: fakeDriver{
			start: func(cfg ports.ChatStartConfig) (ports.ChatConversation, error) {
				switch cfg.SessionID {
				case stuckSession:
					return stuck, nil
				case healthySession:
					return healthy, nil
				default:
					return nil, fmt.Errorf("unexpected session %s", cfg.SessionID)
				}
			},
		}},
		Log: slog.New(slog.DiscardHandler),
		NewID: func() string {
			return fmt.Sprintf("stopall-close-%d", nextID.Add(1))
		},
	})
	workspace := t.TempDir()
	if _, err := svc.Start(context.Background(), chatsvc.StartConfig{
		SessionID: stuckSession, ProjectID: testProject, Harness: domain.HarnessCodex,
		WorkspacePath: workspace,
	}); err != nil {
		t.Fatalf("Start stuck: %v", err)
	}
	if _, err := svc.Start(context.Background(), chatsvc.StartConfig{
		SessionID: healthySession, ProjectID: testProject, Harness: domain.HarnessCodex,
		WorkspacePath: workspace,
	}); err != nil {
		t.Fatalf("Start healthy: %v", err)
	}
	t.Cleanup(func() {
		stuckBase.closeOnce.Do(func() { close(stuckBase.events) })
		_ = svc.Stop(context.Background(), stuckSession)
		_ = svc.Stop(context.Background(), healthySession)
	})

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	svc.StopAll(ctx)

	if !healthyClosed.Load() {
		t.Fatal("healthy controller was not closed after a stuck stream exhausted the shared shutdown context")
	}

	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		_, err := svc.Controller(healthySession)
		if errors.Is(err, chatsvc.ErrNoController) {
			if svc.HasLiveChatController(healthySession) {
				t.Fatal("healthy live-controller guard remained set after detach")
			}
			if _, stuckErr := svc.Controller(stuckSession); stuckErr != nil {
				t.Fatalf("stuck controller was forgotten while its stream was still live: %v", stuckErr)
			}
			if !svc.HasLiveChatController(stuckSession) {
				t.Fatal("stuck live-controller guard cleared before the provider stream ended")
			}
			stuckBase.closeOnce.Do(func() { close(stuckBase.events) })
			releaseDeadline := time.Now().Add(time.Second)
			for time.Now().Before(releaseDeadline) {
				if _, err := svc.Controller(stuckSession); errors.Is(err, chatsvc.ErrNoController) {
					return
				}
				time.Sleep(5 * time.Millisecond)
			}
			t.Fatal("stuck controller registry did not release the stopped stream")
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("healthy controller remained registered after StopAll initiated detach")
}

func TestServiceStopAllReturnsByDeadlineWhenControllerGateIsHeld(t *testing.T) {
	t.Parallel()

	st := openStore(t)
	now := time.Date(2026, 9, 14, 17, 0, 0, 0, time.UTC)
	healthyRecord, err := st.CreateSession(context.Background(), domain.SessionRecord{
		ProjectID: testProject, Kind: domain.KindOrchestrator, Harness: domain.HarnessCodex,
		Mode: domain.SessionModeChat, CreatedAt: now, UpdatedAt: now,
	})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	heldSession := testSession
	healthySession := healthyRecord.ID
	if heldSession >= healthySession {
		t.Fatalf("held session %s must sort before healthy session %s so StopAll waits on the contended gate first", heldSession, healthySession)
	}

	heldRelease := make(chan struct{})
	held := newFakeConversation()
	held.providerConversationID = "held-thread"
	held.closeStarted = make(chan struct{})
	held.closeEventsRelease = heldRelease
	healthy := newFakeConversation()
	healthy.providerConversationID = "healthy-thread"
	var healthyClosed atomic.Bool
	healthy.onClose = func() { healthyClosed.Store(true) }

	var nextID atomic.Int32
	svc := chatsvc.New(chatsvc.Options{
		Store: st, Sessions: st,
		Drivers: fakeRegistry{driver: fakeDriver{
			start: func(cfg ports.ChatStartConfig) (ports.ChatConversation, error) {
				switch cfg.SessionID {
				case heldSession:
					return held, nil
				case healthySession:
					return healthy, nil
				default:
					return nil, fmt.Errorf("unexpected session %s", cfg.SessionID)
				}
			},
		}},
		Log: slog.New(slog.DiscardHandler),
		NewID: func() string {
			return fmt.Sprintf("stopall-held-%d", nextID.Add(1))
		},
	})
	workspace := t.TempDir()
	if _, err := svc.Start(context.Background(), chatsvc.StartConfig{
		SessionID: heldSession, ProjectID: testProject, Harness: domain.HarnessCodex,
		WorkspacePath: workspace,
	}); err != nil {
		t.Fatalf("Start held: %v", err)
	}
	if _, err := svc.Start(context.Background(), chatsvc.StartConfig{
		SessionID: healthySession, ProjectID: testProject, Harness: domain.HarnessCodex,
		WorkspacePath: workspace,
	}); err != nil {
		t.Fatalf("Start healthy: %v", err)
	}

	var releaseHeld sync.Once
	releaseHeldStream := func() { releaseHeld.Do(func() { close(heldRelease) }) }
	stopDone := make(chan error, 1)
	go func() { stopDone <- svc.Stop(context.Background(), heldSession) }()
	t.Cleanup(func() {
		releaseHeldStream()
		select {
		case <-stopDone:
		case <-time.After(time.Second):
		}
		_ = svc.Stop(context.Background(), healthySession)
	})
	select {
	case <-held.closeStarted:
	case <-time.After(time.Second):
		t.Fatal("Stop did not acquire the held session gate")
	}

	const shutdownTimeout = 40 * time.Millisecond
	ctx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		svc.StopAll(ctx)
	}()
	select {
	case <-done:
	case <-time.After(shutdownTimeout + 200*time.Millisecond):
		t.Fatal("StopAll did not return by the shutdown deadline while a controller gate was held")
	}

	if !healthyClosed.Load() {
		t.Fatal("healthy controller was not closed while another session gate was held")
	}

	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if _, err := svc.Controller(healthySession); errors.Is(err, chatsvc.ErrNoController) {
			if svc.HasLiveChatController(healthySession) {
				t.Fatal("healthy live-controller guard remained set after detach")
			}
			releaseHeldStream()
			select {
			case <-stopDone:
			case <-time.After(time.Second):
				t.Fatal("held Stop did not return after its stream was released")
			}
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("healthy controller remained registered after StopAll initiated detach")
}

func TestServiceStopAllOnlyDetachesPersistentConversation(t *testing.T) {
	t.Parallel()

	provider := &terminatingConversation{fakeConversation: newFakeConversation()}
	h := newHarnessWithConversation(t, provider)
	turn, err := h.ctrl.Send(context.Background(), ports.ChatUserMessage{Text: "keep working"})
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	provider.emit(ports.ChatEvent{
		Kind: ports.ChatEventTurnStarted, ProviderTurnID: turn.ProviderTurnID,
		ProviderConversationID: provider.ProviderConversationID(),
	})
	h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool {
		for _, candidate := range s.Turns {
			if candidate.ID == turn.ID {
				return candidate.State == domain.TurnStateRunning
			}
		}
		return false
	})
	h.svc.StopAll(context.Background())
	if provider.terminated.Load() {
		t.Fatal("daemon-wide shutdown terminated persistent conversation")
	}
	rec, found, err := h.st.GetSession(context.Background(), testSession)
	if err != nil || !found {
		t.Fatalf("GetSession: found=%v err=%v", found, err)
	}
	if rec.Activity.State == domain.ActivityExited {
		t.Fatal("daemon detach projected a false provider exit")
	}
	snapshot, err := h.st.LoadConversationSnapshot(context.Background(), h.ctrl.ConversationID())
	if err != nil {
		t.Fatal(err)
	}
	for _, candidate := range snapshot.Turns {
		if candidate.ID == turn.ID && candidate.State != domain.TurnStateRunning {
			t.Fatalf("in-flight turn settled on daemon detach: %s", candidate.State)
		}
	}
}

func TestServiceLiveReconnectSkipsSettledHistoryBarrier(t *testing.T) {
	t.Parallel()

	st := openStore(t)
	native := &nativeHistoryConversation{fakeConversation: newFakeConversation(), err: ports.ErrChatHistoryUnsettled}
	provider := &liveReconnectedConversation{nativeHistoryConversation: native}
	var prepareCalls atomic.Int32
	svc := chatsvc.New(chatsvc.Options{
		Store: st, Reader: fullSnapshotReader(st), Sessions: st, Drivers: fakeRegistry{driver: fakeDriver{
			conv:  provider,
			probe: func() error { return ports.ErrChatDriverUnavailable },
		}},
		Log: slog.New(slog.DiscardHandler), NewID: func() string { return "live-reconnect-id" },
	})
	if _, err := svc.Start(context.Background(), chatsvc.StartConfig{
		SessionID: testSession, ProjectID: testProject, Harness: domain.HarnessCodex,
		WorkspacePath: t.TempDir(), ProviderConversationID: "thread-1",
		PrepareControllerEnv: func(context.Context, domain.SessionControllerOwner, domain.AgentHarness) (map[string]string, error) {
			prepareCalls.Add(1)
			return map[string]string{"TALLPINE_BROWSER_CAPABILITY": "rotated"}, nil
		},
	}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer svc.StopAll(context.Background())
	if reads := native.historyReads(); reads != 0 {
		t.Fatalf("native history reads = %d, live reconnect must not wait for active turn to settle", reads)
	}
	if got := prepareCalls.Load(); got != 0 {
		t.Fatalf("live reconnect rotated launch-only credentials %d times, want 0", got)
	}
}

func TestServiceLiveReconnectKeepsDurableRunningTurnBusy(t *testing.T) {
	t.Parallel()

	st := openStore(t)
	reader := fullSnapshotReader(st)
	var ids atomic.Int32
	newID := func() string { return fmt.Sprintf("reconnect-%d", ids.Add(1)) }
	firstProvider := &terminatingConversation{fakeConversation: newFakeConversation()}
	first := chatsvc.New(chatsvc.Options{
		Store: st, Reader: reader, Sessions: st,
		Drivers: fakeRegistry{driver: fakeDriver{conv: firstProvider}},
		Log:     slog.New(slog.DiscardHandler), NewID: newID,
	})
	firstController, err := first.Start(context.Background(), chatsvc.StartConfig{
		SessionID: testSession, ProjectID: testProject, Harness: domain.HarnessCodex,
		WorkspacePath: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("first Start: %v", err)
	}
	turn, err := firstController.Send(context.Background(), ports.ChatUserMessage{Text: "keep working"})
	if err != nil {
		t.Fatalf("first Send: %v", err)
	}
	firstProvider.emit(ports.ChatEvent{
		Kind: ports.ChatEventTurnStarted, ProviderTurnID: turn.ProviderTurnID,
		ProviderConversationID: firstProvider.ProviderConversationID(),
	})
	h := &harness{st: st, ctrl: firstController}
	h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool {
		for _, candidate := range s.Turns {
			if candidate.ID == turn.ID {
				return candidate.State == domain.TurnStateRunning
			}
		}
		return false
	})
	first.StopAll(context.Background())

	before, found, err := st.GetSession(context.Background(), testSession)
	if err != nil || !found {
		t.Fatalf("read before restart: found=%v err=%v", found, err)
	}
	before.Activity = domain.Activity{State: domain.ActivityActive, LastActivityAt: time.Unix(100, 0).UTC()}
	before.Metadata.ProviderConversationID = firstProvider.ProviderConversationID()
	if err := st.UpdateSession(context.Background(), before); err != nil {
		t.Fatal(err)
	}
	lcm := lifecycle.New(st, nil)
	secondProvider := &liveReconnectedConversation{nativeHistoryConversation: &nativeHistoryConversation{
		fakeConversation: newFakeConversation(),
	}}
	second := chatsvc.New(chatsvc.Options{
		Store: st, Reader: reader, Sessions: st,
		Drivers: fakeRegistry{driver: fakeDriver{conv: secondProvider}},
		Log:     slog.New(slog.DiscardHandler), NewID: newID,
	})
	t.Cleanup(func() { second.StopAll(context.Background()) })
	secondController, err := second.Start(context.Background(), chatsvc.StartConfig{
		SessionID: testSession, ProjectID: testProject, Harness: domain.HarnessCodex,
		WorkspacePath: t.TempDir(), ProviderConversationID: firstProvider.ProviderConversationID(),
		ControllerReady: func(result chatsvc.StartResult) (chatsvc.ControllerCommit, error) {
			if !result.LiveReconnect {
				t.Fatal("same live provider was reported as a fresh spawn")
			}
			return chatsvc.ControllerCommit{}, lcm.MarkChatReconnected(context.Background(), testSession, domain.SessionMetadata{
				ProviderConversationID: result.ProviderConversationID, ControllerGeneration: result.ControllerGeneration,
			})
		},
	})
	if err != nil {
		t.Fatalf("reconnect Start: %v", err)
	}
	after, _, err := st.GetSession(context.Background(), testSession)
	if err != nil {
		t.Fatal(err)
	}
	if after.Activity != before.Activity || !after.UpdatedAt.Equal(before.UpdatedAt) {
		t.Fatalf("reconnect changed activity/recency: before=%+v after=%+v", before, after)
	}
	if after.Metadata.ControllerGeneration == before.Metadata.ControllerGeneration {
		t.Fatal("generation did not rotate")
	}
	// ACP adapters emit their initialized ready state before live reconnect
	// restores ownership of the durable turn. The queued notification is stale
	// once that ownership has been restored and must not make the controller
	// claim it is ready while the durable turn is still running.
	secondProvider.emit(ports.ChatEvent{
		Kind: ports.ChatEventControllerState, ProviderEventID: "reconnect-ready",
		ControllerState: ports.ChatControllerReady,
	})
	deadline := time.Now().Add(time.Second)
	readyProjected := false
	for time.Now().Before(deadline) {
		events, readErr := st.ProviderEventsSince(context.Background(), secondController.ConversationID(), 0, 10_000)
		if readErr != nil {
			t.Fatal(readErr)
		}
		seen := false
		for _, event := range events {
			if event.ProviderEventID == "reconnect-ready" {
				seen = true
				break
			}
		}
		if seen {
			readyProjected = true
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if !readyProjected {
		t.Fatal("reconnect ready event was not projected")
	}
	if got := secondController.State(); got != ports.ChatControllerBusy {
		t.Fatalf("controller state after reconnect ready event = %q, want busy for durable running turn", got)
	}
	queued, err := secondController.Send(context.Background(), ports.ChatUserMessage{Text: "after restart"})
	if err != nil {
		t.Fatalf("reconnect Send: %v", err)
	}
	if queued.State != domain.TurnStateQueued {
		t.Fatalf("reconnect Send state = %s, want queued behind surviving turn", queued.State)
	}
	if got := secondProvider.sentTexts(); len(got) != 0 {
		t.Fatalf("reconnected provider received concurrent turns: %v", got)
	}
}

func TestStartWaitsForStoppedControllerCleanupBeforeRelaunch(t *testing.T) {
	st := openStore(t)
	first := newFakeConversation()
	second := newFakeConversation()
	driver := &sequenceDriver{conversations: []ports.ChatConversation{first, second}}
	var idMu sync.Mutex
	nextID := 0
	svc := chatsvc.New(chatsvc.Options{
		Store: st, Sessions: st,
		Drivers: fakeRegistry{driver: driver},
		Log:     slog.New(slog.DiscardHandler),
		NewID: func() string {
			idMu.Lock()
			defer idMu.Unlock()
			nextID++
			return fmt.Sprintf("relaunch-id-%d", nextID)
		},
	})
	t.Cleanup(func() { _ = svc.Stop(context.Background(), testSession) })

	firstController, err := svc.Start(context.Background(), chatsvc.StartConfig{
		SessionID: testSession, ProjectID: testProject, Harness: domain.HarnessCodex,
		WorkspacePath: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("first Start: %v", err)
	}
	first.emit(ports.ChatEvent{
		Kind:            ports.ChatEventControllerState,
		ControllerState: ports.ChatControllerStopped,
	})
	deadline := time.Now().Add(time.Second)
	for firstController.State() != ports.ChatControllerStopped && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if got := firstController.State(); got != ports.ChatControllerStopped {
		t.Fatalf("first controller state = %q, want stopped", got)
	}
	if svc.HasLiveChatController(testSession) {
		t.Fatal("stopped controller reported live")
	}

	replacementWorkspace := t.TempDir()
	waitCtx, cancel := context.WithTimeout(context.Background(), 25*time.Millisecond)
	defer cancel()
	controller, err := svc.Start(waitCtx, chatsvc.StartConfig{
		SessionID: testSession, ProjectID: testProject, Harness: domain.HarnessCodex,
		WorkspacePath: replacementWorkspace, ProviderConversationID: "thread-1",
	})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Start while stopped controller was cleaning up = controller=%p err=%v, want deadline", controller, err)
	}

	if err := first.Close(); err != nil {
		t.Fatalf("close first conversation: %v", err)
	}
	firstController.Wait()
	replacement, err := svc.Start(context.Background(), chatsvc.StartConfig{
		SessionID: testSession, ProjectID: testProject, Harness: domain.HarnessCodex,
		WorkspacePath: replacementWorkspace, ProviderConversationID: "thread-1",
	})
	if err != nil {
		t.Fatalf("relaunch: %v", err)
	}
	if replacement == firstController {
		t.Fatal("relaunch returned the stopped controller")
	}
}

func TestConcurrentReconcileAndResumeShareOneCredentialedControllerLaunch(t *testing.T) {
	t.Parallel()

	st := openStore(t)
	conversation := newFakeConversation()
	providerStarted := make(chan struct{})
	releaseProvider := make(chan struct{})
	var providerOnce sync.Once
	var providerStarts atomic.Int32
	var launchedEnv map[string]string
	driver := fakeDriver{conv: conversation}
	driver.start = func(cfg ports.ChatStartConfig) (ports.ChatConversation, error) {
		providerStarts.Add(1)
		launchedEnv = maps.Clone(cfg.Env)
		providerOnce.Do(func() { close(providerStarted) })
		<-releaseProvider
		return conversation, nil
	}

	var prepared atomic.Int32
	var ids atomic.Int32
	prepare := func(context.Context, domain.SessionControllerOwner, domain.AgentHarness) (map[string]string, error) {
		call := prepared.Add(1)
		return map[string]string{"TALLPINE_BROWSER_CAPABILITY": fmt.Sprintf("token-%d", call)}, nil
	}
	svc := chatsvc.New(chatsvc.Options{
		Store: st, Sessions: st, Drivers: fakeRegistry{driver: driver},
		Log: slog.New(slog.DiscardHandler), NewID: func() string { return fmt.Sprintf("gate-id-%d", ids.Add(1)) },
	})
	t.Cleanup(func() { _ = svc.Stop(context.Background(), testSession) })
	cfg := chatsvc.StartConfig{
		SessionID: testSession, ProjectID: testProject, Harness: domain.HarnessCodex,
		WorkspacePath: t.TempDir(), Env: map[string]string{"TALLPINE_BROWSER_CAPABILITY": "stale"},
		PrepareControllerEnv: prepare,
	}
	type startResult struct {
		controller *chatsvc.Controller
		err        error
	}
	results := make(chan startResult, 2)
	go func() {
		controller, err := svc.Start(context.Background(), cfg)
		results <- startResult{controller, err}
	}()
	<-providerStarted
	secondEntered := make(chan struct{})
	go func() {
		close(secondEntered)
		controller, err := svc.Start(context.Background(), cfg)
		results <- startResult{controller, err}
	}()
	<-secondEntered
	select {
	case result := <-results:
		t.Fatalf("a concurrent Start escaped the controller gate: controller=%p err=%v", result.controller, result.err)
	case <-time.After(25 * time.Millisecond):
	}
	if got := prepared.Load(); got != 1 {
		t.Fatalf("credential preparations while first launch is blocked = %d, want 1", got)
	}
	close(releaseProvider)
	first := <-results
	second := <-results
	if first.err != nil || second.err != nil || first.controller != second.controller {
		t.Fatalf("concurrent Starts = (%p, %v), (%p, %v), want the same live controller",
			first.controller, first.err, second.controller, second.err)
	}
	if got := providerStarts.Load(); got != 1 {
		t.Fatalf("provider starts = %d, want 1", got)
	}
	if got := launchedEnv["TALLPINE_BROWSER_CAPABILITY"]; got != "token-1" {
		t.Fatalf("provider capability = %q, want token-1", got)
	}
}
