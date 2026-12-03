package codexappserver

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"tallpine.eu/tallpine/backend/internal/agentlaunch"
	"tallpine.eu/tallpine/backend/internal/brand"
	"tallpine.eu/tallpine/backend/internal/ports"
)

func TestProbeIgnoresAmbientAuthStatus(t *testing.T) {
	d, _ := newTestDriver(t)
	d.plugin = fakePlugin{bin: "codex", authStatus: ports.AgentAuthStatusUnauthorized}
	caps, err := d.Probe(context.Background())
	if err != nil {
		t.Fatalf("Probe: %v", err)
	}
	if missing := ports.MissingProductionCapabilities(caps); len(missing) != 0 {
		t.Fatalf("codex is missing production capabilities: %v", missing)
	}
}

// An inconclusive auth probe is not proof of failure, matching how Tallpine already
// treats runtime probes.
func TestProbeTreatsUnknownAuthAsUsable(t *testing.T) {
	d, _ := newTestDriver(t)
	d.plugin = fakePlugin{bin: "codex", authStatus: ports.AgentAuthStatusUnknown, authErr: errors.New("probe timed out")}
	caps, err := d.Probe(context.Background())
	if err != nil {
		t.Fatalf("Probe: %v", err)
	}
	if missing := ports.MissingProductionCapabilities(caps); len(missing) != 0 {
		t.Fatalf("codex is missing production capabilities: %v", missing)
	}
}

func TestProbeRejectsIncompatibleProtocolBeforeCreation(t *testing.T) {
	d, srv := newTestDriver(t)
	srv.mu.Lock()
	delete(srv.responses, "model/list")
	srv.failures["model/list"] = `{"code":-32601,"message":"method not found"}`
	srv.mu.Unlock()

	if _, err := d.Probe(context.Background()); !errors.Is(err, ports.ErrChatDriverIncompatible) {
		t.Fatalf("err = %v, want ErrChatDriverIncompatible", err)
	}
}

func TestProbeRejectsCodexOlderThanTheTestedProtocolFloor(t *testing.T) {
	d, _ := newTestDriver(t)
	d.versionProbe = func(context.Context, string) (string, error) {
		return "codex-cli 0.145.9", nil
	}

	if _, err := d.Probe(context.Background()); !errors.Is(err, ports.ErrChatDriverIncompatible) {
		t.Fatalf("err = %v, want ErrChatDriverIncompatible", err)
	}
}

func TestProbeAcceptsNewerCodexVersion(t *testing.T) {
	d, _ := newTestDriver(t)
	d.versionProbe = func(context.Context, string) (string, error) {
		return "codex-cli 1.2.3", nil
	}

	if _, err := d.Probe(context.Background()); err != nil {
		t.Fatalf("Probe: %v", err)
	}
}

func TestInstalledCodexVersionAugmentsNodePATHForNPMLauncher(t *testing.T) {
	launcher, _ := npmCodexLauncherWithNodeOutsidePATH(t)

	directOutput, directErr := exec.Command(launcher, "--version").CombinedOutput()
	var exitErr *exec.ExitError
	if !errors.As(directErr, &exitErr) || exitErr.ExitCode() != 127 {
		t.Fatalf("unaugmented npm launcher = %q, %v; want exit 127", directOutput, directErr)
	}

	got, err := installedCodexVersion(context.Background(), launcher)
	if err != nil {
		t.Fatalf("installedCodexVersion: %v", err)
	}
	if got != "codex-cli 0.149.1\n" {
		t.Fatalf("installedCodexVersion = %q, want Codex version", got)
	}

	d, _ := newTestDriver(t)
	d.plugin = fakePlugin{bin: launcher, authStatus: ports.AgentAuthStatusAuthorized}
	d.versionProbe = installedCodexVersion
	if _, err := d.Probe(context.Background()); err != nil {
		t.Fatalf("Probe with augmented npm launcher: %v", err)
	}
}

