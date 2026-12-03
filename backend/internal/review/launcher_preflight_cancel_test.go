package review

import (
	"context"
	"errors"
	"strings"
	"testing"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
)

func TestCancelReviewerChatInterruptsWithoutStoppingItsController(t *testing.T) {
	for _, harness := range []domain.ReviewerHarness{domain.ReviewerCodex, domain.ReviewerClaudeCode} {
		t.Run(string(harness), func(t *testing.T) {
			chat := &recordingReviewChatStop{}
			launcher := NewLauncher(fakeReviewerResolver{}, &fakeRuntime{}, t.TempDir(), WithReviewerChat(chat))
			if err := launcher.Cancel(context.Background(), "review-chat:review-1", harness); err != nil {
				t.Fatalf("Cancel: %v", err)
			}
			if chat.stopped != "" || chat.interrupted != "review-1" {
				t.Fatalf("reviewer Chat cancel: stopped=%q interrupted=%q", chat.stopped, chat.interrupted)
			}
		})
	}
}

func TestCancelReviewerChatPreservesInterruptFailure(t *testing.T) {
	want := errors.New("provider interrupt failed")
	chat := &recordingReviewChatStop{interruptErr: want}
	launcher := NewLauncher(fakeReviewerResolver{}, &fakeRuntime{}, t.TempDir(), WithReviewerChat(chat))
	if err := launcher.Cancel(context.Background(), "review-chat:review-1", domain.ReviewerCodex); !errors.Is(err, want) {
		t.Fatalf("Cancel = %v, want %v", err, want)
	}
	if chat.stopped != "" {
		t.Fatal("failed cancellation must not tear down the controller")
	}
}

func TestLauncherCancelUsesReviewerCancelMode(t *testing.T) {
	reviewer := &fakeCancellableReviewer{interrupts: 2}
	rt := &fakeRuntime{}
	l := newTestLauncher(t, reviewer, rt)

	if err := l.Cancel(context.Background(), "review-mer-1", domain.ReviewerClaudeCode); err != nil {
		t.Fatalf("Cancel: %v", err)
	}
	if !reviewer.cancelled {
		t.Fatal("expected reviewer cancel hook to run")
	}
	if rt.interrupt != "review-mer-1" {
		t.Fatalf("interrupt handle = %q, want review-mer-1", rt.interrupt)
	}
	if rt.interrupts != 2 {
		t.Fatalf("interrupt count = %d, want 2", rt.interrupts)
	}
}

func TestLauncherCancelSendsEscapeForPi(t *testing.T) {
	reviewer := &fakeCancellableReviewer{mode: ports.ReviewCancelInput, input: "\x1b"}
	rt := &fakeRuntime{}
	l := newTestLauncher(t, reviewer, rt)

	if err := l.Cancel(context.Background(), "review-mer-1", domain.ReviewerKiro); err != nil {
		t.Fatalf("Cancel: %v", err)
	}
	if rt.sentTo != "review-mer-1" || rt.sentInput != "\x1b" {
		t.Fatalf("native input = %q to %q, want Escape to review-mer-1", rt.sentInput, rt.sentTo)
	}
	if rt.interrupts != 0 {
		t.Fatalf("Pi cancel sent %d Ctrl-C interrupts", rt.interrupts)
	}
}

func TestLauncherCancelSendsEscapeForKiro(t *testing.T) {
	reviewer := &fakeCancellableReviewer{mode: ports.ReviewCancelInput, input: "\x1b"}
	rt := &fakeRuntime{}
	l := newTestLauncher(t, reviewer, rt)
	if err := l.Cancel(context.Background(), "review-mer-1", domain.ReviewerKiro); err != nil {
		t.Fatalf("Cancel: %v", err)
	}
	if rt.sentTo != "review-mer-1" || rt.sentInput != "\x1b" || rt.interrupts != 0 {
		t.Fatalf("native input = %q to %q, interrupts=%d", rt.sentInput, rt.sentTo, rt.interrupts)
	}
}

