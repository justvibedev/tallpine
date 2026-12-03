package controllers

import (
	"errors"
	"net/http"

	"github.com/go-chi/chi/v5"

	"tallpine.eu/tallpine/backend/internal/httpd/apispec"
	"tallpine.eu/tallpine/backend/internal/httpd/envelope"
	"tallpine.eu/tallpine/backend/internal/ports"
	"tallpine.eu/tallpine/backend/internal/reviewfeedback"
)

// SendReviewFeedbackRequest is the body of POST /api/v1/sessions/{sessionId}/review-feedback.
// It names stored review feedback; the daemon composes the text, so a client
// never sends agent-facing text on this path.
type SendReviewFeedbackRequest struct {
	Kind        string `json:"kind" enum:"review_run,external_review,inline_comment" description:"What the reference points at."`
	ReviewRunID string `json:"reviewRunId,omitempty" description:"Tallpine review run id (kind review_run)."`
	PRURL       string `json:"prUrl,omitempty" description:"Tracked pull request URL (kinds external_review and inline_comment). Optional when the session tracks one PR."`
	ReviewURL   string `json:"reviewUrl,omitempty" description:"Provider URL of the review (kind external_review)."`
	CommentID   string `json:"commentId,omitempty" description:"Stored provider id of the review comment (kind inline_comment); preferred over commentUrl."`
	CommentURL  string `json:"commentUrl,omitempty" description:"Provider URL of the review comment (kind inline_comment), when no commentId is known."`
}

// SendReviewFeedbackResponse is returned once the composed message is handed to
// the session's delivery path.
type SendReviewFeedbackResponse struct {
	OK         bool   `json:"ok"`
	Outcome    string `json:"outcome,omitempty" description:"delivered or queued, when the delivery path reports it."`
	DeliveryID string `json:"deliveryId,omitempty"`
}

// ReviewFeedbackController sends stored review feedback to a session's agent.
// A nil Store or Sessions answers 501.
type ReviewFeedbackController struct {
	Store    reviewfeedback.Store
	Sessions SessionService
	// MessageSent runs after a delivery, as for /send; nil skips it.
	MessageSent MessageSentFunc
}

// Register mounts the review-feedback route.
func (c *ReviewFeedbackController) Register(r chi.Router) {
	r.Post("/sessions/{sessionId}/review-feedback", c.send)
}

func (c *ReviewFeedbackController) send(w http.ResponseWriter, r *http.Request) {
	sender, ok := c.Sessions.(sessionMessageReceiptSender)
	if c.Store == nil || !ok {
		apispec.NotImplemented(w, r, "POST", "/api/v1/sessions/{sessionId}/review-feedback")
		return
	}
	var in SendReviewFeedbackRequest
	if err := decodeJSON(r, &in); err != nil {
		envelope.WriteAPIError(w, r, http.StatusBadRequest, "bad_request", "INVALID_JSON", "Invalid JSON body", nil)
		return
	}
	id := sessionID(r)
	message, err := reviewfeedback.Compose(r.Context(), c.Store, id, reviewfeedback.Ref{
		Kind: reviewfeedback.Kind(in.Kind), ReviewRunID: in.ReviewRunID, PRURL: in.PRURL, ReviewURL: in.ReviewURL, CommentID: in.CommentID, CommentURL: in.CommentURL,
	})
	switch {
	case errors.Is(err, reviewfeedback.ErrInvalid):
		envelope.WriteAPIError(w, r, http.StatusBadRequest, "bad_request", "REVIEW_FEEDBACK_INVALID", err.Error(), nil)
		return
	case errors.Is(err, reviewfeedback.ErrNotFound):
		envelope.WriteAPIError(w, r, http.StatusNotFound, "not_found", "REVIEW_FEEDBACK_NOT_FOUND", err.Error(), nil)
		return
	case errors.Is(err, reviewfeedback.ErrEmpty):
		envelope.WriteAPIError(w, r, http.StatusUnprocessableEntity, "validation", "REVIEW_FEEDBACK_EMPTY", err.Error(), nil)
		return
	case err != nil:
		envelope.WriteError(w, r, err)
		return
	}
	// The same delivery the desktop's send button used: a person sent it, so it
	// is user-authored, and the session service maps a session that cannot take
	// input (terminated, stopped, exited) to 409.
	receipt, err := sender.SendWithReceipt(r.Context(), id, message, nil, ports.MessageDeliveryOptions{AuthoredByUser: true})
	if err != nil {
		writeSendError(w, r, err)
		return
	}
	if c.MessageSent != nil {
		c.MessageSent(r.Context(), "", id)
	}
	envelope.WriteJSON(w, http.StatusAccepted, SendReviewFeedbackResponse{OK: true, Outcome: string(receipt.Outcome), DeliveryID: receipt.ID})
}
