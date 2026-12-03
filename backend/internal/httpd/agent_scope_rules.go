package httpd

import (
	"net/http"
	"net/url"
	"strings"

	"tallpine.eu/tallpine/backend/internal/requestscope"
)

// agentTarget is what a rule's path parameter must name for the caller.
type agentTarget int

const (
	// targetNone: the route names no session; the role gate is the whole
	// check here, and the handler enforces body-level scope (see
	// controllers.scopedAgent).
	targetNone agentTarget = iota
	// targetSelf: the caller's own session (a reviewer's: the worker under
	// review).
	targetSelf
	// targetVisible: a session requestscope.Agent.CanSee allows.
	targetVisible
	// targetProject: workers their own session, orchestrators any session of
	// their project.
	targetProject
	// targetMessage: workers their project's orchestrators, orchestrators any
	// session of their project.
	targetMessage
	// targetWorkerApprovals: a worker session of the caller's project, not the
	// caller itself, while the project's orchestratorApprovals policy is on.
	targetWorkerApprovals
	// targetWorkerTasks: the caller's own session, or for an orchestrator a
	// worker session of its own project. Nothing else.
	targetWorkerTasks
	// targetOwnProject: the caller's own project id.
	targetOwnProject
	// targetOwnReview: a reviewer's own review session id.
	targetOwnReview
	// targetOwnOrCreatedProject: the caller's own project id, or for an
	// orchestrator whose project opted in (crossProjectOrchestration) a project
	// its own project created.
	targetOwnOrCreatedProject
	// targetOwnOrEvalProject: the caller's own project, or for an orchestrator
	// whose project opted in an eval project its own project created
	// (Agent.EvalAccess). Workers and reviewers get the own project only.
	targetOwnOrEvalProject
	// targetVisibleOrEval, targetMessageOrEval and targetProjectOrEval are the
	// base target plus, for an orchestrator, the sessions of an eval project its
	// own project created (Agent.EvalAccess). Only the rules for session get,
	// send, usage and kill use them; every other session route stays own-project.
	targetVisibleOrEval
	targetMessageOrEval
	targetProjectOrEval
	// targetCreatedProject: an opted-in orchestrator's created project only.
	targetCreatedProject
	// targetNewProject: an opted-in orchestrator registering a project; the
	// body is checked here.
	targetNewProject
	// targetStartOrchestrator: an opted-in orchestrator starting the
	// orchestrator of a project its own project created; the body is checked
	// here.
	targetStartOrchestrator
	// targetEndLane: the main orchestrator ending a lane of its own project
	// (policy orchestratorLanes).
	targetEndLane
)

var (
	workerUp     = []requestscope.AgentRole{requestscope.RoleWorker, requestscope.RoleOrchestrator}
	orchestrator = []requestscope.AgentRole{requestscope.RoleOrchestrator}
	reviewer     = []requestscope.AgentRole{requestscope.RoleReviewer}
	anyAgent     = []requestscope.AgentRole{requestscope.RoleWorker, requestscope.RoleOrchestrator, requestscope.RoleReviewer}
)

