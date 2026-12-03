package codex

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"tallpine.eu/tallpine/backend/internal/apperr"
	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
)

func fakeNativeLogoutClient(t *testing.T, account ports.CodexAccountContext) ports.CodexAccountClient {
	t.Helper()
	return &fakeCodexAccountClient{logoutFn: func(context.Context) error {
		err := os.Remove(filepath.Join(account.Home, codexCredentialFilename))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
		return nil
	}}
}

func TestLogoutRetainsInactiveAccountAsSignedOut(t *testing.T) {
	factory := &fakeCodexAccountFactory{open: func(account ports.CodexAccountContext) (ports.CodexAccountClient, error) {
		return fakeNativeLogoutClient(t, account), nil
	}}
	manager := newTestCodexAccountManager(t, factory, nil)
	manager.catalog.newID = func() string { return testAccountID }
	record := commitTestAccount(t, manager.catalog, manager.pendingRoot, "b60a377d-da68-4a61-86f2-f31f04c571f2", ports.CodexAccountObservation{Authentication: domain.AgentAuthenticationAuthorized, Method: domain.CodexAuthMethodChatGPT})

	if err := manager.logout(context.Background(), record.Snapshot.ID); err != nil {
		t.Fatal(err)
	}
	view := manager.cached()
	if len(view.Accounts) != 1 || view.Accounts[0].ID != record.Snapshot.ID || view.Accounts[0].Status != domain.CodexAccountStatusSignedOut || view.Accounts[0].Authentication.State != domain.AgentAuthenticationUnauthorized {
		t.Fatalf("logged-out account = %#v", view.Accounts)
	}
}

func TestNativeLogoutFailurePreservesInactiveAccountCredential(t *testing.T) {
	client := &fakeCodexAccountClient{logoutErr: errors.New("provider unavailable")}
	manager := newTestCodexAccountManager(t, &fakeCodexAccountFactory{open: func(ports.CodexAccountContext) (ports.CodexAccountClient, error) {
		return client, nil
	}}, nil)
	manager.catalog.newID = func() string { return testAccountID }
	record := commitTestAccountWithCredential(t, manager.catalog, manager.pendingRoot, "b60a377d-da68-4a61-86f2-f31f04c571f2", testOAuthCredential("provider-account", "access"), ports.CodexAccountObservation{
		Authentication: domain.AgentAuthenticationAuthorized, Method: domain.CodexAuthMethodChatGPT,
	})

	err := manager.logout(context.Background(), record.Snapshot.ID)
	var apiError *apperr.Error
	if !errors.As(err, &apiError) || apiError.Code != "CODEX_ACCOUNT_LOGOUT_UNCONFIRMED" {
		t.Fatalf("logout error = %#v", err)
	}
	if _, readErr := readOpaqueCredential(filepath.Join(record.Home, codexCredentialFilename)); readErr != nil {
		t.Fatalf("logout failure removed credential: %v", readErr)
	}
	retained, _ := manager.catalog.record(record.Snapshot.ID)
	if retained.Snapshot.Status != domain.CodexAccountStatusValid || client.logoutCalls != 1 {
		t.Fatalf("account after failed logout = %#v, calls=%d", retained.Snapshot, client.logoutCalls)
	}
}

func TestUnsupportedNativeLogoutPreservesAccountCredential(t *testing.T) {
	client := &fakeCodexAccountClient{logoutErr: ports.ErrCodexAccountLogoutUnsupported}
	manager := newTestCodexAccountManager(t, &fakeCodexAccountFactory{open: func(ports.CodexAccountContext) (ports.CodexAccountClient, error) {
		return client, nil
	}}, nil)
	manager.catalog.newID = func() string { return testAccountID }
	record := commitTestAccountWithCredential(t, manager.catalog, manager.pendingRoot, "b60a377d-da68-4a61-86f2-f31f04c571f2", testOAuthCredential("provider-account", "access"), ports.CodexAccountObservation{
		Authentication: domain.AgentAuthenticationAuthorized, Method: domain.CodexAuthMethodChatGPT,
	})

	err := manager.logout(context.Background(), record.Snapshot.ID)
	var apiError *apperr.Error
	if !errors.As(err, &apiError) || apiError.Code != "CODEX_ACCOUNT_LOGOUT_UNSUPPORTED" {
		t.Fatalf("logout error = %#v", err)
	}
	if _, readErr := readOpaqueCredential(filepath.Join(record.Home, codexCredentialFilename)); readErr != nil {
		t.Fatalf("unsupported logout removed credential: %v", readErr)
	}
}

