import { accountResponse, activeAccount, authentication, capacity, deleteMock, getMock, inactiveAccount, launchFailureResponse, pendingLogin, postMock, renderSection, scrollIntoViewMock, terminalFocusRequested, terminalStateCallback, terminalTarget } from "./CodexAccountsSection.test.setup";
import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { expect, it, vi } from "vitest";
import { writeCodexAccounts } from "../../hooks/codex-accounts-state";
import { useUiStore } from "../../stores/ui-store";

it("starts account login immediately with no name prompt and auto-scrolls the inline terminal", async () => {
	renderSection();
	await screen.findByText("active@example.com");
	const addButton = screen.getByRole("button", { name: "Add account" });
	expect(addButton.textContent).toBe("");
	fireEvent.click(addButton);
	await waitFor(() => expect(postMock).toHaveBeenCalledWith("/api/v1/agents/codex/accounts/login-terminal"));
	expect(screen.queryByRole("textbox")).not.toBeInTheDocument();
	expect(await screen.findByTestId("inline-terminal-body")).toBeInTheDocument();
	expect(scrollIntoViewMock).toHaveBeenCalledWith({ behavior: "smooth", block: "nearest" });
	expect(useUiStore.getState().settingsModal).toEqual({ scope: "global", section: "agents" });
	expect(screen.getByRole("button", { name: "Add account" })).toBeDisabled();
	expect(terminalFocusRequested.value).toBe(false);
	act(() => terminalStateCallback.value?.("attached"));
	await waitFor(() => expect(terminalFocusRequested.value).toBe(true));
});

it("reattaches a daemon-projected login terminal across remounts without opening or cancelling it", async () => {
	const activeLogin = {
		operationId: "login-rehydrate",
		status: "pending",
		reasonCode: "login_pending",
		reason: "private daemon copy",
		expiresAt: "2026-08-31T10:15:00Z",
		shellTerminal: { handleId: "shellterm-rehydrate", title: "Existing sign-in", createdAt: "2026-08-31T10:00:00Z" },
	};
	const projected = { ...accountResponse, activeLogin };
	getMock.mockResolvedValue({ data: projected });
	postMock.mockImplementation((path: string) => path === "/api/v1/agents/codex/accounts/ensure" ? Promise.resolve({ data: projected }) : Promise.resolve({ data: {} }));
	const first = renderSection();
	await screen.findByTestId("inline-terminal-body");
	expect(terminalTarget.value).toMatchObject({ handleId: "shellterm-rehydrate", generation: "2026-08-31T10:00:00Z", title: "Existing sign-in" });
	expect(postMock.mock.calls.filter(([path]) => String(path).includes("login-terminal") || String(path).includes("/cancel"))).toHaveLength(0);
	first.unmount();
	renderSection();
	await screen.findByTestId("inline-terminal-body");
	expect(terminalTarget.value?.handleId).toBe("shellterm-rehydrate");
	expect(postMock.mock.calls.filter(([path]) => String(path).includes("login-terminal") || String(path).includes("/cancel"))).toHaveLength(0);
});

it("surfaces account-service unavailability instead of loading forever", async () => {
	const unavailable = new Error("Codex account management is unavailable");
	getMock.mockResolvedValue({ error: unavailable });
	postMock.mockResolvedValue({ error: unavailable });
	renderSection();

	expect((await screen.findAllByText("Codex account management is unavailable", {}, { timeout: 3_000 })).length).toBeGreaterThan(0);
	expect(screen.queryByText("Loading Codex accounts…")).not.toBeInTheDocument();
	expect(screen.getByRole("button", { name: "Add account" })).toBeDisabled();
});

