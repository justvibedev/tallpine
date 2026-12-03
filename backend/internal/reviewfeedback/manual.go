package reviewfeedback

import (
	"strconv"
	"strings"

	"tallpine.eu/tallpine/backend/internal/domain"
)

// The messages below are what a person sends from a review card. Their wording
// is ported verbatim from the desktop composers they replace
// (formatReviewSummaryMessage and formatInlineReviewCommentMessage).

// ReviewRun is the message for a Tallpine reviewer pass's summary.
func ReviewRun(run domain.ReviewRun) string {
	url := run.PRURL
	if run.PRURL != "" && run.GithubReviewID != "" {
		url = run.PRURL + "#pullrequestreview-" + run.GithubReviewID
	}
	return reviewSummary("Tallpine agent review", string(run.Harness), run.Body, url)
}

// ExternalReview is the message for a review someone left on GitHub. prURL is
// the fallback link when the review has none of its own.
func ExternalReview(review domain.PullRequestReview, prURL string) string {
	url := strings.TrimSpace(review.URL)
	if url == "" {
		url = strings.TrimSpace(prURL)
	}
	return reviewSummary("external PR review", review.Author, review.Body, url)
}

func reviewSummary(source, reviewer, body, url string) string {
	reviewer = clean(reviewer)
	if reviewer == "" {
		reviewer = "reviewer"
	}
	lines := []string{
		"A " + source + " from " + reviewer + " has feedback for your pull request. Address the actionable items, run relevant tests, commit the fixes, and push the branch.",
		"",
		"Review summary:",
		clean(body),
	}
	if url = clean(url); url != "" {
		lines = append(lines, "", "Review URL: "+url)
	}
	return strings.Join(lines, "\n")
}

// InlineComment is the message for one inline review comment.
func InlineComment(comment domain.PullRequestComment) string {
	reviewer := clean(comment.Author)
	if reviewer == "" {
		reviewer = "unknown reviewer"
	}
	location := "general PR comment"
	if file := clean(comment.File); file != "" {
		location = file
		if comment.Line > 0 {
			location = file + ":" + strconv.Itoa(comment.Line)
		}
	}
	body := clean(comment.Body)
	if body == "" {
		body = "No comment body provided."
	}
	lines := []string{
		"A reviewer left an unresolved inline comment on your PR. Address it, commit the fix, and push the branch to GitHub.",
		"",
		"Reviewer: @" + reviewer,
		"Location: " + location,
		"",
		"Comment:",
		body,
	}
	if url := clean(comment.URL); url != "" {
		lines = append(lines, "", "Comment URL: "+url)
	}
	lines = append(lines, "", "You should not need to re-fetch review data unless you need additional context beyond what Tallpine has provided here.")
	return strings.Join(lines, "\n")
}

// clean strips control and escape characters from attacker-influenced text and
// trims it.
func clean(s string) string {
	return strings.TrimSpace(domain.SanitizeControlChars(s))
}
