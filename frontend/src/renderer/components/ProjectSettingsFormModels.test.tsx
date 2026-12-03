import { agentCatalogResponse, getMock, mockProject, postMock, putMock, renderSettings, submitSettings } from "./ProjectSettingsForm.test.setup";
import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";

describe("ProjectSettingsForm", () => {
	it("saves Codex effort from the combined default model picker", async () => {
		getMock.mockImplementation(async (path: string) => {
			if (path === "/api/v1/agents") return agentCatalogResponse;
			if (path === "/api/v1/agents/{agent}/models") return { data: {
				agent: "codex", selectionMode: "catalog", allowCustom: false,
				models: [{ id: "gpt-test", label: "GPT Test", isDefault: true, efforts: ["low", "high"] }],
			} };
			return { data: { status: "ok", project: {
				id: "proj-1", name: "Project One", kind: "single_repo", path: "/repo/project-one",
				repo: "", defaultBranch: "main", config: {
					worker: { agent: "codex", agentConfig: { model: "gpt-test", effort: "high" } },
					orchestrator: { agent: "claude-code" },
				},
			} } };
		});
		renderSettings("proj-1", undefined, "agents");
		const picker = await screen.findByRole("button", { name: "Worker model" });
		await waitFor(() => expect(picker).toHaveTextContent("GPT Test · High"));
		expect(screen.queryByRole("button", { name: "Worker Effort" })).not.toBeInTheDocument();
		await userEvent.click(picker);
		await userEvent.click(screen.getByRole("menuitem", { name: /Reasoning effort/ }));
		await userEvent.click(screen.getByRole("menuitemradio", { name: "Low" }));
		submitSettings();
		await waitFor(() => expect(putMock).toHaveBeenCalledTimes(1));
		expect(putMock.mock.calls[0][1].body.config.worker.agentConfig).toEqual(
			expect.objectContaining({ model: "gpt-test", effort: "low" }),
		);
	});

	it("saves Claude effort from the combined model picker", async () => {
		getMock.mockImplementation(async (path: string) => {
			if (path === "/api/v1/agents") return agentCatalogResponse;
			if (path === "/api/v1/agents/{agent}/models") return { data: {
				agent: "claude-code", selectionMode: "catalog", allowCustom: false,
				models: [{ id: "claude-opus", label: "Claude Opus", isDefault: true, efforts: ["medium", "high"] }],
			} };
			return { data: { status: "ok", project: {
				id: "proj-1", name: "Project One", kind: "single_repo", path: "/repo/project-one",
				repo: "", defaultBranch: "main", config: {
					worker: { agent: "claude-code", agentConfig: { model: "claude-opus" } },
					orchestrator: { agent: "codex" },
				},
			} } };
		});
		renderSettings("proj-1", undefined, "agents");
		const picker = await screen.findByRole("button", { name: "Worker model" });
		await waitFor(() => expect(picker).toHaveTextContent("Opus · Medium"));
		expect(picker).not.toHaveTextContent("Claude");
		await userEvent.click(picker);
		expect(screen.getByRole("menuitem", { name: "Opus" })).toBeInTheDocument();
		await userEvent.click(screen.getByRole("menuitem", { name: /Reasoning effort/ }));
		await userEvent.click(screen.getByRole("menuitemradio", { name: "High" }));
		submitSettings();
		await waitFor(() => expect(putMock).toHaveBeenCalledTimes(1));
		expect(putMock.mock.calls[0][1].body.config.worker.agentConfig).toEqual(
			expect.objectContaining({ model: "claude-opus", effort: "high" }),
		);
	});

	it("shows Claude's permission setting and preserves saved permission modes", async () => {
		mockProject({
			id: "proj-1", name: "Project One", kind: "single_repo", path: "/repo/project-one",
			repo: "", defaultBranch: "main", config: {
				worker: { agent: "codex", agentConfig: { permissions: "default" } },
				orchestrator: { agent: "claude-code", agentConfig: { permissions: "default" } },
			},
		});
		renderSettings("proj-1", undefined, "agents");
		const worker = await screen.findByRole("button", { name: "Worker approval" });
		const orchestrator = screen.getByRole("button", { name: "Orchestrator approval" });
		expect(worker).toHaveTextContent("Bypass permissions");
		expect(orchestrator).toHaveTextContent("Use Claude permissions");
		await userEvent.click(worker);
		expect(screen.getAllByRole("menuitem").map((item) => item.textContent)).toEqual([
			"Auto", "Accept edits", "Bypass permissions",
		]);
		await userEvent.keyboard("{Escape}");
		await userEvent.click(orchestrator);
		expect(screen.getAllByRole("menuitem").map((item) => item.textContent)).toEqual([
			"Use Claude permissions", "Auto", "Accept edits", "Bypass permissions",
		]);
		await userEvent.keyboard("{Escape}");
		submitSettings();
		await waitFor(() => expect(putMock).toHaveBeenCalledTimes(1));
		const config = putMock.mock.calls[0][1].body.config;
		expect(config.worker.agentConfig.permissions).toBe("default");
		expect(config.orchestrator.agentConfig.permissions).toBe("default");
	});

	it("can switch back to Claude's own permission setting", async () => {
		mockProject({
			id: "proj-1", name: "Project One", kind: "single_repo", path: "/repo/project-one",
			repo: "", defaultBranch: "main", config: {
				worker: { agent: "claude-code", agentConfig: { permissions: "accept-edits" } },
				orchestrator: { agent: "claude-code" },
			},
		});
		renderSettings("proj-1", undefined, "agents");
		const worker = await screen.findByRole("button", { name: "Worker approval" });
		expect(worker).toHaveTextContent("Accept edits");
		await userEvent.click(worker);
		await userEvent.click(screen.getByRole("menuitem", { name: "Use Claude permissions" }));
		expect(worker).toHaveTextContent("Use Claude permissions");
		submitSettings();
		await waitFor(() => expect(putMock).toHaveBeenCalledTimes(1));
		expect(putMock.mock.calls[0][1].body.config.worker.agentConfig.permissions).toBe("default");
	});

	it("shows Auto for unset permissions without saving an override", async () => {
		mockProject({
			id: "proj-1", name: "Project One", kind: "single_repo", path: "/repo/project-one",
			repo: "", defaultBranch: "main", config: {
				worker: { agent: "claude-code" },
				orchestrator: { agent: "claude-code" },
			},
		});
		renderSettings("proj-1", undefined, "agents");
		expect(await screen.findByRole("button", { name: "Worker approval" })).toHaveTextContent("Auto");
		submitSettings();
		await waitFor(() => expect(putMock).toHaveBeenCalledTimes(1));
		expect(putMock.mock.calls[0][1].body.config.worker.agentConfig?.permissions).toBeUndefined();
	});

	it("resolves a legacy mode value to the catalog's marked mode", async () => {
		const project = {
			id: "proj-1", name: "Project One", kind: "single_repo", path: "/repo/project-one",
			repo: "", defaultBranch: "main", config: {
				worker: { agent: "amp", agentConfig: { mode: "default" } },
				orchestrator: { agent: "claude-code" },
			},
		};
		getMock.mockImplementation(async (path: string) => {
			if (path === "/api/v1/agents/readiness") return agentCatalogResponse;
			if (path === "/api/v1/agents/{agent}/models") return { data: {
				agentId: "amp", selectionMode: "mode", models: [
					{ id: "low", label: "Low", isDefault: true },
					{ id: "high", label: "High" },
				],
			} };
			return { data: { status: "ok", project } };
		});
		renderSettings("proj-1", undefined, "agents");
		expect(await screen.findByRole("button", { name: "Worker mode" })).toHaveTextContent("Low");
	});

	it("shows the full model catalog again after selecting a model", async () => {
		getMock.mockImplementation(async (path: string) => {
			if (path === "/api/v1/agents/readiness") return agentCatalogResponse;
			if (path === "/api/v1/agents/{agent}/models") {
				return {
					data: {
						agentId: "codex",
						selectionMode: "catalog",
						models: [
							{ id: "gpt-5.6-sol", label: "GPT-5.6 Sol", isDefault: true },
							{ id: "gpt-5.5", label: "GPT-5.5" },
							{ id: "gpt-5.4", label: "GPT-5.4" },
						],
						allowCustom: true,
						source: "official-catalog",
						fetchedAt: "2026-07-31T00:00:00Z",
						stale: false,
					},
					error: undefined,
				};
			}
			return {
				data: {
					status: "ok",
					project: {
						id: "proj-1",
						name: "Project One",
						kind: "single_repo",
						path: "/repo/project-one",
						repo: "",
						defaultBranch: "main",
						config: {
							worker: { agent: "codex" },
							orchestrator: { agent: "codex" },
						},
					},
				},
				error: undefined,
			};
		});

		renderSettings("proj-1", undefined, "agents");

		const workerModel = await screen.findByRole("button", { name: "Worker model" });
		await userEvent.click(workerModel);
		expect(screen.getByRole("searchbox", { name: "Search worker model" })).toBeInTheDocument();
		expect(screen.queryByRole("menuitem", { name: "Enter model ID…" })).not.toBeInTheDocument();
		await userEvent.click(screen.getByRole("menuitem", { name: /GPT-5\.4/ }));
		expect(workerModel).toHaveTextContent("GPT-5.4");

		await userEvent.click(workerModel);
		expect(await screen.findByRole("menuitem", { name: /GPT-5\.6 Sol/ })).toBeInTheDocument();
		expect(screen.getByRole("menuitem", { name: /GPT-5\.5/ })).toBeInTheDocument();
		expect(screen.getByRole("menuitem", { name: /GPT-5\.4/ })).toBeInTheDocument();
		expect(screen.getByRole("searchbox", { name: "Search worker model" })).toBeInTheDocument();
	});

	it("does not allow arbitrary model text for configured-only agents", async () => {
		getMock.mockImplementation(async (path: string) => {
			if (path === "/api/v1/agents") return agentCatalogResponse;
			if (path === "/api/v1/agents/{agent}/models") {
				return {
					data: {
						agentId: "opencode",
						selectionMode: "catalog",
						models: [],
						customModelEntry: "configured",
						allowCustom: false,
						source: "manual",
						fetchedAt: "2026-08-29T00:00:00Z",
						stale: false,
					},
					error: undefined,
				};
			}
			return {
				data: {
					status: "ok",
					project: {
						id: "proj-1",
						name: "Project One",
						kind: "single_repo",
						path: "/repo/project-one",
						repo: "",
						defaultBranch: "main",
						config: { worker: { agent: "opencode" }, orchestrator: { agent: "opencode" } },
					},
				},
				error: undefined,
			};
		});

		renderSettings("proj-1", undefined, "agents");

		const workerModel = await screen.findByRole("button", { name: "Worker model" });
		expect(screen.queryByRole("textbox", { name: "Worker model" })).not.toBeInTheDocument();
		await userEvent.click(workerModel);
		expect(screen.getByText("Configure the model in opencode, then refresh.")).toBeInTheDocument();
	});

	it("shows a warning when background model revalidation fails", async () => {
		getMock.mockImplementation(async (path: string) => {
			if (path === "/api/v1/agents/readiness") return agentCatalogResponse;
			if (path === "/api/v1/agents/{agent}/models") {
				return {
					data: {
						agentId: "codex",
						selectionMode: "catalog",
						models: [{ id: "gpt-5.6-sol", label: "GPT-5.6 Sol" }],
						allowCustom: true,
						source: "official-catalog",
						fetchedAt: "2026-07-31T00:00:00Z",
						validatedAt: "2026-07-31T00:00:00Z",
						refreshRecommended: true,
						stale: false,
					},
					error: undefined,
				};
			}
			return {
				data: {
					status: "ok",
					project: {
						id: "proj-1",
						name: "Project One",
						kind: "single_repo",
						path: "/repo/project-one",
						repo: "",
						defaultBranch: "main",
						config: {
							worker: { agent: "codex" },
							orchestrator: { agent: "codex" },
						},
					},
				},
				error: undefined,
			};
		});
		postMock.mockResolvedValue({ data: undefined, error: { message: "model refresh unavailable" } });

		renderSettings("proj-1", undefined, "agents");

		expect(await screen.findAllByText("model refresh unavailable")).toHaveLength(2);
		expect(screen.getByRole("button", { name: "Worker model" })).toHaveTextContent("Select model");
	});

	it("shows cached models immediately and deduplicates background revalidation", async () => {
		const cachedCatalog = {
			agentId: "codex",
			selectionMode: "catalog" as const,
			models: [{ id: "gpt-5.6-sol", label: "GPT-5.6 Sol" }],
			allowCustom: true,
			source: "official-catalog",
			fetchedAt: "2026-07-31T00:00:00Z",
			validatedAt: "2026-07-31T00:00:00Z",
			refreshRecommended: true,
			stale: false,
		};
		getMock.mockImplementation(async (path: string) => {
			if (path === "/api/v1/agents/readiness") return agentCatalogResponse;
			if (path === "/api/v1/agents/{agent}/models") return { data: cachedCatalog, error: undefined };
			return {
				data: {
					status: "ok",
					project: {
						id: "proj-1",
						name: "Project One",
						kind: "single_repo",
						path: "/repo/project-one",
						repo: "",
						defaultBranch: "main",
						config: {
							worker: { agent: "codex" },
							orchestrator: { agent: "codex" },
						},
					},
				},
				error: undefined,
			};
		});
		postMock.mockResolvedValue({
			data: { ...cachedCatalog, refreshRecommended: false, validatedAt: "2026-08-03T00:00:00Z" },
			error: undefined,
		});

		renderSettings("proj-1", undefined, "agents");

		expect(await screen.findByRole("button", { name: "Worker model" })).toHaveTextContent("Select model");
		// The stronger reviewer's own agent (claude-code) revalidates its catalog separately.
		const codexRefreshes = () => postMock.mock.calls.filter(([, init]) => init?.params?.path?.agent === "codex");
		await waitFor(() => expect(codexRefreshes()).toHaveLength(1));
		expect(postMock).toHaveBeenCalledWith("/api/v1/agents/{agent}/models/refresh", {
			params: {
				path: { agent: "codex" },
				query: { projectId: undefined, revalidate: true },
			},
		});
	});
});
