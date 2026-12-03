package sessionmanager

import (
	"context"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
)

type fakeRuntime struct {
	createErr          error
	createErrSequence  []error
	createIDs          []string
	destroyErr         error
	destroyErrSequence []error
	onDestroy          func(call int, handle ports.RuntimeHandle)
	created, destroyed int
	lastCfg            ports.RuntimeConfig
	outputs            []string
	outputCalls        int
	outputErr          error
	interruptErr       error
	interrupts         []string
	onInterrupt        func(ports.RuntimeHandle)
	// aliveByHandle maps a RuntimeHandle.ID to its liveness; missing = false.
	aliveByHandle           map[string]bool
	aliveErr                error
	supervisedErr           error
	supervisedAliveOverride *bool
	supervisedSequence      []bool
	// exitedLaunches marks launches whose managed agent child is gone even
	// though the pane (aliveByHandle) survives, as the strict probe reports it.
	exitedLaunches map[string]bool
	destroyedIDs   []string
	fencedResult   ports.FencedProbeResult
	fencedRefs     []ports.FencedRuntimeRef
}

func (r *fakeRuntime) Interrupt(_ context.Context, handle ports.RuntimeHandle) error {
	r.interrupts = append(r.interrupts, handle.ID)
	if r.onInterrupt != nil {
		r.onInterrupt(handle)
	}
	return r.interruptErr
}

type fakeRestartRuntime struct {
	*fakeRuntime
	restarted     int
	restartHandle ports.RuntimeHandle
	restartErr    error
	onRestart     func()
}

func (r *fakeRestartRuntime) Restart(_ context.Context, handle ports.RuntimeHandle, cfg ports.RuntimeConfig) (ports.RuntimeHandle, error) {
	if r.onRestart != nil {
		r.onRestart()
	}
	r.restarted++
	r.restartHandle = handle
	r.lastCfg = cfg
	if r.restartErr != nil {
		return ports.RuntimeHandle{}, r.restartErr
	}
	if r.aliveByHandle == nil {
		r.aliveByHandle = map[string]bool{}
	}
	r.aliveByHandle[handle.ID] = true
	return handle, nil
}

func (r *fakeRestartRuntime) Destroy(ctx context.Context, handle ports.RuntimeHandle) error {
	if r.onRestart != nil {
		r.onRestart()
	}
	return r.fakeRuntime.Destroy(ctx, handle)
}

type blockingRestartRuntime struct {
	*fakeRuntime
	entered chan struct{}
	release chan struct{}
}

type blockingAliveRuntime struct {
	*fakeRuntime
	entered chan domain.SessionID
	release chan struct{}
}

func (r *blockingAliveRuntime) IsAlive(ctx context.Context, handle ports.RuntimeHandle) (bool, error) {
	select {
	case r.entered <- domain.SessionID(handle.ID):
	case <-ctx.Done():
		return false, ctx.Err()
	}
	select {
	case <-r.release:
		return true, nil
	case <-ctx.Done():
		return false, ctx.Err()
	}
}

func (r *blockingRestartRuntime) Restart(_ context.Context, handle ports.RuntimeHandle, cfg ports.RuntimeConfig) (ports.RuntimeHandle, error) {
	r.lastCfg = cfg
	close(r.entered)
	<-r.release
	return handle, nil
}

func (r *blockingRestartRuntime) Destroy(ctx context.Context, handle ports.RuntimeHandle) error {
	close(r.entered)
	<-r.release
	return r.fakeRuntime.Destroy(ctx, handle)
}

