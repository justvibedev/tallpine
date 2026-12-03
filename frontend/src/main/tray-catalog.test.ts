import { describe, expect, it } from "vitest";
import { enMessages } from "../renderer/i18n/messages";
import { TRAY_MESSAGE_KEYS, trayCatalog } from "./tray-catalog.generated";
import { trayText } from "./tray-text";

describe("tray catalog", () => {
	it("matches the renderer's English catalog (run `node scripts/sync-tray-catalog.mjs` if this fails)", () => {
		const renderer = enMessages as Record<string, unknown>;
		for (const key of TRAY_MESSAGE_KEYS) expect(trayCatalog[key], key).toBe(renderer[key]);
	});

	it("renders English tray text", () => {
		expect(trayText().t("tray.empty")).toBe(enMessages["tray.empty"]);
		expect(trayText().plural("tray.attentionTooltip", 2)).toMatch(/\b2\b/);
	});
});
