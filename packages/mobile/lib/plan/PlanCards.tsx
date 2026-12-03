import { useCallback, useEffect, useRef, useState } from "react";
import { AppState, ScrollView, useWindowDimensions } from "react-native";
import { startPlanPolling } from "./planPolling";
import { userFacingError } from "../connectionError";
import type { ServerConfig } from "../config";
import { space } from "../tokens";
import { acceptPlanDefaults, answerPlan, approvePlan, commentOnPlan, listProjectPlans, replanItem } from "@tallpine/shared/client/plans";
import { apiClient } from "../api/http";
import type { PlanAnswersRequest, PlanView, ProjectPlan } from "./planCardModel";
import { PlanCard } from "./PlanCard";

const REFRESH_MS = 8000;

/**
 * The plan dock sits between the chat timeline and the composer, so it must
 * scroll on its own: a plan with several questions is taller than the phone,
 * and without a cap the lower questions and Send/Approve fall off screen. It
 * also shrinks (flexShrink 1) when the keyboard or the ask strip takes room,
 * so the composer below keeps its height.
 */
const PLAN_DOCK_MAX_SHARE = 0.5;
export function planDockMaxHeight(windowHeight: number): number {
	return Math.round(windowHeight * PLAN_DOCK_MAX_SHARE);
}

/** Loads a project's waiting plans and keeps them fresh while mounted. */
export function useProjectPlans(cfg: ServerConfig | null | undefined, projectId: string | undefined) {
	// Plans are tagged with the project (and config) they were fetched for, so a
	// switch never shows the old project's plans and a late response is dropped.
	const [loaded, setLoaded] = useState<{ cfg: unknown; projectId: string; plans: ProjectPlan[] }>();
	const current = useRef({ cfg, projectId });
	current.current = { cfg, projectId };
	const refresh = useCallback(async () => {
		if (!cfg || !projectId) return;
		try {
			const plans = await listProjectPlans(apiClient(cfg), projectId);
			if (current.current.cfg !== cfg || current.current.projectId !== projectId) return;
			setLoaded({ cfg, projectId, plans });
		} catch { /* keep the last list; the next tick retries */ }
	}, [cfg, projectId]);
	useEffect(() => {
		return startPlanPolling(() => void refresh(), AppState, REFRESH_MS);
	}, [refresh]);
	const plans = cfg && projectId && loaded?.cfg === cfg && loaded.projectId === projectId ? loaded.plans : EMPTY;
	return { plans, refresh };
}

const EMPTY: ProjectPlan[] = [];

/** One live plan card: runs the owner's action, shows its error, refreshes after. */
export function LivePlanCard({ cfg, projectId, itemRef, itemTitle, plan, onChanged }: {
	cfg: ServerConfig; projectId: string; itemRef: string; itemTitle: string; plan: PlanView; onChanged: () => void;
}) {
	const [busy, setBusy] = useState(false);
	const [error, setError] = useState<string>();
	const run = async (action: () => Promise<PlanView>, sent?: () => void) => {
		setBusy(true);
		setError(undefined);
		try { await action(); sent?.(); } catch (e) { setError(userFacingError(e)); } finally { setBusy(false); onChanged(); }
	};
	return (
		<PlanCard
			itemRef={itemRef}
			itemTitle={itemTitle}
			plan={plan}
			busy={busy}
			error={error}
			onAnswer={(request: PlanAnswersRequest) => void run(() => answerPlan(apiClient(cfg), projectId, itemRef, request))}
			onDefaults={() => void run(() => acceptPlanDefaults(apiClient(cfg), projectId, itemRef))}
			onApprove={(comment, sent) => void run(() => approvePlan(apiClient(cfg), projectId, itemRef, comment), sent)}
			onReplan={(comment, sent) => void run(() => replanItem(apiClient(cfg), projectId, itemRef, comment), sent)}
			onComment={(text, sent) => void run(() => commentOnPlan(apiClient(cfg), projectId, itemRef, text), sent)}
		/>
	);
}

/** The plans that wait on the owner, one card each, for the orchestrator chat. Nothing while there are none. */
export function PlanCards({ cfg, projectId }: { cfg: ServerConfig | null | undefined; projectId: string | undefined }) {
	const { plans, refresh } = useProjectPlans(cfg, projectId);
	const { height } = useWindowDimensions();
	if (!cfg || !projectId || plans.length === 0) return null;
	return (
		<ScrollView
			testID="plan-dock"
			style={{ flexGrow: 0, flexShrink: 1, maxHeight: planDockMaxHeight(height) }}
			contentContainerStyle={{ gap: space.sm, paddingHorizontal: space.md, paddingBottom: space.sm }}
			keyboardShouldPersistTaps="handled"
			keyboardDismissMode="on-drag"
			nestedScrollEnabled
			showsVerticalScrollIndicator
		>
			{plans.map((p) => (
				<LivePlanCard key={p.plan.id} cfg={cfg} projectId={projectId} itemRef={p.itemRef} itemTitle={p.itemTitle} plan={p.plan} onChanged={() => void refresh()} />
			))}
		</ScrollView>
	);
}
