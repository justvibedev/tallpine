/**
 * The plan card's state, shaped for a phone (B205). Mirrors the desktop
 * planDockModel: every question starts on the planner's recommended answer,
 * an assumption is accepted unless corrected, and "go with defaults" is a
 * separate explicit action. Pure, so the rules are unit-tested.
 */
import type { components } from "@tallpine/shared/api/schema";

export type PlanOption = components["schemas"]["PlanOption"];
export type PlanQuestion = components["schemas"]["PlanQuestion"];
export type PlanAssumption = components["schemas"]["PlanAssumption"];
/** The owner's comment on the whole plan and what the planner made of it (B831). */
export type PlanComment = components["schemas"]["PlanComment"];
export type { PlanView, ProjectPlan } from "@tallpine/shared/client/plans";
export type { PlanAnswer, PlanAnswersBody as PlanAnswersRequest } from "@tallpine/shared/plan/plan-draft";

export {
	OTHER_OPTION, acceptedAssumptionCount, chooseOption, correct, initialDraft, isComplete, isDefaults, optionLabel, planPhase, toAnswersRequest, writeOther,
} from "@tallpine/shared/plan/plan-draft";
export type { PlanChoice, PlanDraft, PlanCardPhase } from "@tallpine/shared/plan/plan-draft";
export { planCommentState, type PlanCommentState } from "@tallpine/shared/plan/plan-comments";

export const PLAN_COMMENT_OUTCOME_LABEL: Record<PlanComment["outcome"], string> = {
	pending: "Waiting for the planner",
	accepted: "Accepted",
	revised: "Plan revised",
	questions: "Follow-up questions",
	instructions: "Re-plan instructions",
	unanswered: "Not answered",
};

import type { PlanAnswer } from "@tallpine/shared/plan/plan-draft";
import type { PlanCardPhase } from "@tallpine/shared/plan/plan-draft";
export const PLAN_STATUS_LABEL: Record<PlanCardPhase, string> = {
	drafting: "Planning",
	answering: "Needs your answers",
	writing: "Writing the plan",
	review: "Ready to approve",
	approved: "Approved",
	failed: "Failed",
	closed: "Closed",
};
