package shellterm

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/apperr"
	"tallpine.eu/tallpine/backend/internal/brand"
	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
	"tallpine.eu/tallpine/backend/internal/service/browser"
)

func TestOpenShellTerminalStillStartsResolvedLoginShellInProjectRoot(t *testing.T) {
	rt := newFakeShellRuntime()
	st := &fakeShellTerminalStore{}
	projects := &fakeProjectRootLocator{roots: map[domain.ProjectID]string{"portfolio": "/repos/portfolio"}, envs: map[domain.ProjectID]map[string]string{"portfolio": {"PROJECT_TOKEN": "shell-value"}}}
	svc := newTestService(rt, st, projects)

	term, err := svc.OpenShellTerminal(context.Background(), OpenShellTerminalInput{ProjectID: "portfolio"})
	if err != nil {
		t.Fatalf("OpenShellTerminal: %v", err)
	}

	if len(rt.created) != 1 {
		t.Fatalf("runtime creates = %d, want 1", len(rt.created))
	}
	if got := rt.created[0].WorkspacePath; got != "/repos/portfolio" {
		t.Errorf("workspace path = %q, want the project root", got)
	}
	if len(rt.created[0].Argv) == 0 {
		t.Error("argv is empty; a shell terminal must launch a resolved shell")
	}
	if got := rt.created[0].Env["PROJECT_TOKEN"]; got != "shell-value" {
		t.Fatalf("project shell env = %q, want shell-value", got)
	}
	// Without a sized client asking for it, the shell starts immediately.
	if rt.created[0].StartOnAttach {
		t.Error("shell deferred its start without a client that will report a grid")
	}
	if term.WorkingDir != "/repos/portfolio" {
		t.Errorf("working dir = %q, want the project root", term.WorkingDir)
	}
	if term.Title != "Terminal 1" {
		t.Errorf("title = %q, want the first terminal label", term.Title)
	}
	if len(st.records) != 1 || st.records[0].AppRunID != testAppRunID {
		t.Fatalf("record not persisted against the current app run: %+v", st.records)
	}
}

func TestOpenShellTerminalRedactsProjectEnvFromRuntimeError(t *testing.T) {
	rt := newFakeShellRuntime()
	rt.createErr = errors.New("could not start with shell-secret")
	projects := &fakeProjectRootLocator{roots: map[domain.ProjectID]string{"portfolio": "/repos/portfolio"}, envs: map[domain.ProjectID]map[string]string{"portfolio": {"PROJECT_TOKEN": "shell-secret"}}}
	svc := newTestService(rt, &fakeShellTerminalStore{}, projects)

	_, err := svc.OpenShellTerminal(context.Background(), OpenShellTerminalInput{ProjectID: "portfolio"})
	if err == nil || strings.Contains(err.Error(), "shell-secret") || !strings.Contains(err.Error(), "[REDACTED]") {
		t.Fatalf("OpenShellTerminal error = %v, want redacted project env", err)
	}
}

func TestOpenShellTerminalDoesNotTrustProjectTallpineMarkers(t *testing.T) {
	rt := newFakeShellRuntime()
	projects := &fakeProjectRootLocator{roots: map[domain.ProjectID]string{"portfolio": "/repos/portfolio"}, envs: map[domain.ProjectID]map[string]string{
		"portfolio": {"TALLPINE_SESSION_ID": "spoof", "TALLPINE_WORKTREE_PATH": "spoof", "PROJECT_TOKEN": "safe"},
	}}
	svc := newTestService(rt, &fakeShellTerminalStore{}, projects)

	if _, err := svc.OpenShellTerminal(context.Background(), OpenShellTerminalInput{ProjectID: "portfolio"}); err != nil {
		t.Fatalf("OpenShellTerminal: %v", err)
	}
	got := rt.created[0].Env
	if got["TALLPINE_SESSION_ID"] == "spoof" || got["TALLPINE_WORKTREE_PATH"] == "spoof" {
		t.Fatalf("shell received spoofed Tallpine markers: %#v", got)
	}
	if got["PROJECT_TOKEN"] != "safe" {
		t.Fatalf("project variable = %q, want safe", got["PROJECT_TOKEN"])
	}
}

