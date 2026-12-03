package github

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
)

// ---------------------------------------------------------------------------
// Test scaffolding: programmable httptest.Server with route-based dispatch.
// Tests register handlers per "METHOD path" key; unmatched requests fail
// loudly so an accidental extra call surfaces immediately.
// ---------------------------------------------------------------------------

type recordedReq struct {
	Method string
	Path   string
	Header http.Header
	Body   string
}

type fakeGH struct {
	t        *testing.T
	server   *httptest.Server
	mu       sync.Mutex
	requests []recordedReq
	handlers map[string]http.HandlerFunc
}

func newFakeGH(t *testing.T) *fakeGH {
	t.Helper()
	f := &fakeGH{t: t, handlers: map[string]http.HandlerFunc{}}
	f.server = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.server.Close)
	return f
}

// on registers a handler for one METHOD + path tuple. Path is taken
// verbatim (no query string).
func (f *fakeGH) on(method, path string, h http.HandlerFunc) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.handlers[method+" "+path] = h
}

func (f *fakeGH) serve(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	hdrCopy := r.Header.Clone()
	f.mu.Lock()
	f.requests = append(f.requests, recordedReq{Method: r.Method, Path: r.URL.Path, Header: hdrCopy, Body: string(body)})
	h, ok := f.handlers[r.Method+" "+r.URL.Path]
	f.mu.Unlock()
	if !ok {
		f.t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		http.Error(w, "no handler", http.StatusNotImplemented)
		return
	}
	r.Body = io.NopCloser(strings.NewReader(string(body)))
	h(w, r)
}

func (f *fakeGH) calls() []recordedReq {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]recordedReq, len(f.requests))
	copy(out, f.requests)
	return out
}

func (f *fakeGH) callsTo(method, path string) int {
	n := 0
	for _, r := range f.calls() {
		if r.Method == method && r.Path == path {
			n++
		}
	}
	return n
}

// newProviderForTest builds a Provider that talks only to the fake.
func newProviderForTest(t *testing.T, f *fakeGH) *Provider {
	t.Helper()
	p, err := NewProvider(ProviderOptions{
		Token:      StaticTokenSource("tkn-test"),
		HTTPClient: f.server.Client(),
		RESTBase:   f.server.URL,
		GraphQLURL: f.server.URL + "/graphql",
		UserAgent:  "tallpine-scm-test",
	})
	if err != nil {
		t.Fatalf("NewProvider: %v", err)
	}
	return p
}

func ctx() context.Context { return context.Background() }

func TestAuthenticatedIdentityCachesHumanUser(t *testing.T) {
	f := newFakeGH(t)
	f.on(http.MethodGet, "/user", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"login": "Alice", "type": "User"})
	})
	p := newProviderForTest(t, f)

	first, err := p.AuthenticatedIdentity(ctx())
	if err != nil {
		t.Fatal(err)
	}
	second, err := p.AuthenticatedIdentity(ctx())
	if err != nil {
		t.Fatal(err)
	}
	if first != (ports.SCMIdentity{Login: "Alice", Human: true}) || second != first {
		t.Fatalf("identities = %#v, %#v", first, second)
	}
	if got := f.callsTo(http.MethodGet, "/user"); got != 1 {
		t.Fatalf("GET /user calls = %d, want 1", got)
	}
}

func TestAuthenticatedIdentityClassifiesBot(t *testing.T) {
	f := newFakeGH(t)
	f.on(http.MethodGet, "/user", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"login": "tallpine-bot", "type": "Bot"})
	})
	p := newProviderForTest(t, f)

	got, err := p.AuthenticatedIdentity(ctx())
	if err != nil {
		t.Fatal(err)
	}
	if got != (ports.SCMIdentity{Login: "tallpine-bot", Human: false}) {
		t.Fatalf("identity = %#v", got)
	}
}

// ---------------------------------------------------------------------------
// Fixture builders. Each test composes a REST pull + GraphQL response so
// it can pin the exact shape it cares about without sharing global state
// with other tests.
// ---------------------------------------------------------------------------

