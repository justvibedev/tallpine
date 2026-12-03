package persistenthost

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"
)

func TestConnectOrStartLaunchesDetachedHost(t *testing.T) {
	dataDir := t.TempDir()
	cfg := Config{
		SessionID: "detached", DataDir: dataDir, Workdir: t.TempDir(),
		Env:  append(os.Environ(), "TALLPINE_CHAT_HOST_PROVIDER_HELPER=1"),
		Argv: []string{os.Args[0], "-test.run=TestProviderHelper"},
	}
	transport, err := ConnectOrStart(context.Background(), cfg)
	if err != nil {
		t.Fatalf("ConnectOrStart: %v", err)
	}
	t.Cleanup(func() { _ = Shutdown(context.Background(), dataDir, cfg.SessionID) })
	if transport.Reconnected {
		t.Fatal("new detached host reported reconnect")
	}
	d, err := readDescriptor(dataDir, cfg.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	if d.PID == os.Getpid() {
		t.Fatalf("host pid = test pid %d; process was not detached", d.PID)
	}
	if pid := requestProviderPID(t, transport, 1, "pid"); pid == os.Getpid() || pid == d.PID {
		t.Fatalf("provider pid %d was not a distinct child of detached host %d", pid, d.PID)
	}
	_ = transport.Stdin.Close()
	if err := Shutdown(context.Background(), dataDir, cfg.SessionID); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
	path, _ := descriptorPath(dataDir, cfg.SessionID)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("detached host did not remove its descriptor after shutdown")
}

func TestAttachRejectsBadCapabilityAndVersion(t *testing.T) {
	dataDir := t.TempDir()
	workdir := t.TempDir()
	cfg := Config{SessionID: "project-8", DataDir: dataDir, Workdir: workdir,
		Env:  append(os.Environ(), "TALLPINE_CHAT_HOST_PROVIDER_HELPER=1"),
		Argv: []string{os.Args[0], "-test.run=TestProviderHelper"}}
	done := make(chan error, 1)
	go func() { done <- Run(context.Background(), cfg) }()
	d := awaitDescriptor(t, dataDir, cfg.SessionID)
	bad := d
	bad.Token = "wrong"
	if _, err := attach(context.Background(), bad, true); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("bad token error = %v", err)
	}
	bad = d
	bad.Version++
	if _, err := attach(context.Background(), bad, true); !errors.Is(err, ErrIncompatible) {
		t.Fatalf("bad version error = %v", err)
	}
	if err := Shutdown(context.Background(), dataDir, cfg.SessionID); err != nil {
		t.Fatal(err)
	}
	<-done
}

func TestAttachHonorsContextAfterDial(t *testing.T) {
	address, accepted := silentHandshakePeer(t)
	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan error, 1)
	go func() {
		_, attachErr := attach(ctx, Descriptor{
			Version: ProtocolVersion,
			Address: address,
			Token:   "token",
		}, true)
		result <- attachErr
	}()

	serverConn := awaitSilentHandshake(t, accepted)
	defer func() { _ = serverConn.Close() }()
	cancel()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("attach error = %v, want context canceled", err)
		}
	case <-time.After(3 * time.Second):
		_ = serverConn.Close()
		<-result
		t.Fatal("attach ignored its context after connecting")
	}
}

func TestConnectOrStartTimesOutSilentLiveHost(t *testing.T) {
	address, accepted := silentHandshakePeer(t)
	dataDir := t.TempDir()
	const sessionID = "silent-connect"
	workdir := t.TempDir()
	cfg := Config{
		SessionID: sessionID,
		DataDir:   dataDir,
		Workdir:   workdir,
		Argv:      []string{os.Args[0], "-test.run=TestProviderHelper"},
	}
	if err := writeDescriptor(dataDir, Descriptor{
		Version: ProtocolVersion, SessionID: sessionID, OwnershipFingerprint: cfg.OwnershipFingerprint,
		Address: address, Token: "token", PID: os.Getpid(),
	}); err != nil {
		t.Fatal(err)
	}

	result := make(chan error, 1)
	go func() {
		_, err := ConnectOrStart(context.Background(), cfg)
		result <- err
	}()

	serverConn := awaitSilentHandshake(t, accepted)
	defer func() { _ = serverConn.Close() }()
	select {
	case err := <-result:
		if !errors.Is(err, context.DeadlineExceeded) || !errors.Is(err, ErrOwnershipInconclusive) {
			t.Fatalf("connect error = %v, want deadline exceeded ownership-inconclusive error", err)
		}
	case <-time.After(2 * time.Second):
		_ = serverConn.Close()
		<-result
		t.Fatal("connect to silent live host exceeded the handshake limit")
	}
}

