package usage

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/lifecycle"
	"tallpine.eu/tallpine/backend/internal/pricing"
	"tallpine.eu/tallpine/backend/internal/storage/sqlite"
	"tallpine.eu/tallpine/backend/internal/storage/sqlite/sqlitetest"
	"tallpine.eu/tallpine/backend/internal/testenv"
)

func TestCollectorRegistersFinalizesAndReactivatesSource(t *testing.T) {
	store := collectorTestStore(t)
	session := collectorTestSession(t, store, domain.HarnessCodex, "native-1", false)
	root := filepath.Join(t.TempDir(), "sessions")
	path := filepath.Join(root, "2026", "07", "27", "rollout-native-1.jsonl")
	mustNoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	mustNoError(t, os.WriteFile(path, []byte(codexSessionMetaFixture(t, "native-1", "")), 0o600))
	wakes := 0
	collector := NewCollector(store, SourceRoots{CodexSessions: root}, func(bool) { wakes++ })
	now := time.Unix(1700000000, 0).UTC()
	collector.now = func() time.Time { return now }

	err := collector.RecordHook(context.Background(), session.ID, HookSignal{
		Harness:         domain.HarnessCodex,
		ProviderHint:    " openai ",
		Event:           "session-start",
		NativeSessionID: "native-1",
		TranscriptPath:  path,
		ModelID:         "gpt-5.6",
	})
	if err != nil {
		t.Fatalf("record start: %v", err)
	}
	bindings, err := store.ListUsageBindingsForSession(context.Background(), session.ID)
	if err != nil || len(bindings) != 1 {
		t.Fatalf("bindings=%+v err=%v", bindings, err)
	}
	sources, err := store.ListUsageSourcesForBinding(context.Background(), bindings[0].ID)
	if err != nil || len(sources) != 1 {
		t.Fatalf("sources=%+v err=%v", sources, err)
	}
	if bindings[0].State != domain.UsageBindingActive || bindings[0].InitialModelID != "gpt-5.6" || bindings[0].ProviderHint != "" ||
		sources[0].State != domain.UsageSourceActive || wakes == 0 {
		t.Fatalf("registered binding=%+v source=%+v wakes=%d", bindings[0], sources[0], wakes)
	}

}

func TestCollectorPersistsOnlyCanonicalClaudeProviderHints(t *testing.T) {
	tests := []struct {
		name    string
		harness domain.AgentHarness
		raw     string
		want    string
	}{
		{name: "canonical anthropic", harness: domain.HarnessClaudeCode, raw: "anthropic", want: "anthropic"},
		{name: "trimmed canonical zai alias", harness: domain.HarnessClaudeCode, raw: " Z.AI ", want: "zai"},
		{name: "canonical bedrock", harness: domain.HarnessClaudeCode, raw: "bedrock", want: "bedrock"},
		{name: "canonical vertex", harness: domain.HarnessClaudeCode, raw: "VERTEX_AI", want: "vertex_ai"},
		{name: "custom provider", harness: domain.HarnessClaudeCode, raw: "custom-provider"},
		{name: "credential", harness: domain.HarnessClaudeCode, raw: "sk-secret-credential"},
		{name: "url", harness: domain.HarnessClaudeCode, raw: "https://api.z.ai/v1?key=secret"},
		{name: "codex hint", harness: domain.HarnessCodex, raw: "openai"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			store := collectorTestStore(t)
			const nativeID = "native-provider-hint"
			session := collectorTestSession(t, store, test.harness, nativeID, false)
			signal := HookSignal{
				Harness:         test.harness,
				Event:           "session-start",
				NativeSessionID: nativeID,
				ModelID:         "source-model",
				ProviderHint:    test.raw,
			}
			roots := SourceRoots{}
			if test.harness == domain.HarnessCodex {
				root := filepath.Join(t.TempDir(), "sessions")
				path := filepath.Join(root, "rollout-native-provider-hint.jsonl")
				writeUsageFixture(t, path, codexSessionMetaFixture(t, nativeID, ""))
				roots.CodexSessions = root
				signal.TranscriptPath = path
			}
			collector := NewCollector(store, roots, nil)
			if err := collector.RecordHook(context.Background(), session.ID, signal); err != nil {
				t.Fatalf("record hook: %v", err)
			}
			bindings, err := store.ListUsageBindingsForSession(context.Background(), session.ID)
			if err != nil || len(bindings) != 1 {
				t.Fatalf("bindings=%+v err=%v", bindings, err)
			}
			if bindings[0].ProviderHint != test.want {
				t.Fatalf("persisted provider hint = %q, want %q", bindings[0].ProviderHint, test.want)
			}
		})
	}
}

