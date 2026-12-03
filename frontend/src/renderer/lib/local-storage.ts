/** window.localStorage, or null where there is none (tests without a DOM, SSR-like contexts). */
export function getLocalStorage() {
	if (typeof window === "undefined" || !window.localStorage) return null;
	return window.localStorage;
}
