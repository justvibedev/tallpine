package conpty

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/adapters/runtime/conpty/ptyregistry"
	"tallpine.eu/tallpine/backend/internal/ports"
)

// deadPID returns a PID that is guaranteed to be dead (no process). This is
// used in Destroy tests so the force-kill step is a safe no-op.
// ponytail: PID 2147483647 (MaxInt32) is never a real process; signal-0 returns ESRCH.
func deadPID() int { return 2147483647 }

func TestProbeFencedRuntimeCompleteRegistryAbsentIsDead(t *testing.T) {
	isolateRegistry(t)
	rt := New(Options{})

	got := rt.ProbeFencedRuntime(context.Background(), ports.FencedRuntimeRef{
		Handle: ports.RuntimeHandle{ID: "sess-absent"}, SessionID: "sess-absent", Generation: "launch-1",
	})
	if got.Liveness != ports.FencedDead || got.Reason != ports.FencedReasonExactAbsent {
		t.Fatalf("ProbeFencedRuntime absent = %+v, want dead/exact_absent", got)
	}
}

func TestProbeFencedRuntimeRegistryMalformedIsUnknown(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "windows-pty-hosts.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	rt := New(Options{RunFilePath: filepath.Join(dir, "running.json")})

	got := rt.ProbeFencedRuntime(context.Background(), ports.FencedRuntimeRef{
		Handle: ports.RuntimeHandle{ID: "sess-malformed"}, SessionID: "sess-malformed", Generation: "launch-1",
	})
	if got.Liveness != ports.FencedUnknown || got.Reason != ports.FencedReasonRegistryMalformed {
		t.Fatalf("ProbeFencedRuntime malformed = %+v, want unknown/registry_malformed", got)
	}
}

