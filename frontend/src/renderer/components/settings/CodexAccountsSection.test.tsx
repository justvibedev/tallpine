import { accountResponse, activeAccount, authentication, capacity, getMock, inactiveAccount, postMock, renderSection } from "./CodexAccountsSection.test.setup";
import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import { writeCodexAccounts } from "../../hooks/codex-accounts-state";
import type { CodexAccountsResponse } from "../../hooks/useCodexAccountsQuery";

it("shows active-first account cards with correct remaining capacity", async () => {
	renderSection();
	expect(await screen.findByText("active@example.com")).toBeInTheDocument();
	expect(screen.getByText("In use")).toBeInTheDocument();
	expect(screen.getAllByText(/96% remaining/).length).toBeGreaterThan(0);
	expect(screen.queryByText(/The selected account is the device/)).not.toBeInTheDocument();
	expect(screen.queryByText(/credential/i)).not.toBeInTheDocument();
	expect(screen.queryByText(/billing/i)).not.toBeInTheDocument();
});

it("preserves the complete account list when expanding accounts performs targeted ensures", async () => {
	postMock.mockImplementation((path: string, request?: { body?: { accountIds?: string[] } }) => {
		if (path !== "/api/v1/agents/codex/accounts/ensure") return Promise.resolve({ data: {} });
		const ids = request?.body?.accountIds ?? [];
		if (ids.length === 0) return Promise.resolve({ data: accountResponse });
		return Promise.resolve({ data: { ...accountResponse, accounts: accountResponse.accounts.filter((account) => ids.includes(account.id)) } });
	});
	const { container } = renderSection();
	expect(await screen.findByText("active@example.com")).toBeInTheDocument();
	expect(screen.getByText("other@example.com")).toBeInTheDocument();

	fireEvent.click(container.querySelector(`[data-account-id="${activeAccount.id}"] button`) as HTMLButtonElement);
	await waitFor(() => expect(postMock).toHaveBeenCalledWith(
		"/api/v1/agents/codex/accounts/ensure",
		{ body: { accountIds: [activeAccount.id], includeUsage: true } },
	));
	expect(screen.getByText("active@example.com")).toBeInTheDocument();
	expect(screen.getByText("other@example.com")).toBeInTheDocument();

	fireEvent.click(container.querySelector(`[data-account-id="${inactiveAccount.id}"] button`) as HTMLButtonElement);
	await waitFor(() => expect(postMock).toHaveBeenCalledWith(
		"/api/v1/agents/codex/accounts/ensure",
		{ body: { accountIds: [inactiveAccount.id], includeUsage: true } },
	));
	expect(screen.getByText("active@example.com")).toBeInTheDocument();
	expect(screen.getByText("other@example.com")).toBeInTheDocument();
});

it("does not offer switching when the device account has no reconciled source", async () => {
	const unreconciledAccount = { ...activeAccount, active: false };
	const unreconciledResponse = {
		...accountResponse,
		activeAccountId: undefined,
		accounts: [unreconciledAccount],
		deviceReconciliation: { status: "blocked", activeAccountVerified: false, reasonCode: "global_credential_store_unsupported", retryable: false },
	};
	getMock.mockResolvedValue({ data: unreconciledResponse });
	postMock.mockResolvedValue({ data: unreconciledResponse });

	renderSection();
	expect(await screen.findByText("Couldn’t refresh the Codex account.")).toBeInTheDocument();
	expect(screen.queryByRole("button", { name: "Switch to this account" })).not.toBeInTheDocument();
});

