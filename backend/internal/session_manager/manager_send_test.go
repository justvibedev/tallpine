package sessionmanager

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
)

func TestSend_WritesAttachmentAndAppendsReference(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	st := newFakeStore()
	st.sessions["mer-1"] = pastStartupGate(domain.SessionRecord{
		ID:        "mer-1",
		ProjectID: "mer",
		Kind:      domain.KindWorker,
		Harness:   domain.HarnessClaudeCode,
		Metadata:  domain.SessionMetadata{WorkspacePath: dir},
	})
	msg := &fakeMessenger{}
	ws := &fakeWorkspace{}
	m := New(Deps{Store: st, Messenger: msg, Workspace: ws, DataDir: t.TempDir()})

	attachment := &ports.SpawnAttachment{Ext: ".png", Data: []byte("snapshot-bytes")}
	if err := m.SendWithOptions(ctx, "mer-1", "Make the button blue.", attachment, ports.MessageDeliveryOptions{AuthoredByUser: true}); err != nil {
		t.Fatal(err)
	}

	if len(msg.msgs) != 1 {
		t.Fatalf("messages = %d, want 1", len(msg.msgs))
	}
	got := msg.msgs[0]
	if !strings.HasPrefix(got, "Make the button blue.\n\n") {
		t.Fatalf("delivered message lost the original text: %q", got)
	}
	if !strings.Contains(got, "Attached files (read these files in the workspace for context):") {
		t.Fatalf("delivered message missing attachment reference block: %q", got)
	}

	// The referenced path in the delivered message must be the file actually
	// written to disk, not just well-formed text.
	refLine := ""
	for _, line := range strings.Split(got, "\n") {
		if strings.HasPrefix(line, "- .tallpine/attachments/attachment-") {
			refLine = strings.TrimPrefix(line, "- ")
		}
	}
	if refLine == "" {
		t.Fatalf("no attachment reference line found in: %q", got)
	}
	writtenBytes, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(refLine)))
	if err != nil {
		t.Fatalf("read written attachment: %v", err)
	}
	if string(writtenBytes) != "snapshot-bytes" {
		t.Errorf("written attachment content = %q, want %q", writtenBytes, "snapshot-bytes")
	}

	if len(ws.calls) == 0 || !strings.Contains(ws.calls[0], "AddExclude") {
		t.Errorf("workspace calls = %v, want AddExclude", ws.calls)
	}
}

func TestSend_WithoutAttachmentSkipsWorkspaceWrite(t *testing.T) {
	t.Parallel()

	st := newFakeStore()
	st.sessions["mer-1"] = pastStartupGate(domain.SessionRecord{ID: "mer-1", ProjectID: "mer", Kind: domain.KindWorker})
	msg := &fakeMessenger{}
	ws := &fakeWorkspace{}
	m := New(Deps{Store: st, Messenger: msg, Workspace: ws})

	if err := m.SendWithOptions(ctx, "mer-1", "make the button red", nil, ports.MessageDeliveryOptions{AuthoredByUser: true}); err != nil {
		t.Fatal(err)
	}

	if got := msg.msgs[0]; got != "make the button red" {
		t.Fatalf("message = %q, want unchanged original", got)
	}
	if len(ws.calls) != 0 {
		t.Errorf("workspace calls = %v, want none when no attachment is sent", ws.calls)
	}
}

// A session with no WorkspacePath has nowhere safe to write an attachment:
// StageAttachments' filepath.Join would otherwise produce a relative
// ".tallpine/attachments" path, writing beneath the daemon's own working directory
// instead of the session's worktree and handing the agent a reference it
// cannot reach. Send must refuse rather than silently mis-deliver.
func TestSend_RejectsAttachmentWithEmptyWorkspace(t *testing.T) {
	t.Parallel()

	st := newFakeStore()
	st.sessions["mer-1"] = domain.SessionRecord{ID: "mer-1", ProjectID: "mer", Kind: domain.KindWorker}
	msg := &fakeMessenger{}
	ws := &fakeWorkspace{}
	m := New(Deps{Store: st, Messenger: msg, Workspace: ws})

	attachment := &ports.SpawnAttachment{Ext: ".png", Data: []byte("snapshot-bytes")}
	err := m.Send(ctx, "mer-1", "Make the button blue.", attachment)
	if err == nil {
		t.Fatal("want an error for a session with no workspace, got nil")
	}
	if len(msg.msgs) != 0 {
		t.Errorf("messenger calls = %v, want none: the send must not proceed after the attachment write fails", msg.msgs)
	}
}