// Break caught: a Claude binding that predates its first hook holds events that
// can never be attributed, because a Claude transcript names no provider. The
// hook's route hint is the only evidence, and it arrives long after those events
// were stored — so the moment it lands has to reopen historical repair, or the
// session stays unpriced until the next daemon start.
func TestCollectorReopensHistoricalRepairWhenAClaudeRouteFirstArrives(t *testing.T) {
	store := collectorTestStore(t)
	const nativeID = "native-late-route"
	session := collectorTestSession(t, store, domain.HarnessClaudeCode, nativeID, false)
	collector := NewCollector(store, SourceRoots{}, nil)
	resolved := 0
	collector.OnRouteResolved(func() { resolved++ })

	hook := func(hint string) {
		t.Helper()
		if err := collector.RecordHook(context.Background(), session.ID, HookSignal{
			Harness:         domain.HarnessClaudeCode,
			Event:           "session-start",
			NativeSessionID: nativeID,
			ModelID:         "claude-test",
			ProviderHint:    hint,
		}); err != nil {
			t.Fatalf("record hook: %v", err)
		}
	}

	// A binding created without a route has no history to reopen yet.
	hook("")
	if resolved != 0 {
		t.Fatalf("route resolutions = %d after the first routeless hook, want 0", resolved)
	}

	hook("anthropic")
	if resolved != 1 {
		t.Fatalf("route resolutions = %d once the route arrives, want 1", resolved)
	}

	// Every later hook repeats the same route. Reopening repair on each one
	// would rescan every legacy source on every turn.
	hook("anthropic")
	if resolved != 1 {
		t.Fatalf("route resolutions = %d after a repeat route, want it to stay 1", resolved)
	}
}

// Break caught: the first hook can prove that a custom Claude route exists
// without naming it. When a later hook identifies that route, treating the
// non-empty "unidentified" sentinel as already resolved leaves the historical
// events on their inferred or unavailable price until the next daemon start.
func TestCollectorReopensHistoricalRepairWhenAClaudeRouteBecomesIdentified(t *testing.T) {
	store := collectorTestStore(t)
	const nativeID = "native-identified-route"
	session := collectorTestSession(t, store, domain.HarnessClaudeCode, nativeID, false)
	collector := NewCollector(store, SourceRoots{}, nil)
	resolved := 0
	collector.OnRouteResolved(func() { resolved++ })

	hook := func(hint string) {
		t.Helper()
		if err := collector.RecordHook(context.Background(), session.ID, HookSignal{
			Harness:         domain.HarnessClaudeCode,
			Event:           "session-start",
			NativeSessionID: nativeID,
			ModelID:         "claude-test",
			ProviderHint:    hint,
		}); err != nil {
			t.Fatalf("record hook: %v", err)
		}
	}

	hook(pricing.UnidentifiedBillingRoute)
	if resolved != 0 {
		t.Fatalf("route resolutions = %d after the unidentified route, want 0", resolved)
	}

	hook("anthropic")
	if resolved != 1 {
		t.Fatalf("route resolutions = %d once the route is identified, want 1", resolved)
	}

	hook("anthropic")
	if resolved != 1 {
		t.Fatalf("route resolutions = %d after a repeat route, want it to stay 1", resolved)
	}
}

type delayedFinalizeStore struct {
	collectorStore
	entered chan<- struct{}
	release <-chan struct{}
}

func (s *delayedFinalizeStore) FinalizeUsageBindingsForSessionLaunch(
	ctx context.Context,
	sessionID domain.SessionID,
	expectedLaunchID string,
	expectedSessionRevision int64,
	at time.Time,
) ([]domain.UsageBindingRecord, error) {
	close(s.entered)
	<-s.release
	return s.collectorStore.FinalizeUsageBindingsForSessionLaunch(
		ctx,
		sessionID,
		expectedLaunchID,
		expectedSessionRevision,
		at,
	)
}

