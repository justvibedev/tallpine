package codex

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
)

func TestGlobalReconciliationKeepsMatchingDeviceAccountActiveWithoutProactiveRefresh(t *testing.T) {
	root := t.TempDir()
	globalHome := filepath.Join(root, "global-codex")
	if err := ensurePrivateDirectory(globalHome); err != nil {
		t.Fatal(err)
	}
	globalCredential := filepath.Join(globalHome, codexCredentialFilename)
	credential := []byte("opaque-codex-credential\x00\xff")
	if err := writePrivateFileAtomic(globalCredential, credential); err != nil {
		t.Fatal(err)
	}
	email := "device@example.com"
	observation := ports.CodexAccountObservation{
		Authentication: domain.AgentAuthenticationAuthorized,
		Method:         domain.CodexAuthMethodChatGPT,
		Email:          &email,
	}
	manager := newCodexAccountManager(
		context.Background(),
		filepath.Join(root, "accounts"),
		filepath.Join(root, "pending"),
		filepath.Join(root, "staging"),
		globalHome,
		nil,
		nil,
	)
	manager.catalog.newID = func() string { return testAccountID }
	record := commitTestAccount(t, manager.catalog, manager.pendingRoot, "b60a377d-da68-4a61-86f2-f31f04c571f2", observation)
	if err := writePrivateFileAtomic(filepath.Join(record.Home, codexCredentialFilename), credential); err != nil {
		t.Fatal(err)
	}
	var refreshRequests []bool
	manager.factory = &fakeCodexAccountFactory{
		capabilities: supportedCodexAccountCapabilities(),
		open: func(ports.CodexAccountContext) (ports.CodexAccountClient, error) {
			return &fakeCodexAccountClient{readFn: func(_ context.Context, refresh bool) (ports.CodexAccountObservation, error) {
				refreshRequests = append(refreshRequests, refresh)
				if refresh {
					return ports.CodexAccountObservation{}, errors.New("proactive refresh rejected for copied credential")
				}
				return observation, nil
			}}, nil
		},
	}

	if err := manager.initializeAccountStore(); err != nil {
		t.Fatal(err)
	}
	if err := manager.reconcileGlobal(context.Background()); err != nil {
		t.Fatal(err)
	}
	view := manager.cached()
	if view.ActiveAccountID != testAccountID || len(view.Accounts) != 1 || !view.Accounts[0].Active {
		t.Fatalf("reconciled device account = %#v, refresh requests = %#v", view, refreshRequests)
	}
	if slices.Contains(refreshRequests, true) {
		t.Fatalf("reconciliation requested proactive refresh: %#v", refreshRequests)
	}
}

