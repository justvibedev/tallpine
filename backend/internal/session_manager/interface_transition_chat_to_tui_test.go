package sessionmanager

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	_ "modernc.org/sqlite"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
)

func TestInterfaceTransitionChatToTUIRejectsReservedIDWhenHistoryIsMissing(t *testing.T) {
	t.Parallel()

	manager, store, runtime, chat, log := newTransitionManager(t, domain.SessionModeChat)
	manager.agents = singleAgent{agent: emptyTransitionAgent{}}

	_, err := manager.StartInterfaceTransition(context.Background(), "session-1", domain.SessionModeTUI, domain.SessionInterfaceTransitionDrain, domain.SessionInterfaceTransitionHistoryStrict)

	if !errors.Is(err, ErrNativeConversationMissing) {
		t.Fatalf("StartInterfaceTransition error = %v, want ErrNativeConversationMissing", err)
	}
	if len(store.transitions) != 0 || runtime.created != 0 || chat.preparedPolicy != "" || len(*log) != 0 {
		t.Fatalf("missing native history mutated the source: transitions=%d created=%d policy=%q log=%v",
			len(store.transitions), runtime.created, chat.preparedPolicy, *log)
	}
}

func TestInterfaceTransitionChatToTUIInterruptsThenStopsBeforeStarting(t *testing.T) {
	t.Parallel()

	manager, store, runtime, chat, log := newTransitionManager(t, domain.SessionModeChat)
	transition, err := manager.StartInterfaceTransition(context.Background(), "session-1", domain.SessionModeTUI, domain.SessionInterfaceTransitionInterrupt, domain.SessionInterfaceTransitionHistoryStrict)
	if err != nil {
		t.Fatal(err)
	}
	settled := awaitTransition(t, store, transition.ID)
	if settled.Phase != domain.SessionInterfaceTransitionCompleted {
		t.Fatalf("phase = %s, error = %s", settled.Phase, settled.ErrorDetail)
	}
	if chat.preparedPolicy != domain.SessionInterfaceTransitionInterrupt {
		t.Fatalf("prepared policy = %s", chat.preparedPolicy)
	}
	rec := store.sessions["session-1"]
	if rec.Mode != domain.SessionModeTUI {
		t.Fatalf("mode = %s, want tui", rec.Mode)
	}
	if rec.Metadata.AgentSessionID != "native-1" {
		t.Fatalf("agent session = %q, want native-1", rec.Metadata.AgentSessionID)
	}
	if rec.Metadata.AgentSessionIDLaunchID == "" || rec.Metadata.AgentSessionIDLaunchID != rec.Metadata.RuntimeLaunchID {
		t.Fatalf("native identity launch proof = %q, runtime launch = %q; controlled Chat-to-TUI resume must be immediately switchable",
			rec.Metadata.AgentSessionIDLaunchID, rec.Metadata.RuntimeLaunchID)
	}
	status, err := manager.InterfaceTransitionStatus(context.Background(), "session-1")
	if err != nil {
		t.Fatal(err)
	}
	if !status.Supported || status.TargetMode != domain.SessionModeChat {
		t.Fatalf("resumed TUI is not immediately switchable: %+v", status)
	}
	if runtime.created != 1 {
		t.Fatalf("terminal runtime created %d times, want 1", runtime.created)
	}
	if got := fmt.Sprint(*log); got != "[prepare:chat:interrupt stop:chat start:tui]" {
		t.Fatalf("controller order = %s", got)
	}
}

// modelRecordingTransitionAgent records the restore config the TUI rebuild
// hands the harness, so a Chat-to-TUI handoff test can assert which model the
// rebuilt terminal resumes with.
type modelRecordingTransitionAgent struct {
	transitionAgent
	mu             sync.Mutex
	restoreConfigs []ports.RestoreConfig
}

func (a *modelRecordingTransitionAgent) GetRestoreCommand(_ context.Context, cfg ports.RestoreConfig) ([]string, bool, error) {
	a.mu.Lock()
	a.restoreConfigs = append(a.restoreConfigs, cfg)
	a.mu.Unlock()
	if cfg.Session.Metadata[ports.MetadataKeyAgentSessionID] == "" {
		return nil, false, nil
	}
	return []string{"resume"}, true, nil
}

