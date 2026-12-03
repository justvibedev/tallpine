import { createBrowserAnnotationContext, type BrowserAnnotationKind, type BrowserAnnotationTarget, type BrowserSavedAnnotation } from "../shared/browser-annotations";
import { promptPositionForRect, type AnnotationRectLike } from "../shared/browser-annotation-overlay";
import { ADJUSTMENT_MIN_HEIGHT, ADJUSTMENT_WIDTH, ADJUST_MODE_ENABLED, COMMENT_CHROME_VERTICAL, COMMENT_MAX_HEIGHT, COMMENT_TEXTAREA_MIN_HEIGHT, COMMENT_WIDTH, PROMPT_GAP, PROMPT_GUTTER, emptyAdjustmentLocks, state } from "./state";
import { localId, nextAnnotationNumber, resolveTarget } from "./dom-capture";
import { applyAllAdjustments, restoreAdjustments } from "./adjustments";
import { emitState, submitBatch } from "./ipc-bridge";
import { adjustIcon, copyRect, ensureOverlay, hostOrigin, icon, renderAll } from "./overlay";
import { promoteAdjustmentPanel, toggleAdjustmentMode } from "./adjustment-panel";

/** Close an in-progress composer without removing saved batch annotations. */
export function clearOpenDraft(): void {
	const draft = state.session.draft;
	if (!draft) return;
	const element = state.selectedElement ?? resolveTarget(draft.target);
	if (element) restoreAdjustments(element, draft.adjustments);
	if (draft.id) applyAllAdjustments();
	delete state.session.draft;
	state.adjustmentLocks = emptyAdjustmentLocks();
	state.composerAnchorRect = null;
	state.selectedElement = null;
	state.hoveredElement = null;
	emitState();
}

export function openComposer(element: Element, annotation?: BrowserSavedAnnotation): void {
	state.selectedElement = element;
	state.hoveredElement = null;
	state.composerAnchorRect = copyRect(element.getBoundingClientRect());
	state.adjustmentLocks = emptyAdjustmentLocks();
	const target: BrowserAnnotationTarget = annotation?.target ?? { context: createBrowserAnnotationContext(element) };
	state.session.draft = annotation
		? { id: annotation.id, kind: annotation.kind, body: annotation.body, target, adjustments: annotation.adjustments.map((item) => ({ ...item })) }
		: { kind: "comment", body: "", target, adjustments: [] };
	emitState();
	renderAll();
	setTimeout(() => state.shadow?.querySelector<HTMLTextAreaElement>(".composer-note")?.focus(), 0);
}

export function closeComposer(): void {
	clearOpenDraft();
	renderAll();
}

export function saveDraft(): boolean {
	const draft = state.session.draft;
	if (!draft) return true;
	if (!draft.body.trim() && draft.adjustments.length === 0) {
		if (draft.id) discardSelected();
		else closeComposer();
		return true;
	}
	const now = new Date().toISOString();
	const existing = draft.id ? state.session.annotations.find((item) => item.id === draft.id) : undefined;
	if (existing) {
		existing.kind = draft.kind;
		existing.body = draft.body.trim();
		existing.target = draft.target;
		existing.adjustments = draft.adjustments.map((item) => ({ ...item }));
		existing.updatedAt = now;
	} else {
		state.session.annotations.push({
			id: localId("annotation"),
			number: nextAnnotationNumber(),
			kind: draft.kind,
			body: draft.body.trim(),
			target: draft.target,
			adjustments: draft.adjustments.map((item) => ({ ...item })),
			createdAt: now,
			updatedAt: now,
		});
	}
	delete state.session.draft;
	state.adjustmentLocks = emptyAdjustmentLocks();
	state.composerAnchorRect = null;
	state.selectedElement = null;
	state.hoveredElement = null;
	emitState();
	renderAll();
	return true;
}

function discardSelected(): void {
	const draft = state.session.draft;
	if (!draft) return;
	if (state.selectedElement) restoreAdjustments(state.selectedElement, draft.adjustments);
	if (draft.id) state.session.annotations = state.session.annotations.filter((annotation) => annotation.id !== draft.id);
	delete state.session.draft;
	state.adjustmentLocks = emptyAdjustmentLocks();
	state.composerAnchorRect = null;
	state.selectedElement = null;
	state.hoveredElement = null;
	emitState();
	renderAll();
}

export function showScreenshotNotice(): void {
	const notice = ensureOverlay().querySelector<HTMLElement>(".screenshot-notice");
	if (!notice) return;
	notice.hidden = false;
	if (state.screenshotNoticeTimer) clearTimeout(state.screenshotNoticeTimer);
	state.screenshotNoticeTimer = setTimeout(() => {
		const current = state.shadow?.querySelector<HTMLElement>(".screenshot-notice");
		if (current) current.hidden = true;
		state.screenshotNoticeTimer = null;
	}, 1_600);
}

