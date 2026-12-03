package gitlab

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
)

func TestFetchReviewThreads(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v4/projects/myorg%2Fmyrepo/merge_requests/1/discussions", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode([]map[string]any{
			{
				"id":              "disc-1",
				"individual_note": false,
				"notes": []map[string]any{
					{
						"id":         100,
						"body":       "Please fix this",
						"system":     false,
						"resolvable": true,
						"resolved":   false,
						"author":     map[string]any{"username": "reviewer1"},
						"position":   map[string]any{"new_path": "main.go", "new_line": 42},
					},
				},
			},
			{
				"id":              "disc-2",
				"individual_note": false,
				"notes": []map[string]any{
					{
						"id":         101,
						"body":       "System message",
						"system":     true,
						"resolvable": false,
						"author":     map[string]any{"username": "gitlab-bot"},
					},
				},
			},
		})
	})
	mux.HandleFunc("/api/v4/projects/myorg%2Fmyrepo/merge_requests/1/approvals", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{
			"approved":           false,
			"approvals_required": 1,
			"approved_by": []map[string]any{
				{"user": map[string]any{"username": "reviewer1"}, "approved_at": "2025-01-15T10:30:00Z"},
			},
		})
	})
	_, p := testServer(t, mux)
	repo := ports.SCMRepo{Provider: "gitlab", Owner: "myorg", Name: "myrepo", Repo: "myorg/myrepo"}
	ref := ports.SCMPRRef{Repo: repo, Number: 1, URL: "https://gitlab.com/myorg/myrepo/-/merge_requests/1"}

	review, err := p.FetchReviewThreads(context.Background(), ref)
	if err != nil {
		t.Fatal(err)
	}
	if review.Decision != "review_required" {
		t.Errorf("Decision = %q, want %q", review.Decision, "review_required")
	}
	if len(review.Threads) != 1 {
		t.Fatalf("Threads = %d, want 1 (system note discussion should be filtered)", len(review.Threads))
	}
	th := review.Threads[0]
	if th.Resolved {
		t.Error("expected thread to be unresolved")
	}
	if th.Path != "main.go" {
		t.Errorf("Path = %q, want %q", th.Path, "main.go")
	}
	if th.Line != 42 {
		t.Errorf("Line = %d, want %d", th.Line, 42)
	}
	if len(review.Reviews) != 1 {
		t.Fatalf("Reviews = %d, want 1", len(review.Reviews))
	}
	wantSubmittedAt := time.Date(2025, 1, 15, 10, 30, 0, 0, time.UTC)
	if !review.Reviews[0].SubmittedAt.Equal(wantSubmittedAt) {
		t.Errorf("Reviews[0].SubmittedAt = %v, want %v", review.Reviews[0].SubmittedAt, wantSubmittedAt)
	}
}

// TestFetchReviewThreads_SingleApprovalsCall verifies that FetchReviewThreads
// makes exactly ONE approvals API call, not two. The
// previous implementation called fetchApprovalDecision AND re-fetched the
// approvals endpoint separately.
func TestFetchReviewThreads_SingleApprovalsCall(t *testing.T) {
	approvalsHits := 0
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v4/projects/myorg%2Fmyrepo/merge_requests/1/discussions", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode([]any{})
	})
	mux.HandleFunc("/api/v4/projects/myorg%2Fmyrepo/merge_requests/1/approvals", func(w http.ResponseWriter, r *http.Request) {
		approvalsHits++
		json.NewEncoder(w).Encode(map[string]any{
			"approved":           true,
			"approvals_required": 2,
			"approved_by": []map[string]any{
				{"user": map[string]any{"username": "reviewer1"}, "approved_at": "2025-01-15T10:30:00Z"},
				{"user": map[string]any{"username": "reviewer2"}, "approved_at": "2025-01-15T11:00:00Z"},
			},
		})
	})
	_, p := testServer(t, mux)
	repo := ports.SCMRepo{Provider: "gitlab", Host: "gitlab.com", Owner: "myorg", Name: "myrepo", Repo: "myorg/myrepo"}
	ref := ports.SCMPRRef{Repo: repo, Number: 1, URL: "https://gitlab.com/myorg/myrepo/-/merge_requests/1"}

	review, err := p.FetchReviewThreads(context.Background(), ref)
	if err != nil {
		t.Fatal(err)
	}
	if approvalsHits != 1 {
		t.Fatalf("approvals endpoint hit %d times, want exactly 1", approvalsHits)
	}
	if review.Decision != "approved" {
		t.Errorf("Decision = %q, want %q", review.Decision, "approved")
	}
	if len(review.Reviews) != 2 {
		t.Fatalf("Reviews = %d, want 2", len(review.Reviews))
	}
	wantFirst := time.Date(2025, 1, 15, 10, 30, 0, 0, time.UTC)
	if !review.Reviews[0].SubmittedAt.Equal(wantFirst) {
		t.Errorf("Reviews[0].SubmittedAt = %v, want %v", review.Reviews[0].SubmittedAt, wantFirst)
	}
	wantSecond := time.Date(2025, 1, 15, 11, 0, 0, 0, time.UTC)
	if !review.Reviews[1].SubmittedAt.Equal(wantSecond) {
		t.Errorf("Reviews[1].SubmittedAt = %v, want %v", review.Reviews[1].SubmittedAt, wantSecond)
	}
}

