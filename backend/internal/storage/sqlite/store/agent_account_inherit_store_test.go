package store_test

import (
	"context"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/domain"
)

// Inheriting a spawner's account compares when it was bound with when the
// default was last picked, so both times must round-trip through SQLite.
func TestAgentAccountDefaultAndBindingTimesRoundTrip(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	p := domain.AgentAccountProviderClaude
	if _, known, err := s.GetAgentAccountDefaultSetAt(ctx, p); err != nil || known {
		t.Fatalf("no default yet: known=%v err=%v", known, err)
	}
	t0 := time.Date(2026, 11, 25, 21, 2, 3, 0, time.UTC)
	session := seedUsageSession(t, s, domain.HarnessClaudeCode)
	mustNoError(t, s.BindSessionAgentAccount(ctx, session.ID, p, "device-claude", t0))
	mustNoError(t, s.BindSessionAgentAccount(ctx, session.ID, p, "acct-b", t0.Add(time.Minute)))
	mustNoError(t, s.SetAgentAccountDefault(ctx, p, "device-claude", t0.Add(2*time.Minute)))

	setAt, known, err := s.GetAgentAccountDefaultSetAt(ctx, p)
	mustNoError(t, err)
	if !known || !setAt.Equal(t0.Add(2*time.Minute)) {
		t.Fatalf("default set at %v known=%v, want %v", setAt, known, t0.Add(2*time.Minute))
	}
	account, boundAt, bound, err := s.GetSessionAgentAccountBinding(ctx, session.ID, p)
	mustNoError(t, err)
	if !bound || account != "acct-b" || !boundAt.Equal(t0.Add(time.Minute)) {
		t.Fatalf("binding = %q at %v bound=%v, want acct-b at %v", account, boundAt, bound, t0.Add(time.Minute))
	}
	if _, _, bound, err := s.GetSessionAgentAccountBinding(ctx, "nobody", p); err != nil || bound {
		t.Fatalf("unbound session: bound=%v err=%v", bound, err)
	}
}