func TestGlobalReconciliationMatchesRotatedOAuthByAccountID(t *testing.T) {
	root := t.TempDir()
	globalHome := filepath.Join(root, "global-codex")
	if err := ensurePrivateDirectory(globalHome); err != nil {
		t.Fatal(err)
	}
	globalCredential := testOAuthCredential("provider-account-a", "rotated-access")
	if err := writePrivateFileAtomic(filepath.Join(globalHome, codexCredentialFilename), globalCredential); err != nil {
		t.Fatal(err)
	}
	email := "known@example.com"
	state := &testCodexDeviceSeed{
		active: testCodexDeviceAccount{AccountID: testAccountID, Revision: 7},
	}
	manager := newCodexAccountManager(context.Background(), filepath.Join(root, "accounts"), filepath.Join(root, "pending"), filepath.Join(root, "staging"), globalHome, nil, nil)
	manager.catalog.newID = func() string { return testAccountID }
	record := commitTestAccountWithCredential(t, manager.catalog, manager.pendingRoot, "b60a377d-da68-4a61-86f2-f31f04c571f2", testOAuthCredential("provider-account-a", "old-access"), ports.CodexAccountObservation{
		Authentication: domain.AgentAuthenticationAuthorized,
		Method:         domain.CodexAuthMethodChatGPT,
		Email:          &email,
	})
	setTestDeviceAccount(manager, state.active)
	manager.catalog.updateSnapshot(record.Snapshot.ID, func(snapshot *domain.CodexAccountSnapshot) {
		snapshot.Authentication = accountAuthenticationObservation(time.Now().UTC(), domain.AgentAuthenticationAuthorized)
	})
	manager.requireReauthentication(record.Snapshot.ID)
	manager.factory = &fakeCodexAccountFactory{open: func(ports.CodexAccountContext) (ports.CodexAccountClient, error) {
		t.Fatal("local reconciliation opened Codex")
		return nil, nil
	}}

	if err := manager.reconcileGlobal(context.Background()); err != nil {
		t.Fatal(err)
	}
	view := manager.cached()
	if view.ActiveAccountID != testAccountID || len(view.Accounts) != 1 || !view.Accounts[0].Active {
		t.Fatalf("rotated OAuth account was not matched = %#v", view)
	}
	if view.Accounts[0].Authentication.State != domain.AgentAuthenticationUnknown || view.Accounts[0].Authentication.ReasonCode != domain.AgentReadinessReasonNotChecked {
		t.Fatalf("old expired-token result survived credential rotation = %#v", view.Accounts[0].Authentication)
	}
	if _, reauthenticationRequired := manager.authenticationVerification(record.Snapshot.ID); reauthenticationRequired {
		t.Fatal("rotated credential remained blocked by the previous login-expired result")
	}
	saved, err := readOpaqueCredential(filepath.Join(record.Home, codexCredentialFilename))
	if err != nil || !slices.Equal(saved, globalCredential) {
		t.Fatalf("rotated credential was not checkpointed: %v", err)
	}
}

func TestGlobalReconciliationExactCredentialMatchRemainsActiveOffline(t *testing.T) {
	root := t.TempDir()
	globalHome := filepath.Join(root, "global-codex")
	if err := ensurePrivateDirectory(globalHome); err != nil {
		t.Fatal(err)
	}
	state := &testCodexDeviceSeed{active: testCodexDeviceAccount{AccountID: testAccountID, Revision: 7}}
	manager := newCodexAccountManager(context.Background(), filepath.Join(root, "accounts"), filepath.Join(root, "pending"), filepath.Join(root, "staging"), globalHome, nil, nil)
	manager.catalog.newID = func() string { return testAccountID }
	email := "known@example.com"
	record := commitTestAccount(t, manager.catalog, manager.pendingRoot, "b60a377d-da68-4a61-86f2-f31f04c571f2", ports.CodexAccountObservation{
		Authentication: domain.AgentAuthenticationAuthorized, Method: domain.CodexAuthMethodChatGPT, Email: &email,
	})
	saved, err := readOpaqueCredential(filepath.Join(record.Home, codexCredentialFilename))
	if err != nil {
		t.Fatal(err)
	}
	if err := writeGlobalCredentialAtomic(manager.globalCredentialPath(), saved); err != nil {
		t.Fatal(err)
	}
	setTestDeviceAccount(manager, state.active)
	manager.factory = &fakeCodexAccountFactory{open: func(account ports.CodexAccountContext) (ports.CodexAccountClient, error) {
		if account.Managed || account.Home != globalHome {
			t.Fatalf("matched device verification context = %#v", account)
		}
		return nil, errors.New("offline")
	}}

	if err := manager.reconcileGlobal(context.Background()); err != nil {
		t.Fatal(err)
	}
	view := manager.cached()
	if view.ActiveAccountID != testAccountID || len(view.Accounts) != 1 || !view.Accounts[0].Active {
		t.Fatalf("byte-matched account lost device ownership while offline: %#v", view)
	}
	if view.Accounts[0].AccountEmail == nil || *view.Accounts[0].AccountEmail != email {
		t.Fatalf("cached identity changed during failed verification: %#v", view.Accounts[0])
	}
}

