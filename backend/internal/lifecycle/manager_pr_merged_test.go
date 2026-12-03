package lifecycle

import (
	"errors"
	"strings"
	"testing"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
)

func TestPRObservation_MergedStaysLiveWhenAutoTerminateDisabled(t *testing.T) {
	m, st, msg := newManager()
	st.sessions["mer-1"] = working("mer-1")
	st.prs["mer-1"] = []domain.PullRequest{{URL: "pr1", Merged: true}}
	if err := m.ApplyPRObservation(ctx, "mer-1", ports.PRObservation{Fetched: true, URL: "pr1", Merged: true}); err != nil {
		t.Fatal(err)
	}
	got := st.sessions["mer-1"]
	if got.IsTerminated || got.Activity.State == domain.ActivityExited {
		t.Fatalf("merged PR should stay live when auto-terminate is disabled, got %+v", got)
	}
	if len(msg.msgs) != 0 {
		t.Fatalf("merged PR should not send nudge, got %v", msg.msgs)
	}
}

func TestPRObservation_MergedUsesConfiguredTerminator(t *testing.T) {
	m, st, _ := newManager()
	terminator := &fakeCompletionTerminator{}
	m.SetCompletionTerminator(terminator)
	rec := exited("mer-1")
	rec.TerminateOnPRMerge = true
	st.sessions["mer-1"] = rec
	st.prs["mer-1"] = []domain.PullRequest{{URL: "pr1", Merged: true}}

	if err := m.ApplyPRObservation(ctx, "mer-1", ports.PRObservation{Fetched: true, URL: "pr1", Merged: true}); err != nil {
		t.Fatal(err)
	}
	if terminator.calls != 1 {
		t.Fatalf("terminator calls = %d, want 1", terminator.calls)
	}
}

// TestPRObservation_MergedOnStillWorkingAgentDoesNotTerminate is the RED test
// for #2879: an agent STILL CLIMBING (ActivityActive / `working`) with one PR
// merged must NOT be flag-terminated. The merge may be PR #1 of several and
// the agent is mid-traversal — likely about to push PR #2 in the same session.
// Flag-terminating here (is_terminated=true, #2811) drops the session from the
// SCM observer roster, so that follow-up PR is never attributed, never
// enriched, never nudged. Termination must wait until the agent has actually
// quiesced (ActivityExited or provably-idle). This test intentionally fails on
// current code, which terminates on PR-state alone (≥1 merged ∧ none open).
func TestPRObservation_MergedOnStillWorkingAgentDoesNotTerminate(t *testing.T) {
	m, st, _ := newManager()
	terminator := &fakeCompletionTerminator{}
	m.SetCompletionTerminator(terminator)
	rec := working("mer-1") // ActivityActive: agent is STILL climbing (#2879)
	rec.TerminateOnPRMerge = true
	st.sessions["mer-1"] = rec
	st.prs["mer-1"] = []domain.PullRequest{{URL: "pr1", Merged: true}}

	if err := m.ApplyPRObservation(ctx, "mer-1", ports.PRObservation{Fetched: true, URL: "pr1", Merged: true}); err != nil {
		t.Fatal(err)
	}
	if st.sessions["mer-1"].IsTerminated {
		t.Fatalf("merged PR must NOT terminate a session whose agent is still ActivityActive (working), got %+v", st.sessions["mer-1"])
	}
	if terminator.calls != 0 {
		t.Fatalf("terminator calls = %d, want 0 while the agent is still working", terminator.calls)
	}
}

func TestPRObservation_MergedTerminationIsSuppressedDuringSessionMutation(t *testing.T) {
	m, st, _ := newManager()
	terminator := &fakeCompletionTerminator{}
	m.SetCompletionTerminator(terminator)
	m.SetSessionOperationGate(fixedSessionOperationGate(true))
	rec := working("mer-1")
	rec.TerminateOnPRMerge = true
	st.sessions["mer-1"] = rec
	st.prs["mer-1"] = []domain.PullRequest{{URL: "pr1", Merged: true}}

	if err := m.ApplyPRObservation(ctx, "mer-1", ports.PRObservation{Fetched: true, URL: "pr1", Merged: true}); err != nil {
		t.Fatal(err)
	}
	if terminator.calls != 0 {
		t.Fatalf("terminator calls = %d, want 0 during session mutation", terminator.calls)
	}
}