func (a *modelRecordingTransitionAgent) restores() []ports.RestoreConfig {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]ports.RestoreConfig(nil), a.restoreConfigs...)
}

// TestInterfaceTransitionChatToTUIRebuildUsesChatModel is the regression for
// the ChatUI ↔ TUI model-persistence bug (#4893), including the handoff race
// where the old terminal is still closing: the transition interrupts and stops
// the Chat source before starting the TUI target, and the rebuilt TUI harness
// restore command must carry the model the user picked in ChatUI — refreshed
// from the session's durable metadata, not the project default — while still
// resuming the SAME native conversation.
func TestInterfaceTransitionChatToTUIRebuildUsesChatModel(t *testing.T) {
	t.Parallel()

	manager, store, runtime, _, log := newTransitionManager(t, domain.SessionModeChat)
	// The project default would otherwise win: the ChatUI choice persisted on
	// the session must take precedence in the rebuilt TUI restore command.
	store.projects["proj"] = domain.ProjectRecord{
		ID: "proj", Path: "/repo",
		Config: domain.ProjectConfig{AgentConfig: domain.AgentConfig{Model: "project-default-model"}},
	}
	seedSessionModel := store.sessions["session-1"]
	seedSessionModel.Metadata.Model = "5.6-luna"
	store.sessions["session-1"] = seedSessionModel
	agent := &modelRecordingTransitionAgent{}
	manager.agents = singleAgent{agent: agent}

	transition, err := manager.StartInterfaceTransition(context.Background(), "session-1", domain.SessionModeTUI,
		domain.SessionInterfaceTransitionInterrupt, domain.SessionInterfaceTransitionHistoryStrict)
	if err != nil {
		t.Fatal(err)
	}
	settled := awaitTransition(t, store, transition.ID)
	if settled.Phase != domain.SessionInterfaceTransitionCompleted {
		t.Fatalf("phase = %s, error = %s", settled.Phase, settled.ErrorDetail)
	}

	// The preflight and the rebuild both resume with the ChatUI model — every
	// restore command the handoff builds (target preflight happens while the
	// old terminal is still closing, then the rebuild itself) carries it.
	restores := agent.restores()
	if len(restores) != 2 {
		t.Fatalf("harness restore calls = %d, want 2 (target preflight + rebuild)", len(restores))
	}
	for i, cfg := range restores {
		if cfg.Config.Model != "5.6-luna" {
			t.Fatalf("restore call %d model = %q, want the ChatUI choice 5.6-luna", i, cfg.Config.Model)
		}
	}

	// History is preserved across the handoff: same native conversation, no new
	// session, and the terminal was rebuilt exactly once.
	rec := store.sessions["session-1"]
	if rec.Mode != domain.SessionModeTUI {
		t.Fatalf("mode = %s, want tui", rec.Mode)
	}
	if rec.Metadata.AgentSessionID != "native-1" {
		t.Fatalf("agent session = %q, want native-1 (conversation must be preserved)", rec.Metadata.AgentSessionID)
	}
	if runtime.created != 1 {
		t.Fatalf("terminal runtime created %d times, want 1", runtime.created)
	}
	if got := fmt.Sprint(*log); got != "[prepare:chat:interrupt stop:chat start:tui]" {
		t.Fatalf("controller order = %s", got)
	}
}

func TestInterfaceTransitionChatToTUIRejectsUnauthorizedLaunchContext(t *testing.T) {
	t.Parallel()

	manager, store, _, _, _ := newTransitionManager(t, domain.SessionModeChat)
	project := store.projects["proj"]
	project.Config.Env = map[string]string{"ANTHROPIC_BASE_URL": "https://gateway.example"}
	store.projects["proj"] = project
	agent := &transitionLaunchAuthAgent{status: ports.AgentAuthStatusUnauthorized}
	manager.agents = singleAgent{agent: agent}
	rec := store.sessions["session-1"]
	err := manager.preflightInterfaceTarget(context.Background(), rec, domain.SessionInterfaceTransition{
		TargetMode: domain.SessionModeTUI, NativeConversationID: "native-1",
	})
	if !errors.Is(err, ports.ErrAgentAuthRequired) {
		t.Fatalf("preflight error = %v, want ErrAgentAuthRequired", err)
	}
	if agent.workingDir != "/ws/session-1" || agent.env["ANTHROPIC_BASE_URL"] != "https://gateway.example" {
		t.Fatalf("launch auth context = cwd %q env %#v", agent.workingDir, agent.env)
	}
}

