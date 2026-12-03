package gitlab

import (
	"context"
	"encoding/json"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/ports"
)

// TestFetchPullRequests_DiffStatsNotParsed verifies that the undocumented
// diff_stats object returned by the GitLab MR detail endpoint is NOT parsed
// into the observation's Additions/Deletions/ChangedFiles fields (review S2).
// GitLab does not document diff_stats as part of the MR detail response, so
// relying on it is fragile. The observation's diff-stat fields must be
// zero-valued unless sourced from a documented endpoint.
func TestFetchPullRequests_DiffStatsNotParsed(t *testing.T) {
	tests := []struct {
		name    string
		mrBody  map[string]any
		wantAdd int
		wantDel int
		wantChg int
	}{
		{
			name: "diff_stats absent",
			mrBody: map[string]any{
				"iid": 1, "title": "Fix bug", "state": "opened", "draft": false,
				"web_url":       "https://gitlab.com/myorg/myrepo/-/merge_requests/1",
				"source_branch": "fix-bug", "target_branch": "main", "sha": "abc123",
				"merge_status": "can_be_merged", "author": map[string]any{"username": "alice"},
			},
			wantAdd: 0, wantDel: 0, wantChg: 0,
		},
		{
			name: "diff_stats present but ignored",
			mrBody: map[string]any{
				"iid": 1, "title": "Fix bug", "state": "opened", "draft": false,
				"web_url":       "https://gitlab.com/myorg/myrepo/-/merge_requests/1",
				"source_branch": "fix-bug", "target_branch": "main", "sha": "abc123",
				"merge_status": "can_be_merged", "author": map[string]any{"username": "alice"},
				// GitLab may return this undocumented object; it must be
				// ignored (not parsed) so the observation does not depend on
				// undocumented fields.
				"diff_stats": map[string]any{
					"additions": 42,
					"deletions": 7,
					"changes":   3,
				},
			},
			wantAdd: 0, wantDel: 0, wantChg: 0,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mux := http.NewServeMux()
			mux.HandleFunc("/api/v4/projects/myorg%2Fmyrepo/merge_requests/1", func(w http.ResponseWriter, r *http.Request) {
				json.NewEncoder(w).Encode(tt.mrBody)
			})
			mux.HandleFunc("/api/v4/projects/myorg%2Fmyrepo/pipelines", func(w http.ResponseWriter, r *http.Request) {
				json.NewEncoder(w).Encode([]map[string]any{{"id": 100, "status": "success", "sha": "abc123"}})
			})
			mux.HandleFunc("/api/v4/projects/myorg%2Fmyrepo/pipelines/100/jobs", func(w http.ResponseWriter, r *http.Request) {
				json.NewEncoder(w).Encode([]map[string]any{{"id": 200, "name": "build", "status": "success", "web_url": "https://gitlab.com/jobs/200"}})
			})
			mux.HandleFunc("/api/v4/projects/myorg%2Fmyrepo/merge_requests/1/approvals", func(w http.ResponseWriter, r *http.Request) {
				json.NewEncoder(w).Encode(map[string]any{"approved": false, "approvals_required": 0, "approved_by": []any{}})
			})
			_, p := testServer(t, mux)
			repo := ports.SCMRepo{Provider: "gitlab", Host: "gitlab.com", Owner: "myorg", Name: "myrepo", Repo: "myorg/myrepo"}
			ref := ports.SCMPRRef{Repo: repo, Number: 1, URL: "https://gitlab.com/myorg/myrepo/-/merge_requests/1"}

			obs, err := p.FetchPullRequests(context.Background(), []ports.SCMPRRef{ref})
			if err != nil {
				t.Fatalf("FetchPullRequests: unexpected error: %v", err)
			}
			if len(obs) != 1 || !obs[0].Fetched {
				t.Fatalf("got %d observations, want 1 Fetched=true", len(obs))
			}
			pr := obs[0].PR
			if pr.Additions != tt.wantAdd {
				t.Errorf("PR.Additions = %d, want %d (diff_stats must not be parsed)", pr.Additions, tt.wantAdd)
			}
			if pr.Deletions != tt.wantDel {
				t.Errorf("PR.Deletions = %d, want %d (diff_stats must not be parsed)", pr.Deletions, tt.wantDel)
			}
			if pr.ChangedFiles != tt.wantChg {
				t.Errorf("PR.ChangedFiles = %d, want %d (diff_stats must not be parsed)", pr.ChangedFiles, tt.wantChg)
			}
		})
	}
}