// A client that already shows the tab names it, so the tab keeps that name
// when the shell arrives even if the daemon still has shells the client has
// already closed.
func TestOpenShellTerminalKeepsTheTitleTheClientShows(t *testing.T) {
	rt := newFakeShellRuntime()
	st := &fakeShellTerminalStore{records: []ShellTerminalRecord{
		{HandleID: "ptyhost-v1:shellterm-closing", ProjectID: "portfolio", Title: "Terminal 1", AppRunID: testAppRunID},
	}}
	projects := &fakeProjectRootLocator{roots: map[domain.ProjectID]string{"portfolio": "/repos/portfolio"}}
	svc := newTestService(rt, st, projects)

	shell, err := svc.OpenShellTerminal(context.Background(), OpenShellTerminalInput{ProjectID: "portfolio", Title: "  Terminal 1 "})
	if err != nil {
		t.Fatalf("OpenShellTerminal: %v", err)
	}
	if shell.Title != "Terminal 1" {
		t.Fatalf("title = %q, want the client's Terminal 1", shell.Title)
	}

	_, err = svc.OpenShellTerminal(context.Background(), OpenShellTerminalInput{ProjectID: "portfolio", Title: strings.Repeat("x", maxShellTerminalTitleLen+1)})
	var apiErr *apperr.Error
	if !errors.As(err, &apiErr) || apiErr.Code != "SHELL_TERMINAL_TITLE_TOO_LONG" {
		t.Fatalf("too-long title error = %v, want SHELL_TERMINAL_TITLE_TOO_LONG", err)
	}
	if len(rt.created) != 1 {
		t.Fatalf("runtime creates = %d, want only the valid open", len(rt.created))
	}
}

func TestOpenShellTerminalOrdersByWhenItWasOpenedNotWhenItsRuntimeSpawned(t *testing.T) {
	rt := newFakeShellRuntime()
	projects := &fakeProjectRootLocator{roots: map[domain.ProjectID]string{"portfolio": "/repos/portfolio"}}
	svc := newTestService(rt, &fakeShellTerminalStore{}, projects)
	opened := time.Date(2026, 7, 20, 12, 0, 0, 0, time.UTC)
	clock := opened
	svc.now = func() time.Time { return clock }
	rt.onCreate = func(ports.RuntimeConfig) { clock = clock.Add(30 * time.Millisecond) }

	shell, err := svc.OpenShellTerminal(context.Background(), OpenShellTerminalInput{ProjectID: "portfolio"})
	if err != nil {
		t.Fatalf("OpenShellTerminal: %v", err)
	}
	if !shell.CreatedAt.Equal(opened) {
		t.Fatalf("CreatedAt = %v, want the open time %v, not when the runtime finished spawning", shell.CreatedAt, opened)
	}
}

func TestOpenShellTerminalDefersStartWhenTheClientWillSizeIt(t *testing.T) {
	rt := newFakeShellRuntime()
	projects := &fakeProjectRootLocator{roots: map[domain.ProjectID]string{"portfolio": "/repos/portfolio"}}
	svc := newTestService(rt, &fakeShellTerminalStore{}, projects)

	if _, err := svc.OpenShellTerminal(context.Background(), OpenShellTerminalInput{ProjectID: "portfolio", StartOnAttach: true}); err != nil {
		t.Fatalf("OpenShellTerminal: %v", err)
	}
	if len(rt.created) != 1 || !rt.created[0].StartOnAttach {
		t.Fatalf("runtime creates = %+v, want one deferred until the client attaches", rt.created)
	}
}

