import type { PlanView } from "@tallpine/shared/client/plans";
import type { PlanDraft } from "./planDockModel";
import { planDraftStorageKey } from "../../lib/storage-keys";

// Unsent answers survive collapsing a card, re-rendering and an app reload.

export function loadPlanDraft(plan: PlanView): PlanDraft | null {
	try {
		const raw = localStorage.getItem(planDraftStorageKey(plan.id));
		const parsed = raw ? (JSON.parse(raw) as PlanDraft) : null;
		return parsed && typeof parsed.choices === "object" && typeof parsed.corrections === "object" ? parsed : null;
	} catch {
		return null;
	}
}

export function savePlanDraft(planId: string, draft: PlanDraft): void {
	try { localStorage.setItem(planDraftStorageKey(planId), JSON.stringify(draft)); } catch { /* storage unavailable: the draft stays in memory */ }
}

export function clearPlanDraft(planId: string): void {
	try { localStorage.removeItem(planDraftStorageKey(planId)); } catch { /* ignore */ }
}
