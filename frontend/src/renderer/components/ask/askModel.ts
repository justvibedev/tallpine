import type { OwnerAsk } from "@tallpine/shared/client/asks";
import { planPhase } from "../plan/planDockModel";
import type { ProjectPlan } from "@tallpine/shared/client/plans";
import { asksForChat } from "@tallpine/shared/ask/model";

/**
 * How many things wait on the owner in one chat: its open asks plus its plans
 * that need an answer or an approval. A plan started in a lane belongs to the
 * lane orchestrator that started it; every other plan to the main chat.
 */
export function waitingCount(
	asks: readonly OwnerAsk[],
	plans: readonly ProjectPlan[],
	chat: { lane?: string; sessionId?: string },
): number {
	const planWaits = plans.filter((p) => {
		const phase = planPhase(p.plan);
		if (phase !== "answering" && phase !== "review") return false;
		return chat.lane ? p.plan.starterSessionId === chat.sessionId : !p.lane;
	}).length;
	return asksForChat(asks, chat.lane).length + planWaits;
}
