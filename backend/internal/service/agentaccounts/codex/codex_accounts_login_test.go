package codex

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
	"tallpine.eu/tallpine/backend/internal/service/shellterm"
)

func TestNativeLoginTerminalUsesOnePrivatePendingHomeAndNoName(t *testing.T) {
	manager := newTestCodexAccountManager(t, nil, nil)
	manager.newID = func() string { return "b60a377d-da68-4a61-86f2-f31f04c571f2" }
	manager.executable = func() (string, error) { return "/Applications/Tallpine.app/Contents/MacOS/tallpine", nil }
	terminal := &fakeCodexLoginTerminal{result: shellterm.ShellTerminal{HandleID: "shellterm-login-1", Title: "Add Codex account"}}
	manager.terminal = terminal
	started, err := manager.openLoginTerminal(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	if started.Operation.Status != domain.CodexAccountLoginPending || started.Operation.OperationID == "" {
		t.Fatalf("login start = %#v", started)
	}
	if len(terminal.opened) != 1 {
		t.Fatalf("terminal opens = %d", len(terminal.opened))
	}
	opened := terminal.opened[0]
	if !slices.Equal(opened.Argv, []string{"/Applications/Tallpine.app/Contents/MacOS/tallpine", "codex-login"}) {
		t.Fatalf("argv = %#v", opened.Argv)
	}
	home := opened.Env["CODEX_HOME"]
	if home == "" || home != opened.WorkingDir || !pathWithin(manager.pendingRoot, home) {
		t.Fatalf("pending login home = %q, workdir = %q", home, opened.WorkingDir)
	}
}

func TestNativeLoginCreatesAndActivatesFirstAccountWithoutProviderCheck(t *testing.T) {
	email := "person@example.com"
	client := &fakeCodexAccountClient{read: ports.CodexAccountObservation{Authentication: domain.AgentAuthenticationAuthorized, Method: domain.CodexAuthMethodChatGPT, Email: &email}}
	factory := &fakeCodexAccountFactory{capabilities: supportedCodexAccountCapabilities(), open: func(ports.CodexAccountContext) (ports.CodexAccountClient, error) { return client, nil }}
	manager := newTestCodexAccountManager(t, factory, nil)
	ids := []string{"b60a377d-da68-4a61-86f2-f31f04c571f2", testAccountID}
	index := 0
	manager.newID = func() string { id := ids[index]; index++; return id }
	manager.catalog.newID = func() string { return testAccountID }
	manager.executable = func() (string, error) { return "/tallpine", nil }
	terminal := &fakeCodexLoginTerminal{writeCredential: true, credential: testOAuthCredential("provider-account", "opaque-login-credential"), result: shellterm.ShellTerminal{HandleID: "shellterm-login-1", Title: "Add Codex account"}}
	manager.terminal = terminal
	started, err := manager.openLoginTerminal(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	completed, err := manager.verifyLogin(context.Background(), started.Operation.OperationID)
	if err != nil {
		t.Fatal(err)
	}
	if completed.Status != domain.CodexAccountLoginCompleted || completed.Account == nil || !completed.Account.Active || completed.Account.Authentication.State != domain.AgentAuthenticationAuthorized {
		t.Fatalf("completed login = %#v", completed)
	}
	if active := manager.activeAccountID(); active != testAccountID {
		t.Fatalf("active account = %q", active)
	}
	if len(terminal.closed) != 1 || terminal.closed[0] != "shellterm-login-1" {
		t.Fatalf("closed terminals = %#v", terminal.closed)
	}
	credential := filepath.Join(manager.catalog.root, testAccountID, codexCredentialHomeDirectory, codexCredentialFilename)
	data, err := os.ReadFile(credential)
	if err != nil || !bytes.Equal(data, testOAuthCredential("provider-account", "opaque-login-credential")) {
		t.Fatalf("opaque credential = %q, err=%v", data, err)
	}
	if factory.opens != 0 {
		t.Fatalf("login transaction opened %d Codex clients", factory.opens)
	}
}

func TestNativeLoginVerificationDoesNotReplaceExistingDeviceAccount(t *testing.T) {
	email := "saved@example.com"
	client := &fakeCodexAccountClient{read: ports.CodexAccountObservation{Authentication: domain.AgentAuthenticationAuthorized, Method: domain.CodexAuthMethodChatGPT, Email: &email}}
	factory := &fakeCodexAccountFactory{capabilities: supportedCodexAccountCapabilities(), open: func(ports.CodexAccountContext) (ports.CodexAccountClient, error) { return client, nil }}
	manager := newTestCodexAccountManager(t, factory, nil)
	if err := ensurePrivateDirectory(manager.globalHome); err != nil {
		t.Fatal(err)
	}
	original := []byte("existing-device-credential")
	if err := writeGlobalCredentialAtomic(manager.globalCredentialPath(), original); err != nil {
		t.Fatal(err)
	}
	ids := []string{"b60a377d-da68-4a61-86f2-f31f04c571f2", testAccountID}
	index := 0
	manager.newID = func() string { id := ids[index]; index++; return id }
	manager.catalog.newID = func() string { return testAccountID }
	manager.executable = func() (string, error) { return "/tallpine", nil }
	manager.terminal = &fakeCodexLoginTerminal{writeCredential: true, result: shellterm.ShellTerminal{HandleID: "shellterm-login-1", Title: "Add Codex account"}}

	started, err := manager.openLoginTerminal(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	completed, err := manager.verifyLogin(context.Background(), started.Operation.OperationID)
	if err != nil {
		t.Fatal(err)
	}
	if completed.Status != domain.CodexAccountLoginCompleted || completed.Account == nil || completed.Account.Active {
		t.Fatalf("completed login = %#v", completed)
	}
	current, err := readOpaqueCredential(manager.globalCredentialPath())
	if err != nil || !bytes.Equal(current, original) {
		t.Fatalf("existing device credential changed: %q, %v", current, err)
	}
	if manager.activeAccountID() != "" {
		t.Fatalf("saved account became active: %q", manager.activeAccountID())
	}
}

func TestNativeLoginVerificationSavesAccountWhileDeviceReconciliationRetries(t *testing.T) {
	email := "person@example.com"
	client := &fakeCodexAccountClient{read: ports.CodexAccountObservation{
		Authentication: domain.AgentAuthenticationAuthorized, Method: domain.CodexAuthMethodChatGPT, Email: &email,
	}}
	factory := &fakeCodexAccountFactory{
		capabilities: supportedCodexAccountCapabilities(),
		open:         func(ports.CodexAccountContext) (ports.CodexAccountClient, error) { return client, nil },
	}
	manager := newTestCodexAccountManager(t, factory, nil)
	manager.mu.Lock()
	manager.reconciliation = domain.CodexDeviceReconciliation{
		Status:     domain.CodexDeviceReconciliationTemporarilyUnavailable,
		ReasonCode: "account_read_inconclusive", Retryable: true,
	}
	manager.mu.Unlock()
	ids := []string{"b60a377d-da68-4a61-86f2-f31f04c571f2", testAccountID}
	index := 0
	manager.newID = func() string { id := ids[index]; index++; return id }
	manager.catalog.newID = func() string { return testAccountID }
	manager.executable = func() (string, error) { return "/tallpine", nil }
	manager.terminal = &fakeCodexLoginTerminal{
		writeCredential: true,
		result:          shellterm.ShellTerminal{HandleID: "shellterm-login-1", Title: "Add Codex account"},
	}

	started, err := manager.openLoginTerminal(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	completed, err := manager.verifyLogin(context.Background(), started.Operation.OperationID)
	if err != nil {
		t.Fatal(err)
	}
	if completed.Status != domain.CodexAccountLoginCompleted || completed.Account == nil || !completed.Account.Active || completed.AccountID != testAccountID {
		t.Fatalf("completed login = %#v", completed)
	}
	if active := manager.activeAccountID(); active != testAccountID {
		t.Fatalf("first saved account was not activated: active=%q", active)
	}
	if _, err := readOpaqueCredential(filepath.Join(manager.catalog.root, testAccountID, codexCredentialHomeDirectory, codexCredentialFilename)); err != nil {
		t.Fatalf("saved account credential: %v", err)
	}
	if credential, err := readOpaqueCredential(manager.globalCredentialPath()); err != nil || !bytes.Equal(credential, testOAuthCredential("", "opaque-login-credential")) {
		t.Fatalf("first saved account was not installed on the device: %q, %v", credential, err)
	}
}

func TestNativeReauthenticationReplacesTheExistingAccountSlot(t *testing.T) {
	email := "person@example.com"
	observation := ports.CodexAccountObservation{Authentication: domain.AgentAuthenticationAuthorized, Method: domain.CodexAuthMethodChatGPT, Email: &email}
	client := &fakeCodexAccountClient{
		read: observation,
		capacity: ports.CodexCapacityObservation{Overall: &domain.CodexCapacityBucket{
			LimitID: "codex", Reached: domain.CodexCapacityNotReached,
			Primary: &domain.CodexCapacityWindow{UsedPercent: 58},
		}},
	}
	factory := &fakeCodexAccountFactory{capabilities: supportedCodexAccountCapabilities(), open: func(ports.CodexAccountContext) (ports.CodexAccountClient, error) { return client, nil }}
	manager := newTestCodexAccountManager(t, factory, nil)
	manager.catalog.newID = func() string { return testAccountID }
	record := commitTestAccountWithCredential(t, manager.catalog, manager.pendingRoot, "b60a377d-da68-4a61-86f2-f31f04c571f2", testOAuthCredential("provider-account", "old-access"), observation)
	manager.requireReauthentication(record.Snapshot.ID)
	if before := manager.cached().Accounts[0].Capacity; before.ReasonCode != domain.CodexCapacityReasonSkippedSignedOut {
		t.Fatalf("capacity before reauthentication = %#v", before)
	}
	manager.newID = func() string { return "1c5de3ab-82d0-4a68-a06b-8495cdeab909" }
	manager.executable = func() (string, error) { return "/tallpine", nil }
	manager.terminal = &fakeCodexLoginTerminal{
		writeCredential: true,
		credential:      testOAuthCredential("provider-account", "new-access"),
		result:          shellterm.ShellTerminal{HandleID: "shellterm-login-reauth", Title: "Sign in to Codex account"},
	}

	started, err := manager.openLoginTerminal(context.Background(), record.Snapshot.ID)
	if err != nil {
		t.Fatal(err)
	}
	if started.Operation.AccountID != record.Snapshot.ID {
		t.Fatalf("reauthentication target = %q", started.Operation.AccountID)
	}
	completed, err := manager.verifyLogin(context.Background(), started.Operation.OperationID)
	if err != nil {
		t.Fatal(err)
	}
	if completed.Status != domain.CodexAccountLoginCompleted || completed.Account == nil || completed.Account.ID != record.Snapshot.ID {
		t.Fatalf("completed reauthentication = %#v", completed)
	}
	if completed.Account.Authentication.State != domain.AgentAuthenticationAuthorized || completed.Account.Capacity.State != domain.CodexCapacityUnknown {
		t.Fatalf("completed reauthentication state = %#v", completed.Account)
	}
	if completed.Account.Capacity.ReasonCode == domain.CodexCapacityReasonSkippedSignedOut {
		t.Fatalf("completed reauthentication retained signed-out capacity: %#v", completed.Account.Capacity)
	}
	cached := manager.cached().Accounts[0]
	if cached.Authentication.State != domain.AgentAuthenticationAuthorized || cached.Capacity.State != domain.CodexCapacityUnknown {
		t.Fatalf("cached reauthentication state = %#v", cached)
	}
	if snapshots := manager.catalog.snapshots(); len(snapshots) != 1 || snapshots[0].ID != record.Snapshot.ID {
		t.Fatalf("reauthentication changed account identity: %#v", snapshots)
	}
	credential, err := readOpaqueCredential(filepath.Join(record.Home, codexCredentialFilename))
	if err != nil || !bytes.Equal(credential, testOAuthCredential("provider-account", "new-access")) {
		t.Fatalf("replacement credential = %q, err=%v", credential, err)
	}
}

func TestActiveReauthenticationRevalidatesAndReplacesTheDeviceCredential(t *testing.T) {
	email := "person@example.com"
	observation := ports.CodexAccountObservation{
		Authentication: domain.AgentAuthenticationAuthorized, Method: domain.CodexAuthMethodChatGPT, Email: &email,
	}
	factory := &fakeCodexAccountFactory{
		capabilities: supportedCodexAccountCapabilities(),
		open: func(ports.CodexAccountContext) (ports.CodexAccountClient, error) {
			return &fakeCodexAccountClient{read: observation}, nil
		},
	}
	state := &testCodexDeviceSeed{
		active: testCodexDeviceAccount{AccountID: testAccountID, Revision: 1}, found: true,
	}
	manager := newTestCodexAccountManager(t, factory, state)
	manager.catalog.newID = func() string { return testAccountID }
	record := commitTestAccountWithCredential(t, manager.catalog, manager.pendingRoot, "b60a377d-da68-4a61-86f2-f31f04c571f2", testOAuthCredential("provider-account", "old-access"), observation)
	oldCredential, err := readOpaqueCredential(filepath.Join(record.Home, codexCredentialFilename))
	if err != nil {
		t.Fatal(err)
	}
	if err := writeGlobalCredentialAtomic(manager.globalCredentialPath(), oldCredential); err != nil {
		t.Fatal(err)
	}
	manager.mu.Lock()
	setTestDeviceAccount(manager, state.active)
	manager.markDeviceReconciledLocked(true, time.Now().UTC())
	manager.mu.Unlock()
	manager.newID = func() string { return "1c5de3ab-82d0-4a68-a06b-8495cdeab909" }
	manager.executable = func() (string, error) { return "/tallpine", nil }
	manager.terminal = &fakeCodexLoginTerminal{
		writeCredential: true,
		credential:      testOAuthCredential("provider-account", "new-access"),
		result:          shellterm.ShellTerminal{HandleID: "shellterm-login-reauth", Title: "Sign in to Codex account"},
	}

	started, err := manager.openLoginTerminal(context.Background(), record.Snapshot.ID)
	if err != nil {
		t.Fatal(err)
	}
	completed, err := manager.verifyLogin(context.Background(), started.Operation.OperationID)
	if err != nil {
		t.Fatal(err)
	}
	if completed.Status != domain.CodexAccountLoginCompleted || completed.Account == nil || !completed.Account.Active {
		t.Fatalf("completed reauthentication = %#v", completed)
	}
	globalCredential, err := readOpaqueCredential(manager.globalCredentialPath())
	if err != nil || !bytes.Equal(globalCredential, testOAuthCredential("provider-account", "new-access")) {
		t.Fatalf("device credential = %q, err=%v", globalCredential, err)
	}
	if manager.activeAccountID() != testAccountID {
		t.Fatalf("active account = %q", manager.activeAccountID())
	}
}

func TestOpenReauthenticationReconcilesBeforeCapturingActiveOwnership(t *testing.T) {
	observation := ports.CodexAccountObservation{Authentication: domain.AgentAuthenticationAuthorized, Method: domain.CodexAuthMethodChatGPT}
	factory := &fakeCodexAccountFactory{capabilities: supportedCodexAccountCapabilities()}
	manager := newTestCodexAccountManager(t, factory, nil)
	manager.catalog.newID = func() string { return testAccountID }
	credential := testOAuthCredential("provider-account", "old-access")
	record := commitTestAccountWithCredential(t, manager.catalog, manager.pendingRoot, "b60a377d-da68-4a61-86f2-f31f04c571f2", credential, observation)
	if err := writeGlobalCredentialAtomic(manager.globalCredentialPath(), credential); err != nil {
		t.Fatal(err)
	}
	manager.mu.Lock()
	manager.deviceAccountID = ""
	manager.reconciliation = domain.CodexDeviceReconciliation{Status: domain.CodexDeviceReconciliationNotChecked, ActiveAccountVerified: false}
	manager.mu.Unlock()
	manager.executable = func() (string, error) { return "/tallpine", nil }
	manager.terminal = &fakeCodexLoginTerminal{result: shellterm.ShellTerminal{HandleID: "shellterm-login-reauth", Title: "Sign in to Codex account"}}
	service := &Service{codexAccounts: manager, installation: installedCodexForTest, invalidateAuthentication: func() {}}

	started, err := service.OpenCodexAccountReauthenticationTerminal(context.Background(), record.Snapshot.ID)
	if err != nil {
		t.Fatal(err)
	}
	manager.mu.Lock()
	targetWasActive := manager.login != nil && manager.login.targetWasActive
	manager.mu.Unlock()
	if !targetWasActive {
		t.Fatalf("operation did not capture reconciled device ownership: %#v", started.Operation)
	}
}

func TestActiveReauthenticationPreservesCredentialsWhenDeviceChangesAfterTerminalOpens(t *testing.T) {
	observation := ports.CodexAccountObservation{
		Authentication: domain.AgentAuthenticationAuthorized,
		Method:         domain.CodexAuthMethodChatGPT,
	}
	manager := newTestCodexAccountManager(t, nil, nil)
	manager.catalog.newID = func() string { return testAccountID }
	oldCredential := testOAuthCredential("provider-account", "old-access")
	record := commitTestAccountWithCredential(t, manager.catalog, manager.pendingRoot, "b60a377d-da68-4a61-86f2-f31f04c571f2", oldCredential, observation)
	if err := writeGlobalCredentialAtomic(manager.globalCredentialPath(), oldCredential); err != nil {
		t.Fatal(err)
	}
	manager.mu.Lock()
	setTestDeviceAccount(manager, testCodexDeviceAccount{AccountID: record.Snapshot.ID, Revision: 1})
	manager.markDeviceReconciledLocked(true, time.Now().UTC())
	manager.mu.Unlock()
	manager.newID = func() string { return "1c5de3ab-82d0-4a68-a06b-8495cdeab909" }
	manager.executable = func() (string, error) { return "/tallpine", nil }
	newCredential := testOAuthCredential("provider-account", "new-access")
	manager.terminal = &fakeCodexLoginTerminal{
		writeCredential: true,
		credential:      newCredential,
		result:          shellterm.ShellTerminal{HandleID: "shellterm-login-reauth", Title: "Sign in to Codex account"},
	}

	started, err := manager.openLoginTerminal(context.Background(), record.Snapshot.ID)
	if err != nil {
		t.Fatal(err)
	}
	externalCredential := testOAuthCredential("external-account", "external-access")
	if err := writeGlobalCredentialAtomic(manager.globalCredentialPath(), externalCredential); err != nil {
		t.Fatal(err)
	}

	result, err := manager.verifyLogin(context.Background(), started.Operation.OperationID)
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != domain.CodexAccountLoginRetryable {
		t.Fatalf("reauthentication result = %#v", result)
	}
	globalCredential, err := readOpaqueCredential(manager.globalCredentialPath())
	if err != nil || !bytes.Equal(globalCredential, externalCredential) {
		t.Fatalf("external device credential changed: credential=%q err=%v", globalCredential, err)
	}
	savedCredential, err := readOpaqueCredential(filepath.Join(record.Home, codexCredentialFilename))
	if err != nil || !bytes.Equal(savedCredential, oldCredential) {
		t.Fatalf("saved credential changed: credential=%q err=%v", savedCredential, err)
	}
	pendingCredential, err := readOpaqueCredential(filepath.Join(manager.login.home, codexCredentialFilename))
	if err != nil || !bytes.Equal(pendingCredential, newCredential) {
		t.Fatalf("pending credential was not preserved: credential=%q err=%v", pendingCredential, err)
	}
}

func TestActiveReauthenticationCommitsWhenProviderIsUnavailable(t *testing.T) {
	email := "person@example.com"
	observation := ports.CodexAccountObservation{
		Authentication: domain.AgentAuthenticationAuthorized, Method: domain.CodexAuthMethodChatGPT, Email: &email,
	}
	factory := &fakeCodexAccountFactory{
		capabilities: supportedCodexAccountCapabilities(),
		open: func(account ports.CodexAccountContext) (ports.CodexAccountClient, error) {
			if !account.Managed {
				return nil, errors.New("temporary device verification failure")
			}
			return &fakeCodexAccountClient{read: observation}, nil
		},
	}
	state := &testCodexDeviceSeed{
		active: testCodexDeviceAccount{AccountID: testAccountID, Revision: 1}, found: true,
	}
	manager := newTestCodexAccountManager(t, factory, state)
	manager.catalog.newID = func() string { return testAccountID }
	record := commitTestAccountWithCredential(t, manager.catalog, manager.pendingRoot, "b60a377d-da68-4a61-86f2-f31f04c571f2", testOAuthCredential("provider-account", "old-access"), observation)
	oldCredential, err := readOpaqueCredential(filepath.Join(record.Home, codexCredentialFilename))
	if err != nil {
		t.Fatal(err)
	}
	if err := writeGlobalCredentialAtomic(manager.globalCredentialPath(), oldCredential); err != nil {
		t.Fatal(err)
	}
	manager.mu.Lock()
	setTestDeviceAccount(manager, state.active)
	manager.markDeviceReconciledLocked(true, time.Now().UTC())
	manager.mu.Unlock()
	manager.newID = func() string { return "1c5de3ab-82d0-4a68-a06b-8495cdeab909" }
	manager.executable = func() (string, error) { return "/tallpine", nil }
	manager.terminal = &fakeCodexLoginTerminal{
		writeCredential: true,
		credential:      testOAuthCredential("provider-account", "new-access"),
		result:          shellterm.ShellTerminal{HandleID: "shellterm-login-reauth", Title: "Sign in to Codex account"},
	}

	started, err := manager.openLoginTerminal(context.Background(), record.Snapshot.ID)
	if err != nil {
		t.Fatal(err)
	}
	completed, err := manager.verifyLogin(context.Background(), started.Operation.OperationID)
	if err != nil {
		t.Fatal(err)
	}
	if completed.Status != domain.CodexAccountLoginCompleted || completed.Account == nil || !completed.Account.Active {
		t.Fatalf("completed reauthentication = %#v", completed)
	}
	if factory.opens != 0 {
		t.Fatalf("reauthentication opened %d Codex clients", factory.opens)
	}
}

func TestRequiredReauthenticationStaysSignedOutUntilLogin(t *testing.T) {
	factory := &fakeCodexAccountFactory{open: func(ports.CodexAccountContext) (ports.CodexAccountClient, error) {
		t.Fatal("account requiring sign-in was read again")
		return nil, nil
	}}
	manager := newTestCodexAccountManager(t, factory, nil)
	manager.catalog.newID = func() string { return testAccountID }
	record := commitTestAccount(t, manager.catalog, manager.pendingRoot, "b60a377d-da68-4a61-86f2-f31f04c571f2", ports.CodexAccountObservation{Authentication: domain.AgentAuthenticationAuthorized, Method: domain.CodexAuthMethodChatGPT})
	manager.requireReauthentication(record.Snapshot.ID)

	authentication, err := manager.ensureAuthentication(context.Background(), record, domain.AgentReadinessPurposeDisplay)
	if err != nil {
		t.Fatal(err)
	}
	if authentication.State != domain.AgentAuthenticationUnauthorized || authentication.Freshness != domain.AgentReadinessFresh {
		t.Fatalf("authentication = %#v", authentication)
	}
	view := manager.cached()
	if len(view.Accounts) != 1 || view.Accounts[0].Authentication.State != domain.AgentAuthenticationUnauthorized || view.Accounts[0].UsageSummary != nil {
		t.Fatalf("account awaiting sign-in = %#v", view.Accounts)
	}
}

func TestLoginCloseFailureRetainsPendingOperation(t *testing.T) {
	manager := newTestCodexAccountManager(t, nil, nil)
	manager.newID = func() string { return "b60a377d-da68-4a61-86f2-f31f04c571f2" }
	manager.executable = func() (string, error) { return "/tallpine", nil }
	terminal := &fakeCodexLoginTerminal{result: shellterm.ShellTerminal{HandleID: "shellterm-login-1"}, closeErr: errors.New("pty busy")}
	manager.terminal = terminal
	started, err := manager.openLoginTerminal(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := manager.cancelLogin(context.Background(), started.Operation.OperationID); err == nil {
		t.Fatal("cancel unexpectedly succeeded")
	}
	manager.mu.Lock()
	operation := manager.login.snapshot
	manager.mu.Unlock()
	if operation.Status != domain.CodexAccountLoginRetryable || operation.ReasonCode != domain.CodexAccountLoginReasonFailed {
		t.Fatalf("operation after close failure = %#v", operation)
	}
}

func TestLoginDeduplicatesExistingAccountByProviderID(t *testing.T) {
	email := "duplicate@example.com"
	observation := ports.CodexAccountObservation{
		Authentication: domain.AgentAuthenticationAuthorized,
		Method:         domain.CodexAuthMethodChatGPT,
		Email:          &email,
	}
	client := &fakeCodexAccountClient{read: observation}
	factory := &fakeCodexAccountFactory{
		capabilities: supportedCodexAccountCapabilities(),
		open: func(ports.CodexAccountContext) (ports.CodexAccountClient, error) {
			return client, nil
		},
	}
	state := &testCodexDeviceSeed{}
	manager := newTestCodexAccountManager(t, factory, state)

	existingID := "a1111111-1111-4111-8111-111111111111"
	manager.catalog.newID = func() string { return existingID }
	existing := commitTestAccountWithCredential(t, manager.catalog, manager.pendingRoot, "c1111111-1111-4111-8111-111111111111", testOAuthCredential("provider-account", "old-access"), observation)
	if existing.Snapshot.ID != existingID {
		t.Fatalf("existing account id = %q", existing.Snapshot.ID)
	}

	loginID := "d2222222-2222-4222-8222-222222222222"
	newAccountID := "b2222222-2222-4222-8222-222222222222"
	manager.newID = func() string { return loginID }
	manager.catalog.newID = func() string { return newAccountID }
	manager.executable = func() (string, error) { return "/tallpine", nil }
	manager.terminal = &fakeCodexLoginTerminal{
		writeCredential: true,
		credential:      testOAuthCredential("provider-account", "new-access"),
		result:          shellterm.ShellTerminal{HandleID: "shellterm-dedup", Title: "Add Codex account"},
	}

	started, err := manager.openLoginTerminal(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	completed, err := manager.verifyLogin(context.Background(), started.Operation.OperationID)
	if err != nil {
		t.Fatal(err)
	}
	if completed.Status != domain.CodexAccountLoginCompleted {
		t.Fatalf("login status = %q", completed.Status)
	}
	snapshots := manager.catalog.snapshots()
	if len(snapshots) != 1 {
		t.Fatalf("expected 1 account after dedup login, got %d", len(snapshots))
	}
	if snapshots[0].ID != existingID {
		t.Fatalf("expected existing account %q to be reused, got %q", existingID, snapshots[0].ID)
	}
	credential, err := readOpaqueCredential(filepath.Join(existing.Home, codexCredentialFilename))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(credential, testOAuthCredential("provider-account", "new-access")) {
		t.Fatalf("credential was not replaced: %q", credential)
	}
}
