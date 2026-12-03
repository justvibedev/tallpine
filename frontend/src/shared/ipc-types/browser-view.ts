/**
 * Browser view state the main process (browser-view-host) sends to the
 * renderer over IPC. Shared so the renderer never imports from src/main.
 */
import type { BrowserSitePermissionEntry, BrowserSitePermissionPrompt } from "../browser-site-permissions";

/** A rectangle in window coordinates (the fields of Electron's Rectangle). */
export type BrowserRect = { x: number; y: number; width: number; height: number };

export type BrowserNavState = {
  viewId: string;
  url: string;
  title: string;
  canGoBack: boolean;
  canGoForward: boolean;
  isLoading: boolean;
  error?: string;
  // The page awaits a passkey (navigator.credentials) that Electron gives no UI
  // for (shared/browser-passkey-watch.ts).
  passkeyPending?: boolean;
  // Where the system browser can open this page while passkeyPending is set
  // (shared/browser-passkey-url.ts).
  passkeyExternalUrl?: string;
  // The oldest site permission prompt the page is waiting on (site-permissions.ts).
  sitePermissionPrompt?: BrowserSitePermissionPrompt;
  // What the person decided for this page's origin, for the Site settings menu.
  sitePermissions?: BrowserSitePermissionEntry[];
};

export type BrowserTabState = {
  id: string;
  url: string;
  title: string;
  active: boolean;
  favicon?: string;
  // Set when the tab shows the agent's own browser: the agent browser tab it
  // shows ("" until its viewer first reports).
  remote?: { tabId: string };
};

export type BrowserTabsState = {
  viewId: string;
  activeTabId: string;
  tabs: BrowserTabState[];
  change?: {
    kind: "opened" | "popup" | "selected" | "closed";
    tabId: string;
    tab?: BrowserTabState;
  };
};

export type BrowserFindState = {
  viewId: string;
  tabId: string;
  query: string;
  activeMatchOrdinal: number;
  matches: number;
  finalUpdate: boolean;
};

export type BrowserDevToolsState = {
  viewId: string;
  open: boolean;
  activeTabId: string;
  placement?: BrowserDevToolsPlacement;
};

export type BrowserDevToolsPlacement = "right" | "bottom" | "left" | "undocked";

export type BrowserAgentActivityState = {
  viewId: string;
  active: boolean;
  action: string;
  phase?: "started" | "finished";
  commandId?: string;
};

export type BrowserRuntimeState = {
	/** The daemon answered this app's hello with hello-ok. */
	connected: boolean;
	/** A handshake that should settle soon is in flight: the link just started, or an
	 *  accepted link dropped and is redialing. Not yet a disconnect worth showing. */
	connecting: boolean;
	/** The daemon refused this app's hello. Reconnecting with the same token can't help. */
	rejected: boolean;
	/** The daemon's reason for the refusal (a BROWSER_RUNTIME_* code), when it gave one. */
	rejectionCode?: string;
};
