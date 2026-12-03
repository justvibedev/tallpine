package systeminstall

import (
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/domain"
)

func TestDroidInstallAllowsTerminatedSessionAndOtherHarnesses(t *testing.T) {
	for _, tt := range []struct {
		name     string
		target   Target
		sessions []domain.SessionRecord
	}{
		{name: "terminated droid", target: TargetCodex, sessions: []domain.SessionRecord{{Harness: domain.HarnessCodex, IsTerminated: true}}},
		{name: "active codex does not block droid", target: TargetCodex, sessions: []domain.SessionRecord{{Harness: domain.HarnessCodex, IsTerminated: false}}},
		{name: "active droid does not block codex", target: TargetCodex, sessions: []domain.SessionRecord{{Harness: domain.HarnessCodex, IsTerminated: false}}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := newTestService("darwin", "brew")
			s.sessions = sessionListerStub{sessions: tt.sessions}
			s.commands = commandRunnerFunc(func(context.Context, []string, io.Writer, io.Writer) error { return errors.New("stop after guard") })
			if _, err := s.StartAgent(context.Background(), tt.target, "homebrew"); err != nil {
				t.Fatalf("StartAgent: %v", err)
			}
		})
	}
}

func TestHarnessLaunchGateBlocksCodexMaintenanceBeforeSessionEnumeration(t *testing.T) {
	s := newTestService("darwin", "npm")
	sessionCalls := 0
	s.sessions = sessionListerFunc(func(context.Context) ([]domain.SessionRecord, error) {
		sessionCalls++
		return nil, nil
	})
	release, ok := s.TryBeginHarnessUse(domain.HarnessCodex)
	if !ok {
		t.Fatal("Codex launch lease was unexpectedly rejected")
	}
	defer release()

	for _, operation := range []AgentOperation{AgentOperationReinstall, AgentOperationUpdate} {
		method := "npm"
		if _, err := s.StartAgentOperation(context.Background(), TargetCodex, method, operation, ""); !errors.Is(err, ErrHarnessActive) {
			t.Fatalf("%s error = %v, want ErrHarnessActive", operation, err)
		}
	}
	if sessionCalls != 0 {
		t.Fatalf("session enumeration calls = %d, want 0 before acquiring maintenance gate", sessionCalls)
	}
}

func TestHarnessMaintenanceGateBlocksCodexLaunchThroughWorkerLifetime(t *testing.T) {
	s := newTestService("darwin", "npm")
	s.ownsInstallation = func(context.Context, string, string, string, bool) (bool, error) { return true, nil }
	started := make(chan struct{})
	releaseCommand := make(chan struct{})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(releaseCommand) }) }
	defer unblock()
	s.commands = commandRunnerFunc(func(ctx context.Context, _ []string, _, _ io.Writer) error {
		close(started)
		select {
		case <-releaseCommand:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	})
	s.verifier = harnessVerifierFunc(func(context.Context, Target) (VerifyResult, error) {
		return VerifyResult{ResolvedPath: "/verified/codex", Output: "codex 2.0.0"}, nil
	})

	if _, err := s.StartAgentOperation(context.Background(), TargetCodex, "npm", AgentOperationUpdate, ""); err != nil {
		t.Fatalf("StartAgentOperation: %v", err)
	}
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("maintenance worker did not start")
	}
	if !harnessHeld(s, domain.HarnessCodex) {
		t.Fatal("Codex launch could acquire the gate while maintenance worker was running")
	}
	unblock()
	s.workers.Wait()
	waitForStatus(t, s, TargetCodex, StatusSucceeded)
	if release, ok := s.TryBeginHarnessUse(domain.HarnessCodex); !ok {
		t.Fatal("Codex launch remained blocked after maintenance completed")
	} else {
		release()
	}
}

func TestHarnessMaintenanceSeesSessionCreatedBeforeLaunchGateRelease(t *testing.T) {
	s := newTestService("darwin", "npm")
	// With TALLPINE_UPDATE_WHILE_RUNNING off, the update must see the new session.
	s.updateWhileRunningDisabled = true
	// Sessions are checked once the update proves which method owns the copy.
	s.ownsInstallation = func(context.Context, string, string, string, bool) (bool, error) { return true, nil }
	s.verifier = harnessVerifierFunc(func(context.Context, Target) (VerifyResult, error) {
		return VerifyResult{ResolvedPath: "/verified/codex", Output: "codex 1.0.0"}, nil
	})
	release, ok := s.TryBeginHarnessUse(domain.HarnessCodex)
	if !ok {
		t.Fatal("Codex launch lease was unexpectedly rejected")
	}
	s.sessions = sessionListerStub{sessions: []domain.SessionRecord{{ID: "codex-1", Harness: domain.HarnessCodex}}}
	release()

	if _, err := s.StartAgentOperation(context.Background(), TargetCodex, "npm", AgentOperationUpdate, ""); !errors.Is(err, ErrHarnessActive) {
		t.Fatalf("StartAgentOperation error = %v, want ErrHarnessActive", err)
	}
}

