package gitlab

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/ports"
)

func TestParseRepository(t *testing.T) {
	// Provider with gitlab.mycompany.com allowlisted so the self-managed test
	// cases exercise the allowlist path.
	p, err := NewProvider(ProviderOptions{
		Token:              StaticTokenSource("tok"),
		SkipTokenPreflight: true,
		AllowedHosts:       []string{"gitlab.mycompany.com"},
	})
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name   string
		remote string
		want   ports.SCMRepo
		ok     bool
	}{
		{
			name:   "ssh gitlab.com",
			remote: "git@gitlab.com:myorg/myrepo.git",
			want:   ports.SCMRepo{Provider: "gitlab", Host: "gitlab.com", Owner: "myorg", Name: "myrepo", Repo: "myorg/myrepo"},
			ok:     true,
		},
		{
			name:   "https gitlab.com",
			remote: "https://gitlab.com/myorg/myrepo.git",
			want:   ports.SCMRepo{Provider: "gitlab", Host: "gitlab.com", Owner: "myorg", Name: "myrepo", Repo: "myorg/myrepo"},
			ok:     true,
		},
		{
			name:   "https without .git",
			remote: "https://gitlab.com/myorg/myrepo",
			want:   ports.SCMRepo{Provider: "gitlab", Host: "gitlab.com", Owner: "myorg", Name: "myrepo", Repo: "myorg/myrepo"},
			ok:     true,
		},
		{
			name:   "self-hosted with gitlab in hostname",
			remote: "git@gitlab.mycompany.com:team/project.git",
			want:   ports.SCMRepo{Provider: "gitlab", Host: "gitlab.mycompany.com", Owner: "team", Name: "project", Repo: "team/project"},
			ok:     true,
		},
		{
			name:   "github.com rejected",
			remote: "git@github.com:owner/repo.git",
			ok:     false,
		},
		{
			name:   "empty string",
			remote: "",
			ok:     false,
		},
		{
			name:   "bare owner/repo without host context",
			remote: "myorg/myrepo",
			ok:     false,
		},
		// Nested GitLab namespaces: group/subgroup/repo
		{
			name:   "ssh nested namespace",
			remote: "git@gitlab.com:group/subgroup/repo.git",
			want:   ports.SCMRepo{Provider: "gitlab", Host: "gitlab.com", Owner: "group/subgroup", Name: "repo", Repo: "group/subgroup/repo"},
			ok:     true,
		},
		{
			name:   "https nested namespace",
			remote: "https://gitlab.com/group/subgroup/repo.git",
			want:   ports.SCMRepo{Provider: "gitlab", Host: "gitlab.com", Owner: "group/subgroup", Name: "repo", Repo: "group/subgroup/repo"},
			ok:     true,
		},
		{
			name:   "ssh self-managed nested namespace",
			remote: "git@gitlab.mycompany.com:eng/team/widget.git",
			want:   ports.SCMRepo{Provider: "gitlab", Host: "gitlab.mycompany.com", Owner: "eng/team", Name: "widget", Repo: "eng/team/widget"},
			ok:     true,
		},
		// Non-allowlisted self-managed host is rejected (review Item 5).
		{
			name:   "non-allowlisted self-managed host rejected",
			remote: "git@gitlab.attacker.example:team/project.git",
			ok:     false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo, ok := p.ParseRepository(tt.remote)
			if ok != tt.ok {
				t.Fatalf("ok = %v, want %v", ok, tt.ok)
			}
			if !tt.ok {
				return
			}
			if repo != tt.want {
				t.Errorf("repo = %+v, want %+v", repo, tt.want)
			}
		})
	}
}

func TestIsHostAllowed(t *testing.T) {
	p, err := NewProvider(ProviderOptions{
		Token:              StaticTokenSource("tok"),
		SkipTokenPreflight: true,
		AllowedHosts:       []string{"gitlab.mycompany.com"},
	})
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		host string
		want bool
	}{
		{"gitlab.com", true},
		{"www.gitlab.com", true},
		{"gitlab.mycompany.com", true},
		// Non-allowlisted hosts are rejected, even if they contain "gitlab".
		{"gitlab.attacker.example", false},
		{"github.com", false},
		{"api.github.com", false},
		{"something.ghe.io", false},
		{"example.com", false},
		{"", false},
	}
	for _, tt := range tests {
		t.Run(tt.host, func(t *testing.T) {
			got := p.isHostAllowed(tt.host)
			if got != tt.want {
				t.Errorf("isHostAllowed(%q) = %v, want %v", tt.host, got, tt.want)
			}
		})
	}
}

