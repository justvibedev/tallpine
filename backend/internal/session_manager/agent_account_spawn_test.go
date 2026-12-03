package sessionmanager

import (
	"context"
	"testing"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
)

// BindSessionLike binds the account the source session is bound to.
func (a *transitionAccounts) BindSessionLike(ctx context.Context, id domain.SessionID, harness domain.AgentHarness, source domain.SessionID) error {
	a.mu.Lock()
	inherited := a.bound[source]
	a.mu.Unlock()
	return a.BindSession(ctx, id, harness, inherited)
}

// A spawn without an explicit account starts on the account of the session it
// comes from: the orchestrator it replaces first, else the one that spawned it.
func TestSpawnBindsTheAccountOfTheSessionItComesFrom(t *testing.T) {
	for _, tc := range []struct {
		name string
		cfg  ports.SpawnConfig
		want string
	}{
		{"worker of a moved orchestrator", ports.SpawnConfig{ParentSessionID: "orch-1"}, "acct-b"},
		{"replacement of a moved orchestrator", ports.SpawnConfig{AccountSourceSessionID: "orch-1", ParentSessionID: "session-1"}, "acct-b"},
		{"an explicit account wins", ports.SpawnConfig{ParentSessionID: "orch-1", AgentAccountID: "device-claude"}, "device-claude"},
		{"no source uses the default", ports.SpawnConfig{}, "device-claude"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var log []string
			accounts := newTransitionAccounts(&log)
			accounts.bound["orch-1"] = "acct-b"
			m := &Manager{agentAccounts: accounts}
			cfg := tc.cfg
			cfg.Harness = domain.HarnessClaudeCode
			if err := m.bindSpawnAccount(context.Background(), "new-1", &cfg); err != nil {
				t.Fatal(err)
			}
			if got := accounts.boundTo("new-1"); got != tc.want {
				t.Fatalf("bound %q, want %q", got, tc.want)
			}
		})
	}
}
