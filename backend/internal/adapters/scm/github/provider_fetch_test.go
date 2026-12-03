package github

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
)

func TestFetchPullRequestsMarksMissingPRNotFound(t *testing.T) {
	fake := newFakeGH(t)
	fx := basePRFixture()
	var pr map[string]any
	fx.prData(func(m map[string]any) { pr = m })
	fake.on(http.MethodPost, "/graphql", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": map[string]any{
				"pr0": map[string]any{"pullRequest": nil},
				"pr1": map[string]any{"pullRequest": pr},
			},
		})
	})
	p := newProviderForTest(t, fake)
	repo := ports.SCMRepo{Provider: "github", Host: "github.com", Owner: "octocat", Name: "hello", Repo: "octocat/hello"}

	obs, err := p.FetchPullRequests(ctx(), []ports.SCMPRRef{
		{Repo: repo, Number: 404},
		{Repo: repo, Number: 42},
	})
	if err != nil {
		t.Fatalf("FetchPullRequests: %v", err)
	}
	if len(obs) != 2 {
		t.Fatalf("observations = %d, want 2", len(obs))
	}
	if obs[0].Fetched || !errors.Is(obs[0].Error, ports.ErrSCMNotFound) {
		t.Fatalf("missing observation = %+v, want Fetched=false ErrSCMNotFound", obs[0])
	}
	if !obs[1].Fetched || obs[1].PR.Number != 42 {
		t.Fatalf("second observation = %+v, want fetched PR 42", obs[1])
	}
}

func TestFetchPullRequestsDoesNotFallbackWhenContextPageComplete(t *testing.T) {
	fake := newFakeGH(t)
	fx := basePRFixture()
	var pr map[string]any
	fx.prData(func(m map[string]any) { pr = m })
	fake.on(http.MethodPost, "/graphql", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if !strings.Contains(string(body), "contexts(first:20)") {
			t.Fatalf("batch query should request 20 contexts, body=%s", body)
		}
		if !strings.Contains(string(body), "pageInfo{ hasNextPage endCursor }") {
			t.Fatalf("batch query should request endCursor for fallback, body=%s", body)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": map[string]any{"pr0": map[string]any{"pullRequest": pr}},
		})
	})
	p := newProviderForTest(t, fake)
	obs, err := p.FetchPullRequests(ctx(), []ports.SCMPRRef{{Repo: ports.SCMRepo{Provider: "github", Host: "github.com", Owner: "octocat", Name: "hello", Repo: "octocat/hello"}, Number: 42}})
	if err != nil {
		t.Fatalf("FetchPullRequests: %v", err)
	}
	if got := fake.callsTo(http.MethodPost, "/graphql"); got != 1 {
		t.Fatalf("graphql calls = %d, want no fallback", got)
	}
	if len(obs) != 1 || len(obs[0].CI.Checks) != 1 || obs[0].CI.Summary != string(domain.CIPassing) {
		t.Fatalf("observation = %#v", obs)
	}
}

