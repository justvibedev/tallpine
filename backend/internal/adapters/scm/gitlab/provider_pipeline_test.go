package gitlab

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"tallpine.eu/tallpine/backend/internal/ports"
)

func TestFetchPullRequests_FailingCI(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v4/projects/myorg%2Fmyrepo/merge_requests/1", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{
			"iid": 1, "title": "Fix bug", "state": "opened", "draft": false,
			"web_url":       "https://gitlab.com/myorg/myrepo/-/merge_requests/1",
			"source_branch": "fix-bug", "target_branch": "main", "sha": "abc123",
			"merge_status": "can_be_merged", "author": map[string]any{"username": "alice"},
		})
	})
	mux.HandleFunc("/api/v4/projects/myorg%2Fmyrepo/pipelines", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode([]map[string]any{
			{"id": 100, "status": "failed", "sha": "abc123"},
		})
	})
	mux.HandleFunc("/api/v4/projects/myorg%2Fmyrepo/pipelines/100/jobs", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode([]map[string]any{
			{"id": 200, "name": "build", "status": "success", "web_url": "https://gitlab.com/jobs/200"},
			{"id": 201, "name": "test", "status": "failed", "web_url": "https://gitlab.com/jobs/201"},
		})
	})
	mux.HandleFunc("/api/v4/projects/myorg%2Fmyrepo/merge_requests/1/approvals", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"approved": false, "approvals_required": 0, "approved_by": []any{}})
	})
	_, p := testServer(t, mux)
	repo := ports.SCMRepo{Provider: "gitlab", Host: "gitlab.com", Owner: "myorg", Name: "myrepo", Repo: "myorg/myrepo"}
	ref := ports.SCMPRRef{Repo: repo, Number: 1, URL: "https://gitlab.com/myorg/myrepo/-/merge_requests/1"}

	obs, err := p.FetchPullRequests(context.Background(), []ports.SCMPRRef{ref})
	if err != nil {
		t.Fatal(err)
	}
	o := obs[0]
	if o.CI.Summary != "failing" {
		t.Errorf("CI.Summary = %q, want %q", o.CI.Summary, "failing")
	}
	if len(o.CI.FailedChecks) != 1 {
		t.Errorf("FailedChecks = %d, want 1", len(o.CI.FailedChecks))
	}
	if o.CI.FailedChecks[0].Name != "test" {
		t.Errorf("FailedChecks[0].Name = %q, want %q", o.CI.FailedChecks[0].Name, "test")
	}
}

func TestFetchFailedCheckLogTail(t *testing.T) {
	lines := make([]string, 50)
	for i := range lines {
		lines[i] = fmt.Sprintf("line %d", i+1)
	}
	logContent := strings.Join(lines, "\n")

	mux := http.NewServeMux()
	mux.HandleFunc("/api/v4/projects/myorg%2Fmyrepo/jobs/201/trace", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, logContent)
	})
	_, p := testServer(t, mux)
	repo := ports.SCMRepo{Provider: "gitlab", Owner: "myorg", Name: "myrepo", Repo: "myorg/myrepo"}
	check := ports.SCMCheckObservation{ProviderID: "201"}

	tail, err := p.FetchFailedCheckLogTail(context.Background(), repo, check)
	if err != nil {
		t.Fatal(err)
	}
	tailLines := strings.Split(tail, "\n")
	if len(tailLines) != ciFailureLogTailLines {
		t.Errorf("got %d lines, want %d", len(tailLines), ciFailureLogTailLines)
	}
	if tailLines[0] != "line 31" {
		t.Errorf("first tail line = %q, want %q", tailLines[0], "line 31")
	}
}

func TestCommitChecksGuard(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v4/projects/myorg%2Fmyrepo/pipelines", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode([]map[string]any{
			{"id": 100, "status": "success", "sha": "abc123"},
		})
	})
	_, p := testServer(t, mux)
	repo := ports.SCMRepo{Provider: "gitlab", Owner: "myorg", Name: "myrepo", Repo: "myorg/myrepo"}

	res1, err := p.CommitChecksGuard(context.Background(), repo, "abc123", "")
	if err != nil {
		t.Fatal(err)
	}
	if res1.ETag == "" {
		t.Error("expected non-empty ETag")
	}
	if res1.NotModified {
		t.Error("expected not NotModified on first call")
	}

	res2, err := p.CommitChecksGuard(context.Background(), repo, "abc123", res1.ETag)
	if err != nil {
		t.Fatal(err)
	}
	if !res2.NotModified {
		t.Error("expected NotModified on second call with same data")
	}
}

