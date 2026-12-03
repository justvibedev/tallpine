package sessionmanager

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
)

func TestRunBackgroundTaskUsesResolvedWorkerHarnessAndConfig(t *testing.T) {
	t.Parallel()

	launcher := &recordingLauncher{}
	m, st, _ := newChatManager(launcher)
	m.dataDir = t.TempDir()
	project := st.projects[string(chatTestProject)]
	project.Config.Env = map[string]string{"PROJECT_TOKEN": "secret"}
	st.projects[string(chatTestProject)] = project
	rec := domain.SessionRecord{
		ID:        "mer-1",
		ProjectID: chatTestProject,
		Kind:      domain.KindWorker,
		Harness:   domain.AgentHarness("cursor"),
		Metadata: domain.SessionMetadata{
			WorkspacePath: "/ws/mer-1",
			Model:         "selected-model",
			Effort:        "xhigh",
			Permissions:   ports.PermissionModeAcceptEdits,
		},
	}
	st.sessions[rec.ID] = rec

	got, err := m.RunBackgroundTask(context.Background(), rec.ID, "title only", "Fix the renderer")
	if err != nil || got != "Generated title" {
		t.Fatalf("RunBackgroundTask = %q, %v", got, err)
	}
	if len(launcher.background) != 1 {
		t.Fatalf("background calls = %d, want 1", len(launcher.background))
	}
	task := launcher.background[0]
	if launcher.backgroundHarnesses[0] != rec.Harness || task.WorkspacePath == rec.Metadata.WorkspacePath ||
		task.Model != rec.Metadata.Model || task.Effort != "" || task.Permissions != ports.PermissionModeAcceptEdits {
		t.Fatalf("background task = %#v", task)
	}
	if _, err := os.Stat(task.WorkspacePath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("temporary workspace still exists: %v", err)
	}
	if task.SystemPrompt != "title only" || launcher.backgroundPrompts[0] != "Fix the renderer" {
		t.Fatalf("background prompt/env = %#v", task)
	}
	if _, ok := task.Env["PROJECT_TOKEN"]; ok {
		t.Fatalf("background task inherited project secrets: %#v", task.Env)
	}
	if _, ok := task.Env[EnvSessionID]; ok {
		t.Fatalf("background task inherited %s: %#v", EnvSessionID, task.Env)
	}
	if worker := st.sessions[rec.ID]; worker.Metadata.Model != rec.Metadata.Model || worker.Metadata.Effort != rec.Metadata.Effort {
		t.Fatalf("background task changed worker model/effort: %#v", worker.Metadata)
	}
}

func TestBackgroundTaskPermissionsUseWorkspaceSandbox(t *testing.T) {
	t.Parallel()

	if got := backgroundTaskPermissions(domain.HarnessCodex); got != ports.PermissionModeAcceptEdits {
		t.Fatalf("Codex permissions = %q, want accept-edits", got)
	}
}

// Kill must close the controller, not tear down a runtime the session never had.
// A chat controller owns an app-server child process, so skipping this leaks it.
func TestKillClosesTheChatControllerAndTouchesNoRuntime(t *testing.T) {
	t.Parallel()

	launcher := &recordingLauncher{}
	mgr, _, runtime := newChatManager(launcher)
	ctx := context.Background()

	rec, _, _, err := mgr.Spawn(ctx, ports.SpawnConfig{
		ProjectID:     chatTestProject,
		Kind:          domain.KindWorker,
		Harness:       domain.HarnessCodex,
		RequestedMode: domain.SessionModeChat,
	})
	if err != nil {
		t.Fatalf("Spawn: %v", err)
	}

	if _, err := mgr.Kill(ctx, rec.ID); err != nil {
		t.Fatalf("Kill: %v", err)
	}
	if len(launcher.stopped) != 1 || launcher.stopped[0] != rec.ID {
		t.Fatalf("controller not closed on kill: %v", launcher.stopped)
	}
	if runtime.destroyed != 0 {
		t.Errorf("kill destroyed %d runtimes for a session that never had one", runtime.destroyed)
	}
}

