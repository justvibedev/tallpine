package usage

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/domain"
	usagesvc "tallpine.eu/tallpine/backend/internal/service/usage"
)

func TestIngestorPersistsAppendOnlyUsageAcrossRestartAndFinalization(t *testing.T) {
	ctx := context.Background()
	now := time.Unix(1700000000, 0).UTC()
	store, session := seedUsageTestSession(
		t, t.TempDir(), "usage", domain.HarnessCodex, domain.ActivityActive, "", now,
	)
	binding := seedUsageTestBinding(t, store, session, "native-1", domain.UsageBindingActive, now)
	path := t.TempDir() + "/rollout.jsonl"
	initial := `{"type":"session_meta","payload":{"id":"native-1","model_provider":"openai","source":"cli"}}` + "\n" +
		`{"type":"turn_context","payload":{"model":"gpt-5.6"}}` + "\n" +
		string(codexTokenLine("2026-07-01T10:00:00Z", 100, 60, 0, 20, 5)) + "\n"
	mustNoError(t, os.WriteFile(path, []byte(initial), 0o600))
	path = canonicalTranscriptPath(path)
	identity, err := usagesvc.SourceIdentity(context.Background(), path)
	mustNoError(t, err)
	source, err := store.InsertUsageSource(ctx, domain.UsageSourceRecord{
		BindingID:       binding.ID,
		Kind:            domain.UsageSourceCodexRollout,
		NativeSessionID: "native-1",
		ArtifactPath:    path,
		FileIdentity:    identity,
		State:           domain.UsageSourcePending,
		UpdatedAt:       now,
	})
	mustNoError(t, err)
	ingestor := NewIngestor(store, IngestorConfig{Clock: func() time.Time { return now }})
	ingestSourceFully(ctx, t, ingestor, source.ID)
	assertTokenAggregate(t, store, session.ID, 120)

	file, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	mustNoError(t, err)
	if _, err := file.Write(append(codexTokenLine("2026-07-01T10:00:01Z", 150, 90, 0, 30, 8), '\n')); err != nil {
		_ = file.Close()
		t.Fatal(err)
	}
	_ = file.Close()
	now = now.Add(30 * time.Second)
	ingestSourceFully(ctx, t, ingestor, source.ID)
	assertTokenAggregate(t, store, session.ID, 180)

	restarted := NewIngestor(store, IngestorConfig{Clock: func() time.Time { return now }})
	ingestSourceFully(ctx, t, restarted, source.ID)
	assertTokenAggregate(t, store, session.ID, 180)

	replacement := `{"type":"session_meta","payload":{"id":"native-1","model_provider":"openai-replacement","source":"cli"}}` + "\n" +
		`{"type":"turn_context","payload":{"model":"gpt-5.6-mini"}}` + "\n" +
		string(codexTokenLine("2026-07-01T11:00:00Z", 10, 5, 0, 2, 1)) + "\n"
	mustNoError(t, os.WriteFile(path, []byte(replacement), 0o600))
	_ = reconcileCodexRootReplacement(ctx, t, store, restarted, source, path)
	ingestAllWatchable(ctx, t, store, restarted)
	assertTokenAggregate(t, store, session.ID, 192)
	sources, err := store.ListUsageSourcesForBinding(ctx, binding.ID)
	if err != nil || len(sources) != 2 ||
		sources[0].State != domain.UsageSourceComplete ||
		sources[0].LastErrorCode != domain.UsageErrorArtifactReplaced {
		t.Fatalf("replacement sources=%+v err=%v", sources, err)
	}

	if _, err := store.UpdateUsageBindingState(ctx, binding.ID, domain.UsageBindingFinalizing, "", now); err != nil {
		t.Fatal(err)
	}
	ingestAllWatchable(ctx, t, store, restarted)
	mustNoError(t, osAppend(path, string(codexTokenLine("2026-07-01T11:00:01Z", 15, 8, 0, 3, 1))))
	now = now.Add(time.Second)
	ingestAllWatchable(ctx, t, store, restarted)
	assertTokenAggregate(t, store, session.ID, 192)
	now = now.Add(defaultFinalizationWait + time.Second)
	ingestAllWatchable(ctx, t, store, restarted)
	assertTokenAggregate(t, store, session.ID, 198)
	got, ok, err := store.GetUsageSourceForIngestion(ctx, source.ID)
	if err != nil || !ok {
		t.Fatalf("source ok=%v err=%v", ok, err)
	}
	if got.Source.State != domain.UsageSourceComplete {
		t.Fatalf("source state = %s", got.Source.State)
	}
	bindings, err := store.ListUsageBindingsForSession(ctx, session.ID)
	if err != nil || len(bindings) != 1 || bindings[0].State != domain.UsageBindingComplete {
		t.Fatalf("bindings=%+v err=%v", bindings, err)
	}
}

