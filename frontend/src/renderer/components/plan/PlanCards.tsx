import { apiClient } from "../../lib/api-client";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { useQuery } from "@tanstack/react-query";
import { listProjectPlans, projectPlansKey } from "@tallpine/shared/client/plans";
import { PlanCard } from "./PlanCard";
import { planPhase } from "./planDockModel";

/**
 * The project's plans that wait on someone, one card each, above the composer
 * of the orchestrator chat. Renders nothing while there are none or the planner
 * switch is off. The backlog event stream refetches them (keys sit under the
 * project's backlog key).
 */
export function PlanCards({ projectId, sessionId, lane }: { projectId: string; sessionId?: string; lane?: string }) {
	const { t } = useTranslation();
	const query = useQuery({ queryKey: projectPlansKey(projectId), queryFn: () => listProjectPlans(apiClient, projectId), retry: false });
	// A plan started in a lane shows only in that lane's chat; the main chat keeps
	// every other plan and gets a one-line pointer to each lane plan.
	const all = query.data ?? [];
	const plans = all.filter((p) => (lane ? p.plan.starterSessionId === sessionId : !p.lane));
	const elsewhere = lane ? [] : all.filter((p) => p.lane);
	// One card open at a time: the owner's explicit pick, else the first card that needs them.
	// `answered` only bridges the gap until the refetch moves a just-answered plan on.
	const [picked, setPicked] = useState<string | false | null>(null); // false: the owner collapsed the open card
	const [answered, setAnswered] = useState<ReadonlySet<string>>(new Set());
	const needsOwner = (p: (typeof plans)[number]) => {
		const phase = planPhase(p.plan);
		return (phase === "answering" && !answered.has(p.plan.id)) || phase === "review" || phase === "failed";
	};
	const pickedLive = typeof picked === "string" && plans.some((p) => p.plan.id === picked);
	const openId = picked === false ? null : pickedLive ? picked : plans.find(needsOwner)?.plan.id ?? null; // answered cards fold to their header
	if (plans.length === 0 && elsewhere.length === 0) return null;
	return (
		<div data-testid="plan-cards" className="flex max-h-[min(55vh,36rem)] min-h-0 shrink-0 flex-col gap-2 overflow-y-auto overscroll-contain">
			{elsewhere.map((p) => (
				<p key={p.plan.id} data-testid="plan-lane-pointer" className="px-1 text-xs text-muted-foreground">
					{t("plan.laneWaiting", { ref: p.itemRef, lane: p.lane })}
				</p>
			))}
			{plans.map((p) => (
				<PlanCard
					key={p.plan.id}
					projectId={projectId}
					itemRef={p.itemRef}
					itemTitle={p.itemTitle}
					plan={p.plan}
					collapsed={openId !== p.plan.id}
					onToggle={() => setPicked(openId === p.plan.id ? false : p.plan.id)}
					onAnswered={() => { setPicked(null); setAnswered((s) => new Set(s).add(p.plan.id)); }}
				/>
			))}
		</div>
	);
}
