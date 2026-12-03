package store_test

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/cdc"
	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/storage/sqlite"
	"tallpine.eu/tallpine/backend/internal/testenv"
)

func assertUsageSessionUpdatedEvents(
	t *testing.T,
	s *sqlite.Store,
	after int64,
	session domain.SessionRecord,
	want int,
) {
	t.Helper()
	events, err := s.EventsAfter(context.Background(), after, 100)
	mustNoError(t, err)
	if len(events) != want {
		t.Fatalf("events = %+v, want %d", events, want)
	}
	for _, event := range events {
		if event.Type != cdc.EventSessionUpdated ||
			event.ProjectID != string(session.ProjectID) ||
			event.SessionID != string(session.ID) {
			t.Fatalf("decoded usage event = %+v", event)
		}
		var payload map[string]any
		mustNoError(t, json.Unmarshal(event.Payload, &payload))
		if payload["id"] != string(session.ID) || len(payload) != 1 {
			t.Fatalf("usage event payload = %v, want id-only payload", payload)
		}
	}
}

func seedUsageSession(t *testing.T, s *sqlite.Store, harness domain.AgentHarness) domain.SessionRecord {
	t.Helper()
	ctx := context.Background()
	seedProject(t, s, "usage")
	rec := sampleRecord("usage")
	rec.Harness = harness
	got, err := s.CreateSession(ctx, rec)
	mustNoError(t, err, "create usage session")
	return got
}

func seedUsageSource(t *testing.T, s *sqlite.Store, sess domain.SessionRecord, now time.Time) domain.UsageSourceRecord {
	t.Helper()
	initialModelID := "gpt-5"
	sourceKind := domain.UsageSourceCodexRollout
	artifactPath := "/tmp/codex/rollout.jsonl"
	if sess.Harness == domain.HarnessClaudeCode {
		initialModelID = "claude-x"
		sourceKind = domain.UsageSourceClaudeMain
		artifactPath = "/tmp/claude/transcript.jsonl"
	}
	binding := mustUpsertUsageBinding(t, s, sess, now, domain.UsageBindingRecord{
		NativeRootID:   "root-thread",
		InitialModelID: initialModelID,
		State:          domain.UsageBindingActive,
	})
	return mustInsertUsageSource(t, s, now, domain.UsageSourceRecord{
		BindingID:       binding.ID,
		Kind:            sourceKind,
		NativeSessionID: "child-thread",
		ArtifactPath:    artifactPath,
		FileIdentity:    "dev:ino",
		State:           domain.UsageSourcePending,
	})
}

func mustUpsertUsageBinding(
	t *testing.T,
	s *sqlite.Store,
	session domain.SessionRecord,
	now time.Time,
	record domain.UsageBindingRecord,
) domain.UsageBindingRecord {
	t.Helper()
	record.SessionID = session.ID
	record.Harness = session.Harness
	if record.UpdatedAt.IsZero() {
		record.UpdatedAt = now
	}
	binding, err := s.UpsertUsageBinding(context.Background(), record)
	mustNoError(t, err)
	return binding
}

func mustInsertUsageSource(
	t *testing.T,
	s *sqlite.Store,
	now time.Time,
	record domain.UsageSourceRecord,
) domain.UsageSourceRecord {
	t.Helper()
	if record.UpdatedAt.IsZero() {
		record.UpdatedAt = now
	}
	source, err := s.InsertUsageSource(context.Background(), record)
	mustNoError(t, err)
	return source
}

func usageEvent(key string, tokens domain.UsageTokenMetrics) domain.ModelUsageEvent {
	return domain.ModelUsageEvent{
		ProviderID:        domain.UsageProviderOpenAI,
		ModelID:           "gpt-5",
		MeasurementKind:   domain.UsageMeasurementNativeReported,
		Tokens:            tokens,
		ProviderUsageJSON: codexProviderUsage(0, 0),
		SourceEventKey:    key,
	}
}

// codexProviderUsage is payload.info reduced to the per-event vector the store
// round-trips and pricing later reads.
func codexProviderUsage(cacheWrite, reasoning int64) string {
	return fmt.Sprintf(
		`{"last_token_usage":{"cache_write_input_tokens":%d,"reasoning_output_tokens":%d}}`,
		cacheWrite, reasoning,
	)
}

func anthropicProviderUsage(directInput, cacheCreationInput int64, fiveM, oneH *int64) string {
	usage := map[string]any{
		"input_tokens":                directInput,
		"cache_creation_input_tokens": cacheCreationInput,
	}
	if fiveM != nil && oneH != nil {
		usage["cache_creation"] = map[string]any{
			"ephemeral_5m_input_tokens": *fiveM, "ephemeral_1h_input_tokens": *oneH,
		}
	}
	encoded, err := json.Marshal(usage)
	if err != nil {
		panic(err)
	}
	return string(encoded)
}

func anthropicUsageEvent(key string, directInput, cacheCreationInput, cachedInput, output int64) domain.ModelUsageEvent {
	input := directInput + cacheCreationInput + cachedInput
	uncachedInput := directInput + cacheCreationInput
	return domain.ModelUsageEvent{
		ProviderID:        domain.UsageProviderAnthropic,
		ModelID:           "claude-x",
		MeasurementKind:   domain.UsageMeasurementNativeReported,
		Tokens:            canonicalUsageTokens(input, cachedInput, uncachedInput, output),
		ProviderUsageJSON: anthropicProviderUsage(directInput, cacheCreationInput, nil, nil),
		SourceEventKey:    key,
	}
}

func canonicalUsageTokens(input, cachedInput, uncachedInput, output int64) domain.UsageTokenMetrics {
	return domain.UsageTokenMetrics{
		InputTokens: &input, CachedInputTokens: &cachedInput, UncachedInputTokens: &uncachedInput,
		OutputTokens: &output,
	}
}

func usageTokenValue(value *int64) int64 {
	if value == nil {
		return -1
	}
	return *value
}

var mustNoError = testenv.MustNoError
