package session

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
)

func TestClaimRowsFromSCMSnapshotsSessionReviewPolicy(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 8, 8, 12, 0, 0, 0, time.UTC)
	obs := ports.SCMObservation{
		PR: ports.SCMPRObservation{URL: "https://github.com/acme/repo/pull/7", Number: 7},
		Review: ports.SCMReviewObservation{
			Reviews: []ports.SCMReviewSummaryObservation{{ID: "r1", State: string(domain.ReviewChangesRequest), Body: "review body"}},
			Threads: []ports.SCMReviewThreadObservation{{ID: "t1", IsBot: true, Comments: []ports.SCMReviewCommentObservation{{ID: "c1", Author: "human", IsBot: false, Body: "inline comment"}}}},
		},
	}
	for _, autoInject := range []bool{false, true} {
		t.Run(fmt.Sprintf("auto_inject_%t", autoInject), func(t *testing.T) {
			_, _, reviews, _, comments := claimRowsFromSCM("mer-1", obs, ports.ReviewWriteReplace, now, domain.SessionRecord{AutoInjectReview: autoInject})
			if len(reviews) != 1 || reviews[0].AutoInjectReview != autoInject {
				t.Fatalf("reviews = %+v, want policy %t", reviews, autoInject)
			}
			if len(comments) != 1 || comments[0].AutoInjectReview != autoInject {
				t.Fatalf("comments = %+v, want policy %t", comments, autoInject)
			}
			if comments[0].IsBot {
				t.Fatalf("human comment in bot-started thread was persisted as bot-authored: %+v", comments[0])
			}
		})
	}
}

func TestClaimPRRejectsScratchProject(t *testing.T) {
	t.Parallel()

	st := newFakeStore()
	st.sessions["scratch-1"] = domain.SessionRecord{
		ID:        "scratch-1",
		ProjectID: "scratch",
		Kind:      domain.KindWorker,
		Metadata:  domain.SessionMetadata{WorkspacePath: "/ws/scratch-1"},
	}
	st.projects["scratch"] = domain.ProjectRecord{ID: "scratch", Kind: domain.ProjectKindScratch}
	svc := NewWithDeps(Deps{
		Store:     st,
		PRClaimer: &fakePRClaimer{},
		SCM: fakeSCM{
			obs: ports.SCMObservation{
				Fetched:  true,
				Provider: "github",
				Host:     "github.com",
				Repo:     "acme/repo",
				PR:       ports.SCMPRObservation{URL: "https://github.com/acme/repo/pull/7", Number: 7},
			},
		},
	})

	for _, ref := range []string{"https://github.com/acme/repo/pull/7", "7"} {
		t.Run(ref, func(t *testing.T) {
			_, err := svc.ClaimPR(context.Background(), "scratch-1", ref, ClaimPROptions{})
			if !errors.Is(err, ErrSessionNotClaimable) {
				t.Fatalf("ClaimPR scratch err = %v, want ErrSessionNotClaimable", err)
			}
		})
	}
}

