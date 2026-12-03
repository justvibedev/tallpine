package httpd

import (
	"context"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/httpd/controllers"
	"tallpine.eu/tallpine/backend/internal/reviewfeedback"
	prsvc "tallpine.eu/tallpine/backend/internal/service/pr"
	reviewsvc "tallpine.eu/tallpine/backend/internal/service/review"
	"tallpine.eu/tallpine/backend/internal/sessiontoken"
)

// SessionsDeps backs sessions: lifecycle, messaging, usage, reports, PRs and reviews, and scoped agent tokens.
type SessionsDeps struct {
	Sessions          controllers.SessionService
	ArtifactVersions  controllers.ArtifactVersionService
	DesktopWorkspaces controllers.DesktopWorkspaceService
	Activity          controllers.ActivityRecorder
	UsageHooks        controllers.UsageHookRecorder
	UsageSummary      controllers.UsageSummaryService
	SessionMemory     controllers.SessionMemoryService
	LastMessages      controllers.LastAssistantMessageReader
	ServedModel       func(ctx context.Context, sess domain.Session) string
	Compaction        func(ctx context.Context, sess domain.Session) (domain.AutoCompactView, bool)
	Models            controllers.ModelResolver
	Instructions      controllers.WorkerInstructionsReader
	BackgroundTasks   BackgroundTaskTracker
	UsageLimits       controllers.UsageLimitReader
	MessageSent       controllers.MessageSentFunc
	// OwnerMessages backs `tallpine send --relay-owner-message`; nil refuses it.
	OwnerMessages controllers.OwnerMessageLookup
	SessionSteps  controllers.SessionStepsReader
	PRs           prsvc.ActionManager
	Reviews       reviewsvc.Manager
	// ReviewFeedback reads stored reviews and comments for the review-feedback
	// send route; nil serves 501.
	ReviewFeedback reviewfeedback.Store
	Reports        controllers.ReportService
	// MachineLoad adds a busy-machine warning to spawn responses; nil adds none.
	MachineLoad controllers.MachineLoadChecker
	// TerminalApprovals answers permission dialogs of terminal-mode sessions.
	TerminalApprovals controllers.TerminalApprovalService
	// TerminalUsage reports spend of terminal-mode sessions.
	TerminalUsage controllers.TerminalUsageService
	// SessionCommit commits in a session's own worktree for sandboxed workers.
	SessionCommit controllers.SessionCommitService
	// SessionLand lands an approved session branch without a PR (orchestrators and the owner).
	SessionLand         controllers.SessionLandService
	SessionCapabilities controllers.SessionCapabilityValidator
	// SessionTokens verifies scoped agent tokens (TALLPINE_SESSION_TOKEN); it must
	// be derived from the same install token the daemon enforces. Nil derives
	// it from ControlDeps.DaemonToken.
	SessionTokens *sessiontoken.Authority
	// AgentScopes resolves the session or review a scoped token names. Nil
	// refuses every scoped token.
	AgentScopes AgentScopeStore
	// PRScope resolves a PR's owning session for scoped agents' PR actions.
	PRScope controllers.PRScopeStore
	// GitHubCredentials issues per-use GitHub credentials to helper-mode agents and runs the daemon's own git as the project's account.
	GitHubCredentials controllers.GitHubCredentialService
}