type blockedAfterFinalizeStore struct {
	collectorStore
	finalized chan<- struct{}
	release   <-chan struct{}
}

func (s *blockedAfterFinalizeStore) FinalizeUsageBindingsForSessionLaunch(
	ctx context.Context,
	sessionID domain.SessionID,
	expectedLaunchID string,
	expectedSessionRevision int64,
	at time.Time,
) ([]domain.UsageBindingRecord, error) {
	bindings, err := s.collectorStore.FinalizeUsageBindingsForSessionLaunch(
		ctx,
		sessionID,
		expectedLaunchID,
		expectedSessionRevision,
		at,
	)
	if err != nil {
		return nil, err
	}
	close(s.finalized)
	<-s.release
	return bindings, nil
}

type blockedBeforeCollectorFinalizer struct {
	collector *Collector
	entered   chan<- struct{}
	release   <-chan struct{}
}

func (f *blockedBeforeCollectorFinalizer) FinalizeSession(
	ctx context.Context,
	sessionID domain.SessionID,
	expectedLaunchID string,
	expectedSessionRevision int64,
) error {
	close(f.entered)
	<-f.release
	return f.collector.FinalizeSession(ctx, sessionID, expectedLaunchID, expectedSessionRevision)
}

func TestCollectorRegistersChatUsageWhenLifecycleMarksControllerSpawned(t *testing.T) {
	store := collectorTestStore(t)
	session := collectorTestChatSession(t, store, domain.HarnessCodex, "", false)

	root := filepath.Join(t.TempDir(), "sessions")
	path := filepath.Join(root, "2026", "08", "18", "rollout-native-chat.jsonl")
	writeUsageFixture(t, path, codexSessionMetaFixture(t, "native-chat", ""))
	collector := NewCollector(store, SourceRoots{CodexSessions: root}, nil)
	manager := lifecycle.New(store, nil)
	manager.SetUsageFinalizer(collector)

	mustNoError(t, manager.MarkSpawned(context.Background(), session.ID, domain.SessionMetadata{
		ProviderConversationID: "native-chat",
	}))
	bindings, err := store.ListUsageBindingsForSession(context.Background(), session.ID)
	if err != nil || len(bindings) != 1 {
		t.Fatalf("chat usage bindings=%+v err=%v, want one binding for the provider conversation", bindings, err)
	}
	if bindings[0].NativeRootID != "native-chat" || bindings[0].State != domain.UsageBindingActive {
		t.Fatalf("chat usage binding=%+v, want active native-chat binding", bindings[0])
	}
	sources, err := store.ListUsageSourcesForBinding(context.Background(), bindings[0].ID)
	if err != nil || len(sources) != 1 {
		t.Fatalf("chat usage sources=%+v err=%v, want the provider rollout", sources, err)
	}
	wantPath := canonicalUsagePath(t, path)
	if sources[0].ArtifactPath != wantPath {
		t.Fatalf("chat usage source path=%q, want %q", sources[0].ArtifactPath, wantPath)
	}
}

