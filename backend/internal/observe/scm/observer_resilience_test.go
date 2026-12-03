package scm

import (
	"context"
	"errors"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
)

func TestPoll_DoesNotCommitCommitETagWhenFetchFails(t *testing.T) {
	store := testStoreWithSession()
	local := knownPR(1)
	store.prs["p-1"] = []domain.PullRequest{local}
	provider := &fakeProvider{
		repoGuards:  map[string]ports.SCMGuardResult{prKey(testRepo, 0): {ETag: "repo", NotModified: true}},
		checkGuards: map[string]ports.SCMGuardResult{commitKey(testRepo, "sha1"): {ETag: "ci2"}},
		fetchErr:    errors.New("graphql down"),
	}
	obs := newTestObserver(store, provider, &fakeLifecycle{}, time.Unix(400, 0).UTC())
	obs.Cache.RepoPRListETag[prKey(testRepo, 0)] = "repo"
	obs.Cache.CommitChecksETag[commitKey(testRepo, "sha1")] = "ci1"
	if err := obs.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := obs.Cache.CommitChecksETag[commitKey(testRepo, "sha1")]; got != "ci1" {
		t.Fatalf("commit ETag advanced after failed fetch: got %q want ci1", got)
	}
}

func TestPoll_LifecycleFailureHoldsBackHashesForDurableRetry(t *testing.T) {
	store := testStoreWithSession()
	local := knownPR(1)
	local.MetadataHash = "old-metadata"
	local.CIHash = "old-ci"
	store.prs["p-1"] = []domain.PullRequest{local}
	changed := testObs(1)
	changed.PR.Title = "changed title"
	provider := &fakeProvider{
		repoGuards:   map[string]ports.SCMGuardResult{prKey(testRepo, 0): {ETag: "repo2"}},
		checkGuards:  map[string]ports.SCMGuardResult{commitKey(testRepo, "sha1"): {ETag: "ci2"}},
		observations: map[string]ports.SCMObservation{prKey(testRepo, 1): changed},
	}
	lc := &fakeLifecycle{err: errors.New("lifecycle down")}
	obs := newTestObserver(store, provider, lc, time.Unix(500, 0).UTC())
	obs.Cache.RepoPRListETag[prKey(testRepo, 0)] = "repo1"
	obs.Cache.CommitChecksETag[commitKey(testRepo, "sha1")] = "ci1"
	if err := obs.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(store.writes) != 1 {
		t.Fatalf("DB write should succeed before lifecycle retry is queued, got writes=%#v", store.writes)
	}
	if store.writes[0].pr.Title != "changed title" {
		t.Fatalf("DB write did not persist the observed PR state: %#v", store.writes[0].pr)
	}
	if store.writes[0].pr.MetadataHash != local.MetadataHash {
		t.Fatalf("metadata hash advanced before lifecycle acknowledgement: got %q want %q", store.writes[0].pr.MetadataHash, local.MetadataHash)
	}
	if store.writes[0].pr.CIHash != local.CIHash {
		t.Fatalf("CI hash advanced before lifecycle acknowledgement: got %q want %q", store.writes[0].pr.CIHash, local.CIHash)
	}
	if got := obs.Cache.RepoPRListETag[prKey(testRepo, 0)]; got != "repo1" {
		t.Fatalf("repo ETag advanced after lifecycle failure: got %q want repo1", got)
	}
	if got := obs.Cache.CommitChecksETag[commitKey(testRepo, "sha1")]; got != "ci1" {
		t.Fatalf("commit ETag advanced after lifecycle failure: got %q want ci1", got)
	}

	lc.err = nil
	store.prs["p-1"] = []domain.PullRequest{store.writes[0].pr}
	restarted := newTestObserver(store, provider, lc, time.Unix(501, 0).UTC())
	if err := restarted.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(lc.observed) != 1 {
		t.Fatalf("held-back semantic hashes did not force lifecycle retry after restart: %#v", lc.observed)
	}
	if len(store.writes) != 3 {
		t.Fatalf("retry should write held-back facts then acknowledge hashes, got writes=%d", len(store.writes))
	}
	last := store.writes[len(store.writes)-1].pr
	if last.MetadataHash != metadataSemanticHash(changed) {
		t.Fatalf("metadata hash not acknowledged after lifecycle success: got %q want %q", last.MetadataHash, metadataSemanticHash(changed))
	}
	if last.CIHash != ciSemanticHash(changed.CI) {
		t.Fatalf("CI hash not acknowledged after lifecycle success: got %q want %q", last.CIHash, ciSemanticHash(changed.CI))
	}
}