// TestApprovalsDedup_BetweenFetchPullRequestsAndFetchReviewThreads verifies
// ticket 04's core behavior: when FetchPullRequests and FetchReviewThreads run
// for the same MR in the same observer cycle, the /merge_requests/:iid/approvals
// endpoint is hit exactly ONCE — not twice. The first call (fetchApprovalDecision
// inside FetchPullRequests) fetches and caches the approvals; the second call
// (FetchReviewThreads) serves the cached copy from memory with zero network I/O.
//
// This is the single highest-impact deduplication: one eliminated HTTP
// round-trip per active MR per review-refresh cycle. The 304 from the ETag
// cache (which still counts against rate limits) is avoided entirely.
func TestApprovalsDedup_BetweenFetchPullRequestsAndFetchReviewThreads(t *testing.T) {
	var approvalsHits atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v4/projects/myorg%2Fmyrepo/merge_requests/1", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(mrDetailFixture(1, "base123"))
	})
	mux.HandleFunc("/api/v4/projects/myorg%2Fmyrepo/pipelines", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode([]map[string]any{
			{"id": 100, "status": "success", "sha": "abc123"},
		})
	})
	mux.HandleFunc("/api/v4/projects/myorg%2Fmyrepo/pipelines/100/jobs", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode([]map[string]any{
			{"id": 200, "name": "build", "status": "success", "web_url": "https://gitlab.com/jobs/200"},
		})
	})
	mux.HandleFunc("/api/v4/projects/myorg%2Fmyrepo/merge_requests/1/discussions", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode([]any{})
	})
	mux.HandleFunc("/api/v4/projects/myorg%2Fmyrepo/merge_requests/1/approvals", func(w http.ResponseWriter, r *http.Request) {
		approvalsHits.Add(1)
		json.NewEncoder(w).Encode(map[string]any{
			"approved":           true,
			"approvals_required": 1,
			"approved_by": []map[string]any{
				{"user": map[string]any{"username": "reviewer1"}},
			},
		})
	})
	_, p := testServer(t, mux)
	repo := ports.SCMRepo{Provider: "gitlab", Host: "gitlab.com", Owner: "myorg", Name: "myrepo", Repo: "myorg/myrepo"}
	ref := ports.SCMPRRef{Repo: repo, Number: 1, URL: "https://gitlab.com/myorg/myrepo/-/merge_requests/1"}

	// 1. FetchPullRequests runs first (the observer's PR-facts refresh). This
	//    fetches approvals via fetchApprovalDecision, which populates the
	//    approvals cache.
	obs, err := p.FetchPullRequests(context.Background(), []ports.SCMPRRef{ref})
	if err != nil {
		t.Fatalf("FetchPullRequests: %v", err)
	}
	if len(obs) != 1 || !obs[0].Fetched {
		t.Fatalf("expected one fetched observation, got %+v", obs)
	}
	if obs[0].Review.Decision != "approved" {
		t.Errorf("FetchPullRequests Review.Decision = %q, want %q", obs[0].Review.Decision, "approved")
	}
	hitsAfterFetchPR := approvalsHits.Load()
	if hitsAfterFetchPR != 1 {
		t.Fatalf("approvals endpoint hit %d times after FetchPullRequests, want 1", hitsAfterFetchPR)
	}

	// 2. FetchReviewThreads runs second (the observer's review-thread refresh).
	//    It must serve the cached approvals from memory — zero additional HTTP
	//    round-trips to the approvals endpoint.
	review, err := p.FetchReviewThreads(context.Background(), ref)
	if err != nil {
		t.Fatalf("FetchReviewThreads: %v", err)
	}
	if got := approvalsHits.Load(); got != 1 {
		t.Errorf("approvals endpoint hit %d times after FetchReviewThreads, want 1 (served from cache)", got)
	}
	// The cached approvals must still produce the correct review decision and
	// approval summaries — serving from cache must not lose data.
	if review.Decision != "approved" {
		t.Errorf("FetchReviewThreads Decision = %q, want %q (cached approvals must preserve decision)", review.Decision, "approved")
	}
	if len(review.Reviews) != 1 {
		t.Fatalf("FetchReviewThreads Reviews = %d, want 1 (cached approvals must preserve summaries)", len(review.Reviews))
	}
	if review.Reviews[0].Author != "reviewer1" {
		t.Errorf("FetchReviewThreads Reviews[0].Author = %q, want %q", review.Reviews[0].Author, "reviewer1")
	}
	if !review.Reviews[0].SubmittedAt.IsZero() {
		t.Errorf("FetchReviewThreads Reviews[0].SubmittedAt = %v, want zero (approved_at absent in fixture)", review.Reviews[0].SubmittedAt)
	}
}

