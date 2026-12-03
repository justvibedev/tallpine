package shellterm

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/domain"
)

// Only agent terminals are probed for their rendered screen; shell and command
// terminals let the runtime skip rendering every byte until something asks.
func TestShellAndCommandTerminalsAskForLazyStyledOutput(t *testing.T) {
	rt := newFakeShellRuntime()
	rt.output = "pi v0.80.2"
	projects := &fakeProjectRootLocator{roots: map[domain.ProjectID]string{"portfolio": "/repos/portfolio"}}
	svc := newTestService(rt, &fakeShellTerminalStore{}, projects)
	svc.dataDir = t.TempDir()

	if _, err := svc.OpenShellTerminal(context.Background(), OpenShellTerminalInput{ProjectID: "portfolio"}); err != nil {
		t.Fatalf("OpenShellTerminal: %v", err)
	}
	if _, err := svc.OpenCommandTerminal(context.Background(), OpenCommandTerminalInput{
		Argv: []string{"pi"}, Title: "Log in to Pi", InitialInput: "/login", InitialInputReadyStates: readyStates("pi v"),
	}); err != nil {
		t.Fatalf("OpenCommandTerminal: %v", err)
	}
	if len(rt.created) != 2 {
		t.Fatalf("runtime creates = %d, want 2", len(rt.created))
	}
	for i, cfg := range rt.created {
		if !cfg.LazyStyledOutput {
			t.Errorf("create %d did not ask for lazy styled output", i)
		}
	}
}

func TestOpenCommandTerminalStartsTrustedCommandInDedicatedAuthWorkspace(t *testing.T) {
	rt := newFakeShellRuntime()
	rt.output = "pi v0.80.2"
	st := &fakeShellTerminalStore{}
	svc := newTestService(rt, st, &fakeProjectRootLocator{})
	dataDir := t.TempDir()
	svc.dataDir = dataDir
	if err := os.WriteFile(filepath.Join(dataDir, "state.db"), []byte("daemon state"), 0o600); err != nil {
		t.Fatal(err)
	}

	_, err := svc.OpenCommandTerminal(context.Background(), OpenCommandTerminalInput{
		Argv:                    []string{"pi"},
		Title:                   "Log in to Pi",
		InitialInput:            "/login",
		InitialInputReadyStates: readyStates("pi v"),
	})
	if err != nil {
		t.Fatalf("OpenCommandTerminal: %v", err)
	}

	if len(rt.created) != 1 {
		t.Fatalf("runtime creates = %d, want 1", len(rt.created))
	}
	// A scripted command must run whether or not anyone attaches to view it.
	if rt.created[0].StartOnAttach {
		t.Error("command terminal deferred its start until a viewer attaches")
	}
	authWorkspaceRoot := filepath.Join(dataDir, authWorkspaceDirectoryName)
	authWorkspace := filepath.Join(authWorkspaceRoot, "shellterm-test1")
	if got := rt.created[0].WorkspacePath; got != authWorkspace {
		t.Errorf("workspace path = %q, want dedicated auth workspace %q", got, authWorkspace)
	}
	entries, err := os.ReadDir(authWorkspace)
	if err != nil {
		t.Fatalf("read auth workspace: %v", err)
	}
	if len(entries) != 0 {
		t.Errorf("auth workspace entries = %v, want an empty workspace", entries)
	}
	if got := rt.created[0].Argv; !reflect.DeepEqual(got, []string{"pi"}) {
		t.Errorf("argv = %#v, want []string{\"pi\"}", got)
	}
	wantRecord := ShellTerminalRecord{
		HandleID:   "shellterm-test1",
		WorkingDir: authWorkspace,
		Title:      "Log in to Pi",
		AppRunID:   testAppRunID,
		Transient:  true,
		CreatedAt:  time.Date(2026, 7, 20, 12, 0, 0, 0, time.UTC),
	}
	if !reflect.DeepEqual(st.records, []ShellTerminalRecord{wantRecord}) {
		t.Errorf("records = %#v, want %#v", st.records, []ShellTerminalRecord{wantRecord})
	}
	select {
	case got := <-rt.sentCh:
		if want := (sentInput{handleID: "shellterm-test1", input: "/login"}); got != want {
			t.Errorf("sent = %#v, want %#v", got, want)
		}
	case <-time.After(time.Second):
		t.Fatal("automatic login input was not sent")
	}
}

