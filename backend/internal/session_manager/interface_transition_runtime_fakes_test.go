package sessionmanager

import (
	"context"
	"fmt"
	"sync"
	"time"

	_ "modernc.org/sqlite"

	"tallpine.eu/tallpine/backend/internal/ports"
)

type transitionRuntime struct {
	*fakeRuntime
	log                        *[]string
	stopErrors                 []error
	runtimeOccupied            bool
	outputForCall              func(int) string
	outputCallTimes            []time.Time
	styledOutputCalls          int
	styledOutputErr            error
	blockAliveUntilContextDone bool
	onCreate                   func() // runs as a target terminal starts
}

// unstyledTransitionRuntime models a legacy runtime that cannot return a
// current rendered screen with SGR styling. Embedding would promote the optional
// styled capability, so delegate the required Runtime methods only.
type unstyledTransitionRuntime struct{ runtime *transitionRuntime }

func (r *unstyledTransitionRuntime) Create(ctx context.Context, cfg ports.RuntimeConfig) (ports.RuntimeHandle, error) {
	return r.runtime.Create(ctx, cfg)
}

func (r *unstyledTransitionRuntime) Destroy(ctx context.Context, handle ports.RuntimeHandle) error {
	return r.runtime.Destroy(ctx, handle)
}

func (r *unstyledTransitionRuntime) GetOutput(ctx context.Context, handle ports.RuntimeHandle, lines int) (string, error) {
	return r.runtime.GetOutput(ctx, handle, lines)
}

func (r *unstyledTransitionRuntime) IsAlive(ctx context.Context, handle ports.RuntimeHandle) (bool, error) {
	return r.runtime.IsAlive(ctx, handle)
}

func (r *unstyledTransitionRuntime) ProbeFencedRuntime(ctx context.Context, ref ports.FencedRuntimeRef) ports.FencedProbeResult {
	return r.runtime.ProbeFencedRuntime(ctx, ref)
}

func (r *transitionRuntime) Interrupt(_ context.Context, handle ports.RuntimeHandle) error {
	*r.log = append(*r.log, "interrupt:tui:"+handle.ID)
	return nil
}

func (r *transitionRuntime) IsAlive(ctx context.Context, handle ports.RuntimeHandle) (bool, error) {
	if r.blockAliveUntilContextDone {
		<-ctx.Done()
		return false, ctx.Err()
	}
	return r.fakeRuntime.IsAlive(ctx, handle)
}

func (r *transitionRuntime) Destroy(ctx context.Context, handle ports.RuntimeHandle) error {
	*r.log = append(*r.log, "stop:tui:"+handle.ID)
	if len(r.stopErrors) > 0 {
		err := r.stopErrors[0]
		r.stopErrors = r.stopErrors[1:]
		if err != nil {
			return err
		}
	}
	err := r.fakeRuntime.Destroy(ctx, handle)
	if err == nil {
		r.runtimeOccupied = false
	}
	return err
}

func (r *transitionRuntime) Create(ctx context.Context, cfg ports.RuntimeConfig) (ports.RuntimeHandle, error) {
	*r.log = append(*r.log, "start:tui")
	if r.onCreate != nil {
		r.onCreate()
	}
	if r.runtimeOccupied {
		return ports.RuntimeHandle{}, fmt.Errorf("session %q already exists", cfg.SessionID)
	}
	handle, err := r.fakeRuntime.Create(ctx, cfg)
	if err == nil {
		r.runtimeOccupied = true
	}
	return handle, err
}

func (r *transitionRuntime) GetOutput(ctx context.Context, handle ports.RuntimeHandle, lines int) (string, error) {
	r.outputCallTimes = append(r.outputCallTimes, time.Now())
	if r.outputForCall == nil {
		return r.fakeRuntime.GetOutput(ctx, handle, lines)
	}
	r.outputCalls++
	return r.outputForCall(r.outputCalls), nil
}

func (r *transitionRuntime) GetStyledOutput(ctx context.Context, handle ports.RuntimeHandle, lines int) (string, error) {
	r.outputCallTimes = append(r.outputCallTimes, time.Now())
	r.styledOutputCalls++
	if r.styledOutputErr != nil {
		return "", r.styledOutputErr
	}
	if r.outputForCall == nil {
		return r.fakeRuntime.GetOutput(ctx, handle, lines)
	}
	r.outputCalls++
	return r.outputForCall(r.outputCalls), nil
}

type transitionInputGate struct {
	acquired    chan string
	released    chan string
	lastInputAt time.Time
}

func (g *transitionInputGate) BeginInputDrain(terminalID string) (time.Time, func()) {
	g.acquired <- terminalID
	var once sync.Once
	return g.lastInputAt, func() { once.Do(func() { g.released <- terminalID }) }
}

type blockingTransitionInputGate struct {
	acquired chan string
	release  chan struct{}
}

func (g *blockingTransitionInputGate) BeginInputDrain(terminalID string) (time.Time, func()) {
	g.acquired <- terminalID
	<-g.release
	return time.Time{}, func() {}
}
