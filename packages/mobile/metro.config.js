// Metro config for the mobile app inside this npm workspace.
//
// Standard Expo monorepo setup (watch the workspace root, resolve from both
// node_modules trees) - with one extra rule: force `react` and `react-native`
// to resolve to a single copy from the workspace root.
//
// Why: the root hoists react/react-native, and this package also has its own
// (older, incompatible) copies. If app code and react-native each load a
// different React, the app crashes at startup ("main has not been registered").
// Redirecting ONLY these two module trees guarantees a single instance while
// leaving every other package to resolve normally (a blanket
// disableHierarchicalLookup instead breaks nested deps -> runtime errors).
const { getDefaultConfig } = require("expo/metro-config");
const path = require("path");

const projectRoot = __dirname;
const workspaceRoot = path.resolve(projectRoot, "../..");
const localModules = path.resolve(projectRoot, "node_modules");

const config = getDefaultConfig(projectRoot);

config.watchFolders = [workspaceRoot];

// Homebrew watchman registers a macOS Files & Folders privacy entry per launch
// context. One-shot runs (CI, tests, Tallpine workers) don't need it, so fall
// back to Metro's node crawler there. Interactive `expo start` keeps watchman.
if (process.env.CI || process.env.NODE_ENV === "test" || process.env.TALLPINE_SESSION_ID || process.env.TALLPINE_NO_WATCHMAN) {
	config.resolver.useWatchman = false;
}
config.resolver.nodeModulesPaths = [localModules, path.resolve(workspaceRoot, "node_modules")];

// @tallpine/shared is plain TypeScript source one level up (not an installed
// package), so map its subpaths straight onto the workspace folder.
const sharedRoot = path.resolve(workspaceRoot, "packages/shared");
// Same for the pure presentation models in product-ui (no React, DOM or Node).
const productUiRoot = path.resolve(workspaceRoot, "packages/product-ui/src");
// The shared API client's one runtime dependency. packages/shared has no
// install of its own, so its import resolves to this package's copy.
const openapiFetchRoot = path.resolve(localModules, "openapi-fetch");
config.resolver.extraNodeModules = {
	...config.resolver.extraNodeModules,
	"@tallpine/shared": sharedRoot,
	"@tallpine/product-ui": productUiRoot,
	"openapi-fetch": openapiFetchRoot,
};

const pinned = config.resolver.resolveRequest;
config.resolver.resolveRequest = (context, moduleName, platform) => {
	if (
		moduleName === "react" ||
		moduleName.startsWith("react/") ||
		moduleName === "react-native" ||
		moduleName.startsWith("react-native/")
	) {
		return context.resolveRequest(
			{ ...context, nodeModulesPaths: [localModules], disableHierarchicalLookup: true },
			moduleName,
			platform,
		);
	}
	if (moduleName.startsWith("@tallpine/shared/")) {
		return context.resolveRequest(context, path.join(sharedRoot, moduleName.slice("@tallpine/shared/".length)), platform);
	}
	if (moduleName.startsWith("@tallpine/product-ui/")) {
		return context.resolveRequest(context, path.join(productUiRoot, moduleName.slice("@tallpine/product-ui/".length)), platform);
	}
	return pinned ? pinned(context, moduleName, platform) : context.resolveRequest(context, moduleName, platform);
};

module.exports = config;
