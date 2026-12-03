import { animate } from "motion";
import { type BrowserAnnotationDraft, type BrowserAdjustmentProperty, type BrowserStyleAdjustment } from "../shared/browser-annotations";
import { type AnnotationRectLike } from "../shared/browser-annotation-overlay";
import { ADJUSTMENTS, COLOR_PROPERTIES, PIXEL_PROPERTIES, type AdjustmentDefinition } from "./adjustment-definitions";
import { baselineValue, resetAdjustment, restoreAdjustments, syncAdjustmentFieldState, synchronizeLockedValues, updateAdjustment } from "./adjustments";
import { ADJUSTMENT_MIN_HEIGHT, type AdjustmentLockName, COMPOSER_CLOSE_MS, COMPOSER_OPEN_MS, COMPOSER_PAD, COMPOSER_TRANSITION_EASE, SPACING_SECTION_MS, emptyAdjustmentLocks, spacingSectionAnimations, state } from "./state";
import { applyComposerMode, composerMaxHeight, composerPlacement, composerWidth, demoteComposer } from "./composer";
import { copyRect, escapeAttribute, escapeHtml, hostOrigin, icon, prefersReducedMotion } from "./overlay";
import { emitState } from "./ipc-bridge";
import { editableTextNode, elementCaption } from "./dom-capture";

function bindAdjustmentPanel(form: HTMLFormElement, target: Element, resize: () => void): void {
	const panel = form.querySelector<HTMLElement>("[data-adjustment-panel]");
	if (!panel) return;
	// The panel scrolls without a scrollbar: keep the cue on its overflowed edge.
	panel.querySelector<HTMLElement>(".adjustment-scroll")
		?.addEventListener("scroll", () => syncPanelScrollCue(panel), { passive: true });
	form.querySelectorAll<HTMLInputElement | HTMLSelectElement | HTMLTextAreaElement>("[data-property]").forEach((input) => {
		input.addEventListener("input", () => {
			const property = input.dataset.property as BrowserAdjustmentProperty;
			const value = adjustmentInputValue(input, property);
			updateAdjustment(target, property, value);
			syncAdjustmentFieldState(property);
			if (COLOR_PROPERTIES.has(property)) {
				const valueLabel = input.closest(".field")?.querySelector<HTMLElement>(".color-value");
				if (valueLabel) valueLabel.textContent = value.toUpperCase();
			}
		});
		input.addEventListener("change", () => {
			const property = input.dataset.property as BrowserAdjustmentProperty;
			if (PIXEL_PROPERTIES.has(property)) input.value = pixelControlValue(adjustmentInputValue(input, property));
		});
	});
	form.querySelectorAll<HTMLButtonElement>("[data-reset]").forEach((button) => button.addEventListener("click", () => {
		resetAdjustment(target, button.dataset.reset as BrowserAdjustmentProperty);
	}));
	form.querySelectorAll<HTMLButtonElement>("[data-lock]").forEach((button) => button.addEventListener("click", () => {
		const lock = button.dataset.lock as AdjustmentLockName;
		state.adjustmentLocks[lock] = !state.adjustmentLocks[lock];
		button.classList.toggle("link-button--active", state.adjustmentLocks[lock]);
		button.setAttribute("aria-pressed", String(state.adjustmentLocks[lock]));
		if (state.adjustmentLocks[lock]) synchronizeLockedValues(target, lock);
		else if (lock === "ratio") state.adjustmentLocks.ratioValue = 0;
	}));
	bindSpacingSections(form, panel, resize);
}

export function promoteAdjustmentPanel(
	form: HTMLFormElement,
	target: Element,
	resize: () => void,
	transition: { startRect?: AnnotationRectLike; instant?: boolean } = {},
): void {
	if (form.querySelector("[data-adjustment-panel]")) return;
	form.classList.replace("composer--comment", "composer--adjustment");
	form.insertAdjacentHTML("beforeend", adjustmentPanel(target));
	applyComposerMode(form, "adjustment");
	const panel = form.querySelector<HTMLElement>("[data-adjustment-panel]");
	if (!panel) return;
	bindAdjustmentPanel(form, target, resize);
	resize();
	void animateAdjustmentPanel(panel, form, "open", resize, transition);
}

