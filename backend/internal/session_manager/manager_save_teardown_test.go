package sessionmanager

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"tallpine.eu/tallpine/backend/internal/domain"
)

// TestSaveAndTeardownAll_CaptureOrderAndMarker verifies (a): for a live session
// with a workspace, SaveAndTeardownAll must call StashUncommitted BEFORE
// UpsertSessionWorktree (writing preserved_ref) BEFORE ForceDestroy.
func TestSaveAndTeardownAll_CaptureOrderAndMarker(t *testing.T) {
	t.Parallel()

	m, st, _, ws := newLifecycleManager()

	// Wire a shared ordered call log so we can assert cross-fake ordering:
	// both fakeStore and fakeWorkspace append to the same slice.
	var sharedLog []string
	st.sharedLog = &sharedLog
	ws.sharedLog = &sharedLog

	// A live session with a workspace path and runtime handle.
	ws.stashRef = "refs/ao/preserved/mer-1"
	st.sessions["mer-1"] = domain.SessionRecord{
		ID:        "mer-1",
		ProjectID: "mer",
		Kind:      domain.KindWorker,
		Metadata:  domain.SessionMetadata{WorkspacePath: "/ws/mer-1", Branch: "tp/mer-1/root", RuntimeHandleID: "h1"},
		Activity:  domain.Activity{State: domain.ActivityActive},
	}

	if err := m.SaveAndTeardownAll(ctx); err != nil {
		t.Fatalf("SaveAndTeardownAll err = %v", err)
	}

	// Stash must come before ForceDestroy in the call log.
	stashIdx, forceIdx := -1, -1
	for i, c := range ws.calls {
		if c == "StashUncommitted:mer-1" {
			stashIdx = i
		}
		if c == "ForceDestroy:mer-1" {
			forceIdx = i
		}
	}
	if stashIdx == -1 {
		t.Fatal("StashUncommitted was not called")
	}
	if forceIdx == -1 {
		t.Fatal("ForceDestroy was not called")
	}
	if stashIdx >= forceIdx {
		t.Fatalf("StashUncommitted (call %d) must come before ForceDestroy (call %d)", stashIdx, forceIdx)
	}

	// UpsertSessionWorktree (DB write) must be committed BEFORE ForceDestroy.
	// Use the shared ordered log to compare positions across the store and workspace.
	upsertIdx, sharedForceIdx := -1, -1
	for i, c := range sharedLog {
		if c == "UpsertSessionWorktree:mer-1" {
			upsertIdx = i
		}
		if c == "ForceDestroy:mer-1" {
			sharedForceIdx = i
		}
	}
	if upsertIdx == -1 {
		t.Fatal("UpsertSessionWorktree was not called")
	}
	if sharedForceIdx == -1 {
		t.Fatal("ForceDestroy was not recorded in shared log")
	}
	if upsertIdx >= sharedForceIdx {
		t.Fatalf("UpsertSessionWorktree (pos %d) must come before ForceDestroy (pos %d) in shared call log %v", upsertIdx, sharedForceIdx, sharedLog)
	}

	// DB write (UpsertSessionWorktree) must have recorded the correct row.
	rows := st.worktrees["mer-1"]
	if len(rows) == 0 {
		t.Fatal("UpsertSessionWorktree was not called: no worktree row for mer-1")
	}
	if rows[0].PreservedRef != "refs/ao/preserved/mer-1" {
		t.Fatalf("preserved_ref = %q, want refs/ao/preserved/mer-1", rows[0].PreservedRef)
	}

	// The session must be marked terminated.
	if !st.sessions["mer-1"].IsTerminated {
		t.Fatal("session must be terminated after SaveAndTeardownAll")
	}
}

