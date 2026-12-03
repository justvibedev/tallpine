package reviewfeedback

import (
	"context"
	"errors"
	"strings"
	"testing"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
)

const (
	testSession = domain.SessionID("p1-1")
	testPR      = "https://github.com/o/r/pull/7"
)

type fakeStore struct {
	runs     map[string]domain.ReviewRun
	prs      []domain.PullRequest
	reviews  []domain.PullRequestReview
	comments []domain.PullRequestComment
}

func (f fakeStore) GetReviewRun(_ context.Context, id string) (domain.ReviewRun, bool, error) {
	run, ok := f.runs[id]
	return run, ok, nil
}

func (f fakeStore) ListPRsBySession(_ context.Context, id domain.SessionID) ([]domain.PullRequest, error) {
	if id != testSession {
		return nil, nil
	}
	return f.prs, nil
}

func (f fakeStore) ListPRReviews(_ context.Context, prURL string) ([]domain.PullRequestReview, error) {
	if prURL != testPR {
		return nil, nil
	}
	return f.reviews, nil
}

func (f fakeStore) ListPRComments(_ context.Context, prURL string) ([]domain.PullRequestComment, error) {
	if prURL != testPR {
		return nil, nil
	}
	return f.comments, nil
}

func fixtureStore() fakeStore {
	return fakeStore{
		runs: map[string]domain.ReviewRun{
			"run-1":     {ID: "run-1", SessionID: testSession, Harness: domain.ReviewerCodex, PRURL: testPR, Body: "  Fix the nil check.\n", GithubReviewID: "991"},
			"run-other": {ID: "run-other", SessionID: "p1-2", Harness: domain.ReviewerCodex, PRURL: testPR, Body: "not yours"},
			"run-empty": {ID: "run-empty", SessionID: testSession, Harness: domain.ReviewerCodex, PRURL: testPR},
		},
		prs:     []domain.PullRequest{{URL: testPR, HTMLURL: testPR}},
		reviews: []domain.PullRequestReview{{ID: "r1", Author: "alice", Body: "Please rename foo.", URL: testPR + "#pullrequestreview-5"}},
		comments: []domain.PullRequestComment{
			{ID: "c1", Author: "bob", File: "main.go", Line: 12, Body: "Off by one\x1b[31m here\x07", URL: testPR + "#discussion_r1"},
			{ID: "c2", Author: "", Body: "", URL: testPR + "#discussion_r2"},
			{ID: "c3", Author: "carol", File: "b.go", Body: "No link of its own."},
		},
	}
}

func TestComposeEachKind(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		ref  Ref
		want string
	}{
		"review run":      {Ref{Kind: KindReviewRun, ReviewRunID: "run-1"}, "A Tallpine agent review from codex has feedback for your pull request. Address the actionable items, run relevant tests, commit the fixes, and push the branch.\n\nReview summary:\nFix the nil check.\n\nReview URL: " + testPR + "#pullrequestreview-991"},
		"external review": {Ref{Kind: KindExternalReview, PRURL: testPR, ReviewURL: testPR + "#pullrequestreview-5"}, "A external PR review from alice has feedback for your pull request. Address the actionable items, run relevant tests, commit the fixes, and push the branch.\n\nReview summary:\nPlease rename foo.\n\nReview URL: " + testPR + "#pullrequestreview-5"},
		"inline comment":  {Ref{Kind: KindInlineComment, PRURL: testPR, CommentURL: testPR + "#discussion_r1"}, "A reviewer left an unresolved inline comment on your PR. Address it, commit the fix, and push the branch to GitHub.\n\nReviewer: @bob\nLocation: main.go:12\n\nComment:\nOff by one[31m here\n\nComment URL: " + testPR + "#discussion_r1\n\nYou should not need to re-fetch review data unless you need additional context beyond what Tallpine has provided here."},
		"inline comment without author, file or body": {Ref{Kind: KindInlineComment, CommentURL: testPR + "#discussion_r2"}, "A reviewer left an unresolved inline comment on your PR. Address it, commit the fix, and push the branch to GitHub.\n\nReviewer: @unknown reviewer\nLocation: general PR comment\n\nComment:\nNo comment body provided.\n\nComment URL: " + testPR + "#discussion_r2\n\nYou should not need to re-fetch review data unless you need additional context beyond what Tallpine has provided here."},
	}
	for name, tc := range cases {
		got, err := Compose(context.Background(), fixtureStore(), testSession, tc.ref)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got != tc.want {
			t.Fatalf("%s:\n got %q\nwant %q", name, got, tc.want)
		}
	}
}

