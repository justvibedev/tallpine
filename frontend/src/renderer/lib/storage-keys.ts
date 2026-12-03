/**
 * Every localStorage key the renderer reads or writes. Keys are declared only
 * here (docs/frontend-code-structure.md#storage-keys); storage-keys.test.ts
 * fails on a storage call elsewhere that names its own key.
 *
 * Values are frozen: changing one orphans what users already have stored
 * (localStorage lives under ~/.tallpine/electron, where main.ts pins userData).
 * The legacy keys with the old AO prefix keep it for that reason and are
 * frozen in backend/internal/brand/legacy_ao_literals_test.go. New keys use
 * the tallpine prefix.
 */

// Shell layout and preferences (stores/ui-store).
export const sidebarStorageKey = "ao.sidebar.open";
export const railExpandedStorageKey = "ao.rail.expanded";
export const inspectorViewsStorageKey = "tallpine.inspectorViews";
export const remoteHostsStorageKey = "ao.remoteHosts";
export const diagnosticsStorageKey = "ao.diagnostics";
export const sideChatsStorageKey = "ao.sideChats";
export const terminalCopyOnSelectStorageKey = "ao.terminalCopyOnSelect";
export const themeStorageKey = "ao.theme";
export const themeStyleStorageKey = "ao.theme-style";
export const windowTranslucencyStorageKey = "ao.windowTranslucency";
/** Retired Developer mode switch; read once by the migration, then removed. */
export const legacyDeveloperModeStorageKey = "ao.developerMode";
export const terminalFontSizeStorageKey = "ao.terminal.fontSize";

// Resizable panel widths (hooks/useResizable).
export const sidebarWidthStorageKey = "ao-sidebar-w";
export const inspectorWidthStorageKey = "ao.inspector.widthPx";
export const browserCanvasWidthStorageKey = "ao.workspace.browser.canvasWidthPx";

// Sidebar and projects.
export const expandedProjectsStorageKey = "ao.sidebar.expanded-projects";
export const PROJECT_ORDER_STORAGE_KEY = "ao.sidebar.project-order";
export const PENDING_CREATED_PROJECTS_STORAGE_KEY = "ao.sidebar.pending-created-projects";
export const PINNED_PROJECTS_STORAGE_KEY = "ao.sidebar.pinned-projects";
export const PROJECT_HISTORY_KEY = "ao.project-history";
export const LAST_CLONE_DESTINATION_KEY = "ao.clone.lastDestinationParent";
export const LAST_IMPORT_REMOTE_URL_KEY = "ao.import.lastRemoteUrl";
export const backlogCaptureProjectStorageKey = "ao.backlog.captureProject";

// Chat, composer and models.
export const lastSeenStorageKey = "tallpine.chat.lastSeenReply";
export const justMeStorageKey = "tallpine.chat.justMe";
export const chatLastModelStorageKey = "ao.chatLastModel.v1";
export const modelFavoritesStorageKey = "ao.chat.modelFavorites";
export const RECENT_MODELS_STORAGE_KEY = "ao.recentModels.v1";
export const TASK_COMPOSER_PREFERENCES_STORAGE_KEY = "ao.taskComposer.preferences.v1";
/** Prefix of the per-host, per-agent model snapshots (lib/agent-model-cache). */
export const agentModelsSnapshotStoragePrefix = "ao.agentModels.v1:";

/** A session's chat draft. Stable across draft schema versions, so a newer
 *  decoder can find and migrate the prior record instead of orphaning it. */
export function chatDraftStorageKey(sessionId: string): string {
	return `ao.chat.draft:${encodeURIComponent(sessionId)}`;
}

/** The cross-tab lease on a session's chat draft scope. */
export function chatDraftScopeLeaseStorageKey(sessionId: string): string {
	return `ao.chat.draft.active:${encodeURIComponent(sessionId)}`;
}

/** Set once a session's MCP notice has been shown. */
export function mcpNoticeShownStorageKey(sessionId: string): string {
	return `ao:mcp-notice-shown:${sessionId}`;
}

// Files, review and plans.
export const filesDiffStyleStorageKey = "ao.files.diffStyle";

export function filesViewedStorageKey(sessionId: string, selectionKey: string): string {
	return `ao.files.viewed.${sessionId}.${selectionKey}`;
}

export function planDraftStorageKey(planId: string): string {
	return `tallpine.planDraft.${planId}`;
}

// Notices and cues.
export const harnessUpdateDismissalsStorageKey = "ao.harness-update-dismissals.v1";
export const phoneOnboardingDismissedStorageKey = "tallpine.phoneOnboardingDismissed";
export const retentionDefaultNoticeStorageKey = "tallpine.retentionDefaultNoticeSeen";

export function lastRunCueStorageKey(projectId: string): string {
	return `ao.cues.lastRun.${projectId}`;
}

// Phone pairing.
export const KEEP_AWAKE_STORAGE_KEY = "ao.mobile.keepAwake";

/** Dev builds only: previews another build channel's badge (BuildInfoTooltip). */
export const devBuildChannelStorageKey = "tallpine.dev.buildChannel";
