import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { type ComponentProps
} from "react";
import { beforeEach, vi } from "vitest";
import { CreateProjectFlow, type CloneProjectInput, type CreateProjectInput } from "./CreateProjectFlow";
import { useUiStore } from "../stores/ui-store";
import { useSidebarOrderStore } from "../stores/sidebar-order-store";

const bridgeMocks = vi.hoisted(() => ({
	checkAncestorRepo: vi.fn(),
	checkGitRepository: vi.fn(),
	checkGitHubRepositoryAvailability: vi.fn(),
	chooseDirectory: vi.fn(),
	getGitHubLogin: vi.fn(),
	getCachedGitHubOwners: vi.fn(),
	refreshGitHubOwners: vi.fn(),
	getRepositoryBranch: vi.fn(),
	scanImportFolder: vi.fn(),
	connectProviderAuth: vi.fn(),
	openExternal: vi.fn(),
}));

const apiMocks = vi.hoisted(() => ({
	POST: vi.fn(),
	apiErrorMessage: vi.fn((error: unknown, fallback = "Request failed") =>
		typeof error === "object" && error !== null && "message" in error ? String((error as { message?: unknown }).message) : fallback,
	),
}));

vi.mock("../lib/bridge", () => ({
	tallpineBridge: {
		app: {
			checkAncestorRepo: bridgeMocks.checkAncestorRepo,
			checkGitRepository: bridgeMocks.checkGitRepository,
			checkGitHubRepositoryAvailability: bridgeMocks.checkGitHubRepositoryAvailability,
		chooseDirectory: bridgeMocks.chooseDirectory,
		getGitHubLogin: bridgeMocks.getGitHubLogin,
		getCachedGitHubOwners: bridgeMocks.getCachedGitHubOwners,
		refreshGitHubOwners: bridgeMocks.refreshGitHubOwners,
		getRepositoryBranch: bridgeMocks.getRepositoryBranch,
			scanImportFolder: bridgeMocks.scanImportFolder,
			openExternal: bridgeMocks.openExternal,
		},
		cloud: {
			connectProviderAuth: bridgeMocks.connectProviderAuth,
		},
	},
}));

vi.mock("../lib/api-client", () => ({
	apiClient: {
		POST: apiMocks.POST,
	},
	apiErrorCode: (error: unknown) =>
		typeof error === "object" && error !== null && "code" in error ? error.code : undefined,
	apiErrorMessage: apiMocks.apiErrorMessage,
}));

const hostMocks = vi.hoisted(() => ({
	aGet: vi.fn(), aPost: vi.fn(), bGet: vi.fn(), bPost: vi.fn(),
}));
vi.mock("../lib/host-clients", () => {
	const client = (hostId: string) => hostId === "host-a"
		? { GET: hostMocks.aGet, POST: hostMocks.aPost }
		: { GET: hostMocks.bGet, POST: hostMocks.bPost };
	return { clientForHost: client, clientForSessionHost: client };
});

const githubDaemonMocks = vi.hoisted(() => ({
	getGitHubStatus: vi.fn().mockResolvedValue({ connected: false }),
	listGitHubRepos: vi.fn().mockResolvedValue({ repos: [] }),
}));

vi.mock("../lib/github-daemon", () => ({
	getGitHubStatus: githubDaemonMocks.getGitHubStatus,
	listGitHubRepos: githubDaemonMocks.listGitHubRepos,
	isGitHubAuthInvalidError: (error: unknown) =>
		typeof error === "object" && error !== null && "code" in error && error.code === "GITHUB_AUTH_INVALID",
}));

// Cloud stand-ins: the flow only consumes the gate flag, the session status,
// and the typed client's createProject; everything else stays out of scope.
const cloudMocks = vi.hoisted(() => ({
	cloudEnabled: false,
	coderAvailable: false,
	// Whether the control plane's default sandbox provider is coder.
	coderDefault: false,
	// Overrides the org's providers outright (null = derive from coderAvailable).
	providers: null as string[] | null,
	// Coder templates the picker lists (empty = deployment offers none / unreachable).
	coderTemplates: [] as { id: string; name: string; displayName?: string; description?: string; parameters?: string[] }[],
	orgCoderConfig: null as { baseUrl: string } | null,
	sessionStatus: "unauthenticated",
	createProject: vi.fn(),
	listUserProviderConnections: vi.fn(),
	putGitHubPAT: vi.fn(),
	validateSavedRepositoryAccess: vi.fn(),
	startGitHubInstallation: vi.fn(),
	getGitHubUser: vi.fn(),
	listGitHubInstallations: vi.fn(),
	syncGitHubInstallation: vi.fn(),
	listGitHubRepositories: vi.fn(),
	createGitHubProject: vi.fn(),
	createStandaloneProject: vi.fn(),
	getCoderTemplateParameters: vi.fn(),
	listProjects: vi.fn(),
	signIn: vi.fn(),
}));








