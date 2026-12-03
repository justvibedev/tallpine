package review

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	codexreview "tallpine.eu/tallpine/backend/internal/adapters/reviewer/codex"
	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
	sessionmanager "tallpine.eu/tallpine/backend/internal/session_manager"
)

func launchSpec() LaunchSpec {
	return LaunchSpec{
		RunID: "run-1", BatchID: "batch-1", ReviewSessionID: "review-1", WorkerID: "mer-1", ProjectID: "mer", Harness: domain.ReviewerClaudeCode,
		WorkspacePath: "/ws/mer-1", PRURL: "https://github.com/o/r/pull/1", TargetSHA: "sha1",
	}
}

func newTestLauncher(t *testing.T, reviewer ports.Reviewer, rt reviewerRuntime) Launcher {
	t.Helper()
	return NewLauncher(fakeReviewerResolver{reviewer: reviewer, ok: true}, rt, t.TempDir())
}

func TestLauncherSpawnReturnsStableHandle(t *testing.T) {
	reviewer := &fakeReviewer{}
	rt := &fakeRuntime{}
	dataDir := t.TempDir()
	l := NewLauncher(fakeReviewerResolver{reviewer: reviewer, ok: true}, rt, dataDir)

	launch, err := l.Spawn(context.Background(), launchSpec())
	if err != nil {
		t.Fatalf("Spawn: %v", err)
	}
	if launch.HandleID != "review-mer-1" {
		t.Fatalf("handle = %q, want review-mer-1", launch.HandleID)
	}
	if rt.createCfg.WorkspacePath != "/ws/mer-1" || len(rt.createCfg.Argv) == 0 || rt.createCfg.Argv[0] != "greptile" {
		t.Fatalf("create cfg = %+v", rt.createCfg)
	}
	if _, ok := rt.createCfg.Env[sessionmanager.EnvSessionID]; ok {
		t.Fatalf("reviewer env must not set worker %s: %v", sessionmanager.EnvSessionID, rt.createCfg.Env)
	}
	if rt.createCfg.Env["TALLPINE_REVIEW_SESSION_ID"] != "review-1" {
		t.Fatalf("reviewer TALLPINE_REVIEW_SESSION_ID = %q, want review-1", rt.createCfg.Env["TALLPINE_REVIEW_SESSION_ID"])
	}
	if rt.createCfg.Env["TALLPINE_REVIEW_WORKER_SESSION_ID"] != "mer-1" {
		t.Fatalf("reviewer TALLPINE_REVIEW_WORKER_SESSION_ID = %q, want mer-1", rt.createCfg.Env["TALLPINE_REVIEW_WORKER_SESSION_ID"])
	}
	if rt.createCfg.Env[sessionmanager.EnvProjectID] != "mer" {
		t.Fatalf("reviewer %s = %q, want mer", sessionmanager.EnvProjectID, rt.createCfg.Env[sessionmanager.EnvProjectID])
	}
	if rt.createCfg.Env[sessionmanager.EnvDataDir] != dataDir {
		t.Fatalf("reviewer %s = %q, want %q", sessionmanager.EnvDataDir, rt.createCfg.Env[sessionmanager.EnvDataDir], dataDir)
	}
	if reviewer.gotInv.RunID != "run-1" || reviewer.gotInv.TargetSHA != "sha1" || reviewer.gotInv.ReviewerID != "review-mer-1" || reviewer.gotInv.DataDir != dataDir {
		t.Fatalf("invocation = %+v", reviewer.gotInv)
	}
	if !strings.HasPrefix(reviewer.gotInv.Prompt, reviewerTaskMessagePrefix) || reviewer.gotInv.SystemPrompt != "" || reviewer.gotInv.SystemPromptFile == "" || reviewer.gotInv.TaskPromptFile == "" {
		t.Fatalf("hidden prompt invocation = %+v", reviewer.gotInv)
	}
	promptRoot := filepath.Join(dataDir, "prompts", "mer-1", "reviewer")
	taskPath := filepath.Join(promptRoot, "requests", "batch-1", "run-1", "task.md")
	if reviewer.gotInv.TaskPromptFile != taskPath || reviewer.gotInv.TaskPromptRoot != promptRoot {
		t.Fatalf("task prompt file = %q", reviewer.gotInv.TaskPromptFile)
	}
	task, err := os.ReadFile(taskPath)
	if err != nil {
		t.Fatalf("read task prompt: %v", err)
	}
	if !strings.Contains(string(task), "https://github.com/o/r/pull/1") || strings.Contains(reviewer.gotInv.Prompt, "https://github.com/o/r/pull/1") {
		t.Fatalf("task file = %q, visible prompt = %q", task, reviewer.gotInv.Prompt)
	}
	system, err := os.ReadFile(reviewer.gotInv.SystemPromptFile)
	if err != nil {
		t.Fatalf("read system prompt: %v", err)
	}
	if !strings.Contains(string(system), "Code reviewer role") || !strings.Contains(string(system), "exact file path in that request") || strings.Contains(string(system), filepath.ToSlash(taskPath)) {
		t.Fatalf("system prompt = %q", system)
	}
}

