package codex

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
	"tallpine.eu/tallpine/backend/internal/service/shellterm"
)

type fakeCodexAccountFactory struct {
	mu               sync.Mutex
	opens            int
	capabilityChecks int
	capabilities     domain.CodexAccountCapabilities
	open             func(ports.CodexAccountContext) (ports.CodexAccountClient, error)
}

func (f *fakeCodexAccountFactory) Open(_ context.Context, account ports.CodexAccountContext) (ports.CodexAccountClient, error) {
	f.mu.Lock()
	f.opens++
	open := f.open
	f.mu.Unlock()
	if open == nil {
		return nil, errors.New("unexpected account client open")
	}
	return open(account)
}

func (f *fakeCodexAccountFactory) Capabilities(context.Context) domain.CodexAccountCapabilities {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.capabilityChecks++
	return f.capabilities
}

type fakeCodexAccountClient struct {
	read            ports.CodexAccountObservation
	readErr         error
	readFn          func(context.Context, bool) (ports.CodexAccountObservation, error)
	readStarted     chan struct{}
	readRelease     chan struct{}
	capacity        ports.CodexCapacityObservation
	capacityErr     error
	capacityFn      func(context.Context) (ports.CodexCapacityObservation, error)
	capacityStarted chan struct{}
	capacityRelease chan struct{}
	usage           ports.CodexUsageObservation
	resetOutcome    domain.CodexResetCreditOutcome
	resetErr        error
	resetKeys       []string
	resetFn         func(string) (domain.CodexResetCreditOutcome, error)
	events          chan ports.CodexAccountEvent
	logoutErr       error
	logoutCalls     int
	logoutFn        func(context.Context) error
}

func (c *fakeCodexAccountClient) Logout(ctx context.Context) error {
	c.logoutCalls++
	if c.logoutFn != nil {
		return c.logoutFn(ctx)
	}
	return c.logoutErr
}

func (c *fakeCodexAccountClient) Read(ctx context.Context, refreshToken bool) (ports.CodexAccountObservation, error) {
	if c.readFn != nil {
		return c.readFn(ctx, refreshToken)
	}
	if c.readStarted != nil {
		select {
		case c.readStarted <- struct{}{}:
		default:
		}
	}
	if c.readRelease != nil {
		select {
		case <-c.readRelease:
		case <-ctx.Done():
			return ports.CodexAccountObservation{}, ctx.Err()
		}
	}
	return c.read, c.readErr
}

func (c *fakeCodexAccountClient) ReadCapacity(ctx context.Context) (ports.CodexCapacityObservation, error) {
	if c.capacityStarted != nil {
		select {
		case c.capacityStarted <- struct{}{}:
		default:
		}
	}
	if c.capacityRelease != nil {
		select {
		case <-c.capacityRelease:
		case <-ctx.Done():
			return ports.CodexCapacityObservation{}, ctx.Err()
		}
	}
	if c.capacityFn != nil {
		return c.capacityFn(ctx)
	}
	return c.capacity, c.capacityErr
}

func (c *fakeCodexAccountClient) ReadUsage(context.Context) (ports.CodexUsageObservation, error) {
	return c.usage, nil
}
func (c *fakeCodexAccountClient) ConsumeResetCredit(_ context.Context, idempotencyKey string) (domain.CodexResetCreditOutcome, error) {
	c.resetKeys = append(c.resetKeys, idempotencyKey)
	if c.resetFn != nil {
		return c.resetFn(idempotencyKey)
	}
	return c.resetOutcome, c.resetErr
}
func (c *fakeCodexAccountClient) Events() <-chan ports.CodexAccountEvent {
	if c.events == nil {
		ch := make(chan ports.CodexAccountEvent)
		close(ch)
		return ch
	}
	return c.events
}
func (c *fakeCodexAccountClient) Close() error { return nil }

type testCodexDeviceAccount struct {
	AccountID   string
	Revision    int64
	ActivatedAt time.Time
	UpdatedAt   time.Time
}