// Run under the production executable name so os.Executable identifies the Tallpine pin.
func TestCodexProcessEnvPreservesDaemonPATH(t *testing.T) {
	if os.Getenv("TALLPINE_TEST_CODEX_PATH_PIN") == "1" {
		exe, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		dir := filepath.Dir(exe)
		launcher := filepath.Join(t.TempDir(), "codex")
		env := codexProcessEnv(context.Background(), launcher, map[string]string{
			"PATH": dir + string(os.PathListSeparator) + os.Getenv("PATH"),
		})
		if got := strings.Split(envValue(env, "PATH"), string(os.PathListSeparator))[0]; got != dir {
			t.Fatalf("first PATH directory = %q, want daemon directory %q", got, dir)
		}
		return
	}
	// Production layout: no tp/vo beside the daemon, so the pin is a shim dir
	// under the data dir and must stay first through the launch-binary prepend.
	if dataDir := os.Getenv("TALLPINE_TEST_CODEX_SHIM_DATA_DIR"); dataDir != "" {
		pinned, err := agentlaunch.PinnedPATH(os.Executable, os.Getenv, nil, dataDir)
		if err != nil {
			t.Fatal(err)
		}
		shimDir := strings.Split(pinned, string(os.PathListSeparator))[0]
		exe, _ := os.Executable()
		if shimDir == filepath.Dir(exe) || !strings.HasPrefix(shimDir, dataDir) {
			t.Fatalf("pin %q is not a shim dir under %q", shimDir, dataDir)
		}
		launcherDir := t.TempDir()
		env := codexProcessEnv(context.Background(), filepath.Join(launcherDir, "codex"), map[string]string{
			"PATH":              pinned,
			"TALLPINE_DATA_DIR": dataDir,
		})
		if got := strings.Split(envValue(env, "PATH"), string(os.PathListSeparator))[0]; got != shimDir {
			t.Fatalf("first PATH directory = %q, want shim dir %q", got, shimDir)
		}
		return
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	binary, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	name := "tallpine"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	copyDir := t.TempDir()
	copyPath := filepath.Join(copyDir, name)
	if err := os.WriteFile(copyPath, binary, 0o700); err != nil { //nolint:gosec // executable test fixture
		t.Fatal(err)
	}
	// Non-executable tp/vo siblings keep the daemon dir itself the pin, not a shim dir.
	for _, alias := range []string{brand.CLIAlias} {
		if err := os.WriteFile(filepath.Join(copyDir, alias), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.CommandContext(context.Background(), copyPath, "-test.run=^TestCodexProcessEnvPreservesDaemonPATH$")
	cmd.Env = append(os.Environ(), "TALLPINE_TEST_CODEX_PATH_PIN=1")
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("Tallpine-named test process: %v\n%s", err, output)
	}
}

func TestCodexProcessEnvKeepsShimDirFirstWhenDaemonDirHasNoSiblings(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shims")
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	binary, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	copyPath := filepath.Join(t.TempDir(), "tallpine")
	if err := os.WriteFile(copyPath, binary, 0o700); err != nil { //nolint:gosec // executable test fixture
		t.Fatal(err)
	}
	cmd := exec.CommandContext(context.Background(), copyPath, "-test.run=^TestCodexProcessEnvPreservesDaemonPATH$")
	cmd.Env = append(os.Environ(), "TALLPINE_TEST_CODEX_SHIM_DATA_DIR="+t.TempDir())
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("Tallpine-named test process: %v\n%s", err, output)
	}
}

func TestStartAndResumeAugmentNodePATHForNPMLauncher(t *testing.T) {
	for _, tc := range []struct {
		name string
		run  func(context.Context, *Driver) (ports.ChatConversation, error)
	}{
		{
			name: "initial Chat launch",
			run: func(ctx context.Context, d *Driver) (ports.ChatConversation, error) {
				return d.Start(ctx, ports.ChatStartConfig{SessionID: "tp-1", WorkspacePath: "/tmp/ws"})
			},
		},
		{
			name: "Chat restore",
			run: func(ctx context.Context, d *Driver) (ports.ChatConversation, error) {
				return d.Resume(ctx, ports.ChatResumeConfig{
					SessionID: "tp-1", ProviderConversationID: "thread-1", WorkspacePath: "/tmp/ws",
				})
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			launcher, nodeDir := npmCodexLauncherWithNodeOutsidePATH(t)
			d, _ := newTestDriver(t)
			d.plugin = fakePlugin{bin: launcher, authStatus: ports.AgentAuthStatusAuthorized}
			spawn := d.spawn
			var childEnv []string
			d.spawn = func(ctx context.Context, bin, workdir string, env []string) (*process, error) {
				childEnv = append([]string(nil), env...)
				return spawn(ctx, bin, workdir, env)
			}

			conv, err := tc.run(context.Background(), d)
			if err != nil {
				t.Fatalf("launch: %v", err)
			}
			defer func() { _ = conv.Close() }()

			path := envValue(childEnv, "PATH")
			if !pathContainsDir(path, nodeDir) {
				t.Fatalf("child PATH = %q, want Node runtime dir %q", path, nodeDir)
			}
		})
	}
}

func npmCodexLauncherWithNodeOutsidePATH(t *testing.T) (launcher, nodeDir string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("npm env-node launcher is Unix-specific")
	}
	home := t.TempDir()
	if canonical, err := filepath.EvalSymlinks(home); err == nil {
		home = canonical
	}
	nodeDir = filepath.Join(home, ".nvm", "versions", "node", "v22.11.0", "bin")
	if err := os.MkdirAll(nodeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	node := filepath.Join(nodeDir, "node")
	if err := os.WriteFile(node, []byte("#!/bin/sh\nscript=$1\nshift\nexec /bin/sh \"$script\" \"$@\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	packageRoot := filepath.Join(home, ".local", "lib", "node_modules", "@openai", "codex")
	js := filepath.Join(packageRoot, "bin", "codex.js")
	if err := os.MkdirAll(filepath.Dir(js), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(js, []byte("#!/usr/bin/env node\nif [ \"$1\" = \"--version\" ]; then printf 'codex-cli 0.149.1\\n'; fi\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	launcher = filepath.Join(home, ".local", "bin", "codex")
	if err := os.MkdirAll(filepath.Dir(launcher), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join("..", "lib", "node_modules", "@openai", "codex", "bin", "codex.js"), launcher); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("PATH", t.TempDir())
	return launcher, nodeDir
}

func envValue(env []string, key string) string {
	prefix := key + "="
	for _, entry := range env {
		if strings.HasPrefix(entry, prefix) {
			return strings.TrimPrefix(entry, prefix)
		}
	}
	return ""
}

func pathContainsDir(path, dir string) bool {
	for _, part := range filepath.SplitList(path) {
		if part == dir {
			return true
		}
	}
	return false
}

func TestProbeRejectsUnparseableCodexVersion(t *testing.T) {
	d, _ := newTestDriver(t)
	d.versionProbe = func(context.Context, string) (string, error) {
		return "codex development build", nil
	}

	if _, err := d.Probe(context.Background()); !errors.Is(err, ports.ErrChatDriverIncompatible) {
		t.Fatalf("err = %v, want ErrChatDriverIncompatible", err)
	}
}

func TestProbeReportsMissingBinary(t *testing.T) {
	d := &Driver{
		plugin: fakePlugin{binErr: errors.New("codex not found on PATH")},
		log:    slog.New(slog.DiscardHandler),
	}
	if _, err := d.Probe(context.Background()); !errors.Is(err, ports.ErrChatDriverUnavailable) {
		t.Fatalf("err = %v, want ErrChatDriverUnavailable", err)
	}
}

func TestEnvSliceIsSortedForReproducibleRelaunch(t *testing.T) {
	// Sortedness is still the contract: a relaunch should be byte-identical so a
	// process diff is readable. What changed is that the overlay is merged over the
	// daemon's environment rather than replacing it.
	//
	// This test used to assert envSlice(nil) == nil, "so exec inherits the parent
	// env". The intent was right and the mechanism never worked: the slice is only
	// nil when the overlay is empty, which it never is in practice, so the provider
	// was always launched with a replaced environment.
	got := envSlice(map[string]string{"ZZ_LAST": "z", "AA_FIRST": "a"})
	var previous string
	for _, entry := range got {
		if previous != "" && entry < previous {
			t.Fatalf("env not sorted: %q came after %q", entry, previous)
		}
		previous = entry
	}
	joined := strings.Join(got, "\n")
	for _, want := range []string{"AA_FIRST=a", "ZZ_LAST=z"} {
		if !strings.Contains(joined, want) {
			t.Errorf("overlay entry %q missing from %v", want, got)
		}
	}
}

// Tallpine's session env is an overlay, not a whole environment. Replacing the process
// env with it launched the provider with no HOME, USER, TMPDIR or SSH_AUTH_SOCK --
// and every shell command the agent runs inherits that same env, so `git push` over
// SSH and every toolchain cache would fail. The provider survived it because its
// home lookup falls back to the passwd database, which is exactly why nobody
// noticed.
func TestEnvSliceMergesOverTheDaemonEnvironment(t *testing.T) {
	t.Setenv("HOME", "/Users/someone")
	t.Setenv("SSH_AUTH_SOCK", "/tmp/agent.sock")
	t.Setenv("TALLPINE_SESSION", "stale-from-the-shell-that-started-the-daemon")

	got := map[string]string{}
	for _, entry := range envSlice(map[string]string{
		"TALLPINE_SESSION": "p1-1",
		"PATH":             "/pinned/bin:/usr/bin",
	}) {
		key, value, _ := strings.Cut(entry, "=")
		got[key] = value
	}

	// Inherited, because the agent's shell needs them.
	if got["HOME"] != "/Users/someone" {
		t.Errorf("HOME = %q, want it inherited from the daemon", got["HOME"])
	}
	if got["SSH_AUTH_SOCK"] != "/tmp/agent.sock" {
		t.Errorf("SSH_AUTH_SOCK = %q; without it the agent cannot push over SSH", got["SSH_AUTH_SOCK"])
	}
	// Tallpine's overlay wins: a session must not inherit a stale id.
	if got["TALLPINE_SESSION"] != "p1-1" {
		t.Errorf("TALLPINE_SESSION = %q, want the session's own id to win", got["TALLPINE_SESSION"])
	}
	if got["PATH"] != "/pinned/bin:/usr/bin" {
		t.Errorf("PATH = %q, want the HookPATH-pinned value to win", got["PATH"])
	}
}

// An empty overlay still has to hand the provider a usable environment.
func TestEnvSliceWithNoOverlayStillInheritsTheEnvironment(t *testing.T) {
	t.Setenv("HOME", "/Users/someone")
	entries := envSlice(nil)
	var sawHome bool
	for _, entry := range entries {
		if entry == "HOME=/Users/someone" {
			sawHome = true
		}
	}
	if !sawHome {
		t.Error("an empty overlay produced an environment with no HOME")
	}
}