func TestCollectorHookLifecycleTransitions(t *testing.T) {
	complete, active := domain.UsageSourceComplete, domain.UsageSourceActive
	tests := []struct {
		name, event, hookLaunch string
		activity                domain.ActivityState
		binding                 domain.UsageBindingState
		wantBinding             domain.UsageBindingState
		wantSource              *domain.UsageSourceState
	}{
		{"current activity reactivates", "post-tool-use", "launch-current", domain.ActivityIdle, domain.UsageBindingFinalizing, domain.UsageBindingActive, &active},
		{"terminal event finalizes", "process-exited", "launch-current", domain.ActivityIdle, domain.UsageBindingActive, domain.UsageBindingFinalizing, nil},
		{"exited session ignores activity", "post-tool-use", "launch-current", domain.ActivityExited, domain.UsageBindingFinalizing, domain.UsageBindingFinalizing, &complete},
		{"stale launch ignores activity", "post-tool-use", "launch-stale", domain.ActivityIdle, domain.UsageBindingFinalizing, domain.UsageBindingFinalizing, &complete},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			store := collectorTestStore(t)
			nativeID := "native-lifecycle"
			session := collectorTestSessionWithActivity(t, store, domain.HarnessClaudeCode, nativeID, false, test.activity)
			session.Metadata.RuntimeLaunchID = "launch-current"
			mustNoError(t, store.UpdateSession(context.Background(), session))
			now := time.Now().UTC()
			binding := seedCollectorUsageBinding(t, store, session, nativeID, test.binding, now, "")
			source, err := store.InsertUsageSource(context.Background(), domain.UsageSourceRecord{
				BindingID: binding.ID, Kind: domain.UsageSourceClaudeMain, NativeSessionID: nativeID,
				ArtifactPath: "/tmp/native-lifecycle.jsonl", FileIdentity: nativeID,
				State: domain.UsageSourceComplete, UpdatedAt: now,
			})
			mustNoError(t, err)

			collector := NewCollector(store, SourceRoots{}, nil)
			mustNoError(t, collector.RecordHook(context.Background(), session.ID, HookSignal{
				Event: test.event, LaunchID: test.hookLaunch, NativeSessionID: nativeID,
			}))
			got, ok, err := store.GetUsageBinding(context.Background(), session.ID, session.Harness, nativeID)
			if err != nil || !ok || got.State != test.wantBinding {
				t.Fatalf("binding = %+v, ok=%v err=%v; want %s", got, ok, err, test.wantBinding)
			}
			if test.wantSource != nil {
				got, ok, err := store.GetUsageSourceForIngestion(context.Background(), source.ID)
				if err != nil || !ok || got.Source.State != *test.wantSource {
					t.Fatalf("source = %+v, ok=%v err=%v; want %s", got.Source, ok, err, *test.wantSource)
				}
			}
		})
	}
}

func TestCollectorIgnoresIneligibleHooks(t *testing.T) {
	tests := []struct {
		name, event string
		harness     domain.AgentHarness
		activity    domain.ActivityState
		terminated  bool
		withPath    bool
	}{
		{"terminated session", "process-exited", domain.HarnessClaudeCode, domain.ActivityIdle, true, true},
		{"terminal recovery without source", "process-exited", domain.HarnessClaudeCode, domain.ActivityExited, false, false},
		{"unsupported harness", "post-tool-use", domain.AgentHarness("aider"), domain.ActivityIdle, false, false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			store := collectorTestStore(t)
			session := collectorTestSessionWithActivity(t, store, test.harness, "native-ignored", test.terminated, test.activity)
			session.Metadata.RuntimeLaunchID = "launch-current"
			mustNoError(t, store.UpdateSession(context.Background(), session))
			signal := HookSignal{Event: test.event, LaunchID: "launch-current", NativeSessionID: "native-ignored"}
			roots := SourceRoots{}
			if test.withPath {
				roots.ClaudeProjects = filepath.Join(t.TempDir(), "projects")
				signal.TranscriptPath = filepath.Join(roots.ClaudeProjects, "workspace", "native-ignored.jsonl")
				writeUsageFixture(t, signal.TranscriptPath, "{}\n")
			}
			mustNoError(t, NewCollector(store, roots, nil).RecordHook(context.Background(), session.ID, signal))
			bindings, err := store.ListUsageBindingsForSession(context.Background(), session.ID)
			if err != nil || len(bindings) != 0 {
				t.Fatalf("bindings = %+v, err=%v; want none", bindings, err)
			}
		})
	}
}

func TestCollectorTerminalRecoveryRegistersProvidedOrDiscoveredSource(t *testing.T) {
	for _, tt := range []struct {
		name     string
		provided bool
	}{
		{name: "provided", provided: true},
		{name: "discovered"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			store := collectorTestStore(t)
			session := collectorTestSessionWithActivity(
				t,
				store,
				domain.HarnessClaudeCode,
				"native-recovery",
				false,
				domain.ActivityExited,
			)
			session.Metadata.RuntimeLaunchID = "launch-current"
			mustNoError(t, store.UpdateSession(context.Background(), session))
			root := filepath.Join(t.TempDir(), "projects")
			path := filepath.Join(root, "workspace", "native-recovery.jsonl")
			writeUsageFixture(t, path, "{}\n")
			signal := HookSignal{
				Event:           "process-exited",
				LaunchID:        "launch-current",
				NativeSessionID: "native-recovery",
			}
			if tt.provided {
				signal.TranscriptPath = path
			}

			collector := NewCollector(store, SourceRoots{ClaudeProjects: root}, nil)
			mustNoError(t, collector.RecordHook(context.Background(), session.ID, signal))
			bindings, err := store.ListUsageBindingsForSession(context.Background(), session.ID)
			if err != nil || len(bindings) != 1 {
				t.Fatalf("terminal recovery bindings=%+v err=%v", bindings, err)
			}
			sources, err := store.ListUsageSourcesForBinding(context.Background(), bindings[0].ID)
			if err != nil || len(sources) != 1 {
				t.Fatalf("terminal recovery sources=%+v err=%v", sources, err)
			}
			if bindings[0].State != domain.UsageBindingFinalizing || sources[0].ArtifactPath != canonicalUsagePath(t, path) {
				t.Fatalf("terminal recovery binding/source=%+v/%+v", bindings[0], sources[0])
			}
		})
	}
}

