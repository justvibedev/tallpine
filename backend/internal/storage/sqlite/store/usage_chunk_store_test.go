package store_test

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/storage/sqlite"
	"tallpine.eu/tallpine/backend/internal/storage/sqlite/sqlitetest"
)

func TestApplyUsageChunkAtomicReplayAndTokenAggregates(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	sess := seedUsageSession(t, s, domain.HarnessCodex)
	now := time.Unix(1700000000, 0).UTC()
	source := seedUsageSource(t, s, sess, now)

	event := usageEvent("event-1", canonicalUsageTokens(100, 50, 50, 20))
	event.ProviderUsageJSON = codexProviderUsage(10, 3)

	err := s.ApplyUsageChunk(ctx, source.ID, 0, source.UpdatedAt, domain.SourceCursorState{
		ByteOffset:      100,
		State:           domain.UsageSourceActive,
		ParserStateJSON: `{"version":1,"source_kind":"codex_rollout","codex":{"baseline":{"input_tokens":100}}}`,
		UpdatedAt:       now,
	}, []domain.ModelUsageEvent{event})
	if err != nil {
		t.Fatalf("apply chunk: %v", err)
	}
	err = s.ApplyUsageChunk(ctx, source.ID, 100, now, domain.SourceCursorState{
		ByteOffset:      120,
		State:           domain.UsageSourceActive,
		ParserStateJSON: `{"version":1,"source_kind":"codex_rollout","codex":{"baseline":{"input_tokens":100},"model_id":"gpt-5.6"}}`,
		UpdatedAt:       now.Add(time.Second),
	}, []domain.ModelUsageEvent{event})
	if err != nil {
		t.Fatalf("apply duplicate chunk: %v", err)
	}
	aggs, err := s.ListUsageModelAggregates(ctx, sess.ID)
	mustNoError(t, err, "aggregates")
	if len(aggs) != 1 {
		t.Fatalf("aggregates = %+v, want one row", aggs)
	}
	got := aggs[0]
	if usageTokenValue(got.Tokens.InputTokens) != 100 || usageTokenValue(got.Tokens.OutputTokens) != 20 {
		t.Fatalf("aggregate tokens = %+v", got.Tokens)
	}

	ctxRow, ok, err := s.GetUsageSourceForIngestion(ctx, source.ID)
	if err != nil || !ok {
		t.Fatalf("get source context: ok=%v err=%v", ok, err)
	}
	if ctxRow.Source.ByteOffset != 120 || ctxRow.NativeRootID != "root-thread" ||
		!strings.Contains(ctxRow.Source.ParserStateJSON, `"model_id":"gpt-5.6"`) ||
		ctxRow.InitialModelID != "gpt-5" || ctxRow.BindingState != domain.UsageBindingActive {
		t.Fatalf("source context = %+v", ctxRow)
	}
}