func TestPoll_WriteFailureDoesNotAdvanceGuardETags(t *testing.T) {
	store := testStoreWithSession()
	store.writeErr = errors.New("db down")
	local := knownPR(1)
	local.MetadataHash = "old-metadata"
	local.CIHash = "old-ci"
	store.prs["p-1"] = []domain.PullRequest{local}
	changed := testObs(1)
	changed.PR.Title = "changed title"
	provider := &fakeProvider{
		repoGuards:   map[string]ports.SCMGuardResult{prKey(testRepo, 0): {ETag: "repo2"}},
		checkGuards:  map[string]ports.SCMGuardResult{commitKey(testRepo, "sha1"): {ETag: "ci2"}},
		observations: map[string]ports.SCMObservation{prKey(testRepo, 1): changed},
	}
	obs := newTestObserver(store, provider, &fakeLifecycle{}, time.Unix(550, 0).UTC())
	obs.Cache.RepoPRListETag[prKey(testRepo, 0)] = "repo1"
	obs.Cache.CommitChecksETag[commitKey(testRepo, "sha1")] = "ci1"
	if err := obs.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := obs.Cache.RepoPRListETag[prKey(testRepo, 0)]; got != "repo1" {
		t.Fatalf("repo ETag advanced after write failure: got %q want repo1", got)
	}
	if got := obs.Cache.CommitChecksETag[commitKey(testRepo, "sha1")]; got != "ci1" {
		t.Fatalf("commit ETag advanced after write failure: got %q want ci1", got)
	}
}

func TestPoll_DuplicateTrackedPRKeepsFirstSession(t *testing.T) {
	store := &fakeStore{
		sessions: []domain.SessionRecord{
			{ID: "p-1", ProjectID: "p", Metadata: domain.SessionMetadata{Branch: "feat"}},
			{ID: "p-2", ProjectID: "p", Metadata: domain.SessionMetadata{Branch: "feat"}},
		},
		projects: map[string]domain.ProjectRecord{"p": {ID: "p", RepoOriginURL: "https://github.com/o/r.git"}},
		prs:      map[domain.SessionID][]domain.PullRequest{},
		checks:   map[string][]domain.PullRequestCheck{},
	}
	pr1 := knownPR(1)
	pr1.MetadataHash = "old-1"
	pr2 := pr1
	pr2.SessionID = "p-2"
	store.prs["p-1"] = []domain.PullRequest{pr1}
	store.prs["p-2"] = []domain.PullRequest{pr2}
	provider := &fakeProvider{
		repoGuards:   map[string]ports.SCMGuardResult{prKey(testRepo, 0): {ETag: "repo2"}},
		observations: map[string]ports.SCMObservation{prKey(testRepo, 1): testObs(1)},
	}
	obs := newTestObserver(store, provider, &fakeLifecycle{}, time.Unix(600, 0).UTC())
	if err := obs.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(store.writes) == 0 {
		t.Fatalf("writes = %d, want exactly one owner write", len(store.writes))
	}
	if store.writes[0].pr.SessionID != "p-1" {
		t.Fatalf("duplicate owner overwrote first session: wrote session %s", store.writes[0].pr.SessionID)
	}
}

