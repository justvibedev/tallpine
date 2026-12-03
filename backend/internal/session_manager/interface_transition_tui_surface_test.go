package sessionmanager

import (
	"context"
	"errors"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
)

func TestInterfaceTransitionTUIToChatFallsBackWhenStyledOutputIsUnavailable(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		agent        ports.Agent
		activityAt   func(time.Time) time.Time
		wantCaptures bool
	}{
		{
			name:       "causally fresh durable idle",
			agent:      transitionSurfaceAgent{},
			activityAt: func(inputAt time.Time) time.Time { return inputAt },
		},
		{
			name:         "stale idle verified by legacy detector",
			agent:        transitionSurfaceDetectorAgent{},
			activityAt:   func(inputAt time.Time) time.Time { return inputAt.Add(-time.Minute) },
			wantCaptures: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			manager, store, runtime, _, _ := newTransitionManager(t, domain.SessionModeTUI)
			useFastInterfaceTransitionTimings(manager)
			manager.agents = singleAgent{agent: tt.agent}
			manager.runtime = &unstyledTransitionRuntime{runtime: runtime}
			runtime.aliveByHandle = map[string]bool{"runtime-1": true}
			runtime.outputs = []string{idleTerminalOutput}
			inputAt := time.Now()
			rec := store.sessions["session-1"]
			rec.Activity = domain.Activity{State: domain.ActivityIdle, LastActivityAt: tt.activityAt(inputAt)}
			store.sessions["session-1"] = rec
			manager.SetTerminalInputGate(&transitionInputGate{
				acquired: make(chan string, 1), released: make(chan string, 1), lastInputAt: inputAt,
			})

			transition, err := manager.StartInterfaceTransition(context.Background(), "session-1", domain.SessionModeChat, domain.SessionInterfaceTransitionDrain, domain.SessionInterfaceTransitionHistoryStrict)

			if err != nil {
				t.Fatal(err)
			}
			settled := awaitTransition(t, store, transition.ID)
			if settled.Phase != domain.SessionInterfaceTransitionCompleted {
				t.Fatalf("transition = %+v, want completed fallback drain", settled)
			}
			if tt.wantCaptures && runtime.outputCalls == 0 {
				t.Fatal("legacy terminal detector was not consulted")
			}
			if !tt.wantCaptures && runtime.outputCalls != 0 {
				t.Fatalf("plain terminal captures = %d, want fresh durable idle to avoid capture", runtime.outputCalls)
			}
		})
	}
}

func TestInterfaceTransitionTUIToChatFallsBackForARecoveredHostWithoutStyledOutput(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		agent        ports.Agent
		activityAt   func(time.Time) time.Time
		wantCaptures bool
	}{
		{
			name:       "causally fresh durable idle",
			agent:      transitionSurfaceAgent{},
			activityAt: func(inputAt time.Time) time.Time { return inputAt },
		},
		{
			name:         "stale idle verified by legacy detector",
			agent:        transitionSurfaceDetectorAgent{},
			activityAt:   func(inputAt time.Time) time.Time { return inputAt.Add(-time.Minute) },
			wantCaptures: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			manager, store, runtime, _, _ := newTransitionManager(t, domain.SessionModeTUI)
			useFastInterfaceTransitionTimings(manager)
			manager.agents = singleAgent{agent: tt.agent}
			runtime.aliveByHandle = map[string]bool{"runtime-1": true}
			runtime.outputs = []string{idleTerminalOutput}
			runtime.styledOutputErr = ports.ErrStyledTerminalOutputUnavailable
			inputAt := time.Now()
			rec := store.sessions["session-1"]
			rec.Activity = domain.Activity{State: domain.ActivityIdle, LastActivityAt: tt.activityAt(inputAt)}
			store.sessions["session-1"] = rec
			manager.SetTerminalInputGate(&transitionInputGate{
				acquired: make(chan string, 1), released: make(chan string, 1), lastInputAt: inputAt,
			})

			transition, err := manager.StartInterfaceTransition(context.Background(), "session-1", domain.SessionModeChat, domain.SessionInterfaceTransitionDrain, domain.SessionInterfaceTransitionHistoryStrict)

			if err != nil {
				t.Fatal(err)
			}
			settled := awaitTransition(t, store, transition.ID)
			if settled.Phase != domain.SessionInterfaceTransitionCompleted {
				t.Fatalf("transition = %+v, want completed per-handle fallback drain", settled)
			}
			if runtime.styledOutputCalls != 1 {
				t.Fatalf("styled output probes = %d, want one capability probe", runtime.styledOutputCalls)
			}
			if tt.wantCaptures && runtime.outputCalls == 0 {
				t.Fatal("legacy terminal detector was not consulted")
			}
			if !tt.wantCaptures && runtime.outputCalls != 0 {
				t.Fatalf("plain terminal captures = %d, want fresh durable idle to avoid capture", runtime.outputCalls)
			}
		})
	}
}

