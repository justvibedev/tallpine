import { describe, expect, it } from "vitest";
import { sessionTitle } from "./session-title";

describe("sessionTitle", () => {
	it.each([
		["display name wins", { id: "s1", displayName: "Fix login", issueId: "B12" }, "Fix login"],
		["trims the display name", { id: "s1", displayName: "  Fix login  " }, "Fix login"],
		["blank display name falls back to the issue id", { id: "s1", displayName: " ", issueId: "B12" }, "B12"],
		["empty display name falls back to the issue id", { id: "s1", displayName: "", issueId: "B12" }, "B12"],
		["null display name falls back to the issue id", { id: "s1", displayName: null, issueId: "B12" }, "B12"],
		["then the issue title", { id: "s1", displayName: " ", issueId: "\t", issueTitle: "Login bug" }, "Login bug"],
		["then the user prompt", { id: "s1", userPrompt: "make it fast" }, "make it fast"],
		["then the summary", { id: "s1", userPrompt: "  ", summary: "Summary" }, "Summary"],
		["the id when nothing else names it", { id: "s1", displayName: " ", issueId: " " }, "s1"],
		["the id alone", { id: "s1" }, "s1"],
	])("%s", (_name, session, title) => {
		expect(sessionTitle(session)).toBe(title);
	});
});
