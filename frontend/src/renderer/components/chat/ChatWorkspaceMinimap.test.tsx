import "./ChatWorkspaceTimelineScroll.test.setup";
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { ChatWorkspace } from "./ChatWorkspace";
import { chatFixtureLongHistory } from "../../lib/chat-fixture";
import { useUiStore } from "../../stores/ui-store";
import { renderChat as render } from "../../test/render-chat";
import { stubGeometry } from "./ChatWorkspaceTestHelpers";

describe("ChatWorkspace timeline", () => {
	it("provides an interactive conversation minimap", () => {
		useUiStore.setState({
			inspectorSessions: {
				"tallpine-long": { isOpen: false, view: "summary" },
			},
		});
		render(<ChatWorkspace snapshot={chatFixtureLongHistory(8)} />);
		const log = screen.getByRole("log");
		const scrollbar = screen.getByRole("scrollbar", {
			name: "Conversation scrollbar",
		});
		stubGeometry(log, {
			scrollHeight: 4000,
			clientHeight: 800,
			scrollTop: 1000,
		});
		stubGeometry(scrollbar, {
			scrollHeight: 800,
			clientHeight: 800,
			scrollTop: 0,
		});

		fireEvent.scroll(log);
		expect(scrollbar).toHaveAttribute("aria-valuenow", "31");
		const markers = Array.from(
			scrollbar.querySelectorAll<HTMLElement>("[data-chat-scroll-marker]"),
		);
		expect(markers.length).toBeGreaterThan(1);
		expect(
			Number.parseFloat(markers[1]!.style.top) - Number.parseFloat(markers[0]!.style.top),
		).toBeLessThanOrEqual(8);

		fireEvent.wheel(scrollbar, { deltaY: 200 });
		expect(log.scrollTop).toBe(1200);
		expect(scrollbar).toHaveAttribute("aria-valuenow", "38");

		fireEvent.keyDown(scrollbar, { key: "End" });
		expect(log.scrollTop).toBe(3200);
		expect(scrollbar).toHaveAttribute("aria-valuenow", "100");
	});

	it("disables the conversation minimap while the inspector is open", () => {
		useUiStore.setState({
			inspectorSessions: { "tallpine-long": { isOpen: true, view: "summary" } },
		});
		render(<ChatWorkspace snapshot={chatFixtureLongHistory(8)} />);
		const log = screen.getByRole("log");
		const scrollbar = screen.getByTestId("chat-conversation-minimap");
		stubGeometry(log, {
			scrollHeight: 4000,
			clientHeight: 800,
			scrollTop: 1000,
		});
		stubGeometry(scrollbar, {
			scrollHeight: 800,
			clientHeight: 800,
			scrollTop: 0,
		});
		fireEvent.scroll(log);

		expect(scrollbar).toHaveAttribute("aria-hidden", "true");
		expect(scrollbar).toHaveClass("pointer-events-none");
		expect(scrollbar.querySelectorAll("[data-chat-scroll-marker]")).toHaveLength(0);

		fireEvent.wheel(scrollbar, { deltaY: 200 });
		expect(log.scrollTop).toBe(1000);
	});

	it("updates the minimap interaction boundary when the inspector toggles", async () => {
		useUiStore.setState({
			inspectorSessions: { "tallpine-long": { isOpen: false, view: "summary" } },
		});
		render(<ChatWorkspace snapshot={chatFixtureLongHistory(8)} />);
		const log = screen.getByRole("log");
		const scrollbar = screen.getByTestId("chat-conversation-minimap");
		stubGeometry(log, { scrollHeight: 4000, clientHeight: 800, scrollTop: 1000 });
		stubGeometry(scrollbar, { scrollHeight: 800, clientHeight: 800, scrollTop: 0 });
		fireEvent.scroll(log);
		expect(scrollbar.querySelectorAll("[data-chat-scroll-marker]").length).toBeGreaterThan(0);

		act(() => useUiStore.getState().setInspectorOpen("tallpine-long", true));
		await waitFor(() => expect(scrollbar).toHaveAttribute("aria-hidden", "true"));
		expect(scrollbar).toHaveAttribute("tabindex", "-1");
		fireEvent.wheel(scrollbar, { deltaY: 200 });
		expect(log.scrollTop).toBe(1000);

		act(() => useUiStore.getState().setInspectorOpen("tallpine-long", false));
		await waitFor(() => expect(scrollbar).toHaveAttribute("aria-hidden", "false"));
		expect(scrollbar).toHaveAttribute("tabindex", "0");
	});

	it("keeps conversation minimap markers when the transcript fits the viewport", () => {
		useUiStore.setState({
			inspectorSessions: { "tallpine-long": { isOpen: false, view: "summary" } },
		});
		render(<ChatWorkspace snapshot={chatFixtureLongHistory(4)} />);
		const log = screen.getByRole("log");
		const scrollbar = screen.getByTestId("chat-conversation-minimap");
		// Closing the inspector widens chat; a short history can stop overflowing.
		stubGeometry(log, {
			scrollHeight: 600,
			clientHeight: 600,
			scrollTop: 0,
		});
		stubGeometry(scrollbar, {
			scrollHeight: 600,
			clientHeight: 600,
			scrollTop: 0,
		});
		fireEvent.scroll(log);

		expect(scrollbar).not.toHaveAttribute("aria-hidden", "true");
		expect(scrollbar).not.toHaveClass("pointer-events-none");
		expect(scrollbar.querySelectorAll("[data-chat-scroll-marker]").length).toBeGreaterThan(1);
	});

	it("re-enables the conversation minimap when the inspector closes again", async () => {
		useUiStore.setState({
			inspectorSessions: { "tallpine-long": { isOpen: false, view: "summary" } },
		});
		render(<ChatWorkspace snapshot={chatFixtureLongHistory(8)} />);
		const log = screen.getByRole("log");
		const scrollbar = screen.getByTestId("chat-conversation-minimap");
		stubGeometry(log, {
			scrollHeight: 4000,
			clientHeight: 800,
			scrollTop: 1000,
		});
		stubGeometry(scrollbar, {
			scrollHeight: 800,
			clientHeight: 800,
			scrollTop: 0,
		});
		fireEvent.scroll(log);

		expect(scrollbar.querySelectorAll("[data-chat-scroll-marker]").length).toBeGreaterThan(0);
		fireEvent.wheel(scrollbar, { deltaY: 200 });
		expect(log.scrollTop).toBe(1200);

		act(() => {
			useUiStore.setState({
				inspectorSessions: { "tallpine-long": { isOpen: true, view: "summary" } },
			});
		});
		await waitFor(() => {
			expect(scrollbar).toHaveAttribute("aria-hidden", "true");
		});
		fireEvent.wheel(scrollbar, { deltaY: 200 });
		expect(log.scrollTop).toBe(1200);

		act(() => {
			useUiStore.setState({
				inspectorSessions: { "tallpine-long": { isOpen: false, view: "summary" } },
			});
		});
		await waitFor(() => {
			expect(scrollbar).not.toHaveAttribute("aria-hidden", "true");
			expect(scrollbar.querySelectorAll("[data-chat-scroll-marker]").length).toBeGreaterThan(0);
		});
		fireEvent.wheel(scrollbar, { deltaY: 200 });
		expect(log.scrollTop).toBe(1400);
	});

	it("previews the request and response for a hovered conversation marker", () => {
		useUiStore.setState({
			inspectorSessions: {
				"tallpine-long": { isOpen: false, view: "summary" },
			},
		});
		render(<ChatWorkspace snapshot={chatFixtureLongHistory(4)} />);
		const log = screen.getByRole("log");
		const scrollbar = screen.getByRole("scrollbar", {
			name: "Conversation scrollbar",
		});
		stubGeometry(log, {
			scrollHeight: 2400,
			clientHeight: 600,
			scrollTop: 0,
		});
		stubGeometry(scrollbar, {
			scrollHeight: 600,
			clientHeight: 600,
			scrollTop: 0,
		});
		fireEvent.scroll(log);

		const markers = Array.from(
			scrollbar.querySelectorAll<HTMLElement>("[data-chat-scroll-marker]"),
		);
		expect(markers.length).toBeGreaterThan(2);
		fireEvent.pointerEnter(markers[0]!);

		const preview = screen.getByRole("tooltip");
		expect(preview).toHaveTextContent("Wire the snapshot endpoint into the handler (round 1)");
		expect(preview).toHaveTextContent("Done. conversation now returns the durable snapshot");
		expect(markers[0]!.querySelector(".chat-scroll-marker")).toHaveClass(
			"chat-scroll-marker-active",
		);
		expect(markers[1]!.querySelector(".chat-scroll-marker")).toHaveClass(
			"chat-scroll-marker-adjacent",
		);

		fireEvent.pointerLeave(scrollbar);
		expect(screen.queryByRole("tooltip")).not.toBeInTheDocument();
	});

	it("limits conversation minimap navigation to human prompts", () => {
		const snapshot = structuredClone(chatFixtureLongHistory(2));
		snapshot.items.splice(1, 0, {
			kind: "activity",
			id: "loose-status",
			sequence: 1.5,
			revision: 1,
			activityKind: "system",
			status: "completed",
			summary: "Automatic compaction completed",
			createdAt: "2026-08-08T00:00:00Z",
		});
		useUiStore.setState({
			inspectorSessions: {
				[snapshot.sessionId]: { isOpen: false, view: "summary" },
			},
		});
		render(<ChatWorkspace snapshot={snapshot} />);
		const log = screen.getByRole("log");
		const scrollbar = screen.getByRole("scrollbar", {
			name: "Conversation scrollbar",
		});
		stubGeometry(log, {
			scrollHeight: 1800,
			clientHeight: 600,
			scrollTop: 0,
		});
		stubGeometry(scrollbar, {
			scrollHeight: 600,
			clientHeight: 600,
			scrollTop: 0,
		});
		fireEvent.scroll(log);

		const markers = Array.from(
			scrollbar.querySelectorAll<HTMLElement>("[data-chat-scroll-marker]"),
		);
		expect(markers).toHaveLength(2);
		fireEvent.pointerEnter(markers[1]!);
		expect(screen.getByRole("tooltip")).not.toHaveTextContent("Automatic compaction completed");
	});
});
