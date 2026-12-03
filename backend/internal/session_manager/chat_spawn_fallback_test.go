package sessionmanager

import (
	"context"
	"errors"
	"testing"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
)

// An unsupported chat request must be refused before anything durable exists: no
// session row, no worktree, nothing to clean up.
func TestChatSpawnRejectedBeforeDurableStateWhenUnsupported(t *testing.T) {
	t.Parallel()

	mgr, store, _ := newChatManager(&recordingLauncher{preflightErr: ports.ErrChatUnsupported})
	launcher := mgr.chat.(*recordingLauncher)

	_, _, _, err := mgr.Spawn(context.Background(), ports.SpawnConfig{
		ProjectID:     chatTestProject,
		Kind:          domain.KindWorker,
		Harness:       domain.HarnessCodex,
		Prompt:        "do the thing",
		RequestedMode: domain.SessionModeChat,
	})
	if !errors.Is(err, ports.ErrChatUnsupported) {
		t.Fatalf("err = %v, want ErrChatUnsupported", err)
	}

	sessions, listErr := store.ListAllSessions(context.Background())
	if listErr != nil {
		t.Fatalf("list sessions: %v", listErr)
	}
	if len(sessions) != 0 {
		t.Fatalf("a refused chat spawn left %d session rows behind", len(sessions))
	}
	if len(launcher.started) != 0 {
		t.Error("a refused preflight still started a controller")
	}
}

// Chat mode with no launcher wired must fail, never silently become a TUI session
// in a terminal the user did not ask for.
func TestChatSpawnWithoutLauncherIsRefusedNotDowngraded(t *testing.T) {
	t.Parallel()

	mgr, _, runtime := newChatManager(nil)

	_, _, _, err := mgr.Spawn(context.Background(), ports.SpawnConfig{
		ProjectID:     chatTestProject,
		Kind:          domain.KindWorker,
		Harness:       domain.HarnessCodex,
		RequestedMode: domain.SessionModeChat,
	})
	if !errors.Is(err, ports.ErrChatUnsupported) {
		t.Fatalf("err = %v, want ErrChatUnsupported", err)
	}
	if runtime.created != 0 {
		t.Fatalf("a refused chat spawn created %d runtimes — it downgraded to TUI", runtime.created)
	}
}

func TestDefaultChatSpawnFallsBackToTUIWhenUnavailable(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name            string
		withoutLauncher bool
		preflightErr    error
	}{
		{name: "launcher not configured", withoutLauncher: true},
		{name: "harness unsupported", preflightErr: ports.ErrChatUnsupported},
		{name: "driver unavailable", preflightErr: ports.ErrChatDriverUnavailable},
		{name: "driver incompatible", preflightErr: ports.ErrChatDriverIncompatible},
		{name: "authentication required", preflightErr: ports.ErrChatAuthRequired},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			launcher := &recordingLauncher{preflightErr: tt.preflightErr}
			var chat ChatLauncher = launcher
			if tt.withoutLauncher {
				chat = nil
			}
			mgr, _, runtime := newChatManager(chat)
			mgr.defaults = fixedSessionModeDefaults(domain.SessionModeChat)

			rec, _, _, err := mgr.Spawn(context.Background(), ports.SpawnConfig{
				ProjectID: chatTestProject,
				Kind:      domain.KindWorker,
				Harness:   domain.HarnessCodex,
			})
			if err != nil {
				t.Fatalf("Spawn: %v", err)
			}
			if rec.Mode != domain.SessionModeTUI {
				t.Fatalf("mode = %q, want TUI fallback", rec.Mode)
			}
			if runtime.created == 0 {
				t.Fatal("TUI fallback created no terminal runtime")
			}
			if len(launcher.started) != 0 {
				t.Fatalf("fallback started %d Chat controllers, want 0", len(launcher.started))
			}
		})
	}
}

func TestDefaultChatSpawnFallbackSkipsChatTuningResolution(t *testing.T) {
	t.Parallel()

	launcher := &recordingLauncher{preflightErr: ports.ErrChatDriverUnavailable}
	mgr, store, runtime := newChatManager(launcher)
	mgr.defaults = fixedSessionModeDefaults(domain.SessionModeChat)
	mgr.modelCatalog = tuningCatalog{err: errors.New("model discovery unavailable")}
	project := store.projects[string(chatTestProject)]
	project.Config.Worker.AgentConfig.Effort = "high"
	store.projects[string(chatTestProject)] = project

	rec, _, _, err := mgr.Spawn(context.Background(), ports.SpawnConfig{
		ProjectID: chatTestProject,
		Kind:      domain.KindWorker,
		Harness:   domain.HarnessCodex,
	})
	if err != nil {
		t.Fatalf("Spawn: %v", err)
	}
	if rec.Mode != domain.SessionModeTUI {
		t.Fatalf("mode = %q, want TUI fallback", rec.Mode)
	}
	if runtime.created == 0 {
		t.Fatal("TUI fallback created no terminal runtime")
	}
	if len(launcher.started) != 0 {
		t.Fatalf("fallback started %d Chat controllers, want 0", len(launcher.started))
	}
}

