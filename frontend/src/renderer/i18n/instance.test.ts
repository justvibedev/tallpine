import { describe, expect, it } from "vitest";
import { APP_LANGUAGE, appI18n, createAppI18n } from "./instance";

describe("app i18next instance", () => {
	it("runs in English only", () => {
		expect(APP_LANGUAGE).toBe("en");
		expect(appI18n.language).toBe("en");
		expect(appI18n.t("settings.general")).toBe("General");
		expect(createAppI18n().t("settings.general")).toBe("General");
	});

	it("explains side-chat restrictions as behavior while files remain shared", () => {
		const explanation = createAppI18n().t("sideChat.isolationPolicy");
		expect(explanation).toContain("Files and Git are shared");
		expect(explanation).toContain("Read-only is behavioral");
		expect(explanation).toContain("Sub-agent interaction is prohibited by instruction");
		expect(explanation).not.toContain("disabled");
	});

	it("uses standard interpolation and English plural forms", () => {
		const instance = createAppI18n({
			"proof.hello": "Hello, {{name}}!",
			"proof.item_one": "{{count}} item",
			"proof.item_other": "{{count}} items",
		});
		expect(instance.t("proof.hello", { name: "Tallpine", defaultValue: "proof.hello" })).toBe("Hello, Tallpine!");
		expect(instance.t("proof.item", { count: 1, defaultValue: "proof.item" })).toBe("1 item");
		expect(instance.t("proof.item", { count: 2, defaultValue: "proof.item" })).toBe("2 items");
	});

	it("keeps unresolved placeholders visible", () => {
		const instance = createAppI18n({ "proof.x": "keep {{missing}}" });
		expect(instance.t("proof.x", { defaultValue: "proof.x" })).toBe("keep {{missing}}");
	});

	it("falls back to the key when it is missing from the catalog", () => {
		expect(createAppI18n({}).t("settings.general")).toBe("settings.general");
	});
});
