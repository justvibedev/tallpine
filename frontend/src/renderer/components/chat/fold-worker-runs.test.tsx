import { fireEvent, render, renderHook, screen, act } from "@testing-library/react";
import { beforeEach, describe, expect, it } from "vitest";
import { useChatJustMeStore } from "../../stores/chat-just-me-store";
import type { ConversationMessage } from "@tallpine/shared/chat/conversation";
import type { ConversationActivity } from "@tallpine/shared/chat/conversation-activity";
import { JustMeRunRow } from "./JustMeRows";
import type { TimelineGroup } from "./timeline-groups";
import { useJustMeGroups } from "./useJustMeGroups";

const createdAt = "2026-11-04T10:00:00Z";
const msg = (o: Partial<ConversationMessage>): ConversationMessage =>
	({ kind: "message", id: `m${o.sequence}`, sequence: 1, revision: 0, role: "user", origin: "human", text: "hi", streaming: false, createdAt, ...o });
const act_ = (o: Partial<ConversationActivity>): ConversationActivity =>
	({ kind: "activity", id: `a${o.sequence}`, sequence: 1, revision: 0, activityKind: "command", status: "completed", summary: "ls", createdAt, ...o });
const group = (key: string, items: TimelineGroup["items"]): TimelineGroup => ({ key, anchor: items[0]?.sequence ?? 0, items });
const auto = (key: string, seq: number, text: string) => group(key, [msg({ sequence: seq, origin: "automation", text })]);

const w1 = auto("w1", 1, "[auto] first");
const w2 = auto("w2", 2, "[auto] newest status");
const ownerMsg = group("o1", [msg({ sequence: 3 })]);

function run(groups: TimelineGroup[]) {
	return renderHook(() => useJustMeGroups(groups));
}

describe("default view worker folding", () => {
	beforeEach(() => useChatJustMeStore.setState({ justMe: false }));

	it("folds 2+ consecutive worker groups into one row with the newest headline", () => {
		const { result } = run([ownerMsg, w1, w2]);
		expect(result.current.groups.map((g) => g.key)).toEqual(["o1", "worker-run:w1"]);
		expect(result.current.groups[1].collapsedRun).toEqual({ count: 2, open: false, workers: true, headline: "newest status" });
	});

	it("does not fold a single worker group", () => {
		const { result } = run([ownerMsg, w1]);
		expect(result.current.groups.map((g) => g.key)).toEqual(["o1", "w1"]);
	});

	it.each([
		["owner message", ownerMsg],
		["ask activity", group("ask", [msg({ sequence: 3, origin: "automation", text: "[auto] x" }), act_({ sequence: 4, activityKind: "system", detail: { event: "ask", ask: { id: "1", ref: "Q1" } } })])],
		["Needs you reply", group("nu", [msg({ sequence: 3, origin: "automation", text: "Reports since your previous turn:\n\n[done] [C](tallpine://sessions/p/p-1)\nok" }), msg({ sequence: 4, role: "assistant", text: "**Needs you:** pick" })])],
		["Needs you reply to an [auto] notice", group("nu2", [msg({ sequence: 3, origin: "automation", text: "[auto] worker idle" }), msg({ sequence: 4, role: "assistant", text: "**Needs you:** pick A or B" })])],
		// B750 web-5: a full result ending on an offer, no marker, no ask.
		["reply ending on a question to the owner", group("q", [msg({ sequence: 3, origin: "automation", text: "Reports since your previous turn:\n\n[done] [C](tallpine://sessions/p/p-1)\nok" }), msg({ sequence: 4, role: "assistant", text: "web-6 finished: PR #41 green, review approved.\n\nWant me to land it?" })])],
		// B818: a Result: reply stays a full message even when more worker updates follow it.
		["Result reply after tool calls", group("rs", [msg({ sequence: 3, origin: "automation", text: "Reports since your previous turn:\n\n[done] [C](tallpine://sessions/p/p-1)\nok" }), act_({ sequence: 4 }), msg({ sequence: 5, role: "assistant", text: "**Result:** 0.13.20 is public." })])],
		["pending approval", group("ap", [act_({ sequence: 3, activityKind: "approval", status: "pending" })])],
	])("a %s breaks the run and never folds", (_n, breaker) => {
		const w3 = auto("w3", 10, "[auto] third");
		const { result } = run([w1, w2, breaker, w3, auto("w4", 11, "[auto] fourth")]);
		expect(result.current.groups.map((g) => g.key)).toEqual(["worker-run:w1", breaker.key, "worker-run:w3"]);
	});

	it("still folds a worker turn whose reply is plain status", () => {
		const status = group("st", [msg({ sequence: 3, origin: "automation", text: "Reports since your previous turn:\n\n[done] [C](tallpine://sessions/p/p-1)\nok" }), msg({ sequence: 4, role: "assistant", text: "Noted; PR #41 merged." })]);
		const { result } = run([w1, status]);
		expect(result.current.groups.map((g) => g.key)).toEqual(["worker-run:w1"]);
	});

	it("expands and collapses", () => {
		const { result } = run([w1, w2]);
		act(() => result.current.toggleRun("worker-run:w1"));
		expect(result.current.groups.map((g) => g.key)).toEqual(["worker-run:w1", "w1", "w2"]);
		expect(result.current.groups[0].collapsedRun?.open).toBe(true);
		act(() => result.current.toggleRun("worker-run:w1"));
		expect(result.current.groups.map((g) => g.key)).toEqual(["worker-run:w1"]);
	});
});

describe("worker run row", () => {
	it("labels the count and headline", () => {
		render(<JustMeRunRow count={3} open={false} live={false} workers headline="Tests green" onToggle={() => undefined} />);
		const button = screen.getByRole("button");
		expect(button.textContent).toContain("3");
		expect(button.textContent).toContain("Tests green");
		fireEvent.click(button);
	});
});
