package sessionmanager

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/storage/sqlite"
)

type fakeStore struct {
	upsertWTHook                       func(domain.SessionWorktreeRecord) error // optional per-row failure injection
	lanes                              map[domain.SessionID]domain.SessionLane
	policyMu                           sync.Mutex
	policyRecords                      map[domain.SessionID][]byte
	exitMu                             sync.Mutex
	exitReasons                        map[domain.SessionID]domain.AgentExitReason
	cleanupMu                          sync.Mutex
	cleanupFacts                       map[domain.SessionID]domain.SessionCleanupRecord
	sessions                           map[domain.SessionID]domain.SessionRecord
	pr                                 map[domain.SessionID]domain.PRFacts
	projects                           map[string]domain.ProjectRecord
	conversations                      map[domain.SessionID]domain.ConversationRecord
	workspaceRepo                      map[string][]domain.WorkspaceRepoRecord
	num                                int
	deleteErr                          error
	upsertWTErr                        error
	listAllErr                         error
	getProjectErr                      error
	getSessionErr                      error
	updateSessionErr                   error
	hibernationCASConflicts            int
	updateBrowserCapabilityVerifierErr error
	deletePrepErr                      error

	commitClientRequestErr error
	createClientRequestErr error
	promoteTaskErr         error
	// worktrees maps session ID to its saved worktree rows (shutdown-saved marker).
	worktrees map[domain.SessionID][]domain.SessionWorktreeRecord
	// sharedLog, when non-nil, receives an ordered call entry for each
	// UpsertSessionWorktree invocation so ordering tests can compare across fakes.
	sharedLog *[]string
}

func newFakeStore() *fakeStore {
	return &fakeStore{
		sessions:      map[domain.SessionID]domain.SessionRecord{},
		pr:            map[domain.SessionID]domain.PRFacts{},
		projects:      map[string]domain.ProjectRecord{},
		conversations: map[domain.SessionID]domain.ConversationRecord{},
		workspaceRepo: map[string][]domain.WorkspaceRepoRecord{},
		worktrees:     map[domain.SessionID][]domain.SessionWorktreeRecord{},
	}
}
func (f *fakeStore) GetProject(_ context.Context, id string) (domain.ProjectRecord, bool, error) {
	if f.getProjectErr != nil {
		return domain.ProjectRecord{}, false, f.getProjectErr
	}
	r, ok := f.projects[id]
	return r, ok, nil
}
func (f *fakeStore) ListWorkspaceRepos(_ context.Context, projectID string) ([]domain.WorkspaceRepoRecord, error) {
	return f.workspaceRepo[projectID], nil
}
func (f *fakeStore) CreateSession(_ context.Context, rec domain.SessionRecord) (domain.SessionRecord, error) {
	f.num++
	prefix := string(rec.ProjectID)
	if prefix == "" {
		prefix = "standalone"
	}
	rec.ID = domain.SessionID(fmt.Sprintf("%s-%d", prefix, f.num))
	f.sessions[rec.ID] = rec
	if rec.Lane != (domain.SessionLane{}) {
		if f.lanes == nil {
			f.lanes = map[domain.SessionID]domain.SessionLane{}
		}
		f.lanes[rec.ID] = rec.Lane
	}
	return rec, nil
}
func (f *fakeStore) CreateAutomationSession(ctx context.Context, rec domain.SessionRecord) (domain.SessionRecord, bool, error) {
	for _, existing := range f.sessions {
		if existing.AutomationRunID != nil && rec.AutomationRunID != nil && *existing.AutomationRunID == *rec.AutomationRunID {
			return existing, false, nil
		}
	}
	created, err := f.CreateSession(ctx, rec)
	return created, err == nil, err
}
func (f *fakeStore) CreateClientRequestSession(ctx context.Context, rec domain.SessionRecord) (domain.SessionRecord, bool, error) {
	if f.createClientRequestErr != nil {
		err := f.createClientRequestErr
		f.createClientRequestErr = nil
		return domain.SessionRecord{}, false, err
	}
	if existing, found, err := f.GetSessionByClientRequestID(ctx, rec.ClientRequestID); err != nil || found {
		return existing, false, err
	}
	created, err := f.CreateSession(ctx, rec)
	return created, err == nil, err
}
func (f *fakeStore) GetSessionByClientRequestID(_ context.Context, id string) (domain.SessionRecord, bool, error) {
	for _, rec := range f.sessions {
		if id != "" && rec.ClientRequestID == id {
			return rec, true, nil
		}
	}
	return domain.SessionRecord{}, false, nil
}
func (f *fakeStore) CommitClientRequestSession(_ context.Context, id domain.SessionID) error {
	if f.commitClientRequestErr != nil {
		return f.commitClientRequestErr
	}
	rec := f.sessions[id]
	rec.ClientRequestCommitted = true
	f.sessions[id] = rec
	return nil
}
func (f *fakeStore) RenameSessionIfDisplayName(_ context.Context, id domain.SessionID, current, name string, at time.Time) (bool, error) {
	rec, ok := f.sessions[id]
	if !ok || rec.DisplayName != current {
		return false, nil
	}
	rec.DisplayName, rec.UpdatedAt = name, at
	f.sessions[id] = rec
	return true, nil
}

