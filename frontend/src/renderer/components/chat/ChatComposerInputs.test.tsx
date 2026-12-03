import { render, SKILLS, FILES, renderComposer, typeInComposer, composerWireText } from "./ChatComposer.test.setup";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import {
	describe,
	expect,
	it,
	vi,
} from "vitest";
import { ChatComposer } from "./ChatComposer";
import { placeLexicalCaret, typeAndPressInLexicalEditor } from "../../test/lexical";


describe("slash commands", () => {
	it("opens the skill menu on a leading slash", async () => {
		const { field } = renderComposer({ skills: SKILLS });
		await typeInComposer(field, "/");
		expect(screen.getByRole("listbox")).toBeTruthy();
		expect(screen.getAllByRole("option")).toHaveLength(3);
	});

	it("hides the generic agent source and keeps the Tallpine source label", async () => {
		const { field } = renderComposer({
			skills: [
				{ name: "built-in", displayName: "built-in", source: "agent" },
				{ name: "compact", displayName: "compact", source: "ao" },
			],
		});
		await typeInComposer(field, "/");

		expect(screen.queryByText("agent", { exact: true })).toBeNull();
		expect(screen.getByText("Tallpine", { exact: true })).toBeInTheDocument();
	});

	it("filters as the user types", async () => {
		const { field } = renderComposer({ skills: SKILLS });
		await typeInComposer(field, "/rev");
		const options = screen.getAllByRole("option");
		expect(options).toHaveLength(2);
		// The prefix match leads; the mid-name match follows.
		expect(options[0]?.textContent).toContain("/review");
	});

	// The whole point of gating on the provider's answer: with nothing to offer,
	// the menu must not appear and the slash must behave like a character.
	it("leaves the slash an ordinary character when the provider reported no skills", async () => {
		const { onSend, field } = renderComposer({ skills: [] });
		await typeInComposer(field, "/rev");
		expect(screen.queryByRole("listbox")).toBeNull();
		expect(field.textContent).toBe("/rev");
		// And Enter still sends, rather than being consumed by a menu that is not there.
		await userEvent.keyboard("{Enter}");
		expect(onSend).toHaveBeenCalledWith("/rev");
	});

	it("opens on a slash after existing text", async () => {
		const { field } = renderComposer({ skills: SKILLS });
		await typeInComposer(field, "look here /rev");
		expect(screen.getByRole("listbox")).toBeInTheDocument();
		expect(screen.getByRole("option", { name: /\/review/ })).toBeInTheDocument();
	});

	it("moves the highlight with the arrow keys and wraps", async () => {
		const { field } = renderComposer({ skills: SKILLS });
		await typeInComposer(field, "/");

		const selected = () =>
			screen.getAllByRole("option").findIndex((node) => node.getAttribute("aria-selected") === "true");
		expect(selected()).toBe(0);
		await userEvent.keyboard("{ArrowDown}");
		expect(selected()).toBe(1);
		await userEvent.keyboard("{ArrowUp}{ArrowUp}");
		expect(selected()).toBe(2);
	});

	it("does not let mouse movement change keyboard selection", async () => {
		const { field } = renderComposer({ skills: SKILLS });
		await typeInComposer(field, "/");
		await userEvent.keyboard("{ArrowDown}");
		fireEvent.mouseEnter(screen.getAllByRole("option")[0]!);

		const selected = screen
			.getAllByRole("option")
			.findIndex((node) => node.getAttribute("aria-selected") === "true");
		expect(selected).toBe(1);
	});

	it("returns to the first result when the search changes", async () => {
		const { field } = renderComposer({ skills: SKILLS });
		await typeInComposer(field, "/");
		await userEvent.keyboard("{ArrowDown}{ArrowDown}");
		await typeInComposer(field, "r");

		const selected = screen
			.getAllByRole("option")
			.findIndex((node) => node.getAttribute("aria-selected") === "true");
		expect(selected).toBe(0);
	});

	it("does not force-scroll when filtering keeps the visible first result selected", async () => {
		const scrollIntoView = vi.spyOn(Element.prototype, "scrollIntoView");
		const { field } = renderComposer({ skills: SKILLS });
		await typeInComposer(field, "/");
		scrollIntoView.mockClear();
		await typeInComposer(field, "r");

		expect(scrollIntoView).not.toHaveBeenCalled();
		scrollIntoView.mockRestore();
	});

	it("inserts the highlighted skill on Enter instead of sending", async () => {
		const { onSend, field } = renderComposer({ skills: SKILLS });
		await typeInComposer(field, "/rev");
		await userEvent.keyboard("{Enter}");

		expect(onSend).not.toHaveBeenCalled();
		const token = field.querySelector('[data-composer-token="skill"]');
		expect(token).toHaveTextContent("/review");
		expect(token).toHaveClass("text-logo-accent");
		expect(token).not.toHaveClass("text-accent");
		expect(field.textContent).toBe("/review ");
		// The trigger is finished, so the menu closes rather than re-filtering what was
		// just inserted.
		expect(screen.queryByRole("listbox")).toBeNull();
	});

	it("inserts instead of sending when Enter follows typing before React rerenders", async () => {
		const { onSend, field } = renderComposer({ skills: SKILLS });
		await typeAndPressInLexicalEditor(field, "/rev", "Enter");

		expect(onSend).not.toHaveBeenCalled();
		await waitFor(() => {
			expect(field.querySelector('[data-composer-token="skill"]')).toHaveTextContent("/review");
		});
		expect(field.querySelectorAll('[data-composer-token="skill"]')).toHaveLength(1);
	});

	it("does not complete or send when Enter confirms IME composition", async () => {
		const { onSend, field } = renderComposer({ skills: SKILLS });
		await typeInComposer(field, "/rev");
		fireEvent.keyDown(field, { key: "Enter", isComposing: true });

		expect(onSend).not.toHaveBeenCalled();
		expect(field.querySelector('[data-composer-token="skill"]')).toBeNull();
	});

	it("does not auto-complete an exact skill during IME composition", async () => {
		const onSend = vi.fn();
		const view = render(<ChatComposer onSend={onSend} skills={[]} />);
		const field = screen.getByLabelText("Message the agent");
		await typeInComposer(field, "/ship");
		fireEvent.compositionStart(field);
		view.rerender(<ChatComposer onSend={onSend} skills={SKILLS} />);

		expect(field.querySelector('[data-composer-token="skill"]')).toBeNull();
		fireEvent.compositionEnd(field);

		await waitFor(() => {
			expect(field.querySelector('[data-composer-token="skill"]')).toHaveTextContent("/ship");
		});
	});

	it("keeps Shift+Enter as a newline while the skill menu is open", async () => {
		const { onSend, field } = renderComposer({ skills: SKILLS });
		await typeInComposer(field, "/rev");
		await userEvent.keyboard("{Shift>}{Enter}{/Shift}");

		expect(onSend).not.toHaveBeenCalled();
		expect(field.querySelector('[data-composer-token="skill"]')).toBeNull();
		expect(composerWireText(field)).toBe("/rev\n");
	});

	it("turns a fully typed unambiguous skill into a chip and closes the menu", async () => {
		const { field } = renderComposer({ skills: SKILLS });
		await typeInComposer(field, "/ship");

		await waitFor(() => {
			expect(field.querySelector('[data-composer-token="skill"]')).toHaveTextContent("/ship");
		});
		expect(screen.queryByRole("listbox")).toBeNull();
	});

	it("keeps an exact skill editable when it prefixes another skill", async () => {
		const { field } = renderComposer({
			skills: [
				{ name: "review", displayName: "review", source: "user" },
				{ name: "review-pr", displayName: "review-pr", source: "user" },
			],
		});
		await typeInComposer(field, "/review");

		expect(field.querySelector('[data-composer-token="skill"]')).toBeNull();
		expect(screen.getByRole("listbox")).toBeInTheDocument();
		await typeInComposer(field, "-pr");
		await waitFor(() => {
			expect(field.querySelector('[data-composer-token="skill"]')).toHaveTextContent("/review-pr");
		});
	});

	it("does not duplicate existing whitespace after an accepted completion", async () => {
		const { field } = renderComposer({ skills: SKILLS });
		await typeInComposer(field, "/rev x");
		await placeLexicalCaret(field, 4);
		await userEvent.keyboard("{Enter}");

		expect(composerWireText(field)).toBe("/review x");
	});

	it("sends a skill chip as its plain slash command", async () => {
		const { onSend, field } = renderComposer({ skills: SKILLS });
		await typeInComposer(field, "/rev");
		await userEvent.keyboard("{Enter}{Enter}");

		expect(onSend).toHaveBeenCalledWith("/review");
	});

	it("inserts on Tab as well", async () => {
		const { field } = renderComposer({ skills: SKILLS });
		await typeInComposer(field, "/ship");
		await userEvent.keyboard("{Tab}");
		expect(field.querySelector('[data-composer-token="skill"]')).toHaveTextContent("/ship");
		expect(field.textContent).toBe("/ship ");
	});

	it("closes on Escape and leaves the typed text alone", async () => {
		const { field } = renderComposer({ skills: SKILLS });
		await typeInComposer(field, "/rev");
		await userEvent.keyboard("{Escape}");
		expect(screen.queryByRole("listbox")).toBeNull();
		expect(field.textContent).toBe("/rev");
	});

	// After a dismissal the composer must behave like a plain field again, or Enter
	// would appear to do nothing.
	it("sends on Enter after the menu was dismissed", async () => {
		const { onSend, field } = renderComposer({ skills: SKILLS });
		await typeInComposer(field, "/rev");
		await userEvent.keyboard("{Escape}");
		await userEvent.keyboard("{Enter}");
		expect(onSend).toHaveBeenCalledWith("/rev");
	});

	it("selects with the mouse", async () => {
		const { field } = renderComposer({ skills: SKILLS });
		await typeInComposer(field, "/");
		await userEvent.click(screen.getByText("/ship"));
		expect(field.querySelector('[data-composer-token="skill"]')).toHaveTextContent("/ship");
	});
});

