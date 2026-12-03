package sessionmanager

import (
	"bytes"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
)

func TestSaveAndTeardownAllThenRestoreAll_TeardownsAndRestoresReviewerTerminal(t *testing.T) {
	t.Parallel()

	m, st, rt, ws := newLifecycleManager()
	reviewer := &fakeReviewerTerminator{}
	m.SetReviewerTerminator(reviewer)
	ws.stashRef = "refs/ao/preserved/mer-1"
	st.sessions["mer-1"] = domain.SessionRecord{
		ID:        "mer-1",
		ProjectID: "mer",
		Kind:      domain.KindWorker,
		Harness:   domain.HarnessClaudeCode,
		Metadata: domain.SessionMetadata{
			WorkspacePath:   "/ws/mer-1",
			Branch:          "tp/mer-1/root",
			RuntimeHandleID: "h1",
			AgentSessionID:  "agent-w",
		},
		Activity: domain.Activity{State: domain.ActivityActive},
	}

	if err := m.SaveAndTeardownAll(ctx); err != nil {
		t.Fatalf("SaveAndTeardownAll err = %v", err)
	}
	if len(reviewer.teardownCalls) != 1 || reviewer.teardownCalls[0] != "mer-1" {
		t.Fatalf("reviewer teardowns = %v, want [mer-1]", reviewer.teardownCalls)
	}
	if err := m.RestoreAll(ctx); err != nil {
		t.Fatalf("RestoreAll err = %v", err)
	}
	if rt.created != 1 {
		t.Fatalf("RestoreAll runtime creates = %d, want 1", rt.created)
	}
	if len(reviewer.restoreCalls) != 1 || reviewer.restoreCalls[0] != "mer-1" {
		t.Fatalf("reviewer restores = %v, want [mer-1]", reviewer.restoreCalls)
	}
	if st.sessions["mer-1"].IsTerminated {
		t.Fatal("session must be live after RestoreAll")
	}
}