func TestClaimPRMapsObserverAndStoreErrors(t *testing.T) {
	t.Parallel()

	st := newFakeStore()
	now := time.Date(2026, 6, 4, 12, 0, 0, 0, time.UTC)
	st.sessions["mer-1"] = domain.SessionRecord{ID: "mer-1", ProjectID: "mer", Kind: domain.KindWorker, Metadata: domain.SessionMetadata{WorkspacePath: "/ws"}}
	st.projects["mer"] = domain.ProjectRecord{ID: "mer", RepoOriginURL: "https://github.com/acme/repo"}

	cases := []struct {
		name string
		svc  *Service
		want error
	}{
		{"missing scm", NewWithDeps(Deps{Store: st}), ErrSCMUnavailable},
		{"not found error", NewWithDeps(Deps{Store: st, PRClaimer: &fakePRClaimer{}, SCM: fakeSCM{fetchErr: ports.ErrSCMNotFound}}), ErrPRNotFound},
		{"not found placeholder", NewWithDeps(Deps{Store: st, PRClaimer: &fakePRClaimer{}, SCM: fakeSCM{}}), ErrPRNotFound},
		{"closed", NewWithDeps(Deps{Store: st, PRClaimer: &fakePRClaimer{}, SCM: fakeSCM{obs: ports.SCMObservation{Fetched: true, Provider: "github", Host: "github.com", Repo: "acme/repo", PR: ports.SCMPRObservation{URL: "https://github.com/acme/repo/pull/7", Number: 7, Closed: true}}}}), ErrPRNotOpen},
		{"merged", NewWithDeps(Deps{Store: st, PRClaimer: &fakePRClaimer{}, SCM: fakeSCM{obs: ports.SCMObservation{Fetched: true, Provider: "github", Host: "github.com", Repo: "acme/repo", PR: ports.SCMPRObservation{URL: "https://github.com/acme/repo/pull/7", Number: 7, Merged: true}}}}), ErrPRNotOpen},
		{"draft merged", NewWithDeps(Deps{Store: st, PRClaimer: &fakePRClaimer{}, SCM: fakeSCM{obs: ports.SCMObservation{Fetched: true, Provider: "github", Host: "github.com", Repo: "acme/repo", PR: ports.SCMPRObservation{URL: "https://github.com/acme/repo/pull/7", Number: 7, Draft: true, Merged: true}}}}), ErrPRNotOpen},
		{"draft closed", NewWithDeps(Deps{Store: st, PRClaimer: &fakePRClaimer{}, SCM: fakeSCM{obs: ports.SCMObservation{Fetched: true, Provider: "github", Host: "github.com", Repo: "acme/repo", PR: ports.SCMPRObservation{URL: "https://github.com/acme/repo/pull/7", Number: 7, Draft: true, Closed: true}}}}), ErrPRNotOpen},
		{"active owner", NewWithDeps(Deps{Store: st, PRClaimer: &fakePRClaimer{err: ports.PRClaimedByActiveSessionError{Owner: "mer-2"}}, SCM: fakeSCM{obs: ports.SCMObservation{Fetched: true, Provider: "github", Host: "github.com", Repo: "acme/repo", PR: ports.SCMPRObservation{URL: "https://github.com/acme/repo/pull/7", Number: 7}}}}), ports.ErrPRClaimedByActiveSession},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := tc.svc.ClaimPR(context.Background(), "mer-1", "7", ClaimPROptions{AllowTakeover: false})
			if !errors.Is(err, tc.want) {
				t.Fatalf("err=%v, want %v", err, tc.want)
			}
		})
	}

	st.pr["mer-1"] = domain.PRFacts{URL: "https://github.com/acme/repo/pull/7", Number: 7, CI: domain.CIPassing, UpdatedAt: now}
	svc := NewWithDeps(Deps{Store: st, PRClaimer: &fakePRClaimer{out: errorFreeClaimOutcome{ports.ClaimOutcome{PreviousOwner: "mer-2"}}}, SCM: fakeSCM{obs: ports.SCMObservation{Fetched: true, Provider: "github", Host: "github.com", Repo: "acme/repo", PR: ports.SCMPRObservation{URL: "https://github.com/acme/repo/pull/7", Number: 7}}}})
	res, err := svc.ClaimPR(context.Background(), "mer-1", "7", ClaimPROptions{AllowTakeover: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.TakenOverFrom) != 1 || res.TakenOverFrom[0] != "mer-2" || len(res.PRs) != 1 || res.PRs[0].URL == "" {
		t.Fatalf("claim result = %+v", res)
	}
}

// TestClaimPRAllowsDraftPR pins the fix for #4171: a draft PR is open work and
// must be claimable, with the draft fact carried onto the persisted PR row and
// the returned read model rather than being rejected as PR_NOT_OPEN.
func TestClaimPRAllowsDraftPR(t *testing.T) {
	t.Parallel()

	st := newFakeStore()
	now := time.Date(2026, 8, 20, 12, 0, 0, 0, time.UTC)
	st.sessions["mer-1"] = domain.SessionRecord{ID: "mer-1", ProjectID: "mer", Kind: domain.KindWorker, Metadata: domain.SessionMetadata{WorkspacePath: "/ws"}}
	st.projects["mer"] = domain.ProjectRecord{ID: "mer", RepoOriginURL: "https://github.com/acme/repo"}
	// Stands in for the row the claimer would have written.
	st.pr["mer-1"] = domain.PRFacts{URL: "https://github.com/acme/repo/pull/7", Number: 7, Draft: true, CI: domain.CIPending, UpdatedAt: now}

	claimer := &fakePRClaimer{out: errorFreeClaimOutcome{ports.ClaimOutcome{}}}
	svc := NewWithDeps(Deps{
		Store:     st,
		PRClaimer: claimer,
		SCM: fakeSCM{obs: ports.SCMObservation{
			Fetched:  true,
			Provider: "github",
			Host:     "github.com",
			Repo:     "acme/repo",
			PR:       ports.SCMPRObservation{URL: "https://github.com/acme/repo/pull/7", Number: 7, Draft: true},
		}},
	})

	res, err := svc.ClaimPR(context.Background(), "mer-1", "7", ClaimPROptions{})
	if err != nil {
		t.Fatalf("claim draft PR: %v", err)
	}
	if !claimer.called {
		t.Fatal("ClaimPR was not called for a draft PR")
	}
	if !claimer.gotPR.Draft || claimer.gotPR.Merged || claimer.gotPR.Closed {
		t.Fatalf("persisted PR = %+v, want draft preserved and not merged/closed", claimer.gotPR)
	}
	if len(res.PRs) != 1 || res.PRs[0].URL != "https://github.com/acme/repo/pull/7" || !res.PRs[0].Draft {
		t.Fatalf("claim result = %+v, want the draft PR", res.PRs)
	}
}