func TestSend_SkipsConfirmForHooklessHarness(t *testing.T) {
	t.Parallel()

	// A harness whose adapter does NOT implement the activity-signal interfaces (plain
	// fakeAgent) must skip confirmActive entirely: one Send, no nudges, and the
	// call returns immediately without polling.
	st := newFakeStore()
	st.sessions["s1"] = pastStartupGate(domain.SessionRecord{ID: "s1", Harness: "claude-code"})
	msg := &fakeMessenger{}
	m := newSendTestManager(t, fakeAgent{}, msg, st)

	start := time.Now()
	if err := m.Send(context.Background(), "s1", "hello", nil); err != nil {
		t.Fatalf("Send: %v", err)
	}
	if len(msg.msgs) != 1 {
		t.Fatalf("Send calls = %d, want 1 (no nudges for a hookless harness)", len(msg.msgs))
	}
	// Hookless path returns within milliseconds (no 2s+ confirmation wait).
	if dt := time.Since(start); dt > 250*time.Millisecond {
		t.Fatalf("Send took %s for a hookless harness; confirmActive should have been skipped", dt)
	}
}

func TestSendSemanticTUIRequiresCorrelatedPromptAcceptance(t *testing.T) {
	t.Parallel()

	const deliveryID = "report-batch:abc123"
	st := newFakeStore()
	st.sessions["s1"] = pastStartupGate(domain.SessionRecord{
		ID: "s1", Harness: domain.HarnessClaudeCode, Mode: domain.SessionModeTUI,
		Activity: domain.Activity{State: domain.ActivityIdle},
		Metadata: domain.SessionMetadata{RuntimeLaunchID: "launch-1"},
	})
	msg := &fakeMessenger{onSend: func(id domain.SessionID, message string) {
		if message == "" {
			return
		}
		if got, ok := domain.ReportDeliveryID(message); !ok || got != deliveryID {
			t.Fatalf("delivery envelope = %q, %v", got, ok)
		}
		rec := st.sessions[id]
		rec.Activity.State = domain.ActivityActive
		rec.Metadata.ConversationCheckpointState = domain.ConversationCheckpointCoordination
		rec.Metadata.ConversationCheckpointGeneration = "launch-1"
		rec.Metadata.ConversationCheckpointTurnID = deliveryID
		st.sessions[id] = rec
	}}
	m := newSendTestManager(t, semanticSignalingAgent{}, msg, st)

	if err := m.SendSemantic(context.Background(), "s1", "Reports since your previous turn:", deliveryID); err != nil {
		t.Fatalf("SendSemantic: %v", err)
	}
	if len(msg.msgs) != 1 {
		t.Fatalf("pane writes = %d, want 1", len(msg.msgs))
	}
	if err := m.SendSemantic(context.Background(), "s1", "retry", deliveryID); err != nil {
		t.Fatalf("idempotent SendSemantic: %v", err)
	}
	if len(msg.msgs) != 1 {
		t.Fatalf("retry pane writes = %d, want 1", len(msg.msgs))
	}
}

func TestSendSemanticTUIDoesNotAcceptPaneWrite(t *testing.T) {
	t.Parallel()

	st := newFakeStore()
	st.sessions["s1"] = pastStartupGate(domain.SessionRecord{
		ID: "s1", Harness: domain.HarnessClaudeCode, Mode: domain.SessionModeTUI,
		Activity: domain.Activity{State: domain.ActivityActive},
		Metadata: domain.SessionMetadata{RuntimeLaunchID: "launch-1"},
	})
	msg := &fakeMessenger{}
	m := newSendTestManager(t, semanticSignalingAgent{}, msg, st)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Millisecond)
	defer cancel()

	err := m.SendSemantic(ctx, "s1", "report", "report-batch:unaccepted")
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("SendSemantic error = %v, want context deadline", err)
	}
	if len(msg.msgs) != 1 {
		t.Fatalf("pane writes = %d, want 1", len(msg.msgs))
	}
}