func TestConnectOrStartRejectsChangedProviderOwner(t *testing.T) {
	dataDir := t.TempDir()
	cfg := Config{SessionID: "launch-fingerprint", DataDir: dataDir, Workdir: t.TempDir(),
		Env:  append(os.Environ(), "TALLPINE_CHAT_HOST_PROVIDER_HELPER=1"),
		Argv: []string{os.Args[0], "-test.run=TestProviderHelper"}, Protocol: ProtocolACP, OwnershipFingerprint: "owner"}
	done := make(chan error, 1)
	go func() { done <- Run(context.Background(), cfg) }()
	_ = awaitDescriptor(t, dataDir, cfg.SessionID)
	t.Cleanup(func() {
		_ = Shutdown(context.Background(), dataDir, cfg.SessionID)
		<-done
	})

	changed := cfg
	changed.OwnershipFingerprint = "different-owner"
	if _, err := ConnectOrStart(context.Background(), changed); !errors.Is(err, ErrIncompatible) {
		t.Fatalf("changed launch error = %v, want ErrIncompatible", err)
	}
}

func TestConnectOrStartPreparesOnlyWhenLaunchingProvider(t *testing.T) {
	t.Run("live host", func(t *testing.T) {
		dataDir := t.TempDir()
		cfg := Config{
			SessionID: "prepare-live", DataDir: dataDir, Workdir: t.TempDir(),
			Env:  append(os.Environ(), "TALLPINE_CHAT_HOST_PROVIDER_HELPER=1"),
			Argv: []string{os.Args[0], "-test.run=TestProviderHelper"},
		}
		done := make(chan error, 1)
		go func() { done <- Run(context.Background(), cfg) }()
		_ = awaitDescriptor(t, dataDir, cfg.SessionID)
		t.Cleanup(func() {
			_ = Shutdown(context.Background(), dataDir, cfg.SessionID)
			<-done
		})
		cfg.ReconnectOnly = true
		prepareCalls := 0
		cfg.Prepare = func(context.Context) (PreparedProvider, error) {
			prepareCalls++
			return PreparedProvider{}, errors.New("must not prepare a live host")
		}
		transport, err := ConnectOrStart(context.Background(), cfg)
		if err != nil {
			t.Fatalf("ConnectOrStart: %v", err)
		}
		_ = transport.Stdin.Close()
		if prepareCalls != 0 {
			t.Fatalf("live host preparation calls = %d", prepareCalls)
		}
	})

	t.Run("new host", func(t *testing.T) {
		dataDir := t.TempDir()
		cfg := Config{
			SessionID: "prepare-new", DataDir: dataDir, Workdir: t.TempDir(),
			Env: os.Environ(), Argv: []string{os.Args[0], "-test.run=TestProviderHelper"},
		}
		prepareCalls := 0
		cfg.Prepare = func(context.Context) (PreparedProvider, error) {
			prepareCalls++
			return PreparedProvider{
				Env: append(os.Environ(), "TALLPINE_CHAT_HOST_PROVIDER_HELPER=1"), Argv: cfg.Argv,
			}, nil
		}
		transport, err := ConnectOrStart(context.Background(), cfg)
		if err != nil {
			t.Fatalf("ConnectOrStart: %v", err)
		}
		_ = transport.Stdin.Close()
		t.Cleanup(func() { _ = Shutdown(context.Background(), dataDir, cfg.SessionID) })
		if prepareCalls != 1 {
			t.Fatalf("new host preparation calls = %d, want 1", prepareCalls)
		}
	})
}