// TestPoll_StaleOpenPRForcedRefreshAfterMaxAge verifies that an open PR whose
// LastPRFetchAt is zero (never fetched) is re-fetched even when both the repo
// ETag guard and the commit checks guard return NotModified. This covers the
// post-merge stale-ETag scenario where the PR has been merged server-side but
// the provider ETag signals no change.
func TestPoll_StaleOpenPRForcedRefreshAfterMaxAge(t *testing.T) {
	store := testStoreWithSession()
	local := knownPR(1)
	// Fully-populated open PR — all hashes set, not merged, not closed.
	local.Merged = false
	local.Closed = false
	store.prs["p-1"] = []domain.PullRequest{local}

	// Provider: both guards return NotModified, but the observation reports merged.
	mergedObs := testObs(1)
	mergedObs.PR.Merged = true
	mergedObs.PR.State = "merged"

	repoKey := prKey(testRepo, 0)
	commitCacheKey := commitKey(testRepo, "sha1")

	provider := &fakeProvider{
		repoGuards:  map[string]ports.SCMGuardResult{repoKey: {ETag: "v1", NotModified: true}},
		checkGuards: map[string]ports.SCMGuardResult{commitCacheKey: {ETag: "ci1", NotModified: true}},
		observations: map[string]ports.SCMObservation{
			prKey(testRepo, 1): mergedObs,
		},
	}

	now := time.Unix(1000, 0).UTC()
	obs := newTestObserver(store, provider, &fakeLifecycle{}, now)
	// Pre-seed ETags so both guards fire NotModified.
	obs.Cache.RepoPRListETag[repoKey] = "v1"
	obs.Cache.CommitChecksETag[commitCacheKey] = "ci1"
	// Leave LastPRFetchAt empty (zero time) for the PR key — forces refresh.

	if err := obs.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(provider.fetchBatches) != 1 {
		t.Fatalf("expected 1 fetch batch (stale PR forced refresh), got %d: %#v", len(provider.fetchBatches), provider.fetchBatches)
	}
	var mergedWrite *fakeWrite
	for i := range store.writes {
		if store.writes[i].pr.Number == 1 && store.writes[i].pr.Merged {
			mergedWrite = &store.writes[i]
			break
		}
	}
	if mergedWrite == nil {
		t.Fatalf("expected a write with pr.Merged==true, got writes: %#v", store.writes)
	}

	// Now simulate a recent fetch: set LastPRFetchAt to now and poll again.
	// The PR is now merged in the store, so openTrackedPRs will not include it.
	// Reset the store to still have the open PR so we test the max-age guard specifically.
	store.writes = nil
	provider.fetchBatches = nil
	store.prs["p-1"] = []domain.PullRequest{local} // restore open PR
	obs.Cache.LastPRFetchAt[prKey(testRepo, 1)] = now

	if err := obs.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(provider.fetchBatches) != 0 {
		t.Fatalf("expected no fetch batch within max-age window, got %d: %#v", len(provider.fetchBatches), provider.fetchBatches)
	}

	// Backdate the last fetch beyond DefaultPRMaxAge. This is the behavior the PR
	// actually adds: the max-age guard (not the never-fetched branch) forces a
	// refetch. The clock is pinned, so parts 1 and 2 only cover last.IsZero() and
	// a zero elapsed time; without this, deleting the `> DefaultPRMaxAge` compare
	// would still pass.
	store.writes = nil
	provider.fetchBatches = nil
	store.prs["p-1"] = []domain.PullRequest{local} // restore open PR
	obs.Cache.LastPRFetchAt[prKey(testRepo, 1)] = now.Add(-(DefaultPRMaxAge + time.Minute))

	if err := obs.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(provider.fetchBatches) != 1 {
		t.Fatalf("expected forced refresh once older than DefaultPRMaxAge, got %d: %#v", len(provider.fetchBatches), provider.fetchBatches)
	}
}