func TestCollectorIgnoresUsageSignalFromStaleRuntimeLaunch(t *testing.T) {
	store := collectorTestStore(t)
	now := time.Now().UTC()
	session, err := store.CreateSession(context.Background(), domain.SessionRecord{
		ProjectID: "usage-test",
		Kind:      domain.KindWorker,
		Harness:   domain.HarnessCodex,
		Activity:  domain.Activity{State: domain.ActivityIdle, LastActivityAt: now},
		Metadata: domain.SessionMetadata{
			AgentSessionID:  "native-fenced",
			RuntimeLaunchID: "launch-current",
		},
		CreatedAt: now,
		UpdatedAt: now,
	})
	mustNoError(t, err)
	root := filepath.Join(t.TempDir(), "sessions")
	path := filepath.Join(root, "2026", "07", "28", "rollout-native-fenced.jsonl")
	writeUsageFixture(t, path, codexSessionMetaFixture(t, "native-fenced", ""))
	collector := NewCollector(store, SourceRoots{CodexSessions: root}, nil)

	if err := collector.RecordHook(context.Background(), session.ID, HookSignal{
		Harness:         domain.HarnessCodex,
		Event:           "session-start",
		LaunchID:        "launch-current",
		NativeSessionID: "native-fenced",
		TranscriptPath:  path,
	}); err != nil {
		t.Fatal(err)
	}
	if err := collector.RecordHook(context.Background(), session.ID, HookSignal{
		Event:    "process-exited",
		LaunchID: "launch-old",
	}); err != nil {
		t.Fatal(err)
	}

	bindings, err := store.ListUsageBindingsForSession(context.Background(), session.ID)
	if err != nil || len(bindings) != 1 {
		t.Fatalf("bindings=%+v err=%v", bindings, err)
	}
	if bindings[0].State != domain.UsageBindingActive {
		t.Fatalf("stale launch finalized usage binding: %+v", bindings[0])
	}
}

func TestCodexSessionMetaMatchesLargeRollout(t *testing.T) {
	path := filepath.Join(t.TempDir(), "rollout-large.jsonl")
	content := codexSessionMetaFixture(t, "native-large", "") + strings.Repeat(`{"type":"event_msg"}`+"\n", 5000)
	writeUsageFixture(t, path, content)
	if !codexSessionMetaMatches(path, "native-large", "") {
		t.Fatal("valid first session_meta record was rejected because later rollout content exceeded the read bound")
	}
}

func TestCodexSessionMetaMatchesLargeFirstRecord(t *testing.T) {
	path := filepath.Join(t.TempDir(), "rollout-large-meta.jsonl")
	line, err := json.Marshal(map[string]any{
		"type": "session_meta",
		"payload": map[string]any{
			"id":             "native-large-meta",
			"model_provider": "openai",
			"base_instructions": map[string]any{
				"text": strings.Repeat("x", 96<<10),
			},
		},
	})
	mustNoError(t, err)
	writeUsageFixture(t, path, string(line)+"\n")

	if !codexSessionMetaMatches(path, "native-large-meta", "") {
		t.Fatal("valid session_meta record with a switch-sized system prompt was rejected")
	}
}