// TestCommitChecksGuard_ThenFetchPullRequests_Pipelines304Reused asserts that
// CommitChecksGuard and fetchCI produce the same pipelines-endpoint cache key
// (same query parameters), so the second call is served as a 304 by the
// doGET ETag cache rather than a fresh 200. This is ticket 06's core
// acceptance criterion: aligning per_page=1 across both call sites lets the
// existing ETag cache do its job across the guard and the full fetch.
//
// The test counts 200 responses (full body transfers) on the pipelines
// endpoint. With the guard running first, it populates the ETag cache; when
// fetchCI runs second with the same query, it sends If-None-Match and receives
// a 304 — so the pipelines handler sees exactly one 200.
func TestCommitChecksGuard_ThenFetchPullRequests_Pipelines304Reused(t *testing.T) {
	var pipelines200 atomic.Int32
	var pipelinesTotal atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v4/projects/myorg%2Fmyrepo/pipelines", func(w http.ResponseWriter, r *http.Request) {
		pipelinesTotal.Add(1)
		// Behave like a real ETag-aware GitLab server: if the client sends
		// If-None-Match matching our stable ETag, return 304 (no body). This is
		// what lets the doGET ETag cache downgrade the second call.
		if inm := r.Header.Get("If-None-Match"); inm == `"pipelines-v1"` {
			w.Header().Set("ETag", `"pipelines-v1"`)
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", `"pipelines-v1"`)
		json.NewEncoder(w).Encode([]map[string]any{
			{"id": 100, "status": "success", "sha": "abc123"},
		})
		pipelines200.Add(1)
	})
	mux.HandleFunc("/api/v4/projects/myorg%2Fmyrepo/merge_requests/1", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{
			"iid": 1, "title": "Fix bug", "state": "opened", "draft": false,
			"web_url":       "https://gitlab.com/myorg/myrepo/-/merge_requests/1",
			"source_branch": "fix-bug", "target_branch": "main", "sha": "abc123",
			"merge_status": "can_be_merged", "author": map[string]any{"username": "alice"},
		})
	})
	mux.HandleFunc("/api/v4/projects/myorg%2Fmyrepo/pipelines/100/jobs", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode([]map[string]any{
			{"id": 200, "name": "build", "status": "success", "web_url": "https://gitlab.com/jobs/200"},
		})
	})
	mux.HandleFunc("/api/v4/projects/myorg%2Fmyrepo/merge_requests/1/approvals", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"approved": false, "approvals_required": 0, "approved_by": []any{}})
	})
	_, p := testServer(t, mux)
	repo := ports.SCMRepo{Provider: "gitlab", Host: "gitlab.com", Owner: "myorg", Name: "myrepo", Repo: "myorg/myrepo"}

	// 1. Guard runs first (the cheap pre-check). This populates the doGET ETag
	//    cache for the pipelines endpoint with per_page=1.
	if _, err := p.CommitChecksGuard(context.Background(), repo, "abc123", ""); err != nil {
		t.Fatalf("CommitChecksGuard: %v", err)
	}

	// 2. fetchCI (via FetchPullRequests) runs second with the same query
	//    parameters. The doGET ETag cache sends If-None-Match and receives a
	//    304, so the pipelines handler is NOT hit with a fresh 200.
	ref := ports.SCMPRRef{Repo: repo, Number: 1, URL: "https://gitlab.com/myorg/myrepo/-/merge_requests/1"}
	obs, err := p.FetchPullRequests(context.Background(), []ports.SCMPRRef{ref})
	if err != nil {
		t.Fatalf("FetchPullRequests: %v", err)
	}
	if len(obs) != 1 || !obs[0].Fetched {
		t.Fatalf("expected 1 fetched observation, got %+v", obs)
	}
	if obs[0].CI.Summary != "passing" {
		t.Errorf("CI.Summary = %q, want %q", obs[0].CI.Summary, "passing")
	}

	// The pipelines endpoint must have been hit exactly once with a 200
	// (the guard's fetch). The second call (fetchCI) must be served as a 304
	// by the ETag cache, so the handler never emits a second 200 body.
	if got := pipelines200.Load(); got != 1 {
		t.Errorf("pipelines 200 count = %d, want 1 (second call should be a 304 served by ETag cache)", got)
	}
	if got := pipelinesTotal.Load(); got != 2 {
		t.Errorf("pipelines total requests = %d, want 2 (one 200 + one 304)", got)
	}
}

