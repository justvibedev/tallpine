package sessionmanager

import (
	"context"
	"maps"

	_ "modernc.org/sqlite"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
)

type transitionAgent struct{ fakeAgent }

func (transitionAgent) NativeConversationID(_ context.Context, session ports.SessionRef, mode domain.SessionMode, providerID string) (string, bool, error) {
	if mode == domain.SessionModeChat {
		return providerID, providerID != "", nil
	}
	id := session.Metadata[ports.MetadataKeyAgentSessionID]
	return id, id != "", nil
}

type transitionLaunchAuthAgent struct {
	transitionAgent
	status     ports.AgentAuthStatus
	workingDir string
	env        map[string]string
}

func (a *transitionLaunchAuthAgent) ValidateLaunchAuth(_ context.Context, workingDir string, env map[string]string) (ports.AgentAuthStatus, error) {
	a.workingDir = workingDir
	a.env = maps.Clone(env)
	return a.status, nil
}

type failingRestoreTransitionAgent struct {
	transitionAgent
	err error
}

func (a failingRestoreTransitionAgent) GetRestoreCommand(context.Context, ports.RestoreConfig) ([]string, bool, error) {
	return nil, false, a.err
}

type transitionDetectorAgent struct{ transitionAgent }

func (transitionDetectorAgent) DetectTerminalActivity(output string) (domain.ActivityState, bool) {
	if output == "idle" {
		return domain.ActivityIdle, true
	}
	return "", false
}

type transitionSurfaceAgent struct{ transitionAgent }

func (transitionSurfaceAgent) InspectTerminalSurface(output string) ports.TerminalSurfaceObservation {
	switch output {
	case idleTerminalOutput:
		return ports.TerminalSurfaceObservation{
			Work: ports.TerminalSurfaceWorkIdle, Composer: ports.TerminalComposerEmpty,
		}
	case draftTerminalOutput:
		return ports.TerminalSurfaceObservation{
			Work: ports.TerminalSurfaceWorkIdle, Composer: ports.TerminalComposerDraft,
		}
	case decisionTerminalOutput:
		return ports.TerminalSurfaceObservation{
			Work: ports.TerminalSurfaceWorkBlocked, Composer: ports.TerminalComposerDraft,
		}
	case activeTerminalOutput:
		return ports.TerminalSurfaceObservation{Work: ports.TerminalSurfaceWorkActive}
	default:
		return ports.TerminalSurfaceObservation{}
	}
}

type transitionSurfaceDetectorAgent struct{ transitionSurfaceAgent }

func (transitionSurfaceDetectorAgent) DetectTerminalActivity(output string) (domain.ActivityState, bool) {
	if output == idleTerminalOutput || output == draftTerminalOutput {
		return domain.ActivityIdle, true
	}
	return "", false
}

const (
	idleTerminalOutput      = "idle"
	draftTerminalOutput     = "draft"
	decisionTerminalOutput  = "decision"
	activeTerminalOutput    = "active"
	ambiguousTerminalOutput = "ambiguous"
)

type emptyTransitionAgent struct{ transitionAgent }

func (emptyTransitionAgent) NativeConversationExists(context.Context, ports.SessionRef, string, map[string]string) (bool, error) {
	return false, nil
}

type untouchedEmptyTransitionAgent struct{ emptyTransitionAgent }

func (untouchedEmptyTransitionAgent) InspectTerminalSurface(string) ports.TerminalSurfaceObservation {
	return ports.TerminalSurfaceObservation{
		Work: ports.TerminalSurfaceWorkIdle, Composer: ports.TerminalComposerEmpty,
		NativeConversationNotStarted: true,
	}
}
