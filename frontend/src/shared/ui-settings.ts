/** UI settings shared across the Electron main, preload, and renderer boundaries. */

export const TERMINAL_SHELL_KINDS = ["auto", "git-bash", "pwsh", "powershell", "cmd", "custom"] as const;

export type TerminalShellKind = (typeof TERMINAL_SHELL_KINDS)[number];

export interface TerminalShellPreference {
	kind: TerminalShellKind;
	path?: string;
}

export interface UiSettings {
	/** Whether attention-worthy notifications (needs input, ready to merge) also play a sound. */
	soundNotificationsEnabled: boolean;
	/** Windows shell used for new standalone terminal panes. */
	terminalShell: TerminalShellPreference;
	/** The user acknowledged the first-run notice (agents act with their permissions). */
	firstRunNoticeAccepted: boolean;
}

export const DEFAULT_TERMINAL_SHELL: TerminalShellPreference = { kind: "auto" };

export const DEFAULT_UI_SETTINGS: UiSettings = {
	soundNotificationsEnabled: true,
	terminalShell: DEFAULT_TERMINAL_SHELL,
	firstRunNoticeAccepted: false,
};

export function coerceTerminalShell(raw: unknown): TerminalShellPreference {
	if (typeof raw !== "object" || raw === null) return { ...DEFAULT_TERMINAL_SHELL };
	const record = raw as Record<string, unknown>;
	if (typeof record.kind !== "string" || !(TERMINAL_SHELL_KINDS as readonly string[]).includes(record.kind)) {
		return { ...DEFAULT_TERMINAL_SHELL };
	}
	const kind = record.kind as TerminalShellKind;
	if (kind !== "custom") return { kind };
	const customPath = typeof record.path === "string" ? record.path.trim() : "";
	return customPath ? { kind, path: customPath } : { kind };
}

/**
 * Normalize unknown persisted or IPC data to the supported UI-settings schema.
 * The app is English only: a `locale` stored by an older build is ignored and
 * dropped on the next write.
 */
export function coerceUiSettings(raw: unknown): UiSettings {
	if (typeof raw !== "object" || raw === null) return { ...DEFAULT_UI_SETTINGS };
	const record = raw as Record<string, unknown>;
	const soundNotificationsEnabled =
		typeof record.soundNotificationsEnabled === "boolean"
			? record.soundNotificationsEnabled
			: DEFAULT_UI_SETTINGS.soundNotificationsEnabled;
	return {
		soundNotificationsEnabled,
		terminalShell: coerceTerminalShell(record.terminalShell),
		firstRunNoticeAccepted: record.firstRunNoticeAccepted === true,
	};
}
