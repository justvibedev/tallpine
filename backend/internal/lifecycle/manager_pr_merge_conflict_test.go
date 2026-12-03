package lifecycle

import (
	"errors"
	"strings"
	"testing"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
)

// A failed parent-stack lookup (the store read behind the merge-conflict
// exemption) must not discard the CI/review nudges already queued for the same
// PR. Only the merge-conflict nudge is skipped this cycle; CI and review still
// send, the read error still surfaces so the observer logs and re-polls, and the
// merge-conflict nudge fires once the read recovers.
func TestPRObservation_MergeConflictReadErrorStillSendsCIAndReview(t *testing.T) {
	m, st, msg := newManager()
	st.sessions["mer-1"] = idleWorker("mer-1")
	st.prs["mer-1"] = []domain.PullRequest{{URL: "pr1", SessionID: "mer-1"}}
	st.comments["pr1"] = []domain.PullRequestComment{{ID: "1", Author: "alice", Body: "fix this", AutoInjectReview: true}}
	st.listPRsErr = errors.New("transient store read failure")
	o := ports.PRObservation{
		Fetched:      true,
		URL:          "pr1",
		CI:           domain.CIFailing,
		Checks:       []ports.PRCheckObservation{{Name: "build", CommitHash: "c1", Status: domain.PRCheckFailed, LogTail: "boom"}},
		Review:       domain.ReviewChangesRequest,
		Mergeability: domain.MergeConflicting,
	}
	if err := m.ApplyPRObservation(ctx, "mer-1", o); err == nil {
		t.Fatal("want the deferred parent-stack read error surfaced")
	}
	// CI and review still fired despite the merge-conflict lookup failing; the
	// merge-conflict nudge itself is skipped this cycle. The review comment
	// waits for the CI nudge's turn to end.
	st.listPRsErr = nil
	endTurn(t, m, st, "mer-1")
	st.listPRsErr = errors.New("transient store read failure")
	if len(msg.msgs) != 2 {
		t.Fatalf("want CI and review nudges sent, got %d: %v", len(msg.msgs), msg.msgs)
	}
	if !strings.Contains(msg.msgs[0], "boom") {
		t.Fatalf("first nudge should carry the CI failure, got %q", msg.msgs[0])
	}
	if !strings.Contains(msg.msgs[1], "fix this") {
		t.Fatalf("second nudge should carry the review feedback, got %q", msg.msgs[1])
	}
	for _, sent := range msg.msgs {
		if strings.Contains(sent, "merge conflicts") {
			t.Fatalf("merge-conflict nudge must be skipped on read error, got %q", sent)
		}
	}

	// Next poll, the read recovers: the merge-conflict nudge now fires while
	// CI/review stay deduped (their signatures persisted before the error).
	st.listPRsErr = nil
	if err := m.ApplyPRObservation(ctx, "mer-1", o); err != nil {
		t.Fatal(err)
	}
	if len(msg.msgs) != 3 {
		t.Fatalf("want merge-conflict nudge on recovery with CI/review deduped, got %d: %v", len(msg.msgs), msg.msgs)
	}
	if !strings.Contains(msg.msgs[2], "merge conflicts") {
		t.Fatalf("third nudge should be the merge-conflict nudge, got %q", msg.msgs[2])
	}
}

func TestPRObservation_MergeConflictNudgesAgent(t *testing.T) {
	m, st, msg := newManager()
	st.sessions["mer-1"] = working("mer-1")
	o := ports.PRObservation{Fetched: true, URL: "pr1", Mergeability: domain.MergeConflicting}
	if err := m.ApplyPRObservation(ctx, "mer-1", o); err != nil {
		t.Fatal(err)
	}
	if len(msg.msgs) != 1 || !strings.Contains(msg.msgs[0], "merge conflicts") {
		t.Fatalf("want merge-conflict nudge, got %v", msg.msgs)
	}
}