it("shows a simple empty state when Codex is signed out on the device", async () => {
	const signedOutDevice = {
		...accountResponse,
		activeAccountId: undefined,
		accounts: accountResponse.accounts.map((account) => ({ ...account, active: false })),
		deviceReconciliation: { status: "verified", activeAccountVerified: false, reasonCode: "verified", retryable: false },
	};
	getMock.mockResolvedValue({ data: signedOutDevice });
	postMock.mockResolvedValue({ data: signedOutDevice });

	const { container } = renderSection();
	expect(await screen.findAllByText("No account is currently in use. Choose an account below.")).toHaveLength(1);
	expect(screen.queryByText(/No Codex account is currently in use/)).not.toBeInTheDocument();
	expect(screen.queryByRole("button", { name: "Switch account" })).not.toBeInTheDocument();
	const firstRow = container.querySelector(`[data-account-id="${activeAccount.id}"]`) as HTMLElement;
	const signedIn = within(firstRow).getByText("Signed in");
	const subscription = within(firstRow).getByText("ChatGPT · Pro · 96% remaining");
	expect(signedIn.closest("p")).toBe(subscription.closest("p"));
	const useButton = within(firstRow).getByRole("button", { name: "Use this account active@example.com" });
	expect(useButton).toBeEnabled();
	expect(useButton).toHaveTextContent(/^Use$/);
	expect(firstRow.querySelector('button[aria-expanded="false"]')).toBeInTheDocument();
	// The header is the shared settings row: identity, chevron and Use all sit on its centre line.
	expect(firstRow.firstElementChild).toHaveClass("settings-row-bar");
	expect(firstRow.querySelector(".lucide-chevron-down")).not.toHaveClass("mt-1.5");
});

it("does not offer an empty provider expand interaction when no accounts exist", async () => {
	const emptyResponse = {
		...accountResponse,
		activeAccountId: undefined,
		accounts: [],
		deviceReconciliation: { status: "verified", activeAccountVerified: false, reasonCode: "verified", retryable: false },
	};
	getMock.mockResolvedValue({ data: emptyResponse });
	postMock.mockResolvedValue({ data: emptyResponse });

	const { container } = renderSection();
	expect(await screen.findByText("Sign in to use Codex.")).toBeInTheDocument();
	const provider = container.querySelector('[data-agent-provider="codex"]') as HTMLElement;
	expect(provider.querySelector('header button[aria-expanded]')).not.toBeInTheDocument();
	expect(provider.querySelector("header .lucide-chevron-down")).not.toBeInTheDocument();
	expect(within(provider).getByRole("button", { name: "Add account" })).toBeEnabled();
});


it("keeps saved accounts and local actions available while device reconciliation retries", async () => {
	const degraded = {
		...accountResponse,
		deviceReconciliation: {
			status: "temporarily_unavailable",
			activeAccountVerified: false,
			reasonCode: "account_read_inconclusive",
			retryable: true,
			nextRetryAt: "2026-09-09T10:00:01Z",
		},
	};
	getMock.mockResolvedValue({ data: degraded });
	postMock.mockImplementation((path: string) => path === "/api/v1/agents/codex/accounts/ensure"
		? Promise.resolve({ data: degraded })
		: Promise.resolve({ data: {} }));
	const { container } = renderSection();

	expect((await screen.findAllByText("Couldn’t refresh the Codex account.")).length).toBeGreaterThan(0);
	expect(screen.getByRole("button", { name: "Try again" })).toBeEnabled();
	expect(screen.getByText("active@example.com")).toBeInTheDocument();
	expect(screen.getByText("other@example.com")).toBeInTheDocument();
	expect(screen.queryByText("In use")).not.toBeInTheDocument();
	expect(screen.getByRole("button", { name: "Add account" })).toBeEnabled();
	expect(screen.queryByRole("button", { name: "Switch account" })).not.toBeInTheDocument();

	const previouslyActiveRow = container.querySelector(`[data-account-id="${activeAccount.id}"]`) as HTMLElement;
	fireEvent.click(previouslyActiveRow.querySelector('button[aria-expanded="false"]') as HTMLButtonElement);
	expect(within(previouslyActiveRow).getByRole("button", { name: "Log out" })).toBeEnabled();
	expect(within(previouslyActiveRow).getByRole("button", { name: "Use this account active@example.com" })).toBeEnabled();

	const inactiveRow = container.querySelector(`[data-account-id="${inactiveAccount.id}"]`) as HTMLElement;
	fireEvent.click(inactiveRow.querySelector('button[aria-expanded="false"]') as HTMLButtonElement);
	expect(within(inactiveRow).getByRole("button", { name: "Log out" })).toBeEnabled();
});

