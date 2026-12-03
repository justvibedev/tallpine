package sessionmanager

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
)

func TestChatSpawnCapabilityFailurePreventsControllerStart(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		issue      browserCapabilityIssue
		persistErr error
	}{
		{name: "issuer error", issue: browserCapabilityIssue{err: errors.New("entropy unavailable")}},
		{name: "empty token", issue: browserCapabilityIssue{verifier: "verifier"}},
		{name: "empty verifier", issue: browserCapabilityIssue{token: "token"}},
		{name: "verifier persistence", issue: browserCapabilityIssue{token: "token", verifier: "verifier"}, persistErr: errors.New("database unavailable")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			launcher := &recordingLauncher{}
			mgr, store, runtime := newChatManager(launcher)
			mgr.browserCapabilities = &scriptedBrowserCapabilities{issues: []browserCapabilityIssue{tt.issue}}
			store.updateBrowserCapabilityVerifierErr = tt.persistErr

			_, _, _, err := mgr.Spawn(context.Background(), ports.SpawnConfig{
				ProjectID:     chatTestProject,
				Kind:          domain.KindWorker,
				Harness:       domain.HarnessCodex,
				RequestedMode: domain.SessionModeChat,
			})
			if !errors.Is(err, ErrSpawnBrowser) {
				t.Fatalf("Spawn error = %v, want ErrSpawnBrowser", err)
			}
			if len(launcher.started) != 0 || runtime.created != 0 {
				t.Fatalf("failed capability started controller/runtime: chat=%d runtime=%d",
					len(launcher.started), runtime.created)
			}
			for _, session := range store.sessions {
				if !session.IsTerminated {
					t.Fatalf("capability failure left session %s live", session.ID)
				}
			}
		})
	}
}

// A controller that fails to start must leave nothing running and no live row.
func TestChatSpawnRollsBackWhenControllerFailsToStart(t *testing.T) {
	t.Parallel()

	mgr, store, runtime := newChatManager(&recordingLauncher{startErr: errors.New("app-server exited")})

	_, _, _, err := mgr.Spawn(context.Background(), ports.SpawnConfig{
		ProjectID:     chatTestProject,
		Kind:          domain.KindWorker,
		Harness:       domain.HarnessCodex,
		RequestedMode: domain.SessionModeChat,
	})
	if err == nil {
		t.Fatal("expected a failed controller start to fail the spawn")
	}
	if runtime.created != 0 {
		t.Error("a failed chat spawn created a terminal runtime")
	}

	sessions, listErr := store.ListAllSessions(context.Background())
	if listErr != nil {
		t.Fatalf("list sessions: %v", listErr)
	}
	for _, session := range sessions {
		if !session.IsTerminated {
			t.Errorf("session %s left live after a failed chat spawn", session.ID)
		}
	}
}

func TestChatSpawn_RollbackGivesEachCleanupStepAFreshDeadline(t *testing.T) {
	previousBudget := spawnRollbackBudget
	spawnRollbackBudget = 10 * time.Millisecond
	t.Cleanup(func() { spawnRollbackBudget = previousBudget })

	spawnCtx, cancel := context.WithCancel(context.Background())
	launcher := &deadlineConsumingChatLauncher{
		recordingLauncher: &recordingLauncher{},
		cancel:            cancel,
	}
	mgr, st, _ := newChatManager(launcher)
	ws := mgr.workspace.(*fakeWorkspace)

	_, _, _, err := mgr.Spawn(spawnCtx, ports.SpawnConfig{
		ProjectID:     chatTestProject,
		Kind:          domain.KindWorker,
		Harness:       domain.HarnessCodex,
		Prompt:        "fix the button",
		RequestedMode: domain.SessionModeChat,
	})
	if !errors.Is(err, context.DeadlineExceeded) || !errors.Is(err, ErrSpawnDeliverPrompt) {
		t.Fatalf("Spawn err = %v, want prompt delivery deadline", err)
	}
	if ws.destroyed != 1 {
		t.Fatalf("workspace destroyed = %d, want 1", ws.destroyed)
	}
	if ws.destroyCtxErr != nil {
		t.Fatalf("workspace cleanup inherited exhausted chat shutdown deadline: %v", ws.destroyCtxErr)
	}
	if !st.sessions["mer-1"].IsTerminated {
		t.Fatal("session row was not terminated after chat shutdown exhausted its deadline")
	}
}

