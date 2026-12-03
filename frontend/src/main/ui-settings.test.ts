// @vitest-environment node
import { describe, it, expect, beforeEach, afterEach } from "vitest";
import { mkdtemp, readFile, rm, writeFile, readdir } from "node:fs/promises";
import os from "node:os";
import path from "node:path";
import {
	coerceUiSettings,
	readUiSettings,
	writeUiSettings,
	UI_SETTINGS_FILE_NAME,
	DEFAULT_UI_SETTINGS,
} from "./ui-settings";

describe("ui-settings", () => {
	let dir: string;
	beforeEach(async () => {
		dir = await mkdtemp(path.join(os.tmpdir(), "tallpine-ui-settings-"));
	});
	afterEach(async () => {
		await rm(dir, { recursive: true, force: true });
	});

	it("returns safe defaults when no file exists", async () => {
		expect(await readUiSettings(dir)).toEqual(DEFAULT_UI_SETTINGS);
	});

	it("ignores a stored non-English locale and drops it on the next write", async () => {
		const file = path.join(dir, UI_SETTINGS_FILE_NAME);
		await writeFile(file, JSON.stringify({ locale: "de", soundNotificationsEnabled: false }), "utf8");
		const settings = await readUiSettings(dir);
		expect(settings).toEqual({ ...DEFAULT_UI_SETTINGS, soundNotificationsEnabled: false });
		expect(settings).not.toHaveProperty("locale");
		await writeUiSettings(dir, { terminalShell: { kind: "git-bash" } });
		expect(JSON.parse(await readFile(file, "utf8"))).not.toHaveProperty("locale");
	});

	it("merges a partial write with previously persisted settings instead of replacing them", async () => {
		await writeUiSettings(dir, { firstRunNoticeAccepted: true });
		await writeUiSettings(dir, { soundNotificationsEnabled: false });
		expect(await readUiSettings(dir)).toEqual({ ...DEFAULT_UI_SETTINGS, firstRunNoticeAccepted: true, soundNotificationsEnabled: false });
	});

	it("falls back to defaults on garbage", async () => {
		await writeFile(path.join(dir, UI_SETTINGS_FILE_NAME), "{not json", "utf8");
		expect(await readUiSettings(dir)).toEqual(DEFAULT_UI_SETTINGS);
	});

	it("coerces garbage to defaults", () => {
		expect(coerceUiSettings({})).toEqual(DEFAULT_UI_SETTINGS);
		expect(coerceUiSettings(null)).toEqual(DEFAULT_UI_SETTINGS);
	});

	it("merges the terminal shell without resetting other UI settings", async () => {
		await writeUiSettings(dir, { soundNotificationsEnabled: false });
		await writeUiSettings(dir, { terminalShell: { kind: "git-bash" } });
		expect(await readUiSettings(dir)).toEqual({
			soundNotificationsEnabled: false,
			terminalShell: { kind: "git-bash" },
			firstRunNoticeAccepted: false,
		});
	});

	it("atomic write leaves no temp file behind", async () => {
		await writeUiSettings(dir, { soundNotificationsEnabled: false });
		const entries = await readdir(dir);
		expect(entries).toEqual([UI_SETTINGS_FILE_NAME]);
	});
});