// Restore must not cross modes. A chat session resumes its provider conversation
// with the handle it stored; giving it a terminal would hand it a controller it
// was not created with.
func TestRestoreResumesChatRatherThanRelaunchingATerminal(t *testing.T) {
	t.Parallel()

	launcher := &recordingLauncher{}
	mgr, store, runtime := newChatManager(launcher)
	ctx := context.Background()

	rec, _, _, err := mgr.Spawn(ctx, ports.SpawnConfig{
		ProjectID:     chatTestProject,
		Kind:          domain.KindWorker,
		Harness:       domain.HarnessCodex,
		RequestedMode: domain.SessionModeChat,
	})
	if err != nil {
		t.Fatalf("Spawn: %v", err)
	}
	startsAfterSpawn := len(launcher.started)
	runtimeAfterSpawn := runtime.created

	// Simulate a daemon restart: the controller dies and the session is marked
	// terminated with a restore marker, which is the state RestoreAll acts on.
	if _, err := mgr.Kill(ctx, rec.ID); err != nil {
		t.Fatalf("Kill: %v", err)
	}

	stored, _, err := store.GetSession(ctx, rec.ID)
	if err != nil {
		t.Fatalf("GetSession: %v", err)
	}
	if stored.Metadata.ProviderConversationID == "" {
		t.Fatal("spawn stored no provider conversation id; a restart could not resume")
	}

	result, err := mgr.RestoreWithMode(ctx, rec.ID)
	if err != nil {
		t.Fatalf("RestoreWithMode: %v", err)
	}

	if runtime.created != runtimeAfterSpawn {
		t.Errorf("restore created a terminal runtime for a chat session")
	}
	if len(launcher.started) != startsAfterSpawn+1 {
		t.Fatalf("restore did not start a controller: %d starts", len(launcher.started))
	}
	resumed := launcher.started[len(launcher.started)-1]
	if resumed.ProviderConversationID != stored.Metadata.ProviderConversationID {
		t.Errorf("restore passed provider conversation %q, want the stored %q — without it this is a new conversation, not a resume",
			resumed.ProviderConversationID, stored.Metadata.ProviderConversationID)
	}
	// The provider still holds the history, so continuity is native rather than a
	// replayed prompt.
	if result.Mode != RestoreModeNative {
		t.Errorf("restore mode = %q, want native", result.Mode)
	}
}

// `tallpine send` and orchestrator-to-worker relay both go through Manager.Send. A chat
// session has no pane to type into, so without a mode branch the send reached the
// runtime guard and was refused as "missing runtime handles" — which is true of
// the handles and wrong about the session, and left chat workers unreachable by
// Tallpine's own automation.
func TestSendRoutesIntoTheChatConversation(t *testing.T) {
	t.Parallel()

	launcher := &recordingLauncher{}
	mgr, _, runtime := newChatManager(launcher)
	ctx := context.Background()

	rec, _, _, err := mgr.Spawn(ctx, ports.SpawnConfig{
		ProjectID:     chatTestProject,
		Kind:          domain.KindWorker,
		Harness:       domain.HarnessCodex,
		Prompt:        "initial brief",
		RequestedMode: domain.SessionModeChat,
	})
	if err != nil {
		t.Fatalf("Spawn: %v", err)
	}

	if err := mgr.Send(ctx, rec.ID, "relayed from an orchestrator", nil); err != nil {
		t.Fatalf("Send: %v", err)
	}
	if len(launcher.relayed) != 1 || launcher.relayed[0] != "relayed from an orchestrator" {
		t.Fatalf("relayed = %v, want the message routed to the conversation", launcher.relayed)
	}
	// The initial prompt is a different thing and must not be conflated with it.
	if len(launcher.turns) != 1 || launcher.turns[0] != "initial brief" {
		t.Errorf("initial prompt turns = %v", launcher.turns)
	}
	// The terminal path is not merely unused, it is unreachable here: no runtime
	// was ever created for this session, so a send that fell through would have
	// been refused by the runtime guard instead of returning nil above.
	if runtime.created != 0 {
		t.Errorf("chat spawn created %d runtimes", runtime.created)
	}
	for _, options := range []ports.MessageDeliveryOptions{
		{AuthoredByUser: true}, {SenderSessionID: "orchestrator-1"}, {},
	} {
		options.InteractionAt = time.Date(2026, 7, 5, 0, 0, 0, 0, time.UTC)
		for _, key := range []string{"", "outbox-message-1"} {
			handled, err := mgr.sendChat(ctx, rec.ID, "direction", key, options)
			if err != nil || !handled {
				t.Fatalf("sendChat: handled=%v err=%v", handled, err)
			}
			last := len(launcher.relayed) - 1
			if launcher.relayIDs[last] != key || launcher.relayOptions[last] != options {
				t.Fatalf("relay lost delivery key/options: %q %+v", launcher.relayIDs[last], launcher.relayOptions[last])
			}
		}
	}

}