func TestApplyUsageChunkPersistsProviderSplitsAndPassiveCosts(t *testing.T) {
	dataDir := t.TempDir()
	s := sqlitetest.MustOpenAt(t, dataDir)
	ctx := context.Background()
	sess := seedUsageSession(t, s, domain.HarnessClaudeCode)
	now := time.Unix(1700000000, 0).UTC()
	binding := mustUpsertUsageBinding(t, s, sess, now, domain.UsageBindingRecord{
		NativeRootID:   "root-thread",
		InitialModelID: " claude-sonnet ",
		ProviderHint:   " anthropic ",
		State:          domain.UsageBindingActive,
	})
	source := mustInsertUsageSource(t, s, now, domain.UsageSourceRecord{
		BindingID:       binding.ID,
		Kind:            domain.UsageSourceClaudeMain,
		NativeSessionID: "root-thread",
		ArtifactPath:    "/tmp/claude/transcript.jsonl",
		State:           domain.UsageSourcePending,
	})
	fiveMinutes, oneHour := int64(7), int64(3)
	inputCost, cachedInputCost, outputCost, totalCost := int64(24), int64(12), int64(14), int64(50)
	providerUsage := anthropicProviderUsage(5, 10, &fiveMinutes, &oneHour)
	event := domain.ModelUsageEvent{
		ProviderID:        domain.UsageProviderAnthropic,
		BillingProviderID: "source-provider", BillingProviderSource: domain.UsageBillingProviderObserved,
		ModelID:           " source-model ",
		MeasurementKind:   domain.UsageMeasurementNativeReported,
		Tokens:            canonicalUsageTokens(20, 5, 15, 4),
		ProviderUsageJSON: providerUsage,
		Costs: domain.UsageEventCosts{
			InputCostNanos:       &inputCost,
			CachedInputCostNanos: &cachedInputCost,
			OutputCostNanos:      &outputCost,
			EstimatedCostNanos:   &totalCost,
			PricingVersion:       "catalog-v1",
		},
		SourceEventKey: "event-cost",
	}
	if err := s.ApplyUsageChunk(ctx, source.ID, 0, source.UpdatedAt, domain.SourceCursorState{
		ByteOffset: 10, State: domain.UsageSourceActive, UpdatedAt: now,
	}, []domain.ModelUsageEvent{event}); err != nil {
		t.Fatalf("apply priced source event: %v", err)
	}

	raw, err := sql.Open("sqlite", "file:"+filepath.Join(dataDir, "ao.db"))
	if err != nil {
		t.Fatalf("open raw sqlite: %v", err)
	}
	t.Cleanup(func() { _ = raw.Close() })
	var providerHint, billingProviderID, modelID, measurementKind, storedUsage, pricingVersion string
	var gotInput, gotCachedInput, gotOutput, gotTotal int64
	if err := raw.QueryRow(`
SELECT ub.provider_hint, mue.billing_provider_id, mue.model_id,
       mue.usage_measurement_kind, mue.provider_usage_json,
       mue.input_cost_nanos, mue.cached_input_cost_nanos,
       mue.output_cost_nanos, mue.estimated_cost_nanos, mue.pricing_version
FROM model_usage_events mue
JOIN usage_bindings ub ON ub.id = mue.binding_id
WHERE mue.source_event_key = 'event-cost'`).Scan(
		&providerHint, &billingProviderID, &modelID, &measurementKind, &storedUsage,
		&gotInput, &gotCachedInput, &gotOutput, &gotTotal, &pricingVersion,
	); err != nil {
		t.Fatalf("read persisted source/cost facts: %v", err)
	}
	if providerHint != "anthropic" || billingProviderID != "source-provider" || modelID != "source-model" ||
		measurementKind != string(domain.UsageMeasurementNativeReported) || storedUsage != providerUsage ||
		gotInput != 24 || gotCachedInput != 12 ||
		gotOutput != 14 || gotTotal != 50 || pricingVersion != "catalog-v1" {
		t.Fatalf("persisted facts = hint:%q billing:%q model:%q kind:%q usage:%s costs:%d/%d/%d/%d version:%q",
			providerHint, billingProviderID, modelID, measurementKind, storedUsage,
			gotInput, gotCachedInput, gotOutput, gotTotal, pricingVersion)
	}
	contextRow, ok, err := s.GetUsageSourceForIngestion(ctx, source.ID)
	if err != nil || !ok || contextRow.ProviderHint != "anthropic" || contextRow.InitialModelID != "claude-sonnet" {
		t.Fatalf("source context = %+v, ok=%v err=%v", contextRow, ok, err)
	}
}