func TestDefaultChatSpawnReturnsUnexpectedPreflightError(t *testing.T) {
	t.Parallel()

	preflightErr := errors.New("probe state corrupted")
	launcher := &recordingLauncher{preflightErr: preflightErr}
	mgr, store, runtime := newChatManager(launcher)
	mgr.defaults = fixedSessionModeDefaults(domain.SessionModeChat)

	_, _, _, err := mgr.Spawn(context.Background(), ports.SpawnConfig{
		ProjectID: chatTestProject,
		Kind:      domain.KindWorker,
		Harness:   domain.HarnessCodex,
	})
	if !errors.Is(err, preflightErr) {
		t.Fatalf("Spawn error = %v, want unexpected preflight error", err)
	}
	if runtime.created != 0 {
		t.Fatalf("unexpected preflight failure created %d terminal runtimes, want 0", runtime.created)
	}
	sessions, listErr := store.ListAllSessions(context.Background())
	if listErr != nil {
		t.Fatalf("list sessions: %v", listErr)
	}
	if len(sessions) != 0 {
		t.Fatalf("unexpected preflight failure left %d session rows, want 0", len(sessions))
	}
}

func TestDefaultChatSpawnUsesChatWhenAvailable(t *testing.T) {
	t.Parallel()

	launcher := &recordingLauncher{}
	mgr, store, runtime := newChatManager(launcher)
	mgr.defaults = fixedSessionModeDefaults(domain.SessionModeChat)
	project := store.projects[string(chatTestProject)]
	project.Config.AgentConfig.Permissions = ports.PermissionModeBypassPermissions
	store.projects[string(chatTestProject)] = project

	rec, _, _, err := mgr.Spawn(context.Background(), ports.SpawnConfig{
		ProjectID: chatTestProject,
		Kind:      domain.KindWorker,
		Harness:   domain.HarnessCodex,
	})
	if err != nil {
		t.Fatalf("Spawn: %v", err)
	}
	if rec.Mode != domain.SessionModeChat {
		t.Fatalf("mode = %q, want chat", rec.Mode)
	}
	if runtime.created != 0 {
		t.Fatalf("default Chat spawn created %d terminal runtimes, want 0", runtime.created)
	}
	if len(launcher.preflighted) != 1 || len(launcher.started) != 1 {
		t.Fatalf("default Chat dispatch: preflight=%v started=%d, want one of each",
			launcher.preflighted, len(launcher.started))
	}
	if len(launcher.preflightPermissions) != 1 ||
		launcher.preflightPermissions[0] != ports.PermissionModeBypassPermissions {
		t.Fatalf("preflight permissions = %v, want bypass-permissions", launcher.preflightPermissions)
	}
}

// A TUI spawn must never reach the chat launcher, even when one is wired.
func TestTUISpawnNeverTouchesTheChatLauncher(t *testing.T) {
	t.Parallel()

	launcher := &recordingLauncher{}
	mgr, _, runtime := newChatManager(launcher)

	rec, _, _, err := mgr.Spawn(context.Background(), ports.SpawnConfig{
		ProjectID: chatTestProject,
		Kind:      domain.KindWorker,
		Harness:   domain.HarnessClaudeCode,
		Prompt:    "hello",
		// No requested mode: resolution must land on TUI.
	})
	if err != nil {
		t.Fatalf("Spawn: %v", err)
	}
	if rec.Mode != domain.SessionModeTUI {
		t.Fatalf("mode = %q, want tui when none was requested", rec.Mode)
	}
	if len(launcher.preflighted) != 0 || len(launcher.started) != 0 {
		t.Fatalf("a TUI spawn reached the chat launcher: preflight=%v started=%d",
			launcher.preflighted, len(launcher.started))
	}
	if runtime.created == 0 {
		t.Error("a TUI spawn created no runtime")
	}
}

func TestStartSessionModePrecedence(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name                       string
		kind                       domain.SessionKind
		requested, project, daemon domain.SessionMode
		want                       domain.SessionMode
	}{
		{"explicit beats project", domain.KindWorker, domain.SessionModeTUI, domain.SessionModeChat, domain.SessionModeChat, domain.SessionModeTUI},
		{"project beats daemon", domain.KindWorker, "", domain.SessionModeChat, domain.SessionModeTUI, domain.SessionModeChat},
		{"project tui beats daemon chat", domain.KindWorker, "", domain.SessionModeTUI, domain.SessionModeChat, domain.SessionModeTUI},
		{"unset project falls to daemon", domain.KindWorker, "", "", domain.SessionModeChat, domain.SessionModeChat},
		{"nothing set is tui", domain.KindWorker, "", "", "", domain.SessionModeTUI},
		{"orchestrator stays chat", domain.KindOrchestrator, "", domain.SessionModeTUI, domain.SessionModeTUI, domain.SessionModeChat},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := startSessionMode(tc.kind, tc.requested, tc.project, tc.daemon); got != tc.want {
				t.Fatalf("mode = %q, want %q", got, tc.want)
			}
		})
	}
}
