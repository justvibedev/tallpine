import { attentionZone, type AttentionZone, type KanbanColumn, type SessionStatus } from "@tallpine/product-ui";
import type { WorkspaceSession } from "../types/workspace";

// Fixtures only: the lane a daemon would plausibly place a session of this
// status in. Product code never derives a lane; it renders the daemon's.
const FIXTURE_LANE: Record<AttentionZone, KanbanColumn> = {
	merge: "ready",
	action: "needs_review",
	pending: "validating",
	working: "building",
	done: "archive",
};

export const fixtureLane = (status: SessionStatus): KanbanColumn => FIXTURE_LANE[attentionZone(status)];

// A worker session fixture whose lane follows its status; override any field.
export function fixtureSession(overrides: Partial<WorkspaceSession> & Pick<WorkspaceSession, "id">): WorkspaceSession {
	const status = overrides.status ?? "working";
	return {
		workspaceId: "proj-1",
		workspaceName: "my-app",
		title: overrides.id,
		provider: "claude-code",
		kind: "worker",
		status,
		kanbanColumn: fixtureLane(status),
		updatedAt: "2026-06-10T00:00:00Z",
		prs: [],
		...overrides,
	};
}