// A session that already produced artifacts must flip to pr OutputType as
// soon as a PR is claimed, not on the next artifact-output poll tick — the
// same immediacy claiming a PR always had before OutputType was persisted.
func TestClaimPRReconcilesOutputTypeImmediately(t *testing.T) {
	t.Parallel()

	st := newFakeStore()
	st.sessions["mer-1"] = domain.SessionRecord{
		ID: "mer-1", ProjectID: "mer", Kind: domain.KindWorker,
		Metadata:   domain.SessionMetadata{WorkspacePath: "/ws"},
		OutputType: domain.SessionOutputArtifact,
	}
	st.projects["mer"] = domain.ProjectRecord{ID: "mer", RepoOriginURL: "https://github.com/acme/repo"}
	st.pr["mer-1"] = domain.PRFacts{URL: "https://github.com/acme/repo/pull/7", Number: 7, CI: domain.CIPending}

	reconciler := &fakeOutputTypeReconciler{}
	svc := NewWithDeps(Deps{
		Store:     st,
		PRClaimer: &fakePRClaimer{out: errorFreeClaimOutcome{ports.ClaimOutcome{}}},
		SCM: fakeSCM{obs: ports.SCMObservation{
			Fetched: true, Provider: "github", Host: "github.com", Repo: "acme/repo",
			PR: ports.SCMPRObservation{URL: "https://github.com/acme/repo/pull/7", Number: 7},
		}},
		OutputTypeReconciler: reconciler,
	})

	if _, err := svc.ClaimPR(context.Background(), "mer-1", "7", ClaimPROptions{}); err != nil {
		t.Fatalf("claim PR: %v", err)
	}
	if len(reconciler.reconciled) != 1 || reconciler.reconciled[0] != "mer-1" {
		t.Fatalf("reconciled = %v, want [mer-1]", reconciler.reconciled)
	}
}

// A reconcile failure must not fail an otherwise-successful claim: the
// artifact-output poller still corrects OutputType on its next tick.
func TestClaimPRSucceedsWhenOutputTypeReconcileFails(t *testing.T) {
	t.Parallel()

	st := newFakeStore()
	st.sessions["mer-1"] = domain.SessionRecord{ID: "mer-1", ProjectID: "mer", Kind: domain.KindWorker, Metadata: domain.SessionMetadata{WorkspacePath: "/ws"}}
	st.projects["mer"] = domain.ProjectRecord{ID: "mer", RepoOriginURL: "https://github.com/acme/repo"}
	st.pr["mer-1"] = domain.PRFacts{URL: "https://github.com/acme/repo/pull/7", Number: 7, CI: domain.CIPending}

	svc := NewWithDeps(Deps{
		Store:     st,
		PRClaimer: &fakePRClaimer{out: errorFreeClaimOutcome{ports.ClaimOutcome{}}},
		SCM: fakeSCM{obs: ports.SCMObservation{
			Fetched: true, Provider: "github", Host: "github.com", Repo: "acme/repo",
			PR: ports.SCMPRObservation{URL: "https://github.com/acme/repo/pull/7", Number: 7},
		}},
		OutputTypeReconciler: &fakeOutputTypeReconciler{err: errors.New("boom")},
	})

	if _, err := svc.ClaimPR(context.Background(), "mer-1", "7", ClaimPROptions{}); err != nil {
		t.Fatalf("claim PR should succeed despite reconcile failure: %v", err)
	}
}

