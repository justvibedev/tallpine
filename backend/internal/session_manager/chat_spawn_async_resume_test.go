package sessionmanager

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
	browsersvc "tallpine.eu/tallpine/backend/internal/service/browser"
)

func TestResumeFailedAsyncChatSpawnRetriesSameSessionAndQueue(t *testing.T) {
	t.Parallel()

	testResumeFailedAsyncChatSpawn(t, domain.KindWorker)
}

func TestResumeFailedAsyncChatSpawnPreservesResolvedEffort(t *testing.T) {
	t.Parallel()

	for _, selection := range []struct {
		name          string
		effort        string
		projectEffort string
		wantEffort    string
	}{
		{name: "high", effort: "high", wantEffort: "high"},
		{name: "extra_high", effort: "xhigh", wantEffort: "xhigh"},
		{name: "omitted_without_project_default"},
		{name: "omitted_with_project_default", projectEffort: "medium", wantEffort: "medium"},
	} {
		for _, projectDefault := range []struct {
			name   string
			change bool
		}{
			{name: "unchanged_defaults"},
			{name: "changed_defaults", change: true},
		} {
			t.Run(selection.name+"/"+projectDefault.name, func(t *testing.T) {
				launcher := &recordingLauncher{}
				m, st, _ := newChatManager(launcher)
				m.dataDir = t.TempDir()
				m.browserCapabilities = browsersvc.NewAuthority()
				m.modelCatalog = tuningCatalog{catalog: ports.AgentModelCatalog{Models: []ports.AgentModelInfo{
					{ID: "gpt-test", Efforts: []string{"low", "medium", "high", "xhigh"}},
				}}}
				deferred := deferredBackground(m)
				ws := m.workspace.(*fakeWorkspace)
				ws.createErr = errors.New("temporary git failure")
				project := st.projects[string(chatTestProject)]
				project.Config.AgentConfig.Effort = selection.projectEffort
				project.Config.Worker.Harness = domain.HarnessCodex
				st.projects[string(chatTestProject)] = project
				cfg := asyncChatSpawnConfig("do the thing")
				cfg.AgentConfig = ports.AgentConfig{Model: "gpt-test", Effort: selection.effort}
				cfg.EffortOverride = selection.effort != ""
				rec, _, _, err := m.Spawn(context.Background(), cfg)
				if err != nil {
					t.Fatal(err)
				}
				(*deferred)[0]()
				failed := st.sessions[rec.ID]
				if failed.ProvisionState != domain.SessionProvisionFailed {
					t.Fatalf("initial provision state = %q, want failed", failed.ProvisionState)
				}
				if failed.Metadata.Effort != selection.wantEffort {
					t.Fatalf("saved effort = %q, want %q", failed.Metadata.Effort, selection.wantEffort)
				}

				if projectDefault.change {
					project.Config.AgentConfig.Effort = "low"
					project.Config.Worker.Harness = domain.HarnessCodex
					st.projects[string(chatTestProject)] = project
				}
				ws.createErr = nil
				retried, err := m.ResumeAgentWithMode(context.Background(), rec.ID)
				if err != nil {
					t.Fatalf("retry failed start: %v", err)
				}
				if retried.Session.ID != rec.ID || len(*deferred) != 2 {
					t.Fatal("retry did not reuse the failed session with one background start")
				}
				(*deferred)[1]()
				if len(launcher.started) != 1 {
					t.Fatalf("controllers started = %d, want 1", len(launcher.started))
				}
				if got := launcher.started[0]; got.Model != "gpt-test" || got.Effort != selection.wantEffort {
					t.Fatalf("retried model/effort = %q/%q, want gpt-test/%q", got.Model, got.Effort, selection.wantEffort)
				}
				ready := st.sessions[rec.ID]
				if ready.ProvisionState != domain.SessionProvisionReady || ready.Metadata.Effort != selection.wantEffort {
					t.Fatalf("retry state/effort = %q/%q, want ready/%q", ready.ProvisionState, ready.Metadata.Effort, selection.wantEffort)
				}
				if len(launcher.queued) != 1 || len(launcher.drained) != 1 {
					t.Fatalf("prompts queued = %d, queues drained = %d, want 1 each", len(launcher.queued), len(launcher.drained))
				}
			})
		}
	}
}

