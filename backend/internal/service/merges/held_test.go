package merges_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/service/merges"
)

// B878: a merge notice for an orchestrator whose agent exited (not
// terminated) is held, not lost: after the grace it goes to the owner's Inbox
// once, and it is still delivered when the orchestrator is back.
func TestMergeNoticeHeldForExitedOrchestrator(t *testing.T) {
	now := time.Date(2026, 11, 26, 12, 0, 0, 0, time.UTC)
	clock := now
	backAt := now.Add(3 * time.Minute)
	prs := stubPRs{
		{URL: "u1", Number: 1, State: domain.PRStateMerged, LaneItemID: "A", MergedAt: now, UpdatedAt: now},
	}
	var sent []string
	var inbox []string
	var inboxAt []time.Time
	held := func(context.Context, domain.SessionID) bool { return clock.Before(backAt) }
	n := &merges.Notifier{
		Service: merges.New(merges.Deps{Store: prs, Now: func() time.Time { return now }}),
		Orchestrator: func(_ context.Context, _ domain.ProjectID, lane string) (domain.SessionID, bool) {
			return domain.SessionID("orch-" + lane), true
		},
		Send: func(_ context.Context, to domain.SessionID, msg string) error {
			if held(context.Background(), to) {
				return errors.New("no controller")
			}
			sent = append(sent, string(to)+": "+msg)
			return nil
		},
		Held: &merges.HeldPolicy{
			Held: held,
			Inbox: func(_ context.Context, _ domain.ProjectID, to domain.SessionID, key, body string) error {
				inbox = append(inbox, key)
				inboxAt = append(inboxAt, clock)
				if !strings.Contains(body, string(to)) || !strings.Contains(body, "#1") {
					t.Errorf("Inbox body = %q, want the orchestrator and the notice", body)
				}
				return nil
			},
			Grace: 2 * time.Minute,
			Now:   func() time.Time { return clock },
			After: func(d time.Duration) <-chan time.Time {
				clock = clock.Add(d)
				ch := make(chan time.Time, 1)
				ch <- clock
				return ch
			},
			Go: func(f func()) { f() },
		},
	}
	n.NotifyMerge(context.Background(), "p", "u1")
	if len(inbox) != 1 || inbox[0] != "merge-held:orch-:u1" || !inboxAt[0].Equal(now.Add(2*time.Minute)) {
		t.Fatalf("Inbox = %v at %v, want one held entry at the 2m grace", inbox, inboxAt)
	}
	if len(sent) != 1 || !strings.HasPrefix(sent[0], "orch-: ") || !strings.Contains(sent[0], "#1") {
		t.Fatalf("sent = %q, want the held notice delivered once when orch- is back", sent)
	}
}