func TestClaimPRGitLabMR(t *testing.T) {
	t.Parallel()

	st := newFakeStore()
	st.sessions["gl-1"] = domain.SessionRecord{ID: "gl-1", ProjectID: "gl", Kind: domain.KindWorker, Metadata: domain.SessionMetadata{WorkspacePath: "/ws"}}
	st.projects["gl"] = domain.ProjectRecord{ID: "gl", RepoOriginURL: "https://gitlab.com/castai/ctxd"}
	st.pr["gl-1"] = domain.PRFacts{URL: "https://gitlab.com/castai/ctxd/-/merge_requests/9", Number: 9, CI: domain.CIPassing, UpdatedAt: time.Date(2026, 6, 4, 12, 0, 0, 0, time.UTC)}

	obs := ports.SCMObservation{
		Fetched:  true,
		Provider: "gitlab",
		Host:     "gitlab.com",
		Repo:     "castai/ctxd",
		PR:       ports.SCMPRObservation{URL: "https://gitlab.com/castai/ctxd/-/merge_requests/9", Number: 9},
	}
	svc := NewWithDeps(Deps{Store: st, PRClaimer: &fakePRClaimer{out: errorFreeClaimOutcome{ports.ClaimOutcome{}}}, SCM: fakeSCM{obs: obs}})
	res, err := svc.ClaimPR(context.Background(), "gl-1", "https://gitlab.com/castai/ctxd/-/merge_requests/9", ClaimPROptions{AllowTakeover: true})
	if err != nil {
		t.Fatalf("claim gitlab MR: %v", err)
	}
	if len(res.PRs) != 1 || res.PRs[0].URL != "https://gitlab.com/castai/ctxd/-/merge_requests/9" {
		t.Fatalf("claim result = %+v", res)
	}
}

func TestClaimPRReviewFetchFailureProceedsWithPreserve(t *testing.T) {
	t.Parallel()

	st := newFakeStore()
	st.sessions["mer-1"] = domain.SessionRecord{ID: "mer-1", ProjectID: "mer", Kind: domain.KindWorker, Metadata: domain.SessionMetadata{WorkspacePath: "/ws"}}
	st.projects["mer"] = domain.ProjectRecord{ID: "mer", RepoOriginURL: "https://github.com/acme/repo"}
	st.pr["mer-1"] = domain.PRFacts{URL: "https://github.com/acme/repo/pull/7", Number: 7, CI: domain.CIPassing, UpdatedAt: time.Date(2026, 6, 4, 12, 0, 0, 0, time.UTC)}
	obs := ports.SCMObservation{
		Fetched:  true,
		Provider: "github",
		Host:     "github.com",
		Repo:     "acme/repo",
		PR:       ports.SCMPRObservation{URL: "https://github.com/acme/repo/pull/7", Number: 7},
	}
	claimer := &fakePRClaimer{out: errorFreeClaimOutcome{ports.ClaimOutcome{}}}
	svc := NewWithDeps(Deps{
		Store:     st,
		PRClaimer: claimer,
		SCM: fakeSCM{
			obs:       obs,
			reviewErr: errors.New("review API down"),
		},
	})
	res, err := svc.ClaimPR(context.Background(), "mer-1", "7", ClaimPROptions{})
	if err != nil {
		t.Fatalf("claim should succeed when FetchReviewThreads fails: %v", err)
	}
	if !claimer.called {
		t.Fatalf("ClaimPR was not called")
	}
	if claimer.gotMode != ports.ReviewWritePreserve {
		t.Fatalf("review mode = %v, want ReviewWritePreserve", claimer.gotMode)
	}
	if len(claimer.gotThreads) != 0 {
		t.Fatalf("no threads should be persisted on fetch failure, got %#v", claimer.gotThreads)
	}
	if len(res.PRs) != 1 || res.PRs[0].URL != "https://github.com/acme/repo/pull/7" {
		t.Fatalf("claim result = %+v", res)
	}
}