// Probe stand-in: the real sheet needs a QueryClientProvider + agent catalog to
// render. These tests only care which path/kind CreateProjectFlow hands it and
// whether it's open, so a thin stub keeps the suite fast and focused.
// RequiredAgentField is left real (the cloud agent step below renders it
// directly against provider-connection state); only the heavy local sheet,
// which needs its own daemon-backed state, is stubbed.
vi.mock("./CreateProjectAgentSheet", async (importOriginal) => ({
	...(await importOriginal<typeof import("./CreateProjectAgentSheet")>()),
	CreateProjectAgentSheet: ({
		error,
		isCreating,
		isInitializing,
		kind,
		onSubmit,
		onKeepCheckout,
		open,
		path,
		shake,
	}: {
		error?: string | null;
		isCreating: boolean;
		isInitializing: boolean;
		kind: string;
		onSubmit: (selection: { workerAgent: string; orchestratorAgent: string }) => Promise<void>;
		onKeepCheckout?: () => void;
		open: boolean;
		path: string | null;
		shake?: boolean;
	}) =>
		open && (isCreating || isInitializing) ? null : open ? (
			<div className={shake ? "modal-shake" : undefined} data-kind={kind} data-path={path ?? ""} data-testid="agent-sheet">
				{error ? <span>{error}</span> : null}
				{onKeepCheckout ? <button onClick={onKeepCheckout}>Keep checkout and close</button> : null}
				<button
					type="button"
					onClick={() => void onSubmit({ workerAgent: "codex", orchestratorAgent: "codex" })}
				>
					Submit agents
				</button>
			</div>
		) : null,
}));

// Probe stand-in: the real dialog needs its own form state and validation.
// These tests only care whether the clone flow is on screen and that the
// droppedPath guard leaves it alone, so a thin stub keeps the suite focused.
vi.mock("./CloneRepositoryDialog", () => ({
	default: ({ disabled, error, open, onBack, onChange, onClose, onContinue, onUseExisting, value }: {
		disabled?: boolean;
		error?: string | null;
		onBack?: () => void;
		onChange?: (value: { remoteUrl: string; destinationParent: string }) => void;
		onClose?: () => void;
		onContinue?: (selection: { remoteUrl: string; destinationParent: string; targetPath: string }) => void;
		onUseExisting?: (path: string) => void;
		open: boolean;
		value: { remoteUrl: string; destinationParent: string };
	}) =>
		open ? (
			<div data-testid="clone-dialog" data-destination={value.destinationParent}>
				{error ? <span>{error}</span> : null}
				<input
					aria-label="Clone URL"
					value={value.remoteUrl}
					onChange={(event) => onChange?.({ ...value, remoteUrl: event.target.value })}
				/>
				<button type="button" onClick={onBack}>Back clone</button>
				<button type="button" onClick={onClose}>Close clone</button>
				<button type="button" disabled={disabled} onClick={() => onUseExisting?.("/repo/existing")}>Use existing checkout</button>
				<button type="button" onClick={() => onContinue?.({ remoteUrl: "file:///source/empty-repository.git", destinationParent: "/repo", targetPath: "/repo/empty-repository" })}>
					Continue clone
				</button>
			</div>
		) : null,
}));

export function okScan(path: string) {
	return {
		path,
		repos: [
			{
				branch: "main",
				hasRemote: true,
				name: "proj",
				path,
				relativePath: ".",
				remote: "git@github.com:example/proj.git",
				status: "ok" as const,
			},
		],
	};
}

export const noop = {
	onCloneProject: async (_input: CloneProjectInput) => undefined,
	onCreateProject: async (_input: CreateProjectInput) => undefined,
	onInitializeProject: async (_path: string) => undefined,
};

export function renderChooseFlow(overrides: Partial<ComponentProps<typeof CreateProjectFlow>> = {}) {
	return render(
		<CreateProjectFlow mode="choose" {...noop} {...overrides}>
			{({ choosePath }) => <button onClick={choosePath}>New project</button>}
		</CreateProjectFlow>,
	);
}

export async function openSource(user: ReturnType<typeof userEvent.setup>, name: string) {
	await user.click(screen.getByRole("button", { name: "New project" }));
	await user.click(await screen.findByRole("button", { name }));
}

export function projectValidation(
	path: string,
	overrides: Partial<{
		isValid: boolean;
		blockingErrors: string[];
		nextStep: "error" | "choose_import_kind" | "prepare_git" | "continue";
		root: Partial<{
			repoPath: string;
			isRepo: boolean;
			hasCommit: boolean;
			hasOrigin: boolean;
			isEmptyFolder: boolean;
			needsGitInit: boolean;
			requiredActions: string[];
			blockingErrors: string[];
		}>;
		childRepos: Array<{
			repoPath: string;
			isRepo: boolean;
			hasCommit: boolean;
			hasOrigin: boolean;
			isEmptyFolder: boolean;
			needsGitInit: boolean;
			requiredActions: string[];
			blockingErrors: string[];
		}>;
		warning: string;
	}> = {},
) {
	return {
		importKind: "project",
		isValid: overrides.isValid ?? true,
		blockingErrors: overrides.blockingErrors ?? [],
		root: {
			repoPath: overrides.root?.repoPath ?? path,
			isRepo: overrides.root?.isRepo ?? true,
			hasCommit: overrides.root?.hasCommit ?? true,
			hasOrigin: overrides.root?.hasOrigin ?? true,
			isEmptyFolder: overrides.root?.isEmptyFolder ?? false,
			needsGitInit: overrides.root?.needsGitInit ?? false,
			requiredActions: overrides.root?.requiredActions ?? [],
			blockingErrors: overrides.root?.blockingErrors ?? [],
		},
		childRepos: overrides.childRepos,
		nextStep: overrides.nextStep ?? "continue",
		warning: overrides.warning,
	};
}

