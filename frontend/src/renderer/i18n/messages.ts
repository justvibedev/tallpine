// The English catalog, one JSON file per namespace (en/<namespace>.json, see
// AGENTS.md, i18n), merged into one flat object so keys and t() calls do not
// name a namespace. The app is English only. A new namespace file is imported
// here; i18n-catalog.test.ts fails when this list and en/ differ or when two
// files define the same key.
import agentSwitch from "./en/agentSwitch.json";
import artifacts from "./en/artifacts.json";
import automations from "./en/automations.json";
import backlog from "./en/backlog.json";
import browser from "./en/browser.json";
import chat from "./en/chat.json";
import command from "./en/command.json";
import common from "./en/common.json";
import contextMeter from "./en/contextMeter.json";
import createProject from "./en/createProject.json";
import cues from "./en/cues.json";
import daemon from "./en/daemon.json";
import files from "./en/files.json";
import inspector from "./en/inspector.json";
import mobile from "./en/mobile.json";
import planCard from "./en/planCard.json";
import pr from "./en/pr.json";
import remote from "./en/remote.json";
import settingsAgentAccounts from "./en/settings-agentAccounts.json";
import settingsAgentPolicy from "./en/settings-agentPolicy.json";
import settingsBrowserImport from "./en/settings-browserImport.json";
import settingsBrowserProfiles from "./en/settings-browserProfiles.json";
import settingsCodexAccounts from "./en/settings-codexAccounts.json";
import settingsHarness from "./en/settings-harness.json";
import settingsInstructions from "./en/settings-instructions.json";
import settingsModels from "./en/settings-models.json";
import settingsProject from "./en/settings-project.json";
import settingsStorageUsage from "./en/settings-storageUsage.json";
import settings from "./en/settings.json";
import shell from "./en/shell.json";
import shortcut from "./en/shortcut.json";
import sideChat from "./en/sideChat.json";
import startup from "./en/startup.json";
import terminal from "./en/terminal.json";

/** English is the only catalog; keys are typed from it. */
export const enMessages = {
	...agentSwitch,
	...artifacts,
	...automations,
	...backlog,
	...browser,
	...chat,
	...command,
	...common,
	...contextMeter,
	...createProject,
	...cues,
	...daemon,
	...files,
	...inspector,
	...mobile,
	...planCard,
	...pr,
	...remote,
	...settingsAgentAccounts,
	...settingsAgentPolicy,
	...settingsBrowserImport,
	...settingsBrowserProfiles,
	...settingsCodexAccounts,
	...settingsHarness,
	...settingsInstructions,
	...settingsModels,
	...settingsProject,
	...settingsStorageUsage,
	...settings,
	...shell,
	...shortcut,
	...sideChat,
	...startup,
	...terminal,
};

export type MessageKey = {
	[K in keyof typeof enMessages]: typeof enMessages[K] extends string ? K : never;
}[keyof typeof enMessages];

type PluralCategory = "zero" | "one" | "two" | "few" | "many" | "other";
export type PluralMessageKey = MessageKey extends infer Key extends string
	? Key extends `${infer Base}_${PluralCategory}`
		? Base
		: never
	: never;

export type MessageCatalog = Record<MessageKey, string>;