export async function toggleAdjustmentMode(
	form: HTMLFormElement,
	draft: BrowserAnnotationDraft,
	target: Element | null,
	resize: () => void,
): Promise<void> {
	const adjustButton = form.querySelector<HTMLButtonElement>('[data-action="adjust"]');
	if (adjustButton) adjustButton.disabled = true;
	try {
		if (draft.kind === "adjustment") {
			const panel = form.querySelector<HTMLElement>("[data-adjustment-panel]");
			if (panel) await animateAdjustmentPanel(panel, form, "close");
			if (target) restoreAdjustments(target, draft.adjustments);
			draft.adjustments = [];
			draft.kind = "comment";
			state.adjustmentLocks = emptyAdjustmentLocks();
			demoteComposer(form);
			resize();
		} else {
			if (!target) return;
			draft.kind = "adjustment";
			promoteAdjustmentPanel(form, target, resize, { startRect: copyRect(form.getBoundingClientRect()) });
		}
		emitState();
	} finally {
		if (adjustButton) adjustButton.disabled = false;
	}
}

function adjustmentPanel(element: Element): string {
	const draft = state.session.draft;
	if (!draft) return "";
	const field = (property: BrowserAdjustmentProperty, options: { wide?: boolean } = {}) => {
		const definition = ADJUSTMENTS.find((item) => item.property === property);
		return definition ? adjustmentField(element, definition, draft.adjustments, options) : "";
	};
	const linkButton = (lock: AdjustmentLockName, label: string) => `<button type="button" class="link-button${state.adjustmentLocks[lock] ? " link-button--active" : ""}" data-lock="${lock}" aria-label="${label}" title="${label}" aria-pressed="${state.adjustmentLocks[lock]}">${icon("link")}</button>`;
	// Every row is the same three-cell grid: two field boxes and one trailing
	// action cell, so fields, values and link buttons share the same edges.
	const row = (fields: string[], options: { link?: string } = {}) =>
		`<div class="panel-row">${fields.join("")}${options.link ?? ""}</div>`;
	const display = getComputedStyle(element).display;
	const hasEditableText = Boolean(editableTextNode(element));
	// Sections are ordered by what people reach for first: the text itself, then
	// its type, then the box it sits in, then geometry, then space around it.
	const content = hasEditableText
		? `<div class="adjustment-group">${row([field("textContent", { wide: true })])}</div>`
		: "";
	const type = hasEditableText
		? `<div class="adjustment-group">${row([field("fontFamily", { wide: true })])}${row([field("fontSize"), field("fontWeight")])}${row([field("color", { wide: true })])}</div>`
		: "";
	const fill = `<div class="adjustment-group">${row([field("backgroundColor"), field("opacity")])}</div>`;
	const border = `<div class="adjustment-group">${row([field("borderRadius"), field("borderWidth")])}${row([field("borderColor", { wide: true })])}</div>`;
	const size = `<div class="adjustment-group">${row([field("width"), field("height")], { link: linkButton("ratio", "Lock width and height ratio") })}</div>`;
	const section = (
		title: string,
		fields: string,
		options: { open?: boolean } = {},
	) => `<details class="panel-section"${options.open ? " open" : ""}><summary>${title}</summary><div class="section-body">${fields}</div></details>`;
	const padding = section("Padding", [
		row([field("paddingTop"), field("paddingBottom")], { link: linkButton("paddingVertical", "Link top and bottom padding") }),
		row([field("paddingLeft"), field("paddingRight")], { link: linkButton("paddingHorizontal", "Link left and right padding") }),
	].join(""), { open: true });
	const margin = section("Margin", [
		row([field("marginTop"), field("marginBottom")], { link: linkButton("marginVertical", "Link top and bottom margins") }),
		row([field("marginLeft"), field("marginRight")], { link: linkButton("marginHorizontal", "Link left and right margins") }),
	].join(""));
	const layout = display === "flex" || display === "inline-flex"
		? section("Layout", [
			row([field("flexDirection", { wide: true })]),
			row([field("alignItems", { wide: true })]),
			row([field("justifyContent", { wide: true })]),
			row([field("columnGap"), field("rowGap")]),
		].join(""))
		: "";
	const caption = elementCaption(element);
	return `<div class="adjustment-panel" data-adjustment-panel><div class="adjustment-panel-inner"><div class="element-header"><span class="element-kind">${escapeHtml(caption.kind)}</span>${caption.text ? `<span class="element-text">${escapeHtml(caption.text)}</span>` : ""}</div>
		<div class="adjustment-scroll">
			${content}${type}${fill}${border}${size}${padding}${margin}${layout}
	</div></div></div>`;
}