// TestFetchPullRequests_ReusesMRDetailFromListCache verifies ticket 03's core
// behavior: after ListPRsByRepo fetches the MR list, FetchPullRequests for one
// of the listed MRs within the MR-detail TTL does NOT issue a redundant
// GET /merge_requests/:iid. The cached restMR from the listing is a valid
// substitute for the detail response (same shape for the fields Tallpine uses), and
// diff_refs.base_sha must be populated from the list payload.
func TestFetchPullRequests_ReusesMRDetailFromListCache(t *testing.T) {
	var mrDetailHits atomic.Int32
	mux := http.NewServeMux()
	// MR list endpoint returns the MR that will later be fetched by detail.
	mux.HandleFunc("/api/v4/projects/myorg%2Fmyrepo/merge_requests", func(w http.ResponseWriter, r *http.Request) {
		// state=all + pagination are fine; return one MR.
		json.NewEncoder(w).Encode([]map[string]any{mrDetailFixture(1, "base123")})
	})
	// MR detail endpoint — this is what ticket 03 must SKIP. If it is hit,
	// the test fails.
	mux.HandleFunc("/api/v4/projects/myorg%2Fmyrepo/merge_requests/1", func(w http.ResponseWriter, r *http.Request) {
		mrDetailHits.Add(1)
		json.NewEncoder(w).Encode(mrDetailFixture(1, "base123"))
	})
	registerMRSupportingEndpoints(mux)
	_, p := testServer(t, mux)
	repo := ports.SCMRepo{Provider: "gitlab", Host: "gitlab.com", Owner: "myorg", Name: "myrepo", Repo: "myorg/myrepo"}

	// Populate the MR-detail cache via the listing.
	if _, err := p.ListPRsByRepo(context.Background(), repo, time.Time{}); err != nil {
		t.Fatalf("ListPRsByRepo: %v", err)
	}

	ref := ports.SCMPRRef{Repo: repo, Number: 1, URL: "https://gitlab.com/myorg/myrepo/-/merge_requests/1"}
	obs, err := p.FetchPullRequests(context.Background(), []ports.SCMPRRef{ref})
	if err != nil {
		t.Fatalf("FetchPullRequests: %v", err)
	}
	if len(obs) != 1 || !obs[0].Fetched {
		t.Fatalf("expected one fetched observation, got %+v", obs)
	}
	// The MR detail endpoint must NOT have been hit — the list-cached restMR
	// is reused.
	if got := mrDetailHits.Load(); got != 0 {
		t.Errorf("MR detail endpoint hits = %d, want 0 (cached restMR from listing must be reused)", got)
	}
	// Base SHA must be populated from the list-cached restMR (acceptance
	// criterion: diff_refs.base_sha correctly populated when served from the
	// list cache).
	if got, want := obs[0].PR.BaseSHA, "base123"; got != want {
		t.Errorf("PR.BaseSHA = %q, want %q (served from list cache)", got, want)
	}
	// Sanity: the other observation fields are correct (the cached restMR is
	// a valid substitute for the detail response).
	if got, want := obs[0].PR.Number, 1; got != want {
		t.Errorf("PR.Number = %d, want %d", got, want)
	}
	if got, want := obs[0].PR.HeadSHA, "abc123"; got != want {
		t.Errorf("PR.HeadSHA = %q, want %q", got, want)
	}
}

// TestFetchPullRequests_ColdCache_FetchesMRDetailViaHTTP verifies the
// fallback path: with no prior listing (cold MR-detail cache), FetchPullRequests
// fetches the MR detail endpoint via HTTP and returns the correct result.
func TestFetchPullRequests_ColdCache_FetchesMRDetailViaHTTP(t *testing.T) {
	var mrDetailHits atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v4/projects/myorg%2Fmyrepo/merge_requests/1", func(w http.ResponseWriter, r *http.Request) {
		mrDetailHits.Add(1)
		json.NewEncoder(w).Encode(mrDetailFixture(1, "base123"))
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
	// Cold cache → the MR detail endpoint MUST be hit exactly once.
	if got := mrDetailHits.Load(); got != 1 {
		t.Errorf("MR detail endpoint hits = %d, want 1 (cold cache must fall back to HTTP)", got)
	}
	if got, want := obs[0].PR.BaseSHA, "base123"; got != want {
		t.Errorf("PR.BaseSHA = %q, want %q", got, want)
	}
	if got, want := obs[0].PR.Number, 1; got != want {
		t.Errorf("PR.Number = %d, want %d", got, want)
	}
}

