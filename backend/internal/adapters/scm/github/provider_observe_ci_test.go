package github

import (
	"net/http"
	"strings"
	"testing"

	"tallpine.eu/tallpine/backend/internal/domain"
)

func TestObserve_CIStates(t *testing.T) {
	cases := []struct {
		name     string
		nodes    []any
		wantCI   domain.CIState
		wantHead domain.PRCheckStatus
	}{
		{
			name: "passing",
			nodes: []any{
				map[string]any{"__typename": "CheckRun", "name": "build", "status": "COMPLETED", "conclusion": "SUCCESS"},
			},
			wantCI:   domain.CIPassing,
			wantHead: domain.PRCheckPassed,
		},
		{
			name: "failing wins over passing",
			nodes: []any{
				map[string]any{"__typename": "CheckRun", "name": "build", "status": "COMPLETED", "conclusion": "SUCCESS"},
				map[string]any{"__typename": "CheckRun", "name": "lint", "status": "COMPLETED", "conclusion": "FAILURE"},
			},
			wantCI: domain.CIFailing,
		},
		{
			name: "pending blocks passing-only",
			nodes: []any{
				map[string]any{"__typename": "CheckRun", "name": "build", "status": "COMPLETED", "conclusion": "SUCCESS"},
				map[string]any{"__typename": "CheckRun", "name": "test", "status": "IN_PROGRESS"},
			},
			wantCI: domain.CIPending,
		},
		{
			name: "cancelled is failing",
			nodes: []any{
				map[string]any{"__typename": "CheckRun", "name": "deploy", "status": "COMPLETED", "conclusion": "CANCELLED"},
			},
			wantCI: domain.CIFailing,
		},
		{
			name: "legacy statuscontext failure",
			nodes: []any{
				map[string]any{"__typename": "StatusContext", "context": "ci/legacy", "state": "FAILURE", "targetUrl": "https://ci"},
			},
			wantCI: domain.CIFailing,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeGH(t)
			fx := basePRFixture()
			fx.prData(func(pr map[string]any) {
				commits := pr["commits"].(map[string]any)["nodes"].([]any)[0].(map[string]any)
				commit := commits["commit"].(map[string]any)
				roll := commit["statusCheckRollup"].(map[string]any)
				roll["contexts"].(map[string]any)["nodes"] = tc.nodes
			})
			fx.install(t, f)
			p := newProviderForTest(t, f)
			obs, err := p.Observe(ctx(), fx.prURL())
			if err != nil {
				t.Fatalf("Observe: %v", err)
			}
			if obs.CI != tc.wantCI {
				t.Fatalf("CI = %q, want %q", obs.CI, tc.wantCI)
			}
		})
	}
}

func TestObserve_LogTailOnFailure(t *testing.T) {
	f := newFakeGH(t)
	fx := basePRFixture()
	fx.jobLogs = map[int64]string{
		9001: strings.Repeat("line\n", 30) + strings.Join([]string{
			"01", "02", "03", "04", "05", "06", "07", "08", "09", "10",
			"11", "12", "13", "14", "15", "16", "17", "18", "19", "FAILED-LAST",
		}, "\n"),
	}
	fx.prData(func(pr map[string]any) {
		commits := pr["commits"].(map[string]any)["nodes"].([]any)[0].(map[string]any)
		commit := commits["commit"].(map[string]any)
		roll := commit["statusCheckRollup"].(map[string]any)
		roll["contexts"].(map[string]any)["nodes"] = []any{
			map[string]any{
				"__typename": "CheckRun",
				"name":       "build",
				"status":     "COMPLETED",
				"conclusion": "FAILURE",
				"detailsUrl": "https://github.com/octocat/hello/runs/9001",
				"databaseId": float64(9001),
			},
		}
	})
	fx.install(t, f)
	p := newProviderForTest(t, f)

	obs, err := p.Observe(ctx(), fx.prURL())
	if err != nil {
		t.Fatalf("Observe: %v", err)
	}
	if obs.CI != domain.CIFailing {
		t.Fatalf("CI = %q, want failing", obs.CI)
	}
	if len(obs.Checks) != 1 {
		t.Fatalf("Checks = %#v", obs.Checks)
	}
	tail := obs.Checks[0].LogTail
	if tail == "" {
		t.Fatalf("LogTail empty; expected last %d lines", ciFailureLogTailLines)
	}
	lines := strings.Split(tail, "\n")
	if len(lines) > ciFailureLogTailLines {
		t.Fatalf("LogTail has %d lines, want ≤ %d", len(lines), ciFailureLogTailLines)
	}
	if !strings.Contains(tail, "FAILED-LAST") {
		t.Fatalf("LogTail missing the actual tail content: %q", tail)
	}
}

