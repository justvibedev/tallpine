package sessionmanager

import (
	"errors"
	"strings"
	"testing"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
)

func TestRetireForReplacementCapturesAndReleasesWorkspace(t *testing.T) {
	t.Parallel()

	m, st, rt, ws := newLifecycleManager()
	browser := &fakeBrowserLifecycle{}
	m.browser = browser
	var sharedLog []string
	st.sharedLog = &sharedLog
	ws.sharedLog = &sharedLog
	ws.stashRef = "refs/ao/preserved/mer-orch"
	st.sessions["mer-orch"] = domain.SessionRecord{
		ID:        "mer-orch",
		ProjectID: "mer",
		Kind:      domain.KindOrchestrator,
		Metadata:  domain.SessionMetadata{WorkspacePath: "/ws/mer-orch", Branch: "tp/mer-orchestrator", RuntimeHandleID: "orch-handle"},
		Activity:  domain.Activity{State: domain.ActivityActive},
	}
	st.worktrees["mer-orch"] = []domain.SessionWorktreeRecord{{
		SessionID:    "mer-orch",
		RepoName:     domain.RootWorkspaceRepoName,
		Branch:       "tp/mer-orchestrator",
		WorktreePath: "/ws/mer-orch",
		PreservedRef: "refs/ao/preserved/old",
	}}

	if err := m.RetireForReplacement(ctx, "mer-orch"); err != nil {
		t.Fatalf("RetireForReplacement err = %v", err)
	}

	if rows := st.worktrees["mer-orch"]; len(rows) != 0 {
		t.Fatalf("replacement retirement must not write restore markers, got %#v", rows)
	}
	if !st.sessions["mer-orch"].IsTerminated {
		t.Fatal("retired orchestrator must be marked terminated")
	}
	if rt.destroyed != 1 || rt.destroyedIDs[0] != "orch-handle" {
		t.Fatalf("runtime destroyed = %d ids=%v, want orch-handle", rt.destroyed, rt.destroyedIDs)
	}

	stashIdx, deleteIdx, forceIdx := -1, -1, -1
	for i, c := range sharedLog {
		switch c {
		case "StashUncommitted:mer-orch":
			stashIdx = i
		case "DeleteSessionWorktrees:mer-orch":
			deleteIdx = i
		case "ForceDestroy:mer-orch":
			forceIdx = i
		}
	}
	if stashIdx == -1 || deleteIdx == -1 || forceIdx == -1 {
		t.Fatalf("missing expected calls in shared log: %v", sharedLog)
	}
	if stashIdx >= deleteIdx || deleteIdx >= forceIdx {
		t.Fatalf("replacement retire must capture and clear restore intent before workspace release; log=%v", sharedLog)
	}
	if len(browser.destroyed) != 1 || browser.destroyed[0] != "mer-orch" {
		t.Fatalf("browser targets destroyed = %v, want mer-orch", browser.destroyed)
	}
}