func TestApplyUsageChunkReplayComparesNewSourceFactsButNotCosts(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	sess := seedUsageSession(t, s, domain.HarnessClaudeCode)
	now := time.Unix(1700000000, 0).UTC()
	source := seedUsageSource(t, s, sess, now)
	fiveMinutes, oneHour := int64(7), int64(3)
	event := anthropicUsageEvent("event-1", 5, 10, 5, 4)
	event.BillingProviderID = "anthropic"
	event.BillingProviderSource = domain.UsageBillingProviderObserved
	event.ProviderUsageJSON = anthropicProviderUsage(5, 10, &fiveMinutes, &oneHour)
	if err := s.ApplyUsageChunk(ctx, source.ID, 0, source.UpdatedAt, domain.SourceCursorState{ByteOffset: 10, State: domain.UsageSourceActive, UpdatedAt: now}, []domain.ModelUsageEvent{event}); err != nil {
		t.Fatalf("seed event: %v", err)
	}

	differentCost := int64(99)
	replay := event
	replay.Costs.EstimatedCostNanos = &differentCost
	replay.Costs.PricingVersion = "later-version"
	if err := s.ApplyUsageChunk(ctx, source.ID, 10, now, domain.SourceCursorState{ByteOffset: 20, State: domain.UsageSourceActive, UpdatedAt: now.Add(time.Second)}, []domain.ModelUsageEvent{replay}); err != nil {
		t.Fatalf("cost-only replay conflict: %v", err)
	}

	providerConflict := event
	providerConflict.BillingProviderID = "zai"
	if err := s.ApplyUsageChunk(ctx, source.ID, 20, now.Add(time.Second), domain.SourceCursorState{ByteOffset: 30, State: domain.UsageSourceActive, UpdatedAt: now.Add(2 * time.Second)}, []domain.ModelUsageEvent{providerConflict}); !errors.Is(err, domain.ErrUsageSourceEventConflict) {
		t.Fatalf("provider replay err = %v, want source conflict", err)
	}
	otherFiveMinutes, otherOneHour := int64(6), int64(4)
	splitConflict := event
	splitConflict.ProviderUsageJSON = anthropicProviderUsage(5, 10, &otherFiveMinutes, &otherOneHour)
	if err := s.ApplyUsageChunk(ctx, source.ID, 20, now.Add(time.Second), domain.SourceCursorState{ByteOffset: 30, State: domain.UsageSourceActive, UpdatedAt: now.Add(2 * time.Second)}, []domain.ModelUsageEvent{splitConflict}); !errors.Is(err, domain.ErrUsageSourceEventConflict) {
		t.Fatalf("split replay err = %v, want source conflict", err)
	}

	// A stored NULL predates the capture, so a replay carrying the object is an
	// enrichment rather than a conflict.
	kindConflict := event
	kindConflict.MeasurementKind = domain.UsageMeasurementUnknown
	if err := s.ApplyUsageChunk(ctx, source.ID, 20, now.Add(time.Second), domain.SourceCursorState{ByteOffset: 30, State: domain.UsageSourceActive, UpdatedAt: now.Add(2 * time.Second)}, []domain.ModelUsageEvent{kindConflict}); !errors.Is(err, domain.ErrUsageSourceEventConflict) {
		t.Fatalf("measurement kind replay err = %v, want source conflict", err)
	}
}

func TestApplyUsageChunkLegacyNullProviderReplayUsesGenericTokenFacts(t *testing.T) {
	dataDir := t.TempDir()
	s := sqlitetest.MustOpenAt(t, dataDir)
	ctx := context.Background()
	sess := seedUsageSession(t, s, domain.HarnessCodex)
	now := time.Unix(1700000000, 0).UTC()
	source := seedUsageSource(t, s, sess, now)
	raw, err := sql.Open("sqlite", "file:"+filepath.Join(dataDir, "ao.db"))
	if err != nil {
		t.Fatalf("open raw sqlite: %v", err)
	}
	t.Cleanup(func() { _ = raw.Close() })
	if _, err := raw.Exec(`
INSERT INTO model_usage_events (
    binding_id, usage_source_id, provider_id, billing_provider_id, model_id,
    usage_measurement_kind, input_tokens, cached_input_tokens,
    uncached_input_tokens, output_tokens, provider_usage_json, source_event_key
) VALUES (?, ?, 'openai', NULL, 'gpt-5', 'native_reported', 20, 5, 15, 4, NULL, 'legacy-event')`, source.BindingID, source.ID); err != nil {
		t.Fatalf("seed legacy event: %v", err)
	}
	replay := usageEvent("legacy-event", canonicalUsageTokens(20, 5, 15, 4))
	replay.BillingProviderID = "openai"
	replay.BillingProviderSource = domain.UsageBillingProviderObserved
	if err := s.ApplyUsageChunk(ctx, source.ID, 0, source.UpdatedAt, domain.SourceCursorState{
		ByteOffset: 10, State: domain.UsageSourceActive, UpdatedAt: now,
	}, []domain.ModelUsageEvent{replay}); err != nil {
		t.Fatalf("legacy replay conflict: %v", err)
	}
}

