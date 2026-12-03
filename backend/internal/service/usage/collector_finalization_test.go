package usage

import (
	"context"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/lifecycle"
	"tallpine.eu/tallpine/backend/internal/ports"
)

func TestCollectorSerializesFinalizationAgainstEarlierHook(t *testing.T) {
	store := collectorTestStore(t)
	session := collectorTestSession(t, store, domain.HarnessCodex, "native-serialized", false)
	root := filepath.Join(t.TempDir(), "sessions")
	path := filepath.Join(root, "rollout-native-serialized.jsonl")
	writeUsageFixture(t, path, codexSessionMetaFixture(t, "native-serialized", ""))

	collector := NewCollector(store, SourceRoots{CodexSessions: root}, nil)
	now := time.Unix(1700000000, 0).UTC()
	entered := make(chan struct{})
	release := make(chan struct{})
	var first sync.Once
	collector.now = func() time.Time {
		block := false
		first.Do(func() {
			block = true
			close(entered)
		})
		if block {
			<-release
		}
		return now
	}

	ordinaryDone := make(chan error, 1)
	go func() {
		ordinaryDone <- collector.RecordHook(context.Background(), session.ID, HookSignal{
			Event:           "notification",
			NativeSessionID: "native-serialized",
			TranscriptPath:  path,
		})
	}()
	<-entered

	finalDone := make(chan error, 1)
	go func() {
		finalDone <- collector.RecordHook(context.Background(), session.ID, HookSignal{
			Event:           "process-exited",
			NativeSessionID: "native-serialized",
			TranscriptPath:  path,
		})
	}()
	close(release)
	mustNoError(t, <-ordinaryDone, "ordinary hook")
	mustNoError(t, <-finalDone, "final hook")

	binding, ok, err := store.GetUsageBinding(context.Background(), session.ID, session.Harness, "native-serialized")
	if err != nil || !ok {
		t.Fatalf("binding ok=%v err=%v", ok, err)
	}
	if binding.State != domain.UsageBindingFinalizing {
		t.Fatalf("binding state=%s, want finalizing", binding.State)
	}
}

func TestCollectorFinalizationSkipsRelaunchCommittedBeforeStorageFence(t *testing.T) {
	store := collectorTestStore(t)
	session := collectorTestSession(t, store, domain.HarnessCodex, "native-relaunched", false)
	session.Metadata.RuntimeLaunchID = "launch-old"
	mustNoError(t, store.UpdateSession(context.Background(), session))
	now := time.Unix(1700000000, 0).UTC()
	binding := seedCollectorUsageBinding(t, store, session, "native-relaunched", domain.UsageBindingActive, now, "")
	entered := make(chan struct{})
	release := make(chan struct{})
	collector := NewCollector(&delayedFinalizeStore{
		collectorStore: store,
		entered:        entered,
		release:        release,
	}, SourceRoots{}, nil)
	current, found, readErr := store.GetSession(context.Background(), session.ID)
	if readErr != nil || !found {
		t.Fatalf("reload session before finalization: %v %v", found, readErr)
	}
	session = current

	done := make(chan error, 1)
	go func() {
		done <- collector.FinalizeSession(context.Background(), session.ID, "launch-old", session.Revision)
	}()
	<-entered
	session.Metadata.RuntimeLaunchID = "launch-new"
	session.UpdatedAt = now.Add(time.Second)
	mustNoError(t, store.UpdateSession(context.Background(), session))
	close(release)
	mustNoError(t, <-done)

	got, ok, err := store.GetUsageBinding(context.Background(), session.ID, session.Harness, binding.NativeRootID)
	if err != nil || !ok {
		t.Fatalf("binding ok=%v err=%v", ok, err)
	}
	if got.State != domain.UsageBindingActive {
		t.Fatalf("stale finalizer changed live binding state to %s", got.State)
	}
}

