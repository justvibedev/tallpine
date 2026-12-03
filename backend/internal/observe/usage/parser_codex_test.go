package usage

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/domain"
)

func TestParseCodexCumulativeDeltasAndRepeats(t *testing.T) {
	now := time.Unix(1700000000, 0).UTC()
	source := usageSource(domain.UsageSourceCodexRollout)
	records := []jsonlRecord{
		{Offset: 0, Data: []byte(`{"type":"session_meta","payload":{"model_provider":"openai"}}`)},
		{Offset: 100, Data: []byte(`{"type":"turn_context","payload":{"model":"gpt-5.6"}}`)},
		{Offset: 200, Data: codexTokenLine("2026-07-01T10:00:00Z", 100, 60, 10, 20, 5)},
		{Offset: 300, Data: codexTokenLine("2026-07-01T10:00:01Z", 100, 60, 10, 20, 5)},
		{Offset: 400, Data: codexTokenLine("2026-07-01T10:00:02Z", 160, 90, 10, 35, 8)},
	}
	result := parseRecords(source, records, 500, now)
	if len(result.Events) != 2 {
		t.Fatalf("events = %d, want 2", len(result.Events))
	}
	if got := result.Events[0].Tokens; tokenValue(got.InputTokens) != 100 || tokenValue(got.UncachedInputTokens) != 40 ||
		tokenValue(got.CachedInputTokens) != 60 || tokenValue(got.OutputTokens) != 20 {
		t.Fatalf("first tokens = %+v", got)
	}
	if got := result.Events[1].Tokens; tokenValue(got.InputTokens) != 60 || tokenValue(got.UncachedInputTokens) != 30 ||
		tokenValue(got.CachedInputTokens) != 30 || tokenValue(got.OutputTokens) != 15 {
		t.Fatalf("delta tokens = %+v", got)
	}
	// Each event stores payload.info exactly as emitted. These records carry only
	// cumulative counters, so the stored object holds the running totals the
	// event was derived from, not the derived delta.
	for index, wantCumulativeInput := range []int64{100, 160} {
		stored := result.Events[index].ProviderUsageJSON
		if providerUsageTokens(t, stored, "total_token_usage", "input_tokens") != wantCumulativeInput {
			t.Fatalf("event %d provider usage = %s, want cumulative input %d", index, stored, wantCumulativeInput)
		}
		if providerUsageValue(t, stored, "last_token_usage") != nil {
			t.Fatalf("event %d provider usage invented a per-event vector: %s", index, stored)
		}
	}
	state := parserStateFromResult(t, result, domain.UsageSourceCodexRollout)
	if state.Codex.Baseline.InputTokens != 160 || state.Codex.ModelID != "gpt-5.6" || state.Codex.Provider != "openai" {
		t.Fatalf("parser state = %+v", state.Codex)
	}
}

// Break caught: rejecting an oversized native object must not leave behind an
// Tallpine-only fragment that looks like the complete provider usage record.
func TestParseCodexOversizedCumulativeUsageStaysAbsent(t *testing.T) {
	source := usageSource(domain.UsageSourceCodexRollout)
	padding := strings.Repeat("x", maxProviderUsageBytes)
	records := []jsonlRecord{
		{Data: codexTokenLine("2026-07-01T10:00:00Z", 100, 60, 10, 20, 5)},
		{Data: []byte(fmt.Sprintf(
			`{"timestamp":"2026-07-01T10:00:01Z","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":160,"cached_input_tokens":90,"cache_write_input_tokens":15,"output_tokens":35,"reasoning_output_tokens":8,"total_tokens":195},"padding":%q}}}`,
			padding,
		))},
	}

	result := parseRecords(source, records, 20_000, time.Unix(1700000000, 0).UTC())
	if len(result.Events) != 2 {
		t.Fatalf("events = %d, want 2", len(result.Events))
	}
	got := result.Events[1]
	if got.ProviderUsageJSON != "" {
		t.Fatalf("oversized provider usage became a partial object: %s", got.ProviderUsageJSON)
	}
	if tokenValue(got.Tokens.InputTokens) != 60 || tokenValue(got.Tokens.CachedInputTokens) != 30 ||
		tokenValue(got.Tokens.UncachedInputTokens) != 30 || tokenValue(got.Tokens.OutputTokens) != 15 {
		t.Fatalf("dropping the object must not drop the neutral delta: %+v", got.Tokens)
	}
}