func setTestDeviceAccount(manager *codexAccountManager, active testCodexDeviceAccount) {
	manager.deviceAccountID = active.AccountID
	manager.deviceCredentialPresent = active.AccountID != ""
	manager.snapshotRevision = active.Revision
	manager.reconciliation = domain.CodexDeviceReconciliation{
		Status: domain.CodexDeviceReconciliationVerified, ActiveAccountVerified: active.AccountID != "", ReasonCode: "verified",
	}
}

type testCodexDeviceStateSeed interface {
	testDeviceAccount() (testCodexDeviceAccount, bool)
}

type testCodexDeviceSeed struct {
	active testCodexDeviceAccount
	found  bool
}

func (s *testCodexDeviceSeed) testDeviceAccount() (testCodexDeviceAccount, bool) {
	return s.active, s.found
}

type blockingExclusiveCodexGate struct {
	entered chan struct{}
	release chan struct{}
}

type noopCodexLease struct{}

func (noopCodexLease) Release() {}
func (*blockingExclusiveCodexGate) AcquireShared(context.Context) (func(), error) {
	return func() {}, nil
}
func (*blockingExclusiveCodexGate) AcquireSharedWait(context.Context) (func(), error) {
	return func() {}, nil
}
func (g *blockingExclusiveCodexGate) AcquireExclusive(ctx context.Context) (ports.CodexOperationLease, error) {
	close(g.entered)
	select {
	case <-g.release:
		return noopCodexLease{}, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}
func (*blockingExclusiveCodexGate) ExclusivePendingOrHeld() bool { return false }

type fakeCodexLoginTerminal struct {
	mu              sync.Mutex
	opened          []shellterm.OpenCommandTerminalInput
	closed          []string
	result          shellterm.ShellTerminal
	closeErr        error
	writeCredential bool
	credential      []byte
	childExited     bool
}

func (f *fakeCodexLoginTerminal) OpenCommandTerminal(_ context.Context, in shellterm.OpenCommandTerminalInput) (shellterm.ShellTerminal, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.opened = append(f.opened, in)
	if f.writeCredential {
		credential := f.credential
		if credential == nil {
			credential = testOAuthCredential("", "opaque-login-credential")
		}
		if err := writePrivateFileAtomic(filepath.Join(in.Env["CODEX_HOME"], codexCredentialFilename), credential); err != nil {
			return shellterm.ShellTerminal{}, err
		}
	}
	return f.result, nil
}

func (f *fakeCodexLoginTerminal) CloseShellTerminal(_ context.Context, handle string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closeErr != nil {
		return f.closeErr
	}
	f.closed = append(f.closed, handle)
	return nil
}

func (f *fakeCodexLoginTerminal) IsShellTerminalChildAlive(_ context.Context, _ string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return !f.childExited, nil
}

func supportedCodexAccountCapabilities() domain.CodexAccountCapabilities {
	supported := domain.CodexCapabilityObservation{State: domain.CodexCapabilitySupported, ReasonCode: domain.CodexCapabilityReasonSupported, Reason: "supported"}
	return domain.CodexAccountCapabilities{
		AccountRead: supported, NativeLogin: supported, CapacityRead: supported,
		UsageRead: supported, ResetCreditConsume: supported, GlobalSwitch: supported,
	}
}

func newTestCodexAccountManager(t *testing.T, factory ports.CodexAccountClientFactory, state testCodexDeviceStateSeed) *codexAccountManager {
	t.Helper()
	root := t.TempDir()
	manager := newCodexAccountManager(context.Background(),
		filepath.Join(root, "accounts"), filepath.Join(root, "pending-accounts"),
		filepath.Join(root, "switch-staging"), filepath.Join(root, "device-home"),
		factory, nil)
	manager.snapshotRevision = 0
	if state != nil {
		if active, ok := state.testDeviceAccount(); ok && active.AccountID != "" {
			manager.deviceAccountID = active.AccountID
			manager.deviceCredentialPresent = true
			manager.snapshotRevision = active.Revision
			manager.reconciliation = domain.CodexDeviceReconciliation{
				Status: domain.CodexDeviceReconciliationVerified, ActiveAccountVerified: true, ReasonCode: "verified",
			}
		}
	}
	return manager
}

func TestCachedCodexAccountsPerformsNoFilesystemOrNativeWork(t *testing.T) {
	factory := &fakeCodexAccountFactory{open: func(ports.CodexAccountContext) (ports.CodexAccountClient, error) {
		t.Fatal("cached account read opened Codex")
		return nil, nil
	}}
	manager := newTestCodexAccountManager(t, factory, nil)
	result := manager.cached()
	if len(result.Accounts) != 0 || result.AccountRevision != 0 {
		t.Fatalf("cached accounts = %#v", result)
	}
	if factory.opens != 0 || factory.capabilityChecks != 0 {
		t.Fatalf("native work: opens=%d capability=%d", factory.opens, factory.capabilityChecks)
	}
}

func TestUnverifiedDeviceAssociationUsesSavedHomeDuringTemporaryReconciliationFailure(t *testing.T) {
	manager := newTestCodexAccountManager(t, nil, nil)
	manager.catalog.newID = func() string { return testAccountID }
	record := commitTestAccount(t, manager.catalog, manager.pendingRoot, "b60a377d-da68-4a61-86f2-f31f04c571f2", ports.CodexAccountObservation{
		Authentication: domain.AgentAuthenticationAuthorized,
		Method:         domain.CodexAuthMethodAPIKey,
	})
	manager.mu.Lock()
	setTestDeviceAccount(manager, testCodexDeviceAccount{AccountID: record.Snapshot.ID, Revision: 2})
	manager.reconciliation = domain.CodexDeviceReconciliation{
		Status:                domain.CodexDeviceReconciliationTemporarilyUnavailable,
		ActiveAccountVerified: false,
		ReasonCode:            "account_read_inconclusive",
		Retryable:             true,
	}
	manager.mu.Unlock()

	context := manager.accountContext(record)
	if context.Home != record.Home || !context.Managed {
		t.Fatalf("stale active account context = %#v, want isolated saved home", context)
	}
}

func TestCheckingReconciliationKeepsLastMatchedAccountVisibleWithoutUsingGlobalHome(t *testing.T) {
	manager := newTestCodexAccountManager(t, nil, nil)
	inactiveID := "11111111-1111-4111-8111-111111111111"
	ids := []string{inactiveID, testAccountID}
	nextID := 0
	manager.catalog.newID = func() string {
		id := ids[nextID]
		nextID++
		return id
	}
	inactiveEmail := "inactive@example.com"
	commitTestAccountWithCredential(t, manager.catalog, manager.pendingRoot, "1c5de3ab-82d0-4a68-a06b-8495cdeab909", []byte("inactive-credential"), ports.CodexAccountObservation{
		Authentication: domain.AgentAuthenticationAuthorized,
		Method:         domain.CodexAuthMethodChatGPT,
		Email:          &inactiveEmail,
	})
	activeEmail := "active@example.com"
	record := commitTestAccountWithCredential(t, manager.catalog, manager.pendingRoot, "b60a377d-da68-4a61-86f2-f31f04c571f2", []byte("active-credential"), ports.CodexAccountObservation{
		Authentication: domain.AgentAuthenticationAuthorized,
		Method:         domain.CodexAuthMethodChatGPT,
		Email:          &activeEmail,
	})
	manager.mu.Lock()
	setTestDeviceAccount(manager, testCodexDeviceAccount{AccountID: record.Snapshot.ID, Revision: 2})
	manager.deviceAccountID = record.Snapshot.ID
	manager.deferredAccountID = record.Snapshot.ID
	manager.reconciliation = domain.CodexDeviceReconciliation{
		Status:                domain.CodexDeviceReconciliationChecking,
		ActiveAccountVerified: false,
		ReasonCode:            "checking",
	}
	manager.mu.Unlock()

	view := manager.cached()
	if view.ActiveAccountID != "" || len(view.Accounts) != 2 || view.Accounts[0].Active || view.Accounts[1].Active {
		t.Fatalf("checking reconciliation exposed an unverified active account: %#v", view)
	}
	accountContext := manager.accountContext(record)
	if accountContext.Home != record.Home || !accountContext.Managed {
		t.Fatalf("checking reconciliation used the unverified global home: %#v", accountContext)
	}
}

func TestCachedCodexAccountsProjectsOnlySafeActiveLoginMetadata(t *testing.T) {
	manager := newTestCodexAccountManager(t, nil, nil)
	manager.newID = func() string { return "b60a377d-da68-4a61-86f2-f31f04c571f2" }
	manager.executable = func() (string, error) { return "/Applications/Tallpine.app/Contents/MacOS/tallpine-private", nil }
	createdAt := time.Date(2026, time.September, 2, 10, 30, 0, 0, time.UTC)
	terminal := &fakeCodexLoginTerminal{result: shellterm.ShellTerminal{
		HandleID: "shellterm-login-safe", WorkingDir: "/private/login-home", Title: "Add Codex account", CreatedAt: createdAt,
	}}
	manager.terminal = terminal
	started, err := manager.openLoginTerminal(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}

	payload, err := json.Marshal(manager.cached())
	if err != nil {
		t.Fatal(err)
	}
	text := string(payload)
	for _, want := range []string{`"activeLogin"`, `"operationId":"` + started.Operation.OperationID + `"`, `"handleId":"shellterm-login-safe"`, `"title":"Add Codex account"`, `"createdAt":"2026-09-02T10:30:00Z"`} {
		if !strings.Contains(text, want) {
			t.Fatalf("cached account login missing %s: %s", want, payload)
		}
	}
	for _, forbidden := range []string{"pending-accounts", "/private/login-home", "tallpine-private", "CODEX_HOME", "workingDir", "argv", "env"} {
		if strings.Contains(text, forbidden) {
			t.Fatalf("cached account login leaked %q: %s", forbidden, payload)
		}
	}

	if _, err := manager.cancelLogin(context.Background(), started.Operation.OperationID); err != nil {
		t.Fatal(err)
	}
	payload, err = json.Marshal(manager.cached())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(payload), `"activeLogin"`) {
		t.Fatalf("terminal login remained active: %s", payload)
	}
}