func TestLauncherUsesReviewerNeutralWorkingDirectory(t *testing.T) {
	reviewer := &fakeReviewer{workingDirectory: "/tallpine/reviewer-runtime/review-mer-1/workspace"}
	rt := &fakeRuntime{}
	l := newTestLauncher(t, reviewer, rt)

	if _, err := l.Spawn(context.Background(), launchSpec()); err != nil {
		t.Fatal(err)
	}
	if rt.createCfg.WorkspacePath != reviewer.workingDirectory {
		t.Fatalf("runtime working directory = %q, want %q", rt.createCfg.WorkspacePath, reviewer.workingDirectory)
	}
}

// Spawn must replace any stale pane on the stable per-worker handle before
// creating the new one — otherwise a reviewer-harness switch either collides
// with the old pane's tmux session name or leaves it serving under the old
// harness's sandbox/permissions/env (which are applied only at Create).
func TestLauncherSpawnReplacesStalePane(t *testing.T) {
	reviewer := &fakeReviewer{}
	rt := &fakeRuntime{}
	l := newTestLauncher(t, reviewer, rt)

	if _, err := l.Spawn(context.Background(), launchSpec()); err != nil {
		t.Fatalf("Spawn: %v", err)
	}
	if rt.destroyed != "review-mer-1" {
		t.Fatalf("stale pane not destroyed: destroyed=%q, want review-mer-1", rt.destroyed)
	}
	if !rt.destroyBefore {
		t.Fatal("stale pane must be destroyed before the fresh pane is created")
	}
}

// The runtime may have hosted the previous pane under a backend-qualified
// handle (the macOS/Linux PTY host prefixes its handles) that the bare
// per-worker name does not route to. Destroying only the bare name left that
// pane registered, so Create could not reuse its name and silently fell back
// to another backend while the old host lingered.
func TestLauncherSpawnReplacesPreviousRuntimeHandle(t *testing.T) {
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
			rt := &fakeRuntime{}
			l := newTestLauncher(t, &fakeReviewer{}, rt)
			spec := launchSpec()
			spec.PreviousHandleID = "ptyhost-v1:review-mer-1"

			if _, err := tc.launch(l, spec); err != nil {
				t.Fatal(err)
			}
			if !slices.Contains(rt.destroyedBefore, "ptyhost-v1:review-mer-1") || !slices.Contains(rt.destroyedBefore, "review-mer-1") {
				t.Fatalf("destroyed before create = %#v, want the previous handle and the bare reviewer name", rt.destroyedBefore)
			}
		})
	}
}

func TestLauncherSpawnLeavesPreviousChatHandleToEngine(t *testing.T) {
	rt := &fakeRuntime{}
	l := newTestLauncher(t, &fakeReviewer{}, rt)
	spec := launchSpec()
	spec.PreviousHandleID = reviewerChatHandlePrefix + "review-1"

	if _, err := l.Spawn(context.Background(), spec); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(rt.destroyedAll, []string{"review-mer-1"}) {
		t.Fatalf("destroyed = %#v, want only the bare reviewer pane", rt.destroyedAll)
	}
}

