import { createSafariFixture, fixtureRoot } from "./browser-profile-import-test-helpers";
import fs from "node:fs/promises";
import { mkdir, readdir, truncate, writeFile } from "node:fs/promises";
import path from "node:path";
import Database from "better-sqlite3";
import { describe, expect, it, vi } from "vitest";
import { BrowserHistoryStore } from "./browser-history-store";
import { BrowserProfileImportService } from "./browser-profile-import/service";
import { BrowserProfileStore } from "./browser-profile-store";

describe("BrowserProfileImportService", () => {
	it("does not probe Safari protected data during general discovery or another browser import", async () => {
		const root = await fixtureRoot();
		await createSafariFixture(root);
		const firefox = path.join(root, "Library", "Application Support", "Firefox", "Profiles", "test.default");
		await mkdir(firefox, { recursive: true });
		const db = new Database(path.join(firefox, "places.sqlite"));
		db.exec("CREATE TABLE moz_places (url TEXT, title TEXT, visit_count INTEGER, last_visit_date INTEGER); INSERT INTO moz_places VALUES ('https://example.com', 'Firefox', 1, 1767225600000000)");
		db.close();
		const original = fs.lstat;
		const sourceLstatCalls: string[] = [];
		const sourceLstat = ((file: Parameters<typeof fs.lstat>[0], options: never) => {
			sourceLstatCalls.push(String(file));
			if (String(file).includes("com.apple.Safari")) return Promise.reject(Object.assign(new Error("blocked"), { code: "EPERM" }));
			return original(file, options);
		}) as typeof fs.lstat;
		const stateDir = path.join(root, "tallpine-state");
		const profileStore = new BrowserProfileStore({ stateDir });
		await profileStore.load();
		const service = new BrowserProfileImportService({ stateDir, profileStore, sourceLstat,
			historyStore: new BrowserHistoryStore({ stateDir }), platform: "darwin", homeDir: root, env: {},
			fromPartition: () => ({ cookies: { set: async () => undefined }, clearStorageData: async () => undefined, clearCache: async () => undefined }),
		});
		const discovery = await service.discover();
		expect(discovery.warnings).toBeUndefined();
		expect(discovery.sources).toEqual(expect.arrayContaining([
			expect.objectContaining({ name: "Safari", profilesDeferred: true, profiles: [] }),
			expect.objectContaining({ name: "Firefox" }),
		]));
		expect(sourceLstatCalls).toEqual([]);

		const firefoxSource = discovery.sources.find((source) => source.name === "Firefox")!;
		await expect(service.import({ requestId: "18181818-1818-4818-8818-181818181818", sourceId: firefoxSource.id,
			profileIds: [firefoxSource.profiles[0]!.id], includeCookies: false, includeHistory: true,
			destination: { mode: "merge", name: "Firefox despite Safari" },
		}, vi.fn())).resolves.toMatchObject({ entries: [{ importedHistoryEntries: 1 }] });
		expect(sourceLstatCalls).toEqual([]);

		const safariSource = discovery.sources.find((source) => source.name === "Safari")!;
		await expect(service.discover({ sourceId: safariSource.id })).resolves.toMatchObject({
			sources: [],
			warnings: ["safari-access-denied"],
		});
	});

	it("bounds Safari metadata snapshots and removes discovery staging", async () => {
		const root = await fixtureRoot();
		const { library } = await createSafariFixture(root);
		const stateDir = path.join(root, "tallpine-state");
		const profileStore = new BrowserProfileStore({ stateDir });
		await profileStore.load();
		const service = new BrowserProfileImportService({ stateDir, profileStore,
			historyStore: new BrowserHistoryStore({ stateDir }), platform: "darwin", homeDir: root, env: {},
			fromPartition: () => ({ cookies: { set: async () => undefined }, clearStorageData: async () => undefined, clearCache: async () => undefined }),
		});
		const backup = vi.spyOn(Database.prototype, "backup");
		const shallow = await service.discover();
		await service.discover({ sourceId: shallow.sources[0]!.id });
		expect(backup).toHaveBeenCalledWith(expect.stringContaining(path.join(stateDir, "browser-import-staging")));
		expect(await readdir(path.join(stateDir, "browser-import-staging"))).toEqual([]);
		backup.mockClear();
		await truncate(path.join(library, "Containers", "com.apple.Safari", "Data", "Library", "Safari", "SafariTabs.db"), 256 * 1024 * 1024 + 1);
		const discovery = await service.discover({ sourceId: shallow.sources[0]!.id });
		expect(backup).not.toHaveBeenCalled();
		expect(discovery.sources[0]!.profiles[0]!.name).toBe("Personal");
		expect(await readdir(path.join(stateDir, "browser-import-staging"))).toEqual([]);
	});

	it("discovers Safari profiles only on macOS and keeps their paths private", async () => {
		const root = await fixtureRoot();
		await createSafariFixture(root);
		const stateDir = path.join(root, "tallpine-state");
		const profileStore = new BrowserProfileStore({ stateDir });
		await profileStore.load();
		const createService = (platform: NodeJS.Platform) => new BrowserProfileImportService({
			stateDir,
			profileStore,
			historyStore: new BrowserHistoryStore({ stateDir }),
			platform,
			homeDir: root,
			env: {},
			fromPartition: () => ({ cookies: { set: async () => undefined }, clearStorageData: async () => undefined, clearCache: async () => undefined }),
		});

		expect((await createService("win32").discover()).sources).toEqual([]);
		const darwinService = createService("darwin");
		const shallow = await darwinService.discover();
		expect(shallow.sources).toEqual([expect.objectContaining({ name: "Safari", profilesDeferred: true, profiles: [] })]);
		const discovery = await darwinService.discover({ sourceId: shallow.sources[0]!.id });
		expect(discovery.sources).toEqual([expect.objectContaining({
			name: "Safari",
			family: "safari",
			cookieSupport: "supported",
			profiles: [
				expect.objectContaining({ name: "Personal browsing", default: true }),
				expect.objectContaining({ name: "Work", default: false }),
			],
		})]);
		expect(JSON.stringify(discovery)).not.toContain(root);
	});

	it("imports Safari BinaryCookies and Core Data history into a new profile", async () => {
		const root = await fixtureRoot();
		await createSafariFixture(root);
		const stateDir = path.join(root, "tallpine-state");
		const profileStore = new BrowserProfileStore({ stateDir });
		await profileStore.load();
		const historyStore = new BrowserHistoryStore({ stateDir });
		const importedCookies: Array<{ name?: string; value?: string; domain?: string; sameSite?: string; secure?: boolean; httpOnly?: boolean }> = [];
		const service = new BrowserProfileImportService({
			stateDir,
			profileStore,
			historyStore,
			platform: "darwin",
			homeDir: root,
			env: {},
			now: () => new Date("2026-01-01T00:00:00.000Z"),
			fromPartition: () => ({
				cookies: { set: async (cookie) => { importedCookies.push(cookie); } },
				clearStorageData: async () => undefined,
				clearCache: async () => undefined,
			}),
		});
		const shallow = await service.discover();
		const source = (await service.discover({ sourceId: shallow.sources[0]!.id })).sources[0]!;
		const result = await service.import({
			requestId: "15151515-1515-4515-8515-151515151515",
			sourceId: source.id,
			profileIds: [source.profiles[0]!.id],
			includeCookies: true,
			includeHistory: true,
			destination: { mode: "merge", name: "Imported Safari" },
		}, vi.fn());

		expect(importedCookies).toContainEqual(expect.objectContaining({
			name: "session",
			value: "safari",
			domain: ".webkit.org",
			secure: true,
			httpOnly: true,
			sameSite: "no_restriction",
		}));
		expect(importedCookies).toContainEqual(expect.objectContaining({
			name: "__Host-user_session_same_site",
			secure: true,
			httpOnly: true,
			sameSite: "strict",
		}));
		expect(importedCookies.find((cookie) => cookie.name === "__Host-user_session_same_site")).not.toHaveProperty("domain");
		expect(result.entries[0]).toMatchObject({ importedCookies: 2, skippedCookies: 1, importedHistoryEntries: 1 });
		expect(result.entries[0]!.warnings).toContainEqual({ code: "expired-cookies-skipped", count: 1 });
		const profileId = result.entries[0]!.destinationProfile.id;
		expect(await historyStore.suggest(profileId, "webkit")).toEqual([
			{ url: "https://webkit.org/from-safari", title: "Safari history" },
		]);
		expect(await readdir(path.join(stateDir, "browser-import-staging"))).toEqual([]);
	});

	it("imports a named Safari profile from its profile-specific stores", async () => {
		const root = await fixtureRoot();
		await createSafariFixture(root);
		const stateDir = path.join(root, "tallpine-state");
		const profileStore = new BrowserProfileStore({ stateDir });
		await profileStore.load();
		const historyStore = new BrowserHistoryStore({ stateDir });
		const importedCookies: Array<{ name?: string; value?: string; sameSite?: string; secure?: boolean; httpOnly?: boolean }> = [];
		const service = new BrowserProfileImportService({
			stateDir,
			profileStore,
			historyStore,
			platform: "darwin",
			homeDir: root,
			env: {},
			now: () => new Date("2026-01-01T00:00:00.000Z"),
			fromPartition: () => ({
				cookies: { set: async (cookie) => { importedCookies.push(cookie); } },
				clearStorageData: async () => undefined,
				clearCache: async () => undefined,
			}),
		});
		const shallow = await service.discover();
		const source = (await service.discover({ sourceId: shallow.sources[0]!.id })).sources[0]!;
		const work = source.profiles.find((profile) => profile.name === "Work")!;
		const result = await service.import({
			requestId: "16161616-1616-4616-8616-161616161616",
			sourceId: source.id,
			profileIds: [work.id],
			includeCookies: true,
			includeHistory: true,
			destination: { mode: "merge", name: "Safari Work" },
		}, vi.fn());

		expect(importedCookies).toEqual([expect.objectContaining({ name: "work", value: "named", sameSite: "lax" })]);
		expect(result.entries[0]).toMatchObject({ importedCookies: 1, importedHistoryEntries: 1 });
		expect(await historyStore.suggest(result.entries[0]!.destinationProfile.id, "work")).toEqual([
			{ url: "https://example.com/work", title: "Work history" },
		]);
	});

	it("rejects malformed Safari cookie files before creating a destination", async () => {
		const root = await fixtureRoot();
		const { library } = await createSafariFixture(root);
		await writeFile(path.join(
			library,
			"Containers",
			"com.apple.Safari",
			"Data",
			"Library",
			"Cookies",
			"Cookies.binarycookies",
		), Buffer.from("cook\0\0\0\x01broken", "binary"));
		const stateDir = path.join(root, "tallpine-state");
		const profileStore = new BrowserProfileStore({ stateDir });
		await profileStore.load();
		const service = new BrowserProfileImportService({
			stateDir,
			profileStore,
			historyStore: new BrowserHistoryStore({ stateDir }),
			platform: "darwin",
			homeDir: root,
			env: {},
			fromPartition: () => ({ cookies: { set: async () => undefined }, clearStorageData: async () => undefined, clearCache: async () => undefined }),
		});
		const shallow = await service.discover();
		const source = (await service.discover({ sourceId: shallow.sources[0]!.id })).sources[0]!;

		await expect(service.import({
			requestId: "17171717-1717-4717-8717-171717171717",
			sourceId: source.id,
			profileIds: [source.profiles[0]!.id],
			includeCookies: true,
			includeHistory: false,
			destination: { mode: "merge", name: "Broken Safari" },
		}, vi.fn())).rejects.toThrow("supported cookie data");
		expect(profileStore.profiles).toEqual([]);
		expect(await readdir(path.join(stateDir, "browser-import-staging"))).toEqual([]);
	});
});
