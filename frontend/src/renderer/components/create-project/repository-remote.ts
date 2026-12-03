/** Git remote parsing and project path identity shared by the clone and import flows. */
import { isMacPlatform, isWindowsPlatform } from "../../lib/platform";

export function repositoryAvatarFromGitUrl(raw: string): { owner: string; url: string } | null {
	const remote = repositoryRemoteParts(raw);
	if (!remote) return null;
	const encodedOwner = encodeURIComponent(remote.owner);
	switch (remote.host) {
		case "github.com":
			return { owner: remote.owner, url: `https://github.com/${encodedOwner}.png?size=64` };
		case "gitlab.com":
			return { owner: remote.owner, url: `https://gitlab.com/-/avatar?username=${encodedOwner}` };
		case "bitbucket.org":
			return { owner: remote.owner, url: `https://bitbucket.org/account/${encodedOwner}/avatar/64/` };
		default:
			// Azure DevOps and self-hosted providers do not share one public avatar
			// endpoint. Unavatar knows the common provider URL shapes and the
			// initials fallback keeps this non-blocking when it cannot resolve one.
			return { owner: remote.owner, url: `https://unavatar.io/${encodeURIComponent(remote.host)}/${encodedOwner}` };
	}
}

type RepositoryRemoteParts = {
	host: string;
	owner: string;
};

function repositoryRemoteParts(raw: string): RepositoryRemoteParts | null {
	const value = raw.trim();
	if (!value || /\s/.test(value) || value.startsWith("-")) return null;

	let host = "";
	let remotePath = "";
	const scpMatch = value.match(/^[^/@:\s]+@([^/:\s]+):(.+)$/);
	if (scpMatch?.[1] && scpMatch[2]) {
		host = scpMatch[1].toLowerCase();
		remotePath = scpMatch[2];
	} else {
		try {
			const parsed = new URL(value);
			if (!["git:", "http:", "https:", "ssh:"].includes(parsed.protocol)) return null;
			if (parsed.username || parsed.password || parsed.search) return null;
			host = parsed.hostname.toLowerCase();
			remotePath = decodeURIComponent(parsed.pathname);
		} catch {
			return null;
		}
	}

	const segments = remotePath.replace(/[\\/]+$/, "").split(/[\\/]/).filter(Boolean);
	if (segments.length < 2) return null;
	if (isProviderSubpage(host, segments)) return null;
	const repository = segments[segments.length - 1]?.replace(/\.git$/, "");
	const owner = segments[0];
	if (!repository || !owner || repository === "." || repository === ".." || /[\\/<>:"|?*]/.test(repository)) return null;
	return { host, owner };
}

export function isProviderSubpage(host: string, segments: string[]): boolean {
	const subpage = segments[2] ?? "";
	return (host === "github.com" && ["actions", "blob", "commit", "commits", "compare", "issues", "pull", "releases", "settings", "tree", "wiki"].includes(subpage)) ||
		(host === "bitbucket.org" && subpage === "pull-requests") ||
		(host === "gitlab.com" && segments.includes("merge_requests"));
}

/**
 * Whether two project folder paths name the same folder: trailing separators
 * and surrounding whitespace are ignored, backslashes match slashes, and case
 * is ignored where the default file system is case-insensitive (macOS, Windows).
 */
export function sameProjectPath(
	left: string,
	right: string,
	caseInsensitive = isMacPlatform() || isWindowsPlatform(),
): boolean {
	const normalize = (path: string) => path.trim().replace(/[\\/]+$/, "").replaceAll("\\", "/");
	const normalizedLeft = normalize(left);
	const normalizedRight = normalize(right);
	return caseInsensitive
		? normalizedLeft.toLowerCase() === normalizedRight.toLowerCase()
		: normalizedLeft === normalizedRight;
}
