package sessionmanager

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
	browsersvc "tallpine.eu/tallpine/backend/internal/service/browser"
)

// An empty brief queues no turn, so the row still matches the seed-state
// predicate that spawn rollback deletes on. Once the id has been handed to a
// client, deleting it would turn an open session into a 404.
func TestSpawnAsyncChat_PublishedSessionIsNeverDeleted(t *testing.T) {
	t.Parallel()

	launcher := &recordingLauncher{startErr: errors.New("provider refused the session")}
	m, st, _ := newChatManager(launcher)
	m.browserCapabilities = browsersvc.NewAuthority()
	deferred := deferredBackground(m)

	rec, _, _, err := m.Spawn(context.Background(), asyncChatSpawnConfig(""))
	if err != nil {
		t.Fatalf("spawn: %v", err)
	}
	if len(launcher.queued) != 0 {
		t.Fatalf("queued = %v, want nothing for an empty brief", launcher.queued)
	}
	(*deferred)[0]()

	stored, ok := st.sessions[rec.ID]
	if !ok {
		t.Fatal("a failed start deleted the session the client already holds")
	}
	if stored.ProvisionState != domain.SessionProvisionFailed {
		t.Fatalf("provision state = %q, want failed", stored.ProvisionState)
	}
}

// Every workspace-scoped read answers SESSION_WORKSPACE_NOT_FOUND while the row
// claims no worktree. Waiting for the controller commit to publish it leaves the
// session lying about itself for the whole provider start, which is long enough
// for the desktop's bounded readiness poll to give up on a healthy session.
func TestSpawnAsyncChat_PublishesTheWorktreeBeforeTheController(t *testing.T) {
	t.Parallel()

	launcher := &recordingLauncher{startErr: errors.New("provider is slow today")}
	m, st, _ := newChatManager(launcher)
	m.browserCapabilities = browsersvc.NewAuthority()
	deferred := deferredBackground(m)

	var publishedPath string
	launcher.beforeStart = func(start ChatStart) {
		publishedPath = st.sessions[start.SessionID].Metadata.WorkspacePath
	}
	rec, _, _, err := m.Spawn(context.Background(), asyncChatSpawnConfig("do the thing"))
	if err != nil {
		t.Fatalf("spawn: %v", err)
	}
	(*deferred)[0]()

	// The controller never started, so only the early publish can have made the
	// path visible to StartChat — exactly the window the desktop polls through.
	if publishedPath == "" {
		t.Fatal("the worktree was not published before controller startup")
	}
	stored := st.sessions[rec.ID]
	if stored.Metadata.WorkspacePath != "" || stored.Metadata.Branch != "" {
		t.Fatalf("failed session retained removed workspace metadata: %+v", stored.Metadata)
	}
	if stored.IsTerminated {
		t.Fatal("failed asynchronous session was hidden as terminated")
	}
}

func TestSpawnAsyncChat_DaemonShutdownCancelsAndWaitsForWorker(t *testing.T) {
	t.Parallel()

	launcher := &recordingLauncher{}
	m, st, _ := newChatManager(launcher)
	m.browserCapabilities = browsersvc.NewAuthority()
	daemonCtx, cancelDaemon := context.WithCancel(context.Background())
	m.backgroundContext = daemonCtx
	deferred := deferredBackground(m)
	ws := m.workspace.(*fakeWorkspace)

	rec, _, _, err := m.Spawn(context.Background(), asyncChatSpawnConfig("do the thing"))
	if err != nil {
		t.Fatalf("spawn: %v", err)
	}
	cancelDaemon()
	go (*deferred)[0]()
	waitCtx, cancelWait := context.WithTimeout(context.Background(), time.Second)
	defer cancelWait()
	if err := m.WaitBackgroundWorkers(waitCtx); err != nil {
		t.Fatalf("wait background workers: %v", err)
	}
	if len(launcher.started) != 0 {
		t.Fatal("controller started after daemon shutdown")
	}
	if ws.destroyed != 1 {
		t.Fatalf("destroyed workspaces = %d, want 1", ws.destroyed)
	}
	if got := st.sessions[rec.ID].ProvisionState; got != domain.SessionProvisionFailed {
		t.Fatalf("provision state = %q after cancellation, want failed", got)
	}
}