func TestResumeFailedAsyncChatSpawnRevalidatesSavedTuning(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name         string
		model        string
		chatModel    string
		catalogDrift bool
		catalogError bool
		wantModel    string
		wantEffort   string
	}{
		{name: "empty_saved_model_ignores_changed_project_model", model: "", wantEffort: "xhigh"},
		{name: "provider_default_capabilities_changed", model: "", catalogDrift: true},
		{name: "empty_saved_model_then_chat_model_lacks_effort", model: "", chatModel: "small", wantModel: "small"},
		{name: "empty_saved_model_then_chat_model_supports_effort", model: "", chatModel: "large", wantModel: "large", wantEffort: "xhigh"},
		{name: "chat_model_lacks_saved_effort", model: "original", chatModel: "small", wantModel: "small"},
		{name: "chat_model_supports_saved_effort", model: "original", chatModel: "large", wantModel: "large", wantEffort: "xhigh"},
		{name: "saved_model_capabilities_changed", model: "original", catalogDrift: true, wantModel: "original"},
		{name: "catalog_unavailable", model: "original", catalogError: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			launcher := &recordingLauncher{}
			m, st, _ := newChatManager(launcher)
			m.dataDir = t.TempDir()
			m.browserCapabilities = browsersvc.NewAuthority()
			catalog := ports.AgentModelCatalog{Models: []ports.AgentModelInfo{
				{ID: "original", IsDefault: true, Efforts: []string{"high", "xhigh"}},
				{ID: "small", Efforts: []string{"low", "medium"}},
				{ID: "large", Efforts: []string{"high", "xhigh"}},
			}}
			m.modelCatalog = tuningCatalog{catalog: catalog}
			deferred := deferredBackground(m)
			ws := m.workspace.(*fakeWorkspace)
			ws.createErr = errors.New("temporary git failure")
			cfg := asyncChatSpawnConfig("do the thing")
			cfg.AgentConfig = ports.AgentConfig{Model: tc.model, Effort: "xhigh"}
			cfg.EffortOverride = true
			rec, _, _, err := m.Spawn(context.Background(), cfg)
			if err != nil {
				t.Fatal(err)
			}
			(*deferred)[0]()
			failed := st.sessions[rec.ID]
			if failed.ProvisionState != domain.SessionProvisionFailed || failed.Metadata.ProviderConversationID != "" {
				t.Fatalf("initial failure = %+v, want failed before provider start", failed)
			}
			if failed.Metadata.Model != tc.model || failed.Metadata.Effort != "xhigh" {
				t.Fatalf("saved model/effort = %q/%q, want %q/xhigh", failed.Metadata.Model, failed.Metadata.Effort, tc.model)
			}
			project := st.projects[string(chatTestProject)]
			project.Config.AgentConfig = domain.AgentConfig{Model: "small", Effort: "low"}
			st.projects[string(chatTestProject)] = project
			if tc.chatModel != "" {
				if err := m.PersistChatModel(context.Background(), rec.ID, tc.chatModel); err != nil {
					t.Fatal(err)
				}
				updated := st.sessions[rec.ID]
				if updated.Metadata.Model != tc.chatModel || updated.Metadata.Effort != "xhigh" {
					t.Fatalf("saved pair before Retry = %q/%q, want %q/xhigh", updated.Metadata.Model, updated.Metadata.Effort, tc.chatModel)
				}
			}
			if tc.catalogDrift {
				catalog.Models[0].Efforts = []string{"low", "medium"}
			}
			var refreshes []bool
			m.modelCatalog = refreshRecordingCatalog{saved: catalog, fresh: catalog, refreshes: &refreshes}
			if tc.catalogError {
				m.modelCatalog = tuningCatalog{err: errors.New("catalog offline")}
			}
			ws.createErr = nil
			_, err = m.ResumeAgentWithMode(context.Background(), rec.ID)
			if tc.catalogError {
				if !errors.Is(err, ports.ErrModelCapabilitiesUnavailable) || len(*deferred) != 1 || len(launcher.started) != 0 || st.sessions[rec.ID].ProvisionState != domain.SessionProvisionFailed {
					t.Fatalf("catalog error = %v, starts = %d, want early error preserving failed session", err, len(launcher.started))
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			(*deferred)[1]()
			if len(launcher.started) != 1 {
				t.Fatalf("controllers started = %d, want 1", len(launcher.started))
			}
			if got := launcher.started[0]; got.Model != tc.wantModel || got.Effort != tc.wantEffort {
				t.Fatalf("launch model/effort = %q/%q, want %q/%q", got.Model, got.Effort, tc.wantModel, tc.wantEffort)
			}
			ready := st.sessions[rec.ID]
			if ready.ProvisionState != domain.SessionProvisionReady || ready.Metadata.Model != tc.wantModel || ready.Metadata.Effort != tc.wantEffort {
				t.Fatalf("persisted retry = %+v, want ready with launched tuning", ready)
			}
			if len(refreshes) == 0 || (tc.catalogDrift && (len(refreshes) < 2 || !refreshes[1])) {
				t.Fatalf("catalog reads = %v, want validation and refresh on drift", refreshes)
			}
			if len(launcher.queued) != 1 || len(launcher.drained) != 1 {
				t.Fatalf("opening prompts = %d, drains = %d, want 1 each", len(launcher.queued), len(launcher.drained))
			}
		})
	}
}

