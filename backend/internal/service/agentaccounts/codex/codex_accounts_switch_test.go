package codex

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
)

func TestGlobalSwitchCapabilityAllowsMissingCredentialButRejectsUnsafeCredential(t *testing.T) {
	root := t.TempDir()
	globalHome := filepath.Join(root, "global-codex")
	if err := ensurePrivateDirectory(globalHome); err != nil {
		t.Fatal(err)
	}
	factory := &fakeCodexAccountFactory{capabilities: supportedCodexAccountCapabilities()}
	manager := newCodexAccountManager(
		context.Background(),
		filepath.Join(root, "accounts"),
		filepath.Join(root, "pending"),
		filepath.Join(root, "staging"),
		globalHome,
		factory,
		nil,
		nil,
	)

	if got := manager.detectCapabilities(context.Background()).GlobalSwitch.State; got != domain.CodexCapabilitySupported {
		t.Fatalf("missing credential global switch capability = %q, want supported", got)
	}
	if err := os.Mkdir(manager.globalCredentialPath(), 0o700); err != nil {
		t.Fatal(err)
	}
	if got := manager.detectCapabilities(context.Background()).GlobalSwitch.State; got != domain.CodexCapabilityUnsupported {
		t.Fatalf("unsafe credential global switch capability = %q, want unsupported", got)
	}
}

func TestVerifySwitchTargetDoesNotRequireManagedDeviceSource(t *testing.T) {
	fixture := newAPIKeySwitchFixture(t)
	fixture.manager.mu.Lock()
	fixture.manager.reconciliation = domain.CodexDeviceReconciliation{Status: domain.CodexDeviceReconciliationNotChecked, ReasonCode: "not_checked"}
	fixture.manager.mu.Unlock()
	fixture.manager.factory = &fakeCodexAccountFactory{
		capabilities: supportedCodexAccountCapabilities(),
		open: func(ports.CodexAccountContext) (ports.CodexAccountClient, error) {
			return &fakeCodexAccountClient{read: ports.CodexAccountObservation{
				Authentication: domain.AgentAuthenticationAuthorized,
				Method:         domain.CodexAuthMethodAPIKey,
			}}, nil
		},
	}

	if _, err := fixture.service.PrepareCodexAccountForSwitch(context.Background(), "6f8dfc76-8db4-4621-8974-c480093e0d55", fixture.target.Snapshot.ID); err != nil {
		t.Fatalf("PrepareCodexAccountForSwitch: %v", err)
	}
	fixture.manager.mu.Lock()
	reconciliation := fixture.manager.reconciliation
	fixture.manager.mu.Unlock()
	if reconciliation.Status != domain.CodexDeviceReconciliationNotChecked || reconciliation.ActiveAccountVerified {
		t.Fatalf("target verification unexpectedly changed device reconciliation = %#v", reconciliation)
	}
}

func TestPrepareSwitchRejectsChangedAPIKeyCredential(t *testing.T) {
	fixture := newAPIKeySwitchFixture(t)
	if err := writePrivateFileAtomic(filepath.Join(fixture.target.Home, codexCredentialFilename), []byte("malformed-target-credential")); err != nil {
		t.Fatal(err)
	}
	if _, err := fixture.service.PrepareCodexAccountForSwitch(context.Background(), "6f8dfc76-8db4-4621-8974-c480093e0d55", fixture.target.Snapshot.ID); err == nil {
		t.Fatal("switch preparation accepted a changed API-key credential")
	}
}