func TestSpawnAsyncChat_ReadyWriteFailureMarksSessionFailed(t *testing.T) {
	t.Parallel()

	launcher := &recordingLauncher{}
	m, st, _ := newChatManager(launcher)
	m.store = &failReadyProvisionStore{fakeStore: st}
	m.browserCapabilities = browsersvc.NewAuthority()
	deferred := deferredBackground(m)
	rec, _, _, err := m.Spawn(context.Background(), asyncChatSpawnConfig("do the thing"))
	if err != nil {
		t.Fatal(err)
	}
	(*deferred)[0]()
	stored := st.sessions[rec.ID]
	if stored.ProvisionState != domain.SessionProvisionFailed || !strings.Contains(stored.ProvisionError, "ready write failed") {
		t.Fatalf("ready write failure left session %+v", stored)
	}
	if got := runningProvisionStep(stored.ProvisionSteps); got != domain.SessionProvisionStepAgent {
		t.Fatalf("failed step = %q, want agent", got)
	}
}

func TestSpawnAsyncChat_FailedCleanupRetainsWorkspacePath(t *testing.T) {
	t.Parallel()

	m, st, _ := newChatManager(&recordingLauncher{})
	m.browserCapabilities = browsersvc.NewAuthority()
	deferred := deferredBackground(m)
	ws := m.workspace.(*fakeWorkspace)
	ws.path = t.TempDir()
	ws.destroyErr = errors.New("dirty worktree")
	project := st.projects[string(chatTestProject)]
	project.Config.PostCreate = []string{"exit 3"}
	st.projects[string(chatTestProject)] = project
	rec, _, _, err := m.Spawn(context.Background(), asyncChatSpawnConfig("do the thing"))
	if err != nil {
		t.Fatal(err)
	}
	st.updateSessionErr = errors.New("full-row update rejected")
	(*deferred)[0]()
	stored := st.sessions[rec.ID]
	if stored.ProvisionState != domain.SessionProvisionFailed || stored.Metadata.WorkspacePath != ws.path {
		t.Fatalf("failed cleanup lost workspace: %+v", stored)
	}
}

func TestSpawnAsyncChat_WorktreeRecordFailurePreservesDirtyWorkspace(t *testing.T) {
	t.Parallel()

	m, st, _ := newChatManager(&recordingLauncher{})
	m.browserCapabilities = browsersvc.NewAuthority()
	deferred := deferredBackground(m)
	project := st.projects[string(chatTestProject)]
	project.Kind = domain.ProjectKindWorkspace
	st.projects[string(chatTestProject)] = project
	ws := m.workspace.(*fakeWorkspace)
	ws.path = t.TempDir()
	ws.projectCreateInfo = ports.WorkspaceProjectInfo{
		Root:      ports.WorkspaceInfo{Path: ws.path, Branch: "tp/task", SessionID: "mer-1", ProjectID: chatTestProject},
		Worktrees: []ports.WorkspaceRepoInfo{{RepoName: domain.RootWorkspaceRepoName, Path: ws.path, Branch: "tp/task", SessionID: "mer-1", ProjectID: chatTestProject, RepoPath: project.Path}},
	}
	st.upsertWTErr = errors.New("record worktree failed")
	ws.destroyErr = ports.ErrWorkspaceDirty
	rec, _, _, err := m.Spawn(context.Background(), asyncChatSpawnConfig("do the thing"))
	if err != nil {
		t.Fatal(err)
	}
	(*deferred)[0]()
	stored := st.sessions[rec.ID]
	if stored.ProvisionState != domain.SessionProvisionFailed || stored.Metadata.WorkspacePath != ws.path {
		t.Fatalf("failed start lost dirty worktree: %+v", stored)
	}
}

