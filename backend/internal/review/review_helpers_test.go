package review

import (
	"context"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
	"tallpine.eu/tallpine/backend/internal/storage/sqlite"
	"tallpine.eu/tallpine/backend/internal/storage/sqlite/sqlitetest"
)

// --- fakes ---

type fakeStore struct {
	undispatchedBatches   map[string]bool // Chat batches whose prompt the provider never accepted
	review                *domain.Review
	reviews               map[domain.ReviewerHarness]domain.Review
	runs                  []domain.ReviewRun
	listAllReviewRunHits  int
	agentSessionUpdates   []struct{ id, agentSessionID string }
	reviewerConfigUpdates []struct {
		sessionID domain.SessionID
		harness   domain.ReviewerHarness
		config    domain.AgentConfig
	}
	upsertErr     error
	upsertErrCall int
	upsertCalls   int
	// insertErr, when set, makes the next InsertReviewRun model a concurrent
	// writer that already recorded a run for this commit: it records that
	// winner (so a follow-up GetReviewRunBySessionAndSHA finds it) and returns
	// insertErr instead of recording the caller's run.
	insertErr              error
	insertErrWinnerAtFront bool
	recoverableReviews     []domain.Review
	recoverableReviewsErr  error
	recoveryErrors         map[string]string
	settledReviewIDs       []string
}

func (f *fakeStore) UpsertReview(_ context.Context, r domain.Review) error {
	f.upsertCalls++
	if f.upsertErr != nil && f.upsertCalls == f.upsertErrCall {
		return f.upsertErr
	}
	cp := r
	f.review = &cp
	if f.reviews == nil {
		f.reviews = make(map[domain.ReviewerHarness]domain.Review)
	}
	if existing, ok := f.reviews[r.Harness]; ok {
		cp.ID = existing.ID
		cp.CreatedAt = existing.CreatedAt
		if cp.AgentSessionID == "" {
			cp.AgentSessionID = existing.AgentSessionID
		}
		if cp.ReviewerLaunchID == "" {
			cp.ReviewerLaunchID = existing.ReviewerLaunchID
		}
		if cp.ReviewerActivityState == "" {
			cp.ReviewerActivityState = existing.ReviewerActivityState
		}
		// Mirrors the SQL upsert: updated_at never goes backwards.
		if existing.UpdatedAt.After(cp.UpdatedAt) {
			cp.UpdatedAt = existing.UpdatedAt
		}
		f.review = &cp
	}
	f.reviews[r.Harness] = cp
	return nil
}
func (f *fakeStore) SetReviewInterfaceMode(_ context.Context, id string, mode domain.ReviewerInterfaceMode, _ time.Time) (bool, error) {
	updated := false
	for harness, review := range f.reviews {
		if review.ID != id {
			continue
		}
		review.InterfaceMode = mode
		if mode == domain.ReviewerInterfaceChat {
			review.ReviewerHandleID = ""
			review.ControllerGeneration = ""
		} else {
			review.ProviderConversationID = ""
		}
		f.reviews[harness] = review
		f.review = &review
		updated = true
	}
	if !updated && f.review != nil && f.review.ID == id {
		f.review.InterfaceMode = mode
		if mode == domain.ReviewerInterfaceChat {
			f.review.ReviewerHandleID = ""
			f.review.ControllerGeneration = ""
		} else {
			f.review.ProviderConversationID = ""
		}
		updated = true
	}
	return updated, nil
}
func (f *fakeStore) SettleReviewChatWork(_ context.Context, reviewID string, _ time.Time) error {
	f.settledReviewIDs = append(f.settledReviewIDs, reviewID)
	for harness, review := range f.reviews {
		if review.ID == reviewID {
			review.ControllerGeneration = ""
			f.reviews[harness] = review
			f.review = &review
		}
	}
	return nil
}
func (f *fakeStore) RestoreReviewLaunchState(_ context.Context, review domain.Review, _ time.Time) (bool, error) {
	if f.review == nil || f.review.ID != review.ID {
		return false, nil
	}
	cp := review
	f.review = &cp
	f.reviews[review.Harness] = cp
	return true, nil
}
func (f *fakeStore) mutateReview(harness domain.ReviewerHarness, fn func(*domain.Review)) {
	if review, ok := f.reviews[harness]; ok {
		fn(&review)
		f.reviews[harness] = review
		f.review = &review
		return
	}
	if f.review != nil && f.review.Harness == harness {
		fn(f.review)
	}
}
func (f *fakeStore) SetSessionReviewerConfig(_ context.Context, id domain.SessionID, harness domain.ReviewerHarness, config domain.AgentConfig, _ time.Time) (bool, error) {
	f.reviewerConfigUpdates = append(f.reviewerConfigUpdates, struct {
		sessionID domain.SessionID
		harness   domain.ReviewerHarness
		config    domain.AgentConfig
	}{sessionID: id, harness: harness, config: config})
	return true, nil
}
func (f *fakeStore) GetReviewBySession(_ context.Context, _ domain.SessionID) (domain.Review, bool, error) {
	if f.review == nil {
		return domain.Review{}, false, nil
	}
	return *f.review, true, nil
}
func (f *fakeStore) GetReviewBySessionAndHarness(_ context.Context, _ domain.SessionID, harness domain.ReviewerHarness) (domain.Review, bool, error) {
	if f.reviews != nil {
		review, ok := f.reviews[harness]
		return review, ok, nil
	}
	if f.review != nil && f.review.Harness == harness {
		return *f.review, true, nil
	}
	return domain.Review{}, false, nil
}
func (f *fakeStore) ListReviewsBySession(_ context.Context, _ domain.SessionID) ([]domain.Review, error) {
	if f.reviews != nil {
		out := make([]domain.Review, 0, len(f.reviews))
		for _, review := range f.reviews {
			out = append(out, review)
		}
		return out, nil
	}
	if f.review == nil {
		return nil, nil
	}
	return []domain.Review{*f.review}, nil
}
func (f *fakeStore) ClearReviewerHandle(_ context.Context, id domain.SessionID) error {
	if f.review != nil && f.review.SessionID == id {
		f.review.ReviewerHandleID = ""
	}
	for harness, review := range f.reviews {
		if review.SessionID == id {
			review.ReviewerHandleID = ""
			f.reviews[harness] = review
		}
	}
	return nil
}
func (f *fakeStore) ReviewBatchDispatched(_ context.Context, _, batchID string) (bool, error) {
	return !f.undispatchedBatches[batchID], nil
}

