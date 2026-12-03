package sessionmanager

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
	browsersvc "tallpine.eu/tallpine/backend/internal/service/browser"
)

func TestTaskPreparationIsClaimedWithoutCreatingAnotherWorktree(t *testing.T) {
	t.Parallel()

	m, st, _, ws := newManager()
	m.runBackground = func(work func()) { work() }
	project := st.projects["mer"]

	token, err := m.PrepareTaskWorkspace(context.Background(), project)
	if err != nil {
		t.Fatal(err)
	}
	prepared := st.sessions["mer-1"]
	if !prepared.IsTaskPreparation || prepared.Metadata.WorkspacePath == "" {
		t.Fatalf("prepared row = %+v, want hidden row with workspace", prepared)
	}

	spawned, _, _, err := m.Spawn(context.Background(), ports.SpawnConfig{
		ProjectID:       "mer",
		Kind:            domain.KindWorker,
		TaskPreparation: token,
	})
	if err != nil {
		t.Fatal(err)
	}
	if spawned.ID != "mer-1" {
		t.Fatalf("session id = %q, want reserved mer-1", spawned.ID)
	}
	if got := ws.createCount; got != 1 {
		t.Fatalf("workspace creates = %d, want speculative create only", got)
	}
	if st.sessions[spawned.ID].IsTaskPreparation {
		t.Fatal("claimed session remained hidden")
	}
	if got := st.sessions[spawned.ID].ProvisionState.WithDefault(); got != domain.SessionProvisionReady {
		t.Fatalf("synchronous task provision state = %q, want ready", got)
	}
}

func TestTaskPreparationCapsOutstandingPerProject(t *testing.T) {
	t.Parallel()

	m, st, _, _ := newManager()
	deferred := deferredBackground(m)
	project := st.projects["mer"]
	var tokens []domain.TaskPreparationToken
	for i := 0; i < 3; i++ {
		token, err := m.PrepareTaskWorkspace(context.Background(), project)
		if err != nil {
			t.Fatal(err)
		}
		tokens = append(tokens, token)
	}
	if tokens[0] == "" || tokens[1] == "" || tokens[2] != "" {
		t.Fatalf("preparation tokens = %q, want two owned preparations and a skipped third", tokens)
	}
	if len(*deferred) != 2 {
		t.Fatalf("background creates = %d, want 2", len(*deferred))
	}
	if len(st.sessions) != 2 {
		t.Fatalf("hidden session rows = %d, want 2", len(st.sessions))
	}
	for _, token := range tokens[:2] {
		(*deferred)[0]()
		*deferred = (*deferred)[1:]
		if err := m.CancelTaskPreparation(context.Background(), token); err != nil {
			t.Fatal(err)
		}
		if token == tokens[0] {
			if _, ok := st.sessions[domain.SessionID(tokens[1])]; !ok {
				t.Fatal("closing one composer canceled another composer's preparation")
			}
		}
	}
}

type partialPreparedWorkspace struct{ *fakeWorkspace }

type cancelledClaimedWorkspace struct {
	*fakeWorkspace
	entered    chan struct{}
	release    chan struct{}
	destroyErr error
}

func (w *cancelledClaimedWorkspace) Create(ctx context.Context, cfg ports.WorkspaceConfig) (ports.WorkspaceInfo, error) {
	close(w.entered)
	<-ctx.Done()
	<-w.release
	return ports.WorkspaceInfo{Path: "/ws/partial", Branch: cfg.Branch,
		SessionID: cfg.SessionID, ProjectID: cfg.ProjectID}, ctx.Err()
}

func (w *cancelledClaimedWorkspace) Destroy(context.Context, ports.WorkspaceInfo) error {
	return w.destroyErr
}

type failedStartSignalStore struct {
	*fakeStore
	failed chan struct{}
	once   sync.Once
}

func (s *failedStartSignalStore) GetSession(ctx context.Context, id domain.SessionID) (domain.SessionRecord, bool, error) {
	rec, ok, err := s.fakeStore.GetSession(ctx, id)
	if ok && rec.ProvisionState == domain.SessionProvisionFailed {
		s.once.Do(func() { close(s.failed) })
	}
	return rec, ok, err
}