func TestFetchPullRequestsFetchesRemainingCheckContexts(t *testing.T) {
	fake := newFakeGH(t)
	fx := basePRFixture()
	var pr map[string]any
	fx.prData(func(m map[string]any) {
		pr = m
		commits := m["commits"].(map[string]any)["nodes"].([]any)[0].(map[string]any)
		commit := commits["commit"].(map[string]any)
		roll := commit["statusCheckRollup"].(map[string]any)
		roll["state"] = "FAILURE"
		ctxs := roll["contexts"].(map[string]any)
		ctxs["nodes"] = []any{
			map[string]any{"__typename": "CheckRun", "name": "visible-pass", "status": "COMPLETED", "conclusion": "SUCCESS"},
		}
		ctxs["pageInfo"] = map[string]any{"hasNextPage": true, "endCursor": "cursor-1"}
	})
	fake.on(http.MethodPost, "/graphql", func(w http.ResponseWriter, r *http.Request) {
		call := fake.callsTo(http.MethodPost, "/graphql")
		body, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		switch call {
		case 1:
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": map[string]any{"pr0": map[string]any{"pullRequest": pr}},
			})
		case 2:
			if !strings.Contains(string(body), `after:\"cursor-1\"`) && !strings.Contains(string(body), `after:"cursor-1"`) {
				t.Fatalf("fallback query missing cursor, body=%s", body)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": map[string]any{"repo": map[string]any{"pullRequest": map[string]any{
					"commits": map[string]any{"nodes": []any{map[string]any{"commit": map[string]any{"statusCheckRollup": map[string]any{
						"contexts": map[string]any{
							"nodes": []any{
								map[string]any{"__typename": "CheckRun", "name": "hidden-fail", "status": "COMPLETED", "conclusion": "FAILURE"},
							},
							"pageInfo": map[string]any{"hasNextPage": false, "endCursor": nil},
						},
					}}}}},
				}}},
			})
		default:
			t.Fatalf("unexpected graphql call %d", call)
		}
	})
	p := newProviderForTest(t, fake)
	obs, err := p.FetchPullRequests(ctx(), []ports.SCMPRRef{{Repo: ports.SCMRepo{Provider: "github", Host: "github.com", Owner: "octocat", Name: "hello", Repo: "octocat/hello"}, Number: 42}})
	if err != nil {
		t.Fatalf("FetchPullRequests: %v", err)
	}
	if got := fake.callsTo(http.MethodPost, "/graphql"); got != 2 {
		t.Fatalf("graphql calls = %d, want batch + fallback", got)
	}
	if len(obs) != 1 {
		t.Fatalf("observations = %#v", obs)
	}
	if obs[0].CI.Summary != string(domain.CIFailing) {
		t.Fatalf("CI summary = %q, want aggregate failing", obs[0].CI.Summary)
	}
	if len(obs[0].CI.Checks) != 2 || len(obs[0].CI.FailedChecks) != 1 || obs[0].CI.FailedChecks[0].Name != "hidden-fail" {
		t.Fatalf("checks not completed from fallback: %#v failed=%#v", obs[0].CI.Checks, obs[0].CI.FailedChecks)
	}
}

func TestFetchPullRequestsFailsWhenCheckContextFallbackFails(t *testing.T) {
	fake := newFakeGH(t)
	fx := basePRFixture()
	var pr map[string]any
	fx.prData(func(m map[string]any) {
		pr = m
		commits := m["commits"].(map[string]any)["nodes"].([]any)[0].(map[string]any)
		commit := commits["commit"].(map[string]any)
		ctxs := commit["statusCheckRollup"].(map[string]any)["contexts"].(map[string]any)
		ctxs["pageInfo"] = map[string]any{"hasNextPage": true, "endCursor": "cursor-1"}
	})
	fake.on(http.MethodPost, "/graphql", func(w http.ResponseWriter, r *http.Request) {
		call := fake.callsTo(http.MethodPost, "/graphql")
		if call == 1 {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": map[string]any{"pr0": map[string]any{"pullRequest": pr}},
			})
			return
		}
		http.Error(w, `{"message":"graphql down"}`, http.StatusInternalServerError)
	})
	p := newProviderForTest(t, fake)
	if _, err := p.FetchPullRequests(ctx(), []ports.SCMPRRef{{Repo: ports.SCMRepo{Provider: "github", Host: "github.com", Owner: "octocat", Name: "hello", Repo: "octocat/hello"}, Number: 42}}); err == nil {
		t.Fatal("FetchPullRequests error = nil, want fallback failure")
	}
}

