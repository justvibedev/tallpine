// The setup module registers vi.mock calls, so it must be imported before ChatWorkspace.
import {
	cleanupChatWorkspaceTest,
	resetChatWorkspaceMocks,
} from "./ChatWorkspace.test.setup";
import { afterEach, beforeEach, vi } from "vitest";

let restoreTimelineGeometry: (() => void) | undefined;

/** Emulate browser geometry and scroll range without mocking the virtualizer. */
export function stubVirtualTimelineGeometry(rowHeight: (index: number) => number = () => 600) {
	const bounds = HTMLElement.prototype.getBoundingClientRect;
	const height = Object.getOwnPropertyDescriptor(Element.prototype, "clientHeight")!.get!;
	const scrollHeight = Object.getOwnPropertyDescriptor(Element.prototype, "scrollHeight")!.get!;
	const offsetHeight = Object.getOwnPropertyDescriptor(HTMLElement.prototype, "offsetHeight")!.get!;
	const spies = [
		vi.spyOn(HTMLElement.prototype, "getBoundingClientRect").mockImplementation(function (this: HTMLElement) {
			if (this.hasAttribute("data-index")) {
				const log = this.closest<HTMLElement>('[role="log"]');
				const offset = this.style.transform
					? Number(this.style.transform.match(/translateY\(([-\d.]+)px\)/)?.[1] ?? 0)
					: Number(this.dataset.index) * 618;
				return { ...bounds.call(this), top: 20 + offset - (log?.scrollTop ?? 0), height: rowHeight(Number(this.dataset.index)), width: 768 } as DOMRect;
			}
			if (this.classList.contains("relative") && this.style.height) {
				const log = this.closest<HTMLElement>('[role="log"]');
				return { ...bounds.call(this), top: 20 - (log?.scrollTop ?? 0), height: Number.parseFloat(this.style.height), width: 768 } as DOMRect;
			}
			return bounds.call(this);
		}),
		vi.spyOn(Element.prototype, "clientHeight", "get").mockImplementation(function (this: Element) {
			return this.getAttribute("role") === "log" ? 800 : height.call(this);
		}),
		vi.spyOn(Element.prototype, "scrollHeight", "get").mockImplementation(function (this: Element) {
			if (this.getAttribute("role") !== "log") return scrollHeight.call(this);
			const virtual = this.querySelector<HTMLElement>('.relative[style*="height"]');
			const legacyHeight = virtual ? 0 : this.querySelectorAll("[data-chat-scroll-anchor]").length * 618;
			return 20 + legacyHeight + Array.from(this.querySelectorAll<HTMLElement>('[style*="height"]'))
				.reduce((sum, node) => sum + (Number.parseFloat(node.style.height) || 0), 0);
		}),
		vi.spyOn(HTMLElement.prototype, "offsetHeight", "get").mockImplementation(function (this: HTMLElement) {
			return this.hasAttribute("data-index") ? rowHeight(Number(this.dataset.index)) : Number.parseFloat(this.style.height) || offsetHeight.call(this);
		}),
	];
	restoreTimelineGeometry = () => spies.forEach((spy) => spy.mockRestore());
}

beforeEach(resetChatWorkspaceMocks);

afterEach(async () => {
	restoreTimelineGeometry?.();
	restoreTimelineGeometry = undefined;
	await cleanupChatWorkspaceTest();
});