func TestObserve_LogTailFetchFailureIsBestEffort(t *testing.T) {
	f := newFakeGH(t)
	fx := basePRFixture()
	fx.prData(func(pr map[string]any) {
		commits := pr["commits"].(map[string]any)["nodes"].([]any)[0].(map[string]any)
		commit := commits["commit"].(map[string]any)
		roll := commit["statusCheckRollup"].(map[string]any)
		roll["contexts"].(map[string]any)["nodes"] = []any{
			map[string]any{
				"__typename": "CheckRun",
				"name":       "build",
				"status":     "COMPLETED",
				"conclusion": "FAILURE",
				"databaseId": float64(9001),
			},
		}
	})
	fx.install(t, f)
	// Job-log endpoint returns 500 — the observation must still come back
	// Fetched=true with a synthetic LogTail.
	f.on(http.MethodGet, "/repos/octocat/hello/actions/jobs/9001/logs", func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"message":"server exploded"}`, http.StatusInternalServerError)
	})
	p := newProviderForTest(t, f)

	obs, err := p.Observe(ctx(), fx.prURL())
	if err != nil {
		t.Fatalf("Observe: %v", err)
	}
	if !obs.Fetched {
		t.Fatalf("Fetched = false; log-fetch failures must not flip the whole observation")
	}
	if got := obs.Checks[0].LogTail; !strings.HasPrefix(got, "<log fetch failed:") {
		t.Fatalf("LogTail = %q; want a synthetic <log fetch failed:...> sentinel", got)
	}
}

// TestObserve_CIPaginationDegradesPassingToUnknown pins the safety
// guard for the GraphQL contexts pagination: when GitHub reports
// hasNextPage=true, a visible "all passing" set could be hiding a
// failure on the next page. The provider must degrade Passing /
// Pending / Unknown to CIUnknown so downstream code doesn't treat a
// possibly-broken PR as ready. A FAILING verdict from the visible
// page is still safe (and must NOT degrade).
func TestObserve_CIPaginationDegradesPassingToUnknown(t *testing.T) {
	f := newFakeGH(t)
	fx := basePRFixture()
	fx.prData(func(pr map[string]any) {
		commits := pr["commits"].(map[string]any)["nodes"].([]any)[0].(map[string]any)
		commit := commits["commit"].(map[string]any)
		roll := commit["statusCheckRollup"].(map[string]any)
		ctxs := roll["contexts"].(map[string]any)
		// One visible passing context, but hasNextPage=true so a
		// failure could be hiding in the unseen tail.
		ctxs["nodes"] = []any{
			map[string]any{"__typename": "CheckRun", "name": "build", "status": "COMPLETED", "conclusion": "SUCCESS"},
		}
		ctxs["pageInfo"] = map[string]any{"hasNextPage": true}
	})
	fx.install(t, f)
	p := newProviderForTest(t, f)

	obs, err := p.Observe(ctx(), fx.prURL())
	if err != nil {
		t.Fatalf("Observe: %v", err)
	}
	if obs.CI != domain.CIUnknown {
		t.Fatalf("CI = %q, want CIUnknown (hasNextPage must degrade passing)", obs.CI)
	}
}

func TestObserve_CIPaginationDoesNotMaskKnownFailure(t *testing.T) {
	f := newFakeGH(t)
	fx := basePRFixture()
	fx.prData(func(pr map[string]any) {
		commits := pr["commits"].(map[string]any)["nodes"].([]any)[0].(map[string]any)
		commit := commits["commit"].(map[string]any)
		roll := commit["statusCheckRollup"].(map[string]any)
		ctxs := roll["contexts"].(map[string]any)
		ctxs["nodes"] = []any{
			map[string]any{"__typename": "CheckRun", "name": "lint", "status": "COMPLETED", "conclusion": "FAILURE", "databaseId": float64(0)},
		}
		ctxs["pageInfo"] = map[string]any{"hasNextPage": true}
	})
	fx.install(t, f)
	p := newProviderForTest(t, f)

	obs, err := p.Observe(ctx(), fx.prURL())
	if err != nil {
		t.Fatalf("Observe: %v", err)
	}
	if obs.CI != domain.CIFailing {
		t.Fatalf("CI = %q, want CIFailing (a known failure on page 1 must NOT degrade)", obs.CI)
	}
}

// TestObserve_StatusContextLegacyHasNoLogTail pins that we do NOT try to
// fetch a job log for a legacy commit-status row (those have no Actions
// job ID, so /actions/jobs/0/logs would 404 if we let the path leak).
func TestObserve_StatusContextLegacyHasNoLogTail(t *testing.T) {
	f := newFakeGH(t)
	fx := basePRFixture()
	fx.prData(func(pr map[string]any) {
		commits := pr["commits"].(map[string]any)["nodes"].([]any)[0].(map[string]any)
		commit := commits["commit"].(map[string]any)
		roll := commit["statusCheckRollup"].(map[string]any)
		roll["contexts"].(map[string]any)["nodes"] = []any{
			map[string]any{"__typename": "StatusContext", "context": "ci/legacy", "state": "FAILURE", "targetUrl": "https://ci"},
		}
	})
	fx.install(t, f)
	p := newProviderForTest(t, f)

	obs, err := p.Observe(ctx(), fx.prURL())
	if err != nil {
		t.Fatalf("Observe: %v", err)
	}
	if obs.CI != domain.CIFailing {
		t.Fatalf("CI = %q, want failing", obs.CI)
	}
	if len(obs.Checks) != 1 {
		t.Fatalf("Checks = %#v", obs.Checks)
	}
	if obs.Checks[0].LogTail != "" {
		t.Fatalf("LogTail = %q; want empty (StatusContext has no job log)", obs.Checks[0].LogTail)
	}
	if f.callsTo(http.MethodGet, "/repos/octocat/hello/actions/jobs/0/logs") != 0 {
		t.Fatalf("unexpected attempt to fetch a /actions/jobs/0/logs URL")
	}
}
