package gitlab

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"testing"
)

func testServer(t *testing.T, handler http.Handler) (*httptest.Server, *Provider) {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	c := NewClient(ClientOptions{
		Token:    StaticTokenSource("test-token"),
		RESTBase: srv.URL + "/api/v4",
	})
	p, err := NewProvider(ProviderOptions{Client: c})
	if err != nil {
		t.Fatal(err)
	}
	return srv, p
}

// errorTokenSource is a test TokenSource that always returns the given error.
type errorTokenSource struct {
	err error
}

func (s *errorTokenSource) Token(context.Context) (string, error) {
	return "", s.err
}

// rewriteTransport rewrites every request's URL scheme+host to target, so a
// client whose REST base is https://gitlab.mycompany.com/api/v4 is transparently
// routed to a test server. This lets self-managed host tests prove the REST
// base is derived from the host without real DNS.
type rewriteTransport struct {
	target string
}

func (t *rewriteTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	req2 := req.Clone(req.Context())
	u, err := url.Parse(t.target + req2.URL.Path)
	if err != nil {
		return nil, err
	}
	u.RawQuery = req2.URL.RawQuery
	req2.URL = u
	return http.DefaultTransport.RoundTrip(req2)
}

// mrDetailFixture returns a GitLab MR JSON payload (as a Go map) suitable for
// both the list and detail endpoints — GitLab returns the same shape for the
// fields Tallpine uses, which is what ticket 03's MR-detail cache relies on.
func mrDetailFixture(iid int, baseSHA string) map[string]any {
	return map[string]any{
		"iid":               iid,
		"title":             "Fix bug",
		"state":             "opened",
		"draft":             false,
		"web_url":           "https://gitlab.com/myorg/myrepo/-/merge_requests/" + strconv.Itoa(iid),
		"source_branch":     "fix-bug",
		"target_branch":     "main",
		"sha":               "abc123",
		"merge_status":      "can_be_merged",
		"author":            map[string]any{"username": "alice"},
		"source_project_id": 10,
		"target_project_id": 10,
		"diff_refs":         map[string]any{"base_sha": baseSHA, "head_sha": "abc123", "start_sha": "parent789"},
	}
}

// registerMRSupportingEndpoints wires the CI/approvals sub-fetch endpoints
// that FetchPullRequests calls after the MR detail. They return minimal
// success payloads so fetchSingleMR completes without error.
func registerMRSupportingEndpoints(mux *http.ServeMux) {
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
	mux.HandleFunc("/api/v4/projects/myorg%2Fmyrepo/merge_requests/1/approvals", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"approved": true, "approvals_required": 1, "approved_by": []any{}})
	})
}