func TestClaimPRReviewFetchNotFoundErrors(t *testing.T) {
	t.Parallel()

	st := newFakeStore()
	st.sessions["mer-1"] = domain.SessionRecord{ID: "mer-1", ProjectID: "mer", Kind: domain.KindWorker, Metadata: domain.SessionMetadata{WorkspacePath: "/ws"}}
	st.projects["mer"] = domain.ProjectRecord{ID: "mer", RepoOriginURL: "https://github.com/acme/repo"}
	obs := ports.SCMObservation{
		Fetched:  true,
		Provider: "github",
		Host:     "github.com",
		Repo:     "acme/repo",
		PR:       ports.SCMPRObservation{URL: "https://github.com/acme/repo/pull/7", Number: 7},
	}
	claimer := &fakePRClaimer{out: errorFreeClaimOutcome{ports.ClaimOutcome{}}}
	svc := NewWithDeps(Deps{
		Store:     st,
		PRClaimer: claimer,
		SCM: fakeSCM{
			obs:       obs,
			reviewErr: ports.ErrSCMNotFound,
		},
	})
	_, err := svc.ClaimPR(context.Background(), "mer-1", "7", ClaimPROptions{})
	if !errors.Is(err, ErrPRNotFound) {
		t.Fatalf("err = %v, want ErrPRNotFound", err)
	}
	if claimer.called {
		t.Fatalf("ClaimPR should not be called when PR was deleted")
	}
}

func TestNormalizePRRefGitLab(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name       string
		ref        string
		repoOrigin string
		wantURL    string
		wantNum    int
		wantErr    bool
	}{
		{
			name:       "gitlab MR URL",
			ref:        "https://gitlab.com/castai/ctxd/-/merge_requests/9",
			repoOrigin: "https://gitlab.com/castai/ctxd",
			wantURL:    "https://gitlab.com/castai/ctxd/-/merge_requests/9",
			wantNum:    9,
		},
		{
			name:       "gitlab MR URL with nested groups",
			ref:        "https://gitlab.com/group/subgroup/repo/-/merge_requests/42",
			repoOrigin: "https://gitlab.com/group/subgroup/repo",
			wantURL:    "https://gitlab.com/group/subgroup/repo/-/merge_requests/42",
			wantNum:    42,
		},
		{
			name:       "numeric ref with gitlab repo",
			ref:        "9",
			repoOrigin: "https://gitlab.com/castai/ctxd",
			wantURL:    "https://gitlab.com/castai/ctxd/-/merge_requests/9",
			wantNum:    9,
		},
		{
			name:       "github PR URL unchanged",
			ref:        "https://github.com/owner/repo/pull/42",
			repoOrigin: "https://github.com/owner/repo",
			wantURL:    "https://github.com/owner/repo/pull/42",
			wantNum:    42,
		},
		{
			name:       "numeric ref with github repo unchanged",
			ref:        "7",
			repoOrigin: "https://github.com/acme/repo",
			wantURL:    "https://github.com/acme/repo/pull/7",
			wantNum:    7,
		},
		{
			name:       "invalid URL",
			ref:        "https://example.com/foo",
			repoOrigin: "",
			wantErr:    true,
		},
		{
			name:       "empty ref",
			ref:        "",
			repoOrigin: "",
			wantErr:    true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			url, n, err := normalizePRRef(tc.ref, tc.repoOrigin)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error, got url=%s n=%d", url, n)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if url != tc.wantURL || n != tc.wantNum {
				t.Fatalf("got url=%s n=%d, want url=%s n=%d", url, n, tc.wantURL, tc.wantNum)
			}
		})
	}
}