func TestOpenCommandTerminalWaitsForReadinessMarkerBeforeSendingInitialInput(t *testing.T) {
	ready := make(chan struct{})
	rt := newFakeShellRuntime()
	rt.output = "Checking for updates..."
	rt.outputReady = ready
	svc := newTestService(rt, &fakeShellTerminalStore{}, &fakeProjectRootLocator{})
	svc.dataDir = t.TempDir()

	if _, err := svc.OpenCommandTerminal(context.Background(), OpenCommandTerminalInput{
		Argv:                    []string{"droid"},
		Title:                   "Log in to Droid",
		InitialInput:            "/login",
		InitialInputReadyStates: readyStates("Press h + Enter to show shortcuts"),
	}); err != nil {
		t.Fatalf("OpenCommandTerminal: %v", err)
	}

	select {
	case got := <-rt.sentCh:
		t.Fatalf("initial input sent before terminal output: %#v", got)
	case <-time.After(2 * initialInputPollInterval):
	}
	close(ready)
	select {
	case got := <-rt.sentCh:
		t.Fatalf("initial input sent for unrelated startup output: %#v", got)
	case <-time.After(2 * initialInputPollInterval):
	}
	rt.setOutput("Press h + Enter to show shortcuts")
	select {
	case got := <-rt.sentCh:
		if want := (sentInput{handleID: "shellterm-test1", input: "/login"}); got != want {
			t.Errorf("sent = %#v, want %#v", got, want)
		}
	case <-time.After(time.Second):
		t.Fatal("automatic login input was not sent after terminal output")
	}
}

func TestOpenCommandTerminalSendsInitialInputOnReadyTimeoutWhenOptedIn(t *testing.T) {
	rt := newFakeShellRuntime()
	rt.output = "pi prompt without any reviewed marker"
	svc := newTestService(rt, &fakeShellTerminalStore{}, &fakeProjectRootLocator{})
	svc.dataDir = t.TempDir()
	svc.initialInputTimeout = 3 * initialInputPollInterval

	if _, err := svc.OpenCommandTerminal(context.Background(), OpenCommandTerminalInput{
		Argv:                           []string{"pi"},
		Title:                          "Log in to Pi",
		InitialInput:                   "/login",
		InitialInputReadyStates:        readyStates("0.0%/"),
		SendInitialInputOnReadyTimeout: true,
	}); err != nil {
		t.Fatalf("OpenCommandTerminal: %v", err)
	}

	select {
	case got := <-rt.sentCh:
		if want := (sentInput{handleID: "shellterm-test1", input: "/login"}); got != want {
			t.Errorf("sent = %#v, want %#v", got, want)
		}
	case <-time.After(time.Second):
		t.Fatal("initial input was not sent after the ready wait expired")
	}
}

func TestOpenCommandTerminalSkipsInitialInputOnReadyTimeoutByDefault(t *testing.T) {
	rt := newFakeShellRuntime()
	rt.output = "no reviewed marker"
	svc := newTestService(rt, &fakeShellTerminalStore{}, &fakeProjectRootLocator{})
	svc.dataDir = t.TempDir()
	svc.initialInputTimeout = 3 * initialInputPollInterval

	if _, err := svc.OpenCommandTerminal(context.Background(), OpenCommandTerminalInput{
		Argv:                    []string{"kimi"},
		Title:                   "Log in to Kimi",
		InitialInput:            "/login",
		InitialInputReadyStates: readyStates("Run /login or /provider to get started."),
	}); err != nil {
		t.Fatalf("OpenCommandTerminal: %v", err)
	}

	select {
	case got := <-rt.sentCh:
		t.Fatalf("initial input sent without a ready marker or opt-in: %#v", got)
	case <-time.After(svc.initialInputTimeout + 4*initialInputPollInterval):
	}
}