it("verifies exactly once on terminal exit and collapses after structured success", async () => {
	const completedAccount = { ...inactiveAccount, id: "33333333-3333-4333-8333-333333333333", label: "new@example.com", accountEmail: "new@example.com" };
	// The verified operation is enough to update the card immediately. A
	// follow-up cached-list refresh is best-effort and must not keep the dead
	// terminal open when it fails.
	getMock.mockResolvedValueOnce({ data: accountResponse }).mockRejectedValue(new Error("refresh unavailable"));
	postMock.mockImplementation((path: string) => {
		if (path === "/api/v1/agents/codex/accounts/ensure") return Promise.resolve({ data: accountResponse });
		if (path === "/api/v1/agents/codex/accounts/login-terminal") return Promise.resolve({ data: pendingLogin });
		if (path.includes("/verify")) return Promise.resolve({ data: { ...pendingLogin.operation, status: "completed", reasonCode: "login_completed", reason: "Codex account added.", account: completedAccount } });
		return Promise.resolve({ data: {} });
	});
	renderSection();
	await screen.findByText("active@example.com");
	fireEvent.click(screen.getByRole("button", { name: "Add account" }));
	await screen.findByTestId("inline-terminal-body");
	act(() => terminalStateCallback.value?.("exited"));
	await waitFor(() => expect(postMock.mock.calls.filter(([path]) => String(path).includes("/verify"))).toHaveLength(1));
	await waitFor(() => expect(screen.queryByTestId("inline-terminal-body")).not.toBeInTheDocument());
	expect(await screen.findByText("new@example.com")).toBeInTheDocument();
});

it("retains terminal output when verification is unauthorized", async () => {
	const unauthorizedLogin = {
		...pendingLogin,
		operation: { ...pendingLogin.operation, operationId: "login-unauthorized" },
		shellTerminal: { ...pendingLogin.shellTerminal, handleId: "shellterm-login-unauthorized" },
	};
	postMock.mockImplementation((path: string) => {
		if (path === "/api/v1/agents/codex/accounts/ensure") return Promise.resolve({ data: accountResponse });
		if (path === "/api/v1/agents/codex/accounts/login-terminal") return Promise.resolve({ data: unauthorizedLogin });
		if (path.includes("/verify")) return Promise.resolve({ data: { ...unauthorizedLogin.operation, status: "unauthorized", reasonCode: "login_unauthorized", reason: "Codex is still signed out." } });
		return Promise.resolve({ data: {} });
	});
	renderSection();
	await screen.findByText("active@example.com");
	fireEvent.click(screen.getByRole("button", { name: "Add account" }));
	await screen.findByTestId("inline-terminal-body");
	act(() => terminalStateCallback.value?.("exited"));
	expect(await screen.findByRole("button", { name: "Retry" })).toBeEnabled();
	expect(screen.getByTestId("inline-terminal-body")).toBeInTheDocument();
});