func (f *fakeStore) ClearReviewerHandleByHarness(_ context.Context, _ domain.SessionID, harness domain.ReviewerHarness) error {
	if f.review != nil && f.review.Harness == harness {
		f.review.ReviewerHandleID = ""
	}
	if f.reviews != nil {
		review, ok := f.reviews[harness]
		if !ok {
			return nil
		}
		review.ReviewerHandleID = ""
		f.reviews[harness] = review
	}
	return nil
}
func (f *fakeStore) SetReviewRunFocus(_ context.Context, id, focus string, author domain.ReviewFocusAuthor) error {
	for i := range f.runs {
		if f.runs[i].ID == id {
			f.runs[i].Focus, f.runs[i].FocusAuthor = focus, author
		}
	}
	return nil
}

func (f *fakeStore) InsertReviewRun(_ context.Context, r domain.ReviewRun) error {
	if f.insertErr != nil {
		winner := r
		winner.ID = "winner-" + r.ID
		if f.insertErrWinnerAtFront {
			f.runs = append([]domain.ReviewRun{winner}, f.runs...)
		} else {
			f.runs = append(f.runs, winner)
		}
		return f.insertErr
	}
	// Mirrors idx_review_run_session_pr_sha_harness. Harness is part of the key so
	// a second reviewer on the same commit is a distinct pass, not a duplicate.
	for _, existing := range f.runs {
		if existing.SessionID == r.SessionID &&
			existing.PRURL == r.PRURL &&
			existing.TargetSHA == r.TargetSHA &&
			existing.Harness == r.Harness &&
			existing.TargetSHA != "" &&
			existing.Status == domain.ReviewRunRunning &&
			existing.Verdict == domain.VerdictNone {
			return domain.ErrDuplicateReviewRun
		}
	}
	f.runs = append(f.runs, r)
	return nil
}
func (f *fakeStore) UpdateReviewAgentSessionID(_ context.Context, id, agentSessionID string) (bool, error) {
	f.agentSessionUpdates = append(f.agentSessionUpdates, struct{ id, agentSessionID string }{id: id, agentSessionID: agentSessionID})
	if f.review != nil && f.review.ID == id {
		f.review.AgentSessionID = agentSessionID
	}
	for harness, review := range f.reviews {
		if review.ID == id {
			review.AgentSessionID = agentSessionID
			f.reviews[harness] = review
		}
	}
	return true, nil
}