// TestPRObservation_MergeConflictReArmsAfterConflictClears is the regression
// test for #4528: Tallpine notified on the first conflict but never again, because
// the "merge-conflict:<url>" = "conflicting" signature sendOnce persists was
// never cleared. A PR rebased clean and then made conflicting again by a
// base-branch advance was silently swallowed as a duplicate.
func TestPRObservation_MergeConflictReArmsAfterConflictClears(t *testing.T) {
	// Every state that definitively rules a conflict out must re-arm; `blocked`
	// is deliberately excluded because the observer synthesizes it from
	// draft/CI/review facts even while provider mergeability is unknown.
	for _, state := range []domain.Mergeability{domain.MergeMergeable, domain.MergeUnstable} {
		t.Run(string(state), func(t *testing.T) {
			m, st, msg := newManager()
			st.sessions["mer-1"] = working("mer-1")
			apply := func(state domain.Mergeability) {
				t.Helper()
				if err := m.ApplyPRObservation(ctx, "mer-1", ports.PRObservation{Fetched: true, URL: "pr1", Mergeability: state}); err != nil {
					t.Fatal(err)
				}
			}

			apply(state)
			apply(domain.MergeConflicting)
			if len(msg.msgs) != 1 {
				t.Fatalf("first conflict should nudge once, got %v", msg.msgs)
			}
			apply(state)
			apply(domain.MergeConflicting)
			if len(msg.msgs) != 2 {
				t.Fatalf("conflict returning after %s should nudge again, got %d nudges: %v", state, len(msg.msgs), msg.msgs)
			}
		})
	}
}

// TestPRObservation_ConsecutiveMergeConflictsStayDeduplicated pins the other
// half of #4528: the re-arm must not weaken the dedup that stops an unchanged
// conflict from re-nudging on every poll.
func TestPRObservation_ConsecutiveMergeConflictsStayDeduplicated(t *testing.T) {
	m, st, msg := newManager()
	st.sessions["mer-1"] = working("mer-1")
	for range 3 {
		if err := m.ApplyPRObservation(ctx, "mer-1", ports.PRObservation{Fetched: true, URL: "pr1", Mergeability: domain.MergeConflicting}); err != nil {
			t.Fatal(err)
		}
	}
	if len(msg.msgs) != 1 {
		t.Fatalf("identical consecutive conflicts should nudge once, got %d: %v", len(msg.msgs), msg.msgs)
	}
}

// TestPRObservation_UnknownMergeabilityDoesNotReArm keeps the re-arm off the
// transient GitHub reports while it recomputes mergeability after a push or a
// retarget. Treating unknown as "conflict resolved" would re-nudge on every
// unknown → conflicting flap of a conflict that never went away.
func TestPRObservation_UnknownMergeabilityDoesNotReArm(t *testing.T) {
	for _, transient := range []domain.Mergeability{domain.MergeUnknown, domain.MergeBlocked, ""} {
		t.Run(string(transient), func(t *testing.T) {
			m, st, msg := newManager()
			st.sessions["mer-1"] = working("mer-1")
			for _, state := range []domain.Mergeability{domain.MergeConflicting, transient, domain.MergeConflicting} {
				if err := m.ApplyPRObservation(ctx, "mer-1", ports.PRObservation{Fetched: true, URL: "pr1", Mergeability: state}); err != nil {
					t.Fatal(err)
				}
			}
			if len(msg.msgs) != 1 {
				t.Fatalf("%q must not re-arm the conflict nudge, got %d nudges: %v", transient, len(msg.msgs), msg.msgs)
			}
		})
	}
}

