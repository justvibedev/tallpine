import type { StateCreator } from "zustand";
import type { FileDisplayMode, InspectorSessionState, InspectorView, UiState } from "../ui-store";
import { getLocalStorage } from "../../lib/local-storage";
import { inspectorViewsStorageKey } from "../../lib/storage-keys";


/** The tab the user last picked per session; automatic reveals (Browser) never land here. */
function rememberedInspectorViews(): Record<string, InspectorView> {
	try {
		const parsed: unknown = JSON.parse(getLocalStorage()?.getItem(inspectorViewsStorageKey) ?? "{}");
		return parsed && typeof parsed === "object" ? (parsed as Record<string, InspectorView>) : {};
	} catch {
		return {};
	}
}

function rememberInspectorView(sessionId: string, view: InspectorView) {
	getLocalStorage()?.setItem(inspectorViewsStorageKey, JSON.stringify({ ...rememberedInspectorViews(), [sessionId]: view }));
}

function inspectorState(sessions: Record<string, InspectorSessionState>, sessionId: string): InspectorSessionState {
	return sessions[sessionId] ?? { isOpen: false, view: "summary" };
}

/** Opening a session keeps the inspector closed until the user (or a browser
 *  reveal) opens it; read every open check through here so that default can't drift. */
export function inspectorIsOpen(sessions: Record<string, InspectorSessionState>, sessionId: string): boolean {
	return sessions[sessionId]?.isOpen ?? false;
}

/**
 * The display mode the user picked for this file in this open request, if any.
 * A newer open request (a different key) chooses its own mode instead.
 */
export function rememberedFileDisplayMode(
	state: Pick<UiState, "inspectorSessions">,
	sessionId: string,
	path: string | null,
	requestKey: number,
): FileDisplayMode | undefined {
	if (!path) return undefined;
	const remembered = state.inspectorSessions[sessionId]?.fileDisplayModes?.[path];
	return remembered?.requestKey === requestKey ? remembered.mode : undefined;
}

/** Per-session inspector state: open/closed, tab, browser reveal, Files selection and display modes. */
export type InspectorSlice = Pick<
	UiState,
	| "inspectorSessions"
	| "setInspectorOpen"
	| "toggleInspector"
	| "setInspectorView"
	| "initializeInspectorSession"
	| "setBrowserContentRevealed"
	| "setBrowserUnseen"
	| "setFilesChangedOnly"
	| "setFilesSelection"
	| "resetFilesSelection"
	| "setFileDisplayMode"
>;

export const createInspectorSlice: StateCreator<UiState, [], [], InspectorSlice> = (set) => ({
	inspectorSessions: {},
	setInspectorOpen: (sessionId, isOpen) =>
		set((state) => {
			const current = inspectorState(state.inspectorSessions, sessionId);
			return {
				inspectorSessions: {
					...state.inspectorSessions,
					[sessionId]: { ...current, isOpen },
				},
			};
		}),
	toggleInspector: (sessionId) =>
		set((state) => {
			const current = inspectorState(state.inspectorSessions, sessionId);
			return {
				inspectorSessions: {
					...state.inspectorSessions,
					[sessionId]: { ...current, isOpen: !current.isOpen },
				},
			};
		}),
	setInspectorView: (sessionId, view, remember = false) =>
		set((state) => {
			if (remember) rememberInspectorView(sessionId, view);
			const current = inspectorState(state.inspectorSessions, sessionId);
			const browserUnseen = view === "browser" ? false : current.browserUnseen;
			return {
				inspectorSessions: {
					...state.inspectorSessions,
					[sessionId]: { ...current, view, browserUnseen },
				},
			};
		}),
	initializeInspectorSession: (sessionId, hasBrowserContent, hasInspector) =>
		set((state) => {
			// Sessions without an inspector (e.g. orchestrator sessions) must not
			// gain a store entry at all — leave inspectorSessions[sessionId]
			// undefined so callers that key off its presence stay correct.
			if (!hasInspector) return state;
			const current = inspectorState(state.inspectorSessions, sessionId);
			if (current.initialized) return state;
			return {
				inspectorSessions: {
					...state.inspectorSessions,
					[sessionId]: {
						...current,
						initialized: true,
						view: rememberedInspectorViews()[sessionId] ?? "summary",
						browserContentRevealed: current.browserContentRevealed ?? hasBrowserContent,
					},
				},
			};
		}),
	setBrowserContentRevealed: (sessionId, browserContentRevealed) =>
		set((state) => {
			const current = inspectorState(state.inspectorSessions, sessionId);
			if (Boolean(current.browserContentRevealed) === browserContentRevealed) return state;
			return {
				inspectorSessions: {
					...state.inspectorSessions,
					[sessionId]: {
						...current,
						browserContentRevealed,
						browserUnseen: browserContentRevealed ? current.browserUnseen : false,
					},
				},
			};
		}),
	setBrowserUnseen: (sessionId, browserUnseen) =>
		set((state) => {
			const current = inspectorState(state.inspectorSessions, sessionId);
			if (Boolean(current.browserUnseen) === browserUnseen) return state;
			return {
				inspectorSessions: {
					...state.inspectorSessions,
					[sessionId]: { ...current, browserUnseen },
				},
			};
		}),
	setFilesChangedOnly: (sessionId, filesChangedOnly) =>
		set((state) => {
			const current = inspectorState(state.inspectorSessions, sessionId);
			if ((current.filesChangedOnly ?? true) === filesChangedOnly) return state;
			return {
				inspectorSessions: {
					...state.inspectorSessions,
					[sessionId]: { ...current, filesChangedOnly },
				},
			};
		}),
	setFilesSelection: (sessionId, filesSelection) =>
		set((state) => {
			const current = inspectorState(state.inspectorSessions, sessionId);
			if (current.filesSelection === filesSelection) return state;
			return {
				inspectorSessions: {
					...state.inspectorSessions,
					[sessionId]: { ...current, filesSelection },
				},
			};
		}),
	resetFilesSelection: (sessionId) =>
		set((state) => {
			const current = state.inspectorSessions[sessionId];
			if (!current?.filesSelection) return state;
			return {
				inspectorSessions: {
					...state.inspectorSessions,
					[sessionId]: { ...current, filesSelection: undefined },
				},
			};
		}),
	setFileDisplayMode: (sessionId, path, mode, requestKey) =>
		set((state) => {
			const current = inspectorState(state.inspectorSessions, sessionId);
			const previous = current.fileDisplayModes?.[path];
			if (previous?.mode === mode && previous.requestKey === requestKey) return state;
			return {
				inspectorSessions: {
					...state.inspectorSessions,
					[sessionId]: { ...current, fileDisplayModes: { ...current.fileDisplayModes, [path]: { mode, requestKey } } },
				},
			};
		}),
});