func TestExternalDeviceSwitchImportsBWithoutWritingIntoA(t *testing.T) {
	root := t.TempDir()
	globalHome := filepath.Join(root, "global-codex")
	if err := ensurePrivateDirectory(globalHome); err != nil {
		t.Fatal(err)
	}
	credentialB := testOAuthCredential("provider-b", "access-b")
	if err := writeGlobalCredentialAtomic(filepath.Join(globalHome, codexCredentialFilename), credentialB); err != nil {
		t.Fatal(err)
	}
	state := &testCodexDeviceSeed{active: testCodexDeviceAccount{AccountID: testAccountID, Revision: 3}}
	manager := newCodexAccountManager(context.Background(), filepath.Join(root, "accounts"), filepath.Join(root, "pending"), filepath.Join(root, "staging"), globalHome, nil, nil)
	accountBID := "bb1e9a5d-37ad-43f8-83bd-13de8168f8af"
	ids := []string{testAccountID, accountBID}
	manager.catalog.newID = func() string { id := ids[0]; ids = ids[1:]; return id }
	aEmail := "account-a@example.com"
	credentialA := testOAuthCredential("provider-a", "access-a")
	recordA := commitTestAccountWithCredential(t, manager.catalog, manager.pendingRoot, "b60a377d-da68-4a61-86f2-f31f04c571f2", credentialA, ports.CodexAccountObservation{
		Authentication: domain.AgentAuthenticationAuthorized, Method: domain.CodexAuthMethodChatGPT, Email: &aEmail,
	})
	setTestDeviceAccount(manager, state.active)
	manager.factory = &fakeCodexAccountFactory{open: func(ports.CodexAccountContext) (ports.CodexAccountClient, error) {
		t.Fatal("local reconciliation opened Codex")
		return nil, nil
	}}

	if err := manager.reconcileGlobal(context.Background()); err != nil {
		t.Fatal(err)
	}
	view := manager.cached()
	if view.ActiveAccountID != accountBID || len(view.Accounts) != 2 {
		t.Fatalf("external B contaminated saved A: %#v", view)
	}
	savedA, err := readOpaqueCredential(filepath.Join(recordA.Home, codexCredentialFilename))
	if err != nil || !slices.Equal(savedA, credentialA) {
		t.Fatalf("external B overwrote A: %v", err)
	}
	activeB, ok := manager.catalog.record(accountBID)
	if !ok || activeB.Snapshot.AccountEmail != nil {
		t.Fatalf("local import should await authentication warming: %#v", activeB)
	}
}

func TestGlobalReconciliationMissingGlobalClearsActiveProjectionWithoutRestoringSavedAccount(t *testing.T) {
	root := t.TempDir()
	globalHome := filepath.Join(root, "global-codex")
	if err := ensurePrivateDirectory(globalHome); err != nil {
		t.Fatal(err)
	}
	state := &testCodexDeviceSeed{
		active: testCodexDeviceAccount{AccountID: testAccountID, Revision: 4},
	}
	manager := newCodexAccountManager(context.Background(), filepath.Join(root, "accounts"), filepath.Join(root, "pending"), filepath.Join(root, "staging"), globalHome, nil, nil)
	manager.catalog.newID = func() string { return testAccountID }
	record := commitTestAccount(t, manager.catalog, manager.pendingRoot, "b60a377d-da68-4a61-86f2-f31f04c571f2", ports.CodexAccountObservation{
		Authentication: domain.AgentAuthenticationAuthorized,
		Method:         domain.CodexAuthMethodChatGPT,
	})
	savedCredential, err := readOpaqueCredential(filepath.Join(record.Home, codexCredentialFilename))
	if err != nil {
		t.Fatal(err)
	}
	setTestDeviceAccount(manager, state.active)
	manager.factory = &fakeCodexAccountFactory{open: func(ports.CodexAccountContext) (ports.CodexAccountClient, error) {
		t.Fatal("missing-global reconciliation opened Codex")
		return nil, nil
	}}

	if err := manager.reconcileGlobal(context.Background()); err != nil {
		t.Fatal(err)
	}
	view := manager.cached()
	if manager.activeAccountID() != "" || view.ActiveAccountID != "" || len(view.Accounts) != 1 || view.Accounts[0].Active {
		t.Fatalf("saved account remained active without a device credential: %#v", view)
	}
	storedCredential, err := readOpaqueCredential(filepath.Join(record.Home, codexCredentialFilename))
	if err != nil || !slices.Equal(storedCredential, savedCredential) {
		t.Fatalf("saved account credential changed: %v", err)
	}
	if _, err := os.Stat(manager.globalCredentialPath()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("saved account was silently restored globally: %v", err)
	}
}