// agentRules is the complete allowlist for scoped agent tokens; every other
// route (including /mux, /shutdown, pprof, settings, mobile, shell terminals,
// account management, and every input resolution) is refused; so is every
// approval resolution except an opted-in project's orchestrator answering its
// workers.
// The first rule whose method and pattern match decides. A GET rule also
// allows HEAD. Patterns use chi syntax: {param} is one segment, a trailing *
// any remainder; the rule's single {param} is what its target checks.
var baseAgentRules = []agentRule{
	// Discovery.
	{"GET", "/api/v1/agents", workerUp, targetNone},
	{"POST", "/api/v1/agents/refresh", orchestrator, targetNone},
	{"POST", "/api/v1/agents/readiness/ensure", orchestrator, targetNone},
	{"GET", "/api/v1/projects", workerUp, targetNone}, // filtered to the own project
	{"GET", "/api/v1/projects/{id}", workerUp, targetOwnOrCreatedProject},
	{"GET", "/api/v1/orchestrators", workerUp, targetNone}, // filtered by CanSee
	{"GET", "/api/v1/orchestrators/{id}", workerUp, targetVisible},
	{"GET", "/api/v1/sessions", workerUp, targetNone}, // filtered by CanSee
	{"GET", "/api/v1/sessions/{sessionId}", workerUp, targetVisibleOrEval},
	{"GET", "/api/v1/sessions/{sessionId}", reviewer, targetSelf},

	// Silent-failure health: filtered to the own project by the controller.
	{"GET", "/api/v1/health/silent-failures", orchestrator, targetNone},

	// Reporting, activity, and coordination.
	{"POST", "/api/v1/reports", workerUp, targetNone},    // own session only
	{"GET", "/api/v1/reports", orchestrator, targetNone}, // own project only
	{"POST", "/api/v1/sessions/{sessionId}/activity", workerUp, targetSelf},
	{"GET", "/api/v1/sessions/{sessionId}/cleared-context-note", workerUp, targetSelf},
	// GitHub credentials for the helper mode of the agent policy, own session
	// only (a reviewer's own session is the worker under review). The daemon
	// re-decides the policy per request and audits every issue.
	{"POST", "/api/v1/sessions/{sessionId}/github-credential", anyAgent, targetSelf},
	// Commit in the own worktree for a sandboxed worker (fixed git argv, no push).
	{"POST", "/api/v1/sessions/{sessionId}/commit", workerUp, targetSelf},
	{"POST", "/api/v1/reviews/{reviewSessionID}/activity", reviewer, targetOwnReview},
	{"POST", "/api/v1/sessions/{sessionId}/send", workerUp, targetMessageOrEval},
	{"POST", "/api/v1/sessions/{sessionId}/conversation/steer-or-send", workerUp, targetMessage},
	{"POST", "/api/v1/sessions/{sessionId}/pr/claim", workerUp, targetProject},
	{"POST", "/api/v1/sessions/{sessionId}/background-tasks/stop", workerUp, targetWorkerTasks},
	// The PR controller checks the PR's owning session (merge: orchestrators
	// only, within their project).
	{"POST", "/api/v1/prs/{id}/resolve-comments", workerUp, targetNone},
	{"POST", "/api/v1/prs/{id}/merge", orchestrator, targetNone},
	{"POST", "/api/v1/prs/{id}/merge-preflight", orchestrator, targetNone},
	// Cues: create and list the own project's, never invoke or edit them.
	{"GET,POST", "/api/v1/projects/{projectId}/cues", workerUp, targetOwnProject},
	// Backlog: any agent files into the own project's inbox (a worker's POST is
	// forced to the inbox server-side) and reads it; only the orchestrator
	// edits, reorders, closes, links or sets fields.
	{"GET", "/api/v1/backlog/inbox-counts", orchestrator, targetNone}, // own project only
	{"GET,POST", "/api/v1/projects/{projectId}/backlog", workerUp, targetOwnOrEvalProject},
	// Merge digest: read-only view of recently merged and in-flight PRs.
	{"GET", "/api/v1/projects/{projectId}/merges", workerUp, targetOwnProject},
	// Durable orchestrator intents: only the orchestrator, own project.
	{"GET,POST", "/api/v1/projects/{projectId}/intents", orchestrator, targetOwnProject},
	{"POST", "/api/v1/projects/{projectId}/intents/{intentId}/done", orchestrator, targetOwnProject},
	// Backlog run mode: only the orchestrator reads or writes runs (the owner's
	// UI is not an agent); the daemon gate TALLPINE_BACKLOG_RUN answers 404 when off.
	{"GET,POST", "/api/v1/projects/{projectId}/backlog-runs", orchestrator, targetOwnProject},
	{"GET", "/api/v1/projects/{projectId}/backlog-runs/{runRef}", orchestrator, targetOwnProject},
	{"PUT", "/api/v1/projects/{projectId}/backlog-runs/{runRef}/plan", orchestrator, targetOwnProject},
	{"POST", "/api/v1/projects/{projectId}/backlog-runs/{runRef}/pause", orchestrator, targetOwnProject},
	{"POST", "/api/v1/projects/{projectId}/backlog-runs/{runRef}/resume", orchestrator, targetOwnProject},
	{"POST", "/api/v1/projects/{projectId}/backlog-runs/{runRef}/stop", orchestrator, targetOwnProject},
	{"POST", "/api/v1/projects/{projectId}/backlog-runs/{runRef}/finish", orchestrator, targetOwnProject},
	{"POST", "/api/v1/projects/{projectId}/backlog-runs/{runRef}/items/{ref}", orchestrator, targetOwnProject},
	{"GET", "/api/v1/projects/{projectId}/backlog/{ref}/usage", orchestrator, targetOwnProject},
	// Plans (B205): a worker reads; only the planner session recorded on the
	// plan submits (the service checks the session), the orchestrator starts,
	// answers, approves (with the owner's message), relays comments and
	// re-plans; the planner accepts a comment (B831).
	{"GET", "/api/v1/projects/{projectId}/backlog/{ref}/plan", workerUp, targetOwnOrEvalProject},
	{"POST", "/api/v1/projects/{projectId}/backlog/{ref}/plan/questions", workerUp, targetOwnProject},
	{"POST", "/api/v1/projects/{projectId}/backlog/{ref}/plan/submit", workerUp, targetOwnProject},
	{"POST", "/api/v1/projects/{projectId}/backlog/{ref}/plan/accept-comment", workerUp, targetOwnProject},
	{"POST", "/api/v1/projects/{projectId}/backlog/{ref}/plan", orchestrator, targetOwnOrEvalProject},
	{"POST", "/api/v1/projects/{projectId}/backlog/{ref}/plan/replan", orchestrator, targetOwnProject},
	{"POST", "/api/v1/projects/{projectId}/backlog/{ref}/plan/cancel", orchestrator, targetOwnProject},
	{"POST", "/api/v1/projects/{projectId}/backlog/{ref}/plan/answers", orchestrator, targetOwnOrEvalProject},
	{"POST", "/api/v1/projects/{projectId}/backlog/{ref}/plan/defaults", orchestrator, targetOwnOrEvalProject},
	{"POST", "/api/v1/projects/{projectId}/backlog/{ref}/plan/approve", orchestrator, targetOwnOrEvalProject},
	{"POST", "/api/v1/projects/{projectId}/backlog/{ref}/plan/build-anyway", orchestrator, targetOwnProject},
	{"POST", "/api/v1/projects/{projectId}/backlog/{ref}/plan/comment", orchestrator, targetOwnOrEvalProject},
	// Owner asks (B698): only an orchestrator files, lists, relays an answer to
	// or withdraws an ask, own project; the owner's UI answers directly.
	{"GET,POST", "/api/v1/projects/{projectId}/asks", orchestrator, targetOwnProject},
	{"POST", "/api/v1/projects/{projectId}/asks/{ref}/answer", orchestrator, targetOwnProject},
	{"POST", "/api/v1/projects/{projectId}/asks/{ref}/withdraw", orchestrator, targetOwnProject},
	{"GET", "/api/v1/projects/{projectId}/backlog/next", workerUp, targetOwnProject},
	{"POST", "/api/v1/projects/{projectId}/backlog/reorder", orchestrator, targetOwnProject},
	{"GET", "/api/v1/projects/{projectId}/backlog/{ref}", workerUp, targetOwnOrEvalProject},
	{"PATCH,DELETE", "/api/v1/projects/{projectId}/backlog/{ref}", orchestrator, targetOwnProject},
	{"POST", "/api/v1/projects/{projectId}/backlog/purge", orchestrator, targetOwnProject},
	{"POST", "/api/v1/projects/{projectId}/backlog/{ref}/state", orchestrator, targetOwnOrEvalProject},
	{"POST,DELETE", "/api/v1/projects/{projectId}/backlog/{ref}/links", orchestrator, targetOwnProject},
	{"PUT,DELETE", "/api/v1/projects/{projectId}/backlog/{ref}/fields/{key}", orchestrator, targetOwnProject},
	{"POST", "/api/v1/sessions/{sessionId}/reviews/trigger", workerUp, targetProject},
	{"POST", "/api/v1/sessions/{sessionId}/reviews/cancel", workerUp, targetProject},
	{"GET", "/api/v1/sessions/{sessionId}/reviews", reviewer, targetSelf},
	{"POST", "/api/v1/sessions/{sessionId}/reviews/submit", reviewer, targetSelf},
	{"GET", "/api/v1/sessions/{sessionId}/pr", reviewer, targetSelf},
	// POST /api/v1/sessions/{sessionId}/review-feedback is deliberately absent:
	// it is a person's send button on a review card, delivered as user-authored.
	// Agents message a session through /send, which frames them as themselves.

	// Worker prompts: an orchestrator lists and resolves the pending approvals
	// of its project's workers only when the project opts in (policy
	// orchestratorApprovals, off by default, managed policy can force it off).
	// A worker's in-chat question (listed with the approvals) is answered the
	// same way. Side chats and reviewer conversations stay human-only.
	{"GET", "/api/v1/sessions/{sessionId}/conversation/approvals", orchestrator, targetWorkerApprovals},
	{"POST", "/api/v1/sessions/{sessionId}/conversation/approvals/{requestId}/resolve", orchestrator, targetWorkerApprovals},
	{"POST", "/api/v1/sessions/{sessionId}/conversation/inputs/{requestId}/resolve", orchestrator, targetWorkerApprovals},

	// Cross-project orchestration (policy crossProjectOrchestration, off by
	// default, decided live for the orchestrator's own project): register a
	// project, configure it and start its orchestrator, only for projects the
	// caller's project created. Worker and reviewer tokens never match.
	{"POST", "/api/v1/projects", orchestrator, targetNewProject},
	{"PUT", "/api/v1/projects/{id}", orchestrator, targetCreatedProject},
	{"PUT", "/api/v1/projects/{id}/config", orchestrator, targetCreatedProject},
	// An orchestrator may edit its own project's two rules text fields and
	// nothing else; the handler takes no other field. Workers may not: a
	// worker rewriting the instructions it and its peers run under would let
	// one misled worker persist directions across the project.
	{"PUT", "/api/v1/projects/{id}/rules", orchestrator, targetOwnProject},
	// Settings by key (B202): agents read the schema, app values and their own
	// project's values and change log (sensitive values redacted); an
	// orchestrator changes its own project's settings. The project is in the
	// query or body, so the handler and settingswrite check it, along with each
	// key's writers and tighten-only agent policy.
	{"GET", "/api/v1/settings/schema", workerUp, targetNone},
	{"GET", "/api/v1/settings/values", workerUp, targetNone},
	{"GET", "/api/v1/settings/changes", workerUp, targetNone},
	{"PATCH", "/api/v1/settings/values", orchestrator, targetNone},
	{"POST", "/api/v1/orchestrators", orchestrator, targetStartOrchestrator},
	{"POST", "/api/v1/orchestrators/end", orchestrator, targetEndLane},

	// Orchestration within the own project.
	{"POST", "/api/v1/sessions", orchestrator, targetNone},         // own project, worker kind, no approval override
	{"POST", "/api/v1/sessions/cleanup", orchestrator, targetNone}, // own project only
	// Handoff replaces the orchestrator itself, so only its own session may
	// ask; workers keep running.
	{"POST", "/api/v1/orchestrators/{id}/handoff", orchestrator, targetSelf},
	{"GET,POST", "/api/v1/orchestrators/{id}/research", orchestrator, targetSelf},
	{"POST", "/api/v1/sessions/{sessionId}/kill", orchestrator, targetProjectOrEval},
	{"POST", "/api/v1/sessions/{sessionId}/restore", orchestrator, targetProject},
	{"POST", "/api/v1/sessions/{sessionId}/exit-agent", orchestrator, targetProject},
	{"POST", "/api/v1/sessions/{sessionId}/resume-agent", orchestrator, targetProject},
	{"POST", "/api/v1/sessions/{sessionId}/rollback", orchestrator, targetProject},
	{"PATCH", "/api/v1/sessions/{sessionId}", orchestrator, targetProject},

	// Reading session state: workers their own, orchestrators their project's.
	{"GET", "/api/v1/sessions/{sessionId}/pr", workerUp, targetProject},
	{"GET", "/api/v1/sessions/{sessionId}/pr/{prNumber}/files", workerUp, targetProject},
	{"GET", "/api/v1/sessions/{sessionId}/pr/{prNumber}/file", workerUp, targetProject},
	{"GET", "/api/v1/sessions/{sessionId}/pr/{prNumber}/file/revision", workerUp, targetProject},
	{"GET", "/api/v1/sessions/{sessionId}/history", workerUp, targetProject},
	{"GET", "/api/v1/sessions/{sessionId}/reviews", workerUp, targetProject},
	{"GET", "/api/v1/sessions/{sessionId}/conversation", workerUp, targetProject},
	{"GET", "/api/v1/sessions/{sessionId}/usage", workerUp, targetProjectOrEval},
	{"GET", "/api/v1/sessions/{sessionId}/interface-transition", workerUp, targetProject},
	{"GET", "/api/v1/sessions/{sessionId}/workspace/manifest", workerUp, targetProject},
	{"GET", "/api/v1/sessions/{sessionId}/workspace/history", workerUp, targetProject},
	{"GET", "/api/v1/sessions/{sessionId}/workspace/branches", workerUp, targetProject},
	{"GET", "/api/v1/sessions/{sessionId}/workspace/files", workerUp, targetProject},
	{"GET", "/api/v1/sessions/{sessionId}/workspace/file", workerUp, targetProject},
	{"GET", "/api/v1/sessions/{sessionId}/workspace/file/blob", workerUp, targetProject},
	{"GET", "/api/v1/sessions/{sessionId}/workspace/file/revision", workerUp, targetProject},
	{"GET", "/api/v1/sessions/{sessionId}/workspace/search", workerUp, targetProject},
	{"GET", "/api/v1/sessions/{sessionId}/workspace/resolve", workerUp, targetProject},
	{"GET", "/api/v1/sessions/{sessionId}/workspace/tree", workerUp, targetProject},
	{"GET", "/api/v1/sessions/{sessionId}/workspace/events", workerUp, targetProject},
	{"POST", "/api/v1/sessions/{sessionId}/workspace/diffs", workerUp, targetProject},
	{"POST", "/api/v1/sessions/{sessionId}/workspace/history/selection", workerUp, targetProject},
	{"GET", "/api/v1/sessions/{sessionId}/artifact-files/*", workerUp, targetProject},
	{"GET", "/api/v1/sessions/{sessionId}/artifact-versions", workerUp, targetProject},
	{"GET", "/api/v1/sessions/{sessionId}/artifact-versions/{version}", workerUp, targetProject},
	{"GET", "/api/v1/sessions/{sessionId}/renders/{renderId}", workerUp, targetProject},
	{"GET", "/api/v1/sessions/{sessionId}/preview", workerUp, targetProject},
	{"GET", "/api/v1/sessions/{sessionId}/preview/server", workerUp, targetProject},

	// The agent's own preview, browser, renders, and artifacts.
	{"POST,DELETE", "/api/v1/sessions/{sessionId}/preview", workerUp, targetSelf},
	{"GET", "/api/v1/sessions/{sessionId}/preview/file-url", workerUp, targetSelf},
	{"POST,DELETE", "/api/v1/sessions/{sessionId}/preview/server", workerUp, targetSelf},
	{"GET,POST,PUT,PATCH,DELETE", "/api/v1/sessions/{sessionId}/preview/app/*", workerUp, targetSelf},
	{"GET,POST", "/api/v1/sessions/{sessionId}/agent-browser/*", workerUp, targetSelf},
	{"POST", "/api/v1/sessions/{sessionId}/renders", workerUp, targetSelf},
	{"POST", "/api/v1/sessions/{sessionId}/renders/check", workerUp, targetSelf},
	{"POST", "/api/v1/sessions/{sessionId}/renders/{renderId}/artifact", workerUp, targetSelf},
	{"PUT,DELETE", "/api/v1/sessions/{sessionId}/artifact-files", workerUp, targetSelf},
	{"POST", "/api/v1/sessions/{sessionId}/artifact-versions/restore", workerUp, targetSelf},
	{"POST", "/api/v1/sessions/{sessionId}/artifact-versions/sync", workerUp, targetSelf},
	// The browser service checks TALLPINE_BROWSER_CAPABILITY, which is bound to
	// the caller's own session.
	{"GET", "/api/v1/browser/status", workerUp, targetNone},
	{"POST", "/api/v1/browser/commands", workerUp, targetNone},
}