func TestOpenCommandTerminalSkipsReadyTimeoutFallbackForExitedTerminal(t *testing.T) {
	rt := newFakeShellRuntime()
	rt.output = "no reviewed marker"
	rt.aliveErr = errors.New("runtime gone")
	svc := newTestService(rt, &fakeShellTerminalStore{}, &fakeProjectRootLocator{})
	svc.dataDir = t.TempDir()
	svc.initialInputTimeout = 3 * initialInputPollInterval

	if _, err := svc.OpenCommandTerminal(context.Background(), OpenCommandTerminalInput{
		Argv:                           []string{"pi"},
		Title:                          "Log in to Pi",
		InitialInput:                   "/login",
		InitialInputReadyStates:        readyStates("0.0%/"),
		SendInitialInputOnReadyTimeout: true,
	}); err != nil {
		t.Fatalf("OpenCommandTerminal: %v", err)
	}

	select {
	case got := <-rt.sentCh:
		t.Fatalf("initial input sent to an exited terminal: %#v", got)
	case <-time.After(svc.initialInputTimeout + 4*initialInputPollInterval):
	}
}

func TestOpenCommandTerminalFindsReadinessMarkerInRenderedTerminalSurface(t *testing.T) {
	rt := newFakeShellRuntime()
	// Full-screen TUIs can keep their current footer out of the raw line ring,
	// and rendered styling may split a visible marker with SGR sequences.
	rt.output = "startup bytes without the current footer"
	rt.styledOutput = "Interactive · Manual Approval · \x1b[1m/\x1b[m commands · ? help"
	svc := newTestService(rt, &fakeShellTerminalStore{}, &fakeProjectRootLocator{})
	svc.dataDir = t.TempDir()

	if _, err := svc.OpenCommandTerminal(context.Background(), OpenCommandTerminalInput{
		Argv:                    []string{"copilot"},
		Title:                   "Log in to GitHub Copilot",
		InitialInput:            "/login",
		InitialInputReadyStates: readyStates("/ commands"),
	}); err != nil {
		t.Fatalf("OpenCommandTerminal: %v", err)
	}

	select {
	case got := <-rt.sentCh:
		if want := (sentInput{handleID: "shellterm-test1", input: "/login"}); got != want {
			t.Fatalf("sent = %#v, want %#v", got, want)
		}
	case <-time.After(time.Second):
		t.Fatal("automatic login input was not sent after the rendered terminal became ready")
	}
}

func TestOpenCommandTerminalEntersQwenVimInsertModeBeforeAuth(t *testing.T) {
	rt := newFakeShellRuntime()
	rt.output = "-- NORMAL --"
	svc := newTestService(rt, &fakeShellTerminalStore{}, &fakeProjectRootLocator{})
	svc.dataDir = t.TempDir()

	if _, err := svc.OpenCommandTerminal(context.Background(), OpenCommandTerminalInput{
		Argv:         []string{"qwen"},
		Title:        "Set up Qwen",
		InitialInput: "/auth",
		InitialInputReadyStates: []InitialInputReadyState{
			{Text: "Type your message or @path/to/file"},
			{Text: "-- NORMAL --", RawPrefix: "i"},
		},
	}); err != nil {
		t.Fatal(err)
	}

	for _, want := range []sentInput{
		{handleID: "shellterm-test1", input: "i"},
		{handleID: "shellterm-test1", input: "/auth"},
	} {
		select {
		case got := <-rt.sentCh:
			if got != want {
				t.Fatalf("sent = %#v, want %#v", got, want)
			}
		case <-time.After(time.Second):
			t.Fatalf("automatic Qwen input %q was not sent", want.input)
		}
	}
}