func TestLauncherCancelCanSendReviewerMessage(t *testing.T) {
	reviewer := &fakeCancellableReviewer{mode: ports.ReviewCancelMessage, message: "stop reviewing"}
	rt := &fakeRuntime{}
	l := newTestLauncher(t, reviewer, rt)

	if err := l.Cancel(context.Background(), "review-mer-1", domain.ReviewerCodex); err != nil {
		t.Fatalf("Cancel: %v", err)
	}
	if !reviewer.cancelled {
		t.Fatal("expected reviewer cancel hook to run")
	}
	if rt.interrupts != 0 {
		t.Fatalf("interrupt count = %d, want 0", rt.interrupts)
	}
	if len(rt.sentMsgs) != 1 || rt.sentMsgs[0] != "stop reviewing" {
		t.Fatalf("sent messages = %#v, want cancel message", rt.sentMsgs)
	}
}

func TestLauncherCancelCanSendReviewerInput(t *testing.T) {
	reviewer := &fakeCancellableReviewer{mode: ports.ReviewCancelInput, inputs: []string{"\x1b", "\x1b"}}
	rt := &fakeRuntime{}
	l := newTestLauncher(t, reviewer, rt)

	if err := l.Cancel(context.Background(), "review-mer-1", domain.ReviewerClaudeCode); err != nil {
		t.Fatalf("Cancel: %v", err)
	}
	if !reviewer.cancelled {
		t.Fatal("expected reviewer cancel hook to run")
	}
	if rt.interrupts != 0 {
		t.Fatalf("interrupt count = %d, want 0", rt.interrupts)
	}
	if len(rt.sentMsgs) != 0 {
		t.Fatalf("sent messages = %#v, want none", rt.sentMsgs)
	}
	if rt.sentTo != "review-mer-1" || len(rt.sentInputs) != 2 || rt.sentInputs[0] != "\x1b" || rt.sentInputs[1] != "\x1b" {
		t.Fatalf("sent input to %q inputs=%#v, want double escape", rt.sentTo, rt.sentInputs)
	}
}

func TestLauncherCancelRequiresReviewerSupport(t *testing.T) {
	l := newTestLauncher(t, &fakeReviewer{}, &fakeRuntime{})

	if err := l.Cancel(context.Background(), "review-mer-1", domain.ReviewerClaudeCode); err == nil || !strings.Contains(err.Error(), "does not support cancellation") {
		t.Fatalf("err = %v, want unsupported cancellation", err)
	}
}

func TestLauncherPreflightResolvesAdapter(t *testing.T) {
	called := false
	reviewer := &fakeReviewerForPreflight{
		Argv: []string{"go"},
		Preflight: func(_ context.Context, workspacePath string) error {
			called = true
			if workspacePath != "/ws/mer-1" {
				t.Fatalf("workspace = %q", workspacePath)
			}
			return nil
		},
	}
	l := NewLauncher(fakeReviewerResolver{reviewer: reviewer, ok: true}, &fakeRuntime{}, "")
	if err := l.Preflight(context.Background(), "mer-1", domain.ReviewerClaudeCode, "/ws/mer-1"); err != nil {
		t.Fatalf("Preflight: %v", err)
	}
	if !called {
		t.Fatal("adapter compatibility preflight was not called")
	}
}

func TestLauncherPreflightUsesAgentAuthCatalogForReviewerAuth(t *testing.T) {
	reviewer := &fakeReviewerForPreflight{
		Argv: []string{"go"},
		Preflight: func(context.Context, string) error {
			return errors.New("reviewer auth failed: please login")
		},
	}
	l := NewLauncher(
		fakeReviewerResolver{reviewer: reviewer, ok: true},
		&fakeRuntime{},
		"",
		WithAgentAuth(fakeAgentAuthResolver{status: ports.AgentAuthStatusAuthorized, ok: true}),
	)

	if err := l.Preflight(context.Background(), "mer-1", domain.ReviewerClaudeCode, "/ws/mer-1"); err != nil {
		t.Fatalf("Preflight: %v", err)
	}
}