it("signs in again inline and replaces the existing account card", async () => {
	const signedOutAccount = {
		...inactiveAccount,
		status: "signed_out",
		reasonCode: "account_signed_out",
		reason: "This Codex account is signed out.",
		authentication: { ...authentication, state: "unauthorized", reasonCode: "unauthorized", reason: "Sign in again to use this Codex account." },
	};
	const signedOutResponse = { ...accountResponse, accounts: [activeAccount, signedOutAccount] };
	const restoredAccount = { ...signedOutAccount, status: "valid", reasonCode: "account_valid", reason: "Available.", authentication };
	const restoredResponse = { ...accountResponse, accounts: [activeAccount, restoredAccount] };
	const reauthentication = {
		...pendingLogin,
		operation: { ...pendingLogin.operation, operationId: "reauth-1", accountId: signedOutAccount.id },
		shellTerminal: { ...pendingLogin.shellTerminal, handleId: "shellterm-reauth-1", title: "Sign in to Codex account" },
	};
	getMock.mockResolvedValueOnce({ data: signedOutResponse }).mockResolvedValue({ data: restoredResponse });
	postMock.mockImplementation((path: string) => {
		if (path === "/api/v1/agents/codex/accounts/ensure") return Promise.resolve({ data: signedOutResponse });
		if (path === "/api/v1/agents/codex/accounts/{accountId}/login-terminal") return Promise.resolve({ data: reauthentication });
		if (path.includes("/verify")) return Promise.resolve({ data: { ...reauthentication.operation, status: "completed", reasonCode: "login_completed", reason: "Codex account signed in.", account: restoredAccount } });
		return Promise.resolve({ data: {} });
	});
	const { container } = renderSection();
	await screen.findByText("other@example.com");
	const signedOutRow = container.querySelector(`[data-account-id="${signedOutAccount.id}"]`) as HTMLElement;
	expect(within(signedOutRow).queryByRole("button", { name: /other@example.com/i })).not.toBeInTheDocument();
	expect(within(signedOutRow).queryByText("ChatGPT")).not.toBeInTheDocument();
	const signInButton = within(signedOutRow).getByRole("button", { name: "Sign in again" });
	const deleteButton = within(signedOutRow).getByRole("button", { name: "Delete account" });
	expect(signInButton).toBeEnabled();
	expect(deleteButton.textContent).toBe("");
	fireEvent.click(signInButton);
	await waitFor(() => expect(postMock).toHaveBeenCalledWith(
		"/api/v1/agents/codex/accounts/{accountId}/login-terminal",
		{ params: { path: { accountId: signedOutAccount.id } } },
	));
	expect(await screen.findByTestId("inline-terminal-body")).toBeInTheDocument();
	expect(screen.getByTestId("codex-account-login-terminal")).toBeInTheDocument();
	act(() => terminalStateCallback.value?.("exited"));
	await waitFor(() => expect(screen.queryByTestId("inline-terminal-body")).not.toBeInTheDocument());
	expect(container.querySelectorAll(`[data-account-id="${signedOutAccount.id}"]`)).toHaveLength(1);
	expect(within(container.querySelector(`[data-account-id="${signedOutAccount.id}"]`) as HTMLElement).getByText("Signed in")).toBeInTheDocument();
});

it("logs out a signed-in account while retaining its card", async () => {
	const signedOutAccount = {
		...activeAccount,
		active: false,
		status: "signed_out",
		reasonCode: "account_signed_out",
		reason: "This Codex account is signed out.",
		authentication: { ...authentication, state: "unauthorized", reasonCode: "unauthorized", reason: "Sign in again to use this Codex account." },
		capacity: { ...capacity, state: "unknown", remainingPercent: null, usedPercent: null },
	};
	const signedOutResponse = { ...accountResponse, activeAccountId: undefined, accountRevision: 4, accounts: [signedOutAccount, inactiveAccount] };
	postMock.mockImplementation((path: string) => {
		if (path === "/api/v1/agents/codex/accounts/ensure") return Promise.resolve({ data: accountResponse });
		if (path === "/api/v1/agents/codex/accounts/{accountId}/logout") return Promise.resolve({ data: signedOutResponse });
		return Promise.resolve({ data: {} });
	});
	const { container } = renderSection();
	await screen.findByText("active@example.com");
	fireEvent.click(container.querySelector(`[data-account-id="${activeAccount.id}"] button`) as HTMLButtonElement);
	fireEvent.click(await screen.findByRole("button", { name: "Log out" }));
	const dialog = await screen.findByRole("dialog");
	expect(dialog).toHaveTextContent("Log out of this Codex account?");
	expect(dialog).toHaveTextContent("active@example.com is currently in use.");
	expect(dialog).toHaveTextContent("Logging out will also sign Codex out on this device.");
	fireEvent.click(within(dialog).getByRole("button", { name: "Log out" }));
	await waitFor(() => expect(postMock).toHaveBeenCalledWith(
		"/api/v1/agents/codex/accounts/{accountId}/logout",
		{ params: { path: { accountId: activeAccount.id } } },
	));
	const row = container.querySelector(`[data-account-id="${activeAccount.id}"]`) as HTMLElement;
	await waitFor(() => expect(within(row).getByText("Signed out")).toBeInTheDocument());
	expect(within(row).getByRole("button", { name: "Sign in again" })).toBeEnabled();
});

