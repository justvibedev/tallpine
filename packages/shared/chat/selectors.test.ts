import { describe, expect, it } from "vitest";
import type { components } from "../api/schema";
import type { ActivityKind, ActivityStatus, ConversationTurn, TurnState } from "./conversation";
import type { ConversationActivity } from "./conversation-activity";
import type { ConversationSnapshot } from "./conversation-snapshot";
import { activeTurn, brokenMcpServers, can, pendingApproval, pendingInput } from "./selectors";

/**
 * Gating a control on an advertised capability, rather than on a refusal.
 *
 * Without this a client learns that a harness cannot steer by drawing the
 * control, taking the press, and withdrawing it — which reads as a bug rather
 * than as a difference between harnesses. The distinction that matters is
 * "not known yet" versus "cannot": both hide the control, but only the second is
 * permanent, and conflating them would either flash a control on every load or
 * hide one that works.
 */
const base: ConversationSnapshot = {
	conversationId: "conv-1",
	sessionId: "s-1",
	harness: "codex",
	mode: "chat",
	controller: { state: "ready" },
	latestSequence: 0,
	oldestSequence: 1,
	hasMoreBefore: false,
	settings: {},
	turns: [],
	items: [],
};

describe("can", () => {
	it("reports an advertised capability", () => {
		expect(can({ ...base, capabilities: ["steer", "compaction"] }, "steer")).toBe(true);
	});

	it("refuses one the provider did not advertise", () => {
		expect(can({ ...base, capabilities: ["compaction"] }, "steer")).toBe(false);
	});

	// An unstarted controller advertises nothing. That is not permission.
	it("refuses everything when no capabilities have been reported", () => {
		expect(can(base, "steer")).toBe(false);
	});

	// A daemon that knows about capabilities this client does not must not break it,
	// which is why the wire shape is an open list rather than a fixed set of flags.
	it("ignores capabilities it does not recognize", () => {
		const snapshot = { ...base, capabilities: ["steer", "something_invented_later"] };
		expect(can(snapshot, "steer")).toBe(true);
		expect(can(snapshot, "compaction")).toBe(false);
	});
});

const allTurnStates: Record<TurnState, true> = {
	queued: true,
	running: true,
	completed: true,
	recovered: true,
	interrupted: true,
	failed: true,
	cancelled: true,
};

function turn(id: string, state: TurnState): ConversationTurn {
	return { id, state, requestedAt: "2026-11-26T10:00:00Z" };
}

function activity(id: string, activityKind: ActivityKind, status: ActivityStatus): ConversationActivity {
	return { kind: "activity", id, sequence: 1, revision: 1, activityKind, status, summary: id, createdAt: "2026-11-26T10:00:00Z" };
}

describe("turn states", () => {
	// The schema-derived union carries every state the daemon reports; a client
	// copy that dropped "recovered" or "cancelled" would fail to compile here.
	it("accepts all seven daemon turn states", () => {
		const states = Object.keys(allTurnStates) as TurnState[];
		expect(states).toEqual(["queued", "running", "completed", "recovered", "interrupted", "failed", "cancelled"]);
		const wire: components["schemas"]["ConversationTurnResponse"]["state"][] = states;
		expect(wire).toHaveLength(7);
	});
});

describe("activeTurn", () => {
	it("prefers the running turn over a queued one", () => {
		const turns = [turn("q", "queued"), turn("r", "running")];
		expect(activeTurn({ ...base, turns })?.id).toBe("r");
	});

	it("falls back to the queued turn and ignores settled ones", () => {
		const settled = (Object.keys(allTurnStates) as TurnState[]).filter((state) => state !== "running" && state !== "queued");
		const turns = [...settled.map((state) => turn(state, state)), turn("q", "queued")];
		expect(activeTurn({ ...base, turns })?.id).toBe("q");
		expect(activeTurn({ ...base, turns: settled.map((state) => turn(state, state)) })).toBeUndefined();
	});
});

describe("pending requests", () => {
	const items: ConversationActivity[] = [
		activity("answered", "approval", "resolved"),
		activity("approval", "approval", "pending"),
		activity("question", "user_input", "pending"),
		activity("later-approval", "approval", "pending"),
	];

	it("finds the first approval still waiting on a person", () => {
		expect(pendingApproval({ ...base, items })?.id).toBe("approval");
		expect(pendingApproval({ ...base, items: items.slice(0, 1) })).toBeUndefined();
	});

	it("finds the first unanswered question", () => {
		expect(pendingInput({ ...base, items })?.id).toBe("question");
		expect(pendingInput({ ...base, items: [activity("done", "user_input", "resolved")] })).toBeUndefined();
	});
});

describe("brokenMcpServers", () => {
	it("lists only servers that will not answer", () => {
		const mcpServers = [
			{ name: "ok", status: "ready" },
			{ name: "starting", status: "starting" },
			{ name: "failed", status: "failed" },
			{ name: "cancelled", status: "cancelled" },
		];
		expect(brokenMcpServers({ ...base, mcpServers }).map((server) => server.name)).toEqual(["failed", "cancelled"]);
		expect(brokenMcpServers(base)).toEqual([]);
	});
});