func TestInterfaceTransitionChatToTUIArmsInterruptBeforeReturning(t *testing.T) {
	t.Parallel()

	manager, store, _, chat, _ := newTransitionManager(t, domain.SessionModeChat)
	transition, err := manager.StartInterfaceTransition(
		context.Background(), "session-1", domain.SessionModeTUI,
		domain.SessionInterfaceTransitionInterrupt, domain.SessionInterfaceTransitionHistoryStrict)

	if err != nil {
		t.Fatal(err)
	}

	select {
	case policy := <-chat.armed:
		if policy != domain.SessionInterfaceTransitionInterrupt {
			t.Fatalf("armed policy = %s, want interrupt", policy)
		}
	default:
		t.Fatal("transition returned before Chat dispatch was fenced; a queued turn can still reach the provider")
	}

	settled := awaitTransition(t, store, transition.ID)
	if settled.Phase != domain.SessionInterfaceTransitionCompleted {
		t.Fatalf("phase = %s, error = %s", settled.Phase, settled.ErrorDetail)
	}
}

func TestInterfaceTransitionChatToTUIFailsBeforeBackgroundWorkWhenArmFails(t *testing.T) {
	t.Parallel()

	manager, store, runtime, chat, log := newTransitionManager(t, domain.SessionModeChat)
	chat.armErr = errors.New("arm Chat dispatch gate: controller unavailable")

	_, err := manager.StartInterfaceTransition(
		context.Background(), "session-1", domain.SessionModeTUI,
		domain.SessionInterfaceTransitionInterrupt, domain.SessionInterfaceTransitionHistoryStrict)

	if err == nil || !strings.Contains(err.Error(), "controller unavailable") {
		t.Fatalf("start transition error = %v, want source-fence failure", err)
	}
	latest, found, getErr := store.GetLatestSessionInterfaceTransition(context.Background(), "session-1")
	if getErr != nil || !found {
		t.Fatalf("latest failed transition: found=%v err=%v", found, getErr)
	}
	if latest.Phase != domain.SessionInterfaceTransitionFailed || latest.ErrorCode != "SOURCE_FENCE_FAILED" {
		t.Fatalf("transition = %+v, want failed SOURCE_FENCE_FAILED", latest)
	}
	if runtime.created != 0 || runtime.destroyed != 0 || len(*log) != 0 {
		t.Fatalf("source-fence failure started background controller work: runtime=%d/%d log=%v",
			runtime.created, runtime.destroyed, *log)
	}
}

func TestInterfaceTransitionChatToTUIPreflightFailureReopensArmedSource(t *testing.T) {
	t.Parallel()

	manager, store, runtime, chat, log := newTransitionManager(t, domain.SessionModeChat)
	manager.agents = singleAgent{agent: failingRestoreTransitionAgent{
		transitionAgent: transitionAgent{},
		err:             errors.New("native terminal resume unavailable"),
	}}

	transition, err := manager.StartInterfaceTransition(
		context.Background(), "session-1", domain.SessionModeTUI,
		domain.SessionInterfaceTransitionInterrupt, domain.SessionInterfaceTransitionHistoryStrict)

	if err != nil {
		t.Fatal(err)
	}
	settled := awaitTransition(t, store, transition.ID)
	if settled.Phase != domain.SessionInterfaceTransitionFailed || settled.ErrorCode != "TARGET_PREFLIGHT_FAILED" {
		t.Fatalf("transition = %+v, want failed target preflight", settled)
	}
	select {
	case <-chat.aborted:
	default:
		t.Fatal("target preflight failed without reopening the synchronously armed Chat source")
	}
	if runtime.created != 0 || runtime.destroyed != 0 || len(*log) != 0 {
		t.Fatalf("preflight failure mutated controllers: runtime=%d/%d log=%v",
			runtime.created, runtime.destroyed, *log)
	}
}