func TestFetchReviewThreadsUsesLatestWindowWithoutFallbackWhenOldestResolved(t *testing.T) {
	fake := newFakeGH(t)
	fake.on(http.MethodPost, "/graphql", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if !strings.Contains(string(body), "reviewThreads(last:50, before:null)") {
			t.Fatalf("review query should fetch latest 50, body=%s", body)
		}
		if !strings.Contains(string(body), "reviews(last:20, states:[APPROVED,CHANGES_REQUESTED,COMMENTED])") {
			t.Fatalf("review query should fetch decisive and commented review summaries, body=%s", body)
		}
		if !strings.Contains(string(body), "submittedAt body commit") {
			t.Fatalf("review query should request the review body and commit, body=%s", body)
		}
		if !strings.Contains(string(body), "comments(first:5)") {
			t.Fatalf("review query should cap comments per thread, body=%s", body)
		}
		if !strings.Contains(string(body), "pullRequestReview{ databaseId }") {
			t.Fatalf("review query should request each comment's parent review id, body=%s", body)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": map[string]any{"repo": map[string]any{"pullRequest": map[string]any{
				"reviewDecision": "CHANGES_REQUESTED",
				"reviewSummaries": map[string]any{"nodes": []any{
					map[string]any{
						"id":          "review-1",
						"state":       "CHANGES_REQUESTED",
						"url":         "https://github.com/o/r/pull/1#pullrequestreview-1",
						"submittedAt": "2026-06-15T00:00:00Z",
						"body":        "please address the failing test",
						"commit":      map[string]any{"oid": "head-sha-1"},
						"author":      map[string]any{"login": "alice", "__typename": "User"},
					},
					map[string]any{
						"id":          "review-2",
						"state":       "COMMENTED",
						"url":         "https://github.com/o/r/pull/1#pullrequestreview-2",
						"submittedAt": "2026-06-16T00:00:00Z",
						"body":        "non-blocking cleanup suggestion",
						"commit":      map[string]any{"oid": "head-sha-1"},
						"author":      map[string]any{"login": "bob", "__typename": "User"},
					},
				}},
				"reviewThreads": map[string]any{
					"nodes": []any{map[string]any{"id": "latest-resolved", "path": "main.go", "line": 1, "isResolved": true, "comments": map[string]any{"nodes": []any{map[string]any{
						"id": "comment-1", "body": "fix", "url": "https://github.com/o/r/pull/1#discussion_r1", "pullRequestReview": map[string]any{"databaseId": float64(4_876_751_117)}, "author": map[string]any{"login": "alice", "__typename": "User"},
					}}}}},
					"pageInfo": map[string]any{"hasPreviousPage": true, "startCursor": "latest-start"},
				},
			}}},
		})
	})
	p := newProviderForTest(t, fake)
	review, err := p.FetchReviewThreads(ctx(), ports.SCMPRRef{Repo: ports.SCMRepo{Provider: "github", Host: "github.com", Owner: "o", Name: "r", Repo: "o/r"}, Number: 1})
	if err != nil {
		t.Fatalf("FetchReviewThreads: %v", err)
	}
	if got := fake.callsTo(http.MethodPost, "/graphql"); got != 1 {
		t.Fatalf("graphql calls = %d, want no fallback when oldest latest thread is resolved", got)
	}
	if !review.Partial {
		t.Fatalf("review Partial = false, want true because older pages exist")
	}
	if len(review.Threads) != 1 || review.Threads[0].ID != "latest-resolved" {
		t.Fatalf("threads = %#v", review.Threads)
	}
	if len(review.Reviews) != 2 || review.Reviews[0].Author != "alice" || review.Reviews[0].URL != "https://github.com/o/r/pull/1#pullrequestreview-1" || review.Reviews[0].Body != "please address the failing test" || review.Reviews[0].TargetSHA != "head-sha-1" {
		t.Fatalf("reviews = %#v", review.Reviews)
	}
	if review.Reviews[1].Author != "bob" || review.Reviews[1].State != string(domain.ReviewNone) || review.Reviews[1].Body != "non-blocking cleanup suggestion" {
		t.Fatalf("commented review = %#v", review.Reviews[1])
	}
	if len(review.Threads[0].Comments) != 1 || review.Threads[0].Comments[0].ReviewID != "4876751117" || review.Threads[0].Comments[0].URL != "https://github.com/o/r/pull/1#discussion_r1" {
		t.Fatalf("thread comments = %#v", review.Threads[0].Comments)
	}
}

