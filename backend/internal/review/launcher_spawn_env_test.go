package review

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"tallpine.eu/tallpine/backend/internal/brand"
	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
	sessionmanager "tallpine.eu/tallpine/backend/internal/session_manager"
	"tallpine.eu/tallpine/backend/internal/sessiontoken"
)

func TestLauncherSpawnEnvCannotOverrideWorkerContext(t *testing.T) {
	reviewer := &fakeReviewer{env: map[string]string{
		sessionmanager.EnvSessionID:  "hacked-session",
		sessionmanager.EnvProjectID:  "hacked-project",
		sessionmanager.EnvDataDir:    "hacked-data",
		"TALLPINE_REVIEW_SESSION_ID": "hacked-review",
		EnvRunFile:                   "hacked-run-file",
		"REVIEW_ONLY":                "1",
		"SHARED":                     "adapter",
	}}
	rt := &fakeRuntime{}
	dataDir := t.TempDir()
	runFile := filepath.Join(t.TempDir(), "running.json")
	l := NewLauncher(fakeReviewerResolver{reviewer: reviewer, ok: true}, rt, dataDir, WithRunFilePath(runFile))

	spec := launchSpec()
	spec.ProjectEnv = map[string]string{"PROJECT_TOKEN": "review-value", "SHARED": "project"}
	if _, err := l.Spawn(context.Background(), spec); err != nil {
		t.Fatalf("Spawn: %v", err)
	}

	if rt.createCfg.Env["REVIEW_ONLY"] != "1" {
		t.Fatalf("reviewer env dropped adapter value: %v", rt.createCfg.Env)
	}
	if rt.createCfg.Env["PROJECT_TOKEN"] != "review-value" || rt.createCfg.Env["SHARED"] != "adapter" {
		t.Fatalf("reviewer env did not preserve project values and adapter precedence: %#v", rt.createCfg.Env)
	}
	if _, ok := rt.createCfg.Env[sessionmanager.EnvSessionID]; ok {
		t.Fatalf("reviewer env must not set worker %s: %v", sessionmanager.EnvSessionID, rt.createCfg.Env)
	}
	if rt.createCfg.Env["TALLPINE_REVIEW_SESSION_ID"] != "review-1" {
		t.Fatalf("TALLPINE_REVIEW_SESSION_ID = %q, want review-1", rt.createCfg.Env["TALLPINE_REVIEW_SESSION_ID"])
	}
	if rt.createCfg.Env["TALLPINE_REVIEW_WORKER_SESSION_ID"] != "mer-1" {
		t.Fatalf("TALLPINE_REVIEW_WORKER_SESSION_ID = %q, want mer-1", rt.createCfg.Env["TALLPINE_REVIEW_WORKER_SESSION_ID"])
	}
	if rt.createCfg.Env["TALLPINE_REVIEW_HARNESS"] != string(domain.ReviewerClaudeCode) {
		t.Fatalf("TALLPINE_REVIEW_HARNESS = %q, want %q", rt.createCfg.Env["TALLPINE_REVIEW_HARNESS"], domain.ReviewerClaudeCode)
	}
	if rt.createCfg.Env[sessionmanager.EnvProjectID] != "mer" {
		t.Fatalf("%s = %q, want mer", sessionmanager.EnvProjectID, rt.createCfg.Env[sessionmanager.EnvProjectID])
	}
	if rt.createCfg.Env[sessionmanager.EnvDataDir] != dataDir {
		t.Fatalf("%s = %q, want %q", sessionmanager.EnvDataDir, rt.createCfg.Env[sessionmanager.EnvDataDir], dataDir)
	}
	if rt.createCfg.Env[EnvRunFile] != runFile {
		t.Fatalf("%s = %q, want %q", EnvRunFile, rt.createCfg.Env[EnvRunFile], runFile)
	}
}

func TestLauncherSpawnPinsPATHToTallpineExecutable(t *testing.T) {
	tallpineExe := fakeDaemonExe(t)
	tallpineDir := filepath.Dir(tallpineExe)
	reviewer := &fakeReviewer{env: map[string]string{"PATH": "/reviewer/bin"}}
	rt := &fakeRuntime{}
	l := NewLauncher(
		fakeReviewerResolver{reviewer: reviewer, ok: true},
		rt,
		t.TempDir(),
		WithExecutable(func() (string, error) { return tallpineExe, nil }),
	)

	if _, err := l.Spawn(context.Background(), launchSpec()); err != nil {
		t.Fatalf("Spawn: %v", err)
	}

	parts := strings.Split(rt.createCfg.Env["PATH"], string(os.PathListSeparator))
	if len(parts) < 2 || parts[0] != tallpineDir || parts[1] != "/reviewer/bin" {
		t.Fatalf("reviewer PATH = %q, want Tallpine dir before adapter PATH", rt.createCfg.Env["PATH"])
	}
}

