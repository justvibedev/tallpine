import { isUserInputEvent } from "../shared/annotation-trust";
import { annotationElementKind, createBrowserAnnotationContext, type BrowserAnnotationTarget } from "../shared/browser-annotations";
import { refreshPositions, renderHover } from "./overlay";
import { MARKDOWN_TARGETS, state } from "./state";
import { closeComposer, openComposer } from "./composer";
import { setEnabled, submitBatch } from "./ipc-bridge";

export function installListeners(): void {
	document.addEventListener("pointermove", handlePointerMove, true);
	document.addEventListener("click", handleClick, true);
	document.addEventListener("keydown", handleKeyDown, true);
	window.addEventListener("scroll", refreshPositions, true);
	window.addEventListener("resize", refreshPositions, true);
}

export function removeListeners(): void {
	document.removeEventListener("pointermove", handlePointerMove, true);
	document.removeEventListener("click", handleClick, true);
	document.removeEventListener("keydown", handleKeyDown, true);
	window.removeEventListener("scroll", refreshPositions, true);
	window.removeEventListener("resize", refreshPositions, true);
}

function handlePointerMove(event: PointerEvent): void {
	if (!isUserInputEvent(event) || !state.enabled || isOverlayEvent(event) || state.session.draft) return;
	state.shadow?.querySelector(".hover")?.classList.remove("hover--tracking");
	const target = annotationTarget(event.target);
	if (target === state.hoveredElement) return;
	state.hoveredElement = target;
	renderHover();
}

function handleClick(event: MouseEvent): void {
	if (!isUserInputEvent(event) || !state.enabled || isOverlayEvent(event)) return;
	if (state.session.draft) {
		event.preventDefault();
		event.stopImmediatePropagation();
		closeComposer();
		return;
	}
	const target = annotationTarget(event.target);
	if (!target) return;
	event.preventDefault();
	event.stopImmediatePropagation();
	openComposer(target);
}

function handleKeyDown(event: KeyboardEvent): void {
	if (!isUserInputEvent(event) || !state.enabled || isOverlayEvent(event)) return;
	if (event.key === "Escape") {
		event.preventDefault();
		if (state.session.draft) closeComposer();
		else setEnabled(false, "escape");
	} else if ((event.metaKey || event.ctrlKey) && event.key === "Enter") {
		event.preventDefault();
		void submitBatch();
	}
}

function annotationTarget(target: EventTarget | null): Element | null {
	if (!(target instanceof Element)) return null;
	const element =
		target.closest("button, a, input, textarea, select, [role]") ??
		(target.closest(".markdown-body") ? target.closest(MARKDOWN_TARGETS) : null) ??
		target.closest("[data-testid], [id], [class]") ??
		target;
	return element === document.documentElement || element === document.body ? null : element;
}

const NON_EDITABLE_TEXT_TAGS = new Set(["IMG", "SVG", "PICTURE", "VIDEO", "CANVAS", "INPUT", "TEXTAREA", "SELECT", "OPTION"]);

export function editableTextNode(element: Element): Text | null {
	if (NON_EDITABLE_TEXT_TAGS.has(element.tagName)) return null;
	const known = state.editableTextTargets.get(element);
	if (known?.isConnected) return known;
	const direct = Array.from(element.childNodes).filter(
		(node): node is Text => node.nodeType === Node.TEXT_NODE && Boolean(node.nodeValue?.trim()),
	);
	if (direct.length === 1) {
		state.editableTextTargets.set(element, direct[0]);
		return direct[0];
	}
	if (direct.length > 1) return null;
	const elementText = compactVisibleText(element.textContent ?? "");
	if (!elementText) return null;
	const candidates = Array.from(element.querySelectorAll("*")).flatMap((candidate) => {
		if (NON_EDITABLE_TEXT_TAGS.has(candidate.tagName)) return [];
		const nodes = Array.from(candidate.childNodes).filter(
			(node): node is Text => node.nodeType === Node.TEXT_NODE && Boolean(node.nodeValue?.trim()),
		);
		return nodes.length === 1 && compactVisibleText(candidate.textContent ?? "") === elementText ? nodes : [];
	});
	if (candidates.length !== 1) return null;
	state.editableTextTargets.set(element, candidates[0]);
	return candidates[0];
}

function compactVisibleText(value: string): string {
	return value.replace(/\s+/g, " ").trim();
}

export function resolveTarget(target: BrowserAnnotationTarget): Element | null {
	const context = target.context;
	const exact = uniqueQuery(context.selector);
	if (exact) return exact;
	if (context.id) {
		const byId = document.getElementById(context.id);
		if (byId?.tagName.toLowerCase() === context.tag) return byId;
	}
	if (context.testId) {
		const byTestId = uniqueQuery(`[data-testid="${cssEscape(context.testId)}"]`);
		if (byTestId?.tagName.toLowerCase() === context.tag) return byTestId;
	}
	const candidates = Array.from(document.querySelectorAll(context.tag)).filter((candidate) => {
		if (context.role && candidate.getAttribute("role") !== context.role) return false;
		if (context.ariaLabel && createBrowserAnnotationContext(candidate).ariaLabel !== context.ariaLabel) return false;
		if (context.visibleText && (candidate.textContent ?? "").replace(/\s+/g, " ").trim() !== context.visibleText) return false;
		return true;
	});
	return candidates.length === 1 ? candidates[0] : null;
}

function uniqueQuery(selector: string): Element | null {
	try { const matches = document.querySelectorAll(selector); return matches.length === 1 ? matches[0] : null; } catch { return null; }
}

function isOverlayEvent(event: Event): boolean { return Boolean(state.host && event.composedPath().includes(state.host)); }

export function waitForPaint(): Promise<void> { return new Promise((resolve) => requestAnimationFrame(() => requestAnimationFrame(() => resolve()))); }

export function nextAnnotationNumber(): number { return state.session.annotations.reduce((max, item) => Math.max(max, item.number), 0) + 1; }

export function localId(prefix: string): string { state.nextLocalId += 1; return `${prefix}-${Date.now().toString(36)}-${state.nextLocalId.toString(36)}`; }

export function samePage(left: string, right: string): boolean { try { const a = new URL(left); const b = new URL(right); a.hash = ""; b.hash = ""; return a.href === b.href; } catch { return left.split("#")[0] === right.split("#")[0]; } }

export function kebabCase(value: string): string { return value.replace(/[A-Z]/g, (letter) => `-${letter.toLowerCase()}`); }

function cssEscape(value: string): string { return globalThis.CSS?.escape ? globalThis.CSS.escape(value) : value.replace(/[^a-zA-Z0-9_-]/g, "\\$&"); }

export function elementCaption(element: Element): { kind: string; text: string } {
	const kind = annotationElementKind({
		tag: element.tagName.toLowerCase(),
		role: element.getAttribute("role") || undefined,
	});
	const raw = (element as HTMLElement).innerText || element.textContent || element.getAttribute("alt") || element.getAttribute("aria-label") || "";
	const text = raw.replace(/\s+/g, " ").trim();
	if (!text || text.toLowerCase() === kind.toLowerCase()) return { kind, text: "" };
	const limit = 72;
	return { kind, text: text.length > limit ? `${text.slice(0, limit - 1).trimEnd()}…` : text };
}