func TestPipelineStatusToCI(t *testing.T) {
	tests := []struct {
		status string
		want   string
	}{
		{"success", "passing"},
		{"failed", "failing"},
		{"canceled", "failing"},
		{"running", "pending"},
		{"pending", "pending"},
		{"created", "pending"},
		{"skipped", "unknown"},
		{"manual", "unknown"},
		{"", "unknown"},
	}
	for _, tt := range tests {
		t.Run(tt.status, func(t *testing.T) {
			got := pipelineStatusToCI(tt.status)
			if string(got) != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}

// TestFetchPullRequests_SelfManagedRESTBase verifies that a self-managed GitLab
// host derives its REST base as https://<host>/api/v4 rather than hitting
// gitlab.com
func TestFetchPullRequests_SelfManagedRESTBase(t *testing.T) {
	var seenHost string
	var seenPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenHost = r.Host
		seenPath = r.URL.Path
		switch {
		case strings.HasSuffix(r.URL.Path, "/merge_requests/1"):
			json.NewEncoder(w).Encode(map[string]any{
				"iid": 1, "title": "Fix bug", "state": "opened", "draft": false,
				"web_url":       "https://gitlab.mycompany.com/eng/team/-/merge_requests/1",
				"source_branch": "fix-bug", "target_branch": "main", "sha": "abc123",
				"merge_status": "mergeable", "detailed_merge_status": "mergeable",
				"author": map[string]any{"username": "alice"},
			})
		case strings.HasSuffix(r.URL.Path, "/pipelines"):
			json.NewEncoder(w).Encode([]map[string]any{})
		case strings.HasSuffix(r.URL.Path, "/approvals"):
			json.NewEncoder(w).Encode(map[string]any{"approved": false, "approvals_required": 0, "approved_by": []any{}})
		default:
			json.NewEncoder(w).Encode([]any{})
		}
	}))
	t.Cleanup(srv.Close)

	// Build a provider with no default client (so clientForHost always builds
	// per-host clients) and a hostClientCfg whose HTTPClient is a test-server
	// redirecting transport so the derived https://<host>/api/v4 URL is
	// rewritten to the test server. This proves the REST base is derived from
	// the host, not hardcoded to gitlab.com.
	p, err := NewProvider(ProviderOptions{
		Token:              StaticTokenSource("test-token"),
		SkipTokenPreflight: true,
		AllowedHosts:       []string{"gitlab.mycompany.com"},
	})
	if err != nil {
		t.Fatal(err)
	}
	p.hostClientCfg = ClientOptions{
		Token: StaticTokenSource("test-token"),
		HTTPClient: &http.Client{
			Transport: &rewriteTransport{target: srv.URL},
		},
	}
	// Default client also points at the test server for the empty-host fallback.
	p.client = NewClient(ClientOptions{
		Token:      StaticTokenSource("test-token"),
		RESTBase:   srv.URL + "/api/v4",
		HTTPClient: &http.Client{Transport: &rewriteTransport{target: srv.URL}},
	})

	repo := ports.SCMRepo{Provider: "gitlab", Host: "gitlab.mycompany.com", Owner: "eng/team", Name: "widget", Repo: "eng/team/widget"}
	ref := ports.SCMPRRef{Repo: repo, Number: 1, URL: "https://gitlab.mycompany.com/eng/team/-/merge_requests/1"}

	if _, err := p.FetchPullRequests(context.Background(), []ports.SCMPRRef{ref}); err != nil {
		t.Fatalf("FetchPullRequests: %v", err)
	}
	if seenHost == "" {
		t.Fatal("no request was made to the self-managed host")
	}
	// The request must have gone to the test server (derived REST base),
	// NOT to gitlab.com. If it had used the hardcoded default, seenHost would
	// be "gitlab.com" and the request would have failed with a DNS error.
	if seenHost == "gitlab.com" {
		t.Errorf("request went to gitlab.com (host=%q), want self-managed test server — REST base not derived from host", seenHost)
	}
	if !strings.Contains(seenPath, "/projects/") {
		t.Errorf("unexpected path: %q", seenPath)
	}
}