// The packaged app keeps no tp/vo next to the daemon binary, so the reviewer
// pane pins a shim directory resolving every CLI name to the daemon.
func TestLauncherSpawnPinsShimDirWhenDaemonDirHasNoSiblings(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shims")
	}
	exe := filepath.Join(t.TempDir(), "tallpine")
	if err := os.WriteFile(exe, []byte("#!/bin/sh\necho DAEMON\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	dataDir := t.TempDir()
	rt := &fakeRuntime{}
	l := NewLauncher(
		fakeReviewerResolver{reviewer: &fakeReviewer{env: map[string]string{"PATH": "/reviewer/bin"}}, ok: true},
		rt,
		dataDir,
		WithExecutable(func() (string, error) { return exe, nil }),
	)
	if _, err := l.Spawn(context.Background(), launchSpec()); err != nil {
		t.Fatalf("Spawn: %v", err)
	}
	path := rt.createCfg.Env["PATH"]
	parts := strings.Split(path, string(os.PathListSeparator))
	if len(parts) < 2 || parts[1] != "/reviewer/bin" || !strings.HasPrefix(parts[0], filepath.Join(dataDir, "runtime")) {
		t.Fatalf("reviewer PATH = %q, want the shim dir under the data dir, then the adapter PATH", path)
	}
	for _, name := range []string{brand.CLIName, brand.CLIAlias} {
		cmd := exec.CommandContext(context.Background(), "/bin/sh", "-c", name)
		cmd.Env = []string{"PATH=" + path}
		out, err := cmd.CombinedOutput()
		if err != nil || !strings.Contains(string(out), "DAEMON") {
			t.Fatalf("%s: %v: %s", name, err, out)
		}
	}
}

func TestLauncherSpawnCreatesTallpineShimWhenExecutableIsNotNamedTallpine(t *testing.T) {
	dataDir := t.TempDir()
	exe := filepath.Join(t.TempDir(), "tallpine-dev-daemon")
	reviewer := &fakeReviewer{env: map[string]string{"PATH": "/reviewer/bin"}}
	rt := &fakeRuntime{}
	l := NewLauncher(
		fakeReviewerResolver{reviewer: reviewer, ok: true},
		rt,
		dataDir,
		WithExecutable(func() (string, error) { return exe, nil }),
	)

	if _, err := l.Spawn(context.Background(), launchSpec()); err != nil {
		t.Fatalf("Spawn: %v", err)
	}

	shimDir := filepath.Join(dataDir, "reviewer-runtime", "bin")
	parts := strings.Split(rt.createCfg.Env["PATH"], string(os.PathListSeparator))
	if len(parts) < 2 || parts[0] != shimDir || parts[1] != "/reviewer/bin" {
		t.Fatalf("reviewer PATH = %q, want shim dir before adapter PATH", rt.createCfg.Env["PATH"])
	}
	shimPath := filepath.Join(shimDir, "tallpine")
	if runtime.GOOS == "windows" {
		shimPath += ".cmd"
	}
	shim, err := os.ReadFile(shimPath)
	if err != nil {
		t.Fatalf("read Tallpine shim: %v", err)
	}
	if !strings.Contains(string(shim), exe) {
		t.Fatalf("Tallpine shim = %q, want executable %q", shim, exe)
	}
}

func TestLauncherSpawnWarnsWhenPATHPinAndShimFail(t *testing.T) {
	reviewer := &fakeReviewer{env: map[string]string{"PATH": "/reviewer/bin"}}
	rt := &fakeRuntime{}
	calls := 0
	l := NewLauncher(
		fakeReviewerResolver{reviewer: reviewer, ok: true},
		rt,
		t.TempDir(),
		WithExecutable(func() (string, error) {
			calls++
			if calls == 1 {
				return filepath.Join(t.TempDir(), "tallpine-dev-daemon"), nil
			}
			return "", errors.New("executable unavailable")
		}),
	)

	if _, err := l.Spawn(context.Background(), launchSpec()); err != nil {
		t.Fatalf("Spawn: %v", err)
	}
	if !rt.created {
		t.Fatal("runtime.Create was not called")
	}
	if rt.createCfg.Env["PATH"] != "/reviewer/bin" {
		t.Fatalf("PATH = %q, want original reviewer PATH", rt.createCfg.Env["PATH"])
	}
	warning := rt.createCfg.Env[EnvTallpineCommandWarning]
	if !strings.Contains(warning, "PATH pin failed") || !strings.Contains(warning, "Tallpine shim fallback failed") || !strings.Contains(warning, "executable unavailable") {
		t.Fatalf("%s = %q, want combined PATH/shim warning", EnvTallpineCommandWarning, warning)
	}
}

func TestLauncherSpawnPrependsNodeRuntimeForNodeShimReviewer(t *testing.T) {
	emptyPath := t.TempDir()
	home := t.TempDir()
	binDir := filepath.Join(home, "reviewer", "bin")
	nodeDir := filepath.Join(home, ".nvm", "versions", "node", "v24.12.0", "bin")
	reviewerBin := filepath.Join(binDir, "codex")
	nodeBin := filepath.Join(nodeDir, "node")
	for _, path := range []string{reviewerBin, nodeBin} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		contents := "#!/bin/sh\n"
		if path == reviewerBin {
			contents = "#!/usr/bin/env node\n"
		}
		if err := os.WriteFile(path, []byte(contents), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HOME", home)
	t.Setenv("PATH", emptyPath)
	t.Setenv("VOLTA_HOME", filepath.Join(home, ".volta"))
	t.Setenv("FNM_DIR", filepath.Join(home, ".fnm"))

	reviewer := &fakeReviewer{}
	reviewer.env = map[string]string{"PATH": emptyPath}
	reviewerCommand := func(_ context.Context, inv ports.ReviewInvocation) (ports.ReviewCommandSpec, error) {
		reviewer.gotInv = inv
		return ports.ReviewCommandSpec{Argv: []string{reviewerBin, "--review"}, Env: reviewer.env}, nil
	}
	reviewerWithCommand := reviewerCommandFunc{reviewer: reviewer, reviewCommand: reviewerCommand}
	rt := &fakeRuntime{}
	dataDir := t.TempDir()
	exe := fakeDaemonExe(t)
	l := NewLauncher(
		fakeReviewerResolver{reviewer: reviewerWithCommand, ok: true},
		rt,
		dataDir,
		WithExecutable(func() (string, error) { return exe, nil }),
	)

	if _, err := l.Spawn(context.Background(), launchSpec()); err != nil {
		t.Fatalf("Spawn: %v", err)
	}
	// The daemon-dir pin stays at the head: the reviewer binary is invoked by
	// absolute path, and `env node` skips the daemon dir (which holds `tallpine`, not
	// `node`) to reach the node dir behind it.
	parts := strings.Split(rt.createCfg.Env["PATH"], string(os.PathListSeparator))
	if len(parts) < 3 || parts[0] != filepath.Dir(exe) || parts[1] != binDir || parts[2] != nodeDir {
		t.Fatalf("runtime PATH = %q, want daemon dir, reviewer bin, then node dir", rt.createCfg.Env["PATH"])
	}
}

// A foreign `tallpine` beside the reviewer binary must not win a bare `tallpine` typed into
// a reviewer pane: the launch-binary prepend puts that directory in front of
// the pin, and the pin has to be moved back. Same failure as #3562, one context
// over.
func TestLauncherSpawnKeepsDaemonTallpineAheadOfLaunchBinaryDir(t *testing.T) {
	home := t.TempDir()
	binDir := filepath.Join(home, "reviewer", "bin")
	reviewerBin := filepath.Join(binDir, "codex")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{reviewerBin, filepath.Join(binDir, "tallpine")} {
		if err := os.WriteFile(name, []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// binDir is deliberately NOT on the inherited PATH, which is what makes the
	// launch-binary prepend happen at all (a GUI-launched app does not see the
	// npm global bin the agent CLI and the legacy `tallpine` share).
	basePath := t.TempDir()
	t.Setenv("PATH", basePath)

	reviewer := &fakeReviewer{env: map[string]string{"PATH": basePath}}
	reviewerCommand := func(_ context.Context, inv ports.ReviewInvocation) (ports.ReviewCommandSpec, error) {
		reviewer.gotInv = inv
		return ports.ReviewCommandSpec{Argv: []string{reviewerBin, "--review"}, Env: reviewer.env}, nil
	}
	rt := &fakeRuntime{}
	exe := fakeDaemonExe(t)
	l := NewLauncher(
		fakeReviewerResolver{reviewer: reviewerCommandFunc{reviewer: reviewer, reviewCommand: reviewerCommand}, ok: true},
		rt,
		t.TempDir(),
		WithExecutable(func() (string, error) { return exe, nil }),
	)

	if _, err := l.Spawn(context.Background(), launchSpec()); err != nil {
		t.Fatalf("Spawn: %v", err)
	}
	parts := strings.Split(rt.createCfg.Env["PATH"], string(os.PathListSeparator))
	if len(parts) == 0 || parts[0] != filepath.Dir(exe) {
		t.Fatalf("reviewer PATH = %q, want the daemon dir %q first", rt.createCfg.Env["PATH"], filepath.Dir(exe))
	}
}

func TestLauncherRedactsProjectEnvFromRuntimeError(t *testing.T) {
	rt := &fakeRuntime{createErr: errors.New("failed with project-secret")}
	l := newTestLauncher(t, &fakeReviewer{}, rt)
	spec := launchSpec()
	spec.ProjectEnv = map[string]string{"PROJECT_TOKEN": "project-secret"}
	_, err := l.Spawn(context.Background(), spec)
	if err == nil || strings.Contains(err.Error(), "project-secret") {
		t.Fatalf("reviewer exposed project env value: %v", err)
	}
}

// A Chat reviewer's handle is not a runtime pane; the engine stops Chat work
// itself, so the terminal launcher must not hand it to the runtime.
// Reviewer adapters probe provider state (Claude transcripts) before choosing
// a native session id, so they need the env the reviewer process gets.
func TestLauncherPassesProjectEnvToReviewerInvocation(t *testing.T) {
	for _, tc := range []struct {
		name   string
		launch func(Launcher, LaunchSpec) (LaunchResult, error)
	}{
		{"spawn", func(l Launcher, spec LaunchSpec) (LaunchResult, error) {
			return l.Spawn(context.Background(), spec)
		}},
		{"restore", func(l Launcher, spec LaunchSpec) (LaunchResult, error) {
			return l.RestoreTerminal(context.Background(), spec)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reviewer := &fakeReviewer{}
			l := newTestLauncher(t, reviewer, &fakeRuntime{})
			spec := launchSpec()
			spec.ProjectEnv = map[string]string{"CLAUDE_CONFIG_DIR": "/project/claude"}

			if _, err := tc.launch(l, spec); err != nil {
				t.Fatal(err)
			}
			if got := reviewer.gotInv.Env["CLAUDE_CONFIG_DIR"]; got != "/project/claude" {
				t.Fatalf("invocation CLAUDE_CONFIG_DIR = %q, want the project env value", got)
			}
		})
	}
}

func TestLauncherGivesReviewerItsOwnScopedToken(t *testing.T) {
	reviewer := &fakeReviewer{env: map[string]string{sessionmanager.EnvSessionToken: "adapter-token"}}
	rt := &fakeRuntime{}
	tokens := sessiontoken.New("install-token")
	runFile := filepath.Join(t.TempDir(), "running.json")
	l := NewLauncher(fakeReviewerResolver{reviewer: reviewer, ok: true}, rt, t.TempDir(), WithRunFilePath(runFile), WithReviewerTokens(tokens))

	spec := launchSpec()
	spec.ProjectEnv = map[string]string{sessionmanager.EnvSessionToken: "worker-token"}
	if _, err := l.Spawn(context.Background(), spec); err != nil {
		t.Fatalf("Spawn: %v", err)
	}
	got := rt.createCfg.Env[sessionmanager.EnvSessionToken]
	if !tokens.VerifyReviewer(got, spec.ReviewSessionID, spec.WorkerID) {
		t.Fatalf("reviewer %s = %q, want its own reviewer token", sessionmanager.EnvSessionToken, got)
	}
	if got := rt.createCfg.Env[sessionmanager.EnvSessionTokenRunFile]; got != runFile {
		t.Fatalf("reviewer %s = %q, want %q", sessionmanager.EnvSessionTokenRunFile, got, runFile)
	}

	// Without an issuer the reviewer gets no token at all, never the worker's.
	rt = &fakeRuntime{}
	l = NewLauncher(fakeReviewerResolver{reviewer: reviewer, ok: true}, rt, t.TempDir())
	if _, err := l.Spawn(context.Background(), spec); err != nil {
		t.Fatalf("Spawn: %v", err)
	}
	if got, ok := rt.createCfg.Env[sessionmanager.EnvSessionToken]; ok {
		t.Fatalf("reviewer without an issuer got %s=%q", sessionmanager.EnvSessionToken, got)
	}
}
