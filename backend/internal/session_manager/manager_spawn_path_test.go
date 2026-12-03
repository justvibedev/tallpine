package sessionmanager

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
)

// TestSpawnAndRestore_PinHookPATHToDaemonBinary covers the activity-tracking
// fix: the spawned session's PATH must put the daemon executable's directory
// first, so the bare `tallpine` in the workspace hook commands resolves to the
// daemon that installed them, not a foreign `tallpine` earlier on the user's PATH
// (e.g. the legacy TypeScript CLI, which has no `hooks` command and silently
// kills activity tracking).
func TestSpawnAndRestore_PinHookPATHToDaemonBinary(t *testing.T) {
	daemonExe := fakeDaemonExe(t)
	want := filepath.Dir(daemonExe) + string(os.PathListSeparator) + "/usr/bin"
	executable := func() (string, error) { return daemonExe, nil }

	cases := []struct {
		name   string
		launch func(m *Manager, st *fakeStore) error
	}{
		{
			name: "spawn",
			launch: func(m *Manager, _ *fakeStore) error {
				_, _, _, err := m.Spawn(ctx, ports.SpawnConfig{ProjectID: "mer", Kind: domain.KindWorker})
				return err
			},
		},
		{
			name: "restore",
			launch: func(m *Manager, st *fakeStore) error {
				seedTerminal(st, "mer-1", domain.SessionMetadata{WorkspacePath: "/ws/mer-1", Branch: "b", AgentSessionID: "agent-x"})
				_, err := m.RestoreWithMode(ctx, "mer-1")
				return err
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("PATH", "/usr/bin")
			m, st, rt, _ := pathPinManager(executable)
			if err := tc.launch(m, st); err != nil {
				t.Fatal(err)
			}
			if got := rt.lastCfg.Env["PATH"]; got != want {
				t.Fatalf("runtime env PATH = %q, want %q", got, want)
			}
		})
	}
}

// TestSpawn_HookPATHPinUnavailable asserts the degraded path is loud, not
// silent: when the daemon executable cannot anchor `tallpine` resolution, PATH is
// left to the runtime's inherited default and a warning is logged.
func TestSpawn_HookPATHPinUnavailable(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name       string
		executable func() (string, error)
	}{
		{"executable unresolvable", func() (string, error) { return "", errors.New("no exe") }},
		{"executable not named tallpine", func() (string, error) { return "/opt/aod/tallpine-daemon", nil }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m, _, rt, logBuf := pathPinManager(tc.executable)
			if _, _, _, err := m.Spawn(ctx, ports.SpawnConfig{ProjectID: "mer", Kind: domain.KindWorker}); err != nil {
				t.Fatal(err)
			}
			if got, ok := rt.lastCfg.Env["PATH"]; ok {
				t.Fatalf("runtime env PATH = %q, want unset when the pin cannot be applied", got)
			}
			if !strings.Contains(logBuf.String(), "not pinned") {
				t.Fatalf("expected a 'not pinned' warning in the log, got %q", logBuf.String())
			}
		})
	}
}

func TestSpawn_ProjectPATHIsPinBase(t *testing.T) {
	t.Parallel()

	daemonExe := fakeDaemonExe(t)
	m, st, rt, _ := pathPinManager(func() (string, error) { return daemonExe, nil })
	st.projects["mer"] = domain.ProjectRecord{ID: "mer", Config: domain.ProjectConfig{
		Env:    map[string]string{"PATH": "/proj/bin"},
		Worker: domain.RoleOverride{Harness: domain.HarnessClaudeCode},
	}}
	if _, _, _, err := m.Spawn(ctx, ports.SpawnConfig{ProjectID: "mer", Kind: domain.KindWorker}); err != nil {
		t.Fatal(err)
	}
	want := filepath.Dir(daemonExe) + string(os.PathListSeparator) + "/proj/bin"
	if got := rt.lastCfg.Env["PATH"]; got != want {
		t.Fatalf("runtime env PATH = %q, want %q", got, want)
	}
}

