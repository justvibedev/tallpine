package chat_test

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"sync"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
	chatsvc "tallpine.eu/tallpine/backend/internal/service/chat"
)

func TestControllerReadyRunsBeforeStreamProjection(t *testing.T) {
	t.Parallel()

	st := openStore(t)
	conv := newFakeConversation()
	if err := conv.Close(); err != nil {
		t.Fatalf("close provider stream: %v", err)
	}
	activity := &recordingActivity{}
	ready := false
	svc := chatsvc.New(chatsvc.Options{
		Store: st, Sessions: st,
		Drivers:  fakeRegistry{driver: fakeDriver{conv: conv}},
		Activity: activity,
		Log:      slog.New(slog.DiscardHandler),
		NewID:    func() string { return "controller-ready-id" },
	})

	controller, err := svc.Start(context.Background(), chatsvc.StartConfig{
		SessionID: testSession, ProjectID: testProject, Harness: domain.HarnessCodex,
		WorkspacePath: t.TempDir(), ControllerGeneration: "reserved-generation",
		ControllerReady: func(started chatsvc.StartResult) (chatsvc.ControllerCommit, error) {
			if signals := activity.snapshot(); len(signals) != 0 {
				t.Fatalf("provider events projected before controller-ready commit: %+v", signals)
			}
			if started.ProviderConversationID == "" || started.ControllerGeneration != "reserved-generation" {
				t.Fatalf("controller-ready result = %+v", started)
			}
			ready = true
			return chatsvc.ControllerCommit{Conversation: started.Conversation}, nil
		},
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	controller.Wait()
	if !ready {
		t.Fatal("controller-ready callback was not called")
	}
	for _, signal := range activity.snapshot() {
		if signal.State == domain.ActivityExited && signal.Event == "chat.controller.stopped" {
			return
		}
	}
	t.Fatalf("stream closure was not projected after controller-ready: %+v", activity.snapshot())
}

func TestSwitchControllerReadyLeavesSourceGenerationForAtomicActivation(t *testing.T) {
	t.Parallel()

	st := openStore(t)
	ctx := context.Background()
	record, found, err := st.GetSession(ctx, testSession)
	if err != nil || !found {
		t.Fatalf("get source Chat session: found=%v err=%v", found, err)
	}
	record.Harness = domain.HarnessClaudeCode
	record.Metadata.ProviderConversationID = "source-provider"
	record.Metadata.ControllerGeneration = "source-generation"
	if err := st.UpdateSession(ctx, record); err != nil {
		t.Fatalf("seed source Chat owner: %v", err)
	}

	conv := newFakeConversation()
	readyErr := errors.New("stop after source-generation assertion")
	svc := chatsvc.New(chatsvc.Options{
		Store: st, Sessions: st,
		Drivers:  fakeRegistry{driver: fakeDriver{conv: conv}},
		Activity: &recordingActivity{}, Log: slog.New(slog.DiscardHandler),
		NewID: func() string { return "switch-controller-ready" },
	})

	_, err = svc.Start(ctx, chatsvc.StartConfig{
		SessionID: testSession, ProjectID: testProject, Harness: domain.HarnessCodex,
		WorkspacePath: t.TempDir(), ProviderScopeID: "switch-1:provider",
		ControllerGeneration: "target-generation",
		ControllerReady: func(chatsvc.StartResult) (chatsvc.ControllerCommit, error) {
			current, found, readErr := st.GetSession(ctx, testSession)
			if readErr != nil || !found {
				t.Fatalf("get owner in ControllerReady: found=%v err=%v", found, readErr)
			}
			if current.Metadata.ControllerGeneration != "source-generation" {
				t.Fatalf("ControllerReady preclaimed generation %q, want source-generation", current.Metadata.ControllerGeneration)
			}
			return chatsvc.ControllerCommit{}, readyErr
		},
	})
	if !errors.Is(err, readyErr) {
		t.Fatalf("Start error = %v, want ControllerReady assertion failure", err)
	}
}

func TestControllerReadyDurableSettingsRefreshBeforeFirstDispatch(t *testing.T) {
	t.Parallel()

	st := openStore(t)
	ctx := context.Background()
	now := time.Date(2026, 8, 18, 12, 0, 0, 0, time.UTC)
	conversation, err := st.CreateConversation(
		ctx, "switch-settings-conversation", domain.ConversationScopeProject,
		testProject, testSession, now,
	)
	if err != nil {
		t.Fatalf("CreateConversation: %v", err)
	}
	if err := st.SetConversationSettings(ctx, conversation.ID, domain.ConversationSettings{
		Model: "source-provider-model", ReasoningEffort: "high",
		ApprovalMode: domain.PermissionModeAcceptEdits,
	}, now); err != nil {
		t.Fatalf("seed source settings: %v", err)
	}

	conv := newFakeConversation()
	nextID := 0
	svc := chatsvc.New(chatsvc.Options{
		Store: st, Sessions: st,
		Drivers: fakeRegistry{driver: fakeDriver{conv: conv}},
		Log:     slog.New(slog.DiscardHandler),
		NewID: func() string {
			nextID++
			return fmt.Sprintf("switch-settings-%d", nextID)
		},
	})
	t.Cleanup(func() { _ = svc.Stop(context.Background(), testSession) })

	controller, err := svc.Start(ctx, chatsvc.StartConfig{
		SessionID: testSession, ProjectID: testProject, Harness: domain.HarnessCodex,
		WorkspacePath: t.TempDir(), ControllerGeneration: "target-generation",
		ControllerReady: func(started chatsvc.StartResult) (chatsvc.ControllerCommit, error) {
			if err := st.SetConversationSettings(ctx, conversation.ID, domain.ConversationSettings{
				ApprovalMode: domain.PermissionModeAcceptEdits,
			}, now.Add(time.Second)); err != nil {
				return chatsvc.ControllerCommit{}, err
			}
			committed := started.Conversation
			committed.Settings = domain.ConversationSettings{ApprovalMode: domain.PermissionModeAcceptEdits}
			committed.UpdatedAt = now.Add(time.Second)
			return chatsvc.ControllerCommit{Conversation: committed}, nil
		},
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if _, err := controller.Send(ctx, ports.ChatUserMessage{
		Text: "continue the handoff", ClientMessageID: "activation-message",
		Origin: domain.MessageOriginAutomation,
	}); err != nil {
		t.Fatalf("Send activation: %v", err)
	}

	sent := conv.sentMessages()
	if len(sent) != 1 {
		t.Fatalf("sent messages = %d, want 1", len(sent))
	}
	if sent[0].Settings.Model != "" || sent[0].Settings.Effort != "" ||
		sent[0].Settings.Approval != domain.PermissionModeAcceptEdits {
		t.Fatalf("activation settings = %+v, want target defaults with preserved approval", sent[0].Settings)
	}
}

// TestSetConfigOptionPersistsModelBeforeRouting covers the other model-change
// route: provider-owned pickers like Claude Code's model menu go through the
// config-options PATCH, which calls SetSettings directly. The pick must land on
// the session's durable metadata the same way a turn-settings model change does
// (#4893 follow-up), or a later TUI rebuild resumes with the stale model.
func TestSetConfigOptionPersistsModelBeforeRouting(t *testing.T) {
	t.Parallel()

	st := openStore(t)
	ctx := context.Background()
	conv := &configOptionConversation{fakeConversation: newFakeConversation()}
	var (
		logMu sync.Mutex
		log   []string
	)
	svc := chatsvc.New(chatsvc.Options{
		Store: st, Sessions: st,
		Drivers: fakeRegistry{driver: fakeDriver{conv: conv}},
		Log:     slog.New(slog.DiscardHandler),
		NewID:   func() string { return "config-option-model-id" },
		OnModelChanged: func(id domain.SessionID, model string) {
			logMu.Lock()
			defer logMu.Unlock()
			log = append(log, string(id)+":"+model)
		},
	})
	t.Cleanup(func() { _ = svc.Stop(ctx, testSession) })
	if _, err := svc.Start(ctx, chatsvc.StartConfig{
		SessionID: testSession, ProjectID: testProject, Harness: domain.HarnessCodex,
		WorkspacePath: t.TempDir(),
	}); err != nil {
		t.Fatalf("Start: %v", err)
	}

	// Picking a model through the config-options route persists it.
	options, err := svc.SetConfigOption(ctx, testSession, "model", ports.ChatConfigOptionValue{Select: "5.6-haiku"})
	if err != nil {
		t.Fatalf("SetConfigOption: %v", err)
	}
	if len(options) == 0 || options[0].Current.Select != "5.6-haiku" {
		t.Fatalf("post-change catalog = %+v, want the picked model", options)
	}
	if !reflect.DeepEqual(log, []string{string(testSession) + ":5.6-haiku"}) {
		t.Fatalf("model persistence log = %v, want [%s:5.6-haiku]", log, testSession)
	}

	// Re-applying the same selection is a no-op.
	if _, err := svc.SetConfigOption(ctx, testSession, "model", ports.ChatConfigOptionValue{Select: "5.6-haiku"}); err != nil {
		t.Fatalf("SetConfigOption (same): %v", err)
	}
	if !reflect.DeepEqual(log, []string{string(testSession) + ":5.6-haiku"}) {
		t.Fatalf("model persistence log after no-op = %v, want unchanged", log)
	}

	// A later pick through the same route supersedes the earlier one.
	if _, err := svc.SetConfigOption(ctx, testSession, "model", ports.ChatConfigOptionValue{Select: "5.6-sonnet"}); err != nil {
		t.Fatalf("SetConfigOption (sonnet): %v", err)
	}
	if !reflect.DeepEqual(log, []string{string(testSession) + ":5.6-haiku", string(testSession) + ":5.6-sonnet"}) {
		t.Fatalf("model persistence log = %v, want haiku then sonnet", log)
	}
}

// TestSetTurnSettingsPersistsModelBeforeRouting is the regression for the
// ChatUI ↔ TUI model-persistence bug (#4893). A model the user picks in ChatUI
// must be recorded on the session BEFORE the next prompt routes, so that when
// ChatUI later hands off to TUI, the rebuilt terminal resumes with the same
// model instead of reverting to the project default. The conversation row is
// the chat-side source of truth already; this pins the extra session metadata
// write that makes the choice visible to the TUI rebuild.
func TestSetTurnSettingsPersistsModelBeforeRouting(t *testing.T) {
	t.Parallel()

	st := openStore(t)
	ctx := context.Background()
	conv := newFakeConversation()
	var (
		logMu sync.Mutex
		log   []string
	)
	svc := chatsvc.New(chatsvc.Options{
		Store: st, Sessions: st,
		Drivers: fakeRegistry{driver: fakeDriver{conv: conv}},
		Log:     slog.New(slog.DiscardHandler),
		NewID:   func() string { return "persist-model-id" },
		// Production wires this to the session manager, which writes the model onto
		// the session's durable metadata before the next turn routes.
		OnModelChanged: func(id domain.SessionID, model string) {
			logMu.Lock()
			defer logMu.Unlock()
			log = append(log, string(id)+":"+model)
		},
	})
	t.Cleanup(func() { _ = svc.Stop(ctx, testSession) })
	if _, err := svc.Start(ctx, chatsvc.StartConfig{
		SessionID: testSession, ProjectID: testProject, Harness: domain.HarnessCodex,
		WorkspacePath: t.TempDir(),
	}); err != nil {
		t.Fatalf("Start: %v", err)
	}

	// A model change is persisted immediately (before the next prompt routes).
	if _, err := svc.SetTurnSettings(ctx, testSession, domain.ConversationSettings{Model: "5.6-luna"}); err != nil {
		t.Fatalf("SetTurnSettings (luna): %v", err)
	}
	if !reflect.DeepEqual(log, []string{string(testSession) + ":5.6-luna"}) {
		t.Fatalf("model persistence log = %v, want [%s:5.6-luna]", log, testSession)
	}

	// Re-selecting the same model is a no-op: no redundant session write.
	if _, err := svc.SetTurnSettings(ctx, testSession, domain.ConversationSettings{Model: "5.6-luna"}); err != nil {
		t.Fatalf("SetTurnSettings (same): %v", err)
	}
	if !reflect.DeepEqual(log, []string{string(testSession) + ":5.6-luna"}) {
		t.Fatalf("model persistence log after no-op = %v, want unchanged", log)
	}

	// A later change to another model lands too, so the TUI rebuild picks up the
	// most recent choice rather than the first one.
	if _, err := svc.SetTurnSettings(ctx, testSession, domain.ConversationSettings{Model: "5.6-full"}); err != nil {
		t.Fatalf("SetTurnSettings (full): %v", err)
	}
	if !reflect.DeepEqual(log, []string{string(testSession) + ":5.6-luna", string(testSession) + ":5.6-full"}) {
		t.Fatalf("model persistence log = %v, want luna then full", log)
	}

	// Clearing the override must clear session metadata for a later TUI rebuild.
	if _, err := svc.SetTurnSettings(ctx, testSession, domain.ConversationSettings{}); err != nil {
		t.Fatalf("SetTurnSettings (clear): %v", err)
	}
	if !reflect.DeepEqual(log, []string{string(testSession) + ":5.6-luna", string(testSession) + ":5.6-full", string(testSession) + ":"}) {
		t.Fatalf("model persistence log = %v, want model override cleared", log)
	}
}

func TestControllerReadyDoesNotDependOnAFalliblePostCommitRead(t *testing.T) {
	t.Parallel()

	st := openStore(t)
	ctx := context.Background()
	now := time.Date(2026, 8, 18, 13, 0, 0, 0, time.UTC)
	conversation, err := st.CreateConversation(
		ctx, "switch-commit-conversation", domain.ConversationScopeProject,
		testProject, testSession, now,
	)
	if err != nil {
		t.Fatalf("CreateConversation: %v", err)
	}
	if err := st.SetConversationSettings(ctx, conversation.ID, domain.ConversationSettings{
		Model: "source-provider-model", ReasoningEffort: "high",
		ApprovalMode: domain.PermissionModeAcceptEdits,
	}, now); err != nil {
		t.Fatalf("seed source settings: %v", err)
	}

	guardedStore := &failConversationReadStore{Store: st}
	conv := newFakeConversation()
	svc := chatsvc.New(chatsvc.Options{
		Store: guardedStore, Sessions: st,
		Drivers: fakeRegistry{driver: fakeDriver{conv: conv}},
		Log:     slog.New(slog.DiscardHandler),
		NewID:   func() string { return "post-commit-read-id" },
	})
	t.Cleanup(func() { _ = svc.Stop(context.Background(), testSession) })

	controller, err := svc.Start(ctx, chatsvc.StartConfig{
		SessionID: testSession, ProjectID: testProject, Harness: domain.HarnessCodex,
		WorkspacePath: t.TempDir(), ControllerGeneration: "target-generation",
		ControllerReady: func(started chatsvc.StartResult) (chatsvc.ControllerCommit, error) {
			if err := st.SetConversationSettings(ctx, conversation.ID, domain.ConversationSettings{
				ApprovalMode: domain.PermissionModeAcceptEdits,
			}, now.Add(time.Second)); err != nil {
				return chatsvc.ControllerCommit{}, err
			}
			committed := started.Conversation
			committed.Settings = domain.ConversationSettings{ApprovalMode: domain.PermissionModeAcceptEdits}
			committed.UpdatedAt = now.Add(time.Second)
			return chatsvc.ControllerCommit{Conversation: committed}, nil
		},
	})
	if err != nil {
		t.Fatalf("Start after durable controller commit: %v", err)
	}
	if _, err := controller.Send(ctx, ports.ChatUserMessage{
		Text: "continue the handoff", ClientMessageID: "post-commit-activation",
		Origin: domain.MessageOriginAutomation,
	}); err != nil {
		t.Fatalf("Send activation: %v", err)
	}
	if guardedStore.reads != 0 {
		t.Fatalf("post-commit conversation reads = %d, want none", guardedStore.reads)
	}
	sent := conv.sentMessages()
	if len(sent) != 1 || sent[0].Settings.Model != "" || sent[0].Settings.Effort != "" {
		t.Fatalf("activation retained source settings: %+v", sent)
	}
}