func TestSaveAndTeardownOne_NativeTerminationFailurePreservesWorkspace(t *testing.T) {
	t.Parallel()

	m, st, rt, ws := newLifecycleManager()
	agent := &nativeTerminatingAgent{wantID: "native-7", err: errors.New("prime stop failed")}
	m.agents = singleAgent{agent: agent}
	rec := domain.SessionRecord{
		ID: "mer-1", ProjectID: "mer", Kind: domain.KindWorker,
		Metadata: domain.SessionMetadata{
			WorkspacePath: "/ws/mer-1", Branch: "tp/mer-1/root",
			RuntimeHandleID: "h1", AgentSessionID: "native-7",
		},
		Activity: domain.Activity{State: domain.ActivityActive},
	}
	st.sessions[rec.ID] = rec

	err := m.saveAndTeardownOne(ctx, rec)
	if err == nil || !strings.Contains(err.Error(), "prime stop failed") {
		t.Fatalf("err=%v, want native termination error", err)
	}
	if rt.destroyed != 0 || st.sessions[rec.ID].IsTerminated {
		t.Fatalf("runtime=%d terminated=%v", rt.destroyed, st.sessions[rec.ID].IsTerminated)
	}
	for _, call := range ws.calls {
		if strings.HasPrefix(call, "ForceDestroy:") {
			t.Fatalf("worktree must remain after native termination failure: calls=%v", ws.calls)
		}
	}
}

func TestSaveAndTeardownOne_UnknownHarnessSkipsNativeTerminationAndTearsDown(t *testing.T) {
	t.Parallel()

	m, st, rt, ws := newLifecycleManager()
	m.agents = missingAgents{}
	rec := domain.SessionRecord{
		ID: "mer-1", ProjectID: "mer", Kind: domain.KindWorker, Harness: "retired-agent",
		Metadata: domain.SessionMetadata{
			WorkspacePath: "/ws/mer-1", Branch: "tp/mer-1/root",
			RuntimeHandleID: "h1", AgentSessionID: "native-7",
		},
		Activity: domain.Activity{State: domain.ActivityActive},
	}
	st.sessions[rec.ID] = rec

	if err := m.saveAndTeardownOne(ctx, rec); err != nil {
		t.Fatalf("saveAndTeardownOne err = %v", err)
	}
	if rt.destroyed != 1 || !st.sessions[rec.ID].IsTerminated {
		t.Fatalf("runtime=%d terminated=%v, want successful teardown", rt.destroyed, st.sessions[rec.ID].IsTerminated)
	}
	foundForceDestroy := false
	for _, call := range ws.calls {
		if call == "ForceDestroy:mer-1" {
			foundForceDestroy = true
		}
	}
	if !foundForceDestroy {
		t.Fatalf("worktree must be force-destroyed when only native adapter lookup is missing: calls=%v", ws.calls)
	}
}

func TestSaveAndTeardownOne_WorkspaceProjectNativeTerminationFailurePreservesRepos(t *testing.T) {
	t.Parallel()

	m, st, rt, ws := newLifecycleManager()
	agent := &nativeTerminatingAgent{wantID: "native-7", err: errors.New("prime stop failed")}
	m.agents = singleAgent{agent: agent}
	ws.stashRef = "refs/ao/preserved/mer-1"
	rec := seedNativeWorkspaceProject(st, "mer-1", domain.KindWorker)

	err := m.saveAndTeardownOne(ctx, rec)
	if err == nil || !strings.Contains(err.Error(), "prime stop failed") {
		t.Fatalf("err=%v, want native termination error", err)
	}
	if rt.destroyed != 0 || st.sessions[rec.ID].IsTerminated {
		t.Fatalf("runtime=%d terminated=%v", rt.destroyed, st.sessions[rec.ID].IsTerminated)
	}
	if rows := st.worktrees[rec.ID]; len(rows) != 2 {
		t.Fatalf("workspace repo inventory = %#v, want both rows retained", rows)
	}
	for _, call := range ws.calls {
		if strings.HasPrefix(call, "ForceDestroy:") {
			t.Fatalf("worktrees must remain after native termination failure: calls=%v", ws.calls)
		}
	}
}

