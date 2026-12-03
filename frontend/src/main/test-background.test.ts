import { describe, expect, it, vi } from "vitest";
import { createQuitAgentsGate } from "./quit-agents-gate";
import { installTestBackground, quitIsUnattended, quitMayConfirm, TEST_BACKGROUND_ENV, testBackgroundEnabled } from "./test-background";

vi.mock("electron", () => ({ BaseWindow: class {} }));
vi.mock("./app-context", () => ({ ctx: {} }));
vi.mock("./window/main-window", () => ({ createWindow: vi.fn() }));

import { showWhenRendererLoaded } from "./window/window-focus";

class FakeWindow {
	shown = "";
	show(): void {
		this.shown = "active";
	}
	showInactive(): void {
		this.shown = "inactive";
	}
	focus(): void {
		this.shown += "+focused";
	}
	moveTop(): void {
		this.shown += "+top";
	}
	isDestroyed(): boolean {
		return false;
	}
	isVisible(): boolean {
		return this.shown !== "";
	}
}

function fakeApp() {
	const listeners = new Map<string, (...args: unknown[]) => void>();
	const dockShow = vi.fn(async () => undefined);
	const app = {
		setActivationPolicy: vi.fn(),
		dock: { hide: vi.fn(), show: dockShow },
		focus: vi.fn(),
		show: vi.fn(),
		on: vi.fn((event: string, listener: (...args: unknown[]) => void) => listeners.set(event, listener)),
	};
	return { app, dockShow, listeners };
}

describe("B896: background test launches", () => {
	it("is on only for TALLPINE_TEST_BACKGROUND=1 (or true)", () => {
		expect(TEST_BACKGROUND_ENV).toBe("TALLPINE_TEST_BACKGROUND");
		expect(testBackgroundEnabled({})).toBe(false);
		expect(testBackgroundEnabled({ TALLPINE_TEST_BACKGROUND: "0" })).toBe(false);
		expect(testBackgroundEnabled({ TALLPINE_TEST_BACKGROUND: "1" })).toBe(true);
		expect(testBackgroundEnabled({ TALLPINE_TEST_BACKGROUND: " TRUE " })).toBe(true);
	});

	it("hides the Dock icon, never activates the app and shows the main window inactive", () => {
		const { app, dockShow, listeners } = fakeApp();
		class Win extends FakeWindow {}
		const { focus: appFocus, show: appShow } = app;
		installTestBackground(app, [Win]);

		expect(app.setActivationPolicy).toHaveBeenCalledWith("accessory");
		expect(app.dock.hide).toHaveBeenCalledOnce();
		listeners.get("ready")?.();
		expect(app.dock.hide).toHaveBeenCalledTimes(2);

		void app.dock.show();
		app.focus({ steal: true });
		app.show();
		expect(dockShow).not.toHaveBeenCalled();
		expect(appFocus).not.toHaveBeenCalled();
		expect(appShow).not.toHaveBeenCalled();

		const contents = { focus: vi.fn() };
		const original = contents.focus;
		listeners.get("web-contents-created")?.({}, contents);
		contents.focus();
		expect(original).not.toHaveBeenCalled();

		// The real show path: the main window is created hidden (show: false, see
		// window-options.test.ts) and shown once the renderer loads.
		vi.useFakeTimers();
		const window = new Win();
		const shell = { once: vi.fn() };
		showWhenRendererLoaded(window as never, shell as never);
		vi.runAllTimers();
		vi.useRealTimers();
		expect(window.shown).toBe("inactive");
		window.focus();
		window.moveTop();
		expect(window.shown).toBe("inactive");
	});

	it("leaves windows alone without the flag", () => {
		class Win extends FakeWindow {}
		const window = new Win();
		window.show();
		expect(window.shown).toBe("active");
	});

	it("quits without the running-agents dialog or a quit confirmation", async () => {
		// The predicates app-runtime-state.ts (gate, ⌘Q confirm) and app-lifecycle.ts
		// (unsent-draft dialog) call.
		expect(quitIsUnattended({ updateRestartRequested: false, testBackground: true })).toBe(true);
		expect(quitIsUnattended({ updateRestartRequested: false, testBackground: false })).toBe(false);
		expect(quitIsUnattended({ updateRestartRequested: true, testBackground: false })).toBe(true);
		expect(quitMayConfirm(true)).toBe(false);
		expect(quitMayConfirm(false)).toBe(true);

		const decide = vi.fn(async () => "stop" as const);
		const gate = createQuitAgentsGate({
			decide,
			quit: vi.fn(),
			unattended: () => quitIsUnattended({ updateRestartRequested: false, testBackground: testBackgroundEnabled({ TALLPINE_TEST_BACKGROUND: "1" }) }),
		});
		const prevent = vi.fn();
		expect(gate.hold(prevent)).toBe(false);
		await new Promise((resolve) => setTimeout(resolve, 0));
		expect(prevent).not.toHaveBeenCalled();
		expect(decide).not.toHaveBeenCalled();
	});
});
