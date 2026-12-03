import { mkdir, mkdtemp, rm, writeFile } from "node:fs/promises";
import os from "node:os";
import path from "node:path";
import Database from "better-sqlite3";
import { afterEach, vi } from "vitest";

const temporaryDirectories: string[] = [];

afterEach(async () => {
	vi.restoreAllMocks();
	await Promise.all(temporaryDirectories.splice(0).map((directory) => rm(directory, { recursive: true, force: true })));
});

export async function fixtureRoot(): Promise<string> {
	const directory = await mkdtemp(path.join(os.tmpdir(), "tallpine-browser-import-"));
	temporaryDirectories.push(directory);
	return directory;
}

export async function createChromeFixture(root: string): Promise<{ localAppData: string; profileRoot: string }> {
	const localAppData = path.join(root, "local");
	const userData = path.join(localAppData, "Google", "Chrome", "User Data");
	const profileRoot = path.join(userData, "Default");
	await mkdir(path.join(profileRoot, "Network"), { recursive: true });
	await writeFile(path.join(userData, "Local State"), JSON.stringify({ profile: { info_cache: { Default: { name: "Personal" } } } }));

	const cookies = new Database(path.join(profileRoot, "Network", "Cookies"));
	cookies.exec(`
		CREATE TABLE cookies (
			host_key TEXT, name TEXT, value TEXT, encrypted_value BLOB, path TEXT,
			expires_utc INTEGER, is_secure INTEGER, is_httponly INTEGER, samesite INTEGER,
			top_frame_site_key TEXT, last_access_utc INTEGER, creation_utc INTEGER
		)
	`);
	const future = chromiumMicros("2030-01-01T00:00:00.000Z");
	const past = chromiumMicros("2020-01-01T00:00:00.000Z");
	const insertCookie = cookies.prepare("INSERT INTO cookies VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)");
	insertCookie.run(".github.com", "session", "usable", Buffer.alloc(0), "/", future, 1, 1, 1, "", future, future);
	insertCookie.run(".github.com", "empty", "", Buffer.alloc(0), "/", future, 1, 0, 1, "", future - 1, future - 1);
	insertCookie.run(".github.com", "app-bound", "", Buffer.from("v20-unavailable"), "/", future, 1, 1, 1, "", future - 2, future - 2);
	insertCookie.run(".github.com", "expired", "old", Buffer.alloc(0), "/", past, 1, 0, 1, "", past, past);
	insertCookie.run(".example.com", "filtered", "nope", Buffer.alloc(0), "/", future, 1, 0, 1, "", future - 3, future - 3);
	insertCookie.run(".isolated.example", "partitioned", "private", Buffer.alloc(0), "/", future, 1, 1, 1, "https://top.example", future + 1, future + 1);
	cookies.close();

	const history = new Database(path.join(profileRoot, "History"));
	history.exec("CREATE TABLE urls (url TEXT, title TEXT, visit_count INTEGER, last_visit_time INTEGER)");
	const insertHistory = history.prepare("INSERT INTO urls VALUES (?, ?, ?, ?)");
	insertHistory.run("https://github.com/openai", "OpenAI", 4, chromiumMicros("2026-01-01T00:00:00.000Z"));
	insertHistory.run("https://example.com/private", "Filtered", 1, chromiumMicros("2026-01-02T00:00:00.000Z"));
	history.close();
	return { localAppData, profileRoot };
}

