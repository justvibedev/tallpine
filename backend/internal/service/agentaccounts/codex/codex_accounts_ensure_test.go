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

func TestBootstrapImportsUnknownDeviceCredentialOnlyOnce(t *testing.T) {
	root := t.TempDir()
	device := filepath.Join(root, "device")
	if err := ensurePrivateDirectory(device); err != nil {
		t.Fatal(err)
	}
	deviceCredential := filepath.Join(device, codexCredentialFilename)
	original := testOAuthCredential("device-account", "access-one")
	if err := writePrivateFileAtomic(deviceCredential, original); err != nil {
		t.Fatal(err)
	}
	manager := newCodexAccountManager(context.Background(), filepath.Join(root, "accounts"), filepath.Join(root, "pending"), filepath.Join(root, "staging"), device, nil, nil)
	manager.catalog.newID = func() string { return testAccountID }
	if err := manager.waitAccountStore(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := manager.reconcileGlobal(context.Background()); err != nil {
		t.Fatal(err)
	}
	view := manager.cached()
	if view.ActiveAccountID != testAccountID || len(view.Accounts) != 1 || !view.Accounts[0].Active {
		t.Fatalf("imported account = %#v", view)
	}
	if err := manager.reconcileGlobal(context.Background()); err != nil {
		t.Fatal(err)
	}
	if snapshots := manager.catalog.snapshots(); len(snapshots) != 1 || snapshots[0].ID != testAccountID {
		t.Fatalf("repeated reconciliation duplicated import = %#v", snapshots)
	}
	after, err := os.ReadFile(deviceCredential)
	if err != nil || !slices.Equal(after, original) {
		t.Fatalf("device credential changed: %q err=%v", after, err)
	}
	if _, err := os.Stat(filepath.Join(root, "runtime")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("bootstrap created an obsolete private runtime: %v", err)
	}
}

func TestEnsureCodexAccountsReconcilesRecentlyRemovedGlobalCredentialBeforeAccountChecks(t *testing.T) {
	root := t.TempDir()
	globalHome := filepath.Join(root, "global-codex")
	if err := ensurePrivateDirectory(globalHome); err != nil {
		t.Fatal(err)
	}
	credential := testOAuthCredential("provider-account", "access-token")
	state := &testCodexDeviceSeed{
		active: testCodexDeviceAccount{AccountID: testAccountID, Revision: 1},
	}
	var opened []ports.CodexAccountContext
	email := "saved@example.com"
	factory := &fakeCodexAccountFactory{
		capabilities: supportedCodexAccountCapabilities(),
		open: func(account ports.CodexAccountContext) (ports.CodexAccountClient, error) {
			opened = append(opened, account)
			return &fakeCodexAccountClient{
				read: ports.CodexAccountObservation{
					Authentication: domain.AgentAuthenticationAuthorized,
					Method:         domain.CodexAuthMethodChatGPT,
					Email:          &email,
				},
				capacity: ports.CodexCapacityObservation{},
			}, nil
		},
	}
	manager := newCodexAccountManager(context.Background(), filepath.Join(root, "accounts"), filepath.Join(root, "pending"), filepath.Join(root, "staging"), globalHome, factory, nil)
	manager.catalog.newID = func() string { return testAccountID }
	record := commitTestAccountWithCredential(t, manager.catalog, manager.pendingRoot, "b60a377d-da68-4a61-86f2-f31f04c571f2", credential, ports.CodexAccountObservation{
		Authentication: domain.AgentAuthenticationAuthorized,
		Method:         domain.CodexAuthMethodChatGPT,
		Email:          &email,
	})
	if err := writeGlobalCredentialAtomic(manager.globalCredentialPath(), credential); err != nil {
		t.Fatal(err)
	}
	setTestDeviceAccount(manager, state.active)
	manager.accountStoreReady = true
	now := time.Now().UTC()
	manager.reconciliation = domain.CodexDeviceReconciliation{
		Status:                domain.CodexDeviceReconciliationVerified,
		ActiveAccountVerified: true,
		ReasonCode:            "verified",
		AttemptedAt:           &now,
		VerifiedAt:            &now,
	}
	manager.deviceAccountID = record.Snapshot.ID
	manager.deviceCredentialPresent = true

	// Reproduce an external `codex logout` while Tallpine still holds a fresh device
	// association. The old five-minute cache skipped reconciliation here.
	if err := os.Remove(manager.globalCredentialPath()); err != nil {
		t.Fatal(err)
	}
	service := &Service{codexAccounts: manager, installation: installedCodexForTest, invalidateAuthentication: func() {}}

	view, err := service.EnsureCodexAccounts(context.Background(), nil, AccountEnsureOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if view.ActiveAccountID != "" || len(view.Accounts) != 1 || view.Accounts[0].Active {
		t.Fatalf("removed global credential remained active: %#v", view)
	}
	if view.Accounts[0].Authentication.State != domain.AgentAuthenticationAuthorized {
		t.Fatalf("saved credential was not checked independently: %#v", view.Accounts[0].Authentication)
	}
	if manager.activeAccountID() != "" {
		t.Fatalf("active account was not cleared: %q", manager.activeAccountID())
	}
	if len(opened) == 0 {
		t.Fatal("saved account was not checked")
	}
	for _, account := range opened {
		if !account.Managed || canonicalPath(account.Home) != canonicalPath(record.Home) {
			t.Fatalf("account check used stale global home: %#v", account)
		}
	}
}

func TestEnsureCodexAccountsTargetedRefreshDoesNotReconcileDeviceCredential(t *testing.T) {
	root := t.TempDir()
	globalHome := filepath.Join(root, "global-codex")
	if err := ensurePrivateDirectory(globalHome); err != nil {
		t.Fatal(err)
	}
	credential := testOAuthCredential("provider-account", "access-token")
	var opened []ports.CodexAccountContext
	factory := &fakeCodexAccountFactory{
		capabilities: supportedCodexAccountCapabilities(),
		open: func(account ports.CodexAccountContext) (ports.CodexAccountClient, error) {
			opened = append(opened, account)
			return &fakeCodexAccountClient{
				read:     ports.CodexAccountObservation{Authentication: domain.AgentAuthenticationAuthorized, Method: domain.CodexAuthMethodChatGPT},
				capacity: ports.CodexCapacityObservation{},
			}, nil
		},
	}
	manager := newCodexAccountManager(context.Background(), filepath.Join(root, "accounts"), filepath.Join(root, "pending"), filepath.Join(root, "staging"), globalHome, factory, nil)
	manager.catalog.newID = func() string { return testAccountID }
	record := commitTestAccountWithCredential(t, manager.catalog, manager.pendingRoot, "b60a377d-da68-4a61-86f2-f31f04c571f2", credential, ports.CodexAccountObservation{
		Authentication: domain.AgentAuthenticationAuthorized,
		Method:         domain.CodexAuthMethodChatGPT,
	})
	if err := writeGlobalCredentialAtomic(manager.globalCredentialPath(), credential); err != nil {
		t.Fatal(err)
	}
	manager.accountStoreReady = true
	attemptedAt := time.Now().UTC().Add(-time.Minute)
	manager.reconciliation = domain.CodexDeviceReconciliation{
		Status:                domain.CodexDeviceReconciliationVerified,
		ActiveAccountVerified: true,
		ReasonCode:            "verified",
		AttemptedAt:           &attemptedAt,
		VerifiedAt:            &attemptedAt,
	}
	manager.deviceAccountID = record.Snapshot.ID
	manager.deviceCredentialPresent = true
	service := &Service{codexAccounts: manager, installation: installedCodexForTest, invalidateAuthentication: func() {}}

	view, err := service.EnsureCodexAccounts(context.Background(), []string{record.Snapshot.ID}, AccountEnsureOptions{IncludeUsage: true})
	if err != nil {
		t.Fatal(err)
	}
	if view.DeviceReconciliation.AttemptedAt == nil || !view.DeviceReconciliation.AttemptedAt.Equal(attemptedAt) {
		t.Fatalf("targeted metadata refresh reconciled device credential: before=%v after=%v", attemptedAt, view.DeviceReconciliation.AttemptedAt)
	}
	if view.ActiveAccountID != record.Snapshot.ID || len(view.Accounts) != 1 || !view.Accounts[0].Active {
		t.Fatalf("targeted metadata refresh changed active presentation: %#v", view)
	}
	if len(opened) == 0 {
		t.Fatal("targeted metadata refresh did not check the saved account")
	}
	for _, account := range opened {
		if !account.Managed || canonicalPath(account.Home) != canonicalPath(record.Home) {
			t.Fatalf("targeted metadata refresh used device-global home: %#v", account)
		}
	}
}

func TestEnsureCodexAccountsRetriesSavedAccountWhenGlobalCredentialDisappearsDuringCheck(t *testing.T) {
	root := t.TempDir()
	globalHome := filepath.Join(root, "global-codex")
	if err := ensurePrivateDirectory(globalHome); err != nil {
		t.Fatal(err)
	}
	credential := testOAuthCredential("provider-account", "access-token")
	state := &testCodexDeviceSeed{
		active: testCodexDeviceAccount{AccountID: testAccountID, Revision: 1},
	}
	email := "saved@example.com"
	removedGlobal := false
	var opened []ports.CodexAccountContext
	manager := newCodexAccountManager(context.Background(), filepath.Join(root, "accounts"), filepath.Join(root, "pending"), filepath.Join(root, "staging"), globalHome, nil, nil)
	manager.catalog.newID = func() string { return testAccountID }
	record := commitTestAccountWithCredential(t, manager.catalog, manager.pendingRoot, "b60a377d-da68-4a61-86f2-f31f04c571f2", credential, ports.CodexAccountObservation{
		Authentication: domain.AgentAuthenticationAuthorized,
		Method:         domain.CodexAuthMethodChatGPT,
		Email:          &email,
	})
	if err := writeGlobalCredentialAtomic(manager.globalCredentialPath(), credential); err != nil {
		t.Fatal(err)
	}
	manager.factory = &fakeCodexAccountFactory{
		capabilities: supportedCodexAccountCapabilities(),
		open: func(account ports.CodexAccountContext) (ports.CodexAccountClient, error) {
			opened = append(opened, account)
			if !account.Managed && !removedGlobal {
				removedGlobal = true
				if err := os.Remove(manager.globalCredentialPath()); err != nil {
					t.Fatal(err)
				}
				return nil, errors.New("device credential disappeared")
			}
			return &fakeCodexAccountClient{
				read: ports.CodexAccountObservation{
					Authentication: domain.AgentAuthenticationAuthorized,
					Method:         domain.CodexAuthMethodChatGPT,
					Email:          &email,
				},
				capacity: ports.CodexCapacityObservation{},
			}, nil
		},
	}
	setTestDeviceAccount(manager, state.active)
	manager.accountStoreReady = true
	service := &Service{codexAccounts: manager, installation: installedCodexForTest, invalidateAuthentication: func() {}}

	view, err := service.EnsureCodexAccounts(context.Background(), nil, AccountEnsureOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !removedGlobal {
		t.Fatal("test did not remove the global credential during the account check")
	}
	if view.ActiveAccountID != "" || view.Accounts[0].Active {
		t.Fatalf("removed global credential remained active: %#v", view)
	}
	if view.Accounts[0].Authentication.State != domain.AgentAuthenticationAuthorized || view.Accounts[0].Authentication.Freshness != domain.AgentReadinessFresh {
		t.Fatalf("global disappearance became a false authentication failure: %#v", view.Accounts[0].Authentication)
	}
	if len(opened) < 2 || opened[0].Managed || !opened[1].Managed || canonicalPath(opened[1].Home) != canonicalPath(record.Home) {
		t.Fatalf("account checks did not move from global to saved home: %#v", opened)
	}
}
