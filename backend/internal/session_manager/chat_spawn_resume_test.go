package sessionmanager

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
	browsersvc "tallpine.eu/tallpine/backend/internal/service/browser"
)

func seedChatResumeSession(store *fakeStore, state domain.ActivityState) {
	store.sessions["mer-1"] = domain.SessionRecord{
		ID:        "mer-1",
		ProjectID: chatTestProject,
		Kind:      domain.KindWorker,
		Harness:   domain.HarnessCodex,
		Mode:      domain.SessionModeChat,
		Activity:  domain.Activity{State: state},
		Metadata: domain.SessionMetadata{
			WorkspacePath:          "/ws/mer-1",
			Branch:                 "tp/mer-1",
			ProviderConversationID: "thread-existing",
		},
	}
}

func TestHibernateIdleChatsSkipsUnfinishedAndUnavailableSessions(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 9, 27, 12, 0, 0, 0, time.UTC)
	hibernator := &recordingHibernator{recordingLauncher: &recordingLauncher{live: true}}
	mgr, store, _ := newChatManager(hibernator)
	mgr.clock = func() time.Time { return now }
	seedChatResumeSession(store, domain.ActivityIdle)
	old := store.sessions["mer-1"]
	old.Activity.LastActivityAt = now
	store.sessions[old.ID] = old
	for name, change := range map[string]func(*domain.SessionRecord){
		"new":          func(rec *domain.SessionRecord) { rec.Activity.LastActivityAt = time.Time{} },
		"working":      func(rec *domain.SessionRecord) { rec.Activity.State = domain.ActivityActive },
		"approval":     func(rec *domain.SessionRecord) { rec.Activity.State = domain.ActivityBlocked },
		"starting":     func(rec *domain.SessionRecord) { rec.ProvisionState = domain.SessionProvisionProvisioning },
		"preparation":  func(rec *domain.SessionRecord) { rec.IsTaskPreparation = true },
		"no-native-id": func(rec *domain.SessionRecord) { rec.Metadata.ProviderConversationID = "" },
		"tui":          func(rec *domain.SessionRecord) { rec.Mode = domain.SessionModeTUI },
		"terminated":   func(rec *domain.SessionRecord) { rec.IsTerminated = true },
		"asleep":       func(rec *domain.SessionRecord) { rec.HibernatedAt = &now },
	} {
		rec := old
		rec.ID = domain.SessionID(name)
		change(&rec)
		store.sessions[rec.ID] = rec
	}
	if err := mgr.HibernateIdleChats(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(hibernator.calls) != 1 || hibernator.calls[0] != old.ID {
		t.Fatalf("hibernated %v, want only %s", hibernator.calls, old.ID)
	}
}

func TestWakeHibernatedChatClearsMarkerBeforeNativeResume(t *testing.T) {
	t.Parallel()

	launcher := &recordingLauncher{}
	mgr, store, _ := newChatManager(launcher)
	seedChatResumeSession(store, domain.ActivityIdle)
	rec := store.sessions["mer-1"]
	at := time.Now().UTC().Add(-time.Hour)
	rec.HibernatedAt = &at
	store.sessions[rec.ID] = rec
	store.hibernationCASConflicts = 1
	launcher.beforeStart = func(cfg ChatStart) {
		if store.sessions[cfg.SessionID].HibernatedAt != nil {
			t.Fatal("native resume started before durable hibernation marker cleared")
		}
	}
	if err := mgr.WakeHibernatedChat(context.Background(), rec.ID); err != nil {
		t.Fatal(err)
	}
	if len(launcher.started) != 1 || launcher.started[0].ProviderConversationID != rec.Metadata.ProviderConversationID {
		t.Fatalf("native resume did not reuse provider id: %+v", launcher.started)
	}
	if store.sessions[rec.ID].HibernatedAt != nil {
		t.Fatal("successful wake left durable hibernation marker set")
	}
}