func TestFetchReviewThreadsFetchesOneOlderPageWhenOldestUnresolved(t *testing.T) {
	fake := newFakeGH(t)
	fake.on(http.MethodPost, "/graphql", func(w http.ResponseWriter, r *http.Request) {
		call := fake.callsTo(http.MethodPost, "/graphql")
		body, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		switch call {
		case 1:
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": map[string]any{"repo": map[string]any{"pullRequest": map[string]any{
					"reviewDecision": "CHANGES_REQUESTED",
					"reviewThreads": map[string]any{
						"nodes":    []any{map[string]any{"id": "latest-unresolved", "path": "main.go", "line": 2, "isResolved": false, "comments": map[string]any{"nodes": []any{}}}},
						"pageInfo": map[string]any{"hasPreviousPage": true, "startCursor": "latest-start"},
					},
				}}},
			})
		case 2:
			if !strings.Contains(string(body), `before:\"latest-start\"`) && !strings.Contains(string(body), `before:"latest-start"`) {
				t.Fatalf("older review query missing before cursor, body=%s", body)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": map[string]any{"repo": map[string]any{"pullRequest": map[string]any{
					"reviewDecision": "CHANGES_REQUESTED",
					"reviewThreads": map[string]any{
						"nodes":    []any{map[string]any{"id": "older", "path": "old.go", "line": 1, "isResolved": false, "comments": map[string]any{"nodes": []any{}}}},
						"pageInfo": map[string]any{"hasPreviousPage": true, "startCursor": "older-start"},
					},
				}}},
			})
		default:
			t.Fatalf("unexpected graphql call %d", call)
		}
	})
	p := newProviderForTest(t, fake)
	review, err := p.FetchReviewThreads(ctx(), ports.SCMPRRef{Repo: ports.SCMRepo{Provider: "github", Host: "github.com", Owner: "o", Name: "r", Repo: "o/r"}, Number: 1})
	if err != nil {
		t.Fatalf("FetchReviewThreads: %v", err)
	}
	if got := fake.callsTo(http.MethodPost, "/graphql"); got != githubReviewThreadMaxPages {
		t.Fatalf("graphql calls = %d, want capped at %d", got, githubReviewThreadMaxPages)
	}
	if !review.Partial {
		t.Fatalf("review Partial = false, want true because pagination remains bounded")
	}
	if len(review.Threads) != 2 || review.Threads[0].ID != "older" || review.Threads[1].ID != "latest-unresolved" {
		t.Fatalf("threads order = %#v", review.Threads)
	}
}

// installCheckRunsFake serves the per-commit check-runs endpoint exactly the way
// GitHub does for ETag purposes: 304 when the representation GitHub would return
// for the caller's per_page is unchanged, otherwise 200 with a fresh ETag. The
// authoritative full run list is held behind mu so a test can pivot one run's
// status between calls. This models the real GitHub contract, where the ETag
// covers only the returned page (which is why the old per_page=1 bug existed).
func installCheckRunsFake(t *testing.T, f *fakeGH, owner, repo, sha string, mu *sync.Mutex, runs *[]map[string]any) {
	t.Helper()
	path := repoPath(owner, repo, "commits", sha, "check-runs")
	f.on(http.MethodGet, path, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		perPage := 100
		if q := r.URL.Query().Get("per_page"); q != "" {
			if n, err := strconv.Atoi(q); err == nil && n > 0 {
				perPage = n
			}
		}
		shown := *runs
		if perPage < len(shown) {
			shown = (*runs)[:perPage]
		}
		body, _ := json.Marshal(map[string]any{"total_count": len(*runs), "check_runs": shown})
		sum := sha256.Sum256(body)
		etag := fmt.Sprintf(`W/"%x"`, sum)
		if r.Header.Get("If-None-Match") == etag {
			w.Header().Set("ETag", etag)
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("ETag", etag)
		_, _ = w.Write(body)
	})
}

// TestCommitChecksGuard_OtherRunTransitionInvalidatesGuard is a regression test
// for the "completed checks remain pending" bug: the guard used to condition on
// per_page=1, so GitHub's ETag only covered the first returned run. When a
// DIFFERENT workflow finished, the single-item representation was unchanged and
// GitHub answered 304, leaving Tallpine stuck on "Checks running" until the five-minute
// forced refresh. The guard must now track the complete run set.
func TestCommitChecksGuard_OtherRunTransitionInvalidatesGuard(t *testing.T) {
	f := newFakeGH(t)
	const owner, repo, sha = "octocat", "hello", "abc123"
	var mu sync.Mutex
	runs := []map[string]any{
		{"id": 1, "name": "lint", "status": "completed", "conclusion": "success"},
		{"id": 2, "name": "test", "status": "in_progress", "conclusion": ""},
	}
	installCheckRunsFake(t, f, owner, repo, sha, &mu, &runs)
	p := newProviderForTest(t, f)
	repoRef := ports.SCMRepo{Provider: "github", Host: "github.com", Owner: owner, Name: repo, Repo: owner + "/" + repo}

	// First poll: no cached ETag, must be a fresh fetch -> NotModified=false.
	res, err := p.CommitChecksGuard(ctx(), repoRef, sha, "")
	if err != nil {
		t.Fatalf("first CommitChecksGuard: %v", err)
	}
	if res.NotModified {
		t.Fatal("first poll reported NotModified with no cached ETag")
	}
	if res.ETag == "" {
		t.Fatal("first poll returned an empty ETag")
	}

	// Second poll: representation unchanged -> 304 -> NotModified=true.
	res, err = p.CommitChecksGuard(ctx(), repoRef, sha, res.ETag)
	if err != nil {
		t.Fatalf("unchanged CommitChecksGuard: %v", err)
	}
	if !res.NotModified {
		t.Fatal("unchanged check-runs representation reported NotModified=false")
	}

	// Third poll: the FIRST returned run is stable, but a DIFFERENT run
	// transitions in_progress -> completed. With the old per_page=1 guard this
	// returned 304 and Tallpine kept "Checks running". With the complete-representation
	// guard the full body changed, so GitHub sends a fresh ETag -> NotModified=false.
	mu.Lock()
	runs = []map[string]any{
		{"id": 1, "name": "lint", "status": "completed", "conclusion": "success"},
		{"id": 2, "name": "test", "status": "completed", "conclusion": "success"},
	}
	mu.Unlock()
	res, err = p.CommitChecksGuard(ctx(), repoRef, sha, res.ETag)
	if err != nil {
		t.Fatalf("transitioned CommitChecksGuard: %v", err)
	}
	if res.NotModified {
		t.Fatal("guard stayed NotModified after a non-first run transitioned (per_page=1 regression)")
	}
}

