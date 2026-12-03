package store_test

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
)

func TestPRCRUD(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	seedProject(t, s, "mer")
	r, _ := s.CreateSession(ctx, sampleRecord("mer"))
	now := time.Now().UTC().Truncate(time.Second)

	pr := domain.PullRequest{
		URL: "https://gh/pr/1", SessionID: r.ID, Number: 1,
		Review: domain.ReviewRequired, CI: domain.CIFailing, Mergeability: domain.MergeBlocked, UpdatedAt: now, StateChangedAt: now,
		AutoInjectCI: true,
	}
	if err := s.WritePR(ctx, pr, nil, nil); err != nil {
		t.Fatal(err)
	}
	got, ok, err := s.GetPR(ctx, pr.URL)
	if err != nil || !ok || !reflect.DeepEqual(got, pr) {
		t.Fatalf("get pr: ok=%v err=%v got=%+v", ok, err, got)
	}
	if list, _ := s.ListPRsBySession(ctx, r.ID); len(list) != 1 {
		t.Fatalf("list prs = %d, want 1", len(list))
	}
}

func TestMarkPRMergedPreservesObservedFactsAndEmitsCDC(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	seedProject(t, s, "mer")
	r, _ := s.CreateSession(ctx, sampleRecord("mer"))
	now := time.Now().UTC().Truncate(time.Second)
	pr := domain.PullRequest{
		URL: "https://github.com/acme/repo/pull/7", SessionID: r.ID, Number: 7,
		CI: domain.CIPassing, Review: domain.ReviewApproved, Mergeability: domain.MergeMergeable,
		Provider: "github", Host: "github.com", Repo: "acme/repo", ProviderID: "provider-pr-7",
		SourceBranch: "feature", TargetBranch: "main", HeadSHA: "head-sha", Title: "keep this title",
		MetadataHash: "metadata-v1", CIHash: "ci-v1", ReviewHash: "review-v1",
		UpdatedAt: now, StateChangedAt: now, ObservedAt: now,
	}
	if err := s.WriteSCMObservation(ctx, pr, nil, nil, nil, nil, ports.ReviewWritePreserve); err != nil {
		t.Fatal(err)
	}
	base, err := s.LatestSeq(ctx)
	if err != nil {
		t.Fatal(err)
	}

	mergedAt := now.Add(time.Minute)
	if err := s.MarkPRMerged(ctx, pr.URL, "merge-sha", mergedAt); err != nil {
		t.Fatal(err)
	}

	got, found, err := s.GetPR(ctx, pr.URL)
	if err != nil || !found {
		t.Fatalf("get merged pr: found=%v err=%v", found, err)
	}
	if !got.Merged || got.Draft || got.Closed || got.MergeCommitSHA != "merge-sha" {
		t.Fatalf("merge state = merged:%v draft:%v closed:%v sha:%q", got.Merged, got.Draft, got.Closed, got.MergeCommitSHA)
	}
	if !got.StateChangedAt.Equal(mergedAt) || !got.UpdatedAt.Equal(mergedAt) || !got.ObservedAt.Equal(mergedAt) {
		t.Fatalf("merge timestamps = state:%s updated:%s observed:%s, want %s", got.StateChangedAt, got.UpdatedAt, got.ObservedAt, mergedAt)
	}
	if got.Title != pr.Title || got.HeadSHA != pr.HeadSHA || got.CI != pr.CI || got.Review != pr.Review || got.Mergeability != pr.Mergeability ||
		got.MetadataHash != pr.MetadataHash || got.CIHash != pr.CIHash || got.ReviewHash != pr.ReviewHash {
		t.Fatalf("mark merged replaced observed facts: got=%+v want preserved=%+v", got, pr)
	}

	events, err := s.EventsAfter(ctx, base, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 || string(events[0].Type) != "pr_updated" {
		t.Fatalf("merge events = %+v, want one pr_updated", events)
	}
	var payload map[string]any
	if err := json.Unmarshal(events[0].Payload, &payload); err != nil {
		t.Fatal(err)
	}
	if payload["url"] != pr.URL || payload["state"] != "merged" {
		t.Fatalf("merge event payload = %#v", payload)
	}

	// A provider poll may have fetched the old open state before the merge
	// completed and reach SQLite afterward. That stale observation must not
	// regress the authoritative merge result.
	if err := s.WriteSCMObservation(ctx, pr, nil, nil, nil, nil, ports.ReviewWritePreserve); err != nil {
		t.Fatal(err)
	}
	got, found, err = s.GetPR(ctx, pr.URL)
	if err != nil || !found {
		t.Fatalf("get merged pr after stale observation: found=%v err=%v", found, err)
	}
	if !got.Merged || got.Draft || got.Closed || got.MergeCommitSHA != "merge-sha" || !got.StateChangedAt.Equal(mergedAt) || !got.UpdatedAt.Equal(mergedAt) || !got.ObservedAt.Equal(mergedAt) {
		t.Fatalf("stale observation regressed merged state: %+v", got)
	}
}

func TestGetPRByNumberPrefersActiveRow(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	seedProject(t, s, "mer")
	r, _ := s.CreateSession(ctx, sampleRecord("mer"))
	now := time.Now().UTC().Truncate(time.Second)
	closed := domain.PullRequest{
		URL: "https://github.com/acme/closed/pull/7", SessionID: r.ID, Number: 7,
		Closed: true, UpdatedAt: now.Add(time.Minute), StateChangedAt: now.Add(time.Minute),
	}
	active := domain.PullRequest{
		URL: "https://github.com/acme/active/pull/7", SessionID: r.ID, Number: 7,
		UpdatedAt: now, StateChangedAt: now,
	}
	if err := s.WritePR(ctx, closed, nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := s.WritePR(ctx, active, nil, nil); err != nil {
		t.Fatal(err)
	}
	got, ok, err := s.GetPRByNumber(ctx, 7)
	if err != nil || !ok {
		t.Fatalf("GetPRByNumber: ok=%v err=%v", ok, err)
	}
	if got.URL != active.URL {
		t.Fatalf("selected %q, want active %q", got.URL, active.URL)
	}
}

func TestWriteSCMObservationPersistsAuthorAvatarURL(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	seedProject(t, s, "mer")
	r, _ := s.CreateSession(ctx, sampleRecord("mer"))
	pr := domain.PullRequest{
		URL:             "https://github.com/o/r/pull/1",
		SessionID:       r.ID,
		Number:          1,
		Author:          "octocat",
		AuthorAvatarURL: "https://avatars.githubusercontent.com/u/583231?v=4",
		UpdatedAt:       time.Now().UTC().Truncate(time.Second),
	}

	if err := s.WriteSCMObservation(ctx, pr, nil, nil, nil, nil, ports.ReviewWritePreserve); err != nil {
		t.Fatal(err)
	}
	got, ok, err := s.GetPR(ctx, pr.URL)
	if err != nil || !ok {
		t.Fatalf("get pr: ok=%v err=%v", ok, err)
	}
	if got.Author != pr.Author || got.AuthorAvatarURL != pr.AuthorAvatarURL {
		t.Fatalf("author = %q avatar = %q", got.Author, got.AuthorAvatarURL)
	}
}

func TestPRAutoInjectCITracksSessionPolicyChanges(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	seedProject(t, s, "mer")
	owner, _ := s.CreateSession(ctx, sampleRecord("mer"))
	now := time.Now().UTC().Truncate(time.Second)
	first := domain.PullRequest{URL: "https://github.com/o/r/pull/1", SessionID: owner.ID, Number: 1, CI: domain.CIFailing, UpdatedAt: now}

	if err := s.WritePR(ctx, first, nil, nil); err != nil {
		t.Fatal(err)
	}
	got, found, err := s.GetPR(ctx, first.URL)
	if err != nil || !found || !got.AutoInjectCI {
		t.Fatalf("new PR policy = found:%v err:%v value:%v, want enabled", found, err, got.AutoInjectCI)
	}

	base, _ := s.LatestSeq(ctx)
	changedAt := now.Add(time.Minute)
	ok, err := s.SetSessionAutoInjectCI(ctx, owner.ID, false, changedAt)
	if err != nil || !ok {
		t.Fatalf("disable session CI policy: ok=%v err=%v", ok, err)
	}
	session, found, err := s.GetSession(ctx, owner.ID)
	if err != nil || !found || session.AutoInjectCI {
		t.Fatalf("disabled session policy = found:%v err:%v session:%+v", found, err, session)
	}

	events, err := s.EventsAfter(ctx, base, 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 2 {
		t.Fatalf("policy change events = %+v, want session and PR updates", events)
	}
	var sessionPayload []byte
	for i := range events {
		if string(events[i].Type) == "session_updated" {
			sessionPayload = events[i].Payload
			break
		}
	}
	if sessionPayload == nil {
		t.Fatalf("policy change events = %+v, want session_updated", events)
	}
	var payload map[string]any
	if err := json.Unmarshal(sessionPayload, &payload); err != nil {
		t.Fatal(err)
	}
	if enabled, ok := payload["autoInjectCI"].(bool); !ok || enabled {
		t.Fatalf("autoInjectCI payload = %#v, want false", payload["autoInjectCI"])
	}

	// Re-observing the first PR after changing the session policy must preserve
	// the currently selected policy.
	first.UpdatedAt = changedAt.Add(time.Minute)
	if err := s.WritePR(ctx, first, nil, nil); err != nil {
		t.Fatal(err)
	}
	got, _, _ = s.GetPR(ctx, first.URL)
	if got.AutoInjectCI {
		t.Fatal("session toggle did not rewrite the first PR's enabled policy")
	}

	second := domain.PullRequest{URL: "https://github.com/o/r/pull/2", SessionID: owner.ID, Number: 2, UpdatedAt: changedAt}
	if err := s.WritePR(ctx, second, nil, nil); err != nil {
		t.Fatal(err)
	}
	got, _, _ = s.GetPR(ctx, second.URL)
	if got.AutoInjectCI {
		t.Fatal("PR created while disabled did not inherit the disabled session policy")
	}

	if ok, err := s.SetSessionAutoInjectCI(ctx, owner.ID, true, changedAt.Add(time.Minute)); err != nil || !ok {
		t.Fatalf("enable session CI policy: ok=%v err=%v", ok, err)
	}
	second.UpdatedAt = changedAt.Add(2 * time.Minute)
	if err := s.WritePR(ctx, second, nil, nil); err != nil {
		t.Fatal(err)
	}
	got, _, _ = s.GetPR(ctx, second.URL)
	if !got.AutoInjectCI {
		t.Fatal("later session enable did not rewrite the second PR's disabled policy")
	}
}

func TestWritePRRejectsSessionReassignment(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	seedProject(t, s, "mer")
	first, _ := s.CreateSession(ctx, sampleRecord("mer"))
	second, _ := s.CreateSession(ctx, sampleRecord("mer"))
	now := time.Now().UTC().Truncate(time.Second)

	pr := domain.PullRequest{URL: "https://gh/pr/1", SessionID: first.ID, Number: 1, UpdatedAt: now}
	if err := s.WritePR(ctx, pr, nil, nil); err != nil {
		t.Fatal(err)
	}
	pr.SessionID = second.ID
	if err := s.WritePR(ctx, pr, nil, nil); err == nil {
		t.Fatal("expected reassignment to fail")
	}
	got, ok, err := s.GetPR(ctx, pr.URL)
	if err != nil || !ok {
		t.Fatalf("get pr: ok=%v err=%v", ok, err)
	}
	if got.SessionID != first.ID {
		t.Fatalf("pr moved to %s, want %s", got.SessionID, first.ID)
	}
}

func TestDisplayPRFactsPrefersActivePR(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	seedProject(t, s, "mer")
	r, _ := s.CreateSession(ctx, sampleRecord("mer"))
	now := time.Now().UTC().Truncate(time.Second)

	if err := s.WritePR(ctx, domain.PullRequest{URL: "closed", SessionID: r.ID, Number: 1, Closed: true, UpdatedAt: now.Add(time.Minute)}, nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := s.WritePR(ctx, domain.PullRequest{URL: "open", SessionID: r.ID, Number: 2, CI: domain.CIFailing, UpdatedAt: now}, nil, nil); err != nil {
		t.Fatal(err)
	}
	got, ok, err := s.GetDisplayPRFactsForSession(ctx, r.ID)
	if err != nil || !ok {
		t.Fatalf("display pr: ok=%v err=%v", ok, err)
	}
	if got.URL != "open" || got.CI != domain.CIFailing {
		t.Fatalf("display pr = %+v", got)
	}
}

func TestPRCommentsReplace(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	seedProject(t, s, "mer")
	r, _ := s.CreateSession(ctx, sampleRecord("mer"))
	now := time.Now().UTC().Truncate(time.Second)
	_ = s.WritePR(ctx, domain.PullRequest{URL: "pr1", SessionID: r.ID, UpdatedAt: now}, nil, []domain.PullRequestComment{
		{ID: "c1", Author: "a", File: "a.go", Line: 1, Body: "nit", CreatedAt: now},
		{ID: "c2", Author: "b", File: "b.go", Line: 2, Body: "bug", Resolved: true, CreatedAt: now.Add(time.Second)},
	})
	if list, _ := s.ListPRComments(ctx, "pr1"); len(list) != 2 {
		t.Fatalf("comments = %d, want 2", len(list))
	}
	// replace with a smaller set drops the rest.
	_ = s.WritePR(ctx, domain.PullRequest{URL: "pr1", SessionID: r.ID, UpdatedAt: now}, nil, []domain.PullRequestComment{{ID: "c1", Body: "x", CreatedAt: now}})
	if list, _ := s.ListPRComments(ctx, "pr1"); len(list) != 1 {
		t.Fatalf("after replace, comments = %d, want 1", len(list))
	}
}

func TestMarkPRCommentResolved(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	seedProject(t, s, "mer")
	r, _ := s.CreateSession(ctx, sampleRecord("mer"))
	now := time.Now().UTC().Truncate(time.Second)
	pr := domain.PullRequest{URL: "pr1", SessionID: r.ID, UpdatedAt: now}
	if err := s.WritePR(ctx, pr, nil, []domain.PullRequestComment{
		{ID: "c1", Author: "a", Body: "nit", URL: "comment-1", CreatedAt: now},
	}); err != nil {
		t.Fatal(err)
	}

	updated, err := s.MarkPRCommentResolved(ctx, "pr1", "c1")
	if err != nil {
		t.Fatal(err)
	}
	if !updated {
		t.Fatal("MarkPRCommentResolved updated = false, want true")
	}
	comments, err := s.ListPRComments(ctx, "pr1")
	if err != nil {
		t.Fatal(err)
	}
	if len(comments) != 1 || !comments[0].Resolved {
		t.Fatalf("comments = %+v, want c1 resolved", comments)
	}

	updated, err = s.MarkPRCommentResolved(ctx, "pr1", "missing")
	if err != nil {
		t.Fatal(err)
	}
	if updated {
		t.Fatal("MarkPRCommentResolved missing updated = true, want false")
	}
}

func TestMarkPRReviewThreadResolved(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	seedProject(t, s, "mer")
	r, _ := s.CreateSession(ctx, sampleRecord("mer"))
	now := time.Now().UTC().Truncate(time.Second)
	pr := domain.PullRequest{URL: "https://github.com/o/r/pull/1", SessionID: r.ID, Number: 1, UpdatedAt: now}
	if err := s.WriteSCMObservation(ctx, pr, nil, nil,
		[]domain.PullRequestReviewThread{
			{ThreadID: "thread-1", UpdatedAt: now},
			{ThreadID: "thread-2", UpdatedAt: now},
		},
		[]domain.PullRequestComment{
			{ID: "comment-1", ThreadID: "thread-1", Body: "fix", CreatedAt: now},
			{ID: "comment-2", ThreadID: "thread-2", Body: "keep", CreatedAt: now},
		}, ports.ReviewWriteReplace); err != nil {
		t.Fatal(err)
	}

	if err := s.MarkPRReviewThreadResolved(ctx, pr.URL, "thread-1"); err != nil {
		t.Fatal(err)
	}
	threads, err := s.ListPRReviewThreads(ctx, pr.URL)
	if err != nil {
		t.Fatal(err)
	}
	comments, err := s.ListPRComments(ctx, pr.URL)
	if err != nil {
		t.Fatal(err)
	}
	if len(threads) != 2 || !threads[0].Resolved || threads[1].Resolved {
		t.Fatalf("threads = %+v, want only thread-1 resolved", threads)
	}
	if len(comments) != 2 || !comments[0].Resolved || comments[1].Resolved {
		t.Fatalf("comments = %+v, want only comment-1 resolved", comments)
	}
}

func TestWriteSCMObservationPersistsMetadataChecksReviewsAndComments(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	seedProject(t, s, "mer")
	r, _ := s.CreateSession(ctx, sampleRecord("mer"))
	now := time.Now().UTC().Truncate(time.Second)

	pr := domain.PullRequest{
		URL: "https://github.com/o/r/pull/1", SessionID: r.ID, Number: 1,
		Provider: "github", Host: "github.com", Repo: "o/r",
		SourceBranch: "feat/75", TargetBranch: "main", HeadSHA: "h1",
		Title: "SCM observer", Additions: 10, Deletions: 2, ChangedFiles: 3,
		Author: "dev", BaseSHA: "b1", MergeCommitSHA: "m1",
		ProviderState: "OPEN", ProviderMergeable: "MERGEABLE", ProviderMergeStateStatus: "CLEAN",
		HTMLURL: "https://github.com/o/r/pull/1",
		CI:      domain.CIFailing, Review: domain.ReviewChangesRequest, Mergeability: domain.MergeBlocked,
		MetadataHash: "mh", CIHash: "ch", ReviewHash: "rh",
		UpdatedAt: now, ObservedAt: now, CIObservedAt: now, ReviewObservedAt: now,
	}
	checks := []domain.PullRequestCheck{{Name: "build", CommitHash: "h1", Status: domain.PRCheckFailed, Conclusion: "failure", URL: "ci", Details: "99", LogTail: "boom", CreatedAt: now}}
	reviews := []domain.PullRequestReview{{ID: "review-1", Author: "reviewer", State: domain.ReviewChangesRequest, URL: "https://github.com/o/r/pull/1#pullrequestreview-1", Body: "please fix the nil check", TargetSHA: "h1", SubmittedAt: now, AutoInjectReview: false}}
	threads := []domain.PullRequestReviewThread{{ThreadID: "t1", Path: "main.go", Line: 7, SemanticHash: "th", UpdatedAt: now}}
	comments := []domain.PullRequestComment{{ThreadID: "t1", ReviewID: "4876751117", ID: "c1", Author: "reviewer", File: "main.go", Line: 7, Body: "fix", URL: "comment", CreatedAt: now, AutoInjectReview: false}}

	if err := s.WriteSCMObservation(ctx, pr, checks, reviews, threads, comments, ports.ReviewWriteReplace); err != nil {
		t.Fatal(err)
	}
	got, ok, err := s.GetPR(ctx, pr.URL)
	if err != nil || !ok {
		t.Fatalf("get pr: ok=%v err=%v", ok, err)
	}
	if got.Provider != "github" || got.HeadSHA != "h1" || got.MetadataHash != "mh" || got.CIHash != "ch" || got.ReviewHash != "rh" {
		t.Fatalf("SCM metadata not persisted: %+v", got)
	}
	gotChecks, _ := s.ListChecks(ctx, pr.URL)
	if len(gotChecks) != 1 || gotChecks[0].Conclusion != "failure" || gotChecks[0].Details != "99" || gotChecks[0].LogTail != "boom" {
		t.Fatalf("checks not persisted: %+v", gotChecks)
	}
	gotThreads, _ := s.ListPRReviewThreads(ctx, pr.URL)
	if len(gotThreads) != 1 || gotThreads[0].ThreadID != "t1" || gotThreads[0].SemanticHash != "th" {
		t.Fatalf("threads not persisted: %+v", gotThreads)
	}
	gotReviews, _ := s.ListPRReviews(ctx, pr.URL)
	if len(gotReviews) != 1 || gotReviews[0].ID != "review-1" || gotReviews[0].URL != "https://github.com/o/r/pull/1#pullrequestreview-1" || gotReviews[0].Body != "please fix the nil check" || gotReviews[0].TargetSHA != "h1" || gotReviews[0].AutoInjectReview {
		t.Fatalf("reviews not persisted: %+v", gotReviews)
	}
	gotComments, _ := s.ListPRComments(ctx, pr.URL)
	if len(gotComments) != 1 || gotComments[0].ThreadID != "t1" || gotComments[0].ReviewID != "4876751117" || gotComments[0].URL != "comment" || gotComments[0].AutoInjectReview {
		t.Fatalf("comments not persisted: %+v", gotComments)
	}
}

func TestUpsertPRReviewUpdatesBody(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	seedProject(t, s, "mer")
	r, _ := s.CreateSession(ctx, sampleRecord("mer"))
	now := time.Now().UTC().Truncate(time.Second)

	pr := domain.PullRequest{
		URL: "https://github.com/o/r/pull/9", SessionID: r.ID, Number: 9,
		Provider: "github", Host: "github.com", Repo: "o/r",
		SourceBranch: "feat/body", TargetBranch: "main", HeadSHA: "h1",
		Title: "review body", UpdatedAt: now, ObservedAt: now,
	}
	review := domain.PullRequestReview{ID: "review-1", Author: "reviewer", State: domain.ReviewChangesRequest, URL: "https://github.com/o/r/pull/9#pullrequestreview-1", Body: "first pass", SubmittedAt: now, AutoInjectReview: false}

	if err := s.WriteSCMObservation(ctx, pr, nil, []domain.PullRequestReview{review}, nil, nil, ports.ReviewWriteReplace); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.ListPRReviews(ctx, pr.URL); len(got) != 1 || got[0].Body != "first pass" {
		t.Fatalf("initial body not persisted: %+v", got)
	}

	// A re-observation of the same review id must overwrite the stored body.
	review.State = domain.ReviewApproved
	review.Body = "resolved, approving"
	review.AutoInjectReview = true
	if err := s.WriteSCMObservation(ctx, pr, nil, []domain.PullRequestReview{review}, nil, nil, ports.ReviewWriteReplace); err != nil {
		t.Fatal(err)
	}
	got, _ := s.ListPRReviews(ctx, pr.URL)
	if len(got) != 1 || got[0].Body != "resolved, approving" || got[0].State != domain.ReviewApproved || got[0].AutoInjectReview {
		t.Fatalf("body/state not updated on upsert: %+v", got)
	}
}

func TestUpsertPRCommentPreservesOriginalInjectionDecisionPerComment(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	seedProject(t, s, "mer")
	r, _ := s.CreateSession(ctx, sampleRecord("mer"))
	now := time.Now().UTC().Truncate(time.Second)
	pr := domain.PullRequest{URL: "https://github.com/o/r/pull/10", SessionID: r.ID, Number: 10, UpdatedAt: now}
	threads := []domain.PullRequestReviewThread{{ThreadID: "t1", UpdatedAt: now}}

	first := domain.PullRequestComment{ThreadID: "t1", ID: "c1", Author: "alice", Body: "first", CreatedAt: now, AutoInjectReview: false}
	if err := s.WriteSCMObservation(ctx, pr, nil, nil, threads, []domain.PullRequestComment{first}, ports.ReviewWriteReplace); err != nil {
		t.Fatal(err)
	}

	first.Body = "edited"
	first.AutoInjectReview = true
	second := domain.PullRequestComment{ThreadID: "t1", ID: "c2", Author: "alice", Body: "second", CreatedAt: now.Add(time.Second), AutoInjectReview: true}
	if err := s.WriteSCMObservation(ctx, pr, nil, nil, threads, []domain.PullRequestComment{first, second}, ports.ReviewWriteReplace); err != nil {
		t.Fatal(err)
	}

	comments, err := s.ListPRComments(ctx, pr.URL)
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]domain.PullRequestComment{}
	for _, comment := range comments {
		byID[comment.ID] = comment
	}
	if len(comments) != 2 || byID["c1"].AutoInjectReview || !byID["c2"].AutoInjectReview {
		t.Fatalf("comments = %+v, want c1=false preserved and c2=true", comments)
	}
	if byID["c1"].Body != "edited" {
		t.Fatalf("existing comment body was not refreshed: %+v", byID["c1"])
	}
}

func TestWriteSCMObservationMergeUpdatesFetchedReviewWindow(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	seedProject(t, s, "mer")
	r, _ := s.CreateSession(ctx, sampleRecord("mer"))
	now := time.Now().UTC().Truncate(time.Second)
	pr := domain.PullRequest{URL: "https://github.com/o/r/pull/1", SessionID: r.ID, Number: 1, UpdatedAt: now}

	initialThreads := []domain.PullRequestReviewThread{
		{ThreadID: "older", Path: "old.go", Line: 1, Resolved: false, SemanticHash: "old", UpdatedAt: now},
		{ThreadID: "latest", Path: "main.go", Line: 7, Resolved: false, SemanticHash: "latest-v1", UpdatedAt: now},
	}
	initialComments := []domain.PullRequestComment{
		{ThreadID: "older", ID: "older-c1", Author: "ann", Body: "old", CreatedAt: now},
		{ThreadID: "latest", ID: "latest-c1", Author: "bob", Body: "before", CreatedAt: now},
	}
	if err := s.WriteSCMObservation(ctx, pr, nil, nil, initialThreads, initialComments, ports.ReviewWriteReplace); err != nil {
		t.Fatal(err)
	}

	mergedThreads := []domain.PullRequestReviewThread{
		{ThreadID: "latest", Path: "main.go", Line: 8, Resolved: true, SemanticHash: "latest-v2", UpdatedAt: now.Add(time.Second)},
		{ThreadID: "new", Path: "new.go", Line: 2, Resolved: false, SemanticHash: "new", UpdatedAt: now.Add(time.Second)},
	}
	mergedComments := []domain.PullRequestComment{
		{ThreadID: "latest", ID: "latest-c2", Author: "bob", Body: "after", CreatedAt: now.Add(time.Second)},
		{ThreadID: "new", ID: "new-c1", Author: "cat", Body: "new", CreatedAt: now.Add(time.Second)},
	}
	if err := s.WriteSCMObservation(ctx, pr, nil, nil, mergedThreads, mergedComments, ports.ReviewWriteMerge); err != nil {
		t.Fatal(err)
	}

	gotThreads, err := s.ListPRReviewThreads(ctx, pr.URL)
	if err != nil {
		t.Fatal(err)
	}
	if len(gotThreads) != 3 {
		t.Fatalf("threads = %#v, want older preserved plus latest/new", gotThreads)
	}
	byThread := map[string]domain.PullRequestReviewThread{}
	for _, th := range gotThreads {
		byThread[th.ThreadID] = th
	}
	if byThread["older"].SemanticHash != "old" {
		t.Fatalf("older thread not preserved: %#v", byThread["older"])
	}
	if byThread["latest"].SemanticHash != "latest-v2" || !byThread["latest"].Resolved || byThread["latest"].Line != 8 {
		t.Fatalf("latest thread not updated: %#v", byThread["latest"])
	}
	if byThread["new"].SemanticHash != "new" {
		t.Fatalf("new thread not inserted: %#v", byThread["new"])
	}

	gotComments, err := s.ListPRComments(ctx, pr.URL)
	if err != nil {
		t.Fatal(err)
	}
	ids := map[string]bool{}
	for _, c := range gotComments {
		ids[c.ID] = true
	}
	if !ids["older-c1"] || !ids["latest-c2"] || !ids["new-c1"] {
		t.Fatalf("comments after merge = %#v, want older preserved and fetched threads replaced", gotComments)
	}
	if ids["latest-c1"] {
		t.Fatalf("stale fetched-thread comment was preserved: %#v", gotComments)
	}
}

func TestWritePRPreservesSCMReviewThreads(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	seedProject(t, s, "mer")
	r, _ := s.CreateSession(ctx, sampleRecord("mer"))
	now := time.Now().UTC().Truncate(time.Second)
	observedAt := now.Add(-time.Minute)
	pr := domain.PullRequest{
		URL: "https://github.com/o/r/pull/1", SessionID: r.ID, Number: 1, UpdatedAt: now,
		Provider: "github", Host: "github.com", Repo: "o/r", HeadSHA: "head-1",
		MetadataHash: "metadata-v1", CIHash: "ci-v1", ReviewHash: "review-v1",
		ObservedAt: observedAt, CIObservedAt: observedAt, ReviewObservedAt: observedAt,
	}
	threads := []domain.PullRequestReviewThread{{ThreadID: "t1", Path: "main.go", Line: 7, SemanticHash: "thread-v1", UpdatedAt: now}}
	comments := []domain.PullRequestComment{{ThreadID: "t1", ID: "c1", Author: "reviewer", Body: "scm", URL: "https://example/comment/c1", CreatedAt: now}}

	if err := s.WriteSCMObservation(ctx, pr, nil, nil, threads, comments, ports.ReviewWriteReplace); err != nil {
		t.Fatal(err)
	}
	legacyComments := []domain.PullRequestComment{
		{ID: "c1", Author: "legacy", Body: "duplicate legacy row must not clear thread metadata", CreatedAt: now.Add(time.Second)},
		{ID: "legacy-only", Author: "legacy", Body: "legacy", CreatedAt: now.Add(time.Second)},
	}
	if err := s.WritePR(ctx, domain.PullRequest{URL: pr.URL, SessionID: r.ID, Number: 1, CI: domain.CIPassing, UpdatedAt: now.Add(time.Second)}, nil, legacyComments); err != nil {
		t.Fatal(err)
	}

	gotPR, ok, err := s.GetPR(ctx, pr.URL)
	if err != nil || !ok {
		t.Fatalf("get pr: ok=%v err=%v", ok, err)
	}
	if gotPR.Provider != "github" || gotPR.Host != "github.com" || gotPR.Repo != "o/r" || gotPR.HeadSHA != "head-1" ||
		gotPR.MetadataHash != "metadata-v1" || gotPR.CIHash != "ci-v1" || gotPR.ReviewHash != "review-v1" {
		t.Fatalf("legacy WritePR must preserve SCM-owned metadata and hashes, got %+v", gotPR)
	}
	if !gotPR.ObservedAt.Equal(observedAt) || !gotPR.CIObservedAt.Equal(observedAt) || !gotPR.ReviewObservedAt.Equal(observedAt) {
		t.Fatalf("legacy WritePR must preserve SCM observation timestamps, got observed=%s ci=%s review=%s", gotPR.ObservedAt, gotPR.CIObservedAt, gotPR.ReviewObservedAt)
	}
	if gotPR.CI != domain.CIPassing {
		t.Fatalf("legacy WritePR should still update legacy scalar CI state, got %s", gotPR.CI)
	}
	gotThreads, err := s.ListPRReviewThreads(ctx, pr.URL)
	if err != nil {
		t.Fatal(err)
	}
	if len(gotThreads) != 1 || gotThreads[0].ThreadID != "t1" || gotThreads[0].SemanticHash != "thread-v1" {
		t.Fatalf("legacy WritePR must preserve SCM-owned review threads, got %+v", gotThreads)
	}
	gotComments, err := s.ListPRComments(ctx, pr.URL)
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]domain.PullRequestComment{}
	for _, c := range gotComments {
		byID[c.ID] = c
	}
	scmComment, ok := byID["c1"]
	if !ok || scmComment.ThreadID != "t1" || scmComment.URL != "https://example/comment/c1" || scmComment.Body != "scm" {
		t.Fatalf("legacy WritePR must not clear SCM comment metadata, got %+v", scmComment)
	}
	legacyOnly, ok := byID["legacy-only"]
	if !ok || legacyOnly.ThreadID != "" {
		t.Fatalf("legacy-only comment should remain unthreaded, got %+v", legacyOnly)
	}

	mergedThreads := []domain.PullRequestReviewThread{{ThreadID: "t1", Path: "main.go", Line: 8, Resolved: true, SemanticHash: "thread-v2", UpdatedAt: now.Add(2 * time.Second)}}
	mergedComments := []domain.PullRequestComment{{ThreadID: "t1", ID: "c2", Author: "reviewer", Body: "updated", URL: "https://example/comment/c2", CreatedAt: now.Add(2 * time.Second)}}
	if err := s.WriteSCMObservation(ctx, pr, nil, nil, mergedThreads, mergedComments, ports.ReviewWriteMerge); err != nil {
		t.Fatal(err)
	}
	gotComments, err = s.ListPRComments(ctx, pr.URL)
	if err != nil {
		t.Fatal(err)
	}
	byID = map[string]domain.PullRequestComment{}
	for _, c := range gotComments {
		byID[c.ID] = c
	}
	if _, ok := byID["c1"]; ok {
		t.Fatalf("SCM merge should delete stale fetched-thread comment c1, comments=%+v", gotComments)
	}
	replacement, ok := byID["c2"]
	if !ok || replacement.ThreadID != "t1" {
		t.Fatalf("SCM merge did not insert replacement threaded comment, comments=%+v", gotComments)
	}
}

func TestWritePRReplacesLegacyCommentBodies(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	seedProject(t, s, "mer")
	r, _ := s.CreateSession(ctx, sampleRecord("mer"))
	now := time.Now().UTC().Truncate(time.Second)
	pr := domain.PullRequest{URL: "https://github.com/o/r/pull/2", SessionID: r.ID, Number: 2, UpdatedAt: now}

	if err := s.WritePR(ctx, pr, nil, []domain.PullRequestComment{{ID: "legacy", Author: "reviewer", Body: "before", CreatedAt: now}}); err != nil {
		t.Fatal(err)
	}
	if err := s.WritePR(ctx, pr, nil, []domain.PullRequestComment{{ID: "legacy", Author: "reviewer", Body: "after edit", CreatedAt: now.Add(time.Second)}}); err != nil {
		t.Fatal(err)
	}
	got, err := s.ListPRComments(ctx, pr.URL)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Body != "after edit" || !got[0].CreatedAt.Equal(now.Add(time.Second)) {
		t.Fatalf("legacy comment replacement did not persist edited row: %+v", got)
	}
}
