import { mkdir, readFile, rename, writeFile } from "node:fs/promises";
import path from "node:path";
import type { UpdateSettings } from "../shared/ipc-types/update-settings";

export type { UpdateChannel, UpdateDisabledReason, UpdatePreferences, UpdateSettings, UpdateState, UpdateStatus } from "../shared/ipc-types/update-settings";

/** File holding the user's auto-update preferences under the ~/.tallpine state dir. */
export const UPDATE_SETTINGS_FILE_NAME = "update-settings.json";

export const DEFAULT_UPDATE_SETTINGS: UpdateSettings = { enabled: true, channel: "stable" };

let settingsOperationQueue: Promise<void> = Promise.resolve();

export function coerceUpdateSettings(raw: unknown): UpdateSettings {
	const o = (raw && typeof raw === "object" ? raw : {}) as Record<string, unknown>;
	return {
		// Only an explicit false turns updates off; a missing or odd value keeps the default.
		enabled: o.enabled !== false,
		channel: o.channel === "beta" ? "beta" : "stable",
	};
}

/** Read update settings, tolerating a missing or corrupt file (returns defaults). */
export async function readUpdateSettings(stateDir: string): Promise<UpdateSettings> {
	let raw: string;
	try {
		raw = await readFile(path.join(stateDir, UPDATE_SETTINGS_FILE_NAME), "utf8");
	} catch {
		return { ...DEFAULT_UPDATE_SETTINGS };
	}
	try {
		return coerceUpdateSettings(JSON.parse(raw));
	} catch {
		return { ...DEFAULT_UPDATE_SETTINGS };
	}
}

async function writeUnlocked(stateDir: string, settings: UpdateSettings): Promise<void> {
	await mkdir(stateDir, { recursive: true, mode: 0o750 });
	const file = path.join(stateDir, UPDATE_SETTINGS_FILE_NAME);
	const tmp = path.join(stateDir, `.update-settings-${process.pid}-${Date.now()}.json`);
	await writeFile(tmp, `${JSON.stringify(coerceUpdateSettings(settings), null, 2)}\n`, { mode: 0o600 });
	await rename(tmp, file);
}

/** Atomically and serially write update settings (temp file + rename). */
export function writeUpdateSettings(stateDir: string, settings: UpdateSettings): Promise<void> {
	const queued = settingsOperationQueue.then(() => writeUnlocked(stateDir, settings));
	settingsOperationQueue = queued.catch(() => undefined);
	return queued;
}