func TestApplyUsageChunkRejectsBlankProviderOnNewEvent(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	sess := seedUsageSession(t, s, domain.HarnessCodex)
	now := time.Unix(1700000000, 0).UTC()
	source := seedUsageSource(t, s, sess, now)
	event := usageEvent("event-blank-provider", canonicalUsageTokens(1, 0, 1, 1))
	event.ProviderID = "  "
	if err := s.ApplyUsageChunk(ctx, source.ID, 0, source.UpdatedAt, domain.SourceCursorState{
		ByteOffset: 10, State: domain.UsageSourceActive, UpdatedAt: now,
	}, []domain.ModelUsageEvent{event}); err == nil {
		t.Fatal("blank provider event was persisted")
	}
	assertUsageSourceOffset(t, s, source.ID, 0)
}

func TestApplyUsageChunkRejectsConflictsAndPreservesCursor(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	sess := seedUsageSession(t, s, domain.HarnessCodex)
	now := time.Unix(1700000000, 0).UTC()
	source := seedUsageSource(t, s, sess, now)

	if err := s.ApplyUsageChunk(ctx, source.ID, 0, source.UpdatedAt, domain.SourceCursorState{ByteOffset: 50, State: domain.UsageSourceActive, UpdatedAt: now}, []domain.ModelUsageEvent{
		usageEvent("event-1", canonicalUsageTokens(10, 0, 10, 1)),
	}); err != nil {
		t.Fatalf("seed event: %v", err)
	}

	conflict := usageEvent("event-1", canonicalUsageTokens(11, 0, 11, 1))
	err := s.ApplyUsageChunk(ctx, source.ID, 50, now, domain.SourceCursorState{ByteOffset: 80, State: domain.UsageSourceActive, UpdatedAt: now}, []domain.ModelUsageEvent{
		usageEvent("event-2", canonicalUsageTokens(4, 0, 4, 1)),
		conflict,
	})
	if !errors.Is(err, domain.ErrUsageSourceEventConflict) {
		t.Fatalf("conflict err = %v, want ErrUsageSourceEventConflict", err)
	}
	assertUsageSourceOffset(t, s, source.ID, 50)
	aggregates, err := s.ListUsageModelAggregates(ctx, sess.ID)
	mustNoError(t, err)
	if len(aggregates) != 1 || usageTokenValue(aggregates[0].Tokens.InputTokens)+usageTokenValue(aggregates[0].Tokens.OutputTokens) != 11 {
		t.Fatalf("rolled-back chunk persisted events: %+v", aggregates)
	}

	bad := usageEvent("event-2", canonicalUsageTokens(10, 11, 10, 1))
	if err := s.ApplyUsageChunk(ctx, source.ID, 50, now, domain.SourceCursorState{ByteOffset: 90, State: domain.UsageSourceActive, UpdatedAt: now}, []domain.ModelUsageEvent{bad}); err == nil {
		t.Fatal("expected invalid event insert to fail")
	}
	assertUsageSourceOffset(t, s, source.ID, 50)

	if err := s.ApplyUsageChunk(ctx, source.ID, 0, now, domain.SourceCursorState{ByteOffset: 60, State: domain.UsageSourceActive, UpdatedAt: now}, nil); !errors.Is(err, domain.ErrUsageSourceOffsetConflict) {
		t.Fatalf("offset err = %v, want ErrUsageSourceOffsetConflict", err)
	}
	assertUsageSourceOffset(t, s, source.ID, 50)
}