type apiKeySwitchFixture struct {
	manager *codexAccountManager
	service *Service
	state   *testCodexDeviceSeed
	source  codexAccountRecord
	target  codexAccountRecord
}

func newAPIKeySwitchFixture(t *testing.T) apiKeySwitchFixture {
	t.Helper()
	root := t.TempDir()
	globalHome := filepath.Join(root, "global-codex")
	if err := ensurePrivateDirectory(globalHome); err != nil {
		t.Fatal(err)
	}
	state := &testCodexDeviceSeed{active: testCodexDeviceAccount{AccountID: testAccountID, Revision: 1}, found: true}
	manager := newCodexAccountManager(context.Background(), filepath.Join(root, "accounts"), filepath.Join(root, "pending"), filepath.Join(root, "staging"), globalHome, nil, nil)
	ids := []string{testAccountID, "bb1e9a5d-37ad-43f8-83bd-13de8168f8af"}
	manager.catalog.newID = func() string { id := ids[0]; ids = ids[1:]; return id }
	observation := ports.CodexAccountObservation{Authentication: domain.AgentAuthenticationAuthorized, Method: domain.CodexAuthMethodAPIKey}
	source := commitTestAccount(t, manager.catalog, manager.pendingRoot, "b60a377d-da68-4a61-86f2-f31f04c571f2", observation)
	target := commitTestAccount(t, manager.catalog, manager.pendingRoot, "1c5de3ab-82d0-4a68-a06b-8495cdeab909", observation)
	if err := writePrivateFileAtomic(filepath.Join(source.Home, codexCredentialFilename), testAPIKeyCredential("source-api-key")); err != nil {
		t.Fatal(err)
	}
	if err := writePrivateFileAtomic(filepath.Join(target.Home, codexCredentialFilename), testAPIKeyCredential("target-api-key")); err != nil {
		t.Fatal(err)
	}
	if err := writeGlobalCredentialAtomic(manager.globalCredentialPath(), testAPIKeyCredential("source-api-key")); err != nil {
		t.Fatal(err)
	}
	setTestDeviceAccount(manager, state.active)
	manager.accountStoreReady = true
	manager.mu.Lock()
	manager.markDeviceReconciledLocked(true, time.Now().UTC())
	manager.mu.Unlock()
	return apiKeySwitchFixture{manager: manager, service: &Service{codexAccounts: manager, installation: installedCodexForTest, invalidateAuthentication: func() {}}, state: state, source: source, target: target}
}

