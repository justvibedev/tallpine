import { type BrowserAdjustmentProperty, type BrowserStyleAdjustment } from "../shared/browser-annotations";
import { COLOR_PROPERTIES, PIXEL_PROPERTIES, TEXT_STYLE_PROPERTIES } from "./adjustment-definitions";
import { editableTextNode, kebabCase, resolveTarget } from "./dom-capture";
import { type AdjustmentLockName, state } from "./state";
import { emitState } from "./ipc-bridge";
import { renderMarkers } from "./overlay";
import { colorInputValue, pixelControlValue } from "./adjustment-panel";

function adjustmentStyleTarget(element: Element, property: BrowserAdjustmentProperty): Element {
	if (!TEXT_STYLE_PROPERTIES.has(property)) return element;
	return editableTextNode(element)?.parentElement ?? element;
}

export function updateAdjustment(element: Element, property: BrowserAdjustmentProperty, value: string, link = true): void {
	const draft = state.session.draft;
	if (!draft) return;
	if (property !== "textContent" && value && globalThis.CSS?.supports && !globalThis.CSS.supports(kebabCase(property), value)) return;
	const previousValue = baselineValue(element, property);
	const index = draft.adjustments.findIndex((item) => item.property === property);
	if ((property !== "textContent" && !value) || value === previousValue) {
		if (index >= 0) draft.adjustments.splice(index, 1);
		setElementValue(element, property, previousValue);
	} else if (index >= 0) draft.adjustments[index] = { property, previousValue, value };
	else draft.adjustments.push({ property, previousValue, value });
	if ((property === "textContent" || value) && value !== previousValue) setElementValue(element, property, value);
	if (link) applyLocks(element, property, value);
	emitState();
	renderMarkers();
}

export function resetAdjustment(element: Element, property: BrowserAdjustmentProperty): void {
	const draft = state.session.draft;
	if (!draft) return;
	const existing = draft.adjustments.find((item) => item.property === property);
	if (existing) setElementValue(element, property, existing.previousValue);
	draft.adjustments = draft.adjustments.filter((item) => item.property !== property);
	// Reflect the revert in the field itself. Rebuilding the composer would also
	// throw away the panel's scroll position and which sections were open.
	const control = state.shadow?.querySelector<HTMLInputElement | HTMLSelectElement | HTMLTextAreaElement>(`[data-property="${property}"]`);
	if (control) setControlValue(control, property, baselineValue(element, property));
	syncAdjustmentFieldState(property);
	emitState();
	renderMarkers();
}

/** Write a raw CSS value back into its control, in that field's own notation. */
function setControlValue(
	control: HTMLInputElement | HTMLSelectElement | HTMLTextAreaElement,
	property: BrowserAdjustmentProperty,
	value: string,
): void {
	if (property === "textContent") {
		control.value = value;
		return;
	}
	if (COLOR_PROPERTIES.has(property)) {
		const color = colorInputValue(value);
		control.value = color;
		const valueLabel = control.closest(".field")?.querySelector<HTMLElement>(".color-value");
		if (valueLabel) valueLabel.textContent = color.toUpperCase();
		return;
	}
	control.value = PIXEL_PROPERTIES.has(property) ? pixelControlValue(value) : value;
}

/** A field offers its reset only while the draft carries an adjustment for it. */
export function syncAdjustmentFieldState(property: BrowserAdjustmentProperty): void {
	const reset = state.shadow?.querySelector<HTMLButtonElement>(`[data-field="${property}"] .field-reset`);
	if (!reset) return;
	const changed = Boolean(state.session.draft?.adjustments.some((item) => item.property === property));
	reset.classList.toggle("field-reset--on", changed);
	if (changed) {
		reset.removeAttribute("tabindex");
		reset.removeAttribute("aria-hidden");
		return;
	}
	reset.setAttribute("tabindex", "-1");
	reset.setAttribute("aria-hidden", "true");
}

function applyLocks(element: Element, property: BrowserAdjustmentProperty, value: string): void {
	if (!value) return;
	if (state.adjustmentLocks.marginHorizontal) {
		if (property === "marginLeft") updateLinkedAdjustment(element, "marginRight", value);
		if (property === "marginRight") updateLinkedAdjustment(element, "marginLeft", value);
	}
	if (state.adjustmentLocks.paddingHorizontal) {
		if (property === "paddingLeft") updateLinkedAdjustment(element, "paddingRight", value);
		if (property === "paddingRight") updateLinkedAdjustment(element, "paddingLeft", value);
	}
	if (state.adjustmentLocks.marginVertical) {
		if (property === "marginTop") updateLinkedAdjustment(element, "marginBottom", value);
		if (property === "marginBottom") updateLinkedAdjustment(element, "marginTop", value);
	}
	if (state.adjustmentLocks.paddingVertical) {
		if (property === "paddingTop") updateLinkedAdjustment(element, "paddingBottom", value);
		if (property === "paddingBottom") updateLinkedAdjustment(element, "paddingTop", value);
	}
	if (state.adjustmentLocks.ratio && state.adjustmentLocks.ratioValue > 0 && (property === "width" || property === "height")) {
		const dimension = parseCssDimension(value);
		if (!dimension) return;
		const linkedProperty = property === "width" ? "height" : "width";
		const linkedAmount = property === "width"
			? dimension.amount / state.adjustmentLocks.ratioValue
			: dimension.amount * state.adjustmentLocks.ratioValue;
		updateLinkedAdjustment(element, linkedProperty, `${formatCssNumber(linkedAmount)}${dimension.unit}`);
	}
}