func TestSpawnAndRestore_PrependsResolvedBinaryAndNodeDirsToRuntimePATH(t *testing.T) {
	daemonExe := fakeDaemonExe(t)
	home := t.TempDir()
	binDir := filepath.Join(home, ".npm-global", "bin")
	nodeDir := filepath.Join(home, ".nvm", "versions", "node", "v22.23.1", "bin")
	agentBin := filepath.Join(binDir, "kimi")
	for _, path := range []string{
		agentBin,
		filepath.Join(home, ".nvm", "versions", "node", "v18.20.0", "bin", "node"),
		filepath.Join(nodeDir, "node"),
		filepath.Join(home, ".volta", "bin", "node"),
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		contents := "#!/bin/sh\n"
		if path == agentBin {
			contents = "#!/usr/bin/env node\n"
		}
		if err := os.WriteFile(path, []byte(contents), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// The daemon-dir pin stays at the HEAD: the agent binary is launched by
	// absolute path and does not need its directory first, but a bare `tallpine` in
	// the session must resolve to this daemon (see restorePinnedDir).
	want := strings.Join([]string{filepath.Dir(daemonExe), binDir, nodeDir, "/usr/bin"}, string(os.PathListSeparator))

	for _, operation := range []string{"spawn", "restore"} {
		t.Run(operation, func(t *testing.T) {
			t.Setenv("HOME", home)
			t.Setenv("PATH", "/usr/bin")
			t.Setenv("VOLTA_HOME", filepath.Join(home, ".volta"))
			t.Setenv("FNM_DIR", filepath.Join(home, ".fnm"))
			st := newFakeStore()
			st.projects["mer"] = domain.ProjectRecord{ID: "mer", Config: testRoleAgents()}
			rt := &fakeRuntime{}
			agent := launchArgvAgent{argv: []string{agentBin}}
			m := New(Deps{
				Runtime: rt, Agents: singleAgent{agent: agent}, Workspace: &fakeWorkspace{path: "/ws/mer-1"},
				Store: st, Messenger: &fakeMessenger{}, Lifecycle: &fakeLCM{store: st},
				LookPath: func(name string) (string, error) {
					if name == "node" {
						return "", exec.ErrNotFound
					}
					return agentBin, nil
				},
				Executable: func() (string, error) { return daemonExe, nil },
			})
			if operation == "spawn" {
				_, _, _, err := m.Spawn(ctx, ports.SpawnConfig{ProjectID: "mer", Kind: domain.KindWorker})
				if err != nil {
					t.Fatalf("Spawn: %v", err)
				}
			} else {
				seedTerminal(st, "mer-1", domain.SessionMetadata{WorkspacePath: "/ws/mer-1", Branch: "b", AgentSessionID: "agent-x"})
				if _, err := m.RestoreWithMode(ctx, "mer-1"); err != nil {
					t.Fatalf("Restore: %v", err)
				}
			}
			if got := rt.lastCfg.Env["PATH"]; got != want {
				t.Fatalf("runtime env PATH = %q, want %q", got, want)
			}
		})
	}
}

// TestSpawn_LaunchBinaryDirDoesNotShadowDaemonTallpine is issue #3562: the agent CLI
// and a stale `tallpine` can live in the SAME directory (the legacy npm package
// installs `tallpine` into the same global bin the agent CLIs use). Prepending the
// launch binary's directory must not push the daemon-dir pin down, or that
// stale `tallpine` wins every bare `tallpine` inside the session.
func TestSpawn_LaunchBinaryDirDoesNotShadowDaemonTallpine(t *testing.T) {
	t.Setenv("PATH", "/usr/bin")
	sharedBin := filepath.Join(t.TempDir(), "npm-global", "bin")
	agentBin := filepath.Join(sharedBin, "claude")
	daemonExe := fakeDaemonExe(t, "daemon")

	st := newFakeStore()
	st.projects["mer"] = domain.ProjectRecord{ID: "mer", Config: testRoleAgents()}
	rt := &fakeRuntime{}
	m := New(Deps{
		Runtime: rt, Agents: singleAgent{agent: launchArgvAgent{argv: []string{agentBin}}},
		Workspace: &fakeWorkspace{}, Store: st, Messenger: &fakeMessenger{}, Lifecycle: &fakeLCM{store: st},
		LookPath:   func(string) (string, error) { return agentBin, nil },
		Executable: func() (string, error) { return daemonExe, nil },
	})
	if _, _, _, err := m.Spawn(ctx, ports.SpawnConfig{ProjectID: "mer", Kind: domain.KindWorker}); err != nil {
		t.Fatalf("Spawn: %v", err)
	}
	want := strings.Join([]string{filepath.Dir(daemonExe), sharedBin, "/usr/bin"}, string(os.PathListSeparator))
	if got := rt.lastCfg.Env["PATH"]; got != want {
		t.Fatalf("runtime env PATH = %q, want %q", got, want)
	}
}

func TestSpawn_DoesNotAddNodeRuntimeForNativeBinary(t *testing.T) {
	t.Setenv("PATH", "/usr/bin")
	home := t.TempDir()
	binDir := filepath.Join(home, "native", "bin")
	agentBin := filepath.Join(binDir, "agent")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(agentBin, []byte("native executable"), 0o755); err != nil {
		t.Fatal(err)
	}
	st := newFakeStore()
	st.projects["mer"] = domain.ProjectRecord{ID: "mer", Config: testRoleAgents()}
	rt := &fakeRuntime{}
	nodeLookups := 0
	m := New(Deps{
		Runtime: rt, Agents: singleAgent{agent: launchArgvAgent{argv: []string{agentBin}}}, Workspace: &fakeWorkspace{},
		Store: st, Messenger: &fakeMessenger{}, Lifecycle: &fakeLCM{store: st},
		LookPath: func(name string) (string, error) {
			if name == "node" {
				nodeLookups++
			}
			return agentBin, nil
		},
		Executable: func() (string, error) { return "/tallpine/bin/tallpine", nil },
	})
	if _, _, _, err := m.Spawn(ctx, ports.SpawnConfig{ProjectID: "mer", Kind: domain.KindWorker}); err != nil {
		t.Fatalf("Spawn: %v", err)
	}
	if nodeLookups != 0 {
		t.Fatalf("node LookPath calls = %d, want 0 for native binary", nodeLookups)
	}
	want := strings.Join([]string{"/tallpine/bin", binDir, "/usr/bin"}, string(os.PathListSeparator))
	if got := rt.lastCfg.Env["PATH"]; got != want {
		t.Fatalf("runtime env PATH = %q, want %q", got, want)
	}
}