func TestParseCodexSessionMetaProviderAppliesOnlyToSubsequentEvents(t *testing.T) {
	source := usageSource(domain.UsageSourceCodexRollout)
	result := parseRecords(source, []jsonlRecord{
		{Data: []byte(`{"type":"turn_context","payload":{"model":"gpt-a"}}`)},
		{Data: codexTokenLine("2026-07-01T10:00:00Z", 10, 5, 0, 2, 1)},
		{Data: []byte(`{"type":"session_meta","payload":{"model_provider":" openai "}}`)},
		{Data: codexTokenLine("2026-07-01T10:01:00Z", 20, 10, 0, 4, 2)},
		{Data: []byte(`{"type":"session_meta","payload":{"model_provider":" azure "}}`)},
		{Data: codexTokenLine("2026-07-01T10:02:00Z", 30, 15, 0, 6, 3)},
	}, 500, time.Unix(1700000000, 0).UTC())
	if len(result.Events) != 3 ||
		result.Events[0].BillingProviderID != "" ||
		result.Events[1].BillingProviderID != "openai" ||
		result.Events[2].BillingProviderID != "azure" {
		t.Fatalf("billing provider sequence = %+v", result.Events)
	}
	state := parserStateFromResult(t, result, domain.UsageSourceCodexRollout)
	if state.Codex.Provider != "azure" {
		t.Fatalf("retained provider = %q", state.Codex.Provider)
	}
}

func TestParseCodexReferenceUsageReconcilesLastAndCumulativeTotals(t *testing.T) {
	source := usageSource(domain.UsageSourceCodexRollout)
	records := []jsonlRecord{
		{Data: []byte(`{"type":"turn_context","payload":{"model":"gpt-5.5"}}`)},
		{Data: codexTokenLineWithLast("2026-08-20T10:00:00Z", codexTokenVector{InputTokens: 16568, CachedInputTokens: 4480, OutputTokens: 638, ReasoningOutputTokens: 148, TotalTokens: 17206}, codexTokenVector{InputTokens: 16568, CachedInputTokens: 4480, OutputTokens: 638, ReasoningOutputTokens: 148, TotalTokens: 17206})},
		{Data: codexTokenLineWithLast("2026-08-20T10:01:00Z", codexTokenVector{InputTokens: 22673, CachedInputTokens: 4480, OutputTokens: 1895, ReasoningOutputTokens: 516, TotalTokens: 24568}, codexTokenVector{InputTokens: 39241, CachedInputTokens: 8960, OutputTokens: 2533, ReasoningOutputTokens: 664, TotalTokens: 41774})},
		{Data: codexTokenLineWithLast("2026-08-20T10:02:00Z", codexTokenVector{InputTokens: 24325, CachedInputTokens: 21888, OutputTokens: 2525, ReasoningOutputTokens: 516, TotalTokens: 26850}, codexTokenVector{InputTokens: 63566, CachedInputTokens: 30848, OutputTokens: 5058, ReasoningOutputTokens: 1180, TotalTokens: 68624})},
	}

	result := parseRecords(source, records, 1000, time.Unix(1700000000, 0).UTC())
	if len(result.Events) != 3 || result.Cursor.AnomalyCount != 0 {
		t.Fatalf("result = %+v, want three reconciled events", result)
	}
	assertCanonicalEventTotals(t, result.Events, 63566, 30848, 32718, 5058)
	// last_token_usage is the per-event vector, so the reasoning and cache-write
	// subsets pricing needs are recoverable from each stored object.
	var reasoning, cacheWrite int64
	for _, event := range result.Events {
		if event.ProviderID != domain.UsageProviderOpenAI || event.ProviderUsageJSON == "" {
			t.Fatalf("provider mapping = %+v", event)
		}
		reasoning += providerUsageTokens(t, event.ProviderUsageJSON, "last_token_usage", "reasoning_output_tokens")
		cacheWrite += providerUsageTokens(t, event.ProviderUsageJSON, "last_token_usage", "cache_write_input_tokens")
	}
	if reasoning != 1180 || cacheWrite != 0 {
		t.Fatalf("OpenAI usage = reasoning:%d cache-write:%d", reasoning, cacheWrite)
	}
	if last := result.Events[2].ProviderUsageJSON; providerUsageTokens(t, last, "total_token_usage", "total_tokens") != 68624 {
		t.Fatalf("cumulative counters must survive beside the per-event vector: %s", last)
	}
}