func TestSaveAndTeardownAllThenRestoreAll_PreservesIgnoredAttachments(t *testing.T) {
	t.Parallel()

	dataDir := t.TempDir()
	workspacePath := filepath.Join(t.TempDir(), "mer-1")
	attachmentDir := filepath.Join(workspacePath, filepath.FromSlash(attachmentsDir))
	if err := os.MkdirAll(attachmentDir, 0o750); err != nil {
		t.Fatal(err)
	}
	want := map[string][]byte{
		"attachment-before-restart.png": []byte("image-bytes-before-restart"),
		"attachment-before-restart.txt": []byte("text-bytes-before-restart"),
	}
	for name, data := range want {
		if err := os.WriteFile(filepath.Join(attachmentDir, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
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
		ID:        "mer-1",
		ProjectID: "mer",
		Kind:      domain.KindWorker,
		Harness:   domain.HarnessClaudeCode,
		Metadata: domain.SessionMetadata{
			WorkspacePath:   workspacePath,
			Branch:          "tp/mer-1/root",
			RuntimeHandleID: "h1",
			AgentSessionID:  "agent-w",
		},
		Activity: domain.Activity{State: domain.ActivityActive},
	}

	if err := m.SaveAndTeardownAll(ctx); err != nil {
		t.Fatalf("SaveAndTeardownAll: %v", err)
	}
	// The fake records ForceDestroy without touching disk. Reproduce the real
	// adapter's removal, then provide the empty worktree returned by Restore.
	if err := os.RemoveAll(workspacePath); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(workspacePath, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := m.RestoreAll(ctx); err != nil {
		t.Fatalf("RestoreAll: %v", err)
	}

	for name, wantData := range want {
		got, err := os.ReadFile(filepath.Join(attachmentDir, name))
		if err != nil {
			t.Fatalf("read %s after restore: %v", name, err)
		}
		if string(got) != string(wantData) {
			t.Fatalf("%s after restore = %q, want %q", name, got, wantData)
		}
	}
	if wantPattern := "/" + attachmentsDir + "/"; !reflect.DeepEqual(ws.excludePatterns, []string{wantPattern}) {
		t.Fatalf("restore exclude patterns = %v, want [%s]", ws.excludePatterns, wantPattern)
	}
}

// TestRestoreAll_RestoresBothWorkerAndOrchestrator verifies (b): RestoreAll
// restores both a worker and an orchestrator session saved by SaveAndTeardownAll.
func TestRestoreAll_RestoresBothWorkerAndOrchestrator(t *testing.T) {
	t.Parallel()

	m, st, rt, _ := newLifecycleManager()

	// Seed two terminated sessions that were saved by SaveAndTeardownAll
	// (presence of session_worktrees rows is the marker).
	st.sessions["mer-1"] = domain.SessionRecord{
		ID:           "mer-1",
		ProjectID:    "mer",
		Kind:         domain.KindWorker,
		Harness:      domain.HarnessClaudeCode,
		IsTerminated: true,
		Metadata:     domain.SessionMetadata{WorkspacePath: "/ws/mer-1", Branch: "tp/mer-1/root", AgentSessionID: "agent-w"},
		Activity:     domain.Activity{State: domain.ActivityExited},
	}
	st.sessions["mer-2"] = domain.SessionRecord{
		ID:           "mer-2",
		ProjectID:    "mer",
		Kind:         domain.KindOrchestrator,
		Harness:      domain.HarnessClaudeCode,
		IsTerminated: true,
		Metadata:     domain.SessionMetadata{WorkspacePath: "/ws/mer-2", Branch: "tp/mer-orchestrator", AgentSessionID: "agent-o"},
		Activity:     domain.Activity{State: domain.ActivityExited},
	}
	// Write the shutdown-saved marker rows.
	st.worktrees["mer-1"] = []domain.SessionWorktreeRecord{{SessionID: "mer-1", RepoName: "__root__", PreservedRef: "", State: "removed"}}
	st.worktrees["mer-2"] = []domain.SessionWorktreeRecord{{SessionID: "mer-2", RepoName: "__root__", PreservedRef: "", State: "removed"}}

	if err := m.RestoreAll(ctx); err != nil {
		t.Fatalf("RestoreAll err = %v", err)
	}

	if rt.created != 2 {
		t.Fatalf("RestoreAll must relaunch both sessions, runtime.Create called %d times", rt.created)
	}
	if st.sessions["mer-1"].IsTerminated {
		t.Error("worker session mer-1 must be live after RestoreAll")
	}
	if st.sessions["mer-2"].IsTerminated {
		t.Error("orchestrator session mer-2 must be live after RestoreAll")
	}
	// B190: RestoreAll relaunches sessions stopped at shutdown (restart
	// resume), so it opts in to the orchestrator worktree refresh.
	ws := m.workspace.(*fakeWorkspace)
	if len(ws.restoreConfigs) != 2 {
		t.Fatalf("Restore configs = %+v, want 2", ws.restoreConfigs)
	}
	for _, c := range ws.restoreConfigs {
		if !c.RefreshOrchestrator {
			t.Errorf("RestoreAll Restore(%s) did not opt in to the worktree refresh", c.SessionID)
		}
	}
}

func TestRestoreAllCarriesConfiguredAndRecordedBaseToWorkspaceRestore(t *testing.T) {
	t.Parallel()

	m, st, _, ws := newLifecycleManager()
	project := st.projects["mer"]
	project.Config.DefaultBranch = "trunk"
	st.projects["mer"] = project
	st.sessions["mer-1"] = domain.SessionRecord{
		ID:           "mer-1",
		ProjectID:    "mer",
		Kind:         domain.KindWorker,
		Harness:      domain.HarnessClaudeCode,
		IsTerminated: true,
		Metadata: domain.SessionMetadata{
			WorkspacePath:  "/ws/mer-1",
			Branch:         "tp/mer-1/root",
			DiffBaseRef:    "refs/remotes/origin/trunk",
			AgentSessionID: "agent-w",
		},
		Activity: domain.Activity{State: domain.ActivityExited},
	}
	st.worktrees["mer-1"] = []domain.SessionWorktreeRecord{{
		SessionID: "mer-1",
		RepoName:  domain.RootWorkspaceRepoName,
		State:     "removed",
	}}

	if err := m.RestoreAll(ctx); err != nil {
		t.Fatalf("RestoreAll err = %v", err)
	}
	if len(ws.restoreConfigs) != 1 {
		t.Fatalf("restore configs = %d, want 1", len(ws.restoreConfigs))
	}
	if got := ws.restoreConfigs[0].BaseBranch; got != "trunk" {
		t.Fatalf("restore BaseBranch = %q, want trunk", got)
	}
	if got := ws.restoreConfigs[0].BaseRef; got != "refs/remotes/origin/trunk" {
		t.Fatalf("restore BaseRef = %q, want refs/remotes/origin/trunk", got)
	}
}

func TestRestoreAll_RestoresLegacyShutdownMarkerWithoutState(t *testing.T) {
	t.Parallel()

	m, st, rt, _ := newLifecycleManager()
	st.sessions["mer-1"] = domain.SessionRecord{
		ID:           "mer-1",
		ProjectID:    "mer",
		Kind:         domain.KindWorker,
		Harness:      domain.HarnessClaudeCode,
		IsTerminated: true,
		Metadata:     domain.SessionMetadata{WorkspacePath: "/ws/mer-1", Branch: "tp/mer-1/root", AgentSessionID: "agent-w"},
		Activity:     domain.Activity{State: domain.ActivityExited},
	}
	st.worktrees["mer-1"] = []domain.SessionWorktreeRecord{
		{SessionID: "mer-1", RepoName: domain.RootWorkspaceRepoName, WorktreePath: "/ws/mer-1"},
	}

	if err := m.RestoreAll(ctx); err != nil {
		t.Fatalf("RestoreAll err = %v", err)
	}
	if rt.created != 1 {
		t.Fatalf("legacy shutdown marker must relaunch once, runtime.Create called %d times", rt.created)
	}
	if st.sessions["mer-1"].IsTerminated {
		t.Fatal("legacy shutdown marker session must be live after RestoreAll")
	}
	if rows := st.worktrees["mer-1"]; len(rows) != 0 {
		t.Fatalf("consumed restore marker = %+v, want deleted", rows)
	}
}

// TestRestoreAll_SkipsSessionsKilledBeforeShutdown verifies (c): a session
// the user killed BEFORE shutdown has no session_worktrees row and must NOT
// be resurrected.
func TestRestoreAll_SkipsSessionsKilledBeforeShutdown(t *testing.T) {
	t.Parallel()

	m, st, rt, _ := newLifecycleManager()

	// This session was killed by the user before shutdown: IsTerminated=true,
	// but no session_worktrees row (SaveAndTeardownAll skipped it).
	st.sessions["mer-1"] = domain.SessionRecord{
		ID:           "mer-1",
		ProjectID:    "mer",
		Kind:         domain.KindWorker,
		Harness:      domain.HarnessClaudeCode,
		IsTerminated: true,
		Metadata:     domain.SessionMetadata{WorkspacePath: "/ws/mer-1", Branch: "tp/mer-1/root", Prompt: "do it"},
		Activity:     domain.Activity{State: domain.ActivityExited},
	}
	// Deliberately no entry in st.worktrees for mer-1.

	if err := m.RestoreAll(ctx); err != nil {
		t.Fatalf("RestoreAll err = %v", err)
	}

	if rt.created != 0 {
		t.Fatalf("user-killed session must not be restored, runtime.Create called %d times", rt.created)
	}
	if !st.sessions["mer-1"].IsTerminated {
		t.Error("user-killed session must remain terminated")
	}
}

// TestRestoreAll_DeletesMarkerAfterRelaunch covers issue #2319 (b): the
// shutdown-saved marker is one-shot. After RestoreAll relaunches a session, its
// session_worktrees marker is deleted, so a second RestoreAll (with no fresh
// marker) does NOT relaunch it again.
func TestRestoreAll_DeletesMarkerAfterRelaunch(t *testing.T) {
	t.Parallel()

	m, st, rt, _ := newLifecycleManager()

	st.sessions["mer-1"] = domain.SessionRecord{
		ID:           "mer-1",
		ProjectID:    "mer",
		Kind:         domain.KindWorker,
		Harness:      domain.HarnessClaudeCode,
		IsTerminated: true,
		Metadata:     domain.SessionMetadata{WorkspacePath: "/ws/mer-1", Branch: "tp/mer-1/root", AgentSessionID: "agent-w"},
		Activity:     domain.Activity{State: domain.ActivityExited},
	}
	st.worktrees["mer-1"] = []domain.SessionWorktreeRecord{{SessionID: "mer-1", RepoName: "__root__", State: "removed"}}

	if err := m.RestoreAll(ctx); err != nil {
		t.Fatalf("RestoreAll err = %v", err)
	}
	if rt.created != 1 {
		t.Fatalf("first RestoreAll must relaunch once, runtime.Create called %d times", rt.created)
	}
	rows, err := st.ListSessionWorktrees(ctx, "mer-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 0 {
		t.Fatalf("RestoreAll must delete the one-shot marker, got %d rows", len(rows))
	}
}

// TestRestoreAll_KilledSessionNotResurrectedOnSecondBoot covers issue #2319 (c),
// the killed-session-resurrection scenario. A terminated session WITH a marker
// is relaunched exactly once; on a second RestoreAll (no new marker) it stays
// terminated and is not relaunched again.
func TestRestoreAll_KilledSessionNotResurrectedOnSecondBoot(t *testing.T) {
	t.Parallel()

	m, st, rt, _ := newLifecycleManager()

	st.sessions["mer-1"] = domain.SessionRecord{
		ID:           "mer-1",
		ProjectID:    "mer",
		Kind:         domain.KindWorker,
		Harness:      domain.HarnessClaudeCode,
		IsTerminated: true,
		Metadata:     domain.SessionMetadata{WorkspacePath: "/ws/mer-1", Branch: "tp/mer-1/root", AgentSessionID: "agent-w"},
		Activity:     domain.Activity{State: domain.ActivityExited},
	}
	st.worktrees["mer-1"] = []domain.SessionWorktreeRecord{{SessionID: "mer-1", RepoName: "__root__", State: "removed"}}

	// First boot: marker present, session relaunches once.
	if err := m.RestoreAll(ctx); err != nil {
		t.Fatalf("first RestoreAll err = %v", err)
	}
	if rt.created != 1 {
		t.Fatalf("first RestoreAll must relaunch once, runtime.Create called %d times", rt.created)
	}

	// Simulate the user killing the relaunched session before the next quit, so
	// it has no fresh marker, then a second boot.
	if _, err := m.Kill(ctx, "mer-1"); err != nil {
		t.Fatalf("kill err = %v", err)
	}
	if err := m.RestoreAll(ctx); err != nil {
		t.Fatalf("second RestoreAll err = %v", err)
	}
	if rt.created != 1 {
		t.Fatalf("killed session must NOT be resurrected on second boot, runtime.Create total = %d, want 1", rt.created)
	}
	if !st.sessions["mer-1"].IsTerminated {
		t.Error("killed session must remain terminated after second RestoreAll")
	}
}

func TestRestoreAll_SkipsActiveWorkspaceProjectRowsFromUserKilledSession(t *testing.T) {
	t.Parallel()

	m, st, rt, _ := newLifecycleManager()
	st.projects["mer"] = domain.ProjectRecord{ID: "mer", Path: "/repo/mer", Kind: domain.ProjectKindWorkspace, Config: testRoleAgents()}
	st.workspaceRepo["mer"] = []domain.WorkspaceRepoRecord{{Name: "api", RelativePath: "api"}}
	st.sessions["mer-1"] = domain.SessionRecord{
		ID:           "mer-1",
		ProjectID:    "mer",
		Kind:         domain.KindWorker,
		Harness:      domain.HarnessClaudeCode,
		IsTerminated: true,
		Metadata:     domain.SessionMetadata{WorkspacePath: "/ws/mer-1", Branch: "tp/mer-1", Prompt: "do it"},
		Activity:     domain.Activity{State: domain.ActivityExited},
	}
	st.worktrees["mer-1"] = []domain.SessionWorktreeRecord{
		{SessionID: "mer-1", RepoName: domain.RootWorkspaceRepoName, Branch: "tp/mer-1", WorktreePath: "/ws/mer-1", State: "active"},
		{SessionID: "mer-1", RepoName: "api", Branch: "tp/mer-1", WorktreePath: "/ws/mer-1/api", State: "active"},
	}

	if err := m.RestoreAll(ctx); err != nil {
		t.Fatalf("RestoreAll err = %v", err)
	}
	if rt.created != 0 {
		t.Fatalf("active inventory rows must not resurrect user-killed sessions, runtime.Create called %d times", rt.created)
	}
}

// TestRestoreAll_AppliesPreservedRef: when the session_worktrees row has a
// non-empty preserved_ref, RestoreAll calls ApplyPreserved after workspace
// restore but before relaunching.
func TestRestoreAll_AppliesPreservedRef(t *testing.T) {
	t.Parallel()

	m, st, rt, ws := newLifecycleManager()

	st.sessions["mer-1"] = domain.SessionRecord{
		ID:           "mer-1",
		ProjectID:    "mer",
		Kind:         domain.KindWorker,
		Harness:      domain.HarnessClaudeCode,
		IsTerminated: true,
		Metadata:     domain.SessionMetadata{WorkspacePath: "/ws/mer-1", Branch: "tp/mer-1/root", AgentSessionID: "agent-w"},
		Activity:     domain.Activity{State: domain.ActivityExited},
	}
	st.worktrees["mer-1"] = []domain.SessionWorktreeRecord{
		{SessionID: "mer-1", RepoName: "__root__", PreservedRef: "refs/ao/preserved/mer-1", State: "removed"},
	}

	if err := m.RestoreAll(ctx); err != nil {
		t.Fatalf("RestoreAll err = %v", err)
	}

	applied := false
	for _, c := range ws.calls {
		if c == "ApplyPreserved:mer-1" {
			applied = true
		}
	}
	if !applied {
		t.Fatal("ApplyPreserved was not called for session with preserved_ref")
	}
	if rt.created != 1 {
		t.Fatal("session must still be relaunched even after ApplyPreserved")
	}
}

// TestRestoreAll_ConflictLogsAndContinues: when ApplyPreserved returns
// ErrPreservedConflict, RestoreAll logs and continues (still relaunches).
func TestRestoreAll_ConflictLogsAndContinues(t *testing.T) {
	t.Parallel()

	st := newFakeStore()
	st.projects["mer"] = domain.ProjectRecord{ID: "mer", Config: testRoleAgents()}
	rt := &fakeRuntime{}
	ws := &fakeWorkspace{applyErr: fmt.Errorf("conflict: %w", ports.ErrPreservedConflict)}
	var logBuf bytes.Buffer
	lookPath := func(string) (string, error) { return "/bin/true", nil }
	m := New(Deps{
		Runtime:   rt,
		Agents:    fakeAgents{},
		Workspace: ws,
		Store:     st,
		Messenger: &fakeMessenger{},
		Lifecycle: &fakeLCM{store: st},
		LookPath:  lookPath,
		Logger:    slog.New(slog.NewTextHandler(&logBuf, nil)),
	})

	st.sessions["mer-1"] = domain.SessionRecord{
		ID:           "mer-1",
		ProjectID:    "mer",
		Kind:         domain.KindWorker,
		Harness:      domain.HarnessClaudeCode,
		IsTerminated: true,
		Metadata:     domain.SessionMetadata{WorkspacePath: "/ws/mer-1", Branch: "tp/mer-1/root", AgentSessionID: "agent-w"},
		Activity:     domain.Activity{State: domain.ActivityExited},
	}
	st.worktrees["mer-1"] = []domain.SessionWorktreeRecord{
		{SessionID: "mer-1", RepoName: "__root__", PreservedRef: "refs/ao/preserved/mer-1", State: "removed"},
	}

	if err := m.RestoreAll(ctx); err != nil {
		t.Fatalf("RestoreAll err = %v; conflict must not abort", err)
	}
	if rt.created != 1 {
		t.Fatalf("session must still relaunch after conflict, runtime.Create called %d times", rt.created)
	}
}

func TestRestoreAll_WorkspaceProjectRestoresAndAppliesEachRepo(t *testing.T) {
	t.Parallel()

	m, st, rt, ws := newLifecycleManager()
	st.projects["mer"] = domain.ProjectRecord{ID: "mer", Path: "/repo/mer", Kind: domain.ProjectKindWorkspace, Config: testRoleAgents()}
	st.workspaceRepo["mer"] = []domain.WorkspaceRepoRecord{{Name: "api", RelativePath: "api"}}
	st.sessions["mer-1"] = domain.SessionRecord{
		ID:           "mer-1",
		ProjectID:    "mer",
		Kind:         domain.KindWorker,
		Harness:      domain.HarnessClaudeCode,
		IsTerminated: true,
		Metadata:     domain.SessionMetadata{WorkspacePath: "/ws/mer-1", Branch: "tp/mer-1", AgentSessionID: "agent-w"},
		Activity:     domain.Activity{State: domain.ActivityExited},
	}
	st.worktrees["mer-1"] = []domain.SessionWorktreeRecord{
		{SessionID: "mer-1", RepoName: domain.RootWorkspaceRepoName, Branch: "tp/mer-1", BaseRef: "refs/remotes/origin/main", WorktreePath: "/ws/mer-1", PreservedRef: "refs/ao/preserved/mer-1", State: "removed"},
		{SessionID: "mer-1", RepoName: "api", Branch: "tp/mer-1", BaseRef: "refs/remotes/origin/dev", WorktreePath: "/ws/mer-1/api", PreservedRef: "refs/ao/preserved/mer-1", State: "removed"},
	}

	if err := m.RestoreAll(ctx); err != nil {
		t.Fatalf("RestoreAll err = %v", err)
	}
	wantPrefix := []string{"Restore:__root__", "Restore:api"}
	if got := ws.calls[:2]; strings.Join(got, ",") != strings.Join(wantPrefix, ",") {
		t.Fatalf("restore prefix = %v, want %v; all calls %v", got, wantPrefix, ws.calls)
	}
	if len(ws.restoreConfigs) != 2 || ws.restoreConfigs[0].BaseRef != "refs/remotes/origin/main" || ws.restoreConfigs[1].BaseRef != "refs/remotes/origin/dev" {
		t.Fatalf("restore base refs = %#v, want root main and api dev", ws.restoreConfigs)
	}
	applied := strings.Join(ws.calls, ",")
	if !strings.Contains(applied, "ApplyPreserved:__root__:refs/ao/preserved/mer-1") ||
		!strings.Contains(applied, "ApplyPreserved:api:refs/ao/preserved/mer-1") {
		t.Fatalf("apply calls missing, got %v", ws.calls)
	}
	if rt.created != 1 {
		t.Fatalf("runtime.Create calls = %d, want 1", rt.created)
	}
	rows, err := st.ListSessionWorktrees(ctx, "mer-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatalf("workspace project rows after RestoreAll = %v, want root and child inventory", rows)
	}
	states := map[string]string{}
	for _, row := range rows {
		states[row.RepoName] = row.State
		if row.PreservedRef != "" {
			t.Fatalf("row %s preserved_ref = %q, want consumed", row.RepoName, row.PreservedRef)
		}
	}
	if states[domain.RootWorkspaceRepoName] != "active" || states["api"] != "active" {
		t.Fatalf("workspace project row states = %v, want active inventory", states)
	}
}

func TestRestoreAll_WorkspaceProjectRootOnlyMarkerRestoresRegisteredChildren(t *testing.T) {
	t.Parallel()

	m, st, rt, ws := newLifecycleManager()
	st.projects["mer"] = domain.ProjectRecord{ID: "mer", Path: "/repo/mer", Kind: domain.ProjectKindWorkspace, Config: testRoleAgents()}
	st.workspaceRepo["mer"] = []domain.WorkspaceRepoRecord{{Name: "api", RelativePath: "api"}}
	st.sessions["mer-1"] = domain.SessionRecord{
		ID:           "mer-1",
		ProjectID:    "mer",
		Kind:         domain.KindWorker,
		Harness:      domain.HarnessClaudeCode,
		IsTerminated: true,
		Metadata:     domain.SessionMetadata{WorkspacePath: "/ws/mer-1", Branch: "tp/mer-1", AgentSessionID: "agent-w"},
		Activity:     domain.Activity{State: domain.ActivityExited},
	}
	st.worktrees["mer-1"] = []domain.SessionWorktreeRecord{{
		SessionID:    "mer-1",
		RepoName:     domain.RootWorkspaceRepoName,
		Branch:       "tp/mer-1",
		WorktreePath: "/ws/mer-1",
		PreservedRef: "refs/ao/preserved/root",
		State:        "removed",
	}}

	if err := m.RestoreAll(ctx); err != nil {
		t.Fatalf("RestoreAll err = %v", err)
	}
	wantPrefix := []string{"Restore:__root__", "Restore:api"}
	if got := ws.calls[:2]; strings.Join(got, ",") != strings.Join(wantPrefix, ",") {
		t.Fatalf("restore prefix = %v, want %v; all calls %v", got, wantPrefix, ws.calls)
	}
	applied := strings.Join(ws.calls, ",")
	if !strings.Contains(applied, "ApplyPreserved:__root__:refs/ao/preserved/root") {
		t.Fatalf("root preserved ref was not applied; calls=%v", ws.calls)
	}
	if rt.created != 1 {
		t.Fatalf("runtime.Create calls = %d, want 1", rt.created)
	}
	rows, err := st.ListSessionWorktrees(ctx, "mer-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatalf("workspace project rows after RestoreAll = %v, want root and registered child", rows)
	}
	states := map[string]string{}
	for _, row := range rows {
		states[row.RepoName] = row.State
		if row.PreservedRef != "" {
			t.Fatalf("row %s preserved_ref = %q, want consumed", row.RepoName, row.PreservedRef)
		}
	}
	if states[domain.RootWorkspaceRepoName] != "active" || states["api"] != "active" {
		t.Fatalf("workspace project row states = %v, want active root and child", states)
	}
}