func TestApplyUsageChunkProviderUsageConflictsRollback(t *testing.T) {
	tests := []struct {
		name        string
		harness     domain.AgentHarness
		wantInput   int64
		wantOutput  int64
		baseEvent   func(string) domain.ModelUsageEvent
		conflicting func(string) domain.ModelUsageEvent
	}{
		{
			name: "OpenAI", harness: domain.HarnessCodex, wantInput: 10, wantOutput: 1,
			baseEvent: func(key string) domain.ModelUsageEvent {
				return usageEvent(key, canonicalUsageTokens(10, 0, 10, 1))
			},
			conflicting: func(key string) domain.ModelUsageEvent {
				event := usageEvent(key, canonicalUsageTokens(10, 0, 10, 1))
				event.ProviderUsageJSON = codexProviderUsage(0, 1)
				return event
			},
		},
		{
			name: "Anthropic", harness: domain.HarnessClaudeCode, wantInput: 20, wantOutput: 4,
			baseEvent: func(key string) domain.ModelUsageEvent {
				return anthropicUsageEvent(key, 10, 3, 7, 4)
			},
			conflicting: func(key string) domain.ModelUsageEvent {
				event := anthropicUsageEvent(key, 10, 3, 7, 4)
				event.ProviderUsageJSON = anthropicProviderUsage(10, 4, nil, nil)
				return event
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			s := newTestStore(t)
			ctx := context.Background()
			sess := seedUsageSession(t, s, test.harness)
			now := time.Unix(1700000000, 0).UTC()
			source := seedUsageSource(t, s, sess, now)
			if err := s.ApplyUsageChunk(ctx, source.ID, 0, source.UpdatedAt, domain.SourceCursorState{
				ByteOffset: 50, State: domain.UsageSourceActive, UpdatedAt: now,
			}, []domain.ModelUsageEvent{test.baseEvent("event-1")}); err != nil {
				t.Fatalf("seed provider event: %v", err)
			}

			err := s.ApplyUsageChunk(ctx, source.ID, 50, now, domain.SourceCursorState{
				ByteOffset: 80, State: domain.UsageSourceActive, UpdatedAt: now.Add(time.Second),
			}, []domain.ModelUsageEvent{test.baseEvent("event-2"), test.conflicting("event-1")})
			if !errors.Is(err, domain.ErrUsageSourceEventConflict) {
				t.Fatalf("provider conflict err = %v, want ErrUsageSourceEventConflict", err)
			}
			assertUsageSourceOffset(t, s, source.ID, 50)
			aggregates, err := s.ListUsageModelAggregates(ctx, sess.ID)
			mustNoError(t, err)
			if len(aggregates) != 1 || usageTokenValue(aggregates[0].Tokens.InputTokens) != test.wantInput ||
				usageTokenValue(aggregates[0].Tokens.OutputTokens) != test.wantOutput {
				t.Fatalf("provider conflict persisted partial chunk: %+v", aggregates)
			}
		})
	}
}

// An event stored before the bounded object was captured has provider_usage_json
// NULL. Replaying its durable prefix must fill that in rather than either
// rejecting the event or inserting a duplicate.
func TestApplyUsageChunkProviderUsageEnrichmentAdvancesCursorWithoutDuplicate(t *testing.T) {
	tests := []struct {
		name       string
		harness    domain.AgentHarness
		wantInput  int64
		wantOutput int64
		richer     func() domain.ModelUsageEvent
	}{
		{
			name: "OpenAI", harness: domain.HarnessCodex, wantInput: 10, wantOutput: 1,
			richer: func() domain.ModelUsageEvent {
				event := usageEvent("event-1", canonicalUsageTokens(10, 0, 10, 1))
				event.ProviderUsageJSON = codexProviderUsage(0, 1)
				return event
			},
		},
		{
			name: "Anthropic", harness: domain.HarnessClaudeCode, wantInput: 20, wantOutput: 4,
			richer: func() domain.ModelUsageEvent {
				fiveM, oneH := int64(2), int64(1)
				event := anthropicUsageEvent("event-1", 10, 3, 7, 4)
				event.ProviderUsageJSON = anthropicProviderUsage(10, 3, &fiveM, &oneH)
				return event
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			dataDir := t.TempDir()
			s := sqlitetest.MustOpenAt(t, dataDir)
			ctx := context.Background()
			sess := seedUsageSession(t, s, test.harness)
			now := time.Unix(1700000000, 0).UTC()
			source := seedUsageSource(t, s, sess, now)

			base := test.richer()
			base.ProviderUsageJSON = ""
			if err := s.ApplyUsageChunk(ctx, source.ID, 0, source.UpdatedAt, domain.SourceCursorState{
				ByteOffset: 50, State: domain.UsageSourceActive, UpdatedAt: now,
			}, []domain.ModelUsageEvent{base}); err != nil {
				t.Fatalf("seed provider event: %v", err)
			}
			if err := s.ApplyUsageChunk(ctx, source.ID, 50, now, domain.SourceCursorState{
				ByteOffset: 80, State: domain.UsageSourceActive, UpdatedAt: now.Add(time.Second),
			}, []domain.ModelUsageEvent{test.richer()}); err != nil {
				t.Fatalf("enrich provider event: %v", err)
			}
			assertUsageSourceOffset(t, s, source.ID, 80)
			aggregates, err := s.ListUsageModelAggregates(ctx, sess.ID)
			mustNoError(t, err)
			if len(aggregates) != 1 || usageTokenValue(aggregates[0].Tokens.InputTokens) != test.wantInput ||
				usageTokenValue(aggregates[0].Tokens.OutputTokens) != test.wantOutput {
				t.Fatalf("enrichment duplicated provider event: %+v", aggregates)
			}
			if stored := readStoredProviderUsage(t, dataDir, "event-1"); stored != test.richer().ProviderUsageJSON {
				t.Fatalf("stored provider usage = %q, want the replayed object", stored)
			}
		})
	}
}

