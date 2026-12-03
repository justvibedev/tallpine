// A bare Electron window for running renderer e2e specs in the Chromium that Tallpine
// actually ships (TALLPINE_E2E_ELECTRON=1), which can differ from Playwright's own.
// The throwaway profile goes to a temp directory, never the OS app-data folder.
const { app, BrowserWindow } = require("electron");
const fs = require("node:fs");
const os = require("node:os");
const path = require("node:path");

// Background only, like the app under TALLPINE_TEST_BACKGROUND=1 (B896): no Dock icon,
// no activation, the window shown inactive so the run never takes the owner's focus.
const background = process.env.TALLPINE_TEST_BACKGROUND === "1";

app.setPath("userData", fs.mkdtempSync(path.join(os.tmpdir(), "tallpine-e2e-electron-")));
if (background) {
	app.setActivationPolicy?.("accessory");
	app.dock?.hide();
}
app.whenReady().then(() => {
	const window = new BrowserWindow({ width: 1280, height: 720, show: !background });
	if (background) window.showInactive();
	window.loadURL("about:blank");
});
