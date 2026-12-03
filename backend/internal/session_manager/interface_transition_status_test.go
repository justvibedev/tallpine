package sessionmanager

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	codexagent "tallpine.eu/tallpine/backend/internal/adapters/agent/codex"
	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
)

func TestInterfaceTransitionStatusHidesSwitchWhenChatUnsupported(t *testing.T) {
	t.Parallel()

	manager, _, _, chat, _ := newTransitionManager(t, domain.SessionModeTUI)
	chat.supportsChat = false

	status, err := manager.InterfaceTransitionStatus(context.Background(), "session-1")
	if err != nil {
		t.Fatalf("InterfaceTransitionStatus: %v", err)
	}
	if status.TargetMode != domain.SessionModeChat {
		t.Fatalf("target mode = %q, want chat", status.TargetMode)
	}
	if status.Supported {
		t.Fatal("expected switch to be unsupported")
	}
	if status.ReasonCode != "CHAT_UNSUPPORTED" {
		t.Fatalf("reasonCode = %q, want CHAT_UNSUPPORTED", status.ReasonCode)
	}
}

func TestInterfaceTransitionStatusHidesChatWhenDriverUnavailable(t *testing.T) {
	t.Parallel()

	manager, _, _, chat, _ := newTransitionManager(t, domain.SessionModeTUI)
	chat.preflightErr = ports.ErrChatDriverUnavailable

	status, err := manager.InterfaceTransitionStatus(context.Background(), "session-1")
	if err != nil {
		t.Fatalf("InterfaceTransitionStatus: %v", err)
	}
	if status.Supported {
		t.Fatal("status offered Chat when its driver cannot launch")
	}
	if status.ReasonCode != "TARGET_UNAVAILABLE" {
		t.Fatalf("reasonCode = %q, want TARGET_UNAVAILABLE", status.ReasonCode)
	}
}

func TestInterfaceTransitionStatusAllowsSwitchToTUIWhenChatUnsupported(t *testing.T) {
	t.Parallel()

	manager, _, _, chat, _ := newTransitionManager(t, domain.SessionModeChat)
	chat.supportsChat = false

	status, err := manager.InterfaceTransitionStatus(context.Background(), "session-1")
	if err != nil {
		t.Fatalf("InterfaceTransitionStatus: %v", err)
	}
	if status.TargetMode != domain.SessionModeTUI {
		t.Fatalf("target mode = %q, want tui", status.TargetMode)
	}
	if status.ReasonCode == "CHAT_UNSUPPORTED" {
		t.Fatal("switching back to TUI should not report CHAT_UNSUPPORTED")
	}
}

func TestInterfaceTransitionRejectsNativeIdentityNotConfirmedByCurrentTUILaunch(t *testing.T) {
	t.Parallel()

	manager, store, _, _, _ := newTransitionManager(t, domain.SessionModeTUI)
	rec := store.sessions["session-1"]
	// MarkSpawned clears this receipt for every new runtime generation. Until a
	// hook from that generation lands, AgentSessionID can only be an old resume
	// hint; it is not proof that the visible TUI is still on that conversation.
	rec.FirstSignalAt = time.Time{}
	rec.Metadata.AgentSessionIDLaunchID = "previous-tui-generation"
	store.sessions["session-1"] = rec

	status, err := manager.InterfaceTransitionStatus(context.Background(), "session-1")
	if err != nil {
		t.Fatalf("InterfaceTransitionStatus: %v", err)
	}
	if status.Supported {
		t.Fatal("stale native identity unexpectedly enabled interface switching")
	}
	if status.ReasonCode != "NATIVE_SESSION_UNVERIFIED" {
		t.Fatalf("reasonCode = %q, want NATIVE_SESSION_UNVERIFIED", status.ReasonCode)
	}
	if _, err := manager.StartInterfaceTransition(
		context.Background(), "session-1", domain.SessionModeChat, domain.SessionInterfaceTransitionDrain, domain.SessionInterfaceTransitionHistoryStrict); err == nil {
		t.Fatal("interface transition started without current-launch native identity proof")
	}
}

