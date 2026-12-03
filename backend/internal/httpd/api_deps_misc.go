package httpd

import (
	"tallpine.eu/tallpine/backend/internal/cdc"
	"tallpine.eu/tallpine/backend/internal/httpd/controllers"
	"tallpine.eu/tallpine/backend/internal/service/accountadopt"
	projectsvc "tallpine.eu/tallpine/backend/internal/service/project"
)

// MiscDeps backs everything else: agents and accounts, projects, imports, releases, events, health and system checks.
type MiscDeps struct {
	Agents        controllers.AgentCatalog
	CodexAccounts controllers.CodexAccountService
	AgentAccounts controllers.AgentAccountService
	AccountAdopt  *accountadopt.Service
	Projects      projectsvc.Manager
	// DefaultBranch resolves the ref session worktrees start from (Settings >
	// Skills commits pending agent files there). Optional.
	DefaultBranch      controllers.DefaultBranchResolver
	GitHubAccountCheck controllers.GitHubAccountChecker
	Import             controllers.ImportService
	DevImport          controllers.DevImportService
	// AOImport migrates projects from an official Agent Orchestrator install.
	AOImport controllers.AOImportService
	// ReleaseInstall runs the orchestrator-only release install; nil serves 501.
	ReleaseInstall controllers.ReleaseInstaller
	// ReleaseBuild runs the daemon-side request-build; nil serves 501.
	ReleaseBuild controllers.ReleaseBuildRequester
	CDC          cdc.Source
	Events       cdcSubscriber
	// StatusReadiness drives the live `status_readiness_changed` SSE frame.
	StatusReadiness readinessSubscriber
	// Health summarises silent failures for `tallpine doctor` and the desktop badge.
	Health       controllers.HealthService
	SystemChecks controllers.SystemChecker
	Installer    controllers.Installer
	AgentAuth    controllers.AgentAuthService
	// GitHub is the local GitHub PAT + repos surface.
	GitHub controllers.GitHubPATService
}