func TestDestroySpawnWorkspace_FailedProjectCleanupRetainsWorktreeRows(t *testing.T) {
	t.Parallel()

	m, st, _ := newChatManager(&recordingLauncher{})
	ws := m.workspace.(*fakeWorkspace)
	ws.destroyErr = errors.New("dirty worktree")
	info := ports.WorkspaceInfo{SessionID: "mer-1", Path: t.TempDir()}
	for _, repo := range []string{domain.RootWorkspaceRepoName, "api"} {
		if err := st.UpsertSessionWorktree(context.Background(), domain.SessionWorktreeRecord{
			SessionID: info.SessionID, RepoName: repo, WorktreePath: filepath.Join(info.Path, repo),
		}); err != nil {
			t.Fatal(err)
		}
	}
	project := &ports.WorkspaceProjectInfo{Root: info}
	if m.destroySpawnWorkspace(context.Background(), info, project) {
		t.Fatal("failed workspace cleanup reported success")
	}
	rows, err := st.ListSessionWorktrees(context.Background(), info.SessionID)
	if err != nil || len(rows) != 2 {
		t.Fatalf("preserved workspace rows = %v, %v; want root and child", rows, err)
	}
}

func TestSpawnAsyncChat_KillFencesWorkspacePublicationAndControllerStart(t *testing.T) {
	t.Parallel()

	launcher := &recordingLauncher{}
	m, st, _ := newChatManager(launcher)
	m.browserCapabilities = browsersvc.NewAuthority()
	blockingStore := &blockingWorkspacePublishStore{
		fakeStore: st,
		entered:   make(chan context.Context, 1),
		release:   make(chan struct{}),
	}
	m.store = blockingStore
	deferred := deferredBackground(m)
	ws := m.workspace.(*fakeWorkspace)

	rec, _, _, err := m.Spawn(context.Background(), asyncChatSpawnConfig("do the thing"))
	if err != nil {
		t.Fatalf("spawn: %v", err)
	}
	go (*deferred)[0]()
	workerCtx := <-blockingStore.entered
	type killResult struct {
		freed bool
		err   error
	}
	killed := make(chan killResult, 1)
	go func() {
		freed, killErr := m.Kill(context.Background(), rec.ID)
		killed <- killResult{freed: freed, err: killErr}
	}()
	select {
	case <-workerCtx.Done():
	case <-time.After(time.Second):
		t.Fatal("Kill did not cancel the provisioning worker")
	}
	close(blockingStore.release)
	result := <-killed
	if result.err != nil {
		t.Fatalf("kill: %v", result.err)
	}
	if result.freed {
		t.Fatal("Kill reported freeing a workspace already reclaimed by provisioning")
	}
	stored := st.sessions[rec.ID]
	if !stored.IsTerminated {
		t.Fatal("killed session was resurrected")
	}
	if stored.ProvisionState.IsProvisioning() {
		t.Fatal("killed session still reads as starting")
	}
	if stored.Metadata.WorkspacePath != "" {
		t.Fatalf("killed session retained workspace %q", stored.Metadata.WorkspacePath)
	}
	if len(launcher.started) != 0 {
		t.Fatal("controller started after Kill")
	}
	if ws.destroyed != 1 {
		t.Fatalf("destroyed workspaces = %d, want 1", ws.destroyed)
	}
}