func TestSendSemanticTUIRejectsAdapterWithoutAcceptanceSignal(t *testing.T) {
	t.Parallel()

	st := newFakeStore()
	st.sessions["s1"] = pastStartupGate(domain.SessionRecord{
		ID: "s1", Harness: domain.HarnessClaudeCode, Mode: domain.SessionModeTUI,
		Activity: domain.Activity{State: domain.ActivityIdle},
	})
	msg := &fakeMessenger{}
	m := newSendTestManager(t, signalingAgent{}, msg, st)

	err := m.SendSemantic(context.Background(), "s1", "report", "report-batch:unsupported")
	if !errors.Is(err, ErrSemanticAcceptanceUnsupported) {
		t.Fatalf("SendSemantic error = %v", err)
	}
	if len(msg.msgs) != 0 {
		t.Fatalf("pane writes = %d, want 0", len(msg.msgs))
	}
}

func TestSend_RecordsDeliveredUserInput(t *testing.T) {
	t.Parallel()

	st := newFakeStore()
	st.sessions["s1"] = pastStartupGate(domain.SessionRecord{ID: "s1", Harness: "claude-code"})
	messenger := &fakeMessenger{}
	m := newSendTestManager(t, fakeAgent{}, messenger, st)

	if err := m.SendWithOptions(context.Background(), "s1", "continue with the migration", nil, ports.MessageDeliveryOptions{AuthoredByUser: true}); err != nil {
		t.Fatalf("Send: %v", err)
	}
	if len(messenger.msgs) != 1 || messenger.msgs[0] != "continue with the migration" {
		t.Fatalf("human send was wrapped as coordination: %+v", messenger.msgs)
	}
	if got := st.sessions["s1"].Metadata.LatestUserPrompt; got != "continue with the migration" {
		t.Fatalf("LatestUserPrompt = %q, want delivered user input", got)
	}
	if got := st.sessions["s1"].Metadata.LatestUserPromptAt; got.IsZero() {
		t.Fatal("LatestUserPromptAt is zero after delivered user input")
	}
}

// The positive coordination-acceptance case (marker recorded, session back to
// idle before confirmation polls) is covered end-to-end against a real sqlite
// store and the real lifecycle write path by
// TestSend_CoordinationAcceptanceMarker_RealStore in
// send_confirm_coordination_integration_test.go.

func TestSend_BlockedSessionRejectsDelivery(t *testing.T) {
	t.Parallel()

	// A session paused on a permission decision (blocked) must not receive the
	// paste at all: the runtime appends Enter, which could answer the dialog.
	// Send surfaces ErrAwaitingDecision (the API's 409) and the messenger is
	// never called, so nothing — message or nudge — reaches the pane.
	st := newFakeStore()
	st.sessions["s1"] = pastStartupGate(domain.SessionRecord{ID: "s1", Harness: "claude-code",
		Activity: domain.Activity{State: domain.ActivityBlocked}})
	msg := &fakeMessenger{}
	m := newSendTestManager(t, signalingAgent{}, msg, st)

	err := m.Send(context.Background(), "s1", "status update please", nil)
	if !errors.Is(err, ErrAwaitingDecision) {
		t.Fatalf("Send error = %v, want ErrAwaitingDecision", err)
	}
	if len(msg.msgs) != 0 {
		t.Fatalf("Send calls = %d, want 0 (no paste into a pending decision)", len(msg.msgs))
	}
}

func TestSend_ExitedAgentRejectsDelivery(t *testing.T) {
	t.Parallel()

	st := newFakeStore()
	st.sessions["s1"] = domain.SessionRecord{ID: "s1", Harness: "claude-code",
		Activity: domain.Activity{State: domain.ActivityExited}}
	msg := &fakeMessenger{}
	m := newSendTestManager(t, signalingAgent{}, msg, st)

	err := m.Send(context.Background(), "s1", "status update please", nil)
	if !errors.Is(err, ErrAgentExited) {
		t.Fatalf("Send error = %v, want ErrAgentExited", err)
	}
	if len(msg.msgs) != 0 {
		t.Fatalf("Send calls = %d, want 0 (no paste into an exited agent shell)", len(msg.msgs))
	}
}

