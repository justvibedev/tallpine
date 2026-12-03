package httpd

import (
	"context"
	"log/slog"
	"net/http"

	"tallpine.eu/tallpine/backend/internal/brand"
	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/httpd/controllers"
	"tallpine.eu/tallpine/backend/internal/httpd/envelope"
	"tallpine.eu/tallpine/backend/internal/peeradmit"
	"tallpine.eu/tallpine/backend/internal/requestscope"
	"tallpine.eu/tallpine/backend/internal/sessiontoken"
)

// AgentScopeStore resolves the session or review a scoped token claims.
type AgentScopeStore interface {
	GetSession(ctx context.Context, id domain.SessionID) (domain.SessionRecord, bool, error)
	GetReviewByID(ctx context.Context, id string) (domain.Review, bool, error)
}

// agentScopes authenticates scoped agent tokens (TALLPINE_SESSION_TOKEN) and
// authorizes them against agentRules. See
// docs/adr/0008-scoped-agent-session-tokens.md.
type agentScopes struct {
	tokens *sessiontoken.Authority
	store  AgentScopeStore
	log    *slog.Logger
	// approvals reports whether a project lets its orchestrator answer worker
	// prompts (the orchestratorApprovals agent policy). Nil means no project
	// does, which is the fail-closed default.
	approvals func(ctx context.Context, project domain.ProjectID) bool
	// crossProject reports whether a project lets its orchestrator coordinate
	// with other projects (the crossProjectOrchestration agent policy), decided
	// per request. Nil means no project does.
	crossProject func(ctx context.Context, project domain.ProjectID) bool
	// creators says which project's orchestrator registered a project. Nil
	// means none did, so no orchestrator may configure or start another project.
	creators controllers.ProjectCreatorStore
	// evalMarked reports whether a project is marked eval (ProjectConfig.Eval).
	// Nil means none is, so no orchestrator gets eval access.
	evalMarked func(ctx context.Context, project domain.ProjectID) bool
	// lanesEnabled reads the orchestratorLanes policy per request. Nil means off.
	lanesEnabled func(ctx context.Context, project domain.ProjectID) bool
	// devMode reads the owner-set devMode policy per request. Nil means off.
	devMode func(ctx context.Context, project domain.ProjectID) bool
	// peers checks who is presenting each token. Nil admits everyone.
	peers *peeradmit.Checker
}

func newAgentScopes(tokens *sessiontoken.Authority, store AgentScopeStore, log *slog.Logger) *agentScopes {
	if tokens == nil || store == nil {
		return nil
	}
	return &agentScopes{tokens: tokens, store: store, log: loggerOrDefault(log)}
}

// serve handles a request that presented a scoped token: it answers 401 for
// an unverifiable token, 403 for a call outside the principal's capabilities,
// and otherwise passes the request on with the principal on its context.
// Every refusal is written to the daemon log as an audit record.
func (s *agentScopes) serve(w http.ResponseWriter, r *http.Request, token string, next http.Handler) {
	agent, reason := s.authenticate(r.Context(), token)
	if reason != "" {
		s.audit(r, requestscope.Agent{}, token, "unauthenticated", reason)
		envelope.WriteAPIError(w, r, http.StatusUnauthorized, "unauthorized", "SESSION_TOKEN_INVALID",
			"This session token is no longer valid: the session was relaunched or terminated, or the install token rotated. Restart the session's agent to get a fresh token.", nil)
		return
	}
	if !s.admitAgentPeer(w, r, agent) {
		return
	}
	if agent.Role == requestscope.RoleOrchestrator && s.crossProject != nil {
		// Decided from the live engine on every request, so a toggle in Settings
		// or a managed-policy change applies without a relaunch.
		agent.CrossProject = s.crossProject(r.Context(), agent.ProjectID)
		if agent.CrossProject {
			agent.Eval = evalChecker{scopes: s, creator: agent.ProjectID}
		}
	}
	if agent.Role == requestscope.RoleOrchestrator && s.devMode != nil && s.devMode(r.Context(), agent.ProjectID) && !devModeDenied(r.URL.Path) {
		agent.DevMode = true
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			s.auditDevMode(r, agent)
		}
		next.ServeHTTP(w, r.WithContext(requestscope.WithAgent(r.Context(), agent)))
		return
	}
	reason, cross := s.authorizeAgent(r, agent)
	if reason != "" {
		s.audit(r, agent, "", "forbidden", reason)
		envelope.WriteAPIError(w, r, http.StatusForbidden, "forbidden", "AGENT_SCOPE_FORBIDDEN",
			"An agent session token cannot "+r.Method+" "+r.URL.Path+": "+reason+
				". Agent tokens act only on their own session (orchestrators: on their own project); ask the user to do this in "+brand.ProductName+".", nil)
		return
	}
	if cross != "" {
		s.auditCross(r, agent, cross)
	}
	next.ServeHTTP(w, r.WithContext(requestscope.WithAgent(r.Context(), agent)))
}