/**
 * The add control is Enter's twin: it saves the draft, and stays inert while the
 * draft is empty so a stray click cannot dismiss the composer.
 */
export function syncComposerAddButton(): void {
	const button = state.shadow?.querySelector<HTMLButtonElement>('[data-action="add"]');
	if (!button) return;
	const draft = state.session.draft;
	button.disabled = !draft || (!draft.body.trim() && draft.adjustments.length === 0);
}

export function renderComposer(): void {
	const mount = ensureOverlay().querySelector<HTMLElement>(".composer-mount")!;
	const draft = state.session.draft;
	if (!draft) { mount.innerHTML = ""; return; }
	const target = state.selectedElement ?? resolveTarget(draft.target);
	// Always built in its comment shape, with the input row first: the adjustment
	// panel is added and removed in place so the row (and the caret) survives the
	// transition instead of being rebuilt from scratch behind the animation.
	mount.innerHTML = `
		<form class="composer chrome composer--comment" aria-label="Annotate selection">
			<div class="composer-input-row">
				${ADJUST_MODE_ENABLED ? `<button type="button" data-action="adjust" class="adjust-button" aria-label="Adjust element" title="Adjust element">${adjustIcon()}</button>` : ""}
				<textarea class="composer-note" rows="1" aria-label="Comment" placeholder="Add a comment..."></textarea>
				<button type="button" data-action="add" class="add-button" aria-label="Add annotation" title="Add annotation">${icon("arrow")}</button>
			</div>
		</form>`;
	const form = mount.querySelector<HTMLFormElement>("form")!;
	const textarea = form.querySelector<HTMLTextAreaElement>(".composer-note")!;
	const addButton = form.querySelector<HTMLButtonElement>('[data-action="add"]');
	textarea.value = draft.body;
	if (!state.composerAnchorRect && target) state.composerAnchorRect = copyRect(target.getBoundingClientRect());
	const resize = () => state.composerAnchorRect && resizeAndPositionComposer(form, textarea, state.composerAnchorRect);
	textarea.addEventListener("input", () => {
		draft.body = textarea.value;
		resize();
		emitState();
	});
	textarea.addEventListener("keydown", (event) => {
		event.stopPropagation();
		if (event.key === "Enter" && !event.shiftKey && !event.metaKey && !event.ctrlKey) { event.preventDefault(); saveDraft(); }
		else if (event.key === "Escape") { event.preventDefault(); closeComposer(); }
		else if (event.key === "Enter" && (event.metaKey || event.ctrlKey)) { event.preventDefault(); void submitBatch(); }
	});
	form.addEventListener("submit", (event) => { event.preventDefault(); saveDraft(); });
	form.addEventListener("keydown", (event) => {
		if (event.target === textarea) return;
		event.stopPropagation();
		if (event.key === "Escape") {
			event.preventDefault();
			closeComposer();
		}
	});
	form.querySelector<HTMLElement>('[data-action="adjust"]')?.addEventListener("click", () => {
		void toggleAdjustmentMode(form, draft, target, resize);
	});
	addButton?.addEventListener("click", () => saveDraft());
	syncComposerAddButton();
	resize();
	// A re-opened saved adjustment arrives already expanded; the composer itself
	// appeared instantly, so there is nothing to open *from*.
	if (ADJUST_MODE_ENABLED && draft.kind === "adjustment" && target) {
		promoteAdjustmentPanel(form, target, resize, { instant: true });
	}
}

export function applyComposerMode(form: HTMLFormElement, kind: BrowserAnnotationKind): void {
	const adjusting = kind === "adjustment";
	const textarea = form.querySelector<HTMLTextAreaElement>(".composer-note");
	if (textarea) {
		textarea.placeholder = adjusting ? "Describe these changes…" : "Add a comment...";
		textarea.setAttribute("aria-label", adjusting ? "Adjustment note" : "Comment");
	}
	const button = form.querySelector<HTMLButtonElement>('[data-action="adjust"]');
	if (!button) return;
	const label = adjusting ? "Return to comment" : "Adjust element";
	button.classList.toggle("adjust-button--active", adjusting);
	button.setAttribute("aria-label", label);
	button.title = label;
}

/** Put the composer back to its single-row shape without rebuilding it. */
export function demoteComposer(form: HTMLFormElement): void {
	form.querySelector("[data-adjustment-panel]")?.remove();
	form.classList.remove("composer--above");
	form.classList.replace("composer--adjustment", "composer--comment");
	applyComposerMode(form, "comment");
}

/**
 * Tallest the card may get: the room the element leaves on the side the card
 * opens towards. There is no fixed ceiling on top of that — a panel only grows
 * this far when its property list actually needs the space, so a long inspector
 * is readable in one go instead of hiding its last rows behind a scroll, and a
 * short one stays the compact card it always was.
 */