it("explains that logging out an inactive account leaves the device account unchanged", async () => {
	postMock.mockImplementation((path: string) => {
		if (path === "/api/v1/agents/codex/accounts/ensure") return Promise.resolve({ data: accountResponse });
		if (path === "/api/v1/agents/codex/accounts/{accountId}/logout") return Promise.resolve({ data: accountResponse });
		return Promise.resolve({ data: {} });
	});
	const { container } = renderSection();
	await screen.findByText("other@example.com");
	fireEvent.click(container.querySelector(`[data-account-id="${inactiveAccount.id}"] button`) as HTMLButtonElement);
	fireEvent.click(await screen.findByRole("button", { name: "Log out" }));

	const dialog = await screen.findByRole("dialog");
	expect(dialog).toHaveTextContent("Logging out of other@example.com will remove its saved sign-in from Tallpine.");
	expect(dialog).toHaveTextContent("The Codex account in use on this device will not change.");
});

it("deletes a signed-out account after confirmation", async () => {
	const signedOutAccount = {
		...inactiveAccount,
		status: "signed_out",
		reasonCode: "account_signed_out",
		reason: "This Codex account is signed out.",
		authentication: { ...authentication, state: "unauthorized", reasonCode: "unauthorized", reason: "Sign in again to use this Codex account." },
	};
	const signedOutResponse = { ...accountResponse, accounts: [activeAccount, signedOutAccount] };
	const deletedResponse = { ...accountResponse, accounts: [activeAccount] };
	getMock.mockResolvedValue({ data: signedOutResponse });
	postMock.mockImplementation((path: string) => {
		if (path === "/api/v1/agents/codex/accounts/ensure") return Promise.resolve({ data: signedOutResponse });
		return Promise.resolve({ data: {} });
	});
	deleteMock.mockResolvedValue({ data: deletedResponse });

	const { container } = renderSection();
	await screen.findByText("other@example.com");
	const signedOutRow = container.querySelector(`[data-account-id="${signedOutAccount.id}"]`) as HTMLElement;
	expect(screen.queryByText("Login expired.")).not.toBeInTheDocument();
	expect(screen.queryByText("Usage unavailable.")).not.toBeInTheDocument();
	expect(within(signedOutRow).queryByText("ChatGPT")).not.toBeInTheDocument();
	const deleteButton = within(signedOutRow).getByRole("button", { name: "Delete account" });
	expect(deleteButton).toBeEnabled();
	expect(deleteButton.textContent).toBe("");
	fireEvent.click(deleteButton);
	const dialog = await screen.findByRole("dialog");
	expect(dialog).toHaveTextContent("Delete this Codex account?");
	fireEvent.click(within(dialog).getByRole("button", { name: "Delete account" }));

	await waitFor(() => expect(deleteMock).toHaveBeenCalledWith(
		"/api/v1/agents/codex/accounts/{accountId}",
		{ params: { path: { accountId: signedOutAccount.id } } },
	));
	await waitFor(() => expect(screen.queryByText("other@example.com")).not.toBeInTheDocument());
	expect(screen.getByText("active@example.com")).toBeInTheDocument();
});

it("deletes an invalid sign-in with one daemon-owned request", async () => {
	const invalidAuthentication = { ...authentication, state: "unauthorized", reasonCode: "unauthorized", reason: "Codex needs authentication." };
	const invalidAccount = {
		...activeAccount,
		authentication: invalidAuthentication,
		capacity: { ...capacity, state: "unknown", plan: null, usedPercent: null, remainingPercent: null, overall: null },
	};
	const invalidResponse = { ...accountResponse, accounts: [invalidAccount, inactiveAccount] };
	const deletedResponse = { ...accountResponse, activeAccountId: undefined, accountRevision: 4, accounts: [inactiveAccount] };
	getMock.mockResolvedValue({ data: invalidResponse });
	postMock.mockImplementation((path: string) => {
		if (path === "/api/v1/agents/codex/accounts/ensure") return Promise.resolve({ data: invalidResponse });
		return Promise.resolve({ data: {} });
	});
	deleteMock.mockResolvedValue({ data: deletedResponse });

	const { container } = renderSection();
	await screen.findByText("active@example.com");
	const invalidRow = container.querySelector(`[data-account-id="${invalidAccount.id}"]`) as HTMLElement;
	expect((await screen.findAllByText("Login expired.")).length).toBeGreaterThan(0);
	expect(screen.queryByText("Codex reports this account as signed out.")).not.toBeInTheDocument();
	expect(within(invalidRow).queryByText("ChatGPT")).not.toBeInTheDocument();
	expect(within(invalidRow).queryByRole("button", { name: /active@example.com/i })).not.toBeInTheDocument();
	fireEvent.click(within(invalidRow).getByRole("button", { name: "Delete account" }));
	const dialog = await screen.findByRole("dialog");
	fireEvent.click(within(dialog).getByRole("button", { name: "Delete account" }));

	await waitFor(() => expect(deleteMock).toHaveBeenCalledWith(
		"/api/v1/agents/codex/accounts/{accountId}",
		{ params: { path: { accountId: invalidAccount.id } } },
	));
	expect(postMock).not.toHaveBeenCalledWith(
		"/api/v1/agents/codex/accounts/{accountId}/logout",
		expect.anything(),
	);
	await waitFor(() => expect(screen.queryByText("active@example.com")).not.toBeInTheDocument());
});

