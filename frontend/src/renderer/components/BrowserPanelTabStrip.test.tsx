import { openBrowserControls } from "./BrowserPanelAnnotations.test.setup";
import { render, hookState, renderPanel, rerenderPanel } from "./BrowserPanel.test.setup";
import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import { BrowserTopTabDragOverlay } from "./browser/BrowserTabs";

describe("BrowserPanel", () => {
	it("shows browser tabs in a horizontal tab strip and selects them", async () => {
		hookState.tabs = [
			{ id: "t1", url: "http://localhost:3000/", title: "First app", active: false },
			{ id: "t2", url: "http://localhost:4173/", title: "Second app", active: true },
		];
		hookState.activeTabId = "t2";
		renderPanel();

		const tabList = screen.getByRole("tablist", { name: "Browser tabs" });
		const firstTab = within(tabList).getByRole("tab", { name: "First app" });
		const secondTab = within(tabList).getByRole("tab", { name: "Second app" });

		expect(firstTab).toHaveAttribute("aria-selected", "false");
		expect(secondTab).toHaveAttribute("aria-selected", "true");
		expect(firstTab).toHaveAttribute("data-slot", "tooltip-trigger");
		expect(screen.getByRole("button", { name: "Close tab First app" })).toHaveAttribute("data-slot", "tooltip-trigger");
		await userEvent.click(firstTab);
		expect(hookState.selectTab).toHaveBeenCalledWith("t1");
	});

	it("renders the complete tab chrome in the drag overlay", () => {
		render(
			<BrowserTopTabDragOverlay
				tab={{ id: "t1", url: "http://localhost:3000/", title: "First app", active: true }}
			/>,
		);

		const overlay = screen.getByTestId("browser-tab-drag-overlay");
		expect(overlay).toHaveClass("browser-panel__tab--drag-overlay");
		expect(overlay).toHaveTextContent("First app");
		expect(overlay.querySelector(".browser-panel__tab-icon")).not.toBeNull();
		expect(overlay.querySelector(".browser-panel__tab-close")).not.toBeNull();
	});

	it("moves browser tab focus and selection with arrow keys", async () => {
		hookState.tabs = [
			{ id: "t1", url: "http://localhost:3000/", title: "First app", active: true },
			{ id: "t2", url: "http://localhost:4173/", title: "Second app", active: false },
		];
		hookState.activeTabId = "t1";
		renderPanel({ poppedOut: true });

		const tabList = screen.getByRole("tablist", { name: "Browser tabs" });
		const firstTab = within(tabList).getByRole("tab", { name: "First app" });
		const secondTab = within(tabList).getByRole("tab", { name: "Second app" });
		firstTab.focus();
		await userEvent.keyboard("{ArrowRight}");

		expect(secondTab).toHaveFocus();
		expect(hookState.selectTab).toHaveBeenCalledWith("t2");
	});

	it("closes a browser tab from the horizontal tab strip", async () => {
		hookState.tabs = [
			{ id: "t1", url: "http://localhost:3000/", title: "First app", active: true },
			{ id: "t2", url: "http://localhost:4173/", title: "Second app", active: false },
		];
		hookState.activeTabId = "t1";
		renderPanel({ poppedOut: true });

		const tabList = screen.getByRole("tablist", { name: "Browser tabs" });
		await userEvent.click(within(tabList).getByRole("button", { name: "Close tab Second app" }));

		expect(hookState.closeTab).toHaveBeenCalledWith("t2");
	});

	it.each([
		["one tab", [{ id: "t1", url: "https://example.test/", title: "Last page", active: true }]],
		["an empty tab", [{ id: "t1", url: "about:blank", title: "", active: true }]],
		["no tabs", []],
	])("renders no tab strip with %s", (_name, tabs) => {
		hookState.tabs = tabs;
		hookState.activeTabId = tabs[0]?.id ?? "";
		renderPanel();

		expect(screen.queryByTestId("browser-tabs-row")).not.toBeInTheDocument();
		expect(screen.queryByTestId("browser-tab-bar")).not.toBeInTheDocument();
		expect(screen.queryByRole("tablist", { name: "Browser tabs" })).not.toBeInTheDocument();
	});

	it("renders the compact tab strip under the toolbar once there are two tabs", () => {
		hookState.tabs = [
			{ id: "t1", url: "http://localhost:3000/", title: "First app", active: true },
			{ id: "t2", url: "http://localhost:4173/", title: "Second app", active: false },
		];
		hookState.activeTabId = "t1";
		renderPanel();

		const row = screen.getByTestId("browser-tabs-row");
		expect(within(row).getAllByRole("tab")).toHaveLength(2);
		expect(screen.getByTestId("browser-tab-row").compareDocumentPosition(row) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
		// The strip holds tabs only: new tab lives in the toolbar.
		expect(within(row).queryByRole("button", { name: "Open new tab" })).not.toBeInTheDocument();
	});

	it("puts navigation, the address field, new tab, annotate and the menu in one toolbar row", () => {
		renderPanel();

		const row = screen.getByTestId("browser-tab-row");
		for (const name of ["Back", "Forward", "Reload", "Open new tab", "Annotate page", "Browser controls"]) {
			expect(within(row).getByRole("button", { name })).toBeInTheDocument();
		}
		expect(row.querySelector(".browser-panel__address-bar")).not.toBeNull();
	});

	it("shows the empty tab's close icon in its drag overlay", () => {
		render(<BrowserTopTabDragOverlay tab={{ id: "t1", url: "about:blank", title: "", active: true }} />);
		expect(screen.getByTestId("browser-tab-drag-overlay").querySelector(".browser-panel__tab-close")).not.toBeNull();
	});

	it("offers the new tab button from the toolbar", async () => {
		renderPanel();

		await userEvent.click(within(screen.getByTestId("browser-toolbar")).getByRole("button", { name: "Open new tab" }));

		expect(hookState.openTab).toHaveBeenCalledOnce();
	});

	it("does not render a tab-specific agent marker in the tab strip", () => {
		hookState.navState = { ...hookState.navState, url: "http://localhost:5173/" };
		hookState.tabs = [
			{ id: "t1", url: "http://localhost:3000/", title: "First app", active: false },
			{ id: "t2", url: "http://localhost:4173/", title: "Second app", active: true },
		];
		hookState.activeTabId = "t2";
		renderPanel();

		expect(screen.queryByText("Agent", { exact: true })).not.toBeInTheDocument();
	});

	it("closes the only tab from the controls menu, where no tab strip exists", async () => {
		hookState.tabs = [{ id: "t1", url: "https://example.test/", title: "Last page", active: true }];
		hookState.activeTabId = "t1";
		renderPanel();

		await openBrowserControls();
		await userEvent.click(screen.getByRole("menuitem", { name: "Close tab" }));

		expect(hookState.closeTab).toHaveBeenCalledWith("t1");
	});

	it("offers no Close tab item when there is no active tab", async () => {
		hookState.tabs = [];
		hookState.activeTabId = "";
		renderPanel();

		await openBrowserControls();
		expect(screen.queryByRole("menuitem", { name: "Close tab" })).not.toBeInTheDocument();
	});

	it("opens DevTools from the compact browser controls menu", async () => {
		hookState.navState = { ...hookState.navState, url: "http://localhost:3000/" };
		const { rerender } = renderPanel();
		const toolbarButtonCount = screen.getAllByRole("button").length;

		const controls = screen.getByRole("button", { name: "Browser controls" });
		expect(controls).not.toHaveAttribute("aria-pressed");
		await openBrowserControls();
		await userEvent.click(screen.getByRole("menuitem", { name: "Open DevTools" }));
		expect(hookState.openDevTools).toHaveBeenCalledOnce();

		hookState.devtoolsState = { viewId: "42:sess-1", open: true, activeTabId: "t1" };
		rerenderPanel(rerender);
		expect(screen.getAllByRole("button")).toHaveLength(toolbarButtonCount);
		expect(controls).not.toHaveAttribute("aria-pressed");
		expect(controls).not.toHaveClass("bg-accent-strong", "text-accent-foreground");
		await openBrowserControls();
		await userEvent.click(screen.getByRole("menuitem", { name: "Close DevTools" }));
		expect(hookState.closeDevTools).toHaveBeenCalledOnce();
	});

	it("does not highlight browser controls when a saved profile is active", () => {
		hookState.profileState = {
			viewId: "42:sess-1",
			profileId: "11111111-1111-4111-8111-111111111111",
			temporary: false,
		};
		renderPanel();

		const controls = screen.getByRole("button", { name: "Browser controls" });
		expect(controls).not.toHaveAttribute("aria-pressed");
		expect(controls).not.toHaveClass("bg-accent-strong", "text-accent-foreground");
	});

	it("disables DevTools in the controls menu until the active tab has a page", async () => {
		const { rerender } = renderPanel();
		await openBrowserControls();
		expect(screen.getByRole("menuitem", { name: "Open DevTools" })).toHaveAttribute("data-disabled");

		hookState.navState = { ...hookState.navState, url: "http://localhost:3000/" };
		rerenderPanel(rerender);
		expect(screen.getByRole("menuitem", { name: "Open DevTools" })).not.toHaveAttribute("data-disabled");
	});

	it("marks blank native panels as opaque and loaded panels as live", () => {
		const { rerender } = renderPanel();
		expect(screen.getByTestId("browser-panel")).toHaveAttribute("data-browser-native-page", "empty");

		hookState.navState = { ...hookState.navState, url: "http://localhost:3000/" };
		rerenderPanel(rerender);
		expect(screen.getByTestId("browser-panel")).toHaveAttribute("data-browser-native-page", "live");
	});

	it("swallows a failed tab selection from the tab strip", async () => {
		hookState.tabs = [
			{ id: "t1", url: "http://localhost:3000/", title: "First app", active: true },
			{ id: "t2", url: "http://localhost:4173/", title: "Second app", active: false },
		];
		hookState.selectTab.mockRejectedValueOnce(new Error("selection failed"));
		renderPanel();

		const tabList = screen.getByRole("tablist", { name: "Browser tabs" });
		await userEvent.click(within(tabList).getByRole("tab", { name: "Second app" }));

		await waitFor(() => expect(hookState.selectTab).toHaveBeenCalledWith("t2"));
	});

	it("reopens the most recently closed tab from the controls menu", async () => {
		hookState.closedTabs = [{ id: "t3", url: "http://localhost:5173/", title: "Closed app" }];
		renderPanel();

		await openBrowserControls();
		await userEvent.click(screen.getByRole("menuitem", { name: "Reopen closed tab" }));

		expect(hookState.reopenClosedTab).toHaveBeenCalledWith();
	});

	it("hides the reopen action when nothing has been closed", async () => {
		renderPanel();
		await openBrowserControls();
		expect(screen.queryByRole("menuitem", { name: "Reopen closed tab" })).not.toBeInTheDocument();
	});

	it("keeps opening and reopening tabs available with many tabs", async () => {
		hookState.tabs = Array.from({ length: 20 }, (_, i) => ({
			id: `t${i}`,
			url: `http://localhost:3000/${i}`,
			title: `Tab ${i}`,
			active: i === 0,
		}));
		hookState.closedTabs = [{ id: "closed", url: "http://localhost:5173/", title: "Closed app" }];
		renderPanel();

		expect(screen.getByRole("button", { name: "Open new tab" })).toBeEnabled();

		await openBrowserControls();
		await userEvent.click(screen.getByRole("menuitem", { name: "Reopen closed tab" }));
		expect(hookState.reopenClosedTab).toHaveBeenCalledWith();
	});

	it("surfaces a popup-created tab notice in the toolbar", () => {
		hookState.tabNotice = "Opened new tab";
		renderPanel();

		expect(screen.getByText("Opened new tab")).toBeInTheDocument();
	});
});