export function composerMaxHeight(): number {
	const viewport = viewportSize();
	const rect = state.composerAnchorRect;
	const room = viewport.height - PROMPT_GUTTER * 2;
	if (!rect) return room;
	const above = rect.top - PROMPT_GAP - PROMPT_GUTTER;
	const below = viewport.height - PROMPT_GUTTER - (rect.bottom + PROMPT_GAP);
	return Math.max(ADJUSTMENT_MIN_HEIGHT, Math.min(room, Math.max(above, below)));
}

function viewportSize(): { width: number; height: number } {
	return {
		width: Math.min(window.innerWidth, document.documentElement.clientWidth || window.innerWidth),
		height: Math.min(window.innerHeight, document.documentElement.clientHeight || window.innerHeight),
	};
}

export function composerWidth(adjusting: boolean): number {
	return Math.max(0, Math.min(adjusting ? ADJUSTMENT_WIDTH : COMMENT_WIDTH, viewportSize().width - PROMPT_GUTTER * 2));
}

/**
 * Where the composer card lands for a given height.
 *
 * Callers pass the height the card will *end* at, so which side of the element
 * it opens on is decided once: re-deriving the flip from a mid-animation height
 * is what used to make the card jump to the other side of the element partway
 * through, and what made its contents slide under a fixed edge.
 *
 * The edge the card is glued to does not depend on that height — the top when it
 * opens downwards, the bottom when it opens upwards — so the row of controls
 * keeps its place while the panel grows or shrinks away from it.
 */
export function composerPlacement(
	rect: AnnotationRectLike,
	width: number,
	height: number,
): { left: number; top: number; bottom: number; above: boolean } {
	const viewport = viewportSize();
	const position = promptPositionForRect(rect, {
		width: viewport.width,
		height: viewport.height,
		promptWidth: width,
		promptHeight: height,
		gutter: PROMPT_GUTTER,
		gap: PROMPT_GAP,
	});
	return {
		left: position.left,
		top: position.top,
		bottom: position.top + height,
		above: position.top < rect.top,
	};
}

export function resizeAndPositionComposer(
	form: HTMLFormElement,
	textarea: HTMLTextAreaElement,
	rect: AnnotationRectLike,
	follow = false,
): void {
	const viewport = viewportSize();
	const adjusting = form.classList.contains("composer--adjustment");
	const width = composerWidth(adjusting);
	form.style.width = `${width}px`;
	if (adjusting) {
		form.style.maxHeight = `${composerMaxHeight()}px`;
		textarea.style.height = "0px";
		textarea.style.height = `${Math.min(72, Math.max(COMMENT_TEXTAREA_MIN_HEIGHT, textarea.scrollHeight))}px`;
		textarea.style.overflowY = "hidden";
	} else {
		form.style.maxHeight = "none";
		textarea.style.height = "0px";
		const spaceAbove = rect.top - PROMPT_GAP - PROMPT_GUTTER;
		const spaceBelow = viewport.height - PROMPT_GUTTER - rect.bottom - PROMPT_GAP;
		const availableHeight = Math.max(spaceAbove, spaceBelow);
		const maxComposerHeight = Math.max(44, Math.min(COMMENT_MAX_HEIGHT, availableHeight));
		const maxTextareaHeight = Math.max(COMMENT_TEXTAREA_MIN_HEIGHT, maxComposerHeight - COMMENT_CHROME_VERTICAL);
		const naturalHeight = Math.max(COMMENT_TEXTAREA_MIN_HEIGHT, textarea.scrollHeight);
		textarea.style.height = `${Math.min(maxTextareaHeight, naturalHeight)}px`;
		textarea.style.overflowY = naturalHeight > maxTextareaHeight ? "auto" : "hidden";
	}
	// The card's own height decides where it lands, so the placement matches what
	// the panel animation settled on instead of drifting from a rounded-up guess.
	const measured = form.getBoundingClientRect().height;
	const height = Math.min(viewport.height - PROMPT_GUTTER * 2, measured > 1 ? measured : 44);
	const placement = composerPlacement(rect, width, height);
	const origin = hostOrigin();
	if (!state.composerPanelAnimating) {
		// Which side the card opens on is decided when it grows, not from every
		// intermediate height — otherwise collapsing a section could hop the card
		// to the other side of the element. A closed composer decides for itself.
		if (!adjusting) form.classList.toggle("composer--above", placement.above);
		const above = form.classList.contains("composer--above");
		const rawTop = above ? rect.top - PROMPT_GAP - height : rect.bottom + PROMPT_GAP;
		const top = follow || !above ? rawTop : Math.max(PROMPT_GUTTER, rawTop);
		form.style.top = `${top - origin.top}px`;
	}
	form.style.left = `${placement.left - origin.left}px`;
}