type prFixture struct {
	owner, repo string
	number      int
	rest        map[string]any
	graphql     map[string]any
	jobLogs     map[int64]string // job_id -> log body
}

func basePRFixture() *prFixture {
	return &prFixture{
		owner:  "octocat",
		repo:   "hello",
		number: 42,
		rest: map[string]any{
			"number":             42,
			"title":              "Found a bug",
			"state":              "open",
			"draft":              false,
			"merged":             false,
			"merged_at":          nil,
			"html_url":           "https://github.com/octocat/hello/pull/42",
			"head":               map[string]any{"ref": "feat/x", "sha": "deadbeef"},
			"base":               map[string]any{"ref": "main"},
			"mergeable":          true,
			"rebaseable":         true,
			"mergeable_state":    "clean",
			"merge_state_status": "CLEAN",
		},
		graphql: map[string]any{
			"data": map[string]any{
				"repository": map[string]any{
					"pullRequest": map[string]any{
						"number":           42,
						"url":              "https://github.com/octocat/hello/pull/42",
						"state":            "OPEN",
						"isDraft":          false,
						"merged":           false,
						"closed":           false,
						"mergeable":        "MERGEABLE",
						"mergeStateStatus": "CLEAN",
						"reviewDecision":   "APPROVED",
						"author": map[string]any{
							"login":     "octocat",
							"avatarUrl": "https://avatars.githubusercontent.com/u/583231?v=4",
						},
						"headRefOid": "deadbeef",
						"commits": map[string]any{"nodes": []any{
							map[string]any{"commit": map[string]any{
								"oid": "deadbeef",
								"statusCheckRollup": map[string]any{
									"state": "SUCCESS",
									"contexts": map[string]any{
										"nodes": []any{
											map[string]any{
												"__typename": "CheckRun",
												"name":       "build",
												"status":     "COMPLETED",
												"conclusion": "SUCCESS",
												"detailsUrl": "https://github.com/octocat/hello/runs/9001",
												"databaseId": float64(9001),
											},
										},
										"pageInfo": map[string]any{"hasNextPage": false},
									},
								},
							}},
						}},
						"reviewThreads": map[string]any{"nodes": []any{}},
					},
				},
			},
		},
	}
}

// install wires REST + GraphQL handlers onto the fake.
func (f *prFixture) install(t *testing.T, fake *fakeGH) {
	restPath := "/repos/" + f.owner + "/" + f.repo + "/pulls/" + strconv.Itoa(f.number)
	fake.on(http.MethodGet, restPath, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("ETag", `W/"v1"`)
		_ = json.NewEncoder(w).Encode(f.rest)
	})
	fake.on(http.MethodPost, "/graphql", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(f.graphql)
	})
	for jobID, body := range f.jobLogs {
		fake.on(http.MethodGet, "/repos/"+f.owner+"/"+f.repo+"/actions/jobs/"+strconv.FormatInt(jobID, 10)+"/logs", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte(body))
		})
	}
}

// prData mutates the nested GraphQL pullRequest map.
func (f *prFixture) prData(mut func(pr map[string]any)) *prFixture {
	repoData := f.graphql["data"].(map[string]any)["repository"].(map[string]any)
	pr := repoData["pullRequest"].(map[string]any)
	mut(pr)
	return f
}

func (f *prFixture) prURL() string {
	return "https://github.com/" + f.owner + "/" + f.repo + "/pull/" + strconv.Itoa(f.number)
}

// ---------------------------------------------------------------------------
// Tests
// ---------------------------------------------------------------------------