func TestRequireSameRepoGitLab(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name       string
		prURL      string
		repoOrigin string
		wantErr    error
	}{
		{"matching gitlab", "https://gitlab.com/castai/ctxd/-/merge_requests/9", "https://gitlab.com/castai/ctxd", nil},
		{"matching github", "https://github.com/owner/repo/pull/42", "https://github.com/owner/repo", nil},
		{"renamed repo, old PR url", "https://github.com/justvibedev/tallpine-dev/pull/7", "https://github.com/justvibedev/tallpine-dev.git", nil},
		{"renamed repo, new PR url", "https://github.com/justvibedev/tallpine-dev/pull/7", "https://github.com/justvibedev/tallpine-dev.git", nil},
		{"renamed repo, other owner", "https://github.com/other/aox/pull/7", "https://github.com/justvibedev/tallpine-dev.git", ErrProjectMismatch},
		{"empty origin rejects", "https://gitlab.com/castai/ctxd/-/merge_requests/9", "", ErrProjectMismatch},
		{"mismatch", "https://gitlab.com/castai/ctxd/-/merge_requests/9", "https://github.com/other/repo", ErrProjectMismatch},
		{"gitlab mismatch repo", "https://gitlab.com/castai/ctxd/-/merge_requests/9", "https://gitlab.com/other/repo", ErrProjectMismatch},
		// Cross-provider mismatch: same owner/repo name on GitHub and GitLab
		// must not validate
		{"cross-provider github origin vs gitlab mr", "https://gitlab.com/owner/repo/-/merge_requests/1", "https://github.com/owner/repo.git", ErrProjectMismatch},
		{"cross-provider gitlab origin vs github pr", "https://github.com/owner/repo/pull/1", "https://gitlab.com/owner/repo.git", ErrProjectMismatch},
		// Cross-host mismatch: gitlab.com origin vs self-managed gitlab MR
		// must not validate even though both are GitLab
		{"cross-host gitlab.com origin vs self-managed mr", "https://gitlab.mycompany.com/owner/repo/-/merge_requests/1", "https://gitlab.com/owner/repo.git", ErrProjectMismatch},
		{"matching self-managed gitlab", "https://gitlab.mycompany.com/eng/team/-/merge_requests/3", "https://gitlab.mycompany.com/eng/team.git", nil},
		// Nested namespaces must match end-to-end
		{"matching nested namespace gitlab", "https://gitlab.com/group/subgroup/repo/-/merge_requests/5", "https://gitlab.com/group/subgroup/repo.git", nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := requireSameRepo(tc.prURL, tc.repoOrigin)
			if tc.wantErr == nil {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("err=%v, want %v", err, tc.wantErr)
			}
		})
	}
}

func TestScmRepoForClaimGitLab(t *testing.T) {
	t.Parallel()

	// The SCM target comes from the claimed URL, including its provider.
	repo, err := scmRepoForClaim("https://gitlab.com/castai/ctxd/-/merge_requests/9")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if repo.Provider != "gitlab" || repo.Host != "gitlab.com" || repo.Owner != "castai" || repo.Name != "ctxd" {
		t.Fatalf("repo = %+v", repo)
	}
}

func TestListPRsOrdersActiveBeforeClosedThenUpdatedDesc(t *testing.T) {
	t.Parallel()

	st := newFakeStore()
	st.sessions["mer-1"] = domain.SessionRecord{ID: "mer-1", ProjectID: "mer", Kind: domain.KindWorker}
	now := time.Date(2026, 6, 4, 12, 0, 0, 0, time.UTC)
	st.pr = map[domain.SessionID]domain.PRFacts{}
	stList := &multiPRFakeStore{fakeStore: st, prs: []domain.PullRequest{
		{URL: "closed-new", SessionID: "mer-1", Number: 1, Closed: true, UpdatedAt: now.Add(2 * time.Hour)},
		{URL: "open-old", SessionID: "mer-1", Number: 2, UpdatedAt: now},
		{URL: "open-new", SessionID: "mer-1", Number: 3, UpdatedAt: now.Add(time.Hour)},
	}}
	got, err := (&Service{store: stList}).ListPRs(context.Background(), "mer-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got[0].URL != "open-new" || got[1].URL != "open-old" || got[2].URL != "closed-new" {
		t.Fatalf("order = %+v", got)
	}
}

func TestListPRListingKeepsExternalReportsLinkedAndDedupesTracked(t *testing.T) {
	t.Parallel()

	st := newFakeStore()
	st.sessions["mer-1"] = domain.SessionRecord{ID: "mer-1", ProjectID: "mer", Kind: domain.KindWorker}
	st.prs["mer-1"] = []domain.PullRequest{{
		URL: "https://github.com/acme/app/pull/7", SessionID: "mer-1", Number: 7,
		CI: domain.CIUnknown, Review: domain.ReviewNone, Mergeability: domain.MergeUnknown,
		UpdatedAt: time.Now().UTC(),
	}}
	st.reportedPRURLs["mer-1"] = []string{
		"https://www.github.com/ACME/App/pull/007", // tracked through existing SCM facts
		"https://gitlab.com/release/notes/-/merge_requests/9",
		"https://gitlab.com/release/notes/-/merge_requests/9", // report retry
	}
	got, err := (&Service{store: st}).ListPRListing(context.Background(), "mer-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Tracked) != 1 || len(got.Linked) != 1 || got.Linked[0].URL != "https://gitlab.com/release/notes/-/merge_requests/9" {
		t.Fatalf("listing = %+v", got)
	}
}
