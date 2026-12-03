package persistenthost

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestShutdownReleasesHostBeforeFreshReplacement(t *testing.T) {
	cfg := Config{SessionID: "replace", DataDir: t.TempDir(), Workdir: t.TempDir(),
		Env:  append(os.Environ(), "TALLPINE_CHAT_HOST_PROVIDER_HELPER=1", "TALLPINE_CHAT_HOST_DELAY_EXIT=1"),
		Argv: []string{os.Args[0], "-test.run=TestProviderHelper"}}
	first, err := ConnectOrStart(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = Shutdown(context.Background(), cfg.DataDir, cfg.SessionID) })
	oldPID := requestProviderPID(t, first, 1, "pid")
	_ = first.Stdin.Close()
	if err := Shutdown(context.Background(), cfg.DataDir, cfg.SessionID); err != nil {
		t.Fatal(err)
	}
	if _, err := readDescriptor(cfg.DataDir, cfg.SessionID); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("shutdown returned before host released descriptor: %v", err)
	}
	next, err := ConnectOrStart(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = next.Stdin.Close() }()
	if next.Reconnected || requestProviderPID(t, next, 1, "pid") == oldPID {
		t.Fatal("fresh replacement reconnected to the retired provider")
	}
}

func TestShutdownHonorsContextAfterDial(t *testing.T) {
	address, accepted := silentHandshakePeer(t)
	dataDir := t.TempDir()
	const sessionID = "silent-shutdown"
	if err := writeDescriptor(dataDir, Descriptor{
		Version:   ProtocolVersion,
		SessionID: sessionID,
		Address:   address,
		Token:     "token",
		PID:       os.Getpid(),
	}); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan error, 1)
	go func() { result <- Shutdown(ctx, dataDir, sessionID) }()

	serverConn := awaitSilentHandshake(t, accepted)
	defer func() { _ = serverConn.Close() }()
	cancel()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("shutdown error = %v, want context canceled", err)
		}
	case <-time.After(3 * time.Second):
		_ = serverConn.Close()
		<-result
		t.Fatal("shutdown ignored its context after connecting")
	}
}

func TestShutdownPreservesUnknownOwnerButAcceptsConclusiveDeath(t *testing.T) {
	dataDir := t.TempDir()
	if err := Shutdown(context.Background(), dataDir, "missing"); err != nil {
		t.Fatalf("missing host: %v", err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := listener.Addr().String()
	_ = listener.Close()
	for _, tc := range []struct {
		name    string
		version int
		pid     int
		want    error
	}{
		{"dead", ProtocolVersion, 2147483647, nil},
		{"incompatible", ProtocolVersion + 1, os.Getpid(), ErrIncompatible},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := writeDescriptor(dataDir, Descriptor{
				Version: tc.version, SessionID: tc.name, Address: address, PID: tc.pid, Token: "test",
			}); err != nil {
				t.Fatal(err)
			}
			if err := Shutdown(context.Background(), dataDir, tc.name); !errors.Is(err, tc.want) {
				t.Fatalf("shutdown = %v, want %v", err, tc.want)
			}
		})
	}
}

func TestShutdownTimesOutSilentLiveHost(t *testing.T) {
	address, accepted := silentHandshakePeer(t)
	dataDir := t.TempDir()
	const sessionID = "silent-shutdown-timeout"
	if err := writeDescriptor(dataDir, Descriptor{
		Version:   ProtocolVersion,
		SessionID: sessionID,
		Address:   address,
		Token:     "token",
		PID:       os.Getpid(),
	}); err != nil {
		t.Fatal(err)
	}

	result := make(chan error, 1)
	go func() { result <- Shutdown(context.Background(), dataDir, sessionID) }()

	serverConn := awaitSilentHandshake(t, accepted)
	defer func() { _ = serverConn.Close() }()
	select {
	case err := <-result:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("shutdown error = %v, want context deadline exceeded", err)
		}
	case <-time.After(2 * time.Second):
		_ = serverConn.Close()
		<-result
		t.Fatal("shutdown of silent live host exceeded the handshake limit")
	}
}

