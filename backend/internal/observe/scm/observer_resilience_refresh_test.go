package scm

import (
	"context"
	"errors"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
)

// TestPoll_GitHubTerminalReconciliation_StillOpenNoOp (Item 2) verifies that a
// tracked open GitHub PR not in the current listing triggers a terminal-
// reconciliation detail fetch, and that a "still open" result is a no-op
// persistence that does NOT advance any cursor or ETag.
func TestPoll_GitHubTerminalReconciliation_StillOpenNoOp(t *testing.T) {
	store := testStoreWithSession()
	stillOpen := testObs(1)
	local := knownPR(1)
	// Compute durable hashes from the observation so the "still open" result
	// is semantically a no-op (unchanged hashes → no write, no ETag advance).
	local.MetadataHash = metadataSemanticHash(stillOpen)
	local.CIHash = ciSemanticHash(stillOpen.CI)
	local.ReviewHash = reviewSemanticHash(stillOpen.Review)
	store.prs["p-1"] = []domain.PullRequest{local}

	provider := &fakeProvider{
		repoGuards:   map[string]ports.SCMGuardResult{prKey(testRepo, 0): {ETag: "repo2"}},
		openPRs:      map[string][]ports.SCMPRObservation{}, // PR not in listing
		observations: map[string]ports.SCMObservation{prKey(testRepo, 1): stillOpen},
	}
	lc := &fakeLifecycle{}
	now := time.Unix(1200, 0).UTC()
	obs := newTestObserver(store, provider, lc, now)
	obs.Cache.RepoPRListETag[prKey(testRepo, 0)] = "repo1"
	obs.Cache.LastSyncCursor[prKey(testRepo, 0)] = now.Add(-time.Hour)

	if err := obs.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}

	// The reconciliation pass must issue a detail fetch for the missing PR.
	if len(provider.fetchBatches) != 1 || len(provider.fetchBatches[0]) != 1 || provider.fetchBatches[0][0].Number != 1 {
		t.Fatalf("reconciliation must fetch the missing PR; batches=%#v", provider.fetchBatches)
	}
	// The repo ETag must NOT advance — the "still open" result is a no-op.
	if got := obs.Cache.RepoPRListETag[prKey(testRepo, 0)]; got == "repo2" {
		t.Fatalf("repo ETag advanced to %q on still-open reconciliation; durable state must not advance", got)
	}
	// The sync cursor must NOT advance.
	if cursor := obs.Cache.LastSyncCursor[prKey(testRepo, 0)]; cursor.Equal(now) {
		t.Fatalf("sync cursor advanced to %v on still-open reconciliation; durable state must not advance", cursor)
	}
}

// TestPoll_GitHubTerminalReconciliation_TerminalTransition (Item 2) verifies
// that when the reconciliation detail fetch reports a terminal state
// (merged/closed), the terminal state is observed and persisted.
func TestPoll_GitHubTerminalReconciliation_TerminalTransition(t *testing.T) {
	store := testStoreWithSession()
	local := knownPR(1)
	local.MetadataHash = "durable-meta"
	local.CIHash = "durable-ci"
	local.ReviewHash = "durable-review"
	store.prs["p-1"] = []domain.PullRequest{local}

	// The detail fetch returns a merged terminal state.
	terminalObs := testObs(1)
	terminalObs.PR.Merged = true
	terminalObs.PR.State = string(domain.PRStateMerged)
	provider := &fakeProvider{
		repoGuards:   map[string]ports.SCMGuardResult{prKey(testRepo, 0): {ETag: "repo2"}},
		openPRs:      map[string][]ports.SCMPRObservation{}, // PR not in state=open listing
		observations: map[string]ports.SCMObservation{prKey(testRepo, 1): terminalObs},
	}
	lc := &fakeLifecycle{}
	now := time.Unix(1300, 0).UTC()
	obs := newTestObserver(store, provider, lc, now)
	obs.Cache.RepoPRListETag[prKey(testRepo, 0)] = "repo1"
	obs.Cache.LastSyncCursor[prKey(testRepo, 0)] = now.Add(-time.Hour)

	if err := obs.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}

	// The reconciliation pass must issue a detail fetch.
	if len(provider.fetchBatches) != 1 || len(provider.fetchBatches[0]) != 1 {
		t.Fatalf("reconciliation must fetch the missing PR; batches=%#v", provider.fetchBatches)
	}
	// The terminal (merged) state must be persisted.
	foundMerged := false
	for _, w := range store.writes {
		if w.pr.Number == 1 && w.pr.Merged {
			foundMerged = true
			break
		}
	}
	if !foundMerged {
		t.Fatalf("terminal merged state not persisted; writes=%#v", store.writes)
	}
	// Lifecycle must see the terminal transition.
	if len(lc.observed) == 0 {
		t.Fatalf("lifecycle not notified of terminal transition; observed=%#v", lc.observed)
	}
}

