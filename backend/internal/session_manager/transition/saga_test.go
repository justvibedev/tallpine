package transition

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
)

func TestDrainFailureCode(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		err  error
		want string
	}{
		{"unverified quiescence", fmt.Errorf("wrap: %w", ErrDrainQuiescenceUnverified), "DRAIN_QUIESCENCE_UNVERIFIED"},
		{"pending decision", fmt.Errorf("wrap: %w", ErrDrainDecisionPending), "DRAIN_DECISION_PENDING"},
		{"other", errors.New("boom"), "SOURCE_QUIESCE_FAILED"},
	} {
		if got := drainFailureCode(tc.err); got != tc.want {
			t.Errorf("%s: code = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestTargetStartFailureCode(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		err  error
		want string
	}{
		{"load failed", fmt.Errorf("x: %w", ports.ErrChatHistoryLoadFailed), "TARGET_HISTORY_LOAD_FAILED"},
		{"unavailable", fmt.Errorf("x: %w", ports.ErrChatHistoryUnavailable), "TARGET_HISTORY_UNAVAILABLE"},
		{"unsettled", fmt.Errorf("x: %w", ports.ErrChatHistoryUnsettled), "TARGET_HISTORY_UNSETTLED"},
		{"generic", errors.New("boom"), "TARGET_RESUME_FAILED"},
	} {
		if got := targetStartFailureCode(tc.err); got != tc.want {
			t.Errorf("%s: code = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestShouldRetryUnsettledTarget(t *testing.T) {
	t.Parallel()
	chat := domain.SessionInterfaceTransition{TargetMode: domain.SessionModeChat}
	tui := domain.SessionInterfaceTransition{TargetMode: domain.SessionModeTUI}
	unsettled := fmt.Errorf("x: %w", ports.ErrChatHistoryUnsettled)
	for _, tc := range []struct {
		name string
		err  error
		tr   domain.SessionInterfaceTransition
		want bool
	}{
		{"unsettled into chat retries", unsettled, chat, true},
		{"unsettled into tui does not", unsettled, tui, false},
		{"no error does not", nil, chat, false},
		{"load refusal does not", errors.Join(unsettled, ports.ErrChatHistoryLoadFailed), chat, false},
		{"inconclusive recovery does not", errors.Join(unsettled, ports.ErrChatRecoveryInconclusive), chat, false},
	} {
		if got := shouldRetryUnsettledTarget(tc.err, tc.tr); got != tc.want {
			t.Errorf("%s: retry = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestTransitionSagaCommitAccountSkipsModeMoves(t *testing.T) {
	t.Parallel()
	saga := &transitionSaga{transition: domain.SessionInterfaceTransition{SourceMode: domain.SessionModeTUI, TargetMode: domain.SessionModeChat}}
	if code, err := saga.commitAccount(context.Background()); err != nil || code != "" {
		t.Fatalf("commitAccount on a mode move = (%q, %v), want no-op", code, err)
	}
}

// TestAccountMoveFailuresSpeakOfTheAccount pins the wording an account move
// shows: never "interface", and never an action the account switch hides.
func TestAccountMoveFailuresSpeakOfTheAccount(t *testing.T) {
	t.Parallel()

	move := domain.SessionInterfaceTransition{SourceMode: domain.SessionModeTUI, TargetMode: domain.SessionModeTUI, TargetAccountID: "acct-b"}
	for _, code := range []string{"DRAIN_QUIESCENCE_UNVERIFIED", "DRAIN_DECISION_PENDING", "TRANSITION_CANCELLED", "SESSION_CHANGED"} {
		got := Detail(move, code, "The source interface was left untouched; choose Cancel request and switch")
		if strings.Contains(got, "interface") || strings.Contains(got, "Cancel request") || !strings.Contains(got, "account") {
			t.Fatalf("%s: %q", code, got)
		}
	}
	modeSwitch := domain.SessionInterfaceTransition{SourceMode: domain.SessionModeTUI, TargetMode: domain.SessionModeChat}
	if got := Detail(modeSwitch, "TRANSITION_CANCELLED", "The interface switch was cancelled."); got != "The interface switch was cancelled." {
		t.Fatalf("interface switch detail changed: %q", got)
	}
}