func TestDiscoverCodexPathRequiresConfiguredRoots(t *testing.T) {
	const nativeID = "11111111-1111-4111-8111-111111111111"
	t.Chdir(t.TempDir())
	path := filepath.Join("2026", "07", "28", "rollout-"+nativeID+".jsonl")
	writeUsageFixture(t, path, codexSessionMetaFixture(t, nativeID, ""))

	collector := NewCollector(collectorTestStore(t), SourceRoots{}, nil)
	got, err := collector.discoverCodexPath(context.Background(), nativeID, "")
	mustNoError(t, err)
	if got != "" {
		t.Fatalf("unconfigured Codex roots discovered %q", got)
	}
}

func TestSourceKindForHarness(t *testing.T) {
	tests := []struct {
		harness domain.AgentHarness
		want    domain.UsageSourceKind
		ok      bool
	}{
		{harness: domain.HarnessClaudeCode, want: domain.UsageSourceClaudeMain, ok: true},
		{harness: domain.HarnessCodex, want: domain.UsageSourceCodexRollout, ok: true},
		{harness: domain.AgentHarness("aider"), ok: false},
	}
	for _, tt := range tests {
		got, ok := sourceKindForHarness(tt.harness)
		if got != tt.want || ok != tt.ok {
			t.Fatalf("sourceKindForHarness(%q) = %q, %v; want %q, %v", tt.harness, got, ok, tt.want, tt.ok)
		}
	}
}

func TestDiscoverClaudePathRejectsGlobMetadata(t *testing.T) {
	root := t.TempDir()
	writeUsageFixture(t, filepath.Join(root, "project", "native-session.jsonl"), "{}\n")
	collector := NewCollector(collectorTestStore(t), SourceRoots{ClaudeProjects: root}, nil)

	path, err := collector.discoverPath(context.Background(), domain.HarnessClaudeCode, "*")
	mustNoError(t, err)
	if path != "" {
		t.Fatalf("invalid Claude native ID discovered %q", path)
	}
}

func TestReconcileCodexRootAcceptsScalarSourceMetadata(t *testing.T) {
	const nativeID = "11111111-1111-4111-8111-111111111111"
	store := collectorTestStore(t)
	session := collectorTestSession(t, store, domain.HarnessCodex, nativeID, false)
	root := filepath.Join(t.TempDir(), "sessions")
	path := filepath.Join(root, "2026", "08", "02", "rollout-"+nativeID+".jsonl")
	writeUsageFixture(t, path, `{"type":"session_meta","payload":{"id":"`+nativeID+`","source":"cli"}}`+"\n")
	now := time.Now().UTC()
	binding := seedCollectorUsageBinding(
		t, store, session, nativeID, domain.UsageBindingActive, now, domain.UsageErrorSourceDiscoveryPending,
	)

	collector := NewCollector(store, SourceRoots{CodexSessions: root}, nil)
	mustNoError(t, collector.ReconcileSources(context.Background(), 8), "reconcile scalar-source rollout")

	got, ok, err := store.GetUsageBinding(context.Background(), session.ID, session.Harness, nativeID)
	if err != nil || !ok {
		t.Fatalf("get reconciled binding: ok=%v err=%v", ok, err)
	}
	if got.LastErrorCode != "" {
		t.Fatalf("binding error = %q, want cleared", got.LastErrorCode)
	}
	sources, err := store.ListUsageSourcesForBinding(context.Background(), binding.ID)
	if err != nil || len(sources) != 1 {
		t.Fatalf("sources = %+v, err=%v; want one registered rollout", sources, err)
	}
}

func TestSourceIdentityChangesWhenFileIsReplacedWithSameFirstRecord(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "session.jsonl")
	previous := filepath.Join(root, "previous.jsonl")
	content := []byte(`{"type":"session_meta","payload":{"id":"same"}}` + "\n")
	mustNoError(t, os.WriteFile(path, content, 0o600))
	first, err := SourceIdentity(context.Background(), path)
	mustNoError(t, err)
	mustNoError(t, os.Rename(path, previous))
	mustNoError(t, os.WriteFile(path, content, 0o600))
	second, err := SourceIdentity(context.Background(), path)
	mustNoError(t, err)
	if first == second {
		t.Fatalf("replacement identity = %q, want a new file generation", second)
	}
}