func TestParsePRURL(t *testing.T) {
	cases := []struct {
		name       string
		url        string
		wantOwner  string
		wantRepo   string
		wantNumber int
		wantErr    bool
	}{
		{"web url", "https://github.com/o/r/pull/42", "o", "r", 42, false},
		{"mixed case keeps provider case", "https://github.com/Octocat/Hello/pull/42", "Octocat", "Hello", 42, false},
		{"github.com subdomain rejected (owner-confirmed host rule)", "https://gist.github.com/o/r/pull/42", "", "", 0, true},
		{"suffixed web url rejected (canonical URLs only)", "https://github.com/o/r/pull/42/files", "", "", 0, true},
		{"api url", "https://api.github.com/repos/o/r/pulls/42", "o", "r", 42, false},
		{"trailing slash", "https://github.com/o/r/pull/42/", "o", "r", 42, false},
		{"empty", "", "", "", 0, true},
		{"not github", "https://example.com/o/r/pull/1", "", "", 0, true},
		{"bad number", "https://github.com/o/r/pull/abc", "", "", 0, true},
		{"zero", "https://github.com/o/r/pull/0", "", "", 0, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			o, r, n, err := parsePRURL(tc.url)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error, got %s/%s#%d", o, r, n)
				}
				if !errors.Is(err, ErrNotFound) {
					t.Fatalf("err = %v, want wraps ErrNotFound", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("parse: %v", err)
			}
			if o != tc.wantOwner || r != tc.wantRepo || n != tc.wantNumber {
				t.Fatalf("got %s/%s#%d, want %s/%s#%d", o, r, n, tc.wantOwner, tc.wantRepo, tc.wantNumber)
			}
		})
	}
}

func TestRestListPullToSCMCarriesHeadRepo(t *testing.T) {
	var pull restListPull
	pull.Number = 7
	pull.State = "open"
	pull.Head.Ref = "feat/x"
	pull.Head.SHA = "deadbeef"
	pull.Head.Repo.FullName = "forker/hello"
	pull.Base.Ref = "main"
	pull.User.Login = "octocat"
	pull.User.AvatarURL = "https://avatars.githubusercontent.com/u/583231?v=4"

	obs := restListPullToSCM(pull)
	if obs.SourceBranch != "feat/x" {
		t.Fatalf("SourceBranch = %q, want feat/x", obs.SourceBranch)
	}
	if obs.HeadRepo != "forker/hello" {
		t.Fatalf("HeadRepo = %q, want forker/hello", obs.HeadRepo)
	}
	if obs.Author != "octocat" || obs.AuthorAvatarURL != "https://avatars.githubusercontent.com/u/583231?v=4" {
		t.Fatalf("author = %q avatar = %q", obs.Author, obs.AuthorAvatarURL)
	}
}

func TestObserve_HappyPath(t *testing.T) {
	f := newFakeGH(t)
	fx := basePRFixture()
	fx.install(t, f)
	p := newProviderForTest(t, f)

	obs, err := p.Observe(ctx(), fx.prURL())
	if err != nil {
		t.Fatalf("Observe: %v", err)
	}
	if !obs.Fetched {
		t.Fatalf("Fetched = false; want true")
	}
	if obs.URL != fx.prURL() {
		t.Errorf("URL = %q, want %q", obs.URL, fx.prURL())
	}
	if obs.Number != 42 {
		t.Errorf("Number = %d, want 42", obs.Number)
	}
	if obs.Draft || obs.Merged || obs.Closed {
		t.Errorf("Draft/Merged/Closed = %v/%v/%v, want all false", obs.Draft, obs.Merged, obs.Closed)
	}
	if obs.CI != domain.CIPassing {
		t.Errorf("CI = %q, want passing", obs.CI)
	}
	if obs.Review != domain.ReviewApproved {
		t.Errorf("Review = %q, want approved", obs.Review)
	}
	if obs.Mergeability != domain.MergeMergeable {
		t.Errorf("Mergeability = %q, want mergeable", obs.Mergeability)
	}
	if len(obs.Checks) != 1 {
		t.Fatalf("Checks = %#v; want 1 entry", obs.Checks)
	}
	if obs.Checks[0].Status != domain.PRCheckPassed {
		t.Errorf("Checks[0].Status = %q, want passed", obs.Checks[0].Status)
	}
	if obs.Checks[0].LogTail != "" {
		t.Errorf("Checks[0].LogTail = %q; want empty on success", obs.Checks[0].LogTail)
	}
	if obs.Checks[0].CommitHash != "deadbeef" {
		t.Errorf("Checks[0].CommitHash = %q; want deadbeef", obs.Checks[0].CommitHash)
	}
	if len(obs.Comments) != 0 {
		t.Errorf("Comments = %#v; want empty", obs.Comments)
	}
}