// TestPoll_GitHubTerminalReconciliation_SecondPollNoReconcile (Item 2)
// verifies the reviewer's explicit multi-poll requirement: after a PR is
// reconciled on poll N (still-open, no-op), poll N+1 does NOT re-reconcile it
// unnecessarily when the listing is unchanged. Once the terminal
// reconciliation finds the PR is still open, the repo ETag has not advanced,
// so a subsequent 304 poll skips reconciliation entirely.
func TestPoll_GitHubTerminalReconciliation_SecondPollNoReconcile(t *testing.T) {
	store := testStoreWithSession()
	local := knownPR(1)
	local.MetadataHash = "durable-meta"
	local.CIHash = "durable-ci"
	local.ReviewHash = "durable-review"
	store.prs["p-1"] = []domain.PullRequest{local}

	stillOpen := testObs(1)
	stillOpen.PR.Title = local.Title
	stillOpen.CI.Summary = string(domain.CIPassing)
	stillOpen.CI.HeadSHA = local.HeadSHA
	provider := &fakeProvider{
		repoGuards:   map[string]ports.SCMGuardResult{prKey(testRepo, 0): {ETag: "repo2"}},
		openPRs:      map[string][]ports.SCMPRObservation{},
		observations: map[string]ports.SCMObservation{prKey(testRepo, 1): stillOpen},
	}
	now := time.Unix(1400, 0).UTC()
	obs := newTestObserver(store, provider, &fakeLifecycle{}, now)
	obs.Cache.RepoPRListETag[prKey(testRepo, 0)] = "repo1"
	obs.Cache.LastSyncCursor[prKey(testRepo, 0)] = now.Add(-time.Hour)

	// Poll 1: non-304 guard, PR missing from listing → reconciliation fetch.
	if err := obs.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(provider.fetchBatches) != 1 {
		t.Fatalf("poll 1: reconciliation must fetch the missing PR; batches=%#v", provider.fetchBatches)
	}

	// Poll 2: repo-list guard is now a 304 (NotModified). The PR is still
	// missing from listing, but reconciliation must NOT run on a 304 poll.
	provider.mu.Lock()
	provider.repoGuards[prKey(testRepo, 0)] = ports.SCMGuardResult{ETag: "repo2", NotModified: true}
	provider.fetchBatches = nil
	provider.mu.Unlock()

	now2 := now.Add(time.Minute)
	obs.clock = func() time.Time { return now2 }
	if err := obs.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(provider.fetchBatches) != 0 {
		t.Fatalf("poll 2 (304 guard): reconciliation must not re-fetch; batches=%#v", provider.fetchBatches)
	}
}