func TestCancelledClaimedPreparationAccountsForPartialWorkspace(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name       string
		destroyErr error
		wantPath   string
	}{
		{name: "dirty worktree is retained", destroyErr: ports.ErrWorkspaceDirty, wantPath: "/ws/partial"},
		{name: "clean worktree is removed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, st, _ := newChatManager(&recordingLauncher{})
			workspace := &cancelledClaimedWorkspace{fakeWorkspace: m.workspace.(*fakeWorkspace),
				entered: make(chan struct{}), release: make(chan struct{}), destroyErr: tc.destroyErr}
			m.workspace = workspace
			signalStore := &failedStartSignalStore{fakeStore: st, failed: make(chan struct{})}
			m.store = signalStore
			m.browserCapabilities = browsersvc.NewAuthority()
			token, err := m.PrepareTaskWorkspace(context.Background(), st.projects[string(chatTestProject)])
			if err != nil {
				t.Fatal(err)
			}
			<-workspace.entered
			cfg := asyncChatSpawnConfig("do the thing")
			cfg.TaskPreparation = token
			rec, _, _, err := m.Spawn(context.Background(), cfg)
			if err != nil {
				t.Fatal(err)
			}
			m.asyncChatSpawnsMu.Lock()
			run := m.asyncChatSpawns[rec.ID]
			m.asyncChatSpawnsMu.Unlock()
			run.cancel()
			<-signalStore.failed
			var deferredRetry []func()
			m.runBackground = func(work func()) { deferredRetry = append(deferredRetry, work) }
			_, retryErr := m.ResumeAgentWithMode(context.Background(), rec.ID)
			m.asyncChatSpawnsMu.Lock()
			stillOwnsSpawn := m.asyncChatSpawns[rec.ID] == run
			m.asyncChatSpawnsMu.Unlock()
			close(workspace.release)
			<-run.done
			if !errors.Is(retryErr, ErrResumeInProgress) || !stillOwnsSpawn || len(deferredRetry) != 0 {
				t.Fatalf("retry during claimed cleanup = %v, original owner=%v, new workers=%d", retryErr, stillOwnsSpawn, len(deferredRetry))
			}
			stored := st.sessions[rec.ID]
			if stored.Metadata.WorkspacePath != tc.wantPath {
				t.Fatalf("cancelled partial worktree path = %q, want %q", stored.Metadata.WorkspacePath, tc.wantPath)
			}
		})
	}
}

func (w *partialPreparedWorkspace) Create(_ context.Context, cfg ports.WorkspaceConfig) (ports.WorkspaceInfo, error) {
	return ports.WorkspaceInfo{
		Path: "/ws/partial", Branch: cfg.Branch, BaseSHA: "creation-sha", BaseRef: "main",
		SessionID: cfg.SessionID, ProjectID: cfg.ProjectID,
	}, context.Canceled
}

func (w *partialPreparedWorkspace) Destroy(context.Context, ports.WorkspaceInfo) error {
	return ports.ErrWorkspaceDirty
}

func TestTaskPreparationPersistsPartialWorktreeForRetry(t *testing.T) {
	t.Parallel()

	m, st, _, base := newManager()
	m.workspace = &partialPreparedWorkspace{base}
	m.runBackground = func(work func()) { work() }
	token, err := m.PrepareTaskWorkspace(context.Background(), st.projects["mer"])
	if err != nil {
		t.Fatal(err)
	}
	rec := st.sessions[domain.SessionID(token)]
	if rec.Metadata.WorkspacePath != "/ws/partial" || rec.Metadata.DiffBaseSHA != "creation-sha" {
		t.Fatalf("partial worktree was not durably retained: %+v", rec.Metadata)
	}
	if err := m.CancelTaskPreparation(context.Background(), token); !errors.Is(err, ports.ErrWorkspaceDirty) {
		t.Fatalf("cancel partial preparation = %v, want preserve dirty path", err)
	}
	if _, ok := st.sessions[domain.SessionID(token)]; !ok {
		t.Fatal("partial worktree lost its hidden retry row")
	}
}

type partialProjectWorkspace struct {
	*fakeWorkspace
	partial ports.WorkspaceProjectInfo
}

func (w *partialProjectWorkspace) CreateWorkspaceProject(context.Context, ports.WorkspaceProjectConfig) (ports.WorkspaceProjectInfo, error) {
	return w.partial, context.Canceled
}