// TestCommitChecksGuard_PaginatedFingerprintInvalidatesLaterPageRun verifies the
// paginated path: when a commit carries more than one page of check runs, the
// guard fingerprints the complete set so a transition on a LATER page (invisible
// to the first page's ETag) still invalidates the guard.
func TestCommitChecksGuard_PaginatedFingerprintInvalidatesLaterPageRun(t *testing.T) {
	f := newFakeGH(t)
	const owner, repo, sha = "octocat", "hello", "abc123"
	path := repoPath(owner, repo, "commits", sha, "check-runs")

	var mu sync.Mutex
	// 150 runs: page 1 holds runs 1..100, page 2 holds 101..150. The first-page
	// ETag only reflects runs 1..100; the transition happens on a page-2 run.
	page1 := make([]map[string]any, 0, githubCheckRunsPageSize)
	for i := 1; i <= 100; i++ {
		page1 = append(page1, map[string]any{"id": i, "name": fmt.Sprintf("job-%d", i), "status": "completed", "conclusion": "success"})
	}
	page2 := make([]map[string]any, 0, 50)
	for i := 101; i <= 150; i++ {
		status, conclusion := "completed", "success"
		if i == 150 {
			// The run whose transition the first page's ETag cannot see.
			status, conclusion = "in_progress", ""
		}
		page2 = append(page2, map[string]any{"id": i, "name": fmt.Sprintf("job-%d", i), "status": status, "conclusion": conclusion})
	}
	state := &struct {
		page1 []map[string]any
		page2 []map[string]any
	}{page1: page1, page2: page2}

	f.on(http.MethodGet, path, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		pageNum := 1
		if q := r.URL.Query().Get("page"); q != "" {
			if n, err := strconv.Atoi(q); err == nil && n > 0 {
				pageNum = n
			}
		}
		var shown []map[string]any
		switch pageNum {
		case 1:
			shown = state.page1
		case 2:
			shown = state.page2
		}
		body, _ := json.Marshal(map[string]any{"total_count": 150, "check_runs": shown})
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("ETag", fmt.Sprintf(`W/"%x"`, sha256.Sum256(body)))
		_, _ = w.Write(body)
	})
	p := newProviderForTest(t, f)
	repoRef := ports.SCMRepo{Provider: "github", Host: "github.com", Owner: owner, Name: repo, Repo: owner + "/" + repo}

	res, err := p.CommitChecksGuard(ctx(), repoRef, sha, "")
	if err != nil {
		t.Fatalf("first paginated guard: %v", err)
	}
	if res.NotModified {
		t.Fatal("first paginated poll reported NotModified")
	}
	firstFingerprint := res.ETag

	// Unchanged set -> NotModified=true.
	res, err = p.CommitChecksGuard(ctx(), repoRef, sha, firstFingerprint)
	if err != nil {
		t.Fatalf("unchanged paginated guard: %v", err)
	}
	if !res.NotModified {
		t.Fatal("unchanged page-2 content reported NotModified=false")
	}

	// Only a page-2 run transitions; page 1 (whose ETag page-1 callers would see)
	// is untouched. The fingerprint over the whole set must change.
	mu.Lock()
	state.page2[49] = map[string]any{"id": 150, "name": "job-150", "status": "completed", "conclusion": "success"}
	mu.Unlock()
	res, err = p.CommitChecksGuard(ctx(), repoRef, sha, firstFingerprint)
	if err != nil {
		t.Fatalf("transitioned paginated guard: %v", err)
	}
	if res.NotModified {
		t.Fatal("guard stayed NotModified after a page-2 run transitioned (fingerprint bug)")
	}
}