func TestIngestorRestartsFinalTailQuiescenceWhenTailChanges(t *testing.T) {
	ctx := context.Background()
	store, source, path, now := seedCodexIngestionSource(t, t.TempDir())
	completePrefix := `{"type":"turn_context","payload":{"model":"gpt-tail"}}` + "\n"
	finalRecord := string(codexTokenLine("2026-07-28T10:00:00Z", 100, 60, 0, 20, 5))
	split := len(finalRecord) / 2
	mustNoError(t, os.WriteFile(path, []byte(completePrefix+finalRecord[:split]), 0o600))
	if _, err := store.UpdateUsageBindingState(
		ctx,
		source.BindingID,
		domain.UsageBindingFinalizing,
		"",
		now,
	); err != nil {
		t.Fatal(err)
	}
	ingestor := NewIngestor(store, IngestorConfig{Clock: func() time.Time { return now }})

	first, err := ingestor.Ingest(ctx, source.ID)
	mustNoError(t, err, "observe partial tail")
	if first.RetryAt == nil {
		t.Fatalf("first result = %+v, want quiet retry", first)
	}
	now = now.Add(defaultFinalizationWait + time.Second)
	mustNoError(t, osAppend(path, finalRecord[split:]))
	second, err := ingestor.Ingest(ctx, source.ID)
	mustNoError(t, err, "observe changed valid tail")
	if second.RetryAt == nil || !second.RetryAt.After(now) {
		t.Fatalf("changed-tail result = %+v, want restarted quiet retry", second)
	}
	got, ok, err := store.GetUsageSourceForIngestion(ctx, source.ID)
	if err != nil || !ok {
		t.Fatalf("source after changed tail: ok=%v err=%v", ok, err)
	}
	if got.Source.ByteOffset != int64(len(completePrefix)) || got.Source.State == domain.UsageSourceComplete {
		t.Fatalf("changed tail advanced source: %+v", got.Source)
	}
	assertTokenAggregate(t, store, got.SessionID, 0)

	now = now.Add(defaultFinalizationWait + time.Second)
	third, err := ingestor.Ingest(ctx, source.ID)
	mustNoError(t, err, "consume stable valid tail")
	if third.RetryAt != nil {
		t.Fatalf("stable valid tail result = %+v", third)
	}
	got, ok, err = store.GetUsageSourceForIngestion(ctx, source.ID)
	if err != nil || !ok {
		t.Fatalf("completed source: ok=%v err=%v", ok, err)
	}
	if got.Source.State != domain.UsageSourceComplete || got.Source.ByteOffset != int64(len(completePrefix+finalRecord)) {
		t.Fatalf("completed source = %+v", got.Source)
	}
	assertTokenAggregate(t, store, got.SessionID, 120)
}