// TestPoll_RejectsFetchedFalseObservation verifies that a Fetched=false
// observation from a transient provider failure is rejected: the store is not
// written, ETags are not advanced, and lifecycle is not notified (review
// finding #1). The last durable state must be preserved.
func TestPoll_RejectsFetchedFalseObservation(t *testing.T) {
	store := testStoreWithSession()
	local := knownPR(1)
	local.MetadataHash = "durable-metadata"
	local.CIHash = "durable-ci"
	store.prs["p-1"] = []domain.PullRequest{local}

	// Provider returns a Fetched=false placeholder (simulating a transient
	// GitLab 5xx that the adapter converts to Fetched=false + error).
	failedObs := ports.SCMObservation{
		Fetched:  false,
		Provider: "github",
		Host:     "github.com",
		Repo:     "o/r",
		PR:       ports.SCMPRObservation{Number: 1, URL: "https://github.com/o/r/pull/1"},
	}
	provider := &fakeProvider{
		repoGuards:   map[string]ports.SCMGuardResult{prKey(testRepo, 0): {ETag: "repo2"}},
		checkGuards:  map[string]ports.SCMGuardResult{commitKey(testRepo, "sha1"): {ETag: "ci2"}},
		observations: map[string]ports.SCMObservation{prKey(testRepo, 1): failedObs},
	}
	lc := &fakeLifecycle{}
	obs := newTestObserver(store, provider, lc, time.Unix(700, 0).UTC())
	obs.Cache.RepoPRListETag[prKey(testRepo, 0)] = "repo1"
	obs.Cache.CommitChecksETag[commitKey(testRepo, "sha1")] = "ci1"

	if err := obs.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}

	// Store must not be written with placeholder facts that would overwrite
	// durable metadata/CI hashes.
	if len(store.writes) != 0 {
		t.Fatalf("store writes = %d, want 0 (Fetched=false must not persist)", len(store.writes))
	}
	// Lifecycle must not be notified with stale/placeholder observations.
	if len(lc.observed) != 0 {
		t.Fatalf("lifecycle observed = %d, want 0 (Fetched=false must not notify)", len(lc.observed))
	}
	// ETags must not advance — the failed observation is not authoritative.
	if got := obs.Cache.RepoPRListETag[prKey(testRepo, 0)]; got != "repo1" {
		t.Fatalf("repo ETag advanced after Fetched=false: got %q want repo1", got)
	}
	if got := obs.Cache.CommitChecksETag[commitKey(testRepo, "sha1")]; got != "ci1" {
		t.Fatalf("commit ETag advanced after Fetched=false: got %q want ci1", got)
	}
}

// returns a rate-limit error, subsequent polls within the cooldown window skip
// that provider's calls instead of hammering it every 30s
func TestPoll_RateLimitCooldown_SkipsProviderCalls(t *testing.T) {
	store := testStoreWithSession()
	local := knownPR(1)
	store.prs["p-1"] = []domain.PullRequest{local}

	rle := &testRateLimitError{retryAfter: 2 * time.Minute}
	provider := &fakeProvider{
		repoGuards:   map[string]ports.SCMGuardResult{prKey(testRepo, 0): {ETag: "repo2"}},
		observations: map[string]ports.SCMObservation{prKey(testRepo, 1): testObs(1)},
	}
	// First FetchPullRequests returns a rate-limit error; subsequent calls
	// would succeed, but the cooldown must suppress them.
	provider.mu.Lock()
	provider.fetchErr = rle
	provider.mu.Unlock()

	now := time.Unix(1000, 0).UTC()
	obs := newTestObserver(store, provider, &fakeLifecycle{}, now)
	if err := obs.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if provider.fetchBatches == nil || len(provider.fetchBatches) != 1 {
		t.Fatalf("first poll: fetchBatches = %d, want 1", len(provider.fetchBatches))
	}
	if !obs.inRateLimitCooldown(now, "github") {
		t.Fatal("github provider should be in rate-limit cooldown after rate-limit error")
	}

	// Second poll within the cooldown window — provider calls must be skipped.
	provider.mu.Lock()
	provider.fetchErr = nil
	provider.fetchBatches = nil
	provider.repoGuardCalls = 0
	provider.mu.Unlock()
	now2 := now.Add(30 * time.Second)
	obs.clock = func() time.Time { return now2 }
	if err := obs.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(provider.fetchBatches) != 0 {
		t.Fatalf("cooldown poll: fetchBatches = %d, want 0 (cooldown must skip provider calls)", len(provider.fetchBatches))
	}
}