func TestObserve_DraftPR(t *testing.T) {
	f := newFakeGH(t)
	fx := basePRFixture()
	fx.rest["draft"] = true
	fx.prData(func(pr map[string]any) { pr["isDraft"] = true })
	fx.install(t, f)
	p := newProviderForTest(t, f)

	obs, err := p.Observe(ctx(), fx.prURL())
	if err != nil {
		t.Fatalf("Observe: %v", err)
	}
	if !obs.Draft {
		t.Errorf("Draft = false; want true")
	}
}

func TestObserve_MergedPR(t *testing.T) {
	f := newFakeGH(t)
	fx := basePRFixture()
	fx.rest["state"] = "closed"
	fx.rest["merged"] = true
	fx.rest["merged_at"] = "2026-05-30T12:00:00Z"
	fx.prData(func(pr map[string]any) {
		pr["state"] = "MERGED"
		pr["merged"] = true
		pr["closed"] = true
	})
	fx.install(t, f)
	p := newProviderForTest(t, f)

	obs, err := p.Observe(ctx(), fx.prURL())
	if err != nil {
		t.Fatalf("Observe: %v", err)
	}
	if !obs.Merged {
		t.Errorf("Merged = false; want true")
	}
	if obs.Closed {
		t.Errorf("Closed = true; want false (merged is mutually exclusive)")
	}
}

func TestObserve_ClosedNotMerged(t *testing.T) {
	f := newFakeGH(t)
	fx := basePRFixture()
	fx.rest["state"] = "closed"
	fx.rest["merged"] = false
	fx.rest["merged_at"] = nil
	fx.prData(func(pr map[string]any) {
		pr["state"] = "CLOSED"
		pr["closed"] = true
	})
	fx.install(t, f)
	p := newProviderForTest(t, f)

	obs, err := p.Observe(ctx(), fx.prURL())
	if err != nil {
		t.Fatalf("Observe: %v", err)
	}
	if !obs.Closed {
		t.Errorf("Closed = false; want true")
	}
	if obs.Merged {
		t.Errorf("Merged = true; want false")
	}
}

func TestObserve_MergeabilityStates(t *testing.T) {
	cases := []struct {
		name       string
		mutateREST func(map[string]any)
		mutateGQL  func(map[string]any)
		want       domain.Mergeability
	}{
		{
			name: "mergeable",
			// base fixture is the happy path
			mutateREST: func(m map[string]any) {},
			mutateGQL:  func(m map[string]any) {},
			want:       domain.MergeMergeable,
		},
		{
			name: "conflicting via merge_state_status=DIRTY",
			mutateREST: func(m map[string]any) {
				m["mergeable_state"] = "dirty"
			},
			mutateGQL: func(m map[string]any) {
				m["mergeable"] = "CONFLICTING"
				m["mergeStateStatus"] = "DIRTY"
			},
			want: domain.MergeConflicting,
		},
		{
			name: "blocked by review",
			mutateREST: func(m map[string]any) {
				m["mergeable_state"] = "blocked"
			},
			mutateGQL: func(m map[string]any) {
				m["mergeStateStatus"] = "BLOCKED"
				m["reviewDecision"] = "CHANGES_REQUESTED"
			},
			want: domain.MergeBlocked,
		},
		{
			name: "unstable via merge_state_status=UNSTABLE",
			mutateREST: func(m map[string]any) {
				m["mergeable_state"] = "unstable"
			},
			mutateGQL: func(m map[string]any) {
				m["mergeStateStatus"] = "UNSTABLE"
			},
			want: domain.MergeUnstable,
		},
		{
			name: "unknown when github hasn't computed yet",
			mutateREST: func(m map[string]any) {
				m["mergeable"] = nil
				m["mergeable_state"] = "unknown"
			},
			mutateGQL: func(m map[string]any) {
				m["mergeable"] = "UNKNOWN"
				m["mergeStateStatus"] = "UNKNOWN"
			},
			want: domain.MergeUnknown,
		},
		{
			// Load-bearing aa-18 contract: CI failing must force
			// MergeBlocked even when GitHub still reports the rollup
			// as CLEAN (mergeStateStatus has not yet flipped to
			// UNSTABLE). Without this guard the LCM would think a
			// failing-CI PR is ready to merge.
			name: "ci failing forces blocked even when mergeStateStatus is CLEAN",
			mutateREST: func(m map[string]any) {
				m["mergeable_state"] = "clean"
			},
			mutateGQL: func(m map[string]any) {
				m["mergeable"] = "MERGEABLE"
				m["mergeStateStatus"] = "CLEAN"
				commits := m["commits"].(map[string]any)["nodes"].([]any)[0].(map[string]any)
				commit := commits["commit"].(map[string]any)
				roll := commit["statusCheckRollup"].(map[string]any)
				// databaseId=0 so the provider skips the per-job log
				// fetch (this test is about mergeability, not log tail).
				roll["contexts"].(map[string]any)["nodes"] = []any{
					map[string]any{"__typename": "CheckRun", "name": "lint", "status": "COMPLETED", "conclusion": "FAILURE", "databaseId": float64(0)},
				}
			},
			want: domain.MergeBlocked,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeGH(t)
			fx := basePRFixture()
			tc.mutateREST(fx.rest)
			fx.prData(tc.mutateGQL)
			fx.install(t, f)
			p := newProviderForTest(t, f)
			obs, err := p.Observe(ctx(), fx.prURL())
			if err != nil {
				t.Fatalf("Observe: %v", err)
			}
			if obs.Mergeability != tc.want {
				t.Fatalf("Mergeability = %q, want %q", obs.Mergeability, tc.want)
			}
		})
	}
}

