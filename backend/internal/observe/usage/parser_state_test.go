package usage

import (
	"strings"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/domain"
)

func TestDecodeParserStateTreatsWhitespaceOnlyObjectAsFreshState(t *testing.T) {
	tests := []struct {
		name string
		kind domain.UsageSourceKind
		raw  string
	}{
		{name: "claude spaces", kind: domain.UsageSourceClaudeMain, raw: "{ }"},
		{name: "claude newline", kind: domain.UsageSourceClaudeSubagent, raw: "{\n\t}"},
		{name: "codex spaces", kind: domain.UsageSourceCodexRollout, raw: "{   }"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			state, err := decodeParserState(domain.UsageSourceRecord{
				Kind:            test.kind,
				ParserStateJSON: test.raw,
			})
			if err != nil {
				t.Fatalf("decode semantically empty parser state: %v", err)
			}
			if state.Version != parserStateVersion || state.SourceKind != test.kind {
				t.Fatalf("state = %+v, want fresh %s state", state, test.kind)
			}
			switch test.kind {
			case domain.UsageSourceCodexRollout:
				if state.Codex == nil || state.Claude != nil {
					t.Fatalf("Codex state = %+v", state)
				}
			default:
				if state.Claude == nil || state.Codex != nil {
					t.Fatalf("Claude state = %+v", state)
				}
			}
		})
	}
}

// Break caught: a build before #2928 wrote the harness name — "claude-code",
// "openai" — into the parser state's "provider" key, and cleared it on decode
// for exactly that reason. Reusing the key for the billing route would stamp the
// harness onto every event newly ingested from such a source, marked observed
// and so beyond every repair path. The route persists under its own key; the
// retired one is still accepted and still discarded.
func TestDecodeParserStateIgnoresTheRetiredProviderField(t *testing.T) {
	tests := []struct {
		kind        domain.UsageSourceKind
		retired     string
		current     string
		wantRoute   string
		wantPersist string
	}{
		{
			kind:        domain.UsageSourceClaudeMain,
			retired:     `{"version":1,"source_kind":"claude_main","claude":{"model_id":"claude-test","provider":"claude-code"}}`,
			current:     `{"version":1,"source_kind":"claude_main","claude":{"model_id":"claude-test","billing_provider":"anthropic"}}`,
			wantRoute:   "anthropic",
			wantPersist: `"billing_provider":"anthropic"`,
		},
		{
			kind:        domain.UsageSourceCodexRollout,
			retired:     `{"version":1,"source_kind":"codex_rollout","codex":{"baseline":{},"provider":"openai","pending_spawn_call_ids":[],"discovered_child_ids":[]}}`,
			current:     `{"version":1,"source_kind":"codex_rollout","codex":{"baseline":{},"billing_provider":"openai","pending_spawn_call_ids":[],"discovered_child_ids":[]}}`,
			wantRoute:   "openai",
			wantPersist: `"billing_provider":"openai"`,
		},
	}
	for _, test := range tests {
		retired, err := decodeParserState(domain.UsageSourceRecord{Kind: test.kind, ParserStateJSON: test.retired})
		if err != nil {
			t.Fatalf("decode %s state with retired provider field: %v", test.kind, err)
		}
		if got := persistedRoute(retired); got != "" {
			t.Fatalf("%s read the retired provider key as a billing route: %q", test.kind, got)
		}
		current, err := decodeParserState(domain.UsageSourceRecord{Kind: test.kind, ParserStateJSON: test.current})
		if err != nil {
			t.Fatalf("decode %s state: %v", test.kind, err)
		}
		if got := persistedRoute(current); got != test.wantRoute {
			t.Fatalf("%s persisted route = %q, want %q", test.kind, got, test.wantRoute)
		}
		parsed := parseRecordsWithState(
			domain.UsageSourceContext{Source: domain.UsageSourceRecord{Kind: test.kind}},
			nil,
			0,
			time.Unix(1700000000, 0).UTC(),
			current,
		)
		if parsed.err != nil {
			t.Fatalf("encode normalized %s state: %v", test.kind, parsed.err)
		}
		if !strings.Contains(parsed.Cursor.ParserStateJSON, test.wantPersist) {
			t.Fatalf("normalized %s state dropped the route: %s", test.kind, parsed.Cursor.ParserStateJSON)
		}
		if strings.Contains(parsed.Cursor.ParserStateJSON, `"provider"`) {
			t.Fatalf("normalized %s state rewrote the retired key: %s", test.kind, parsed.Cursor.ParserStateJSON)
		}
	}
}

func persistedRoute(state *parserStateEnvelope) string {
	if state.Claude != nil {
		return state.Claude.Provider
	}
	if state.Codex != nil {
		return state.Codex.Provider
	}
	return ""
}

