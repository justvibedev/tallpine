package sessionmanager

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
)

func TestInterfaceTransitionTUIToChatDrainsAVisibleIdleComposerAfterNonSubmittingInput(t *testing.T) {
	t.Parallel()

	manager, store, runtime, _, _ := newTransitionManager(t, domain.SessionModeTUI)
	useFastInterfaceTransitionTimings(manager)
	manager.agents = singleAgent{agent: transitionSurfaceAgent{}}
	now := time.Now()
	rec := store.sessions["session-1"]
	rec.Activity = domain.Activity{State: domain.ActivityIdle, LastActivityAt: now.Add(-time.Minute)}
	store.sessions["session-1"] = rec
	runtime.aliveByHandle = map[string]bool{"runtime-1": true}
	runtime.outputs = []string{idleTerminalOutput}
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
		t.Fatalf("phase = %s, error = %s", settled.Phase, settled.ErrorDetail)
	}
	if runtime.outputCalls < interfaceTransitionSurfaceIdleSamples {
		t.Fatalf("terminal output calls = %d, want at least %d consecutive idle samples",
			runtime.outputCalls, interfaceTransitionSurfaceIdleSamples)
	}
	if firstCapture := runtime.outputCallTimes[0]; firstCapture.Before(now.Add(manager.interfaceTransition.idleSettle)) {
		t.Fatalf("first terminal capture at %s, before input settled at %s",
			firstCapture, now.Add(manager.interfaceTransition.idleSettle))
	}
}

func TestInterfaceTransitionTUIToChatSwitchesPastAVisibleDraft(t *testing.T) {
	t.Parallel()

	manager, store, runtime, _, _ := newTransitionManager(t, domain.SessionModeTUI)
	useFastInterfaceTransitionTimings(manager)
	manager.agents = singleAgent{agent: transitionSurfaceAgent{}}
	now := time.Now()
	rec := store.sessions["session-1"]
	rec.Activity = domain.Activity{State: domain.ActivityIdle, LastActivityAt: now}
	store.sessions["session-1"] = rec
	runtime.aliveByHandle = map[string]bool{"runtime-1": true}
	runtime.outputs = []string{draftTerminalOutput}
	gate := &transitionInputGate{
		acquired:    make(chan string, 1),
		released:    make(chan string, 1),
		lastInputAt: now,
	}
	manager.SetTerminalInputGate(gate)

	transition, err := manager.StartInterfaceTransition(context.Background(), "session-1", domain.SessionModeChat, domain.SessionInterfaceTransitionDrain, domain.SessionInterfaceTransitionHistoryStrict)

	if err != nil {
		t.Fatal(err)
	}
	settled := awaitTransition(t, store, transition.ID)
	if settled.Phase != domain.SessionInterfaceTransitionCompleted {
		t.Fatalf("transition = %+v, want completed despite a visible draft", settled)
	}
	if runtime.destroyed != 1 {
		t.Fatalf("source runtime destroyed %d times, want 1", runtime.destroyed)
	}
}