func TestInterfaceTransitionChatIdentityDoesNotDependOnTUIHookReceipt(t *testing.T) {
	t.Parallel()

	manager, store, _, _, _ := newTransitionManager(t, domain.SessionModeChat)
	rec := store.sessions["session-1"]
	rec.FirstSignalAt = time.Time{}
	store.sessions["session-1"] = rec

	status, err := manager.InterfaceTransitionStatus(context.Background(), "session-1")
	if err != nil {
		t.Fatalf("InterfaceTransitionStatus: %v", err)
	}
	if !status.Supported {
		t.Fatalf("Chat controller identity should remain supported: %s (%s)", status.Reason, status.ReasonCode)
	}
}

func TestInterfaceTransitionStatusBlocksFreshStartWithoutPositiveTerminalProof(t *testing.T) {
	t.Parallel()

	manager, store, _, _, _ := newTransitionManager(t, domain.SessionModeTUI)
	manager.agents = singleAgent{agent: emptyTransitionAgent{}}
	rec := store.sessions["session-1"]
	rec.Metadata.AgentSessionID = ""
	rec.Metadata.AgentSessionIDLaunchID = ""
	store.sessions["session-1"] = rec

	status, err := manager.InterfaceTransitionStatus(context.Background(), "session-1")
	if err != nil {
		t.Fatalf("InterfaceTransitionStatus: %v", err)
	}
	if status.Supported {
		t.Fatal("history probing alone enabled a fresh handoff without positive current-screen proof")
	}
	if status.ReasonCode != "NATIVE_SESSION_MISSING" {
		t.Fatalf("reasonCode = %q, want NATIVE_SESSION_MISSING", status.ReasonCode)
	}
}

// Regression for #4842: a fresh TUI session has a hook-confirmed native id but
// no transcript on disk yet. Status must agree with start instead of drawing an
// enabled switch that fails with NATIVE_SESSION_MISSING on POST.
func TestInterfaceTransitionStatusBlocksReservedNativeIDWithoutHistoryOrFreshProof(t *testing.T) {
	t.Parallel()

	manager, store, runtime, _, _ := newTransitionManager(t, domain.SessionModeTUI)
	manager.agents = singleAgent{agent: emptyTransitionAgent{}}
	runtime.outputForCall = func(int) string { return ambiguousTerminalOutput }
	rec := store.sessions["session-1"]
	rec.Metadata.AgentSessionID = "native-fresh"
	rec.Metadata.AgentSessionIDLaunchID = rec.Metadata.RuntimeLaunchID
	store.sessions["session-1"] = rec

	status, err := manager.InterfaceTransitionStatus(context.Background(), "session-1")
	if err != nil {
		t.Fatalf("InterfaceTransitionStatus: %v", err)
	}
	if status.Supported {
		t.Fatal("status enabled a switch whose native id has no durable history")
	}
	if status.ReasonCode != "NATIVE_SESSION_MISSING" {
		t.Fatalf("reasonCode = %q, want NATIVE_SESSION_MISSING", status.ReasonCode)
	}
	if _, err := manager.StartInterfaceTransition(
		context.Background(), "session-1", domain.SessionModeChat, domain.SessionInterfaceTransitionDrain,
		domain.SessionInterfaceTransitionHistoryStrict,
	); !errors.Is(err, ErrNativeConversationMissing) {
		t.Fatalf("StartInterfaceTransition error = %v, want ErrNativeConversationMissing", err)
	}
}

