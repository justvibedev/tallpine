/**
 * Test-only background mode (B896). With TALLPINE_TEST_BACKGROUND=1 the app never
 * takes focus or shows a Dock icon, and every quit is unattended: e2e and perf
 * launches run beside the owner's work without popping to the front or opening
 * the "agents still running" dialog when the run ends.
 *
 * Windows stay visible (shown inactive) so screenshots and paint timings still work.
 */
import { brandEnv } from "../shared/brand";

export const TEST_BACKGROUND_ENV = brandEnv("TEST_BACKGROUND");

/** True when the launcher asked for a background-only test run. */
export function testBackgroundEnabled(env: Record<string, string | undefined>): boolean {
	const value = env[TEST_BACKGROUND_ENV]?.trim().toLowerCase();
	return value === "1" || value === "true";
}

/**
 * Whether a quit is one nobody can answer, so the running-agents gate must not ask:
 * an update restart, or any quit of a background test run.
 */
export function quitIsUnattended(state: { updateRestartRequested: boolean; testBackground: boolean }): boolean {
	return state.updateRestartRequested || state.testBackground;
}

/** Whether a quit may stop to confirm (⌘Q confirm, unsent chat drafts); never in a background test run. */
export function quitMayConfirm(testBackground: boolean): boolean {
	return !testBackground;
}

type WindowClass = { prototype: { show(): void; showInactive(): void; focus(): void; moveTop(): void } };

type BackgroundApp = {
	setActivationPolicy?(policy: "regular" | "accessory" | "prohibited"): void;
	dock?: { hide(): void; show(): Promise<void> };
	focus(options?: { steal: boolean }): void;
	show?(): void;
	on(event: "ready", listener: () => void): unknown;
	on(event: "web-contents-created", listener: (event: unknown, contents: { focus(): void }) => void): unknown;
};

/**
 * Keeps the app in the background for the rest of the process: accessory
 * activation policy and no Dock icon (macOS), every window shown with
 * showInactive, and focus, moveTop and Dock show calls ignored. Patching the
 * prototypes covers every caller (deep links, notifications, the tray) without
 * threading the flag through each of them.
 */
export function installTestBackground(app: BackgroundApp, windowClasses: WindowClass[]): void {
	const hide = () => {
		app.setActivationPolicy?.("accessory");
		app.dock?.hide();
	};
	hide();
	app.on("ready", hide);
	if (app.dock) app.dock.show = async () => undefined;
	app.focus = () => undefined;
	if (app.show) app.show = () => undefined;
	for (const W of windowClasses) {
		W.prototype.show = W.prototype.showInactive;
		W.prototype.focus = () => undefined;
		W.prototype.moveTop = () => undefined;
	}
	// On macOS focusing a WebContents focuses (and activates) its window, so it is a
	// no-op too. This also turns off in-app focus routing, so focus behaviour cannot be
	// tested under this flag (including the Linux e2e-pod run).
	app.on("web-contents-created", (_event, contents) => {
		contents.focus = () => undefined;
	});
}