it("retries an inconclusive sign-in check without opening the login terminal", async () => {
	const unknownAccount = {
		...activeAccount,
		authentication: {
			...authentication,
			state: "unknown",
			freshness: "stale",
			reasonCode: "auth_check_failed",
			reason: "Authentication check failed.",
		},
	};
	const unknownResponse = { ...accountResponse, accounts: [unknownAccount, inactiveAccount] };
	getMock.mockResolvedValue({ data: unknownResponse });
	postMock.mockImplementation((path: string, request?: { body?: { forceAuthentication?: boolean } }) => {
		if (path !== "/api/v1/agents/codex/accounts/ensure") return Promise.resolve({ data: {} });
		return Promise.resolve({ data: request?.body?.forceAuthentication ? accountResponse : unknownResponse });
	});
	const { container } = renderSection();

	expect((await screen.findAllByText("Couldn’t verify sign-in.")).length).toBeGreaterThan(0);
	expect(screen.queryByText("Authentication unknown")).not.toBeInTheDocument();
	const row = container.querySelector(`[data-account-id="${activeAccount.id}"]`) as HTMLElement;
	fireEvent.click(within(row).getByRole("button", { name: /active@example.com/i }));
	fireEvent.click(within(row).getByRole("button", { name: "Try again" }));

	await waitFor(() => expect(postMock).toHaveBeenCalledWith(
		"/api/v1/agents/codex/accounts/ensure",
		{ body: { accountIds: [activeAccount.id], includeUsage: true, forceAuthentication: true } },
	));
	expect(screen.queryByRole("button", { name: "Codex sign-in" })).not.toBeInTheDocument();
	expect((await screen.findAllByText("Signed in")).length).toBeGreaterThan(0);
});

it("removes the local reconciliation error silently when it recovers", async () => {
	const degraded = {
		...accountResponse,
		deviceReconciliation: {
			status: "temporarily_unavailable",
			activeAccountVerified: false,
			reasonCode: "account_read_inconclusive",
			retryable: true,
		},
	};
	getMock.mockResolvedValue({ data: degraded });
	postMock.mockResolvedValue({ data: degraded });
	const { queryClient } = renderSection();
	await screen.findAllByText("Couldn’t refresh the Codex account.");

	act(() => writeCodexAccounts(queryClient, accountResponse as unknown as CodexAccountsResponse));

	await waitFor(() => expect(screen.queryByText("Couldn’t refresh the Codex account.")).not.toBeInTheDocument());
	expect(screen.queryByText("Codex account refreshed.")).not.toBeInTheDocument();
	expect(screen.getByText("In use")).toBeInTheDocument();
});

it("does not offer a retry for a permanently blocked device check", async () => {
	const blocked = {
		...accountResponse,
		deviceReconciliation: {
			status: "blocked",
			activeAccountVerified: false,
			reasonCode: "account_discovery_unavailable",
			retryable: false,
		},
	};
	getMock.mockResolvedValue({ data: blocked });
	renderSection();

	expect((await screen.findAllByText("Couldn’t refresh the Codex account.")).length).toBeGreaterThan(0);
	expect(screen.queryByRole("button", { name: "Try again" })).not.toBeInTheDocument();
});