// TestPoll_CooldownSkip_MarksRepoRefreshIncomplete (Item 3) verifies that when
// a ref is skipped under cooldown, the repository is marked refresh-incomplete
// so the repo ETag and sync cursor do NOT advance without an observation being
// fetched. After cooldown, a 304 must not make the skipped update unrecoverable.
func TestPoll_CooldownSkip_MarksRepoRefreshIncomplete(t *testing.T) {
	store := testStoreWithSession()
	local := knownPR(1)
	local.MetadataHash = "durable-meta"
	local.CIHash = "durable-ci"
	local.ReviewHash = "durable-review"
	store.prs["p-1"] = []domain.PullRequest{local}

	provider := &fakeProvider{
		repoGuards:   map[string]ports.SCMGuardResult{prKey(testRepo, 0): {ETag: "repo2"}},
		openPRs:      map[string][]ports.SCMPRObservation{prKey(testRepo, 0): {{Number: 1, State: "open", SourceBranch: "feat", HeadRepo: "o/r"}}},
		observations: map[string]ports.SCMObservation{prKey(testRepo, 1): testObs(1)},
	}
	now := time.Unix(1500, 0).UTC()
	obs := newTestObserver(store, provider, &fakeLifecycle{}, now)
	obs.Cache.RepoPRListETag[prKey(testRepo, 0)] = "repo1"
	cursorBefore := now.Add(-time.Hour)
	obs.Cache.LastSyncCursor[prKey(testRepo, 0)] = cursorBefore
	// Put the github provider under cooldown so the ref is skipped.
	obs.setRateLimitCooldown(now, "github", 2*time.Minute)

	if err := obs.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}

	// The ref must not have been fetched (cooldown skipped it).
	if len(provider.fetchBatches) != 0 {
		t.Fatalf("cooldown-skip must not fetch refs; batches=%#v", provider.fetchBatches)
	}
	// The repo ETag must NOT advance — the refresh was marked incomplete.
	if got := obs.Cache.RepoPRListETag[prKey(testRepo, 0)]; got == "repo2" {
		t.Fatalf("repo ETag advanced to %q after cooldown-skip; durable state must not advance", got)
	}
	// The sync cursor must NOT advance.
	if got := obs.Cache.LastSyncCursor[prKey(testRepo, 0)]; got != cursorBefore {
		t.Fatalf("sync cursor advanced after cooldown-skip: got %v, want %v (unchanged)", got, cursorBefore)
	}
}

// TestPoll_RepoRefreshMonotonicity_OneRefFailsOneSucceeds (finding #1) verifies
// that when two MRs share a repo and one fetch fails while the other succeeds,
// the repo ETag and LastSyncCursor do NOT advance. Without per-ref tracking,
// markRepoRefreshOK (called after the successful PR persistence) would clear
// the repo-level failure set by markRepoRefreshFailed for the failed PR,
// making the failed update unrecoverable.
func TestPoll_RepoRefreshMonotonicity_OneRefFailsOneSucceeds(t *testing.T) {
	store := testStoreWithSession()
	// Two tracked PRs in the same repo with durable hashes.
	pr1, pr2 := knownPR(1), knownPR(2)
	for _, p := range []*domain.PullRequest{&pr1, &pr2} {
		p.MetadataHash = "durable-meta"
		p.CIHash = "durable-ci"
		p.ReviewHash = "durable-review"
	}
	store.prs["p-1"] = []domain.PullRequest{pr1, pr2}

	// PR 1 fetch will fail (per-observation error), PR 2 fetch will succeed.
	pr2Obs := testObs(2)
	pr2Obs.PR.Title = "PR 2 updated" // force a metadata change so it persists
	provider := &fakeProvider{
		repoGuards:   map[string]ports.SCMGuardResult{prKey(testRepo, 0): {ETag: "repo2"}},
		openPRs:      map[string][]ports.SCMPRObservation{prKey(testRepo, 0): {{Number: 1, State: "open", SourceBranch: "feat", HeadRepo: "o/r"}, {Number: 2, State: "open", SourceBranch: "feat", HeadRepo: "o/r"}}},
		observations: map[string]ports.SCMObservation{prKey(testRepo, 2): pr2Obs},
		// PR 1 returns a Fetched=false placeholder with a non-rate-limit error.
		fetchObsErrors: map[string]error{prKey(testRepo, 1): errors.New("gitlab 503")},
	}
	lc := &fakeLifecycle{}
	now := time.Unix(1600, 0).UTC()
	obs := newTestObserver(store, provider, lc, now)
	obs.Cache.RepoPRListETag[prKey(testRepo, 0)] = "repo1"
	obs.Cache.LastSyncCursor[prKey(testRepo, 0)] = now.Add(-time.Hour)
	cursorBefore := obs.Cache.LastSyncCursor[prKey(testRepo, 0)]

	if err := obs.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}

	// PR 2 must have been persisted (metadata changed).
	foundPr2Write := false
	for _, w := range store.writes {
		if w.pr.Number == 2 {
			foundPr2Write = true
			break
		}
	}
	if !foundPr2Write {
		t.Fatalf("PR 2 (successful fetch) must be persisted; writes=%#v", store.writes)
	}

	// The repo ETag must NOT advance — PR 1 failed.
	if got := obs.Cache.RepoPRListETag[prKey(testRepo, 0)]; got == "repo2" {
		t.Fatalf("repo ETag advanced to %q when one ref failed; durable state must not advance", got)
	}
	// The sync cursor must NOT advance.
	if got := obs.Cache.LastSyncCursor[prKey(testRepo, 0)]; got != cursorBefore {
		t.Fatalf("sync cursor advanced when one ref failed: got %v, want %v (unchanged)", got, cursorBefore)
	}
}

