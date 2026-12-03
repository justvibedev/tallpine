package controllers_test

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"tallpine.eu/tallpine/backend/internal/apperr"
	"tallpine.eu/tallpine/backend/internal/config"
	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/httpd"
	chatsvc "tallpine.eu/tallpine/backend/internal/service/chat"
)

const feedbackPR = "https://github.com/o/r/pull/7"

type fakeFeedbackStore struct{}

func (fakeFeedbackStore) GetReviewRun(_ context.Context, id string) (domain.ReviewRun, bool, error) {
	if id != "run-1" {
		return domain.ReviewRun{}, false, nil
	}
	return domain.ReviewRun{ID: id, SessionID: "mer-1", Harness: domain.ReviewerCodex, PRURL: feedbackPR, Body: "Fix it."}, true, nil
}

func (fakeFeedbackStore) ListPRsBySession(_ context.Context, id domain.SessionID) ([]domain.PullRequest, error) {
	if id != "mer-1" {
		return nil, nil
	}
	return []domain.PullRequest{{URL: feedbackPR, HTMLURL: feedbackPR}}, nil
}

func (fakeFeedbackStore) ListPRReviews(context.Context, string) ([]domain.PullRequestReview, error) {
	return nil, nil
}

func (fakeFeedbackStore) ListPRComments(_ context.Context, prURL string) ([]domain.PullRequestComment, error) {
	if prURL != feedbackPR {
		return nil, nil
	}
	return []domain.PullRequestComment{{Author: "bob", File: "a.go", Line: 2, Body: "rename\x1b[2J this\x07", URL: feedbackPR + "#discussion_r1"}}, nil
}

func newReviewFeedbackServer(t *testing.T, sessions *fakeSessionService, sent ...func(context.Context, domain.SessionID, domain.SessionID)) *httptest.Server {
	t.Helper()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	deps := httpd.APIDeps{SessionsDeps: httpd.SessionsDeps{Sessions: sessions, ReviewFeedback: fakeFeedbackStore{}}}
	if len(sent) > 0 {
		deps.MessageSent = sent[0]
	}
	srv := httptest.NewServer(httpd.NewRouterWithControl(config.Config{}, log, nil, deps, httpd.ControlDeps{}))
	t.Cleanup(srv.Close)
	return srv
}

func TestReviewFeedbackDeliversComposedTextAsUserMessage(t *testing.T) {
	sessions := &fakeSessionService{}
	var notified []domain.SessionID
	srv := newReviewFeedbackServer(t, sessions, func(_ context.Context, sender, target domain.SessionID) {
		notified = append(notified, sender, target)
	})

	body, status, headers := doRequest(t, srv, "POST", "/api/v1/sessions/mer-1/review-feedback",
		`{"kind":"inline_comment","prUrl":"`+feedbackPR+`","commentUrl":"`+feedbackPR+`#discussion_r1"}`)
	assertJSON(t, headers)
	if status != http.StatusAccepted {
		t.Fatalf("status = %d body=%s", status, body)
	}
	if !strings.Contains(sessions.sent, "Location: a.go:2") || !strings.Contains(sessions.sent, "rename[2J this") {
		t.Fatalf("sent = %q, want the composed inline-comment message", sessions.sent)
	}
	if strings.ContainsAny(sessions.sent, "\x1b\x07") {
		t.Fatalf("sent message carries control bytes: %q", sessions.sent)
	}
	if !sessions.sentDeliveryOptions.AuthoredByUser {
		t.Fatal("review feedback a person sent must be delivered as user-authored")
	}
	// The same after-send hook as /send: a user message from no sender session.
	if len(notified) != 2 || notified[0] != "" || notified[1] != "mer-1" {
		t.Fatalf("MessageSent calls = %v, want one (\"\", mer-1)", notified)
	}
}

func TestReviewFeedbackErrors(t *testing.T) {
	for name, tc := range map[string]struct {
		body    string
		sendErr error
		status  int
		code    string
	}{
		"unknown run":               {`{"kind":"review_run","reviewRunId":"nope"}`, nil, http.StatusNotFound, "REVIEW_FEEDBACK_NOT_FOUND"},
		"unknown comment":           {`{"kind":"inline_comment","commentUrl":"` + feedbackPR + `#discussion_r9"}`, nil, http.StatusNotFound, "REVIEW_FEEDBACK_NOT_FOUND"},
		"free text is not accepted": {`{"kind":"text","message":"rm -rf /"}`, nil, http.StatusBadRequest, "REVIEW_FEEDBACK_INVALID"},
		// Steered into a running turn whose reply was lost: it may already be
		// with the agent, so the client must not resend (as for /send).
		"delivery uncertain": {`{"kind":"review_run","reviewRunId":"run-1"}`, chatsvc.ErrSteerDeliveryUncertain, http.StatusConflict, "SEND_DELIVERY_UNCERTAIN"},
		// The session service maps a terminated session to this conflict
		// (service/session/errors.go, sessionmanager.ErrTerminated).
		"session cannot take input": {`{"kind":"review_run","reviewRunId":"run-1"}`, apperr.Conflict("SESSION_TERMINATED", "Session is terminated", nil), http.StatusConflict, "SESSION_TERMINATED"},
	} {
		sessions := &fakeSessionService{sendErr: tc.sendErr}
		srv := newReviewFeedbackServer(t, sessions)
		body, status, _ := doRequest(t, srv, "POST", "/api/v1/sessions/mer-1/review-feedback", tc.body)
		if status != tc.status || !strings.Contains(string(body), tc.code) {
			t.Fatalf("%s: status = %d body=%s, want %d %s", name, status, body, tc.status, tc.code)
		}
		if tc.sendErr == nil && sessions.sent != "" {
			t.Fatalf("%s: a rejected reference still sent %q", name, sessions.sent)
		}
	}
}
