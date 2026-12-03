import { useTranslation } from "react-i18next";
import { agentLabel } from "../../lib/agent-options";
import type { components } from "@tallpine/shared/api/schema";
import { newProjectReviewerFor } from "../../lib/reviewer-harnesses";
import { ReviewerSelect } from "../ReviewerSelect";
import { Label } from "../ui/label";

/**
 * The reviewer row of the new-project sheet (B873). An empty value follows the
 * default, which the trigger always names: the app-wide reviewer default when
 * one is set, else the reviewer the worker agent gets, else (no worker yet)
 * that it follows the worker.
 */
export function CreateProjectReviewerField({
	agents,
	appReviewer,
	disabled,
	hostId,
	onChange,
	value,
	workerAgent,
}: {
	agents?: components["schemas"]["AgentReadinessSnapshot"][];
	appReviewer: string;
	disabled: boolean;
	hostId?: string;
	onChange: (value: string) => void;
	value: string;
	workerAgent: string;
}) {
	const { t } = useTranslation();
	const label = t("createProject.reviewerAgent");
	// With no worker picked yet there is no default to name; never show a
	// fallback harness (often an unauthenticated Claude Code) in its place.
	const emptyLabel = appReviewer
		? t("settings.project.reviewer.inheritApp", { agent: agentLabel(appReviewer) })
		: workerAgent ? undefined : t("createProject.reviewerFollowsWorker");
	return (
		<div className="flex flex-col gap-1.5">
			<Label className="agents-sheet-label text-xs font-medium text-muted-foreground">{label}</Label>
			<ReviewerSelect
				value={value}
				onChange={onChange}
				defaultHarness={appReviewer || (workerAgent ? newProjectReviewerFor(workerAgent) : "")}
				emptyLabel={emptyLabel}
				harnessOnly
				hostId={hostId}
				agents={agents}
				disabled={disabled}
				ariaLabel={label}
				triggerClassName="agents-sheet-control w-full text-control"
			/>
		</div>
	);
}