// TestPoll_RepoRefreshMonotonicity_BothRefsSucceed (finding #1) verifies
// that when two MRs share a repo and both fetches succeed, the repo ETag and
// LastSyncCursor DO advance.
func TestPoll_RepoRefreshMonotonicity_BothRefsSucceed(t *testing.T) {
	store := testStoreWithSession()
	// Two tracked PRs in the same repo with durable hashes.
	pr1, pr2 := knownPR(1), knownPR(2)
	for _, p := range []*domain.PullRequest{&pr1, &pr2} {
		p.MetadataHash = "durable-meta"
		p.CIHash = "durable-ci"
		p.ReviewHash = "durable-review"
	}
	store.prs["p-1"] = []domain.PullRequest{pr1, pr2}

	// Both PR observations have a metadata change so they persist.
	pr1Obs := testObs(1)
	pr1Obs.PR.Title = "PR 1 updated"
	pr2Obs := testObs(2)
	pr2Obs.PR.Title = "PR 2 updated"
	provider := &fakeProvider{
		repoGuards:   map[string]ports.SCMGuardResult{prKey(testRepo, 0): {ETag: "repo2"}},
		openPRs:      map[string][]ports.SCMPRObservation{prKey(testRepo, 0): {{Number: 1, State: "open", SourceBranch: "feat", HeadRepo: "o/r"}, {Number: 2, State: "open", SourceBranch: "feat", HeadRepo: "o/r"}}},
		observations: map[string]ports.SCMObservation{prKey(testRepo, 1): pr1Obs, prKey(testRepo, 2): pr2Obs},
	}
	lc := &fakeLifecycle{}
	now := time.Unix(1700, 0).UTC()
	obs := newTestObserver(store, provider, lc, now)
	obs.Cache.RepoPRListETag[prKey(testRepo, 0)] = "repo1"
	obs.Cache.LastSyncCursor[prKey(testRepo, 0)] = now.Add(-time.Hour)
	cursorBefore := obs.Cache.LastSyncCursor[prKey(testRepo, 0)]

	if err := obs.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}

	// Both PRs must have been persisted.
	foundPr1, foundPr2 := false, false
	for _, w := range store.writes {
		if w.pr.Number == 1 {
			foundPr1 = true
		}
		if w.pr.Number == 2 {
			foundPr2 = true
		}
	}
	if !foundPr1 || !foundPr2 {
		t.Fatalf("both PRs must be persisted; writes=%#v", store.writes)
	}

	// The repo ETag must advance.
	if got := obs.Cache.RepoPRListETag[prKey(testRepo, 0)]; got != "repo2" {
		t.Fatalf("repo ETag not advanced after all refs succeeded: got %q, want repo2", got)
	}
	// The sync cursor must advance.
	if got := obs.Cache.LastSyncCursor[prKey(testRepo, 0)]; !got.After(cursorBefore) {
		t.Fatalf("sync cursor not advanced after all refs succeeded: got %v, want > %v", got, cursorBefore)
	}
}