func TestConsumeResetCreditVerifiesAvailabilityAndRefreshesCapacity(t *testing.T) {
	now := time.Now().UTC()
	available := &domain.CodexResetCreditsSummary{AvailableCount: 1}
	client := &fakeCodexAccountClient{
		read: ports.CodexAccountObservation{Authentication: domain.AgentAuthenticationAuthorized, Method: domain.CodexAuthMethodChatGPT},
		capacity: ports.CodexCapacityObservation{
			ObservedAt:   now,
			Overall:      &domain.CodexCapacityBucket{LimitID: "codex", Reached: domain.CodexCapacityReached, Primary: &domain.CodexCapacityWindow{UsedPercent: 100}},
			ResetCredits: available,
		},
	}
	client.resetFn = func(string) (domain.CodexResetCreditOutcome, error) {
		client.capacity = ports.CodexCapacityObservation{
			ObservedAt:   now.Add(time.Second),
			Overall:      &domain.CodexCapacityBucket{LimitID: "codex", Reached: domain.CodexCapacityNotReached, Primary: &domain.CodexCapacityWindow{UsedPercent: 0}},
			ResetCredits: &domain.CodexResetCreditsSummary{AvailableCount: 0},
		}
		return domain.CodexResetCreditReset, nil
	}
	factory := &fakeCodexAccountFactory{capabilities: supportedCodexAccountCapabilities(), open: func(ports.CodexAccountContext) (ports.CodexAccountClient, error) { return client, nil }}
	manager := newTestCodexAccountManager(t, factory, nil)
	manager.catalog.newID = func() string { return testAccountID }
	record := commitTestAccount(t, manager.catalog, manager.pendingRoot, "b60a377d-da68-4a61-86f2-f31f04c571f2", ports.CodexAccountObservation{Authentication: domain.AgentAuthenticationAuthorized, Method: domain.CodexAuthMethodChatGPT})
	if err := manager.consumeResetCredit(context.Background(), record.Snapshot.ID, "reset-request-1"); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(client.resetKeys, []string{"reset-request-1"}) {
		t.Fatalf("reset keys = %#v", client.resetKeys)
	}
	snapshot := manager.capacity.snapshot(record.Snapshot.ID)
	if snapshot.State != domain.CodexCapacityAvailable || snapshot.RemainingPercent == nil || *snapshot.RemainingPercent != 100 || snapshot.ResetCredits == nil || snapshot.ResetCredits.AvailableCount != 0 {
		t.Fatalf("capacity after reset = %#v", snapshot)
	}
}

