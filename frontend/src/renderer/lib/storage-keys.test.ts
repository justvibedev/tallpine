import { readdirSync, readFileSync } from "node:fs";
import { join, relative, resolve } from "node:path";
import { describe, expect, it } from "vitest";
import * as keys from "./storage-keys";

const RENDERER = resolve(__dirname, "..");
const MARK = "zzKEYzz";

/** Static keys by export name, and builder functions by the prefix they produce. */
function declaredKeys(): { statics: Record<string, string>; prefixes: Record<string, string> } {
	const statics: Record<string, string> = {};
	const prefixes: Record<string, string> = {};
	for (const [name, value] of Object.entries(keys)) {
		if (typeof value === "string") statics[name] = value;
		else if (typeof value === "function") {
			const built = (value as (...args: string[]) => string)(MARK, MARK);
			prefixes[name] = built.slice(0, built.indexOf(MARK));
		}
	}
	return { statics, prefixes };
}

function rendererSources(dir = RENDERER): string[] {
	return readdirSync(dir, { withFileTypes: true }).flatMap((entry) => {
		const path = join(dir, entry.name);
		if (entry.isDirectory()) return entry.name === "test" ? [] : rendererSources(path);
		if (!/\.tsx?$/.test(entry.name) || /\.test(\.[\w-]+)?\.tsx?$/.test(entry.name)) return [];
		return path.endsWith("lib/storage-keys.ts") ? [] : [path];
	});
}

describe("storage keys", () => {
	it("keeps every key value byte-identical, so stored state survives", () => {
		expect(declaredKeys()).toEqual({
			statics: {
				KEEP_AWAKE_STORAGE_KEY: "ao.mobile.keepAwake",
				LAST_CLONE_DESTINATION_KEY: "ao.clone.lastDestinationParent",
				LAST_IMPORT_REMOTE_URL_KEY: "ao.import.lastRemoteUrl",
				PENDING_CREATED_PROJECTS_STORAGE_KEY: "ao.sidebar.pending-created-projects",
				PINNED_PROJECTS_STORAGE_KEY: "ao.sidebar.pinned-projects",
				PROJECT_HISTORY_KEY: "ao.project-history",
				PROJECT_ORDER_STORAGE_KEY: "ao.sidebar.project-order",
				RECENT_MODELS_STORAGE_KEY: "ao.recentModels.v1",
				TASK_COMPOSER_PREFERENCES_STORAGE_KEY: "ao.taskComposer.preferences.v1",
				agentModelsSnapshotStoragePrefix: "ao.agentModels.v1:",
				backlogCaptureProjectStorageKey: "ao.backlog.captureProject",
				browserCanvasWidthStorageKey: "ao.workspace.browser.canvasWidthPx",
				chatLastModelStorageKey: "ao.chatLastModel.v1",
				devBuildChannelStorageKey: "tallpine.dev.buildChannel",
				diagnosticsStorageKey: "ao.diagnostics",
				expandedProjectsStorageKey: "ao.sidebar.expanded-projects",
				filesDiffStyleStorageKey: "ao.files.diffStyle",
				harnessUpdateDismissalsStorageKey: "ao.harness-update-dismissals.v1",
				inspectorViewsStorageKey: "tallpine.inspectorViews",
				inspectorWidthStorageKey: "ao.inspector.widthPx",
				justMeStorageKey: "tallpine.chat.justMe",
				lastSeenStorageKey: "tallpine.chat.lastSeenReply",
				legacyDeveloperModeStorageKey: "ao.developerMode",
				modelFavoritesStorageKey: "ao.chat.modelFavorites",
				phoneOnboardingDismissedStorageKey: "tallpine.phoneOnboardingDismissed",
				railExpandedStorageKey: "ao.rail.expanded",
				remoteHostsStorageKey: "ao.remoteHosts",
				retentionDefaultNoticeStorageKey: "tallpine.retentionDefaultNoticeSeen",
				sideChatsStorageKey: "ao.sideChats",
				sidebarStorageKey: "ao.sidebar.open",
				sidebarWidthStorageKey: "ao-sidebar-w",
				terminalCopyOnSelectStorageKey: "ao.terminalCopyOnSelect",
				terminalFontSizeStorageKey: "ao.terminal.fontSize",
				themeStorageKey: "ao.theme",
				themeStyleStorageKey: "ao.theme-style",
				windowTranslucencyStorageKey: "ao.windowTranslucency",
			},
			prefixes: {
				chatDraftScopeLeaseStorageKey: "ao.chat.draft.active:",
				chatDraftStorageKey: "ao.chat.draft:",
				filesViewedStorageKey: "ao.files.viewed.",
				lastRunCueStorageKey: "ao.cues.lastRun.",
				mcpNoticeShownStorageKey: "ao:mcp-notice-shown:",
				planDraftStorageKey: "tallpine.planDraft.",
			},
		});
		expect(keys.chatDraftStorageKey("a b")).toBe("ao.chat.draft:a%20b");
		expect(keys.filesViewedStorageKey("s1", "commit:abc")).toBe("ao.files.viewed.s1.commit:abc");
	});

	it("names every renderer storage key through storage-keys.ts", () => {
		const { statics, prefixes } = declaredKeys();
		const declared = new Set(Object.values(statics));
		const builtPrefixes = Object.values(prefixes);
		const offenders: string[] = [];
		for (const file of rendererSources()) {
			const rel = relative(RENDERER, file);
			readFileSync(file, "utf8").split("\n").forEach((line, index) => {
				const at = `${rel}:${index + 1}: ${line.trim()}`;
				// A storage call or a useResizable storageKey with its own literal key.
				if (/\.(getItem|setItem|removeItem)\(\s*["'`]/.test(line) || /\bstorageKey:\s*["'`]/.test(line)) offenders.push(at);
				// A copy of a declared key, or of a key builder's prefix.
				for (const match of line.matchAll(/["'`]([^"'`$]+)/g)) {
					const literal = match[1]!;
					if (declared.has(literal) || builtPrefixes.some((prefix) => literal.startsWith(prefix))) offenders.push(at);
				}
			});
		}
		expect(rendererSources().length).toBeGreaterThan(200);
		expect(offenders).toEqual([]);
	});
});