func (r *fakeRuntime) Create(_ context.Context, cfg ports.RuntimeConfig) (ports.RuntimeHandle, error) {
	createErr := r.createErr
	if len(r.createErrSequence) > 0 {
		createErr = r.createErrSequence[0]
		r.createErrSequence = r.createErrSequence[1:]
	}
	if createErr != nil {
		return ports.RuntimeHandle{}, createErr
	}
	r.lastCfg = cfg
	r.created++
	handleID := "h1"
	if len(r.createIDs) > 0 {
		handleID = r.createIDs[0]
		r.createIDs = r.createIDs[1:]
	}
	handle := ports.RuntimeHandle{ID: handleID}
	if r.aliveByHandle == nil {
		r.aliveByHandle = map[string]bool{}
	}
	r.aliveByHandle[handle.ID] = true
	return handle, nil
}
func (r *fakeRuntime) Destroy(_ context.Context, handle ports.RuntimeHandle) error {
	call := r.destroyed
	r.destroyed++
	r.destroyedIDs = append(r.destroyedIDs, handle.ID)
	if r.onDestroy != nil {
		r.onDestroy(call, handle)
	}
	destroyErr := r.destroyErr
	if call < len(r.destroyErrSequence) {
		destroyErr = r.destroyErrSequence[call]
	}
	if destroyErr != nil {
		return destroyErr
	}
	if r.aliveByHandle != nil {
		r.aliveByHandle[handle.ID] = false
	}
	return nil
}
func (r *fakeRuntime) base() *fakeRuntime { return r }
func (r *fakeRuntime) IsAlive(_ context.Context, handle ports.RuntimeHandle) (bool, error) {
	if r.aliveErr != nil {
		return false, r.aliveErr
	}
	return r.aliveByHandle[handle.ID], nil
}
func (r *fakeRuntime) IsSupervisedProcessAlive(_ context.Context, handle ports.RuntimeHandle, _ ports.SupervisedProcessRef) (bool, error) {
	if r.supervisedErr != nil {
		return false, r.supervisedErr
	}
	if r.supervisedAliveOverride != nil {
		return *r.supervisedAliveOverride, nil
	}
	return r.aliveByHandle[handle.ID], nil
}
func (r *fakeRuntime) IsExactSupervisedProcessAlive(ctx context.Context, handle ports.RuntimeHandle, ref ports.SupervisedProcessRef) (bool, error) {
	if r.exitedLaunches[ref.LaunchID] {
		return false, nil
	}
	if len(r.supervisedSequence) > 0 {
		alive := r.supervisedSequence[0]
		r.supervisedSequence = r.supervisedSequence[1:]
		return alive, nil
	}
	return r.IsSupervisedProcessAlive(ctx, handle, ref)
}
func (r *fakeRuntime) ProbeFencedRuntime(ctx context.Context, ref ports.FencedRuntimeRef) ports.FencedProbeResult {
	r.fencedRefs = append(r.fencedRefs, ref)
	if r.fencedResult.Liveness != "" {
		return r.fencedResult
	}
	if r.aliveErr != nil || r.supervisedErr != nil {
		return ports.FencedProbeResult{Liveness: ports.FencedUnknown, Reason: ports.FencedReasonProbeFailed}
	}
	alive, err := r.IsExactSupervisedProcessAlive(ctx, ref.Handle, ports.SupervisedProcessRef{
		SessionID: ref.SessionID,
		LaunchID:  ref.Generation,
	})
	if err != nil {
		return ports.FencedProbeResult{Liveness: ports.FencedUnknown, Reason: ports.FencedReasonProbeFailed}
	}
	if alive {
		return ports.FencedProbeResult{Liveness: ports.FencedAlive, Reason: ports.FencedReasonExactMatch}
	}
	return ports.FencedProbeResult{Liveness: ports.FencedDead, Reason: ports.FencedReasonExactAbsent}
}
func (r *fakeRuntime) GetOutput(_ context.Context, _ ports.RuntimeHandle, _ int) (string, error) {
	r.outputCalls++
	if r.outputErr != nil {
		return "", r.outputErr
	}
	if len(r.outputs) == 0 {
		return "", nil
	}
	out := r.outputs[0]
	if len(r.outputs) > 1 {
		r.outputs = r.outputs[1:]
	}
	return out, nil
}
func (r *fakeRuntime) GetStyledOutput(ctx context.Context, handle ports.RuntimeHandle, lines int) (string, error) {
	if r.outputErr != nil {
		return "", r.outputErr
	}
	return "", nil
}

type selectingRuntime struct {
	fakeRuntime
	viewport string
}

func (r *selectingRuntime) GetStyledOutput(context.Context, ports.RuntimeHandle, int) (string, error) {
	return r.viewport, nil
}

type deadlineConsumingRuntime struct {
	*fakeRuntime
}

func (r *deadlineConsumingRuntime) Destroy(ctx context.Context, handle ports.RuntimeHandle) error {
	r.destroyed++
	r.destroyedIDs = append(r.destroyedIDs, handle.ID)
	<-ctx.Done()
	return ctx.Err()
}

type possibleRuntimeEffect struct {
	err     error
	handle  ports.RuntimeHandle
	effect  ports.RuntimeEffectOutcome
	cleanup ports.RuntimeCleanupOutcome
}

func (e possibleRuntimeEffect) Error() string                               { return e.err.Error() }
func (e possibleRuntimeEffect) Unwrap() error                               { return e.err }
func (e possibleRuntimeEffect) PossibleHandle() ports.RuntimeHandle         { return e.handle }
func (e possibleRuntimeEffect) EffectOutcome() ports.RuntimeEffectOutcome   { return e.effect }
func (e possibleRuntimeEffect) CleanupOutcome() ports.RuntimeCleanupOutcome { return e.cleanup }