it("starts a global switch without revision admission", async () => {
	const switchOperation = { id: "switch-1", phase: "requested", failureCode: null };
	vi.stubGlobal("crypto", { randomUUID: () => "idempotency-1" });
	postMock.mockImplementation((path: string) => {
		if (path === "/api/v1/agents/codex/accounts/ensure") return Promise.resolve({ data: accountResponse });
		if (path === "/api/v1/agents/codex/account-switches") return Promise.resolve({ data: switchOperation });
		return Promise.resolve({ data: pendingLogin });
	});
	renderSection();
	await screen.findByText("other@example.com");
	expect(screen.queryByRole("button", { name: "Switch to this account" })).not.toBeInTheDocument();
	await userEvent.click(screen.getByRole("button", { name: "Switch account" }));
	await userEvent.click(await screen.findByRole("menuitem", { name: /other@example.com/ }));
	const dialog = await screen.findByRole("dialog");
	expect(dialog).toHaveTextContent("Switch to other@example.com?");
	expect(dialog).toHaveTextContent("New sessions will use this account.");
	expect(dialog).not.toHaveTextContent("external terminals, IDEs, and ChatGPT");
	fireEvent.click(within(dialog).getByRole("button", { name: "Switch account" }));
	await waitFor(() => expect(postMock).toHaveBeenCalledWith("/api/v1/agents/codex/account-switches", {
		body: { targetAccountId: inactiveAccount.id, idempotencyKey: "idempotency-1" },
	}));
	vi.unstubAllGlobals();
});

it("keeps a locally valid target switchable during a temporary sign-in check failure", async () => {
	const temporarilyUnverified = {
		...inactiveAccount,
		authentication: {
			...authentication,
			state: "unknown",
			freshness: "stale",
			reasonCode: "auth_check_failed",
			reason: "Could not reach Codex.",
		},
	};
	const response = { ...accountResponse, accounts: [activeAccount, temporarilyUnverified] };
	getMock.mockResolvedValue({ data: response });
	postMock.mockImplementation((path: string) => path === "/api/v1/agents/codex/accounts/ensure"
		? Promise.resolve({ data: response })
		: Promise.resolve({ data: {} }));

	renderSection();
	await screen.findByText("other@example.com");
	await userEvent.click(screen.getByRole("button", { name: "Switch account" }));
	expect(await screen.findByRole("menuitem", { name: /other@example.com/ })).toBeEnabled();
});