func TestWakeHibernatedChatLeavesRecoveryAvailableAfterFailedLaunch(t *testing.T) {
	t.Parallel()

	providerErr := errors.New("provider failed to start")
	launcher := &recordingLauncher{startErr: providerErr}
	mgr, store, _ := newChatManager(launcher)
	seedChatResumeSession(store, domain.ActivityIdle)
	rec := store.sessions["mer-1"]
	at := time.Now().UTC().Add(-time.Hour)
	rec.HibernatedAt = &at
	store.sessions[rec.ID] = rec
	launcher.beforeStart = func(cfg ChatStart) {
		// The provider can fail after chat.Start claims a fresh generation,
		// before the controller is published as ready.
		claimed := store.sessions[cfg.SessionID]
		claimed.Metadata.ControllerGeneration = "claimed-before-native-history-failed"
		claimed.Revision++
		store.sessions[cfg.SessionID] = claimed
	}

	if err := mgr.WakeHibernatedChat(context.Background(), rec.ID); !errors.Is(err, providerErr) {
		t.Fatalf("first wake error = %v, want provider failure", err)
	}
	if got := store.sessions[rec.ID]; got.HibernatedAt != nil || got.IsTerminated || got.Metadata.ProviderConversationID != rec.Metadata.ProviderConversationID {
		t.Fatalf("failed wake must remain stopped with its native identity: %+v", got)
	}
	launcher.startErr = nil
	if _, err := mgr.ResumeAgentWithMode(context.Background(), rec.ID); err != nil {
		t.Fatalf("explicit resume: %v", err)
	}
	if len(launcher.started) != 2 || launcher.started[1].ProviderConversationID != rec.Metadata.ProviderConversationID {
		t.Fatalf("native resume attempts = %+v, want two with same provider id", launcher.started)
	}
}

func TestWakeHibernatedChatDoesNotRestoreMarkerAfterControllerPublished(t *testing.T) {
	t.Parallel()

	launcher := &recordingLauncher{}
	mgr, store, _ := newChatManager(launcher)
	seedChatResumeSession(store, domain.ActivityIdle)
	rec := store.sessions["mer-1"]
	at := time.Now().UTC().Add(-time.Hour)
	rec.HibernatedAt = &at
	store.sessions[rec.ID] = rec
	launcher.afterReady = func() {
		launcher.live = true
		store.getSessionErr = errors.New("readback unavailable")
	}

	err := mgr.WakeHibernatedChat(context.Background(), rec.ID)
	if !errors.Is(err, ports.ErrChatRecoveryInconclusive) {
		t.Fatalf("wake error = %v, want uncertain post-publication recovery", err)
	}
	if got := store.sessions[rec.ID]; got.HibernatedAt != nil {
		t.Fatal("published controller was incorrectly marked hibernated")
	}
}

func TestWakeHibernatedChatDoesNotRestoreMarkerAfterNativeResumeFailure(t *testing.T) {
	t.Parallel()

	launcher := &recordingLauncher{startErr: ports.ErrChatResumeFailed}
	mgr, store, _ := newChatManager(launcher)
	seedChatResumeSession(store, domain.ActivityIdle)
	rec := store.sessions["mer-1"]
	at := time.Now().UTC()
	rec.HibernatedAt = &at
	store.sessions[rec.ID] = rec
	if err := mgr.WakeHibernatedChat(context.Background(), rec.ID); !errors.Is(err, ports.ErrChatResumeFailed) {
		t.Fatalf("wake error = %v, want native resume failure", err)
	}
	if got := store.sessions[rec.ID]; got.HibernatedAt != nil || got.Metadata.ProviderConversationID != rec.Metadata.ProviderConversationID {
		t.Fatalf("failed wake must remain stopped with its native identity: %+v", got)
	}
}

