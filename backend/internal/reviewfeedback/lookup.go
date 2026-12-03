package reviewfeedback

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"tallpine.eu/tallpine/backend/internal/domain"
)

// Kind names what a feedback reference points at.
type Kind string

// The reference kinds a client may send.
const (
	KindReviewRun      Kind = "review_run"
	KindExternalReview Kind = "external_review"
	KindInlineComment  Kind = "inline_comment"
)

// Ref points at stored review feedback. Which fields are read depends on Kind:
// review_run reads ReviewRunID; external_review reads PRURL and ReviewURL;
// inline_comment reads PRURL and CommentID, or CommentURL when no id is known.
// These are the keys the session's PR summary exposes; a comment's id finds it
// even when the provider gave it no URL of its own.
type Ref struct {
	Kind        Kind
	ReviewRunID string
	PRURL       string
	ReviewURL   string
	CommentID   string
	CommentURL  string
}

// Store reads the stored review runs, PRs, reviews and comments. The SQLite
// store satisfies it.
type Store interface {
	GetReviewRun(ctx context.Context, id string) (domain.ReviewRun, bool, error)
	ListPRsBySession(ctx context.Context, id domain.SessionID) ([]domain.PullRequest, error)
	ListPRReviews(ctx context.Context, prURL string) ([]domain.PullRequestReview, error)
	ListPRComments(ctx context.Context, prURL string) ([]domain.PullRequestComment, error)
}

var (
	// ErrInvalid means the reference is malformed (unknown kind, missing field).
	ErrInvalid = errors.New("invalid review feedback reference")
	// ErrNotFound means the reference names nothing stored for this session.
	ErrNotFound = errors.New("review feedback not found")
	// ErrEmpty means the referenced review has no written feedback to send.
	ErrEmpty = errors.New("review has no written feedback")
)

// Compose looks up the feedback ref names for the session and returns the
// message to send to the session's agent.
func Compose(ctx context.Context, store Store, sessionID domain.SessionID, ref Ref) (string, error) {
	switch ref.Kind {
	case KindReviewRun:
		id := strings.TrimSpace(ref.ReviewRunID)
		if id == "" {
			return "", fmt.Errorf("%w: reviewRunId is required", ErrInvalid)
		}
		run, ok, err := store.GetReviewRun(ctx, id)
		if err != nil {
			return "", err
		}
		if !ok || run.SessionID != sessionID {
			return "", fmt.Errorf("%w: review run %q", ErrNotFound, id)
		}
		if strings.TrimSpace(run.Body) == "" {
			return "", ErrEmpty
		}
		return ReviewRun(run), nil
	case KindExternalReview:
		want := strings.TrimSpace(ref.ReviewURL)
		if want == "" {
			return "", fmt.Errorf("%w: reviewUrl is required", ErrInvalid)
		}
		pr, err := sessionPR(ctx, store, sessionID, ref.PRURL)
		if err != nil {
			return "", err
		}
		reviews, err := store.ListPRReviews(ctx, pr.URL)
		if err != nil {
			return "", err
		}
		for _, review := range reviews {
			if review.URL == want {
				if strings.TrimSpace(review.Body) == "" {
					return "", ErrEmpty
				}
				return ExternalReview(review, prLink(pr)), nil
			}
		}
		return "", fmt.Errorf("%w: review %q", ErrNotFound, want)
	case KindInlineComment:
		wantID, want := strings.TrimSpace(ref.CommentID), strings.TrimSpace(ref.CommentURL)
		if wantID == "" && want == "" {
			return "", fmt.Errorf("%w: commentId or commentUrl is required", ErrInvalid)
		}
		pr, err := sessionPR(ctx, store, sessionID, ref.PRURL)
		if err != nil {
			return "", err
		}
		comments, err := store.ListPRComments(ctx, pr.URL)
		if err != nil {
			return "", err
		}
		for _, comment := range comments {
			if (wantID != "" && comment.ID == wantID) || (wantID == "" && comment.URL == want) {
				return InlineComment(comment), nil
			}
		}
		return "", fmt.Errorf("%w: comment %q", ErrNotFound, wantID+want)
	default:
		return "", fmt.Errorf("%w: unknown kind %q", ErrInvalid, ref.Kind)
	}
}

// sessionPR is the session's tracked PR the client named. A PR the session
// does not track is not found, so a reference cannot reach another session's
// reviews.
func sessionPR(ctx context.Context, store Store, sessionID domain.SessionID, prURL string) (domain.PullRequest, error) {
	prs, err := store.ListPRsBySession(ctx, sessionID)
	if err != nil {
		return domain.PullRequest{}, err
	}
	// Same selection as review.SelectRereviewPR (comment resolve and re-review
	// use it); that package cannot be imported here because lifecycle, which
	// imports this one, sits below it.
	want := strings.TrimSpace(prURL)
	if want == "" && len(prs) == 1 {
		return prs[0], nil
	}
	for _, pr := range prs {
		if domain.SameChangeRequest(pr.URL, want) || domain.SameChangeRequest(pr.HTMLURL, want) {
			return pr, nil
		}
	}
	return domain.PullRequest{}, fmt.Errorf("%w: pull request is not tracked for this session", ErrNotFound)
}

func prLink(pr domain.PullRequest) string {
	if pr.HTMLURL != "" {
		return pr.HTMLURL
	}
	return pr.URL
}