func TestIngestorDropsMalformedFinalTailOnlyAfterTwoQuietObservations(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()
	store, source, path, now := seedCodexIngestionSource(t, dataDir)
	completePrefix := `{"type":"turn_context","payload":{"model":"gpt-tail"}}` + "\n"
	malformedTail := `{"type":"event_msg","payload":`
	mustNoError(t, os.WriteFile(path, []byte(completePrefix+malformedTail), 0o600))
	if _, err := store.UpdateUsageBindingState(
		ctx,
		source.BindingID,
		domain.UsageBindingFinalizing,
		"",
		now,
	); err != nil {
		t.Fatal(err)
	}
	ingestor := NewIngestor(store, IngestorConfig{Clock: func() time.Time { return now }})

	first, err := ingestor.Ingest(ctx, source.ID)
	mustNoError(t, err, "observe malformed tail")
	if first.RetryAt == nil {
		t.Fatalf("first result = %+v, want quiet retry", first)
	}
	persistedState := readParserStateJSON(t, dataDir, source.ID)
	if strings.Contains(persistedState, malformedTail) {
		t.Fatalf("parser state persisted transcript tail: %s", persistedState)
	}
	now = now.Add(defaultFinalizationWait + time.Second)
	second, err := ingestor.Ingest(ctx, source.ID)
	mustNoError(t, err, "first quiet observation")
	if second.RetryAt == nil || !second.RetryAt.After(now) {
		t.Fatalf("first quiet result = %+v, want additional quiet retry", second)
	}
	got, ok, err := store.GetUsageSourceForIngestion(ctx, source.ID)
	if err != nil || !ok {
		t.Fatalf("pending source: ok=%v err=%v", ok, err)
	}
	if got.Source.ByteOffset != int64(len(completePrefix)) || got.Source.AnomalyCount != 0 ||
		got.Source.State == domain.UsageSourceComplete {
		t.Fatalf("malformed tail consumed too early: %+v", got.Source)
	}

	now = now.Add(defaultFinalizationWait + time.Second)
	third, err := ingestor.Ingest(ctx, source.ID)
	mustNoError(t, err, "second quiet observation")
	if third.RetryAt != nil {
		t.Fatalf("second quiet result = %+v", third)
	}
	got, ok, err = store.GetUsageSourceForIngestion(ctx, source.ID)
	if err != nil || !ok {
		t.Fatalf("completed source: ok=%v err=%v", ok, err)
	}
	if got.Source.State != domain.UsageSourceComplete ||
		got.Source.ByteOffset != int64(len(completePrefix+malformedTail)) ||
		got.Source.AnomalyCount != 1 || got.Source.LastErrorCode != domain.UsageErrorMalformedJSONL {
		t.Fatalf("completed malformed source = %+v", got.Source)
	}
}

func TestIngestorLateAppendReturnsCompletedBindingToFinalizing(t *testing.T) {
	ctx := context.Background()
	now := time.Unix(1700000000, 0).UTC()
	store, session := seedUsageTestSession(
		t, t.TempDir(), "usage", domain.HarnessCodex, domain.ActivityIdle, "", now,
	)
	binding := seedUsageTestBinding(t, store, session, "native-late-append", domain.UsageBindingActive, now)
	path := filepath.Join(t.TempDir(), "rollout.jsonl")
	content := `{"type":"turn_context","payload":{"model":"gpt-5.6"}}` + "\n" +
		string(codexTokenLine("2026-07-01T10:00:00Z", 100, 60, 0, 20, 5)) + "\n"
	mustNoError(t, os.WriteFile(path, []byte(content), 0o600))
	identity, err := usagesvc.SourceIdentity(context.Background(), path)
	mustNoError(t, err)
	source, err := store.InsertUsageSource(ctx, domain.UsageSourceRecord{
		BindingID:    binding.ID,
		Kind:         domain.UsageSourceCodexRollout,
		ArtifactPath: path,
		FileIdentity: identity,
		State:        domain.UsageSourcePending,
		UpdatedAt:    now,
	})
	mustNoError(t, err)
	ingestor := NewIngestor(store, IngestorConfig{Clock: func() time.Time { return now }})
	ingestSourceFully(ctx, t, ingestor, source.ID)
	if _, err := store.MarkUsageSourceState(ctx, source.ID, domain.UsageSourceComplete, "", nil, now); err != nil {
		t.Fatal(err)
	}
	if _, err := store.UpdateUsageBindingState(ctx, binding.ID, domain.UsageBindingFinalizing, "", now); err != nil {
		t.Fatal(err)
	}
	if _, err := store.CompleteUsageBindingIfSettled(ctx, binding.ID, now); err != nil {
		t.Fatal(err)
	}

	appendJSONLRecord(t, path, codexTokenLine("2026-07-01T10:01:00Z", 150, 90, 0, 30, 8))
	now = now.Add(time.Second)
	result, err := ingestor.Ingest(ctx, source.ID)
	mustNoError(t, err)
	if result.RetryAt == nil {
		t.Fatal("late append did not schedule a finalization quiet period")
	}
	bindings, err := store.ListUsageBindingsForSession(ctx, session.ID)
	if err != nil || len(bindings) != 1 || bindings[0].State != domain.UsageBindingFinalizing {
		t.Fatalf("bindings=%+v err=%v", bindings, err)
	}
	now = now.Add(defaultFinalizationWait + time.Second)
	if _, err := ingestor.Ingest(ctx, source.ID); err != nil {
		t.Fatal(err)
	}
	bindings, err = store.ListUsageBindingsForSession(ctx, session.ID)
	if err != nil || len(bindings) != 1 || bindings[0].State != domain.UsageBindingComplete {
		t.Fatalf("settled bindings=%+v err=%v", bindings, err)
	}
	assertTokenAggregate(t, store, session.ID, 180)
}

