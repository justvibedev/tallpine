package specgen

// Agent inventory, install, auth, model-catalog and codex account contracts: clean schema names added to the base schemaNames map.
func init() {
	for k, v := range map[string]string{ // #nosec G101 -- Public OpenAPI type names; no credential value is stored here.
		"ControllersEnsureCodexAccountsRequest":            "EnsureCodexAccountsRequest",
		"ControllersConsumeCodexAccountResetCreditRequest": "ConsumeCodexAccountResetCreditRequest",
		"ControllersCodexAccountsResponse":                 "CodexAccountsResponse",
		"ControllersCodexDeviceReconciliationResponse":     "CodexDeviceReconciliationResponse",
		"ControllersCodexAccountResponse":                  "CodexAccountResponse",
		"ControllersCodexAuthenticationResponse":           "CodexAuthenticationResponse",
		"ControllersCodexAccountCapacityResponse":          "CodexAccountCapacityResponse",
		"ControllersCodexCapacityBucketResponse":           "CodexCapacityBucketResponse",
		"ControllersCodexCapacityWindowResponse":           "CodexCapacityWindowResponse",
		"ControllersCodexResetCreditsSummaryResponse":      "CodexResetCreditsSummaryResponse",
		"ControllersCodexAccountUsageSummaryResponse":      "CodexAccountUsageSummaryResponse",
		"ControllersCodexCapabilityObservationResponse":    "CodexCapabilityObservationResponse",
		"ControllersCodexAccountCapabilitiesResponse":      "CodexAccountCapabilitiesResponse",
		"ControllersCodexAccountLoginResponse":             "CodexAccountLoginResponse",
		"ControllersCodexActiveLoginResponse":              "CodexActiveLoginResponse",
		"ControllersCodexAccountSwitchResponse":            "CodexAccountSwitchResponse",
		"ControllersCodexAccountSwitchPhase":               "CodexAccountSwitchPhase",
		"ControllersStartCodexAccountSwitchRequest":        "StartCodexAccountSwitchRequest",
		"ControllersCodexAccountSwitchIDParam":             "CodexAccountSwitchIDParam",
		"DomainCodexCapacitySummary":                       "CodexCapacitySummary",
		"AgentInventory":                                   "ListAgentsResponse",
		"AgentInfo":                                        "AgentInfo",
		"AgentProbeResult":                                 "ProbeAgentResponse",
		"AgentReadiness":                                   "AgentReadinessResponse",
		"DomainAgentReadinessSnapshot":                     "AgentReadinessSnapshot",
		"DomainAgentInstallationObservation":               "AgentInstallationObservation",
		"DomainAgentAuthDiagnostic":                        "AgentAuthDiagnostic",
		"DomainAgentAccountIdentity":                       "AgentAccountIdentity",
		"DomainAgentAuthenticationObservation":             "AgentAuthenticationObservation",
		// service/systemcheck: "SystemcheckReport" is a generic default name that
		// reads like an internal type, not a wire response — rename to match the
		// endpoint it serves, same treatment as AgentInventory above.
		"SystemcheckReport":             "SystemRequirementsResponse",
		"SystemcheckRequirement":        "SystemRequirement",
		"ControllersInstallTargetParam": "InstallTargetParam",
		// service/systeminstall: Job backs both StartInstallResponse and
		// InstallStatusResponse (they're the same Go type), so it reflects to one
		// shared component — name it after the domain concept, not either alias.
		"SysteminstallJob":                                 "InstallJob",
		"SysteminstallAgentPlan":                           "AgentInstallPlan",
		"SysteminstallAgentInstallMethod":                  "AgentInstallMethod",
		"SysteminstallUpdateAdvisory":                      "AgentUpdateAdvisory",
		"SysteminstallUpdateInUse":                         "AgentUpdateInUse",
		"ControllersAgentUpdateAdvisoryQuery":              "AgentUpdateAdvisoryQuery",
		"ControllersAgentInstallerCatalogResponse":         "AgentInstallerCatalogResponse",
		"ControllersStartAgentInstallRequest":              "StartAgentInstallRequest",
		"ControllersAgentInstallJobsResponse":              "AgentInstallJobsResponse",
		"AgentauthAction":                                  "AgentAuthAction",
		"AgentauthPlan":                                    "AgentAuthPlan",
		"ControllersListAgentAuthPlansResponse":            "ListAgentAuthPlansResponse",
		"ControllersStartAgentAuthResponse":                "StartAgentAuthResponse",
		"PortsAgentModelCatalog":                           "AgentModelsResponse",
		"PortsAgentModelInfo":                              "AgentModelInfo",
		"ControllersOpenCodexAccountLoginTerminalResponse": "OpenCodexAccountLoginTerminalResponse",
		"ControllersCodexAccountLoginTerminalResponse":     "CodexAccountLoginTerminalResponse",
	} {
		schemaNames[k] = v
	}
}