func readStoredProviderUsage(t *testing.T, dataDir, sourceEventKey string) string {
	t.Helper()
	raw, err := sql.Open("sqlite", "file:"+filepath.Join(dataDir, "ao.db"))
	if err != nil {
		t.Fatalf("open raw sqlite: %v", err)
	}
	t.Cleanup(func() { _ = raw.Close() })
	var stored sql.NullString
	if err := raw.QueryRow(
		`SELECT provider_usage_json FROM model_usage_events WHERE source_event_key = ?`, sourceEventKey,
	).Scan(&stored); err != nil {
		t.Fatalf("read stored provider usage: %v", err)
	}
	return stored.String
}

func assertUsageSourceOffset(t *testing.T, s *sqlite.Store, sourceID int64, want int64) {
	t.Helper()
	got, ok, err := s.GetUsageSourceForIngestion(context.Background(), sourceID)
	if err != nil || !ok {
		t.Fatalf("get usage source: ok=%v err=%v", ok, err)
	}
	if got.Source.ByteOffset != want {
		t.Fatalf("source offset = %d, want %d", got.Source.ByteOffset, want)
	}
}

// Break caught: a physically replaced transcript re-emits the same logical event
// under the same stable key, so replay deduplicates against the row the retired
// generation left behind and the row keeps pointing at that generation. The
// legacy repairer skips a source retired as artifact_replaced and the
// replacement owns no row for the event, so an attribution that never landed
// could never land — the cost stayed NULL for the life of the row.
func TestApplyUsageChunkRehomesAnOpenDuplicateToTheReplacementSource(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	sess := seedUsageSession(t, s, domain.HarnessClaudeCode)
	now := time.Unix(1700000000, 0).UTC()
	retired := seedUsageSource(t, s, sess, now)

	// Unattributed on the original generation, exactly what the repairer exists
	// to finish.
	event := anthropicUsageEvent("replaced-event", 5, 10, 5, 4)
	mustNoError(t, s.ApplyUsageChunk(ctx, retired.ID, 0, retired.UpdatedAt, domain.SourceCursorState{
		ByteOffset: 10, State: domain.UsageSourceActive, UpdatedAt: now,
	}, []domain.ModelUsageEvent{event}), "seed unattributed event")

	replacement, err := s.ReplaceUsageSource(ctx, retired.ID, domain.UsageErrorArtifactReplaced, domain.UsageSourceRecord{
		BindingID:       retired.BindingID,
		Kind:            retired.Kind,
		NativeSessionID: retired.NativeSessionID,
		ArtifactPath:    retired.ArtifactPath,
		FileIdentity:    retired.FileIdentity + "-next",
		Generation:      retired.Generation + 1,
		State:           domain.UsageSourcePending,
		UpdatedAt:       now.Add(time.Second),
	}, now.Add(time.Second))
	mustNoError(t, err, "replace source")

	// The replacement replays a byte-identical logical event.
	mustNoError(t, s.ApplyUsageChunk(ctx, replacement.ID, 0, replacement.UpdatedAt, domain.SourceCursorState{
		ByteOffset: 10, State: domain.UsageSourceActive, UpdatedAt: now.Add(2 * time.Second),
	}, []domain.ModelUsageEvent{event}), "replay onto the replacement")

	assertHomedTo := func(want int64, why string) {
		t.Helper()
		candidates, err := s.ListLegacyUsageEvents(ctx, want)
		mustNoError(t, err, "list legacy events")
		if len(candidates) != 1 {
			t.Fatalf("%s: source %d owns %d open events, want 1", why, want, len(candidates))
		}
	}
	assertHomedTo(replacement.ID, "after replacement replay")

	sources, err := s.ListLegacyUsageSources(ctx)
	mustNoError(t, err, "list legacy sources")
	for _, candidate := range sources {
		if candidate.Source.ID == retired.ID {
			t.Fatal("the retired generation still owns the open event, where repair will never reach it")
		}
	}

	// Idempotent: replaying again neither duplicates the row nor moves it back.
	mustNoError(t, s.ApplyUsageChunk(ctx, replacement.ID, 10, now.Add(2*time.Second), domain.SourceCursorState{
		ByteOffset: 20, State: domain.UsageSourceActive, UpdatedAt: now.Add(3 * time.Second),
	}, []domain.ModelUsageEvent{event}), "replay twice")
	assertHomedTo(replacement.ID, "after a repeated replay")

	open, err := s.HasOpenUsageAttribution(ctx, replacement.ID)
	mustNoError(t, err, "check open attribution")
	if !open {
		t.Fatal("the rehomed row is not reported open, so ingestion will not ask for a repair pass")
	}
}

