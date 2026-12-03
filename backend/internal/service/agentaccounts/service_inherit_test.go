package agentaccounts

import (
	"context"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/domain"
)

// memTimes is when memStore's defaults and bindings were set.
type memTimes struct {
	defaults map[domain.AgentAccountProvider]time.Time
	bound    map[domain.SessionID]time.Time
}

func (m *memStore) times() *memTimes {
	if m.at == nil {
		m.at = &memTimes{defaults: map[domain.AgentAccountProvider]time.Time{}, bound: map[domain.SessionID]time.Time{}}
	}
	return m.at
}

func (m *memStore) SetAgentAccountDefault(_ context.Context, p domain.AgentAccountProvider, id string, at time.Time) error {
	m.defaults[p], m.times().defaults[p] = id, at
	return nil
}

func (m *memStore) BindSessionAgentAccount(_ context.Context, id domain.SessionID, _ domain.AgentAccountProvider, accountID string, at time.Time) error {
	m.bindings[id], m.times().bound[id] = accountID, at
	return nil
}

func (m *memStore) GetAgentAccountDefaultSetAt(_ context.Context, p domain.AgentAccountProvider) (time.Time, bool, error) {
	at, ok := m.times().defaults[p]
	return at, ok, nil
}

func (m *memStore) GetSessionAgentAccountBinding(_ context.Context, id domain.SessionID, _ domain.AgentAccountProvider) (string, time.Time, bool, error) {
	accountID, ok := m.bindings[id]
	return accountID, m.times().bound[id], ok, nil
}

// An orchestrator the owner moved to a1 spawns its workers on a1, not on the
// device default.
func TestBindSessionLikeInheritsTheSourceAccount(t *testing.T) {
	svc, store := poolFixture(t, domain.AccountPlacementDefault, nil)
	store.bindings["orch"] = "a1"
	if err := svc.BindSessionLike(context.Background(), "worker", domain.HarnessClaudeCode, "orch"); err != nil {
		t.Fatal(err)
	}
	if got := store.bindings["worker"]; got != "a1" {
		t.Fatalf("worker bound %q, want the orchestrator's a1", got)
	}
}

func TestBindSessionLikeFallsBackToTheDefault(t *testing.T) {
	for _, tc := range []struct {
		name   string
		policy domain.AccountPlacement
		source string // the source session's binding; "" for none
		setup  func(*Service, *usageStore)
	}{
		{name: "source has no account", policy: domain.AccountPlacementDefault},
		{name: "source account was removed", policy: domain.AccountPlacementDefault, source: "gone"},
		{name: "source account is signed out", policy: domain.AccountPlacementDefault, source: "a1", setup: func(svc *Service, _ *usageStore) {
			claude := svc.providers[domain.AgentAccountProviderClaude].(*limitClaude)
			delete(claude.signedInAs, "/h/a1")
			svc.read(context.Background(), domain.AgentAccount{ID: "a1", Provider: domain.AgentAccountProviderClaude, Home: "/h/a1", Email: "a1@x.com"})
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc, store := poolFixture(t, tc.policy, nil)
			if tc.source != "" {
				store.bindings["orch"] = tc.source
			}
			if tc.setup != nil {
				tc.setup(svc, store)
			}
			if err := svc.BindSessionLike(context.Background(), "worker", domain.HarnessClaudeCode, "orch"); err != nil {
				t.Fatal(err)
			}
			if got := store.bindings["worker"]; got != "device-claude" {
				t.Fatalf("worker bound %q, want the device default", got)
			}
		})
	}
}

// A placement policy spreads new sessions on purpose; inheriting would undo it.
func TestBindSessionLikeLeavesPlacementInCharge(t *testing.T) {
	svc, store := poolFixture(t, domain.AccountPlacementMostHeadroom, map[string]float64{"device-claude": 80, "a1": 90, "a2": 10})
	store.bindings["orch"] = "a1"
	if err := svc.BindSessionLike(context.Background(), "worker", domain.HarnessClaudeCode, "orch"); err != nil {
		t.Fatal(err)
	}
	if got := store.bindings["worker"]; got != "a2" {
		t.Fatalf("worker bound %q, want placement's a2", got)
	}
}

// "Use for all sessions" sets the default before it moves anyone, and moves a
// busy orchestrator only after its turn: a worker it spawns meanwhile (or after
// its move failed) starts on the new default, not the account being left. Once
// the orchestrator is moved after the switch, its workers follow it again.
func TestBindSessionLikeYieldsToANewerDefault(t *testing.T) {
	ctx := context.Background()
	svc, store := poolFixture(t, domain.AccountPlacementDefault, nil)
	clock := time.Date(2026, 11, 25, 21, 0, 0, 0, time.UTC)
	svc.now = func() time.Time { clock = clock.Add(time.Second); return clock }
	if err := svc.SetDefault(ctx, "a1"); err != nil {
		t.Fatal(err)
	}
	if err := svc.CommitSession(ctx, "orch", domain.HarnessClaudeCode, "a1"); err != nil {
		t.Fatal(err)
	}
	if err := svc.SetDefault(ctx, "a2"); err != nil { // the switch; orch not moved yet
		t.Fatal(err)
	}
	if err := svc.BindSessionLike(ctx, "w1", domain.HarnessClaudeCode, "orch"); err != nil {
		t.Fatal(err)
	}
	if got := store.bindings["w1"]; got != "a2" {
		t.Fatalf("worker spawned before its orchestrator moved bound %q, want the new default a2", got)
	}
	if err := svc.CommitSession(ctx, "orch", domain.HarnessClaudeCode, "a1"); err != nil { // moved back by the owner
		t.Fatal(err)
	}
	if err := svc.BindSessionLike(ctx, "w2", domain.HarnessClaudeCode, "orch"); err != nil {
		t.Fatal(err)
	}
	if got := store.bindings["w2"]; got != "a1" {
		t.Fatalf("worker of an orchestrator moved after the switch bound %q, want its a1", got)
	}
}