// TestPoll_RateLimitCooldown_ResumesAfterExpiry verifies that after the
// cooldown expires, the observer resumes calling the provider (review
// finding #4).
func TestPoll_RateLimitCooldown_ResumesAfterExpiry(t *testing.T) {
	store := testStoreWithSession()
	local := knownPR(1)
	store.prs["p-1"] = []domain.PullRequest{local}

	rle := &testRateLimitError{retryAfter: 2 * time.Minute}
	provider := &fakeProvider{
		repoGuards:   map[string]ports.SCMGuardResult{prKey(testRepo, 0): {ETag: "repo2"}},
		observations: map[string]ports.SCMObservation{prKey(testRepo, 1): testObs(1)},
	}
	provider.mu.Lock()
	provider.fetchErr = rle
	provider.mu.Unlock()

	now := time.Unix(1000, 0).UTC()
	obs := newTestObserver(store, provider, &fakeLifecycle{}, now)
	if err := obs.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}

	// After the cooldown expires, provider calls resume.
	provider.mu.Lock()
	provider.fetchErr = nil
	provider.fetchBatches = nil
	provider.mu.Unlock()
	now2 := now.Add(3 * time.Minute)
	obs.clock = func() time.Time { return now2 }
	if err := obs.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(provider.fetchBatches) == 0 {
		t.Fatal("after cooldown expiry: fetchBatches = 0, want >=1 (observer must resume)")
	}
}

// TestPoll_PerObservationRateLimitError_TriggersCooldown (Item 7) verifies that
// when the provider returns a Fetched=false observation carrying a rate-limit
// error in its Error field, the observer enters per-provider cooldown for that
// observation's provider. This is the mixed-batch case: the multi dispatcher
// attaches the error as per-observation metadata so a rate-limited GitLab
// alongside a healthy GitHub enters cooldown without suppressing GitHub.
func TestPoll_PerObservationRateLimitError_TriggersCooldown(t *testing.T) {
	store := testStoreWithSession()
	local := knownPR(1)
	store.prs["p-1"] = []domain.PullRequest{local}

	rle := &testRateLimitError{retryAfter: 2 * time.Minute}
	provider := &fakeProvider{
		repoGuards:     map[string]ports.SCMGuardResult{prKey(testRepo, 0): {ETag: "repo2"}},
		observations:   map[string]ports.SCMObservation{prKey(testRepo, 1): testObs(1)},
		fetchObsErrors: map[string]error{prKey(testRepo, 1): rle},
	}

	now := time.Unix(1000, 0).UTC()
	obs := newTestObserver(store, provider, &fakeLifecycle{}, now)
	if err := obs.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !obs.inRateLimitCooldown(now, "github") {
		t.Fatal("github provider should be in rate-limit cooldown after per-observation rate-limit error")
	}
	// Subsequent poll within cooldown must skip provider calls.
	provider.mu.Lock()
	provider.fetchObsErrors = nil
	provider.fetchBatches = nil
	provider.mu.Unlock()
	now2 := now.Add(30 * time.Second)
	obs.clock = func() time.Time { return now2 }
	if err := obs.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(provider.fetchBatches) != 0 {
		t.Fatalf("cooldown poll: fetchBatches = %d, want 0 (cooldown must skip provider calls)", len(provider.fetchBatches))
	}
}

// TestPoll_PerObservationNonRateLimitError_MarksRefreshIncomplete (Item 7)
// verifies that a Fetched=false observation carrying a non-rate-limit error is
// routed to refresh-incomplete, NOT cooldown: the repo ETag and sync cursor
// must not advance, and the provider must not enter cooldown.
func TestPoll_PerObservationNonRateLimitError_MarksRefreshIncomplete(t *testing.T) {
	store := testStoreWithSession()
	local := knownPR(1)
	store.prs["p-1"] = []domain.PullRequest{local}

	provider := &fakeProvider{
		repoGuards:     map[string]ports.SCMGuardResult{prKey(testRepo, 0): {ETag: "repo2"}},
		observations:   map[string]ports.SCMObservation{prKey(testRepo, 1): testObs(1)},
		fetchObsErrors: map[string]error{prKey(testRepo, 1): errors.New("gitlab 503")},
	}

	now := time.Unix(1000, 0).UTC()
	obs := newTestObserver(store, provider, &fakeLifecycle{}, now)
	if err := obs.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	// Non-rate-limit errors must NOT enter cooldown.
	if obs.inRateLimitCooldown(now, "github") {
		t.Fatal("github provider must not enter cooldown for a non-rate-limit error")
	}
	// The repo's new ETag ("repo2") must NOT have been cached because the
	// refresh was marked incomplete.
	if got := obs.Cache.RepoPRListETag[prKey(testRepo, 0)]; got == "repo2" {
		t.Fatalf("repo ETag advanced to %q after refresh-incomplete; durable state must not advance", got)
	}
	// The sync cursor must NOT have advanced.
	if cursor := obs.Cache.LastSyncCursor[prKey(testRepo, 0)]; !cursor.IsZero() {
		t.Fatalf("sync cursor advanced to %v after refresh-incomplete; durable state must not advance", cursor)
	}
}