// TestApprovalsDedup_TTLExpiry verifies that after the approvals TTL (60s)
// elapses, a second FetchReviewThreads call hits the approvals endpoint again
// (the cache entry has expired and a fresh fetch is required). This guards the
// staleness bound (~60s, one poll interval) so cached approvals do not persist
// beyond their freshness window.
func TestApprovalsDedup_TTLExpiry(t *testing.T) {
	var approvalsHits atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v4/projects/myorg%2Fmyrepo/merge_requests/1/discussions", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode([]any{})
	})
	mux.HandleFunc("/api/v4/projects/myorg%2Fmyrepo/merge_requests/1/approvals", func(w http.ResponseWriter, r *http.Request) {
		approvalsHits.Add(1)
		json.NewEncoder(w).Encode(map[string]any{
			"approved":           true,
			"approvals_required": 1,
			"approved_by": []map[string]any{
				{"user": map[string]any{"username": "reviewer1"}},
			},
		})
	})
	_, p := testServer(t, mux)
	repo := ports.SCMRepo{Provider: "gitlab", Host: "gitlab.com", Owner: "myorg", Name: "myrepo", Repo: "myorg/myrepo"}
	ref := ports.SCMPRRef{Repo: repo, Number: 1, URL: "https://gitlab.com/myorg/myrepo/-/merge_requests/1"}

	// Inject a controllable clock so TTL expiry is fast and deterministic
	// (no real sleeping). syntheticClock is defined in cache_test.go.
	clock := &syntheticClock{t: time.Now()}
	p.cache.now = clock.now

	// First FetchReviewThreads — cache miss, fetches via HTTP.
	if _, err := p.FetchReviewThreads(context.Background(), ref); err != nil {
		t.Fatalf("first FetchReviewThreads: %v", err)
	}
	if got := approvalsHits.Load(); got != 1 {
		t.Fatalf("approvals endpoint hit %d times after first call, want 1", got)
	}

	// Second FetchReviewThreads within TTL — cache hit, no HTTP round-trip.
	if _, err := p.FetchReviewThreads(context.Background(), ref); err != nil {
		t.Fatalf("second FetchReviewThreads (within TTL): %v", err)
	}
	if got := approvalsHits.Load(); got != 1 {
		t.Errorf("approvals endpoint hit %d times after second call (within TTL), want 1 (cache hit)", got)
	}

	// Advance past the approvals TTL (60s). The cached entry must now be
	// treated as a miss, so the next FetchReviewThreads fetches again.
	clock.advance(approvalsCacheTTL + time.Second)
	if _, err := p.FetchReviewThreads(context.Background(), ref); err != nil {
		t.Fatalf("third FetchReviewThreads (after TTL): %v", err)
	}
	if got := approvalsHits.Load(); got != 2 {
		t.Errorf("approvals endpoint hit %d times after TTL expiry, want 2 (cache expired, must refetch)", got)
	}
}

