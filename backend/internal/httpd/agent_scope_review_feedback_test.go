package httpd

import "testing"

// Sending review feedback is a person's action from a review card and is
// delivered as user-authored, so no agent token reaches it: not a worker on its
// own session, not its orchestrator, not its reviewer. Agents use /send.
func TestAgentScopeDeniesReviewFeedbackToEveryAgentRole(t *testing.T) {
	store, tokens := newAgentScopeFixture()
	h := newAgentScopeHarness(t, store, tokens)
	denied := []scopeCase{{"POST", "/api/v1/sessions/app-1/review-feedback", 403}}
	h.check(store.tokenFor(tokens, "app-1"), denied)
	h.check(store.tokenFor(tokens, "app-orch"), denied)
	h.check(tokens.IssueReviewer("rev-app-1", "app-1"), denied)
}