func TestUpdatePinsRequestedVersionEvenWithoutCachedAdvisory(t *testing.T) {
	s := newTestService("darwin", "npm")
	s.ownsInstallation = func(context.Context, string, string, string, bool) (bool, error) { return true, nil }
	s.commands = commandRunnerFunc(func(context.Context, []string, io.Writer, io.Writer) error { return nil })
	probes := 0
	s.verifier = harnessVerifierFunc(func(context.Context, Target) (VerifyResult, error) {
		probes++
		version := "1.2.3"
		if probes > 1 {
			version = "1.2.4"
		}
		return VerifyResult{ResolvedPath: "/verified/codex", Output: "codex " + version}, nil
	})
	if _, err := s.StartAgentOperation(context.Background(), TargetCodex, "npm", AgentOperationUpdate, "1.3.0"); err != nil {
		t.Fatal(err)
	}
	s.workers.Wait()
	waitForStatus(t, s, TargetCodex, StatusFailed)
	job, err := s.Status(context.Background(), TargetCodex)
	if err != nil || !strings.Contains(job.Error, "requested version 1.3.0") {
		t.Fatalf("job=%+v err=%v", job, err)
	}
}

func TestUpdateRejectsInvalidRequestedVersion(t *testing.T) {
	s := newTestService("darwin", "npm")
	for _, operation := range []AgentOperation{AgentOperationUpdate, AgentOperationInstall} {
		if _, err := s.StartAgentOperation(context.Background(), TargetCodex, "npm", operation, "not-a-version"); !errors.Is(err, ErrUpdateVersion) {
			t.Fatalf("operation=%s err=%v", operation, err)
		}
	}
}

func TestHarnessMaintenanceAllowsTerminatedAndOtherHarnessSessions(t *testing.T) {
	for _, tt := range []struct {
		name     string
		sessions []domain.SessionRecord
	}{
		{name: "terminated Codex", sessions: []domain.SessionRecord{{ID: "codex-1", Harness: domain.HarnessCodex, IsTerminated: true}}},
		{name: "active Claude", sessions: []domain.SessionRecord{{ID: "claude-1", Harness: domain.HarnessClaudeCode}}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := newTestService("darwin", "npm")
			s.sessions = sessionListerStub{sessions: tt.sessions}
			s.commands = commandRunnerFunc(func(context.Context, []string, io.Writer, io.Writer) error { return errors.New("stop after guard") })

			if _, err := s.StartAgentOperation(context.Background(), TargetCodex, "npm", AgentOperationUpdate, ""); err != nil {
				t.Fatalf("StartAgentOperation: %v", err)
			}
			waitForStatus(t, s, TargetCodex, StatusFailed)
		})
	}
}

func TestHarnessGatesAllowDifferentHarnessesConcurrently(t *testing.T) {
	s := newTestService("darwin")
	releaseCodex, ok := s.TryBeginHarnessUse(domain.HarnessCodex)
	if !ok {
		t.Fatal("Codex launch lease was unexpectedly rejected")
	}
	defer releaseCodex()

	releaseClaude, ok := s.TryBeginHarnessUse(domain.HarnessClaudeCode)
	if !ok {
		t.Fatal("Claude launch should not share the Codex gate")
	}
	releaseClaude()
}

func TestHarnessUpdateIsBlockedWhileItsReviewerRuns(t *testing.T) {
	for name, reviewers := range map[string]reviewerListerStub{
		"terminal reviewer": {handles: []domain.ReviewerHandle{{SessionID: "claude-worker", Harness: domain.ReviewerCodex, HandleID: "pane-1"}}},
		"chat reviewer":     {chats: []domain.Review{{SessionID: "claude-worker", Harness: domain.ReviewerCodex, InterfaceMode: domain.ReviewerInterfaceChat, ControllerGeneration: "gen-1"}}},
	} {
		t.Run(name, func(t *testing.T) {
			s := newTestService("darwin", "npm")
			// Updates run alongside live work unless TALLPINE_UPDATE_WHILE_RUNNING is off;
			// with it off a reviewer still counts as live work.
			s.updateWhileRunningDisabled = true
			// The worker runs Claude Code; only its reviewer uses Codex.
			s.sessions = sessionListerStub{sessions: []domain.SessionRecord{{ID: "claude-worker", Harness: domain.HarnessClaudeCode}}}
			s.reviewers = reviewers
			if _, err := s.StartAgentOperation(context.Background(), TargetCodex, "npm", AgentOperationUpdate, ""); !errors.Is(err, ErrHarnessActive) {
				t.Fatalf("update error = %v, want ErrHarnessActive", err)
			}
		})
	}
	// A reviewer on another harness, or a reviewer chat with no live
	// controller, leaves the update to its other checks.
	s := newTestService("darwin", "npm")
	s.reviewers = reviewerListerStub{
		handles: []domain.ReviewerHandle{{Harness: domain.ReviewerClaudeCode, HandleID: "pane-1"}},
		chats:   []domain.Review{{Harness: domain.ReviewerCodex, InterfaceMode: domain.ReviewerInterfaceChat}},
	}
	if sessions, reviewers, err := s.harnessInUse(context.Background(), TargetCodex); err != nil || len(sessions)+len(reviewers) != 0 {
		t.Fatalf("harnessInUse = %v, %v, %v; want nothing in use", sessions, reviewers, err)
	}
}
