package usage

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/domain"
	usagesvc "tallpine.eu/tallpine/backend/internal/service/usage"
	"tallpine.eu/tallpine/backend/internal/storage/sqlite"
)

func TestIngestorCollectsCodexSourceDiscoveredAfterStartup(t *testing.T) {
	ctx := context.Background()
	now := time.Unix(1700000000, 0).UTC()
	store, session := seedUsageTestSession(
		t, t.TempDir(), "usage", domain.HarnessCodex, domain.ActivityIdle, "native-late", now,
	)
	root := filepath.Join(t.TempDir(), "sessions")
	collector := usagesvc.NewCollector(store, usagesvc.SourceRoots{CodexSessions: root}, nil)
	mustNoError(t, collector.BackfillActive(ctx), "backfill")

	path := filepath.Join(root, "2026", "07", "28", "rollout-native-late.jsonl")
	mustNoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	content := string(codexSessionMetaLine(t, "native-late", "")) + "\n" +
		`{"type":"turn_context","payload":{"model":"gpt-5.6"}}` + "\n" +
		string(codexTokenLine("2026-07-28T10:00:00Z", 100, 60, 0, 20, 5)) + "\n"
	mustNoError(t, os.WriteFile(path, []byte(content), 0o600))

	mustNoError(t, collector.ReconcileSources(ctx, -1), "reconcile")
	ingestor := NewIngestor(store, IngestorConfig{Clock: func() time.Time { return now }})
	ingestAllWatchable(ctx, t, store, ingestor)
	assertTokenAggregate(t, store, session.ID, 120)
}

func TestIngestorCompletesCodexExitWhoseSourceAppearsLate(t *testing.T) {
	ctx := context.Background()
	now := time.Unix(1700000000, 0).UTC()
	store, session := seedUsageTestSession(
		t, t.TempDir(), "usage", domain.HarnessCodex, domain.ActivityExited, "native-final", now,
	)
	root := filepath.Join(t.TempDir(), "sessions")
	collector := usagesvc.NewCollector(store, usagesvc.SourceRoots{CodexSessions: root}, nil)
	mustNoError(t, collector.BackfillActive(ctx), "backfill")
	session.IsTerminated = true
	session.UpdatedAt = now.Add(time.Second)
	mustNoError(t, store.UpdateSession(ctx, session), "terminate session after finalization registration")

	path := filepath.Join(root, "2026", "07", "28", "rollout-native-final.jsonl")
	mustNoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	content := string(codexSessionMetaLine(t, "native-final", "")) + "\n" +
		`{"type":"turn_context","payload":{"model":"gpt-5.6"}}` + "\n" +
		string(codexTokenLine("2026-07-28T10:00:00Z", 100, 60, 0, 20, 5)) + "\n"
	mustNoError(t, os.WriteFile(path, []byte(content), 0o600))
	mustNoError(t, collector.ReconcileSources(ctx, -1), "reconcile")
	ingestor := NewIngestor(store, IngestorConfig{Clock: func() time.Time { return now }})
	ingestAllWatchable(ctx, t, store, ingestor)
	assertTokenAggregate(t, store, session.ID, 120)
	now = now.Add(defaultFinalizationWait + time.Second)
	ingestAllWatchable(ctx, t, store, ingestor)
	bindings, err := store.ListUsageBindingsForSession(ctx, session.ID)
	if err != nil || len(bindings) != 1 || bindings[0].State != domain.UsageBindingComplete {
		t.Fatalf("bindings=%+v err=%v", bindings, err)
	}
}