// TestFetchReviewThreads_StableReviewIDs verifies that review summaries have
// stable, unique IDs so multiple approvers don't overwrite each other in
// persistence
func TestFetchReviewThreads_StableReviewIDs(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v4/projects/myorg%2Fmyrepo/merge_requests/1/discussions", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode([]any{})
	})
	mux.HandleFunc("/api/v4/projects/myorg%2Fmyrepo/merge_requests/1/approvals", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{
			"approved":           true,
			"approvals_required": 2,
			"approved_by": []map[string]any{
				{"user": map[string]any{"username": "reviewer1"}},
				{"user": map[string]any{"username": "reviewer2"}},
			},
		})
	})
	_, p := testServer(t, mux)
	repo := ports.SCMRepo{Provider: "gitlab", Host: "gitlab.com", Owner: "myorg", Name: "myrepo", Repo: "myorg/myrepo"}
	ref := ports.SCMPRRef{Repo: repo, Number: 1, URL: "https://gitlab.com/myorg/myrepo/-/merge_requests/1"}

	review, err := p.FetchReviewThreads(context.Background(), ref)
	if err != nil {
		t.Fatal(err)
	}
	if len(review.Reviews) != 2 {
		t.Fatalf("Reviews = %d, want 2", len(review.Reviews))
	}
	seen := map[string]bool{}
	for _, r := range review.Reviews {
		if r.ID == "" {
			t.Error("review summary has empty ID — multiple approvers would overwrite each other")
		}
		if seen[r.ID] {
			t.Errorf("duplicate review ID %q — approvers collide in persistence", r.ID)
		}
		seen[r.ID] = true
		if r.Author == "reviewer1" && r.ID != "approval:reviewer1" {
			t.Errorf("reviewer1 ID = %q, want %q", r.ID, "approval:reviewer1")
		}
		if r.Author == "reviewer2" && r.ID != "approval:reviewer2" {
			t.Errorf("reviewer2 ID = %q, want %q", r.ID, "approval:reviewer2")
		}
	}
}

// TestFetchApprovalDecision_TrustsApprovedField verifies that the approved
// field is trusted regardless of len(approved_by) — approved_by can contain
// approvals that don't satisfy the applicable rules
func TestFetchApprovalDecision_TrustsApprovedField(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v4/projects/myorg%2Fmyrepo/merge_requests/1/approvals", func(w http.ResponseWriter, r *http.Request) {
		// approved=true but approved_by is EMPTY — the adapter must trust
		// the approved field, not compare len(approved_by).
		json.NewEncoder(w).Encode(map[string]any{
			"approved":           true,
			"approvals_required": 2,
			"approved_by":        []any{},
		})
	})
	_, p := testServer(t, mux)
	repo := ports.SCMRepo{Provider: "gitlab", Host: "gitlab.com", Owner: "myorg", Name: "myrepo", Repo: "myorg/myrepo"}

	decision, err := p.fetchApprovalDecision(context.Background(), repo, 1)
	if err != nil {
		t.Fatal(err)
	}
	if decision != "approved" {
		t.Errorf("decision = %q, want %q (must trust approved field, not len(approved_by))", decision, "approved")
	}
}

// TestFetchApprovalDecision_NotApproved verifies that approved=false with
// approvals_required>0 yields ReviewRequired
func TestFetchApprovalDecision_NotApproved(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v4/projects/myorg%2Fmyrepo/merge_requests/1/approvals", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{
			"approved":           false,
			"approvals_required": 2,
			"approved_by": []map[string]any{
				{"user": map[string]any{"username": "reviewer1"}},
			},
		})
	})
	_, p := testServer(t, mux)
	repo := ports.SCMRepo{Provider: "gitlab", Host: "gitlab.com", Owner: "myorg", Name: "myrepo", Repo: "myorg/myrepo"}

	decision, err := p.fetchApprovalDecision(context.Background(), repo, 1)
	if err != nil {
		t.Fatal(err)
	}
	if decision != "review_required" {
		t.Errorf("decision = %q, want %q", decision, "review_required")
	}
}