export async function addChromeProfile(
	localAppData: string,
	directory: string,
	name: string,
	cookieValue = "secondary",
	historyTitle = "Secondary",
): Promise<void> {
	const userData = path.join(localAppData, "Google", "Chrome", "User Data");
	const profileRoot = path.join(userData, directory);
	await mkdir(path.join(profileRoot, "Network"), { recursive: true });
	await writeFile(path.join(userData, "Local State"), JSON.stringify({
		profile: { info_cache: { Default: { name: "Personal" }, [directory]: { name } } },
	}));
	const future = chromiumMicros("2030-01-01T00:00:00.000Z");
	const cookies = new Database(path.join(profileRoot, "Network", "Cookies"));
	cookies.exec(`
		CREATE TABLE cookies (
			host_key TEXT, name TEXT, value TEXT, encrypted_value BLOB, path TEXT,
			expires_utc INTEGER, is_secure INTEGER, is_httponly INTEGER, samesite INTEGER,
			top_frame_site_key TEXT, last_access_utc INTEGER, creation_utc INTEGER
		)
	`);
	cookies.prepare("INSERT INTO cookies VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)").run(
		".github.com", "session", cookieValue, Buffer.alloc(0), "/", future, 1, 1, 1, "", future, future,
	);
	cookies.close();
	const history = new Database(path.join(profileRoot, "History"));
	history.exec("CREATE TABLE urls (url TEXT, title TEXT, visit_count INTEGER, last_visit_time INTEGER)");
	history.prepare("INSERT INTO urls VALUES (?, ?, ?, ?)").run(
		"https://github.com/openai",
		historyTitle,
		7,
		chromiumMicros("2026-02-01T00:00:00.000Z"),
	);
	history.close();
}

export async function createLiveFirefoxFixture(root: string): Promise<{
	appData: string;
	close: () => void;
}> {
	const appData = path.join(root, "roaming");
	const profileRoot = path.join(appData, "Mozilla", "Firefox", "Profiles", "fixture.default-release");
	await mkdir(profileRoot, { recursive: true });

	const cookies = new Database(path.join(profileRoot, "cookies.sqlite"));
	cookies.pragma("journal_mode = WAL");
	cookies.pragma("wal_autocheckpoint = 0");
	cookies.exec(`
		CREATE TABLE moz_cookies (
			host TEXT, name TEXT, value TEXT, path TEXT, expiry INTEGER,
			isSecure INTEGER, isHttpOnly INTEGER, sameSite INTEGER,
			originAttributes TEXT, lastAccessed INTEGER, creationTime INTEGER
		);
		INSERT INTO moz_cookies VALUES ('.example.com', 'session', 'firefox', '/', 1893456000, 1, 1, 1, '', 2, 1);
		INSERT INTO moz_cookies VALUES ('.container.example', 'container', 'private', '/', 1893456000, 1, 1, 1, '^userContextId=2', 3, 2);
	`);

	const history = new Database(path.join(profileRoot, "places.sqlite"));
	history.pragma("journal_mode = WAL");
	history.pragma("wal_autocheckpoint = 0");
	history.exec(`
		CREATE TABLE moz_places (url TEXT, title TEXT, visit_count INTEGER, last_visit_date INTEGER);
		INSERT INTO moz_places VALUES ('https://example.com/from-firefox', 'Firefox fixture', 3, 1767225600000000);
	`);

	return {
		appData,
		close: () => {
			cookies.close();
			history.close();
		},
	};
}

export function chromiumMicros(iso: string): number {
	return Math.round((Date.parse(iso) / 1_000 + 11_644_473_600) * 1_000_000);
}

function safariSeconds(iso: string): number {
	return Date.parse(iso) / 1_000 - 978_307_200;
}

function safariBinaryCookies(cookies: Array<{
	domain: string;
	name: string;
	value: string;
	path?: string;
	expires: string;
	flags?: number;
}>): Buffer {
	const records = cookies.map((cookie) => {
		const strings = [cookie.domain, cookie.name, cookie.path ?? "/", cookie.value]
			.map((value) => Buffer.from(`${value}\0`, "utf8"));
		const offsets: number[] = [];
		let size = 56;
		for (const value of strings) {
			offsets.push(size);
			size += value.length;
		}
		const record = Buffer.alloc(size);
		record.writeUInt32LE(size, 0);
		record.writeUInt32LE(cookie.flags ?? 0, 8);
		offsets.forEach((offset, index) => record.writeUInt32LE(offset, 16 + index * 4));
		record.writeDoubleLE(safariSeconds(cookie.expires), 40);
		record.writeDoubleLE(safariSeconds("2025-01-01T00:00:00.000Z"), 48);
		strings.forEach((value, index) => value.copy(record, offsets[index]));
		return record;
	});
	const headerSize = 12 + records.length * 4;
	const page = Buffer.alloc(headerSize + records.reduce((total, record) => total + record.length, 0));
	page.writeUInt32BE(0x100, 0);
	page.writeUInt32LE(records.length, 4);
	let recordOffset = headerSize;
	records.forEach((record, index) => {
		page.writeUInt32LE(recordOffset, 8 + index * 4);
		record.copy(page, recordOffset);
		recordOffset += record.length;
	});
	const file = Buffer.alloc(12 + page.length + 8);
	file.write("cook", 0, "ascii");
	file.writeUInt32BE(1, 4);
	file.writeUInt32BE(page.length, 8);
	page.copy(file, 12);
	return file;
}