// An inferred attribution is open everywhere else, so it has to move too:
// stranded on a retired generation it keeps a guessed provider and the cost
// derived from it, where no observation can reach either.
func TestApplyUsageChunkRehomesAnInferredDuplicateToTheReplacementSource(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	sess := seedUsageSession(t, s, domain.HarnessClaudeCode)
	now := time.Unix(1700000000, 0).UTC()
	retired := seedUsageSource(t, s, sess, now)

	event := anthropicUsageEvent("inferred-event", 5, 10, 5, 4)
	event.BillingProviderID = "anthropic"
	event.BillingProviderSource = domain.UsageBillingProviderInferred
	mustNoError(t, s.ApplyUsageChunk(ctx, retired.ID, 0, retired.UpdatedAt, domain.SourceCursorState{
		ByteOffset: 10, State: domain.UsageSourceActive, UpdatedAt: now,
	}, []domain.ModelUsageEvent{event}), "seed inferred event")

	replacement, err := s.ReplaceUsageSource(ctx, retired.ID, domain.UsageErrorArtifactReplaced, domain.UsageSourceRecord{
		BindingID:       retired.BindingID,
		Kind:            retired.Kind,
		NativeSessionID: retired.NativeSessionID,
		ArtifactPath:    retired.ArtifactPath,
		FileIdentity:    retired.FileIdentity + "-next",
		Generation:      retired.Generation + 1,
		State:           domain.UsageSourcePending,
		UpdatedAt:       now.Add(time.Second),
	}, now.Add(time.Second))
	mustNoError(t, err, "replace source")

	mustNoError(t, s.ApplyUsageChunk(ctx, replacement.ID, 0, replacement.UpdatedAt, domain.SourceCursorState{
		ByteOffset: 10, State: domain.UsageSourceActive, UpdatedAt: now.Add(2 * time.Second),
	}, []domain.ModelUsageEvent{event}), "replay onto the replacement")

	candidates, err := s.ListLegacyUsageEvents(ctx, replacement.ID)
	mustNoError(t, err, "list legacy events")
	if len(candidates) != 1 || candidates[0].BillingProviderSource != domain.UsageBillingProviderInferred {
		t.Fatalf("replacement owns %d open events, want the inferred one: %+v", len(candidates), candidates)
	}
	stranded, err := s.ListLegacyUsageEvents(ctx, retired.ID)
	mustNoError(t, err, "list retired events")
	if len(stranded) != 0 {
		t.Fatalf("the retired generation kept %d open events", len(stranded))
	}
}