func TestTaskPreparationPersistsPartialWorkspaceProjectAcrossStartup(t *testing.T) {
	t.Parallel()

	m, st, _, base := newManager()
	project := st.projects["mer"]
	project.Kind = domain.ProjectKindWorkspace
	project.Path = "/repo/root"
	st.projects["mer"] = project
	st.workspaceRepo["mer"] = []domain.WorkspaceRepoRecord{{Name: "api", RelativePath: "api", GitStatus: domain.GitStatusReady}}
	branch := "tp/mer-1/root"
	root := ports.WorkspaceInfo{Path: "/ws/mer-1", Branch: branch, BaseSHA: "root-created", BaseRef: "main", SessionID: "mer-1", ProjectID: "mer"}
	base.destroyErr = ports.ErrWorkspaceDirty
	m.workspace = &partialProjectWorkspace{fakeWorkspace: base, partial: ports.WorkspaceProjectInfo{
		Root: root,
		Worktrees: []ports.WorkspaceRepoInfo{
			{RepoName: domain.RootWorkspaceRepoName, RepoPath: project.Path, Path: root.Path, Branch: branch, BaseSHA: "root-base", CreationSHA: root.BaseSHA, BaseRef: "main", SessionID: "mer-1", ProjectID: "mer"},
			{RepoName: "api", RepoPath: "/repo/root/api", Path: "/ws/mer-1/api", Branch: branch, BaseSHA: "api-base", CreationSHA: "api-created", BaseRef: "main", SessionID: "mer-1", ProjectID: "mer", RelativePath: "api"},
		},
	}}
	m.runBackground = func(work func()) { work() }
	token, err := m.PrepareTaskWorkspace(context.Background(), project)
	if err != nil {
		t.Fatal(err)
	}
	if got := st.worktrees[domain.SessionID(token)]; len(got) != 2 || got[1].CreationSHA != "api-created" {
		t.Fatalf("partial project rows = %+v, want both durably recorded", got)
	}
	m.taskPreparationsMu.Lock()
	prep := m.taskPreparations[token]
	prep.timer.Stop()
	delete(m.taskPreparations, token)
	m.taskPreparationsMu.Unlock()
	if err := m.CleanupInterruptedTaskPreparations(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, ok := st.sessions[domain.SessionID(token)]; !ok {
		t.Fatal("startup cleanup deleted a dirty partial workspace project row")
	}
}

func TestRecoveredPreparationCreationSHAMatchesExactWorktreeIdentity(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name, branch, wantSHA string
	}{
		{name: "same worktree", branch: "tp/mer-1/root", wantSHA: "original-sha"},
		{name: "new suffixed branch", branch: "tp/mer-1/root-2"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, st, _, ws := newManager()
			project := st.projects["mer"]
			project.Kind = domain.ProjectKindWorkspace
			st.projects["mer"] = project
			st.worktrees["mer-1"] = []domain.SessionWorktreeRecord{{
				SessionID: "mer-1", RepoName: domain.RootWorkspaceRepoName,
				Branch: "tp/mer-1/root", BaseRef: "main", CreationSHA: "original-sha", WorktreePath: "/ws/mer-1",
			}}
			ws.projectCreateInfo = ports.WorkspaceProjectInfo{
				Root: ports.WorkspaceInfo{Path: "/ws/mer-1", Branch: tc.branch, ProjectID: "mer", SessionID: "mer-1"},
				Worktrees: []ports.WorkspaceRepoInfo{{
					RepoName: domain.RootWorkspaceRepoName, Path: "/ws/mer-1", Branch: tc.branch,
					BaseRef: "main", ProjectID: "mer", SessionID: "mer-1",
				}},
			}
			root, info, err := m.createSessionWorkspace(context.Background(), project, ports.SpawnConfig{
				ProjectID: "mer", Kind: domain.KindWorker, TaskPreparation: "mer-1",
			}, "mer-1", tc.branch, nil)
			if err != nil {
				t.Fatal(err)
			}
			if root.BaseSHA != tc.wantSHA || info.Worktrees[0].CreationSHA != tc.wantSHA || st.worktrees["mer-1"][0].CreationSHA != tc.wantSHA {
				t.Fatalf("creation SHA = root:%q worktree:%q stored:%q, want %q", root.BaseSHA, info.Worktrees[0].CreationSHA, st.worktrees["mer-1"][0].CreationSHA, tc.wantSHA)
			}
		})
	}
}

type blockedPreparationWorkspace struct {
	*fakeWorkspace
	mu            sync.Mutex
	calls         int
	firstEntered  chan struct{}
	secondEntered chan struct{}
	releaseFirst  chan struct{}
	// releaseSecond, when set, holds the second Create after it has entered.
	releaseSecond chan struct{}
}