func TestActivationRejectsExternalAuthorizedAPIKeyReplacement(t *testing.T) {
	fixture := newAPIKeySwitchFixture(t)
	switchID := "6f8dfc76-8db4-4621-8974-c480093e0d55"
	source, err := fixture.service.PrepareCodexAccountForSwitch(context.Background(), switchID, fixture.target.Snapshot.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := writeGlobalCredentialAtomic(fixture.manager.globalCredentialPath(), testAPIKeyCredential("external-activation-api-key")); err != nil {
		t.Fatal(err)
	}
	err = fixture.service.ActivatePreparedCodexAccountSwitch(context.Background(), source.Kind, switchID, fixture.target.Snapshot.ID)
	if !errors.Is(err, ports.ErrCodexGlobalAccountChanged) {
		t.Fatalf("activation error = %v, want global-account-changed", err)
	}
	if fixture.manager.activeAccountID() != fixture.source.Snapshot.ID {
		t.Fatalf("device account changed = %q", fixture.manager.activeAccountID())
	}
}

func TestInspectCodexAccountSwitchClassifiesExternalAPIKeyReplacement(t *testing.T) {
	fixture := newAPIKeySwitchFixture(t)
	if err := writeGlobalCredentialAtomic(fixture.manager.globalCredentialPath(), testAPIKeyCredential("external")); err != nil {
		t.Fatal(err)
	}
	state, err := fixture.service.InspectCodexAccountSwitch(context.Background(), "6f8dfc76-8db4-4621-8974-c480093e0d55", domain.CodexAccountSwitchSourceManaged, fixture.source.Snapshot.ID, fixture.target.Snapshot.ID)
	if err != nil || state != domain.CodexAccountSwitchExternalCredential {
		t.Fatalf("inspection = %q, %v", state, err)
	}
	sourceCredential, readErr := readOpaqueCredential(filepath.Join(fixture.source.Home, codexCredentialFilename))
	if readErr != nil || !bytes.Equal(sourceCredential, testAPIKeyCredential("source-api-key")) {
		t.Fatalf("source slot overwritten: %q, err=%v", sourceCredential, readErr)
	}
}

func TestInspectCodexAccountSwitchClassifiesTargetWithoutChangingProjection(t *testing.T) {
	fixture := newAPIKeySwitchFixture(t)
	targetCredential := testAPIKeyCredential("target-api-key")
	if err := writePrivateFileAtomic(filepath.Join(fixture.target.Home, codexCredentialFilename), targetCredential); err != nil {
		t.Fatal(err)
	}
	if err := writeGlobalCredentialAtomic(fixture.manager.globalCredentialPath(), targetCredential); err != nil {
		t.Fatal(err)
	}
	state, err := fixture.service.InspectCodexAccountSwitch(context.Background(), "6f8dfc76-8db4-4621-8974-c480093e0d55", domain.CodexAccountSwitchSourceManaged, fixture.source.Snapshot.ID, fixture.target.Snapshot.ID)
	if err != nil || state != domain.CodexAccountSwitchTargetInstalled {
		t.Fatalf("inspection = %q, %v", state, err)
	}
	if fixture.manager.deviceAccountID != fixture.source.Snapshot.ID {
		t.Fatalf("inspection changed device projection = %q", fixture.manager.deviceAccountID)
	}
}

func TestCredentialActivationDoesNotOpenCodex(t *testing.T) {
	fixture := newAPIKeySwitchFixture(t)
	fixture.manager.factory = &fakeCodexAccountFactory{open: func(ports.CodexAccountContext) (ports.CodexAccountClient, error) {
		t.Fatal("credential activation opened Codex")
		return nil, nil
	}}
	err := fixture.manager.activateFromCredentialLocked(context.Background(), fixture.target.Snapshot.ID, filepath.Join(fixture.target.Home, codexCredentialFilename), testAPIKeyCredential("source-api-key"))
	if err != nil {
		t.Fatal(err)
	}
	if fixture.manager.activeAccountID() != fixture.target.Snapshot.ID {
		t.Fatalf("active account = %q", fixture.manager.activeAccountID())
	}
	if fixture.manager.factory.(*fakeCodexAccountFactory).opens != 0 {
		t.Fatal("credential activation opened Codex")
	}
}

func newSwitchAdmissionFixture(t *testing.T, factory *fakeCodexAccountFactory, observation ports.CodexAccountObservation) (*codexAccountManager, *Service, codexAccountRecord) {
	t.Helper()
	root := t.TempDir()
	globalHome := filepath.Join(root, "global-codex")
	if err := ensurePrivateDirectory(globalHome); err != nil {
		t.Fatal(err)
	}
	sourceID := "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
	state := &testCodexDeviceSeed{
		active: testCodexDeviceAccount{AccountID: sourceID, Revision: 1},
	}
	manager := newCodexAccountManager(context.Background(),
		filepath.Join(root, "accounts"), filepath.Join(root, "pending"),
		filepath.Join(root, "staging"), globalHome, factory, nil)
	ids := []string{sourceID, testAccountID}
	idx := 0
	manager.catalog.newID = func() string { id := ids[idx]; idx++; return id }
	sourceObs := ports.CodexAccountObservation{Authentication: domain.AgentAuthenticationAuthorized, Method: domain.CodexAuthMethodChatGPT}
	sourceCredential := testOAuthCredential("switch-source", "source-access")
	targetCredential := testOAuthCredential("switch-target", "target-access")
	commitTestAccountWithCredential(t, manager.catalog, manager.pendingRoot, "b60a377d-da68-4a61-86f2-f31f04c571f2", sourceCredential, sourceObs)
	record := commitTestAccountWithCredential(t, manager.catalog, manager.pendingRoot, "1c5de3ab-82d0-4a68-a06b-8495cdeab909", targetCredential, observation)
	if err := writeGlobalCredentialAtomic(manager.globalCredentialPath(), sourceCredential); err != nil {
		t.Fatal(err)
	}
	setTestDeviceAccount(manager, state.active)
	manager.accountStoreReady = true
	manager.reconciliation = domain.CodexDeviceReconciliation{
		Status: domain.CodexDeviceReconciliationVerified, ActiveAccountVerified: true,
	}
	svc := &Service{codexAccounts: manager, installation: installedCodexForTest, invalidateAuthentication: func() {}}
	return manager, svc, record
}

func TestSwitchAdmissionDoesNotOpenCodexWhenProviderIsUnavailable(t *testing.T) {
	email := "switch-test@example.com"
	observation := ports.CodexAccountObservation{
		Authentication: domain.AgentAuthenticationAuthorized,
		Method:         domain.CodexAuthMethodChatGPT,
		Email:          &email,
	}
	factory := &fakeCodexAccountFactory{
		capabilities: supportedCodexAccountCapabilities(),
		open: func(ports.CodexAccountContext) (ports.CodexAccountClient, error) {
			return nil, errors.New("provider unavailable")
		},
	}
	_, svc, record := newSwitchAdmissionFixture(t, factory, observation)

	_, err := svc.PrepareCodexAccountForSwitch(context.Background(), "6f8dfc76-8db4-4621-8974-c480093e0d55", record.Snapshot.ID)
	if err != nil {
		t.Fatalf("local switch admission was blocked by provider state: %v", err)
	}
	if factory.opens != 0 {
		t.Fatalf("switch admission opened %d Codex clients", factory.opens)
	}
}

func TestSwitchAdmissionIgnoresStaleAuthenticationFailure(t *testing.T) {
	email := "read-err@example.com"
	observation := ports.CodexAccountObservation{
		Authentication: domain.AgentAuthenticationAuthorized,
		Method:         domain.CodexAuthMethodChatGPT,
		Email:          &email,
	}
	factory := &fakeCodexAccountFactory{
		capabilities: supportedCodexAccountCapabilities(),
		open: func(ports.CodexAccountContext) (ports.CodexAccountClient, error) {
			return &fakeCodexAccountClient{readErr: errors.New("timeout reading account")}, nil
		},
	}
	_, svc, record := newSwitchAdmissionFixture(t, factory, observation)

	_, err := svc.PrepareCodexAccountForSwitch(context.Background(), "6f8dfc76-8db4-4621-8974-c480093e0d55", record.Snapshot.ID)
	if err != nil {
		t.Fatalf("stale authentication failure blocked local switch admission: %v", err)
	}
}

func TestSwitchAdmissionIgnoresCachedUnauthorizedState(t *testing.T) {
	email := "unauth@example.com"
	manager, svc, record := newSwitchAdmissionFixture(t, &fakeCodexAccountFactory{}, ports.CodexAccountObservation{
		Authentication: domain.AgentAuthenticationAuthorized,
		Method:         domain.CodexAuthMethodChatGPT,
		Email:          &email,
	})
	manager.requireReauthentication(record.Snapshot.ID)

	if _, err := svc.PrepareCodexAccountForSwitch(context.Background(), "6f8dfc76-8db4-4621-8974-c480093e0d55", record.Snapshot.ID); err != nil {
		t.Fatalf("cached provider rejection blocked a locally valid credential: %v", err)
	}
}