func TestSaveAndTeardownOne_WorkspaceProjectTerminatesNativeSessionOnce(t *testing.T) {
	t.Parallel()

	m, st, _, _ := newLifecycleManager()
	agent := &nativeTerminatingAgent{wantID: "native-7"}
	m.agents = singleAgent{agent: agent}
	rec := seedNativeWorkspaceProject(st, "mer-1", domain.KindWorker)

	if err := m.saveAndTeardownOne(ctx, rec); err != nil {
		t.Fatalf("saveAndTeardownOne err = %v", err)
	}
	if agent.calls != 1 {
		t.Fatalf("native termination calls = %d, want 1", agent.calls)
	}
}

// TestSaveAndTeardownAll_ClosesScopedShellTerminalsBeforeForceDestroy covers
// the last coverage gap the second review round flagged: the shutdown
// save-and-teardown path (also reached by reconcileLive on boot, via the same
// saveAndTeardownOne) force-removes a worktree just like Kill/Cleanup, and
// must gate shut any shell terminal scoped to the session first.
func TestSaveAndTeardownAll_ClosesScopedShellTerminalsBeforeForceDestroy(t *testing.T) {
	t.Parallel()

	m, st, _, ws := newLifecycleManager()
	var sharedLog []string
	st.sharedLog = &sharedLog
	ws.sharedLog = &sharedLog
	closer := &fakeShellTerminalCloser{sharedLog: &sharedLog}
	m.SetShellTerminalCloser(closer)
	ws.stashRef = "refs/ao/preserved/mer-1"
	st.sessions["mer-1"] = domain.SessionRecord{
		ID:        "mer-1",
		ProjectID: "mer",
		Kind:      domain.KindWorker,
		Metadata:  domain.SessionMetadata{WorkspacePath: "/ws/mer-1", Branch: "tp/mer-1/root", RuntimeHandleID: "h1"},
		Activity:  domain.Activity{State: domain.ActivityActive},
	}

	if err := m.SaveAndTeardownAll(ctx); err != nil {
		t.Fatalf("SaveAndTeardownAll err = %v", err)
	}

	if len(closer.began) != 1 || closer.began[0] != "mer-1" {
		t.Fatalf("began = %v, want [mer-1]", closer.began)
	}
	if len(closer.ended) != 1 || closer.ended[0] != "mer-1" {
		t.Fatalf("ended = %v, want [mer-1]", closer.ended)
	}
	beginIdx, forceIdx, endIdx := -1, -1, -1
	for i, c := range sharedLog {
		switch c {
		case "BeginSessionTeardown:mer-1":
			beginIdx = i
		case "ForceDestroy:mer-1":
			forceIdx = i
		case "EndSessionTeardown:mer-1":
			endIdx = i
		}
	}
	if beginIdx == -1 || forceIdx == -1 || endIdx == -1 {
		t.Fatalf("call log missing expected entries: %v", sharedLog)
	}
	if beginIdx >= forceIdx || forceIdx >= endIdx {
		t.Fatalf("call order = %v, want begin, then force destroy, then end", sharedLog)
	}
}

func TestSaveAndTeardownAll_QuiescesNativeAgentBeforeCapturingWork(t *testing.T) {
	t.Parallel()

	m, st, _, ws := newLifecycleManager()
	var sharedLog []string
	ws.sharedLog = &sharedLog
	native := &nativeTerminatingAgent{wantID: "native-7", sharedLog: &sharedLog}
	m.agents = singleAgent{agent: native}
	ws.stashRef = "refs/ao/preserved/mer-1"
	lateWriteObservedAtCapture := false
	ws.stashHook = func() { lateWriteObservedAtCapture = native.calls == 1 }
	st.sessions["mer-1"] = domain.SessionRecord{
		ID: "mer-1", ProjectID: "mer", Kind: domain.KindWorker, Harness: domain.HarnessClaudeCode,
		Metadata: domain.SessionMetadata{WorkspacePath: "/ws/mer-1", Branch: "tp/mer-1", AgentSessionID: "native-7"},
	}
	if err := m.SaveAndTeardownAll(ctx); err != nil {
		t.Fatalf("SaveAndTeardownAll err = %v", err)
	}
	if native.calls != 1 || !lateWriteObservedAtCapture || len(sharedLog) < 2 || sharedLog[0] != "TerminateNativeSession" || sharedLog[1] != "StashUncommitted:mer-1" {
		t.Fatalf("native calls=%d shared log=%v; native termination must complete before capture", native.calls, sharedLog)
	}
}