// TestPoll_AllFail_ScopedPerProviderError (Ticket 02) verifies that when ALL
// providers fail in a single chunk, the observer applies the correct error
// classification PER PROVIDER — not one arbitrary classification to all refs.
// GitHub fails with a rate-limit error → GitHub enters per-provider cooldown.
// GitLab fails with an auth error (non-rate-limit) → GitLab is marked
// refresh-incomplete (repo ETag/cursor do not advance) but does NOT enter
// cooldown. The two classifications must not be cross-applied: GitHub must not
// be marked refresh-incomplete-only (missing its cooldown), and GitLab must
// not enter cooldown (wrongly treating an auth error as rate-limit).
//
// This test uses the hostAwareProvider (from scoped_identity_test.go) which
// routes gitlab.com URLs to the gitlab provider key, so the observer sees two
// providers in a single poll.
func TestPoll_AllFail_ScopedPerProviderError(t *testing.T) {
	store := testStoreWithTwoSessions()
	// Two tracked PRs — one GitHub, one GitLab — both with durable hashes.
	ghPR := knownPR(1)
	ghPR.MetadataHash = "durable-meta"
	ghPR.CIHash = "durable-ci"
	ghPR.ReviewHash = "durable-review"
	ghPR.Provider = "github"
	ghPR.Host = "github.com"
	ghPR.Repo = "o/r"

	glPR := knownPR(3)
	glPR.MetadataHash = "durable-meta"
	glPR.CIHash = "durable-ci"
	glPR.ReviewHash = "durable-review"
	glPR.Provider = "gitlab"
	glPR.Host = "gitlab.com"
	glPR.Repo = "o/r"
	glPR.URL = "https://gitlab.com/o/r/-/merge_requests/3"

	store.prs["gh-1"] = []domain.PullRequest{ghPR}
	store.prs["gl-1"] = []domain.PullRequest{glPR}

	ghRateLimitErr := &testRateLimitError{retryAfter: 2 * time.Minute}
	glAuthErr := errors.New("gitlab 401 unauthorized")

	provider := &hostAwareProvider{fakeProvider: &fakeProvider{
		identity: ports.SCMIdentity{Login: "alice", Human: true},
		repoGuards: map[string]ports.SCMGuardResult{
			prKey(testRepo, 0): {ETag: "repo2"},
			prKey(glRepo, 0):   {ETag: "repo2"},
		},
		openPRs: map[string][]ports.SCMPRObservation{
			prKey(testRepo, 0): {{Number: 1, State: "open", SourceBranch: "feat", HeadRepo: "o/r"}},
			prKey(glRepo, 0):   {{Number: 3, State: "open", SourceBranch: "feat", HeadRepo: "o/r"}},
		},
		// Both PRs fail: GitHub with rate-limit, GitLab with auth error.
		fetchObsErrors: map[string]error{
			prKey(testRepo, 1): ghRateLimitErr,
			prKey(glRepo, 3):   glAuthErr,
		},
	}}

	now := time.Unix(2000, 0).UTC()
	obs := New(provider, store, &fakeLifecycle{}, Config{
		Clock:                  func() time.Time { return now },
		Tick:                   time.Hour,
		Logger:                 quietSlog(),
		CacheMax:               128,
		ScopedIdentityResolver: provider.fakeProvider,
	})
	obs.Cache.RepoPRListETag[prKey(testRepo, 0)] = "repo1"
	obs.Cache.RepoPRListETag[prKey(glRepo, 0)] = "repo1"
	ghCursorBefore := now.Add(-time.Hour)
	glCursorBefore := now.Add(-time.Hour)
	obs.Cache.LastSyncCursor[prKey(testRepo, 0)] = ghCursorBefore
	obs.Cache.LastSyncCursor[prKey(glRepo, 0)] = glCursorBefore

	if err := obs.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}

	// GitHub must be in rate-limit cooldown (rate-limit error classified correctly).
	if !obs.inRateLimitCooldown(now, "github") {
		t.Fatal("github provider must be in rate-limit cooldown after rate-limit error")
	}

	// GitLab must NOT be in cooldown (auth error is non-rate-limit).
	if obs.inRateLimitCooldown(now, "gitlab") {
		t.Fatal("gitlab provider must NOT enter cooldown for a non-rate-limit (auth) error")
	}

	// Both repos must be marked refresh-incomplete: GitHub via cooldown-skip,
	// GitLab via per-observation non-rate-limit routing. The ETags must NOT
	// have advanced to "repo2".
	if got := obs.Cache.RepoPRListETag[prKey(testRepo, 0)]; got == "repo2" {
		t.Fatalf("github repo ETag advanced to %q after all-fail; durable state must not advance", got)
	}
	if got := obs.Cache.RepoPRListETag[prKey(glRepo, 0)]; got == "repo2" {
		t.Fatalf("gitlab repo ETag advanced to %q after all-fail; durable state must not advance", got)
	}

	// Neither sync cursor must advance.
	if got := obs.Cache.LastSyncCursor[prKey(testRepo, 0)]; got != ghCursorBefore {
		t.Fatalf("github sync cursor advanced after all-fail: got %v, want %v (unchanged)", got, ghCursorBefore)
	}
	if got := obs.Cache.LastSyncCursor[prKey(glRepo, 0)]; got != glCursorBefore {
		t.Fatalf("gitlab sync cursor advanced after all-fail: got %v, want %v (unchanged)", got, glCursorBefore)
	}

	// No PRs should have been persisted (all failed).
	for _, w := range store.writes {
		if w.pr.Number == 1 || w.pr.Number == 3 {
			t.Fatalf("failed PR %d must not be persisted; writes=%#v", w.pr.Number, store.writes)
		}
	}
}

