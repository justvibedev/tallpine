import { describe, expect, it } from "vitest";
import { DEFAULT_UI_SETTINGS, coerceTerminalShell, coerceUiSettings } from "./ui-settings";

describe("shared UI settings schema", () => {
	it("ignores a locale stored by an older build (the app is English only)", () => {
		expect(coerceUiSettings({ locale: "de" })).toEqual(DEFAULT_UI_SETTINGS);
		expect(coerceUiSettings({ locale: "zh-CN", soundNotificationsEnabled: false })).toEqual({
			...DEFAULT_UI_SETTINGS,
			soundNotificationsEnabled: false,
		});
		expect(coerceUiSettings({ locale: "de" })).not.toHaveProperty("locale");
		expect(coerceUiSettings(null)).toEqual(DEFAULT_UI_SETTINGS);
	});

	it("defaults soundNotificationsEnabled to true and accepts a persisted boolean", () => {
		expect(DEFAULT_UI_SETTINGS).toEqual({
			soundNotificationsEnabled: true,
			terminalShell: { kind: "auto" },
			firstRunNoticeAccepted: false,
		});
		expect(coerceUiSettings({ locale: "en", soundNotificationsEnabled: false })).toEqual({
			...DEFAULT_UI_SETTINGS,
			soundNotificationsEnabled: false,
		});
		expect(coerceUiSettings({ locale: "en", soundNotificationsEnabled: true })).toEqual({
			...DEFAULT_UI_SETTINGS,
			soundNotificationsEnabled: true,
		});
	});

	it("coerces a non-boolean or missing soundNotificationsEnabled to the default (true)", () => {
		expect(coerceUiSettings({ locale: "en" })).toEqual(DEFAULT_UI_SETTINGS);
		expect(coerceUiSettings({ locale: "en", soundNotificationsEnabled: "false" })).toEqual({
			...DEFAULT_UI_SETTINGS,
		});
		expect(coerceUiSettings({ locale: "en", soundNotificationsEnabled: null })).toEqual({
			...DEFAULT_UI_SETTINGS,
		});
	});

	it("accepts supported terminal shells and normalizes custom paths", () => {
		expect(coerceTerminalShell({ kind: "git-bash" })).toEqual({ kind: "git-bash" });
		expect(coerceTerminalShell({ kind: "custom", path: "  C:\\Tools\\bash.exe  " })).toEqual({
			kind: "custom",
			path: "C:\\Tools\\bash.exe",
		});
		expect(coerceTerminalShell({ kind: "custom", path: "   " })).toEqual({ kind: "custom" });
		expect(coerceTerminalShell({ kind: "fish" })).toEqual({ kind: "auto" });
	});
});