func TestSourceIdentityDoesNotChangeAsFirstRecordIsWritten(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "session.jsonl")
	mustNoError(t, os.WriteFile(path, nil, 0o600))
	emptyIdentity, err := SourceIdentity(context.Background(), path)
	mustNoError(t, err)
	mustNoError(t, os.WriteFile(path, []byte(`{"type":"session_meta"}`+"\n"), 0o600))
	writtenIdentity, err := SourceIdentity(context.Background(), path)
	mustNoError(t, err)
	if emptyIdentity != writtenIdentity {
		t.Fatalf("identity changed while first record was written: %q != %q", emptyIdentity, writtenIdentity)
	}
}

func collectorTestStore(t *testing.T) *sqlite.Store {
	t.Helper()
	store, err := sqlitetest.Open(t.TempDir())
	mustNoError(t, err)
	t.Cleanup(func() { _ = store.Close() })
	if err := store.UpsertProject(context.Background(), domain.ProjectRecord{
		ID:           "usage-test",
		Path:         t.TempDir(),
		RegisteredAt: time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}
	return store
}

func seedCollectorUsageBinding(
	t *testing.T,
	store *sqlite.Store,
	session domain.SessionRecord,
	nativeRootID string,
	state domain.UsageBindingState,
	at time.Time,
	lastErrorCode string,
) domain.UsageBindingRecord {
	t.Helper()
	binding, err := store.UpsertUsageBinding(context.Background(), domain.UsageBindingRecord{
		SessionID:     session.ID,
		Harness:       session.Harness,
		NativeRootID:  nativeRootID,
		State:         state,
		LastErrorCode: lastErrorCode,
		UpdatedAt:     at,
	})
	mustNoError(t, err)
	return binding
}

func collectorTestSession(t *testing.T, store *sqlite.Store, harness domain.AgentHarness, nativeID string, terminated bool) domain.SessionRecord {
	return collectorTestSessionWithActivity(t, store, harness, nativeID, terminated, domain.ActivityIdle)
}

func collectorTestChatSession(
	t *testing.T,
	store *sqlite.Store,
	harness domain.AgentHarness,
	providerConversationID string,
	terminated bool,
) domain.SessionRecord {
	t.Helper()
	now := time.Now().UTC()
	session, err := store.CreateSession(context.Background(), domain.SessionRecord{
		ProjectID:    "usage-test",
		Kind:         domain.KindWorker,
		Harness:      harness,
		Mode:         domain.SessionModeChat,
		Activity:     domain.Activity{State: domain.ActivityIdle, LastActivityAt: now},
		IsTerminated: terminated,
		Metadata: domain.SessionMetadata{
			ProviderConversationID: providerConversationID,
		},
		CreatedAt: now,
		UpdatedAt: now,
	})
	mustNoError(t, err)
	return session
}

func collectorTestSessionWithActivity(
	t *testing.T,
	store *sqlite.Store,
	harness domain.AgentHarness,
	nativeID string,
	terminated bool,
	activity domain.ActivityState,
) domain.SessionRecord {
	t.Helper()
	now := time.Now().UTC()
	session, err := store.CreateSession(context.Background(), domain.SessionRecord{
		ProjectID:    "usage-test",
		Kind:         domain.KindWorker,
		Harness:      harness,
		Activity:     domain.Activity{State: activity, LastActivityAt: now},
		IsTerminated: terminated,
		Metadata: domain.SessionMetadata{
			AgentSessionID: nativeID,
		},
		CreatedAt: now,
		UpdatedAt: now,
	})
	mustNoError(t, err)
	return session
}

func writeUsageFixture(t *testing.T, path, content string) {
	t.Helper()
	mustNoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	mustNoError(t, os.WriteFile(path, []byte(content), 0o600))
}

func codexSessionMetaFixture(t *testing.T, id, parentID string) string {
	t.Helper()
	payload := map[string]any{"id": id, "model_provider": "openai"}
	if parentID != "" {
		payload["source"] = map[string]any{
			"subagent": map[string]any{
				"thread_spawn": map[string]any{"parent_thread_id": parentID},
			},
		}
	}
	line, err := json.Marshal(map[string]any{"type": "session_meta", "payload": payload})
	mustNoError(t, err)
	return string(line) + "\n"
}

func canonicalUsagePath(t *testing.T, path string) string {
	t.Helper()
	resolved, err := filepath.EvalSymlinks(path)
	mustNoError(t, err)
	return resolved
}

var mustNoError = testenv.MustNoError