func (f *fakeStore) UpdateReviewRunResult(_ context.Context, id string, status domain.ReviewRunStatus, verdict domain.ReviewVerdict, body, githubReviewID string, autoInjectReview bool) (bool, error) {
	for i := range f.runs {
		if f.runs[i].ID == id {
			if f.runs[i].Status != domain.ReviewRunRunning {
				return false, nil
			}
			f.runs[i].Status = status
			f.runs[i].Verdict = verdict
			f.runs[i].Body = body
			f.runs[i].GithubReviewID = githubReviewID
			f.runs[i].AutoInjectReview = autoInjectReview
			return true, nil
		}
	}
	return false, nil
}
func (f *fakeStore) SupersedeStaleRunningReviewRuns(_ context.Context, sessionID domain.SessionID, prURL, targetSHA, body string) (int64, error) {
	var n int64
	for i := range f.runs {
		if f.runs[i].SessionID == sessionID && f.runs[i].PRURL == prURL && f.runs[i].TargetSHA != targetSHA && f.runs[i].Status == domain.ReviewRunRunning && f.runs[i].Verdict == domain.VerdictNone {
			f.runs[i].Status = domain.ReviewRunFailed
			f.runs[i].Body = body
			n++
		}
	}
	return n, nil
}
func (f *fakeStore) CancelRunningReviewRunsBySession(_ context.Context, sessionID domain.SessionID, body string) (int64, error) {
	var n int64
	for i := range f.runs {
		if f.runs[i].SessionID == sessionID && f.runs[i].Status == domain.ReviewRunRunning && f.runs[i].Verdict == domain.VerdictNone {
			f.runs[i].Status = domain.ReviewRunCancelled
			f.runs[i].Body = body
			n++
		}
	}
	return n, nil
}
func (f *fakeStore) CancelRunningReviewRunsBySessionAndHarness(_ context.Context, sessionID domain.SessionID, harness domain.ReviewerHarness, body string) (int64, error) {
	var n int64
	for i := range f.runs {
		if f.runs[i].SessionID == sessionID && (f.runs[i].Harness == harness || f.runs[i].Harness == "") && f.runs[i].Status == domain.ReviewRunRunning && f.runs[i].Verdict == domain.VerdictNone {
			f.runs[i].Status = domain.ReviewRunCancelled
			f.runs[i].Body = body
			n++
		}
	}
	return n, nil
}
func (f *fakeStore) GetReviewRun(_ context.Context, id string) (domain.ReviewRun, bool, error) {
	for _, r := range f.runs {
		if r.ID == id {
			return r, true, nil
		}
	}
	return domain.ReviewRun{}, false, nil
}
func (f *fakeStore) GetReviewRunBySessionPRAndSHA(_ context.Context, sessionID domain.SessionID, prURL, sha string) (domain.ReviewRun, bool, error) {
	for i := len(f.runs) - 1; i >= 0; i-- {
		if f.runs[i].SessionID == sessionID && f.runs[i].PRURL == prURL && f.runs[i].TargetSHA == sha {
			return f.runs[i], true, nil
		}
	}
	return domain.ReviewRun{}, false, nil
}
func (f *fakeStore) GetReviewRunBySessionPRSHAAndHarness(_ context.Context, sessionID domain.SessionID, prURL, sha string, harness domain.ReviewerHarness) (domain.ReviewRun, bool, error) {
	for i := len(f.runs) - 1; i >= 0; i-- {
		if f.runs[i].SessionID == sessionID && f.runs[i].PRURL == prURL && f.runs[i].TargetSHA == sha && f.runs[i].Harness == harness {
			return f.runs[i], true, nil
		}
	}
	return domain.ReviewRun{}, false, nil
}
func (f *fakeStore) ListReviewRunsBySession(_ context.Context, _ domain.SessionID) ([]domain.ReviewRun, error) {
	f.listAllReviewRunHits++
	return f.runs, nil
}
func (f *fakeStore) ListRunningReviewRunsBySession(_ context.Context, sessionID domain.SessionID) ([]domain.ReviewRun, error) {
	out := make([]domain.ReviewRun, 0)
	for _, run := range f.runs {
		if run.SessionID == sessionID && run.Status == domain.ReviewRunRunning && run.Verdict == domain.VerdictNone {
			out = append(out, run)
		}
	}
	return out, nil
}

func (f *fakeStore) ListRecoverableChatReviews(context.Context) ([]domain.Review, error) {
	return f.recoverableReviews, f.recoverableReviewsErr
}

func (f *fakeStore) RecordReviewChatControllerError(_ context.Context, id, message string, _ time.Time) (bool, error) {
	if f.recoveryErrors == nil {
		f.recoveryErrors = make(map[string]string)
	}
	f.recoveryErrors[id] = message
	return true, nil
}