// TestChatSpawnInstallsAgentHooksBeforeControllerStart is the regression test
// for the standing-instruction delivery gap: fresh Chat sessions used to start
// the controller without ever installing the adapter'"'"'s workspace hooks, so
// Command Code'"'"'s SessionStart hook (which injects the prompt file) was absent
// and the session ran with no Tallpine role or coordination instructions.
func TestChatSpawnInstallsAgentHooksBeforeControllerStart(t *testing.T) {
	t.Parallel()

	for _, kind := range []domain.SessionKind{domain.KindWorker, domain.KindOrchestrator} {
		t.Run(string(kind), func(t *testing.T) {
			dataDir := t.TempDir()
			wsDir := t.TempDir()
			launcher := &recordingLauncher{}
			hooks := &hookRecordingAgent{}
			st := newFakeStore()
			st.projects["mer"] = domain.ProjectRecord{ID: "mer", Config: testRoleAgents()}
			mgr := New(Deps{
				Runtime:   &fakeRuntime{},
				Agents:    testAgentRegistry{domain.AgentHarness("command-code"): hooks},
				Workspace: &fakeWorkspace{path: wsDir},
				Store:     st,
				Messenger: &fakeMessenger{},
				Chat:      launcher,
				Lifecycle: &fakeLCM{store: st},
				DataDir:   dataDir,
				LookPath:  func(string) (string, error) { return "/bin/true", nil },
			})

			hooksAtStart := -1
			launcher.beforeStart = func(ChatStart) {
				hooksAtStart = len(hooks.hookCalls)
			}
			rec, _, _, err := mgr.Spawn(context.Background(), ports.SpawnConfig{
				ProjectID:     chatTestProject,
				Kind:          kind,
				Harness:       domain.AgentHarness("command-code"),
				Prompt:        "say hi",
				RequestedMode: domain.SessionModeChat,
			})
			if err != nil {
				t.Fatalf("Spawn: %v", err)
			}
			if len(hooks.hookCalls) != 1 {
				t.Fatalf("hook installs = %d, want 1", len(hooks.hookCalls))
			}
			if hooksAtStart != 1 {
				t.Fatalf("hooks installed at controller start = %d, want 1: hooks must land before the provider starts", hooksAtStart)
			}
			got := hooks.hookCalls[0]
			if got.WorkspacePath != wsDir {
				t.Errorf("hook workspace = %q, want %q", got.WorkspacePath, wsDir)
			}
			if got.SystemPrompt == "" {
				t.Error("hook install carried no system prompt; SessionStart would inject nothing")
			}
			if got.SystemPromptFile == "" {
				t.Error("hook install carried no system prompt file")
			} else if data, err := os.ReadFile(got.SystemPromptFile); err != nil || !strings.Contains(string(data), got.SystemPrompt) {
				t.Errorf("system prompt file %q missing the installed prompt (err=%v)", got.SystemPromptFile, err)
			}
			if len(launcher.started) != 1 {
				t.Fatalf("started %d controllers, want 1", len(launcher.started))
			}
			_ = rec
		})
	}
}

func TestChatSpawnFailsWhenHookInstallFails(t *testing.T) {
	t.Parallel()

	launcher := &recordingLauncher{}
	hooks := &hookRecordingAgent{hookErr: errors.New("disk read-only")}
	st := newFakeStore()
	st.projects["mer"] = domain.ProjectRecord{ID: "mer", Config: testRoleAgents()}
	mgr := New(Deps{
		Runtime:   &fakeRuntime{},
		Agents:    testAgentRegistry{domain.AgentHarness("command-code"): hooks},
		Workspace: &fakeWorkspace{path: t.TempDir()},
		Store:     st,
		Messenger: &fakeMessenger{},
		Chat:      launcher,
		Lifecycle: &fakeLCM{store: st},
		DataDir:   t.TempDir(),
		LookPath:  func(string) (string, error) { return "/bin/true", nil },
	})

	_, _, _, err := mgr.Spawn(context.Background(), ports.SpawnConfig{
		ProjectID:     chatTestProject,
		Kind:          domain.KindWorker,
		Harness:       domain.AgentHarness("command-code"),
		Prompt:        "say hi",
		RequestedMode: domain.SessionModeChat,
	})
	if !errors.Is(err, ErrSpawnPrepare) {
		t.Fatalf("Spawn err = %v, want %v", err, ErrSpawnPrepare)
	}
	if len(launcher.started) != 0 {
		t.Fatalf("started %d controllers after hook failure, want 0", len(launcher.started))
	}
}
