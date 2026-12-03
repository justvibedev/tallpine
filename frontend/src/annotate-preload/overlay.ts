import { type AnnotationRectLike } from "../shared/browser-annotation-overlay";
import { ADJUST_ICON, state } from "./state";
import { openComposer, renderComposer, resizeAndPositionComposer } from "./composer";
import { resolveTarget } from "./dom-capture";
import { overlayStyles, registerFonts } from "./overlay-styles";

export function renderAll(): void {
	if (!state.enabled) return;
	ensureOverlay();
	renderHover();
	renderMarkers();
	renderComposer();
}

export function renderHover(): void {
	const highlight = ensureOverlay().querySelector<HTMLElement>(".hover");
	if (!highlight) return;
	const target = state.session.draft
		? (state.selectedElement ?? resolveTarget(state.session.draft.target))
		: state.hoveredElement;
	if (!target) {
		highlight.hidden = true;
		return;
	}
	highlight.hidden = false;
	positionBox(highlight, target.getBoundingClientRect());
}

export function renderMarkers(): void {
	const root = ensureOverlay();
	const markers = root.querySelector<HTMLElement>(".markers")!;
	markers.innerHTML = "";
	const stacks = new Map<string, number>();
	for (const annotation of state.session.annotations) {
		const element = resolveTarget(annotation.target);
		if (!element) continue;
		const rect = element.getBoundingClientRect();
		const origin = hostOrigin();
		const key = `${Math.round(rect.left)}:${Math.round(rect.top)}`;
		const offset = stacks.get(key) ?? 0;
		stacks.set(key, offset + 1);
		const marker = document.createElement("button");
		marker.className = "marker chrome";
		marker.type = "button";
		marker.textContent = String(annotation.number);
		marker.title = `Edit ${annotation.kind} ${annotation.number}`;
		marker.style.left = `${rect.right - 9 + offset * 15 - origin.left}px`;
		marker.style.top = `${rect.top - 9 - origin.top}px`;
		marker.addEventListener("click", (event) => {
			event.stopPropagation();
			if (!state.session.draft) openComposer(element, annotation);
		});
		markers.appendChild(marker);
	}
}

export function icon(name: "camera" | "eye" | "trash" | "close" | "arrow" | "check" | "sliders" | "sliders-horizontal" | "palette" | "sparkles" | "settings" | "reset" | "link" | "plus"): string {
	const paths = {
		camera: '<path d="M14.5 5 13 3h-4L7.5 5H4a2 2 0 0 0-2 2v9a2 2 0 0 0 2 2h16a2 2 0 0 0 2-2V7a2 2 0 0 0-2-2z"/><circle cx="11" cy="11" r="3.5"/>',
		eye: '<path d="M2 12s3.5-6 10-6 10 6 10 6-3.5 6-10 6S2 12 2 12z"/><circle cx="12" cy="12" r="2.5"/>',
		trash: '<path d="M3 6h18M8 6V4h8v2m-9 0 1 14h8l1-14M10 10v6m4-6v6"/>',
		close: '<path d="m6 6 12 12M18 6 6 18"/>',
		arrow: '<path d="M12 19V5m-7 7 7-7 7 7"/>',
		check: '<path d="m5 12 4 4 10-10"/>',
		sliders: '<path d="M4 21v-7m0-4V3m8 18v-9m0-4V3m8 18v-5m0-4V3M1 14h6m2-6h6m2 8h6"/>',
		"sliders-horizontal": '<path d="M21 4H14M10 4H3M21 12h-9M8 12H3M21 20h-5M12 20H3M14 2v4M8 10v4M16 18v4"/>',
		palette: '<path d="M12 22a1 1 0 0 1 0-20 10 9 0 0 1 10 9 5 5 0 0 1-5 5h-2.25a1.75 1.75 0 0 0-1.4 2.8l.3.4a1.75 1.75 0 0 1-1.4 2.8z"/><circle cx="13.5" cy="6.5" r=".5" fill="currentColor" stroke="none"/><circle cx="17.5" cy="10.5" r=".5" fill="currentColor" stroke="none"/><circle cx="6.5" cy="12.5" r=".5" fill="currentColor" stroke="none"/><circle cx="8.5" cy="7.5" r=".5" fill="currentColor" stroke="none"/>',
		sparkles: '<path d="M15 4 16 8l4 1-3 3 1 4-4-2-4 2 1-4-3-3 4-1 1-4m-9 3 1 2 2 1-2 1-1 2-1-2-2-1 2-1 1-2m18 12 1 2 2 1-2 1-1 2-1-2-2-1 2-1 1-2"/>',
		settings: '<path d="M12 8a4 4 0 1 0 0 8 4 4 0 0 0 0-8z"/><path d="M12 2v2M12 20v2M4.93 4.93l1.41 1.41M17.66 17.66l1.41 1.41M2 12h2M20 12h2M4.93 19.07l1.41-1.41M17.66 6.34l1.41-1.41"/>',
		reset: '<path d="M3 12a9 9 0 1 0 3-6.7L3 8m0-5v5h5"/>',
		link: '<path d="M10 13a5 5 0 0 0 7.54.54l2-2a5 5 0 0 0-7.07-7.07l-1.15 1.15M14 11a5 5 0 0 0-7.54-.54l-2 2a5 5 0 0 0 7.07 7.07l1.14-1.14"/>',
		plus: '<path d="M12 5v14M5 12h14"/>',
	};
	return `<svg viewBox="0 0 24 24" aria-hidden="true">${paths[name]}</svg>`;
}