beforeEach(() => {
	useSidebarOrderStore.setState({ projectOrder: [], pendingCreatedProjectIds: [], sessionOrders: {} });
	bridgeMocks.checkAncestorRepo.mockReset().mockResolvedValue(undefined);
	bridgeMocks.checkGitRepository.mockReset().mockResolvedValue(true);
	bridgeMocks.checkGitHubRepositoryAvailability.mockReset().mockResolvedValue({ available: true });
	bridgeMocks.chooseDirectory.mockReset();
	bridgeMocks.getGitHubLogin.mockReset().mockResolvedValue("");
	bridgeMocks.getCachedGitHubOwners.mockReset().mockResolvedValue([{ login: "username", avatarUrl: "https://avatars.example/username" }, { login: "acme", avatarUrl: "https://avatars.example/acme" }]);
	bridgeMocks.refreshGitHubOwners.mockReset().mockResolvedValue([{ login: "username", avatarUrl: "https://avatars.example/username" }, { login: "acme", avatarUrl: "https://avatars.example/acme" }]);
	bridgeMocks.getRepositoryBranch.mockReset().mockResolvedValue(undefined);
	bridgeMocks.scanImportFolder.mockReset().mockImplementation(async ({ path }: { path: string }) => okScan(path));
	bridgeMocks.connectProviderAuth.mockReset().mockRejectedValue(new Error("No browser auth flow for github in tests"));
	bridgeMocks.openExternal.mockReset().mockResolvedValue(undefined);
	apiMocks.POST.mockReset();
	hostMocks.aGet.mockReset(); hostMocks.aPost.mockReset();
	hostMocks.bGet.mockReset(); hostMocks.bPost.mockReset();
	apiMocks.apiErrorMessage.mockClear();
	cloudMocks.cloudEnabled = false;
	cloudMocks.coderAvailable = false;
	cloudMocks.coderDefault = false;
	cloudMocks.providers = null;
	cloudMocks.coderTemplates = [];
	cloudMocks.orgCoderConfig = null;
	cloudMocks.sessionStatus = "unauthenticated";
	cloudMocks.createProject.mockReset();
	// The user's personal connections: a logged-in Claude Code harness, and no
	// GitHub credential (so the GitHub connect panel shows by default).
	cloudMocks.listUserProviderConnections.mockReset().mockResolvedValue({
		providerConnections: [
			{
				id: "conn-1",
				provider: "claude-code",
				label: "default",
				config: {},
				validationState: "valid",
				createdAt: "2026-01-01T00:00:00Z",
				updatedAt: "2026-01-01T00:00:00Z",
			},
		],
	});
	cloudMocks.putGitHubPAT.mockReset().mockResolvedValue({
		providerConnection: { id: "gh-1", provider: "github", label: "default", config: {}, validationState: "valid", createdAt: "", updatedAt: "" },
	});
	cloudMocks.validateSavedRepositoryAccess.mockReset().mockResolvedValue({ writeAccess: true });
	// Default: no GitHub App installation, so the connect button shows.
	cloudMocks.startGitHubInstallation.mockReset().mockResolvedValue({ installationUrl: "https://github.com/apps/ao/installations/new", expiresAt: "" });
	cloudMocks.getGitHubUser.mockReset().mockResolvedValue({ connected: false, installations: [] });
	cloudMocks.listGitHubInstallations.mockReset().mockResolvedValue({ installations: [] });
	cloudMocks.syncGitHubInstallation.mockReset().mockResolvedValue({ installation: {} });
	cloudMocks.listGitHubRepositories.mockReset().mockResolvedValue({ items: [], page: { hasMore: false } });
	cloudMocks.createGitHubProject.mockReset().mockResolvedValue({ project: { id: "cp-app" } });
	cloudMocks.createStandaloneProject.mockReset().mockResolvedValue({ project: { id: "cp-standalone" } });
	cloudMocks.getCoderTemplateParameters.mockReset().mockResolvedValue({ parameters: [] });
	githubDaemonMocks.getGitHubStatus.mockReset().mockResolvedValue({ connected: false });
	githubDaemonMocks.listGitHubRepos.mockReset().mockResolvedValue({ repos: [] });
	cloudMocks.signIn.mockReset();
	window.localStorage.clear();
	useUiStore.setState({ globalToast: null, globalToasts: [], projectCreationPending: false });
});

export { bridgeMocks, apiMocks, hostMocks };
