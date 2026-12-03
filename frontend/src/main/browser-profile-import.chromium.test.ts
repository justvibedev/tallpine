import { createChromeFixture, fixtureRoot } from "./browser-profile-import-test-helpers";
import { createCipheriv, createHash } from "node:crypto";
import { readdir } from "node:fs/promises";
import path from "node:path";
import Database from "better-sqlite3";
import { describe, expect, it, vi } from "vitest";
import { BrowserHistoryStore } from "./browser-history-store";
import { BrowserProfileImportService } from "./browser-profile-import/service";
import { decryptWindowsChromiumCookie } from "./browser-profile-import/chromium-decrypt";
import { BrowserProfileStore } from "./browser-profile-store";

describe("BrowserProfileImportService", () => {
	it("retries when a Chromium SQLite backup resolves without creating its snapshot", async () => {
		const root = await fixtureRoot();
		const { localAppData } = await createChromeFixture(root);
		const stateDir = path.join(root, "tallpine-state");
		const profileStore = new BrowserProfileStore({ stateDir });
		await profileStore.load();
		const backup = vi.spyOn(Database.prototype, "backup");
		backup.mockImplementationOnce(async () => undefined);
		const service = new BrowserProfileImportService({
			stateDir,
			profileStore,
			historyStore: new BrowserHistoryStore({ stateDir }),
			platform: "win32",
			homeDir: root,
			env: { LOCALAPPDATA: localAppData },
			fromPartition: () => ({ cookies: { set: async () => undefined }, clearStorageData: async () => undefined, clearCache: async () => undefined }),
		});
		const source = (await service.discover()).sources[0]!;

		const result = await service.import({
			requestId: "19191919-1919-4919-8919-191919191919",
			sourceId: source.id,
			profileIds: [source.profiles[0]!.id],
			includeCookies: false,
			includeHistory: true,
			destination: { mode: "merge", name: "Retried Chrome" },
		}, vi.fn());

		expect(backup).toHaveBeenCalledTimes(2);
		expect(result.entries[0]).toMatchObject({ importedHistoryEntries: 2 });
		expect(await readdir(path.join(stateDir, "browser-import-staging"))).toEqual([]);
	});

	it("retries when a Chromium SQLite backup rejects before succeeding", async () => {
		const root = await fixtureRoot();
		const { localAppData } = await createChromeFixture(root);
		const stateDir = path.join(root, "tallpine-state");
		const profileStore = new BrowserProfileStore({ stateDir });
		await profileStore.load();
		const backup = vi.spyOn(Database.prototype, "backup");
		backup.mockRejectedValueOnce(new Error("SQLITE_BUSY: database is locked"));
		const service = new BrowserProfileImportService({
			stateDir,
			profileStore,
			historyStore: new BrowserHistoryStore({ stateDir }),
			platform: "win32",
			homeDir: root,
			env: { LOCALAPPDATA: localAppData },
			fromPartition: () => ({ cookies: { set: async () => undefined }, clearStorageData: async () => undefined, clearCache: async () => undefined }),
		});
		const source = (await service.discover()).sources[0]!;

		const result = await service.import({
			requestId: "21212121-2121-4121-8121-212121212121",
			sourceId: source.id,
			profileIds: [source.profiles[0]!.id],
			includeCookies: false,
			includeHistory: true,
			destination: { mode: "merge", name: "Retried Busy Chrome" },
		}, vi.fn());

		expect(backup).toHaveBeenCalledTimes(2);
		expect(result.entries[0]).toMatchObject({ importedHistoryEntries: 2 });
		expect(await readdir(path.join(stateDir, "browser-import-staging"))).toEqual([]);
	});

	it("returns an actionable Chromium snapshot error when retry cannot create the temporary database copy", async () => {
		const root = await fixtureRoot();
		const { localAppData } = await createChromeFixture(root);
		const stateDir = path.join(root, "tallpine-state");
		const profileStore = new BrowserProfileStore({ stateDir });
		await profileStore.load();
		vi.spyOn(Database.prototype, "backup").mockResolvedValue(undefined);
		const service = new BrowserProfileImportService({
			stateDir,
			profileStore,
			historyStore: new BrowserHistoryStore({ stateDir }),
			platform: "win32",
			homeDir: root,
			env: { LOCALAPPDATA: localAppData },
			fromPartition: () => ({ cookies: { set: async () => undefined }, clearStorageData: async () => undefined, clearCache: async () => undefined }),
		});
		const source = (await service.discover()).sources[0]!;

		await expect(service.import({
			requestId: "20202020-2020-4020-8020-202020202020",
			sourceId: source.id,
			profileIds: [source.profiles[0]!.id],
			includeCookies: false,
			includeHistory: true,
			destination: { mode: "merge", name: "Broken Chrome Snapshot" },
		}, vi.fn())).rejects.toThrow("Tallpine couldn't create a temporary copy of Google Chrome's profile database");
		expect(profileStore.profiles).toEqual([]);
		expect(await readdir(path.join(stateDir, "browser-import-staging"))).toEqual([]);
	});

	it("returns an actionable Chromium snapshot error when backup rejects after retry", async () => {
		const root = await fixtureRoot();
		const { localAppData } = await createChromeFixture(root);
		const stateDir = path.join(root, "tallpine-state");
		const profileStore = new BrowserProfileStore({ stateDir });
		await profileStore.load();
		const backup = vi.spyOn(Database.prototype, "backup").mockRejectedValue(new Error("SQLITE_BUSY: database is locked"));
		const service = new BrowserProfileImportService({
			stateDir,
			profileStore,
			historyStore: new BrowserHistoryStore({ stateDir }),
			platform: "win32",
			homeDir: root,
			env: { LOCALAPPDATA: localAppData },
			fromPartition: () => ({ cookies: { set: async () => undefined }, clearStorageData: async () => undefined, clearCache: async () => undefined }),
		});
		const source = (await service.discover()).sources[0]!;

		await expect(service.import({
			requestId: "22222222-2222-4222-8222-222222222222",
			sourceId: source.id,
			profileIds: [source.profiles[0]!.id],
			includeCookies: false,
			includeHistory: true,
			destination: { mode: "merge", name: "Busy Chrome Snapshot" },
		}, vi.fn())).rejects.toThrow("Tallpine couldn't create a temporary copy of Google Chrome's profile database");
		expect(backup).toHaveBeenCalledTimes(2);
		expect(profileStore.profiles).toEqual([]);
		expect(await readdir(path.join(stateDir, "browser-import-staging"))).toEqual([]);
	});

	it("removes Chromium v24's domain hash from decrypted Windows cookie values", () => {
		const host = ".example.com";
		const key = Buffer.alloc(32, 0x11);
		const nonce = Buffer.alloc(12, 0x22);
		const cipher = createCipheriv("aes-256-gcm", key, nonce);
		const plaintext = Buffer.concat([
			createHash("sha256").update(host).digest(),
			Buffer.from("usable-cookie-value"),
		]);
		const ciphertext = Buffer.concat([cipher.update(plaintext), cipher.final()]);
		const encrypted = Buffer.concat([Buffer.from("v10"), nonce, ciphertext, cipher.getAuthTag()]);

		expect(decryptWindowsChromiumCookie(encrypted, key, host)).toBe("usable-cookie-value");
		expect(decryptWindowsChromiumCookie(encrypted, key, ".wrong.example")).not.toBe("usable-cookie-value");
	});
});