func TestParseCodexOptionalReportedTotalDoesNotDropDeltas(t *testing.T) {
	source := usageSource(domain.UsageSourceCodexRollout)
	records := []jsonlRecord{
		{Data: []byte(`{"type":"turn_context","payload":{"model":"gpt-5.6"}}`)},
		{Data: codexTokenLineWithTotal("2026-08-20T10:00:00Z", codexTokenVector{InputTokens: 100, CachedInputTokens: 60, OutputTokens: 20, ReasoningOutputTokens: 5, TotalTokens: 120})},
		{Data: codexTokenLineWithTotal("2026-08-20T10:01:00Z", codexTokenVector{InputTokens: 160, CachedInputTokens: 90, OutputTokens: 35, ReasoningOutputTokens: 8})},
		{Data: codexTokenLineWithTotal("2026-08-20T10:02:00Z", codexTokenVector{InputTokens: 200, CachedInputTokens: 100, OutputTokens: 50, ReasoningOutputTokens: 10, TotalTokens: 250})},
	}

	result := parseRecords(source, records, 1000, time.Unix(1700000000, 0).UTC())
	if len(result.Events) != 3 || result.Cursor.AnomalyCount != 0 {
		t.Fatalf("result = %+v, want three clean events", result)
	}
	assertCanonicalEventTotals(t, result.Events, 200, 100, 100, 50)
	// An optional field the CLI omitted stays absent rather than being
	// manufactured as a zero.
	if first := providerUsageValue(t, result.Events[0].ProviderUsageJSON, "total_token_usage", "total_tokens"); first == nil || *first != 120 {
		t.Fatalf("first reported total = %v, want 120", first)
	}
	if middle := providerUsageValue(t, result.Events[1].ProviderUsageJSON, "total_token_usage", "total_tokens"); middle == nil || *middle != 0 {
		t.Fatalf("omitted reported total = %v, want the vector's own zero", middle)
	}
	if last := providerUsageValue(t, result.Events[2].ProviderUsageJSON, "total_token_usage", "total_tokens"); last == nil || *last != 250 {
		t.Fatalf("reported total after missing value = %v, want the cumulative 250", last)
	}
	state := parserStateFromResult(t, result, domain.UsageSourceCodexRollout)
	if state.Codex.Baseline.TotalTokens != 250 {
		t.Fatalf("baseline = %+v, want latest cumulative total", state.Codex.Baseline)
	}
}