// TestFetchPullRequests_PipelineJobsPagination verifies that when a pipeline
// has more than one page of jobs, all pages are fetched by following the
// Link: <...>; rel="next" header
func TestFetchPullRequests_PipelineJobsPagination(t *testing.T) {
	page := 1
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v4/projects/myorg%2Fmyrepo/merge_requests/1", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{
			"iid": 1, "title": "Fix bug", "state": "opened", "draft": false,
			"web_url":       "https://gitlab.com/myorg/myrepo/-/merge_requests/1",
			"source_branch": "fix-bug", "target_branch": "main", "sha": "abc123",
			"merge_status": "mergeable", "detailed_merge_status": "mergeable",
			"author": map[string]any{"username": "alice"},
		})
	})
	mux.HandleFunc("/api/v4/projects/myorg%2Fmyrepo/pipelines", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode([]map[string]any{{"id": 100, "status": "failed", "sha": "abc123"}})
	})
	mux.HandleFunc("/api/v4/projects/myorg%2Fmyrepo/pipelines/100/jobs", func(w http.ResponseWriter, r *http.Request) {
		if page == 1 {
			// Page 1: full page of pipelineJobsPageSize jobs + a Link header
			// pointing to page 2.
			jobs := make([]map[string]any, pipelineJobsPageSize)
			for i := range jobs {
				jobs[i] = map[string]any{
					"id": 200 + i, "name": fmt.Sprintf("job-%d", i), "status": "success",
					"web_url": fmt.Sprintf("https://gitlab.com/jobs/%d", 200+i),
				}
			}
			w.Header().Set("Link", fmt.Sprintf(`<http://%s/api/v4/projects/myorg%%2Fmyrepo/pipelines/100/jobs?per_page=%d&page=2>; rel="next"`, r.Host, pipelineJobsPageSize))
			json.NewEncoder(w).Encode(jobs)
			page = 2
			return
		}
		// Page 2: 50 more jobs (no next link → stop).
		jobs := make([]map[string]any, 50)
		for i := range jobs {
			jobs[i] = map[string]any{
				"id": 300 + i, "name": fmt.Sprintf("job-extra-%d", i), "status": "failed",
				"web_url": fmt.Sprintf("https://gitlab.com/jobs/%d", 300+i),
			}
		}
		json.NewEncoder(w).Encode(jobs)
	})
	mux.HandleFunc("/api/v4/projects/myorg%2Fmyrepo/merge_requests/1/approvals", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"approved": false, "approvals_required": 0, "approved_by": []any{}})
	})
	_, p := testServer(t, mux)
	repo := ports.SCMRepo{Provider: "gitlab", Host: "gitlab.com", Owner: "myorg", Name: "myrepo", Repo: "myorg/myrepo"}
	ref := ports.SCMPRRef{Repo: repo, Number: 1, URL: "https://gitlab.com/myorg/myrepo/-/merge_requests/1"}

	obs, err := p.FetchPullRequests(context.Background(), []ports.SCMPRRef{ref})
	if err != nil {
		t.Fatal(err)
	}
	totalWant := pipelineJobsPageSize + 50
	if len(obs[0].CI.Checks) != totalWant {
		t.Errorf("CI.Checks = %d, want %d (pagination must follow Link rel=next)", len(obs[0].CI.Checks), totalWant)
	}
	if len(obs[0].CI.FailedChecks) != 50 {
		t.Errorf("CI.FailedChecks = %d, want 50 (all from page 2)", len(obs[0].CI.FailedChecks))
	}
}