// A ref the batch query cannot resolve (null pullRequest — deleted repo,
// revoked access, dead rename redirect) yields a positionally aligned
// Fetched=false placeholder carrying ErrNotFound, so the observer can log the
// permanent miss at Debug instead of warning every tick.
func TestFetchPullRequestsStampsNotFoundPlaceholder(t *testing.T) {
	fake := newFakeGH(t)
	fx := basePRFixture()
	var pr map[string]any
	fx.prData(func(m map[string]any) { pr = m })
	fake.on(http.MethodPost, "/graphql", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": map[string]any{
				"pr0": map[string]any{"pullRequest": nil},
				"pr1": map[string]any{"pullRequest": pr},
			},
		})
	})
	p := newProviderForTest(t, fake)
	repoGone := ports.SCMRepo{Provider: "github", Host: "github.com", Owner: "gone", Name: "repo", Repo: "gone/repo"}
	repoOK := ports.SCMRepo{Provider: "github", Host: "github.com", Owner: "octocat", Name: "hello", Repo: "octocat/hello"}
	obs, err := p.FetchPullRequests(ctx(), []ports.SCMPRRef{
		{Repo: repoGone, Number: 7, URL: "https://github.com/gone/repo/pull/7"},
		{Repo: repoOK, Number: 42},
	})
	if err != nil {
		t.Fatalf("FetchPullRequests: %v", err)
	}
	if len(obs) != 2 {
		t.Fatalf("observations = %d, want 2 (positionally aligned)", len(obs))
	}
	if obs[0].Fetched || !errors.Is(obs[0].Error, ports.ErrSCMNotFound) {
		t.Fatalf("missing PR placeholder = Fetched:%v Error:%v, want Fetched=false wrapping ErrSCMNotFound", obs[0].Fetched, obs[0].Error)
	}
	if obs[0].Repo != "gone/repo" || obs[0].PR.Number != 7 {
		t.Fatalf("placeholder identity = %s#%d, want gone/repo#7", obs[0].Repo, obs[0].PR.Number)
	}
	if !obs[1].Fetched || obs[1].PR.Number != 42 {
		t.Fatalf("aligned hit = Fetched:%v #%d, want fetched #42 at index 1", obs[1].Fetched, obs[1].PR.Number)
	}
}