func TestParseCodexRejectedDeltaDoesNotAdvanceBaseline(t *testing.T) {
	source := usageSource(domain.UsageSourceCodexRollout)
	records := []jsonlRecord{
		{Data: codexTokenLineWithTotal("2026-08-20T10:00:00Z", codexTokenVector{InputTokens: 100, CachedInputTokens: 90, OutputTokens: 20, ReasoningOutputTokens: 5, TotalTokens: 120})},
		{Data: codexTokenLineWithTotal("2026-08-20T10:01:00Z", codexTokenVector{InputTokens: 110, CachedInputTokens: 105, OutputTokens: 21, ReasoningOutputTokens: 5, TotalTokens: 131})},
		{Data: codexTokenLineWithTotal("2026-08-20T10:02:00Z", codexTokenVector{InputTokens: 120, CachedInputTokens: 100, OutputTokens: 25, ReasoningOutputTokens: 6, TotalTokens: 145})},
	}

	result := parseRecords(source, records, 1000, time.Unix(1700000000, 0).UTC())
	if len(result.Events) != 2 || result.Cursor.AnomalyCount != 1 {
		t.Fatalf("result = %+v, want the invalid middle delta skipped", result)
	}
	assertCanonicalEventTotals(t, result.Events, 120, 100, 20, 25)
	state := parserStateFromResult(t, result, domain.UsageSourceCodexRollout)
	if state.Codex.Baseline.InputTokens != 120 || state.Codex.Baseline.CachedInputTokens != 100 {
		t.Fatalf("baseline = %+v, want recovery from the last valid baseline", state.Codex.Baseline)
	}
}

func TestParseCodexLastMismatchPrefersLastUsage(t *testing.T) {
	source := usageSource(domain.UsageSourceCodexRollout)
	records := []jsonlRecord{
		{Data: codexTokenLineWithTotal("2026-08-20T10:00:00Z", codexTokenVector{InputTokens: 100, CachedInputTokens: 60, OutputTokens: 20, ReasoningOutputTokens: 5, TotalTokens: 120})},
		{Data: codexTokenLineWithLast(
			"2026-08-20T10:01:00Z",
			codexTokenVector{InputTokens: 55, CachedInputTokens: 25, OutputTokens: 14, ReasoningOutputTokens: 2, TotalTokens: 69},
			codexTokenVector{InputTokens: 160, CachedInputTokens: 90, OutputTokens: 35, ReasoningOutputTokens: 8, TotalTokens: 195},
		)},
	}

	result := parseRecords(source, records, 1000, time.Unix(1700000000, 0).UTC())
	if len(result.Events) != 2 || result.Cursor.AnomalyCount != 1 {
		t.Fatalf("result = %+v, want last usage persisted with an integrity anomaly", result)
	}
	got := result.Events[1]
	if tokenValue(got.Tokens.InputTokens) != 55 || tokenValue(got.Tokens.CachedInputTokens) != 25 ||
		tokenValue(got.Tokens.UncachedInputTokens) != 30 || tokenValue(got.Tokens.OutputTokens) != 14 {
		t.Fatalf("mismatched event tokens = %+v, want last_token_usage", got.Tokens)
	}
	if providerUsageTokens(t, got.ProviderUsageJSON, "last_token_usage", "reasoning_output_tokens") != 2 ||
		providerUsageTokens(t, got.ProviderUsageJSON, "last_token_usage", "total_tokens") != 69 {
		t.Fatalf("mismatched event usage = %s, want last_token_usage", got.ProviderUsageJSON)
	}
	state := parserStateFromResult(t, result, domain.UsageSourceCodexRollout)
	if state.Codex.Baseline.InputTokens != 160 || state.Codex.Baseline.TotalTokens != 195 {
		t.Fatalf("baseline = %+v, want cumulative total", state.Codex.Baseline)
	}
}