it("uses the durable switch result when reconciliation briefly has no active account", async () => {
	const switchingResponse = {
		...accountResponse,
		currentSwitch: {
			id: "33333333-3333-4333-8333-333333333333",
			phase: "activating_target",
			failureCode: undefined,
			sourceAccountId: activeAccount.id,
			sourceKind: "managed",
			targetAccountId: inactiveAccount.id,
			createdAt: "2026-08-31T10:00:00Z",
			updatedAt: "2026-08-31T10:01:00Z",
		},
	};
	const settledResponse = {
		...accountResponse,
		accountRevision: 4,
		activeAccountId: inactiveAccount.id,
		accounts: [{ ...inactiveAccount, active: true }, { ...activeAccount, active: false }],
	};
	const reconciliationSnapshot = {
		...accountResponse,
		activeAccountId: undefined,
		currentSwitch: undefined,
		deviceReconciliation: { status: "checking", activeAccountVerified: false, reasonCode: "checking", retryable: false },
	};
	getMock.mockImplementation((path: string) => {
		if (path === "/api/v1/agents/codex/account-switches/{switchId}") {
			return Promise.resolve({ data: { ...switchingResponse.currentSwitch, phase: "completed" } });
		}
		return Promise.resolve({ data: switchingResponse });
	});
	postMock.mockImplementation((path: string) => {
		if (path === "/api/v1/agents/codex/accounts/ensure") {
			return Promise.resolve({ data: settledResponse });
		}
		return Promise.resolve({ data: switchingResponse });
	});
	const { queryClient } = renderSection();
	await screen.findByLabelText("Switching to other@example.com…");

	act(() => queryClient.setQueryData(["codex-accounts"], reconciliationSnapshot));

	const outcome = await screen.findByRole("status");
	expect(outcome).toHaveTextContent("Switched to other@example.com.");
	expect(outcome).not.toHaveTextContent("Couldn't switch accounts.");
	expect(outcome).toHaveAttribute("aria-live", "polite");
	expect(outcome).toBeVisible();
	expect(getMock).toHaveBeenCalledWith("/api/v1/agents/codex/account-switches/{switchId}", {
		params: { path: { switchId: switchingResponse.currentSwitch.id } },
	});
	await waitFor(() => expect(postMock).toHaveBeenCalledWith(
		"/api/v1/agents/codex/accounts/ensure",
		{ body: { accountIds: [inactiveAccount.id], includeUsage: true } },
	));
});

it("reports when a failed switch leaves the previous account unchanged", async () => {
	const switchingResponse = {
		...accountResponse,
		currentSwitch: {
			id: "33333333-3333-4333-8333-333333333333",
			phase: "activating_target",
			failureCode: "activation_failed",
			sourceAccountId: activeAccount.id,
			sourceKind: "managed",
			targetAccountId: inactiveAccount.id,
			createdAt: "2026-08-31T10:00:00Z",
			updatedAt: "2026-08-31T10:01:00Z",
		},
	};
	getMock.mockImplementation((path: string) => {
		if (path === "/api/v1/agents/codex/account-switches/{switchId}") {
			return Promise.resolve({ data: { ...switchingResponse.currentSwitch, phase: "failed" } });
		}
		return Promise.resolve({ data: switchingResponse });
	});
	postMock.mockResolvedValue({ data: switchingResponse });
	const { queryClient } = renderSection();
	await screen.findByLabelText("Switching to other@example.com…");

	act(() => queryClient.setQueryData(["codex-accounts"], {
		...accountResponse,
		accountRevision: 4,
		currentSwitch: undefined,
	}));

	const outcome = await screen.findByRole("status");
	expect(outcome).toHaveTextContent("Couldn't switch accounts. You're still using active@example.com.");
	expect(outcome).toHaveAttribute("aria-live", "polite");
	expect(outcome).toBeVisible();
});