func TestCollectorFinalizationSkipsActivityCommittedBeforeStorageFence(t *testing.T) {
	store := collectorTestStore(t)
	now := time.Now().UTC()
	session := collectorTestSession(t, store, domain.HarnessClaudeCode, "native-before-fence", false)
	session.Activity = domain.Activity{State: domain.ActivityIdle, LastActivityAt: now.Add(-2 * time.Minute)}
	session.Metadata.RuntimeLaunchID = "launch-current"
	session.UpdatedAt = now.Add(-2 * time.Minute)
	mustNoError(t, store.UpdateSession(context.Background(), session))
	binding := seedCollectorUsageBinding(
		t, store, session, "native-before-fence", domain.UsageBindingActive, session.UpdatedAt, "",
	)

	collector := NewCollector(store, SourceRoots{}, nil)
	entered := make(chan struct{})
	release := make(chan struct{})
	manager := lifecycle.New(store, nil)
	manager.SetUsageFinalizer(&blockedBeforeCollectorFinalizer{
		collector: collector,
		entered:   entered,
		release:   release,
	})

	reaperDone := make(chan error, 1)
	go func() {
		reaperDone <- manager.ApplyRuntimeObservation(context.Background(), session.ID, ports.RuntimeFacts{
			Runtime:  ports.ProbeDead,
			LaunchID: "launch-current",
		})
	}()
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("reaper did not reach usage finalizer")
	}

	if err := manager.ApplyActivitySignal(context.Background(), session.ID, ports.ActivitySignal{
		Valid:          true,
		State:          domain.ActivityActive,
		Timestamp:      now.Add(time.Second),
		Event:          "post-tool-use",
		AgentSessionID: "native-before-fence",
		LaunchID:       "launch-current",
	}); err != nil {
		t.Fatal(err)
	}
	if err := collector.RecordHook(context.Background(), session.ID, HookSignal{
		Event:           "post-tool-use",
		LaunchID:        "launch-current",
		NativeSessionID: "native-before-fence",
	}); err != nil {
		t.Fatal(err)
	}
	committedSession, ok, err := store.GetSession(context.Background(), session.ID)
	if err != nil || !ok {
		t.Fatalf("session before finalizer ok=%v err=%v", ok, err)
	}
	committedBinding, ok, err := store.GetUsageBinding(
		context.Background(),
		session.ID,
		session.Harness,
		binding.NativeRootID,
	)
	if err != nil || !ok {
		t.Fatalf("binding before finalizer ok=%v err=%v", ok, err)
	}
	if committedSession.UpdatedAt.Equal(session.UpdatedAt) ||
		!committedBinding.UpdatedAt.After(binding.UpdatedAt) ||
		committedBinding.State != domain.UsageBindingActive {
		t.Fatalf("activity/usage did not commit before finalizer: session=%+v binding=%+v", committedSession, committedBinding)
	}

	close(release)
	select {
	case err := <-reaperDone:
		mustNoError(t, err)
	case <-time.After(2 * time.Second):
		t.Fatal("reaper did not finish after finalizer release")
	}
	gotSession, ok, err := store.GetSession(context.Background(), session.ID)
	if err != nil || !ok {
		t.Fatalf("session after finalizer ok=%v err=%v", ok, err)
	}
	gotBinding, ok, err := store.GetUsageBinding(context.Background(), session.ID, session.Harness, binding.NativeRootID)
	if err != nil || !ok {
		t.Fatalf("binding after finalizer ok=%v err=%v", ok, err)
	}
	if gotSession.IsTerminated || gotBinding.State != domain.UsageBindingActive {
		t.Fatalf("pre-finalizer activity lost: terminated=%v binding=%s", gotSession.IsTerminated, gotBinding.State)
	}
}

func TestCollectorSessionStartReactivatesAfterOldGenerationFinalization(t *testing.T) {
	store := collectorTestStore(t)
	session := collectorTestSession(t, store, domain.HarnessCodex, "native-reactivated", false)
	session.Metadata.RuntimeLaunchID = "launch-old"
	mustNoError(t, store.UpdateSession(context.Background(), session))
	root := filepath.Join(t.TempDir(), "sessions")
	path := filepath.Join(root, "rollout-native-reactivated.jsonl")
	writeUsageFixture(t, path, codexSessionMetaFixture(t, "native-reactivated", ""))
	collector := NewCollector(store, SourceRoots{CodexSessions: root}, nil)

	if err := collector.RecordHook(context.Background(), session.ID, HookSignal{
		Event:           "session-start",
		LaunchID:        "launch-old",
		NativeSessionID: "native-reactivated",
		TranscriptPath:  path,
	}); err != nil {
		t.Fatal(err)
	}
	current, found, readErr := store.GetSession(context.Background(), session.ID)
	if readErr != nil || !found {
		t.Fatalf("reload session before finalization: %v %v", found, readErr)
	}
	session = current
	mustNoError(t, collector.FinalizeSession(context.Background(), session.ID, "launch-old", session.Revision))
	bindings, err := store.ListUsageBindingsForSession(context.Background(), session.ID)
	if err != nil || len(bindings) != 1 || bindings[0].State != domain.UsageBindingFinalizing {
		t.Fatalf("finalized bindings=%+v err=%v", bindings, err)
	}

	session.Metadata.RuntimeLaunchID = "launch-new"
	mustNoError(t, store.UpdateSession(context.Background(), session))
	if err := collector.RecordHook(context.Background(), session.ID, HookSignal{
		Event:           "session-start",
		LaunchID:        "launch-new",
		NativeSessionID: "native-reactivated",
		TranscriptPath:  path,
	}); err != nil {
		t.Fatal(err)
	}
	bindings, err = store.ListUsageBindingsForSession(context.Background(), session.ID)
	if err != nil || len(bindings) != 1 || bindings[0].State != domain.UsageBindingActive {
		t.Fatalf("reactivated bindings=%+v err=%v", bindings, err)
	}
}