// TestPRObservation_MergeConflictDedupSurvivesRestart covers both persistence
// directions of #4528 across a daemon restart, simulated by a fresh Manager
// over the same store: an unchanged conflict must stay quiet, and a conflict
// that cleared before the restart must be free to nudge again.
func TestPRObservation_MergeConflictDedupSurvivesRestart(t *testing.T) {
	conflicting := ports.PRObservation{Fetched: true, URL: "pr1", Mergeability: domain.MergeConflicting}

	t.Run("unchanged conflict stays deduplicated", func(t *testing.T) {
		st := newFakeStore()
		st.sessions["mer-1"] = working("mer-1")
		first := New(st, &fakeMessenger{})
		if err := first.ApplyPRObservation(ctx, "mer-1", conflicting); err != nil {
			t.Fatal(err)
		}

		restarted := &fakeMessenger{}
		if err := New(st, restarted).ApplyPRObservation(ctx, "mer-1", conflicting); err != nil {
			t.Fatal(err)
		}
		if len(restarted.msgs) != 0 {
			t.Fatalf("restart must not replay an already-sent conflict nudge, got %v", restarted.msgs)
		}
	})

	t.Run("cleared conflict re-arms across restart", func(t *testing.T) {
		st := newFakeStore()
		st.sessions["mer-1"] = working("mer-1")
		first := New(st, &fakeMessenger{})
		if err := first.ApplyPRObservation(ctx, "mer-1", conflicting); err != nil {
			t.Fatal(err)
		}
		if err := first.ApplyPRObservation(ctx, "mer-1", ports.PRObservation{Fetched: true, URL: "pr1", Mergeability: domain.MergeMergeable}); err != nil {
			t.Fatal(err)
		}

		restarted := &fakeMessenger{}
		if err := New(st, restarted).ApplyPRObservation(ctx, "mer-1", conflicting); err != nil {
			t.Fatal(err)
		}
		if len(restarted.msgs) != 1 {
			t.Fatalf("a conflict returning after a restart should nudge, got %v", restarted.msgs)
		}
	})
}

// TestPRObservation_ReArmLeavesOtherDedupEntriesIntact guards the blast radius
// of the re-arm: it must delete only this PR's merge-conflict key, so a
// resolved conflict cannot replay the CI-failure nudge the same PR row holds.
func TestPRObservation_ReArmLeavesOtherDedupEntriesIntact(t *testing.T) {
	m, st, msg := newManager()
	st.sessions["mer-1"] = working("mer-1")
	o := ports.PRObservation{
		Fetched:      true,
		URL:          "pr1",
		CI:           domain.CIFailing,
		Checks:       []ports.PRCheckObservation{{Name: "build", CommitHash: "c1", Status: domain.PRCheckFailed, LogTail: "boom"}},
		Mergeability: domain.MergeConflicting,
	}
	if err := m.ApplyPRObservation(ctx, "mer-1", o); err != nil {
		t.Fatal(err)
	}
	if len(msg.msgs) != 2 {
		t.Fatalf("want a CI and a merge-conflict nudge, got %d: %v", len(msg.msgs), msg.msgs)
	}

	o.Mergeability = domain.MergeMergeable
	if err := m.ApplyPRObservation(ctx, "mer-1", o); err != nil {
		t.Fatal(err)
	}
	if len(msg.msgs) != 2 {
		t.Fatalf("re-arming the conflict must not replay the unchanged CI nudge, got %d: %v", len(msg.msgs), msg.msgs)
	}
}

// TestPRObservation_ReArmSkipsStoreWriteWhenNothingArmed keeps a steadily
// mergeable PR off the write path: the re-arm persists only when it actually
// cleared an entry, so routine polls do not rewrite an unchanged payload.
func TestPRObservation_ReArmSkipsStoreWriteWhenNothingArmed(t *testing.T) {
	m, st, _ := newManager()
	st.sessions["mer-1"] = working("mer-1")
	for range 2 {
		if err := m.ApplyPRObservation(ctx, "mer-1", ports.PRObservation{Fetched: true, URL: "pr1", Mergeability: domain.MergeMergeable}); err != nil {
			t.Fatal(err)
		}
	}
	if st.signatureWrites != 0 {
		t.Fatalf("mergeable polls with nothing armed wrote the signature payload %d times, want 0", st.signatureWrites)
	}
}