// TestApprovalDecision is a table test covering every combination of
// approved / approvals_required / approved_by that approvalDecision must
// handle, including the vacuous-approval case (approved=true,
// approvals_required=0, approved_by empty) which must report ReviewNone.
func TestApprovalDecision(t *testing.T) {
	tests := []struct {
		name              string
		approved          bool
		approvalsRequired int
		approvedByCount   int
		want              domain.ReviewDecision
	}{
		{
			name:              "vacuous approval: approved, no rules, no approvers",
			approved:          true,
			approvalsRequired: 0,
			approvedByCount:   0,
			want:              domain.ReviewNone,
		},
		{
			name:              "approved with approvals_required > 0",
			approved:          true,
			approvalsRequired: 2,
			approvedByCount:   0,
			want:              domain.ReviewApproved,
		},
		{
			name:              "approved with approvers present",
			approved:          true,
			approvalsRequired: 0,
			approvedByCount:   1,
			want:              domain.ReviewApproved,
		},
		{
			name:              "not approved, approvals_required > 0",
			approved:          false,
			approvalsRequired: 2,
			approvedByCount:   0,
			want:              domain.ReviewRequired,
		},
		{
			name:              "not approved, no rules, no approvers",
			approved:          false,
			approvalsRequired: 0,
			approvedByCount:   0,
			want:              domain.ReviewNone,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := restApprovals{
				Approved:          tt.approved,
				ApprovalsRequired: tt.approvalsRequired,
			}
			for i := 0; i < tt.approvedByCount; i++ {
				a.ApprovedBy = append(a.ApprovedBy, struct {
					User struct {
						Username string `json:"username"`
					} `json:"user"`
					ApprovedAt *time.Time `json:"approved_at"`
				}{
					User: struct {
						Username string `json:"username"`
					}{
						Username: "reviewer1",
					},
				})
			}
			got := approvalDecision(a)
			if got != tt.want {
				t.Errorf("approvalDecision(%+v) = %q, want %q", a, got, tt.want)
			}
		})
	}
}

// TestFetchReviewThreads_DiscussionsPagination verifies that when an MR has
// more than one page of discussions, all pages are fetched by following the
// Link header
func TestFetchReviewThreads_DiscussionsPagination(t *testing.T) {
	page := 1
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v4/projects/myorg%2Fmyrepo/merge_requests/1/discussions", func(w http.ResponseWriter, r *http.Request) {
		if page == 1 {
			discs := make([]map[string]any, reviewDiscussionPageSize)
			for i := range discs {
				discs[i] = map[string]any{
					"id":              fmt.Sprintf("disc-%d", i),
					"individual_note": false,
					"notes": []map[string]any{{
						"id": 100 + i, "body": "comment", "system": false,
						"resolvable": true, "resolved": true,
						"author": map[string]any{"username": "reviewer1"},
					}},
				}
			}
			w.Header().Set("Link", fmt.Sprintf(`<http://%s/api/v4/projects/myorg%%2Fmyrepo/merge_requests/1/discussions?per_page=%d&page=2>; rel="next"`, r.Host, reviewDiscussionPageSize))
			json.NewEncoder(w).Encode(discs)
			page = 2
			return
		}
		// Page 2: 30 more discussions, no next link.
		discs := make([]map[string]any, 30)
		for i := range discs {
			discs[i] = map[string]any{
				"id":              fmt.Sprintf("disc-extra-%d", i),
				"individual_note": false,
				"notes": []map[string]any{{
					"id": 200 + i, "body": "extra comment", "system": false,
					"resolvable": true, "resolved": false,
					"author": map[string]any{"username": "reviewer2"},
				}},
			}
		}
		json.NewEncoder(w).Encode(discs)
	})
	mux.HandleFunc("/api/v4/projects/myorg%2Fmyrepo/merge_requests/1/approvals", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"approved": false, "approvals_required": 0, "approved_by": []any{}})
	})
	_, p := testServer(t, mux)
	repo := ports.SCMRepo{Provider: "gitlab", Host: "gitlab.com", Owner: "myorg", Name: "myrepo", Repo: "myorg/myrepo"}
	ref := ports.SCMPRRef{Repo: repo, Number: 1, URL: "https://gitlab.com/myorg/myrepo/-/merge_requests/1"}

	review, err := p.FetchReviewThreads(context.Background(), ref)
	if err != nil {
		t.Fatal(err)
	}
	totalWant := reviewDiscussionPageSize + 30
	if len(review.Threads) != totalWant {
		t.Errorf("Threads = %d, want %d (pagination must follow Link rel=next)", len(review.Threads), totalWant)
	}
	// Pagination completed naturally (no next link on page 2) — Partial must be false.
	if review.Partial {
		t.Error("Partial = true, want false (all discussions fetched, no truncation)")
	}
}