type fakeSessions struct {
	rec domain.SessionRecord
	ok  bool
}

func (f fakeSessions) GetSession(_ context.Context, _ domain.SessionID) (domain.SessionRecord, bool, error) {
	return f.rec, f.ok, nil
}

type fakePRs struct{ prs []domain.PullRequest }

func (f fakePRs) ListPRsBySession(_ context.Context, _ domain.SessionID) ([]domain.PullRequest, error) {
	return f.prs, nil
}

type chatReviewAdapter struct{}

func (chatReviewAdapter) ReviewCommand(context.Context, ports.ReviewInvocation) (ports.ReviewCommandSpec, error) {
	return ports.ReviewCommandSpec{}, nil
}
func (chatReviewAdapter) ReviewMessage(_ context.Context, inv ports.ReviewInvocation) (string, error) {
	return inv.Prompt, nil
}
func (chatReviewAdapter) ReviewChatHarness() domain.AgentHarness { return domain.HarnessCodex }

type singleReviewerResolver struct{ reviewer ports.Reviewer }

func (r singleReviewerResolver) Reviewer(domain.ReviewerHarness) (ports.Reviewer, bool) {
	return r.reviewer, true
}

type sqliteReviewChatController struct {
	store   *sqlite.Store
	started *ReviewerChatStart
}

func (c sqliteReviewChatController) SupportsReviewChat(domain.AgentHarness) bool { return true }
func (c sqliteReviewChatController) PreflightReviewChat(context.Context, domain.AgentHarness) error {
	return nil
}
func (c sqliteReviewChatController) StartReviewChat(ctx context.Context, cfg ReviewerChatStart) (string, error) {
	if c.started != nil {
		*c.started = cfg
	}
	_, err := c.store.CreateReviewConversation(ctx, "review-conversation", cfg.ReviewID, cfg.ProjectID, cfg.WorkerID, time.Now().UTC())
	return "provider-conversation", err
}
func (c sqliteReviewChatController) RestoreReviewChat(ctx context.Context, cfg ReviewerChatStart) (string, error) {
	return c.StartReviewChat(ctx, cfg)
}
func (sqliteReviewChatController) SendReviewChat(context.Context, string, string, string) error {
	return nil
}
func (sqliteReviewChatController) ReviewChatAlive(string) bool                       { return true }
func (sqliteReviewChatController) InterruptReviewChat(context.Context, string) error { return nil }
func (sqliteReviewChatController) StopReviewChat(context.Context, string) error      { return nil }

type fakeLauncher struct {
	preflightWorker  domain.SessionID
	interfaceMode    domain.ReviewerInterfaceMode
	handle           string
	agentSessionID   string
	launchID         string
	alive            bool
	reusable         bool
	reusableSet      bool
	spawnErr         error
	notifyErr        error
	spawned          bool
	restored         bool
	spawnCount       int
	notified         bool
	cancelled        bool
	cancelErr        error
	aliveErr         error
	gotSpec          LaunchSpec
	gotHandle        string
	cancelledHandle  string
	cancelledHarness domain.ReviewerHarness
	destroyed        bool
	destroyedHandle  string
	destroyErr       error
	destroyErrCall   int
	destroyCalls     int
	specs            []LaunchSpec
	handles          []string
	aliveChecked     bool
	preflightErr     error
	preflighted      bool
	restoreFallback  bool
	spawnStarted     chan struct{}
	unblockSpawn     <-chan struct{}
	destroyCalled    chan string
	onSpawn          func(LaunchSpec)
	onRestore        func(LaunchSpec)
	onNotify         func(string, LaunchSpec)
}

func (f *fakeLauncher) InterfaceMode(domain.ReviewerHarness) domain.ReviewerInterfaceMode {
	if f.interfaceMode == "" {
		return domain.ReviewerInterfaceTUI
	}
	return f.interfaceMode
}

