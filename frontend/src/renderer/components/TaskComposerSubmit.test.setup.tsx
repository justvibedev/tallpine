import { h } from "./TaskComposer.test.setup";
import { afterEach, beforeEach, vi } from "vitest";
import { clearCachedAgentModels } from "../lib/agent-model-cache";
import { useUiStore } from "../stores/ui-store";

beforeEach(() => {
	useUiStore.setState({ remoteHosts: true });
	h.get.mockImplementation(async (path: string) => {
		if (path.includes("/models")) {
			return {
				data: {
					agent: "codex",
					selectionMode: "text",
					models: [],
					allowCustom: true,
					refreshRecommended: false,
				},
			};
		}
		return { data: { status: "ok", project: { config: {} } } };
	});
});

afterEach(() => {
	useUiStore.setState({ remoteHosts: false });
	h.delete.mockReset();
	h.get.mockReset();
	h.post.mockReset();
	h.remoteGet.mockReset();
	h.remotePost.mockReset();
	h.remotePost.mockResolvedValue({ data: {} });
	h.remoteDelete.mockReset();
	h.ensureReadiness.mockReset();
	h.ensureTargetedReadiness.mockReset();
	h.agentCatalog = undefined;
	vi.unstubAllGlobals();
	h.agentValues.length = 0;
	window.localStorage.removeItem("ao.taskComposer.preferences.v1");
	clearCachedAgentModels("codex");
});
export function mockDisabledModels(disabledModels: string[]) {
	h.get.mockImplementation(async (path: string) => {
		if (path === "/api/v1/settings") {
			return { data: { defaultSessionMode: "tui", chatHarnesses: [], harnessDefaults: { codex: { disabledModels } } } };
		}
		if (path.includes("/models")) {
			return {
				data: {
					agent: "codex",
					selectionMode: "catalog",
					models: [
						{ id: "gpt-default", label: "GPT Default", isDefault: true },
						{ id: "gpt-other", label: "GPT Other" },
					],
					allowCustom: false,
					refreshRecommended: false,
				},
			};
		}
		return { data: { status: "ok", project: { config: { worker: { agent: "codex" } } } } };
	});
}
