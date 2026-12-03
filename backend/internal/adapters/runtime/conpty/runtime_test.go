package conpty

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/adapters/runtime/conpty/ptyregistry"
	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
)

// livePID returns a PID that is guaranteed to be alive (the current process).
// Using this as the fake pty-host PID means ptyregistry.List() will not prune
// the entry during tests. Do NOT use this for the Destroy test: Destroy calls
// Kill on the pid, so use deadPID() there instead.
func livePID() int { return os.Getpid() }

func TestRuntimeProvidesStyledRenderedTerminalOutput(t *testing.T) {
	isolateRegistry(t)
	hosts := map[string]*inProcHost{}
	runtime := New(Options{Spawner: fakeSpawnerFor(t, hosts, livePID())})
	var candidate any = runtime
	if _, ok := candidate.(ports.StyledTerminalOutputReader); !ok {
		t.Fatal("ConPTY runtime must expose its rendered current surface")
	}

	handle, err := runtime.Create(context.Background(), ports.RuntimeConfig{
		SessionID:     "sess-styled",
		WorkspacePath: "/tmp/w",
		Argv:          []string{"sh"},
	})
	if err != nil {
		t.Fatal(err)
	}
	host := hosts[handle.ID]
	defer host.cleanup(t)

	if _, err := host.pty.WriteOutput([]byte("\x1b[2J\x1b[HOLD TRANSCRIPT\n")); err != nil {
		t.Fatal(err)
	}
	current := "\x1b[2J\x1b[H────────────────\n❯ \x1b[2mAsk a question\x1b[0m\n────────────────\n"
	if _, err := host.pty.WriteOutput([]byte(current)); err != nil {
		t.Fatal(err)
	}

	deadline := time.Now().Add(time.Second)
	for {
		output, outputErr := runtime.GetStyledOutput(context.Background(), handle, 10)
		if outputErr != nil {
			t.Fatal(outputErr)
		}
		if strings.Contains(output, "Ask a question") {
			if strings.Contains(output, "OLD TRANSCRIPT") {
				t.Fatalf("styled output retained overwritten history: %q", output)
			}
			if !strings.Contains(output, "\x1b[") {
				t.Fatalf("styled output lost ANSI cell styling: %q", output)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("rendered current surface never became observable: %q", output)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestRuntimeRejectsStyledOutputFromARecoveredLegacyHost(t *testing.T) {
	isolateRegistry(t)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	requestType := make(chan byte, 1)
	serverDone := make(chan error, 1)
	go func() {
		conn, acceptErr := listener.Accept()
		if acceptErr != nil {
			serverDone <- acceptErr
			return
		}
		defer func() { _ = conn.Close() }()
		header := make([]byte, 5)
		if _, readErr := io.ReadFull(conn, header); readErr != nil {
			serverDone <- readErr
			return
		}
		requestType <- header[0]
		payload := []byte(fmt.Sprintf(`{"alive":true,"pid":%d}`, livePID()))
		frame, encodeErr := EncodeMessage(MsgStatusRes, payload)
		if encodeErr != nil {
			serverDone <- encodeErr
			return
		}
		_, writeErr := conn.Write(frame)
		serverDone <- writeErr
	}()

	if err := ptyregistry.Register(context.Background(), ptyregistry.Entry{
		SessionID: "sess-legacy", PtyHostPID: livePID(), PipePath: listener.Addr().String(),
		RegisteredAt: time.Now().UTC().Format(time.RFC3339),
	}); err != nil {
		t.Fatal(err)
	}
	runtime := New(Options{})
	_, err = runtime.GetStyledOutput(context.Background(), ports.RuntimeHandle{ID: "sess-legacy"}, 10)
	if !errors.Is(err, ports.ErrStyledTerminalOutputUnavailable) {
		t.Fatalf("GetStyledOutput error = %v, want ErrStyledTerminalOutputUnavailable", err)
	}
	if got := <-requestType; got != MsgStatusReq {
		t.Fatalf("legacy host request = 0x%02x, want capability-safe MsgStatusReq", got)
	}
	if serverErr := <-serverDone; serverErr != nil {
		t.Fatal(serverErr)
	}
	_ = listener.Close()

	// The negotiated legacy result is cached per adopted host. A second call
	// must return the capability sentinel without dialing the now-closed socket.
	_, err = runtime.GetStyledOutput(context.Background(), ports.RuntimeHandle{ID: "sess-legacy"}, 10)
	if !errors.Is(err, ports.ErrStyledTerminalOutputUnavailable) {
		t.Fatalf("cached GetStyledOutput error = %v, want ErrStyledTerminalOutputUnavailable", err)
	}
}

// ---------------------------------------------------------------------------
// Test harness: in-process pty-host backed by a fakePTY.
// ---------------------------------------------------------------------------

// inProcHost starts a Serve engine with a fakePTY on a real 127.0.0.1:0
// listener and returns a fake spawner that returns that addr and a fake pid.
// The caller must call cleanup() to shut down the host.
type inProcHost struct {
	addr   string
	pid    int
	pty    *fakePTY
	ring   *Ring
	cancel context.CancelFunc
	done   chan error
	ln     net.Listener
}

func startInProcHost(t *testing.T, sessionID string, fakePID int) *inProcHost {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	pty := newFakePTY(fakePID)
	ring := NewRing()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- Serve(ctx, ServeConfig{
			SessionID: sessionID,
			Listener:  ln,
			PTY:       pty,
			Ring:      ring,
		})
	}()
	return &inProcHost{
		addr:   ln.Addr().String(),
		pid:    fakePID,
		pty:    pty,
		ring:   ring,
		cancel: cancel,
		done:   done,
		ln:     ln,
	}
}

func (h *inProcHost) cleanup(t *testing.T) {
	t.Helper()
	h.cancel()
	select {
	case <-h.done:
	case <-time.After(2 * time.Second):
		t.Log("warning: inProcHost did not stop within 2s")
	}
}

// fakeSpawnerFor returns a hostSpawner that starts an in-process host for a
// single session ID and records which sessions have been spawned.
// The returned map maps sessionID -> *inProcHost for test inspection.
func fakeSpawnerFor(t *testing.T, hosts map[string]*inProcHost, fakePID int) hostSpawner {
	t.Helper()
	return func(ctx context.Context, sessionID, cwd string, argv []string, env map[string]string, _ HostOptions) (string, int, error) {
		h := startInProcHost(t, sessionID, fakePID)
		if hosts != nil {
			hosts[sessionID] = h
		}
		return h.addr, h.pid, nil
	}
}

// ---------------------------------------------------------------------------
// Redirect ptyregistry to a temp HOME so tests don't pollute ~/.tallpine
// ---------------------------------------------------------------------------

func isolateRegistry(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
}

// ---------------------------------------------------------------------------
// Tests
// ---------------------------------------------------------------------------

// TestCreate_RegistersSession verifies Create returns {ID: sessionID}, writes
// to the in-memory map, and registers in the ptyregistry.
func TestCreate_RegistersSession(t *testing.T) {
	isolateRegistry(t)
	hosts := map[string]*inProcHost{}
	rt := New(Options{Spawner: fakeSpawnerFor(t, hosts, livePID())})

	ctx := context.Background()
	handle, err := rt.Create(ctx, ports.RuntimeConfig{
		SessionID:     domain.SessionID("sess-abc"),
		WorkspacePath: "/tmp/workspace",
		Argv:          []string{"claude-code"},
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	if handle.ID != "sess-abc" {
		t.Fatalf("handle.ID = %q, want %q", handle.ID, "sess-abc")
	}

	// In-memory map must have the entry.
	rt.mu.Lock()
	sess := rt.sessions["sess-abc"]
	rt.mu.Unlock()
	if sess == nil {
		t.Fatal("session not in in-memory map after Create")
	}

	// Registry must have the entry.
	entries, err := ptyregistry.List(context.Background())
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	var found bool
	for _, e := range entries {
		if e.SessionID == "sess-abc" {
			found = true
		}
	}
	if !found {
		t.Fatal("session not in registry after Create")
	}

	hosts["sess-abc"].cleanup(t)
}

// TestCreate_RunFilePathScopesRegistryToInstanceDir verifies Create honors
// Options.RunFilePath, registering into that instance's own registry file
// instead of the ~/.tallpine default. This is the fix for two Tallpine daemon instances
// on one machine (e.g. a headless dev daemon and the desktop app) silently
// sharing one pty-host registry and cross-wiring same-named sessions.
func TestCreate_RunFilePathScopesRegistryToInstanceDir(t *testing.T) {
	isolateRegistry(t)
	instanceDir := t.TempDir()
	hosts := map[string]*inProcHost{}
	rt := New(Options{
		Spawner:     fakeSpawnerFor(t, hosts, livePID()),
		RunFilePath: filepath.Join(instanceDir, "running.json"),
	})

	handle, err := rt.Create(context.Background(), ports.RuntimeConfig{
		SessionID:     domain.SessionID("sess-scoped"),
		WorkspacePath: "/tmp/workspace",
		Argv:          []string{"claude-code"},
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if handle.ID != "sess-scoped" {
		t.Fatalf("handle.ID = %q, want %q", handle.ID, "sess-scoped")
	}
	defer hosts["sess-scoped"].cleanup(t)

	wantPath := filepath.Join(instanceDir, "windows-pty-hosts.json")
	if _, err := os.Stat(wantPath); err != nil {
		t.Fatalf("expected registry at instance dir %s: %v", wantPath, err)
	}
}

// TestCreate_DuplicateErrors verifies a second Create for the same session id fails.
func TestCreate_DuplicateErrors(t *testing.T) {
	isolateRegistry(t)
	hosts := map[string]*inProcHost{}
	rt := New(Options{Spawner: fakeSpawnerFor(t, hosts, livePID())})
	ctx := context.Background()

	if _, err := rt.Create(ctx, ports.RuntimeConfig{
		SessionID:     "sess-dup",
		WorkspacePath: "/tmp/w",
		Argv:          []string{"sh"},
	}); err != nil {
		t.Fatalf("first Create: %v", err)
	}

	_, err := rt.Create(ctx, ports.RuntimeConfig{
		SessionID:     "sess-dup",
		WorkspacePath: "/tmp/w",
		Argv:          []string{"sh"},
	})
	if err == nil {
		t.Fatal("expected error on duplicate Create, got nil")
	}
	if !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("error %q should contain 'already exists'", err.Error())
	}

	hosts["sess-dup"].cleanup(t)
}

// TestCreate_InvalidIDErrors verifies Create rejects invalid session ids.
func TestCreate_InvalidIDErrors(t *testing.T) {
	isolateRegistry(t)
	rt := New(Options{Spawner: fakeSpawnerFor(t, nil, livePID())})
	ctx := context.Background()

	for _, bad := range []string{"", "has space", "has/slash", "has.dot"} {
		_, err := rt.Create(ctx, ports.RuntimeConfig{
			SessionID:     domain.SessionID(bad),
			WorkspacePath: "/tmp/w",
			Argv:          []string{"sh"},
		})
		if err == nil {
			t.Fatalf("Create(%q): expected error for invalid id, got nil", bad)
		}
	}
}

// TestSendMessage_DeliversChunkedTextAndEnter verifies clientSendMessage sends
// the text + "\r" to the fakePTY input.
func TestSendMessage_DeliversChunkedTextAndEnter(t *testing.T) {
	isolateRegistry(t)
	hosts := map[string]*inProcHost{}
	rt := New(Options{Spawner: fakeSpawnerFor(t, hosts, livePID())})
	ctx := context.Background()

	handle, err := rt.Create(ctx, ports.RuntimeConfig{
		SessionID:     "sess-sm",
		WorkspacePath: "/tmp/w",
		Argv:          []string{"sh"},
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	h := hosts["sess-sm"]
	defer h.cleanup(t)

	msg := "hello world"
	// Collect PTY input in background.
	inputC := make(chan []byte, 4)
	go func() {
		buf := make([]byte, 1024)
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

	if err := rt.SendMessage(ctx, handle, msg); err != nil {
		t.Fatalf("SendMessage: %v", err)
	}

	// Collect all received bytes within 2s.
	var received []byte
	deadline := time.After(2 * time.Second)
	// Expect at least msg + "\r".
	for !bytes.Contains(received, []byte("\r")) {
		select {
		case chunk := <-inputC:
			received = append(received, chunk...)
		case <-deadline:
			t.Fatalf("timeout waiting for PTY input; got %q so far", received)
		}
	}

	if !bytes.HasPrefix(received, []byte(msg)) {
		t.Fatalf("PTY input = %q, want prefix %q then \\r", received, msg)
	}
	if !bytes.Contains(received, []byte("\r")) {
		t.Fatalf("PTY input = %q, missing trailing \\r", received)
	}
}

func TestSendInputDeliversEscapeByte(t *testing.T) {
	isolateRegistry(t)
	hosts := map[string]*inProcHost{}
	rt := New(Options{Spawner: fakeSpawnerFor(t, hosts, livePID())})
	handle, err := rt.Create(context.Background(), ports.RuntimeConfig{
		SessionID: "sess-escape", WorkspacePath: "/tmp/w", Argv: []string{"sh"},
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	h := hosts["sess-escape"]
	defer h.cleanup(t)

	if err := rt.SendInput(context.Background(), handle, "\x1b"); err != nil {
		t.Fatalf("SendInput: %v", err)
	}
	inputC := make(chan []byte, 1)
	go func() {
		buf := make([]byte, 8)
		n, _ := h.pty.inR.Read(buf)
		inputC <- append([]byte(nil), buf[:n]...)
	}()
	select {
	case got := <-inputC:
		if string(got) != "\x1b" {
			t.Fatalf("input = %q, want Escape", got)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for Escape input")
	}
}

// TestSendMessage_LargeMessageChunked verifies a message > 512 runes is
// delivered correctly (host receives full text + "\r").
func TestSendMessage_LargeMessageChunked(t *testing.T) {
	isolateRegistry(t)
	hosts := map[string]*inProcHost{}
	rt := New(Options{Spawner: fakeSpawnerFor(t, hosts, livePID())})
	ctx := context.Background()

	handle, _ := rt.Create(ctx, ports.RuntimeConfig{
		SessionID:     "sess-lg",
		WorkspacePath: "/tmp/w",
		Argv:          []string{"sh"},
	})
	h := hosts["sess-lg"]
	defer h.cleanup(t)

	// Build a message longer than 512 runes (use multi-byte runes to test
	// rune-boundary splitting).
	var sb strings.Builder
	for i := 0; i < 600; i++ {
		sb.WriteRune('A' + rune(i%26))
	}
	msg := sb.String()

	inputDone := make(chan []byte, 1)
	go func() {
		// Read until we see "\r".
		var acc []byte
		buf := make([]byte, 4096)
		for {
			n, err := h.pty.inR.Read(buf)
			if n > 0 {
				acc = append(acc, buf[:n]...)
			}
			if bytes.Contains(acc, []byte("\r")) {
				inputDone <- acc
				return
			}
			if err != nil {
				inputDone <- acc
				return
			}
		}
	}()

	if err := rt.SendMessage(ctx, handle, msg); err != nil {
		t.Fatalf("SendMessage: %v", err)
	}

	select {
	case got := <-inputDone:
		// Strip trailing \r for comparison.
		trimmed := strings.TrimSuffix(string(got), "\r")
		if trimmed != msg {
			t.Fatalf("PTY received %d chars, want %d\ngot:  %q\nwant: %q", len(trimmed), len(msg), trimmed[:min(50, len(trimmed))], msg[:min(50, len(msg))])
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timeout waiting for large message delivery")
	}
}

// TestGetOutput_ReturnsRingTail verifies GetOutput returns the ring's tail.
func TestGetOutput_ReturnsRingTail(t *testing.T) {
	isolateRegistry(t)
	hosts := map[string]*inProcHost{}
	rt := New(Options{Spawner: fakeSpawnerFor(t, hosts, livePID())})
	ctx := context.Background()

	handle, _ := rt.Create(ctx, ports.RuntimeConfig{
		SessionID:     "sess-go",
		WorkspacePath: "/tmp/w",
		Argv:          []string{"sh"},
	})
	h := hosts["sess-go"]
	defer h.cleanup(t)

	// Seed the ring.
	h.ring.Append([]byte("line1\nline2\nline3\n"))

	text, err := rt.GetOutput(ctx, handle, 2)
	if err != nil {
		t.Fatalf("GetOutput: %v", err)
	}
	want := h.ring.Tail(2)
	if text != want {
		t.Fatalf("GetOutput = %q, want %q", text, want)
	}
}

// TestIsAlive_TrueWhileServing_FalseAfterClose verifies IsAlive returns true
// while the host listens and false after its listener is closed.
func TestIsAlive_TrueWhileServing_FalseAfterClose(t *testing.T) {
	isolateRegistry(t)
	hosts := map[string]*inProcHost{}
	rt := New(Options{Spawner: fakeSpawnerFor(t, hosts, livePID())})
	ctx := context.Background()

	handle, _ := rt.Create(ctx, ports.RuntimeConfig{
		SessionID:     "sess-ia",
		WorkspacePath: "/tmp/w",
		Argv:          []string{"sh"},
	})
	h := hosts["sess-ia"]

	alive, err := rt.IsAlive(ctx, handle)
	if err != nil {
		t.Fatalf("IsAlive: %v", err)
	}
	if !alive {
		t.Fatal("expected IsAlive=true while serving")
	}

	// Shut down the host.
	h.cancel()
	<-h.done

	// Give the listener a moment to close.
	time.Sleep(100 * time.Millisecond)

	alive2, err2 := rt.IsAlive(ctx, handle)
	if err2 != nil {
		t.Fatalf("IsAlive after close: %v", err2)
	}
	if alive2 {
		t.Fatal("expected IsAlive=false after host closed")
	}
}

func TestSupervisedProcessExitKeepsHostAlive(t *testing.T) {
	isolateRegistry(t)
	hosts := map[string]*inProcHost{}
	rt := New(Options{Spawner: fakeSpawnerFor(t, hosts, livePID())})
	ctx := context.Background()

	handle, err := rt.Create(ctx, ports.RuntimeConfig{
		SessionID:     "sess-supervised",
		WorkspacePath: "/tmp/w",
		Argv:          []string{"ao", "agent-process", "supervise"},
		Env:           map[string]string{runtimeLaunchIDEnv: "launch-current"},
	})
	if err != nil {
		t.Fatal(err)
	}
	h := hosts["sess-supervised"]
	t.Cleanup(func() { h.cleanup(t) })

	if alive, err := rt.IsSupervisedProcessAlive(ctx, handle, ports.SupervisedProcessRef{}); err != nil || !alive {
		t.Fatalf("supervised process before exit = (%v, %v), want (true, nil)", alive, err)
	}
	if alive, err := rt.IsSupervisedProcessAlive(ctx, handle, ports.SupervisedProcessRef{SessionID: "sess-supervised", LaunchID: "launch-stale"}); err != nil || alive {
		t.Fatalf("stale supervised generation = (%v, %v), want (false, nil)", alive, err)
	}
	if alive, err := rt.IsSupervisedProcessAlive(ctx, handle, ports.SupervisedProcessRef{SessionID: "sess-supervised", LaunchID: "launch-current"}); err != nil || !alive {
		t.Fatalf("current supervised generation = (%v, %v), want (true, nil)", alive, err)
	}
	if alive, err := rt.IsExactSupervisedProcessAlive(ctx, handle, ports.SupervisedProcessRef{SessionID: "sess-supervised", LaunchID: "launch-current"}); err != nil || !alive {
		t.Fatalf("exact current supervised generation = (%v, %v), want (true, nil)", alive, err)
	}
	if alive, err := rt.IsExactSupervisedProcessAlive(ctx, handle, ports.SupervisedProcessRef{SessionID: "sess-supervised", LaunchID: "launch-stale"}); err != nil || alive {
		t.Fatalf("exact stale supervised generation = (%v, %v), want (false, nil)", alive, err)
	}
	h.pty.signalExit(42)

	deadline := time.Now().Add(time.Second)
	for {
		alive, probeErr := rt.IsSupervisedProcessAlive(ctx, handle, ports.SupervisedProcessRef{})
		if probeErr != nil {
			t.Fatal(probeErr)
		}
		if !alive {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("supervised process remained alive after PTY exit")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if alive, probeErr := rt.IsAlive(ctx, handle); probeErr != nil || !alive {
		t.Fatalf("runtime host after child exit = (%v, %v), want (true, nil)", alive, probeErr)
	}
}

// TestIsAlive_FalseForUnknownSession verifies IsAlive returns (false, nil) for
// a session not in the map or registry.
func TestIsAlive_FalseForUnknownSession(t *testing.T) {
	isolateRegistry(t)
	rt := New(Options{Spawner: fakeSpawnerFor(t, nil, livePID())})
	ctx := context.Background()

	alive, err := rt.IsAlive(ctx, ports.RuntimeHandle{ID: "ghost-session"})
	if err != nil {
		t.Fatalf("IsAlive: unexpected error: %v", err)
	}
	if alive {
		t.Fatal("expected IsAlive=false for unknown session")
	}
}

type processKillerFunc func() error

func (f processKillerFunc) Kill() error { return f() }

// Ensure the packages compile (import check).
var _ = io.Discard