func TestResumeExitedChatSessionDoesNotRequireTerminalRuntimeHandle(t *testing.T) {
	t.Parallel()

	launcher := &recordingLauncher{}
	mgr, store, runtime := newChatManager(launcher)
	seedChatResumeSession(store, domain.ActivityExited)

	result, err := mgr.ResumeAgentWithMode(context.Background(), "mer-1")
	if err != nil {
		t.Fatalf("ResumeAgentWithMode: %v", err)
	}
	if len(launcher.started) != 1 {
		t.Fatalf("started %d chat controllers, want 1", len(launcher.started))
	}
	if got := launcher.started[0].ProviderConversationID; got != "thread-existing" {
		t.Fatalf("provider conversation id = %q, want thread-existing", got)
	}
	if runtime.created != 0 || runtime.destroyed != 0 {
		t.Fatalf("chat resume touched terminal runtime: created=%d destroyed=%d", runtime.created, runtime.destroyed)
	}
	if result.Session.Activity.State != domain.ActivityIdle {
		t.Fatalf("resumed activity = %q, want idle", result.Session.Activity.State)
	}
}

func TestResumeChatRotatesBrowserCapabilityBeforeControllerStart(t *testing.T) {
	t.Parallel()

	launcher := &recordingLauncher{}
	mgr, store, _ := newChatManager(launcher)
	seedChatResumeSession(store, domain.ActivityExited)
	rec := store.sessions["mer-1"]
	authority := browsersvc.NewAuthority()
	oldToken, oldVerifier, err := authority.Issue(rec.ID)
	if err != nil {
		t.Fatalf("issue old capability: %v", err)
	}
	rec.Metadata.BrowserCapabilityVerifier = oldVerifier
	store.sessions[rec.ID] = rec
	issuer := &recordingBrowserAuthority{authority: authority}
	mgr.browserCapabilities = issuer
	launcher.beforeStart = func(cfg ChatStart) {
		stored := store.sessions[cfg.SessionID]
		if !authority.Valid(cfg.SessionID, cfg.Env[EnvBrowserCapability], stored.Metadata.BrowserCapabilityVerifier) {
			t.Fatal("fresh capability was not authorized when the resumed controller started")
		}
	}

	result, err := mgr.ResumeAgentWithMode(context.Background(), rec.ID)
	if err != nil {
		t.Fatalf("ResumeAgentWithMode: %v", err)
	}
	newToken := launcher.started[0].Env[EnvBrowserCapability]
	newVerifier := result.Session.Metadata.BrowserCapabilityVerifier
	if authority.Valid(rec.ID, oldToken, newVerifier) {
		t.Fatal("old browser capability remained authorized after Chat resume")
	}
	if !authority.Valid(rec.ID, newToken, newVerifier) {
		t.Fatal("new browser capability was not authorized after Chat resume")
	}
	encoded, err := json.Marshal(result.Session)
	if err != nil {
		t.Fatalf("marshal resumed session: %v", err)
	}
	if strings.Contains(string(encoded), oldToken) || strings.Contains(string(encoded), newToken) {
		t.Fatalf("session API JSON leaked a browser bearer: %s", encoded)
	}
}

func TestResumeChatKeepsExitReportedBeforeStartReturns(t *testing.T) {
	t.Parallel()

	launcher := &recordingLauncher{}
	mgr, store, _ := newChatManager(launcher)
	seedChatResumeSession(store, domain.ActivityExited)
	launcher.afterReady = func() {
		rec := store.sessions["mer-1"]
		rec.Activity = domain.Activity{State: domain.ActivityExited}
		store.sessions["mer-1"] = rec
	}

	result, err := mgr.ResumeAgentWithMode(context.Background(), "mer-1")
	if err != nil {
		t.Fatalf("ResumeAgentWithMode: %v", err)
	}
	if result.Session.Activity.State != domain.ActivityExited {
		t.Fatalf("activity after immediate controller exit = %q, want exited", result.Session.Activity.State)
	}
}

func TestResumeStaleChatSessionWhenNoControllerIsLive(t *testing.T) {
	t.Parallel()

	launcher := &recordingLauncher{}
	mgr, store, _ := newChatManager(launcher)
	seedChatResumeSession(store, domain.ActivityIdle)

	if _, err := mgr.ResumeAgentWithMode(context.Background(), "mer-1"); err != nil {
		t.Fatalf("ResumeAgentWithMode: %v", err)
	}
	if len(launcher.started) != 1 {
		t.Fatalf("started %d chat controllers, want 1", len(launcher.started))
	}
}