func TestSpawnAsyncChat_PreparedProvisionFailureClearsRemovedWorkspace(t *testing.T) {
	t.Parallel()

	launcher := &recordingLauncher{}
	m, st, _ := newChatManager(launcher)
	m.browserCapabilities = browsersvc.NewAuthority()
	ws := m.workspace.(*fakeWorkspace)
	ws.path = t.TempDir()
	project := st.projects[string(chatTestProject)]
	project.Config.PostCreate = []string{"exit 3"}
	st.projects[string(chatTestProject)] = project
	m.runBackground = func(work func()) { work() }
	token, err := m.PrepareTaskWorkspace(context.Background(), project)
	if err != nil {
		t.Fatal(err)
	}
	deferred := deferredBackground(m)
	cfg := asyncChatSpawnConfig("do the thing")
	cfg.TaskPreparation = token
	rec, _, _, err := m.Spawn(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	(*deferred)[0]()

	stored := st.sessions[rec.ID]
	if stored.ProvisionState != domain.SessionProvisionFailed {
		t.Fatalf("provision state = %q, want failed", stored.ProvisionState)
	}
	if stored.Metadata.WorkspacePath != "" || stored.Metadata.Branch != "" {
		t.Fatalf("failed prepared session retained removed workspace: %+v", stored.Metadata)
	}
	if stored.IsTerminated {
		t.Fatal("failed prepared session was hidden as terminated")
	}
}

// A restart leaves nothing behind that could finish a background start, so a
// row left mid-start must not read as "still starting" forever.
func TestFailInterruptedProvisioning(t *testing.T) {
	t.Parallel()

	m, st, _ := newChatManager(&recordingLauncher{})
	st.sessions["mer-1"] = domain.SessionRecord{
		ID: "mer-1", ProjectID: chatTestProject, Kind: domain.KindWorker,
		Mode: domain.SessionModeChat, ProvisionState: domain.SessionProvisionProvisioning,
	}
	st.sessions["mer-2"] = domain.SessionRecord{
		ID: "mer-2", ProjectID: chatTestProject, Kind: domain.KindWorker,
		Mode: domain.SessionModeChat, ProvisionState: domain.SessionProvisionReady,
	}

	if err := m.FailInterruptedProvisioning(context.Background()); err != nil {
		t.Fatalf("fail interrupted: %v", err)
	}
	if got := st.sessions["mer-1"].ProvisionState; got != domain.SessionProvisionFailed {
		t.Fatalf("interrupted session = %q, want failed", got)
	}
	if st.sessions["mer-1"].ProvisionError == "" {
		t.Fatal("interrupted session has no explanation")
	}
	if got := st.sessions["mer-2"].ProvisionState; got != domain.SessionProvisionReady {
		t.Fatalf("healthy session = %q, want untouched", got)
	}
}

// A session whose asynchronous start was interrupted has no workspace path —
// the same shape as the phantom seed rows reconcile now cleans up. It must not
// be cleaned up: the user can see it, its failure explains itself, and its
// queued messages are still in it. An empty brief makes this sharpest, because
// that row also still matches the seed-state predicate that rollback deletes on.
func TestReconcileLive_KeepsAnInterruptedAsyncSpawn(t *testing.T) {
	t.Parallel()

	m, st, _ := newChatManager(&recordingLauncher{})
	st.sessions["mer-1"] = domain.SessionRecord{
		ID: "mer-1", ProjectID: chatTestProject, Kind: domain.KindWorker,
		Mode: domain.SessionModeChat, ProvisionState: domain.SessionProvisionFailed,
		ProvisionError: "Tallpine restarted before this session finished starting",
	}

	if err := m.reconcileLive(context.Background(), st.sessions["mer-1"]); err != nil {
		t.Fatalf("reconcile: %v", err)
	}

	stored, ok := st.sessions["mer-1"]
	if !ok {
		t.Fatal("reconcile deleted a failed asynchronous spawn the user can still see")
	}
	if stored.ProvisionState != domain.SessionProvisionFailed {
		t.Fatalf("provision state = %q, want the failure preserved", stored.ProvisionState)
	}
}

// A session is on screen and typeable before its worktree exists, so a file
// attached to a message typed in that window has nowhere to be written. It goes
// to canonical storage and must be in the worktree before the agent can read
// the turn that names it.
func TestStageAttachments_DuringProvisioningLandsInTheWorktree(t *testing.T) {
	t.Parallel()

	dataDir := t.TempDir()
	workspaceDir := t.TempDir()
	st := newFakeStore()
	st.projects[string(chatTestProject)] = domain.ProjectRecord{
		ID: string(chatTestProject), Config: testRoleAgents(),
	}
	launcher := &recordingLauncher{}
	m := New(Deps{
		Runtime:   &fakeRuntime{},
		Agents:    fakeAgents{},
		Workspace: &fakeWorkspace{path: workspaceDir},
		Store:     st,
		Messenger: &fakeMessenger{},
		Chat:      launcher,
		Lifecycle: &fakeLCM{store: st},
		DataDir:   dataDir,
		LookPath:  func(string) (string, error) { return "/bin/true", nil },
	})
	m.browserCapabilities = browsersvc.NewAuthority()
	deferred := deferredBackground(m)

	rec, _, _, err := m.Spawn(context.Background(), asyncChatSpawnConfig("look at this"))
	if err != nil {
		t.Fatalf("spawn: %v", err)
	}

	// The worktree does not exist yet — this is the window the old code refused.
	refs, err := m.StageAttachments(context.Background(), rec.ID, []ports.SpawnAttachment{
		{Ext: ".png", Data: []byte("not really a png")},
	})
	if err != nil {
		t.Fatalf("stage while provisioning: %v", err)
	}
	if len(refs) != 1 || !strings.HasPrefix(refs[0], attachmentsDir+"/") {
		t.Fatalf("refs = %v, want one worktree-relative path", refs)
	}

	(*deferred)[0]()

	landed := filepath.Join(workspaceDir, filepath.FromSlash(refs[0]))
	body, err := os.ReadFile(landed)
	if err != nil {
		t.Fatalf("attachment never reached the worktree at %s: %v", refs[0], err)
	}
	if string(body) != "not really a png" {
		t.Fatalf("attachment content = %q", body)
	}
}

func TestStageAttachments_AtWorkspacePublicationLandsInTheWorktree(t *testing.T) {
	t.Parallel()

	dataDir := t.TempDir()
	workspaceDir := t.TempDir()
	st := newFakeStore()
	st.projects[string(chatTestProject)] = domain.ProjectRecord{
		ID: string(chatTestProject), Config: testRoleAgents(),
	}
	blockingStore := &blockingWorkspacePublishStore{
		fakeStore: st,
		entered:   make(chan context.Context, 1),
		release:   make(chan struct{}),
	}
	m := New(Deps{
		Runtime: &fakeRuntime{}, Agents: fakeAgents{},
		Workspace: &fakeWorkspace{path: workspaceDir}, Store: blockingStore,
		Messenger: &fakeMessenger{}, Chat: &recordingLauncher{},
		Lifecycle: &fakeLCM{store: st}, DataDir: dataDir,
		LookPath: func(string) (string, error) { return "/bin/true", nil },
	})
	m.browserCapabilities = browsersvc.NewAuthority()
	deferred := deferredBackground(m)
	rec, _, _, err := m.Spawn(context.Background(), asyncChatSpawnConfig("look at this"))
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { (*deferred)[0](); close(done) }()
	<-blockingStore.entered
	refs, err := m.StageAttachments(context.Background(), rec.ID, []ports.SpawnAttachment{{Ext: ".png", Data: []byte("image")}})
	if err != nil {
		t.Fatal(err)
	}
	close(blockingStore.release)
	<-done
	if _, err := os.Stat(filepath.Join(workspaceDir, filepath.FromSlash(refs[0]))); err != nil {
		t.Fatalf("attachment staged at publication is missing from worktree: %v", err)
	}
}

func provisionStepIDs(steps []domain.SessionProvisionStep) []domain.SessionProvisionStepID {
	ids := make([]domain.SessionProvisionStepID, len(steps))
	for i, step := range steps {
		ids[i] = step.ID
	}
	return ids
}

// The chat surface draws a start as a checklist. Each stage must run in order,
// hand over to the next in the same write, and end done with both times set.
func TestSpawnAsyncChat_PublishesStartChecklist(t *testing.T) {
	t.Parallel()

	launcher := &recordingLauncher{}
	m, st, _ := newChatManager(launcher)
	recorder := &recordingProvisionStepsStore{fakeStore: st}
	m.store = recorder
	m.browserCapabilities = browsersvc.NewAuthority()
	m.workspace.(*fakeWorkspace).path = t.TempDir()
	project := st.projects[string(chatTestProject)]
	project.Config.PostCreate = []string{"true"}
	st.projects[string(chatTestProject)] = project
	deferred := deferredBackground(m)

	rec, _, _, err := m.Spawn(context.Background(), asyncChatSpawnConfig("do the thing"))
	if err != nil {
		t.Fatal(err)
	}
	(*deferred)[0]()

	want := []domain.SessionProvisionStepID{
		domain.SessionProvisionStepFetch, domain.SessionProvisionStepWorktree,
		domain.SessionProvisionStepSetup, domain.SessionProvisionStepAgent,
	}
	var running []domain.SessionProvisionStepID
	for _, steps := range recorder.published {
		running = append(running, runningProvisionStep(steps))
	}
	if !slices.Equal(running, append(want, "")) {
		t.Fatalf("running step per write = %q, want %q then none", running, want)
	}
	stored := st.sessions[rec.ID]
	if got := provisionStepIDs(stored.ProvisionSteps); !slices.Equal(got, want) {
		t.Fatalf("steps = %q, want %q", got, want)
	}
	for _, step := range stored.ProvisionSteps {
		if step.Status != domain.SessionProvisionStepDone || step.StartedAt == nil || step.EndedAt == nil || step.EndedAt.Before(*step.StartedAt) {
			t.Fatalf("step %q = %+v, want done with start and end", step.ID, step)
		}
	}
	if stored.ProvisionState != domain.SessionProvisionReady {
		t.Fatalf("provision state = %q, want ready", stored.ProvisionState)
	}
}

// A failed start leaves the stage it stopped in running; the session's failed
// state is what marks that stage as the one that failed.
func TestSpawnAsyncChat_FailedStartLeavesItsStageRunning(t *testing.T) {
	t.Parallel()

	launcher := &recordingLauncher{}
	m, st, _ := newChatManager(launcher)
	m.browserCapabilities = browsersvc.NewAuthority()
	m.workspace.(*fakeWorkspace).createErr = errors.New("branch already checked out")
	deferred := deferredBackground(m)

	rec, _, _, err := m.Spawn(context.Background(), asyncChatSpawnConfig("do the thing"))
	if err != nil {
		t.Fatal(err)
	}
	(*deferred)[0]()

	stored := st.sessions[rec.ID]
	if stored.ProvisionState != domain.SessionProvisionFailed {
		t.Fatalf("provision state = %q, want failed", stored.ProvisionState)
	}
	if got := runningProvisionStep(stored.ProvisionSteps); got != domain.SessionProvisionStepWorktree {
		t.Fatalf("running step = %q, want the worktree stage that failed (steps %+v)", got, stored.ProvisionSteps)
	}
	if agent := stored.ProvisionSteps[len(stored.ProvisionSteps)-1]; agent.Status != domain.SessionProvisionStepPending {
		t.Fatalf("agent step = %+v, want pending", agent)
	}
}

// A worktree prepared while the task was written has no fetch of its own, and
// a project without post-create commands has no setup stage.
func TestSpawnAsyncChat_PreparedWorktreeChecklistSkipsFetch(t *testing.T) {
	t.Parallel()

	launcher := &recordingLauncher{}
	m, st, _ := newChatManager(launcher)
	m.browserCapabilities = browsersvc.NewAuthority()
	m.workspace.(*fakeWorkspace).path = t.TempDir()
	m.runBackground = func(work func()) { work() }
	token, err := m.PrepareTaskWorkspace(context.Background(), st.projects[string(chatTestProject)])
	if err != nil {
		t.Fatal(err)
	}
	deferred := deferredBackground(m)
	cfg := asyncChatSpawnConfig("do the thing")
	cfg.TaskPreparation = token

	rec, _, _, err := m.Spawn(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	(*deferred)[0]()

	want := []domain.SessionProvisionStepID{domain.SessionProvisionStepWorktree, domain.SessionProvisionStepAgent}
	if got := provisionStepIDs(st.sessions[rec.ID].ProvisionSteps); !slices.Equal(got, want) {
		t.Fatalf("steps = %q, want %q", got, want)
	}
}