func TestObserve_ReviewDecisions(t *testing.T) {
	cases := []struct {
		name     string
		decision any
		want     domain.ReviewDecision
	}{
		{"approved", "APPROVED", domain.ReviewApproved},
		{"changes requested", "CHANGES_REQUESTED", domain.ReviewChangesRequest},
		{"review required", "REVIEW_REQUIRED", domain.ReviewRequired},
		{"none / null", nil, domain.ReviewNone},
		{"unrecognized falls to none", "WAT", domain.ReviewNone},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeGH(t)
			fx := basePRFixture()
			fx.prData(func(pr map[string]any) { pr["reviewDecision"] = tc.decision })
			fx.install(t, f)
			p := newProviderForTest(t, f)
			obs, err := p.Observe(ctx(), fx.prURL())
			if err != nil {
				t.Fatalf("Observe: %v", err)
			}
			if obs.Review != tc.want {
				t.Fatalf("Review = %q, want %q", obs.Review, tc.want)
			}
		})
	}
}

func TestObserve_BotAuthorFiltering(t *testing.T) {
	f := newFakeGH(t)
	fx := basePRFixture()
	fx.prData(func(pr map[string]any) {
		pr["reviewThreads"] = map[string]any{"nodes": []any{
			map[string]any{
				"id":         "T1",
				"isResolved": false,
				"comments": map[string]any{"nodes": []any{
					map[string]any{
						"id":                "C1",
						"body":              "real human concern",
						"path":              "foo/bar.go",
						"line":              float64(12),
						"url":               "https://github.com/octocat/hello/pull/42#discussion_r1",
						"pullRequestReview": map[string]any{"databaseId": float64(4_876_751_117)},
						"author":            map[string]any{"login": "alice", "__typename": "User"},
					},
				}},
			},
			// Bot thread — must be filtered out entirely.
			map[string]any{
				"id":         "T2",
				"isResolved": false,
				"comments": map[string]any{"nodes": []any{
					map[string]any{
						"id":     "C2",
						"body":   "dependabot says update",
						"path":   "go.mod",
						"line":   float64(1),
						"author": map[string]any{"login": "dependabot[bot]", "__typename": "Bot"},
					},
				}},
			},
			// Resolved thread — must also be filtered out.
			map[string]any{
				"id":         "T3",
				"isResolved": true,
				"comments": map[string]any{"nodes": []any{
					map[string]any{"id": "C3", "body": "lgtm now", "author": map[string]any{"login": "bob", "__typename": "User"}},
				}},
			},
			// Login like "robothon" — must NOT be treated as a bot (aa-18
			// flagged the strings.Contains(login,"bot") fallback as a
			// false-positive magnet; we use the typed signal only).
			map[string]any{
				"id":         "T4",
				"isResolved": false,
				"comments": map[string]any{"nodes": []any{
					map[string]any{"id": "C4", "body": "actual comment", "path": "a.go", "line": float64(3), "author": map[string]any{"login": "robothon", "__typename": "User"}},
				}},
			},
		}}
	})
	fx.install(t, f)
	p := newProviderForTest(t, f)

	obs, err := p.Observe(ctx(), fx.prURL())
	if err != nil {
		t.Fatalf("Observe: %v", err)
	}
	if len(obs.Comments) != 2 {
		t.Fatalf("Comments = %#v; want exactly 2 (alice + robothon)", obs.Comments)
	}
	authors := []string{obs.Comments[0].Author, obs.Comments[1].Author}
	if !contains(authors, "alice") {
		t.Errorf("missing alice's comment: %v", authors)
	}
	if !contains(authors, "robothon") {
		t.Errorf("robothon misclassified as bot: %v", authors)
	}
	for _, c := range obs.Comments {
		if c.Resolved {
			t.Errorf("comment %q marked Resolved=true; observation set is unresolved-only", c.ID)
		}
	}
	if obs.Comments[0].ThreadID != "T1" || obs.Comments[0].ReviewID != "4876751117" || obs.Comments[0].URL != "https://github.com/octocat/hello/pull/42#discussion_r1" {
		t.Fatalf("first comment lost URL/thread metadata: %#v", obs.Comments[0])
	}
}