func TestGlobalAccountMatchingUsesUniqueOpaqueCredentialIdentity(t *testing.T) {
	manager := newTestCodexAccountManager(t, nil, nil)
	accountIDs := []string{testAccountID, "bb1e9a5d-37ad-43f8-83bd-13de8168f8af"}
	manager.catalog.newID = func() string {
		id := accountIDs[0]
		accountIDs = accountIDs[1:]
		return id
	}
	first := commitTestAccount(t, manager.catalog, manager.pendingRoot, "b60a377d-da68-4a61-86f2-f31f04c571f2", ports.CodexAccountObservation{Authentication: domain.AgentAuthenticationAuthorized, Method: domain.CodexAuthMethodAPIKey})
	second := commitTestAccount(t, manager.catalog, manager.pendingRoot, "1c5de3ab-82d0-4a68-a06b-8495cdeab909", ports.CodexAccountObservation{Authentication: domain.AgentAuthenticationAuthorized, Method: domain.CodexAuthMethodAPIKey})
	if err := writePrivateFileAtomic(filepath.Join(first.Home, codexCredentialFilename), []byte("credential-a")); err != nil {
		t.Fatal(err)
	}
	if err := writePrivateFileAtomic(filepath.Join(second.Home, codexCredentialFilename), []byte("credential-b")); err != nil {
		t.Fatal(err)
	}

	matched, match := manager.matchGlobalCredentialForReconciliation([]byte("credential-b"), codexCredentialIdentity{}, errors.New("opaque credential"))
	if match != codexCredentialMatchManaged || matched.Snapshot.ID != second.Snapshot.ID {
		t.Fatalf("unique opaque credential match = (%q, %v), want second account", matched.Snapshot.ID, match)
	}
	if err := writePrivateFileAtomic(filepath.Join(first.Home, codexCredentialFilename), []byte("credential-b")); err != nil {
		t.Fatal(err)
	}
	if matched, match := manager.matchGlobalCredentialForReconciliation([]byte("credential-b"), codexCredentialIdentity{}, errors.New("opaque credential")); match != codexCredentialMatchAmbiguous {
		t.Fatalf("ambiguous opaque credential matched account %q", matched.Snapshot.ID)
	}
}

func TestGlobalReconciliationRefusesAmbiguousProviderAccountID(t *testing.T) {
	root := t.TempDir()
	globalHome := filepath.Join(root, "global-codex")
	if err := ensurePrivateDirectory(globalHome); err != nil {
		t.Fatal(err)
	}
	globalCredential := testOAuthCredential("shared-provider-account", "global-access")
	if err := writeGlobalCredentialAtomic(filepath.Join(globalHome, codexCredentialFilename), globalCredential); err != nil {
		t.Fatal(err)
	}
	manager := newCodexAccountManager(context.Background(), filepath.Join(root, "accounts"), filepath.Join(root, "pending"), filepath.Join(root, "staging"), globalHome, nil, nil, nil)
	ids := []string{testAccountID, "bb1e9a5d-37ad-43f8-83bd-13de8168f8af"}
	manager.catalog.newID = func() string { id := ids[0]; ids = ids[1:]; return id }
	first := commitTestAccountWithCredential(t, manager.catalog, manager.pendingRoot, "b60a377d-da68-4a61-86f2-f31f04c571f2", testOAuthCredential("shared-provider-account", "first-access"), ports.CodexAccountObservation{Method: domain.CodexAuthMethodChatGPT})
	second := commitTestAccountWithCredential(t, manager.catalog, manager.pendingRoot, "1c5de3ab-82d0-4a68-a06b-8495cdeab909", testOAuthCredential("shared-provider-account", "second-access"), ports.CodexAccountObservation{Method: domain.CodexAuthMethodChatGPT})

	err := manager.reconcileGlobal(context.Background())
	var failure *codexAccountLocalFailure
	if !errors.As(err, &failure) || failure.reason != "global_account_ambiguous" || failure.retryable {
		t.Fatalf("ambiguous reconciliation = %#v", err)
	}
	for _, record := range []codexAccountRecord{first, second} {
		saved, readErr := readOpaqueCredential(filepath.Join(record.Home, codexCredentialFilename))
		if readErr != nil || slices.Equal(saved, globalCredential) {
			t.Fatalf("ambiguous credential overwrote %s: %v", record.Snapshot.ID, readErr)
		}
	}
}