func TestRepoPRListGuard(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v4/projects/myorg%2Fmyrepo/merge_requests", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("If-None-Match") == `"etag-1"` {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", `"etag-1"`)
		fmt.Fprint(w, `[{"iid": 1}]`)
	})
	_, p := testServer(t, mux)
	repo := ports.SCMRepo{Provider: "gitlab", Owner: "myorg", Name: "myrepo", Repo: "myorg/myrepo"}

	res, err := p.RepoPRListGuard(context.Background(), repo, "")
	if err != nil {
		t.Fatal(err)
	}
	if res.NotModified {
		t.Error("expected not NotModified on first call")
	}
	if res.ETag != `"etag-1"` {
		t.Errorf("ETag = %q, want %q", res.ETag, `"etag-1"`)
	}

	res, err = p.RepoPRListGuard(context.Background(), repo, `"etag-1"`)
	if err != nil {
		t.Fatal(err)
	}
	if !res.NotModified {
		t.Error("expected NotModified on second call")
	}
}

func TestListPRsByRepo(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v4/projects/myorg%2Fmyrepo/merge_requests", func(w http.ResponseWriter, r *http.Request) {
		mrs := []map[string]any{
			{
				"iid":           1,
				"title":         "Fix bug",
				"state":         "opened",
				"draft":         false,
				"web_url":       "https://gitlab.com/myorg/myrepo/-/merge_requests/1",
				"source_branch": "fix-bug",
				"target_branch": "main",
				"sha":           "abc123",
				"merge_status":  "can_be_merged",
				"author":        map[string]any{"username": "alice"},
				"created_at":    now.Format(time.RFC3339),
				"updated_at":    now.Format(time.RFC3339),
			},
			{
				"iid":           2,
				"title":         "WIP: Draft MR",
				"state":         "opened",
				"draft":         true,
				"web_url":       "https://gitlab.com/myorg/myrepo/-/merge_requests/2",
				"source_branch": "draft-branch",
				"target_branch": "main",
				"sha":           "def456",
				"merge_status":  "unchecked",
				"author":        map[string]any{"username": "bob"},
				"created_at":    now.Format(time.RFC3339),
				"updated_at":    now.Format(time.RFC3339),
			},
		}
		json.NewEncoder(w).Encode(mrs)
	})
	_, p := testServer(t, mux)
	repo := ports.SCMRepo{Provider: "gitlab", Owner: "myorg", Name: "myrepo", Repo: "myorg/myrepo"}

	prs, err := p.ListPRsByRepo(context.Background(), repo, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if len(prs) != 2 {
		t.Fatalf("got %d PRs, want 2", len(prs))
	}
	if prs[0].State != "open" {
		t.Errorf("pr[0].State = %q, want %q", prs[0].State, "open")
	}
	if prs[1].State != "draft" {
		t.Errorf("pr[1].State = %q, want %q", prs[1].State, "draft")
	}
	if prs[0].Author != "alice" {
		t.Errorf("pr[0].Author = %q, want %q", prs[0].Author, "alice")
	}
}