func TestResumeLiveChatSessionIsIdempotentSuccess(t *testing.T) {
	t.Parallel()

	for _, state := range []domain.ActivityState{domain.ActivityIdle, domain.ActivityExited} {
		t.Run(string(state), func(t *testing.T) {
			launcher := &recordingLauncher{live: true}
			mgr, store, _ := newChatManager(launcher)
			seedChatResumeSession(store, state)

			res, err := mgr.ResumeAgentWithMode(context.Background(), "mer-1")
			if err != nil {
				t.Fatalf("ResumeAgentWithMode on a live Chat = %v, want success", err)
			}
			if res.Session.ID != "mer-1" {
				t.Fatalf("returned session %q, want current state of mer-1", res.Session.ID)
			}
			if len(launcher.started) != 0 {
				t.Fatalf("duplicate resume started %d controllers", len(launcher.started))
			}
		})
	}
}

func TestResumeWaitsForInFlightWakeWithoutDoubleStart(t *testing.T) {
	t.Parallel()

	launcher := &recordingLauncher{}
	mgr, store, _ := newChatManager(launcher)
	seedChatResumeSession(store, domain.ActivityExited)

	// An auto-resume/wake holds the resume operation and has not started yet.
	mgr.agentOpMu.Lock()
	mgr.autoResumes = map[domain.SessionID]int{"mer-1": 1}
	mgr.agentOpMu.Unlock()
	if err := mgr.beginAgentResume(context.Background(), "mer-1"); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := mgr.ResumeAgentWithMode(context.Background(), "mer-1")
		done <- err
	}()
	select {
	case err := <-done:
		t.Fatalf("resume returned %v while a wake was in flight", err)
	case <-time.After(150 * time.Millisecond):
	}
	// The wake finishes: its controller is live, then it releases the lock.
	launcher.live = true // published to the resumer by endAgentResume's lock
	mgr.endAgentResume("mer-1")
	if err := <-done; err != nil {
		t.Fatalf("resume after wake = %v, want success", err)
	}
	if len(launcher.started) != 0 {
		t.Fatalf("resume started %d extra controllers", len(launcher.started))
	}
}

// A resume held by anything but an auto-resume (a user resume, a handed-off
// spawn retry) answers the usual 409 at once instead of polling.
func TestResumeAgainstNonAutoHolderFailsFast(t *testing.T) {
	t.Parallel()

	mgr, store, _ := newChatManager(&recordingLauncher{})
	seedChatResumeSession(store, domain.ActivityExited)
	if err := mgr.beginAgentResume(context.Background(), "mer-1"); err != nil {
		t.Fatal(err)
	}
	t0 := time.Now()
	_, err := mgr.ResumeAgentWithMode(context.Background(), "mer-1")
	if !errors.Is(err, ErrResumeInProgress) {
		t.Fatalf("err = %v, want ErrResumeInProgress", err)
	}
	if d := time.Since(t0); d > 2*time.Second {
		t.Fatalf("took %v, want an immediate 409", d)
	}
}

func TestResumeUserStoppedChatStillStartsAgent(t *testing.T) {
	t.Parallel()

	launcher := &recordingLauncher{}
	mgr, store, _ := newChatManager(launcher)
	seedChatResumeSession(store, domain.ActivityExited)

	if _, err := mgr.ResumeAgentWithMode(context.Background(), "mer-1"); err != nil {
		t.Fatalf("ResumeAgentWithMode: %v", err)
	}
	if len(launcher.started) != 1 {
		t.Fatalf("started %d controllers, want 1", len(launcher.started))
	}
}