func TestIngestorStopsRetryingConflictingNativeEvent(t *testing.T) {
	ctx := context.Background()
	now := time.Unix(1700000000, 0).UTC()
	store, session := seedUsageTestSession(
		t, t.TempDir(), "usage", domain.HarnessClaudeCode, domain.ActivityIdle, "", now,
	)
	binding := seedUsageTestBinding(t, store, session, "claude-root", domain.UsageBindingActive, now)
	path := filepath.Join(t.TempDir(), "claude-root.jsonl")
	line := `{"type":"assistant","uuid":"native-message","message":{"id":"msg-1","model":"claude-x","stop_reason":"end_turn","usage":{"input_tokens":8,"cache_creation_input_tokens":0,"cache_read_input_tokens":0,"output_tokens":2}}}` + "\n"
	mustNoError(t, os.WriteFile(path, []byte(line), 0o600))
	identity, err := usagesvc.SourceIdentity(context.Background(), path)
	mustNoError(t, err)
	source, err := store.InsertUsageSource(ctx, domain.UsageSourceRecord{
		BindingID:       binding.ID,
		Kind:            domain.UsageSourceClaudeMain,
		NativeSessionID: "claude-root",
		ArtifactPath:    path,
		FileIdentity:    identity,
		State:           domain.UsageSourcePending,
		UpdatedAt:       now,
	})
	mustNoError(t, err)
	contextSource, ok, err := store.GetUsageSourceForIngestion(ctx, source.ID)
	if err != nil || !ok {
		t.Fatalf("source ok=%v err=%v", ok, err)
	}
	parsed := parseRecords(contextSource, []jsonlRecord{{Data: []byte(line), Offset: 0}}, int64(len(line)), now)
	if parsed.err != nil {
		t.Fatal(parsed.err)
	}
	conflict := parsed.Events[0]
	(*conflict.Tokens.OutputTokens)++
	if err := store.ApplyUsageChunk(ctx, source.ID, 0, source.UpdatedAt, domain.SourceCursorState{
		ByteOffset: 0,
		State:      domain.UsageSourcePending,
		UpdatedAt:  now,
	}, []domain.ModelUsageEvent{conflict}); err != nil {
		t.Fatal(err)
	}

	ingestor := NewIngestor(store, IngestorConfig{Clock: func() time.Time { return now }})
	if _, err := ingestor.Ingest(ctx, source.ID); err != nil {
		t.Fatalf("conflict ingest: %v", err)
	}
	got, ok, err := store.GetUsageSourceForIngestion(ctx, source.ID)
	if err != nil || !ok {
		t.Fatalf("source ok=%v err=%v", ok, err)
	}
	if got.Source.State != domain.UsageSourceComplete ||
		got.Source.LastErrorCode != domain.UsageErrorSourceEventConflict {
		t.Fatalf("source=%+v", got.Source)
	}
}

func TestRetryDelayUsesBoundedBackoff(t *testing.T) {
	tests := []struct {
		failure int64
		want    time.Duration
	}{
		{failure: 1, want: 30 * time.Second},
		{failure: 2, want: time.Minute},
		{failure: 3, want: 2 * time.Minute},
		{failure: 4, want: 5 * time.Minute},
		{failure: 20, want: 5 * time.Minute},
	}
	for _, test := range tests {
		if got := retryDelay(test.failure); got != test.want {
			t.Errorf("retryDelay(%d)=%s, want %s", test.failure, got, test.want)
		}
	}
}

func ingestSourceFully(ctx context.Context, t *testing.T, ingestor *Ingestor, sourceID int64) {
	t.Helper()
	for pass := 0; pass < 16; pass++ {
		result, err := ingestor.Ingest(ctx, sourceID)
		if err != nil && result.RetryAt == nil {
			t.Fatalf("ingest source %d: %v", sourceID, err)
		}
		if !result.More {
			return
		}
	}
	t.Fatalf("usage source %d did not reach EOF", sourceID)
}
