package specgen

// Notification, report, usage, memory, shell-terminal and mobile/push contracts: clean schema names added to the base schemaNames map.
func init() {
	for k, v := range map[string]string{ // #nosec G101 -- Public OpenAPI type names; no credential value is stored here.
		"ControllersListNotificationsQuery":           "ListNotificationsQuery",
		"ControllersNotificationStreamQuery":          "NotificationStreamQuery",
		"ControllersNotificationIDParam":              "NotificationIDParam",
		"ControllersNotificationTarget":               "NotificationTarget",
		"ControllersNotificationResponse":             "NotificationResponse",
		"ControllersListNotificationsResponse":        "ListNotificationsResponse",
		"ControllersMarkNotificationReadRequest":      "MarkNotificationReadRequest",
		"ControllersNotificationEnvelope":             "NotificationEnvelope",
		"ControllersMarkAllNotificationsReadRequest":  "MarkAllNotificationsReadRequest",
		"ControllersMarkAllNotificationsReadResponse": "MarkAllNotificationsReadResponse",
		"ControllersCreateReportResponse":             "CreateReportResponse",
		"ControllersReportOutputResponse":             "ReportOutputResponse",
		"ControllersReportResponse":                   "ReportResponse",
		"ControllersListReportsResponse":              "ListReportsResponse",
		"ControllersClearNotificationsResponse":       "ClearNotificationsResponse",
		"ControllersListUsageSessionsQuery":           "ListUsageSessionsQuery",
		"ControllersEstimatedCostResponse":            "EstimatedCostResponse",
		"ControllersCompactSessionUsageResponse":      "CompactSessionUsageResponse",
		"ControllersListSessionMemoryResponse":        "ListSessionMemoryResponse",
		"ControllersSystemMemoryResponse":             "SystemMemoryResponse",
		"ControllersAppMemoryResponse":                "AppMemoryResponse",
		"ControllersMemoryPressureResponse":           "MemoryPressureResponse",
		"ControllersListCompactSessionUsageResponse":  "ListCompactSessionUsageResponse",
		"ControllersUsageTotalsResponse":              "UsageTotalsResponse",
		"ControllersUsageModelResponse":               "UsageModelResponse",
		"ControllersUsageHarnessResponse":             "UsageHarnessResponse",
		"ControllersSessionUsageResponse":             "SessionUsageResponse",
		// httpd/controllers — standalone shell terminal wire envelopes
		"ControllersShellTerminalHandleIDParam": "ShellTerminalHandleIDParam",
		"ControllersOpenShellTerminalRequest":   "OpenShellTerminalRequest",
		"ControllersUpdateShellTerminalRequest": "UpdateShellTerminalRequest",
		"ControllersShellTerminalResponse":      "ShellTerminalResponse",
		"ControllersListShellTerminalsResponse": "ListShellTerminalsResponse",
		"ControllersShellTerminalEnvelope":      "ShellTerminalEnvelope",
		// httpd/controllers: mobile wire envelopes
		"ControllersMobileStatusResponse":           "MobileStatusResponse",
		"ControllersSetBrowserRemoteAccessRequest":  "SetBrowserRemoteAccessRequest",
		"ControllersSetMobileFeatureRequest":        "SetMobileFeatureRequest",
		"ControllersSetRequireDevicePairingRequest": "SetRequireDevicePairingRequest",
		"ControllersSetMobilePublicBaseURLRequest":  "SetMobilePublicBaseURLRequest",
		"ControllersSetMobileQuickTunnelRequest":    "SetMobileQuickTunnelRequest",
		"MobilebridgeEndpoint":                      "MobileEndpoint",
		"MobilebridgeTunnelStatus":                  "MobileTunnelStatus",
		"ControllersIdentityResponse":               "IdentityResponse",
		"ControllersEndpointsResponse":              "EndpointsResponse",
		"ControllersLinkPreviewQuery":               "LinkPreviewQuery",
		"ControllersLinkPreviewResponse":            "LinkPreviewResponse",
		"ControllersMobileDeviceResponse":           "MobileDeviceResponse",
		"ControllersMobileDevicesResponse":          "MobileDevicesResponse",
		"ControllersInstallIDParam":                 "InstallIDParam",
		"ControllersPushPairingIDParam":             "PushPairingIDParam",
		"OfficialimportReport":                      "AOImportReport",
		// devimport report
		"DevimportReport": "DevImportProjectsReport",
		// httpd/controllers: push-device wire envelopes
		"ControllersRegisterPushDeviceRequest":    "RegisterPushDeviceRequest",
		"ControllersPushDeviceEnvelope":           "PushDeviceEnvelope",
		"ControllersPushDeviceResponse":           "PushDeviceResponse",
		"ControllersUnregisterPushDeviceResponse": "UnregisterPushDeviceResponse",
	} {
		schemaNames[k] = v
	}
}