function adjustmentPanelHeightCap(form: HTMLFormElement): number {
	const formMax = composerMaxHeight();
	// Everything the card spends on itself — the input row, the padding and the
	// hairline — so a capped panel can fill the card without its edge clipping.
	const panel = form.querySelector<HTMLElement>("[data-adjustment-panel]");
	const overhead = panel
		? Math.max(0, form.getBoundingClientRect().height - panel.getBoundingClientRect().height)
		: (form.querySelector(".composer-input-row")?.getBoundingClientRect().height ?? 36) + COMPOSER_PAD;
	return Math.max(ADJUSTMENT_MIN_HEIGHT - 20, formMax - overhead);
}

function measureAdjustmentPanelHeight(inner: HTMLElement, form: HTMLFormElement): number {
	// How tall the panel has to be for the inner to sit in it whole: its content,
	// plus the divider gap and the hairline the inner is offset by. Measuring the
	// content alone left that much of the first or last row outside the panel.
	// The header and the scroll area are measured separately so this still holds
	// when the inner is already size-constrained by a capped panel.
	const header = inner.querySelector<HTMLElement>(".element-header");
	const scroll = inner.querySelector<HTMLElement>(".adjustment-scroll");
	const content = header && scroll ? header.offsetHeight + scroll.scrollHeight : inner.scrollHeight;
	const innerStyle = getComputedStyle(inner);
	const inset = (Number.parseFloat(innerStyle.marginTop) || 0)
		+ (Number.parseFloat(innerStyle.marginBottom) || 0)
		+ Math.max(0, inner.offsetHeight - inner.clientHeight);
	return Math.min(Math.max(content + inset, 1), adjustmentPanelHeightCap(form));
}

function panelInlineHeight(panel: HTMLElement): number {
	const inline = panel.style.height;
	if (inline.endsWith("px")) {
		const parsed = Number.parseFloat(inline);
		if (Number.isFinite(parsed)) return parsed;
	}
	return panel.getBoundingClientRect().height;
}

function bindSpacingSections(form: HTMLFormElement, panel: HTMLElement, resize: () => void): void {
	form.querySelectorAll<HTMLDetailsElement>(".panel-section").forEach((details) => {
		const summary = details.querySelector("summary");
		const body = details.querySelector<HTMLElement>(".section-body");
		if (!summary || !body) return;
		summary.addEventListener("click", (event) => {
			event.preventDefault();
			void toggleSpacingSection(details, body, panel, form, resize);
		});
	});
}

/**
 * Expand or collapse a spacing group.
 *
 * The panel's height travels with the group in the same motion. Growing the
 * panel *after* the group has closed leaves the rows sliding down inside a card
 * that has not shrunk yet — an empty band at the far edge, then a snap — which
 * is the accordion version of the jerk the composer itself used to have.
 */
