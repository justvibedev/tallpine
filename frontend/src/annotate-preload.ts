// Browser tab preload: the annotation overlay. This entry only wires the parts
// in annotate-preload/ together: ipc-bridge (main-process channels), dom-capture
// (page events and element lookup), composer and overlay (the shadow-DOM UI),
// adjustments and adjustment-panel (live style edits). Forge bundles it into one
// sandboxed annotate-preload.cjs, so the parts are plain modules, not chunks.
import "./browser-page-preload";
import { installIpcBridge } from "./annotate-preload/ipc-bridge";
import { cleanupOverlay } from "./annotate-preload/overlay";

installIpcBridge();
window.addEventListener("beforeunload", cleanupOverlay);