it("presents plan, general and model usage limits with remaining-capacity meters", async () => {
	const detailedAccount = {
		...activeAccount,
		capacity: {
			...capacity,
			usedPercent: 19,
			remainingPercent: 81,
			resetsAt: "2026-09-07T02:32:14Z",
			overall: {
				limitId: "codex",
				reached: "not_reached",
				primary: { usedPercent: 19, windowDurationMinutes: 10080, resetsAt: "2026-09-07T02:32:14Z" },
			},
			additionalBuckets: [{
				limitId: "spark-internal",
				displayName: "GPT-5.3-Codex-Spark",
				reached: "not_reached",
				primary: { usedPercent: 0, windowDurationMinutes: 300, resetsAt: "2026-08-31T21:09:40Z" },
				secondary: { usedPercent: 0, windowDurationMinutes: 10080, resetsAt: "2026-09-07T16:32:40Z" },
			}],
		},
		usageSummary: {
			latestDayTokens: 34904480,
			latestDayStartDate: "2026-08-31",
			lifetimeTokens: 54571452296,
			peakDailyTokens: 2000000000,
			longestRunningTurnSeconds: 26340,
			currentStreakDays: 2,
			longestStreakDays: 99,
			observedAt: "2026-08-31T10:00:00Z",
		},
	};
	const detailedResponse = { ...accountResponse, accounts: [detailedAccount, inactiveAccount] };
	getMock.mockResolvedValue({ data: detailedResponse });
	postMock.mockImplementation((path: string) => path === "/api/v1/agents/codex/accounts/ensure"
		? Promise.resolve({ data: detailedResponse })
		: Promise.resolve({ data: {} }));
	const { container } = renderSection();
	await screen.findAllByText(/81% remaining/);
	fireEvent.click(container.querySelector(`[data-account-id="${activeAccount.id}"] button`) as HTMLButtonElement);

	expect(await screen.findByRole("region", { name: "Your plan" })).toBeInTheDocument();
	expect(screen.getByRole("region", { name: "Activity" })).toBeInTheDocument();
	expect(screen.getByText("Pro plan")).toBeInTheDocument();
	expect(screen.getByText("General usage limits")).toBeInTheDocument();
	expect(screen.getAllByText("Weekly usage limit")).toHaveLength(2);
	expect(screen.getByText("GPT-5.3-Codex-Spark usage limits")).toBeInTheDocument();
	expect(screen.getByText("5-hour usage limit")).toBeInTheDocument();
	const weeklyMeter = screen.getByRole("progressbar", { name: /Weekly usage limit, 81% left/ });
	expect(weeklyMeter).toHaveAttribute("aria-valuenow", "81");
	expect(screen.queryByText("34.9M tokens")).not.toBeInTheDocument();
	expect(screen.getByText("54.6B tokens")).toBeInTheDocument();
	expect(screen.getByText("2B tokens")).toBeInTheDocument();
	expect(screen.getByText("7h 19m")).toBeInTheDocument();
	expect(screen.getByText("2 days")).toBeInTheDocument();
	expect(screen.getByText("99 days")).toBeInTheDocument();
	const activityMetrics = screen.getByTestId("codex-account-activity-metrics");
	expect(activityMetrics.children).toHaveLength(5);
	expect(activityMetrics).toHaveStyle({ gridTemplateColumns: "repeat(5, minmax(0, 1fr))" });
	expect(activityMetrics.parentElement).not.toHaveClass("overflow-x-auto");
	expect(screen.queryByText("19% used")).not.toBeInTheDocument();
	expect(screen.queryByText("54571452296")).not.toBeInTheDocument();
});