func TestSaveAndTeardownAll_TeardownsReviewerTerminalWithoutTerminate(t *testing.T) {
	t.Parallel()

	m, st, _, ws := newLifecycleManager()
	var sharedLog []string
	st.sharedLog = &sharedLog
	ws.sharedLog = &sharedLog
	reviewer := &fakeReviewerTerminator{sharedLog: &sharedLog}
	m.SetReviewerTerminator(reviewer)
	ws.stashRef = "refs/ao/preserved/mer-1"
	st.sessions["mer-1"] = domain.SessionRecord{
		ID:        "mer-1",
		ProjectID: "mer",
		Kind:      domain.KindWorker,
		Metadata:  domain.SessionMetadata{WorkspacePath: "/ws/mer-1", Branch: "tp/mer-1/root", RuntimeHandleID: "h1"},
		Activity:  domain.Activity{State: domain.ActivityActive},
	}

	if err := m.SaveAndTeardownAll(ctx); err != nil {
		t.Fatalf("SaveAndTeardownAll err = %v", err)
	}
	if len(reviewer.calls) != 0 {
		t.Fatalf("reviewer terminates = %v, want none for shutdown save/teardown", reviewer.calls)
	}
	if len(reviewer.teardownCalls) != 1 || reviewer.teardownCalls[0] != "mer-1" {
		t.Fatalf("reviewer teardowns = %v, want [mer-1]", reviewer.teardownCalls)
	}
	teardownIdx, forceIdx := -1, -1
	for i, c := range sharedLog {
		switch c {
		case "TeardownReviewerTerminal:mer-1":
			teardownIdx = i
		case "ForceDestroy:mer-1":
			forceIdx = i
		}
	}
	if teardownIdx == -1 || forceIdx == -1 {
		t.Fatalf("call log missing expected entries: %v", sharedLog)
	}
	if teardownIdx >= forceIdx {
		t.Fatalf("call order = %v, want reviewer teardown before force destroy", sharedLog)
	}
}

