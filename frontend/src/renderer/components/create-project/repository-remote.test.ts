import { describe, expect, it } from "vitest";
import { repositoryAvatarFromGitUrl, sameProjectPath } from "./repository-remote";

describe("sameProjectPath (one copy for the clone and import flows)", () => {
	it("ignores surrounding whitespace, trailing separators and backslashes", () => {
		expect(sameProjectPath(" /code/app/ ", "/code/app", false)).toBe(true);
		expect(sameProjectPath("C:\\code\\app\\", "C:/code/app", false)).toBe(true);
	});

	it("ignores case only where the file system does", () => {
		expect(sameProjectPath("/code/App", "/code/app", false)).toBe(false);
		expect(sameProjectPath("/code/App", "/code/app", true)).toBe(true);
	});
});

describe("repositoryAvatarFromGitUrl (one copy for the clone and import flows)", () => {
	it("uses each provider's avatar endpoint, for https and scp remotes", () => {
		expect(repositoryAvatarFromGitUrl("git@github.com:acme/app.git")).toEqual({ owner: "acme", url: "https://github.com/acme.png?size=64" });
		expect(repositoryAvatarFromGitUrl("https://gitlab.com/acme/app")).toEqual({ owner: "acme", url: "https://gitlab.com/-/avatar?username=acme" });
		expect(repositoryAvatarFromGitUrl("https://git.example.com/acme/app.git")?.url).toBe("https://unavatar.io/git.example.com/acme");
	});

	it("returns null for something that is not a repository remote", () => {
		expect(repositoryAvatarFromGitUrl("not a url")).toBeNull();
		expect(repositoryAvatarFromGitUrl("https://github.com/acme")).toBeNull();
	});
});