func (s *agentScopes) authenticate(ctx context.Context, token string) (requestscope.Agent, string) {
	kind, id, ok := sessiontoken.Parse(token)
	if !ok {
		return requestscope.Agent{}, "malformed token"
	}
	switch kind {
	case sessiontoken.KindSession:
		rec, found, err := s.store.GetSession(ctx, domain.SessionID(id))
		if err != nil || !found {
			return requestscope.Agent{}, "unknown session"
		}
		if !s.tokens.VerifySession(token, rec.ID, rec.Metadata.BrowserCapabilityVerifier) {
			return requestscope.Agent{}, "token does not match the session's current launch"
		}
		if rec.IsTerminated {
			return requestscope.Agent{}, "session is terminated"
		}
		role := requestscope.RoleWorker
		if rec.Kind == domain.KindOrchestrator {
			role = requestscope.RoleOrchestrator
		}
		return requestscope.Agent{Role: role, SessionID: rec.ID, ProjectID: rec.ProjectID, ContextAnalyst: rec.Role == domain.SessionRoleContextAnalyst}, ""
	case sessiontoken.KindReviewer:
		review, found, err := s.store.GetReviewByID(ctx, id)
		if err != nil || !found {
			return requestscope.Agent{}, "unknown review"
		}
		if !s.tokens.VerifyReviewer(token, review.ID, review.SessionID) {
			return requestscope.Agent{}, "token does not match the review"
		}
		worker, found, err := s.store.GetSession(ctx, review.SessionID)
		if err != nil || !found || worker.IsTerminated {
			return requestscope.Agent{}, "reviewed session is gone"
		}
		return requestscope.Agent{Role: requestscope.RoleReviewer, SessionID: worker.ID, ProjectID: worker.ProjectID, ReviewID: review.ID}, ""
	}
	return requestscope.Agent{}, "unknown token kind"
}

// authorizeCross returns "" when agent may make request r, else why not. For an allowed request that reaches outside
// the agent's own project (crossProjectOrchestration), a label for the audit
// record.
func (s *agentScopes) authorizeCross(r *http.Request, agent requestscope.Agent) (reason, cross string) {
	segments := routeSegments(r)
	routeKnown := false
	for _, rule := range agentRules {
		if !rule.allowsMethod(r.Method) {
			continue
		}
		param, ok := rule.match(segments)
		if !ok {
			continue
		}
		if !rule.allowsRole(agent.Role) {
			routeKnown = true
			continue
		}
		return s.checkTarget(r, rule.target, param, agent)
	}
	if routeKnown {
		return "the " + string(agent.Role) + " role has no access to this route", ""
	}
	return "the route is not available to agents", ""
}

// crossOffReason is the refusal for a cross-project action while the policy is
// off, so the agent (and the person reading its transcript) learns the setting
// exists and where it lives.
const crossOffReason = "cross-project orchestration is off for this project (agent policy crossProjectOrchestration, Settings > Agent policy)"

// maxScopedBody bounds the request bodies the gate reads to apply scope.
const maxScopedBody = 64 << 10