func TestOpenShellTerminalRejectsUnavailableWindowsShell(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows shell selection only applies on Windows")
	}
	t.Setenv("PATH", "")
	t.Setenv("ComSpec", "")
	rt := newFakeShellRuntime()
	st := &fakeShellTerminalStore{}
	svc := newTestService(rt, st, nil)

	_, err := svc.OpenShellTerminal(context.Background(), OpenShellTerminalInput{Shell: `C:\missing\shell.exe`})
	if err == nil {
		t.Fatal("OpenShellTerminal succeeded for an unavailable shell")
	}
	var apiErr *apperr.Error
	if !errors.As(err, &apiErr) {
		t.Fatalf("error = %v, want API error", err)
	}
	if apiErr.Code != "SHELL_TERMINAL_SHELL_UNAVAILABLE" {
		t.Fatalf("error code = %q, want SHELL_TERMINAL_SHELL_UNAVAILABLE", apiErr.Code)
	}
	if len(rt.created) != 0 {
		t.Fatal("runtime was created despite an unavailable shell")
	}
}

// The packaged app keeps no tp/vo next to the daemon binary, so production pins
// a shim directory that resolves every CLI name to the daemon.
func TestOpenShellTerminalPinsShimDirWhenDaemonDirHasNoSiblings(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shims")
	}
	t.Setenv("PATH", "/usr/bin:/bin")
	binDir := t.TempDir()
	daemonExe := filepath.Join(binDir, "tallpine")
	if err := os.WriteFile(daemonExe, []byte("#!/bin/sh\necho DAEMON\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	rt := newFakeShellRuntime()
	svc := newTestService(rt, &fakeShellTerminalStore{}, &fakeProjectRootLocator{})
	svc.dataDir = t.TempDir()
	svc.executable = func() (string, error) { return daemonExe, nil }

	if _, err := svc.OpenShellTerminal(context.Background(), OpenShellTerminalInput{}); err != nil {
		t.Fatalf("OpenShellTerminal: %v", err)
	}
	path := rt.created[0].Env["PATH"]
	parts := strings.Split(path, string(os.PathListSeparator))
	if path == "" || len(parts) < 3 || parts[1] != "/usr/bin" || parts[2] != "/bin" {
		t.Fatalf("PATH = %q, want shim dir then the caller's PATH", path)
	}
	if !strings.HasPrefix(parts[0], filepath.Join(svc.dataDir, "runtime")) {
		t.Fatalf("first PATH entry = %q, want the shim dir under the data dir", parts[0])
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

// An unwritable shim location must degrade to pinning the daemon directory,
// never to an unpinned shell.
func TestOpenShellTerminalFallsBackToDaemonDirWhenShimDirFails(t *testing.T) {
	t.Setenv("PATH", "/usr/bin")
	binDir := t.TempDir()
	daemonExe := filepath.Join(binDir, "tallpine")
	blocker := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(blocker, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	rt := newFakeShellRuntime()
	svc := newTestService(rt, &fakeShellTerminalStore{}, &fakeProjectRootLocator{})
	svc.dataDir = filepath.Join(blocker, "data") // MkdirAll under a regular file fails
	svc.executable = func() (string, error) { return daemonExe, nil }
	if _, err := svc.OpenShellTerminal(context.Background(), OpenShellTerminalInput{}); err != nil {
		t.Fatalf("OpenShellTerminal: %v", err)
	}
	if got, want := rt.created[0].Env["PATH"], binDir+string(os.PathListSeparator)+"/usr/bin"; got != want {
		t.Fatalf("PATH = %q, want %q", got, want)
	}
}

func TestOpenShellTerminalPinsPATHToDaemonBinary(t *testing.T) {
	t.Setenv("PATH", "/usr/bin")
	daemonDir := t.TempDir()
	daemonExe := filepath.Join(daemonDir, "tallpine")
	// Non-executable tp/vo siblings keep the daemon dir itself the pin, not a shim dir.
	for _, alias := range []string{brand.CLIAlias} {
		if err := os.WriteFile(filepath.Join(daemonDir, alias), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	cases := []struct {
		name       string
		executable func() (string, error)
		want       string
	}{
		{"pins daemon directory", func() (string, error) { return daemonExe, nil }, filepath.Dir(daemonExe) + string(os.PathListSeparator) + "/usr/bin"},
		{"keeps inherited environment when binary is not tallpine", func() (string, error) { return "/opt/vod/other-daemon", nil }, ""},
		{"keeps inherited environment when executable is unavailable", func() (string, error) { return "", errors.New("no executable") }, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rt := newFakeShellRuntime()
			svc := newTestService(rt, &fakeShellTerminalStore{}, &fakeProjectRootLocator{})
			svc.executable = tc.executable

			if _, err := svc.OpenShellTerminal(context.Background(), OpenShellTerminalInput{}); err != nil {
				t.Fatalf("OpenShellTerminal: %v", err)
			}
			if got := rt.created[0].Env["PATH"]; got != tc.want {
				t.Fatalf("PATH = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestOpenShellTerminalFallsBackToDataDirWhenNoProjectGiven(t *testing.T) {
	rt := newFakeShellRuntime()
	svc := newTestService(rt, &fakeShellTerminalStore{}, &fakeProjectRootLocator{})

	term, err := svc.OpenShellTerminal(context.Background(), OpenShellTerminalInput{})
	if err != nil {
		t.Fatalf("OpenShellTerminal: %v", err)
	}
	if term.WorkingDir != "/data/dir" {
		t.Errorf("working dir = %q, want the daemon data dir", term.WorkingDir)
	}
	if term.ProjectID != "" {
		t.Errorf("project id = %q, want empty", term.ProjectID)
	}
	if rt.created[0].Env["TALLPINE_PREVIEW_CAPABILITY"] != "" {
		t.Fatal("standalone shell received a session preview capability")
	}
}

func TestOpenShellTerminalReturnsNotFoundForUnknownProject(t *testing.T) {
	rt := newFakeShellRuntime()
	svc := newTestService(rt, &fakeShellTerminalStore{}, &fakeProjectRootLocator{roots: map[domain.ProjectID]string{}})

	_, err := svc.OpenShellTerminal(context.Background(), OpenShellTerminalInput{ProjectID: "ghost"})

	var apiErr *apperr.Error
	if !errors.As(err, &apiErr) || apiErr.Kind != apperr.KindNotFound {
		t.Fatalf("error = %v, want a not-found apierr", err)
	}
	if len(rt.created) != 0 {
		t.Error("a runtime was spawned for an unknown project")
	}
}

func TestOpenShellTerminalScopesToSession(t *testing.T) {
	t.Setenv("TALLPINE_BROWSER_CAPABILITY", "ambient-worker-token")
	rt := newFakeShellRuntime()
	st := &fakeShellTerminalStore{}
	projects := &fakeProjectRootLocator{roots: map[domain.ProjectID]string{"portfolio": "/repos/portfolio"}}
	sessions := &fakeSessionWorkspaceLocator{sessions: map[domain.SessionID]fakeSessionWorkspace{
		"portfolio-3": {workspacePath: "", projectID: "portfolio"},
	}}
	svc := newTestServiceWithSessions(rt, st, projects, sessions)

	term, err := svc.OpenShellTerminal(context.Background(), OpenShellTerminalInput{ProjectID: "portfolio", SessionID: "portfolio-3"})
	if err != nil {
		t.Fatalf("OpenShellTerminal: %v", err)
	}
	if term.SessionID != "portfolio-3" {
		t.Errorf("returned session id = %q, want portfolio-3", term.SessionID)
	}
	if len(st.records) != 1 || st.records[0].SessionID != "portfolio-3" {
		t.Fatalf("session id not persisted on the record: %+v", st.records)
	}
	if got := rt.created[0].Env["TALLPINE_SESSION_ID"]; got != "portfolio-3" {
		t.Errorf("shell TALLPINE_SESSION_ID = %q, want portfolio-3", got)
	}
	if got := rt.created[0].Env["TALLPINE_SHELL_TERMINAL"]; got != "1" {
		t.Errorf("shell TALLPINE_SHELL_TERMINAL = %q, want 1 so the session reaper spares it", got)
	}
	token := rt.created[0].Env["TALLPINE_PREVIEW_CAPABILITY"]
	if !browser.NewAuthority().Valid("portfolio-3", token, st.records[0].PreviewCapabilityVerifier) {
		t.Fatal("shell preview bearer does not match its durable verifier")
	}
	if got := rt.created[0].Env["TALLPINE_BROWSER_CAPABILITY"]; got != "" {
		t.Fatalf("shell inherited worker browser capability %q", got)
	}
}

func TestShellPreviewCapabilityIsScopedDurableAndRevoked(t *testing.T) {
	ctx := context.Background()
	rt := newFakeShellRuntime()
	st := &fakeShellTerminalStore{}
	projects := &fakeProjectRootLocator{roots: map[domain.ProjectID]string{"portfolio": "/repos/portfolio"}}
	sessions := &fakeSessionWorkspaceLocator{sessions: map[domain.SessionID]fakeSessionWorkspace{
		"portfolio-3": {projectID: "portfolio"},
		"portfolio-4": {projectID: "portfolio"},
	}}
	svc := newTestServiceWithSessions(rt, st, projects, sessions)
	var token string
	rt.onCreate = func(cfg ports.RuntimeConfig) {
		token = cfg.Env["TALLPINE_PREVIEW_CAPABILITY"]
		valid, err := svc.ValidPreviewCapability(ctx, "portfolio-3", token)
		if err != nil || !valid {
			t.Errorf("capability before shell row insert = %v, %v", valid, err)
		}
	}
	term, err := svc.OpenShellTerminal(ctx, OpenShellTerminalInput{SessionID: "portfolio-3"})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		id     domain.SessionID
		bearer string
		want   bool
	}{
		{"portfolio-3", token, true},
		{"portfolio-4", token, false},
		{"portfolio-3", "wrong-token", false},
	} {
		valid, err := svc.ValidPreviewCapability(ctx, tc.id, tc.bearer)
		if err != nil || valid != tc.want {
			t.Fatalf("validate %s = %v, %v; want %v", tc.id, valid, err, tc.want)
		}
	}
	restarted := NewService(rt, st, projects, sessions, "/data/dir", "next-run", testLogger())
	valid, err := restarted.ValidPreviewCapability(ctx, "portfolio-3", token)
	if err != nil || !valid {
		t.Fatalf("capability after daemon replacement = %v, %v", valid, err)
	}
	rt.childExited = true // Detached host retains its row and scrollback.
	valid, err = restarted.ValidPreviewCapability(ctx, "portfolio-3", token)
	if err != nil || valid {
		t.Fatalf("exited shell still authorized preview: %v, %v", valid, err)
	}
	rt.childExited = false
	rt.childProbeErr = errors.New("probe unavailable")
	valid, err = restarted.ValidPreviewCapability(ctx, "portfolio-3", token)
	if err == nil || valid {
		t.Fatalf("unknown shell liveness authorized preview: %v, %v", valid, err)
	}
	rt.childProbeErr = nil
	if err := svc.CloseShellTerminal(ctx, term.HandleID); err != nil {
		t.Fatal(err)
	}
	valid, err = restarted.ValidPreviewCapability(ctx, "portfolio-3", token)
	if err != nil || valid {
		t.Fatalf("capability after shell close = %v, %v", valid, err)
	}
	rt.onCreate = nil
	if _, err := svc.OpenShellTerminal(ctx, OpenShellTerminalInput{SessionID: "portfolio-3"}); err != nil {
		t.Fatal(err)
	}
	token = rt.created[len(rt.created)-1].Env["TALLPINE_PREVIEW_CAPABILITY"]
	release, err := svc.BeginSessionTeardown(ctx, "portfolio-3")
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	valid, err = restarted.ValidPreviewCapability(ctx, "portfolio-3", token)
	if err != nil || valid {
		t.Fatalf("capability after session teardown = %v, %v", valid, err)
	}
}

func TestFailedShellLaunchRevokesPendingPreviewCapability(t *testing.T) {
	ctx := context.Background()
	rt := newFakeShellRuntime()
	rt.createErr = errors.New("PTY unavailable")
	st := &fakeShellTerminalStore{}
	projects := &fakeProjectRootLocator{roots: map[domain.ProjectID]string{"portfolio": "/repos/portfolio"}}
	sessions := &fakeSessionWorkspaceLocator{sessions: map[domain.SessionID]fakeSessionWorkspace{
		"portfolio-3": {projectID: "portfolio"},
	}}
	svc := newTestServiceWithSessions(rt, st, projects, sessions)
	var token string
	rt.onCreate = func(cfg ports.RuntimeConfig) { token = cfg.Env["TALLPINE_PREVIEW_CAPABILITY"] }
	if _, err := svc.OpenShellTerminal(ctx, OpenShellTerminalInput{SessionID: "portfolio-3"}); err == nil {
		t.Fatal("shell launch unexpectedly succeeded")
	}
	valid, err := svc.ValidPreviewCapability(ctx, "portfolio-3", token)
	if err != nil || valid {
		t.Fatalf("failed launch left a valid pending capability: %v, %v", valid, err)
	}
}

// This is the regression the bug covered: opening a shell from a session view
// must land in that session's worktree, not the registered project root, even
// though both are supplied on the request.
func TestOpenShellTerminalStartsInSessionWorkspaceOverProjectRoot(t *testing.T) {
	rt := newFakeShellRuntime()
	st := &fakeShellTerminalStore{}
	projects := &fakeProjectRootLocator{roots: map[domain.ProjectID]string{"portfolio": "/repos/portfolio"}}
	sessions := &fakeSessionWorkspaceLocator{sessions: map[domain.SessionID]fakeSessionWorkspace{
		"portfolio-3": {workspacePath: "/worktrees/portfolio-3", projectID: "portfolio"},
	}}
	svc := newTestServiceWithSessions(rt, st, projects, sessions)

	term, err := svc.OpenShellTerminal(context.Background(), OpenShellTerminalInput{ProjectID: "portfolio", SessionID: "portfolio-3"})
	if err != nil {
		t.Fatalf("OpenShellTerminal: %v", err)
	}
	if term.WorkingDir != "/worktrees/portfolio-3" {
		t.Errorf("working dir = %q, want the session's worktree", term.WorkingDir)
	}
	if rt.created[0].WorkspacePath != "/worktrees/portfolio-3" {
		t.Errorf("runtime workspace = %q, want the session's worktree", rt.created[0].WorkspacePath)
	}
}

// A standalone session has no project row. Its session identity must clear any
// UI-only project sentinel supplied by a caller; otherwise the shell row's
// project foreign key rejects the insert after the PTY has briefly opened.
func TestOpenShellTerminalStandaloneSessionClearsRequestedProject(t *testing.T) {
	rt := newFakeShellRuntime()
	st := &fakeShellTerminalStore{}
	sessions := &fakeSessionWorkspaceLocator{sessions: map[domain.SessionID]fakeSessionWorkspace{
		"standalone-1": {workspacePath: "/scratch/standalone-1"},
	}}
	svc := newTestServiceWithSessions(rt, st, &fakeProjectRootLocator{}, sessions)

	term, err := svc.OpenShellTerminal(context.Background(), OpenShellTerminalInput{
		ProjectID: "__standalone__",
		SessionID: "standalone-1",
	})
	if err != nil {
		t.Fatalf("OpenShellTerminal: %v", err)
	}
	if term.ProjectID != "" {
		t.Fatalf("standalone terminal project = %q, want empty", term.ProjectID)
	}
	if len(st.records) != 1 || st.records[0].ProjectID != "" {
		t.Fatalf("persisted standalone terminal = %+v, want no project", st.records)
	}
	if term.WorkingDir != "/scratch/standalone-1" {
		t.Fatalf("working dir = %q, want standalone workspace", term.WorkingDir)
	}
}

// A session that has no workspace of its own yet (or an orchestrator that
// simply runs at the project root) falls back to the project root rather than
// failing the open.
func TestOpenShellTerminalFallsBackToProjectRootWhenSessionHasNoWorkspace(t *testing.T) {
	rt := newFakeShellRuntime()
	st := &fakeShellTerminalStore{}
	projects := &fakeProjectRootLocator{roots: map[domain.ProjectID]string{"portfolio": "/repos/portfolio"}}
	sessions := &fakeSessionWorkspaceLocator{sessions: map[domain.SessionID]fakeSessionWorkspace{
		"portfolio-orch": {workspacePath: "", projectID: "portfolio"},
	}}
	svc := newTestServiceWithSessions(rt, st, projects, sessions)

	term, err := svc.OpenShellTerminal(context.Background(), OpenShellTerminalInput{SessionID: "portfolio-orch"})
	if err != nil {
		t.Fatalf("OpenShellTerminal: %v", err)
	}
	if term.WorkingDir != "/repos/portfolio" {
		t.Errorf("working dir = %q, want the project root fallback", term.WorkingDir)
	}
}

func TestOpenShellTerminalReturnsNotFoundForUnknownSession(t *testing.T) {
	rt := newFakeShellRuntime()
	sessions := &fakeSessionWorkspaceLocator{sessions: map[domain.SessionID]fakeSessionWorkspace{}}
	svc := newTestServiceWithSessions(rt, &fakeShellTerminalStore{}, &fakeProjectRootLocator{}, sessions)

	_, err := svc.OpenShellTerminal(context.Background(), OpenShellTerminalInput{SessionID: "ghost"})

	var apiErr *apperr.Error
	if !errors.As(err, &apiErr) || apiErr.Kind != apperr.KindNotFound {
		t.Fatalf("error = %v, want a not-found apierr", err)
	}
	if len(rt.created) != 0 {
		t.Error("a runtime was spawned for an unknown session")
	}
}

// TestOpenShellTerminalPersistsSessionProjectWhenRequestOmitsIt: a
// session-scoped open that names no project still belongs to that session's
// project. Persisting the request's empty ProjectID verbatim would leave the
// row unattributable even though the working dir resolved through that very
// project.
func TestOpenShellTerminalPersistsSessionProjectWhenRequestOmitsIt(t *testing.T) {
	rt := newFakeShellRuntime()
	st := &fakeShellTerminalStore{}
	projects := &fakeProjectRootLocator{roots: map[domain.ProjectID]string{"portfolio": "/repos/portfolio"}}
	sessions := &fakeSessionWorkspaceLocator{sessions: map[domain.SessionID]fakeSessionWorkspace{
		"portfolio-3": {workspacePath: "/worktrees/portfolio-3", projectID: "portfolio"},
	}}
	svc := newTestServiceWithSessions(rt, st, projects, sessions)

	term, err := svc.OpenShellTerminal(context.Background(), OpenShellTerminalInput{SessionID: "portfolio-3"})
	if err != nil {
		t.Fatalf("OpenShellTerminal: %v", err)
	}
	if term.ProjectID != "portfolio" {
		t.Errorf("returned project id = %q, want the session's project", term.ProjectID)
	}
	if len(st.records) != 1 || st.records[0].ProjectID != "portfolio" {
		t.Fatalf("persisted project id = %+v, want the session's project", st.records)
	}
}

// A row that names a PTY nobody spawned would be re-attached forever after a
// restart, so a failed insert must take the runtime down with it.
func TestOpenShellTerminalDestroysRuntimeWhenPersistFails(t *testing.T) {
	rt := newFakeShellRuntime()
	st := &fakeShellTerminalStore{insertErr: errors.New("disk full")}
	svc := newTestService(rt, st, &fakeProjectRootLocator{})

	if _, err := svc.OpenShellTerminal(context.Background(), OpenShellTerminalInput{}); err == nil {
		t.Fatal("OpenShellTerminal succeeded despite a failed insert")
	}
	if len(rt.destroyed) != 1 {
		t.Fatalf("destroyed runtimes = %v, want the spawned PTY rolled back", rt.destroyed)
	}
	if rt.destroyed[0] != string(rt.created[0].SessionID) {
		t.Errorf("destroyed %q, want the handle that was just created", rt.destroyed[0])
	}
}
