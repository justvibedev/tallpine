package shellterm

import (
	"context"
	"os"
	"sync"

	"tallpine.eu/tallpine/backend/internal/apperr"
	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
)

// fakeShellRuntime records every runtime call so tests can assert on what was
// spawned and what was torn down.
type fakeShellRuntime struct {
	created     []ports.RuntimeConfig
	destroyed   []string
	interrupted []string
	sentCh      chan sentInput

	createErr    error
	onCreate     func(ports.RuntimeConfig)
	createCtxErr bool
	destroyErr   error
	sendErr      error
	output       string
	outputMu     sync.RWMutex
	outputErr    error
	outputReady  <-chan struct{}
	styledOutput string
	styledErr    error
	// aliveByHandle answers IsAlive; a handle absent from the map is dead.
	aliveByHandle map[string]bool
	aliveErr      error
	handlePrefix  string
	childExited   bool
	childProbeErr error
	childProbeCh  chan struct{}
	cueReady      bool
	cueReadyGate  <-chan struct{}

	childProbeWaitForCancellation bool
}

type sentInput struct {
	handleID string
	input    string
}

func newFakeShellRuntime() *fakeShellRuntime {
	return &fakeShellRuntime{aliveByHandle: map[string]bool{}, sentCh: make(chan sentInput, 1)}
}

func (f *fakeShellRuntime) Create(ctx context.Context, cfg ports.RuntimeConfig) (ports.RuntimeHandle, error) {
	if f.onCreate != nil {
		f.onCreate(cfg)
	}
	if f.createCtxErr && ctx.Err() != nil {
		return ports.RuntimeHandle{}, ctx.Err()
	}
	if f.createErr != nil {
		return ports.RuntimeHandle{}, f.createErr
	}
	f.created = append(f.created, cfg)
	if f.cueReady && cfg.Env["TALLPINE_CUE_READY_FILE"] != "" {
		_ = os.WriteFile(cfg.Env["TALLPINE_CUE_READY_FILE"], []byte("ready"), 0o600)
	}
	if f.cueReadyGate != nil && cfg.Env["TALLPINE_CUE_READY_FILE"] != "" {
		go func() {
			<-f.cueReadyGate
			_ = os.WriteFile(cfg.Env["TALLPINE_CUE_READY_FILE"], []byte("ready"), 0o600)
		}()
	}
	handleID := f.handlePrefix + string(cfg.SessionID)
	f.aliveByHandle[handleID] = true
	return ports.RuntimeHandle{ID: handleID}, nil
}

func (f *fakeShellRuntime) Destroy(_ context.Context, handle ports.RuntimeHandle) error {
	f.destroyed = append(f.destroyed, handle.ID)
	// Only a successful destroy is modeled as actually killing the runtime — a
	// failed one leaves aliveByHandle as the caller set it up, so tests can
	// distinguish "destroy errored but it was already dead" (aliveByHandle has
	// no entry) from "destroy errored and it is still alive" (pre-seeded true).
	if f.destroyErr == nil {
		delete(f.aliveByHandle, handle.ID)
	}
	return f.destroyErr
}

func (f *fakeShellRuntime) Interrupt(_ context.Context, handle ports.RuntimeHandle) error {
	f.interrupted = append(f.interrupted, handle.ID)
	f.childExited = true
	return nil
}

func (f *fakeShellRuntime) SendInput(_ context.Context, handle ports.RuntimeHandle, input string) error {
	sent := sentInput{handleID: handle.ID, input: input}
	f.sentCh <- sent
	return f.sendErr
}

func (f *fakeShellRuntime) SendMessage(ctx context.Context, handle ports.RuntimeHandle, input string) error {
	return f.SendInput(ctx, handle, input)
}

func (f *fakeShellRuntime) GetOutput(_ context.Context, _ ports.RuntimeHandle, _ int) (string, error) {
	if f.outputReady != nil {
		select {
		case <-f.outputReady:
		default:
			return "", f.outputErr
		}
	}
	f.outputMu.RLock()
	defer f.outputMu.RUnlock()
	return f.output, f.outputErr
}

func (f *fakeShellRuntime) GetStyledOutput(_ context.Context, _ ports.RuntimeHandle, _ int) (string, error) {
	return f.styledOutput, f.styledErr
}

func (f *fakeShellRuntime) setOutput(output string) {
	f.outputMu.Lock()
	defer f.outputMu.Unlock()
	f.output = output
}

func (f *fakeShellRuntime) IsAlive(_ context.Context, handle ports.RuntimeHandle) (bool, error) {
	if f.aliveErr != nil {
		return false, f.aliveErr
	}
	return f.aliveByHandle[handle.ID], nil
}

func (f *fakeShellRuntime) IsChildAlive(ctx context.Context, handle ports.RuntimeHandle) (bool, error) {
	if f.childProbeCh != nil {
		select {
		case f.childProbeCh <- struct{}{}:
		default:
		}
	}
	if f.childProbeWaitForCancellation {
		<-ctx.Done()
		return false, ctx.Err()
	}
	if f.childProbeErr != nil {
		return false, f.childProbeErr
	}
	if f.childExited {
		return false, nil
	}
	return f.IsAlive(ctx, handle)
}