func (f *fakeStore) UpdateSession(_ context.Context, rec domain.SessionRecord) error {
	if f.updateSessionErr != nil {
		return f.updateSessionErr
	}
	// Like the real store, a full-row update never writes the title,
	// artifact_dir, session_output_type, runtime_released_launch_id or branch
	// naming facts; only their narrow writes do. Nor does it put back a
	// renamed task's temporary branch.
	if existing, ok := f.sessions[rec.ID]; ok {
		rec.DisplayName = existing.DisplayName
		rec.Metadata.ArtifactDir = existing.Metadata.ArtifactDir
		rec.OutputType = existing.OutputType
		rec.Metadata.RuntimeReleasedLaunchID = existing.Metadata.RuntimeReleasedLaunchID
		rec.BranchNaming, rec.TemporaryBranch = existing.BranchNaming, existing.TemporaryBranch
		if existing.TemporaryBranch != "" && rec.Metadata.Branch == existing.TemporaryBranch {
			rec.Metadata.Branch = existing.Metadata.Branch
		}
	}
	f.sessions[rec.ID] = rec
	return nil
}
func (f *fakeStore) SetSessionHibernated(_ context.Context, id domain.SessionID, revision int64, at *time.Time) (bool, error) {
	rec, ok := f.sessions[id]
	if !ok || rec.Revision != revision || rec.IsTerminated {
		return false, nil
	}
	if f.hibernationCASConflicts > 0 {
		f.hibernationCASConflicts--
		rec.Revision++
		f.sessions[id] = rec
		return false, nil
	}
	rec.HibernatedAt = at
	rec.Revision++
	f.sessions[id] = rec
	return true, nil
}
func (f *fakeStore) UpdateSessionArtifactOutput(_ context.Context, id domain.SessionID, artifactDir string, outputType domain.SessionOutputType) (bool, error) {
	if f.updateSessionErr != nil {
		return false, f.updateSessionErr
	}
	rec, ok := f.sessions[id]
	if !ok {
		return false, nil
	}
	rec.Metadata.ArtifactDir = artifactDir
	rec.OutputType = outputType
	f.sessions[id] = rec
	return true, nil
}
func (f *fakeStore) SetSessionRuntimeReleased(_ context.Context, id domain.SessionID, launchID string) (bool, error) {
	rec, ok := f.sessions[id]
	if !ok || rec.Metadata.RuntimeLaunchID != launchID {
		return false, nil
	}
	rec.Metadata.RuntimeReleasedLaunchID = launchID
	f.sessions[id] = rec
	return true, nil
}
func (f *fakeStore) UpdateSessionModel(_ context.Context, id domain.SessionID, model string) (bool, error) {
	if f.updateSessionErr != nil {
		return false, f.updateSessionErr
	}
	rec, ok := f.sessions[id]
	if !ok {
		return false, nil
	}
	rec.Metadata.Model = model
	f.sessions[id] = rec
	return true, nil
}