func TestResumeBranchlessScratchChatSession(t *testing.T) {
	t.Parallel()

	launcher := &recordingLauncher{}
	mgr, store, _ := newChatManager(launcher)
	store.projects["scratch"] = domain.ProjectRecord{
		ID: "scratch", Kind: domain.ProjectKindScratch, Config: testRoleAgents(),
	}
	store.sessions["scratch-1"] = domain.SessionRecord{
		ID: "scratch-1", ProjectID: "scratch", Kind: domain.KindWorker,
		Harness: domain.HarnessCodex, Mode: domain.SessionModeChat,
		Activity: domain.Activity{State: domain.ActivityExited},
		Metadata: domain.SessionMetadata{
			WorkspacePath:          "/ws/scratch-1",
			ProviderConversationID: "thread-existing",
		},
	}

	if _, err := mgr.ResumeAgentWithMode(context.Background(), "scratch-1"); err != nil {
		t.Fatalf("ResumeAgentWithMode: %v", err)
	}
	if len(launcher.started) != 1 {
		t.Fatalf("started %d chat controllers, want 1", len(launcher.started))
	}
}

func TestResumeChatSessionRequiresProviderConversation(t *testing.T) {
	t.Parallel()

	launcher := &recordingLauncher{}
	mgr, store, _ := newChatManager(launcher)
	seedChatResumeSession(store, domain.ActivityExited)
	rec := store.sessions["mer-1"]
	rec.Metadata.ProviderConversationID = ""
	store.sessions["mer-1"] = rec

	if _, err := mgr.ResumeAgentWithMode(context.Background(), "mer-1"); !errors.Is(err, ErrIncompleteHandle) {
		t.Fatalf("ResumeAgentWithMode error = %v, want ErrIncompleteHandle", err)
	}
	if len(launcher.started) != 0 {
		t.Fatalf("missing provider handle started %d controllers", len(launcher.started))
	}
}

func TestRestoreChatSessionRequiresProviderConversation(t *testing.T) {
	t.Parallel()

	launcher := &recordingLauncher{}
	mgr, store, _ := newChatManager(launcher)
	seedChatResumeSession(store, domain.ActivityExited)
	rec := store.sessions["mer-1"]
	rec.IsTerminated = true
	rec.Metadata.ProviderConversationID = ""
	store.sessions["mer-1"] = rec

	if _, err := mgr.RestoreWithMode(context.Background(), "mer-1"); !errors.Is(err, ErrIncompleteHandle) {
		t.Fatalf("RestoreWithMode error = %v, want ErrIncompleteHandle", err)
	}
	if len(launcher.started) != 0 {
		t.Fatalf("missing provider handle started %d controllers", len(launcher.started))
	}
}

// An orchestrator the idle-compaction hook compacted stays awake this pass;
// one it did not compact hibernates as before (B204).
func TestHibernateIdleChatsRunsTheBeforeHibernateHook(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		compacted bool
		err       error
	}{{true, nil}, {false, nil}, {false, errors.New("provider down")}} {
		compacted := tc.compacted
		now := time.Date(2026, 9, 27, 12, 0, 0, 0, time.UTC)
		hibernator := &recordingHibernator{recordingLauncher: &recordingLauncher{live: true}}
		mgr, store, _ := newChatManager(hibernator)
		mgr.clock = func() time.Time { return now }
		seedChatResumeSession(store, domain.ActivityIdle)
		rec := store.sessions["mer-1"]
		rec.Activity.LastActivityAt = now
		store.sessions[rec.ID] = rec
		var hooked []domain.SessionID
		mgr.SetBeforeHibernate(func(_ context.Context, id domain.SessionID) (bool, error) {
			hooked = append(hooked, id)
			return compacted, tc.err
		})
		if err := mgr.HibernateIdleChats(context.Background()); err != nil {
			t.Fatal(err)
		}
		if len(hooked) != 1 || hooked[0] != rec.ID {
			t.Fatalf("hook calls = %v, want %s", hooked, rec.ID)
		}
		if slept := len(hibernator.calls) == 1; slept == compacted {
			t.Fatalf("compacted=%v: hibernated %v", compacted, hibernator.calls)
		}
	}
}