// Break caught: replay used to compare the inferred provider with the newly
// observed provider before rehoming the stable event, rejecting the evidence
// that should replace the inference and its provider-specific cost.
func TestApplyUsageChunkPromotesRehomedInferenceToObservedProvider(t *testing.T) {
	dataDir := t.TempDir()
	s := sqlitetest.MustOpenAt(t, dataDir)
	ctx := context.Background()
	sess := seedUsageSession(t, s, domain.HarnessClaudeCode)
	now := time.Unix(1700000000, 0).UTC()
	retired := seedUsageSource(t, s, sess, now)

	anthropicInputCost, anthropicCachedCost, anthropicOutputCost, anthropicTotal := int64(11), int64(3), int64(5), int64(19)
	inferred := anthropicUsageEvent("provider-promotion", 5, 10, 5, 4)
	inferred.BillingProviderID = "anthropic"
	inferred.BillingProviderSource = domain.UsageBillingProviderInferred
	inferred.Costs = domain.UsageEventCosts{
		InputCostNanos:       &anthropicInputCost,
		CachedInputCostNanos: &anthropicCachedCost,
		OutputCostNanos:      &anthropicOutputCost,
		EstimatedCostNanos:   &anthropicTotal,
		PricingVersion:       "anthropic-v1",
	}
	mustNoError(t, s.ApplyUsageChunk(ctx, retired.ID, 0, retired.UpdatedAt, domain.SourceCursorState{
		ByteOffset: 10, State: domain.UsageSourceActive, UpdatedAt: now,
	}, []domain.ModelUsageEvent{inferred}), "seed inferred Anthropic event")

	replacement, err := s.ReplaceUsageSource(ctx, retired.ID, domain.UsageErrorArtifactReplaced, domain.UsageSourceRecord{
		BindingID:       retired.BindingID,
		Kind:            retired.Kind,
		NativeSessionID: retired.NativeSessionID,
		ArtifactPath:    retired.ArtifactPath,
		FileIdentity:    retired.FileIdentity + "-next",
		Generation:      retired.Generation + 1,
		State:           domain.UsageSourcePending,
		UpdatedAt:       now.Add(time.Second),
	}, now.Add(time.Second))
	mustNoError(t, err, "replace source")

	zaiInputCost, zaiCachedCost, zaiOutputCost, zaiTotal := int64(23), int64(3), int64(5), int64(31)
	observed := inferred
	observed.BillingProviderID = "zai"
	observed.BillingProviderSource = domain.UsageBillingProviderObserved
	observed.Costs = domain.UsageEventCosts{
		InputCostNanos:       &zaiInputCost,
		CachedInputCostNanos: &zaiCachedCost,
		OutputCostNanos:      &zaiOutputCost,
		EstimatedCostNanos:   &zaiTotal,
		PricingVersion:       "zai-v2",
	}
	mustNoError(t, s.ApplyUsageChunk(ctx, replacement.ID, 0, replacement.UpdatedAt, domain.SourceCursorState{
		ByteOffset: 10, State: domain.UsageSourceActive, UpdatedAt: now.Add(2 * time.Second),
	}, []domain.ModelUsageEvent{observed}), "promote replayed event to observed Z.AI")

	raw, err := sql.Open("sqlite", "file:"+filepath.Join(dataDir, "ao.db"))
	mustNoError(t, err, "open raw sqlite")
	t.Cleanup(func() { _ = raw.Close() })
	var sourceID, inputCost, cachedCost, outputCost, total int64
	var provider, providerSource, version string
	mustNoError(t, raw.QueryRow(`
SELECT usage_source_id, billing_provider_id, billing_provider_source,
       input_cost_nanos, cached_input_cost_nanos, output_cost_nanos,
       estimated_cost_nanos, pricing_version
FROM model_usage_events
WHERE source_event_key = 'provider-promotion'`).Scan(
		&sourceID, &provider, &providerSource, &inputCost, &cachedCost, &outputCost, &total, &version,
	), "read promoted event")
	if sourceID != replacement.ID || provider != "zai" || providerSource != "observed" ||
		inputCost != zaiInputCost || cachedCost != zaiCachedCost || outputCost != zaiOutputCost ||
		total != zaiTotal || version != "zai-v2" {
		t.Fatalf("promoted event = source %d provider %q/%q costs %d/%d/%d/%d version %q; want source %d zai/observed costs %d/%d/%d/%d version zai-v2",
			sourceID, provider, providerSource, inputCost, cachedCost, outputCost, total, version,
			replacement.ID, zaiInputCost, zaiCachedCost, zaiOutputCost, zaiTotal)
	}
	open, err := s.HasOpenUsageAttribution(ctx, replacement.ID)
	mustNoError(t, err, "check promoted attribution")
	if open {
		t.Fatal("observed replacement remains open for attribution repair")
	}
}