func TestAuthenticationRequestCancellationDoesNotCancelSharedRead(t *testing.T) {
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	client := &fakeCodexAccountClient{read: ports.CodexAccountObservation{Authentication: domain.AgentAuthenticationAuthorized}, readStarted: started, readRelease: release}
	factory := &fakeCodexAccountFactory{open: func(ports.CodexAccountContext) (ports.CodexAccountClient, error) { return client, nil }}
	manager := newTestCodexAccountManager(t, factory, nil)
	manager.catalog.newID = func() string { return testAccountID }
	record := commitTestAccount(t, manager.catalog, manager.pendingRoot, "b60a377d-da68-4a61-86f2-f31f04c571f2", ports.CodexAccountObservation{Authentication: domain.AgentAuthenticationAuthorized, Method: domain.CodexAuthMethodChatGPT})
	waitCtx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := manager.ensureAuthentication(waitCtx, record, domain.AgentReadinessPurposeDisplay)
		done <- err
	}()
	<-started
	manager.mu.Lock()
	shared := manager.auth[record.Snapshot.ID].call
	manager.mu.Unlock()
	if shared == nil {
		cancel()
		close(release)
		t.Fatal("shared authentication read was not in flight")
		return
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("wait error = %v", err)
	}
	close(release)
	// Wait on the shared call itself, not on the snapshot. The snapshot flips to
	// authorized before the verified descriptor is persisted under the account
	// home, so polling the snapshot lets TempDir cleanup race that write.
	select {
	case <-shared.done:
	case <-time.After(5 * time.Second):
		t.Fatal("shared authentication read did not finish")
	}
	latest, _ := manager.catalog.record(record.Snapshot.ID)
	if latest.Snapshot.Authentication.State != domain.AgentAuthenticationAuthorized {
		t.Fatalf("shared authentication state = %v", latest.Snapshot.Authentication.State)
	}
}