func TestInterfaceTransitionStatusAllowsReservedNativeIDWithUntouchedTerminalProof(t *testing.T) {
	t.Parallel()

	manager, store, _, chat, _ := newTransitionManager(t, domain.SessionModeTUI)
	manager.agents = singleAgent{agent: untouchedEmptyTransitionAgent{}}
	rec := store.sessions["session-1"]
	rec.Metadata.AgentSessionID = "native-fresh"
	rec.Metadata.AgentSessionIDLaunchID = rec.Metadata.RuntimeLaunchID
	store.sessions["session-1"] = rec

	status, err := manager.InterfaceTransitionStatus(context.Background(), "session-1")
	if err != nil {
		t.Fatalf("InterfaceTransitionStatus: %v", err)
	}
	if !status.Supported {
		t.Fatalf("untouched terminal should allow a fresh handoff: %s (%s)", status.Reason, status.ReasonCode)
	}
	transition, err := manager.StartInterfaceTransition(
		context.Background(), "session-1", domain.SessionModeChat, domain.SessionInterfaceTransitionDrain,
		domain.SessionInterfaceTransitionHistoryStrict,
	)
	if err != nil {
		t.Fatalf("StartInterfaceTransition: %v", err)
	}
	if transition.NativeConversationID != "" {
		t.Fatalf("fresh handoff carried native id %q, want empty", transition.NativeConversationID)
	}
	settled := awaitTransition(t, store, transition.ID)
	if settled.Phase != domain.SessionInterfaceTransitionCompleted {
		t.Fatalf("phase = %s, error = %s", settled.Phase, settled.ErrorDetail)
	}
	if chat.start.ProviderConversationID != "" {
		t.Fatalf("fresh handoff resumed provider conversation %q", chat.start.ProviderConversationID)
	}
}

func TestInterfaceTransitionStatusBlocksFreshStartWhenConversationMetadataExists(t *testing.T) {
	t.Parallel()

	manager, store, runtime, _, _ := newTransitionManager(t, domain.SessionModeTUI)
	manager.agents = singleAgent{agent: codexagent.New()}
	runtime.outputForCall = func(int) string {
		return "╭────────────────────────╮\n" +
			"│ >_ OpenAI Codex (v0.147.0) │\n" +
			"╰────────────────────────╯\n\n" +
			"Tip: Try the Desktop app.\n\n" +
			"\x1b[1m›\x1b[0m \x1b[2mSummarize recent commits\x1b[0m\n\n" +
			"gpt-5.6-sol low · /ws/session-1\n"
	}
	rec := store.sessions["session-1"]
	rec.Harness = domain.HarnessCodex
	rec.Metadata.AgentSessionID = ""
	rec.Metadata.AgentSessionIDLaunchID = ""
	rec.Metadata.LatestUserPrompt = "implement the feature"
	store.sessions["session-1"] = rec

	status, err := manager.InterfaceTransitionStatus(context.Background(), "session-1")
	if err != nil {
		t.Fatalf("InterfaceTransitionStatus: %v", err)
	}
	if status.Supported {
		t.Fatal("expected switch to be blocked when conversation history exists but native id is empty")
	}
	if status.ReasonCode != "NATIVE_SESSION_MISSING" {
		t.Fatalf("reasonCode = %q, want NATIVE_SESSION_MISSING", status.ReasonCode)
	}
}

type failingProbeTransitionAgent struct{ transitionAgent }

func (failingProbeTransitionAgent) NativeConversationExists(context.Context, ports.SessionRef, string, map[string]string) (bool, error) {
	return false, errors.New("transcript root unreadable")
}

func TestInterfaceTransitionStatusReportsUnverifiedWhenInspectionFails(t *testing.T) {
	t.Parallel()

	manager, store, _, _, _ := newTransitionManager(t, domain.SessionModeTUI)
	manager.agents = singleAgent{agent: failingProbeTransitionAgent{}}
	rec := store.sessions["session-1"]
	rec.Metadata.AgentSessionID = "native-fresh"
	rec.Metadata.AgentSessionIDLaunchID = rec.Metadata.RuntimeLaunchID
	store.sessions["session-1"] = rec

	status, err := manager.InterfaceTransitionStatus(context.Background(), "session-1")
	if err != nil {
		t.Fatalf("InterfaceTransitionStatus: %v", err)
	}
	if status.Supported {
		t.Fatal("status enabled a switch whose readiness could not be inspected")
	}
	if status.ReasonCode != "NATIVE_SESSION_UNVERIFIED" {
		t.Fatalf("reasonCode = %q, want NATIVE_SESSION_UNVERIFIED", status.ReasonCode)
	}
	if _, err := manager.StartInterfaceTransition(
		context.Background(), "session-1", domain.SessionModeChat, domain.SessionInterfaceTransitionDrain,
		domain.SessionInterfaceTransitionHistoryStrict,
	); err == nil || !strings.Contains(err.Error(), "transcript root unreadable") {
		t.Fatalf("StartInterfaceTransition error = %v, want inspection failure", err)
	}
}