type agentRule struct {
	methods string
	pattern string
	roles   []requestscope.AgentRole
	target  agentTarget
}

func (rule agentRule) allowsMethod(method string) bool {
	if method == http.MethodHead {
		method = http.MethodGet
	}
	for _, m := range strings.Split(rule.methods, ",") {
		if m == method {
			return true
		}
	}
	return false
}

func (rule agentRule) allowsRole(role requestscope.AgentRole) bool {
	for _, r := range rule.roles {
		if r == role {
			return true
		}
	}
	return false
}

// match reports whether path segments fit the rule's pattern and returns the
// (unescaped) value of its {param}, if any.
func (rule agentRule) match(segments []string) (string, bool) {
	pattern := strings.Split(strings.TrimPrefix(rule.pattern, "/"), "/")
	param := ""
	for i, want := range pattern {
		if want == "*" && i == len(pattern)-1 {
			return param, true
		}
		if i >= len(segments) {
			return "", false
		}
		got := segments[i]
		if strings.HasPrefix(want, "{") && strings.HasSuffix(want, "}") {
			if got == "" {
				return "", false
			}
			if i == firstParamIndex(pattern) {
				unescaped, err := url.PathUnescape(got)
				if err != nil {
					return "", false
				}
				param = unescaped
			}
			continue
		}
		if got != want {
			return "", false
		}
	}
	return param, len(segments) == len(pattern)
}

func firstParamIndex(pattern []string) int {
	for i, segment := range pattern {
		if strings.HasPrefix(segment, "{") {
			return i
		}
	}
	return -1
}

// routeSegments splits the path chi routes on: the escaped form when the URL
// carries one, so an encoded slash stays inside its segment exactly as chi
// sees it.
func routeSegments(r *http.Request) []string {
	path := r.URL.Path
	if r.URL.RawPath != "" {
		path = r.URL.RawPath
	}
	return strings.Split(strings.TrimPrefix(path, "/"), "/")
}