func TestGlobalReconciliationReusesImportedAccountAcrossExternalTokenRotation(t *testing.T) {
	root := t.TempDir()
	globalHome := filepath.Join(root, "global-codex")
	if err := ensurePrivateDirectory(globalHome); err != nil {
		t.Fatal(err)
	}
	globalCredential := filepath.Join(globalHome, codexCredentialFilename)
	credentialA := testOAuthCredential("provider-account", "access-a")
	if err := writePrivateFileAtomic(globalCredential, credentialA); err != nil {
		t.Fatal(err)
	}
	manager := newCodexAccountManager(context.Background(), filepath.Join(root, "accounts"), filepath.Join(root, "pending"), filepath.Join(root, "staging"), globalHome, nil, nil)
	manager.catalog.newID = func() string { return testAccountID }

	if err := manager.initializeAccountStore(); err != nil {
		t.Fatal(err)
	}
	if err := manager.reconcileGlobal(context.Background()); err != nil {
		t.Fatal(err)
	}
	first := manager.cached()
	if first.ActiveAccountID != testAccountID || len(first.Accounts) != 1 || !first.Accounts[0].Active {
		t.Fatalf("first imported account = %#v", first)
	}
	credentialB := testOAuthCredential("provider-account", "access-b")
	if err := writeGlobalCredentialAtomic(globalCredential, credentialB); err != nil {
		t.Fatal(err)
	}
	if err := manager.reconcileGlobal(context.Background()); err != nil {
		t.Fatal(err)
	}
	second := manager.cached()
	if second.ActiveAccountID != testAccountID || len(second.Accounts) != 1 || !second.Accounts[0].Active {
		t.Fatalf("rotated account was not reused: %#v", second)
	}
	record, ok := manager.catalog.record(testAccountID)
	if !ok {
		t.Fatal("imported account disappeared")
	}
	saved, err := readOpaqueCredential(filepath.Join(record.Home, codexCredentialFilename))
	if err != nil || !slices.Equal(saved, credentialB) {
		t.Fatalf("rotated credential was not saved: %v", err)
	}
}

func TestGlobalReconciliationMatchesAPIKeyDirectlyWhenFileBytesChange(t *testing.T) {
	root := t.TempDir()
	globalHome := filepath.Join(root, "global-codex")
	if err := ensurePrivateDirectory(globalHome); err != nil {
		t.Fatal(err)
	}
	globalCredential := filepath.Join(globalHome, codexCredentialFilename)
	credentialA := []byte(`{"OPENAI_API_KEY":"same-api-key"}`)
	if err := writePrivateFileAtomic(globalCredential, credentialA); err != nil {
		t.Fatal(err)
	}
	manager := newCodexAccountManager(context.Background(), filepath.Join(root, "accounts"), filepath.Join(root, "pending"), filepath.Join(root, "staging"), globalHome, nil, nil)
	manager.catalog.newID = func() string { return testAccountID }
	if err := manager.initializeAccountStore(); err != nil {
		t.Fatal(err)
	}
	if err := manager.reconcileGlobal(context.Background()); err != nil {
		t.Fatal(err)
	}

	credentialB := []byte("{\n  \"OPENAI_API_KEY\": \"same-api-key\",\n  \"updated\": true\n}\n")
	if err := writeGlobalCredentialAtomic(globalCredential, credentialB); err != nil {
		t.Fatal(err)
	}
	if err := manager.reconcileGlobal(context.Background()); err != nil {
		t.Fatal(err)
	}
	view := manager.cached()
	if view.ActiveAccountID != testAccountID || len(view.Accounts) != 1 || !view.Accounts[0].Active {
		t.Fatalf("same API key created a second account: %#v", view)
	}
	record, ok := manager.catalog.record(testAccountID)
	if !ok {
		t.Fatal("imported API-key account disappeared")
	}
	saved, err := readOpaqueCredential(filepath.Join(record.Home, codexCredentialFilename))
	if err != nil || !slices.Equal(saved, credentialB) {
		t.Fatalf("latest API-key credential file was not checkpointed: %v", err)
	}
}