func TestInterfaceTransitionTUIToChatReportsAPendingDecisionBeforeComposerDraft(t *testing.T) {
	t.Parallel()

	manager, store, runtime, _, log := newTransitionManager(t, domain.SessionModeTUI)
	useFastInterfaceTransitionTimings(manager)
	manager.agents = singleAgent{agent: transitionSurfaceAgent{}}
	now := time.Now()
	rec := store.sessions["session-1"]
	rec.Activity = domain.Activity{State: domain.ActivityIdle, LastActivityAt: now}
	store.sessions["session-1"] = rec
	runtime.aliveByHandle = map[string]bool{"runtime-1": true}
	runtime.outputs = []string{decisionTerminalOutput}
	gate := &transitionInputGate{
		acquired: make(chan string, 2),
		released: make(chan string, 2),
	}
	manager.SetTerminalInputGate(gate)

	transition, err := manager.StartInterfaceTransition(context.Background(), "session-1", domain.SessionModeChat, domain.SessionInterfaceTransitionDrain, domain.SessionInterfaceTransitionHistoryStrict)

	if err != nil {
		t.Fatal(err)
	}
	settled := awaitTransition(t, store, transition.ID)
	if settled.Phase != domain.SessionInterfaceTransitionFailed || settled.ErrorCode != "DRAIN_DECISION_PENDING" {
		t.Fatalf("transition = %+v, want failed DRAIN_DECISION_PENDING", settled)
	}
	if !strings.Contains(settled.ErrorDetail, "decision") || !strings.Contains(settled.ErrorDetail, "Terminal") {
		t.Fatalf("error detail = %q, want guidance to answer the decision in Terminal", settled.ErrorDetail)
	}
	if runtime.destroyed != 0 {
		t.Fatalf("source runtime destroyed %d times with a pending decision", runtime.destroyed)
	}
	select {
	case <-gate.released:
	case <-time.After(time.Second):
		t.Fatal("terminal input gate remained closed after decision detection")
	}

	recovery, err := manager.StartInterfaceTransition(context.Background(), "session-1", domain.SessionModeChat, domain.SessionInterfaceTransitionInterrupt, domain.SessionInterfaceTransitionHistoryStrict)

	if err != nil {
		t.Fatalf("start decision cancellation: %v", err)
	}
	completed := awaitTransition(t, store, recovery.ID)
	if completed.Phase != domain.SessionInterfaceTransitionCompleted {
		t.Fatalf("decision cancellation = %+v, want completed", completed)
	}
	if !strings.Contains(fmt.Sprint(*log), "interrupt:tui:runtime-1") {
		t.Fatalf("controller log = %v, explicit decision cancellation did not interrupt the provider", *log)
	}
}

func TestInterfaceTransitionTUIToChatUsesANewerIdleFactWithoutReadingTerminalOutput(t *testing.T) {
	t.Parallel()

	manager, store, runtime, _, _ := newTransitionManager(t, domain.SessionModeTUI)
	useFastInterfaceTransitionTimings(manager)
	manager.agents = singleAgent{agent: transitionDetectorAgent{}}
	now := time.Now()
	rec := store.sessions["session-1"]
	rec.Activity = domain.Activity{State: domain.ActivityIdle, LastActivityAt: now}
	store.sessions["session-1"] = rec
	runtime.aliveByHandle = map[string]bool{"runtime-1": true}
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
		t.Fatalf("phase = %s, error = %s", settled.Phase, settled.ErrorDetail)
	}
	if runtime.outputCalls != 0 {
		t.Fatalf("terminal output calls = %d, want timestamp proof to avoid capture", runtime.outputCalls)
	}
}

func TestInterfaceTransitionTUIToChatFailsClosedWhenStaleIdleCannotBeVerified(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name                       string
		agent                      ports.Agent
		outputs                    []string
		outputForCall              func(int) string
		blockAliveUntilContextDone bool
		wantCaptures               bool
	}{
		{name: "detector unavailable", agent: transitionAgent{}},
		{name: "detector ambiguous", agent: transitionDetectorAgent{}, outputs: []string{ambiguousTerminalOutput}, wantCaptures: true},
		{name: "surface inspector ambiguous", agent: transitionSurfaceAgent{}, outputs: []string{ambiguousTerminalOutput}, wantCaptures: true},
		{
			name:  "idle and ambiguous captures keep alternating",
			agent: transitionDetectorAgent{},
			outputForCall: func(call int) string {
				if call%2 == 1 {
					return idleTerminalOutput
				}
				return ambiguousTerminalOutput
			},
			wantCaptures: true,
		},
		{
			name:                       "liveness probe reaches proof deadline",
			agent:                      transitionDetectorAgent{},
			outputs:                    []string{ambiguousTerminalOutput},
			blockAliveUntilContextDone: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			manager, store, runtime, _, _ := newTransitionManager(t, domain.SessionModeTUI)
			useFastInterfaceTransitionTimings(manager)
			manager.agents = singleAgent{agent: tt.agent}
			now := time.Now()
			rec := store.sessions["session-1"]
			rec.Activity = domain.Activity{State: domain.ActivityIdle, LastActivityAt: now.Add(-time.Minute)}
			store.sessions["session-1"] = rec
			runtime.aliveByHandle = map[string]bool{"runtime-1": true}
			runtime.outputs = tt.outputs
			runtime.outputForCall = tt.outputForCall
			runtime.blockAliveUntilContextDone = tt.blockAliveUntilContextDone
			gate := &transitionInputGate{
				acquired:    make(chan string, 1),
				released:    make(chan string, 1),
				lastInputAt: now,
			}
			manager.SetTerminalInputGate(gate)

			transition, err := manager.StartInterfaceTransition(context.Background(), "session-1", domain.SessionModeChat, domain.SessionInterfaceTransitionDrain, domain.SessionInterfaceTransitionHistoryStrict)

			if err != nil {
				t.Fatal(err)
			}
			settled := awaitTransition(t, store, transition.ID)
			if settled.Phase != domain.SessionInterfaceTransitionFailed || settled.ErrorCode != "DRAIN_QUIESCENCE_UNVERIFIED" {
				t.Fatalf("transition = %+v, want failed DRAIN_QUIESCENCE_UNVERIFIED", settled)
			}
			if !strings.Contains(settled.ErrorDetail, "source interface was left untouched") ||
				strings.Contains(settled.ErrorDetail, "session:") {
				t.Fatalf("error detail = %q, want actionable user-facing source-preservation text", settled.ErrorDetail)
			}
			if runtime.destroyed != 0 {
				t.Fatalf("source runtime destroyed %d times after unverified drain", runtime.destroyed)
			}
			if tt.wantCaptures && runtime.outputCalls == 0 {
				t.Fatal("terminal detector was not consulted")
			}
			select {
			case <-gate.released:
			case <-time.After(time.Second):
				t.Fatal("terminal input gate remained closed after drain failure")
			}
		})
	}
}

