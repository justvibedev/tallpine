import { createLiveFirefoxFixture, fixtureRoot } from "./browser-profile-import-test-helpers";
import { createHash } from "node:crypto";
import { mkdir, readFile, symlink, writeFile } from "node:fs/promises";
import path from "node:path";
import Database from "better-sqlite3";
import { describe, expect, it, vi } from "vitest";
import { BrowserHistoryStore } from "./browser-history-store";
import { BrowserProfileImportService } from "./browser-profile-import/service";
import { BrowserProfileStore } from "./browser-profile-store";

describe("BrowserProfileImportService", () => {
	it.each(["linux", "darwin", "win32"] as const)("uses registered Firefox names and defaults on %s without changing source files", async (platform) => {
		const root = await fixtureRoot();
		const browserRoot = platform === "linux" ? path.join(root, ".mozilla", "firefox")
			: platform === "darwin" ? path.join(root, "Library", "Application Support", "Firefox")
				: path.join(root, "Mozilla", "Firefox");
		const directory = platform === "linux" ? "abc123.Work" : "Profiles/abc123.Work";
		const absolute = path.join(browserRoot, "nested", "xyz.default-release");
		for (const profile of [path.join(browserRoot, directory), absolute]) {
			await mkdir(profile, { recursive: true });
			const db = new Database(path.join(profile, "places.sqlite"));
			db.exec("CREATE TABLE moz_places (url TEXT)");
			db.close();
		}
		const registry = `; Firefox registry\r\n[General]\r\nStartWithLastProfile=1\r\n[Profile0]\r\nName=Client Research\r\nIsRelative=1\r\nPath=${directory}\r\nDefault=1\r\n[Profile1]\r\nName=Personal=Archive\r\nIsRelative=0\r\nPath=${absolute}\r\n`;
		await writeFile(path.join(browserRoot, "profiles.ini"), registry);
		const before = await Promise.all([directory, path.relative(browserRoot, absolute)].map((dir) => readFile(path.join(browserRoot, dir, "places.sqlite"))));
		const stateDir = path.join(root, "tallpine-state");
		const service = new BrowserProfileImportService({
			stateDir, profileStore: new BrowserProfileStore({ stateDir }), historyStore: new BrowserHistoryStore({ stateDir }),
			platform, homeDir: root, env: { APPDATA: root }, fromPartition: vi.fn(),
		});
		const discovery = await service.discover();
		expect(discovery.sources.find((source) => source.name === "Firefox")?.profiles).toEqual([
			{ id: expect.stringMatching(/^[a-f0-9]{32}$/), name: "Client Research", default: true },
			{ id: expect.stringMatching(/^[a-f0-9]{32}$/), name: "Personal=Archive", default: false },
		]);
		expect(JSON.stringify(discovery)).not.toContain(root);
		expect(await readFile(path.join(browserRoot, "profiles.ini"), "utf8")).toBe(registry);
		expect(await Promise.all([directory, path.relative(browserRoot, absolute)].map((dir) => readFile(path.join(browserRoot, dir, "places.sqlite"))))).toEqual(before);
	});

	it.each(["relative", "absolute", "escape", "symlink"])("validates %s Firefox install defaults and deduplicates registered aliases", async (kind) => {
		const root = await fixtureRoot();
		const browserRoot = path.join(root, ".mozilla", "firefox");
		const profileRoot = path.join(browserRoot, "Profiles", "abc.default-release");
		await mkdir(profileRoot, { recursive: true });
		const db = new Database(path.join(profileRoot, "places.sqlite"));
		db.exec("CREATE TABLE moz_places (url TEXT)");
		db.close();
		await symlink(profileRoot, path.join(browserRoot, "linked"));
		await symlink(profileRoot, path.join(root, "outside"));
		const selected = kind === "relative" ? "Profiles/abc.default-release" : kind === "absolute" ? profileRoot
			: kind === "escape" ? "../../outside" : "linked";
		await writeFile(path.join(browserRoot, "profiles.ini"), `[InstallABC123]\nDefault=${selected}\nLocked=1\n[Profile0]\nName=Client Research\nIsRelative=1\nPath=Profiles/abc.default-release\n[Profile1]\nName=Client Research\nIsRelative=0\nPath=${profileRoot}\n[Profile2]\nName=Client Research\nIsRelative=1\nPath=./Profiles/abc.default-release\n`);
		const stateDir = path.join(root, "tallpine-state");
		const service = new BrowserProfileImportService({
			stateDir, profileStore: new BrowserProfileStore({ stateDir }), historyStore: new BrowserHistoryStore({ stateDir }),
			platform: "linux", homeDir: root, env: {}, fromPartition: vi.fn(),
		});
		expect((await service.discover()).sources[0]?.profiles).toEqual([
			{ id: expect.stringMatching(/^[a-f0-9]{32}$/), name: "Client Research", default: kind === "relative" || kind === "absolute" },
		]);
	});

	it("accepts absolute Firefox registry paths through a canonical parent alias without changing source files", async () => {
		const root = await fixtureRoot();
		const canonicalHome = path.join(root, "canonical-home");
		const aliasHome = path.join(root, "alias-home");
		const browserRoot = path.join(canonicalHome, ".mozilla", "firefox");
		const profileRoot = path.join(browserRoot, "Profiles", "abc.Work");
		await mkdir(profileRoot, { recursive: true });
		await symlink(canonicalHome, aliasHome);
		const databaseFile = path.join(profileRoot, "places.sqlite");
		const db = new Database(databaseFile);
		db.exec("CREATE TABLE moz_places (url TEXT)");
		db.close();
		const aliasedProfile = path.join(aliasHome, ".mozilla", "firefox", "Profiles", "abc.Work");
		const registryFile = path.join(browserRoot, "profiles.ini");
		await writeFile(registryFile, `[InstallABC123]\nDefault=${aliasedProfile}\nLocked=1\n[Profile0]\nName=Client Research\nIsRelative=0\nPath=${aliasedProfile}\n`);
		const before = await Promise.all([registryFile, databaseFile].map(async (file) => {
			const bytes = await readFile(file);
			return { bytes, hash: createHash("sha256").update(bytes).digest("hex") };
		}));
		const stateDir = path.join(root, "tallpine-state");
		const service = new BrowserProfileImportService({
			stateDir, profileStore: new BrowserProfileStore({ stateDir }), historyStore: new BrowserHistoryStore({ stateDir }),
			platform: "linux", homeDir: aliasHome, env: {}, fromPartition: vi.fn(),
		});
		const discovery = await service.discover();
		expect(discovery.sources.find((source) => source.name === "Firefox")?.profiles).toEqual([
			{ id: expect.stringMatching(/^[a-f0-9]{32}$/), name: "Client Research", default: true },
		]);
		expect(JSON.stringify(discovery)).not.toContain(root);
		const after = await Promise.all([registryFile, databaseFile].map(async (file) => {
			const bytes = await readFile(file);
			return { bytes, hash: createHash("sha256").update(bytes).digest("hex") };
		}));
		expect(after).toEqual(before);
	});

	it("treats valid Firefox install defaults as authoritative for every discovered profile", async () => {
		const root = await fixtureRoot();
		const browserRoot = path.join(root, ".mozilla", "firefox");
		for (const directory of ["legacy.Legacy", "work.Work", "orphan.default-release"]) {
			const profileRoot = path.join(browserRoot, "Profiles", directory);
			await mkdir(profileRoot, { recursive: true });
			const db = new Database(path.join(profileRoot, "places.sqlite"));
			db.exec("CREATE TABLE moz_places (url TEXT)");
			db.close();
		}
		await writeFile(path.join(browserRoot, "profiles.ini"), "[InstallABC123]\nDefault=Profiles/work.Work\n[InstallDEF456]\nDefault=Profiles/work.Work\n[Profile0]\nName=Legacy\nIsRelative=1\nPath=Profiles/legacy.Legacy\nDefault=1\n[Profile1]\nName=Work\nIsRelative=1\nPath=Profiles/work.Work\n");
		const stateDir = path.join(root, "tallpine-state");
		const service = new BrowserProfileImportService({
			stateDir, profileStore: new BrowserProfileStore({ stateDir }), historyStore: new BrowserHistoryStore({ stateDir }),
			platform: "linux", homeDir: root, env: {}, fromPartition: vi.fn(),
		});
		const discovery = await service.discover();
		expect(discovery.sources[0]?.profiles).toEqual([
			{ id: expect.stringMatching(/^[a-f0-9]{32}$/), name: "Work", default: true },
			{ id: expect.stringMatching(/^[a-f0-9]{32}$/), name: "default-release", default: false },
			{ id: expect.stringMatching(/^[a-f0-9]{32}$/), name: "Legacy", default: false },
		]);
		expect(JSON.stringify(discovery)).not.toContain(root);
	});

	it.each(["outside", "symlink"])("retains Firefox legacy defaults when the install default is %s", async (kind) => {
		const root = await fixtureRoot();
		const browserRoot = path.join(root, ".mozilla", "firefox");
		for (const directory of ["legacy.Legacy", "work.Work", "orphan.default-release"]) {
			const profileRoot = path.join(browserRoot, "Profiles", directory);
			await mkdir(profileRoot, { recursive: true });
			const db = new Database(path.join(profileRoot, "places.sqlite"));
			db.exec("CREATE TABLE moz_places (url TEXT)");
			db.close();
		}
		const selected = kind === "outside" ? path.join(root, "outside") : path.join(browserRoot, "linked");
		if (kind === "outside") await mkdir(selected);
		else await symlink(path.join(browserRoot, "Profiles", "work.Work"), selected);
		await writeFile(path.join(browserRoot, "profiles.ini"), `[InstallABC123]\nDefault=${selected}\n[Profile0]\nName=Legacy\nIsRelative=1\nPath=Profiles/legacy.Legacy\nDefault=1\n[Profile1]\nName=Work\nIsRelative=1\nPath=Profiles/work.Work\n`);
		const stateDir = path.join(root, "tallpine-state");
		const service = new BrowserProfileImportService({
			stateDir, profileStore: new BrowserProfileStore({ stateDir }), historyStore: new BrowserHistoryStore({ stateDir }),
			platform: "linux", homeDir: root, env: {}, fromPartition: vi.fn(),
		});
		const discovery = await service.discover();
		expect(discovery.sources[0]?.profiles).toEqual([
			{ id: expect.stringMatching(/^[a-f0-9]{32}$/), name: "default-release", default: true },
			{ id: expect.stringMatching(/^[a-f0-9]{32}$/), name: "Legacy", default: true },
			{ id: expect.stringMatching(/^[a-f0-9]{32}$/), name: "Work", default: false },
		]);
		expect(JSON.stringify(discovery)).not.toContain(root);
	});

	it.each(["missing", "malformed", "oversized", "symlink", "escape", "profile-symlink"])("safely falls back from a %s Firefox registry", async (kind) => {
		const root = await fixtureRoot();
		const browserRoot = path.join(root, ".mozilla", "firefox");
		for (const profile of [path.join(browserRoot, "abc.Work"), path.join(root, "outside")]) {
			await mkdir(profile, { recursive: true });
			const db = new Database(path.join(profile, "places.sqlite"));
			db.exec("CREATE TABLE moz_places (url TEXT)");
			db.close();
		}
		const file = path.join(browserRoot, "profiles.ini");
		if (kind === "malformed") await writeFile(file, "[Profile0\nName=Wrong\nIsRelative=1\nPath=abc.Work\nDefault=1");
		if (kind === "oversized") await writeFile(file, "x".repeat(5 * 1024 * 1024));
		if (kind === "symlink") {
			await writeFile(path.join(root, "registry"), "[Profile0]\nName=Wrong\nIsRelative=1\nPath=abc.Work\nDefault=1");
			await symlink(path.join(root, "registry"), file);
		}
		if (kind === "escape") await writeFile(file, `[Profile0]\nName=Outside\nIsRelative=1\nPath=../../outside\n[Profile1]\nName=Outside absolute\nIsRelative=0\nPath=${path.join(root, "outside")}\n`);
		if (kind === "profile-symlink") {
			await symlink(path.join(root, "outside"), path.join(browserRoot, "linked"));
			await writeFile(file, "[Profile0]\nName=Outside\nIsRelative=1\nPath=linked\n");
		}
		const stateDir = path.join(root, "tallpine-state");
		const service = new BrowserProfileImportService({
			stateDir, profileStore: new BrowserProfileStore({ stateDir }), historyStore: new BrowserHistoryStore({ stateDir }),
			platform: "linux", homeDir: root, env: {}, fromPartition: vi.fn(),
		});
		expect((await service.discover()).sources[0]?.profiles).toEqual([
			{ id: expect.stringMatching(/^[a-f0-9]{32}$/), name: "Work", default: false },
		]);
	});

	it("imports a transaction-consistent Firefox snapshot while the source databases are open", async () => {
		const root = await fixtureRoot();
		const fixture = await createLiveFirefoxFixture(root);
		try {
			const stateDir = path.join(root, "tallpine-state");
			const profileStore = new BrowserProfileStore({ stateDir });
			await profileStore.load();
			const historyStore = new BrowserHistoryStore({ stateDir });
			const cookies = vi.fn(async () => undefined);
			const service = new BrowserProfileImportService({
				stateDir,
				profileStore,
				historyStore,
				platform: "win32",
				homeDir: root,
				env: { APPDATA: fixture.appData },
				now: () => new Date("2026-01-01T00:00:00.000Z"),
				fromPartition: () => ({
					cookies: { set: cookies },
					clearStorageData: async () => undefined,
					clearCache: async () => undefined,
				}),
			});
			const source = (await service.discover()).sources[0]!;
			expect(source).toMatchObject({ name: "Firefox", family: "firefox" });

			const result = await service.import({
				requestId: "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa",
				sourceId: source.id,
				profileIds: [source.profiles[0]!.id],
				includeCookies: true,
				includeHistory: true,
				destination: { mode: "merge", name: "Imported Firefox" },
			}, vi.fn());

			expect(result.entries[0]).toMatchObject({
				importedCookies: 1,
				importedHistoryEntries: 1,
				skippedCookies: 1,
			});
			expect(result.entries[0]!.warnings).toContainEqual({ code: "isolated-cookies-skipped", count: 1 });
			expect(cookies).toHaveBeenCalledWith(expect.objectContaining({
				name: "session",
				value: "firefox",
			}));
		} finally {
			fixture.close();
		}
	});

	it("imports cookies from older Firefox schemas without sameSite", async () => {
		const root = await fixtureRoot();
		const appData = path.join(root, "roaming");
		const profileRoot = path.join(appData, "Mozilla", "Firefox", "Profiles", "legacy.default-release");
		await mkdir(profileRoot, { recursive: true });
		const database = new Database(path.join(profileRoot, "cookies.sqlite"));
		database.exec(`
			CREATE TABLE moz_cookies (
				host TEXT, name TEXT, value TEXT, path TEXT, expiry INTEGER,
				isSecure INTEGER, isHttpOnly INTEGER, originAttributes TEXT,
				lastAccessed INTEGER, creationTime INTEGER
			);
			INSERT INTO moz_cookies VALUES ('.example.com', 'legacy', 'value', '/', 1893456000, 1, 1, '', 2, 1);
		`);
		database.close();
		const stateDir = path.join(root, "tallpine-state");
		const profileStore = new BrowserProfileStore({ stateDir });
		await profileStore.load();
		const setCookie = vi.fn(async () => undefined);
		const service = new BrowserProfileImportService({
			stateDir,
			profileStore,
			historyStore: new BrowserHistoryStore({ stateDir }),
			platform: "win32",
			homeDir: root,
			env: { APPDATA: appData },
			now: () => new Date("2026-01-01T00:00:00.000Z"),
			fromPartition: () => ({
				cookies: { set: setCookie },
				clearStorageData: async () => undefined,
				clearCache: async () => undefined,
			}),
		});
		const source = (await service.discover()).sources[0]!;
		const result = await service.import({
			requestId: "abababab-abab-4bab-8bab-abababababab",
			sourceId: source.id,
			profileIds: [source.profiles[0]!.id],
			includeCookies: true,
			includeHistory: false,
			destination: { mode: "merge", name: "Legacy Firefox" },
		}, vi.fn());

		expect(setCookie).toHaveBeenCalledWith(expect.objectContaining({ name: "legacy", sameSite: "unspecified" }));
		expect(result.entries[0]!.warnings).toContainEqual({ code: "cookie-attributes-defaulted", count: 1 });
	});

	it("imports Firefox history when a detected profile has an empty cookie database", async () => {
		const root = await fixtureRoot();
		const appData = path.join(root, "roaming");
		const profileRoot = path.join(appData, "Mozilla", "Firefox", "Profiles", "fixture.default-release");
		await mkdir(profileRoot, { recursive: true });
		new Database(path.join(profileRoot, "cookies.sqlite")).close();
		const history = new Database(path.join(profileRoot, "places.sqlite"));
		history.exec(`
			CREATE TABLE moz_places (url TEXT, title TEXT, visit_count INTEGER, last_visit_date INTEGER);
			INSERT INTO moz_places VALUES ('https://example.com/from-firefox', 'Firefox fixture', 3, 1767225600000000);
		`);
		history.close();

		const stateDir = path.join(root, "tallpine-state");
		const profileStore = new BrowserProfileStore({ stateDir });
		await profileStore.load();
		const setCookie = vi.fn(async () => undefined);
		const service = new BrowserProfileImportService({
			stateDir,
			profileStore,
			historyStore: new BrowserHistoryStore({ stateDir }),
			platform: "win32",
			homeDir: root,
			env: { APPDATA: appData },
			fromPartition: () => ({
				cookies: { set: setCookie },
				clearStorageData: async () => undefined,
				clearCache: async () => undefined,
			}),
		});
		const source = (await service.discover()).sources[0]!;
		const result = await service.import({
			requestId: "abababab-abab-4bab-8bab-abababababab",
			sourceId: source.id,
			profileIds: [source.profiles[0]!.id],
			includeCookies: true,
			includeHistory: true,
			destination: { mode: "merge", name: "History-only Firefox" },
		}, vi.fn());

		expect(result.entries[0]).toMatchObject({
			importedCookies: 0,
			importedHistoryEntries: 1,
			warnings: [expect.objectContaining({ code: "cookie-database-missing" })],
		});
		expect(setCookie).not.toHaveBeenCalled();
	});
});
