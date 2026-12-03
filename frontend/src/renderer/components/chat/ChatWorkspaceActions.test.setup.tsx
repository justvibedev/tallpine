// The setup module registers vi.mock calls, so it must be imported before ChatWorkspace.
import {
	cleanupChatWorkspaceTest,
	resetChatWorkspaceMocks,
} from "./ChatWorkspace.test.setup";
import { afterEach, beforeEach } from "vitest";

beforeEach(resetChatWorkspaceMocks);

afterEach(async () => {
	await cleanupChatWorkspaceTest();
});