func (f *fakeLauncher) Spawn(_ context.Context, spec LaunchSpec) (LaunchResult, error) {
	f.spawned = true
	f.spawnCount++
	f.gotSpec = spec
	f.specs = append(f.specs, spec)
	if f.onSpawn != nil {
		f.onSpawn(spec)
	}
	if f.spawnStarted != nil {
		close(f.spawnStarted)
	}
	if f.unblockSpawn != nil {
		<-f.unblockSpawn
	}
	if f.spawnErr != nil {
		return LaunchResult{}, f.spawnErr
	}
	if f.launchID == "" {
		f.launchID = spec.LaunchID
	}
	return LaunchResult{HandleID: f.handle, LaunchID: f.launchID, AgentSessionID: f.agentSessionID}, nil
}
func (f *fakeLauncher) RestoreTerminal(_ context.Context, spec LaunchSpec) (LaunchResult, error) {
	f.restored = true
	f.gotSpec = spec
	f.specs = append(f.specs, spec)
	if f.onRestore != nil {
		f.onRestore(spec)
	}
	if f.spawnErr != nil {
		return LaunchResult{}, f.spawnErr
	}
	if f.launchID == "" {
		f.launchID = spec.LaunchID
	}
	return LaunchResult{HandleID: f.handle, LaunchID: f.launchID, AgentSessionID: f.agentSessionID, NativeResumed: !f.restoreFallback}, nil
}
func (f *fakeLauncher) Notify(_ context.Context, handleID string, spec LaunchSpec) error {
	f.notified = true
	f.gotHandle = handleID
	f.gotSpec = spec
	f.handles = append(f.handles, handleID)
	f.specs = append(f.specs, spec)
	if f.onNotify != nil {
		f.onNotify(handleID, spec)
	}
	return f.notifyErr
}
func (f *fakeLauncher) Alive(_ context.Context, _, _ string) (bool, error) {
	f.aliveChecked = true
	return f.alive || f.spawned || f.restored, f.aliveErr
}
func (f *fakeLauncher) Reusable(domain.ReviewerHarness) bool {
	if f.reusableSet {
		return f.reusable
	}
	return true
}
func (f *fakeLauncher) Cancel(_ context.Context, handleID string, harness domain.ReviewerHarness) error {
	f.cancelled = true
	f.cancelledHandle = handleID
	f.cancelledHarness = harness
	return f.cancelErr
}
func (f *fakeLauncher) Destroy(_ context.Context, handleID string) error {
	f.destroyed = true
	f.destroyedHandle = handleID
	f.destroyCalls++
	if f.destroyCalled != nil {
		f.destroyCalled <- handleID
	}
	if f.destroyErr != nil && (f.destroyErrCall == 0 || f.destroyErrCall == f.destroyCalls) {
		return f.destroyErr
	}
	return nil
}
func (f *fakeLauncher) Preflight(_ context.Context, workerID domain.SessionID, _ domain.ReviewerHarness, _ string, _ ...domain.ReviewerInterfaceMode) error {
	f.preflighted = true
	f.preflightWorker = workerID
	return f.preflightErr
}

func liveWorker() domain.SessionRecord {
	return domain.SessionRecord{
		ID:                "mer-1",
		ProjectID:         "mer",
		Kind:              domain.KindWorker,
		Harness:           domain.HarnessClaudeCode,
		Metadata:          domain.SessionMetadata{WorkspacePath: "/ws/mer-1"},
		AutoReviewEnabled: true,
		AutoInjectReview:  true,
		Activity: domain.Activity{
			State:          domain.ActivityIdle,
			LastActivityAt: time.Unix(-60, 0).UTC(),
		},
	}
}

func newEngineForTest(store Store, sessions Sessions, prs PRs, projects Projects, launcher Launcher) *Engine {
	ids := 0
	return New(Deps{
		Store: store, Sessions: sessions, PRs: prs, Projects: projects, Launcher: launcher,
		Clock: func() time.Time { return time.Unix(0, 0).UTC() },
		NewID: func() string { ids++; return "id-" + string(rune('0'+ids)) },
	})
}

func prAt(sha string) fakePRs {
	return fakePRs{prs: []domain.PullRequest{{URL: "https://github.com/o/r/pull/1", Number: 1, HeadSHA: sha}}}
}

func newSQLiteReviewStore(t *testing.T) *sqlite.Store {
	t.Helper()
	return sqlitetest.MustOpen(t)
}

func seedReviewWorker(t *testing.T, st *sqlite.Store, worker domain.SessionRecord) {
	t.Helper()
	ctx := context.Background()
	if err := st.UpsertProject(ctx, domain.ProjectRecord{
		ID:           string(worker.ProjectID),
		Path:         "/tmp/" + string(worker.ProjectID),
		RegisteredAt: time.Now().UTC().Truncate(time.Second),
	}); err != nil {
		t.Fatalf("seed project %s: %v", worker.ProjectID, err)
	}
	if _, err := st.CreateSession(ctx, worker); err != nil {
		t.Fatalf("create worker session: %v", err)
	}
}
