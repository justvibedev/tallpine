import { fileURLToPath } from "node:url";

export default {
	test: {
		environment: "node",
		include: ["**/*.test.ts"],
	},
	// packages/shared has no install of its own; resolve its one runtime
	// dependency to the frontend copy, as the desktop build does.
	resolve: {
		alias: { "openapi-fetch": fileURLToPath(new URL("../../frontend/node_modules/openapi-fetch", import.meta.url)) },
	},
};