func TestFetchPullRequests(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v4/projects/oldorg%2Fmyrepo/merge_requests/1", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{
			"iid":           1,
			"title":         "Fix bug",
			"state":         "opened",
			"draft":         false,
			"web_url":       "https://gitlab.com/myorg/myrepo/-/merge_requests/1",
			"source_branch": "fix-bug",
			"target_branch": "main",
			"sha":           "abc123",
			"merge_status":  "can_be_merged",
			"author":        map[string]any{"username": "alice"},
			"diff_refs":     map[string]any{"base_sha": "base123"},
		})
	})
	mux.HandleFunc("/api/v4/projects/oldorg%2Fmyrepo/pipelines", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode([]map[string]any{
			{"id": 100, "status": "success", "sha": "abc123"},
		})
	})
	mux.HandleFunc("/api/v4/projects/oldorg%2Fmyrepo/pipelines/100/jobs", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode([]map[string]any{
			{"id": 200, "name": "build", "status": "success", "web_url": "https://gitlab.com/jobs/200"},
			{"id": 201, "name": "test", "status": "success", "web_url": "https://gitlab.com/jobs/201"},
		})
	})
	mux.HandleFunc("/api/v4/projects/oldorg%2Fmyrepo/merge_requests/1/approvals", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{
			"approved":           true,
			"approvals_required": 1,
			"approved_by": []map[string]any{
				{"user": map[string]any{"username": "reviewer1"}},
			},
		})
	})
	_, p := testServer(t, mux)
	repo := ports.SCMRepo{Provider: "gitlab", Host: "gitlab.com", Owner: "oldorg", Name: "myrepo", Repo: "oldorg/myrepo"}
	ref := ports.SCMPRRef{Repo: repo, Number: 1, URL: "https://gitlab.com/oldorg/myrepo/-/merge_requests/1"}

	obs, err := p.FetchPullRequests(context.Background(), []ports.SCMPRRef{ref})
	if err != nil {
		t.Fatal(err)
	}
	if len(obs) != 1 {
		t.Fatalf("got %d observations, want 1", len(obs))
	}
	o := obs[0]
	if !o.Fetched {
		t.Error("expected Fetched=true")
	}
	if o.Provider != "gitlab" {
		t.Errorf("Provider = %q, want %q", o.Provider, "gitlab")
	}
	if o.Repo != "myorg/myrepo" {
		t.Errorf("Repo = %q, want canonical myorg/myrepo", o.Repo)
	}
	if o.CI.Summary != "passing" {
		t.Errorf("CI.Summary = %q, want %q", o.CI.Summary, "passing")
	}
	if o.Review.Decision != "approved" {
		t.Errorf("Review.Decision = %q, want %q", o.Review.Decision, "approved")
	}
	if o.Mergeability.State != "mergeable" {
		t.Errorf("Mergeability.State = %q, want %q", o.Mergeability.State, "mergeable")
	}
	if len(o.CI.Checks) != 2 {
		t.Errorf("CI.Checks = %d, want 2", len(o.CI.Checks))
	}
	// base_sha arrives nested under diff_refs in the MR detail response;
	// it must be parsed via the nested struct (not the broken dotted tag).
	if got, want := o.PR.BaseSHA, "base123"; got != want {
		t.Errorf("PR.BaseSHA = %q, want %q", got, want)
	}
	if o.PR.URLAlias != ref.URL {
		t.Fatalf("PR.URLAlias = %q, want %q", o.PR.URLAlias, ref.URL)
	}
}

func TestMergeRequestObservationCarriesStableGlobalID(t *testing.T) {
	var mr restMR
	if err := json.Unmarshal([]byte(`{"id":9001,"iid":42,"web_url":"https://gitlab.com/group/repo/-/merge_requests/42","state":"opened"}`), &mr); err != nil {
		t.Fatal(err)
	}
	obs := mrToSCMPRObservation(ports.SCMRepo{Provider: "gitlab", Host: "gitlab.com", Repo: "group/repo"}, &mr)
	if obs.ProviderID != "9001" {
		t.Fatalf("ProviderID = %q, want 9001", obs.ProviderID)
	}
}

