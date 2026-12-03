import { stubVirtualTimelineGeometry } from "./ChatWorkspaceTimelineScroll.test.setup";
import {
	act,
	fireEvent,
	screen,
	waitFor,
	within,
} from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { Profiler } from "react";
import { describe, expect, it, vi } from "vitest";
import { ChatWorkspace, promptSpacerHeight, promptTopInset } from "./ChatWorkspace";
import { chatFixture, chatFixtureLongHistory, chatFixtureSettled } from "../../lib/chat-fixture";
import type { ConversationMessage } from "@tallpine/shared/chat/conversation";
import { useUiStore } from "../../stores/ui-store";
import { renderChat as render } from "../../test/render-chat";
import { poll, stubGeometry } from "./ChatWorkspaceTestHelpers";

describe("ChatWorkspace timeline", () => {
	it("reuses anchor measurements while scrolling and refreshes after content mutations", () => {
		useUiStore.setState({ inspectorSessions: { "tallpine-long": { isOpen: false, view: "summary" } } });
		render(<ChatWorkspace snapshot={chatFixtureLongHistory(8)} />);
		const log = screen.getByRole("log");
		stubGeometry(log, { scrollHeight: 4000, clientHeight: 800, scrollTop: 1000 });
		const anchors = Array.from(log.querySelectorAll<HTMLElement>("[data-chat-scroll-anchor]"));
		const reads = anchors.map((anchor) => vi.spyOn(anchor, "getBoundingClientRect"));
		fireEvent.scroll(log);
		for (const read of reads) read.mockClear();
		for (let i = 0; i < 5; i++) {
			log.scrollTop += 10;
			fireEvent.scroll(log);
		}
		expect(reads.reduce((total, read) => total + read.mock.calls.length, 0)).toBe(0);
		// Same overall content height can hide a changed prompt position. Detect
		// DOM mutations too, including those queued before the observer callback.
		reads[0]!.mockReturnValue({ top: 1000, height: 20 } as DOMRect);
		anchors[0]!.setAttribute("style", "padding-top: 20px");
		fireEvent.scroll(log);
		expect(reads.every((read) => read.mock.calls.length > 0)).toBe(true);
		const marker = screen.getByRole("scrollbar", { name: "Conversation scrollbar" }).querySelector<HTMLElement>("[data-chat-scroll-marker]");
		expect(Number(marker?.dataset.scrollTarget)).toBe(1660);
	});

	it("opens large histories at the latest turn without mounting offscreen messages", async () => {
		stubVirtualTimelineGeometry();
		const snapshot = chatFixtureLongHistory(250);
		const messages = snapshot.items.filter((item): item is ConversationMessage => item.kind === "message" && item.role === "user");
		messages[0]!.text = "First historical prompt";
		messages.at(-1)!.text = "Latest historical prompt";
		render(<ChatWorkspace snapshot={snapshot} />);
		expect(screen.getByText("Latest historical prompt")).toBeInTheDocument();
		expect(screen.queryByText("First historical prompt")).not.toBeInTheDocument();
		expect(screen.getByRole("log").querySelectorAll("[data-chat-scroll-anchor]").length).toBeLessThan(20);
		await act(async () => { await new Promise((resolve) => setTimeout(resolve, 0)); });
	});

	it("opens at the bottom after measuring very tall latest turns", async () => {
		stubVirtualTimelineGeometry((index) => index >= 98 ? 24000 : 600);
		const snapshot = chatFixtureLongHistory(100);
		const latest = snapshot.items.find((item) => item.kind === "message" && item.role === "user" && item.turnId === "turn-h99") as ConversationMessage;
		latest.text = "Latest tall historical prompt";
		render(<ChatWorkspace snapshot={snapshot} />);
		const log = screen.getByRole("log");
		await waitFor(() => expect(log.scrollTop).toBeGreaterThanOrEqual(log.scrollHeight - log.clientHeight));
		fireEvent.scroll(log);
		expect(screen.getByText("Latest tall historical prompt")).toBeInTheDocument();
		expect(screen.queryByRole("button", { name: "Jump to latest" })).not.toBeInTheDocument();
		await act(async () => { await new Promise((resolve) => setTimeout(resolve, 0)); });
	});

	it("scrolls virtual history, keeps all minimap targets, and returns to the latest turn", async () => {
		stubVirtualTimelineGeometry();
		useUiStore.setState({ inspectorSessions: { "tallpine-long": { isOpen: false, view: "summary" } } });
		const snapshot = chatFixtureLongHistory(100);
		const prompts = snapshot.items.filter((item): item is ConversationMessage => item.kind === "message" && item.role === "user");
		prompts[0]!.text = "Oldest virtual prompt";
		prompts[40]!.text = "Minimap target outside the viewport";
		prompts.at(-1)!.text = "Latest virtual prompt";
		render(<ChatWorkspace snapshot={snapshot} />);
		const log = screen.getByRole("log");
		const markers = screen.getByTestId("chat-conversation-minimap").querySelectorAll("[data-chat-scroll-marker]");
		expect(markers).toHaveLength(100);
		fireEvent.pointerDown(markers[40]!, { pointerId: 1 });
		fireEvent.scroll(log);
		await waitFor(() => expect(screen.getByText("Minimap target outside the viewport")).toBeInTheDocument());
		log.scrollTop = 0;
		fireEvent.scroll(log);
		await waitFor(() => expect(screen.getByText("Oldest virtual prompt")).toBeInTheDocument());
		expect(screen.queryByText("Latest virtual prompt")).not.toBeInTheDocument();
		await userEvent.click(screen.getByRole("button", { name: "Jump to latest" }));
		fireEvent.scroll(log);
		await waitFor(() => expect(screen.getByText("Latest virtual prompt")).toBeInTheDocument());
		expect(screen.queryByText("Oldest virtual prompt")).not.toBeInTheDocument();
	});

	it("preserves the reader when loading older turns enables virtualization", async () => {
		stubVirtualTimelineGeometry();
		const full = chatFixtureLongHistory(25);
		const anchor = full.items.find((item) => item.kind === "message" && item.role === "user" && item.turnId === "turn-h13") as ConversationMessage;
		anchor.text = "Reader at virtualization boundary";
		const olderIds = new Set(full.turns.slice(0, 5).map((turn) => turn.id));
		const initial = { ...full, turns: full.turns.slice(5), items: full.items.filter((item) => !olderIds.has(item.turnId!)) };
		const view = render(<ChatWorkspace snapshot={initial} />);
		const log = screen.getByRole("log");
		log.scrollTop = 4944;
		fireEvent.scroll(log);
		view.rerender(<ChatWorkspace snapshot={full} />);
		fireEvent.scroll(log);
		expect(screen.getByText("Reader at virtualization boundary")).toBeInTheDocument();
		expect(log.scrollTop).toBe(8034);
		await act(async () => { await new Promise((resolve) => setTimeout(resolve, 0)); });
	});

	it("preserves the virtual reading anchor when history is prepended and new output arrives", async () => {
		stubVirtualTimelineGeometry();
		const full = chatFixtureLongHistory(110);
		const anchor = full.items.find((item) => item.kind === "message" && item.role === "user" && item.turnId === "turn-h60") as ConversationMessage;
		anchor.text = "Preserved reader anchor";
		const olderIds = new Set(full.turns.slice(0, 10).map((turn) => turn.id));
		const initial = { ...full, turns: full.turns.slice(10), items: full.items.filter((item) => !olderIds.has(item.turnId!)) };
		const view = render(<ChatWorkspace snapshot={initial} />);
		const log = screen.getByRole("log");
		log.scrollTop = 30900;
		fireEvent.scroll(log);
		const readerRow = () => screen.getByText("Preserved reader anchor").closest<HTMLElement>("[data-chat-scroll-anchor]")!;
		await waitFor(() => expect(readerRow()).toBeInTheDocument());
		const top = readerRow().getBoundingClientRect().top;
		view.rerender(<ChatWorkspace snapshot={full} />);
		fireEvent.scroll(log);
		expect(readerRow().getBoundingClientRect().top).toBe(top);
		const scrollTop = log.scrollTop;
		const update = structuredClone(full);
		const latest = update.items.at(-1) as ConversationMessage;
		latest.text += " New provider output";
		latest.streaming = true;
		latest.revision++;
		update.latestSequence++;
		view.rerender(<ChatWorkspace snapshot={update} />);
		expect(log.scrollTop).toBe(scrollTop);
		expect(readerRow().getBoundingClientRect().top).toBe(top);
		await act(async () => { await new Promise((resolve) => setTimeout(resolve, 0)); });
	});

	it("keeps the visible virtual turn anchored when a row above it grows", async () => {
		stubVirtualTimelineGeometry();
		const originalObserver = window.ResizeObserver;
		const observers: Array<{ targets: Set<Element>; callback: ResizeObserverCallback }> = [];
		class TestResizeObserver {
			targets = new Set<Element>();
			constructor(public callback: ResizeObserverCallback) { observers.push(this); }
			observe(target: Element) { this.targets.add(target); }
			unobserve(target: Element) { this.targets.delete(target); }
			disconnect() { this.targets.clear(); }
		}
		window.ResizeObserver = TestResizeObserver as unknown as typeof ResizeObserver;
		try {
			const snapshot = chatFixtureLongHistory(100);
			const prompt = snapshot.items.find((item) => item.kind === "message" && item.role === "user" && item.turnId === "turn-h30") as ConversationMessage;
			prompt.text = "Reader below growing output";
			render(<ChatWorkspace snapshot={snapshot} />);
			const log = screen.getByRole("log");
			log.scrollTop = 18540;
			fireEvent.scroll(log);
			const reader = () => screen.getByText("Reader below growing output").closest<HTMLElement>("[data-chat-scroll-anchor]")!;
			const top = reader().getBoundingClientRect().top;
			const above = log.querySelector<HTMLElement>('[data-index="28"]')!;
			expect(above).toBeInTheDocument();
			act(() => {
				const entry = { target: above, borderBoxSize: [{ blockSize: 1200, inlineSize: 768 }] } as unknown as ResizeObserverEntry;
				for (const observer of observers) {
					if (observer.targets.has(above)) observer.callback([entry], observer as unknown as ResizeObserver);
				}
			});
			expect(log.scrollTop).toBe(19140);
			expect(reader().getBoundingClientRect().top).toBe(top);
			await act(async () => { await new Promise((resolve) => setTimeout(resolve, 0)); });
		} finally {
			window.ResizeObserver = originalObserver;
		}
	});

	it("does not follow a streaming resize of the latest row while the reader is unpinned", async () => {
		stubVirtualTimelineGeometry((index) => index === 59 ? 120 : 600);
		const originalObserver = window.ResizeObserver;
		const observers: Array<{ targets: Set<Element>; callback: ResizeObserverCallback }> = [];
		class TestResizeObserver {
			targets = new Set<Element>();
			constructor(public callback: ResizeObserverCallback) { observers.push(this); }
			observe(target: Element) { this.targets.add(target); }
			unobserve(target: Element) { this.targets.delete(target); }
			disconnect() { this.targets.clear(); }
		}
		window.ResizeObserver = TestResizeObserver as unknown as typeof ResizeObserver;
		try {
			const snapshot = chatFixtureLongHistory(60);
			const latestTurnId = snapshot.turns.at(-1)!.id;
			snapshot.turns.at(-1)!.state = "running";
			snapshot.items = snapshot.items.filter((item) =>
				item.turnId !== latestTurnId || item.kind === "message",
			);
			const latestAssistant = snapshot.items.findLast(
				(item) => item.kind === "message" && item.role === "assistant" && item.turnId === latestTurnId,
			);
			if (latestAssistant?.kind === "message") latestAssistant.streaming = true;
			render(<ChatWorkspace snapshot={snapshot} />);
			const log = screen.getByRole("log");
			log.scrollTop = log.scrollHeight - log.clientHeight - 150;
			fireEvent.scroll(log);
			await screen.findByRole("button", { name: "Jump to latest" });
			expect(Number.parseFloat(screen.getByTestId("chat-prompt-spacer").style.height)).toBeGreaterThan(150);
			const unpinnedScrollTop = log.scrollTop;
			const latest = log.querySelector<HTMLElement>('[data-index="59"]')!;
			expect(latest).toBeInTheDocument();

			let observedResize = false;
			act(() => {
				const entry = { target: latest, borderBoxSize: [{ blockSize: 900, inlineSize: 768 }] } as unknown as ResizeObserverEntry;
				for (const observer of observers) {
					if (observer.targets.has(latest)) {
						observedResize = true;
						observer.callback([entry], observer as unknown as ResizeObserver);
					}
				}
			});

			expect(observedResize).toBe(true);
			expect(log.scrollTop).toBe(unpinnedScrollTop);
			expect(screen.getByRole("button", { name: "Jump to latest" })).toBeInTheDocument();
			await act(async () => { await new Promise((resolve) => setTimeout(resolve, 0)); });
		} finally {
			window.ResizeObserver = originalObserver;
		}
	});

	it.each([1200, 300])("preserves the spacer and bottom anchor during a disclosure resize to %ipx", async (height) => {
		stubVirtualTimelineGeometry();
		const originalObserver = window.ResizeObserver;
		const observers: TestResizeObserver[] = [];
		class TestResizeObserver {
			targets = new Set<Element>();
			constructor(public callback: ResizeObserverCallback) { observers.push(this); }
			observe(target: Element) { this.targets.add(target); }
			unobserve(target: Element) { this.targets.delete(target); }
			disconnect() { this.targets.clear(); }
		}
		window.ResizeObserver = TestResizeObserver as unknown as typeof ResizeObserver;
		try {
			render(<ChatWorkspace snapshot={chatFixtureLongHistory(100)} />);
			const log = screen.getByRole("log");
			const spacer = screen.getByTestId("chat-prompt-spacer");
			log.scrollTop = log.scrollHeight - log.clientHeight;
			fireEvent.scroll(log);
			const initialSpacer = spacer.style.height;
			const initialScrollTop = log.scrollTop;
			const latest = log.querySelector<HTMLElement>('[data-index="99"]')!;
			expect(latest).toBeInTheDocument();
			// A disclosure changes row geometry without a new conversation snapshot.
			act(() => {
				const entry = { target: latest, borderBoxSize: [{ blockSize: height, inlineSize: 768 }] } as unknown as ResizeObserverEntry;
				for (const observer of observers) {
					if (observer.targets.has(latest)) observer.callback([entry], observer as unknown as ResizeObserver);
				}
			});
			expect(spacer.style.height).toBe(initialSpacer);
			// Keep the virtualizer's size compensation without an extra forced pin.
			expect(log.scrollTop).toBe(initialScrollTop + height - 600);
			await act(async () => { await new Promise((resolve) => setTimeout(resolve, 0)); });
		} finally {
			window.ResizeObserver = originalObserver;
		}
	});

	it("does not recommit the conversation timeline when the inspector toggles", async () => {
		useUiStore.setState({
			inspectorSessions: { "tallpine-long": { isOpen: false, view: "summary" } },
		});
		const commits: number[] = [];
		render(
			<Profiler id="chat-workspace" onRender={() => commits.push(1)}>
				<ChatWorkspace snapshot={chatFixtureLongHistory(250)} />
			</Profiler>,
		);
		await act(async () => {
			await new Promise((resolve) => setTimeout(resolve, 0));
		});
		commits.length = 0;

		act(() => useUiStore.getState().setInspectorOpen("tallpine-long", true));

		expect(commits).toHaveLength(0);
	});

	it("keeps a turn as one block, positioned by its first item", () => {
		// The fixture's automation relay carries sequence 8, in the middle of turn-2's
		// items. Reading strictly by sequence would split turn-2 around it; the rule is
		// that a turn takes the position of its first item and stays contiguous.
		render(<ChatWorkspace snapshot={chatFixture} />);
		const log = screen.getByRole("log");
		const text = log.textContent ?? "";
		const question = text.indexOf("Run the backend tests");
		const answer = text.indexOf("Tests are still running");
		const relay = text.indexOf("Checks failed on the base branch");

		expect(question).toBeGreaterThan(-1);
		expect(answer).toBeGreaterThan(question);
		expect(relay).toBeGreaterThan(answer);

		const relayCard = screen.getByText(/Checks failed on the base branch/).closest(".cursor-chat-origin-message");
		expect(relayCard).toHaveClass("border-l-logo-accent/60");
		expect(relayCard?.querySelector("svg")).toHaveClass("text-logo-accent");
	});

	it("offers Jump to latest only once the reader has scrolled away from the bottom", async () => {
		const user = userEvent.setup();
		render(<ChatWorkspace snapshot={chatFixtureLongHistory(8)} />);
		const log = screen.getByRole("log");

		expect(screen.queryByRole("button", { name: /jump to latest/i })).not.toBeInTheDocument();

		stubGeometry(log, {
			scrollHeight: 4000,
			clientHeight: 800,
			scrollTop: 100,
		});
		log.dispatchEvent(new Event("scroll"));
		const jump = await screen.findByRole("button", {
			name: /jump to latest/i,
		});
		expect(jump).toHaveAttribute("title", "Jump to latest");
		expect(jump).not.toHaveTextContent("Jump to latest");
		expect(jump).toHaveClass("rounded-full", "size-12", "bg-raised", "dark:bg-raised");
		expect(jump).not.toHaveClass("dark:bg-transparent");
		expect(jump).not.toHaveClass("dark:hover:bg-input/30");

		// Taking the jump re-arms following, so the control retires itself.
		await user.click(jump);
		expect(log.scrollTop).toBe(4000);
		await waitFor(() =>
			expect(screen.queryByRole("button", { name: /jump to latest/i })).not.toBeInTheDocument(),
		);
	});

	it("does not yank a reader who scrolled up when the next poll arrives", async () => {
		const snapshot = chatFixtureLongHistory(8);
		const { rerender } = render(<ChatWorkspace snapshot={snapshot} />);
		const log = screen.getByRole("log");

		stubGeometry(log, {
			scrollHeight: 4000,
			clientHeight: 800,
			scrollTop: 1200,
		});
		log.dispatchEvent(new Event("scroll"));
		await screen.findByRole("button", { name: /jump to latest/i });

		rerender(<ChatWorkspace snapshot={{ ...poll(snapshot), latestSequence: 999 }} />);
		expect(log.scrollTop).toBe(1200);
	});

	it("follows new output while the reader is already at the bottom", () => {
		const snapshot = chatFixtureLongHistory(8);
		const { rerender } = render(<ChatWorkspace snapshot={snapshot} />);
		const log = screen.getByRole("log");
		stubGeometry(log, {
			scrollHeight: 4000,
			clientHeight: 800,
			scrollTop: 0,
		});

		rerender(<ChatWorkspace snapshot={{ ...poll(snapshot), latestSequence: 999 }} />);
		expect(log.scrollTop).toBe(4000);
	});

	it("keeps a trailing spacer so a dropped prompt can sit near the top", async () => {
		const snapshot = chatFixtureSettled;
		const { rerender } = render(<ChatWorkspace snapshot={snapshot} />);
		const log = screen.getByRole("log");
		const spacer = screen.getByTestId("chat-prompt-spacer");
		const anchors = log.querySelectorAll<HTMLElement>("[data-chat-scroll-anchor]");
		const anchor = anchors[anchors.length - 1];
		expect(anchor).toBeTruthy();

		const contentHeight = 240;
		Object.defineProperty(spacer, "offsetHeight", {
			configurable: true,
			get: () => Number.parseFloat(spacer.style.height || "0") || 0,
		});
		Object.defineProperty(log, "clientHeight", {
			configurable: true,
			value: 800,
		});
		Object.defineProperty(log, "scrollHeight", {
			configurable: true,
			get: () => contentHeight + (Number.parseFloat(spacer.style.height || "0") || 0),
		});
		Object.defineProperty(log, "scrollTop", {
			configurable: true,
			writable: true,
			value: 0,
		});
		log.getBoundingClientRect = () =>
			({
				x: 0,
				y: 0,
				top: 0,
				left: 0,
				bottom: 800,
				right: 480,
				width: 480,
				height: 800,
				toJSON() {
					return this;
				},
			}) as DOMRect;
		anchor!.getBoundingClientRect = () =>
			({
				x: 0,
				y: 48,
				top: 48,
				left: 0,
				bottom: 96,
				right: 480,
				width: 480,
				height: 48,
				toJSON() {
					return this;
				},
			}) as DOMRect;

		await act(async () => {
			rerender(
				<ChatWorkspace
					snapshot={{
						...snapshot,
						latestSequence: snapshot.latestSequence + 1,
					}}
				/>,
			);
		});

		expect(Number.parseFloat(spacer.style.height)).toBe(
			promptSpacerHeight({
				viewportHeight: 800,
				contentHeightWithoutSpacer: contentHeight,
				anchorOffset: 48,
				topInset: promptTopInset(800),
			}),
		);
		expect(log.scrollTop).toBe(log.scrollHeight);
	});

	it("survives a poll without disturbing what the reader opened", async () => {
		const user = userEvent.setup();
		const snapshot = chatFixtureLongHistory(3);
		const { rerender } = render(<ChatWorkspace snapshot={snapshot} />);

		// A run of tool calls is collapsed; opening one is local state that a poll must
		// not reset, which is what remounting the subtree on every refetch would do.
		const run = screen.getAllByRole("button", { expanded: false })[0]!;
		await user.click(run);
		expect(run).toHaveAttribute("aria-expanded", "true");

		rerender(<ChatWorkspace snapshot={poll(snapshot)} />);
		expect(run).toHaveAttribute("aria-expanded", "true");
	});

	it("preserves an expanded activity disclosure after its virtual row unmounts", async () => {
		const user = userEvent.setup();
		stubVirtualTimelineGeometry();
		const snapshot = chatFixtureLongHistory(60);
		const view = render(<ChatWorkspace snapshot={snapshot} />);
		const log = screen.getByRole("log");
		const jumpTo = async (index: number) => {
			log.scrollTop = index * 636;
			fireEvent.scroll(log);
			await waitFor(() => expect(log.querySelector(`[data-index="${index}"]`)).toBeInTheDocument());
		};

		await jumpTo(20);
		const turn = log.querySelector<HTMLElement>('[data-index="20"]')!;
		// The settled turn's first disclosure is its Worked accordion, held above the virtualizer too.
		const disclosure = within(turn).getAllByRole("button", { expanded: false })[0]!;
		await user.click(disclosure);
		expect(disclosure).toHaveAttribute("aria-expanded", "true");

		await jumpTo(50);
		await waitFor(() => expect(log.querySelector('[data-index="20"]')).not.toBeInTheDocument());
		await jumpTo(20);
		const returnedDisclosure = within(log.querySelector<HTMLElement>('[data-index="20"]')!)
			.getAllByRole("button", { expanded: true })[0]!;
		expect(returnedDisclosure).toHaveAttribute("aria-expanded", "true");
		view.unmount();
	});
});