// TestFetchReviewThreads_DiscussionsTruncated verifies that Partial is set to
// true only when the 10-page pagination cap is hit (actual truncation), not
// whenever a full page is returned. Previously Partial was set based on
// len(discussions) >= pageSize, which was true even for a single full page.
func TestFetchReviewThreads_DiscussionsTruncated(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v4/projects/myorg%2Fmyrepo/merge_requests/1/discussions", func(w http.ResponseWriter, r *http.Request) {
		// Always return a full page and always include a next link, simulating
		// a repo with more than 10 pages of discussions (1000+).
		discs := make([]map[string]any, reviewDiscussionPageSize)
		for i := range discs {
			discs[i] = map[string]any{
				"id":              fmt.Sprintf("disc-%s-%d", r.URL.Query().Get("page"), i),
				"individual_note": false,
				"notes": []map[string]any{{
					"id": 100 + i, "body": "comment", "system": false,
					"resolvable": true, "resolved": true,
					"author": map[string]any{"username": "reviewer1"},
				}},
			}
		}
		w.Header().Set("Link", fmt.Sprintf(`<http://%s/api/v4/projects/myorg%%2Fmyrepo/merge_requests/1/discussions?per_page=%d&page=next>; rel="next"`, r.Host, reviewDiscussionPageSize))
		json.NewEncoder(w).Encode(discs)
	})
	mux.HandleFunc("/api/v4/projects/myorg%2Fmyrepo/merge_requests/1/approvals", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"approved": false, "approvals_required": 0, "approved_by": []any{}})
	})
	_, p := testServer(t, mux)
	repo := ports.SCMRepo{Provider: "gitlab", Host: "gitlab.com", Owner: "myorg", Name: "myrepo", Repo: "myorg/myrepo"}
	ref := ports.SCMPRRef{Repo: repo, Number: 1, URL: "https://gitlab.com/myorg/myrepo/-/merge_requests/1"}

	review, err := p.FetchReviewThreads(context.Background(), ref)
	if err != nil {
		t.Fatal(err)
	}
	// 10 pages × 100 = 1000 threads, and the cap was hit so Partial must be true.
	if len(review.Threads) != maxPaginationPages*reviewDiscussionPageSize {
		t.Errorf("Threads = %d, want %d (10-page cap × page size)", len(review.Threads), maxPaginationPages*reviewDiscussionPageSize)
	}
	if !review.Partial {
		t.Error("Partial = false, want true (pagination cap hit — response is truncated)")
	}
}

// ---------------------------------------------------------------------------
// requested_changes → ReviewChangesRequest override tests
// ---------------------------------------------------------------------------

// mrDetailFixtureWithStatus is like mrDetailFixture but allows overriding
// the detailed_merge_status.
func mrDetailFixtureWithStatus(iid int, baseSHA, detailedMergeStatus string) map[string]any {
	m := mrDetailFixture(iid, baseSHA)
	m["detailed_merge_status"] = detailedMergeStatus
	return m
}

// TestFetchPullRequests_RequestedChangesOverridesReviewDecision verifies
// that fetchSingleMR returns ReviewChangesRequest when the MR's
// detailed_merge_status is "requested_changes", even when approvals say the
// MR is fully approved.
func TestFetchPullRequests_RequestedChangesOverridesReviewDecision(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v4/projects/myorg%2Fmyrepo/merge_requests/1", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(mrDetailFixtureWithStatus(1, "base123", "requested_changes"))
	})
	registerMRSupportingEndpoints(mux)
	_, p := testServer(t, mux)
	repo := ports.SCMRepo{Provider: "gitlab", Host: "gitlab.com", Owner: "myorg", Name: "myrepo", Repo: "myorg/myrepo"}
	ref := ports.SCMPRRef{Repo: repo, Number: 1, URL: "https://gitlab.com/myorg/myrepo/-/merge_requests/1"}

	obs, err := p.FetchPullRequests(context.Background(), []ports.SCMPRRef{ref})
	if err != nil {
		t.Fatalf("FetchPullRequests: %v", err)
	}
	if len(obs) != 1 || !obs[0].Fetched {
		t.Fatalf("expected one fetched observation, got %+v", obs)
	}
	// The review decision must be overridden to changes_requested even though
	// the approvals endpoint returns approved=true (registerMRSupportingEndpoints
	// returns approved=true with approvals_required=1).
	if got, want := obs[0].Review.Decision, string(domain.ReviewChangesRequest); got != want {
		t.Errorf("Review.Decision = %q, want %q (requested_changes must override approvals)", got, want)
	}
	// The mergeability blocker must be changes_requested, not review_required.
	if len(obs[0].Mergeability.Blockers) == 0 || obs[0].Mergeability.Blockers[0] != "changes_requested" {
		t.Errorf("Mergeability.Blockers = %v, want [changes_requested]", obs[0].Mergeability.Blockers)
	}
}