// TestMergeabilityObservation_UnstableOutranksBlockers pins issue #2401: an
// UNSTABLE PR is mergeable-with-a-failing-optional-check, so it must NOT be
// downgraded to blocked by the ci/review/draft blockers. doc.go rule (3) beats
// rules (5) and (6), matching the mergeabilityFromGraphQL sibling.
func TestMergeabilityObservation_UnstableOutranksBlockers(t *testing.T) {
	cases := []struct {
		name         string
		mergeable    string
		state        string
		ci           string
		review       string
		draft        bool
		want         domain.Mergeability
		wantBlockers []string
		wantBehind   bool
	}{
		{
			// The repro from the issue: optional codecov fails, rollup is
			// FAILURE (-> ci failing), review approved, GitHub still merges.
			name:      "unstable with failing ci stays unstable",
			mergeable: "MERGEABLE", state: "UNSTABLE",
			ci:     string(domain.CIFailing),
			review: string(domain.ReviewApproved),
			want:   domain.MergeUnstable,
		},
		{
			name:      "unstable with changes requested stays unstable",
			mergeable: "MERGEABLE", state: "UNSTABLE",
			ci:     string(domain.CIPassing),
			review: string(domain.ReviewChangesRequest),
			want:   domain.MergeUnstable,
		},
		{
			name:      "unstable behind base keeps the behind_base signal",
			mergeable: "MERGEABLE", state: "BEHIND_BASE",
			ci:         string(domain.CIFailing),
			want:       domain.MergeBlocked,
			wantBehind: true, wantBlockers: []string{"behind_base", "ci_failing"},
		},
		// Regressions guarded: the non-UNSTABLE paths must be untouched.
		{
			name:      "conflicting still wins",
			mergeable: "CONFLICTING", state: "DIRTY",
			want: domain.MergeConflicting, wantBlockers: []string{"conflicts"},
		},
		{
			name:      "blocked by provider still collects every blocker",
			mergeable: "MERGEABLE", state: "BLOCKED",
			ci: string(domain.CIFailing), review: string(domain.ReviewChangesRequest), draft: true,
			want:         domain.MergeBlocked,
			wantBlockers: []string{"blocked_by_provider", "draft", "ci_failing", "changes_requested"},
		},
		{
			name:      "clean + failing ci still blocks",
			mergeable: "MERGEABLE", state: "CLEAN",
			ci:   string(domain.CIFailing),
			want: domain.MergeBlocked, wantBlockers: []string{"ci_failing"},
		},
		{
			name:      "clean + approved is mergeable",
			mergeable: "MERGEABLE", state: "CLEAN",
			ci: string(domain.CIPassing), review: string(domain.ReviewApproved),
			want: domain.MergeMergeable,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := mergeabilityObservation(tc.mergeable, tc.state, tc.ci, tc.review, tc.draft)
			if got.State != string(tc.want) {
				t.Fatalf("State = %q, want %q", got.State, tc.want)
			}
			if got.Mergeable != (tc.want == domain.MergeMergeable) {
				t.Fatalf("Mergeable = %v for state %q", got.Mergeable, got.State)
			}
			if got.Conflict != (tc.want == domain.MergeConflicting) {
				t.Fatalf("Conflict = %v for state %q", got.Conflict, got.State)
			}
			if got.BehindBase != tc.wantBehind {
				t.Fatalf("BehindBase = %v, want %v", got.BehindBase, tc.wantBehind)
			}
			if tc.wantBlockers == nil {
				if len(got.Blockers) != 0 {
					t.Fatalf("Blockers = %v, want none", got.Blockers)
				}
				return
			}
			if strings.Join(got.Blockers, ",") != strings.Join(tc.wantBlockers, ",") {
				t.Fatalf("Blockers = %v, want %v", got.Blockers, tc.wantBlockers)
			}
		})
	}
}

// A failing `files` connection on one PR must not fail the batch: every PR is
// still observed, the affected one just carries no paths.
func TestFetchPullRequestsToleratesFilesConnectionErrors(t *testing.T) {
	fake := newFakeGH(t)
	fx := basePRFixture()
	var pr map[string]any
	fx.prData(func(m map[string]any) { pr = m })
	fake.on(http.MethodPost, "/graphql", func(w http.ResponseWriter, r *http.Request) {
		data := map[string]any{}
		for i, n := range []int{1, 2} {
			c := map[string]any{}
			for k, v := range pr {
				c[k] = v
			}
			c["number"] = n
			if i == 0 {
				c["files"] = nil
			} else {
				c["files"] = map[string]any{"nodes": []any{map[string]any{"path": "ok.go"}}}
			}
			data["pr"+string(rune('0'+i))] = map[string]any{"pullRequest": c}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"data": data, "errors": []any{
			map[string]any{"message": "Something went wrong while executing your query.", "path": []any{"pr0", "pullRequest", "files"}},
		}})
	})
	p := newAccountProvider(t, fake, fakeAccounts{})
	obs, err := p.FetchPullRequests(ctx(), []ports.SCMPRRef{repoRef("alice", "a", 1), repoRef("alice", "a", 2)})
	if err != nil {
		t.Fatalf("a files error failed the whole batch: %v", err)
	}
	if !obs[0].Fetched || obs[0].PR.Paths != nil || !obs[1].Fetched || len(obs[1].PR.Paths) != 1 {
		t.Fatalf("obs = %+v / %+v, want both observed, #1 without paths and #2 with ok.go", obs[0].PR, obs[1].PR)
	}
}

// Errors outside `files` still fail the batch.
func TestFetchPullRequestsStillFailsOnOtherGraphQLErrors(t *testing.T) {
	fake := newFakeGH(t)
	fake.on(http.MethodPost, "/graphql", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{}, "errors": []any{
			map[string]any{"message": "boom", "path": []any{"pr0", "pullRequest", "mergeable"}},
		}})
	})
	p := newAccountProvider(t, fake, fakeAccounts{})
	if _, err := p.FetchPullRequests(ctx(), []ports.SCMPRRef{repoRef("alice", "a", 1)}); err == nil {
		t.Fatal("a non-files GraphQL error must still fail the batch")
	}
}