// TestFetchPullRequests_MRDetailCacheTTLExpiry verifies that after the
// MR-detail TTL elapses, a FetchPullRequests call falls back to the HTTP
// fetch even though ListPRsByRepo populated the cache earlier. This guards the
// staleness bound (~60s, one poll interval) and the miss → HTTP fallback path.
func TestFetchPullRequests_MRDetailCacheTTLExpiry(t *testing.T) {
	var mrDetailHits atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v4/projects/myorg%2Fmyrepo/merge_requests", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode([]map[string]any{mrDetailFixture(1, "base123")})
	})
	mux.HandleFunc("/api/v4/projects/myorg%2Fmyrepo/merge_requests/1", func(w http.ResponseWriter, r *http.Request) {
		mrDetailHits.Add(1)
		json.NewEncoder(w).Encode(mrDetailFixture(1, "base123"))
	})
	registerMRSupportingEndpoints(mux)
	_, p := testServer(t, mux)
	repo := ports.SCMRepo{Provider: "gitlab", Host: "gitlab.com", Owner: "myorg", Name: "myrepo", Repo: "myorg/myrepo"}

	// Inject a controllable clock so TTL expiry is fast and deterministic
	// (no real sleeping). syntheticClock is defined in cache_test.go.
	clock := &syntheticClock{t: time.Now()}
	p.cache.now = clock.now

	// Populate the MR-detail cache via the listing.
	if _, err := p.ListPRsByRepo(context.Background(), repo, time.Time{}); err != nil {
		t.Fatalf("ListPRsByRepo: %v", err)
	}

	// Advance past the MR-detail TTL (60s). The cached entry must now be
	// treated as a miss.
	clock.advance(mrDetailCacheTTL + time.Second)

	ref := ports.SCMPRRef{Repo: repo, Number: 1, URL: "https://gitlab.com/myorg/myrepo/-/merge_requests/1"}
	obs, err := p.FetchPullRequests(context.Background(), []ports.SCMPRRef{ref})
	if err != nil {
		t.Fatalf("FetchPullRequests: %v", err)
	}
	if len(obs) != 1 || !obs[0].Fetched {
		t.Fatalf("expected one fetched observation, got %+v", obs)
	}
	// After TTL expiry, the MR detail endpoint MUST be hit (cache expired,
	// fell back to HTTP).
	if got := mrDetailHits.Load(); got != 1 {
		t.Errorf("MR detail endpoint hits = %d, want 1 (cache expired, must fall back to HTTP)", got)
	}
	if got, want := obs[0].PR.BaseSHA, "base123"; got != want {
		t.Errorf("PR.BaseSHA = %q, want %q (served from HTTP after expiry)", got, want)
	}
}

// TestFetchPullRequests_ListCacheMissingDiffRefs_FetchesDetail is the regression
// test for finding #2: when the MR list payload omits diff_refs (GitLab's
// project MR listing does not guarantee it), fetchSingleMR must NOT reuse the
// cached restMR. Instead it falls through to the HTTP GET /merge_requests/:iid
// detail request, and BaseSHA is populated from the detail response.
func TestFetchPullRequests_ListCacheMissingDiffRefs_FetchesDetail(t *testing.T) {
	var mrDetailHits atomic.Int32
	mux := http.NewServeMux()
	// MR list endpoint returns one MR WITHOUT diff_refs — simulates a GitLab
	// instance or API version that omits diff_refs from the listing.
	mux.HandleFunc("/api/v4/projects/myorg%2Fmyrepo/merge_requests", func(w http.ResponseWriter, r *http.Request) {
		listMR := mrDetailFixture(1, "") // base_sha is irrelevant; we delete diff_refs below
		delete(listMR, "diff_refs")
		json.NewEncoder(w).Encode([]map[string]any{listMR})
	})
	// MR detail endpoint — returns the MR WITH diff_refs. This MUST be hit
	// because the list-cached entry lacks diff_refs.base_sha.
	mux.HandleFunc("/api/v4/projects/myorg%2Fmyrepo/merge_requests/1", func(w http.ResponseWriter, r *http.Request) {
		mrDetailHits.Add(1)
		json.NewEncoder(w).Encode(mrDetailFixture(1, "base123"))
	})
	registerMRSupportingEndpoints(mux)
	_, p := testServer(t, mux)
	repo := ports.SCMRepo{Provider: "gitlab", Host: "gitlab.com", Owner: "myorg", Name: "myrepo", Repo: "myorg/myrepo"}

	// Populate the MR-detail cache via the listing (entry has no diff_refs).
	if _, err := p.ListPRsByRepo(context.Background(), repo, time.Time{}); err != nil {
		t.Fatalf("ListPRsByRepo: %v", err)
	}

	ref := ports.SCMPRRef{Repo: repo, Number: 1, URL: "https://gitlab.com/myorg/myrepo/-/merge_requests/1"}
	obs, err := p.FetchPullRequests(context.Background(), []ports.SCMPRRef{ref})
	if err != nil {
		t.Fatalf("FetchPullRequests: %v", err)
	}
	if len(obs) != 1 || !obs[0].Fetched {
		t.Fatalf("expected one fetched observation, got %+v", obs)
	}
	// The MR detail endpoint MUST have been hit — the list-cached entry lacks
	// diff_refs.base_sha, so the cache must not be reused.
	if got := mrDetailHits.Load(); got != 1 {
		t.Errorf("MR detail endpoint hits = %d, want 1 (cached entry lacks diff_refs.base_sha, must fall back to HTTP)", got)
	}
	// BaseSHA must be populated from the detail response, not empty.
	if got, want := obs[0].PR.BaseSHA, "base123"; got != want {
		t.Errorf("PR.BaseSHA = %q, want %q (populated from detail HTTP response)", got, want)
	}
}