// A login in the Harness settings terminal runs plain `codex login`, replacing
// ~/.codex/auth.json outside Tallpine's account login flow. The follow-up recheck
// (agent Probe) must reconcile that credential so an earlier "sign in again"
// result does not keep reporting Codex as signed out until the app restarts.
func TestRecheckAfterExternalLoginClearsStaleReauthentication(t *testing.T) {
	for _, test := range []struct {
		name       string
		loginAgain bool
		want       domain.AgentAuthenticationState
	}{
		{name: "credential replaced by a new login", loginAgain: true, want: domain.AgentAuthenticationAuthorized},
		{name: "credential unchanged", loginAgain: false, want: domain.AgentAuthenticationUnauthorized},
	} {
		t.Run(test.name, func(t *testing.T) {
			root := t.TempDir()
			globalHome := filepath.Join(root, "global-codex")
			if err := ensurePrivateDirectory(globalHome); err != nil {
				t.Fatal(err)
			}
			oldCredential := testOAuthCredential("provider-account-a", "rejected-access")
			if err := writePrivateFileAtomic(filepath.Join(globalHome, codexCredentialFilename), oldCredential); err != nil {
				t.Fatal(err)
			}
			email := "known@example.com"
			manager := newCodexAccountManager(context.Background(), filepath.Join(root, "accounts"), filepath.Join(root, "pending"), filepath.Join(root, "staging"), globalHome, nil, nil)
			manager.catalog.newID = func() string { return testAccountID }
			record := commitTestAccountWithCredential(t, manager.catalog, manager.pendingRoot, "b60a377d-da68-4a61-86f2-f31f04c571f2", oldCredential, ports.CodexAccountObservation{
				Authentication: domain.AgentAuthenticationAuthorized, Method: domain.CodexAuthMethodChatGPT, Email: &email,
			})
			setTestDeviceAccount(manager, testCodexDeviceAccount{AccountID: testAccountID, Revision: 1})
			manager.accountStoreReady = true
			manager.factory = &fakeCodexAccountFactory{capabilities: supportedCodexAccountCapabilities(), open: func(ports.CodexAccountContext) (ports.CodexAccountClient, error) {
				return &fakeCodexAccountClient{
					read: ports.CodexAccountObservation{Authentication: domain.AgentAuthenticationAuthorized, Method: domain.CodexAuthMethodChatGPT, Email: &email},
					// The provider accepts the new login's tokens.
					capacityFn: func(context.Context) (ports.CodexCapacityObservation, error) {
						return ports.CodexCapacityObservation{}, nil
					},
				}, nil
			}}
			service := &Service{codexAccounts: manager, installation: installedCodexForTest, invalidateAuthentication: func() {}}
			if err := manager.reconcileGlobal(context.Background()); err != nil {
				t.Fatal(err)
			}
			// Codex rejected the stored credential earlier.
			manager.requireReauthentication(record.Snapshot.ID)

			if test.loginAgain {
				if err := writePrivateFileAtomic(filepath.Join(globalHome, codexCredentialFilename), testOAuthCredential("provider-account-a", "new-access")); err != nil {
					t.Fatal(err)
				}
			}
			service.ReconcileCodexDeviceCredentialForRecheck(context.Background())
			if _, reauthenticationRequired := manager.authenticationVerification(record.Snapshot.ID); reauthenticationRequired == test.loginAgain {
				t.Fatalf("reauthenticationRequired = %t after recheck (new login = %t)", reauthenticationRequired, test.loginAgain)
			}
			service.InvalidateActiveAccount()
			authentication, ok := service.structuredCodexAuthentication(context.Background(), string(domain.HarnessCodex), domain.AgentReadinessPurposeDisplay)
			if !ok || authentication.State != test.want {
				t.Fatalf("authentication after recheck = %#v (structured=%t), want %s", authentication, ok, test.want)
			}
		})
	}
}