func TestMergeabilityFromMR(t *testing.T) {
	tests := []struct {
		name           string
		detailedStatus string // populates restMR.DetailedMergeStatus (current GitLab enum)
		legacyStatus   string // populates restMR.MergeStatus (deprecated since GitLab 15.6)
		ciState        string
		review         string
		draft          bool
		wantState      string
		wantConflict   bool
		wantBehind     bool
		wantBlockers   []string
	}{
		// Current detailed_merge_status values (GitLab >= 15.6).
		{"mergeable", "mergeable", "", "passing", "approved", false, "mergeable", false, false, nil},
		{"mergeable+failing-ci", "mergeable", "", "failing", "approved", false, "blocked", false, false, []string{"ci_failing"}},
		{"mergeable+review-required", "mergeable", "", "passing", "review_required", false, "blocked", false, false, []string{"review_required"}},
		{"mergeable+draft", "mergeable", "", "passing", "approved", true, "blocked", false, false, []string{"draft"}},
		{"conflict", "conflict", "", "passing", "approved", false, "conflicting", true, false, []string{"conflicts"}},
		{"checking", "checking", "", "passing", "approved", false, "unknown", false, false, nil},
		{"preparing", "preparing", "", "passing", "approved", false, "unknown", false, false, nil},
		{"unchecked", "unchecked", "", "passing", "approved", false, "unknown", false, false, nil},
		{"need_rebase", "need_rebase", "", "passing", "approved", false, "blocked", false, true, []string{"behind_base"}},
		{"requested_changes", "requested_changes", "", "passing", "approved", false, "blocked", false, false, []string{"changes_requested"}},
		{"not_approved", "not_approved", "", "passing", "none", false, "blocked", false, false, []string{"review_required"}},
		{"ci_must_pass", "ci_must_pass", "", "passing", "approved", false, "blocked", false, false, []string{"ci_failing"}},
		{"ci_still_running", "ci_still_running", "", "passing", "approved", false, "blocked", false, false, []string{"ci_failing"}},
		{"discussions_not_resolved", "discussions_not_resolved", "", "passing", "approved", false, "blocked", false, false, []string{"discussions_unresolved"}},
		{"draft_status", "draft_status", "", "passing", "approved", false, "blocked", false, false, []string{"draft"}},
		{"not_open", "not_open", "", "passing", "approved", false, "blocked", false, false, []string{"blocked_by_provider"}},
		{"merge_request_blocked", "merge_request_blocked", "", "passing", "approved", false, "blocked", false, false, []string{"blocked_by_provider"}},

		// Legacy merge_status values (deprecated since GitLab 15.6, still
		// returned by older self-managed installations).
		{"legacy-can_be_merged", "", "can_be_merged", "passing", "approved", false, "mergeable", false, false, nil},
		{"legacy-cannot_be_merged", "", "cannot_be_merged", "passing", "approved", false, "conflicting", true, false, []string{"conflicts"}},
		{"legacy-cannot_be_merged_recheck", "", "cannot_be_merged_recheck", "passing", "approved", false, "conflicting", true, false, []string{"conflicts"}},
		{"legacy-checking", "", "checking", "passing", "approved", false, "unknown", false, false, nil},
		{"legacy-unchecked", "", "unchecked", "passing", "approved", false, "unknown", false, false, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mr := &restMR{MergeStatus: tt.legacyStatus, DetailedMergeStatus: tt.detailedStatus, Draft: tt.draft}
			got := mergeabilityFromMR(mr, tt.ciState, tt.review)
			if got.State != tt.wantState {
				t.Errorf("State = %q, want %q", got.State, tt.wantState)
			}
			if got.Conflict != tt.wantConflict {
				t.Errorf("Conflict = %v, want %v", got.Conflict, tt.wantConflict)
			}
			if got.BehindBase != tt.wantBehind {
				t.Errorf("BehindBase = %v, want %v", got.BehindBase, tt.wantBehind)
			}
			if tt.wantBlockers != nil {
				if len(got.Blockers) != len(tt.wantBlockers) {
					t.Fatalf("Blockers = %v, want %v", got.Blockers, tt.wantBlockers)
				}
				for i, b := range tt.wantBlockers {
					if got.Blockers[i] != b {
						t.Errorf("Blockers[%d] = %q, want %q", i, got.Blockers[i], b)
					}
				}
			}
		})
	}
}

// TestFetchPullRequests_DetailedMergeStatus verifies that a current GitLab
// detailed_merge_status value ("mergeable") flows through to the observation's
// Mergeability.State rather than being misclassified as blocked (review
// finding #3).
func TestFetchPullRequests_DetailedMergeStatus(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v4/projects/myorg%2Fmyrepo/merge_requests/1", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{
			"iid": 1, "title": "Fix bug", "state": "opened", "draft": false,
			"web_url":       "https://gitlab.com/myorg/myrepo/-/merge_requests/1",
			"source_branch": "fix-bug", "target_branch": "main", "sha": "abc123",
			"merge_status":          "can_be_merged", // deprecated legacy field
			"detailed_merge_status": "mergeable",     // current authoritative field
			"author":                map[string]any{"username": "alice"},
		})
	})
	mux.HandleFunc("/api/v4/projects/myorg%2Fmyrepo/pipelines", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode([]map[string]any{{"id": 100, "status": "success", "sha": "abc123"}})
	})
	mux.HandleFunc("/api/v4/projects/myorg%2Fmyrepo/pipelines/100/jobs", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode([]map[string]any{{"id": 200, "name": "build", "status": "success", "web_url": "https://gitlab.com/jobs/200"}})
	})
	mux.HandleFunc("/api/v4/projects/myorg%2Fmyrepo/merge_requests/1/approvals", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"approved": true, "approvals_required": 1, "approved_by": []map[string]any{{"user": map[string]any{"username": "reviewer1"}}}})
	})
	_, p := testServer(t, mux)
	repo := ports.SCMRepo{Provider: "gitlab", Host: "gitlab.com", Owner: "myorg", Name: "myrepo", Repo: "myorg/myrepo"}
	ref := ports.SCMPRRef{Repo: repo, Number: 1, URL: "https://gitlab.com/myorg/myrepo/-/merge_requests/1"}

	obs, err := p.FetchPullRequests(context.Background(), []ports.SCMPRRef{ref})
	if err != nil {
		t.Fatal(err)
	}
	if obs[0].Mergeability.State != "mergeable" {
		t.Errorf("Mergeability.State = %q, want %q (detailed_merge_status=mergeable must map to mergeable, not blocked)", obs[0].Mergeability.State, "mergeable")
	}
	if obs[0].Mergeability.Conflict {
		t.Error("Mergeability.Conflict = true, want false for mergeable MR")
	}
}

