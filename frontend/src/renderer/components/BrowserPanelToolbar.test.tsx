import { openBrowserControls } from "./BrowserPanelAnnotations.test.setup";
import { render, hookState, session, renderPanel } from "./BrowserPanel.test.setup";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import { BrowserPanel } from "./BrowserPanel";

describe("BrowserPanel", () => {
	it("uses the active app theme for the static browser preview", () => {
		hookState.navState = { ...hookState.navState, url: "http://localhost:5173/" };
		const tallpine = window.tallpine;
		Object.defineProperty(window, "tallpine", { configurable: true, value: undefined });
		try {
			renderPanel();

			const preview = screen.getByText("Demo app preview").closest(".bg-preview, .bg-background");
			expect(preview).toHaveClass("bg-background", "text-foreground");
		} finally {
			Object.defineProperty(window, "tallpine", { configurable: true, value: tallpine });
		}
	});

	it("binds navigation controls to nav state", async () => {
		hookState.navState = {
			viewId: "42:sess-1",
			url: "http://localhost:5173/",
			title: "Local app",
			canGoBack: true,
			canGoForward: false,
			isLoading: true,
		};
		renderPanel();

		await userEvent.click(screen.getByRole("button", { name: /back/i }));
		await userEvent.click(screen.getByRole("button", { name: /stop/i }));

		expect(hookState.goBack).toHaveBeenCalled();
		expect(screen.getByRole("button", { name: /forward/i })).toBeDisabled();
		expect(hookState.stop).toHaveBeenCalled();
	});

	it("uses shared Tallpine tooltips for toolbar controls", async () => {
		hookState.navState = {
			viewId: "42:sess-1",
			url: "http://localhost:5173/",
			title: "Local app",
			canGoBack: true,
			canGoForward: false,
			isLoading: false,
		};
		renderPanel();

		const backButton = screen.getByRole("button", { name: /back/i });
		expect(backButton.parentElement).toHaveAttribute("data-slot", "tooltip-trigger");
		fireEvent.focus(backButton.parentElement!);
		await waitFor(() => expect(document.querySelector('[data-slot="tooltip-content"]')).not.toBeNull());
	});

	it("uses shared Tallpine tooltips while maximized", async () => {
		hookState.navState = {
			viewId: "42:sess-1",
			url: "http://localhost:5173/",
			title: "Local app",
			canGoBack: true,
			canGoForward: false,
			isLoading: false,
		};
		renderPanel({ poppedOut: true });

		const annotateButton = screen.getByRole("button", { name: /annotate page/i });
		expect(annotateButton.parentElement).toHaveAttribute("data-slot", "tooltip-trigger");
		fireEvent.focus(annotateButton.parentElement!);
		await waitFor(() => expect(document.querySelector('[data-slot="tooltip-content"]')).not.toBeNull());
	});

	it("keeps a shared Tallpine tooltip trigger around a disabled toolbar button", () => {
		// Disabled buttons never dispatch pointer/focus events natively, so the
		// hover listener has to live on a wrapping span around the button rather
		// than on the (potentially disabled) button itself.
		hookState.navState = {
			viewId: "42:sess-1",
			url: "http://localhost:5173/",
			title: "Local app",
			canGoBack: false,
			canGoForward: false,
			isLoading: false,
		};
		renderPanel();

		const backButton = screen.getByRole("button", { name: /back/i });
		expect(backButton).toBeDisabled();
		const wrapper = backButton.parentElement;
		expect(wrapper?.tagName).toBe("SPAN");

		expect(wrapper).toHaveAttribute("data-slot", "tooltip-trigger");
	});

	it("shows empty and error states", () => {
		hookState.navState = { ...hookState.navState, error: "Connection refused" };
		renderPanel();

		expect(screen.getByText("Enter a URL or click one in the terminal.")).toBeInTheDocument();
		expect(screen.getByText("Connection refused")).toBeInTheDocument();
	});

	it("toggles pop-out mode", async () => {
		const onTogglePopOut = vi.fn();
		hookState.navState = { ...hookState.navState, url: "http://localhost:5173/" };
		render(<BrowserPanel active onTogglePopOut={onTogglePopOut} poppedOut={false} session={session} />);

		await openBrowserControls();
		await userEvent.click(screen.getByRole("menuitem", { name: /pop out/i }));

		expect(onTogglePopOut).toHaveBeenCalledWith(true);
	});

	it("shows a one-click return button while popped out", async () => {
		const onTogglePopOut = vi.fn();
		render(<BrowserPanel active onTogglePopOut={onTogglePopOut} poppedOut session={session} />);

		const returnButton = screen.getByRole("button", { name: "Return to panel" });
		await openBrowserControls();
		expect(screen.queryByRole("menuitem", { name: "Return to panel" })).not.toBeInTheDocument();
		await userEvent.keyboard("{Escape}");
		await userEvent.click(returnButton);

		expect(onTogglePopOut).toHaveBeenCalledWith(false);
	});

	it("keeps the one-click return action out of the docked toolbar", () => {
		renderPanel();

		expect(screen.queryByRole("button", { name: "Return to panel" })).not.toBeInTheDocument();
	});

	it("keeps workspace sizing controls out of the browser toolbar", async () => {
		renderPanel();

		expect(screen.queryByRole("button", { name: /focus browser workspace/i })).not.toBeInTheDocument();
		await openBrowserControls();
		expect(screen.getByRole("menuitem", { name: /pop out/i })).toBeInTheDocument();
	});

	it("pops out an empty browser", async () => {
		const onTogglePopOut = vi.fn();
		render(<BrowserPanel active onTogglePopOut={onTogglePopOut} poppedOut={false} session={session} />);

		await openBrowserControls();
		const popOut = screen.getByRole("menuitem", { name: /pop out/i });
		expect(popOut).not.toBeDisabled();
		await userEvent.click(popOut);

		expect(onTogglePopOut.mock.calls[0]?.[0]).toBe(true);
	});

	it("does not render a global browser activity status", () => {
		hookState.navState = { ...hookState.navState, url: "http://localhost:5173/" };

		renderPanel();

		expect(screen.queryByText("Agent clicking")).not.toBeInTheDocument();
		expect(screen.queryByText("Agent using browser")).not.toBeInTheDocument();
	});

	it("renders the premium browser shell hooks in the default view", () => {
		renderPanel();

		expect(screen.getByTestId("browser-toolbar")).toHaveClass("browser-panel__toolbar");
		expect(screen.getByTestId("browser-viewport")).toHaveClass("browser-panel__viewport");
	});

	it("offers to reconnect when the browser runtime is disconnected", async () => {
		hookState.runtimeState = { connected: false, connecting: false, rejected: false };
		renderPanel();

		expect(screen.getByTestId("browser-runtime-alert")).toHaveTextContent("Browser runtime disconnected.");
		await userEvent.click(screen.getByRole("button", { name: "Reconnect" }));

		expect(hookState.reconnectRuntime).toHaveBeenCalledOnce();
	});

	it.each([
		{
			rejectionCode: "BROWSER_RUNTIME_TOKEN_REJECTED",
			message:
				"The Tallpine daemon refused the browser runtime because another Tallpine launch started it. Run `tallpine stop`, then reopen Tallpine.",
		},
		{
			rejectionCode: "BROWSER_RUNTIME_PROTOCOL_MISMATCH",
			message:
				"The Tallpine daemon refused the browser runtime because it comes from a different Tallpine version than this app. Run `tallpine stop`, then reopen Tallpine.",
		},
		// A malformed hello, a code this app doesn't know, or none: no cause is claimed.
		{ rejectionCode: "BROWSER_RUNTIME_BAD_HELLO", message: "The Tallpine daemon refused the browser runtime. Run `tallpine stop`, then reopen Tallpine." },
		{ rejectionCode: undefined, message: "The Tallpine daemon refused the browser runtime. Run `tallpine stop`, then reopen Tallpine." },
	])(
		"says why the daemon refused the runtime ($rejectionCode), without a Reconnect that can't help (#6466)",
		({ rejectionCode, message }) => {
			hookState.runtimeState = { connected: false, connecting: false, rejected: true, rejectionCode };
			renderPanel();

			const alert = screen.getByTestId("browser-runtime-alert");
			expect(alert).toHaveTextContent(message);
			expect(alert.querySelector("span")).toHaveAttribute("title", message);
			// Reconnecting resends the same token, which the daemon would refuse again.
			expect(screen.queryByRole("button", { name: "Reconnect" })).not.toBeInTheDocument();
		},
	);

	it("shows no runtime alert while a handshake is in flight", () => {
		hookState.runtimeState = { connected: false, connecting: true, rejected: false };
		renderPanel();

		expect(screen.queryByTestId("browser-runtime-alert")).not.toBeInTheDocument();
	});

	it("shows no runtime alert before the first state arrives", () => {
		hookState.runtimeState = null;
		renderPanel();

		expect(screen.queryByTestId("browser-runtime-alert")).not.toBeInTheDocument();
	});

	it("keeps the browser viewport transparent once a native page is loaded, so overlays don't blank it", () => {
		hookState.navState = { ...hookState.navState, url: "http://localhost:5173/" };
		renderPanel();
		expect(screen.getByTestId("browser-viewport")).not.toHaveAttribute("data-placeholder");
	});

	it("keeps an opaque background behind the empty-URL placeholder", () => {
		renderPanel();
		expect(screen.getByTestId("browser-viewport")).toHaveAttribute("data-placeholder", "true");
	});

	it("keeps an opaque background for the static preview fallback when there is no native browser bridge", () => {
		hookState.navState = { ...hookState.navState, url: "http://localhost:5173/" };
		const tallpine = window.tallpine;
		Object.defineProperty(window, "tallpine", { configurable: true, value: undefined });
		try {
			renderPanel();
			expect(screen.getByTestId("browser-viewport")).toHaveAttribute("data-placeholder", "true");
		} finally {
			Object.defineProperty(window, "tallpine", { configurable: true, value: tallpine });
		}
	});
});