export function adjustIcon(): string {
	return icon(ADJUST_ICON);
}

export function prefersReducedMotion(): boolean {
	return window.matchMedia("(prefers-reduced-motion: reduce)").matches;
}

export function refreshPositions(): void {
	if (!state.enabled) return;
	state.shadow?.querySelector(".hover")?.classList.add("hover--tracking");
	renderHover();
	renderMarkers();
	if (!state.session.draft) return;
	const form = state.shadow?.querySelector<HTMLFormElement>(".composer");
	const textarea = form?.querySelector<HTMLTextAreaElement>(".composer-note");
	const target = state.selectedElement ?? resolveTarget(state.session.draft.target);
	if (target) state.composerAnchorRect = copyRect(target.getBoundingClientRect());
	if (form && textarea && state.composerAnchorRect) resizeAndPositionComposer(form, textarea, state.composerAnchorRect, true);
}

// A transformed page makes position:fixed follow the document. Offset from the overlay host.
export function hostOrigin(): { left: number; top: number } {
	const rect = state.host?.getBoundingClientRect();
	return { left: rect?.left ?? 0, top: rect?.top ?? 0 };
}

export function copyRect(rect: AnnotationRectLike): AnnotationRectLike {
	return { left: rect.left, top: rect.top, bottom: rect.bottom };
}

function positionBox(box: HTMLElement, rect: DOMRect): void {
	const origin = hostOrigin();
	box.style.left = `${rect.left - origin.left}px`;
	box.style.top = `${rect.top - origin.top}px`;
	box.style.width = `${rect.width}px`;
	box.style.height = `${rect.height}px`;
}

export function ensureOverlay(): ShadowRoot {
	if (state.shadow && state.host?.isConnected) return state.shadow;
	state.host = document.createElement("div");
	state.host.setAttribute("data-tallpine-annotation-root", "");
	state.host.style.cssText = "position:fixed;inset:0;z-index:2147483647;pointer-events:none";
	(document.documentElement ?? document.body).appendChild(state.host);
	// Closed: page script cannot reach the composer's textarea through host.shadowRoot.
	state.shadow = state.host.attachShadow({ mode: "closed" });
	registerFonts(state.shadow);
	state.shadow.innerHTML = `<style>${overlayStyles()}</style><div class="hover" hidden></div><div class="markers"></div><div class="composer-mount"></div><div class="screenshot-notice chrome" hidden>Screenshot copied to clipboard</div>`;
	return state.shadow;
}

export function cleanupOverlay(): void { state.host?.remove(); state.host = null; state.shadow = null; }

export function escapeAttribute(value: string): string { return value.replace(/&/g, "&amp;").replace(/"/g, "&quot;").replace(/</g, "&lt;").replace(/>/g, "&gt;"); }

export function escapeHtml(value: string): string { return value.replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;"); }