// TestPoll_RepoRefreshMonotonicity_ListingFailsButPRSucceeds (finding #1)
// verifies that when ListPRsByRepo fails for a repo but a tracked PR in that
// repo is still fetched and persisted successfully (via the commit-check ETag
// path), the repo ETag and LastSyncCursor do NOT advance. Without the
// repoListFailed monotonicity guard, markRepoRefreshOK (called after the
// successful PR persistence) would flip the repo back to OK. The per-ref
// monotonicity check would then see an empty repoCandidateKeys (because the
// listing failed, the PR never entered candidateKeys through the listing path)
// and allRefsOK would be vacuously true, advancing the ETag/cursor and making
// the failed listing unrecoverable on the next poll.
func TestPoll_RepoRefreshMonotonicity_ListingFailsButPRSucceeds(t *testing.T) {
	store := testStoreWithSession()
	// A tracked PR with durable hashes.
	local := knownPR(1)
	local.MetadataHash = "durable-meta"
	local.CIHash = "durable-ci"
	local.ReviewHash = "durable-review"
	store.prs["p-1"] = []domain.PullRequest{local}

	// The PR observation has a metadata change so it persists.
	successObs := testObs(1)
	successObs.PR.Title = "PR 1 updated"
	provider := &fakeProvider{
		repoGuards: map[string]ports.SCMGuardResult{prKey(testRepo, 0): {ETag: "repo2"}},
		// Listing fails — the PR is not discovered through the listing path.
		listErr: errors.New("gitlab 502"),
		// A changed commit-check ETag promotes the PR to a refresh candidate
		// even though the listing failed.
		checkGuards:  map[string]ports.SCMGuardResult{commitKey(testRepo, local.HeadSHA): {ETag: "checks2"}},
		observations: map[string]ports.SCMObservation{prKey(testRepo, 1): successObs},
	}
	lc := &fakeLifecycle{}
	now := time.Unix(1800, 0).UTC()
	obs := newTestObserver(store, provider, lc, now)
	obs.Cache.RepoPRListETag[prKey(testRepo, 0)] = "repo1"
	obs.Cache.LastSyncCursor[prKey(testRepo, 0)] = now.Add(-time.Hour)
	cursorBefore := obs.Cache.LastSyncCursor[prKey(testRepo, 0)]
	// Seed the commit-check ETag so the guard reports a change.
	obs.Cache.CommitChecksETag[commitKey(testRepo, local.HeadSHA)] = "checks1"

	if err := obs.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}

	// The PR must have been persisted (metadata changed).
	foundWrite := false
	for _, w := range store.writes {
		if w.pr.Number == 1 {
			foundWrite = true
			break
		}
	}
	if !foundWrite {
		t.Fatalf("PR 1 (successful fetch via commit-check ETag) must be persisted; writes=%#v", store.writes)
	}

	// The repo ETag must NOT advance — the listing failed.
	if got := obs.Cache.RepoPRListETag[prKey(testRepo, 0)]; got == "repo2" {
		t.Fatalf("repo ETag advanced to %q when listing failed; durable state must not advance", got)
	}
	// The sync cursor must NOT advance.
	if got := obs.Cache.LastSyncCursor[prKey(testRepo, 0)]; got != cursorBefore {
		t.Fatalf("sync cursor advanced when listing failed: got %v, want %v (unchanged)", got, cursorBefore)
	}
}