func TestParseCodexInvalidLastAdvancesCumulativeBaseline(t *testing.T) {
	source := usageSource(domain.UsageSourceCodexRollout)
	records := []jsonlRecord{
		{Data: codexTokenLineWithTotal("2026-08-20T10:00:00Z", codexTokenVector{InputTokens: 100, CachedInputTokens: 60, OutputTokens: 20, ReasoningOutputTokens: 5, TotalTokens: 120})},
		{Data: codexTokenLineWithLast(
			"2026-08-20T10:01:00Z",
			codexTokenVector{InputTokens: 60, CachedInputTokens: 70, OutputTokens: 15, ReasoningOutputTokens: 3, TotalTokens: 75},
			codexTokenVector{InputTokens: 160, CachedInputTokens: 90, OutputTokens: 35, ReasoningOutputTokens: 8, TotalTokens: 195},
		)},
		{Data: codexTokenLineWithTotal("2026-08-20T10:02:00Z", codexTokenVector{InputTokens: 200, CachedInputTokens: 100, OutputTokens: 50, ReasoningOutputTokens: 10, TotalTokens: 250})},
	}

	result := parseRecords(source, records, 1000, time.Unix(1700000000, 0).UTC())
	if len(result.Events) != 2 || result.Cursor.AnomalyCount != 1 {
		t.Fatalf("result = %+v, want invalid last usage skipped with one anomaly", result)
	}
	got := result.Events[1]
	if tokenValue(got.Tokens.InputTokens) != 40 || tokenValue(got.Tokens.CachedInputTokens) != 10 ||
		tokenValue(got.Tokens.UncachedInputTokens) != 30 || tokenValue(got.Tokens.OutputTokens) != 15 {
		t.Fatalf("post-anomaly tokens = %+v, want delta from the skipped record's cumulative total", got.Tokens)
	}
	state := parserStateFromResult(t, result, domain.UsageSourceCodexRollout)
	if state.Codex.Baseline.InputTokens != 200 || state.Codex.Baseline.TotalTokens != 250 {
		t.Fatalf("baseline = %+v, want latest cumulative total", state.Codex.Baseline)
	}
}

func TestParseCodexCounterResetNeverEmitsNegativeUsage(t *testing.T) {
	now := time.Unix(1700000000, 0).UTC()
	source := usageSource(domain.UsageSourceCodexRollout)
	source.Source.ParserStateJSON = `{"version":1,"source_kind":"codex_rollout","codex":{"baseline":{"input_tokens":500,"cached_input_tokens":300,"cache_write_input_tokens":0,"output_tokens":50,"reasoning_output_tokens":0},"pending_spawn_call_ids":[],"discovered_child_ids":[]}}`
	result := parseRecords(source, []jsonlRecord{{
		Offset: 20,
		Data:   codexTokenLine("2026-07-01T10:00:00Z", 10, 5, 0, 2, 1),
	}}, 100, now)
	if len(result.Events) != 0 {
		t.Fatalf("events = %+v, want no negative delta event", result.Events)
	}
	state := parserStateFromResult(t, result, domain.UsageSourceCodexRollout)
	if result.Cursor.AnomalyCount != 1 ||
		result.Cursor.LastErrorCode != domain.UsageErrorNonMonotonicCumulativeUsage ||
		state.Codex.Baseline.InputTokens != 10 {
		t.Fatalf("cursor = %+v", result.Cursor)
	}
}

func TestParseCodexContextFillStartsNewEpochWithoutAnomaly(t *testing.T) {
	now := time.Unix(1700000000, 0).UTC()
	source := usageSource(domain.UsageSourceCodexRollout)
	source.Source.ParserStateJSON = `{"version":1,"source_kind":"codex_rollout","codex":{"baseline":{"input_tokens":500,"cached_input_tokens":300,"cache_write_input_tokens":0,"output_tokens":50,"reasoning_output_tokens":10,"total_tokens":550},"pending_spawn_call_ids":[],"discovered_child_ids":[]}}`
	records := []jsonlRecord{
		{Offset: 20, Data: codexContextFillLine("2026-07-01T10:00:00Z", 258400)},
		{Offset: 40, Data: codexTokenLine("2026-07-01T10:00:01Z", 10, 5, 0, 2, 1)},
	}

	result := parseRecords(source, records, 100, now)
	if result.Cursor.AnomalyCount != 0 || result.Cursor.LastErrorCode != "" {
		t.Fatalf("cursor = %+v, want clean context-fill transition", result.Cursor)
	}
	if len(result.Events) != 1 {
		t.Fatalf("events = %+v, want one event from the new epoch", result.Events)
	}
	if got := result.Events[0].Tokens; tokenValue(got.InputTokens) != 10 || tokenValue(got.CachedInputTokens) != 5 ||
		tokenValue(got.UncachedInputTokens) != 5 || tokenValue(got.OutputTokens) != 2 {
		t.Fatalf("new epoch tokens = %+v", got)
	}
}