// TestFetchPullRequests_TransientFailureReturnsError verifies that a transient
// failure on the MR detail endpoint is propagated as an error rather than being
// swallowed into a Fetched=false placeholder observation. The observer must
// reject failed observations to preserve last durable state
func TestFetchPullRequests_TransientFailureReturnsError(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v4/projects/myorg%2Fmyrepo/merge_requests/1", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		fmt.Fprint(w, `{"message":"500 Internal Server Error"}`)
	})
	_, p := testServer(t, mux)
	repo := ports.SCMRepo{Provider: "gitlab", Host: "gitlab.com", Owner: "myorg", Name: "myrepo", Repo: "myorg/myrepo"}
	ref := ports.SCMPRRef{Repo: repo, Number: 1, URL: "https://gitlab.com/myorg/myrepo/-/merge_requests/1"}

	obs, err := p.FetchPullRequests(context.Background(), []ports.SCMPRRef{ref})
	if err == nil {
		t.Fatal("FetchPullRequests: error = nil, want non-nil error for transient MR detail failure")
	}
	if len(obs) != 1 {
		t.Fatalf("got %d observations, want 1", len(obs))
	}
	if obs[0].Fetched {
		t.Error("expected Fetched=false on failed observation so observer can reject it")
	}
}

// TestFetchPullRequests_PipelineFailureReturnsError verifies that a transient
// failure on the pipelines endpoint is propagated as an error rather than
// silently degrading CI to "unknown" while Fetched stays true
func TestFetchPullRequests_PipelineFailureReturnsError(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v4/projects/myorg%2Fmyrepo/merge_requests/1", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{
			"iid": 1, "title": "Fix bug", "state": "opened", "draft": false,
			"web_url":       "https://gitlab.com/myorg/myrepo/-/merge_requests/1",
			"source_branch": "fix-bug", "target_branch": "main", "sha": "abc123",
			"merge_status": "can_be_merged", "author": map[string]any{"username": "alice"},
		})
	})
	mux.HandleFunc("/api/v4/projects/myorg%2Fmyrepo/pipelines", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		fmt.Fprint(w, `{"message":"502 Bad Gateway"}`)
	})
	mux.HandleFunc("/api/v4/projects/myorg%2Fmyrepo/merge_requests/1/approvals", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"approved": false, "approvals_required": 0, "approved_by": []any{}})
	})
	_, p := testServer(t, mux)
	repo := ports.SCMRepo{Provider: "gitlab", Host: "gitlab.com", Owner: "myorg", Name: "myrepo", Repo: "myorg/myrepo"}
	ref := ports.SCMPRRef{Repo: repo, Number: 1, URL: "https://gitlab.com/myorg/myrepo/-/merge_requests/1"}

	if _, err := p.FetchPullRequests(context.Background(), []ports.SCMPRRef{ref}); err == nil {
		t.Fatal("FetchPullRequests: error = nil, want non-nil error for transient pipeline failure")
	}
}

// TestFetchPullRequests_ApprovalFailureReturnsError verifies that a transient
// failure on the approvals endpoint is propagated as an error rather than
// silently degrading review to "none" while Fetched stays true
func TestFetchPullRequests_ApprovalFailureReturnsError(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v4/projects/myorg%2Fmyrepo/merge_requests/1", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{
			"iid": 1, "title": "Fix bug", "state": "opened", "draft": false,
			"web_url":       "https://gitlab.com/myorg/myrepo/-/merge_requests/1",
			"source_branch": "fix-bug", "target_branch": "main", "sha": "abc123",
			"merge_status": "can_be_merged", "author": map[string]any{"username": "alice"},
		})
	})
	mux.HandleFunc("/api/v4/projects/myorg%2Fmyrepo/pipelines", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode([]map[string]any{{"id": 100, "status": "success", "sha": "abc123"}})
	})
	mux.HandleFunc("/api/v4/projects/myorg%2Fmyrepo/pipelines/100/jobs", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode([]map[string]any{{"id": 200, "name": "build", "status": "success", "web_url": "https://gitlab.com/jobs/200"}})
	})
	mux.HandleFunc("/api/v4/projects/myorg%2Fmyrepo/merge_requests/1/approvals", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
		fmt.Fprint(w, `{"message":"503 Service Unavailable"}`)
	})
	_, p := testServer(t, mux)
	repo := ports.SCMRepo{Provider: "gitlab", Host: "gitlab.com", Owner: "myorg", Name: "myrepo", Repo: "myorg/myrepo"}
	ref := ports.SCMPRRef{Repo: repo, Number: 1, URL: "https://gitlab.com/myorg/myrepo/-/merge_requests/1"}

	if _, err := p.FetchPullRequests(context.Background(), []ports.SCMPRRef{ref}); err == nil {
		t.Fatal("FetchPullRequests: error = nil, want non-nil error for transient approvals failure")
	}
}

