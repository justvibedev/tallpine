import { postMock, hookState } from "./BrowserPanel.test.setup";
import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, vi } from "vitest";
import { useUiStore } from "../stores/ui-store";
import type { BrowserAnnotationCancelPayload, BrowserAnnotationSubmitPayload } from "../../shared/browser-annotations";
import type { BrowserDownloadsState } from "../../shared/browser-downloads";

export const annotationSubmitListeners = new Set<(payload: BrowserAnnotationSubmitPayload) => void>();
export const annotationCancelListeners = new Set<(payload: BrowserAnnotationCancelPayload) => void>();
let focusLocationListener: ((viewId: string) => void) | undefined;
let reopenClosedTabListener: ((viewId: string) => void) | undefined;
const pageFocusListeners = new Set<(viewId: string) => void>();
const downloadListeners = new Set<(state: BrowserDownloadsState) => void>();

export async function openBrowserControls() {
	await userEvent.click(screen.getByRole("button", { name: "Browser controls" }));
}

beforeEach(() => {
	useUiStore.setState({ globalToast: null, settingsModal: null });
	hookState.navigate.mockReset();
	hookState.goBack.mockReset();
	hookState.goForward.mockReset();
	hookState.reload.mockReset();
	hookState.stop.mockReset();
	hookState.findInPage.mockReset();
	hookState.stopFindInPage.mockReset();
	hookState.findOpenRequest = 0;
	hookState.findState = {
		viewId: "42:sess-1", tabId: "t1", query: "", activeMatchOrdinal: 0, matches: 0, finalUpdate: true,
	};
	hookState.selectTab.mockReset();
	hookState.closeTab.mockReset();
	hookState.openTab.mockReset();
	hookState.reopenClosedTab.mockReset();
	hookState.closedTabs = [];
	hookState.openDevTools.mockReset();
	hookState.closeDevTools.mockReset();
	hookState.reconnectRuntime.mockReset();
	hookState.reconnectRuntime.mockResolvedValue(undefined);
	hookState.devtoolsState = { viewId: "42:sess-1", open: false, activeTabId: "t1" };
	hookState.navState = {
		viewId: "42:sess-1",
		url: "",
		title: "",
		canGoBack: false,
		canGoForward: false,
		isLoading: false,
	};
	hookState.setAnnotationMode.mockReset();
	hookState.setAnnotationMode.mockResolvedValue(undefined);
	hookState.annotationAction.mockReset();
	hookState.annotationAction.mockResolvedValue(undefined);
	hookState.annotationMode = false;
	hookState.annotationState = { count: 0, screenshotCount: 0, hasDraft: false };
	hookState.runtimeState = { connected: true, connecting: false, rejected: false };
	postMock.mockReset();
	postMock.mockResolvedValue({ data: {} });
	annotationSubmitListeners.clear();
	annotationCancelListeners.clear();
	pageFocusListeners.clear();
	downloadListeners.clear();
	window.tallpine!.browser.onPageFocus = vi.fn((listener: (viewId: string) => void) => {
		pageFocusListeners.add(listener);
		return () => pageFocusListeners.delete(listener);
	});
	window.tallpine!.browser.onAnnotationSubmit = vi.fn((listener: (payload: BrowserAnnotationSubmitPayload) => void) => {
		annotationSubmitListeners.add(listener);
		return () => {
			annotationSubmitListeners.delete(listener);
		};
	});
	window.tallpine!.browser.onAnnotationCancel = vi.fn((listener: (payload: BrowserAnnotationCancelPayload) => void) => {
		annotationCancelListeners.add(listener);
		return () => {
			annotationCancelListeners.delete(listener);
		};
	});
	window.tallpine!.browser.reconnectRuntime = hookState.reconnectRuntime;
	window.tallpine!.browser.historySuggestions = vi.fn(async () => []);
	window.tallpine!.browser.historyFavicon = vi.fn(async () => undefined);
	window.tallpine!.browser.captureScreenshot = vi.fn(async () => undefined);
	window.tallpine!.browser.downloads.list = vi.fn(async () => ({ downloads: [] }));
	window.tallpine!.browser.downloads.onChanged = vi.fn((listener) => {
		downloadListeners.add(listener);
		return () => downloadListeners.delete(listener);
	});
	window.tallpine!.browser.selectProfile = vi.fn(async () => undefined);
	window.tallpine!.browserProfiles.list = vi.fn(async () => ({ profiles: [], defaultProfileId: null }));
	window.tallpine!.browser.notifyPanelUsed = vi.fn();
	window.tallpine!.browser.notifyPanelBlur = vi.fn();
	window.tallpine!.browser.onFocusLocation = vi.fn((listener: (viewId: string) => void) => {
		focusLocationListener = listener;
		return () => {
			if (focusLocationListener === listener) focusLocationListener = undefined;
		};
	});
	window.tallpine!.browser.onReopenClosedTab = vi.fn((listener: (viewId: string) => void) => {
		reopenClosedTabListener = listener;
		return () => {
			if (reopenClosedTabListener === listener) reopenClosedTabListener = undefined;
		};
	});
	hookState.previewUrl = undefined;
	hookState.profileState = { viewId: "42:sess-1", profileId: null, temporary: true };
	hookState.tabs = [{ id: "t1", url: "", title: "", active: true }];
	hookState.activeTabId = "t1";
	hookState.tabNotice = "";
	hookState.navState = {
		viewId: "42:sess-1",
		url: "",
		title: "",
		canGoBack: false,
		canGoForward: false,
		isLoading: false,
	};
});