func TestInactiveLogoutDoesNotAcquireGlobalGate(t *testing.T) {
	state := &testCodexDeviceSeed{active: testCodexDeviceAccount{AccountID: "source-account", Revision: 1}, found: true}
	manager := newTestCodexAccountManager(t, nil, state)
	manager.catalog.newID = func() string { return testAccountID }
	record := commitTestAccount(t, manager.catalog, manager.pendingRoot, "b60a377d-da68-4a61-86f2-f31f04c571f2", ports.CodexAccountObservation{
		Authentication: domain.AgentAuthenticationAuthorized, Method: domain.CodexAuthMethodAPIKey,
	})
	credential := testAPIKeyCredential("target-api-key")
	if err := writePrivateFileAtomic(filepath.Join(record.Home, codexCredentialFilename), credential); err != nil {
		t.Fatal(err)
	}
	setTestDeviceAccount(manager, state.active)
	manager.factory = &fakeCodexAccountFactory{open: func(account ports.CodexAccountContext) (ports.CodexAccountClient, error) {
		if account.Home != record.Home {
			t.Fatalf("logout home = %q, want isolated %q", account.Home, record.Home)
		}
		return fakeNativeLogoutClient(t, account), nil
	}}
	gate := &blockingExclusiveCodexGate{entered: make(chan struct{}), release: make(chan struct{})}
	manager.operationGate = gate
	if err := manager.logout(context.Background(), record.Snapshot.ID); err != nil {
		t.Fatal(err)
	}
	select {
	case <-gate.entered:
		t.Fatal("inactive logout acquired the global gate")
	default:
	}
	if _, err := os.Stat(filepath.Join(record.Home, codexCredentialFilename)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("inactive credential remains: %v", err)
	}
}

func TestServiceInactiveLogoutDoesNotDependOnDeviceReconciliation(t *testing.T) {
	manager := newTestCodexAccountManager(t, nil, nil)
	ids := []string{testAccountID, "bb1e9a5d-37ad-43f8-83bd-13de8168f8af"}
	manager.catalog.newID = func() string { id := ids[0]; ids = ids[1:]; return id }
	observation := ports.CodexAccountObservation{Authentication: domain.AgentAuthenticationAuthorized, Method: domain.CodexAuthMethodChatGPT}
	source := commitTestAccountWithCredential(t, manager.catalog, manager.pendingRoot, "b60a377d-da68-4a61-86f2-f31f04c571f2", testOAuthCredential("source-account", "source-access"), observation)
	target := commitTestAccountWithCredential(t, manager.catalog, manager.pendingRoot, "1c5de3ab-82d0-4a68-a06b-8495cdeab909", testOAuthCredential("target-account", "target-access"), observation)
	manager.mu.Lock()
	manager.reconciliation = domain.CodexDeviceReconciliation{Status: domain.CodexDeviceReconciliationChecking, ActiveAccountVerified: false}
	manager.deferredAccountID = source.Snapshot.ID
	manager.mu.Unlock()
	manager.globalHome = ""
	manager.factory = &fakeCodexAccountFactory{open: func(account ports.CodexAccountContext) (ports.CodexAccountClient, error) {
		if account.Home != target.Home || !account.Managed {
			t.Fatalf("inactive logout context = %#v", account)
		}
		return fakeNativeLogoutClient(t, account), nil
	}}
	service := &Service{codexAccounts: manager, installation: installedCodexForTest, invalidateAuthentication: func() {}}

	if _, err := service.LogoutCodexAccount(context.Background(), target.Snapshot.ID); err != nil {
		t.Fatalf("inactive logout depended on global reconciliation: %v", err)
	}
	result, ok := manager.catalog.record(target.Snapshot.ID)
	if !ok || result.Snapshot.Status != domain.CodexAccountStatusSignedOut {
		t.Fatalf("inactive account = %#v, found=%t", result.Snapshot, ok)
	}
}

func TestDeleteAccountOwnsNativeLogoutBeforeCatalogRemoval(t *testing.T) {
	client := &fakeCodexAccountClient{}
	manager := newTestCodexAccountManager(t, &fakeCodexAccountFactory{open: func(account ports.CodexAccountContext) (ports.CodexAccountClient, error) {
		client.logoutFn = func(context.Context) error {
			return os.Remove(filepath.Join(account.Home, codexCredentialFilename))
		}
		return client, nil
	}}, nil)
	manager.catalog.newID = func() string { return testAccountID }
	record := commitTestAccountWithCredential(t, manager.catalog, manager.pendingRoot, "b60a377d-da68-4a61-86f2-f31f04c571f2", testOAuthCredential("provider-account", "access"), ports.CodexAccountObservation{
		Authentication: domain.AgentAuthenticationAuthorized,
		Method:         domain.CodexAuthMethodChatGPT,
	})

	if err := manager.deleteAccount(context.Background(), record.Snapshot.ID); err != nil {
		t.Fatal(err)
	}
	if client.logoutCalls != 1 {
		t.Fatalf("logout calls = %d, want 1", client.logoutCalls)
	}
	if accounts := manager.cached().Accounts; len(accounts) != 0 {
		t.Fatalf("accounts after deletion = %#v", accounts)
	}
}