// After a repository rename or org transfer, the provider serves fetches for
// the old owner/name through a redirect: the tracked subject still carries the
// stale repo recorded on the stored PR row, while the fetched observation
// canonicalizes to the new owner/name. These tests pin that such observations
// are dispatched under the tracked subject's key (and persisted with the
// canonical repo so the identities converge) instead of being dropped, which
// left CI/mergeability permanently "unknown" while review stayed fresh.

func TestPoll_FailedFirstReviewFetchDoesNotManufactureCompleteness(t *testing.T) {
	store := testStoreWithSession()
	local := knownPR(1)
	// The PR has never had a successful review fetch. A metadata change in the
	// same poll must not turn that into a complete-looking review observation:
	// the summary gate treats (zero timestamp, non-partial) as unknown, and a
	// manufactured timestamp would publish a known-looking zero count.
	local.ReviewObservedAt = time.Time{}
	store.prs["p-1"] = []domain.PullRequest{local}
	obsValue := testObs(1)
	obsValue.PR.Title = "PR (updated)"
	provider := &fakeProvider{
		repoGuards:   map[string]ports.SCMGuardResult{prKey(testRepo, 0): {ETag: "repo"}},
		observations: map[string]ports.SCMObservation{prKey(testRepo, 1): obsValue},
		reviewErr:    errors.New("review window unavailable"),
	}
	obs := newTestObserver(store, provider, nil, time.Unix(300, 0).UTC())
	if err := obs.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(store.writes) == 0 {
		t.Fatal("metadata change should still be persisted")
	}
	written := store.writes[0].pr
	if written.Title != "PR (updated)" {
		t.Fatalf("metadata change not persisted: %+v", written)
	}
	if !written.ReviewObservedAt.IsZero() {
		t.Fatalf("failed first review fetch manufactured a review observation at %v; only a successful fetch may establish one", written.ReviewObservedAt)
	}
	if written.ReviewPartial {
		t.Fatalf("never-fetched review storage must stay non-partial (the zero timestamp carries the unknown): %+v", written)
	}
}