// Some providers give a comment no URL of its own (the client then shows the
// review's URL); the stored id still finds it, and the URL is not consulted.
func TestComposeFindsCommentByIDWithoutItsOwnURL(t *testing.T) {
	t.Parallel()
	got, err := Compose(context.Background(), fixtureStore(), testSession, Ref{Kind: KindInlineComment, PRURL: testPR, CommentID: "c3", CommentURL: testPR + "#pullrequestreview-5"})
	if err != nil || !strings.Contains(got, "Reviewer: @carol") || !strings.Contains(got, "No link of its own.") {
		t.Fatalf("Compose by id = %q, %v", got, err)
	}
	if _, err := Compose(context.Background(), fixtureStore(), testSession, Ref{Kind: KindInlineComment, PRURL: testPR, CommentID: "nope", CommentURL: testPR + "#discussion_r1"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown id with a known URL: err = %v, want not found", err)
	}
}

// PR text is attacker-influenced: anyone who can comment on the PR writes it,
// and it lands in the agent's input. Every composer strips control and escape
// bytes from it.
func TestComposersStripControlBytes(t *testing.T) {
	t.Parallel()
	const hostile = "a\x1b]0;pwned\x07b\x00c\u009bd"
	messages := map[string]string{
		"review run":      ReviewRun(domain.ReviewRun{Harness: hostile, Body: hostile, PRURL: hostile}),
		"external review": ExternalReview(domain.PullRequestReview{Author: hostile, Body: hostile, URL: hostile}, ""),
		"inline comment":  InlineComment(domain.PullRequestComment{Author: hostile, File: hostile, Body: hostile, URL: hostile}),
	}
	for name, msg := range messages {
		for _, r := range msg {
			if r != '\n' && r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0) {
				t.Fatalf("%s carries control rune %U: %q", name, r, msg)
			}
		}
		if !strings.Contains(msg, "a]0;pwnedbcd") {
			t.Fatalf("%s lost the printable text: %q", name, msg)
		}
	}
}

func TestComposeRejectsUnknownOrForeignReferences(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		session domain.SessionID
		ref     Ref
		want    error
	}{
		"unknown run":                {testSession, Ref{Kind: KindReviewRun, ReviewRunID: "nope"}, ErrNotFound},
		"another session's run":      {testSession, Ref{Kind: KindReviewRun, ReviewRunID: "run-other"}, ErrNotFound},
		"unknown review":             {testSession, Ref{Kind: KindExternalReview, PRURL: testPR, ReviewURL: testPR + "#pullrequestreview-404"}, ErrNotFound},
		"unknown comment":            {testSession, Ref{Kind: KindInlineComment, PRURL: testPR, CommentURL: testPR + "#discussion_r404"}, ErrNotFound},
		"untracked PR":               {testSession, Ref{Kind: KindInlineComment, PRURL: "https://github.com/o/r/pull/8", CommentURL: testPR + "#discussion_r1"}, ErrNotFound},
		"PR of another session":      {"p1-2", Ref{Kind: KindInlineComment, PRURL: testPR, CommentURL: testPR + "#discussion_r1"}, ErrNotFound},
		"run without written review": {testSession, Ref{Kind: KindReviewRun, ReviewRunID: "run-empty"}, ErrEmpty},
		"unknown kind":               {testSession, Ref{Kind: "free_text"}, ErrInvalid},
		"missing comment url":        {testSession, Ref{Kind: KindInlineComment, PRURL: testPR}, ErrInvalid},
	}
	for name, tc := range cases {
		if _, err := Compose(context.Background(), fixtureStore(), tc.session, tc.ref); !errors.Is(err, tc.want) {
			t.Fatalf("%s: err = %v, want %v", name, err, tc.want)
		}
	}
}

// The auto-forwarded reaction messages moved here verbatim from lifecycle;
// these goldens pin their text.
func TestReactionMessagesGolden(t *testing.T) {
	t.Parallel()
	review := domain.PullRequestReview{ID: "PRR_1", Author: "alice", Body: "Needs\x1b[2J work", URL: "https://github.com/o/r/pull/7#pullrequestreview-1"}
	if got, want := ChangesRequested(review), "A changes-requested review from @alice is on your PR.\n\nReview body:\nNeeds[2J work\n\nReview URL: https://github.com/o/r/pull/7#pullrequestreview-1\nReview ID: PRR_1\n\nAddress the requested changes and push. You should not need to re-fetch the review unless you need additional context beyond what Tallpine has provided here."; got != want {
		t.Fatalf("ChangesRequested:\n got %q\nwant %q", got, want)
	}
	if got, want := ChangesRequested(domain.PullRequestReview{}), "A changes-requested review from @unknown reviewer is on your PR.\n\nAddress the requested changes and push. You should not need to re-fetch the review unless you need additional context beyond what Tallpine has provided here."; got != want {
		t.Fatalf("ChangesRequested(empty):\n got %q\nwant %q", got, want)
	}
	comments := []ports.PRCommentObservation{
		{Author: "bob", File: "main.go", Line: 3, Body: "nit\x07", URL: "https://github.com/o/r/pull/7#discussion_r1", ThreadID: "T1"},
		{Body: "general"},
	}
	if got, want := UnresolvedComments(comments), "The following 2 unresolved review comment(s) are on your PR as of just now. You should not need to re-fetch this data unless you need additional context.\n\n1. main.go:3 (@bob):\nnit\n   https://github.com/o/r/pull/7#discussion_r1\n   Thread ID: T1\n\n2. (general) (@unknown reviewer):\ngeneral\n\nAddress each comment and push fixes. Use the thread ID to resolve each thread directly after pushing when available. You should not need to re-fetch review data unless you need additional context beyond what is provided here."; got != want {
		t.Fatalf("UnresolvedComments:\n got %q\nwant %q", got, want)
	}
	if got, want := UnresolvedComments(nil), "A reviewer left feedback on your PR. Address it and push. Fetch the review details only if you need additional context beyond what Tallpine has provided here."; got != want {
		t.Fatalf("UnresolvedComments(nil):\n got %q\nwant %q", got, want)
	}
}