func TestLauncherSpawnRunsReviewerPreLaunch(t *testing.T) {
	reviewer := &fakePreLaunchReviewer{}
	rt := &fakeRuntime{}
	l := newTestLauncher(t, reviewer, rt)

	if _, err := l.Spawn(context.Background(), launchSpec()); err != nil {
		t.Fatalf("Spawn: %v", err)
	}
	if !reviewer.prelaunched {
		t.Fatal("expected reviewer pre-launch to run")
	}
	if reviewer.gotPre.ReviewerID != "review-mer-1" || reviewer.gotPre.WorkspacePath != "/ws/mer-1" || reviewer.gotPre.DataDir == "" {
		t.Fatalf("prelaunch invocation = %+v", reviewer.gotPre)
	}
	if rt.createCfg.WorkspacePath == "" {
		t.Fatal("runtime should still be created after pre-launch")
	}
}

func TestLauncherNotifySendsMessageToHandle(t *testing.T) {
	reviewer := &fakeReviewer{}
	rt := &fakeRuntime{}
	l := newTestLauncher(t, reviewer, rt)

	if err := l.Notify(context.Background(), "review-mer-1", launchSpec()); err != nil {
		t.Fatalf("Notify: %v", err)
	}
	if rt.sentTo != "review-mer-1" || !strings.HasPrefix(rt.sentMsg, reviewerTaskMessagePrefix) {
		t.Fatalf("sent to %q msg %q", rt.sentTo, rt.sentMsg)
	}
	if strings.Contains(reviewer.gotInv.Prompt, reviewer.gotInv.PRURL) || reviewer.gotInv.SystemPromptFile == "" || reviewer.gotInv.TaskPromptFile == "" {
		t.Fatalf("visible invocation = %+v", reviewer.gotInv)
	}
}

func TestLauncherNotifyHonorsCancelledContextBeforePromptWrites(t *testing.T) {
	dataDir := t.TempDir()
	l := NewLauncher(fakeReviewerResolver{reviewer: &fakeReviewer{}, ok: true}, &fakeRuntime{}, dataDir)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	err := l.Notify(ctx, "review-mer-1", launchSpec())
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Notify error = %v, want context cancellation", err)
	}
	if _, statErr := os.Stat(filepath.Join(dataDir, "prompts")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("prompt directory created after cancellation: %v", statErr)
	}
}

func TestLauncherNotifyKeepsEarlierTaskReferenceImmutable(t *testing.T) {
	reviewer := &fakeReviewer{}
	rt := &fakeRuntime{}
	dataDir := t.TempDir()
	l := NewLauncher(fakeReviewerResolver{reviewer: reviewer, ok: true}, rt, dataDir)

	first := launchSpec()
	if err := l.Notify(context.Background(), "review-mer-1", first); err != nil {
		t.Fatalf("first Notify: %v", err)
	}
	second := launchSpec()
	second.BatchID = "batch-2"
	second.RunID = "run-2"
	second.PRURL = "https://github.com/o/r/pull/2"
	second.TargetSHA = "sha2"
	if err := l.Notify(context.Background(), "review-mer-1", second); err != nil {
		t.Fatalf("second Notify: %v", err)
	}

	promptRoot := filepath.Join(dataDir, "prompts", "mer-1", "reviewer")
	firstPath := filepath.Join(promptRoot, "requests", "batch-1", "run-1", "task.md")
	secondPath := filepath.Join(promptRoot, "requests", "batch-2", "run-2", "task.md")
	if len(rt.sentMsgs) != 2 || !strings.Contains(rt.sentMsgs[0], filepath.ToSlash(firstPath)) || !strings.Contains(rt.sentMsgs[1], filepath.ToSlash(secondPath)) {
		t.Fatalf("review messages = %#v", rt.sentMsgs)
	}
	firstTask, err := os.ReadFile(firstPath)
	if err != nil {
		t.Fatalf("read first task: %v", err)
	}
	secondTask, err := os.ReadFile(secondPath)
	if err != nil {
		t.Fatalf("read second task: %v", err)
	}
	if !strings.Contains(string(firstTask), first.PRURL) || strings.Contains(string(firstTask), second.PRURL) {
		t.Fatalf("first task changed after second notification: %q", firstTask)
	}
	if !strings.Contains(string(secondTask), second.PRURL) || strings.Contains(string(secondTask), first.PRURL) {
		t.Fatalf("second task = %q", secondTask)
	}
}

