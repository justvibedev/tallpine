package review

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
)

func TestLauncherRestoreTerminalStartsIdlePane(t *testing.T) {
	reviewer := &fakeReviewer{}
	rt := &fakeRuntime{}
	dataDir := t.TempDir()
	l := NewLauncher(fakeReviewerResolver{reviewer: reviewer, ok: true}, rt, dataDir)
	spec := launchSpec()
	spec.PreviousRuns = []domain.ReviewRun{{
		ID:             "run-1",
		PRURL:          "https://github.com/o/r/pull/1",
		TargetSHA:      "sha1",
		Status:         domain.ReviewRunComplete,
		Verdict:        domain.VerdictChangesRequested,
		Body:           "Fix the restore path.",
		GithubReviewID: "484",
	}}

	launch, err := l.RestoreTerminal(context.Background(), spec)
	if err != nil {
		t.Fatalf("RestoreTerminal: %v", err)
	}
	if launch.HandleID != "review-mer-1" || rt.createCfg.SessionID != "review-mer-1" {
		t.Fatalf("handle=%q runtime session=%q, want review-mer-1", launch.HandleID, rt.createCfg.SessionID)
	}
	if rt.destroyed != "review-mer-1" || !rt.destroyBefore {
		t.Fatalf("stale pane replacement destroyed=%q before=%v", rt.destroyed, rt.destroyBefore)
	}
	for _, want := range []string{
		"Previous review runs",
		"https://github.com/o/r/pull/1",
		"verdict: changes_requested",
		"GitHub review: 484",
		"Fix the restore path.",
		"Wait for Tallpine to send the next review task",
	} {
		if !strings.Contains(reviewer.gotInv.Prompt, want) {
			t.Fatalf("restore prompt missing %q: %q", want, reviewer.gotInv.Prompt)
		}
	}
	if reviewer.gotInv.RunID != "" || reviewer.gotInv.PRURL != "" || reviewer.gotInv.TargetSHA != "" {
		t.Fatalf("restore invocation should not start review work: %+v", reviewer.gotInv)
	}
	if reviewer.gotInv.DataDir != dataDir {
		t.Fatalf("restore invocation data dir = %q, want %q", reviewer.gotInv.DataDir, dataDir)
	}
}

func TestLauncherRestoreTerminalUsesReviewerRestoreCommandWhenAvailable(t *testing.T) {
	tallpineExe := fakeDaemonExe(t)
	tallpineDir := filepath.Dir(tallpineExe)
	reviewer := &fakeRestoringReviewer{
		restoreOK: true,
		restoreSpec: ports.ReviewCommandSpec{
			Argv:           []string{"agent", "resume", "native-reviewer-1"},
			Env:            map[string]string{"PATH": "/restore/bin"},
			NativeResumed:  true,
			InitialMessage: "restored task",
		},
	}
	rt := &fakeRuntime{}
	dataDir := t.TempDir()
	runFile := filepath.Join(t.TempDir(), "running.json")
	l := NewLauncher(
		fakeReviewerResolver{reviewer: reviewer, ok: true},
		rt,
		dataDir,
		WithRunFilePath(runFile),
		WithExecutable(func() (string, error) { return tallpineExe, nil }),
	)
	spec := launchSpec()
	spec.AgentSessionID = "native-reviewer-1"

	launch, err := l.RestoreTerminal(context.Background(), spec)
	if err != nil {
		t.Fatalf("RestoreTerminal: %v", err)
	}
	if launch.HandleID != "review-mer-1" {
		t.Fatalf("handle = %q, want review-mer-1", launch.HandleID)
	}
	if !launch.NativeResumed {
		t.Fatal("native reviewer restore was not reported")
	}
	if !reviewer.restored {
		t.Fatal("restore command was not used")
	}
	if reviewer.gotRestore.AgentSessionID != "native-reviewer-1" {
		t.Fatalf("restore invocation agent session id = %q", reviewer.gotRestore.AgentSessionID)
	}
	if reviewer.gotRestore.DataDir != dataDir {
		t.Fatalf("restore invocation data dir = %q, want %q", reviewer.gotRestore.DataDir, dataDir)
	}
	if strings.Join(rt.createCfg.Argv, " ") != "agent resume native-reviewer-1" {
		t.Fatalf("runtime argv = %#v", rt.createCfg.Argv)
	}
	parts := strings.Split(rt.createCfg.Env["PATH"], string(os.PathListSeparator))
	if len(parts) < 2 || parts[0] != tallpineDir || parts[1] != "/restore/bin" {
		t.Fatalf("restore PATH = %q, want Tallpine dir before restore command PATH", rt.createCfg.Env["PATH"])
	}
	if rt.createCfg.Env[EnvRunFile] != runFile {
		t.Fatalf("restore %s = %q, want %q", EnvRunFile, rt.createCfg.Env[EnvRunFile], runFile)
	}
	if rt.sentMsg != "restored task" {
		t.Fatalf("initial message = %q, want restored task", rt.sentMsg)
	}
}

