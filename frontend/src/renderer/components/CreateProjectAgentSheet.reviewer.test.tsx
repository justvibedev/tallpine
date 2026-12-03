import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { agentReadinessQueryKey } from "../hooks/useAgentReadinessQuery";
import { workspaceQueryKey } from "../hooks/useWorkspaceQuery";
import { agentReadiness } from "../test/agent-readiness-fixtures";
import { CreateProjectAgentSheet } from "./CreateProjectAgentSheet";
import { TooltipProvider } from "./ui/tooltip";
import { useUiStore } from "../stores/ui-store";

const settingsState = vi.hoisted(() => ({ workflowDefaults: undefined as Record<string, string> | undefined }));
vi.mock("../hooks/useSettings", () => ({
	useSettings: () => ({ settings: { trackerIntakeEnabled: false, workflowDefaults: settingsState.workflowDefaults }, isLoading: false, error: undefined }),
}));

beforeEach(() => {
	settingsState.workflowDefaults = undefined;
	useUiStore.setState({ settingsModal: null });
});

function renderSheet(agentIds: string[]) {
	const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
	queryClient.setQueryData(agentReadinessQueryKey, { agents: agentIds.map((id) => agentReadiness(id)) });
	queryClient.setQueryData(workspaceQueryKey, []);
	const onSubmit = vi.fn().mockResolvedValue(undefined);
	render(
		<QueryClientProvider client={queryClient}>
			<TooltipProvider>
				<CreateProjectAgentSheet isCreating={false} kind="single_repo" onOpenChange={() => undefined} onSubmit={onSubmit} open path="/repo/new-project" />
			</TooltipProvider>
		</QueryClientProvider>,
	);
	return onSubmit;
}

// B873: project add offered worker and orchestrator only, and a Kiro-only
// project silently reviewed with Claude Code.
describe("CreateProjectAgentSheet reviewer row", () => {
	it("names the worker's harness as the reviewer of a Kiro-only project and leaves it to the daemon to pin", async () => {
		const onSubmit = renderSheet(["kiro"]);
		const reviewer = await screen.findByRole("button", { name: "Reviewer agent" });
		await waitFor(() => expect(reviewer).toHaveTextContent("Kiro"));
		expect(reviewer).not.toHaveTextContent("Claude");
		await userEvent.click(screen.getByRole("button", { name: "Create and start" }));
		await waitFor(() => expect(onSubmit).toHaveBeenCalledWith(expect.objectContaining({ workerAgent: "kiro", reviewerHarness: undefined })));
	});

	it("names the app-wide reviewer default when one is set", async () => {
		settingsState.workflowDefaults = { reviewerHarness: "codex" };
		renderSheet(["kiro", "codex"]);
		const reviewer = await screen.findByRole("button", { name: "Reviewer agent" });
		await waitFor(() => expect(reviewer).toHaveTextContent("Inherit app default (Codex)"));
	});

	it("submits a reviewer the owner picked", async () => {
		// Codex outranks Kiro as the preselected worker, so Codex is the default row.
		const onSubmit = renderSheet(["kiro", "codex"]);
		await userEvent.click(await screen.findByRole("button", { name: "Reviewer agent" }));
		const menu = await screen.findByRole("menu");
		await userEvent.click(within(menu).getByRole("menuitem", { name: /kiro/i }));
		await userEvent.click(screen.getByRole("button", { name: "Create and start" }));
		await waitFor(() => expect(onSubmit).toHaveBeenCalledWith(expect.objectContaining({ workerAgent: "codex", reviewerHarness: "kiro" })));
	});
});