func TestNormalizeMRState(t *testing.T) {
	tests := []struct {
		state string
		draft bool
		want  string
	}{
		{"opened", false, "open"},
		{"opened", true, "draft"},
		{"merged", false, "merged"},
		{"closed", false, "closed"},
		{"locked", false, "closed"},
	}
	for _, tt := range tests {
		t.Run(tt.state+"/"+strconv.FormatBool(tt.draft), func(t *testing.T) {
			got := normalizeMRState(tt.state, tt.draft)
			if string(got) != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestIsBotAuthor(t *testing.T) {
	tests := []struct {
		username string
		want     bool
	}{
		{"gitlab-bot", true},
		{"ghost", true},
		{"dependabot[bot]", true},
		{"project_123_bot", true},
		{"alice", false},
		{"robotics-team", false},
	}
	for _, tt := range tests {
		t.Run(tt.username, func(t *testing.T) {
			got := isBotAuthor(tt.username)
			if got != tt.want {
				t.Errorf("isBotAuthor(%q) = %v, want %v", tt.username, got, tt.want)
			}
		})
	}
}

// TestListPRsByRepo_UpdatedAfterAndStateAll verifies that ListPRsByRepo
// sends the updated_after (RFC3339) and state=all query parameters when an
// updatedAfter cursor is supplied
func TestListPRsByRepo_UpdatedAfterAndStateAll(t *testing.T) {
	var seenState, seenUpdatedAfter string
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v4/projects/myorg%2Fmyrepo/merge_requests", func(w http.ResponseWriter, r *http.Request) {
		seenState = r.URL.Query().Get("state")
		seenUpdatedAfter = r.URL.Query().Get("updated_after")
		json.NewEncoder(w).Encode([]map[string]any{})
	})
	_, p := testServer(t, mux)
	repo := ports.SCMRepo{Provider: "gitlab", Host: "gitlab.com", Owner: "myorg", Name: "myrepo", Repo: "myorg/myrepo"}

	cursor := time.Date(2026, 1, 15, 10, 30, 0, 0, time.UTC)
	if _, err := p.ListPRsByRepo(context.Background(), repo, cursor); err != nil {
		t.Fatal(err)
	}
	if seenState != "all" {
		t.Errorf("state query param = %q, want %q (state=all for closed/merged MR discovery)", seenState, "all")
	}
	if seenUpdatedAfter == "" {
		t.Error("updated_after query param is empty, want RFC3339 timestamp")
	}
	// Verify it parses as a valid RFC3339 timestamp.
	parsed, err := time.Parse(time.RFC3339, seenUpdatedAfter)
	if err != nil {
		t.Fatalf("updated_after %q is not valid RFC3339: %v", seenUpdatedAfter, err)
	}
	if !parsed.Equal(cursor) {
		t.Errorf("updated_after = %v, want %v", parsed, cursor)
	}
}

// TestListPRsByRepo_FirstPollFullListing verifies that a zero updatedAfter
// (first poll) omits the updated_after param, requesting a full listing
func TestListPRsByRepo_FirstPollFullListing(t *testing.T) {
	var seenUpdatedAfter string
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v4/projects/myorg%2Fmyrepo/merge_requests", func(w http.ResponseWriter, r *http.Request) {
		seenUpdatedAfter = r.URL.Query().Get("updated_after")
		json.NewEncoder(w).Encode([]map[string]any{})
	})
	_, p := testServer(t, mux)
	repo := ports.SCMRepo{Provider: "gitlab", Host: "gitlab.com", Owner: "myorg", Name: "myrepo", Repo: "myorg/myrepo"}

	if _, err := p.ListPRsByRepo(context.Background(), repo, time.Time{}); err != nil {
		t.Fatal(err)
	}
	if seenUpdatedAfter != "" {
		t.Errorf("updated_after = %q, want empty (first poll = full listing)", seenUpdatedAfter)
	}
}