/* ---- file mentions ------------------------------------------------------- */

describe("file mentions", () => {
	it("opens the file menu on an at-sign", async () => {
		const { field } = renderComposer({ filePaths: FILES });
		await typeInComposer(field, "@chat");
		const options = screen.getAllByRole("option");
		// Both files whose name starts with "chat" match; neither AGENTS.md does.
		expect(options).toHaveLength(2);
		// The row reads as a file name plus where it lives, not as one long path.
		expect(options[0]?.textContent).toContain("chat.go");
		expect(options[0]?.textContent).toContain("backend/internal/ports");
	});

	// The label is a name; what the agent has to resolve is the whole path.
	it("inserts the full path, without the sigil", async () => {
		const { field } = renderComposer({ filePaths: FILES });
		await typeInComposer(field, "look at @ChatComposer");
		await userEvent.keyboard("{Enter}");
		const token = field.querySelector('[data-composer-token="file"]');
		expect(token).toHaveTextContent("ChatComposer.tsx");
		expect(token).toHaveAttribute(
			"data-value",
			"frontend/src/renderer/components/chat/ChatComposer.tsx",
		);
	});

	it("inserts a file instead of sending when Enter follows typing before React rerenders", async () => {
		const { onSend, field } = renderComposer({ filePaths: FILES });
		await typeAndPressInLexicalEditor(field, "@chat", "Enter");

		expect(onSend).not.toHaveBeenCalled();
		await waitFor(() => {
			expect(field.querySelector('[data-composer-token="file"]')).toHaveAttribute(
				"data-value",
				"backend/internal/ports/chat.go",
			);
		});
		expect(field.querySelectorAll('[data-composer-token="file"]')).toHaveLength(1);
	});

	it("keeps Shift+Enter as a newline while the file menu is open", async () => {
		const { onSend, field } = renderComposer({ filePaths: FILES });
		await typeInComposer(field, "@chat");
		await userEvent.keyboard("{Shift>}{Enter}{/Shift}");

		expect(onSend).not.toHaveBeenCalled();
		expect(field.querySelector('[data-composer-token="file"]')).toBeNull();
		expect(composerWireText(field)).toBe("@chat\n");
	});

	it("sends the inserted path verbatim", async () => {
		const { onSend, field } = renderComposer({ filePaths: FILES });
		await typeInComposer(field, "@chat.go");
		await userEvent.keyboard("{Enter}");
		await userEvent.keyboard("{Enter}");
		expect(onSend).toHaveBeenCalledWith("backend/internal/ports/chat.go");
	});

	it("quotes a completed path containing spaces in the agent-facing text", async () => {
		const { onSend, field } = renderComposer({ filePaths: ["docs/product notes.md"] });
		await typeInComposer(field, "read @notes");
		await userEvent.keyboard("{Enter}{Enter}");

		expect(field.querySelector('[data-composer-token="file"]')).not.toBeInTheDocument();
		expect(onSend).toHaveBeenCalledWith('read "docs/product notes.md"');
	});

	it("leaves the at-sign ordinary when there are no paths", async () => {
		const { field } = renderComposer({ filePaths: [] });
		await typeInComposer(field, "@chat");
		expect(screen.queryByRole("listbox")).toBeNull();
		expect(field.textContent).toBe("@chat");
	});

	it("says so when the worktree list was capped", async () => {
		const { field } = renderComposer({ filePaths: FILES, filePathsTruncated: true });
		await typeInComposer(field, "@chat");
		expect(screen.getByText(/Showing part of a large worktree/)).toBeTruthy();
	});
});

/* ---- disabled and busy states ------------------------------------------- */