func TestCollectorReactivateSessionPreservesCursorWithoutHook(t *testing.T) {
	store := collectorTestStore(t)
	session := collectorTestSession(t, store, domain.HarnessCodex, "native-restored", false)
	session.Metadata.RuntimeLaunchID = "launch-new"
	mustNoError(t, store.UpdateSession(context.Background(), session))
	now := time.Unix(1700000000, 0).UTC()
	binding := seedCollectorUsageBinding(
		t, store, session, "native-restored", domain.UsageBindingComplete, now, "",
	)
	source, err := store.InsertUsageSource(context.Background(), domain.UsageSourceRecord{
		BindingID:       binding.ID,
		Kind:            domain.UsageSourceCodexRollout,
		NativeSessionID: "native-restored",
		ArtifactPath:    filepath.Join(t.TempDir(), "rollout-native-restored.jsonl"),
		FileIdentity:    "device:inode",
		ByteOffset:      321,
		ParserStateJSON: `{"version":1}`,
		State:           domain.UsageSourceComplete,
		UpdatedAt:       now,
	})
	mustNoError(t, err)
	wakes := 0
	collector := NewCollector(store, SourceRoots{}, func(reconcile bool) {
		if reconcile {
			wakes++
		}
	})

	mustNoError(t, collector.ReactivateSession(context.Background(), session.ID, "launch-new"))
	gotBinding, ok, err := store.GetUsageBinding(
		context.Background(), session.ID, session.Harness, "native-restored",
	)
	if err != nil || !ok || gotBinding.State != domain.UsageBindingActive {
		t.Fatalf("reactivated binding=%+v ok=%v err=%v", gotBinding, ok, err)
	}
	gotSource, ok, err := store.GetUsageSourceForIngestion(context.Background(), source.ID)
	if err != nil || !ok {
		t.Fatalf("reactivated source ok=%v err=%v", ok, err)
	}
	if gotSource.Source.State != domain.UsageSourceActive || gotSource.Source.ByteOffset != 321 ||
		gotSource.Source.ParserStateJSON != `{"version":1}` || wakes != 1 {
		t.Fatalf("reactivated source=%+v wakes=%d", gotSource.Source, wakes)
	}
	watchable, err := store.ListWatchableUsageSources(context.Background())
	if err != nil || len(watchable) != 1 || watchable[0].ID != source.ID {
		t.Fatalf("watchable sources=%+v err=%v", watchable, err)
	}
}

func TestCollectorReactivateSessionRejectsStaleLaunch(t *testing.T) {
	store := collectorTestStore(t)
	session := collectorTestSession(t, store, domain.HarnessCodex, "native-stale", false)
	session.Metadata.RuntimeLaunchID = "launch-current"
	mustNoError(t, store.UpdateSession(context.Background(), session))
	binding := seedCollectorUsageBinding(
		t, store, session, "native-stale", domain.UsageBindingComplete, time.Now().UTC(), "",
	)
	collector := NewCollector(store, SourceRoots{}, nil)

	mustNoError(t, collector.ReactivateSession(context.Background(), session.ID, "launch-old"))
	got, ok, err := store.GetUsageBinding(context.Background(), session.ID, session.Harness, "native-stale")
	if err != nil || !ok || got.State != binding.State {
		t.Fatalf("stale launch changed binding=%+v ok=%v err=%v", got, ok, err)
	}
}

