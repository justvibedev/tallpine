package sessionmanager

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/lifecycle"
	"tallpine.eu/tallpine/backend/internal/ports"
)

func TestInterfaceTransitionTUIToChatStopsBeforeStartingAndReusesNativeConversation(t *testing.T) {
	t.Parallel()

	manager, store, runtime, chat, log := newTransitionManager(t, domain.SessionModeTUI)
	manager.browserCapabilities = &scriptedBrowserCapabilities{issues: []browserCapabilityIssue{{
		token: "transition-chat-token", verifier: "transition-chat-verifier",
	}}}
	transition, err := manager.StartInterfaceTransition(context.Background(), "session-1", domain.SessionModeChat, domain.SessionInterfaceTransitionDrain, domain.SessionInterfaceTransitionHistoryStrict)
	if err != nil {
		t.Fatal(err)
	}
	settled := awaitTransition(t, store, transition.ID)
	if settled.Phase != domain.SessionInterfaceTransitionCompleted {
		t.Fatalf("phase = %s, error = %s", settled.Phase, settled.ErrorDetail)
	}
	rec := store.sessions["session-1"]
	if rec.Mode != domain.SessionModeChat {
		t.Fatalf("mode = %s, want chat", rec.Mode)
	}
	if chat.start.ProviderConversationID != "native-1" {
		t.Fatalf("provider conversation = %q, want native-1", chat.start.ProviderConversationID)
	}
	if chat.start.HistoryMode != ports.ChatHistoryRequired {
		t.Fatal("TUI to Chat handoff did not require native history replay")
	}
	if got := chat.start.Env[EnvBrowserCapability]; got != "transition-chat-token" {
		t.Fatalf("Chat transition capability = %q, want transition-chat-token", got)
	}
	if got := rec.Metadata.BrowserCapabilityVerifier; got != "transition-chat-verifier" {
		t.Fatalf("Chat transition verifier = %q, want transition-chat-verifier", got)
	}
	if runtime.created != 0 {
		t.Fatalf("terminal runtime created %d times while switching to Chat", runtime.created)
	}
	if got := fmt.Sprint(*log); got != "[stop:tui:runtime-1 start:chat]" {
		t.Fatalf("controller order = %s", got)
	}
}

func TestInterfaceTransitionRollbackClearsStaleTUIRuntimeBeforeRestore(t *testing.T) {
	t.Parallel()

	manager, store, runtime, chat, log := newTransitionManager(t, domain.SessionModeTUI)
	runtime.runtimeOccupied = true
	runtime.stopErrors = []error{errors.New("teardown timed out")}
	runtime.aliveByHandle = map[string]bool{"runtime-1": false}
	chat.startErr = errors.New("ACP session/new: spawn EINVAL")

	transition, err := manager.StartInterfaceTransition(context.Background(), "session-1", domain.SessionModeChat, domain.SessionInterfaceTransitionDrain, domain.SessionInterfaceTransitionHistoryStrict)

	if err != nil {
		t.Fatal(err)
	}
	settled := awaitTransition(t, store, transition.ID)
	if settled.Phase != domain.SessionInterfaceTransitionFailed || settled.ErrorCode != "TARGET_RESUME_FAILED" {
		t.Fatalf("transition = %+v, want failed target resume after successful rollback", settled)
	}
	if got := store.sessions["session-1"].Mode; got != domain.SessionModeTUI {
		t.Fatalf("mode = %s, want restored TUI", got)
	}
	if runtime.created != 1 {
		t.Fatalf("restored runtime create count = %d, want 1", runtime.created)
	}
	wantLog := "[stop:tui:runtime-1 start:chat stop:chat stop:tui:runtime-1 start:tui]"
	if got := fmt.Sprint(*log); got != wantLog {
		t.Fatalf("controller order = %s, want %s", got, wantLog)
	}
}