func TestGlobalReconciliationReactivatesSignedOutIdentityFromDeviceCredential(t *testing.T) {
	root := t.TempDir()
	globalHome := filepath.Join(root, "global-codex")
	if err := ensurePrivateDirectory(globalHome); err != nil {
		t.Fatal(err)
	}
	credential := testOAuthCredential("returning-account", "restored-access")
	if err := writePrivateFileAtomic(filepath.Join(globalHome, codexCredentialFilename), credential); err != nil {
		t.Fatal(err)
	}
	email := "returning@example.com"
	observation := ports.CodexAccountObservation{Authentication: domain.AgentAuthenticationAuthorized, Method: domain.CodexAuthMethodChatGPT, Email: &email}
	factory := &fakeCodexAccountFactory{
		capabilities: supportedCodexAccountCapabilities(),
		open: func(ports.CodexAccountContext) (ports.CodexAccountClient, error) {
			return &fakeCodexAccountClient{read: observation}, nil
		},
	}
	manager := newCodexAccountManager(context.Background(), filepath.Join(root, "accounts"), filepath.Join(root, "pending"), filepath.Join(root, "staging"), globalHome, factory, nil)
	manager.catalog.newID = func() string { return testAccountID }
	record := commitTestAccountWithCredential(t, manager.catalog, manager.pendingRoot, "b60a377d-da68-4a61-86f2-f31f04c571f2", testOAuthCredential("returning-account", "old-access"), observation)
	if _, err := manager.catalog.markSignedOut(record.Snapshot.ID); err != nil {
		t.Fatal(err)
	}

	if err := manager.initializeAccountStore(); err != nil {
		t.Fatal(err)
	}
	if err := manager.reconcileGlobal(context.Background()); err != nil {
		t.Fatal(err)
	}
	view := manager.cached()
	if view.ActiveAccountID != testAccountID || len(view.Accounts) != 1 || view.Accounts[0].Status != domain.CodexAccountStatusValid || !view.Accounts[0].Active {
		t.Fatalf("device credential did not reactivate its saved account = %#v", view)
	}
	saved, err := readOpaqueCredential(filepath.Join(record.Home, codexCredentialFilename))
	if err != nil || !slices.Equal(saved, credential) {
		t.Fatalf("restored credential was not copied to its account: %v", err)
	}
}