func TestValidateDescriptorAllowsLegacyRawHostOnly(t *testing.T) {
	cfg := Config{Workdir: t.TempDir(), Argv: []string{"provider"}}
	if err := validateDescriptor(cfg, Descriptor{Protocol: ProtocolRaw}); err != nil {
		t.Fatalf("legacy raw descriptor: %v", err)
	}
	cfg.Protocol = ProtocolACP
	if err := validateDescriptor(cfg, Descriptor{Protocol: ProtocolACP, OwnershipFingerprint: "owner"}); !errors.Is(err, ErrIncompatible) {
		t.Fatalf("legacy ACP descriptor error = %v, want ErrIncompatible", err)
	}
}

func TestAttachedTransportOutlivesHandshakeContext(t *testing.T) {
	dataDir := t.TempDir()
	cfg := Config{SessionID: "context-detached", DataDir: dataDir, Workdir: t.TempDir(),
		Env:  append(os.Environ(), "TALLPINE_CHAT_HOST_PROVIDER_HELPER=1"),
		Argv: []string{os.Args[0], "-test.run=TestProviderHelper"}}
	done := make(chan error, 1)
	go func() { done <- Run(context.Background(), cfg) }()
	d := awaitDescriptor(t, dataDir, cfg.SessionID)

	ctx, cancel := context.WithCancel(context.Background())
	transport, err := attach(ctx, d, true)
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	if pid := requestProviderPID(t, transport, 1, "still-connected"); pid <= 0 {
		t.Fatalf("provider pid after handshake cancellation = %d", pid)
	}

	_ = transport.Stdin.Close()
	if err := Shutdown(context.Background(), dataDir, cfg.SessionID); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestConnectOrStartWaitsForOldControllerToDetach(t *testing.T) {
	dataDir := t.TempDir()
	cfg := Config{SessionID: "overlap", DataDir: dataDir, Workdir: t.TempDir(),
		Env:  append(os.Environ(), "TALLPINE_CHAT_HOST_PROVIDER_HELPER=1"),
		Argv: []string{os.Args[0], "-test.run=TestProviderHelper"}}
	done := make(chan error, 1)
	go func() { done <- Run(context.Background(), cfg) }()
	d := awaitDescriptor(t, dataDir, cfg.SessionID)
	old, err := attach(context.Background(), d, false)
	if err != nil {
		t.Fatal(err)
	}
	connected := make(chan *Transport, 1)
	connectErr := make(chan error, 1)
	go func() {
		transport, err := ConnectOrStart(context.Background(), cfg)
		if err != nil {
			connectErr <- err
			return
		}
		connected <- transport
	}()
	select {
	case <-connected:
		t.Fatal("replacement attached while old controller still owned the host")
	case err := <-connectErr:
		t.Fatalf("replacement failed during expected overlap: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	_ = old.Stdin.Close()
	var replacement *Transport
	select {
	case replacement = <-connected:
	case err := <-connectErr:
		t.Fatalf("replacement attach: %v", err)
	case <-time.After(3 * time.Second):
		t.Fatal("replacement did not attach after old controller detached")
	}
	_ = replacement.Stdin.Close()
	if err := Shutdown(context.Background(), dataDir, cfg.SessionID); err != nil {
		t.Fatal(err)
	}
	<-done
}

func TestReconnectOnlyNeverPreparesOrStartsMissingHost(t *testing.T) {
	cfg := Config{SessionID: "missing", DataDir: t.TempDir(), Workdir: t.TempDir(), ReconnectOnly: true}
	cfg.Prepare = func(context.Context) (PreparedProvider, error) {
		t.Fatal("health check prepared a provider launch")
		return PreparedProvider{}, nil
	}
	if _, err := ConnectOrStart(context.Background(), cfg); !errors.Is(err, ErrNotRunning) {
		t.Fatalf("error = %v, want stopped host", err)
	}
	if _, err := readDescriptor(cfg.DataDir, cfg.SessionID); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("health check wrote a descriptor: %v", err)
	}
}