it("shows provider-reported resets and confirms before consuming one", async () => {
	const accountWithReset = {
		...activeAccount,
		capacity: {
			...capacity,
			resetCredits: { availableCount: 1, nearestExpiresAt: "2026-09-21T00:15:00Z" },
		},
	};
	const responseWithReset = { ...accountResponse, accounts: [accountWithReset, inactiveAccount] };
	const responseAfterReset = {
		...responseWithReset,
		accounts: [{ ...accountWithReset, capacity: { ...accountWithReset.capacity, resetCredits: { availableCount: 0 } } }, inactiveAccount],
	};
	vi.stubGlobal("crypto", { randomUUID: () => "reset-request-1" });
	getMock.mockResolvedValue({ data: responseWithReset });
	postMock.mockImplementation((path: string) => {
		if (path === "/api/v1/agents/codex/accounts/ensure") return Promise.resolve({ data: responseWithReset });
		if (path === "/api/v1/agents/codex/accounts/{accountId}/reset-credit/consume") return Promise.resolve({ data: responseAfterReset });
		return Promise.resolve({ data: {} });
	});
	const { container } = renderSection();
	await screen.findByText("active@example.com");
	fireEvent.click(container.querySelector(`[data-account-id="${activeAccount.id}"] button`) as HTMLButtonElement);
	expect(await screen.findByText("1 reset available")).toBeInTheDocument();
	fireEvent.click(screen.getByRole("button", { name: "Use reset" }));
	expect(await screen.findByText("Use a usage-limit reset?")).toBeInTheDocument();
	const resetButtons = screen.getAllByRole("button", { name: "Use reset" });
	fireEvent.click(resetButtons[resetButtons.length - 1]);
	await waitFor(() => expect(postMock).toHaveBeenCalledWith(
		"/api/v1/agents/codex/accounts/{accountId}/reset-credit/consume",
		{ params: { path: { accountId: activeAccount.id } }, body: { idempotencyKey: "reset-request-1" } },
	));
	await waitFor(() => expect(screen.getByText("No resets available")).toBeInTheDocument());
	vi.unstubAllGlobals();
});

it("reuses a reset idempotency key after a failed confirmed retry", async () => {
	const accountWithReset = { ...activeAccount, capacity: { ...capacity, resetCredits: { availableCount: 1 } } };
	const response = { ...accountResponse, accounts: [accountWithReset, inactiveAccount] };
	vi.stubGlobal("crypto", { randomUUID: () => "stable-reset-key" });
	getMock.mockResolvedValue({ data: response });
	let attempts = 0;
	postMock.mockImplementation((path: string) => {
		if (path === "/api/v1/agents/codex/accounts/ensure") return Promise.resolve({ data: response });
		if (path === "/api/v1/agents/codex/accounts/{accountId}/reset-credit/consume") {
			attempts += 1;
			return attempts === 1 ? Promise.resolve({ error: new Error("temporary failure") }) : Promise.resolve({ data: response });
		}
		return Promise.resolve({ data: {} });
	});
	const { container } = renderSection();
	await screen.findByText("active@example.com");
	fireEvent.click(container.querySelector(`[data-account-id="${activeAccount.id}"] button`) as HTMLButtonElement);
	fireEvent.click(await screen.findByRole("button", { name: "Use reset" }));
	let dialog = await screen.findByRole("dialog");
	fireEvent.click(within(dialog).getByRole("button", { name: "Use reset" }));
	await screen.findAllByText("temporary failure");
	dialog = screen.getByRole("dialog");
	fireEvent.click(within(dialog).getByRole("button", { name: "Use reset" }));
	await waitFor(() => expect(postMock.mock.calls.filter(([path]) => path === "/api/v1/agents/codex/accounts/{accountId}/reset-credit/consume")).toHaveLength(2));
	const resetCalls = postMock.mock.calls.filter(([path]) => path === "/api/v1/agents/codex/accounts/{accountId}/reset-credit/consume");
	expect(resetCalls.map(([, request]) => request.body.idempotencyKey)).toEqual(["stable-reset-key", "stable-reset-key"]);
	vi.unstubAllGlobals();
});

