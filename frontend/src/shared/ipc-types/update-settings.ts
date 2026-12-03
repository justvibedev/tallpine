/** Auto-update settings and status the main process streams to the renderer over IPC. */

/** stable follows the newest full release; beta also takes prereleases. */
export type UpdateChannel = "stable" | "beta";

export interface UpdateSettings {
	/** Check for, download and stage new releases. On by default. */
	enabled: boolean;
	channel: UpdateChannel;
}

/** Live state of the updater, streamed to the renderer. */
export type UpdateState = "idle" | "checking" | "downloading" | "downloaded" | "installing" | "error" | "disabled";

/** Why automatic updates do not run on this install. */
export type UpdateDisabledReason = "unpackaged" | "unsupported-platform" | "not-a-release" | "unsigned" | "user" | "managed";

export interface UpdateStatus {
	state: UpdateState;
	/** Version being downloaded or staged. */
	version?: string;
	percent?: number;
	/** A staged update waits for the agents to go idle, then restarts. */
	restartWhenIdle?: boolean;
	/** Epoch ms of the last check that reached the feed. */
	checkedAt?: number;
	reason?: UpdateDisabledReason;
	/** Last failure, kept short; quiet failures (no feed, offline) never set it. */
	message?: string;
}

/** Settings plus what managed config (MDM) forces, for the Settings page. */
export interface UpdatePreferences {
	settings: UpdateSettings;
	/** True when an administrator decides auto-update; the controls are read-only. */
	locked: boolean;
	pinnedVersion?: string;
}