func codexContextFillLine(timestamp string, modelContextWindow int64) []byte {
	return []byte(fmt.Sprintf(
		`{"timestamp":%q,"type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":0,"cached_input_tokens":0,"cache_write_input_tokens":0,"output_tokens":0,"reasoning_output_tokens":0,"total_tokens":%d},"model_context_window":%d}}}`,
		timestamp, modelContextWindow, modelContextWindow,
	))
}

func codexTokenLineWithLast(timestamp string, last, total codexTokenVector) []byte {
	return []byte(fmt.Sprintf(
		`{"timestamp":%q,"type":"event_msg","payload":{"type":"token_count","info":{"last_token_usage":%s,"total_token_usage":%s}}}`,
		timestamp, mustJSONTokenVector(last), mustJSONTokenVector(total),
	))
}

func codexTokenLineWithTotal(timestamp string, total codexTokenVector) []byte {
	return []byte(fmt.Sprintf(
		`{"timestamp":%q,"type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":%s}}}`,
		timestamp, mustJSONTokenVector(total),
	))
}

func mustJSONTokenVector(vector codexTokenVector) string {
	encoded, err := json.Marshal(vector)
	if err != nil {
		panic(err)
	}
	return string(encoded)
}

// Break caught: `info: null` decoded into an all-zero cumulative vector instead
// of being ignored. Against an existing baseline that read as a backwards jump,
// which reset the baseline to zero, so the next real cumulative record was
// charged from zero and durably double-counted every earlier token.
func TestParseCodexNullInfoDoesNotResetTheCumulativeBaseline(t *testing.T) {
	source := usageSource(domain.UsageSourceCodexRollout)
	records := []jsonlRecord{
		{Offset: 0, Data: []byte(`{"type":"turn_context","payload":{"model":"gpt-5.6"}}`)},
		{Offset: 100, Data: codexTokenLine("2026-07-01T10:00:00Z", 100, 60, 0, 20, 5)},
		{Offset: 200, Data: []byte(`{"timestamp":"2026-07-01T10:00:01Z","type":"event_msg","payload":{"type":"token_count","info":null}}`)},
		{Offset: 300, Data: codexTokenLine("2026-07-01T10:00:02Z", 160, 90, 0, 35, 8)},
	}

	result := parseRecords(source, records, 400, time.Unix(1700000000, 0).UTC())

	if len(result.Events) != 2 || result.Cursor.AnomalyCount != 0 {
		t.Fatalf("result = %+v, want two events and no anomaly", result)
	}
	// The second event is the delta against the first record's totals. A reset
	// baseline would charge the full cumulative 160/90/35 again.
	if got := result.Events[1].Tokens; tokenValue(got.InputTokens) != 60 ||
		tokenValue(got.CachedInputTokens) != 30 || tokenValue(got.OutputTokens) != 15 {
		t.Fatalf("delta tokens = %+v, want the baseline preserved across the null record", got)
	}
	state := parserStateFromResult(t, result, domain.UsageSourceCodexRollout)
	if state.Codex.Baseline.InputTokens != 160 {
		t.Fatalf("baseline = %+v, want the latest cumulative total", state.Codex.Baseline)
	}
}