// TestPRObservation_ReArmRetriesAfterFailedPersist covers the failure ->
// successful observation -> restart -> conflict path. The re-arm's in-memory
// delete stands even when the durable write fails, so a naive implementation
// would see nothing armed on the next mergeable observation, take the early
// return, and never retry — leaving the stale "conflicting" signature on disk
// to suppress the nudge after a restart, recreating #4528.
func TestPRObservation_ReArmRetriesAfterFailedPersist(t *testing.T) {
	conflicting := ports.PRObservation{Fetched: true, URL: "pr1", Mergeability: domain.MergeConflicting}
	mergeable := ports.PRObservation{Fetched: true, URL: "pr1", Mergeability: domain.MergeMergeable}

	st := newFakeStore()
	st.sessions["mer-1"] = working("mer-1")
	m := New(st, &fakeMessenger{})
	if err := m.ApplyPRObservation(ctx, "mer-1", conflicting); err != nil {
		t.Fatal(err)
	}

	st.signatureWriteErr = errors.New("db locked")
	if err := m.ApplyPRObservation(ctx, "mer-1", mergeable); err == nil {
		t.Fatal("a failed re-arm persist should surface to the observer")
	}

	// Persistence recovers. The next non-conflicting observation must retry the
	// durable write rather than short-circuit on the now-empty in-memory maps.
	st.signatureWriteErr = nil
	if err := m.ApplyPRObservation(ctx, "mer-1", mergeable); err != nil {
		t.Fatal(err)
	}

	restarted := &fakeMessenger{}
	if err := New(st, restarted).ApplyPRObservation(ctx, "mer-1", conflicting); err != nil {
		t.Fatal(err)
	}
	if len(restarted.msgs) != 1 {
		t.Fatalf("a re-arm that retried its persist must survive a restart, got %v", restarted.msgs)
	}
}

// TestPRObservation_ReArmStillNudgesInProcessAfterFailedPersist pins the other
// half of the retry contract: the failed persist must not roll the in-memory
// re-arm back, or a conflict returning before the write succeeds would be
// deduplicated away inside the running daemon.
func TestPRObservation_ReArmStillNudgesInProcessAfterFailedPersist(t *testing.T) {
	m, st, msg := newManager()
	st.sessions["mer-1"] = working("mer-1")
	conflicting := ports.PRObservation{Fetched: true, URL: "pr1", Mergeability: domain.MergeConflicting}
	if err := m.ApplyPRObservation(ctx, "mer-1", conflicting); err != nil {
		t.Fatal(err)
	}

	st.signatureWriteErr = errors.New("db locked")
	if err := m.ApplyPRObservation(ctx, "mer-1", ports.PRObservation{Fetched: true, URL: "pr1", Mergeability: domain.MergeMergeable}); err == nil {
		t.Fatal("a failed re-arm persist should surface to the observer")
	}
	st.signatureWriteErr = nil

	if err := m.ApplyPRObservation(ctx, "mer-1", conflicting); err != nil {
		t.Fatal(err)
	}
	if len(msg.msgs) != 2 {
		t.Fatalf("a conflict returning after a failed re-arm persist should still nudge, got %d: %v", len(msg.msgs), msg.msgs)
	}
}

// TestPRObservation_ReArmStoreFailureSurfacesWithoutLosingNudges checks the
// deferred-error contract: a failed re-arm persist is reported, but only after
// the independent CI nudge queued in the same observation has been sent.
func TestPRObservation_ReArmStoreFailureSurfacesWithoutLosingNudges(t *testing.T) {
	m, st, msg := newManager()
	st.sessions["mer-1"] = working("mer-1")
	if err := m.ApplyPRObservation(ctx, "mer-1", ports.PRObservation{Fetched: true, URL: "pr1", Mergeability: domain.MergeConflicting}); err != nil {
		t.Fatal(err)
	}

	st.signatureWriteErr = errors.New("db locked")
	err := m.ApplyPRObservation(ctx, "mer-1", ports.PRObservation{
		Fetched:      true,
		URL:          "pr1",
		CI:           domain.CIFailing,
		Checks:       []ports.PRCheckObservation{{Name: "build", CommitHash: "c1", Status: domain.PRCheckFailed, LogTail: "boom"}},
		Mergeability: domain.MergeMergeable,
	})
	if err == nil {
		t.Fatal("a failed re-arm persist should surface to the observer")
	}
	if len(msg.msgs) != 2 {
		t.Fatalf("the CI nudge must still be sent before the deferred re-arm error, got %d: %v", len(msg.msgs), msg.msgs)
	}
}