// TestFetchPullRequests_PipelineJobsTruncated_Partial verifies that when the
// pipeline-jobs pagination hits the 10-page cap (more than 1,000 jobs), the
// observation's CI.Partial flag is set to true so the observer does not
// authoritatively persist a capped snapshot as Fetched=true complete (review
// Item 13). The truncation flag comes from doGETPaginated's boolean return
// value — a separate code path from the rolling-tail byte bound (ticket 12).
// Durable checks must NOT be overwritten by the capped snapshot; that
// preservation is the observer's responsibility, gated by CI.Partial.
func TestFetchPullRequests_PipelineJobsTruncated_Partial(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v4/projects/myorg%2Fmyrepo/merge_requests/1", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{
			"iid": 1, "title": "Fix bug", "state": "opened", "draft": false,
			"web_url":       "https://gitlab.com/myorg/myrepo/-/merge_requests/1",
			"source_branch": "fix-bug", "target_branch": "main", "sha": "abc123",
			"merge_status": "mergeable", "detailed_merge_status": "mergeable",
			"author": map[string]any{"username": "alice"},
		})
	})
	mux.HandleFunc("/api/v4/projects/myorg%2Fmyrepo/pipelines", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode([]map[string]any{{"id": 100, "status": "success", "sha": "abc123"}})
	})
	mux.HandleFunc("/api/v4/projects/myorg%2Fmyrepo/pipelines/100/jobs", func(w http.ResponseWriter, r *http.Request) {
		// Always return a full page and always include a next link,
		// simulating a repo with more than 10 pages of pipeline jobs
		// (1,000+ jobs). The doGETPaginated loop hits the maxPaginationPages
		// cap and returns truncated=true.
		jobs := make([]map[string]any, pipelineJobsPageSize)
		for i := range jobs {
			jobs[i] = map[string]any{
				"id": 200 + i, "name": fmt.Sprintf("job-%s-%d", r.URL.Query().Get("page"), i),
				"status": "success", "web_url": fmt.Sprintf("https://gitlab.com/jobs/%d", 200+i),
			}
		}
		w.Header().Set("Link", fmt.Sprintf(`<http://%s/api/v4/projects/myorg%%2Fmyrepo/pipelines/100/jobs?per_page=%d&page=next>; rel="next"`, r.Host, pipelineJobsPageSize))
		json.NewEncoder(w).Encode(jobs)
	})
	mux.HandleFunc("/api/v4/projects/myorg%2Fmyrepo/merge_requests/1/approvals", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"approved": false, "approvals_required": 0, "approved_by": []any{}})
	})
	_, p := testServer(t, mux)
	repo := ports.SCMRepo{Provider: "gitlab", Host: "gitlab.com", Owner: "myorg", Name: "myrepo", Repo: "myorg/myrepo"}
	ref := ports.SCMPRRef{Repo: repo, Number: 1, URL: "https://gitlab.com/myorg/myrepo/-/merge_requests/1"}

	obs, err := p.FetchPullRequests(context.Background(), []ports.SCMPRRef{ref})
	if err != nil {
		t.Fatal(err)
	}
	o := obs[0]
	// 10 pages × 100 jobs = 1,000 jobs collected before the cap stopped the loop.
	if len(o.CI.Checks) != maxPaginationPages*pipelineJobsPageSize {
		t.Errorf("CI.Checks = %d, want %d (10-page cap × page size)", len(o.CI.Checks), maxPaginationPages*pipelineJobsPageSize)
	}
	// Partial MUST be true so the observer does not authoritatively persist the
	// capped snapshot as Fetched=true complete. Without this flag, more than
	// 1,000 jobs are treated as a complete CI snapshot and later failures can
	// be omitted while durable checks are overwritten.
	if !o.CI.Partial {
		t.Error("CI.Partial = false, want true (pagination cap hit — response is truncated)")
	}
}