func TestLauncherPreflightAgentAuthUnauthorizedBlocksReviewer(t *testing.T) {
	reviewer := &fakeReviewerForPreflight{Argv: []string{"go"}}
	l := NewLauncher(
		fakeReviewerResolver{reviewer: reviewer, ok: true},
		&fakeRuntime{},
		"",
		WithAgentAuth(fakeAgentAuthResolver{status: ports.AgentAuthStatusUnauthorized, ok: true}),
	)

	if err := l.Preflight(context.Background(), "mer-1", domain.ReviewerClaudeCode, "/ws/mer-1"); !errors.Is(err, ports.ErrChatAuthRequired) {
		t.Fatalf("err = %v, want ErrChatAuthRequired", err)
	}
}

func TestLauncherPreflightNoAdapter(t *testing.T) {
	l := NewLauncher(fakeReviewerResolver{ok: false}, &fakeRuntime{}, "")
	if err := l.Preflight(context.Background(), "mer-1", domain.ReviewerClaudeCode, "/ws/mer-1"); err == nil || !strings.Contains(err.Error(), "no reviewer adapter") {
		t.Fatalf("err = %v, want 'no reviewer adapter'", err)
	}
}

func TestLauncherPreflightReviewCommandError(t *testing.T) {
	reviewer := &fakeReviewerForPreflight{CommandErr: errors.New("reviewer unavailable")}
	l := NewLauncher(fakeReviewerResolver{reviewer: reviewer, ok: true}, &fakeRuntime{}, "")
	if err := l.Preflight(context.Background(), "mer-1", domain.ReviewerClaudeCode, "/ws/mer-1"); err == nil || !strings.Contains(err.Error(), "reviewer unavailable") {
		t.Fatalf("err = %v, want containing 'reviewer unavailable'", err)
	}
}

func TestLauncherPreflightEmptyArgv(t *testing.T) {
	reviewer := &fakeReviewerForPreflight{}
	l := NewLauncher(fakeReviewerResolver{reviewer: reviewer, ok: true}, &fakeRuntime{}, "")
	if err := l.Preflight(context.Background(), "mer-1", domain.ReviewerClaudeCode, "/ws/mer-1"); err == nil || !strings.Contains(err.Error(), "empty command") {
		t.Fatalf("err = %v, want 'empty command'", err)
	}
}

func TestLauncherPreflightBinaryNotFound(t *testing.T) {
	reviewer := &fakeReviewerForPreflight{Argv: []string{"this-binary-does-not-exist-12345"}}
	l := NewLauncher(fakeReviewerResolver{reviewer: reviewer, ok: true}, &fakeRuntime{}, "")
	if err := l.Preflight(context.Background(), "mer-1", domain.ReviewerClaudeCode, "/ws/mer-1"); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("err = %v, want 'not found'", err)
	}
}

func TestLauncherPreflightSkipsEnvPrefix(t *testing.T) {
	reviewer := &fakeReviewerForPreflight{Argv: []string{"env", "OPENCODE_CONFIG_CONTENT=cfg", "go"}}
	l := NewLauncher(fakeReviewerResolver{reviewer: reviewer, ok: true}, &fakeRuntime{}, "")
	if err := l.Preflight(context.Background(), "mer-1", domain.ReviewerClaudeCode, "/ws/mer-1"); err != nil {
		t.Fatalf("Preflight: %v", err)
	}
}

func TestLauncherPreflightEnvPrefixWithMissingBinary(t *testing.T) {
	reviewer := &fakeReviewerForPreflight{Argv: []string{"env", "KEY=val", "nonexistent-binary-999"}}
	l := NewLauncher(fakeReviewerResolver{reviewer: reviewer, ok: true}, &fakeRuntime{}, "")
	if err := l.Preflight(context.Background(), "mer-1", domain.ReviewerClaudeCode, "/ws/mer-1"); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("err = %v, want 'not found'", err)
	}
}