func TestRegistryResolutionHonorsCallerCancellation(t *testing.T) {
	isolateRegistry(t)
	spawnCalls := 0
	rt := New(Options{Spawner: func(context.Context, string, string, []string, map[string]string, HostOptions) (string, int, error) {
		spawnCalls++
		return "127.0.0.1:1", livePID(), nil
	}})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, createErr := rt.Create(ctx, ports.RuntimeConfig{
		SessionID: "sess-cancelled", WorkspacePath: t.TempDir(), Argv: []string{"codex"},
	})
	if !errors.Is(createErr, context.Canceled) || spawnCalls != 0 {
		t.Fatalf("Create cancelled during resolution = err %v spawnCalls %d, want context cancellation before spawn", createErr, spawnCalls)
	}
	if err := rt.Destroy(ctx, ports.RuntimeHandle{ID: "sess-cancelled"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("Destroy cancelled during resolution = %v, want context cancellation", err)
	}
	if _, err := rt.IsAlive(ctx, ports.RuntimeHandle{ID: "sess-cancelled"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("IsAlive cancelled during resolution = %v, want context cancellation", err)
	}
	probe := rt.ProbeFencedRuntime(ctx, ports.FencedRuntimeRef{
		Handle: ports.RuntimeHandle{ID: "sess-cancelled"}, SessionID: "sess-cancelled", Generation: "launch-1",
	})
	if probe.Liveness != ports.FencedUnknown || probe.Reason != ports.FencedReasonProbeFailed {
		t.Fatalf("ProbeFencedRuntime cancelled during resolution = %+v, want unknown/probe_failed", probe)
	}
}

func TestCreateAndDestroyPassCallerContextToRegistryMutations(t *testing.T) {
	isolateRegistry(t)
	type contextKey struct{}
	ctx := context.WithValue(context.Background(), contextKey{}, "registry-mutation")
	rt := New(Options{Spawner: func(context.Context, string, string, []string, map[string]string, HostOptions) (string, int, error) {
		return "127.0.0.1:1", livePID(), nil
	}})
	rt.killHost = func(string) error { return nil }
	rt.pidIsAlive = func(int) bool { return false }
	registerCalls := 0
	rt.registerHost = func(got context.Context, _ ptyregistry.Entry) error {
		registerCalls++
		if got.Value(contextKey{}) != "registry-mutation" {
			t.Fatalf("Register context value = %v, want caller context", got.Value(contextKey{}))
		}
		return nil
	}
	rt.unregisterHost = func(got context.Context, _ string) error {
		if got.Value(contextKey{}) != "registry-mutation" {
			t.Fatalf("Unregister context value = %v, want caller context", got.Value(contextKey{}))
		}
		return nil
	}

	handle, err := rt.Create(ctx, ports.RuntimeConfig{
		SessionID: "sess-registry-context", WorkspacePath: t.TempDir(), Argv: []string{"codex"},
		Env: map[string]string{runtimeLaunchIDEnv: "registry-context-launch"},
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if registerCalls != 2 {
		t.Fatalf("Register calls = %d, want reservation and ready updates", registerCalls)
	}
	if err := rt.Destroy(ctx, handle); err != nil {
		t.Fatalf("Destroy: %v", err)
	}
}

func TestProbeFencedRuntimeGenerationMismatchIsUnknown(t *testing.T) {
	isolateRegistry(t)
	rt := New(Options{})
	rt.sessions["sess-mismatch"] = &hostSession{addr: "127.0.0.1:1", pid: livePID(), launchID: "launch-old"}

	got := rt.ProbeFencedRuntime(context.Background(), ports.FencedRuntimeRef{
		Handle: ports.RuntimeHandle{ID: "sess-mismatch"}, SessionID: "sess-mismatch", Generation: "launch-new",
	})
	if got.Liveness != ports.FencedUnknown || got.Reason != ports.FencedReasonGenerationMismatch {
		t.Fatalf("ProbeFencedRuntime mismatch = %+v, want unknown/generation_mismatch", got)
	}
}

func TestPartialCreateCleanupFailureReturnsRuntimeEffectEvidence(t *testing.T) {
	isolateRegistry(t)
	createErr := errors.New("spawn response lost")
	rt := New(Options{Spawner: func(context.Context, string, string, []string, map[string]string, HostOptions) (string, int, error) {
		return "127.0.0.1:1", livePID(), createErr
	}})
	rt.killHost = func(string) error { return errors.New("cleanup denied") }
	rt.pidIsAlive = func(int) bool { return true }
	rt.processFinder = func(int) (processKiller, error) { return nil, errors.New("permission denied") }
	rt.destroyWait = 0

	handle, err := rt.Create(context.Background(), ports.RuntimeConfig{
		SessionID: "sess-partial", WorkspacePath: "/tmp/ws", Argv: []string{"codex"},
	})
	if handle.ID != "" || err == nil {
		t.Fatalf("Create partial = (%+v, %v), want empty direct handle and evidence error", handle, err)
	}
	var effect ports.RuntimeEffectError
	if !errors.As(err, &effect) {
		t.Fatalf("Create error %T does not implement RuntimeEffectError", err)
	}
	if effect.PossibleHandle().ID != "sess-partial" || effect.EffectOutcome() != ports.RuntimeEffectPossible || effect.CleanupOutcome() != ports.RuntimeCleanupFailed {
		t.Fatalf("Create effect evidence = handle %+v effect %q cleanup %q", effect.PossibleHandle(), effect.EffectOutcome(), effect.CleanupOutcome())
	}
}

// TestDestroy_KillsHostAndCleansUp verifies Destroy triggers clientKill,
// removes the map + registry entry, and is idempotent on second call.
// Uses deadPID() so the force-kill step is a safe no-op (the fake pty-host
// has no real OS process; clientKill already shut it down via the loopback).
func TestDestroy_KillsHostAndCleansUp(t *testing.T) {
	isolateRegistry(t)
	hosts := map[string]*inProcHost{}
	rt := New(Options{Spawner: fakeSpawnerFor(t, hosts, deadPID())})
	ctx := context.Background()

	handle, err := rt.Create(ctx, ports.RuntimeConfig{
		SessionID:     "sess-destroy",
		WorkspacePath: "/tmp/w",
		Argv:          []string{"sh"},
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	h := hosts["sess-destroy"]

	// Destroy should succeed.
	if err := rt.Destroy(ctx, handle); err != nil {
		t.Fatalf("Destroy: %v", err)
	}

	// Wait for Serve to stop (clientKill triggers shutdown).
	select {
	case <-h.done:
	case <-time.After(3 * time.Second):
		t.Fatal("host did not stop after Destroy")
	}

	// fakePTY.Close must have been called.
	h.pty.closeMu.Lock()
	closed := h.pty.closed
	h.pty.closeMu.Unlock()
	if !closed {
		t.Fatal("expected fakePTY.Close() after Destroy")
	}

	// Map entry must be gone.
	rt.mu.Lock()
	_, exists := rt.sessions["sess-destroy"]
	rt.mu.Unlock()
	if exists {
		t.Fatal("expected map entry removed after Destroy")
	}

	// Registry entry must be gone.
	entries, _ := ptyregistry.List(context.Background())
	for _, e := range entries {
		if e.SessionID == "sess-destroy" {
			t.Fatal("expected registry entry removed after Destroy")
		}
	}

	// Second Destroy must be idempotent (returns nil).
	if err := rt.Destroy(ctx, handle); err != nil {
		t.Fatalf("second Destroy: expected nil, got %v", err)
	}
}

func TestDestroyRetainsSessionWhenPIDCannotBeStopped(t *testing.T) {
	isolateRegistry(t)
	rt := New(Options{})
	rt.sessions["sess-stuck"] = &hostSession{addr: "127.0.0.1:1", pid: 424242}
	rt.killHost = func(string) error { return errors.New("graceful transport failed") }
	rt.pidIsAlive = func(int) bool { return true }
	rt.processFinder = func(int) (processKiller, error) {
		return processKillerFunc(func() error { return errors.New("access denied") }), nil
	}
	rt.destroyWait = 0

	err := rt.Destroy(context.Background(), ports.RuntimeHandle{ID: "sess-stuck"})
	if err == nil || !strings.Contains(err.Error(), "still alive") || !strings.Contains(err.Error(), "access denied") {
		t.Fatalf("Destroy error = %v, want force-kill and final-liveness evidence", err)
	}
	rt.mu.Lock()
	_, retained := rt.sessions["sess-stuck"]
	rt.mu.Unlock()
	if !retained {
		t.Fatal("Destroy removed a session whose PID may still be alive")
	}
}

func TestDestroyRequiresCompleteResolutionEvidence(t *testing.T) {
	tests := []struct {
		name  string
		setup func(t *testing.T, rt *Runtime, registryPath string)
	}{
		{
			name: "malformed registry",
			setup: func(t *testing.T, _ *Runtime, registryPath string) {
				if err := os.WriteFile(registryPath, []byte("not json"), 0o600); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "unreadable registry",
			setup: func(t *testing.T, _ *Runtime, registryPath string) {
				if err := os.Mkdir(registryPath, 0o700); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "unresolved in-memory reservation",
			setup: func(_ *testing.T, rt *Runtime, _ string) {
				rt.sessions["sess-unresolved"] = nil
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			registryPath := filepath.Join(dir, "windows-pty-hosts.json")
			rt := New(Options{RunFilePath: filepath.Join(dir, "running.json")})
			t.Cleanup(func() { ptyregistry.SetRunFilePath("") })
			tt.setup(t, rt, registryPath)

			err := rt.Destroy(context.Background(), ports.RuntimeHandle{ID: "sess-unresolved"})
			if !errors.Is(err, ports.ErrRuntimeProbeInconclusive) {
				t.Fatalf("Destroy error = %v, want ErrRuntimeProbeInconclusive", err)
			}
		})
	}
}

// TestResolveViaRegistry verifies that with an empty in-memory map but a
// registry entry pointing at a live in-process host, status, styled output, and
// input still work (simulates a daemon restart).
func TestResolveViaRegistry(t *testing.T) {
	isolateRegistry(t)

	// Start a host directly (not through Create) to simulate a pre-existing
	// pty-host from a previous daemon run. Use the current process PID so
	// ptyregistry.List() does not prune the entry as dead.
	h := startInProcHost(t, "sess-reg", livePID())
	defer h.cleanup(t)

	// Manually register the host in the registry.
	err := ptyregistry.Register(context.Background(), ptyregistry.Entry{
		SessionID:    "sess-reg",
		PtyHostPID:   h.pid,
		PipePath:     h.addr, // addr stored in PipePath field
		RegisteredAt: fmt.Sprintf("%d", time.Now().Unix()),
	})
	if err != nil {
		t.Fatalf("Register: %v", err)
	}

	// Create a Runtime with an empty in-memory map (simulates daemon restart).
	rt := New(Options{Spawner: fakeSpawnerFor(t, nil, livePID())})
	ctx := context.Background()

	// IsAlive must work via registry resolution.
	alive, err := rt.IsAlive(ctx, ports.RuntimeHandle{ID: "sess-reg"})
	if err != nil {
		t.Fatalf("IsAlive via registry: %v", err)
	}
	if !alive {
		t.Fatal("expected IsAlive=true via registry resolution")
	}

	if _, err := h.pty.WriteOutput([]byte("\x1b[2J\x1b[H\x1b[2mrecovered current screen\x1b[0m")); err != nil {
		t.Fatal(err)
	}
	styledDeadline := time.Now().Add(time.Second)
	for {
		styled, styledErr := rt.GetStyledOutput(ctx, ports.RuntimeHandle{ID: "sess-reg"}, 10)
		if styledErr != nil {
			t.Fatalf("GetStyledOutput via registry: %v", styledErr)
		}
		if strings.Contains(styled, "recovered current screen") {
			break
		}
		if time.Now().After(styledDeadline) {
			t.Fatalf("recovered host styled surface never became observable: %q", styled)
		}
		time.Sleep(time.Millisecond)
	}

	// SendMessage must work via registry resolution.
	inputC := make(chan []byte, 4)
	go func() {
		buf := make([]byte, 512)
		for {
			n, err := h.pty.inR.Read(buf)
			if n > 0 {
				cp := make([]byte, n)
				copy(cp, buf[:n])
				inputC <- cp
			}
			if err != nil {
				return
			}
		}
	}()

	if err := rt.SendMessage(ctx, ports.RuntimeHandle{ID: "sess-reg"}, "ping"); err != nil {
		t.Fatalf("SendMessage via registry: %v", err)
	}

	// Collect PTY input.
	var received []byte
	deadline := time.After(3 * time.Second)
	for !bytes.Contains(received, []byte("\r")) {
		select {
		case chunk := <-inputC:
			received = append(received, chunk...)
		case <-deadline:
			t.Fatalf("timeout waiting for PTY input via registry; got %q", received)
		}
	}
	if !bytes.Contains(received, []byte("ping")) {
		t.Fatalf("PTY did not receive 'ping'; got %q", received)
	}
}
