package agentaccounts

import (
	"context"

	"tallpine.eu/tallpine/backend/internal/domain"
)

// BindSessionLike binds a new session to the account source runs on for
// harness's provider: the workers an orchestrator spawns, and the orchestrator
// that replaces another, start where the owner moved that session instead of
// on the provider's default. A default picked after source's account wins
// (a switch for all sessions that has not moved source yet, or failed to), as
// does a placement policy; then, and when source has no account of the
// provider or its account cannot launch now, it binds as BindSession with no
// account does.
func (s *Service) BindSessionLike(ctx context.Context, id domain.SessionID, harness domain.AgentHarness, source domain.SessionID) error {
	p, ok := domain.AgentAccountProviderFor(harness)
	if !ok || s.providers[p] == nil || source == "" || s.placementPolicy() != domain.AccountPlacementDefault {
		return s.BindSession(ctx, id, harness, "")
	}
	if account, ok := s.inheritable(ctx, source, p); ok {
		return s.store.BindSessionAgentAccount(ctx, id, p, account.ID, s.now())
	}
	return s.BindSession(ctx, id, harness, "")
}

// inheritable is source's bound account of p when a new session can start on
// it: chosen after the default was last picked, still saved, not being
// removed, not known to be signed out or to hold another login, and its
// folder ready.
func (s *Service) inheritable(ctx context.Context, source domain.SessionID, p domain.AgentAccountProvider) (domain.AgentAccount, bool) {
	accountID, boundAt, bound, err := s.store.GetSessionAgentAccountBinding(ctx, source, p)
	if err != nil || !bound || s.beingRemoved(accountID) {
		return domain.AgentAccount{}, false
	}
	// A default picked when (or after) source was bound is the newer choice.
	if setAt, known, err := s.store.GetAgentAccountDefaultSetAt(ctx, p); err != nil || (known && !boundAt.After(setAt)) {
		return domain.AgentAccount{}, false
	}
	account, err := s.find(ctx, accountID)
	if err != nil || account.Provider != p {
		return domain.AgentAccount{}, false
	}
	if r := s.cachedReading(account.ID); r.knownUnusable() {
		// The user may have signed it in outside Tallpine since an old reading.
		if s.now().Sub(r.at) <= freshFor || s.read(ctx, account).knownUnusable() {
			return domain.AgentAccount{}, false
		}
	}
	if err := s.prepare(s.providers[p], account.Home); err != nil {
		return domain.AgentAccount{}, false
	}
	return account, true
}