async function toggleSpacingSection(
	details: HTMLDetailsElement,
	body: HTMLElement,
	panel: HTMLElement,
	form: HTMLFormElement,
	resize: () => void,
): Promise<void> {
	const inner = panel.querySelector<HTMLElement>(".adjustment-panel-inner");
	if (!inner) return;
	spacingSectionAnimations.get(body)?.stop();
	spacingSectionAnimations.delete(body);
	const opening = !details.open;
	const startBodyHeight = body.getBoundingClientRect().height;
	const startPanelHeight = panelInlineHeight(panel);
	body.style.overflow = "hidden";
	// Measure the panel with the group already in its new size, then animate the
	// group to it. Both ends of the panel's travel are therefore known exactly and
	// the card lands on the measured height instead of being reconciled afterwards
	// (a reconcile is what made the card look like it changed size on its own).
	let endBodyHeight: number;
	let endPanelHeight: number;
	if (opening) {
		// Let the group take its natural height again: a previous collapse left it
		// pinned at 0 and the measurement below has to see the real content.
		body.style.height = "";
		body.style.overflow = "";
		details.open = true;
		endBodyHeight = body.getBoundingClientRect().height;
		endPanelHeight = measureAdjustmentPanelHeight(inner, form);
		body.style.overflow = "hidden";
		body.style.height = "0px";
	} else {
		endBodyHeight = 0;
		body.style.height = "0px";
		endPanelHeight = measureAdjustmentPanelHeight(inner, form);
		body.style.height = `${startBodyHeight}px`;
	}
	// Size the inner for the panel's *current* height first: a capped panel needs
	// its scroll range to exist while the group animates, otherwise the rows the
	// group is adding sit below the clip until the motion is over.
	applyAdjustmentPanelLayout(inner, form, startPanelHeight);
	const progressOf = (bodyHeight: number): number => {
		const span = endBodyHeight - startBodyHeight;
		return Math.abs(span) < 0.5 ? 1 : Math.min(1, Math.max(0, (bodyHeight - startBodyHeight) / span));
	};
	const panelHeightFor = (bodyHeight: number): number =>
		startPanelHeight + (endPanelHeight - startPanelHeight) * progressOf(bodyHeight);
	if (prefersReducedMotion()) {
		body.style.height = opening ? "auto" : "0px";
		body.style.overflow = opening ? "" : "hidden";
		if (!opening) details.open = false;
		panel.style.height = `${endPanelHeight}px`;
		applyAdjustmentPanelLayout(inner, form, endPanelHeight);
		resize();
		return;
	}
	const controls = animate(startBodyHeight, endBodyHeight, {
		duration: SPACING_SECTION_MS,
		ease: COMPOSER_TRANSITION_EASE,
		type: "tween",
		onUpdate: (bodyHeight: number) => {
			body.style.height = `${bodyHeight}px`;
			panel.style.height = `${panelHeightFor(bodyHeight)}px`;
			// A capped panel cannot grow with the group, so keep the rows nearest
			// the input row in view instead of pushing them out of the panel.
			const scroll = form.querySelector<HTMLElement>(".adjustment-scroll");
			if (scroll && form.classList.contains("composer--above")
				&& panelHeightFor(bodyHeight) >= adjustmentPanelHeightCap(form) - 1) {
				scroll.scrollTop = scroll.scrollHeight;
			}
			resize();
		},
	});
	spacingSectionAnimations.set(body, controls);
	await controls;
	spacingSectionAnimations.delete(body);
	body.style.height = opening ? "auto" : "0px";
	body.style.overflow = opening ? "" : "hidden";
	if (!opening) details.open = false;
	panel.style.height = `${endPanelHeight}px`;
	applyAdjustmentPanelLayout(inner, form, endPanelHeight);
	resize();
}

/**
 * The panel scrolls without a scrollbar, so the edge the content runs past gets
 * a fade. Which edge depends on which way the card grows: a card that opens
 * downwards overflows below, one that opens upwards overflows above it.
 */
function syncPanelScrollCue(panel: HTMLElement): void {
	const scroll = panel.querySelector<HTMLElement>(".adjustment-scroll");
	if (!scroll) return;
	const overflowing = scroll.scrollHeight - scroll.clientHeight > 1;
	const above = Boolean(panel.closest(".composer")?.classList.contains("composer--above"));
	const cue = !overflowing
		? ""
		: above
			? scroll.scrollTop > 1 ? "top" : ""
			: scroll.scrollTop < scroll.scrollHeight - scroll.clientHeight - 1 ? "bottom" : "";
	if (cue) {
		if (panel.dataset.cue !== cue) panel.dataset.cue = cue;
		return;
	}
	if (panel.dataset.cue) delete panel.dataset.cue;
}

function applyAdjustmentPanelLayout(inner: HTMLElement, form: HTMLFormElement, panelHeight: number): void {
	const capped = panelHeight >= adjustmentPanelHeightCap(form) - 1;
	// A plain 100% ignores the divider gap the inner is offset by, which pushes its
	// last row past the panel's edge — the scroll end then clips it instead of
	// showing it with the panel's own padding.
	inner.style.height = capped ? "calc(100% - var(--panel-chrome))" : "";
	const panel = inner.parentElement;
	if (panel) syncPanelScrollCue(panel);
	if (!capped) return;
	// Opened upwards, the rows nearest the input row are the ones the grow-in
	// animation leaves on screen, so a scrollable panel keeps that view rather
	// than jumping to the top of the list the moment it fills.
	const scroll = form.querySelector<HTMLElement>(".adjustment-scroll");
	if (scroll && form.classList.contains("composer--above")) scroll.scrollTop = scroll.scrollHeight;
}

