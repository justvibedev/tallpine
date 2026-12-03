package systeminstall

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/ports"
)

func newInstallJobStoreFake() *installJobStoreFake {
	return &installJobStoreFake{records: make(map[string]ports.AgentInstallJobRecord)}
}

func TestAgentJobTransitionPersistenceIsBounded(t *testing.T) {
	store := newInstallJobStoreFake()
	store.upsert = func(ctx context.Context, _ ports.AgentInstallJobRecord) error {
		<-ctx.Done()
		return ctx.Err()
	}
	s := newTestService("darwin", "npm")
	s.jobStore = store
	s.persistenceTimeout = 20 * time.Millisecond
	now := time.Now().UTC()
	job := &Job{Target: TargetCodex, Status: StatusInstalling, StartedAt: &now, UpdatedAt: &now}

	started := time.Now()
	err := s.transitionAgentJob(job, StatusVerifying, "", "", "")
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("transitionAgentJob error = %v, want deadline exceeded", err)
	}
	if elapsed := time.Since(started); elapsed > 250*time.Millisecond {
		t.Fatalf("transitionAgentJob blocked for %s", elapsed)
	}
}

func TestAgentInstallPersistsInstallVerifySuccessLifecycle(t *testing.T) {
	store := newInstallJobStoreFake()
	s := newTestService("darwin", "npm")
	s.installCapabilities = installCapabilitiesStub{prefix: "/Users/test/.npm", writable: true}
	s.jobStore = store
	s.commands = commandRunnerFunc(func(_ context.Context, _ []string, stdout, _ io.Writer) error {
		_, _ = io.WriteString(stdout, "installed\n")
		return nil
	})
	s.verifier = harnessVerifierFunc(func(context.Context, Target) (VerifyResult, error) {
		return VerifyResult{ResolvedPath: "/Users/test/.npm/bin/codex", Output: "codex 1.2.3\n"}, nil
	})

	job, err := s.StartAgent(context.Background(), TargetCodex, "npm")
	if err != nil {
		t.Fatalf("StartAgent: %v", err)
	}
	if job.Status != StatusInstalling || job.Method != "npm" {
		t.Fatalf("initial job = %+v", job)
	}
	waitForStatus(t, s, TargetCodex, StatusSucceeded)

	final, err := s.Status(context.Background(), TargetCodex)
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if final.ExpectedDestination != "/Users/test/.npm/bin/codex" {
		t.Fatalf("expected destination = %q", final.ExpectedDestination)
	}
	if !strings.Contains(final.Output, "installed") || !strings.Contains(final.Output, "codex 1.2.3") {
		t.Fatalf("output = %q, want installer and verifier diagnostics", final.Output)
	}

	store.mu.Lock()
	defer store.mu.Unlock()
	statuses := make([]string, 0, len(store.history))
	for _, record := range store.history {
		statuses = append(statuses, record.Status)
	}
	if strings.Join(statuses, ",") != "installing,verifying,succeeded" {
		t.Fatalf("persisted statuses = %v", statuses)
	}
}