func (f *fakeStore) SetSessionProvisionedWorkspace(_ context.Context, id domain.SessionID, branch, workspacePath, workspaceRepoPath string, now time.Time) (bool, error) {
	rec, ok := f.sessions[id]
	canPublish := rec.ProvisionState == domain.SessionProvisionProvisioning && !rec.IsTerminated ||
		rec.ProvisionState == domain.SessionProvisionFailed && (rec.Metadata.WorkspacePath == "" || rec.Metadata.WorkspacePath == workspacePath)
	if !ok || !canPublish {
		return false, nil
	}
	rec.Metadata.Branch = branch
	rec.Metadata.WorkspacePath = workspacePath
	rec.Metadata.WorkspaceRepoPath = workspaceRepoPath
	rec.UpdatedAt = now
	f.sessions[id] = rec
	return true, nil
}

func (f *fakeStore) SetSessionTaskBranch(_ context.Context, id domain.SessionID, expectedBranch, branch string, repoBranches map[string]string, now time.Time) (bool, error) {
	rec, ok := f.sessions[id]
	if !ok || rec.Metadata.Branch != expectedBranch {
		return false, nil
	}
	if branch != expectedBranch {
		rec.TemporaryBranch = expectedBranch
	}
	rec.Metadata.Branch, rec.BranchNaming = branch, false
	rec.UpdatedAt = now
	f.sessions[id] = rec
	for i, row := range f.worktrees[id] {
		if repoBranch, ok := repoBranches[row.RepoName]; ok {
			f.worktrees[id][i].Branch = repoBranch
		}
	}
	return true, nil
}

func (f *fakeStore) SetSessionBranchNaming(_ context.Context, id domain.SessionID, naming bool) error {
	if rec, ok := f.sessions[id]; ok {
		rec.BranchNaming = naming
		f.sessions[id] = rec
	}
	return nil
}

func (f *fakeStore) ClearSessionBranchNaming(context.Context) error {
	for id, rec := range f.sessions {
		rec.BranchNaming = false
		f.sessions[id] = rec
	}
	return nil
}

func (f *fakeStore) SetTaskPreparationBase(_ context.Context, id domain.SessionID, baseSHA, baseRef string) (bool, error) {
	rec, ok := f.sessions[id]
	if !ok || !rec.IsTaskPreparation || rec.IsTerminated || rec.ProvisionState != domain.SessionProvisionProvisioning {
		return false, nil
	}
	rec.Metadata.DiffBaseSHA = baseSHA
	rec.Metadata.DiffBaseRef = baseRef
	f.sessions[id] = rec
	return true, nil
}

func (f *fakeStore) SetSessionProvisionState(_ context.Context, id domain.SessionID, state domain.SessionProvisionState, message string, now time.Time) (bool, error) {
	rec, ok := f.sessions[id]
	if !ok {
		return false, nil
	}
	rec.ProvisionState = state
	rec.ProvisionError = message
	rec.UpdatedAt = now
	f.sessions[id] = rec
	return true, nil
}

func (f *fakeStore) SetSessionProvisionSteps(_ context.Context, id domain.SessionID, steps []domain.SessionProvisionStep, now time.Time) error {
	rec, ok := f.sessions[id]
	if !ok {
		return nil
	}
	rec.ProvisionSteps = append([]domain.SessionProvisionStep(nil), steps...)
	rec.UpdatedAt = now
	f.sessions[id] = rec
	return nil
}

func (f *fakeStore) PromoteTaskPreparation(_ context.Context, id domain.SessionID, rec domain.SessionRecord) (bool, error) {
	if f.promoteTaskErr != nil {
		err := f.promoteTaskErr
		f.promoteTaskErr = nil
		return false, err
	}
	current, ok := f.sessions[id]
	if !ok || !current.IsTaskPreparation {
		return false, nil
	}
	rec.ID = id
	rec.Metadata.Branch = current.Metadata.Branch
	rec.Metadata.WorkspacePath = current.Metadata.WorkspacePath
	rec.Metadata.WorkspaceRepoPath = current.Metadata.WorkspaceRepoPath
	f.sessions[id] = rec
	return true, nil
}

