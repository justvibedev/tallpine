package github

import (
	"strings"
	"testing"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
)

func TestSCMChecksFromGraphQL_StatusContextUsesState(t *testing.T) {
	pr := map[string]any{
		"commits": map[string]any{"nodes": []any{
			map[string]any{"commit": map[string]any{"statusCheckRollup": map[string]any{
				"contexts": map[string]any{"nodes": []any{
					map[string]any{"__typename": "StatusContext", "context": "legacy", "state": "FAILURE", "targetUrl": "https://ci/legacy"},
					map[string]any{"__typename": "CheckRun", "name": "actions", "status": "COMPLETED", "conclusion": "SUCCESS", "detailsUrl": "https://ci/actions"},
				}},
			}}},
		}},
	}
	checks := scmChecksFromGraphQL(pr)
	if len(checks) != 2 {
		t.Fatalf("checks = %d, want 2: %+v", len(checks), checks)
	}
	if checks[0].Name != "legacy" || checks[0].Status != string(domain.PRCheckFailed) || checks[0].Conclusion != "failure" {
		t.Fatalf("legacy StatusContext not normalized from state: %+v", checks[0])
	}
	if checks[1].Name != "actions" || checks[1].Status != string(domain.PRCheckPassed) || checks[1].Conclusion != "success" {
		t.Fatalf("CheckRun not normalized from conclusion: %+v", checks[1])
	}
}

func TestSCMThreadFromGraphQLMarksThreadBotOnlyWhenAllCommentsAreBots(t *testing.T) {
	mixed := scmThreadFromGraphQL(map[string]any{
		"id":         "T-mixed",
		"path":       "main.go",
		"line":       float64(12),
		"isResolved": false,
		"comments": map[string]any{"nodes": []any{
			map[string]any{"id": "C-human", "body": "please fix", "author": map[string]any{"login": "alice", "__typename": "User"}},
			map[string]any{"id": "C-bot", "body": "automated note", "author": map[string]any{"login": "review-bot", "__typename": "Bot"}},
		}},
	})
	if mixed.IsBot {
		t.Fatalf("mixed human+bot thread marked as bot: %+v", mixed)
	}
	if len(mixed.Comments) != 2 || mixed.Comments[0].IsBot || !mixed.Comments[1].IsBot {
		t.Fatalf("comment bot flags not preserved on mixed thread: %+v", mixed.Comments)
	}

	allBot := scmThreadFromGraphQL(map[string]any{
		"id":         "T-bot",
		"path":       "main.go",
		"line":       float64(12),
		"isResolved": false,
		"comments": map[string]any{"nodes": []any{
			map[string]any{"id": "C-bot-1", "body": "automated note", "author": map[string]any{"login": "review-bot", "__typename": "Bot"}},
			map[string]any{"id": "C-bot-2", "body": "more automation", "author": map[string]any{"login": "other-bot", "__typename": "Bot"}},
		}},
	})
	if !allBot.IsBot {
		t.Fatalf("all-bot thread not marked as bot: %+v", allBot)
	}
}

func TestSCMThreadFromGraphQLReadsOutdated(t *testing.T) {
	th := scmThreadFromGraphQL(map[string]any{"id": "T-old", "path": "main.go", "line": nil, "isResolved": false, "isOutdated": true})
	if !th.Outdated || th.Resolved || th.Line != 0 {
		t.Fatalf("outdated thread = %+v", th)
	}
	if q := buildReviewThreadsQuery(ports.SCMPRRef{Repo: ports.SCMRepo{Owner: "o", Name: "r"}, Number: 1}, "", false); !strings.Contains(q, "isOutdated") {
		t.Fatalf("review thread query does not ask for isOutdated:\n%s", q)
	}
}

func TestSCMObservationUsesRollupStateWhenContextsPaginated(t *testing.T) {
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
		ctxs["pageInfo"] = map[string]any{"hasNextPage": true}
	})
	obs := scmObservationFromGraphQL(ports.SCMPRRef{Repo: ports.SCMRepo{Provider: "github", Host: "github.com", Owner: "octocat", Name: "hello", Repo: "octocat/hello"}, Number: 42}, pr)
	if obs.CI.Summary != string(domain.CIFailing) {
		t.Fatalf("observer CI summary = %q, want failing from aggregate rollup state", obs.CI.Summary)
	}
}

func TestSCMBatchQueryRequestsStablePullRequestID(t *testing.T) {
	query, _ := buildSCMBatchQuery([]ports.SCMPRRef{{
		Repo:   ports.SCMRepo{Provider: "github", Host: "github.com", Owner: "octocat", Name: "hello"},
		Number: 42,
	}})
	if !strings.Contains(query, "number id url") {
		t.Fatalf("batch query does not request the stable pull request id:\n%s", query)
	}
}

