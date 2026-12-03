package sessionmanager

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	_ "modernc.org/sqlite"

	codexagent "tallpine.eu/tallpine/backend/internal/adapters/agent/codex"
	"tallpine.eu/tallpine/backend/internal/domain"
)

func TestInterfaceTransitionTUIToChatRebuildsOrchestratorStandingContext(t *testing.T) {
	t.Parallel()

	manager, store, _, chat, _ := newTransitionManager(t, domain.SessionModeTUI)
	rec := store.sessions["session-1"]
	rec.Kind = domain.KindOrchestrator
	store.sessions["session-1"] = rec

	transition, err := manager.StartInterfaceTransition(context.Background(), "session-1", domain.SessionModeChat, domain.SessionInterfaceTransitionDrain, domain.SessionInterfaceTransitionHistoryStrict)

	if err != nil {
		t.Fatal(err)
	}
	settled := awaitTransition(t, store, transition.ID)
	if settled.Phase != domain.SessionInterfaceTransitionCompleted {
		t.Fatalf("phase = %s, error = %s", settled.Phase, settled.ErrorDetail)
	}
	if !strings.Contains(chat.start.SystemPrompt, "human-facing orchestrator") {
		t.Fatalf("Chat target did not receive orchestrator standing context: %q", chat.start.SystemPrompt)
	}
}

func TestInterfaceTransitionTUIToChatRejectsReservedIDWhenHistoryIsMissing(t *testing.T) {
	t.Parallel()

	manager, store, runtime, chat, log := newTransitionManager(t, domain.SessionModeTUI)
	manager.agents = singleAgent{agent: emptyTransitionAgent{}}

	_, err := manager.StartInterfaceTransition(context.Background(), "session-1", domain.SessionModeChat, domain.SessionInterfaceTransitionDrain, domain.SessionInterfaceTransitionHistoryStrict)

	if !errors.Is(err, ErrNativeConversationMissing) {
		t.Fatalf("StartInterfaceTransition error = %v, want ErrNativeConversationMissing", err)
	}
	if len(store.transitions) != 0 || runtime.destroyed != 0 || chat.start.ProviderConversationID != "" || len(*log) != 0 {
		t.Fatalf("missing native history mutated the source: transitions=%d destroyed=%d chat=%q log=%v",
			len(store.transitions), runtime.destroyed, chat.start.ProviderConversationID, *log)
	}
}

func TestInterfaceTransitionTUIToChatStartsFreshWithPositiveUntouchedSurfaceProof(t *testing.T) {
	t.Parallel()

	manager, store, runtime, chat, _ := newTransitionManager(t, domain.SessionModeTUI)
	useFastInterfaceTransitionTimings(manager)
	manager.agents = singleAgent{agent: untouchedEmptyTransitionAgent{}}
	runtime.aliveByHandle = map[string]bool{"runtime-1": true}

	transition, err := manager.StartInterfaceTransition(context.Background(), "session-1", domain.SessionModeChat, domain.SessionInterfaceTransitionDrain, domain.SessionInterfaceTransitionHistoryStrict)

	if err != nil {
		t.Fatalf("StartInterfaceTransition: %v", err)
	}
	settled := awaitTransition(t, store, transition.ID)
	if settled.Phase != domain.SessionInterfaceTransitionCompleted {
		t.Fatalf("transition = %+v, want completed", settled)
	}
	if settled.NativeConversationID != "" || chat.start.ProviderConversationID != "" {
		t.Fatalf("untouched native session did not start fresh: transition=%q chat=%q",
			settled.NativeConversationID, chat.start.ProviderConversationID)
	}
}

func TestInterfaceTransitionTUIToChatRejectsExistingCodexIDWhenRolloutIsMissing(t *testing.T) {
	manager, store, runtime, chat, _ := newTransitionManager(t, domain.SessionModeTUI)
	t.Setenv("CODEX_HOME", t.TempDir())
	manager.agents = singleAgent{agent: codexagent.New()}
	rec := store.sessions["session-1"]
	rec.Harness = domain.HarnessCodex
	rec.Metadata.AgentSessionID = "019fc430-1234-7abc-8def-0123456789ab"
	rec.Metadata.LatestUserPrompt = "keep the completed terminal work"
	store.sessions["session-1"] = rec

	_, err := manager.StartInterfaceTransition(context.Background(), "session-1", domain.SessionModeChat, domain.SessionInterfaceTransitionDrain, domain.SessionInterfaceTransitionHistoryStrict)

	if !errors.Is(err, ErrNativeConversationMissing) {
		t.Fatalf("StartInterfaceTransition error = %v, want ErrNativeConversationMissing", err)
	}
	if runtime.destroyed != 0 || chat.start.ProviderConversationID != "" {
		t.Fatalf("missing Codex rollout destroyed=%d or started Chat=%q",
			runtime.destroyed, chat.start.ProviderConversationID)
	}
}