async function animateAdjustmentPanel(
	panel: HTMLElement,
	form: HTMLFormElement,
	direction: "open" | "close",
	onComplete?: () => void,
	transition: { startRect?: AnnotationRectLike; instant?: boolean } = {},
): Promise<void> {
	state.adjustmentPanelAnimation?.stop();
	state.adjustmentPanelAnimation = null;
	const inner = panel.querySelector<HTMLElement>(".adjustment-panel-inner");
	if (!inner) return;
	const open = direction === "open";
	const targetPanelHeight = measureAdjustmentPanelHeight(inner, form);
	const startPanelHeight = open ? 0 : panelInlineHeight(panel);
	const endPanelHeight = open ? targetPanelHeight : 0;
	const formRect = form.getBoundingClientRect();
	// Where the card sat before the panel was inserted, so opening continues from
	// the row the user is already looking at instead of re-deriving it.
	const startRect = transition.startRect ?? formRect;
	const chromeHeight = Math.max(0, formRect.height - panel.getBoundingClientRect().height);
	const width = formRect.width > 0 ? formRect.width : composerWidth(true);
	const endPlacement = state.composerAnchorRect
		? composerPlacement(state.composerAnchorRect, width, chromeHeight + endPanelHeight)
		: null;
	// Collapsing stays on the side the card is already on; opening picks the side
	// it will end on. Either way the decision is frozen for the whole transition.
	const above = endPlacement ? (open ? endPlacement.above : form.classList.contains("composer--above")) : false;
	const startEdge = above ? startRect.bottom : startRect.top;
	const endEdge = endPlacement ? (above ? endPlacement.bottom : endPlacement.top) : startEdge;
	const startTop = above ? startEdge - (chromeHeight + startPanelHeight) : startEdge;
	const endTop = above ? endEdge - (chromeHeight + endPanelHeight) : endEdge;
	const applyTop = (panelHeight: number): void => {
		const span = endPanelHeight - startPanelHeight;
		const progress = Math.abs(span) < 0.5 ? 1 : Math.min(1, Math.max(0, (panelHeight - startPanelHeight) / span));
		form.style.top = `${startTop + (endTop - startTop) * progress - hostOrigin().top}px`;
	};
	const settle = (): void => {
		panel.style.height = `${endPanelHeight}px`;
		form.style.top = `${endTop - hostOrigin().top}px`;
		if (open) applyAdjustmentPanelLayout(inner, form, endPanelHeight);
		onComplete?.();
	};
	panel.style.overflow = "hidden";
	form.classList.toggle("composer--above", above);
	// The card only ever moves when it has to change sides: the row stays put and
	// the far edge sweeps open, so nothing shifts under the element mid-flight.
	if (transition.instant || prefersReducedMotion() || Math.abs(endPanelHeight - startPanelHeight) < 1) {
		state.composerPanelAnimating = false;
		settle();
		return;
	}
	if (open) panel.style.height = "0px";
	applyTop(startPanelHeight);
	state.composerPanelAnimating = true;
	// The panel's height and the card's top come from the same frame value, so the
	// anchored edge cannot shear: driving the top from the element's own height
	// (which motion writes after it reports the frame) lagged it by a frame.
	const controls = animate(startPanelHeight, endPanelHeight, {
		duration: open ? COMPOSER_OPEN_MS : COMPOSER_CLOSE_MS,
		ease: COMPOSER_TRANSITION_EASE,
		type: "tween",
		onUpdate: (panelHeight: number) => {
			panel.style.height = `${panelHeight}px`;
			applyTop(panelHeight);
			onComplete?.();
		},
	});
	state.adjustmentPanelAnimation = controls;
	try {
		await controls;
	} finally {
		state.composerPanelAnimating = false;
		state.adjustmentPanelAnimation = null;
	}
	settle();
}