func TestInterfaceTransitionGatesTUIInputBeforePreflightAndReleasesIt(t *testing.T) {
	t.Parallel()

	manager, store, _, chat, _ := newTransitionManager(t, domain.SessionModeTUI)
	gate := &transitionInputGate{acquired: make(chan string, 1), released: make(chan string, 1)}
	manager.SetTerminalInputGate(gate)
	chat.preflightStarted = make(chan struct{}, 1)
	chat.preflightRelease = make(chan struct{})

	transition, err := manager.StartInterfaceTransition(context.Background(), "session-1", domain.SessionModeChat, domain.SessionInterfaceTransitionDrain, domain.SessionInterfaceTransitionHistoryStrict)

	if err != nil {
		t.Fatal(err)
	}
	select {
	case terminalID := <-gate.acquired:
		if terminalID != "runtime-1" {
			t.Fatalf("gated terminal = %q, want runtime-1", terminalID)
		}
	case <-time.After(time.Second):
		t.Fatal("terminal input was not gated")
	}
	select {
	case <-chat.preflightStarted:
	case <-time.After(time.Second):
		t.Fatal("preflight did not start")
	}
	select {
	case <-gate.released:
		t.Fatal("terminal input gate released while transition was still preflighting")
	default:
	}

	close(chat.preflightRelease)
	settled := awaitTransition(t, store, transition.ID)
	if settled.Phase != domain.SessionInterfaceTransitionCompleted {
		t.Fatalf("phase = %s, error = %s", settled.Phase, settled.ErrorDetail)
	}
	select {
	case terminalID := <-gate.released:
		if terminalID != "runtime-1" {
			t.Fatalf("released terminal = %q, want runtime-1", terminalID)
		}
	case <-time.After(time.Second):
		t.Fatal("terminal input gate was not released after transition")
	}
}

func TestInterfaceTransitionReleasesTUIInputAfterPreflightFailure(t *testing.T) {
	t.Parallel()

	manager, store, _, chat, _ := newTransitionManager(t, domain.SessionModeTUI)
	gate := &transitionInputGate{acquired: make(chan string, 1), released: make(chan string, 1)}
	manager.SetTerminalInputGate(gate)
	chat.preflightErr = errors.New("provider unavailable")

	transition, err := manager.StartInterfaceTransition(context.Background(), "session-1", domain.SessionModeChat, domain.SessionInterfaceTransitionDrain, domain.SessionInterfaceTransitionHistoryStrict)

	if err != nil {
		t.Fatal(err)
	}
	settled := awaitTransition(t, store, transition.ID)
	if settled.Phase != domain.SessionInterfaceTransitionFailed {
		t.Fatalf("phase = %s, want failed", settled.Phase)
	}
	select {
	case terminalID := <-gate.released:
		if terminalID != "runtime-1" {
			t.Fatalf("released terminal = %q, want runtime-1", terminalID)
		}
	case <-time.After(time.Second):
		t.Fatal("terminal input gate remained closed after preflight failure")
	}
}