func TestRetireForReplacement_NativeTerminationFailurePreservesRuntimeAndWorkspace(t *testing.T) {
	t.Parallel()

	m, st, rt, ws := newLifecycleManager()
	agent := &nativeTerminatingAgent{wantID: "native-7", err: errors.New("prime stop failed")}
	m.agents = singleAgent{agent: agent}
	ws.stashRef = "refs/ao/preserved/mer-orch"
	rec := domain.SessionRecord{
		ID: "mer-orch", ProjectID: "mer", Kind: domain.KindOrchestrator,
		Metadata: domain.SessionMetadata{
			WorkspacePath: "/ws/mer-orch", Branch: "tp/mer-orchestrator",
			RuntimeHandleID: "orch-handle", AgentSessionID: "native-7",
		},
		Activity: domain.Activity{State: domain.ActivityActive},
	}
	st.sessions[rec.ID] = rec

	err := m.RetireForReplacement(ctx, rec.ID)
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

func TestRetireForReplacement_WorkspaceProjectNativeTerminationFailurePreservesRepos(t *testing.T) {
	t.Parallel()

	m, st, rt, ws := newLifecycleManager()
	agent := &nativeTerminatingAgent{wantID: "native-7", err: errors.New("prime stop failed")}
	m.agents = singleAgent{agent: agent}
	ws.stashRef = "refs/ao/preserved/mer-orch"
	rec := seedNativeWorkspaceProject(st, "mer-orch", domain.KindOrchestrator)

	err := m.RetireForReplacement(ctx, rec.ID)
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

func TestRetireForReplacement_WorkspaceProjectTerminatesNativeSessionOnce(t *testing.T) {
	t.Parallel()

	m, st, _, _ := newLifecycleManager()
	agent := &nativeTerminatingAgent{wantID: "native-7"}
	m.agents = singleAgent{agent: agent}
	rec := seedNativeWorkspaceProject(st, "mer-orch", domain.KindOrchestrator)

	if err := m.RetireForReplacement(ctx, rec.ID); err != nil {
		t.Fatalf("RetireForReplacement err = %v", err)
	}
	if agent.calls != 1 {
		t.Fatalf("native termination calls = %d, want 1", agent.calls)
	}
}

// TestRetireForReplacementClosesScopedShellTerminalsBeforeForceDestroy covers
// the coverage gap the second review round flagged: RetireForReplacement
// force-removes a worktree the same as Kill/Cleanup, and must gate shut any
// shell terminal scoped to the retiring orchestrator first.
func TestRetireForReplacementClosesScopedShellTerminalsBeforeForceDestroy(t *testing.T) {
	t.Parallel()

	m, st, _, ws := newLifecycleManager()
	var sharedLog []string
	st.sharedLog = &sharedLog
	ws.sharedLog = &sharedLog
	closer := &fakeShellTerminalCloser{sharedLog: &sharedLog}
	m.SetShellTerminalCloser(closer)
	ws.stashRef = "refs/ao/preserved/mer-orch"
	st.sessions["mer-orch"] = domain.SessionRecord{
		ID:        "mer-orch",
		ProjectID: "mer",
		Kind:      domain.KindOrchestrator,
		Metadata:  domain.SessionMetadata{WorkspacePath: "/ws/mer-orch", Branch: "tp/mer-orchestrator", RuntimeHandleID: "orch-handle"},
		Activity:  domain.Activity{State: domain.ActivityActive},
	}

	if err := m.RetireForReplacement(ctx, "mer-orch"); err != nil {
		t.Fatalf("RetireForReplacement err = %v", err)
	}

	if len(closer.began) != 1 || closer.began[0] != "mer-orch" {
		t.Fatalf("began = %v, want [mer-orch]", closer.began)
	}
	if len(closer.ended) != 1 || closer.ended[0] != "mer-orch" {
		t.Fatalf("ended = %v, want [mer-orch]", closer.ended)
	}
	beginIdx, forceIdx, endIdx := -1, -1, -1
	for i, c := range sharedLog {
		switch c {
		case "BeginSessionTeardown:mer-orch":
			beginIdx = i
		case "ForceDestroy:mer-orch":
			forceIdx = i
		case "EndSessionTeardown:mer-orch":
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

// A shell terminal that cannot be confirmed closed must fail the whole
// retirement: unlike Kill, RetireForReplacement has no dirty-refusal path — it
// always force-destroys — so silently proceeding would remove the worktree
// out from under a still-live shell.
func TestRetireForReplacementFailsWhenShellTerminalsWontClose(t *testing.T) {
	t.Parallel()

	m, st, _, ws := newLifecycleManager()
	m.SetShellTerminalCloser(&fakeShellTerminalCloser{err: errors.New("shellterm-1: still alive")})
	st.sessions["mer-orch"] = domain.SessionRecord{
		ID:        "mer-orch",
		ProjectID: "mer",
		Kind:      domain.KindOrchestrator,
		Metadata:  domain.SessionMetadata{WorkspacePath: "/ws/mer-orch", Branch: "tp/mer-orchestrator", RuntimeHandleID: "orch-handle"},
		Activity:  domain.Activity{State: domain.ActivityActive},
	}

	if err := m.RetireForReplacement(ctx, "mer-orch"); err == nil {
		t.Fatal("RetireForReplacement: want an error, the shell terminal was not confirmed closed")
	}
	if ws.destroyed != 0 {
		t.Errorf("workspace destroyed = %d, want 0", ws.destroyed)
	}
	if st.sessions["mer-orch"].IsTerminated {
		t.Error("session must not be terminated when retirement fails outright")
	}
}

// TestRetireForReplacementWorkspaceProjectClosesScopedShellTerminalsBeforeForceDestroy
// is the workspace-project variant of the same coverage gap.
func TestRetireForReplacementWorkspaceProjectClosesScopedShellTerminalsBeforeForceDestroy(t *testing.T) {
	t.Parallel()

	m, st, _, ws := newLifecycleManager()
	var sharedLog []string
	st.sharedLog = &sharedLog
	ws.sharedLog = &sharedLog
	closer := &fakeShellTerminalCloser{sharedLog: &sharedLog}
	m.SetShellTerminalCloser(closer)
	ws.stashRef = "refs/ao/preserved/mer-orch"
	st.projects["mer"] = domain.ProjectRecord{ID: "mer", Path: "/repos/mer", Kind: domain.ProjectKindWorkspace, Config: testRoleAgents()}
	st.workspaceRepo["mer"] = []domain.WorkspaceRepoRecord{{
		ProjectID:    "mer",
		Name:         "api",
		RelativePath: "api",
	}}
	st.sessions["mer-orch"] = domain.SessionRecord{
		ID:        "mer-orch",
		ProjectID: "mer",
		Kind:      domain.KindOrchestrator,
		Metadata:  domain.SessionMetadata{WorkspacePath: "/ws/mer-orch", Branch: "tp/mer-orchestrator", RuntimeHandleID: "orch-handle"},
		Activity:  domain.Activity{State: domain.ActivityActive},
	}
	st.worktrees["mer-orch"] = []domain.SessionWorktreeRecord{
		{SessionID: "mer-orch", RepoName: domain.RootWorkspaceRepoName, Branch: "tp/mer-orchestrator", WorktreePath: "/ws/mer-orch", State: "active"},
		{SessionID: "mer-orch", RepoName: "api", Branch: "tp/mer-orchestrator", WorktreePath: "/ws/mer-orch/api", State: "active"},
	}

	if err := m.RetireForReplacement(ctx, "mer-orch"); err != nil {
		t.Fatalf("RetireForReplacement err = %v", err)
	}

	if len(closer.began) != 1 || closer.began[0] != "mer-orch" {
		t.Fatalf("began = %v, want [mer-orch]", closer.began)
	}
	if len(closer.ended) != 1 || closer.ended[0] != "mer-orch" {
		t.Fatalf("ended = %v, want [mer-orch]", closer.ended)
	}
	beginIdx, forceIdx, endIdx := -1, -1, -1
	for i, c := range sharedLog {
		switch c {
		case "BeginSessionTeardown:mer-orch":
			beginIdx = i
		case "ForceDestroy:api":
			forceIdx = i
		case "EndSessionTeardown:mer-orch":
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

func TestRetireForReplacement_ScratchPreservesWorkspace(t *testing.T) {
	t.Parallel()

	m, st, rt, ws := newLifecycleManager()
	st.projects["scratch"] = domain.ProjectRecord{ID: "scratch", Kind: domain.ProjectKindScratch, Config: testRoleAgents()}
	st.sessions["scratch-1"] = domain.SessionRecord{
		ID:        "scratch-1",
		ProjectID: "scratch",
		Kind:      domain.KindOrchestrator,
		Metadata:  domain.SessionMetadata{WorkspacePath: "/ws/scratch-1", RuntimeHandleID: "orch-handle"},
		Activity:  domain.Activity{State: domain.ActivityActive},
	}

	if err := m.RetireForReplacement(ctx, "scratch-1"); err != nil {
		t.Fatalf("RetireForReplacement err = %v", err)
	}
	if !st.sessions["scratch-1"].IsTerminated {
		t.Fatal("scratch orchestrator must be marked terminated")
	}
	if rt.destroyed != 1 || rt.destroyedIDs[0] != "orch-handle" {
		t.Fatalf("runtime destroyed = %d ids=%v, want orch-handle", rt.destroyed, rt.destroyedIDs)
	}
	if ws.stashCalls != 0 || len(ws.calls) != 0 {
		t.Fatalf("scratch replacement must preserve workspace without stash/force destroy, calls=%v stash=%d", ws.calls, ws.stashCalls)
	}
	if rows := st.worktrees["scratch-1"]; len(rows) != 0 {
		t.Fatalf("scratch replacement must not write restore markers, got %#v", rows)
	}
}

func TestRetireForReplacementStaleWorkspaceSkipsPreserveAndTerminates(t *testing.T) {
	t.Parallel()

	m, st, rt, ws := newLifecycleManager()
	var sharedLog []string
	st.sharedLog = &sharedLog
	ws.sharedLog = &sharedLog
	ws.stashErr = ports.ErrWorkspaceStale
	st.sessions["mer-orch"] = domain.SessionRecord{
		ID:        "mer-orch",
		ProjectID: "mer",
		Kind:      domain.KindOrchestrator,
		Metadata:  domain.SessionMetadata{WorkspacePath: "/ws/mer-orch", Branch: "tp/mer-orchestrator", RuntimeHandleID: "orch-handle"},
		Activity:  domain.Activity{State: domain.ActivityActive},
	}
	st.worktrees["mer-orch"] = []domain.SessionWorktreeRecord{{
		SessionID:    "mer-orch",
		RepoName:     domain.RootWorkspaceRepoName,
		Branch:       "tp/mer-orchestrator",
		WorktreePath: "/ws/mer-orch",
		PreservedRef: "refs/ao/preserved/old",
	}}

	if err := m.RetireForReplacement(ctx, "mer-orch"); err != nil {
		t.Fatalf("RetireForReplacement err = %v", err)
	}

	if rows := st.worktrees["mer-orch"]; len(rows) != 0 {
		t.Fatalf("stale replacement must clear restore markers, got %#v", rows)
	}
	if !st.sessions["mer-orch"].IsTerminated {
		t.Fatal("stale replaced orchestrator must be marked terminated")
	}
	if rt.destroyed != 1 || rt.destroyedIDs[0] != "orch-handle" {
		t.Fatalf("runtime destroyed = %d ids=%v, want orch-handle", rt.destroyed, rt.destroyedIDs)
	}
	wantOrder := []string{
		"StashUncommitted:mer-orch",
		"DeleteSessionWorktrees:mer-orch",
		"ForceDestroy:mer-orch",
	}
	next := 0
	for _, call := range sharedLog {
		if next < len(wantOrder) && call == wantOrder[next] {
			next++
		}
	}
	if next != len(wantOrder) {
		t.Fatalf("stale replacement order missing %v in log %v", wantOrder, sharedLog)
	}
}

func TestRetireForReplacementStaleWorkspaceCleanupFailureTerminatesSession(t *testing.T) {
	t.Parallel()

	m, st, rt, ws := newLifecycleManager()
	ws.stashErr = ports.ErrWorkspaceStale
	ws.forceDestroyErr = errors.New("stale cleanup failed")
	st.sessions["mer-orch"] = domain.SessionRecord{
		ID:        "mer-orch",
		ProjectID: "mer",
		Kind:      domain.KindOrchestrator,
		Metadata:  domain.SessionMetadata{WorkspacePath: "/ws/mer-orch", Branch: "tp/mer-orchestrator", RuntimeHandleID: "orch-handle"},
		Activity:  domain.Activity{State: domain.ActivityActive},
	}
	st.worktrees["mer-orch"] = []domain.SessionWorktreeRecord{{
		SessionID:    "mer-orch",
		RepoName:     domain.RootWorkspaceRepoName,
		Branch:       "tp/mer-orchestrator",
		WorktreePath: "/ws/mer-orch",
		PreservedRef: "refs/ao/preserved/old",
	}}

	err := m.RetireForReplacement(ctx, "mer-orch")
	if err == nil || !strings.Contains(err.Error(), "force destroy") {
		t.Fatalf("RetireForReplacement err = %v, want force destroy failure", err)
	}
	if !st.sessions["mer-orch"].IsTerminated {
		t.Fatal("stopped orchestrator must be terminated for cleanup retry")
	}
	if rows := st.worktrees["mer-orch"]; len(rows) != 0 {
		t.Fatalf("restore markers must be cleared before cleanup: %v", rows)
	}
	if rt.destroyed != 1 || rt.destroyedIDs[0] != "orch-handle" {
		t.Fatalf("runtime destroyed = %d ids=%v, want orch-handle", rt.destroyed, rt.destroyedIDs)
	}
}

func TestRetireForReplacementStashFailureLeavesSessionActive(t *testing.T) {
	t.Parallel()

	m, st, rt, ws := newLifecycleManager()
	ws.stashErr = errors.New("preserve failed")
	st.sessions["mer-orch"] = domain.SessionRecord{
		ID:        "mer-orch",
		ProjectID: "mer",
		Kind:      domain.KindOrchestrator,
		Metadata:  domain.SessionMetadata{WorkspacePath: "/ws/mer-orch", Branch: "tp/mer-orchestrator", RuntimeHandleID: "orch-handle"},
		Activity:  domain.Activity{State: domain.ActivityActive},
	}
	st.worktrees["mer-orch"] = []domain.SessionWorktreeRecord{{
		SessionID:    "mer-orch",
		RepoName:     domain.RootWorkspaceRepoName,
		Branch:       "tp/mer-orchestrator",
		WorktreePath: "/ws/mer-orch",
		PreservedRef: "refs/ao/preserved/old",
	}}

	err := m.RetireForReplacement(ctx, "mer-orch")
	if err == nil || !strings.Contains(err.Error(), "stash") {
		t.Fatalf("RetireForReplacement err = %v, want stash failure", err)
	}
	if st.sessions["mer-orch"].IsTerminated {
		t.Fatal("session must remain active when preserve fails")
	}
	if rows := st.worktrees["mer-orch"]; len(rows) != 1 {
		t.Fatalf("restore markers after preserve failure = %v, want retained", rows)
	}
	if rt.destroyed != 0 {
		t.Fatalf("runtime destroyed = %d, want 0 after preserve failure", rt.destroyed)
	}
	for _, call := range ws.calls {
		if call == "ForceDestroy:mer-orch" {
			t.Fatalf("ForceDestroy must not run after preserve failure; calls=%v", ws.calls)
		}
	}
}

func TestRetireForReplacementWorkspaceProjectCapturesAndReleasesEveryRepo(t *testing.T) {
	t.Parallel()

	m, st, rt, ws := newLifecycleManager()
	var sharedLog []string
	st.sharedLog = &sharedLog
	ws.sharedLog = &sharedLog
	ws.stashRef = "refs/ao/preserved/mer-orch"
	st.projects["mer"] = domain.ProjectRecord{ID: "mer", Path: "/repos/mer", Kind: domain.ProjectKindWorkspace, Config: testRoleAgents()}
	st.workspaceRepo["mer"] = []domain.WorkspaceRepoRecord{{
		ProjectID:    "mer",
		Name:         "api",
		RelativePath: "api",
	}}
	st.sessions["mer-orch"] = domain.SessionRecord{
		ID:        "mer-orch",
		ProjectID: "mer",
		Kind:      domain.KindOrchestrator,
		Metadata:  domain.SessionMetadata{WorkspacePath: "/ws/mer-orch", Branch: "tp/mer-orchestrator", RuntimeHandleID: "orch-handle"},
		Activity:  domain.Activity{State: domain.ActivityActive},
	}
	st.worktrees["mer-orch"] = []domain.SessionWorktreeRecord{
		{
			SessionID:    "mer-orch",
			RepoName:     domain.RootWorkspaceRepoName,
			Branch:       "tp/mer-orchestrator",
			WorktreePath: "/ws/mer-orch",
			PreservedRef: "refs/ao/preserved/old-root",
			State:        "active",
		},
		{
			SessionID:    "mer-orch",
			RepoName:     "api",
			Branch:       "tp/mer-orchestrator",
			WorktreePath: "/ws/mer-orch/api",
			PreservedRef: "refs/ao/preserved/old-api",
			State:        "active",
		},
	}

	if err := m.RetireForReplacement(ctx, "mer-orch"); err != nil {
		t.Fatalf("RetireForReplacement err = %v", err)
	}

	if rows := st.worktrees["mer-orch"]; len(rows) != 0 {
		t.Fatalf("replacement retirement must not write restore markers, got %#v", rows)
	}
	if !st.sessions["mer-orch"].IsTerminated {
		t.Fatal("retired orchestrator must be marked terminated")
	}
	if rt.destroyed != 1 || rt.destroyedIDs[0] != "orch-handle" {
		t.Fatalf("runtime destroyed = %d ids=%v, want orch-handle", rt.destroyed, rt.destroyedIDs)
	}

	wantOrder := []string{
		"StashUncommitted:__root__",
		"StashUncommitted:api",
		"ForceDestroy:api",
		"ForceDestroy:__root__",
		"DeleteSessionWorktrees:mer-orch",
	}
	next := 0
	for _, call := range sharedLog {
		if next < len(wantOrder) && call == wantOrder[next] {
			next++
		}
	}
	if next != len(wantOrder) {
		t.Fatalf("workspace project retirement order missing %v in log %v", wantOrder, sharedLog)
	}
}

func TestRetireForReplacementWorkspaceProjectRuntimeDestroyFailureKeepsRepoInventory(t *testing.T) {
	t.Parallel()

	m, st, rt, ws := newLifecycleManager()
	rt.destroyErr = errors.New("tmux transient")
	ws.stashRef = "refs/ao/preserved/mer-orch"
	st.projects["mer"] = domain.ProjectRecord{ID: "mer", Path: "/repos/mer", Kind: domain.ProjectKindWorkspace, Config: testRoleAgents()}
	st.workspaceRepo["mer"] = []domain.WorkspaceRepoRecord{{
		ProjectID:    "mer",
		Name:         "api",
		RelativePath: "api",
	}}
	st.sessions["mer-orch"] = domain.SessionRecord{
		ID:        "mer-orch",
		ProjectID: "mer",
		Kind:      domain.KindOrchestrator,
		Metadata:  domain.SessionMetadata{WorkspacePath: "/ws/mer-orch", Branch: "tp/mer-orchestrator", RuntimeHandleID: "orch-handle"},
		Activity:  domain.Activity{State: domain.ActivityActive},
	}
	st.worktrees["mer-orch"] = []domain.SessionWorktreeRecord{
		{SessionID: "mer-orch", RepoName: domain.RootWorkspaceRepoName, Branch: "tp/mer-orchestrator", WorktreePath: "/ws/mer-orch", State: "active"},
		{SessionID: "mer-orch", RepoName: "api", Branch: "tp/mer-orchestrator", WorktreePath: "/ws/mer-orch/api", State: "active"},
	}

	err := m.RetireForReplacement(ctx, "mer-orch")
	if err == nil || !strings.Contains(err.Error(), "runtime") {
		t.Fatalf("RetireForReplacement err = %v, want runtime failure", err)
	}
	if st.sessions["mer-orch"].IsTerminated {
		t.Fatal("session must remain active when runtime destroy fails")
	}
	if rows := st.worktrees["mer-orch"]; len(rows) != 2 {
		t.Fatalf("workspace repo inventory after runtime failure = %v, want root and child retained", rows)
	}
	for _, call := range ws.calls {
		if strings.HasPrefix(call, "ForceDestroy:") {
			t.Fatalf("ForceDestroy must not run after runtime destroy failure; calls=%v", ws.calls)
		}
	}
}

func TestRetireForReplacementWorkspaceProjectForceDestroyFailureKeepsRepoInventory(t *testing.T) {
	t.Parallel()

	m, st, _, ws := newLifecycleManager()
	ws.forceDestroyErr = errors.New("worktree still registered")
	ws.stashRef = "refs/ao/preserved/mer-orch"
	st.projects["mer"] = domain.ProjectRecord{ID: "mer", Path: "/repos/mer", Kind: domain.ProjectKindWorkspace, Config: testRoleAgents()}
	st.workspaceRepo["mer"] = []domain.WorkspaceRepoRecord{{
		ProjectID:    "mer",
		Name:         "api",
		RelativePath: "api",
	}}
	st.sessions["mer-orch"] = domain.SessionRecord{
		ID:        "mer-orch",
		ProjectID: "mer",
		Kind:      domain.KindOrchestrator,
		Metadata:  domain.SessionMetadata{WorkspacePath: "/ws/mer-orch", Branch: "tp/mer-orchestrator", RuntimeHandleID: "orch-handle"},
		Activity:  domain.Activity{State: domain.ActivityActive},
	}
	st.worktrees["mer-orch"] = []domain.SessionWorktreeRecord{
		{SessionID: "mer-orch", RepoName: domain.RootWorkspaceRepoName, Branch: "tp/mer-orchestrator", WorktreePath: "/ws/mer-orch", State: "active"},
		{SessionID: "mer-orch", RepoName: "api", Branch: "tp/mer-orchestrator", WorktreePath: "/ws/mer-orch/api", State: "active"},
	}

	err := m.RetireForReplacement(ctx, "mer-orch")
	if err == nil || !strings.Contains(err.Error(), "force destroy") {
		t.Fatalf("RetireForReplacement err = %v, want force destroy failure", err)
	}
	if !st.sessions["mer-orch"].IsTerminated {
		t.Fatal("stopped orchestrator must be terminated for cleanup retry")
	}
	if rows := st.worktrees["mer-orch"]; len(rows) != 2 {
		t.Fatalf("workspace repo inventory after force destroy failure = %v, want root and child retained", rows)
	}
}

func TestRetireForReplacementWorkspaceProjectStaleCleanupFailureKeepsRepoInventory(t *testing.T) {
	t.Parallel()

	m, st, _, ws := newLifecycleManager()
	ws.stashErr = ports.ErrWorkspaceStale
	ws.forceDestroyErr = errors.New("stale cleanup failed")
	st.projects["mer"] = domain.ProjectRecord{ID: "mer", Path: "/repos/mer", Kind: domain.ProjectKindWorkspace, Config: testRoleAgents()}
	st.workspaceRepo["mer"] = []domain.WorkspaceRepoRecord{{
		ProjectID:    "mer",
		Name:         "api",
		RelativePath: "api",
	}}
	st.sessions["mer-orch"] = domain.SessionRecord{
		ID:        "mer-orch",
		ProjectID: "mer",
		Kind:      domain.KindOrchestrator,
		Metadata:  domain.SessionMetadata{WorkspacePath: "/ws/mer-orch", Branch: "tp/mer-orchestrator", RuntimeHandleID: "orch-handle"},
		Activity:  domain.Activity{State: domain.ActivityActive},
	}
	st.worktrees["mer-orch"] = []domain.SessionWorktreeRecord{
		{SessionID: "mer-orch", RepoName: domain.RootWorkspaceRepoName, Branch: "tp/mer-orchestrator", WorktreePath: "/ws/mer-orch", State: "active"},
		{SessionID: "mer-orch", RepoName: "api", Branch: "tp/mer-orchestrator", WorktreePath: "/ws/mer-orch/api", State: "active"},
	}

	err := m.RetireForReplacement(ctx, "mer-orch")
	if err == nil || !strings.Contains(err.Error(), "force destroy") {
		t.Fatalf("RetireForReplacement err = %v, want force destroy failure", err)
	}
	if !st.sessions["mer-orch"].IsTerminated {
		t.Fatal("stopped orchestrator must be terminated for cleanup retry")
	}
	if rows := st.worktrees["mer-orch"]; len(rows) != 2 {
		t.Fatalf("workspace repo inventory after stale cleanup failure = %v, want root and child retained", rows)
	}
}

func TestRetireForReplacementForceDestroyFailureTerminatesSession(t *testing.T) {
	t.Parallel()

	m, st, rt, ws := newLifecycleManager()
	ws.forceDestroyErr = errors.New("worktree still registered")
	ws.stashRef = "refs/ao/preserved/mer-orch"
	st.sessions["mer-orch"] = domain.SessionRecord{
		ID:        "mer-orch",
		ProjectID: "mer",
		Kind:      domain.KindOrchestrator,
		Metadata:  domain.SessionMetadata{WorkspacePath: "/ws/mer-orch", Branch: "tp/mer-orchestrator", RuntimeHandleID: "orch-handle"},
		Activity:  domain.Activity{State: domain.ActivityActive},
	}
	st.worktrees["mer-orch"] = []domain.SessionWorktreeRecord{{
		SessionID:    "mer-orch",
		RepoName:     domain.RootWorkspaceRepoName,
		Branch:       "tp/mer-orchestrator",
		WorktreePath: "/ws/mer-orch",
		PreservedRef: "refs/ao/preserved/old",
	}}

	err := m.RetireForReplacement(ctx, "mer-orch")
	if err == nil || !strings.Contains(err.Error(), "force destroy") {
		t.Fatalf("RetireForReplacement err = %v, want force destroy failure", err)
	}
	if !st.sessions["mer-orch"].IsTerminated {
		t.Fatal("stopped orchestrator must be terminated for cleanup retry")
	}
	if rt.destroyed != 1 {
		t.Fatalf("runtime destroyed = %d, want 1 before workspace release", rt.destroyed)
	}
	if ws.stashCalls != 1 {
		t.Fatalf("stash calls = %d, want 1", ws.stashCalls)
	}
}

func TestRetireForReplacementRuntimeDestroyFailureBlocksWorkspaceRelease(t *testing.T) {
	t.Parallel()

	m, st, rt, ws := newLifecycleManager()
	rt.destroyErr = errors.New("tmux transient")
	ws.stashRef = "refs/ao/preserved/mer-orch"
	st.sessions["mer-orch"] = domain.SessionRecord{
		ID:        "mer-orch",
		ProjectID: "mer",
		Kind:      domain.KindOrchestrator,
		Metadata:  domain.SessionMetadata{WorkspacePath: "/ws/mer-orch", Branch: "tp/mer-orchestrator", RuntimeHandleID: "orch-handle"},
		Activity:  domain.Activity{State: domain.ActivityActive},
	}
	st.worktrees["mer-orch"] = []domain.SessionWorktreeRecord{{
		SessionID:    "mer-orch",
		RepoName:     domain.RootWorkspaceRepoName,
		Branch:       "tp/mer-orchestrator",
		WorktreePath: "/ws/mer-orch",
		PreservedRef: "refs/ao/preserved/old",
	}}

	err := m.RetireForReplacement(ctx, "mer-orch")
	if err == nil || !strings.Contains(err.Error(), "runtime") {
		t.Fatalf("RetireForReplacement err = %v, want runtime failure", err)
	}
	if st.sessions["mer-orch"].IsTerminated {
		t.Fatal("session must remain active when runtime destroy fails")
	}
	if rt.destroyed != 1 || rt.destroyedIDs[0] != "orch-handle" {
		t.Fatalf("runtime destroyed = %d ids=%v, want one attempt for orch-handle", rt.destroyed, rt.destroyedIDs)
	}
	for _, call := range ws.calls {
		if call == "ForceDestroy:mer-orch" {
			t.Fatalf("ForceDestroy must not run after runtime destroy failure; calls=%v", ws.calls)
		}
	}
}