func (f *fakeStore) DeleteTaskPreparation(_ context.Context, id domain.SessionID) (bool, error) {
	if f.deletePrepErr != nil {
		return false, f.deletePrepErr
	}
	rec, ok := f.sessions[id]
	if !ok || !rec.IsTaskPreparation {
		return false, nil
	}
	delete(f.sessions, id)
	delete(f.worktrees, id)
	return true, nil
}

func (f *fakeStore) UpdateBrowserCapabilityVerifier(_ context.Context, id domain.SessionID, expected domain.SessionControllerOwner, verifier string) (bool, error) {
	if f.updateBrowserCapabilityVerifierErr != nil {
		return false, f.updateBrowserCapabilityVerifierErr
	}
	rec, ok := f.sessions[id]
	if !ok || rec.ControllerOwner() != expected {
		return false, nil
	}
	rec.Metadata.BrowserCapabilityVerifier = verifier
	f.sessions[id] = rec
	return true, nil
}
func (f *fakeStore) RecordSessionLatestUserPrompt(_ context.Context, id domain.SessionID, prompt string, updatedAt time.Time) (bool, error) {
	rec, ok := f.sessions[id]
	if !ok || rec.IsTerminated || rec.UpdatedAt.After(updatedAt) {
		return false, nil
	}
	rec.Metadata.LatestUserPrompt = prompt
	rec.Metadata.LatestUserPromptAt = updatedAt
	rec.Metadata.LatestAssistantUpdate = ""
	rec.Metadata.ConversationCheckpointState = domain.ConversationCheckpointLegacy
	rec.Metadata.ConversationCheckpointGeneration = ""
	rec.Metadata.ConversationCheckpointNativeID = ""
	rec.UpdatedAt = updatedAt
	f.sessions[id] = rec
	return true, nil
}
func (f *fakeStore) GetSession(_ context.Context, id domain.SessionID) (domain.SessionRecord, bool, error) {
	if f.getSessionErr != nil {
		return domain.SessionRecord{}, false, f.getSessionErr
	}
	r, ok := f.sessions[id]
	return r, ok, nil
}
func (f *fakeStore) ConversationForSession(_ context.Context, id domain.SessionID) (domain.ConversationRecord, error) {
	conversation, ok := f.conversations[id]
	if !ok {
		return domain.ConversationRecord{}, domain.ErrNoConversation
	}
	return conversation, nil
}
func (f *fakeStore) ListSessions(_ context.Context, p domain.ProjectID) ([]domain.SessionRecord, error) {
	var out []domain.SessionRecord
	for _, r := range f.sessions {
		if r.ProjectID == p {
			out = append(out, r)
		}
	}
	return out, nil
}
func (f *fakeStore) ListAllSessions(context.Context) ([]domain.SessionRecord, error) {
	if f.listAllErr != nil {
		return nil, f.listAllErr
	}
	var out []domain.SessionRecord
	for _, r := range f.sessions {
		out = append(out, r)
	}
	return out, nil
}
func (f *fakeStore) ListLiveSessions(context.Context) ([]domain.SessionRecord, error) {
	if f.listAllErr != nil {
		return nil, f.listAllErr
	}
	var out []domain.SessionRecord
	for _, r := range f.sessions {
		if !r.IsTerminated {
			out = append(out, r)
		}
	}
	return out, nil
}
func (f *fakeStore) ListChatHibernationCandidates(ctx context.Context) ([]domain.SessionID, error) {
	records, err := f.ListAllSessions(ctx)
	if err != nil {
		return nil, err
	}
	var ids []domain.SessionID
	for _, rec := range records {
		if rec.EligibleForChatHibernation() {
			ids = append(ids, rec.ID)
		}
	}
	return ids, nil
}
func (f *fakeStore) DeleteSession(_ context.Context, id domain.SessionID) (bool, error) {
	if f.deleteErr != nil {
		return false, f.deleteErr
	}
	rec, ok := f.sessions[id]
	if !ok {
		return false, nil
	}
	// Mirror the sqlite gate: only delete rows still in seed state.
	if rec.IsTerminated || rec.Metadata.WorkspacePath != "" || rec.Metadata.RuntimeHandleID != "" || rec.Metadata.AgentSessionID != "" || rec.Metadata.Prompt != "" ||
		rec.Metadata.LatestUserPrompt != "" || rec.Metadata.LatestAssistantUpdate != "" || rec.Metadata.NativeTranscriptPath != "" {
		return false, nil
	}
	delete(f.sessions, id)
	return true, nil
}
func (f *fakeStore) GetDisplayPRFactsForSession(_ context.Context, id domain.SessionID) (domain.PRFacts, bool, error) {
	if pr := f.pr[id]; pr.URL != "" {
		return pr, true, nil
	}
	return domain.PRFacts{}, false, nil
}
func (f *fakeStore) UpsertSessionWorktree(_ context.Context, row domain.SessionWorktreeRecord) error {
	if f.upsertWTHook != nil {
		if err := f.upsertWTHook(row); err != nil {
			return err
		}
	}
	if f.upsertWTErr != nil {
		return f.upsertWTErr
	}
	if f.sharedLog != nil {
		*f.sharedLog = append(*f.sharedLog, "UpsertSessionWorktree:"+string(row.SessionID))
	}
	rows := f.worktrees[row.SessionID]
	for i, r := range rows {
		if r.RepoName == row.RepoName {
			rows[i] = row
			f.worktrees[row.SessionID] = rows
			return nil
		}
	}
	f.worktrees[row.SessionID] = append(rows, row)
	return nil
}
func (f *fakeStore) ListSessionWorktrees(_ context.Context, id domain.SessionID) ([]domain.SessionWorktreeRecord, error) {
	return f.worktrees[id], nil
}
func (f *fakeStore) DeleteSessionWorktrees(_ context.Context, id domain.SessionID) error {
	if f.sharedLog != nil {
		*f.sharedLog = append(*f.sharedLog, "DeleteSessionWorktrees:"+string(id))
	}
	delete(f.worktrees, id)
	return nil
}