export function synchronizeLockedValues(element: Element, lock: AdjustmentLockName): void {
	if (lock === "ratio") {
		const rect = element.getBoundingClientRect();
		state.adjustmentLocks.ratioValue = rect.width && rect.height ? rect.width / rect.height : 0;
	} else if (lock === "marginHorizontal") {
		const style = getComputedStyle(element);
		updateLinkedAdjustment(element, "marginRight", style.marginLeft);
	} else if (lock === "paddingHorizontal") {
		const style = getComputedStyle(element);
		updateLinkedAdjustment(element, "paddingRight", style.paddingLeft);
	} else if (lock === "marginVertical") {
		const style = getComputedStyle(element);
		updateLinkedAdjustment(element, "marginBottom", style.marginTop);
	} else if (lock === "paddingVertical") {
		const style = getComputedStyle(element);
		updateLinkedAdjustment(element, "paddingBottom", style.paddingTop);
	}
}

function updateLinkedAdjustment(element: Element, property: BrowserAdjustmentProperty, value: string): void {
	updateAdjustment(element, property, value, false);
	const control = state.shadow?.querySelector<HTMLInputElement | HTMLSelectElement | HTMLTextAreaElement>(`[data-property="${property}"]`);
	if (control) setControlValue(control, property, value);
	syncAdjustmentFieldState(property);
}

function parseCssDimension(value: string): { amount: number; unit: string } | null {
	const match = value.trim().match(/^(-?(?:\d+\.?\d*|\.\d+))\s*(px|rem|em|%|vw|vh|vmin|vmax|ch|ex|cm|mm|in|pt|pc)?$/i);
	if (!match) return null;
	const amount = Number(match[1]);
	return Number.isFinite(amount) ? { amount, unit: match[2] ?? "px" } : null;
}

function formatCssNumber(value: number): string {
	return String(Math.round(value * 100) / 100);
}

export function baselineValue(element: Element, property: BrowserAdjustmentProperty): string {
	let values = state.adjustmentBaseline.get(element);
	if (!values) { values = new Map(); state.adjustmentBaseline.set(element, values); }
	const known = values.get(property);
	if (known !== undefined) return known;
	const styleTarget = adjustmentStyleTarget(element, property);
	const rawValue = property === "textContent"
		? editableTextNode(element)?.nodeValue ?? ""
		: (getComputedStyle(styleTarget) as unknown as Record<string, string>)[property] ?? "";
	let value = rawValue;
	if (property === "alignItems" || property === "justifyContent") value = rawValue.replace(/^flex-/, "");
	if (property === "alignItems" && value === "normal") value = "stretch";
	if (property === "justifyContent" && value === "normal") value = "start";
	values.set(property, value);
	return value;
}

function setElementValue(element: Element, property: BrowserAdjustmentProperty, value: string): void {
	if (property === "textContent") {
		const textNode = editableTextNode(element);
		if (textNode) textNode.nodeValue = value;
		return;
	}
	const styleTarget = adjustmentStyleTarget(element, property) as HTMLElement;
	styleTarget.style.setProperty(kebabCase(property), value, "important");
}

export function applyAllAdjustments(): void {
	if (state.showingOriginal) return;
	for (const annotation of state.session.annotations) {
		const element = resolveTarget(annotation.target);
		if (!element) continue;
		for (const adjustment of annotation.adjustments) {
			baselineValue(element, adjustment.property);
			setElementValue(element, adjustment.property, adjustment.value);
		}
	}
}

export function restoreAdjustments(element: Element, adjustments: BrowserStyleAdjustment[]): void {
	for (const adjustment of adjustments) setElementValue(element, adjustment.property, adjustment.previousValue);
}

export function setOriginalPreview(next: boolean): void {
	if (state.showingOriginal === next) return;
	state.showingOriginal = next;
	if (next) {
		for (const annotation of state.session.annotations) {
			const element = resolveTarget(annotation.target);
			if (element) restoreAdjustments(element, annotation.adjustments);
		}
		if (state.selectedElement && state.session.draft) restoreAdjustments(state.selectedElement, state.session.draft.adjustments);
		state.host?.setAttribute("data-original", "true");
		return;
	}
	state.host?.removeAttribute("data-original");
	applyAllAdjustments();
	if (state.selectedElement && state.session.draft)
		for (const adjustment of state.session.draft.adjustments)
			setElementValue(state.selectedElement, adjustment.property, adjustment.value);
}