export async function createSafariFixture(root: string): Promise<{ library: string; namedProfileId: string }> {
	const library = path.join(root, "Library");
	const container = path.join(library, "Containers", "com.apple.Safari", "Data", "Library");
	const namedProfileId = "5604E6F5-02ED-4E40-8249-63DE7BC986C8";
	const safariData = path.join(container, "Safari");
	await mkdir(path.join(library, "Safari"), { recursive: true });
	await mkdir(path.join(container, "Cookies"), { recursive: true });
	await mkdir(path.join(safariData, "Profiles", namedProfileId), { recursive: true });
	await mkdir(path.join(
		container,
		"WebKit",
		"WebsiteDataStore",
		namedProfileId.toLowerCase(),
		"Cookies",
	), { recursive: true });

	const tabs = new Database(path.join(safariData, "SafariTabs.db"));
	tabs.exec("CREATE TABLE bookmarks (subtype INTEGER, external_uuid TEXT, title TEXT)");
	tabs.prepare("INSERT INTO bookmarks VALUES (?, ?, ?)").run(2, "DefaultProfile", "Personal browsing");
	tabs.prepare("INSERT INTO bookmarks VALUES (?, ?, ?)").run(2, namedProfileId.toLowerCase(), "Work");
	tabs.close();

	const writeHistory = (file: string, url: string, title: string, visits: number, visitedAt: string) => {
		const database = new Database(file);
		database.exec(`
			CREATE TABLE history_items (id INTEGER PRIMARY KEY, url TEXT, visit_count INTEGER);
			CREATE TABLE history_visits (id INTEGER PRIMARY KEY, history_item INTEGER, visit_time REAL, title TEXT);
		`);
		database.prepare("INSERT INTO history_items VALUES (1, ?, ?)").run(url, visits);
		database.prepare("INSERT INTO history_visits VALUES (1, 1, ?, ?)").run(safariSeconds(visitedAt), title);
		database.close();
	};
	writeHistory(path.join(library, "Safari", "History.db"), "https://webkit.org/from-safari", "Safari history", 4, "2026-03-01T00:00:00.000Z");
	writeHistory(path.join(safariData, "Profiles", namedProfileId, "History.db"), "https://example.com/work", "Work history", 2, "2026-03-02T00:00:00.000Z");

	await writeFile(path.join(container, "Cookies", "Cookies.binarycookies"), safariBinaryCookies([
		{ domain: ".webkit.org", name: "session", value: "safari", expires: "2030-01-01T00:00:00.000Z", flags: 0x25 },
		{ domain: "github.com", name: "__Host-user_session_same_site", value: "safari", expires: "2030-01-01T00:00:00.000Z", flags: 0x3d },
		{ domain: ".webkit.org", name: "expired", value: "old", expires: "2020-01-01T00:00:00.000Z" },
	]));
	await writeFile(path.join(
		container,
		"WebKit",
		"WebsiteDataStore",
		namedProfileId.toLowerCase(),
		"Cookies",
		"Cookies.binarycookies",
	), safariBinaryCookies([
		{ domain: ".example.com", name: "work", value: "named", expires: "2030-01-01T00:00:00.000Z", flags: 0x2c },
	]));
	return { library, namedProfileId };
}