type maxSessionNumStore struct {
	*fakeStore
}

func (s *maxSessionNumStore) CreateSession(_ context.Context, rec domain.SessionRecord) (domain.SessionRecord, error) {
	next := 1
	prefix := string(rec.ProjectID) + "-"
	for id := range s.sessions {
		if !strings.HasPrefix(string(id), prefix) {
			continue
		}
		raw := strings.TrimPrefix(string(id), prefix)
		var num int
		if _, err := fmt.Sscanf(raw, "%d", &num); err == nil && num >= next {
			next = num + 1
		}
	}
	rec.ID = domain.SessionID(fmt.Sprintf("%s-%d", rec.ProjectID, next))
	s.sessions[rec.ID] = rec
	return rec, nil
}

type contextAwareDeleteStore struct {
	*fakeStore
	deleteContextErr error
}

func (s *contextAwareDeleteStore) DeleteSession(ctx context.Context, id domain.SessionID) (bool, error) {
	s.deleteContextErr = ctx.Err()
	if s.deleteContextErr != nil {
		return false, s.deleteContextErr
	}
	return s.fakeStore.DeleteSession(ctx, id)
}

// terminatedOnReReadStore wraps fakeStore and reports the spawned session as
// terminated every time GetSession is called AFTER CreateSession, so the guard
// re-reads a terminated row and suppresses the after-start prompt delivery.
type terminatedOnReReadStore struct {
	*fakeStore
	spawned domain.SessionID
	saw     bool
}

func (s *terminatedOnReReadStore) CreateSession(ctx context.Context, rec domain.SessionRecord) (domain.SessionRecord, error) {
	out, err := s.fakeStore.CreateSession(ctx, rec)
	// fakeStore assigns the "{project}-{n}" id inside CreateSession, so capture
	// it from the returned record.
	s.spawned = out.ID
	s.saw = true
	return out, err
}

