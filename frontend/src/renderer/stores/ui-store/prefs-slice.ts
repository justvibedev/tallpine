import type { StateCreator } from "zustand";
import { readStoredThemePreference, readStoredThemeStyle, resolveTheme, runThemeTransition, applyDocumentTheme, isDocumentThemeStyle, applyDocumentThemeStyle, systemTheme } from "../../lib/theme";
import { getLocalStorage } from "../../lib/local-storage";
import type { UiState } from "../ui-store";
import { diagnosticsStorageKey, legacyDeveloperModeStorageKey, remoteHostsStorageKey, sideChatsStorageKey, terminalCopyOnSelectStorageKey, themeStorageKey, themeStyleStorageKey, windowTranslucencyStorageKey } from "../../lib/storage-keys";


/** The Developer mode master switch is gone. Keep each user's effective state:
 * with it off, the Remote hosts, Diagnostics and Side chats flags it hid become
 * off; with it on they keep their stored values. The retired key is then removed. */
export function migrateDeveloperModeFlags(storage: Pick<Storage, "getItem" | "setItem" | "removeItem"> | null) {
	if (!storage) return;
	const legacy = storage.getItem(legacyDeveloperModeStorageKey);
	if (legacy === null) return;
	if (legacy === "true") {
		// Remote hosts used to default on once Developer mode was on.
		if (storage.getItem(remoteHostsStorageKey) === null) storage.setItem(remoteHostsStorageKey, "true");
	} else {
		storage.setItem(remoteHostsStorageKey, "false");
		storage.setItem(diagnosticsStorageKey, "false");
		storage.setItem(sideChatsStorageKey, "false");
	}
	storage.removeItem(legacyDeveloperModeStorageKey);
}

function initialRemoteHosts() {
	// Off until switched on (or carried over by the Developer mode migration).
	return getLocalStorage()?.getItem(remoteHostsStorageKey) === "true";
}

function initialDiagnostics() {
	return getLocalStorage()?.getItem(diagnosticsStorageKey) === "true";
}

function initialSideChats() {
	return getLocalStorage()?.getItem(sideChatsStorageKey) === "true";
}

function initialWindowTranslucency() {
	return getLocalStorage()?.getItem(windowTranslucencyStorageKey) === "true";
}

function initialTerminalCopyOnSelect() {
	return getLocalStorage()?.getItem(terminalCopyOnSelectStorageKey) !== "false";
}

const initialThemePreference = readStoredThemePreference();

const initialThemeStyle = readStoredThemeStyle();

migrateDeveloperModeFlags(getLocalStorage());

/** Persisted UI preferences: theme, theme style and the feature flags stored in local storage. */
export type PrefsSlice = Pick<
	UiState,
	| "themePreference"
	| "resolvedTheme"
	| "themeStyle"
	| "remoteHosts"
	| "diagnostics"
	| "sideChats"
	| "windowTranslucency"
	| "terminalCopyOnSelect"
	| "setThemePreference"
	| "setThemeStyle"
	| "setRemoteHosts"
	| "setDiagnostics"
	| "setSideChats"
	| "setWindowTranslucency"
	| "setTerminalCopyOnSelect"
	| "syncSystemTheme"
>;

export const createPrefsSlice: StateCreator<UiState, [], [], PrefsSlice> = (set, get) => ({
	themePreference: initialThemePreference,
	resolvedTheme: resolveTheme(initialThemePreference),
	themeStyle: initialThemeStyle,
	remoteHosts: initialRemoteHosts(),
	diagnostics: initialDiagnostics(),
	sideChats: initialSideChats(),
	windowTranslucency: initialWindowTranslucency(),
	terminalCopyOnSelect: initialTerminalCopyOnSelect(),
	setThemePreference: (themePreference) => {
		if (get().themePreference === themePreference) return;
		runThemeTransition(() => {
			const resolvedTheme = resolveTheme(themePreference);
			getLocalStorage()?.setItem(themeStorageKey, themePreference);
			applyDocumentTheme(resolvedTheme);
			set({ themePreference, resolvedTheme });
		});
	},
	setThemeStyle: (themeStyle) => {
		if (get().themeStyle === themeStyle) return;
		// Choosing the theme being previewed keeps the preview as-is. A View
		// Transition here would apply it a frame late, after the menu's close
		// has restored the old theme, and flash between the two.
		if (isDocumentThemeStyle(themeStyle)) {
			getLocalStorage()?.setItem(themeStyleStorageKey, themeStyle);
			set({ themeStyle });
			return;
		}
		runThemeTransition(() => {
			getLocalStorage()?.setItem(themeStyleStorageKey, themeStyle);
			applyDocumentThemeStyle(themeStyle);
			set({ themeStyle });
		});
	},
	setRemoteHosts: (remoteHosts) => {
		getLocalStorage()?.setItem(remoteHostsStorageKey, String(remoteHosts));
		set({ remoteHosts });
	},
	setDiagnostics: (diagnostics) => {
		getLocalStorage()?.setItem(diagnosticsStorageKey, String(diagnostics));
		set({ diagnostics });
	},
	setSideChats: (sideChats) => {
		getLocalStorage()?.setItem(sideChatsStorageKey, String(sideChats));
		set({ sideChats });
	},
	setWindowTranslucency: (windowTranslucency) => {
		getLocalStorage()?.setItem(windowTranslucencyStorageKey, String(windowTranslucency));
		set({ windowTranslucency });
	},
	setTerminalCopyOnSelect: (terminalCopyOnSelect) => {
		getLocalStorage()?.setItem(terminalCopyOnSelectStorageKey, String(terminalCopyOnSelect));
		set({ terminalCopyOnSelect });
	},
	syncSystemTheme: () => {
		const { themePreference, resolvedTheme } = get();
		if (themePreference !== "system") return;
		const next = systemTheme();
		if (next === resolvedTheme) return;
		runThemeTransition(() => {
			applyDocumentTheme(next);
			set({ resolvedTheme: next });
		});
	},
});