// TestFetchReviewThreads_RequestedChangesOverridesWhenMRDetailCached verifies
// that FetchReviewThreads returns ReviewChangesRequest when the cached MR
// detail (populated by ListPRsByRepo or fetchSingleMR) has
// detailed_merge_status == "requested_changes", even when approvals say the
// MR is fully approved.
func TestFetchReviewThreads_RequestedChangesOverridesWhenMRDetailCached(t *testing.T) {
	mux := http.NewServeMux()
	// MR list endpoint — populates the MR-detail cache with requested_changes.
	mux.HandleFunc("/api/v4/projects/myorg%2Fmyrepo/merge_requests", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode([]map[string]any{mrDetailFixtureWithStatus(1, "base123", "requested_changes")})
	})
	mux.HandleFunc("/api/v4/projects/myorg%2Fmyrepo/merge_requests/1/discussions", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode([]any{})
	})
	mux.HandleFunc("/api/v4/projects/myorg%2Fmyrepo/merge_requests/1/approvals", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{
			"approved":           true,
			"approvals_required": 2,
			"approved_by": []map[string]any{
				{"user": map[string]any{"username": "reviewer1"}},
				{"user": map[string]any{"username": "reviewer2"}},
			},
		})
	})
	_, p := testServer(t, mux)
	repo := ports.SCMRepo{Provider: "gitlab", Host: "gitlab.com", Owner: "myorg", Name: "myrepo", Repo: "myorg/myrepo"}

	// Populate the MR-detail cache via the listing so FetchReviewThreads can
	// consult it.
	if _, err := p.ListPRsByRepo(context.Background(), repo, time.Time{}); err != nil {
		t.Fatalf("ListPRsByRepo: %v", err)
	}

	ref := ports.SCMPRRef{Repo: repo, Number: 1, URL: "https://gitlab.com/myorg/myrepo/-/merge_requests/1"}
	review, err := p.FetchReviewThreads(context.Background(), ref)
	if err != nil {
		t.Fatalf("FetchReviewThreads: %v", err)
	}
	if got, want := review.Decision, string(domain.ReviewChangesRequest); got != want {
		t.Errorf("Decision = %q, want %q (cached MR detail has requested_changes)", got, want)
	}
}

// TestFetchReviewThreads_FallsBackToApprovalsWhenMRDetailCacheCold verifies
// that when the MR-detail cache is cold (no prior listing or detail fetch),
// FetchReviewThreads does NOT override the review decision — it falls back to
// the approvals-based decision without crashing.
func TestFetchReviewThreads_FallsBackToApprovalsWhenMRDetailCacheCold(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v4/projects/myorg%2Fmyrepo/merge_requests/1/discussions", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode([]any{})
	})
	mux.HandleFunc("/api/v4/projects/myorg%2Fmyrepo/merge_requests/1/approvals", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{
			"approved":           true,
			"approvals_required": 2,
			"approved_by": []map[string]any{
				{"user": map[string]any{"username": "reviewer1"}},
				{"user": map[string]any{"username": "reviewer2"}},
			},
		})
	})
	_, p := testServer(t, mux)
	repo := ports.SCMRepo{Provider: "gitlab", Host: "gitlab.com", Owner: "myorg", Name: "myrepo", Repo: "myorg/myrepo"}
	ref := ports.SCMPRRef{Repo: repo, Number: 1, URL: "https://gitlab.com/myorg/myrepo/-/merge_requests/1"}

	// No prior ListPRsByRepo or FetchPullRequests — the MR-detail cache is cold.
	review, err := p.FetchReviewThreads(context.Background(), ref)
	if err != nil {
		t.Fatalf("FetchReviewThreads: %v", err)
	}
	// With a cold cache, the override is skipped and the approvals-based
	// decision stands: approved (true + approvals_required=2 + 2 approvers).
	if got, want := review.Decision, string(domain.ReviewApproved); got != want {
		t.Errorf("Decision = %q, want %q (cold cache must fall back to approvals)", got, want)
	}
}
