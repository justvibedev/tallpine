package specgen

// Project, import, backlog, cue, review, orchestrator and landing contracts: clean schema names added to the base schemaNames map.
func init() {
	for k, v := range map[string]string{ // #nosec G101 -- Public OpenAPI type names; no credential value is stored here.
		"ControllersDelegateTaskRequest":        "DelegateTaskRequest",
		"ControllersDelegateTaskResponse":       "DelegateTaskResponse",
		"ControllersPrepareTaskResponse":        "PrepareTaskResponse",
		"ControllersSetActivityResponse":        "SetActivityResponse",
		"ControllersSetReviewActivityResponse":  "SetReviewActivityResponse",
		"ControllersHandoffOrchestratorRequest": "HandoffOrchestratorRequest",
		"ControllersSpawnOrchestratorRequest":   "SpawnOrchestratorRequest",
		"ControllersSpawnOrchestratorResponse":  "SpawnOrchestratorResponse",
		"ControllersOrchestratorResponse":       "OrchestratorResponse",
		// httpd/controllers: project backlog
		"ControllersBacklogProjectIDParam":      "BacklogProjectIDParam",
		"ControllersBacklogRefParam":            "BacklogRefParam",
		"ControllersBacklogFieldParam":          "BacklogFieldParam",
		"ControllersBacklogListQuery":           "BacklogListQuery",
		"ControllersBacklogNextQuery":           "BacklogNextQuery",
		"ControllersBacklogItemEnvelope":        "BacklogItemEnvelope",
		"ControllersListBacklogResponse":        "ListBacklogResponse",
		"ControllersBacklogInboxCountsResponse": "BacklogInboxCountsResponse",
		"ControllersNextBacklogResponse":        "NextBacklogResponse",
		"ControllersUpdateBacklogRequest":       "UpdateBacklogRequest",
		"ControllersBacklogFieldRequest":        "BacklogFieldRequest",
		"ControllersDeferOutcomeResponse":       "DeferOutcomeResponse",
		// httpd/controllers — project cue wire envelopes
		"ControllersCueIDParam":        "CueIDParam",
		"ControllersCueProjectIDParam": "CueProjectIDParam",
		"ControllersListCuesResponse":  "ListCuesResponse",
		"ControllersInvokeCueRequest":  "InvokeCueRequest",
		"ControllersInvokeCueResponse": "InvokeCueResponse",
		"ControllersCueEnvelope":       "CueEnvelope",
		// httpd/controllers — PR wire envelopes
		"ControllersResolveCommentsRequest": "ResolveCommentsRequest",
		// httpd/controllers — review wire envelopes
		"ControllersCancelReviewResponse":  "CancelReviewResponse",
		"ControllersKillReviewResponse":    "KillReviewResponse",
		"ControllersRestoreReviewResponse": "RestoreReviewResponse",
		// domain review entities
		"DomainReviewRun":     "ReviewRun",
		"DomainPRReviewState": "PRReviewState",
		// service/importer: project import onboarding DTOs
		"ImporterImportValidationInput":         "ImportValidationInput",
		"ImporterImportValidationResult":        "ImportValidationResult",
		"ImporterRepoGitStatus":                 "RepoGitStatus",
		"ImporterGitPreparationInput":           "GitPreparationInput",
		"ImporterGitPreparationResult":          "GitPreparationResult",
		"ImporterGitPreparationEvent":           "GitPreparationEvent",
		"ImporterGitHubRepositoryPreparation":   "GitHubRepositoryPreparation",
		"ImporterGitRepositoryPreparationInput": "GitRepositoryPreparationInput",
		// httpd/controllers: dev wire envelopes
		"ControllersDevImportProjectsResponse": "DevImportProjectsResponse",
		// officialimport (official Agent Orchestrator migration)
		"ControllersAOImportResponse": "AOImportResponse",
		"OfficialimportProjectPlan":   "AOImportProjectPlan",
		"OfficialimportSettingChange": "AOImportSettingChange",
		"OfficialimportSkipped":       "AOImportSkipped",
		"OfficialimportCounts":        "AOImportCounts",
		"DevimportConflict":           "DevImportProjectsConflict",
		// service/project entities + DTOs
		"ProjectProject":                    "Project",
		"ProjectSummary":                    "ProjectSummary",
		"ProjectDegraded":                   "DegradedProject",
		"ProjectAddInput":                   "AddProjectInput",
		"ProjectCloneInput":                 "CloneProjectInput",
		"ProjectClonePreparationResult":     "ClonePreparationResult",
		"ProjectCloneDestination":           "CloneDestination",
		"ProjectInitializeRepositoryInput":  "InitializeRepositoryInput",
		"ProjectInitializeRepositoryResult": "InitializeRepositoryResult",
		"ProjectRemoveResult":               "RemoveProjectResult",
		"ProjectSetPermissionsInput":        "SetProjectPermissionsInput",
		"ProjectSetConfigInput":             "SetProjectConfigInput",
		"ProjectSetRulesInput":              "SetProjectRulesInput",
		"ProjectUpdateSettingsInput":        "UpdateProjectSettingsInput",
		// httpd/controllers: GitHub PAT wire envelopes
		"ControllersPutGitHubPATRequest": "PutGitHubPATRequest",
		"GithubpatRepo":                  "GitHubRepo",
		"ControllersSessionLandRequest":  "SessionLandRequest",
		"ControllersSessionLandResponse": "SessionLandResponse",
	} {
		schemaNames[k] = v
	}
}