func TestDeleteAlreadySignedOutAccountSkipsNativeLogout(t *testing.T) {
	manager := newTestCodexAccountManager(t, &fakeCodexAccountFactory{open: func(ports.CodexAccountContext) (ports.CodexAccountClient, error) {
		t.Fatal("native logout opened for signed-out account")
		return nil, nil
	}}, nil)
	manager.catalog.newID = func() string { return testAccountID }
	record := commitTestAccount(t, manager.catalog, manager.pendingRoot, "b60a377d-da68-4a61-86f2-f31f04c571f2", ports.CodexAccountObservation{
		Authentication: domain.AgentAuthenticationAuthorized, Method: domain.CodexAuthMethodChatGPT,
	})
	if _, err := manager.catalog.markSignedOut(record.Snapshot.ID); err != nil {
		t.Fatal(err)
	}
	if err := manager.deleteAccount(context.Background(), record.Snapshot.ID); err != nil {
		t.Fatal(err)
	}
}

func TestLogoutActiveAccountClearsDeviceCredentialAndActiveProjection(t *testing.T) {
	email := "active@example.com"
	observation := ports.CodexAccountObservation{Authentication: domain.AgentAuthenticationAuthorized, Method: domain.CodexAuthMethodChatGPT, Email: &email}
	factory := &fakeCodexAccountFactory{open: func(account ports.CodexAccountContext) (ports.CodexAccountClient, error) {
		return fakeNativeLogoutClient(t, account), nil
	}}
	state := &testCodexDeviceSeed{active: testCodexDeviceAccount{AccountID: testAccountID, Revision: 1}, found: true}
	manager := newTestCodexAccountManager(t, factory, state)
	manager.catalog.newID = func() string { return testAccountID }
	record := commitTestAccount(t, manager.catalog, manager.pendingRoot, "b60a377d-da68-4a61-86f2-f31f04c571f2", observation)
	setTestDeviceAccount(manager, state.active)
	if err := ensurePrivateDirectory(manager.globalHome); err != nil {
		t.Fatal(err)
	}
	credential := []byte("active-device-credential")
	if err := writePrivateFileAtomic(filepath.Join(record.Home, codexCredentialFilename), credential); err != nil {
		t.Fatal(err)
	}
	if err := writeGlobalCredentialAtomic(manager.globalCredentialPath(), credential); err != nil {
		t.Fatal(err)
	}

	if err := manager.logout(context.Background(), record.Snapshot.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(manager.globalCredentialPath()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("device credential still exists: %v", err)
	}
	if manager.activeAccountID() != "" {
		t.Fatalf("active account = %q", manager.activeAccountID())
	}
	loggedOut, _ := manager.catalog.record(record.Snapshot.ID)
	if loggedOut.Snapshot.Status != domain.CodexAccountStatusSignedOut {
		t.Fatalf("active account after logout = %#v", loggedOut.Snapshot)
	}
}

func TestLogoutActiveAPIKeyRejectsExternalCredentialReplacement(t *testing.T) {
	state := &testCodexDeviceSeed{active: testCodexDeviceAccount{AccountID: testAccountID, Revision: 1}, found: true}
	manager := newTestCodexAccountManager(t, nil, state)
	manager.catalog.newID = func() string { return testAccountID }
	record := commitTestAccount(t, manager.catalog, manager.pendingRoot, "b60a377d-da68-4a61-86f2-f31f04c571f2", ports.CodexAccountObservation{
		Authentication: domain.AgentAuthenticationAuthorized, Method: domain.CodexAuthMethodAPIKey,
	})
	setTestDeviceAccount(manager, state.active)
	if err := ensurePrivateDirectory(manager.globalHome); err != nil {
		t.Fatal(err)
	}
	if err := writePrivateFileAtomic(filepath.Join(record.Home, codexCredentialFilename), testAPIKeyCredential("saved-api-key")); err != nil {
		t.Fatal(err)
	}
	if err := writeGlobalCredentialAtomic(manager.globalCredentialPath(), testAPIKeyCredential("saved-api-key")); err != nil {
		t.Fatal(err)
	}
	manager.factory = &fakeCodexAccountFactory{open: func(ports.CodexAccountContext) (ports.CodexAccountClient, error) {
		return &fakeCodexAccountClient{logoutFn: func(context.Context) error {
			if err := writeGlobalCredentialAtomic(manager.globalCredentialPath(), testAPIKeyCredential("external-api-key")); err != nil {
				t.Fatal(err)
			}
			return nil
		}}, nil
	}}

	if err := manager.logout(context.Background(), record.Snapshot.ID); err == nil {
		t.Fatal("logout accepted an externally replaced API-key credential")
	}
	global, err := readOpaqueCredential(manager.globalCredentialPath())
	if err != nil || !bytes.Equal(global, testAPIKeyCredential("external-api-key")) {
		t.Fatalf("external global credential = %q, %v", global, err)
	}
	saved, err := readOpaqueCredential(filepath.Join(record.Home, codexCredentialFilename))
	if err != nil || !bytes.Equal(saved, testAPIKeyCredential("saved-api-key")) {
		t.Fatalf("saved credential changed = %q, %v", saved, err)
	}
	if manager.activeAccountID() != record.Snapshot.ID {
		t.Fatalf("active account changed = %q", manager.activeAccountID())
	}
}