func testResumeFailedAsyncChatSpawn(t *testing.T, kind domain.SessionKind) {
	launcher := &recordingLauncher{}
	m, st, _ := newChatManager(launcher)
	m.browserCapabilities = browsersvc.NewAuthority()
	deferred := deferredBackground(m)
	gate := &countingHarnessUseGate{}
	m.SetHarnessUseGate(gate)
	ws := m.workspace.(*fakeWorkspace)
	ws.createErr = errors.New("temporary git failure")
	cfg := asyncChatSpawnConfig("do the thing")
	cfg.Kind = kind
	if kind == domain.KindOrchestrator {
		cfg.RequestedMode = ""
	}
	rec, _, _, err := m.Spawn(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	(*deferred)[0]()
	if st.sessions[rec.ID].ProvisionState != domain.SessionProvisionFailed || st.sessions[rec.ID].IsTerminated {
		t.Fatal("initial start did not fail")
	}

	ws.createErr = nil
	retried, err := m.ResumeAgentWithMode(context.Background(), rec.ID)
	if err != nil {
		t.Fatalf("retry failed start: %v", err)
	}
	if retried.Session.ID != rec.ID || retried.Session.ProvisionState != domain.SessionProvisionProvisioning {
		t.Fatalf("retry result = %+v, want same provisioning session", retried.Session)
	}
	if gate.active != 1 {
		t.Fatalf("harness uses before retry background start = %d, want 1", gate.active)
	}
	if len(launcher.queued) != 1 {
		t.Fatalf("opening prompt queued %d times, want once", len(launcher.queued))
	}
	if _, err := m.ResumeAgentWithMode(context.Background(), rec.ID); !errors.Is(err, ErrResumeInProgress) {
		t.Fatalf("second resume during background retry = %v, want ErrResumeInProgress", err)
	}
	if len(*deferred) != 2 {
		t.Fatalf("background starts = %d, want only initial attempt and one retry", len(*deferred))
	}
	(*deferred)[1]()
	if gate.active != 0 {
		t.Fatalf("harness uses after retry background start = %d, want 0", gate.active)
	}
	if got := st.sessions[rec.ID].ProvisionState; got != domain.SessionProvisionReady {
		t.Fatalf("retry provision state = %q, want ready", got)
	}
	if len(launcher.started) != 1 || len(launcher.drained) != 1 {
		t.Fatalf("controllers started = %d, queues drained = %d", len(launcher.started), len(launcher.drained))
	}
}

func TestResumeCannotStartSecondControllerDuringInitialAsyncSpawn(t *testing.T) {
	t.Parallel()

	m, _, _ := newChatManager(&recordingLauncher{})
	m.browserCapabilities = browsersvc.NewAuthority()
	deferred := deferredBackground(m)
	rec, _, _, err := m.Spawn(context.Background(), asyncChatSpawnConfig("do the thing"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.ResumeAgentWithMode(context.Background(), rec.ID); !errors.Is(err, ErrResumeInProgress) {
		t.Fatalf("resume while initial start is provisioning = %v, want ErrResumeInProgress", err)
	}
	if len(*deferred) != 1 {
		t.Fatalf("background starts = %d, want only initial start", len(*deferred))
	}
	(*deferred)[0]()
}

func TestResumeFailedAsyncChatSpawnRetainsOpeningAttachments(t *testing.T) {
	t.Parallel()

	dataDir := t.TempDir()
	workspaceDir := t.TempDir()
	st := newFakeStore()
	st.projects[string(chatTestProject)] = domain.ProjectRecord{ID: string(chatTestProject), Config: testRoleAgents()}
	ws := &fakeWorkspace{path: workspaceDir, createErr: errors.New("temporary git failure")}
	m := New(Deps{
		Runtime: &fakeRuntime{}, Agents: fakeAgents{}, Workspace: ws, Store: st,
		Messenger: &fakeMessenger{}, Chat: &recordingLauncher{}, Lifecycle: &fakeLCM{store: st},
		DataDir: dataDir, LookPath: func(string) (string, error) { return "/bin/true", nil },
	})
	m.browserCapabilities = browsersvc.NewAuthority()
	deferred := deferredBackground(m)
	cfg := asyncChatSpawnConfig("look at this")
	cfg.Attachments = []ports.SpawnAttachment{{Ext: ".png", Data: []byte("image")}}
	rec, _, _, err := m.Spawn(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	(*deferred)[0]()
	if got := st.sessions[rec.ID].ProvisionState; got != domain.SessionProvisionFailed {
		t.Fatalf("first start state = %q, want failed", got)
	}
	ws.createErr = nil
	if _, err := m.ResumeAgentWithMode(context.Background(), rec.ID); err != nil {
		t.Fatal(err)
	}
	(*deferred)[1]()
	attachment := filepath.Join(workspaceDir, attachmentsDir, "attachment-1.png")
	if body, err := os.ReadFile(attachment); err != nil || string(body) != "image" {
		t.Fatalf("opening attachment after retry = %q, %v", body, err)
	}
}

func TestResumeFailedAsyncChatSpawnRetriesAttachmentProjection(t *testing.T) {
	t.Parallel()

	dataDir := t.TempDir()
	workspacePath := filepath.Join(t.TempDir(), "workspace")
	if err := os.WriteFile(workspacePath, []byte("not a directory"), 0o644); err != nil {
		t.Fatal(err)
	}
	st := newFakeStore()
	st.projects[string(chatTestProject)] = domain.ProjectRecord{ID: string(chatTestProject), Config: testRoleAgents()}
	ws := &fakeWorkspace{path: workspacePath}
	m := New(Deps{
		Runtime: &fakeRuntime{}, Agents: fakeAgents{}, Workspace: ws, Store: st,
		Messenger: &fakeMessenger{}, Chat: &recordingLauncher{}, Lifecycle: &fakeLCM{store: st},
		DataDir: dataDir, LookPath: func(string) (string, error) { return "/bin/true", nil },
	})
	m.browserCapabilities = browsersvc.NewAuthority()
	deferred := deferredBackground(m)
	cfg := asyncChatSpawnConfig("look at this")
	cfg.Attachments = []ports.SpawnAttachment{{Ext: ".png", Data: []byte("image")}}
	rec, _, _, err := m.Spawn(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	(*deferred)[0]()
	failed := st.sessions[rec.ID]
	if failed.ProvisionState != domain.SessionProvisionFailed || failed.Metadata.WorkspacePath != workspacePath {
		t.Fatalf("projection failure did not retain reusable workspace: %+v", failed)
	}
	if err := os.Remove(workspacePath); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(workspacePath, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := m.ResumeAgentWithMode(context.Background(), rec.ID); err != nil {
		t.Fatal(err)
	}
	(*deferred)[1]()
	attachment := filepath.Join(workspacePath, attachmentsDir, "attachment-1.png")
	if body, err := os.ReadFile(attachment); err != nil || string(body) != "image" {
		t.Fatalf("attachment after projection retry = %q, %v", body, err)
	}
}

func TestResumeFailedAsyncChatSpawnReusesPublishedWorkspace(t *testing.T) {
	t.Parallel()

	launcher := &recordingLauncher{}
	m, st, _ := newChatManager(launcher)
	m.browserCapabilities = browsersvc.NewAuthority()
	deferred := deferredBackground(m)
	workspacePath := t.TempDir()
	project := st.projects[string(chatTestProject)]
	project.Config.PostCreate = []string{"printf x >> provision-runs"}
	st.projects[string(chatTestProject)] = project
	if err := os.WriteFile(filepath.Join(workspacePath, "provision-runs"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	st.sessions["mer-1"] = domain.SessionRecord{
		ID: "mer-1", ProjectID: chatTestProject, Kind: domain.KindWorker,
		Harness: domain.HarnessCodex, Mode: domain.SessionModeChat,
		ProvisionState: domain.SessionProvisionFailed,
		Metadata:       domain.SessionMetadata{Branch: "tp/mer-1/root", WorkspacePath: workspacePath},
	}
	ws := m.workspace.(*fakeWorkspace)
	ws.createErr = errors.New("must not create another worktree")

	if _, err := m.ResumeAgentWithMode(context.Background(), "mer-1"); err != nil {
		t.Fatal(err)
	}
	(*deferred)[0]()
	if ws.createCount != 0 {
		t.Fatalf("workspace creates = %d, want reuse", ws.createCount)
	}
	if got := st.sessions["mer-1"].ProvisionState; got != domain.SessionProvisionReady {
		t.Fatalf("provision state = %q, want ready", got)
	}
	if body, err := os.ReadFile(filepath.Join(workspacePath, "provision-runs")); err != nil || string(body) != "x" {
		t.Fatalf("post-create ran again on published workspace: %q, %v", body, err)
	}
}

func TestResumeFailedAsyncChatSpawnAdoptsLiveController(t *testing.T) {
	t.Parallel()

	launcher := &recordingLauncher{live: true}
	m, st, _ := newChatManager(launcher)
	st.sessions["mer-1"] = domain.SessionRecord{
		ID: "mer-1", ProjectID: chatTestProject, Kind: domain.KindWorker,
		Harness: domain.HarnessCodex, Mode: domain.SessionModeChat,
		ProvisionState: domain.SessionProvisionFailed,
	}

	result, err := m.ResumeAgentWithMode(context.Background(), "mer-1")
	if err != nil {
		t.Fatal(err)
	}
	if result.Session.ProvisionState != domain.SessionProvisionReady || len(launcher.started) != 0 || len(launcher.drained) != 1 {
		t.Fatalf("adoption = %+v, controllers started = %d, queues drained = %d", result.Session, len(launcher.started), len(launcher.drained))
	}
	if len(result.Session.ProvisionSteps) != 1 || result.Session.ProvisionSteps[0].ID != domain.SessionProvisionStepAgent || result.Session.ProvisionSteps[0].Status != domain.SessionProvisionStepDone {
		t.Fatalf("retry steps = %+v, want completed agent step", result.Session.ProvisionSteps)
	}
}

func TestResumeFailedAsyncChatSpawnExistingConversationBypassesLaunchTuning(t *testing.T) {
	t.Parallel()

	launcher := &recordingLauncher{}
	m, st, _ := newChatManager(launcher)
	m.dataDir = t.TempDir()
	var catalogCalls int
	m.modelCatalog = tuningCatalog{err: errors.New("catalog offline"), calls: &catalogCalls}
	st.sessions["mer-1"] = domain.SessionRecord{
		ID: "mer-1", ProjectID: chatTestProject, Kind: domain.KindWorker,
		Harness: domain.HarnessCodex, Mode: domain.SessionModeChat,
		ProvisionState: domain.SessionProvisionFailed,
		Metadata: domain.SessionMetadata{
			WorkspacePath: t.TempDir(), Branch: "tp/mer-1",
			ProviderConversationID: "thread-existing", Model: "small", Effort: "xhigh",
		},
	}
	result, err := m.ResumeAgentWithMode(context.Background(), "mer-1")
	if err != nil {
		t.Fatal(err)
	}
	if result.Session.ProvisionState != domain.SessionProvisionReady || catalogCalls != 0 {
		t.Fatalf("existing conversation retry state = %q, catalog calls = %d, want ready without new-launch validation", result.Session.ProvisionState, catalogCalls)
	}
	if result.Session.Metadata.Effort != "xhigh" || len(launcher.started) != 1 || launcher.started[0].ProviderConversationID != "thread-existing" {
		t.Fatalf("retry did not resume the existing provider conversation: %+v", launcher.started)
	}
	if len(launcher.queued) != 0 || len(launcher.drained) != 1 {
		t.Fatalf("prompts queued = %d, queues drained = %d, want 0 and 1", len(launcher.queued), len(launcher.drained))
	}
}

func TestResumeFailedAsyncChatSpawnResetsChecklist(t *testing.T) {
	t.Parallel()

	for _, live := range []bool{false, true} {
		for _, failure := range []string{"", "drain", "ready"} {
			name := "provider/" + failure
			if live {
				name = "live/" + failure
			}
			t.Run(name, func(t *testing.T) {
				launcher := &recordingLauncher{live: live}
				if failure == "drain" {
					launcher.drainErr = errors.New("drain failed")
				}
				m, st, _ := newChatManager(launcher)
				if failure == "ready" {
					m.store = &failReadyProvisionStore{fakeStore: st}
				}
				st.sessions["mer-1"] = domain.SessionRecord{
					ID: "mer-1", ProjectID: chatTestProject, Kind: domain.KindWorker,
					Harness: domain.HarnessCodex, Mode: domain.SessionModeChat,
					ProvisionState: domain.SessionProvisionFailed,
					ProvisionSteps: []domain.SessionProvisionStep{{ID: domain.SessionProvisionStepWorktree, Status: domain.SessionProvisionStepDone}},
					Metadata:       domain.SessionMetadata{WorkspacePath: t.TempDir(), Branch: "tp/mer-1", ProviderConversationID: "thread-existing"},
				}
				result, err := m.ResumeAgentWithMode(context.Background(), "mer-1")
				stored := st.sessions["mer-1"]
				if len(stored.ProvisionSteps) != 1 || stored.ProvisionSteps[0].ID != domain.SessionProvisionStepAgent {
					t.Fatalf("retry retained stale checklist: %+v", stored.ProvisionSteps)
				}
				if failure != "" {
					if err == nil || stored.ProvisionState != domain.SessionProvisionFailed || runningProvisionStep(stored.ProvisionSteps) != domain.SessionProvisionStepAgent {
						t.Fatalf("failed retry = %+v, error = %v", stored, err)
					}
				} else if err != nil || result.Session.ProvisionState != domain.SessionProvisionReady || result.Session.ProvisionSteps[0].Status != domain.SessionProvisionStepDone {
					t.Fatalf("successful retry = %+v, error = %v", result.Session, err)
				}
			})
		}
	}
}

func TestCancelAsyncChatSpawnClearsStaleStartingState(t *testing.T) {
	t.Parallel()

	m, st, _ := newChatManager(&recordingLauncher{})
	st.sessions["mer-1"] = domain.SessionRecord{
		ID: "mer-1", ProvisionState: domain.SessionProvisionProvisioning,
	}
	if err := m.cancelAsyncChatSpawn(context.Background(), "mer-1"); err != nil {
		t.Fatal(err)
	}
	if got := st.sessions["mer-1"].ProvisionState; got != domain.SessionProvisionFailed {
		t.Fatalf("provision state = %q, want failed", got)
	}
}