func (s *terminatedOnReReadStore) GetSession(ctx context.Context, id domain.SessionID) (domain.SessionRecord, bool, error) {
	// Once spawn created the row, surface it as terminated so the guard's
	// just-in-time re-read sees a dead session and suppresses the write.
	if s.saw && id == s.spawned {
		rec := s.sessions[id]
		rec.IsTerminated = true
		rec.Activity.State = domain.ActivityExited
		return rec, true, nil
	}
	return s.fakeStore.GetSession(ctx, id)
}

type activityProjectionBarrierStore struct {
	*sqlite.Store
	updateEntered chan struct{}
	releaseUpdate chan struct{}
	blockOnce     sync.Once
	barrierMu     sync.Mutex
	skipUpdates   int
}

func (s *activityProjectionBarrierStore) UpdateSessionFromActivitySignal(
	ctx context.Context,
	rec domain.SessionRecord,
	expectedRevision int64,
) (bool, error) {
	s.barrierMu.Lock()
	if s.skipUpdates > 0 {
		s.skipUpdates--
		s.barrierMu.Unlock()
		return s.Store.UpdateSessionFromActivitySignal(ctx, rec, expectedRevision)
	}
	blocked := false
	s.blockOnce.Do(func() {
		blocked = true
		close(s.updateEntered)
	})
	s.barrierMu.Unlock()
	if blocked {
		select {
		case <-s.releaseUpdate:
		case <-ctx.Done():
			return false, ctx.Err()
		}
	}
	return s.Store.UpdateSessionFromActivitySignal(ctx, rec, expectedRevision)
}

// blockAfterFirstReadStore wraps fakeStore and flips the session to
// ActivityBlocked on the FOURTH GetSession call, so with attemptDeadline 0 the
// first read to observe blocked is confirmActive's just-in-time pre-nudge
// re-read (reads #1-#3 are Deliver's pre-paste read, Send's harness lookup,
// and waitForActive's single poll — see TestSend_NoNudgeWhenBlockedAppearsBeforeNudge).
type blockAfterFirstReadStore struct {
	*fakeStore
	id    domain.SessionID
	reads int
}

func (s *blockAfterFirstReadStore) GetSession(ctx context.Context, id domain.SessionID) (domain.SessionRecord, bool, error) {
	s.reads++
	if s.reads >= 4 {
		if rec, ok := s.sessions[s.id]; ok {
			rec.Activity.State = domain.ActivityBlocked
			s.sessions[s.id] = rec
		}
	}
	return s.fakeStore.GetSession(ctx, id)
}

type interactionCountingStore struct {
	*fakeStore
	calls int
}

func (s *interactionCountingStore) RecordSessionInteraction(context.Context, domain.SessionID, string, time.Time) error {
	s.calls++
	return nil
}

func (f *fakeStore) UpsertSessionCleanupFacts(_ context.Context, rec domain.SessionCleanupRecord) error {
	f.cleanupMu.Lock()
	defer f.cleanupMu.Unlock()
	if f.cleanupFacts == nil {
		f.cleanupFacts = make(map[domain.SessionID]domain.SessionCleanupRecord)
	}
	f.cleanupFacts[rec.SessionID] = rec
	return nil
}
func (f *fakeStore) GetSessionCleanupFacts(_ context.Context, id domain.SessionID) (domain.SessionCleanupRecord, bool, error) {
	f.cleanupMu.Lock()
	defer f.cleanupMu.Unlock()
	rec, ok := f.cleanupFacts[id]
	return rec, ok, nil
}

func (s *fakeStore) SetSessionAgentExitReason(_ context.Context, id domain.SessionID, reason domain.AgentExitReason) error {
	s.exitMu.Lock()
	defer s.exitMu.Unlock()
	if s.exitReasons == nil {
		s.exitReasons = map[domain.SessionID]domain.AgentExitReason{}
	}
	if reason == domain.AgentExitUnknown {
		delete(s.exitReasons, id)
	} else {
		s.exitReasons[id] = reason
	}
	return nil
}

func (s *fakeStore) SessionAgentExitReason(_ context.Context, id domain.SessionID) (domain.AgentExitReason, error) {
	s.exitMu.Lock()
	defer s.exitMu.Unlock()
	return s.exitReasons[id], nil
}