// Signing out removes ~/.codex/auth.json, and the device reconciliation records
// that no credential is present. A later Harness terminal login writes a new
// auth.json; the follow-up recheck must see it instead of repeating "Sign in to
// Codex" from the stale reconciliation.
func TestRecheckAfterExternalLoginFindsTheNewDeviceCredential(t *testing.T) {
	root := t.TempDir()
	globalHome := filepath.Join(root, "global-codex")
	if err := ensurePrivateDirectory(globalHome); err != nil {
		t.Fatal(err)
	}
	credential := testOAuthCredential("provider-account-a", "access")
	email := "known@example.com"
	manager := newCodexAccountManager(context.Background(), filepath.Join(root, "accounts"), filepath.Join(root, "pending"), filepath.Join(root, "staging"), globalHome, nil, nil)
	manager.catalog.newID = func() string { return testAccountID }
	commitTestAccountWithCredential(t, manager.catalog, manager.pendingRoot, "b60a377d-da68-4a61-86f2-f31f04c571f2", credential, ports.CodexAccountObservation{
		Authentication: domain.AgentAuthenticationAuthorized, Method: domain.CodexAuthMethodChatGPT, Email: &email,
	})
	manager.accountStoreReady = true
	manager.factory = &fakeCodexAccountFactory{capabilities: supportedCodexAccountCapabilities(), open: func(ports.CodexAccountContext) (ports.CodexAccountClient, error) {
		return &fakeCodexAccountClient{read: ports.CodexAccountObservation{Authentication: domain.AgentAuthenticationAuthorized, Method: domain.CodexAuthMethodChatGPT, Email: &email}}, nil
	}}
	service := &Service{codexAccounts: manager, installation: installedCodexForTest, invalidateAuthentication: func() {}}
	// Signed out: no device credential.
	if err := manager.reconcileGlobal(context.Background()); err != nil {
		t.Fatal(err)
	}
	if authentication, ok := service.structuredCodexAuthentication(context.Background(), string(domain.HarnessCodex), domain.AgentReadinessPurposeDisplay); !ok || authentication.State != domain.AgentAuthenticationUnauthorized {
		t.Fatalf("signed-out authentication = %#v (structured=%t)", authentication, ok)
	}

	// The Harness terminal login writes the credential, then the UI rechecks.
	if err := writePrivateFileAtomic(filepath.Join(globalHome, codexCredentialFilename), credential); err != nil {
		t.Fatal(err)
	}
	service.ReconcileCodexDeviceCredentialForRecheck(context.Background())
	service.InvalidateActiveAccount()
	authentication, ok := service.structuredCodexAuthentication(context.Background(), string(domain.HarnessCodex), domain.AgentReadinessPurposeDisplay)
	if !ok || authentication.State != domain.AgentAuthenticationAuthorized {
		t.Fatalf("authentication after login recheck = %#v (structured=%t)", authentication, ok)
	}
}

// installedCodexForTest reports Codex as installed, which the agent readiness
// coordinator does in production.
func installedCodexForTest(context.Context) (domain.AgentInstallationObservation, error) {
	return domain.AgentInstallationObservation{State: domain.AgentInstallationInstalled, Freshness: domain.AgentReadinessFresh}, nil
}