func TestSend_TUIStartupPendingRejectsDelivery(t *testing.T) {
	t.Parallel()

	st := newFakeStore()
	st.sessions["s1"] = domain.SessionRecord{
		ID: "s1", Harness: domain.HarnessKiro, Mode: domain.SessionModeTUI,
		Activity: domain.Activity{State: domain.ActivityIdle},
		Metadata: domain.SessionMetadata{RuntimeHandleID: "h1"},
	}
	msg := &fakeMessenger{}
	m := newSendTestManager(t, startupReadySignalingAgent{}, msg, st)

	err := m.Send(context.Background(), "s1", "follow-up after spawn", nil)
	if !errors.Is(err, ErrStartupPending) {
		t.Fatalf("Send error = %v, want ErrStartupPending", err)
	}
	if len(msg.msgs) != 0 {
		t.Fatalf("Send calls = %d, want 0 before first hook signal", len(msg.msgs))
	}
}

func TestSend_HooklessTUIStartupAllowsDelivery(t *testing.T) {
	t.Parallel()

	st := newFakeStore()
	st.sessions["s1"] = domain.SessionRecord{
		ID: "s1", Harness: domain.HarnessKiro, Mode: domain.SessionModeTUI,
		Activity: domain.Activity{State: domain.ActivityIdle},
		Metadata: domain.SessionMetadata{RuntimeHandleID: "h1"},
	}
	msg := &fakeMessenger{}
	m := newSendTestManager(t, fakeAgent{}, msg, st)

	if err := m.Send(context.Background(), "s1", "follow-up after spawn", nil); err != nil {
		t.Fatalf("Send: %v", err)
	}
	if len(msg.msgs) != 1 {
		t.Fatalf("Send calls = %d, want 1 for hookless TUI harness", len(msg.msgs))
	}
}

func TestSendAutomationDoesNotRecordHumanDirection(t *testing.T) {
	t.Parallel()

	for _, sender := range []string{"", "orchestrator-1", "worker-1", "unknown"} {
		t.Run("sender="+sender, func(t *testing.T) {
			st := newFakeStore()
			st.sessions["s1"] = pastStartupGate(domain.SessionRecord{ID: "s1", Harness: "claude-code", Metadata: domain.SessionMetadata{LatestUserPrompt: "human task", LatestUserPromptAt: time.Unix(10, 0)}})
			messenger := &fakeMessenger{}
			m := newSendTestManager(t, fakeAgent{}, messenger, st)
			if err := m.SendWithOptions(context.Background(), "s1", "automation direction", nil, ports.MessageDeliveryOptions{SenderSessionID: sender}); err != nil {
				t.Fatal(err)
			}
			got := st.sessions["s1"].Metadata
			if got.LatestUserPrompt != "human task" || !got.LatestUserPromptAt.Equal(time.Unix(10, 0)) {
				t.Fatalf("human facts=%+v", got)
			}
			if len(messenger.msgs) != 1 {
				t.Fatalf("messages=%v", messenger.msgs)
			}
			if _, ok := domain.CoordinationDeliveryID(messenger.msgs[0]); !ok {
				t.Fatal("terminal delivery lacks coordination provenance for hooks")
			}
		})
	}
}

func TestSendRecordsInteractionOnlyForDirectTerminalSender(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name                string
		chat, human, replay bool
		sender              string
		want                int
	}{
		{name: "terminal orchestrator", sender: "orchestrator-1", want: 1},
		{name: "terminal human", human: true},
		{name: "terminal queued replay", sender: "orchestrator-1", replay: true},
		{name: "chat orchestrator", sender: "orchestrator-1", chat: true},
		{name: "chat human", human: true, chat: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := newFakeStore()
			rec := pastStartupGate(domain.SessionRecord{ID: "s1", Harness: "claude-code"})
			if tc.chat {
				rec.Mode = domain.SessionModeChat
			}
			st.sessions["s1"] = rec
			m := newSendTestManager(t, fakeAgent{}, &fakeMessenger{}, st)
			counter := &interactionCountingStore{fakeStore: st}
			m.store = counter
			m.chat = &recordingLauncher{}
			key := ""
			if tc.replay {
				key = "outbox-1"
			}
			if err := m.send(context.Background(), "s1", "direction", key, ports.MessageDeliveryOptions{SenderSessionID: tc.sender, AuthoredByUser: tc.human}); err != nil {
				t.Fatal(err)
			}
			if counter.calls != tc.want {
				t.Fatalf("interaction writes=%d want=%d", counter.calls, tc.want)
			}
		})
	}
}