func TestInterfaceTransitionTUIToChatUnstyledFallbackSwitchesPastAnIdleDraft(t *testing.T) {
	t.Parallel()

	manager, store, runtime, _, _ := newTransitionManager(t, domain.SessionModeTUI)
	useFastInterfaceTransitionTimings(manager)
	manager.agents = singleAgent{agent: transitionSurfaceDetectorAgent{}}
	manager.runtime = &unstyledTransitionRuntime{runtime: runtime}
	runtime.aliveByHandle = map[string]bool{"runtime-1": true}
	runtime.outputs = []string{draftTerminalOutput}
	inputAt := time.Now()
	rec := store.sessions["session-1"]
	rec.Activity = domain.Activity{State: domain.ActivityIdle, LastActivityAt: inputAt.Add(-time.Minute)}
	store.sessions["session-1"] = rec
	manager.SetTerminalInputGate(&transitionInputGate{
		acquired: make(chan string, 1), released: make(chan string, 1), lastInputAt: inputAt,
	})

	transition, err := manager.StartInterfaceTransition(context.Background(), "session-1", domain.SessionModeChat, domain.SessionInterfaceTransitionDrain, domain.SessionInterfaceTransitionHistoryStrict)

	if err != nil {
		t.Fatal(err)
	}
	settled := awaitTransition(t, store, transition.ID)
	if settled.Phase != domain.SessionInterfaceTransitionCompleted {
		t.Fatalf("transition = %+v, want completed despite an idle draft", settled)
	}
}

func TestInterfaceTransitionTUIToChatTreatsCurrentSurfaceActivityAsBusy(t *testing.T) {
	t.Parallel()

	manager, store, runtime, _, _ := newTransitionManager(t, domain.SessionModeTUI)
	useFastInterfaceTransitionTimings(manager)
	manager.agents = singleAgent{agent: transitionSurfaceAgent{}}
	now := time.Now()
	rec := store.sessions["session-1"]
	rec.Activity = domain.Activity{State: domain.ActivityIdle, LastActivityAt: now.Add(-time.Minute)}
	store.sessions["session-1"] = rec
	runtime.aliveByHandle = map[string]bool{"runtime-1": true}
	runtime.outputs = []string{activeTerminalOutput}

	transition, err := manager.StartInterfaceTransition(context.Background(), "session-1", domain.SessionModeChat, domain.SessionInterfaceTransitionDrain, domain.SessionInterfaceTransitionHistoryStrict)

	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(2 * manager.interfaceTransition.staleIdleLimit)
	current, _, err := store.GetSessionInterfaceTransition(context.Background(), transition.ID)
	if err != nil {
		t.Fatal(err)
	}
	if current.Phase != domain.SessionInterfaceTransitionDraining {
		t.Fatalf("phase = %s, want draining while current terminal surface is active", current.Phase)
	}
	if err := manager.CancelInterfaceTransition(context.Background(), "session-1"); err != nil {
		t.Fatal(err)
	}
	if runtime.destroyed != 0 {
		t.Fatalf("source runtime destroyed %d times while surface was active", runtime.destroyed)
	}
}

