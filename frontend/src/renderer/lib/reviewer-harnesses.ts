import type { components } from "@tallpine/shared/api/schema";

// Reviewers are a narrower vocabulary than worker agents on purpose: a
// reviewer-only tool must not become a valid worker, and the daemon rejects
// anything outside this set.
//
// The set itself comes from the daemon rather than being maintained here. The
// review trigger's request schema is generated from domain.AllReviewerHarnesses,
// so this union IS the server's list; the array below is checked both directions
// to prevent hiding newly-added reviewers.
export type ReviewerHarnessId = NonNullable<components["schemas"]["TriggerReviewRequest"]["harness"]>;

const REVIEWER_HARNESS_IDS = [
	"claude-code",
	"codex",
	"kiro",
	"deepseek-harness",
] as const satisfies readonly ReviewerHarnessId[];

type UnlistedReviewerHarness = Exclude<ReviewerHarnessId, (typeof REVIEWER_HARNESS_IDS)[number]>;
const _everyReviewerHarnessIsListed: UnlistedReviewerHarness extends never ? true : never = true;
void _everyReviewerHarnessIsListed;

export const KNOWN_REVIEWER_HARNESS_IDS: ReadonlySet<string> = new Set(REVIEWER_HARNESS_IDS);

export const WORKER_DEFAULT_REVIEWERS: Readonly<Partial<Record<string, ReviewerHarnessId>>> = {
	"claude-code": "claude-code",
	codex: "codex",
};

export function toReviewerHarnessId(value?: string): ReviewerHarnessId | undefined {
	return value && KNOWN_REVIEWER_HARNESS_IDS.has(value) ? (value as ReviewerHarnessId) : undefined;
}

/**
 * The reviewer a project's workers get when the project names none and no
 * app-wide reviewer default is set, for a project being created. Claude Code
 * and Codex workers inherit their own harness; any other reviewer-capable
 * worker (Kiro, DeepSeek) has it pinned at creation (domain
 * pinNewProjectReviewer), so a Kiro-only project never reviews with Claude
 * Code unasked. Only a worker that cannot review falls back to Claude Code.
 */
export function newProjectReviewerFor(workerAgent: string): ReviewerHarnessId {
	return toReviewerHarnessId(workerAgent) ?? "claude-code";
}