func TestSCMObservationCarriesStableIDAndRequestedURLAlias(t *testing.T) {
	fx := basePRFixture()
	var pr map[string]any
	fx.prData(func(m map[string]any) {
		pr = m
		m["id"] = "PR_kwDOStable"
		m["url"] = "https://github.com/new-owner/hello/pull/42"
	})
	ref := ports.SCMPRRef{
		Repo:   ports.SCMRepo{Provider: "github", Host: "github.com", Owner: "old-owner", Name: "hello", Repo: "old-owner/hello"},
		Number: 42,
		URL:    "https://github.com/old-owner/hello/pull/42",
	}

	obs := scmObservationFromGraphQL(ref, pr)
	if obs.PR.ProviderID != "PR_kwDOStable" {
		t.Fatalf("ProviderID = %q, want PR_kwDOStable", obs.PR.ProviderID)
	}
	if obs.PR.URLAlias != ref.URL {
		t.Fatalf("URLAlias = %q, want %s", obs.PR.URLAlias, ref.URL)
	}
	if obs.Repo != "new-owner/hello" {
		t.Fatalf("Repo = %q, want canonical new-owner/hello", obs.Repo)
	}
	if obs.PR.Author != "octocat" || obs.PR.AuthorAvatarURL != "https://avatars.githubusercontent.com/u/583231?v=4" {
		t.Fatalf("author = %q avatar = %q", obs.PR.Author, obs.PR.AuthorAvatarURL)
	}
}

func TestSCMMergeabilityBlocksReviewRequiredAndDraft(t *testing.T) {
	cases := []struct {
		name        string
		review      string
		draft       bool
		wantBlocker string
	}{
		{name: "review required", review: string(domain.ReviewRequired), wantBlocker: "review_required"},
		{name: "draft", review: string(domain.ReviewApproved), draft: true, wantBlocker: "draft"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := mergeabilityObservation("MERGEABLE", "CLEAN", string(domain.CIPassing), tc.review, tc.draft)
			if got.State != string(domain.MergeBlocked) || got.Mergeable {
				t.Fatalf("mergeability = %+v, want blocked and not mergeable", got)
			}
			if !contains(got.Blockers, tc.wantBlocker) {
				t.Fatalf("blockers = %v, want %q", got.Blockers, tc.wantBlocker)
			}
		})
	}
}

func TestSCMObservationFlagsHeadWithNoChecks(t *testing.T) {
	ref := ports.SCMPRRef{Repo: ports.SCMRepo{Provider: "github", Host: "github.com", Owner: "octocat", Name: "hello", Repo: "octocat/hello"}, Number: 42}
	headCommit := func(m map[string]any) map[string]any {
		return m["commits"].(map[string]any)["nodes"].([]any)[0].(map[string]any)["commit"].(map[string]any)
	}
	tests := []struct {
		name         string
		mutate       func(map[string]any)
		wantNoChecks bool
	}{
		{"rollup present", func(map[string]any) {}, false},
		{"head commit without rollup", func(m map[string]any) {
			c := headCommit(m)
			delete(c, "statusCheckRollup")
			m["headRefOid"] = c["oid"]
		}, true},
		{"rollup missing but commit is not the head", func(m map[string]any) {
			c := headCommit(m)
			delete(c, "statusCheckRollup")
			m["headRefOid"] = "ffffffffffffffffffffffffffffffffffffffff"
		}, false},
		{"no commit node", func(m map[string]any) {
			m["commits"] = map[string]any{"nodes": []any{}}
		}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fx := basePRFixture()
			var pr map[string]any
			fx.prData(func(m map[string]any) {
				pr = m
				tt.mutate(m)
			})
			obs := scmObservationFromGraphQL(ref, pr)
			if obs.CI.NoChecks != tt.wantNoChecks {
				t.Fatalf("NoChecks = %v, want %v", obs.CI.NoChecks, tt.wantNoChecks)
			}
			if tt.wantNoChecks && obs.CI.Summary != string(domain.CIUnknown) {
				t.Fatalf("CI summary = %q, want unknown (the project policy, not the provider, decides)", obs.CI.Summary)
			}
		})
	}
}

func TestSCMBatchQueryRequestsChangedPathsAndObservationCarriesThem(t *testing.T) {
	query, _ := buildSCMBatchQuery([]ports.SCMPRRef{{
		Repo:   ports.SCMRepo{Provider: "github", Host: "github.com", Owner: "octocat", Name: "hello"},
		Number: 42,
	}})
	if !strings.Contains(query, "files(first:100){ nodes{ path } }") || strings.Contains(query, "PATH_LIMIT") {
		t.Fatalf("batch query must request the changed paths with a concrete limit:\n%s", query)
	}
	fx := basePRFixture()
	var pr map[string]any
	fx.prData(func(m map[string]any) {
		pr = m
		m["files"] = map[string]any{"nodes": []any{map[string]any{"path": "backend/a.go"}, map[string]any{"path": "README.md"}}}
	})
	obs := scmObservationFromGraphQL(ports.SCMPRRef{Repo: ports.SCMRepo{Provider: "github", Host: "github.com", Owner: "octocat", Name: "hello"}, Number: 42}, pr)
	if got := strings.Join(obs.PR.Paths, ","); got != "backend/a.go,README.md" {
		t.Fatalf("observation paths = %q", got)
	}
	delete(pr, "files")
	if obs = scmObservationFromGraphQL(ports.SCMPRRef{Repo: ports.SCMRepo{Provider: "github", Host: "github.com", Owner: "octocat", Name: "hello"}, Number: 42}, pr); obs.PR.Paths != nil {
		t.Fatalf("a response without files must leave paths nil, got %v", obs.PR.Paths)
	}
}
