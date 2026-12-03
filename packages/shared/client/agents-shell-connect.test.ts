import { describe, expect, it } from "vitest";
import { getAgentModels, refreshAgentModels, refreshAgents } from "./agents";
import { HOST_API_VERSION, parseHostIdentity, readAdvertisedEndpoints, readHostIdentity } from "./connect";
import { errorResponse, fakeClient, fakeHttpClient } from "./fake-transport";
import { closeShellTerminal, listShellTerminals, openShellTerminal, retitleShellTerminal } from "./shell";

describe("agents", () => {
	it("refreshes the agent catalog", async () => {
		const { client, calls } = fakeClient(() => Response.json({ agents: [] }));
		await refreshAgents(client);
		expect(calls[0]).toMatchObject({ method: "POST", path: "/api/v1/agents/refresh" });
	});

	it("reads and refreshes an agent's models with the project scope", async () => {
		const { client, calls } = fakeClient(() => Response.json({ models: [] }));
		await getAgentModels(client, "claude-code", { projectId: "p", catalogOnly: true });
		await refreshAgentModels(client, "codex", { projectId: "", revalidate: true });
		await refreshAgentModels(client, "codex");
		expect(calls.map((c) => [c.method, c.path, c.query])).toEqual([
			["GET", "/api/v1/agents/claude-code/models", { projectId: "p", catalogOnly: "true" }],
			["POST", "/api/v1/agents/codex/models/refresh", { revalidate: "true" }],
			["POST", "/api/v1/agents/codex/models/refresh", {}],
		]);
	});

	it("throws a failed model refresh", async () => {
		const { client } = fakeClient(() => errorResponse(502, "AGENT_PROBE_FAILED", "The agent did not answer."));
		await expect(refreshAgentModels(client, "codex")).rejects.toMatchObject({ code: "AGENT_PROBE_FAILED" });
	});
});

describe("shell terminals", () => {
	const shellTerminal = { handleId: "h1", title: "zsh" };
	it("lists, opens and retitles", async () => {
		const { client, calls } = fakeClient((call) =>
			Response.json(call.method === "GET" ? { shellTerminals: [shellTerminal] } : { shellTerminal }),
		);
		expect(await listShellTerminals(client)).toEqual([shellTerminal]);
		expect(await openShellTerminal(client, { sessionId: "s1" } as never)).toEqual(shellTerminal);
		expect(await retitleShellTerminal(client, "h1", "build")).toEqual(shellTerminal);
		expect(calls.map((c) => [c.method, c.path, c.body])).toEqual([
			["GET", "/api/v1/shell-terminals", undefined],
			["POST", "/api/v1/shell-terminals", { sessionId: "s1" }],
			["PATCH", "/api/v1/shell-terminals/h1", { title: "build" }],
		]);
	});

	it("treats closing a terminal the daemon no longer has as closed", async () => {
		const { client, calls } = fakeClient(() => errorResponse(404, "SHELL_TERMINAL_NOT_FOUND", "gone"));
		await expect(closeShellTerminal(client, "h1")).resolves.toBeUndefined();
		expect(calls[0]).toMatchObject({ method: "DELETE", path: "/api/v1/shell-terminals/h1" });
		const busy = fakeClient(() => errorResponse(409, "SHELL_TERMINAL_BUSY", "busy"));
		await expect(closeShellTerminal(busy.client, "h1")).rejects.toMatchObject({ code: "SHELL_TERMINAL_BUSY" });
	});
});

describe("shell terminals over the throwing HTTP transport", () => {
	it("treats closing a terminal the daemon no longer has as closed", async () => {
		const gone = fakeHttpClient(() => errorResponse(404, "SHELL_TERMINAL_NOT_FOUND", "gone"));
		await expect(closeShellTerminal(gone.client, "h1")).resolves.toBeUndefined();
		const busy = fakeHttpClient(() => errorResponse(409, "SHELL_TERMINAL_BUSY", "busy"));
		await expect(closeShellTerminal(busy.client, "h1")).rejects.toMatchObject({ code: "SHELL_TERMINAL_BUSY" });
	});
});

describe("connect", () => {
	it("reads the host identity and checks the API version", async () => {
		const { client, calls } = fakeClient(() => Response.json({ hostId: "host-1", apiVersion: HOST_API_VERSION }));
		expect(await readHostIdentity(client)).toEqual({ hostId: "host-1", compatible: true });
		expect(calls[0]).toMatchObject({ method: "GET", path: "/api/v1/identity" });
	});

	it("reads an unverified identity body defensively", () => {
		expect(parseHostIdentity({ hostId: "h", apiVersion: 2 })).toEqual({ hostId: "h", compatible: false });
		expect(parseHostIdentity({ hostId: 7 })).toEqual({ hostId: "", compatible: false });
		expect(parseHostIdentity(null)).toEqual({ hostId: "", compatible: false });
	});

	it("names the status when the probe is refused", async () => {
		const { client } = fakeClient(() => new Response("", { status: 503 }));
		await expect(readHostIdentity(client)).rejects.toMatchObject({ message: "identity probe returned 503" });
	});

	it("reads the advertised endpoints", async () => {
		const endpoints = [{ kind: "lan", host: "10.0.0.2", port: 3011, secure: true }];
		const { client, calls } = fakeClient(() => Response.json({ endpoints }));
		expect(await readAdvertisedEndpoints(client)).toEqual(endpoints);
		expect(calls[0].path).toBe("/api/v1/endpoints");
	});
});