func TestImportedGlobalCredentialDoesNotBlockNormalAuthentication(t *testing.T) {
	root := t.TempDir()
	globalHome := filepath.Join(root, "global-codex")
	if err := ensurePrivateDirectory(globalHome); err != nil {
		t.Fatal(err)
	}
	if err := writeGlobalCredentialAtomic(filepath.Join(globalHome, codexCredentialFilename), testOAuthCredential("imported-provider-account", "access")); err != nil {
		t.Fatal(err)
	}
	email := "keyring@example.com"
	factory := &fakeCodexAccountFactory{
		capabilities: supportedCodexAccountCapabilities(),
		open: func(ports.CodexAccountContext) (ports.CodexAccountClient, error) {
			return &fakeCodexAccountClient{read: ports.CodexAccountObservation{Authentication: domain.AgentAuthenticationAuthorized, Method: domain.CodexAuthMethodChatGPT, Email: &email}}, nil
		},
	}
	manager := newCodexAccountManager(context.Background(), filepath.Join(root, "accounts"), filepath.Join(root, "pending"), filepath.Join(root, "staging"), globalHome, factory, nil, nil)
	manager.catalog.newID = func() string { return testAccountID }
	if err := manager.initializeAccountStore(); err != nil {
		t.Fatal(err)
	}
	if err := manager.reconcileGlobal(context.Background()); err != nil {
		t.Fatal(err)
	}
	view := manager.cached()
	if view.ActiveAccountID != testAccountID || len(view.Accounts) != 1 || !view.Accounts[0].Active {
		t.Fatalf("imported global account = %#v", view)
	}
	if got := manager.detectCapabilities(context.Background()).GlobalSwitch.State; got != domain.CodexCapabilitySupported {
		t.Fatalf("global switch capability = %q, want supported", got)
	}
	manager.mu.Lock()
	manager.accountStoreReady = true
	manager.mu.Unlock()
	service := &Service{codexAccounts: manager}
	auth, handled := service.structuredCodexAuthentication(context.Background(), string(domain.HarnessCodex), domain.AgentReadinessPurposeDisplay)
	if !handled || auth.State != domain.AgentAuthenticationAuthorized {
		t.Fatalf("normal Codex authentication = (%#v, %v), want authorized", auth, handled)
	}
	if err := manager.catalog.refresh(); err != nil {
		t.Fatal(err)
	}
	persisted, ok := manager.catalog.record(testAccountID)
	if !ok || persisted.Snapshot.AccountEmail == nil || *persisted.Snapshot.AccountEmail != email || persisted.Snapshot.Label != email {
		t.Fatalf("imported account metadata was not persisted: %#v", persisted.Snapshot)
	}
}

