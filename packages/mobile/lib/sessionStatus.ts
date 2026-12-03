// Derived session status, split out of api.ts so pure view-model modules can
// use it — api.ts chains through config.ts into AsyncStorage and react-native,
// so nothing importing a value from it is unit-testable.
//
// Re-exported from api.ts, so existing call sites are unchanged.
import type { DashboardSession } from "./api";
import { toSessionStatus, type SessionStatus } from "@tallpine/product-ui/session-models";
import {
	attentionZone,
	phoneAttentionBucket,
	sessionWantsAttention,
} from "@tallpine/product-ui/session-presentation";
import type { AttentionLevel } from "./theme";

// Same normalisation as desktop: a missing or unknown wire status is "unknown" (an action).
function statusOf(s: DashboardSession): SessionStatus {
	return s.isTerminated === true ? "terminated" : toSessionStatus(s.status ?? undefined);
}

// One rule: the desktop's attentionZone, with the phone's respond/review split
// as a thin mapping over it (product-ui phoneAttentionBucket).
export function attentionOf(s: DashboardSession): AttentionLevel {
	const model = { status: statusOf(s), needsInputAudience: s.needsInputAudience };
	return phoneAttentionBucket(attentionZone(model), model);
}

/** Same sessions the desktop badge counts: merge-ready or needing the human. */
export function wantsAttention(s: DashboardSession): boolean {
	return sessionWantsAttention({
		status: statusOf(s),
		needsInputAudience: s.needsInputAudience,
		isTerminated: s.isTerminated,
	});
}

// The one session title both apps show (shared with desktop).
export { sessionTitle } from "@tallpine/product-ui/session-title";
