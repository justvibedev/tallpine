package httpd

import (
	"tallpine.eu/tallpine/backend/internal/service/settingsaudit"

	"tallpine.eu/tallpine/backend/internal/httpd/controllers"
)

// SettingsDeps backs settings and the maintenance surfaces they drive (policy, awake, cleanup, storage, update).
type SettingsDeps struct {
	// Settings is the daemon-owned preference surface.
	Settings controllers.SettingsService
	// SettingsAudit records settings changes with their actor (B202); nil
	// records nothing.
	SettingsAudit *settingsaudit.Recorder
	// SettingsChanges reads the settings change log; nil serves 501.
	SettingsChanges controllers.SettingsChangesStore
	// SettingsValues reads effective setting values; nil serves 501.
	SettingsValues controllers.SettingsValues
	// SettingsWriter changes settings by key; nil serves 501.
	SettingsWriter controllers.SettingsWriter
	// AgentPolicy is the enterprise agent policy (permission cap).
	AgentPolicy controllers.AgentPolicyService
	// AgentPolicyDecisions reads the per-session decision records.
	AgentPolicyDecisions controllers.AgentPolicyDecisions
	Awake                controllers.AwakeService
	// Cleanup owns the automatic cleanup policy, manual runs and their history.
	Cleanup controllers.CleanupService
	// ArtifactStorage reports artifact disk usage and applies confirmed retention.
	ArtifactStorage controllers.ArtifactStorageService
	// Storage reports everything Tallpine and its agents keep on disk and removes leftovers.
	Storage controllers.StorageUsageService
	// Update backs "Update & restart" (`tallpine update`, Settings, mobile).
	Update controllers.UpdateService
}