func TestInterfaceTransitionPromptlessCodexStartsFreshWithoutNativeID(t *testing.T) {
	manager, store, runtime, chat, _ := newTransitionManager(t, domain.SessionModeTUI)
	manager.agents = singleAgent{agent: codexagent.New()}
	useFastInterfaceTransitionTimings(manager)
	t.Setenv("CODEX_HOME", t.TempDir())

	initialSurface := "╭────────────────────────╮\n" +
		"│ >_ OpenAI Codex (v0.147.0) │\n" +
		"╰────────────────────────╯\n\n" +
		"Tip: Try the Desktop app.\n\n" +
		"\x1b[1m›\x1b[0m \x1b[2mSummarize recent commits\x1b[0m\n\n" +
		"gpt-5.6-sol low · /ws/session-1\n"
	runtime.outputForCall = func(int) string { return initialSurface }
	rec := store.sessions["session-1"]
	rec.Harness = domain.HarnessCodex
	rec.Metadata.AgentSessionID = ""
	rec.Metadata.AgentSessionIDLaunchID = ""
	rec.Metadata.Prompt = ""
	store.sessions["session-1"] = rec

	status, err := manager.InterfaceTransitionStatus(context.Background(), "session-1")
	if err != nil {
		t.Fatal(err)
	}
	if !status.Supported {
		t.Fatalf("promptless initial Codex TUI should be switchable: %+v", status)
	}

	transition, err := manager.StartInterfaceTransition(context.Background(), "session-1", domain.SessionModeChat, domain.SessionInterfaceTransitionDrain, domain.SessionInterfaceTransitionHistoryStrict)

	if err != nil {
		t.Fatal(err)
	}
	settled := awaitTransition(t, store, transition.ID)
	if settled.Phase != domain.SessionInterfaceTransitionCompleted {
		t.Fatalf("phase = %s, code = %s, error = %s", settled.Phase, settled.ErrorCode, settled.ErrorDetail)
	}
	if settled.NativeConversationID != "" || chat.start.ProviderConversationID != "" {
		t.Fatalf("promptless Codex handoff did not start fresh: transition=%q target=%q",
			settled.NativeConversationID, chat.start.ProviderConversationID)
	}
}