// TestPRObservation_ReArmClearsConflictWhileSessionExited is the regression
// test for the delivery-gate finding: a definitively-cleared observation must
// re-arm the merge-conflict dedup even when it arrives while the session is
// exited. Exited sessions are still polled, so the sequence
// conflicting -> exit -> mergeable -> restore -> conflicting must nudge on the
// final conflict; a re-arm placed behind the dead-session return would skip the
// clear and let the stale "conflicting" signature swallow the recurrence.
func TestPRObservation_ReArmClearsConflictWhileSessionExited(t *testing.T) {
	m, st, msg := newManager()
	st.sessions["mer-1"] = working("mer-1")
	conflicting := ports.PRObservation{Fetched: true, URL: "pr1", Mergeability: domain.MergeConflicting}
	mergeable := ports.PRObservation{Fetched: true, URL: "pr1", Mergeability: domain.MergeMergeable}

	if err := m.ApplyPRObservation(ctx, "mer-1", conflicting); err != nil {
		t.Fatal(err)
	}
	if len(msg.msgs) != 1 {
		t.Fatalf("first conflict should nudge, got %v", msg.msgs)
	}

	// The agent exits, then the PR is observed mergeable while exited. No nudge
	// is delivered (nowhere to write), but the re-arm bookkeeping must still run.
	exited := working("mer-1")
	exited.Activity.State = domain.ActivityExited
	st.sessions["mer-1"] = exited
	if err := m.ApplyPRObservation(ctx, "mer-1", mergeable); err != nil {
		t.Fatal(err)
	}
	if len(msg.msgs) != 1 {
		t.Fatalf("mergeable-while-exited must deliver nothing, got %v", msg.msgs)
	}

	// The agent is restored and the base advances into a fresh conflict. The
	// re-arm during the exited window must let this recurrence nudge again.
	st.sessions["mer-1"] = working("mer-1")
	if err := m.ApplyPRObservation(ctx, "mer-1", conflicting); err != nil {
		t.Fatal(err)
	}
	if len(msg.msgs) != 2 {
		t.Fatalf("a conflict returning after a clear-while-exited must nudge again, got %d: %v", len(msg.msgs), msg.msgs)
	}
}

// TestPRObservation_ReArmClearsConflictSurvivesTerminatedRestore covers the
// terminated variant of the same hazard: a terminated session is excluded from
// polling, so the clear typically arrives on the first observation after
// restore. The re-arm still runs ahead of the dead-session return, so even a
// clear observed in the terminated window (before restore is reflected) drops
// the stale signature and a later conflict nudges again.
func TestPRObservation_ReArmClearsConflictSurvivesTerminatedRestore(t *testing.T) {
	conflicting := ports.PRObservation{Fetched: true, URL: "pr1", Mergeability: domain.MergeConflicting}
	mergeable := ports.PRObservation{Fetched: true, URL: "pr1", Mergeability: domain.MergeMergeable}

	m, st, msg := newManager()
	st.sessions["mer-1"] = working("mer-1")
	if err := m.ApplyPRObservation(ctx, "mer-1", conflicting); err != nil {
		t.Fatal(err)
	}

	// Session terminates; a mergeable observation lands before restore. It must
	// re-arm despite the terminated gate returning before any delivery.
	terminated := working("mer-1")
	terminated.IsTerminated = true
	st.sessions["mer-1"] = terminated
	if err := m.ApplyPRObservation(ctx, "mer-1", mergeable); err != nil {
		t.Fatal(err)
	}
	if len(msg.msgs) != 1 {
		t.Fatalf("mergeable-while-terminated must deliver nothing, got %v", msg.msgs)
	}

	// Restored, then a fresh conflict: the re-arm during the terminated window
	// must let it nudge again rather than dedup against the stale signature.
	st.sessions["mer-1"] = working("mer-1")
	if err := m.ApplyPRObservation(ctx, "mer-1", conflicting); err != nil {
		t.Fatal(err)
	}
	if len(msg.msgs) != 2 {
		t.Fatalf("a conflict after a clear-while-terminated must nudge again, got %d: %v", len(msg.msgs), msg.msgs)
	}
}