func TestInterfaceTransitionRollbackRejectsOwnerlessTUIHooksBeforeRelaunch(t *testing.T) {
	t.Parallel()

	manager, store, runtime, chat, _ := newTransitionManager(t, domain.SessionModeTUI)
	runtime.aliveByHandle = map[string]bool{"runtime-1": true}
	chat.startErr = errors.New("ACP session/new: spawn EINVAL")

	recorder := &blockingRestoreLifecycle{
		Manager:  lifecycle.New(&transitionLifecycleStore{transitionStore: store}, nil),
		restored: make(chan struct{}),
		release:  make(chan struct{}),
	}
	manager.lcm = recorder

	transition, err := manager.StartInterfaceTransition(
		context.Background(), "session-1", domain.SessionModeChat,
		domain.SessionInterfaceTransitionDrain, domain.SessionInterfaceTransitionHistoryStrict,
	)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-recorder.restored:
	case <-time.After(time.Second):
		t.Fatal("rollback did not restore the ownerless TUI epoch")
	}

	before := store.sessions["session-1"]
	if before.Mode != domain.SessionModeTUI || before.Metadata.RuntimeLaunchID != "" {
		t.Fatalf("rollback barrier session = %+v, want ownerless TUI epoch", before)
	}
	if err := recorder.ApplyActivitySignal(context.Background(), "session-1", ports.ActivitySignal{
		Valid: true, State: domain.ActivityIdle, Event: "stop",
		AgentSessionID: "native-1", LatestAssistantUpdate: "late callback from the stopped TUI",
	}); err != nil {
		t.Fatalf("apply delayed ownerless hook: %v", err)
	}
	if after := store.sessions["session-1"]; !reflect.DeepEqual(after, before) {
		t.Fatalf("ownerless rollback hook mutated session: got %+v, want %+v", after, before)
	}

	close(recorder.release)
	settled := awaitTransition(t, store, transition.ID)
	if settled.Phase != domain.SessionInterfaceTransitionFailed {
		t.Fatalf("transition = %+v, want failed target with restored source", settled)
	}
}

func TestInterfaceTransitionReportsNativeHistoryReplayFailure(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		err        error
		code       string
		wantStarts int
	}{
		{name: "unavailable", err: ports.ErrChatHistoryUnavailable, code: "TARGET_HISTORY_UNAVAILABLE", wantStarts: 1},
		{name: "load rejected", err: ports.ErrChatHistoryLoadFailed, code: "TARGET_HISTORY_LOAD_FAILED", wantStarts: 1},
		// The reporter's shape: Tallpine's settle deadline expired while the provider
		// kept answering session/load with -32603. Not retried with a second target.
		{name: "load rejected after unsettled wait", err: fmt.Errorf("wait for settled native conversation history: %w: %w",
			ports.ErrChatHistoryUnsettled, fmt.Errorf("%w: %w", context.DeadlineExceeded, ports.ErrChatHistoryLoadFailed)),
			code: "TARGET_HISTORY_LOAD_FAILED", wantStarts: 1},
		{name: "unsettled", err: ports.ErrChatHistoryUnsettled, code: "TARGET_HISTORY_UNSETTLED", wantStarts: 2},
		{name: "legacy text mismatch", err: &ports.ChatHistoryUnsettledError{Dimensions: []ports.ChatHistoryMismatchDimension{
			ports.ChatHistoryMismatchUntrustedUserText,
			ports.ChatHistoryMismatchUntrustedAssistantText,
		}}, code: "TARGET_HISTORY_UNTRUSTED_TEXT_MISMATCH", wantStarts: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			manager, store, runtime, chat, log := newTransitionManager(t, domain.SessionModeTUI)
			runtime.aliveByHandle = map[string]bool{"runtime-1": true}
			chat.startErr = tt.err

			transition, err := manager.StartInterfaceTransition(context.Background(), "session-1", domain.SessionModeChat, domain.SessionInterfaceTransitionDrain, domain.SessionInterfaceTransitionHistoryStrict)

			if err != nil {
				t.Fatal(err)
			}
			settled := awaitTransition(t, store, transition.ID)
			if settled.Phase != domain.SessionInterfaceTransitionFailed || settled.ErrorCode != tt.code {
				t.Fatalf("transition = %+v, want failed %s", settled, tt.code)
			}
			if got := store.sessions["session-1"].Mode; got != domain.SessionModeTUI {
				t.Fatalf("mode = %s, want restored TUI", got)
			}
			if got := strings.Count(fmt.Sprint(*log), "start:chat"); got != tt.wantStarts {
				t.Fatalf("target starts = %d, want %d before failing closed", got, tt.wantStarts)
			}
		})
	}
}