func TestDecodeParserStateValidatesV1Integrity(t *testing.T) {
	initial := `{"version":1,"source_kind":"codex_rollout","codex":{"baseline":{},"pending_spawn_call_ids":[],"discovered_child_ids":[]}}`
	state, err := decodeParserState(domain.UsageSourceRecord{
		Kind:            domain.UsageSourceCodexRollout,
		ByteOffset:      12,
		ParserStateJSON: initial,
	})
	if err != nil {
		t.Fatalf("decode initial state: %v", err)
	}
	if state.Integrity == nil || state.Codex == nil {
		t.Fatalf("initial state = %+v", state)
	}

	digest := strings.Repeat("a", 64)
	valid := `{"version":1,"source_kind":"codex_rollout","integrity":{"checkpoint":{"end_offset":12,"byte_count":12,"sha256":"` + digest + `"}},"codex":{"baseline":{},"pending_spawn_call_ids":[],"discovered_child_ids":[]}}`
	if _, err := decodeParserState(domain.UsageSourceRecord{
		Kind:            domain.UsageSourceCodexRollout,
		ByteOffset:      12,
		ParserStateJSON: valid,
	}); err != nil {
		t.Fatalf("decode valid integrity state: %v", err)
	}

	invalid := []string{
		`{"version":1,"source_kind":"codex_rollout","integrity":{"checkpoint":{"end_offset":11,"byte_count":11,"sha256":"` + digest + `"}},"codex":{"baseline":{},"pending_spawn_call_ids":[],"discovered_child_ids":[]}}`,
		`{"version":1,"source_kind":"codex_rollout","integrity":{"checkpoint":{"end_offset":12,"byte_count":12,"sha256":"short"}},"codex":{"baseline":{},"pending_spawn_call_ids":[],"discovered_child_ids":[]}}`,
		`{"version":1,"source_kind":"codex_rollout","integrity":{"stable_tail":{"offset":12,"byte_count":4,"sha256":"` + digest + `","quiet_observations":2}},"codex":{"baseline":{},"pending_spawn_call_ids":[],"discovered_child_ids":[]}}`,
		`{"version":1,"source_kind":"codex_rollout","integrity":{"stable_tail":{"offset":12,"byte_count":4,"sha256":"` + digest + `","quiet_observations":0,"content":"private"}},"codex":{"baseline":{},"pending_spawn_call_ids":[],"discovered_child_ids":[]}}`,
	}
	for index, raw := range invalid {
		if _, err := decodeParserState(domain.UsageSourceRecord{
			Kind:            domain.UsageSourceCodexRollout,
			ByteOffset:      12,
			ParserStateJSON: raw,
		}); err == nil {
			t.Errorf("invalid state %d was accepted", index)
		}
	}
}

func TestDecodeParserStateValidatesCodexDirectParent(t *testing.T) {
	validChild := `{"version":1,"source_kind":"codex_rollout","codex":{"baseline":{},"native_session_id":"22222222-2222-4222-8222-222222222222","direct_parent_id":"11111111-1111-4111-8111-111111111111","pending_spawn_call_ids":[],"discovered_child_ids":[]}}`
	child := domain.UsageSourceRecord{
		Kind:            domain.UsageSourceCodexRollout,
		NativeSessionID: "22222222-2222-4222-8222-222222222222",
		SubagentID:      "22222222-2222-4222-8222-222222222222",
		ParserStateJSON: validChild,
	}
	state, err := decodeParserState(child)
	mustNoError(t, err, "decode child direct parent")
	parsed := parseRecordsWithState(
		domain.UsageSourceContext{Source: child},
		nil,
		0,
		time.Unix(1700000000, 0).UTC(),
		state,
	)
	if parsed.err != nil || !strings.Contains(
		parsed.Cursor.ParserStateJSON,
		`"native_session_id":"22222222-2222-4222-8222-222222222222"`,
	) || !strings.Contains(
		parsed.Cursor.ParserStateJSON,
		`"direct_parent_id":"11111111-1111-4111-8111-111111111111"`,
	) {
		t.Fatalf("persisted child state = %q, err=%v", parsed.Cursor.ParserStateJSON, parsed.err)
	}

	invalid := []struct {
		name   string
		source domain.UsageSourceRecord
	}{
		{
			name: "child mismatched native session",
			source: domain.UsageSourceRecord{
				Kind:            domain.UsageSourceCodexRollout,
				NativeSessionID: "33333333-3333-4333-8333-333333333333",
				SubagentID:      "33333333-3333-4333-8333-333333333333",
				ParserStateJSON: validChild,
			},
		},
		{
			name: "child missing direct parent",
			source: domain.UsageSourceRecord{
				Kind:            domain.UsageSourceCodexRollout,
				NativeSessionID: child.NativeSessionID,
				SubagentID:      child.SubagentID,
				ParserStateJSON: `{"version":1,"source_kind":"codex_rollout","codex":{"baseline":{},"pending_spawn_call_ids":[],"discovered_child_ids":[]}}`,
			},
		},
		{
			name: "child invalid direct parent",
			source: domain.UsageSourceRecord{
				Kind:            domain.UsageSourceCodexRollout,
				NativeSessionID: child.NativeSessionID,
				SubagentID:      child.SubagentID,
				ParserStateJSON: `{"version":1,"source_kind":"codex_rollout","codex":{"baseline":{},"direct_parent_id":"not-a-thread","pending_spawn_call_ids":[],"discovered_child_ids":[]}}`,
			},
		},
		{
			name: "root has direct parent",
			source: domain.UsageSourceRecord{
				Kind:            domain.UsageSourceCodexRollout,
				NativeSessionID: "11111111-1111-4111-8111-111111111111",
				ParserStateJSON: validChild,
			},
		},
	}
	for _, test := range invalid {
		t.Run(test.name, func(t *testing.T) {
			if _, err := decodeParserState(test.source); err == nil {
				t.Fatal("invalid Codex direct-parent state was accepted")
			}
		})
	}
}