func TestLauncherAlive(t *testing.T) {
	rt := &fakeRuntime{alive: true, supervisedRecord: true}
	l := NewLauncher(fakeReviewerResolver{ok: true}, rt, t.TempDir())
	if ok, _ := l.Alive(context.Background(), "review-mer-1", ""); !ok {
		t.Fatal("want alive true")
	}
	if ok, _ := l.Alive(context.Background(), "review-mer-1", "launch-1"); !ok {
		t.Fatal("want supervised reviewer alive")
	}
	if rt.exactRef.SessionID != "review-mer-1" || rt.exactRef.LaunchID != "launch-1" {
		t.Fatalf("exact process ref = %+v", rt.exactRef)
	}
	if ok, _ := l.Alive(context.Background(), "", ""); ok {
		t.Fatal("empty handle should not be alive")
	}
}

func TestLauncherAliveFallsBackForLegacyReviewerLaunch(t *testing.T) {
	rt := &fakeRuntime{alive: true, unsupervisedAlive: true}
	l := NewLauncher(fakeReviewerResolver{ok: true}, rt, t.TempDir())
	if alive, err := l.Alive(context.Background(), "review-mer-1", "launch-1"); err != nil || !alive {
		t.Fatalf("Alive() = (%v, %v), want legacy child alive", alive, err)
	}
	if rt.exactRef.LaunchID != "" {
		t.Fatalf("exact supervised probe used for legacy launch: %+v", rt.exactRef)
	}
}

func TestLauncherAliveDoesNotTreatReviewerExitSinkAsAlive(t *testing.T) {
	rt := &fakeRuntime{alive: true, supervisedRecord: false, unsupervisedAlive: false}
	l := NewLauncher(fakeReviewerResolver{ok: true}, rt, t.TempDir())
	if alive, err := l.Alive(context.Background(), "review-mer-1", "launch-1"); err != nil || alive {
		t.Fatalf("Alive() = (%v, %v), want exited reviewer", alive, err)
	}
}

func TestLauncherSupervisesReviewerLaunch(t *testing.T) {
	rt := &fakeRuntime{}
	l := NewLauncher(
		fakeReviewerResolver{reviewer: &fakeReviewer{}, ok: true},
		rt,
		t.TempDir(),
		WithExecutable(func() (string, error) { return "/usr/local/bin/tallpine", nil }),
	)
	spec := launchSpec()
	spec.LaunchID = "launch-1"
	if _, err := l.Spawn(context.Background(), spec); err != nil {
		t.Fatalf("Spawn: %v", err)
	}
	want := "/usr/local/bin/tallpine agent-process supervise --session review-mer-1 --activity-review review-1 --launch launch-1 -- greptile review"
	if got := strings.Join(rt.createCfg.Argv, " "); got != want {
		t.Fatalf("runtime argv = %q, want %q", got, want)
	}
	if rt.createCfg.Env[sessionmanager.EnvSupervisedProcess] != "1" || rt.createCfg.Env[sessionmanager.EnvRuntimeLaunchID] != "launch-1" {
		t.Fatalf("supervisor env = %#v", rt.createCfg.Env)
	}
}

func TestLauncherSpawnUsesReviewerWorkingDirectoryAndInitialMessage(t *testing.T) {
	reviewer := &fakeReviewerWithLaunchSpec{spec: ports.ReviewCommandSpec{
		Argv: []string{"kiro-cli", "chat"}, WorkingDirectory: "/tallpine/reviewer", InitialMessage: "task ref",
	}}
	rt := &fakeRuntime{}
	l := newTestLauncher(t, reviewer, rt)
	if _, err := l.Spawn(context.Background(), launchSpec()); err != nil {
		t.Fatalf("Spawn: %v", err)
	}
	if rt.createCfg.WorkspacePath != "/tallpine/reviewer" || rt.sentMsg != "task ref" {
		t.Fatalf("create = %+v, sent = %q", rt.createCfg, rt.sentMsg)
	}
}

func TestLauncherSpawnCanDeferReviewerInitialMessage(t *testing.T) {
	reviewer := &fakeReviewerWithLaunchSpec{spec: ports.ReviewCommandSpec{
		Argv: []string{"kiro-cli", "chat"}, InitialMessage: "task ref",
	}}
	rt := &fakeRuntime{}
	l := newTestLauncher(t, reviewer, rt)
	spec := launchSpec()
	spec.DeferInitialMessage = true
	if _, err := l.Spawn(context.Background(), spec); err != nil {
		t.Fatalf("Spawn: %v", err)
	}
	if rt.sentMsg != "" {
		t.Fatalf("deferred launch sent %q, want no initial message", rt.sentMsg)
	}
}