func TestIngestorPreservesCursorWhenCodexRolloutMovesToArchive(t *testing.T) {
	ctx := context.Background()
	now := time.Unix(1700000000, 0).UTC()
	store, session := seedUsageTestSession(
		t, t.TempDir(), "usage", domain.HarnessCodex, domain.ActivityIdle, "native-move", now,
	)
	sessionsRoot := filepath.Join(t.TempDir(), "sessions")
	archiveRoot := filepath.Join(t.TempDir(), "archived_sessions")
	activePath := filepath.Join(sessionsRoot, "2026", "07", "28", "rollout-native-move.jsonl")
	mustNoError(t, os.MkdirAll(filepath.Dir(activePath), 0o700))
	initial := string(codexSessionMetaLine(t, "native-move", "")) + "\n" +
		`{"type":"turn_context","payload":{"model":"gpt-5.6"}}` + "\n" +
		string(codexTokenLine("2026-07-28T10:00:00Z", 100, 60, 0, 20, 5)) + "\n"
	mustNoError(t, os.WriteFile(activePath, []byte(initial), 0o600))
	collector := usagesvc.NewCollector(store, usagesvc.SourceRoots{
		CodexSessions: sessionsRoot,
		CodexArchived: archiveRoot,
	}, nil)
	mustNoError(t, collector.BackfillActive(ctx), "backfill")
	ingestor := NewIngestor(store, IngestorConfig{Clock: func() time.Time { return now }})
	ingestAllWatchable(ctx, t, store, ingestor)
	assertTokenAggregate(t, store, session.ID, 120)

	archivedPath := filepath.Join(archiveRoot, filepath.Base(activePath))
	mustNoError(t, os.MkdirAll(filepath.Dir(archivedPath), 0o700))
	mustNoError(t, os.Rename(activePath, archivedPath))
	now = now.Add(30 * time.Second)
	sources, err := store.ListWatchableUsageSources(ctx)
	mustNoError(t, err)
	for _, source := range sources {
		result, ingestErr := ingestor.Ingest(ctx, source.ID)
		if ingestErr != nil && result.RetryAt == nil {
			t.Fatalf("ingest relocated source %d: %v", source.ID, ingestErr)
		}
	}
	mustNoError(t, collector.ReconcileSources(ctx, -1), "relocation reconcile")
	ingestAllWatchable(ctx, t, store, ingestor)
	assertTokenAggregate(t, store, session.ID, 120)

	file, err := os.OpenFile(archivedPath, os.O_APPEND|os.O_WRONLY, 0o600)
	mustNoError(t, err)
	if _, err := file.Write(append(codexTokenLine("2026-07-28T10:01:00Z", 150, 90, 0, 30, 8), '\n')); err != nil {
		_ = file.Close()
		t.Fatal(err)
	}
	_ = file.Close()
	now = now.Add(30 * time.Second)
	ingestAllWatchable(ctx, t, store, ingestor)
	assertTokenAggregate(t, store, session.ID, 180)
}

func TestCoordinatorCollectsCodexUsageFromFilesystemEvents(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	now := time.Now().UTC()
	store, session := seedUsageTestSession(
		t, t.TempDir(), "usage", domain.HarnessCodex, domain.ActivityIdle, "native-watch", now,
	)

	base := t.TempDir()
	sessionsRoot := filepath.Join(base, "sessions")
	archiveRoot := filepath.Join(base, "archived_sessions")
	transcript := filepath.Join(sessionsRoot, "2026", "07", "28", "rollout-native-watch.jsonl")
	mustNoError(t, os.MkdirAll(filepath.Dir(transcript), 0o700))
	initial := string(codexSessionMetaLine(t, "native-watch", "")) + "\n" +
		`{"type":"turn_context","payload":{"model":"gpt-5.6"}}` + "\n"
	mustNoError(t, os.WriteFile(transcript, []byte(initial), 0o600))

	watcher, err := NewTranscriptWatcher(context.Background(), []string{sessionsRoot, archiveRoot})
	mustNoError(t, err)
	collector := usagesvc.NewCollector(store, usagesvc.SourceRoots{
		CodexSessions: sessionsRoot,
		CodexArchived: archiveRoot,
	}, nil)
	ingestor := NewIngestor(store, IngestorConfig{})
	coordinator := NewCoordinator(store, ingestor, watcher, CoordinatorConfig{
		Workers:    1,
		Initialize: collector.BackfillActive,
		Reconcile: func(reconcileCtx context.Context) error {
			return collector.ReconcileSources(reconcileCtx, 0)
		},
	})
	done := coordinator.Start(ctx)
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("usage coordinator did not stop")
		}
	})

	waitForWatchableSource(ctx, t, store, transcript)
	appendJSONLRecord(t, transcript, codexTokenLine("2026-07-28T10:00:00Z", 100, 60, 0, 20, 5))
	waitForTokenAggregate(t, store, session.ID, 120)

	appendJSONLRecord(t, transcript, codexTokenLine("2026-07-28T10:01:00Z", 150, 90, 0, 30, 8))
	waitForTokenAggregate(t, store, session.ID, 180)
}

func waitForWatchableSource(ctx context.Context, t *testing.T, store *sqlite.Store, path string) {
	t.Helper()
	path = canonicalTranscriptPath(path)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		sources, err := store.ListWatchableUsageSources(ctx)
		mustNoError(t, err)
		for _, source := range sources {
			if canonicalTranscriptPath(source.ArtifactPath) == path {
				return
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("usage source %q was not registered", path)
}

func waitForTokenAggregate(t *testing.T, store *sqlite.Store, sessionID domain.SessionID, total int64) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		aggregates, err := store.ListUsageModelAggregates(context.Background(), sessionID)
		mustNoError(t, err)
		var got int64
		for _, aggregate := range aggregates {
			got += tokenValue(aggregate.Tokens.InputTokens) + tokenValue(aggregate.Tokens.OutputTokens)
		}
		if got == total {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	assertTokenAggregate(t, store, sessionID, total)
}