func TestStartAgentSuccessCallbackRunsAfterPersistedVerification(t *testing.T) {
	store := newInstallJobStoreFake()
	s := newTestService("darwin", "npm")
	s.installCapabilities = installCapabilitiesStub{prefix: "/Users/test/.npm", writable: true}
	s.jobStore = store
	s.commands = commandRunnerFunc(func(context.Context, []string, io.Writer, io.Writer) error { return nil })
	s.verifier = harnessVerifierFunc(func(context.Context, Target) (VerifyResult, error) {
		return VerifyResult{ResolvedPath: "/Users/test/.npm/bin/codex"}, nil
	})
	succeeded := make(chan Target, 1)
	s.SetOnSucceeded(func(target Target) { succeeded <- target })

	if _, err := s.StartAgent(context.Background(), TargetCodex, "npm"); err != nil {
		t.Fatalf("StartAgent: %v", err)
	}
	waitForStatus(t, s, TargetCodex, StatusSucceeded)

	select {
	case target := <-succeeded:
		if target != TargetCodex {
			t.Fatalf("callback target = %q, want %q", target, TargetCodex)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for durable agent-install success callback")
	}
}

func TestAgentInstallRejectsConcurrentWorkForSameHarness(t *testing.T) {
	release := make(chan struct{})
	started := make(chan struct{})
	s := newTestService("darwin", "npm")
	s.installCapabilities = installCapabilitiesStub{prefix: "/Users/test/.npm", writable: true}
	s.commands = commandRunnerFunc(func(context.Context, []string, io.Writer, io.Writer) error {
		close(started)
		<-release
		return nil
	})

	if _, err := s.StartAgent(context.Background(), TargetCodex, "npm"); err != nil {
		t.Fatalf("StartAgent: %v", err)
	}
	<-started
	if _, err := s.StartAgent(context.Background(), TargetCodex, "npm"); !errors.Is(err, ErrInstallActive) {
		t.Fatalf("concurrent StartAgent error = %v, want ErrInstallActive", err)
	}
	if _, err := s.Verify(context.Background(), TargetCodex); !errors.Is(err, ErrInstallActive) {
		t.Fatalf("concurrent Verify error = %v, want ErrInstallActive", err)
	}
	close(release)
}

func TestCloseCancelsAndDrainsActiveAgentInstall(t *testing.T) {
	started := make(chan struct{})
	s := newTestService("darwin", "npm")
	s.installCapabilities = installCapabilitiesStub{prefix: "/Users/test/.npm", writable: true}
	s.commands = commandRunnerFunc(func(ctx context.Context, _ []string, _, _ io.Writer) error {
		close(started)
		<-ctx.Done()
		return ctx.Err()
	})

	if _, err := s.StartAgent(context.Background(), TargetCodex, "npm"); err != nil {
		t.Fatalf("StartAgent: %v", err)
	}
	<-started
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := s.Close(ctx); err != nil {
		t.Fatalf("Close: %v", err)
	}
	job, err := s.Status(context.Background(), TargetCodex)
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if job.Status != StatusInterrupted {
		t.Fatalf("status after Close = %q, want interrupted", job.Status)
	}
}

func TestCloseCancelsAndDrainsLegacyClaudeInstall(t *testing.T) {
	started := make(chan struct{})
	s := newTestService("darwin", "npm")
	s.commands = commandRunnerFunc(func(ctx context.Context, _ []string, _, _ io.Writer) error {
		close(started)
		<-ctx.Done()
		return ctx.Err()
	})

	if _, err := s.Start(context.Background(), TargetClaude); err != nil {
		t.Fatalf("Start Claude: %v", err)
	}
	<-started
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := s.Close(ctx); err != nil {
		t.Fatalf("Close: %v", err)
	}
	job, err := s.Status(context.Background(), TargetClaude)
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if job.Status != StatusInterrupted {
		t.Fatalf("status after Close = %q, want interrupted", job.Status)
	}
}

func TestAgentVerificationGetsFreshDaemonContext(t *testing.T) {
	s := newTestService("darwin", "npm")
	s.installCapabilities = installCapabilitiesStub{prefix: "/Users/test/.npm", writable: true}
	s.commands = commandRunnerFunc(func(context.Context, []string, io.Writer, io.Writer) error { return nil })
	s.verifier = harnessVerifierFunc(func(ctx context.Context, _ Target) (VerifyResult, error) {
		if _, hasDeadline := ctx.Deadline(); hasDeadline {
			return VerifyResult{}, errors.New("verification inherited installer deadline")
		}
		return VerifyResult{ResolvedPath: "/Users/test/.npm/bin/codex"}, nil
	})

	if _, err := s.StartAgent(context.Background(), TargetCodex, "npm"); err != nil {
		t.Fatalf("StartAgent: %v", err)
	}
	waitForStatus(t, s, TargetCodex, StatusSucceeded)
}

func TestAgentInstallVerificationFailureIsTerminalFailure(t *testing.T) {
	store := newInstallJobStoreFake()
	s := newTestService("darwin", "brew")
	s.jobStore = store
	s.commands = commandRunnerFunc(func(context.Context, []string, io.Writer, io.Writer) error { return nil })
	s.verifier = harnessVerifierFunc(func(context.Context, Target) (VerifyResult, error) {
		return VerifyResult{ResolvedPath: "/opt/homebrew/bin/codex", Output: "bad version output"}, errors.New("version probe failed")
	})

	if _, err := s.StartAgent(context.Background(), TargetCodex, "homebrew"); err != nil {
		t.Fatalf("StartAgent: %v", err)
	}
	waitForStatus(t, s, TargetCodex, StatusFailed)
	job, _ := s.Status(context.Background(), TargetCodex)
	if !strings.Contains(job.Error, "version probe failed") || !strings.Contains(job.Output, "bad version output") {
		t.Fatalf("failed job = %+v", job)
	}
}

func TestVerifyAgainDoesNotRunInstaller(t *testing.T) {
	store := newInstallJobStoreFake()
	s := newTestService("darwin", "brew")
	s.jobStore = store
	installCalls := 0
	s.commands = commandRunnerFunc(func(context.Context, []string, io.Writer, io.Writer) error {
		installCalls++
		return nil
	})
	s.verifier = harnessVerifierFunc(func(context.Context, Target) (VerifyResult, error) {
		return VerifyResult{ResolvedPath: "/opt/homebrew/bin/codex", Output: "codex 1.2.3"}, nil
	})

	job, err := s.Verify(context.Background(), TargetCodex)
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if job.Status != StatusVerifying {
		t.Fatalf("initial status = %q, want verifying", job.Status)
	}
	waitForStatus(t, s, TargetCodex, StatusSucceeded)
	if installCalls != 0 {
		t.Fatalf("installer calls = %d, want 0", installCalls)
	}
}

func TestVerifyPersistenceFailureDoesNotLeavePhantomActiveJob(t *testing.T) {
	store := newInstallJobStoreFake()
	store.upsertErr = errors.New("database unavailable")
	s := newTestService("darwin", "brew")
	s.jobStore = store
	verifyCalls := 0
	s.verifier = harnessVerifierFunc(func(context.Context, Target) (VerifyResult, error) {
		verifyCalls++
		return VerifyResult{ResolvedPath: "/opt/homebrew/bin/codex", Output: "codex 1.2.3"}, nil
	})

	if _, err := s.Verify(context.Background(), TargetCodex); err == nil {
		t.Fatal("Verify error = nil, want persistence failure")
	}
	store.mu.Lock()
	store.upsertErr = nil
	store.mu.Unlock()

	job, err := s.Verify(context.Background(), TargetCodex)
	if err != nil {
		t.Fatalf("retry Verify: %v", err)
	}
	if job.Status != StatusVerifying {
		t.Fatalf("retry status = %q, want verifying", job.Status)
	}
	waitForStatus(t, s, TargetCodex, StatusSucceeded)
	if verifyCalls != 1 {
		t.Fatalf("verifier calls = %d, want 1", verifyCalls)
	}
}

func TestRecoverInterruptsAndHydratesDurableJobs(t *testing.T) {
	store := newInstallJobStoreFake()
	started := time.Now().Add(-time.Minute).UTC()
	store.records[string(TargetCodex)] = ports.AgentInstallJobRecord{
		Target: string(TargetCodex), Status: string(StatusVerifying), Method: "npm", StartedAt: started, UpdatedAt: started,
	}
	s := newTestService("darwin", "npm")
	s.jobStore = store
	s.installCapabilities = installCapabilitiesStub{prefix: "/Users/test/.npm", writable: true}
	installCalls := 0
	s.commands = commandRunnerFunc(func(context.Context, []string, io.Writer, io.Writer) error {
		installCalls++
		return nil
	})
	s.verifier = harnessVerifierFunc(func(context.Context, Target) (VerifyResult, error) {
		return VerifyResult{ResolvedPath: "/Users/test/.npm/bin/codex"}, nil
	})
	if err := s.Recover(context.Background()); err != nil {
		t.Fatalf("Recover: %v", err)
	}
	job, err := s.Status(context.Background(), TargetCodex)
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if job.Status != StatusInterrupted || job.FinishedAt == nil || job.Error == "" {
		t.Fatalf("recovered job = %+v", job)
	}
	if _, err := s.StartAgent(context.Background(), TargetCodex, "npm"); err != nil {
		t.Fatalf("retry interrupted install: %v", err)
	}
	waitForStatus(t, s, TargetCodex, StatusSucceeded)
	if installCalls != 1 {
		t.Fatalf("retry installer calls = %d, want 1", installCalls)
	}
}

func TestListAgentJobsReturnsDurableJobs(t *testing.T) {
	store := newInstallJobStoreFake()
	now := time.Now().UTC()
	store.records[string(TargetCodex)] = ports.AgentInstallJobRecord{Target: string(TargetCodex), Status: string(StatusFailed), StartedAt: now, UpdatedAt: now}
	s := newTestService("darwin", "npm")
	s.jobStore = store
	jobs, err := s.AgentJobs(context.Background())
	if err != nil {
		t.Fatalf("AgentJobs: %v", err)
	}
	if len(jobs) != 1 || jobs[0].Target != TargetCodex || jobs[0].Status != StatusFailed {
		t.Fatalf("jobs = %+v", jobs)
	}
}

func TestTerminalPersistenceFailureOverridesStaleActiveDurableJob(t *testing.T) {
	store := newInstallJobStoreFake()
	store.upsertErrForStatus = map[string]error{string(StatusSucceeded): errors.New("database unavailable")}
	s := newTestService("darwin", "npm")
	s.installCapabilities = installCapabilitiesStub{prefix: "/Users/test/.npm", writable: true}
	s.jobStore = store
	s.commands = commandRunnerFunc(func(context.Context, []string, io.Writer, io.Writer) error { return nil })
	s.verifier = harnessVerifierFunc(func(context.Context, Target) (VerifyResult, error) {
		return VerifyResult{ResolvedPath: "/Users/test/.npm/bin/codex"}, nil
	})

	if _, err := s.StartAgent(context.Background(), TargetCodex, "npm"); err != nil {
		t.Fatalf("StartAgent: %v", err)
	}
	deadline := time.Now().Add(time.Second)
	for {
		s.mu.Lock()
		terminal := s.jobs[TargetCodex] != nil && !activeStatus(s.jobs[TargetCodex].Status)
		s.mu.Unlock()
		if terminal || time.Now().After(deadline) {
			break
		}
		time.Sleep(time.Millisecond)
	}

	job, err := s.Status(context.Background(), TargetCodex)
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if job.Status != StatusFailed || !strings.Contains(job.Error, "persist terminal operation state") {
		t.Fatalf("Status returned stale durable job: %+v", job)
	}
	jobs, err := s.AgentJobs(context.Background())
	if err != nil {
		t.Fatalf("AgentJobs: %v", err)
	}
	if len(jobs) != 1 || jobs[0].Status != StatusFailed || !strings.Contains(jobs[0].Error, "persist terminal operation state") {
		t.Fatalf("AgentJobs returned stale durable jobs: %+v", jobs)
	}
}