func TestLauncherRestoreTerminalFallsBackToFreshCommand(t *testing.T) {
	reviewer := &fakeRestoringReviewer{}
	rt := &fakeRuntime{}
	l := newTestLauncher(t, reviewer, rt)

	launch, err := l.RestoreTerminal(context.Background(), launchSpec())
	if err != nil {
		t.Fatalf("RestoreTerminal: %v", err)
	}
	if !reviewer.restored {
		t.Fatal("expected restore command to be requested")
	}
	if got := rt.createCfg.Argv; len(got) != 2 || got[0] != "greptile" || got[1] != "review" {
		t.Fatalf("fallback argv = %#v", got)
	}
	if launch.NativeResumed {
		t.Fatal("fresh-command fallback reported a native resume")
	}
}

func TestLauncherSpawnResumesRecordedNativeConversationWithNewTask(t *testing.T) {
	reviewer := &fakeRestoringReviewer{
		restoreOK: true,
		restoreSpec: ports.ReviewCommandSpec{
			Argv:           []string{"agent", "resume", "native-reviewer-1", "--", "new task"},
			AgentSessionID: "native-reviewer-1",
			NativeResumed:  true,
		},
	}
	rt := &fakeRuntime{}
	l := newTestLauncher(t, reviewer, rt)
	spec := launchSpec()
	spec.AgentSessionID = "native-reviewer-1"

	launch, err := l.Spawn(context.Background(), spec)
	if err != nil {
		t.Fatalf("Spawn: %v", err)
	}
	if !reviewer.restored || !launch.NativeResumed {
		t.Fatalf("recorded conversation was not resumed: reviewer=%+v launch=%+v", reviewer, launch)
	}
	if reviewer.gotRestore.RunID != spec.RunID || !strings.HasPrefix(reviewer.gotRestore.Prompt, reviewerTaskMessagePrefix) {
		t.Fatalf("restore invocation lost new review task: %+v", reviewer.gotRestore)
	}
	if got := strings.Join(rt.createCfg.Argv, " "); got != "agent resume native-reviewer-1 -- new task" {
		t.Fatalf("runtime argv = %q", got)
	}
}

func TestLauncherSpawnWithoutNativeConversationUsesFreshCommand(t *testing.T) {
	reviewer := &fakeRestoringReviewer{restoreOK: true}
	rt := &fakeRuntime{}
	l := newTestLauncher(t, reviewer, rt)

	launch, err := l.Spawn(context.Background(), launchSpec())
	if err != nil {
		t.Fatalf("Spawn: %v", err)
	}
	if reviewer.restored {
		t.Fatal("first launch attempted a native restore")
	}
	if launch.NativeResumed {
		t.Fatal("first launch reported a native resume")
	}
	if got := rt.createCfg.Argv; len(got) != 2 || got[0] != "greptile" || got[1] != "review" {
		t.Fatalf("fresh argv = %#v", got)
	}
}

func TestLauncherSpawnPropagatesRestoreErrorWithoutFreshFallback(t *testing.T) {
	reviewer := &fakeRestoringReviewer{restoreErr: errors.New("Session ID is already in use")}
	rt := &fakeRuntime{}
	l := newTestLauncher(t, reviewer, rt)
	spec := launchSpec()
	spec.AgentSessionID = "native-reviewer-1"

	_, err := l.Spawn(context.Background(), spec)
	if err == nil || !strings.Contains(err.Error(), "already in use") {
		t.Fatalf("Spawn error = %v, want live-duplicate error", err)
	}
	if rt.created {
		t.Fatal("restore error was masked by a fresh reviewer launch")
	}
}