func TestOpenCommandTerminalCanConfirmReviewedPromptWithEnterOnly(t *testing.T) {
	rt := newFakeShellRuntime()
	rt.output = "Trust this folder?"
	svc := newTestService(rt, &fakeShellTerminalStore{}, &fakeProjectRootLocator{})
	svc.dataDir = t.TempDir()

	if _, err := svc.OpenCommandTerminal(context.Background(), OpenCommandTerminalInput{
		Argv:                    []string{"droid", "/login"},
		Title:                   "Log in to Droid",
		InitialInputReadyStates: readyStates("Trust this folder?"),
	}); err != nil {
		t.Fatal(err)
	}

	select {
	case got := <-rt.sentCh:
		if want := (sentInput{handleID: "shellterm-test1", input: ""}); got != want {
			t.Fatalf("sent = %#v, want Enter-only submission %#v", got, want)
		}
	case <-time.After(time.Second):
		t.Fatal("reviewed trust prompt was not confirmed")
	}
}

func readyStates(text string) []InitialInputReadyState {
	return []InitialInputReadyState{{Text: text}}
}

func TestOpenCommandTerminalUsesPrivateWorkspacePerFlow(t *testing.T) {
	rt := newFakeShellRuntime()
	st := &fakeShellTerminalStore{}
	svc := newTestService(rt, st, &fakeProjectRootLocator{})
	svc.dataDir = t.TempDir()

	first, err := svc.OpenCommandTerminal(context.Background(), OpenCommandTerminalInput{Argv: []string{"pi"}, Title: "Log in to Pi"})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(first.WorkingDir, "agent-created-file"), []byte("private"), 0o600); err != nil {
		t.Fatal(err)
	}
	second, err := svc.OpenCommandTerminal(context.Background(), OpenCommandTerminalInput{Argv: []string{"droid"}, Title: "Log in to Droid"})
	if err != nil {
		t.Fatal(err)
	}

	if first.WorkingDir == second.WorkingDir {
		t.Fatalf("auth flows share workspace %q", first.WorkingDir)
	}
	if filepath.Dir(first.WorkingDir) != filepath.Join(svc.dataDir, authWorkspaceDirectoryName) || filepath.Dir(second.WorkingDir) != filepath.Join(svc.dataDir, authWorkspaceDirectoryName) {
		t.Fatalf("auth workspaces = %q and %q, want private children of auth root", first.WorkingDir, second.WorkingDir)
	}
	entries, err := os.ReadDir(second.WorkingDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("second auth workspace inherited entries: %v", entries)
	}
}