func TestLocalReconciliationPreservesActiveSlotProjection(t *testing.T) {
	root := t.TempDir()
	globalHome := filepath.Join(root, "global-codex")
	if err := ensurePrivateDirectory(globalHome); err != nil {
		t.Fatal(err)
	}
	if err := writeGlobalCredentialAtomic(filepath.Join(globalHome, codexCredentialFilename), []byte("opaque-codex-credential\x00\xff")); err != nil {
		t.Fatal(err)
	}
	slotEmail := "saved@example.com"
	state := &testCodexDeviceSeed{active: testCodexDeviceAccount{AccountID: testAccountID, Revision: 3}}
	var opened []ports.CodexAccountContext
	manager := newCodexAccountManager(context.Background(), filepath.Join(root, "accounts"), filepath.Join(root, "pending"), filepath.Join(root, "staging"), globalHome, nil, nil)
	manager.catalog.newID = func() string { return testAccountID }
	record := commitTestAccount(t, manager.catalog, manager.pendingRoot, "b60a377d-da68-4a61-86f2-f31f04c571f2", ports.CodexAccountObservation{
		Authentication: domain.AgentAuthenticationAuthorized, Method: domain.CodexAuthMethodChatGPT, Email: &slotEmail,
	})
	setTestDeviceAccount(manager, state.active)
	manager.factory = &fakeCodexAccountFactory{capabilities: supportedCodexAccountCapabilities(), open: func(account ports.CodexAccountContext) (ports.CodexAccountClient, error) {
		opened = append(opened, account)
		if account.Managed {
			return &fakeCodexAccountClient{read: ports.CodexAccountObservation{Authentication: domain.AgentAuthenticationAuthorized, Method: domain.CodexAuthMethodChatGPT, Email: &slotEmail}}, nil
		}
		return &fakeCodexAccountClient{read: ports.CodexAccountObservation{Authentication: domain.AgentAuthenticationAuthorized, Method: domain.CodexAuthMethodChatGPT, Email: &slotEmail}}, nil
	}}
	checked := time.Now().UTC()
	manager.catalog.updateSnapshot(record.Snapshot.ID, func(snapshot *domain.CodexAccountSnapshot) {
		snapshot.Authentication = accountAuthenticationObservation(checked, domain.AgentAuthenticationAuthorized)
	})
	manager.auth[record.Snapshot.ID] = &accountAuthState{invalidated: true}
	tokens := int64(42)
	manager.usage[record.Snapshot.ID] = &accountUsageState{value: &domain.CodexAccountUsageSummary{LatestDayTokens: &tokens, ObservedAt: checked}, checkedAt: checked}
	manager.capacity.replace(record.Snapshot.ID, domain.CodexCapacitySnapshot{State: domain.CodexCapacityAvailable, Freshness: domain.AgentReadinessFresh, ReasonCode: domain.CodexCapacityReasonAvailable, Reason: "available", CheckedAt: &checked, AdditionalBuckets: []domain.CodexCapacityBucket{}}, "test")

	if err := manager.reconcileGlobal(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.ensureAuthentication(context.Background(), record, domain.AgentReadinessPurposeDisplay); err != nil {
		t.Fatal(err)
	}
	view := manager.cached()
	if len(opened) < 1 || opened[len(opened)-1].Managed || opened[len(opened)-1].Home != globalHome {
		t.Fatalf("active slot authentication contexts = %#v", opened)
	}
	if len(view.Accounts) != 1 || view.Accounts[0].AccountEmail == nil || *view.Accounts[0].AccountEmail != slotEmail || view.Accounts[0].UsageSummary == nil || view.Accounts[0].UsageSummary.LatestDayTokens == nil || *view.Accounts[0].UsageSummary.LatestDayTokens != tokens || view.Accounts[0].Capacity.State != domain.CodexCapacityAvailable {
		t.Fatalf("active slot projection changed under unmanaged global state = %#v", view)
	}
}

func TestRecentVerifiedReconciliationDoesNotScheduleAnotherRead(t *testing.T) {
	fixture := newAPIKeySwitchFixture(t)
	factory := &fakeCodexAccountFactory{open: func(ports.CodexAccountContext) (ports.CodexAccountClient, error) {
		return nil, errors.New("fresh device reconciliation unexpectedly opened Codex")
	}}
	fixture.manager.factory = factory
	fixture.manager.requestGlobalReconciliationIfNeeded()

	fixture.manager.mu.Lock()
	requested := fixture.manager.reconcileRequested
	fixture.manager.mu.Unlock()
	factory.mu.Lock()
	opens := factory.opens
	factory.mu.Unlock()
	if requested || opens != 0 {
		t.Fatalf("fresh reconciliation scheduled work: requested=%v opens=%d", requested, opens)
	}
}

func TestRepeatedReconciliationRequestsJoinOneBackgroundRead(t *testing.T) {
	fixture := newAPIKeySwitchFixture(t)
	release, err := fixture.manager.acquireAccountMutation(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	fixture.manager.mu.Lock()
	fixture.manager.reconciliation = domain.CodexDeviceReconciliation{Status: domain.CodexDeviceReconciliationNotChecked, ReasonCode: "not_checked"}
	fixture.manager.mu.Unlock()

	for range 10 {
		fixture.manager.requestGlobalReconciliationIfNeeded()
	}
	deadline := time.Now().Add(time.Second)
	for {
		fixture.manager.mu.Lock()
		started := fixture.manager.reconcile != nil
		fixture.manager.mu.Unlock()
		if started {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("background reconciliation did not start")
		}
		time.Sleep(time.Millisecond)
	}
	for range 10 {
		fixture.manager.requestGlobalReconciliationIfNeeded()
	}
	fixture.manager.mu.Lock()
	call := fixture.manager.reconcile
	fixture.manager.mu.Unlock()
	if call == nil {
		t.Fatal("concurrent requests did not join the in-flight reconciliation")
	}
	release()

	deadline = time.Now().Add(time.Second)
	for {
		fixture.manager.mu.Lock()
		finished := fixture.manager.reconciliation.Status == domain.CodexDeviceReconciliationVerified && !fixture.manager.reconcileRequested
		fixture.manager.mu.Unlock()
		if finished {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("background reconciliation did not finish")
		}
		time.Sleep(time.Millisecond)
	}
}
