import { fireEvent, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import type { ChatConfigOption } from "@tallpine/shared/chat/conversation-snapshot";
import { TurnSettingsBar } from "./TurnSettingsBar";
import { OPTIONS } from "./TurnSettingsBar.test.options";

// The agent picker is tested on its own; here only the permission control matters.
vi.mock("./AgentSwitchPicker", async (original) => ({ ...await original<typeof import("./AgentSwitchPicker")>(), AgentModelPicker: () => null }));
describe.each(["native", "ACP submenu", "ACP standalone"] as const)("%s model search", (path) => {
	function setup(count = 100) {
		const user = userEvent.setup();
		const onChange = vi.fn();
		const onComposerClick = vi.fn();
		const models = Array.from({ length: count }, (_, index) => ({
			id: `provider-${index % 2}/model-${index}`,
			displayName: `Model ${index}`,
			default: index === 0,
			efforts: ["high"],
		}));
		const modelOption: ChatConfigOption = {
			id: "model",
			name: "Model",
			category: "model",
			type: "select",
			currentValue: models[0].id,
			choices: models.map((model, index) => ({
				value: model.id,
				name: model.displayName,
				group: `provider-${index % 2}`,
				groupName: `Provider ${index % 2}`,
			})),
		};
		render(
			<div onClick={onComposerClick}>
				<TurnSettingsBar
					models={path === "native" ? models : []}
					settings={{ model: models[0].id, reasoningEffort: "high", approvalMode: "accept-edits" }}
					onChange={path === "native" ? onChange : undefined}
					configOptions={path === "native" ? undefined : path === "ACP submenu" ? [modelOption, OPTIONS[1]] : [modelOption]}
					onChangeConfigOption={path === "native" ? undefined : onChange}
				/>
			</div>,
		);
		const open = async () => {
			const trigger = screen.getByRole("button", {
				name: path === "ACP standalone" ? "Model" : "Model and reasoning effort for the next turn",
				hidden: true,
			});
			// A chosen model closes only its submenu, so the parent menu may still be open.
			const alreadyOpen = trigger.getAttribute("aria-expanded") === "true";
			if (!alreadyOpen) await user.click(trigger);
			if (path !== "ACP standalone") await user.keyboard(alreadyOpen ? "{ArrowRight}" : "{ArrowDown}{ArrowRight}");
		};
		return { user, onChange, onComposerClick, open };
	}

	it.each([9, 10])("shows search only for catalogs with at least 10 models (%i)", async (count) => {
		const { open } = setup(count);
		await open();
		expect(screen.getAllByRole("menuitemradio")).toHaveLength(count);
		if (count === 10) {
			expect(screen.getByRole("searchbox", { name: "Search models" })).toBeInTheDocument();
			expect(screen.queryByText("Showing 10 of 10 matching models", { exact: true })).not.toBeInTheDocument();
		} else {
			expect(screen.queryByRole("searchbox")).not.toBeInTheDocument();
		}
	});

	it("searches the full catalog by model name and preserves selection semantics", async () => {
		const { user, onChange, onComposerClick, open } = setup();
		await open();
		expect(screen.getAllByRole("menuitemradio")).toHaveLength(100);
		expect(screen.getByRole("menuitemradio", { name: "Model 0" })).toHaveAttribute("aria-checked", "true");
		const search = screen.getByRole("searchbox", { name: "Search models" });
		onComposerClick.mockClear();
		await user.type(search, "  MODEL 99  ");
		expect(search).toHaveFocus();
		expect(onComposerClick).not.toHaveBeenCalled();
		expect(screen.getAllByRole("menuitemradio")).toHaveLength(1);
		await user.click(screen.getByRole("menuitemradio", { name: "Model 99" }));
		if (path === "native") {
			expect(onChange).toHaveBeenCalledWith({ model: "provider-1/model-99", reasoningEffort: undefined, approvalMode: "accept-edits" });
		} else {
			expect(onChange).toHaveBeenCalledWith("model", { value: "provider-1/model-99" });
		}
		expect(screen.queryByRole("searchbox")).not.toBeInTheDocument();
		await open();
		expect(screen.getByRole("searchbox")).toHaveValue("");
		expect(screen.getAllByRole("menuitemradio")).toHaveLength(100);
	});

	it("matches model names and supports keyboard selection", async () => {
		const { user, onChange, open } = setup();
		await open();
		if (path === "ACP standalone") {
			await user.keyboard("{Escape}{Enter}");
		}
		const search = screen.getByRole("searchbox", { name: "Search models" });
		expect(search).toHaveFocus();
		await user.keyboard("Model 99");
		expect(search).toHaveValue("Model 99");
		expect(screen.getAllByRole("menuitemradio")).toHaveLength(1);
		expect(screen.getByRole("menuitemradio", { name: "Model 99" })).toHaveAttribute(
			"data-search-active",
			"true",
		);
		await user.keyboard("{Enter}");
		expect(onChange).toHaveBeenCalledOnce();
	});

	it("does not change models when Enter is pressed before searching", async () => {
		const { user, onChange, open } = setup();
		await open();
		if (path === "ACP standalone") {
			await user.keyboard("{Escape}{Enter}");
		}
		const search = screen.getByRole("searchbox", { name: "Search models" });
		expect(search).toHaveFocus();
		await user.keyboard("{Enter}");
		expect(onChange).not.toHaveBeenCalled();
	});

	it.each(["ArrowUp", "Shift+Tab"])("returns to the query with %s so it can be refined", async (key) => {
		const { user, open } = setup();
		await open();
		const search = screen.getByRole("searchbox", { name: "Search models" });
		await user.type(search, "Model");
		const results = screen.getAllByRole("menuitemradio");
		await user.keyboard("{ArrowDown}{ArrowDown}");
		expect(results[1]).toHaveFocus();
		if (key === "ArrowUp") {
			await user.keyboard("{ArrowUp}");
			expect(results[0]).toHaveFocus();
			await user.keyboard("{ArrowUp}");
		} else {
			await user.tab({ shift: true });
		}
		expect(search).toHaveFocus();
		expect(search).toHaveValue("Model");
		await user.keyboard(" 99");
		expect(search).toHaveValue("Model 99");
		expect(screen.getAllByRole("menuitemradio")).toHaveLength(1);
		await user.keyboard("{ArrowDown}");
		expect(screen.getByRole("menuitemradio", { name: "Model 99" })).toHaveFocus();
	});

	it("narrows the query when typing on a focused result instead of jumping rows", async () => {
		const { user, open } = setup();
		await open();
		const search = screen.getByRole("searchbox", { name: "Search models" });
		await user.type(search, "Model 9");
		await user.keyboard("{ArrowDown}");
		expect(screen.getAllByRole("menuitemradio")[0]).toHaveFocus();
		await user.keyboard("9");
		expect(search).toHaveFocus();
		expect(search).toHaveValue("Model 99");
		expect(screen.getAllByRole("menuitemradio")).toHaveLength(1);
	});

	it("routes Backspace from a focused result back to the search query", async () => {
		const { user, open } = setup();
		await open();
		const search = screen.getByRole("searchbox", { name: "Search models" });
		await user.type(search, "Model 99");
		await user.keyboard("{ArrowDown}{Backspace}");
		expect(search).toHaveFocus();
		expect(search).toHaveValue("Model 9");
	});

	it("keeps Space as the select key on a focused result", async () => {
		const { user, onChange, open } = setup();
		await open();
		const search = screen.getByRole("searchbox", { name: "Search models" });
		await user.type(search, "Model 99");
		await user.keyboard("{ArrowDown}");
		expect(screen.getByRole("menuitemradio", { name: "Model 99" })).toHaveFocus();
		await user.keyboard(" ");
		expect(onChange).toHaveBeenCalledOnce();
		expect(screen.queryByRole("searchbox")).not.toBeInTheDocument();
	});

	it.each(["ArrowUp", "ArrowDown"])("keeps %s available for input-method candidate selection", async (key) => {
		const { user, onChange, open } = setup();
		await open();
		const search = screen.getByRole("searchbox", { name: "Search models" });
		await user.click(search);
		fireEvent.compositionStart(search);
		expect(fireEvent.keyDown(search, { key, isComposing: true })).toBe(true);
		expect(search).toHaveFocus();
		expect(onChange).not.toHaveBeenCalled();
		fireEvent.compositionEnd(search);
		await user.keyboard("{ArrowDown}");
		expect(screen.getByRole("menuitemradio", { name: "Model 0" })).toHaveFocus();
	});

	it("filters models and restores all models after clearing or dismissing search", async () => {
		const { user, open } = setup(12);
		await open();
		const search = screen.getByRole("searchbox", { name: "Search models" });
		await user.click(search); await user.paste("Model 11");
		expect(screen.getAllByRole("menuitemradio")).toHaveLength(1);
		expect(screen.queryByRole("menuitemradio", { name: "Model 0" })).not.toBeInTheDocument();
		if (path !== "native") expect(screen.getByText("Provider 1")).toBeInTheDocument();
		await user.clear(search);
		expect(screen.getAllByRole("menuitemradio")).toHaveLength(12);
		await user.paste("zzzz-no-such-model");
		expect(screen.getByText("No matching models.")).toBeInTheDocument();
		expect(screen.queryByRole("menuitemradio")).not.toBeInTheDocument();
		await user.keyboard("{Escape}");
		expect(screen.queryByRole("searchbox")).not.toBeInTheDocument();
		await open();
		expect(screen.getByRole("searchbox")).toHaveValue("");
		expect(screen.getAllByRole("menuitemradio")).toHaveLength(12);
	});
});

it.each(["native", "ACP config"] as const)(
	"omits the repeated Claude prefix from %s chat model labels",
	async (source) => {
		const user = userEvent.setup();
		const models = [
			{ id: "claude-sonnet-4-5", displayName: "Claude Sonnet 4.5", default: true },
			{ id: "claude-opus-4-7", displayName: "Claude Opus 4.7", default: false },
		];
		const configOption: ChatConfigOption = {
			id: "model",
			name: "Model",
			category: "model",
			type: "select",
			currentValue: models[0].id,
			choices: models.map((model) => ({ value: model.id, name: model.displayName })),
		};
		render(
			<TurnSettingsBar
				harness="claude-code"
				models={source === "native" ? models : []}
				settings={{ model: models[0].id }}
				onChange={source === "native" ? vi.fn() : undefined}
				configOptions={source === "ACP config" ? [configOption] : undefined}
				onChangeConfigOption={source === "ACP config" ? vi.fn() : undefined}
			/>,
		);

		const picker = screen.getByRole("button", {
			name: source === "native" ? "Model and reasoning effort for the next turn" : "Model",
		});
		expect(picker).toHaveTextContent("Sonnet 4.5");
		expect(picker).not.toHaveTextContent("Claude");
		await user.click(picker);
		if (source === "native") await user.keyboard("{ArrowDown}{ArrowRight}");
		expect(screen.getByRole("menuitemradio", { name: "Sonnet 4.5" })).toBeInTheDocument();
		expect(screen.getByRole("menuitemradio", { name: "Opus 4.7" })).toBeInTheDocument();
		expect(screen.queryByText(/^Claude /)).not.toBeInTheDocument();
	},
);

it("keeps the Claude model menu open when expanding Other models, without an agent-model row", async () => {
	const user = userEvent.setup();
	const choices = [
		{ value: "default", name: "Default (recommended)", description: "Sonnet 5.5" },
		{ value: "claude-fable-5-1", name: "Fable 5.1" },
		{ value: "claude-opus-5-5", name: "Opus 5.5" },
		{ value: "claude-sonnet-5-5", name: "Sonnet 5.5" },
		{ value: "claude-haiku-4-5", name: "Haiku 4.5" },
		{ value: "claude-opus-4-1", name: "Opus 4.1" },
		{ value: "claude-sonnet-4", name: "Sonnet 4" },
		...Array.from({ length: 6 }, (_, index) => ({ value: `claude-opus-4-${index + 2}`, name: `Opus 4.${index + 2}` })),
	];
	const composerClick = vi.fn();
	render(
		// Stands in for the composer, which focuses its editor on clicks that bubble out of the menu.
		<div onClick={composerClick}>
			<TurnSettingsBar
				harness="claude-code"
				models={[]}
				settings={{}}
				onChangeConfigOption={vi.fn()}
				configOptions={[{ id: "model", name: "Model", category: "model", type: "select", currentValue: "claude-sonnet-5-5", choices }]}
			/>
		</div>,
	);
	await user.click(screen.getByRole("button", { name: "Model" }));
	expect(screen.queryByRole("menuitemradio", { name: /agent model/i })).not.toBeInTheDocument();
	composerClick.mockClear();
	await user.click(screen.getByRole("menuitem", { name: /Other models/ }));
	expect(composerClick).not.toHaveBeenCalled();
	expect(screen.getByRole("menuitemradio", { name: "Opus 4.1" })).toBeInTheDocument();
	await user.click(screen.getByRole("menuitem", { name: /Other models/ }));
	expect(screen.queryByRole("menuitemradio", { name: "Opus 4.1" })).not.toBeInTheDocument();
	expect(screen.getByRole("menuitem", { name: /Other models/ })).toBeInTheDocument();
});

describe("remember project permissions", () => {
	it("limits Codex approval choices to the Cloud session's permission ceiling", async () => {
		const user = userEvent.setup();
		render(<TurnSettingsBar models={[]} harness="codex" settings={{ approvalMode: "accept-edits" }}
			approvalModes={["accept-edits", "auto"]} onChange={vi.fn()} />);
		await user.click(screen.getByRole("button", { name: "Approval policy for the next turn" }));
		expect(screen.getByRole("menuitemradio", { name: "Ask for approval" })).toBeInTheDocument();
		expect(screen.getByRole("menuitemradio", { name: "Approve for me" })).toBeInTheDocument();
		expect(screen.queryByRole("menuitemradio", { name: "Full access" })).not.toBeInTheDocument();
		expect(screen.queryByRole("menuitemradio", { name: "Bypass permissions" })).not.toBeInTheDocument();
	});
	it("keeps choosing a session policy separate from remembering the confirmed policy", async () => {
		const user = userEvent.setup();
		const onChange = vi.fn();
		const remember = vi.fn();
		const { rerender } = render(<TurnSettingsBar models={[]} harness="codex"
			settings={{ approvalMode: "auto" }} onChange={onChange} onRememberPermissions={remember} />);
		await user.click(screen.getByRole("button", { name: "Approval policy for the next turn" }));
		await user.click(screen.getByRole("menuitemradio", { name: "Full access" }));
		expect(onChange).toHaveBeenCalledWith({ approvalMode: "default" }, "approvalMode");
		expect(remember).not.toHaveBeenCalled();
		rerender(<TurnSettingsBar models={[]} harness="codex"
			settings={{ approvalMode: "default" }} onChange={onChange} onRememberPermissions={remember} />);
		await user.click(screen.getByRole("button", { name: "Approval policy for the next turn" }));
		await user.click(screen.getByRole("menuitem", { name: /Remember for this project/ }));
		expect(remember).toHaveBeenCalledWith("default");
	});

	it("shows remembering as a switch that forgets when turned off", async () => {
		const user = userEvent.setup();
		const remember = vi.fn();
		const props = { models: [], settings: { approvalMode: "auto" as const }, onChange: vi.fn(), onRememberPermissions: remember };
		const { rerender } = render(<TurnSettingsBar {...props} rememberedPermissionMode="default" />);
		await user.click(screen.getByRole("button", { name: "Approval policy for the next turn" }));
		expect(screen.getByRole("switch", { name: "Remember for this project" })).not.toBeChecked();
		rerender(<TurnSettingsBar {...props} rememberedPermissionMode="auto" />);
		expect(screen.getByRole("switch", { name: "Remember for this project" })).toBeChecked();
		await user.click(screen.getByRole("menuitem", { name: /Remember for this project/ }));
		expect(remember).toHaveBeenCalledWith(null);
		expect(screen.queryByRole("status")).not.toBeInTheDocument();
	});

	it("reads Codex Full access as remembered when the project stores it as bypass", async () => {
		const user = userEvent.setup();
		render(<TurnSettingsBar models={[]} harness="codex" settings={{ approvalMode: "default" }}
			onChange={vi.fn()} onRememberPermissions={vi.fn()} rememberedPermissionMode="bypass-permissions" />);
		await user.click(screen.getByRole("button", { name: "Approval policy for the next turn" }));
		expect(screen.getByRole("switch", { name: "Remember for this project" })).toBeChecked();
	});

	it("remembers a provider choice only through its daemon-supplied permission mapping", async () => {
		const user = userEvent.setup();
		const remember = vi.fn();
		render(<TurnSettingsBar models={[]} settings={{ approvalMode: "auto" }}
			configOptions={[{ ...OPTIONS[2], choices: [
				{ value: "bypass", name: "Bypass Permissions", permissionMode: "bypass-permissions" },
			] }]} onChangeConfigOption={vi.fn()} onRememberPermissions={remember} />);
		await user.click(screen.getByRole("button", { name: "Permission mode" }));
		await user.click(screen.getByRole("menuitem", { name: /Remember for this project/ }));
		expect(remember).toHaveBeenCalledWith("bypass-permissions");
	});

	it("does not substitute a stale Tallpine mode for an unmapped provider choice", async () => {
		const user = userEvent.setup();
		render(<TurnSettingsBar models={[]} settings={{ approvalMode: "auto" }}
			configOptions={[OPTIONS[2]]} onChangeConfigOption={vi.fn()} onRememberPermissions={vi.fn()} />);
		await user.click(screen.getByRole("button", { name: "Permission mode" }));
		expect(screen.queryByRole("switch", { name: "Remember for this project" })).not.toBeInTheDocument();
	});

	it("disables overlapping writes and shows save errors", () => {
		const props = { models: [], settings: {}, onChange: vi.fn(), onRememberPermissions: vi.fn() };
		const { rerender } = render(<TurnSettingsBar {...props} rememberPermissionsPending />);
		expect(screen.getByRole("button", { name: "Approval policy for the next turn" })).toBeDisabled();
		rerender(<TurnSettingsBar {...props} rememberPermissionsError="Could not save project default" />);
		expect(screen.getByRole("alert")).toHaveTextContent("Could not save project default");
		expect(screen.getByRole("button", { name: "Approval policy for the next turn" })).toBeEnabled();
	});

	it("matches the remembered mode against the provider mode instead of stale native settings", async () => {
		const user = userEvent.setup();
		const props = { models: [], settings: { approvalMode: "auto" as const }, onChangeConfigOption: vi.fn(), onRememberPermissions: vi.fn() };
		const option: ChatConfigOption = { ...OPTIONS[2], currentValue: "manual", choices: [
			{ value: "auto", name: "Auto", permissionMode: "auto" },
			{ value: "manual", name: "Manual", permissionMode: "default" },
		] };
		const { rerender } = render(<TurnSettingsBar {...props} configOptions={[option]} rememberedPermissionMode="auto" />);
		await user.click(screen.getByRole("button", { name: "Permission mode" }));
		expect(screen.getByRole("switch", { name: "Remember for this project" })).not.toBeChecked();
		rerender(<TurnSettingsBar {...props} configOptions={[{ ...option, currentValue: "auto" }]} rememberedPermissionMode="auto" />);
		expect(screen.getByRole("switch", { name: "Remember for this project" })).toBeChecked();
	});

});

describe("native model selection", () => {
	it("keeps Claude model choices while allowing effort reset", async () => {
		const user = userEvent.setup();
		const onChange = vi.fn();
		render(<TurnSettingsBar harness="claude-code" onChange={onChange}
			settings={{ model: "default", reasoningEffort: "default" }} models={[
				{ id: "default", displayName: "Claude Opus", default: true, efforts: ["default", "low", "high"], defaultEffort: "default" },
				{ id: "opus", displayName: "Claude Opus", default: false },
				{ id: "sonnet", displayName: "Claude Sonnet", default: false },
			]} />);
		const picker = screen.getByRole("button", { name: "Model and reasoning effort for the next turn" });
		expect(picker).toHaveTextContent(/^Opus$/);
		await user.click(picker);
		await user.keyboard("{ArrowDown}{ArrowRight}");
		expect(screen.getAllByRole("menuitemradio", { name: "Opus" })).toHaveLength(1);
		expect(screen.queryByRole("menuitemradio", { name: "Default" })).not.toBeInTheDocument();
		await user.keyboard("{ArrowLeft}{ArrowDown}{ArrowRight}");
		expect(screen.queryByRole("menuitemradio", { name: "Default" })).not.toBeInTheDocument();
		await user.click(screen.getByRole("menuitemradio", { name: "High" }));
		expect(onChange).toHaveBeenCalledWith({ model: "default", reasoningEffort: "high" });
	});

	it("lets a saved effort be cleared when the model offers no effort levels", async () => {
		const user = userEvent.setup();
		const onChange = vi.fn();
		render(<TurnSettingsBar harness="claude-code" onChange={onChange}
			settings={{ model: "plain", reasoningEffort: "high" }}
			models={[{ id: "plain", displayName: "Plain", default: true, efforts: [] }]} />);
		await user.click(screen.getByRole("button", { name: "Model and reasoning effort for the next turn" }));
		await user.keyboard("{ArrowDown}{ArrowDown}{ArrowRight}");
		expect(screen.getByRole("menuitem", { name: "High (unavailable)" })).toHaveAttribute("aria-disabled", "true");
		await user.click(screen.getByRole("menuitem", { name: "Clear effort" }));
		expect(onChange).toHaveBeenCalledWith({ model: "plain", reasoningEffort: undefined });
	});

	it("keeps an explicit model visible when the catalog does not contain it", () => {
		render(
			<TurnSettingsBar
				models={[
					{ id: "astra", displayName: "Astra", default: true, efforts: ["high"], defaultEffort: "high" },
				]}
				settings={{ model: "nano" }}
				onChange={vi.fn()}
				harness="codex"
			/>,
		);
		expect(
			screen.getByRole("button", { name: "Model and reasoning effort for the next turn" }),
		).toHaveTextContent(/^nano$/);
	});
});

describe("effort default when the provider reports none", () => {
	const acpEffort = (overrides: Partial<ChatConfigOption> = {}): ChatConfigOption => ({
		id: "effort",
		name: "Effort",
		category: "thought_level",
		type: "select",
		currentValue: "default",
		choices: [
			{ value: "default", name: "Default" },
			{ value: "low", name: "Low" },
			{ value: "medium", name: "Medium" },
			{ value: "high", name: "High" },
		],
		...overrides,
	});
	const acpModel = (currentValue: string): ChatConfigOption => ({
		id: "model",
		name: "Model",
		category: "model",
		type: "select",
		currentValue,
		choices: [
			{ value: "a", name: "Model A" },
			{ value: "b", name: "Model B" },
		],
	});
	const bar = (options: ChatConfigOption[], extra: Partial<Parameters<typeof TurnSettingsBar>[0]> = {}) => (
		<TurnSettingsBar harness="claude-code" settings={{}} models={[]} onChange={vi.fn()} configOptions={options} {...extra} />
	);

	it("sets a middle level on a new conversation whose default names no level", () => {
		const change = vi.fn();
		render(bar([acpEffort()], { onChangeConfigOption: change, autoSelectEffortOnOpen: true }));
		expect(change).toHaveBeenCalledTimes(1);
		expect(change).toHaveBeenCalledWith("effort", { value: "medium" });
	});

	it("does not change an existing conversation just by opening it", () => {
		const change = vi.fn();
		render(bar([acpEffort()], { onChangeConfigOption: change }));
		expect(change).not.toHaveBeenCalled();
	});

	it("sets a level once the user chooses another model, even in an existing conversation", () => {
		const change = vi.fn();
		const view = render(bar([acpModel("a"), acpEffort()], { onChangeConfigOption: change }));
		expect(change).not.toHaveBeenCalled();
		view.rerender(bar([acpModel("b"), acpEffort()], { onChangeConfigOption: change }));
		expect(change).toHaveBeenCalledTimes(1);
		expect(change).toHaveBeenCalledWith("effort", { value: "medium" });
	});

	it("selects a level again when the user returns to the first model", () => {
		const change = vi.fn();
		const view = render(bar([acpModel("a"), acpEffort()], { onChangeConfigOption: change }));
		view.rerender(bar([acpModel("b"), acpEffort()], { onChangeConfigOption: change }));
		view.rerender(bar([acpModel("a"), acpEffort()], { onChangeConfigOption: change }));
		expect(change).toHaveBeenCalledTimes(2);
	});

	it("leaves the provider in charge when its default names a level", () => {
		const change = vi.fn();
		render(bar([acpEffort({
			choices: [{ value: "default", name: "Default", description: "High" }, { value: "low", name: "Low" }, { value: "high", name: "High" }],
		})], { onChangeConfigOption: change, autoSelectEffortOnOpen: true }));
		expect(change).not.toHaveBeenCalled();
	});

	it("does not override an effort that is already chosen", () => {
		const change = vi.fn();
		render(bar([acpEffort({ currentValue: "low" })], { onChangeConfigOption: change, autoSelectEffortOnOpen: true }));
		expect(change).not.toHaveBeenCalled();
	});

	it("does not set anything while the controls are disabled", () => {
		const change = vi.fn();
		render(bar([acpEffort()], { onChangeConfigOption: change, autoSelectEffortOnOpen: true, disabled: true }));
		expect(change).not.toHaveBeenCalled();
	});

	it("selects a middle level in the native model menu on a new conversation", () => {
		const onChange = vi.fn();
		render(<TurnSettingsBar harness="claude-code" onChange={onChange} settings={{ model: "m1" }} autoSelectEffortOnOpen
			models={[{ id: "m1", displayName: "Model", default: true, efforts: ["low", "medium", "high"] }]} />);
		expect(onChange).toHaveBeenCalledTimes(1);
		expect(onChange).toHaveBeenCalledWith({ model: "m1", reasoningEffort: "medium" });
	});

	it("keeps the native provider default when it is one of the levels", () => {
		const onChange = vi.fn();
		render(<TurnSettingsBar harness="claude-code" onChange={onChange} settings={{ model: "m1" }} autoSelectEffortOnOpen
			models={[{ id: "m1", displayName: "Model", default: true, efforts: ["low", "medium", "high"], defaultEffort: "high" }]} />);
		expect(onChange).not.toHaveBeenCalled();
	});
});