// TestFetchPullRequests_ListCacheWithDiffRefs_SkipsDetail verifies the happy
// path of finding #2's guard: when the list-cached restMR has a non-empty
// diff_refs.base_sha, fetchSingleMR reuses the cache and does NOT issue the
// detail HTTP request. BaseSHA comes from the cached entry.
func TestFetchPullRequests_ListCacheWithDiffRefs_SkipsDetail(t *testing.T) {
	var mrDetailHits atomic.Int32
	mux := http.NewServeMux()
	// MR list endpoint returns one MR WITH diff_refs (the common case).
	mux.HandleFunc("/api/v4/projects/myorg%2Fmyrepo/merge_requests", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode([]map[string]any{mrDetailFixture(1, "base123")})
	})
	// MR detail endpoint — if hit, the test fails (cache should be reused).
	mux.HandleFunc("/api/v4/projects/myorg%2Fmyrepo/merge_requests/1", func(w http.ResponseWriter, r *http.Request) {
		mrDetailHits.Add(1)
		json.NewEncoder(w).Encode(mrDetailFixture(1, "base123"))
	})
	registerMRSupportingEndpoints(mux)
	_, p := testServer(t, mux)
	repo := ports.SCMRepo{Provider: "gitlab", Host: "gitlab.com", Owner: "myorg", Name: "myrepo", Repo: "myorg/myrepo"}

	// Populate the MR-detail cache via the listing (entry has diff_refs).
	if _, err := p.ListPRsByRepo(context.Background(), repo, time.Time{}); err != nil {
		t.Fatalf("ListPRsByRepo: %v", err)
	}

	ref := ports.SCMPRRef{Repo: repo, Number: 1, URL: "https://gitlab.com/myorg/myrepo/-/merge_requests/1"}
	obs, err := p.FetchPullRequests(context.Background(), []ports.SCMPRRef{ref})
	if err != nil {
		t.Fatalf("FetchPullRequests: %v", err)
	}
	if len(obs) != 1 || !obs[0].Fetched {
		t.Fatalf("expected one fetched observation, got %+v", obs)
	}
	// The MR detail endpoint must NOT have been hit — the cached entry has
	// a non-empty diff_refs.base_sha.
	if got := mrDetailHits.Load(); got != 0 {
		t.Errorf("MR detail endpoint hits = %d, want 0 (cached entry has diff_refs.base_sha, cache must be reused)", got)
	}
	// BaseSHA comes from the list-cached restMR.
	if got, want := obs[0].PR.BaseSHA, "base123"; got != want {
		t.Errorf("PR.BaseSHA = %q, want %q (served from list cache)", got, want)
	}
}

// TestRestMR_DiffRefsBaseSHA_FromListResponse verifies the restMR struct tag
// correctly parses diff_refs.base_sha from a GitLab MR list payload. The list
// and detail MR responses share the same shape for diff_refs, so this also
// covers the list path that the MR-detail cache (ticket 03) will rely on.
//
// This test is the regression guard for the dead-code dotted tag
// json:"diff_refs.base_sha" (Go does not do dotted JSON tag nesting).
func TestRestMR_DiffRefsBaseSHA_FromListResponse(t *testing.T) {
	payload := `[
	  {
	    "iid": 1,
	    "sha": "abc123",
	    "diff_refs": {
	      "base_sha": "base456",
	      "head_sha": "abc123",
	      "start_sha": "parent789"
	    }
	  }
	]`
	var mrs []restMR
	if err := json.Unmarshal([]byte(payload), &mrs); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(mrs) != 1 {
		t.Fatalf("got %d MRs, want 1", len(mrs))
	}
	mr := mrs[0]
	if mr.DiffRefs.BaseSHA != "base456" {
		t.Errorf("DiffRefs.BaseSHA = %q, want %q", mr.DiffRefs.BaseSHA, "base456")
	}
	if mr.DiffRefs.HeadSHA != "abc123" {
		t.Errorf("DiffRefs.HeadSHA = %q, want %q", mr.DiffRefs.HeadSHA, "abc123")
	}
	if mr.DiffRefs.StartSHA != "parent789" {
		t.Errorf("DiffRefs.StartSHA = %q, want %q", mr.DiffRefs.StartSHA, "parent789")
	}
}