// TestObserve_AllBotThreadsYieldsNilComments pins that a PR whose review
// threads are 100% bot-authored produces Comments == nil but a fully
// fetched observation. The PR Manager downstream must handle a nil
// Comments slice without panicking, and Fetched=true means lifecycle
// can still apply the rest of the observation.
func TestObserve_AllBotThreadsYieldsNilComments(t *testing.T) {
	f := newFakeGH(t)
	fx := basePRFixture()
	fx.prData(func(pr map[string]any) {
		pr["reviewThreads"] = map[string]any{"nodes": []any{
			map[string]any{
				"id":         "T-bot-only",
				"isResolved": false,
				"comments": map[string]any{"nodes": []any{
					map[string]any{"id": "C1", "body": "auto-merged", "author": map[string]any{"login": "dependabot[bot]", "__typename": "Bot"}},
					map[string]any{"id": "C2", "body": "renovate", "author": map[string]any{"login": "renovate[bot]", "__typename": "Bot"}},
				}},
			},
		}}
	})
	fx.install(t, f)
	p := newProviderForTest(t, f)

	obs, err := p.Observe(ctx(), fx.prURL())
	if err != nil {
		t.Fatalf("Observe: %v", err)
	}
	if !obs.Fetched {
		t.Fatalf("Fetched = false; want true even when all comments are bots")
	}
	if len(obs.Comments) != 0 {
		t.Fatalf("Comments = %#v; want empty (all authors are bots)", obs.Comments)
	}
}

func contains(ss []string, x string) bool {
	for _, s := range ss {
		if s == x {
			return true
		}
	}
	return false
}

// TestObserve_AssertsPRObservationShape is a belt-and-braces compile-time
// guard that PRObservation has the fields we depend on. If the port adds
// or renames a field, this test fails to compile rather than failing at
// runtime.
func TestObserve_AssertsPRObservationShape(t *testing.T) {
	var o ports.PRObservation
	o.Fetched = true
	o.URL = ""
	o.Number = 0
	o.Draft = false
	o.Merged = false
	o.Closed = false
	o.CI = domain.CIUnknown
	o.Review = domain.ReviewNone
	o.Mergeability = domain.MergeUnknown
	o.Checks = nil
	o.Comments = nil
	_ = o
}
