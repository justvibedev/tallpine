import { loginWithProbeResults, mockClaudeLogin } from "./HarnessSettingsSectionLogin.test.setup";
import {
	hostMocks,
	terminalFocusRequested,
	terminalStateCallback,
	catalogWithInstalled,
	catalog,
	plans,
	findListRow,
	findAgentRow,
	renderSection,
	readyCatalog,
	mockInstalledOperations,
} from "./HarnessSettingsSection.test.setup";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
	act,
	cleanup,
	render,
	screen,
	waitFor,
	within,
} from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import { apiClient } from "../../lib/api-client";
import { tallpineBridge } from "../../lib/bridge";
import { agentReadiness } from "../../test/agent-readiness-fixtures";
import { TooltipProvider } from "../ui/tooltip";
import { HarnessSettingsSection } from "./HarnessSettingsSection";

describe("HarnessSettingsSection", () => {
	it("keeps updates and displayed versions scoped to the selected host", async () => {
		mockInstalledOperations("npm");
		hostMocks.connected = ["remote-1"];
		const localGET = vi.mocked(apiClient.GET).getMockImplementation()!;
		hostMocks.remoteGET.mockImplementation(async (path: string, options: unknown) => {
			if (path === "/api/v1/agents/{agent}/update-advisory") return { data: {
				agentId: "codex", status: (options as { params: { path: { agent: string } } }).params.path.agent === "codex" ? "behind_latest" : "current", currentVersion: "9.4.0", latestVersion: "9.5.0", source: "homebrew",
			} };
			return (localGET as (path: string, options: unknown) => Promise<unknown>)(path, options);
		});
		hostMocks.remotePOST.mockImplementation(async (path: string) => {
			if (path === "/api/v1/agents/{agent}/install") return { data: { target: "codex", method: "homebrew", status: "installing", startedAt: "2026-10-07T00:00:00Z" } };
			return { data: readyCatalog() };
		});
		try {
			renderSection();
			await within(await findListRow("codex")).findByRole("img", { name: "v1.3.0 available" });
			await userEvent.click(screen.getByRole("button", { name: "Computer" }));
			await userEvent.click(screen.getByRole("menuitem", { name: "remote-1" }));
			await waitFor(() => expect(within(document.querySelector<HTMLElement>('button[data-agent="codex"]')!).getByRole("img", { name: "v9.5.0 available" })).toBeInTheDocument());
			const row = await findAgentRow("codex");
			expect(within(row).getByText("v9.4.0")).toBeInTheDocument();
			expect(within(row).queryByText("v1.2.3")).toBeNull();
			expect(within(row).getByText("v9.5.0 available")).toBeInTheDocument();
			await userEvent.click(within(row).getByRole("button", { name: "Update" }));
			await waitFor(() => expect(hostMocks.remotePOST).toHaveBeenCalledWith("/api/v1/agents/{agent}/install", expect.anything()));
			expect(hostMocks.remotePOST).toHaveBeenCalledWith("/api/v1/agents/{agent}/install", { params: { path: { agent: "codex" } }, body: { method: "homebrew", operation: "update", expectedVersion: "9.5.0" } });
			expect(apiClient.POST).not.toHaveBeenCalledWith("/api/v1/agents/{agent}/install", expect.anything());
		} finally {
			hostMocks.connected = [];
			hostMocks.remoteGET.mockReset();
			hostMocks.remotePOST.mockReset();
		}
	});







	it("refreshes local readiness in the background without a Refresh login button", async () => {
		const authorized = { agents: [agentReadiness("claude-code", "Claude Code", { authentication: "authorized" })] };
		vi.mocked(apiClient.GET).mockImplementation(async (path) => {
			if (path === "/api/v1/agents/readiness") return { data: authorized } as never;
			if (path === "/api/v1/agents/auth-plans") return { data: { plans: [{ agentId: "claude-code", action: "login", launchMode: "terminal", available: true }] } } as never;
			if (path === "/api/v1/agents/installers") return { data: { agents: [] } } as never;
			if (path === "/api/v1/agents/install-jobs") return { data: { jobs: [] } } as never;
			return { data: undefined } as never;
		});
		vi.mocked(apiClient.POST).mockResolvedValue({ data: authorized } as never);
		renderSection();

		const row = await findAgentRow("claude-code");
		expect(await within(row).findByText("Connected")).toBeInTheDocument();
		expect(within(row).queryByRole("button", { name: "Refresh login" })).toBeNull();
		expect(apiClient.POST).toHaveBeenCalledWith("/api/v1/agents/refresh");
		expect(within(row).queryByRole("button", { name: "Login" })).toBeNull();
		expect(within(row).queryByRole("button", { name: "Authorized" })).toBeNull();
	});


	it("lets the Settings body scroll on the harness page and filters rows from the search box", async () => {
		const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
		render(
			<QueryClientProvider client={client}>
				<TooltipProvider>
					<div className="settings-thin-scrollbar" data-testid="settings-body"><HarnessSettingsSection /></div>
				</TooltipProvider>
			</QueryClientProvider>,
		);
		const body = screen.getByTestId("settings-body");
		await findListRow("codex");
		// The page body is the only scroll container: nothing pins it to the top.
		body.scrollTop = 200;
		body.dispatchEvent(new Event("scroll"));
		expect(body.scrollTop).toBe(200);
		await userEvent.type(screen.getByRole("textbox", { name: "Search harnesses" }), "no-such-harness");
		await waitFor(() => expect(screen.queryByRole("button", { name: /codex/i })).toBeNull());
	});

	it("opens a targeted harness page without scrolling the dialog, focuses Install, and highlights it for two seconds once", async () => {
		const scrollIntoView = vi.fn();
		const setTimeoutSpy = vi.spyOn(window, "setTimeout");
		Object.defineProperty(HTMLElement.prototype, "scrollIntoView", { configurable: true, value: scrollIntoView });
		const view = renderSection("codex");
		const row = await findAgentRow("codex");
		const install = await within(row).findByRole("button", { name: "Install" });

		await waitFor(() => expect(document.activeElement).toBe(install));
		// The dialog body does not scroll while a page is open; scrolling it shifted the page out of view.
		expect(scrollIntoView).not.toHaveBeenCalled();
		expect(row).toHaveAttribute("data-focus-highlighted");
		// The page replaces the list, so its search steps aside.
		expect(screen.queryByRole("textbox", { name: "Search harnesses" })).toBeNull();

		const highlightTimeout = setTimeoutSpy.mock.calls.find(([, delay]) => delay === 2_000)?.[0];
		expect(highlightTimeout).toBeTypeOf("function");
		act(() => highlightTimeout?.());
		expect(row).not.toHaveAttribute("data-focus-highlighted");

		view.rerender(
			<QueryClientProvider client={view.client}>
				<TooltipProvider>
					<HarnessSettingsSection focusAgentId="cursor" />
				</TooltipProvider>
			</QueryClientProvider>,
		);
		expect(scrollIntoView).not.toHaveBeenCalled();
	});

	it("focuses Login for an installed harness when authentication is required", async () => {
		vi.mocked(apiClient.GET).mockImplementation(async (path) => {
			if (path === "/api/v1/agents/readiness") return { data: catalog } as never;
			if (path === "/api/v1/agents/installers") return { data: plans } as never;
			if (path === "/api/v1/agents/install-jobs") return { data: { jobs: [] } } as never;
			if (path === "/api/v1/agents/auth-plans") {
				return { data: { plans: [{ agentId: "claude-code", action: "login", launchMode: "terminal", available: true }] } } as never;
			}
			return { data: undefined } as never;
		});
		Object.defineProperty(HTMLElement.prototype, "scrollIntoView", { configurable: true, value: vi.fn() });
		renderSection("claude-code");
		const row = await findAgentRow("claude-code");
		const login = await within(row).findByRole("button", { name: "Login" });

		await waitFor(() => expect(document.activeElement).toBe(login));
	});

	it("falls back to the Account tab when the targeted harness has no primary action", async () => {
		Object.defineProperty(HTMLElement.prototype, "scrollIntoView", { configurable: true, value: vi.fn() });
		renderSection("claude-code");
		const row = await findAgentRow("claude-code");

		await waitFor(() => expect(document.activeElement).toBe(within(row).getByRole("tab", { name: "Account" })));
	});

	it("does not scroll, focus, or highlight for an unknown harness id", async () => {
		const scrollIntoView = vi.fn();
		Object.defineProperty(HTMLElement.prototype, "scrollIntoView", { configurable: true, value: scrollIntoView });
		renderSection("not-a-harness");
		await screen.findByText("Codex");
		await waitFor(() => expect(apiClient.GET).toHaveBeenCalledWith("/api/v1/agents/install-jobs"));

		expect(scrollIntoView).not.toHaveBeenCalled();
		expect(document.querySelector("[data-focus-highlighted]")).toBeNull();
		expect(document.activeElement).toBe(document.body);
	});

	it("shows installed harnesses and install actions without authentication UI", async () => {
		renderSection();
		// The list carries status as a tooltip; the harness page states it.
		await waitFor(async () => expect(await findListRow("claude-code")).toHaveAccessibleDescription("Installed"), { timeout: 10_000 });
		expect(await findListRow("codex")).toBeInTheDocument();
		const page = await findAgentRow("claude-code");
		expect(within(page).getAllByText("Installed").length).toBeGreaterThan(0);
		expect(screen.queryByText(/sign in/i)).not.toBeInTheDocument();
	});

	it("shows the authentication action for an installed agent and opens documentation", async () => {
		vi.mocked(apiClient.GET).mockImplementation(async (path) => {
			if (path === "/api/v1/agents/readiness") return { data: catalog } as never;
			if (path === "/api/v1/agents/installers") return { data: plans } as never;
			if (path === "/api/v1/agents/install-jobs") return { data: { jobs: [] } } as never;
			if (path === "/api/v1/agents/auth-plans") {
				return { data: { plans: [{ agentId: "claude-code", action: "login", launchMode: "documentation", available: true, documentationUrl: "https://example.test/login" }] } } as never;
			}
			return { data: undefined } as never;
		});
		const openExternal = vi.spyOn(tallpineBridge.app, "openExternal").mockResolvedValue(undefined);
		renderSection();
		const row = await findAgentRow("claude-code");
		const login = await within(row).findByRole("button", { name: "Login" });
		await userEvent.click(login);
		expect(openExternal).toHaveBeenCalledWith("https://example.test/login");
	});

	it("shows cached readiness while silently refreshing when the page opens", async () => {
		const refreshed = catalogWithInstalled("claude-code", "codex");
		let current = catalog;
		let resolveRefresh!: (value: { data: typeof refreshed }) => void;
		const pendingRefresh = new Promise<{ data: typeof refreshed }>((resolve) => { resolveRefresh = resolve; });
		vi.mocked(apiClient.GET).mockImplementation(async (path) => {
			if (path === "/api/v1/agents/readiness") return { data: current } as never;
			if (path === "/api/v1/agents/installers") return { data: plans } as never;
			if (path === "/api/v1/agents/install-jobs") return { data: { jobs: [] } } as never;
			if (path === "/api/v1/agents/auth-plans") return { data: { plans: [] } } as never;
			return { data: undefined } as never;
		});
		vi.mocked(apiClient.POST).mockImplementation(async (path) => {
			if (path === "/api/v1/agents/refresh") return await pendingRefresh as never;
			return { data: undefined } as never;
		});

		renderSection();
		const row = await findAgentRow("codex");

		await waitFor(() => expect(apiClient.POST).toHaveBeenCalledWith("/api/v1/agents/refresh"));
		await within(row).findByRole("button", { name: "Install" });
		expect(screen.queryByRole("button", { name: "Refresh harness status" })).not.toBeInTheDocument();
		expect(screen.queryByText("Checking…")).not.toBeInTheDocument();
		await act(async () => {
			current = refreshed;
			resolveRefresh({ data: refreshed });
		});
		await waitFor(() => {
			expect(within(row).getByText("Installed")).toBeInTheDocument();
			expect(within(row).queryByRole("button", { name: "Install" })).toBeNull();
		});
	});

	it("runs a fresh authentication check after terminal completion", async () => {
		const authorized = catalogWithInstalled("claude-code");
		authorized.agents[0].authentication.state = "authorized";
		let probeCalls = 0;
		vi.mocked(apiClient.GET).mockImplementation(async (path) => {
			if (path === "/api/v1/agents/readiness") return { data: catalog } as never;
			if (path === "/api/v1/agents/installers") return { data: plans } as never;
			if (path === "/api/v1/agents/install-jobs") return { data: { jobs: [] } } as never;
			if (path === "/api/v1/agents/auth-plans") return { data: { plans: [
				{ agentId: "claude-code", action: "login", launchMode: "terminal", available: true },
			] } } as never;
			return { data: undefined } as never;
		});
		vi.mocked(apiClient.POST).mockImplementation(async (path) => {
			if (path === "/api/v1/agents/{agent}/probe") {
				probeCalls += 1;
				return { data: { agent: { id: "claude-code", label: "Claude Code", authStatus: "authorized" }, supported: true, installed: true } } as never;
			}
			if (path === "/api/v1/agents/readiness/ensure") return { data: authorized } as never;
			if (path === "/api/v1/agents/{agent}/auth") return { data: {
				agentId: "claude-code",
				action: "login",
				guidance: "Complete login in the terminal.",
				terminal: {
					handleId: "auth-terminal-1",
					title: "Claude Code login",
					workingDir: "/tmp",
					createdAt: "2026-09-15T00:00:00Z",
				},
			} } as never;
			return { data: undefined } as never;
		});
		const close = vi.spyOn(apiClient, "DELETE").mockResolvedValue({ data: undefined } as never);
		const user = userEvent.setup();

		renderSection();
		const row = await findAgentRow("claude-code");
		const login = await within(row).findByRole("button", { name: "Login" });
		await user.click(login);
		await within(row).findByTestId("inline-terminal-body");
		expect(terminalStateCallback.value).toBeDefined();
		expect(terminalFocusRequested.value).toBe(false);

		act(() => terminalStateCallback.value?.("attached"));
		await waitFor(() => expect(terminalFocusRequested.value).toBe(true));

		act(() => terminalStateCallback.value?.("exited"));
		await waitFor(() => expect(probeCalls).toBe(1));

		await waitFor(() => expect(close).toHaveBeenCalledWith("/api/v1/shell-terminals/{handleId}", {
			params: { path: { handleId: "auth-terminal-1" } },
		}));
		await waitFor(() => expect(within(row).queryByTestId("inline-terminal-body")).not.toBeInTheDocument());
	});

	// The task composer's "Log in" shortcut opens this page asking it to start
	// the login, so the user lands in the same flow the row's button runs.
	it("starts the focused harness login once when opened from a login shortcut", async () => {
		const calls = mockClaudeLogin();
		Object.defineProperty(HTMLElement.prototype, "scrollIntoView", { configurable: true, value: vi.fn() });
		const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
		render(
			<QueryClientProvider client={client}>
				<TooltipProvider>
					<HarnessSettingsSection focusAgentId="claude-code" startLogin />
				</TooltipProvider>
			</QueryClientProvider>,
		);
		const row = await findAgentRow("claude-code");
		await within(row).findByTestId("inline-terminal-body");
		expect(calls.auth).toBe(1);
	});

	// A login fixed here must clear a stale model-discovery error in an open
	// task composer without the user pressing refresh.
	it("invalidates the harness's cached model catalogs after a login check", async () => {
		const calls = mockClaudeLogin();
		const user = userEvent.setup();
		const { client } = renderSection();
		const local = ["agent-models", "claude-code", ""] as const;
		const otherAgent = ["agent-models", "codex", ""] as const;
		client.setQueryData(local, { agentId: "claude-code", models: [], warning: "OAuth access token has expired." });
		client.setQueryData(otherAgent, { agentId: "codex", models: [] });
		const row = await findAgentRow("claude-code");
		await user.click(await within(row).findByRole("button", { name: "Login" }));
		await within(row).findByTestId("inline-terminal-body");
		expect(client.getQueryState(local)?.isInvalidated).toBe(false);

		act(() => terminalStateCallback.value?.("exited"));
		await waitFor(() => expect(calls.probe).toBeGreaterThan(0));
		await waitFor(() => expect(client.getQueryState(local)?.isInvalidated).toBe(true));
		expect(client.getQueryState(otherAgent)?.isInvalidated).toBe(false);
	});

	it("shows login guidance only when it asks for an action outside the terminal", async () => {
		const { row, exit } = await loginWithProbeResults(["authorized"], Number.POSITIVE_INFINITY);
		expect(within(row).queryByText("Complete login in the terminal.")).toBeNull();
		exit();
		await waitFor(() => expect(within(row).queryByTestId("inline-terminal-body")).not.toBeInTheDocument());
		cleanup();

		const withAction = await loginWithProbeResults(["authorized"], Number.POSITIVE_INFINITY, "/login\r");
		expect(within(withAction.row).getByText("Complete login in the terminal.")).toBeInTheDocument();
	});

	it("re-checks a login whose first post-login check fails transiently", async () => {
		const { row, close, probeCalls, exit } = await loginWithProbeResults(["unauthorized", "authorized"], Number.POSITIVE_INFINITY);
		exit();

		await waitFor(() => expect(within(row).queryByTestId("inline-terminal-body")).not.toBeInTheDocument(), { timeout: 5_000 });
		expect(probeCalls()).toBe(2);
		expect(close).toHaveBeenCalledWith("/api/v1/shell-terminals/{handleId}", { params: { path: { handleId: "auth-terminal-1" } } });
	});

	it("closes a login panel it could not confirm once the harness reads as logged in", async () => {
		// Every post-login probe misses, but the daemon's readiness later reports
		// the harness logged in.
		const { row, probeCalls, exit } = await loginWithProbeResults(["unauthorized"], 4);
		exit();

		await waitFor(() => expect(probeCalls()).toBe(4), { timeout: 8_000 });
		await waitFor(() => expect(within(row).queryByTestId("inline-terminal-body")).not.toBeInTheDocument(), { timeout: 5_000 });
	}, 15_000);

	it("refreshes authentication when the user closes the login terminal", async () => {
		const authorized = catalogWithInstalled("claude-code");
		authorized.agents[0].authentication.state = "authorized";
		vi.mocked(apiClient.GET).mockImplementation(async (path) => {
			if (path === "/api/v1/agents/readiness") return { data: catalog } as never;
			if (path === "/api/v1/agents/installers") return { data: plans } as never;
			if (path === "/api/v1/agents/install-jobs") return { data: { jobs: [] } } as never;
			if (path === "/api/v1/agents/auth-plans") return { data: { plans: [
				{ agentId: "claude-code", action: "login", launchMode: "terminal", available: true },
			] } } as never;
			return { data: undefined } as never;
		});
		vi.mocked(apiClient.POST).mockImplementation(async (path) => {
			if (path === "/api/v1/agents/{agent}/probe") {
				return { data: { agent: { id: "claude-code", label: "Claude Code", authStatus: "authorized" }, supported: true, installed: true } } as never;
			}
			if (path === "/api/v1/agents/readiness/ensure") return { data: authorized } as never;
			if (path === "/api/v1/agents/{agent}/auth") return { data: {
				agentId: "claude-code",
				action: "login",
				guidance: "Complete login in the terminal.",
				terminal: {
					handleId: "auth-terminal-close",
					title: "Claude Code login",
					workingDir: "/tmp",
					createdAt: "2026-09-15T00:00:00Z",
				},
			} } as never;
			return { data: undefined } as never;
		});
		const closeTerminal = vi.spyOn(apiClient, "DELETE").mockResolvedValue({ data: undefined } as never);
		const user = userEvent.setup();

		renderSection();
		const row = await findAgentRow("claude-code");
		await user.click(await within(row).findByRole("button", { name: "Login" }));
		await user.click(await within(row).findByRole("button", { name: "Close settings" }));

		await waitFor(() => expect(closeTerminal).toHaveBeenCalledWith("/api/v1/shell-terminals/{handleId}", {
			params: { path: { handleId: "auth-terminal-close" } },
		}));
		await waitFor(() => expect(apiClient.POST).toHaveBeenCalledWith("/api/v1/agents/{agent}/probe", {
			params: { path: { agent: "claude-code" } },
		}));
		await within(row).findByText("Connected");
		expect(within(row).queryByRole("button", { name: "Authorized" })).toBeNull();
	});

	it("uses Configured for a completed setup action", async () => {
		const authorized = catalogWithInstalled("codex");
		authorized.agents[1].authentication.state = "authorized";
		vi.mocked(apiClient.GET).mockImplementation(async (path) => {
			if (path === "/api/v1/agents/readiness") return { data: authorized } as never;
			if (path === "/api/v1/agents/installers") return { data: plans } as never;
			if (path === "/api/v1/agents/install-jobs") return { data: { jobs: [] } } as never;
			if (path === "/api/v1/agents/auth-plans") return { data: { plans: [
				{ agentId: "codex", action: "setup", launchMode: "terminal", available: true },
			] } } as never;
			return { data: undefined } as never;
		});
		vi.mocked(apiClient.POST).mockImplementation(async (path) => {
			if (path === "/api/v1/agents/readiness/ensure") return { data: authorized } as never;
			if (path === "/api/v1/agents/{agent}/probe") return { data: { agent: { id: "codex", label: "Codex", authStatus: "authorized" }, supported: true, installed: true } } as never;
			return { data: undefined } as never;
		});

		renderSection();
		const row = await findAgentRow("codex");

		await within(row).findByText("Configured");
	});
});