func TestCloseCommandTerminalRemovesPrivateWorkspace(t *testing.T) {
	rt := newFakeShellRuntime()
	svc := newTestService(rt, &fakeShellTerminalStore{}, &fakeProjectRootLocator{})
	svc.dataDir = t.TempDir()
	term, err := svc.OpenCommandTerminal(context.Background(), OpenCommandTerminalInput{Argv: []string{"pi"}, Title: "Log in to Pi"})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(term.WorkingDir, "created-by-agent"), []byte("state"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := svc.CloseShellTerminal(context.Background(), term.HandleID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(term.WorkingDir); !os.IsNotExist(err) {
		t.Fatalf("auth workspace still exists after terminal close: %v", err)
	}
}

func TestCloseCommandTerminalRemovesPrivateWorkspaceForWrappedRuntimeHandle(t *testing.T) {
	rt := newFakeShellRuntime()
	rt.handlePrefix = "ptyhost-v1:"
	svc := newTestService(rt, &fakeShellTerminalStore{}, &fakeProjectRootLocator{})
	svc.dataDir = t.TempDir()
	term, err := svc.OpenCommandTerminal(context.Background(), OpenCommandTerminalInput{Argv: []string{"pi"}, Title: "Log in to Pi"})
	if err != nil {
		t.Fatal(err)
	}
	if term.HandleID != "ptyhost-v1:shellterm-test1" {
		t.Fatalf("handle = %q, want wrapped native handle", term.HandleID)
	}

	if err := svc.CloseShellTerminal(context.Background(), term.HandleID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(term.WorkingDir); !os.IsNotExist(err) {
		t.Fatalf("auth workspace still exists after wrapped terminal close: %v", err)
	}
}

func TestCloseCommandTerminalKeepsWorkspaceWhileRuntimeIsAlive(t *testing.T) {
	rt := newFakeShellRuntime()
	rt.destroyErr = errors.New("runtime refused to stop")
	svc := newTestService(rt, &fakeShellTerminalStore{}, &fakeProjectRootLocator{})
	svc.dataDir = t.TempDir()
	term, err := svc.OpenCommandTerminal(context.Background(), OpenCommandTerminalInput{Argv: []string{"pi"}, Title: "Log in to Pi"})
	if err != nil {
		t.Fatal(err)
	}

	if err := svc.CloseShellTerminal(context.Background(), term.HandleID); err == nil {
		t.Fatal("CloseShellTerminal succeeded while runtime remained alive")
	}
	if _, err := os.Stat(term.WorkingDir); err != nil {
		t.Fatalf("live terminal's auth workspace was removed: %v", err)
	}
}

func TestOpenCommandTerminalDoesNotStartWhenAuthWorkspaceCannotBeCreated(t *testing.T) {
	rt := newFakeShellRuntime()
	svc := newTestService(rt, &fakeShellTerminalStore{}, &fakeProjectRootLocator{})
	dataDir := t.TempDir()
	blockedPath := filepath.Join(dataDir, "not-a-directory")
	if err := os.WriteFile(blockedPath, []byte("file"), 0o600); err != nil {
		t.Fatal(err)
	}
	svc.dataDir = blockedPath

	if _, err := svc.OpenCommandTerminal(context.Background(), OpenCommandTerminalInput{Argv: []string{"pi"}, Title: "Log in to Pi"}); err == nil {
		t.Fatal("OpenCommandTerminal succeeded despite an unusable auth workspace root")
	}
	if len(rt.created) != 0 {
		t.Errorf("created = %#v, want no runtime when auth workspace setup fails", rt.created)
	}
}

func TestOpenCommandTerminalDestroysRuntimeWhenPersistFails(t *testing.T) {
	rt := newFakeShellRuntime()
	st := &fakeShellTerminalStore{insertErr: errors.New("disk full")}
	svc := newTestService(rt, st, &fakeProjectRootLocator{})
	svc.dataDir = t.TempDir()

	if _, err := svc.OpenCommandTerminal(context.Background(), OpenCommandTerminalInput{Argv: []string{"pi"}, Title: "Log in to Pi"}); err == nil {
		t.Fatal("OpenCommandTerminal succeeded despite a failed insert")
	}
	if !reflect.DeepEqual(rt.destroyed, []string{"shellterm-test1"}) {
		t.Errorf("destroyed = %#v, want rollback of the created runtime", rt.destroyed)
	}
	if len(st.records) != 0 {
		t.Errorf("records = %#v, want no persisted terminal", st.records)
	}
	entries, err := os.ReadDir(filepath.Join(svc.dataDir, authWorkspaceDirectoryName))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Errorf("auth workspace root contains rollback leftovers: %v", entries)
	}
}

func TestOpenCommandTerminalKeepsWorkspaceWhenPersistRollbackRuntimeSurvives(t *testing.T) {
	rt := newFakeShellRuntime()
	rt.destroyErr = errors.New("runtime refused to stop")
	st := &fakeShellTerminalStore{insertErr: errors.New("disk full")}
	svc := newTestService(rt, st, &fakeProjectRootLocator{})
	svc.dataDir = t.TempDir()

	if _, err := svc.OpenCommandTerminal(context.Background(), OpenCommandTerminalInput{Argv: []string{"pi"}, Title: "Log in to Pi"}); err == nil {
		t.Fatal("OpenCommandTerminal succeeded despite a failed insert")
	}
	workspace := filepath.Join(svc.dataDir, authWorkspaceDirectoryName, "shellterm-test1")
	if _, err := os.Stat(workspace); err != nil {
		t.Fatalf("live rollback runtime's workspace was removed: %v", err)
	}
}

func TestOpenCommandTerminalRejectsInvalidInput(t *testing.T) {
	cases := []OpenCommandTerminalInput{
		{Title: "Log in to Pi"},
		{Argv: []string{"pi"}},
		{Argv: []string{"pi"}, Title: "   "},
		{Argv: []string{"pi"}, Title: string(make([]rune, maxShellTerminalTitleLen+1))},
		{Argv: []string{"pi"}, Title: "Log in to Pi", InitialInput: "/login"},
	}
	for _, in := range cases {
		t.Run(in.Title, func(t *testing.T) {
			rt := newFakeShellRuntime()
			svc := newTestService(rt, &fakeShellTerminalStore{}, &fakeProjectRootLocator{})
			if _, err := svc.OpenCommandTerminal(context.Background(), in); err == nil {
				t.Fatal("OpenCommandTerminal succeeded with invalid input")
			}
			if len(rt.created) != 0 {
				t.Errorf("created = %#v, want no runtime", rt.created)
			}
		})
	}
}

func TestOpenCommandTerminalUsesTrustedProcessConfiguration(t *testing.T) {
	rt := newFakeShellRuntime()
	st := &fakeShellTerminalStore{}
	svc := newTestService(rt, st, &fakeProjectRootLocator{})

	term, err := svc.OpenCommandTerminal(context.Background(), OpenCommandTerminalInput{
		Argv:       []string{"/Applications/Tallpine.app/Contents/MacOS/tallpine", "codex-login"},
		Env:        map[string]string{"CODEX_HOME": "/data/codex-accounts/work/home"},
		WorkingDir: "/data/codex-accounts/work/home",
		Title:      "Codex login - Work",
	})
	if err != nil {
		t.Fatalf("OpenCommandTerminal: %v", err)
	}

	if len(rt.created) != 1 {
		t.Fatalf("runtime creates = %d, want 1", len(rt.created))
	}
	created := rt.created[0]
	if got, want := created.Argv, []string{"/Applications/Tallpine.app/Contents/MacOS/tallpine", "codex-login"}; !slices.Equal(got, want) {
		t.Errorf("argv = %q, want %q", got, want)
	}
	if got := created.Env["CODEX_HOME"]; got != "/data/codex-accounts/work/home" {
		t.Errorf("CODEX_HOME = %q, want the selected account home", got)
	}
	if created.WorkspacePath != "/data/codex-accounts/work/home" {
		t.Errorf("workspace path = %q, want the selected account home", created.WorkspacePath)
	}
	if !created.ExitOnCommandCompletion {
		t.Error("backend-owned command terminal must exit when its command completes")
	}
	if term.Title != "Codex login - Work" || term.WorkingDir != "/data/codex-accounts/work/home" {
		t.Errorf("terminal = %+v, want trusted title and working directory", term)
	}
	if len(st.records) != 1 || st.records[0].Title != "Codex login - Work" {
		t.Fatalf("persisted records = %+v, want trusted terminal record", st.records)
	}
}

func TestOpenCommandTerminalDestroysRuntimeWhenPersistenceFails(t *testing.T) {
	rt := newFakeShellRuntime()
	st := &fakeShellTerminalStore{insertErr: errors.New("database unavailable")}
	svc := newTestService(rt, st, &fakeProjectRootLocator{})

	_, err := svc.OpenCommandTerminal(context.Background(), OpenCommandTerminalInput{
		Argv:       []string{"/tallpine", "codex-login"},
		WorkingDir: "/data/codex-accounts/work/home",
		Title:      "Codex login - Work",
	})
	if err == nil {
		t.Fatal("OpenCommandTerminal error = nil, want persistence failure")
	}
	if len(rt.destroyed) != 1 || rt.destroyed[0] != "shellterm-test1" {
		t.Fatalf("destroyed = %v, want the unpersisted runtime", rt.destroyed)
	}
}

func TestCommandTerminalLifetimeAcrossRestarts(t *testing.T) {
	rt := newFakeShellRuntime()
	st := &fakeShellTerminalStore{}
	svc := newTestService(rt, st, &fakeProjectRootLocator{})
	svc.dataDir = t.TempDir()
	term, err := svc.OpenCommandTerminal(context.Background(), OpenCommandTerminalInput{Argv: []string{"auth"}, Title: "Login"})
	if err != nil {
		t.Fatal(err)
	}
	if n, err := svc.ReapShellTerminalsFromPreviousAppRuns(context.Background()); err != nil || n != 0 {
		t.Fatalf("same run reap = %d, %v", n, err)
	}
	svc.appRunID = "next-launch"
	if n, err := svc.ReapShellTerminalsFromPreviousAppRuns(context.Background()); err != nil || n != 1 {
		t.Fatalf("new run reap = %d, %v", n, err)
	}
	if rt.aliveByHandle[term.HandleID] {
		t.Fatal("abandoned command still running")
	}
	if _, err := os.Stat(term.WorkingDir); !os.IsNotExist(err) {
		t.Fatalf("auth workspace not cleaned: %v", err)
	}
}

func TestOpenCommandTerminalSkipsInitialInputWhenReadyStateAlreadyShowsAction(t *testing.T) {
	rt := newFakeShellRuntime()
	rt.output = "Select authentication method: / for commands"
	svc := newTestService(rt, &fakeShellTerminalStore{}, &fakeProjectRootLocator{})
	svc.dataDir = t.TempDir()

	if _, err := svc.OpenCommandTerminal(context.Background(), OpenCommandTerminalInput{
		Argv:         []string{"kimchi"},
		Title:        "Log in to Kimchi",
		InitialInput: "/login",
		InitialInputReadyStates: []InitialInputReadyState{
			{Text: "Select authentication method:", SkipInput: true},
			{Text: "/ for commands"},
		},
	}); err != nil {
		t.Fatal(err)
	}

	select {
	case got := <-rt.sentCh:
		t.Fatalf("initial input sent while authentication picker is already open: %#v", got)
	case <-time.After(2 * initialInputPollInterval):
	}
}

func TestOpenCommandTerminalRenderedSkipStateOverridesStaleRawMarker(t *testing.T) {
	rt := newFakeShellRuntime()
	rt.output = "/ for commands"
	rt.styledOutput = "Select authentication method:"
	svc := newTestService(rt, &fakeShellTerminalStore{}, &fakeProjectRootLocator{})
	svc.dataDir = t.TempDir()

	if _, err := svc.OpenCommandTerminal(context.Background(), OpenCommandTerminalInput{
		Argv:         []string{"kimchi"},
		Title:        "Log in to Kimchi",
		InitialInput: "/login",
		InitialInputReadyStates: []InitialInputReadyState{
			{Text: "Select authentication method:", SkipInput: true},
			{Text: "/ for commands"},
		},
	}); err != nil {
		t.Fatal(err)
	}

	select {
	case got := <-rt.sentCh:
		t.Fatalf("initial input sent while rendered authentication picker is open: %#v", got)
	case <-time.After(2 * initialInputPollInterval):
	}
}