func TestCollectorCurrentActivityReactivatesBindingDuringReaperFinalization(t *testing.T) {
	store := collectorTestStore(t)
	session := collectorTestSession(t, store, domain.HarnessClaudeCode, "native-race", false)
	now := time.Now().UTC()
	session.Activity.LastActivityAt = now.Add(-2 * time.Minute)
	session.Metadata.RuntimeLaunchID = "launch-current"
	mustNoError(t, store.UpdateSession(context.Background(), session))
	binding := seedCollectorUsageBinding(t, store, session, "native-race", domain.UsageBindingActive, now, "")

	finalized := make(chan struct{})
	release := make(chan struct{})
	collector := NewCollector(&blockedAfterFinalizeStore{
		collectorStore: store,
		finalized:      finalized,
		release:        release,
	}, SourceRoots{}, nil)
	manager := lifecycle.New(store, nil)
	manager.SetUsageFinalizer(collector)

	reaperDone := make(chan error, 1)
	go func() {
		reaperDone <- manager.ApplyRuntimeObservation(context.Background(), session.ID, ports.RuntimeFacts{
			Runtime:  ports.ProbeDead,
			LaunchID: "launch-current",
		})
	}()
	select {
	case <-finalized:
	case <-time.After(2 * time.Second):
		t.Fatal("finalizer did not commit")
	}
	during, ok, err := store.GetUsageBinding(context.Background(), session.ID, session.Harness, binding.NativeRootID)
	if err != nil || !ok {
		t.Fatalf("binding during finalization ok=%v err=%v", ok, err)
	}
	if during.State != domain.UsageBindingFinalizing {
		t.Fatalf("binding during finalization=%s, want finalizing", during.State)
	}

	activityApplied := make(chan struct{})
	hookDone := make(chan error, 1)
	go func() {
		err := manager.ApplyActivitySignal(context.Background(), session.ID, ports.ActivitySignal{
			Valid:          true,
			State:          domain.ActivityActive,
			Timestamp:      now.Add(time.Second),
			Event:          "post-tool-use",
			AgentSessionID: "native-race",
			LaunchID:       "launch-current",
		})
		close(activityApplied)
		if err == nil {
			err = collector.RecordHook(context.Background(), session.ID, HookSignal{
				Event:           "post-tool-use",
				LaunchID:        "launch-current",
				NativeSessionID: "native-race",
			})
		}
		hookDone <- err
	}()
	select {
	case <-activityApplied:
	case <-time.After(2 * time.Second):
		t.Fatal("current activity did not persist while finalizer was blocked")
	}
	close(release)
	mustNoError(t, <-reaperDone)
	mustNoError(t, <-hookDone)

	gotSession, ok, err := store.GetSession(context.Background(), session.ID)
	if err != nil || !ok {
		t.Fatalf("session ok=%v err=%v", ok, err)
	}
	gotBinding, ok, err := store.GetUsageBinding(context.Background(), session.ID, session.Harness, binding.NativeRootID)
	if err != nil || !ok {
		t.Fatalf("binding after activity ok=%v err=%v", ok, err)
	}
	if gotSession.IsTerminated || gotBinding.State != domain.UsageBindingActive {
		t.Fatalf("session terminated=%v binding=%s, want false/active", gotSession.IsTerminated, gotBinding.State)
	}
}

func TestCollectorFinalizationReactivatesOnlyLatestCodexGenerationPerNativeSession(t *testing.T) {
	store := collectorTestStore(t)
	session := collectorTestSession(t, store, domain.HarnessCodex, "native-relocated", false)
	now := time.Now().UTC()
	binding := seedCollectorUsageBinding(t, store, session, "native-relocated", domain.UsageBindingComplete, now, "")
	oldSource, err := store.InsertUsageSource(context.Background(), domain.UsageSourceRecord{
		BindingID:       binding.ID,
		Kind:            domain.UsageSourceCodexRollout,
		NativeSessionID: "native-relocated",
		ArtifactPath:    "/tmp/codex/sessions/rollout-native-relocated.jsonl",
		FileIdentity:    "same-inode",
		Generation:      0,
		State:           domain.UsageSourceComplete,
		UpdatedAt:       now,
	})
	mustNoError(t, err)
	latestSource, err := store.InsertUsageSource(context.Background(), domain.UsageSourceRecord{
		BindingID:       binding.ID,
		Kind:            domain.UsageSourceCodexRollout,
		NativeSessionID: "native-relocated",
		ArtifactPath:    "/tmp/codex/archived_sessions/rollout-native-relocated.jsonl",
		FileIdentity:    "same-inode",
		Generation:      1,
		State:           domain.UsageSourceComplete,
		UpdatedAt:       now,
	})
	mustNoError(t, err)

	collector := NewCollector(store, SourceRoots{}, nil)
	if err := collector.FinalizeSession(
		context.Background(),
		session.ID,
		session.Metadata.RuntimeLaunchID,
		session.Revision,
	); err != nil {
		t.Fatalf("finalize relocated rollout: %v", err)
	}
	oldContext, _, _ := store.GetUsageSourceForIngestion(context.Background(), oldSource.ID)
	latestContext, _, _ := store.GetUsageSourceForIngestion(context.Background(), latestSource.ID)
	if oldContext.Source.State != domain.UsageSourceComplete || latestContext.Source.State != domain.UsageSourceActive {
		t.Fatalf("old/latest relocated states = %s/%s", oldContext.Source.State, latestContext.Source.State)
	}
}