func TestReconcileRemovesEmptyHostDirsOnly(t *testing.T) {
	dataDir := t.TempDir()
	root := filepath.Join(dataDir, "chat-hosts")
	for _, dir := range []string{"empty", "kept-empty"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(root, "has-file"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "has-file", "host.json"), []byte("not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Reconcile(context.Background(), dataDir, map[string]struct{}{"kept-empty": {}}); err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	for _, dir := range []string{"empty", "kept-empty"} {
		if _, err := os.Stat(filepath.Join(root, dir)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("empty dir %q survived: %v", dir, err)
		}
	}
	if _, err := os.Stat(filepath.Join(root, "has-file", "host.json")); err != nil {
		t.Errorf("non-empty host dir was touched: %v", err)
	}
}

func TestReconcileKeepsDurableSessionAndStopsOrphan(t *testing.T) {
	dataDir := t.TempDir()
	workdir := t.TempDir()
	start := func(sessionID string) <-chan error {
		done := make(chan error, 1)
		cfg := Config{SessionID: sessionID, DataDir: dataDir, Workdir: workdir,
			Env:  append(os.Environ(), "TALLPINE_CHAT_HOST_PROVIDER_HELPER=1"),
			Argv: []string{os.Args[0], "-test.run=TestProviderHelper"}}
		go func() { done <- Run(context.Background(), cfg) }()
		_ = awaitDescriptor(t, dataDir, sessionID)
		return done
	}
	keepDone := start("keep")
	orphanDone := start("orphan")

	if err := Reconcile(context.Background(), dataDir, map[string]struct{}{"keep": {}}); err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	select {
	case err := <-orphanDone:
		if err != nil {
			t.Fatalf("orphan host exit: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("orphan host survived reconciliation")
	}

	d := awaitDescriptor(t, dataDir, "keep")
	transport, err := attach(context.Background(), d, true)
	if err != nil {
		t.Fatalf("kept host is not attachable: %v", err)
	}
	_ = transport.Stdin.Close()
	if err := Shutdown(context.Background(), dataDir, "keep"); err != nil {
		t.Fatalf("shutdown kept host: %v", err)
	}
	<-keepDone
}

func TestHostLaunchLockFencesConcurrentProvider(t *testing.T) {
	dataDir := t.TempDir()
	cfg := Config{SessionID: "fenced", DataDir: dataDir, Workdir: t.TempDir(),
		Env:  append(os.Environ(), "TALLPINE_CHAT_HOST_PROVIDER_HELPER=1"),
		Argv: []string{os.Args[0], "-test.run=TestProviderHelper"}}
	firstDone := make(chan error, 1)
	go func() { firstDone <- Run(context.Background(), cfg) }()
	d := awaitDescriptor(t, dataDir, cfg.SessionID)
	if err := Run(context.Background(), cfg); !errors.Is(err, ErrHostExists) {
		t.Fatalf("second Run error = %v, want ErrHostExists", err)
	}
	if err := Shutdown(context.Background(), dataDir, cfg.SessionID); err != nil {
		t.Fatal(err)
	}
	if err := <-firstDone; err != nil {
		t.Fatal(err)
	}
	if processalive := d.PID; processalive <= 0 {
		t.Fatalf("host descriptor pid = %d", processalive)
	}
}

func TestAcquireHostLockReclaimsDeadOwner(t *testing.T) {
	dataDir := t.TempDir()
	sessionID := "stale-lock"
	dir, err := hostDir(dataDir, sessionID)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path, err := lockPath(dataDir, sessionID)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("2147483647\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	release, err := acquireHostLock(dataDir, sessionID)
	if err != nil {
		t.Fatalf("acquire stale host lock: %v", err)
	}
	release()
}