func TestLauncherWaitsForReviewerPromptMarkerBeforeInitialMessage(t *testing.T) {
	reviewer := &fakeReviewerWithLaunchSpec{
		spec: ports.ReviewCommandSpec{Argv: []string{"agent"}, InitialMessage: "task ref"},
		hints: ports.PromptReadinessHints{
			Patterns: []string{"READY>"}, PollInterval: time.Millisecond, Timeout: time.Second, Lines: 20,
		},
	}
	rt := &fakeRuntime{output: "banner\nREADY>"}
	l := newTestLauncher(t, reviewer, rt)
	if _, err := l.Spawn(context.Background(), launchSpec()); err != nil {
		t.Fatalf("Spawn: %v", err)
	}
	if rt.outputReads == 0 || rt.sentMsg != "task ref" {
		t.Fatalf("output reads = %d, sent = %q", rt.outputReads, rt.sentMsg)
	}
}

func TestLauncherSpawnNoAdapter(t *testing.T) {
	l := NewLauncher(fakeReviewerResolver{ok: false}, &fakeRuntime{}, t.TempDir())
	if _, err := l.Spawn(context.Background(), launchSpec()); err == nil || !strings.Contains(err.Error(), "no reviewer adapter") {
		t.Fatalf("err = %v, want no-adapter", err)
	}
}

func TestDeferredCodexTerminalDispatchesTaskOnlyOnNotify(t *testing.T) {
	t.Setenv("TALLPINE_DATA_DIR", t.TempDir())
	t.Setenv("TALLPINE_RUN_FILE", filepath.Join(t.TempDir(), "running.json"))
	// Resolve a harmless binary; no provider process is started by fakeRuntime.
	bin := filepath.Join(t.TempDir(), "codex")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", filepath.Dir(bin)+string(os.PathListSeparator)+os.Getenv("PATH"))
	rt := &fakeRuntime{}
	l := newTestLauncher(t, codexreview.New(), rt)
	spec := launchSpec()
	spec.Harness = domain.ReviewerCodex
	spec.WorkspacePath = t.TempDir()
	spec.InterfaceMode = domain.ReviewerInterfaceTUI
	spec.DeferInitialMessage = true
	result, err := l.Spawn(context.Background(), spec)
	if err != nil {
		t.Fatal(err)
	}
	for _, arg := range rt.createCfg.Argv {
		if strings.Contains(arg, "Read and follow the Tallpine review task") {
			t.Fatal("deferred replacement received task in argv")
		}
	}
	if rt.sentMsg != "" {
		t.Fatal("deferred replacement received initial message")
	}
	if err := l.Notify(context.Background(), result.HandleID, spec); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(rt.sentMsg, "Read and follow the Tallpine review task") {
		t.Fatal("notification omitted review task")
	}
}

func TestNotifyReviewerChatCarriesItsBatch(t *testing.T) {
	chat := &recordingReviewBatch{}
	launcher := NewLauncher(fakeReviewerResolver{reviewer: &fakeReviewer{}, ok: true}, &fakeRuntime{}, t.TempDir(), WithReviewerChat(chat))
	if err := launcher.Notify(context.Background(), "review-chat:review-1", LaunchSpec{ReviewSessionID: "review-1", WorkerID: "worker-1", BatchID: "batch-1", RunID: "run-1", Harness: domain.ReviewerCodex, WorkspacePath: t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	if chat.reviewID != "review-1" || chat.batchID != "batch-1" {
		t.Fatalf("review notification: %+v", chat)
	}
}

func TestReviewPRPathsListsEveryQueuedPR(t *testing.T) {
	got := reviewPRPaths(LaunchSpec{PRURL: "https://github.com/acme/app/pull/12", ReviewQueue: []ports.ReviewTask{{PRURL: "https://github.com/acme/app/pull/12"}, {PRURL: "https://github.com/acme/other/pull/3"}, {PRURL: "junk"}}})
	if got != "acme/app/12,acme/app/12,acme/other/3" {
		t.Fatalf("reviewPRPaths = %q", got)
	}
}