// TestPRObservation_MergeConflictReachesNeedsInputSession is the regression
// test for #2173: a session parked awaiting the human (waiting_input) must
// still receive a merge-conflict nudge, because the human sitting at that
// prompt may be exactly who needs to act (rebase it themselves, or redirect
// the agent) — unlike CI-failure/review-feedback nudges, which only the agent
// can act on and which correctly wait for it to resume (see the sibling test
// below). Two states are still refused: a session blocked on a live permission
// dialog, and a waiting_input session on a harness that cannot prove that
// prompt is a genuine idle composer rather than a masked permission decision
// (codex maps permission-request to waiting_input) — the harness-aware gate the
// urgent route consults, so an unsolicited paste never answers a hidden dialog.
func TestPRObservation_MergeConflictReachesNeedsInputSession(t *testing.T) {
	const safeHarness = domain.AgentHarness("claude-code")
	const ambiguousHarness = domain.AgentHarness("codex")
	urgentGate := func(h domain.AgentHarness) bool { return h == safeHarness }
	cases := []struct {
		name      string
		state     domain.ActivityState
		harness   domain.AgentHarness
		wantNudge bool
	}{
		{"waiting_input on a blocked-signalling harness reaches the agent", domain.ActivityWaitingInput, safeHarness, true},
		{"waiting_input on an ambiguous harness stays suppressed", domain.ActivityWaitingInput, ambiguousHarness, false},
		{"blocked stays suppressed", domain.ActivityBlocked, safeHarness, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m, st, msg := newManager(WithUrgentNudgeGate(urgentGate))
			rec := working("mer-1")
			rec.Activity.State = tc.state
			rec.Harness = tc.harness
			st.sessions["mer-1"] = rec

			o := ports.PRObservation{Fetched: true, URL: "pr1", Mergeability: domain.MergeConflicting}
			if err := m.ApplyPRObservation(ctx, "mer-1", o); err != nil {
				t.Fatal(err)
			}
			gotNudge := len(msg.msgs) == 1
			if gotNudge != tc.wantNudge {
				t.Fatalf("nudge sent = %v (msgs=%v), want %v", gotNudge, msg.msgs, tc.wantNudge)
			}
			if gotNudge && !strings.Contains(msg.msgs[0], "merge conflicts") {
				t.Fatalf("want merge-conflict nudge, got %q", msg.msgs[0])
			}
		})
	}
}

// A PR stacked on an open parent (its target branch is the parent's source
// branch) is exempt from the merge-conflict nudge: conflicts there are expected
// until the parent merges.
func TestPRObservation_StackedChildConflictSuppressed(t *testing.T) {
	m, st, msg := newManager()
	st.sessions["mer-1"] = working("mer-1")
	st.prs["mer-1"] = []domain.PullRequest{
		{URL: "parent", SourceBranch: "tp/x", TargetBranch: "main"},
		{URL: "child", SourceBranch: "tp/x/auth", TargetBranch: "tp/x"},
	}
	o := ports.PRObservation{Fetched: true, URL: "child", Mergeability: domain.MergeConflicting}
	if err := m.ApplyPRObservation(ctx, "mer-1", o); err != nil {
		t.Fatal(err)
	}
	if len(msg.msgs) != 0 {
		t.Fatalf("stacked child conflict should be suppressed, got %v", msg.msgs)
	}
}

// The bottom-of-stack PR (not stacked on any open parent) still gets the
// merge-conflict nudge even when it has open stacked children.
func TestPRObservation_BottomOfStackConflictNudges(t *testing.T) {
	m, st, msg := newManager()
	st.sessions["mer-1"] = working("mer-1")
	st.prs["mer-1"] = []domain.PullRequest{
		{URL: "parent", SourceBranch: "tp/x", TargetBranch: "main"},
		{URL: "child", SourceBranch: "tp/x/auth", TargetBranch: "tp/x"},
	}
	o := ports.PRObservation{Fetched: true, URL: "parent", Mergeability: domain.MergeConflicting}
	if err := m.ApplyPRObservation(ctx, "mer-1", o); err != nil {
		t.Fatal(err)
	}
	if len(msg.msgs) != 1 || !strings.Contains(msg.msgs[0], "merge conflicts") {
		t.Fatalf("bottom-of-stack conflict should nudge, got %v", msg.msgs)
	}
}