// TestPoll_CommitCheckETagChange_PromotesIndependentOfListing (Item 1)
// verifies that a changed commit-check ETag independently promotes a PR to a
// refresh candidate even when the repository listing is a 304 (so listedPRs is
// empty). CI state changes during a 304 listing must be persisted rather than
// silently dropped. This is the reviewer's non-zero-cursor regression test.
func TestPoll_CommitCheckETagChange_PromotesIndependentOfListing(t *testing.T) {
	store := testStoreWithSession()
	local := knownPR(1)
	local.MetadataHash = "durable-meta"
	local.CIHash = "durable-ci"
	local.ReviewHash = "durable-review"
	store.prs["p-1"] = []domain.PullRequest{local}

	// New CI observation (pending → passing) that should be persisted.
	updated := testObs(1)
	updated.CI.Summary = string(domain.CIPassing)
	updated.CI.HeadSHA = "sha1"
	updated.CI.Checks = []ports.SCMCheckObservation{{Name: "build", Status: string(domain.PRCheckPassed), Conclusion: "success", URL: "ci"}}

	provider := &fakeProvider{
		// Repo-list guard reports 304 (NotModified) against the cached ETag.
		repoGuards: map[string]ports.SCMGuardResult{prKey(testRepo, 0): {ETag: "repo1", NotModified: true}},
		// Commit-check ETag changed.
		checkGuards:  map[string]ports.SCMGuardResult{commitKey(testRepo, "sha1"): {ETag: "ci2"}},
		observations: map[string]ports.SCMObservation{prKey(testRepo, 1): updated},
	}
	lc := &fakeLifecycle{}
	now := time.Unix(1100, 0).UTC()
	obs := newTestObserver(store, provider, lc, now)
	obs.Cache.RepoPRListETag[prKey(testRepo, 0)] = "repo1"
	obs.Cache.CommitChecksETag[commitKey(testRepo, "sha1")] = "ci1"
	// Non-zero cursor: simulates the post-first-poll state where a 304 leaves
	// listedPRs empty.
	obs.Cache.LastSyncCursor[prKey(testRepo, 0)] = now.Add(-time.Hour)

	if err := obs.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}

	// The PR must be fetched despite the 304 listing.
	if len(provider.fetchBatches) != 1 || len(provider.fetchBatches[0]) != 1 || provider.fetchBatches[0][0].Number != 1 {
		t.Fatalf("commit-check ETag change with 304 listing must promote PR to refresh candidate; batches=%#v", provider.fetchBatches)
	}
	// The new CI state must be persisted despite the 304 listing.
	if len(store.writes) == 0 {
		t.Fatalf("expected at least one store write with updated CI state, got 0")
	}
	found := false
	for _, w := range store.writes {
		if w.pr.Number == 1 && w.pr.CI == domain.CIPassing {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("updated CI state (passing) not persisted; writes=%#v", store.writes)
	}
	// The commit-check ETag must advance after successful persistence.
	if got := obs.Cache.CommitChecksETag[commitKey(testRepo, "sha1")]; got != "ci2" {
		t.Fatalf("commit ETag not advanced after successful persist: got %q want ci2", got)
	}
}