func TestInterfaceTransitionTUIToChatAcceptsConfirmedRuntimeExitDuringStaleIdle(t *testing.T) {
	t.Parallel()

	manager, store, runtime, _, _ := newTransitionManager(t, domain.SessionModeTUI)
	useFastInterfaceTransitionTimings(manager)
	now := time.Now()
	rec := store.sessions["session-1"]
	rec.Activity = domain.Activity{State: domain.ActivityIdle, LastActivityAt: now.Add(-time.Minute)}
	store.sessions["session-1"] = rec
	runtime.aliveByHandle = map[string]bool{"runtime-1": false}
	manager.SetTerminalInputGate(&transitionInputGate{
		acquired:    make(chan string, 1),
		released:    make(chan string, 1),
		lastInputAt: now,
	})

	transition, err := manager.StartInterfaceTransition(context.Background(), "session-1", domain.SessionModeChat, domain.SessionInterfaceTransitionDrain, domain.SessionInterfaceTransitionHistoryStrict)

	if err != nil {
		t.Fatal(err)
	}
	settled := awaitTransition(t, store, transition.ID)
	if settled.Phase != domain.SessionInterfaceTransitionCompleted {
		t.Fatalf("transition = %+v, want confirmed runtime exit to complete the handoff", settled)
	}
	if runtime.outputCalls != 0 {
		t.Fatalf("terminal output calls = %d, want confirmed exit before the proof window", runtime.outputCalls)
	}
}

func TestInterfaceTransitionTUIToChatDoesNotTimeOutActiveWork(t *testing.T) {
	t.Parallel()

	manager, store, runtime, _, _ := newTransitionManager(t, domain.SessionModeTUI)
	useFastInterfaceTransitionTimings(manager)
	manager.agents = singleAgent{agent: transitionSurfaceAgent{}}
	rec := store.sessions["session-1"]
	rec.Activity = domain.Activity{State: domain.ActivityActive, LastActivityAt: time.Now().Add(-time.Hour)}
	store.sessions["session-1"] = rec
	runtime.aliveByHandle = map[string]bool{"runtime-1": true}
	runtime.outputs = []string{idleTerminalOutput}
	gate := &transitionInputGate{
		acquired:    make(chan string, 1),
		released:    make(chan string, 1),
		lastInputAt: time.Now(),
	}
	manager.SetTerminalInputGate(gate)

	transition, err := manager.StartInterfaceTransition(context.Background(), "session-1", domain.SessionModeChat, domain.SessionInterfaceTransitionDrain, domain.SessionInterfaceTransitionHistoryStrict)

	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		current, _, readErr := store.GetSessionInterfaceTransition(context.Background(), transition.ID)
		if readErr != nil {
			t.Fatal(readErr)
		}
		if current.Phase == domain.SessionInterfaceTransitionDraining {
			break
		}
		time.Sleep(time.Millisecond)
	}
	time.Sleep(2 * manager.interfaceTransition.staleIdleLimit)
	current, _, err := store.GetSessionInterfaceTransition(context.Background(), transition.ID)
	if err != nil {
		t.Fatal(err)
	}
	if current.Phase != domain.SessionInterfaceTransitionDraining {
		t.Fatalf("phase = %s, want draining while source is active", current.Phase)
	}
	if err := manager.CancelInterfaceTransition(context.Background(), "session-1"); err != nil {
		t.Fatal(err)
	}
	if runtime.destroyed != 0 {
		t.Fatalf("source runtime destroyed %d times while cancelling active drain", runtime.destroyed)
	}
	select {
	case <-gate.released:
	case <-time.After(time.Second):
		t.Fatal("terminal input gate remained closed after cancellation")
	}
}

func TestInterfaceTransitionTUIToChatReportsDurablePendingDecisionWithoutSurfaceProof(t *testing.T) {
	t.Parallel()

	for _, state := range []domain.ActivityState{domain.ActivityWaitingInput, domain.ActivityBlocked} {
		t.Run(string(state), func(t *testing.T) {
			manager, store, runtime, _, _ := newTransitionManager(t, domain.SessionModeTUI)
			useFastInterfaceTransitionTimings(manager)
			rec := store.sessions["session-1"]
			rec.Activity = domain.Activity{State: state, LastActivityAt: time.Now()}
			store.sessions["session-1"] = rec
			runtime.aliveByHandle = map[string]bool{"runtime-1": true}

			ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
			defer cancel()
			err := manager.prepareSourceHandoff(
				ctx, rec, domain.SessionInterfaceTransitionDrain, time.Time{},
			)
			if !errors.Is(err, errDrainDecisionPending) {
				t.Fatalf("prepare source with durable %s = %v, want errDrainDecisionPending", state, err)
			}
		})
	}
}
