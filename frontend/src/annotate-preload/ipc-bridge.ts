import { ipcRenderer } from "electron";
import { createBrowserAnnotationSession, type BrowserAnnotationCancelReason, type BrowserAnnotationPageMode } from "../shared/browser-annotations";
import { SUPPORTED_ADJUSTMENT_PROPERTIES } from "./adjustment-definitions";
import { emptyAdjustmentLocks, state } from "./state";
import { clearOpenDraft, saveDraft, showScreenshotNotice, syncComposerAddButton } from "./composer";
import { installListeners, removeListeners, resolveTarget, samePage, waitForPaint } from "./dom-capture";
import { applyAllAdjustments, restoreAdjustments, setOriginalPreview } from "./adjustments";
import { cleanupOverlay, copyRect, ensureOverlay, renderAll } from "./overlay";

/** Registers the main-process channels that drive the overlay. Called once by the entry. */
export function installIpcBridge(): void {
	ipcRenderer.on("browser:annotation:setMode", (_event, input: BrowserAnnotationPageMode) => {
		if (input?.theme) state.theme = input.theme;
		const nextEnabled = Boolean(input?.enabled);
		// Clear any in-progress composer before applying the stored session when
		// leaving mode, so a stale draft from main cannot reopen the input.
		if (!nextEnabled) clearOpenDraft();
		if (input?.session && samePage(input.session.page.url, window.location.href)) state.session = input.session;
		else if (!samePage(state.session.page.url, window.location.href)) state.session = createBrowserAnnotationSession(window.location.href, document.title || undefined);
		if (!nextEnabled && state.session.draft) {
			delete state.session.draft;
			emitState();
		}
		sanitizeSessionAdjustments();
		applyAllAdjustments();
		setEnabled(nextEnabled, "disabled");
	});

	ipcRenderer.on("browser:annotation:action", (_event, action: string) => {
		if (!state.enabled) return;
		if (action === "capture") void captureScreenshot();
		else if (action === "preview-original") setOriginalPreview(true);
		else if (action === "restore-preview") setOriginalPreview(false);
		else if (action === "discard-all") discardAll();
		else if (action === "submit") void submitBatch();
	});
}

function sanitizeSessionAdjustments(): void {
	for (const annotation of state.session.annotations)
		annotation.adjustments = annotation.adjustments.filter((item) => SUPPORTED_ADJUSTMENT_PROPERTIES.has(item.property));
	if (state.session.draft)
		state.session.draft.adjustments = state.session.draft.adjustments.filter((item) => SUPPORTED_ADJUSTMENT_PROPERTIES.has(item.property));
}

export function setEnabled(next: boolean, reason: BrowserAnnotationCancelReason): void {
	if (state.enabled === next) {
		if (next) renderAll();
		return;
	}
	// Leaving mode drops any open composer/selection. Saved batch annotations
	// stay on the session. Main also strips draft on disable so re-entry does
	// not restore a selection; reload-while-enabled can still rehydrate draft.
	if (!next) clearOpenDraft();
	state.enabled = next;
	state.hoveredElement = null;
	state.selectedElement = null;
	state.composerAnchorRect = null;
	if (next) {
		if (state.session.draft) {
			state.selectedElement = resolveTarget(state.session.draft.target);
			state.composerAnchorRect = state.selectedElement ? copyRect(state.selectedElement.getBoundingClientRect()) : null;
		}
		ensureOverlay();
		installListeners();
		renderAll();
	} else {
		removeListeners();
		cleanupOverlay();
		if (reason !== "disabled") ipcRenderer.send("browser:annotation:cancel", { reason });
	}
}

export async function submitBatch(): Promise<void> {
	if (!saveDraft() || state.session.annotations.length === 0) return;
	const root = ensureOverlay();
	root.querySelectorAll<HTMLElement>(".chrome").forEach((item) => { item.hidden = true; });
	await waitForPaint();
	await ipcRenderer.invoke("browser:annotation:submit", { session: state.session });
	setEnabled(false, "disabled");
}

async function captureScreenshot(): Promise<void> {
	const root = ensureOverlay();
	root.querySelectorAll<HTMLElement>(".chrome").forEach((item) => { item.hidden = true; });
	await waitForPaint();
	const copied = Boolean(await ipcRenderer.invoke("browser:annotation:capture"));
	renderAll();
	if (copied) showScreenshotNotice();
}

function discardAll(): void {
	for (const annotation of state.session.annotations) {
		const element = resolveTarget(annotation.target);
		if (element) restoreAdjustments(element, annotation.adjustments);
	}
	if (state.selectedElement && state.session.draft) restoreAdjustments(state.selectedElement, state.session.draft.adjustments);
	state.session = createBrowserAnnotationSession(window.location.href, document.title || undefined);
	state.selectedElement = null;
	state.hoveredElement = null;
	state.adjustmentBaseline = new WeakMap();
	state.editableTextTargets = new WeakMap();
	state.adjustmentLocks = emptyAdjustmentLocks();
	state.composerAnchorRect = null;
	ipcRenderer.send("browser:annotation:discard");
	emitState();
	renderAll();
}

export function emitState(): void {
	// Every draft mutation funnels through here, so the trailing add control
	// never drifts from what Enter would do with the same draft.
	syncComposerAddButton();
	ipcRenderer.send("browser:annotation:state", state.session);
}
