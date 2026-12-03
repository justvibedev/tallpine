import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import type { ChatConfigOption } from "@tallpine/shared/chat/conversation-snapshot";
import { TurnSettingsBar } from "./TurnSettingsBar";
import { hasProviderPermissionMode } from "./turn-settings/config-options";
import { OPTIONS } from "./TurnSettingsBar.test.options";

// The agent picker is tested on its own; here only the permission control matters.
vi.mock("./AgentSwitchPicker", async (original) => ({ ...await original<typeof import("./AgentSwitchPicker")>(), AgentModelPicker: () => null }));
describe("ACP session config options", () => {
	it("hides a mode with only an implicit default choice", () => {
		const mode: ChatConfigOption = {
			id: "mode", name: "Mode", category: "mode", type: "select", currentValue: "default",
			choices: [{ value: "default", name: "Default", description: "The default mode." }],
		};
		expect(hasProviderPermissionMode([mode])).toBe(false);
		render(<TurnSettingsBar models={[]} settings={{}} configOptions={[mode]} onChangeConfigOption={vi.fn()} />);
		expect(screen.queryByText("Default")).not.toBeInTheDocument();
		expect(screen.queryByRole("button", { name: "Mode" })).not.toBeInTheDocument();
	});

	it("keeps an agent's own Default mode, with Plan as a toggle beside its permissions", () => {
		render(<TurnSettingsBar harness="kimi" models={[]} settings={{}} onChangeConfigOption={vi.fn()}
			configOptions={[
				{ id: "model", name: "Model", category: "model", type: "select", currentValue: "k3", choices: [{ value: "k3", name: "K3" }, { value: "k3-256k", name: "K3-256k" }] },
				{ id: "thinking", name: "Thinking", category: "thought_level", type: "select", currentValue: "high", choices: [{ value: "low", name: "Thinking Low" }, { value: "high", name: "Thinking High" }] },
				{
					id: "mode", name: "Mode", category: "mode", type: "select", currentValue: "yolo",
					choices: [
						{ value: "default", name: "Default" }, { value: "plan", name: "Plan" },
						{ value: "auto", name: "Auto" }, { value: "yolo", name: "YOLO" },
					],
				},
			]} />);
		// Plan pairs with the agent's Default, so it is the Plan Mode toggle, not a picker named "Mode".
		expect(screen.queryByRole("button", { name: "Model mode for the next turn" })).not.toBeInTheDocument();
		expect(screen.getByRole("button", { name: "Mode" })).toHaveTextContent("YOLO");
	});

	it("keeps a mapped permission default selectable under its meaningful label", async () => {
		const user = userEvent.setup();
		const onChange = vi.fn();
		render(<TurnSettingsBar models={[]} settings={{ approvalMode: "auto" }} onChangeConfigOption={onChange}
			configOptions={[{
				id: "mode", name: "Permission mode", category: "mode", type: "select", currentValue: "auto",
				choices: [
					{ value: "default", name: "Default", permissionMode: "default" },
					{ value: "auto", name: "Auto", permissionMode: "auto" },
				],
			}]} />);
		await user.click(screen.getByRole("button", { name: "Permission mode" }));
		await user.click(screen.getByRole("menuitemradio", { name: "Use agent permissions" }));
		expect(onChange).toHaveBeenCalledWith("mode", { value: "default" });
	});

	it("keeps an opaque agent setting available after choosing a concrete value", async () => {
		const user = userEvent.setup();
		const onChange = vi.fn();
		const option: ChatConfigOption = {
			id: "profile", name: "Profile", type: "select", currentValue: "default",
			choices: [
				{ value: "default", name: "Default" },
				{ value: "fast", name: "Fast" },
			],
		};
		const view = render(<TurnSettingsBar models={[]} settings={{}} onChangeConfigOption={onChange} configOptions={[option]} />);
		await user.click(screen.getByRole("button", { name: "Profile" }));
		expect(screen.getByRole("menuitemradio", { name: "Use agent setting", checked: true })).toBeInTheDocument();
		expect(screen.queryByRole("menuitemradio", { name: "Default" })).not.toBeInTheDocument();
		await user.click(screen.getByRole("menuitemradio", { name: "Fast" }));
		expect(onChange).toHaveBeenCalledWith("profile", { value: "fast" });
		view.rerender(<TurnSettingsBar models={[]} settings={{}} onChangeConfigOption={onChange}
			configOptions={[{ ...option, currentValue: "fast" }]} />);
		await user.click(screen.getByRole("button", { name: "Profile" }));
		await user.click(screen.getByRole("menuitemradio", { name: "Use agent setting" }));
		expect(onChange).toHaveBeenLastCalledWith("profile", { value: "default" });
	});

	it("shows a concrete effort level and preserves the native reset value", async () => {
		const user = userEvent.setup();
		const onChange = vi.fn();
		const option: ChatConfigOption = {
			id: "effort", name: "Effort", category: "thought_level", type: "select", currentValue: "default",
			choices: [
				{ value: "default", name: "Default", description: "High" },
				{ value: "low", name: "Low" },
				{ value: "high", name: "High" },
			],
		};
		const view = render(<TurnSettingsBar models={[]} settings={{}} onChangeConfigOption={onChange} configOptions={[option]} />);

		const picker = screen.getByRole("button", { name: "Effort" });
		expect(picker).toHaveTextContent("High");
		await user.click(picker);
		expect(screen.queryByRole("menuitemradio", { name: "Default" })).not.toBeInTheDocument();
		await user.click(screen.getByRole("menuitemradio", { name: "Low" }));
		expect(onChange).toHaveBeenCalledWith("effort", { value: "low" });
		view.rerender(<TurnSettingsBar models={[]} settings={{}} onChangeConfigOption={onChange}
			configOptions={[{ ...option, currentValue: "low" }]} />);
		await user.click(screen.getByRole("button", { name: "Effort" }));
		expect(screen.queryByRole("menuitemradio", { name: "Use agent effort" })).not.toBeInTheDocument();
		expect(screen.queryByRole("menuitemradio", { name: "Default" })).not.toBeInTheDocument();
		await user.click(screen.getByRole("menuitemradio", { name: "High" }));
		expect(onChange).toHaveBeenLastCalledWith("effort", { value: "default" });
	});

	it("shows the concrete recommended model selected without a duplicate default option", async () => {
		const user = userEvent.setup();
		const onChange = vi.fn();
		const option: ChatConfigOption = {
			id: "model",
			name: "Model",
			category: "model",
			type: "select",
			currentValue: "default",
			choices: [
				{ value: "default", name: "Default (recommended)", description: "Opus" },
				{ value: "opus", name: "Opus" },
				{ value: "sonnet", name: "Sonnet" },
			],
		};
		const view = render(<TurnSettingsBar models={[]} settings={{}} onChangeConfigOption={onChange} configOptions={[option]} />);

		const picker = screen.getByRole("button", { name: "Model" });
		expect(picker).toHaveTextContent("Opus");
		await user.click(picker);
		expect(screen.queryByRole("menuitemradio", { name: /Default/i })).not.toBeInTheDocument();
		expect(screen.getByRole("menuitemradio", { name: "Opus", checked: true })).toBeInTheDocument();
		await user.click(screen.getByRole("menuitemradio", { name: "Sonnet" }));
		expect(onChange).toHaveBeenCalledWith("model", { value: "sonnet" });
		view.rerender(<TurnSettingsBar models={[]} settings={{}} onChangeConfigOption={onChange}
			configOptions={[{ ...option, currentValue: "sonnet" }]} />);
		await user.click(screen.getByRole("button", { name: "Model" }));
		await user.click(screen.getByRole("menuitemradio", { name: "Opus" }));
		expect(onChange).toHaveBeenLastCalledWith("model", { value: "default" });
	});

	it("searches visible model names without matching hidden choice values", async () => {
		const user = userEvent.setup();
		const choices = [
			{ value: "chatgpt/claude-opus-4-8", name: "Claude Opus 4.8" },
			{ value: "chatgpt/claude-sonnet-4", name: "Claude Sonnet 4" },
			...Array.from({ length: 8 }, (_, index) => ({
				value: `chatgpt/gpt-5.${index + 3}`,
				name: `GPT-5.${index + 3}`,
			})),
		].map((choice) => ({ ...choice, group: "chatgpt", groupName: "ChatGPT" }));
		render(
			<TurnSettingsBar
				models={[]}
				settings={{}}
				configOptions={[{
					id: "model",
					name: "Model",
					category: "model",
					type: "select",
					currentValue: choices[0].value,
					choices,
				}]}
				onChangeConfigOption={vi.fn()}
			/>,
		);

		await user.click(screen.getByRole("button", { name: "Model" }));
		await user.type(screen.getByRole("searchbox", { name: "Search models" }), "cl");

		expect(screen.getByRole("menuitemradio", { name: "Claude Opus 4.8" })).toBeInTheDocument();
		expect(screen.getByRole("menuitemradio", { name: "Claude Sonnet 4" })).toBeInTheDocument();
		expect(screen.queryByRole("menuitemradio", { name: "GPT-5.3" })).not.toBeInTheDocument();
		expect(screen.queryByText("Showing 2 of 2 matching models", { exact: true })).not.toBeInTheDocument();
	});

	it("fires exactly one change per mouse click on a toggle switch", async () => {
		const user = userEvent.setup();
		const onChange = vi.fn();
		render(
			<TurnSettingsBar models={[]} settings={{}} onChangeConfigOption={onChange}
				configOptions={[OPTIONS[0], { ...OPTIONS[2], currentValue: "build", choices: [
					{ value: "build", name: "Build" },
					{ value: "plan", name: "Plan" },
				] }]} />,
		);
		await user.click(screen.getByRole("button", { name: "Model and reasoning effort for the next turn" }));
		await user.click(screen.getByRole("switch", { name: "Plan Mode" }));
		expect(onChange).toHaveBeenCalledTimes(1);
	});

	it.each(["tallpine-plan-project-1", "agents/plan-reviewer", "my_plan_agent"])(
		"does not treat custom agent %s as native Plan Mode",
		async (custom) => {
			const user = userEvent.setup();
			const onChange = vi.fn();
			const view = (currentValue: string) => (
				<TurnSettingsBar models={[]} settings={{}} onChangeConfigOption={onChange}
					configOptions={[OPTIONS[0], { ...OPTIONS[2], currentValue, choices: [
						{ value: custom, name: custom },
						{ value: "build", name: "Build" },
						{ value: "plan", name: "Plan" },
					] }]} />
			);
			const { rerender } = render(view(custom));
			await user.click(screen.getByRole("button", { name: "Model and reasoning effort for the next turn" }));
			expect(screen.getByRole("switch", { name: "Plan Mode" })).not.toBeChecked();
			await user.click(screen.getByRole("switch", { name: "Plan Mode" }));
			expect(onChange).toHaveBeenLastCalledWith("mode", { value: "plan" });
			rerender(view("plan"));
			expect(screen.getByRole("switch", { name: "Plan Mode" })).toBeChecked();
			await user.click(screen.getByRole("switch", { name: "Plan Mode" }));
			expect(onChange).toHaveBeenLastCalledWith("mode", { value: "build" });
		},
	);

	it("shows Copilot's Agent and Plan as Plan Mode and keeps Tallpine's approval control", async () => {
		// The daemon removes Autopilot and allow_all from Copilot's catalog.
		const uri = "https://agentclientprotocol.com/protocol/session-modes#";
		const copilotModes: ChatConfigOption = {
			id: "mode", name: "Mode", category: "mode", type: "select", currentValue: `${uri}agent`,
			choices: [{ value: `${uri}agent`, name: "Agent" }, { value: `${uri}plan`, name: "Plan" }],
		};
		expect(hasProviderPermissionMode([copilotModes])).toBe(false);
		const user = userEvent.setup();
		const onChange = vi.fn();
		render(<TurnSettingsBar models={[]} settings={{}} onChangeConfigOption={onChange} configOptions={[copilotModes]} />);
		await user.click(screen.getByRole("button", { name: "Model mode for the next turn" }));
		await user.click(screen.getByRole("switch", { name: "Plan Mode" }));
		expect(onChange).toHaveBeenLastCalledWith("mode", { value: `${uri}plan` });
	});

	it("toggles a menu row from the keyboard with Enter and keeps the menu open", async () => {
		const user = userEvent.setup();
		const onChange = vi.fn();
		render(<TurnSettingsBar models={[]} settings={{}} onChangeConfigOption={onChange} configOptions={OPTIONS} />);
		await user.click(screen.getByRole("button", { name: "Model and reasoning effort for the next turn" }));
		const row = screen.getByRole("switch", { name: "Fast mode" }).closest("[role='menuitem']") as HTMLElement;
		row.focus();
		await user.keyboard("{Enter}");
		expect(onChange).toHaveBeenCalledWith("fast", { enabled: true });
		expect(screen.getByRole("switch", { name: "Fast mode" })).toBeInTheDocument();
	});

	it("keeps OpenCode Plan Mode reversible through its Build mode", async () => {
		const user = userEvent.setup();
		const onChange = vi.fn();
		const mode: ChatConfigOption = {
			id: "mode",
			name: "Session Mode",
			category: "mode",
			type: "select",
			currentValue: "build",
			choices: [
				{ value: "build", name: "build" },
				{ value: "agents/custom", name: "agents/custom" },
				{ value: "plan", name: "plan" },
			],
		};
		const view = (currentValue: string) => (
			<TurnSettingsBar
				models={[]}
				settings={{}}
				configOptions={[OPTIONS[0], { ...mode, currentValue }]}
				onChangeConfigOption={onChange}
			/>
		);
		const { rerender } = render(view("build"));
		await user.click(screen.getByRole("button", { name: "Model and reasoning effort for the next turn" }));
		expect(screen.getByRole("switch", { name: "Plan Mode" })).not.toBeChecked();
		await user.click(screen.getByRole("switch", { name: "Plan Mode" }));
		expect(onChange).toHaveBeenLastCalledWith("mode", { value: "plan" });
		rerender(view("plan"));
		expect(screen.getByRole("switch", { name: "Plan Mode" })).toBeChecked();
		await user.keyboard("{Escape}");
		await user.click(screen.getByRole("button", { name: "Model and reasoning effort for the next turn" }));
		await user.click(screen.getByRole("switch", { name: "Plan Mode" }));
		expect(onChange).toHaveBeenLastCalledWith("mode", { value: "build" });
		rerender(view("build"));
		expect(screen.getByRole("switch", { name: "Plan Mode" })).not.toBeChecked();
	});

	it("keeps model, effort, and provider mode explicit while hiding ACP agent internals", async () => {
		const user = userEvent.setup();
		render(
			<TurnSettingsBar
				models={[]}
				settings={{}}
				configOptions={OPTIONS}
				onChangeConfigOption={vi.fn()}
			/>,
		);

		const tools = screen.getByRole("group", { name: "Turn settings" });
		expect(
			within(tools).getByRole("button", { name: "Model and reasoning effort for the next turn" }),
		).toHaveTextContent("Opus 5 High");
		expect(within(tools).getByRole("button", { name: "Permission mode" })).toHaveTextContent(
			"Bypass Permissions",
		);
		expect(
			within(tools).getByRole("button", { name: "Model and reasoning effort for the next turn" })
				.querySelector(".lucide-chevron-down"),
		).toBeNull();
		// The permission button reads as a select: value first, caret second.
		expect(within(tools).getByRole("button", { name: "Permission mode" }).querySelector(".lucide-chevron-down")).not.toBeNull();
		expect(within(tools).queryByRole("button", { name: "Fast mode" })).not.toBeInTheDocument();
		expect(within(tools).queryByRole("button", { name: "Agent" })).not.toBeInTheDocument();
		expect(screen.queryByText("Default")).not.toBeInTheDocument();
		expect(screen.queryByText("Provider default")).not.toBeInTheDocument();

		await user.click(
			screen.getByRole("button", { name: "Model and reasoning effort for the next turn" }),
		);
		expect(screen.getByText("Model")).toBeInTheDocument();
		expect(screen.getByText("Effort")).toBeInTheDocument();
		expect(screen.getByRole("switch", { name: "Plan Mode" })).toBeInTheDocument();
		expect(screen.getByRole("switch", { name: "Fast mode" })).toBeInTheDocument();
		await user.click(screen.getByRole("menuitem", { name: /Model/ }));
		expect(screen.getByRole("menuitemradio", { name: "Opus 5", checked: true })).toBeInTheDocument();
		expect(screen.getByRole("menuitemradio", { name: "Sonnet 5", checked: false })).toBeInTheDocument();
		expect(screen.queryByText("Agent")).not.toBeInTheDocument();
		expect(screen.queryByText("More")).not.toBeInTheDocument();
	});

	it("maps Agent Mode back to the provider's Manual value", async () => {
		const onChange = vi.fn();
		const user = userEvent.setup();
		render(
			<TurnSettingsBar
				models={[]}
				settings={{}}
				configOptions={[OPTIONS[0], { ...OPTIONS[2], currentValue: "plan" }]}
				onChangeConfigOption={onChange}
			/>,
		);

		await user.click(screen.getByRole("button", { name: "Model and reasoning effort for the next turn" }));
		await user.click(screen.getByRole("switch", { name: "Plan Mode" }));
		expect(onChange).toHaveBeenCalledWith("mode", { value: "manual" });
	});

	it("keeps a select-based Fast Mode beside Plan Mode instead of nesting it under More", async () => {
		const onChange = vi.fn();
		const user = userEvent.setup();
		render(
			<TurnSettingsBar
				models={[]}
				settings={{}}
				configOptions={[
					OPTIONS[0],
					OPTIONS[2],
					{
						id: "fast-mode",
						name: "Fast mode",
						type: "select",
						currentValue: "off",
						choices: [
							{ value: "on", name: "On" },
							{ value: "off", name: "Off" },
						],
					},
				]}
				onChangeConfigOption={onChange}
			/>,
		);

		await user.click(screen.getByRole("button", { name: "Model and reasoning effort for the next turn" }));
		expect(screen.getByRole("switch", { name: "Plan Mode" })).toBeInTheDocument();
		expect(screen.getByRole("switch", { name: "Fast mode" })).toBeInTheDocument();
		expect(screen.queryByText("More")).not.toBeInTheDocument();
		await user.click(screen.getByRole("switch", { name: "Fast mode" }));
		expect(onChange).toHaveBeenCalledWith("fast-mode", { value: "on" });
	});

	it("keeps renamed boolean provider options beside the execution mode", async () => {
		const user = userEvent.setup();
		render(
			<TurnSettingsBar
				models={[]}
				settings={{}}
				configOptions={[
					OPTIONS[0],
					OPTIONS[2],
					{ id: "turbo", name: "Turbo", type: "boolean", currentBoolean: false, choices: [] },
				]}
				onChangeConfigOption={vi.fn()}
			/>,
		);

		await user.click(screen.getByRole("button", { name: "Model and reasoning effort for the next turn" }));
		expect(screen.getByRole("switch", { name: "Turbo" })).toBeInTheDocument();
		expect(screen.queryByText("More")).not.toBeInTheDocument();
	});

	it("keeps unclassified provider options accessible", async () => {
		const user = userEvent.setup();
		render(
			<TurnSettingsBar
				models={[]}
				settings={{}}
				configOptions={[
					OPTIONS[0],
					{
						id: "verbosity",
						name: "Verbosity",
						type: "select",
						currentValue: "high",
						choices: [
							{ value: "low", name: "Low" },
							{ value: "high", name: "High" },
						],
					},
				]}
				onChangeConfigOption={vi.fn()}
			/>,
		);

		await user.click(screen.getByRole("button", { name: "Model and reasoning effort for the next turn" }));
		expect(screen.getByText("More")).toBeInTheDocument();
	});

	it("disables provider controls while a catalog-replacing change is in flight", () => {
		render(
			<TurnSettingsBar
				models={[]}
				settings={{}}
				configOptions={[OPTIONS[0]]}
				configPending
				onChangeConfigOption={vi.fn()}
			/>,
		);

		expect(screen.getByRole("button", { name: "Model" })).toBeDisabled();
	});

	it("hides permissions while the provider is in plan mode", () => {
		render(
			<TurnSettingsBar
				models={[]}
				settings={{}}
				configOptions={[OPTIONS[0], { ...OPTIONS[2], currentValue: "plan" }]}
				onChangeConfigOption={vi.fn()}
			/>,
		);

		expect(screen.getByRole("button", { name: "Model and reasoning effort for the next turn" })).toHaveTextContent("Opus 5");
		expect(screen.queryByRole("button", { name: "Permission mode" })).not.toBeInTheDocument();
	});

	it("keeps plan and agent modes out of the permissions menu", async () => {
		const user = userEvent.setup();
		render(
			<TurnSettingsBar
				models={[]}
				settings={{}}
				configOptions={[OPTIONS[2]]}
				onChangeConfigOption={vi.fn()}
			/>,
		);

		await user.click(screen.getByRole("button", { name: "Permission mode" }));
		expect(screen.getByRole("menuitemradio", { name: "Manual" })).toBeInTheDocument();
		expect(screen.getByRole("menuitemradio", { name: "Bypass Permissions" })).toBeInTheDocument();
		expect(screen.queryByRole("menuitem", { name: "Plan Mode" })).not.toBeInTheDocument();
		expect(screen.queryByRole("menuitem", { name: "Agent Mode" })).not.toBeInTheDocument();
	});

	it("sends the provider's opaque value id when a selection changes", async () => {
		const onChange = vi.fn();
		const user = userEvent.setup();
		render(
			<TurnSettingsBar
				models={[]}
				settings={{}}
				configOptions={[OPTIONS[0]]}
				onChangeConfigOption={onChange}
			/>,
		);

		await user.click(screen.getByRole("button", { name: "Model" }));
		await user.click(screen.getByRole("menuitemradio", { name: "Sonnet 5" }));
		expect(onChange).toHaveBeenCalledWith("model", { value: "sonnet" });
	});

	it("shows Codex's three native permission choices", async () => {
		const user = userEvent.setup();
		const onChange = vi.fn();
		render(
			<TurnSettingsBar
				harness="codex"
				models={[]}
				settings={{}}
				onChange={onChange}
			/>,
		);

		expect(screen.getByRole("button", { name: "Approval policy for the next turn" })).toHaveTextContent(
			"Full access",
		);
		await user.click(screen.getByRole("button", { name: "Approval policy for the next turn" }));
		expect(screen.getByRole("menuitemradio", { name: "Ask for approval" })).toBeInTheDocument();
		expect(screen.getByRole("menuitemradio", { name: "Approve for me" })).toBeInTheDocument();
		expect(screen.getByRole("menuitemradio", { name: "Bypass permissions" })).toBeInTheDocument();
		expect(screen.queryByRole("menuitemradio", { name: "Default approvals" })).not.toBeInTheDocument();
		expect(screen.queryByRole("menuitemradio", { name: "Accept edits" })).not.toBeInTheDocument();
		expect(screen.queryByRole("menuitemradio", { name: "Auto-approve" })).not.toBeInTheDocument();
		expect(screen.getByRole("menuitemradio", { name: "Full access" })).toBeInTheDocument();

		await user.click(screen.getByRole("menuitemradio", { name: "Approve for me" }));
		expect(onChange).toHaveBeenCalledWith({ approvalMode: "auto" }, "approvalMode");
	});

	it("keeps Cloud model and effort choices without a per-turn permission picker", () => {
		render(
			<TurnSettingsBar
				harness="codex"
				models={[{ id: "codex-test", displayName: "Codex Test", default: true, efforts: ["low", "high"] }]}
				settings={{}}
				onChange={vi.fn()}
				showApprovalMode={false}
			/>,
		);
		expect(screen.getByRole("button", { name: "Model and reasoning effort for the next turn" })).toHaveTextContent("Codex Test");
		expect(screen.queryByRole("button", { name: "Approval policy for the next turn" })).not.toBeInTheDocument();
	});

	it("shows the Cloud mode picker for a provider with no model catalog", async () => {
		const onChange = vi.fn();
		render(
			<TurnSettingsBar
				harness="cursor"
				models={[]}
				settings={{}}
				showApprovalMode={false}
				configOptions={[{
					id: "mode", category: "mode", name: "Permission mode", type: "select",
					currentValue: "trusted",
					choices: [{ value: "standard", name: "Standard" }, { value: "trusted", name: "Full access" }],
				}]}
				onChangeConfigOption={onChange}
			/>,
		);
		await userEvent.click(screen.getByRole("button", { name: "Permission mode" }));
		await userEvent.click(screen.getByRole("menuitemradio", { name: "Standard" }));
		expect(onChange).toHaveBeenCalledWith("mode", { value: "standard" });
	});

	it("keeps Codex native model+effort in one trigger when the provider has no catalog", () => {
		render(
			<TurnSettingsBar
				harness="codex"
				models={[
					{ id: "gpt-5.6-terra", displayName: "gpt-5.6-terra", default: true, efforts: ["high"] },
				]}
				settings={{ model: "gpt-5.6-terra", reasoningEffort: "high" }}
				onChange={vi.fn()}
			/>,
		);

		expect(
			screen.getByRole("button", { name: "Model and reasoning effort for the next turn" }),
		).toHaveTextContent("gpt-5.6-terra High");
		expect(screen.getByRole("button", { name: "Approval policy for the next turn" })).toHaveTextContent(
			"Full access",
		);
	});

	it("labels bypass permission policy plainly", () => {
		render(
			<TurnSettingsBar
				models={[]}
				settings={{ approvalMode: "bypass-permissions" }}
				onChange={vi.fn()}
			/>,
		);

		expect(screen.getByRole("button", { name: "Approval policy for the next turn" })).toHaveTextContent(
			"Bypass permissions",
		);
	});
	it("distinguishes Codex bypass permissions from its default full-access posture", () => {
		render(
			<TurnSettingsBar
				harness="codex"
				models={[]}
				settings={{ approvalMode: "bypass-permissions" }}
				onChange={vi.fn()}
			/>,
		);

		expect(screen.getByRole("button", { name: "Approval policy for the next turn" })).toHaveTextContent(
			"Bypass permissions",
		);
	});
	it("keeps a lone extra option as its own picker rather than inventing a model menu", () => {
		render(
			<TurnSettingsBar
				models={[]}
				settings={{}}
				configOptions={[OPTIONS[3]]}
				onChangeConfigOption={vi.fn()}
			/>,
		);

		expect(screen.getByRole("button", { name: "Fast mode" })).toHaveTextContent("Off");
		expect(
			screen.queryByRole("button", { name: "Model and reasoning effort for the next turn" }),
		).not.toBeInTheDocument();
	});
});