/**
 * One field: a filled box holding a compact label, the control and — trailing —
 * its unit or colour swatch. The box, not the input, carries the surface, so all
 * three line up on the same grid.
 *
 * A modified field offers its reset in the label's slot: the label fades out and
 * the reset fades in, in place, so nothing else in the row moves.
 */
function adjustmentField(
	element: Element,
	definition: AdjustmentDefinition,
	adjustments: BrowserStyleAdjustment[],
	options: { wide?: boolean } = {},
): string {
	const property = definition.property;
	const adjustment = adjustments.find((item) => item.property === property);
	const value = adjustment?.value ?? baselineValue(element, property);
	const escapedName = escapeAttribute(definition.label);
	let control: string;
	if (property === "textContent") {
		control = `<textarea class="property-textarea" data-property="textContent" rows="2" spellcheck="true" aria-label="${escapedName}">${escapeHtml(value)}</textarea>`;
	} else if (COLOR_PROPERTIES.has(property)) {
		const color = colorInputValue(value);
		control = `<span class="color-value">${color.toUpperCase()}</span><input class="color-picker" type="color" data-property="${property}" value="${color}" aria-label="${escapedName}">`;
	} else if (definition.options) {
		const choices = Array.from(new Set([value, ...definition.options])).filter(Boolean);
		control = `<select data-property="${property}" aria-label="${escapedName}">${choices.map((option) => `<option value="${escapeAttribute(option)}" ${option === value ? "selected" : ""}>${escapeHtml(option)}</option>`).join("")}</select>`;
	} else if (PIXEL_PROPERTIES.has(property)) {
		// The unit lives in the field's label context rather than in the box: a
		// trailing "px" costs the value column ~20px, which long measurements need.
		control = `<input data-property="${property}" data-unit="px" placeholder="px" value="${escapeAttribute(pixelControlValue(value))}" inputmode="decimal" spellcheck="false" aria-label="${escapedName}">`;
	} else {
		control = `<input data-property="${property}" value="${escapeAttribute(value)}" spellcheck="false" aria-label="${escapedName}">`;
	}
	const classes = [
		"field",
		COLOR_PROPERTIES.has(property) ? "field--color" : "",
		property === "textContent" ? "field--content" : "",
		options.wide ? "field--wide" : "",
	].filter(Boolean).join(" ");
	// Only a changed property can be reset, so the rest stay out of the tab order.
	const reset = `<button type="button" class="field-reset${adjustment ? " field-reset--on" : ""}" data-reset="${property}" title="Reset ${escapedName}" aria-label="Reset ${escapedName}"${adjustment ? "" : " tabindex=\"-1\" aria-hidden=\"true\""}>${icon("reset")}</button>`;
	return `<div class="${classes}" data-field="${property}">
		<span class="field-leading"><span class="field-label" title="${escapedName}">${escapeHtml(definition.short)}</span>${reset}</span>
		${control}
	</div>`;
}

function adjustmentInputValue(input: HTMLInputElement | HTMLSelectElement | HTMLTextAreaElement, property: BrowserAdjustmentProperty): string {
	const value = input.value.trim();
	if (!PIXEL_PROPERTIES.has(property) || !value) return value;
	return /^-?(?:\d+\.?\d*|\.\d+)$/.test(value) ? `${String(Number(value))}px` : value;
}

export function pixelControlValue(value: string): string {
	const match = value.trim().match(/^(-?(?:\d+\.?\d*|\.\d+))px$/i);
	return match?.[1] ?? value;
}

export function colorInputValue(value: string): string {
	const normalized = value.trim().toLowerCase();
	if (/^#[\da-f]{6}$/.test(normalized)) return normalized;
	if (/^#[\da-f]{3}$/.test(normalized))
		return `#${normalized.slice(1).split("").map((part) => `${part}${part}`).join("")}`;
	const rgb = normalized.match(/^rgba?\(\s*([\d.]+)(?:\s*,\s*|\s+)([\d.]+)(?:\s*,\s*|\s+)([\d.]+)/);
	if (!rgb) return "#000000";
	return `#${rgb.slice(1, 4).map((part) => Math.max(0, Math.min(255, Math.round(Number(part)))).toString(16).padStart(2, "0")).join("")}`;
}
