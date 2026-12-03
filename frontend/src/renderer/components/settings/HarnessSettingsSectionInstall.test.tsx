import "./HarnessSettingsSectionLogin.test.setup";
import {
	hostMocks,
	catalogWithInstalled,
	catalog,
	plans,
	findAgentRow,
	renderSection,
} from "./HarnessSettingsSection.test.setup";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import { apiClient } from "../../lib/api-client";
import { agentReadinessQueryKey, type AgentReadiness } from "../../hooks/useAgentReadinessQuery";
import { agentReadiness } from "../../test/agent-readiness-fixtures";
import { TooltipProvider } from "../ui/tooltip";
import { HarnessSettingsSection } from "./HarnessSettingsSection";

describe("HarnessSettingsSection", () => {
	it("does not expose manual readiness controls", async () => {
		vi.mocked(apiClient.GET).mockImplementation(async (path) => {
			if (path === "/api/v1/agents/readiness") return { data: catalog } as never;
			if (path === "/api/v1/agents/installers") return { data: plans } as never;
			if (path === "/api/v1/agents/install-jobs") return { data: { jobs: [] } } as never;
			if (path === "/api/v1/agents/auth-plans") return { data: { plans: [
				{ agentId: "claude-code", action: "login", launchMode: "terminal", available: true },
			] } } as never;
			return { data: undefined } as never;
		});
		renderSection();
		const row = await findAgentRow("claude-code");
		expect(await within(row).findByRole("button", { name: "Login" })).toBeInTheDocument();
		expect(within(row).queryByRole("button", { name: "Installed" })).not.toBeInTheDocument();
		expect(screen.queryByRole("button", { name: "Refresh harness status" })).not.toBeInTheDocument();
		expect(within(row).queryByRole("button", { name: "Check login" })).not.toBeInTheDocument();
		expect(within(row).queryByRole("button", { name: "Check configuration" })).not.toBeInTheDocument();
	});

	it.each(["not_checked", "install_check_unsupported"])("shows a neutral unknown state without install controls for %s", async (reasonCode) => {
		const unknown = catalogWithInstalled();
		unknown.agents[1].installation.state = "unknown";
		unknown.agents[1].installation.reasonCode = reasonCode;
		unknown.agents[1].installation.reason = reasonCode === "not_checked"
			? "Installation has not been checked yet."
			: "Installation checks are not supported for this harness.";
		vi.mocked(apiClient.GET).mockImplementation(async (path) => {
			if (path === "/api/v1/agents/readiness") return { data: unknown } as never;
			if (path === "/api/v1/agents/installers") return { data: plans } as never;
			if (path === "/api/v1/agents/install-jobs") return { data: { jobs: [] } } as never;
			if (path === "/api/v1/agents/auth-plans") return { data: { plans: [] } } as never;
			return { data: undefined } as never;
		});

		renderSection();
		const row = await findAgentRow("codex");
		expect(await within(row).findByText("Installation status unknown")).toBeInTheDocument();
		expect(within(row).queryByText("Installation checks are not supported for this harness.")).not.toBeInTheDocument();
		expect(within(row).queryByRole("button", { name: "Install" })).not.toBeInTheDocument();
	});

	it("falls back to installer plans when readiness cannot be loaded", async () => {
		vi.mocked(apiClient.GET).mockImplementation(async (path) => {
			if (path === "/api/v1/agents/readiness") return { error: { message: "readiness unavailable" } } as never;
			if (path === "/api/v1/agents/installers") return { data: plans } as never;
			if (path === "/api/v1/agents/install-jobs") return { data: { jobs: [] } } as never;
			if (path === "/api/v1/agents/auth-plans") return { data: { plans: [] } } as never;
			return { data: undefined } as never;
		});

		renderSection();
		const row = await findAgentRow("codex");
		// The readiness query retries once before surfacing its error.
		expect(await within(row).findByRole("button", { name: "Install" }, { timeout: 5_000 })).toBeInTheDocument();
		expect(within(row).queryByText("Installation status unknown")).not.toBeInTheDocument();
	});

	it("falls back to ensuring readiness when the page-open refresh fails", async () => {
		vi.mocked(apiClient.POST).mockImplementation(async (path) => {
			if (path === "/api/v1/agents/refresh") return { error: { message: "refresh failed" } } as never;
			if (path === "/api/v1/agents/readiness/ensure") return { data: catalog } as never;
			return { data: undefined } as never;
		});

		renderSection();
		await waitFor(() => expect(apiClient.POST).toHaveBeenCalledWith(
			"/api/v1/agents/readiness/ensure",
			{ body: { agentIds: [], purpose: "display" } },
		));
	});

	it("re-fetches readiness when both the page-open refresh and ensure fail", async () => {
		vi.mocked(apiClient.POST).mockImplementation(async (path) => {
			if (path === "/api/v1/agents/refresh") throw new Error("network down");
			if (path === "/api/v1/agents/readiness/ensure") throw new Error("network down");
			return { data: undefined } as never;
		});
		let readinessFetches = 0;
		vi.mocked(apiClient.GET).mockImplementation(async (path) => {
			if (path === "/api/v1/agents/readiness") {
				readinessFetches += 1;
				return { data: catalog } as never;
			}
			if (path === "/api/v1/agents/installers") return { data: plans } as never;
			if (path === "/api/v1/agents/install-jobs") return { data: { jobs: [] } } as never;
			return { data: undefined } as never;
		});

		renderSection();
		await screen.findByText("Codex");
		await waitFor(() => expect(readinessFetches).toBeGreaterThanOrEqual(2));
	});

	it("starts the fixed daemon install route and exposes retry after failure", async () => {
		const user = userEvent.setup();
		renderSection();
		const codexRow = await findAgentRow("codex");
		const install = await within(codexRow as HTMLElement).findByRole("button", { name: "Install" });
		// The first install is one click; a method picker appears only after a failure.
		expect(within(codexRow as HTMLElement).queryByRole("button", { name: "Installation method" })).toBeNull();
		await user.click(install);

		await waitFor(() => expect(apiClient.POST).toHaveBeenCalledWith("/api/v1/agents/{agent}/install", {
			params: { path: { agent: "codex" } },
			body: { method: "homebrew", operation: "install" },
		}));
		await waitFor(() => expect(codexRow).toHaveTextContent("npm failed"));
		expect(codexRow).toHaveTextContent("Retry");
		await user.click(within(codexRow as HTMLElement).getByRole("button", { name: "Retry install" }));
		await waitFor(() => expect(apiClient.POST).toHaveBeenLastCalledWith("/api/v1/agents/{agent}/install", {
			params: { path: { agent: "codex" } },
			body: { method: "homebrew", operation: "install" },
		}));
	});

	it("lets a failed install retry through another available method", async () => {
		const user = userEvent.setup();
		renderSection();
		const codexRow = await findAgentRow("codex");
		await user.click(await within(codexRow).findByRole("button", { name: "Install" }));
		await waitFor(() => expect(codexRow).toHaveTextContent("npm failed"));
		await user.click(within(codexRow).getByRole("button", { name: "Installation method" }));
		await user.click(await screen.findByRole("menuitem", { name: "npm" }));
		await user.click(within(codexRow).getByRole("button", { name: "Retry install" }));
		await waitFor(() => expect(apiClient.POST).toHaveBeenLastCalledWith("/api/v1/agents/{agent}/install", {
			params: { path: { agent: "codex" } },
			body: { method: "npm", operation: "install" },
		}));
	});

	it("automatically uses the installer available on the user's machine", async () => {
		const npmOnlyPlans = {
			agents: plans.agents.map((plan) => plan.agentId === "codex" ? {
				...plan,
				method: "npm",
				methods: plan.methods.map((method) => ({
					...method,
					available: method.id === "npm",
					recommended: method.id === "npm",
				})),
			} : plan),
		};
		vi.mocked(apiClient.GET).mockImplementation(async (path) => {
			if (path === "/api/v1/agents/readiness") return { data: catalog } as never;
			if (path === "/api/v1/agents/installers") return { data: npmOnlyPlans } as never;
			if (path === "/api/v1/agents/install-jobs") return { data: { jobs: [] } } as never;
			return { data: undefined } as never;
		});
		const user = userEvent.setup();
		renderSection();
		const row = await findAgentRow("codex");

		await within(row).findByRole("button", { name: "Install" });
		expect(within(row).queryByRole("combobox", { name: "Installation method" })).not.toBeInTheDocument();
		await user.click(within(row).getByRole("button", { name: "Install" }));

		await waitFor(() => expect(apiClient.POST).toHaveBeenCalledWith("/api/v1/agents/{agent}/install", {
			params: { path: { agent: "codex" } },
			body: { method: "npm", operation: "install" },
		}));
	});

	it("does not treat a historical successful job as current installation inventory", async () => {
		vi.mocked(apiClient.GET).mockImplementation(async (path) => {
			if (path === "/api/v1/agents/readiness") return { data: catalog } as never;
			if (path === "/api/v1/agents/installers") return { data: plans } as never;
			if (path === "/api/v1/agents/install-jobs") return { data: { jobs: [{ target: "codex", status: "succeeded", method: "npm", updatedAt: "2026-08-01T00:00:00Z" }] } } as never;
			return { data: undefined } as never;
		});
		renderSection();
		const row = await findAgentRow("codex");
		await within(row).findByRole("button", { name: "Install" });
		expect(within(row).getByRole("button", { name: "Install" })).toBeEnabled();
		expect(apiClient.POST).not.toHaveBeenCalledWith("/api/v1/agents/{agent}/probe", expect.anything());
	});

	it("probes the installed harness after an observed install completes", async () => {
		let installed = false;
		let installerFetches = 0;
		let jobFetches = 0;
		vi.mocked(apiClient.GET).mockImplementation(async (path) => {
			if (path === "/api/v1/agents/readiness") return { data: installed ? catalogWithInstalled("claude-code", "codex") : catalog } as never;
			if (path === "/api/v1/agents/installers") {
				installerFetches += 1;
				return { data: plans } as never;
			}
			if (path === "/api/v1/agents/install-jobs") {
				jobFetches += 1;
				return { data: { jobs: [{
					target: "codex",
					status: jobFetches === 1 ? "installing" : "succeeded",
					method: "npm",
					updatedAt: "2026-08-31T00:00:00Z",
				}] } } as never;
			}
			return { data: undefined } as never;
		});
		vi.mocked(apiClient.POST).mockImplementation(async (path) => {
			if (path === "/api/v1/agents/{agent}/probe") {
				installed = true;
				return { data: { agent: { id: "codex", label: "Codex" }, supported: true, installed: true } } as never;
			}
			if (path === "/api/v1/agents/readiness/ensure") {
				return { data: installed ? catalogWithInstalled("claude-code", "codex") : catalog } as never;
			}
			return { data: undefined } as never;
		});
		renderSection();
		const row = await findAgentRow("codex");
		await waitFor(() => expect(apiClient.POST).toHaveBeenCalledWith("/api/v1/agents/{agent}/probe", { params: { path: { agent: "codex" } } }), { timeout: 3_000 });
		await waitFor(() => expect(row).toHaveTextContent("Installed"));
		await waitFor(() => expect(installerFetches).toBe(2));
	});

	it.each(["authorized", "unauthorized"] as const)("updates a mounted readiness consumer after installation returns %s", async (authentication) => {
		const initial = { agents: [
			agentReadiness("claude-code", "Claude Code"),
			agentReadiness("codex", "Codex", { installation: "not_installed", authentication: "unknown" }),
		] };
		let probed = false;
		const updated = agentReadiness("codex", "Codex", { authentication });
		vi.mocked(apiClient.GET).mockImplementation(async (path) => {
			if (path === "/api/v1/agents/readiness") return { data: initial } as never;
			if (path === "/api/v1/agents/installers") return { data: plans } as never;
			if (path === "/api/v1/agents/install-jobs") return { data: { jobs: [] } } as never;
			return { data: undefined } as never;
		});
		vi.mocked(apiClient.POST).mockImplementation(async (path) => {
			if (path === "/api/v1/agents/readiness/ensure") return { data: probed ? { agents: [updated] } : initial } as never;
			if (path === "/api/v1/agents/{agent}/install") return { data: { target: "codex", status: "succeeded", method: "homebrew", updatedAt: "2026-09-19T00:00:00Z" } } as never;
			if (path === "/api/v1/agents/{agent}/probe") {
				probed = true;
				return { data: { agent: { id: "codex", authStatus: authentication }, installed: true } } as never;
			}
			return { data: undefined } as never;
		});
		const { client } = renderSection(undefined, "codex");
		const selector = screen.getByTestId("originating-selector");
		await waitFor(() => expect(selector).toHaveTextContent("not_ready"));
		const row = await findAgentRow("codex");
		await userEvent.click(await within(row).findByRole("button", { name: "Install" }));

		await waitFor(() => expect(row).toHaveTextContent(authentication === "authorized" ? "Connected" : "Installed"));
		await waitFor(() => expect(selector).toHaveTextContent(authentication === "authorized" ? /^ready$/ : /^not_ready$/));
		expect(client.getQueryData<AgentReadiness>(agentReadinessQueryKey)?.agents).toEqual([initial.agents[0], updated]);
		expect(screen.getByTestId("originating-selector")).toBe(selector);
	});

	it("updates a mounted readiness consumer when the Harness authentication terminal completes", async () => {
		const initial = { agents: [
			agentReadiness("claude-code", "Claude Code"),
			agentReadiness("codex", "Codex", { authentication: "unauthorized" }),
		] };
		const authorized = agentReadiness("codex", "Codex");
		let probed = false;
		vi.mocked(apiClient.GET).mockImplementation(async (path) => {
			if (path === "/api/v1/agents/readiness") return { data: initial } as never;
			if (path === "/api/v1/agents/auth-plans") return { data: { plans: [{ agentId: "codex", action: "login", launchMode: "terminal", available: true, logoutCommand: "codex logout" }] } } as never;
			if (path === "/api/v1/agents/installers") return { data: plans } as never;
			if (path === "/api/v1/agents/install-jobs") return { data: { jobs: [] } } as never;
			return { data: undefined } as never;
		});
		vi.mocked(apiClient.POST).mockImplementation(async (path) => {
			if (path === "/api/v1/agents/readiness/ensure") return { data: probed ? { agents: [authorized] } : initial } as never;
			if (path === "/api/v1/agents/{agent}/auth") return { data: {
				agentId: "codex", action: "login", terminal: { handleId: "auth-codex", projectId: null, sessionId: null, workingDir: "/tmp", title: "Codex login", createdAt: "2026-09-19T00:00:00Z" },
			} } as never;
			if (path === "/api/v1/agents/{agent}/probe") {
				probed = true;
				return { data: { agent: { id: "codex", authStatus: "authorized" }, installed: true } } as never;
			}
			return { data: undefined } as never;
		});
		vi.spyOn(apiClient, "DELETE").mockResolvedValue({ data: undefined } as never);
		Object.defineProperty(HTMLElement.prototype, "scrollIntoView", { configurable: true, value: vi.fn() });
		const { client } = renderSection(undefined, "codex");
		const selector = screen.getByTestId("originating-selector");
		await waitFor(() => expect(selector).toHaveTextContent("not_ready"));
		const row = await findAgentRow("codex");
		await userEvent.click(await within(row).findByRole("button", { name: "Login" }));
		await userEvent.click(await screen.findByRole("button", { name: "Complete login terminal" }));

		await waitFor(() => expect(selector).toHaveTextContent(/^ready$/));
		expect(client.getQueryData<AgentReadiness>(agentReadinessQueryKey)?.agents).toEqual([initial.agents[0], authorized]);
		expect(screen.getByTestId("originating-selector")).toBe(selector);
		await waitFor(() => expect(screen.queryByRole("button", { name: "Complete login terminal" })).not.toBeInTheDocument());
	});

	it("admits only one install request per harness while the first POST is pending", async () => {
		let resolveInstall!: (value: unknown) => void;
		let installCalls = 0;
		const pendingInstall = new Promise((resolve) => { resolveInstall = resolve; });
		vi.mocked(apiClient.POST).mockImplementation(async (path) => {
			if (path === "/api/v1/agents/{agent}/install") {
				installCalls += 1;
				return await pendingInstall as never;
			}
			return { data: undefined } as never;
		});
		const user = userEvent.setup();
		renderSection();
		const row = await findAgentRow("codex");
		const button = await within(row).findByRole("button", { name: "Install" });
		await user.dblClick(button);
		expect(installCalls).toBe(1);
		resolveInstall({ data: { target: "codex", status: "installing", method: "homebrew" } });
		await waitFor(() => expect(row).toHaveTextContent("Installing…"));
	});

	it("hydrates interrupted jobs and offers verification", async () => {
		vi.mocked(apiClient.GET).mockImplementation(async (path) => {
			if (path === "/api/v1/agents/readiness") return { data: catalog } as never;
			if (path === "/api/v1/agents/installers") return { data: plans } as never;
			if (path === "/api/v1/agents/install-jobs") return { data: { jobs: [{ target: "codex", status: "interrupted", method: "npm", error: "Tallpine restarted", output: "partial output", expectedDestination: "/Users/test/.npm/bin/codex" }] } } as never;
			return { data: undefined } as never;
		});
		vi.mocked(apiClient.POST).mockImplementation(async (path) => {
			if (path === "/api/v1/agents/{agent}/verify") return { data: { target: "codex", status: "verifying" } } as never;
			if (path === "/api/v1/agents/{agent}/install") return { data: { target: "codex", status: "installing", method: "npm" } } as never;
			return { data: undefined } as never;
		});
		const user = userEvent.setup();
		renderSection();
		const row = await findAgentRow("codex");
		await waitFor(() => expect(row).toHaveTextContent("Interrupted"));
		await user.click(within(row).getByRole("button", { name: "Verify again" }));
		expect(apiClient.POST).toHaveBeenCalledWith("/api/v1/agents/{agent}/verify", { params: { path: { agent: "codex" } } });
		await waitFor(() => expect(row).toHaveTextContent("Verifying…"));
	});

	it("shows and copies daemon diagnostics", async () => {
		vi.mocked(apiClient.GET).mockImplementation(async (path) => {
			if (path === "/api/v1/agents/readiness") return { data: catalog } as never;
			if (path === "/api/v1/agents/installers") return { data: plans } as never;
			if (path === "/api/v1/agents/install-jobs") return { data: { jobs: [{ target: "codex", status: "failed", method: "npm", error: "exit status 1", output: "permission denied", expectedDestination: "/Users/test/.npm/bin/codex" }] } } as never;
			if (path === "/api/v1/usage/sessions/memory") {
				return { data: {
					sessions: [{ sessionId: "s1", rssBytes: 641_728_512, processCount: 3, cpuPercent: 0, sampledAt: "2026-09-22T00:00:00Z", processes: [] }],
					app: { rssBytes: 2 * 1024 ** 3, processCount: 20, cpuPercent: 12 },
					system: { totalBytes: 32 * 1024 ** 3, availableBytes: 4 * 1024 ** 3, swapTotalBytes: 0, swapUsedBytes: 0, swapBytesPerSec: 0, cpuCount: 8, load1: 1.25, cpuPercent: 30, pressureRaw: 5, pressureSource: "psi" },
				} } as never;
			}
			return { data: undefined } as never;
		});
		const user = userEvent.setup();
		renderSection();
		const row = await findAgentRow("codex");
		await user.click(await within(row).findByRole("button", { name: "Show diagnostics" }));
		expect(row).toHaveTextContent("permission denied");
		expect(row).toHaveTextContent("/Users/test/.npm/bin/codex");
		await user.click(within(row).getByRole("button", { name: "Copy diagnostics" }));
		await waitFor(() => expect(window.tallpine!.clipboard.writeText).toHaveBeenCalled());
		const copied = vi.mocked(window.tallpine!.clipboard.writeText).mock.calls.at(-1)![0] as string;
		// The machine the install died on is part of the report.
		expect(copied).toContain("permission denied");
		expect(copied).toContain("Memory: Tallpine 2.0 GB · available 4.0 GB of 32.0 GB");
		expect(copied).toContain("CPU: 30% of 8 cores · load 1.25");
		expect(copied).toContain("Live sessions: 1 · 612 MB");
	});

	it("copies the remote host's machine numbers, not this computer's", async () => {
		hostMocks.connected = ["remote-1"];
		try {
			const memory = (availableGB: number, cores: number) => ({ data: {
				sessions: [],
				app: { rssBytes: 1024 ** 3, processCount: 4, cpuPercent: 2 },
				system: { totalBytes: 64 * 1024 ** 3, availableBytes: availableGB * 1024 ** 3, swapTotalBytes: 0, swapUsedBytes: 0, swapBytesPerSec: 0, cpuCount: cores, load1: 0.5, cpuPercent: 10, pressureRaw: 0, pressureSource: "psi" },
			} });
			hostMocks.remoteGET.mockImplementation(async (path: string) => {
				if (path === "/api/v1/agents/readiness") return { data: catalog };
				if (path === "/api/v1/agents/installers") return { data: plans };
				if (path === "/api/v1/agents/install-jobs") return { data: { jobs: [{ target: "codex", status: "failed", method: "npm", error: "exit status 1", output: "remote failure" }] } };
				if (path === "/api/v1/usage/sessions/memory") return memory(48, 32);
				return { data: undefined };
			});
			// Readiness refreshes and installs answer the same as this computer's.
			hostMocks.remotePOST.mockImplementation((path: never, init: never) => apiClient.POST(path, init));
			vi.mocked(apiClient.GET).mockImplementation(async (path) => {
				if (path === "/api/v1/usage/sessions/memory") return memory(3, 8) as never;
				return { data: undefined } as never;
			});
			const user = userEvent.setup();
			const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
			render(
				<QueryClientProvider client={client}>
					<TooltipProvider>
						<HarnessSettingsSection hostId="remote-1" />
					</TooltipProvider>
				</QueryClientProvider>,
			);
			const row = await findAgentRow("codex");
			await user.click(await within(row).findByRole("button", { name: "Show diagnostics" }));
			await user.click(within(row).getByRole("button", { name: "Copy diagnostics" }));
			await waitFor(() => expect(window.tallpine!.clipboard.writeText).toHaveBeenCalled());
			const copied = vi.mocked(window.tallpine!.clipboard.writeText).mock.calls.at(-1)![0] as string;
			expect(copied).toContain("remote failure");
			expect(copied).toContain("available 48.0 GB of 64.0 GB");
			expect(copied).toContain("of 32 cores");
			expect(apiClient.GET).not.toHaveBeenCalledWith("/api/v1/usage/sessions/memory", expect.anything());
		} finally {
			hostMocks.connected = [];
			hostMocks.remoteGET.mockReset();
			hostMocks.remotePOST.mockReset();
		}
	});

	it("leaves load out of copied diagnostics on a platform with no load average", async () => {
		vi.mocked(apiClient.GET).mockImplementation(async (path) => {
			if (path === "/api/v1/agents/readiness") return { data: catalog } as never;
			if (path === "/api/v1/agents/installers") return { data: plans } as never;
			if (path === "/api/v1/agents/install-jobs") return { data: { jobs: [{ target: "codex", status: "failed", method: "npm", error: "exit status 1", output: "permission denied", expectedDestination: "/Users/test/.npm/bin/codex" }] } } as never;
			if (path === "/api/v1/usage/sessions/memory") {
				return { data: {
					sessions: [],
					app: { rssBytes: 2 * 1024 ** 3, processCount: 20, cpuPercent: 12 },
					// Windows reports load1 = -1 to mean "no such concept here", not 0.
					system: { totalBytes: 32 * 1024 ** 3, availableBytes: 4 * 1024 ** 3, swapTotalBytes: 0, swapUsedBytes: 0, swapBytesPerSec: 0, cpuCount: 8, load1: -1, cpuPercent: 30, pressureRaw: 5, pressureSource: "available_pct" },
				} } as never;
			}
			return { data: undefined } as never;
		});
		const user = userEvent.setup();
		renderSection();
		const row = await findAgentRow("codex");
		await user.click(await within(row).findByRole("button", { name: "Show diagnostics" }));
		await user.click(within(row).getByRole("button", { name: "Copy diagnostics" }));
		await waitFor(() => expect(window.tallpine!.clipboard.writeText).toHaveBeenCalled());
		const copied = vi.mocked(window.tallpine!.clipboard.writeText).mock.calls.at(-1)![0] as string;
		expect(copied).toContain("CPU: 30% of 8 cores");
		expect(copied).not.toContain("load");
	});

	it("still copies diagnostics when the host cannot be measured", async () => {
		vi.mocked(apiClient.GET).mockImplementation(async (path) => {
			if (path === "/api/v1/agents/readiness") return { data: catalog } as never;
			if (path === "/api/v1/agents/installers") return { data: plans } as never;
			if (path === "/api/v1/agents/install-jobs") return { data: { jobs: [{ target: "codex", status: "failed", method: "npm", error: "exit status 1", output: "permission denied" }] } } as never;
			if (path === "/api/v1/usage/sessions/memory") return { error: { code: "MEMORY_UNSUPPORTED" } } as never;
			return { data: undefined } as never;
		});
		const user = userEvent.setup();
		renderSection();
		const row = await findAgentRow("codex");
		await user.click(await within(row).findByRole("button", { name: "Show diagnostics" }));
		await user.click(within(row).getByRole("button", { name: "Copy diagnostics" }));
		await waitFor(() => expect(window.tallpine!.clipboard.writeText).toHaveBeenCalled());
		const copied = vi.mocked(window.tallpine!.clipboard.writeText).mock.calls.at(-1)![0] as string;
		expect(copied).toContain("permission denied");
		expect(copied).not.toContain("Machine");
	});

	it("surfaces install job polling failures", async () => {
		vi.mocked(apiClient.GET).mockImplementation(async (path) => {
			if (path === "/api/v1/agents/readiness") return { data: catalog } as never;
			if (path === "/api/v1/agents/installers") return { data: plans } as never;
			if (path === "/api/v1/agents/install-jobs") return { error: { error: { message: "Could not poll installation status." } } } as never;
			return { data: undefined } as never;
		});
		renderSection();
		expect(await screen.findByText("Could not poll installation status.")).toBeInTheDocument();
	});
});