func (w *blockedPreparationWorkspace) Create(ctx context.Context, cfg ports.WorkspaceConfig) (ports.WorkspaceInfo, error) {
	w.mu.Lock()
	w.calls++
	call := w.calls
	w.mu.Unlock()
	switch call {
	case 1:
		close(w.firstEntered)
		<-w.releaseFirst
	case 2:
		close(w.secondEntered)
		if w.releaseSecond != nil {
			<-w.releaseSecond
		}
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.fakeWorkspace.Create(ctx, cfg)
}

// Speculative worktrees for one project are created in parallel: they share
// the project gate, which only excludes restore and cleanup.
func TestTaskPreparationsInOneProjectCreateWorktreesInParallel(t *testing.T) {
	t.Parallel()

	m, st, _, base := newManager()
	ws := &blockedPreparationWorkspace{
		fakeWorkspace: base, firstEntered: make(chan struct{}), secondEntered: make(chan struct{}),
		releaseFirst: make(chan struct{}), releaseSecond: make(chan struct{}),
	}
	m.workspace = ws
	deferred := deferredBackground(m)
	project := st.projects["mer"]
	first, err := m.PrepareTaskWorkspace(context.Background(), project)
	if err != nil {
		t.Fatal(err)
	}
	second, err := m.PrepareTaskWorkspace(context.Background(), project)
	if err != nil {
		t.Fatal(err)
	}
	firstDone := make(chan struct{})
	go func() { (*deferred)[0](); close(firstDone) }()
	<-ws.firstEntered
	secondDone := make(chan struct{})
	go func() { (*deferred)[1](); close(secondDone) }()
	select {
	case <-ws.secondEntered:
	case <-time.After(5 * time.Second):
		t.Fatal("second worktree creation waited for the first preparation in the same project")
	}
	// Finish them one after the other so the fakes see no concurrent writes.
	close(ws.releaseFirst)
	<-firstDone
	close(ws.releaseSecond)
	<-secondDone
	if err := m.CancelTaskPreparation(context.Background(), first); err != nil {
		t.Fatal(err)
	}
	if err := m.CancelTaskPreparation(context.Background(), second); err != nil {
		t.Fatal(err)
	}
}

func TestAsyncPreparedSpawnAnswersWhilePreparationOwnsWorkspaceGate(t *testing.T) {
	t.Parallel()

	m, st, _ := newChatManager(&recordingLauncher{})
	ws := &blockedPreparationWorkspace{
		fakeWorkspace: m.workspace.(*fakeWorkspace),
		firstEntered:  make(chan struct{}), secondEntered: make(chan struct{}), releaseFirst: make(chan struct{}),
	}
	m.workspace = ws
	jobs := make(chan func(), 2)
	m.runBackground = func(work func()) { jobs <- work }
	project := st.projects["mer"]
	token, err := m.PrepareTaskWorkspace(context.Background(), project)
	if err != nil {
		t.Fatal(err)
	}
	prepDone := make(chan struct{})
	go func() { (<-jobs)(); close(prepDone) }()
	<-ws.firstEntered
	result := make(chan error, 1)
	go func() {
		cfg := asyncChatSpawnConfig("do the thing")
		cfg.TaskPreparation = token
		_, _, _, err := m.Spawn(context.Background(), cfg)
		result <- err
	}()
	answeredBeforeGit := false
	select {
	case err := <-result:
		if err != nil {
			t.Fatalf("async prepared spawn: %v", err)
		}
		answeredBeforeGit = true
	case <-time.After(500 * time.Millisecond):
	}
	close(ws.releaseFirst)
	<-prepDone
	if !answeredBeforeGit {
		if err := <-result; err != nil {
			t.Fatal(err)
		}
		t.Fatal("async Start Task waited for speculative git work to finish")
	}
	(<-jobs)()
	if ws.calls != 1 {
		t.Fatalf("worktree creates = %d, want only the prepared worktree", ws.calls)
	}
}

func TestClaimedPreparationRollsBackWhenChatQueueFails(t *testing.T) {
	t.Parallel()

	launcher := &recordingLauncher{queueErr: errors.New("queue unavailable")}
	m, st, _ := newChatManager(launcher)
	m.runBackground = func(work func()) { work() }
	ws := m.workspace.(*fakeWorkspace)

	token, err := m.PrepareTaskWorkspace(context.Background(), st.projects[string(chatTestProject)])
	if err != nil {
		t.Fatal(err)
	}
	cfg := asyncChatSpawnConfig("do the thing")
	cfg.TaskPreparation = token
	if _, _, _, err := m.Spawn(context.Background(), cfg); err == nil {
		t.Fatal("spawn succeeded despite queue failure")
	}
	if _, ok := st.sessions["mer-1"]; ok {
		t.Fatal("failed prepared spawn left its session row")
	}
	if ws.destroyed != 1 {
		t.Fatalf("destroy calls = %d, want 1", ws.destroyed)
	}
}