it("uses safe fallback headings and preserves stale values without exposing raw limit ids", async () => {
	const staleAccount = {
		...activeAccount,
		capacity: {
			...capacity,
			freshness: "stale",
			reasonCode: "capacity_provider_rejected",
			reason: "raw provider text must not be rendered",
			checkedAt: "2026-08-31T10:00:00Z",
			overall: null,
			additionalBuckets: [{
				limitId: "provider-secret-bucket-id",
				reached: "not_reached",
				primary: { usedPercent: 75, windowDurationMinutes: 60, resetsAt: null },
			}],
		},
	};
	const staleResponse = { ...accountResponse, accounts: [staleAccount] };
	getMock.mockResolvedValue({ data: staleResponse });
	postMock.mockResolvedValue({ data: staleResponse });
	const { container } = renderSection();
	await screen.findByText("active@example.com");
	fireEvent.click(container.querySelector(`[data-account-id="${activeAccount.id}"] button`) as HTMLButtonElement);

	expect(await screen.findByText("Additional usage limits")).toBeInTheDocument();
	expect(screen.queryByText("provider-secret-bucket-id")).not.toBeInTheDocument();
	expect(screen.getByRole("status")).toHaveTextContent(/Last updated/);
	expect(screen.getByRole("status")).not.toHaveTextContent("raw provider text");
	expect(screen.getByRole("progressbar")).toHaveAttribute("aria-valuenow", "25");
});

it("shows a safe provider-unavailable reason when no previous usage limits exist", async () => {
	const unavailableAccount = {
		...activeAccount,
		capacity: {
			...capacity,
			state: "unknown",
			freshness: "stale",
			plan: null,
			remainingPercent: null,
			reasonCode: "capacity_provider_unavailable",
			reason: "raw transport error must not be rendered",
			checkedAt: null,
			overall: null,
			additionalBuckets: [],
			resetCredits: null,
		},
	};
	const unavailableResponse = { ...accountResponse, accounts: [unavailableAccount] };
	getMock.mockResolvedValue({ data: unavailableResponse });
	postMock.mockResolvedValue({ data: unavailableResponse });
	const { container } = renderSection();
	expect((await screen.findAllByText("active@example.com")).length).toBeGreaterThan(0);
	fireEvent.click(container.querySelector(`[data-account-id="${activeAccount.id}"] button`) as HTMLButtonElement);

	expect(await screen.findByText("Usage unavailable.")).toBeInTheDocument();
	expect(screen.getByRole("button", { name: "Try again" })).toBeEnabled();
	expect(screen.queryByText("raw transport error")).not.toBeInTheDocument();
});

it("quietly refreshes invalidated capacity without showing an internal warning", async () => {
	const invalidatedAccount = {
		...activeAccount,
		capacity: {
			...capacity,
			state: "unknown",
			freshness: "stale",
			plan: null,
			remainingPercent: null,
			reasonCode: "capacity_invalidated",
			reason: "internal invalidation detail",
			overall: null,
			additionalBuckets: [],
		},
		usageSummary: {
			lifetimeTokens: 62700000000,
			peakDailyTokens: 2000000000,
			longestRunningTurnSeconds: 26340,
			currentStreakDays: 2,
			longestStreakDays: 99,
			observedAt: "2026-08-31T10:00:00Z",
		},
	};
	const invalidatedResponse = { ...accountResponse, accounts: [invalidatedAccount] };
	getMock.mockResolvedValue({ data: invalidatedResponse });
	postMock.mockResolvedValue({ data: invalidatedResponse });
	const { container } = renderSection();
	await screen.findAllByText("active@example.com");
	fireEvent.click(container.querySelector(`[data-account-id="${activeAccount.id}"] button`) as HTMLButtonElement);

	expect(await screen.findByRole("region", { name: "Activity" })).toBeInTheDocument();
	expect(screen.queryByText("Usage capacity changed and must be checked again.")).not.toBeInTheDocument();
	expect(screen.queryByText("internal invalidation detail")).not.toBeInTheDocument();
});

it("collapses the provider while rotating only its chevron", async () => {
	renderSection();
	await screen.findByText("active@example.com");
	const providerToggle = screen.getByRole("button", { name: /Codex/ });
	const icon = providerToggle.querySelector("img");
	const chevron = providerToggle.querySelector("svg");
	expect(icon).not.toBeNull();
	expect(chevron).not.toBeNull();
	fireEvent.click(providerToggle);
	expect(screen.queryByText("active@example.com")).not.toBeInTheDocument();
	expect(icon?.getAttribute("class")).not.toContain("rotate");
	expect(chevron?.getAttribute("class")).toContain("rotate");
});