// TestFetchPullRequests_AllowFailureJobNotActionable verifies that a job with
// allow_failure: true is classified as an optional failure and does NOT appear
// in FailedChecks when the pipeline succeeds (review Item 13). Optional failed
// jobs must not become actionable failed checks — they are informational, not
// blocking. The job still appears in Checks (full CI snapshot), but its failure
// is not promoted to an actionable failure.
func TestFetchPullRequests_AllowFailureJobNotActionable(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v4/projects/myorg%2Fmyrepo/merge_requests/1", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{
			"iid": 1, "title": "Fix bug", "state": "opened", "draft": false,
			"web_url":       "https://gitlab.com/myorg/myrepo/-/merge_requests/1",
			"source_branch": "fix-bug", "target_branch": "main", "sha": "abc123",
			"merge_status": "mergeable", "detailed_merge_status": "mergeable",
			"author": map[string]any{"username": "alice"},
		})
	})
	mux.HandleFunc("/api/v4/projects/myorg%2Fmyrepo/pipelines", func(w http.ResponseWriter, r *http.Request) {
		// Pipeline succeeds overall, even though one optional job failed.
		json.NewEncoder(w).Encode([]map[string]any{{"id": 100, "status": "success", "sha": "abc123"}})
	})
	mux.HandleFunc("/api/v4/projects/myorg%2Fmyrepo/pipelines/100/jobs", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode([]map[string]any{
			{"id": 200, "name": "build", "status": "success", "web_url": "https://gitlab.com/jobs/200", "allow_failure": false},
			// Optional failed job — allow_failure: true. It must NOT appear in
			// FailedChecks because its failure is optional and the pipeline
			// succeeded.
			{"id": 201, "name": "flakey-e2e", "status": "failed", "web_url": "https://gitlab.com/jobs/201", "allow_failure": true},
			// Required failed job — allow_failure: false (or absent). This one
			// MUST appear in FailedChecks because its failure blocks the pipeline.
			// (The pipeline status is mocked to success for this test to isolate
			// the allow_failure classification; the classification logic operates
			// per-job regardless of the pipeline-level status.)
			{"id": 202, "name": "required-test", "status": "failed", "web_url": "https://gitlab.com/jobs/202", "allow_failure": false},
		})
	})
	mux.HandleFunc("/api/v4/projects/myorg%2Fmyrepo/merge_requests/1/approvals", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"approved": false, "approvals_required": 0, "approved_by": []any{}})
	})
	_, p := testServer(t, mux)
	repo := ports.SCMRepo{Provider: "gitlab", Host: "gitlab.com", Owner: "myorg", Name: "myrepo", Repo: "myorg/myrepo"}
	ref := ports.SCMPRRef{Repo: repo, Number: 1, URL: "https://gitlab.com/myorg/myrepo/-/merge_requests/1"}

	obs, err := p.FetchPullRequests(context.Background(), []ports.SCMPRRef{ref})
	if err != nil {
		t.Fatal(err)
	}
	o := obs[0]
	// All three jobs appear in the full Checks snapshot.
	if len(o.CI.Checks) != 3 {
		t.Fatalf("CI.Checks = %d, want 3 (all jobs, including optional failures)", len(o.CI.Checks))
	}
	// Only the required failure (required-test) appears in FailedChecks.
	// The optional failure (flakey-e2e) must NOT be promoted to an
	// actionable failed check.
	if len(o.CI.FailedChecks) != 1 {
		t.Fatalf("FailedChecks = %d, want 1 (only the required failure; optional failures excluded)", len(o.CI.FailedChecks))
	}
	if o.CI.FailedChecks[0].Name != "required-test" {
		t.Errorf("FailedChecks[0].Name = %q, want %q (optional allow_failure job must not be actionable)", o.CI.FailedChecks[0].Name, "required-test")
	}
}