// fakeShellTerminalStore is an in-memory Store keyed by handle id.
type fakeShellTerminalStore struct {
	records           []ShellTerminalRecord
	insertErr         error
	deleteErrByHandle map[string]error
}

func (f *fakeShellTerminalStore) InsertShellTerminal(_ context.Context, rec ShellTerminalRecord) error {
	if f.insertErr != nil {
		return f.insertErr
	}
	f.records = append(f.records, rec)
	return nil
}

func (f *fakeShellTerminalStore) UpdateShellTerminalTitle(_ context.Context, handleID, title string) (ShellTerminalRecord, bool, error) {
	for i, rec := range f.records {
		if rec.HandleID == handleID {
			f.records[i].Title = title
			return f.records[i], true, nil
		}
	}
	return ShellTerminalRecord{}, false, nil
}

func (f *fakeShellTerminalStore) SelectShellTerminalByHandleID(_ context.Context, handleID string) (ShellTerminalRecord, bool, error) {
	for _, rec := range f.records {
		if rec.HandleID == handleID {
			return rec, true, nil
		}
	}
	return ShellTerminalRecord{}, false, nil
}

func (f *fakeShellTerminalStore) SelectShellTerminalsByAppRunID(_ context.Context, appRunID string) ([]ShellTerminalRecord, error) {
	var out []ShellTerminalRecord
	for _, rec := range f.records {
		if rec.AppRunID == appRunID {
			out = append(out, rec)
		}
	}
	return out, nil
}

func (f *fakeShellTerminalStore) SelectShellTerminalsBySessionID(_ context.Context, sessionID domain.SessionID) ([]ShellTerminalRecord, error) {
	var out []ShellTerminalRecord
	for _, rec := range f.records {
		if rec.SessionID == sessionID {
			out = append(out, rec)
		}
	}
	return out, nil
}

func (f *fakeShellTerminalStore) SelectShellTerminalsFromPreviousAppRuns(_ context.Context, appRunID string) ([]ShellTerminalRecord, error) {
	var out []ShellTerminalRecord
	for _, rec := range f.records {
		if rec.AppRunID != appRunID {
			out = append(out, rec)
		}
	}
	return out, nil
}

func (f *fakeShellTerminalStore) DeleteShellTerminalByHandleID(_ context.Context, handleID string) (bool, error) {
	if err := f.deleteErrByHandle[handleID]; err != nil {
		return false, err
	}
	for i, rec := range f.records {
		if rec.HandleID == handleID {
			f.records = append(f.records[:i], f.records[i+1:]...)
			return true, nil
		}
	}
	return false, nil
}

func (f *fakeShellTerminalStore) DeleteShellTerminalsFromPreviousAppRuns(_ context.Context, appRunID string) (int64, error) {
	kept := make([]ShellTerminalRecord, 0, len(f.records))
	var cleared int64
	for _, rec := range f.records {
		if rec.AppRunID == appRunID {
			kept = append(kept, rec)
			continue
		}
		cleared++
	}
	f.records = kept
	return cleared, nil
}

type fakeProjectRootLocator struct {
	roots map[domain.ProjectID]string
	envs  map[domain.ProjectID]map[string]string
	err   error
}

func (f *fakeProjectRootLocator) ProjectRoot(_ context.Context, id domain.ProjectID) (string, error) {
	if f.err != nil {
		return "", f.err
	}
	return f.roots[id], nil
}

func (f *fakeProjectRootLocator) ProjectEnv(_ context.Context, id domain.ProjectID) (map[string]string, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.envs[id], nil
}

// fakeSessionWorkspace is one entry in fakeSessionWorkspaceLocator: a session's
// workspace path (possibly empty, standing in for a session with no worktree
// of its own yet) and the project it belongs to.
type fakeSessionWorkspace struct {
	workspacePath string
	projectID     domain.ProjectID
	activity      domain.ActivityState
	terminated    bool
}

type fakeSessionWorkspaceLocator struct {
	sessions map[domain.SessionID]fakeSessionWorkspace
	err      error
}

func (f *fakeSessionWorkspaceLocator) SessionWorkspace(_ context.Context, id domain.SessionID) (string, domain.ProjectID, error) {
	if f.err != nil {
		return "", "", f.err
	}
	ws, ok := f.sessions[id]
	if !ok {
		return "", "", apperr.NotFound("SESSION_NOT_FOUND", "Unknown session")
	}
	return ws.workspacePath, ws.projectID, nil
}

func (f *fakeSessionWorkspaceLocator) CueCommandSessionTarget(_ context.Context, id domain.SessionID) (CueCommandSessionTarget, error) {
	if f.err != nil {
		return CueCommandSessionTarget{}, f.err
	}
	ws, ok := f.sessions[id]
	if !ok {
		return CueCommandSessionTarget{}, apperr.NotFound("SESSION_NOT_FOUND", "Unknown session")
	}
	return CueCommandSessionTarget{ProjectID: ws.projectID, WorkspacePath: ws.workspacePath, Activity: ws.activity, IsTerminated: ws.terminated}, nil
}

func (f *fakeShellTerminalStore) SelectRestorableShellTerminals(_ context.Context, appRunID string) ([]ShellTerminalRecord, error) {
	var out []ShellTerminalRecord
	for _, rec := range f.records {
		if !rec.Transient || rec.AppRunID == appRunID {
			out = append(out, rec)
		}
	}
	return out, nil
}
