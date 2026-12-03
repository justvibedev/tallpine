import type { Feather } from "../icons";
import type { ConversationTurn } from "./types";

export type ChatTone = "accent" | "attention" | "danger" | "muted" | "success" | "working";

export type ChatPresentation = {
	icon: keyof typeof Feather.glyphMap;
	label: string;
	tone: ChatTone;
};

export function conversationMarkerPresentation(state?: ConversationTurn["state"]): ChatPresentation {
	switch (state) {
		case "running": return { icon: "activity", label: "Working", tone: "working" };
		case "completed": return { icon: "check-circle", label: "Done", tone: "success" };
		case "failed": return { icon: "alert-circle", label: "Failed", tone: "danger" };
		case "interrupted": return { icon: "minus-circle", label: "Stopped", tone: "muted" };
		case "cancelled": return { icon: "x-circle", label: "Cancelled", tone: "muted" };
		case "recovered": return { icon: "rotate-ccw", label: "Recovered", tone: "muted" };
		case "queued": return { icon: "clock", label: "Queued", tone: "muted" };
		default: return { icon: "message-circle", label: "Update", tone: "accent" };
	}
}

/**
 * The settled-or-working line under a turn. Every daemon turn state has its own
 * words: a turn the daemon cancelled before it ran, or recovered after a
 * restart, is finished and must not read as still working.
 */
export function turnStatusLabel(
	turn: Pick<ConversationTurn, "state" | "rolledBack">,
	duration: string | undefined,
	workingDuration: string | undefined,
): string {
	if (turn.rolledBack) return "Rolled back";
	switch (turn.state) {
		case "completed": return duration ? `Worked for ${duration}` : "Work completed";
		case "failed": return duration ? `Failed after ${duration}` : "Turn failed";
		case "interrupted": return duration ? `Stopped after ${duration}` : "Turn stopped";
		case "cancelled": return "Turn cancelled";
		case "recovered": return duration ? `Recovered after ${duration}` : "Turn recovered";
		case "queued":
		case "running": return workingDuration ? `Working · ${workingDuration}` : "Working";
	}
}

export function requestPresentation(kind: "approval" | "input", pending: boolean): Omit<ChatPresentation, "label"> & { title: string; badge: string } {
	if (!pending) return { icon: "check-circle", title: kind === "approval" ? "Approval resolved" : "Input resolved", badge: "Resolved", tone: "muted" };
	return kind === "approval"
		? { icon: "shield", title: "Approval needed", badge: "Needs approval", tone: "attention" }
		: { icon: "message-circle", title: "Agent needs input", badge: "Needs input", tone: "accent" };
}

export function actionControlWidth(label: string, primary = false): number {
	return Math.min(148, Math.max(primary ? 76 : 58, label.length * 7 + 24));
}