func TestInterfaceTransitionRefreshesNativeIDAfterPromptlessAdmission(t *testing.T) {
	manager, store, runtime, chat, _ := newTransitionManager(t, domain.SessionModeTUI)
	manager.agents = singleAgent{agent: codexagent.New()}
	useFastInterfaceTransitionTimings(manager)
	codexHome := t.TempDir()
	t.Setenv("CODEX_HOME", codexHome)

	id := "019fc430-1234-7abc-8def-0123456789ab"
	rolloutDir := filepath.Join(codexHome, "sessions", "2026", "08", "14")
	if err := os.MkdirAll(rolloutDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(
		filepath.Join(rolloutDir, "rollout-2026-08-14T10-00-00-"+id+".jsonl"),
		[]byte("{\"type\":\"session_meta\"}\n"),
		0o600,
	); err != nil {
		t.Fatal(err)
	}

	initialSurface := "╭────────────────────────╮\n" +
		"│ >_ OpenAI Codex (v0.147.0) │\n" +
		"╰────────────────────────╯\n\n" +
		"Tip: Try the Desktop app.\n\n" +
		"\x1b[1m›\x1b[0m \x1b[2mSummarize recent commits\x1b[0m\n\n" +
		"gpt-5.6-sol low · /ws/session-1\n"
	runtime.outputForCall = func(call int) string {
		if call == 1 {
			// Model the provider hook arriving immediately after the admission
			// snapshot but before the background worker freezes terminal input.
			rec := store.sessions["session-1"]
			rec.Metadata.AgentSessionID = id
			rec.Metadata.AgentSessionIDLaunchID = rec.Metadata.RuntimeLaunchID
			store.sessions["session-1"] = rec
		}
		return initialSurface
	}
	rec := store.sessions["session-1"]
	rec.Harness = domain.HarnessCodex
	rec.Metadata.AgentSessionID = ""
	rec.Metadata.AgentSessionIDLaunchID = ""
	store.sessions["session-1"] = rec

	transition, err := manager.StartInterfaceTransition(context.Background(), "session-1", domain.SessionModeChat, domain.SessionInterfaceTransitionDrain, domain.SessionInterfaceTransitionHistoryStrict)

	if err != nil {
		t.Fatal(err)
	}
	if transition.NativeConversationID != "" {
		t.Fatalf("admission native id = %q, want initial fresh sentinel", transition.NativeConversationID)
	}
	settled := awaitTransition(t, store, transition.ID)
	if settled.Phase != domain.SessionInterfaceTransitionCompleted {
		t.Fatalf("phase = %s, code = %s, error = %s", settled.Phase, settled.ErrorCode, settled.ErrorDetail)
	}
	if settled.NativeConversationID != id || chat.start.ProviderConversationID != id {
		t.Fatalf("late native id was not transferred: transition=%q target=%q, want %q",
			settled.NativeConversationID, chat.start.ProviderConversationID, id)
	}
}

func TestInterfaceTransitionPromptlessAdmissionFailsBeforeStoppingWhenTurnStartsWithoutNativeID(t *testing.T) {
	manager, store, runtime, _, log := newTransitionManager(t, domain.SessionModeTUI)
	manager.agents = singleAgent{agent: codexagent.New()}
	useFastInterfaceTransitionTimings(manager)
	t.Setenv("CODEX_HOME", t.TempDir())

	initialSurface := "╭────────────────────────╮\n" +
		"│ >_ OpenAI Codex (v0.147.0) │\n" +
		"╰────────────────────────╯\n\n" +
		"Tip: Try the Desktop app.\n\n" +
		"\x1b[1m›\x1b[0m \x1b[2mSummarize recent commits\x1b[0m\n\n" +
		"gpt-5.6-sol low · /ws/session-1\n"
	completedTurnSurface := "╭────────────────────────╮\n" +
		"│ >_ OpenAI Codex (v0.147.0) │\n" +
		"╰────────────────────────╯\n\n" +
		"› Do work\n\n• Done\n\n" +
		"\x1b[1m›\x1b[0m \x1b[2mSummarize recent commits\x1b[0m\n\n" +
		"gpt-5.6-sol low · /ws/session-1\n"
	runtime.outputForCall = func(call int) string {
		if call == 1 {
			return initialSurface
		}
		return completedTurnSurface
	}
	rec := store.sessions["session-1"]
	rec.Harness = domain.HarnessCodex
	rec.Metadata.AgentSessionID = ""
	rec.Metadata.AgentSessionIDLaunchID = ""
	store.sessions["session-1"] = rec

	transition, err := manager.StartInterfaceTransition(context.Background(), "session-1", domain.SessionModeChat, domain.SessionInterfaceTransitionDrain, domain.SessionInterfaceTransitionHistoryStrict)

	if err != nil {
		t.Fatal(err)
	}
	settled := awaitTransition(t, store, transition.ID)
	if settled.Phase != domain.SessionInterfaceTransitionFailed || settled.ErrorCode != "NATIVE_SESSION_MISSING" {
		t.Fatalf("transition = %+v, want fail-closed missing native identity", settled)
	}
	if got := fmt.Sprint(*log); strings.Contains(got, "stop:tui") || strings.Contains(got, "start:chat") {
		t.Fatalf("source was stopped or incomplete target started: %s", got)
	}
	if got := domain.NormalizeSessionMode(store.sessions["session-1"].Mode); got != domain.SessionModeTUI {
		t.Fatalf("session mode = %s, want TUI source preserved", got)
	}
}

func TestInterfaceTransitionTUIToChatReusesPersistedCodexRollout(t *testing.T) {
	manager, store, _, chat, _ := newTransitionManager(t, domain.SessionModeTUI)
	codexHome := t.TempDir()
	t.Setenv("CODEX_HOME", codexHome)
	manager.agents = singleAgent{agent: codexagent.New()}
	id := "019fc430-1234-7abc-8def-0123456789ab"
	rec := store.sessions["session-1"]
	rec.Harness = domain.HarnessCodex
	rec.Metadata.AgentSessionID = id
	store.sessions["session-1"] = rec
	rolloutDir := filepath.Join(codexHome, "sessions", "2026", "08", "08")
	if err := os.MkdirAll(rolloutDir, 0o755); err != nil {
		t.Fatal(err)
	}
	rollout := filepath.Join(rolloutDir, "rollout-2026-08-08T10-00-00-"+id+".jsonl")
	if err := os.WriteFile(rollout, []byte("{\"type\":\"session_meta\"}\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	transition, err := manager.StartInterfaceTransition(context.Background(), "session-1", domain.SessionModeChat, domain.SessionInterfaceTransitionDrain, domain.SessionInterfaceTransitionHistoryStrict)

	if err != nil {
		t.Fatal(err)
	}
	settled := awaitTransition(t, store, transition.ID)
	if settled.Phase != domain.SessionInterfaceTransitionCompleted {
		t.Fatalf("phase = %s, error = %s", settled.Phase, settled.ErrorDetail)
	}
	if settled.NativeConversationID != id {
		t.Fatalf("native conversation = %q, want %q", settled.NativeConversationID, id)
	}
	if chat.start.ProviderConversationID != id {
		t.Fatalf("Chat resumed %q, want persisted Codex rollout %q",
			chat.start.ProviderConversationID, id)
	}
}

// TestInterfaceTransitionFreshTUISessionResumesAfterHookCapture is a regression
// test for a fresh TUI session where the SessionStart hook captures the native
// session id. The transition must resume the persisted Codex conversation
// rather than starting fresh, proving the identifiers are populated before
// transition and the original conversation is resumed afterward.
func TestInterfaceTransitionFreshTUISessionResumesAfterHookCapture(t *testing.T) {
	manager, store, _, chat, _ := newTransitionManager(t, domain.SessionModeTUI)
	codexHome := t.TempDir()
	t.Setenv("CODEX_HOME", codexHome)
	manager.agents = singleAgent{agent: codexagent.New()}

	id := "019fc430-1234-7abc-8def-0123456789ab"
	rec := store.sessions["session-1"]
	rec.Harness = domain.HarnessCodex
	rec.Metadata.AgentSessionID = ""
	store.sessions["session-1"] = rec

	rec = store.sessions["session-1"]
	rec.Metadata.AgentSessionID = id
	store.sessions["session-1"] = rec

	preRec, ok, err := store.GetSession(context.Background(), "session-1")
	if err != nil || !ok {
		t.Fatalf("read pre-transition session: %v %v", err, ok)
	}
	if preRec.Metadata.AgentSessionID != id {
		t.Fatalf("pre-transition AgentSessionID = %q, want %q (hook capture failed)",
			preRec.Metadata.AgentSessionID, id)
	}

	rolloutDir := filepath.Join(codexHome, "sessions", "2026", "08", "08")
	if err := os.MkdirAll(rolloutDir, 0o755); err != nil {
		t.Fatal(err)
	}
	rollout := filepath.Join(rolloutDir, "rollout-2026-08-08T10-00-00-"+id+".jsonl")
	if err := os.WriteFile(rollout, []byte("{\"type\":\"session_meta\"}\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	transition, err := manager.StartInterfaceTransition(context.Background(), "session-1", domain.SessionModeChat, domain.SessionInterfaceTransitionDrain, domain.SessionInterfaceTransitionHistoryStrict)

	if err != nil {
		t.Fatal(err)
	}
	settled := awaitTransition(t, store, transition.ID)
	if settled.Phase != domain.SessionInterfaceTransitionCompleted {
		t.Fatalf("phase = %s, error = %s", settled.Phase, settled.ErrorDetail)
	}
	if settled.NativeConversationID != id {
		t.Fatalf("native conversation = %q, want %q (transition did not resume the captured id)",
			settled.NativeConversationID, id)
	}
	if chat.start.ProviderConversationID != id {
		t.Fatalf("Chat resumed %q, want persisted Codex rollout %q (fresh-started instead of resuming)",
			chat.start.ProviderConversationID, id)
	}
}