// checkTarget returns "" when the target is allowed, else why not; cross is
// non-empty for an allowed request outside the agent's own project.
func (s *agentScopes) checkTarget(r *http.Request, target agentTarget, param string, agent requestscope.Agent) (reason, cross string) {
	ctx := r.Context()
	switch target {
	case targetNone:
		return "", ""
	case targetSelf:
		if domain.SessionID(param) == agent.SessionID {
			return "", ""
		}
		return "it targets another session", ""
	case targetOwnProject:
		if param != "" && domain.ProjectID(param) == agent.ProjectID {
			return "", ""
		}
		return "it targets another project", ""
	case targetOwnReview:
		if param != "" && param == agent.ReviewID {
			return "", ""
		}
		return "it targets another review", ""
	case targetOwnOrEvalProject:
		if param != "" && domain.ProjectID(param) == agent.ProjectID {
			return "", ""
		}
		if agent.EvalAccess(ctx, domain.ProjectID(param)) {
			return "", "eval_project_access"
		}
		return "it targets another project (an orchestrator reaches only an eval project its own project created)", ""
	case targetOwnOrCreatedProject:
		if param != "" && domain.ProjectID(param) == agent.ProjectID {
			return "", ""
		}
		return s.checkCreatedProject(r, domain.ProjectID(param), agent)
	case targetCreatedProject:
		if param != "" && domain.ProjectID(param) == agent.ProjectID && agent.Role == requestscope.RoleOrchestrator {
			return ownConfigReason, ""
		}
		return s.checkCreatedProject(r, domain.ProjectID(param), agent)
	case targetNewProject:
		return s.checkNewProject(r, agent)
	case targetStartOrchestrator:
		return s.checkStartOrchestrator(r, agent)
	case targetEndLane:
		return s.checkEndLane(r, agent)
	}
	evalOK := false
	switch target {
	case targetVisibleOrEval:
		target, evalOK = targetVisible, true
	case targetMessageOrEval:
		target, evalOK = targetMessage, true
	case targetProjectOrEval:
		target, evalOK = targetProject, true
	}
	id := domain.SessionID(param)
	if target == targetWorkerTasks {
		return s.checkWorkerTasks(ctx, id, agent), ""
	}
	if target == targetWorkerApprovals {
		return s.checkWorkerApprovals(ctx, id, agent), ""
	}
	if id == agent.SessionID {
		return "", ""
	}
	rec, found, err := s.store.GetSession(ctx, id)
	if err == nil && !found {
		return "session " + string(id) + " was not found (it may have been deleted); do not escalate to the user", ""
	}
	if err != nil {
		return "it targets another session", ""
	}
	if agent.ProjectID == "" {
		return "it targets a session of another project", ""
	}
	if rec.ProjectID != agent.ProjectID {
		// A session of an eval project the caller's project created, on the
		// four routes that opt in (see targetVisibleOrEval).
		if evalOK && agent.EvalAccess(ctx, rec.ProjectID) {
			return "", "eval_project_access"
		}
		// Another project's orchestrator may be read and messaged, never its
		// workers or anything else, and only when the sender's own project opted
		// in. The recipient's setting is not consulted.
		if (target == targetVisible || target == targetMessage) && agent.Role == requestscope.RoleOrchestrator && rec.Kind == domain.KindOrchestrator {
			if agent.CrossProject {
				return "", "orchestrator_access"
			}
			return "it targets an orchestrator of another project: " + crossOffReason, ""
		}
		return "it targets a session of another project", ""
	}
	switch target {
	case targetVisible:
		if agent.CanSee(rec.ID, rec.ProjectID, rec.Kind) {
			return "", ""
		}
	case targetProject:
		if agent.Role == requestscope.RoleOrchestrator {
			return "", ""
		}
	case targetMessage:
		if agent.Role == requestscope.RoleOrchestrator || rec.Kind == domain.KindOrchestrator {
			return "", ""
		}
	}
	return "it targets another session", ""
}

func (s *agentScopes) audit(r *http.Request, agent requestscope.Agent, token, outcome, reason string) {
	attrs := []any{
		"audit", "agent_scope", "outcome", outcome, "reason", reason,
		"method", r.Method, "path", r.URL.Path, "remote", r.RemoteAddr,
	}
	if agent.Role != "" {
		attrs = append(attrs, "role", string(agent.Role), "session", string(agent.SessionID), "project", string(agent.ProjectID))
		if agent.ReviewID != "" {
			attrs = append(attrs, "review", agent.ReviewID)
		}
	} else if kind, id, ok := sessiontoken.Parse(token); ok {
		// The claimed id only: the token itself is a credential.
		attrs = append(attrs, "claimed_kind", string(kind), "claimed_id", id)
	}
	s.log.Warn("daemon refused an agent request", attrs...)
}