it("locks the switch confirmation while the request is submitted", async () => {
	vi.stubGlobal("crypto", { randomUUID: () => "switch-idempotency" });
	let finishSwitch: ((value: { data: object }) => void) | undefined;
	postMock.mockImplementation((path: string) => {
		if (path === "/api/v1/agents/codex/accounts/ensure") return Promise.resolve({ data: accountResponse });
		if (path === "/api/v1/agents/codex/account-switches") return new Promise((resolve) => { finishSwitch = resolve; });
		return Promise.resolve({ data: pendingLogin });
	});
	renderSection();
	await screen.findByText("other@example.com");

	const openSwitchDialog = async () => {
		await userEvent.click(screen.getByRole("button", { name: "Switch account" }));
		await userEvent.click(await screen.findByRole("menuitem", { name: /other@example.com/ }));
		return screen.findByRole("dialog");
	};

	const dialog = await openSwitchDialog();
	await userEvent.click(within(dialog).getByRole("button", { name: "Switch account" }));
	await waitFor(() => expect(postMock).toHaveBeenCalledWith("/api/v1/agents/codex/account-switches", {
		body: { targetAccountId: inactiveAccount.id, idempotencyKey: "switch-idempotency" },
	}));
	expect(within(dialog).getByRole("button", { name: "Cancel" })).toBeDisabled();
	expect(within(dialog).getByRole("button", { name: "Switch account" })).toBeDisabled();

	finishSwitch?.({ data: {} });
	await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
	vi.unstubAllGlobals();
});

it("shows the active account's reauthentication state and CTA as soon as a failed launch publishes it", async () => {
	const { container, queryClient } = renderSection();
	expect(await screen.findByText("active@example.com · Pro · 96% remaining")).toBeInTheDocument();
	fireEvent.click(container.querySelector(`[data-account-id="${activeAccount.id}"] button`) as HTMLButtonElement);
	expect(await screen.findByRole("button", { name: "Log out" })).toBeInTheDocument();
	const reads = getMock.mock.calls.length;

	// The daemon publishes the account event the rejected spawn produced.
	act(() => { writeCodexAccounts(queryClient, launchFailureResponse as never, "replace"); });

	expect(await screen.findByRole("button", { name: "Sign in again" })).toBeInTheDocument();
	expect(screen.queryByRole("button", { name: "Log out" })).not.toBeInTheDocument();
	expect(screen.getByText("active@example.com · Login expired.")).toBeInTheDocument();
	expect(getMock.mock.calls.length).toBe(reads);
});

it("does not let an authorized inactive account mask the active account's reauthentication", async () => {
	getMock.mockResolvedValue({ data: launchFailureResponse });
	postMock.mockImplementation((path: string) => path === "/api/v1/agents/codex/accounts/ensure" ? Promise.resolve({ data: launchFailureResponse }) : Promise.resolve({ data: {} }));
	const { container } = renderSection();

	expect(await screen.findByText("active@example.com · Login expired.")).toBeInTheDocument();
	const activeRow = container.querySelector(`[data-account-id="${activeAccount.id}"]`) as HTMLElement;
	const inactiveRow = container.querySelector(`[data-account-id="${inactiveAccount.id}"]`) as HTMLElement;
	expect(within(activeRow).getByText("Login expired.")).toBeInTheDocument();
	expect(within(inactiveRow).getByText("Signed in")).toBeInTheDocument();
	expect(within(activeRow).queryByText("Signed in")).not.toBeInTheDocument();
});

it("restores the signed-in state after a successful reauthentication", async () => {
	getMock.mockResolvedValue({ data: launchFailureResponse });
	postMock.mockImplementation((path: string) => path === "/api/v1/agents/codex/accounts/ensure" ? Promise.resolve({ data: launchFailureResponse }) : Promise.resolve({ data: {} }));
	const { container, queryClient } = renderSection();
	expect(await screen.findByText("active@example.com · Login expired.")).toBeInTheDocument();
	expect(await screen.findByRole("button", { name: "Sign in again" })).toBeInTheDocument();

	act(() => { writeCodexAccounts(queryClient, accountResponse as never, "replace"); });

	const activeRow = container.querySelector(`[data-account-id="${activeAccount.id}"]`) as HTMLElement;
	const accountToggle = await within(activeRow).findByRole("button", { name: /active@example.com/i });
	fireEvent.click(accountToggle);
	expect(await within(activeRow).findByRole("button", { name: "Log out" })).toBeInTheDocument();
	expect(screen.queryByRole("button", { name: "Sign in again" })).not.toBeInTheDocument();
	expect(screen.getByText("active@example.com · Pro · 96% remaining")).toBeInTheDocument();
});