func TestSaveAndTeardownAllDoesNotDestroyWorkspaceWhenAttachmentImportIsUnsafe(t *testing.T) {
	t.Parallel()

	dataDir := t.TempDir()
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(dataDir, "attachments")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	workspacePath := filepath.Join(t.TempDir(), "mer-1")
	attachmentPath := filepath.Join(workspacePath, filepath.FromSlash(attachmentsDir), "attachment-before-restart.png")
	if err := os.MkdirAll(filepath.Dir(attachmentPath), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(attachmentPath, []byte("must survive"), 0o600); err != nil {
		t.Fatal(err)
	}

	st := newFakeStore()
	st.projects["mer"] = domain.ProjectRecord{ID: "mer", Config: testRoleAgents()}
	rt := &fakeRuntime{}
	ws := &fakeWorkspace{path: workspacePath}
	m := New(Deps{
		Runtime: rt, Agents: fakeAgents{}, Workspace: ws, Store: st,
		Messenger: &fakeMessenger{}, Lifecycle: &fakeLCM{store: st},
		DataDir: dataDir, LookPath: func(string) (string, error) { return "/bin/true", nil },
	})
	st.sessions["mer-1"] = domain.SessionRecord{
		ID: "mer-1", ProjectID: "mer", Kind: domain.KindWorker, Harness: domain.HarnessClaudeCode,
		Metadata: domain.SessionMetadata{WorkspacePath: workspacePath, Branch: "tp/mer-1/root", RuntimeHandleID: "h1", AgentSessionID: "agent-w"},
		Activity: domain.Activity{State: domain.ActivityActive},
	}

	if err := m.SaveAndTeardownAll(ctx); err != nil {
		t.Fatalf("SaveAndTeardownAll: %v", err)
	}
	if ws.stashCalls != 0 || rt.destroyed != 0 {
		t.Fatalf("unsafe import still tore down session: stash=%d runtimeDestroy=%d", ws.stashCalls, rt.destroyed)
	}
	if got, err := os.ReadFile(attachmentPath); err != nil || string(got) != "must survive" {
		t.Fatalf("live workspace attachment = %q, %v; want preserved", got, err)
	}
	if _, err := os.Stat(filepath.Join(outside, "mer-1", "attachment-before-restart.png")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unsafe import wrote outside Tallpine data: %v", err)
	}
}

func TestSaveAndTeardownAll_SkipsScratchSessions(t *testing.T) {
	t.Parallel()

	m, st, rt, ws := newLifecycleManager()
	st.projects["scratch"] = domain.ProjectRecord{ID: "scratch", Kind: domain.ProjectKindScratch, Config: testRoleAgents()}
	st.sessions["scratch-1"] = domain.SessionRecord{
		ID:        "scratch-1",
		ProjectID: "scratch",
		Kind:      domain.KindWorker,
		Metadata:  domain.SessionMetadata{WorkspacePath: "/ws/scratch-1", RuntimeHandleID: "h1"},
		Activity:  domain.Activity{State: domain.ActivityActive},
	}

	if err := m.SaveAndTeardownAll(ctx); err != nil {
		t.Fatalf("SaveAndTeardownAll err = %v", err)
	}
	if st.sessions["scratch-1"].IsTerminated {
		t.Fatal("scratch session must stay live during graceful shutdown")
	}
	if ws.stashCalls != 0 || len(ws.calls) != 0 {
		t.Fatalf("scratch shutdown must not stash or force destroy, calls=%v stash=%d", ws.calls, ws.stashCalls)
	}
	if rt.destroyed != 0 {
		t.Fatalf("runtime Destroy calls = %d, want 0", rt.destroyed)
	}
	if rows := st.worktrees["scratch-1"]; len(rows) != 0 {
		t.Fatalf("scratch shutdown must not write restore markers, got %#v", rows)
	}
}

// TestSaveAndTeardownAll_CleanWorktreeWritesEmptyRef verifies that a clean
// worktree (StashUncommitted returns "") still writes a worktree row (with
// empty preserved_ref). The row's presence is the shutdown-saved marker.
func TestSaveAndTeardownAll_CleanWorktreeWritesEmptyRef(t *testing.T) {
	t.Parallel()

	m, st, _, ws := newLifecycleManager()
	ws.stashRef = "" // clean worktree
	st.sessions["mer-1"] = domain.SessionRecord{
		ID:        "mer-1",
		ProjectID: "mer",
		Kind:      domain.KindWorker,
		Metadata:  domain.SessionMetadata{WorkspacePath: "/ws/mer-1", Branch: "tp/mer-1/root", RuntimeHandleID: "h1"},
		Activity:  domain.Activity{State: domain.ActivityActive},
	}

	if err := m.SaveAndTeardownAll(ctx); err != nil {
		t.Fatalf("SaveAndTeardownAll err = %v", err)
	}

	rows := st.worktrees["mer-1"]
	if len(rows) == 0 {
		t.Fatal("clean worktree must still write a session_worktrees row as the shutdown-saved marker")
	}
	if rows[0].PreservedRef != "" {
		t.Fatalf("preserved_ref = %q, want empty for clean worktree", rows[0].PreservedRef)
	}
}

// TestSaveAndTeardownAll_SkipsNoWorkspacePath: sessions without a workspace
// path are skipped (spawn failed before workspace.Create).
func TestSaveAndTeardownAll_SkipsNoWorkspacePath(t *testing.T) {
	t.Parallel()

	m, st, _, ws := newLifecycleManager()
	st.sessions["mer-1"] = domain.SessionRecord{
		ID:        "mer-1",
		ProjectID: "mer",
		Kind:      domain.KindWorker,
		Metadata:  domain.SessionMetadata{}, // no workspace path
		Activity:  domain.Activity{State: domain.ActivityActive},
	}

	if err := m.SaveAndTeardownAll(ctx); err != nil {
		t.Fatalf("SaveAndTeardownAll err = %v", err)
	}

	if len(ws.calls) != 0 {
		t.Fatalf("no workspace calls expected for sessions with no workspace path, got %v", ws.calls)
	}
	if len(st.worktrees["mer-1"]) != 0 {
		t.Fatal("no worktree row should be written for sessions with no workspace path")
	}
}

// TestSaveAndTeardownAll_SkipsAlreadyTerminated: already-terminated sessions
// are skipped.
func TestSaveAndTeardownAll_SkipsAlreadyTerminated(t *testing.T) {
	t.Parallel()

	m, st, _, ws := newLifecycleManager()
	st.sessions["mer-1"] = domain.SessionRecord{
		ID:           "mer-1",
		ProjectID:    "mer",
		Kind:         domain.KindWorker,
		IsTerminated: true,
		Metadata:     domain.SessionMetadata{WorkspacePath: "/ws/mer-1", Branch: "tp/mer-1/root"},
		Activity:     domain.Activity{State: domain.ActivityExited},
	}

	if err := m.SaveAndTeardownAll(ctx); err != nil {
		t.Fatalf("SaveAndTeardownAll err = %v", err)
	}
	if len(ws.calls) != 0 {
		t.Fatalf("already-terminated sessions must be skipped, got calls %v", ws.calls)
	}
}

// TestSaveAndTeardownAll_NoKindFilter: both worker and orchestrator sessions
// are saved (no kind filter).
func TestSaveAndTeardownAll_NoKindFilter(t *testing.T) {
	t.Parallel()

	m, st, _, _ := newLifecycleManager()
	st.sessions["mer-1"] = domain.SessionRecord{
		ID: "mer-1", ProjectID: "mer", Kind: domain.KindWorker,
		Metadata: domain.SessionMetadata{WorkspacePath: "/ws/mer-1", Branch: "tp/mer-1/root", RuntimeHandleID: "h1"},
		Activity: domain.Activity{State: domain.ActivityActive},
	}
	st.sessions["mer-2"] = domain.SessionRecord{
		ID: "mer-2", ProjectID: "mer", Kind: domain.KindOrchestrator,
		Metadata: domain.SessionMetadata{WorkspacePath: "/ws/mer-2", Branch: "tp/mer-orchestrator", RuntimeHandleID: "h2"},
		Activity: domain.Activity{State: domain.ActivityActive},
	}

	if err := m.SaveAndTeardownAll(ctx); err != nil {
		t.Fatalf("SaveAndTeardownAll err = %v", err)
	}

	if len(st.worktrees["mer-1"]) == 0 {
		t.Error("worker session mer-1 must be saved")
	}
	if len(st.worktrees["mer-2"]) == 0 {
		t.Error("orchestrator session mer-2 must be saved")
	}
	if !st.sessions["mer-1"].IsTerminated {
		t.Error("worker session mer-1 must be terminated")
	}
	if !st.sessions["mer-2"].IsTerminated {
		t.Error("orchestrator session mer-2 must be terminated")
	}
}

func TestSaveAndTeardownAll_WorkspaceProjectPreservesEachRepoAndRemovesChildrenFirst(t *testing.T) {
	t.Parallel()

	m, st, _, ws := newLifecycleManager()
	st.projects["mer"] = domain.ProjectRecord{ID: "mer", Path: "/repo/mer", Kind: domain.ProjectKindWorkspace, Config: testRoleAgents()}
	st.workspaceRepo["mer"] = []domain.WorkspaceRepoRecord{{Name: "api", RelativePath: "api"}}
	ws.stashRef = "refs/ao/preserved/mer-1"
	st.sessions["mer-1"] = domain.SessionRecord{
		ID:        "mer-1",
		ProjectID: "mer",
		Kind:      domain.KindWorker,
		Metadata:  domain.SessionMetadata{WorkspacePath: "/ws/mer-1", Branch: "tp/mer-1", RuntimeHandleID: "h1"},
		Activity:  domain.Activity{State: domain.ActivityActive},
	}
	st.worktrees["mer-1"] = []domain.SessionWorktreeRecord{
		{SessionID: "mer-1", RepoName: domain.RootWorkspaceRepoName, Branch: "tp/mer-1", WorktreePath: "/ws/mer-1", BaseSHA: "root-base"},
		{SessionID: "mer-1", RepoName: "api", Branch: "tp/mer-1", WorktreePath: "/ws/mer-1/api", BaseSHA: "api-base"},
	}

	if err := m.SaveAndTeardownAll(ctx); err != nil {
		t.Fatalf("SaveAndTeardownAll err = %v", err)
	}
	rows := st.worktrees["mer-1"]
	if len(rows) != 2 {
		t.Fatalf("worktree rows = %v, want 2", rows)
	}
	refs := map[string]string{}
	for _, row := range rows {
		refs[row.RepoName] = row.PreservedRef
	}
	if refs[domain.RootWorkspaceRepoName] != "refs/ao/preserved/mer-1/__root__" || refs["api"] != "refs/ao/preserved/mer-1/api" {
		t.Fatalf("preserved refs = %v", refs)
	}
	wantSuffix := []string{"ForceDestroy:api", "ForceDestroy:__root__"}
	gotSuffix := ws.calls[len(ws.calls)-2:]
	if strings.Join(gotSuffix, ",") != strings.Join(wantSuffix, ",") {
		t.Fatalf("force destroy suffix = %v, want %v; all calls %v", gotSuffix, wantSuffix, ws.calls)
	}
}

func TestSaveAndTeardownAll_WorkspaceProjectRegistryDriftPreservesWholeWorkspace(t *testing.T) {
	t.Parallel()

	m, st, _, ws := newLifecycleManager()
	st.projects["mer"] = domain.ProjectRecord{
		ID:     "mer",
		Path:   "/repo/mer",
		Kind:   domain.ProjectKindWorkspace,
		Config: testRoleAgents(),
	}
	st.workspaceRepo["mer"] = []domain.WorkspaceRepoRecord{{Name: "api", RelativePath: "api"}}
	st.sessions["mer-1"] = domain.SessionRecord{
		ID:        "mer-1",
		ProjectID: "mer",
		Kind:      domain.KindWorker,
		Metadata:  domain.SessionMetadata{WorkspacePath: "/ws/mer-1", Branch: "tp/mer-1/root", RuntimeHandleID: "h1"},
		Activity:  domain.Activity{State: domain.ActivityActive},
	}
	st.worktrees["mer-1"] = []domain.SessionWorktreeRecord{
		{SessionID: "mer-1", RepoName: domain.RootWorkspaceRepoName, Branch: "tp/mer-1/root", WorktreePath: "/ws/mer-1", State: "active"},
		{SessionID: "mer-1", RepoName: "old-child", Branch: "tp/mer-1/root", WorktreePath: "/ws/mer-1/old-child", State: "active"},
	}

	if err := m.SaveAndTeardownAll(ctx); err != nil {
		t.Fatalf("SaveAndTeardownAll err = %v", err)
	}
	if ws.stashCalls != 0 {
		t.Fatalf("stash calls = %d, want 0 when registry drift makes rows unsafe", ws.stashCalls)
	}
	for _, call := range ws.calls {
		if strings.HasPrefix(call, "ForceDestroy:") {
			t.Fatalf("ForceDestroy must not run when a historical child row is unresolved; calls=%v", ws.calls)
		}
	}
	if st.sessions["mer-1"].IsTerminated {
		t.Fatal("session should remain live when teardown is skipped for registry drift")
	}
}