// A terminated chat session cannot receive a message, matching the terminal path.
// The controller is gone; accepting the send would record a message nothing will
// ever deliver.
func TestSendRefusedForTerminatedChatSession(t *testing.T) {
	t.Parallel()

	launcher := &recordingLauncher{}
	mgr, _, _ := newChatManager(launcher)
	ctx := context.Background()

	rec, _, _, err := mgr.Spawn(ctx, ports.SpawnConfig{
		ProjectID:     chatTestProject,
		Kind:          domain.KindWorker,
		Harness:       domain.HarnessCodex,
		RequestedMode: domain.SessionModeChat,
	})
	if err != nil {
		t.Fatalf("Spawn: %v", err)
	}
	if _, err := mgr.Kill(ctx, rec.ID); err != nil {
		t.Fatalf("Kill: %v", err)
	}

	err = mgr.Send(ctx, rec.ID, "too late", nil)
	if !errors.Is(err, ErrTerminated) {
		t.Fatalf("err = %v, want ErrTerminated", err)
	}
	if len(launcher.relayed) != 0 {
		t.Errorf("a terminated session still received %v", launcher.relayed)
	}
}
func TestRunPromptSuggestionTaskPassesForkSourceWithScratchPolicy(t *testing.T) {
	t.Parallel()

	launcher := &suggestionRecordingLauncher{recordingLauncher: &recordingLauncher{}}
	m, st, _ := newChatManager(launcher)
	m.dataDir = t.TempDir()
	rec := domain.SessionRecord{ID: "mer-1", ProjectID: chatTestProject, Kind: domain.KindWorker, Harness: domain.HarnessClaudeCode, Metadata: domain.SessionMetadata{WorkspacePath: "/foreground", Model: "selected-model", Permissions: ports.PermissionModeAuto}}
	st.sessions[rec.ID] = rec
	got, err := m.RunPromptSuggestionTask(t.Context(), rec.ID, "completed-turn", "suggestion only", "Suggest next message")
	if err != nil || got != "Generated title" || launcher.source != rec.ID || launcher.turn != "completed-turn" || len(launcher.background) != 1 {
		t.Fatalf("source=%q turn=%q result=%q err=%v", launcher.source, launcher.turn, got, err)
	}
	cfg := launcher.background[0]
	if launcher.backgroundHarnesses[0] != rec.Harness || cfg.WorkspacePath == rec.Metadata.WorkspacePath || cfg.Model != rec.Metadata.Model || cfg.Permissions != ports.PermissionModeAcceptEdits || cfg.SystemPrompt != "suggestion only" {
		t.Fatalf("suggestion config=%+v", cfg)
	}
	if _, ok := cfg.Env[EnvSessionID]; ok {
		t.Fatal("suggestion inherited foreground hook identity")
	}
	if _, err := os.Stat(cfg.WorkspacePath); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("scratch workspace survived suggestion")
	}
}

// SendWithReceipt must say whether a chat message started a turn or queued behind one.
func TestSendWithReceiptReportsChatDeliveryOutcome(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	for _, tc := range []struct {
		name     string
		launcher func() ChatLauncher
		want     ports.MessageReceipt
	}{
		{"launcher without receipts reports delivered turn id", func() ChatLauncher { return &recordingLauncher{} }, ports.MessageReceipt{Outcome: ports.MessageDelivered, ID: "turn-relay"}},
		{"queued turn", func() ChatLauncher {
			return queuedReceiptLauncher{&recordingLauncher{}, ports.MessageReceipt{Outcome: ports.MessageQueued, ID: "turn-9"}}
		}, ports.MessageReceipt{Outcome: ports.MessageQueued, ID: "turn-9"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mgr, _, _ := newChatManager(tc.launcher())
			rec, _, _, err := mgr.Spawn(ctx, ports.SpawnConfig{
				ProjectID: chatTestProject, Kind: domain.KindWorker, Harness: domain.HarnessCodex, RequestedMode: domain.SessionModeChat,
			})
			if err != nil {
				t.Fatalf("Spawn: %v", err)
			}
			got, err := mgr.SendWithReceipt(ctx, rec.ID, "hello", nil, ports.MessageDeliveryOptions{})
			if err != nil {
				t.Fatalf("SendWithReceipt: %v", err)
			}
			if got != tc.want {
				t.Fatalf("receipt = %+v, want %+v", got, tc.want)
			}
		})
	}
}