func TestPRObservation_MergedTeardownFailureStaysLiveForRetry(t *testing.T) {
	m, st, _ := newManager()
	terminator := &fakeCompletionTerminator{err: errors.New("transient teardown failure")}
	m.SetCompletionTerminator(terminator)
	rec := exited("mer-1")
	rec.TerminateOnPRMerge = true
	st.sessions["mer-1"] = rec
	st.prs["mer-1"] = []domain.PullRequest{{URL: "pr1", Merged: true}}

	err := m.ApplyPRObservation(ctx, "mer-1", ports.PRObservation{Fetched: true, URL: "pr1", Merged: true})
	if err == nil || !strings.Contains(err.Error(), "transient teardown failure") {
		t.Fatalf("ApplyPRObservation err = %v, want teardown failure", err)
	}
	if st.sessions["mer-1"].IsTerminated {
		t.Fatalf("failed teardown must not hide a live session: %+v", st.sessions["mer-1"])
	}
}

func TestPRObservation_MergedRequiresConfiguredTerminator(t *testing.T) {
	m, st, _ := newManager()
	rec := exited("mer-1")
	rec.TerminateOnPRMerge = true
	st.sessions["mer-1"] = rec
	st.prs["mer-1"] = []domain.PullRequest{{URL: "pr1", Merged: true}}

	err := m.ApplyPRObservation(ctx, "mer-1", ports.PRObservation{Fetched: true, URL: "pr1", Merged: true})
	if err == nil || !strings.Contains(err.Error(), "not configured") {
		t.Fatalf("ApplyPRObservation err = %v, want configuration error", err)
	}
	if st.sessions["mer-1"].IsTerminated {
		t.Fatalf("missing terminator must not mark the session terminated: %+v", st.sessions["mer-1"])
	}
}

// A session with one merged PR and one still-open PR must NOT terminate: the
// completion bar is "no open PR remains AND at least one merged".
func TestPRObservation_MergedWithOpenSiblingDoesNotTerminate(t *testing.T) {
	m, st, _ := newManager()
	terminator := &fakeCompletionTerminator{}
	m.SetCompletionTerminator(terminator)
	rec := working("mer-1")
	rec.TerminateOnPRMerge = true
	st.sessions["mer-1"] = rec
	st.prs["mer-1"] = []domain.PullRequest{
		{URL: "pr1", Merged: true},
		{URL: "pr2"},
	}
	if err := m.ApplyPRObservation(ctx, "mer-1", ports.PRObservation{Fetched: true, URL: "pr1", Merged: true}); err != nil {
		t.Fatal(err)
	}
	if got := st.sessions["mer-1"]; got.IsTerminated {
		t.Fatalf("session with an open sibling PR must stay alive, got %+v", got)
	}
	if terminator.calls != 0 {
		t.Fatalf("terminator calls = %d, want 0", terminator.calls)
	}
}

// Once the last open PR merges (all PRs now merged), the session terminates.
func TestPRObservation_LastMergeTerminatesSession(t *testing.T) {
	m, st, _ := newManager()
	terminator := &fakeCompletionTerminator{}
	m.SetCompletionTerminator(terminator)
	rec := exited("mer-1")
	rec.TerminateOnPRMerge = true
	st.sessions["mer-1"] = rec
	st.prs["mer-1"] = []domain.PullRequest{
		{URL: "pr1", Merged: true},
		{URL: "pr2", Merged: true},
	}
	if err := m.ApplyPRObservation(ctx, "mer-1", ports.PRObservation{Fetched: true, URL: "pr2", Merged: true}); err != nil {
		t.Fatal(err)
	}
	if terminator.calls != 1 {
		t.Fatalf("terminator calls = %d, want 1", terminator.calls)
	}
}

// A closed PR that leaves the session with an open sibling and no merge does not
// terminate; closing the last PR with no merge also does not terminate (nothing
// shipped).
func TestPRObservation_ClosedWithoutMergeDoesNotTerminate(t *testing.T) {
	m, st, _ := newManager()
	terminator := &fakeCompletionTerminator{}
	m.SetCompletionTerminator(terminator)
	rec := working("mer-1")
	rec.TerminateOnPRMerge = true
	st.sessions["mer-1"] = rec
	st.prs["mer-1"] = []domain.PullRequest{{URL: "pr1", Closed: true}}
	if err := m.ApplyPRObservation(ctx, "mer-1", ports.PRObservation{Fetched: true, URL: "pr1", Closed: true}); err != nil {
		t.Fatal(err)
	}
	if got := st.sessions["mer-1"]; got.IsTerminated {
		t.Fatalf("a closed-without-merge PR must not terminate the session, got %+v", got)
	}
	if terminator.calls != 0 {
		t.Fatalf("terminator calls = %d, want 0", terminator.calls)
	}
}
