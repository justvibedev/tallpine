package lifecycle

import (
	"reflect"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
)

func TestActivity_ReorderedPromptPreservesLatestHumanCheckpoint(t *testing.T) {
	promptAt := time.Unix(456, 0).UTC()
	for _, tt := range []struct {
		name    string
		prompt  string
		at      time.Time
		wantNew bool
	}{
		{name: "older duplicate", prompt: "current prompt", at: promptAt.Add(-time.Minute)},
		{name: "older different prompt", prompt: "old prompt", at: promptAt.Add(-time.Minute)},
		{name: "exact duplicate", prompt: "current prompt", at: promptAt},
		{name: "equal time different prompt", prompt: "new prompt", at: promptAt, wantNew: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			m, st, _ := newManager()
			rec := working("mer-1")
			rec.Metadata.RuntimeLaunchID = "launch-current"
			rec.Metadata.AgentSessionID = "native-current"
			rec.Metadata.AgentSessionIDLaunchID = "launch-current"
			st.sessions[rec.ID] = rec
			for _, signal := range []ports.ActivitySignal{
				{Valid: true, State: domain.ActivityActive, Event: "user-prompt-submit",
					LaunchID: "launch-current", AgentSessionID: "native-current",
					LatestUserPrompt: "current prompt", Timestamp: promptAt},
				{Valid: true, State: domain.ActivityIdle, Event: "stop",
					LaunchID: "launch-current", AgentSessionID: "native-current",
					LatestAssistantUpdate: "current answer", Timestamp: promptAt.Add(time.Second)},
			} {
				if err := m.ApplyActivitySignal(ctx, rec.ID, signal); err != nil {
					t.Fatal(err)
				}
			}
			before, _, err := st.GetSession(ctx, rec.ID)
			if err != nil {
				t.Fatal(err)
			}
			if err := m.ApplyActivitySignal(ctx, rec.ID, ports.ActivitySignal{
				Valid: true, State: domain.ActivityActive, Event: "user-prompt-submit",
				LaunchID: "launch-current", AgentSessionID: "native-current",
				LatestUserPrompt: tt.prompt, Timestamp: tt.at,
			}); err != nil {
				t.Fatal(err)
			}
			got, _, err := st.GetSession(ctx, rec.ID)
			if err != nil {
				t.Fatal(err)
			}
			if !got.Metadata.LatestUserPromptAt.Equal(promptAt) {
				t.Fatalf("last human message time regressed to %s, want %s", got.Metadata.LatestUserPromptAt, promptAt)
			}
			if tt.wantNew {
				if got.Metadata.LatestUserPrompt != "new prompt" || got.Metadata.LatestAssistantUpdate != "" ||
					got.Metadata.ConversationCheckpointState != domain.ConversationCheckpointPrompt {
					t.Fatalf("equal-time new prompt lost its own boundary: %+v", got.Metadata)
				}
			} else {
				if tt.prompt != before.Metadata.LatestUserPrompt {
					before.Metadata.ConversationCheckpointUnsettled = true
				}
				if got.Metadata != before.Metadata {
					t.Fatalf("delayed or duplicate prompt replaced newer checkpoint or lost ordering uncertainty: got %+v, want %+v", got.Metadata, before.Metadata)
				}
			}
		})
	}
}

func TestActivity_MainPromptStartsNewConversationCheckpoint(t *testing.T) {
	m, store, _ := newManager()
	rec := working("mer-1")
	rec.Metadata.RuntimeLaunchID = "launch-current"
	rec.Metadata.AgentSessionID = "native-current"
	rec.Metadata.AgentSessionIDLaunchID = "launch-current"
	rec.Metadata.LatestUserPrompt = "previous prompt"
	rec.Metadata.LatestAssistantUpdate = "previous answer"
	rec.Metadata.ConversationCheckpointState = domain.ConversationCheckpointComplete
	rec.Metadata.ConversationCheckpointGeneration = "launch-current"
	rec.Metadata.ConversationCheckpointNativeID = "native-current"
	rec.Metadata.ConversationCheckpointUnsettled = true
	store.sessions[rec.ID] = rec

	if err := m.ApplyActivitySignal(ctx, rec.ID, ports.ActivitySignal{
		Valid: true, State: domain.ActivityActive, Event: "user-prompt-submit",
		LaunchID: "launch-current", AgentSessionID: "native-current",
		LatestUserPrompt: "current prompt", LatestAssistantUpdate: "stale payload alias",
	}); err != nil {
		t.Fatalf("ApplyActivitySignal prompt: %v", err)
	}
	got := store.sessions[rec.ID].Metadata
	if got.LatestUserPrompt != "current prompt" || got.LatestAssistantUpdate != "" {
		t.Fatalf("checkpoint after prompt = user:%q assistant:%q, want current prompt with no prior-turn answer",
			got.LatestUserPrompt, got.LatestAssistantUpdate)
	}
	if got.ConversationCheckpointState != domain.ConversationCheckpointPrompt ||
		got.ConversationCheckpointGeneration != "launch-current" ||
		got.ConversationCheckpointNativeID != "native-current" ||
		got.ConversationCheckpointUnsettled {
		t.Fatalf("prompt provenance = state:%q generation:%q native:%q", got.ConversationCheckpointState,
			got.ConversationCheckpointGeneration, got.ConversationCheckpointNativeID)
	}

	if err := m.ApplyActivitySignal(ctx, rec.ID, ports.ActivitySignal{
		Valid: true, State: domain.ActivityIdle, Event: "stop",
		LaunchID: "launch-current", AgentSessionID: "native-current",
		LatestUserPrompt: "stale payload alias", LatestAssistantUpdate: "current answer",
	}); err != nil {
		t.Fatalf("ApplyActivitySignal stop: %v", err)
	}
	got = store.sessions[rec.ID].Metadata
	if got.LatestUserPrompt != "current prompt" || got.LatestAssistantUpdate != "current answer" {
		t.Fatalf("completed checkpoint = user:%q assistant:%q", got.LatestUserPrompt, got.LatestAssistantUpdate)
	}
	if got.ConversationCheckpointState != domain.ConversationCheckpointComplete {
		t.Fatalf("completed checkpoint state = %q, want complete", got.ConversationCheckpointState)
	}
}

func TestActivity_CodexCheckpointRequiresSameTurnStop(t *testing.T) {
	for _, stopTurn := range []string{"native-turn", "older-turn", ""} {
		t.Run("stop="+stopTurn, func(t *testing.T) {
			m, store, _ := newManager()
			rec := working("mer-1")
			rec.Harness = domain.HarnessCodex
			rec.Metadata.RuntimeLaunchID = "launch-current"
			rec.Metadata.AgentSessionID = "native-current"
			rec.Metadata.AgentSessionIDLaunchID = "launch-current"
			store.sessions[rec.ID] = rec
			prompt := ports.ActivitySignal{Valid: true, State: domain.ActivityActive, Event: "user-prompt-submit",
				LaunchID: "launch-current", AgentSessionID: "native-current", ProviderTurnID: "native-turn", LatestUserPrompt: "continue"}
			if err := m.ApplyActivitySignal(ctx, rec.ID, prompt); err != nil {
				t.Fatal(err)
			}
			got := store.sessions[rec.ID].Metadata
			if got.ConversationCheckpointState != domain.ConversationCheckpointPrompt || got.ConversationCheckpointTurnID != "native-turn" {
				t.Fatalf("prompt checkpoint: %+v", got)
			}
			if err := m.ApplyActivitySignal(ctx, rec.ID, ports.ActivitySignal{Valid: true, State: domain.ActivityIdle, Event: "stop",
				LaunchID: "launch-current", AgentSessionID: "native-current", ProviderTurnID: stopTurn}); err != nil {
				t.Fatal(err)
			}
			got = store.sessions[rec.ID].Metadata
			if stopTurn == "native-turn" {
				if got.ConversationCheckpointState != domain.ConversationCheckpointComplete || got.ConversationCheckpointUnsettled {
					t.Fatalf("matching Stop checkpoint: %+v", got)
				}
			} else if got.ConversationCheckpointState != domain.ConversationCheckpointPrompt || !got.ConversationCheckpointUnsettled {
				t.Fatalf("unmatched Stop must fail closed: %+v", got)
			}
		})
	}
}

func TestActivity_MainPromptWithoutTextInvalidatesPriorConversationCheckpoint(t *testing.T) {
	m, store, _ := newManager()
	rec := working("mer-1")
	rec.Metadata.RuntimeLaunchID = "launch-current"
	rec.Metadata.AgentSessionID = "native-current"
	rec.Metadata.AgentSessionIDLaunchID = "launch-current"
	rec.Metadata.LatestUserPrompt = "previous prompt"
	rec.Metadata.LatestAssistantUpdate = "previous answer"
	rec.Metadata.ConversationCheckpointState = domain.ConversationCheckpointComplete
	rec.Metadata.ConversationCheckpointGeneration = "launch-current"
	rec.Metadata.ConversationCheckpointNativeID = "native-current"
	store.sessions[rec.ID] = rec

	// The event boundary is authoritative even when a provider omits the prompt
	// text. Retaining the previous completed pair would make it look like the new
	// turn never started and could permanently gate replay on stale history.
	if err := m.ApplyActivitySignal(ctx, rec.ID, ports.ActivitySignal{
		Valid: true, State: domain.ActivityActive, Event: "user-prompt-submit",
		LaunchID: "launch-current", AgentSessionID: "native-current",
	}); err != nil {
		t.Fatalf("ApplyActivitySignal: %v", err)
	}
	got := store.sessions[rec.ID].Metadata
	if got.LatestUserPrompt != "" || got.LatestAssistantUpdate != "" {
		t.Fatalf("prior checkpoint survived a new main-turn boundary without text: %+v", got)
	}
	if got.ConversationCheckpointState != domain.ConversationCheckpointPrompt {
		t.Fatalf("missing-text prompt state = %q, want prompt", got.ConversationCheckpointState)
	}
}

func TestActivity_CoordinationPromptFollowedByPromptlessStopDoesNotAdvanceCheckpoint(t *testing.T) {
	m, store, _ := newManager()
	previousPromptAt := time.Unix(122, 0).UTC()
	coordinationPromptAt := previousPromptAt.Add(time.Minute)
	rec := working("mer-1")
	rec.Metadata.RuntimeLaunchID = "terminal-generation"
	rec.Metadata.AgentSessionID = "native-1"
	rec.Metadata.AgentSessionIDLaunchID = "terminal-generation"
	rec.Metadata.LatestUserPrompt = "last real user direction"
	rec.Metadata.LatestUserPromptAt = previousPromptAt
	rec.Metadata.LatestAssistantUpdate = "last real assistant update"
	rec.Metadata.ConversationCheckpointState = domain.ConversationCheckpointComplete
	rec.Metadata.ConversationCheckpointGeneration = "terminal-generation"
	rec.Metadata.ConversationCheckpointNativeID = "native-1"
	store.sessions[rec.ID] = rec

	// The hook client recognizes Tallpine's continuation kickoff and therefore omits
	// its text. Lifecycle must still carry that ineligible turn boundary across
	// to the provider's later Stop, which need not echo the prompt.
	if err := m.ApplyActivitySignal(ctx, rec.ID, ports.ActivitySignal{
		Valid: true, State: domain.ActivityActive, Event: "user-prompt-submit",
		LaunchID: "terminal-generation", AgentSessionID: "native-1",
		Timestamp:                    coordinationPromptAt,
		ConversationCheckpointOrigin: domain.ConversationCheckpointOriginCoordination,
		CoordinationID:               "report-batch:abc123",
	}); err != nil {
		t.Fatalf("apply coordination prompt boundary: %v", err)
	}
	if err := m.ApplyActivitySignal(ctx, rec.ID, ports.ActivitySignal{
		Valid: true, State: domain.ActivityIdle, Event: "stop",
		LaunchID: "terminal-generation", AgentSessionID: "native-1",
		LatestAssistantUpdate: "Tallpine continuation acknowledged",
		Timestamp:             coordinationPromptAt.Add(time.Second),
	}); err != nil {
		t.Fatalf("apply promptless coordination Stop: %v", err)
	}

	got := store.sessions[rec.ID].Metadata
	if got.LatestUserPrompt != rec.Metadata.LatestUserPrompt ||
		!got.LatestUserPromptAt.Equal(previousPromptAt) ||
		got.LatestAssistantUpdate != rec.Metadata.LatestAssistantUpdate ||
		got.ConversationCheckpointState != domain.ConversationCheckpointCoordination ||
		got.ConversationCheckpointTurnID != "report-batch:abc123" {
		t.Fatalf("coordination turn advanced user checkpoint: got %+v, want prior human facts at %s",
			got, previousPromptAt)
	}
}

func TestActivity_StopWithoutCurrentPromptNeverPairsWithPriorTurn(t *testing.T) {
	m, store, _ := newManager()
	rec := working("mer-1")
	rec.Metadata.RuntimeLaunchID = "launch-current"
	rec.Metadata.AgentSessionID = "native-current"
	rec.Metadata.AgentSessionIDLaunchID = "launch-current"
	rec.Metadata.LatestUserPrompt = "prior turn prompt"
	rec.Metadata.LatestUserPromptAt = time.Unix(122, 0).UTC()
	rec.Metadata.LatestAssistantUpdate = "prior turn answer"
	rec.Metadata.ConversationCheckpointState = domain.ConversationCheckpointComplete
	rec.Metadata.ConversationCheckpointGeneration = "launch-current"
	rec.Metadata.ConversationCheckpointNativeID = "native-current"
	store.sessions[rec.ID] = rec

	// The current turn's UserPromptSubmit was lost. Stop must not combine its
	// assistant with the only prompt Tallpine has, which belongs to the prior turn. The
	// older coherent checkpoint stays intact while a hard unresolved-boundary
	// witness records that replay cannot safely stop there.
	if err := m.ApplyActivitySignal(ctx, rec.ID, ports.ActivitySignal{
		Valid: true, State: domain.ActivityIdle, Event: "stop",
		LaunchID: "launch-current", AgentSessionID: "native-current",
		LatestAssistantUpdate: "new turn answer with missing prompt boundary",
	}); err != nil {
		t.Fatalf("ApplyActivitySignal stop: %v", err)
	}
	got := store.sessions[rec.ID].Metadata
	if got.LatestUserPrompt != "prior turn prompt" || !got.LatestUserPromptAt.Equal(rec.Metadata.LatestUserPromptAt) ||
		got.LatestAssistantUpdate != "prior turn answer" ||
		got.ConversationCheckpointState != domain.ConversationCheckpointComplete ||
		got.ConversationCheckpointGeneration != "launch-current" ||
		got.ConversationCheckpointNativeID != "native-current" ||
		!got.ConversationCheckpointUnsettled {
		t.Fatalf("out-of-order Stop did not retain unresolved boundary: %+v", got)
	}
}

func TestActivity_NonBoundaryEventCannotReplaceConversationCheckpoint(t *testing.T) {
	m, store, _ := newManager()
	rec := working("mer-1")
	rec.Metadata.RuntimeLaunchID = "launch-current"
	rec.Metadata.AgentSessionID = "native-current"
	rec.Metadata.AgentSessionIDLaunchID = "launch-current"
	rec.Metadata.LatestUserPrompt = "trusted prompt"
	rec.Metadata.LatestUserPromptAt = time.Unix(123, 0).UTC()
	rec.Metadata.LatestAssistantUpdate = "trusted answer"
	store.sessions[rec.ID] = rec

	if err := m.ApplyActivitySignal(ctx, rec.ID, ports.ActivitySignal{
		Valid: true, State: domain.ActivityActive, Event: "post-tool-use",
		LaunchID: "launch-current", AgentSessionID: "native-current",
		LatestUserPrompt: "repeated payload alias", LatestAssistantUpdate: "tool output alias",
	}); err != nil {
		t.Fatalf("ApplyActivitySignal: %v", err)
	}
	got := store.sessions[rec.ID].Metadata
	if got.LatestUserPrompt != "trusted prompt" || !got.LatestUserPromptAt.Equal(rec.Metadata.LatestUserPromptAt) ||
		got.LatestAssistantUpdate != "trusted answer" {
		t.Fatalf("non-boundary event replaced the trusted checkpoint: %+v", got)
	}
}

func TestActivity_NewNativeConversationClearsPriorConversationCheckpoint(t *testing.T) {
	m, store, _ := newManager()
	rec := working("mer-1")
	rec.Metadata.RuntimeLaunchID = "launch-current"
	rec.Metadata.AgentSessionID = "native-old"
	rec.Metadata.AgentSessionIDLaunchID = "launch-current"
	rec.Metadata.LatestUserPrompt = "old conversation prompt"
	rec.Metadata.LatestAssistantUpdate = "old conversation answer"
	rec.Metadata.ConversationCheckpointState = domain.ConversationCheckpointComplete
	store.sessions[rec.ID] = rec

	if err := m.ApplyActivitySignal(ctx, rec.ID, ports.ActivitySignal{
		LaunchID: "launch-current", AgentSessionID: "native-new",
		TranscriptPath: "/tmp/native-new.jsonl",
	}); err != nil {
		t.Fatalf("ApplyActivitySignal: %v", err)
	}
	got := store.sessions[rec.ID].Metadata
	if got.AgentSessionID != "native-new" || got.AgentSessionIDLaunchID != "launch-current" {
		t.Fatalf("native identity = id:%q launch:%q", got.AgentSessionID, got.AgentSessionIDLaunchID)
	}
	if got.LatestUserPrompt != "" || got.LatestAssistantUpdate != "" {
		t.Fatalf("old native conversation checkpoint survived identity change: %+v", got)
	}
	if got.ConversationCheckpointState != domain.ConversationCheckpointEmpty {
		t.Fatalf("new conversation checkpoint state = %q, want empty", got.ConversationCheckpointState)
	}
}

func TestActivity_NewRuntimeLaunchClearsPriorConversationCheckpoint(t *testing.T) {
	m, store, _ := newManager()
	rec := working("mer-1")
	rec.Metadata.RuntimeLaunchID = "launch-current"
	rec.Metadata.AgentSessionID = "native-current"
	rec.Metadata.AgentSessionIDLaunchID = "launch-old"
	rec.Metadata.LatestUserPrompt = "old launch prompt"
	rec.Metadata.LatestAssistantUpdate = "old launch answer"
	rec.Metadata.ConversationCheckpointState = domain.ConversationCheckpointComplete
	rec.Metadata.ConversationCheckpointUnsettled = true
	store.sessions[rec.ID] = rec

	// A SessionStart hook proves that this native conversation belongs to the
	// current runtime launch, but it carries no main-turn checkpoint of its own.
	// Text observed under the prior launch must not become a hard replay gate for
	// an interface switch from this launch.
	if err := m.ApplyActivitySignal(ctx, rec.ID, ports.ActivitySignal{
		Event: "session-start", LaunchID: "launch-current", AgentSessionID: "native-current",
	}); err != nil {
		t.Fatalf("ApplyActivitySignal: %v", err)
	}
	got := store.sessions[rec.ID].Metadata
	if got.AgentSessionID != "native-current" || got.AgentSessionIDLaunchID != "launch-current" {
		t.Fatalf("native identity = id:%q launch:%q", got.AgentSessionID, got.AgentSessionIDLaunchID)
	}
	if got.LatestUserPrompt != "" || got.LatestAssistantUpdate != "" {
		t.Fatalf("old runtime launch checkpoint survived current-launch identity proof: %+v", got)
	}
	if got.ConversationCheckpointState != domain.ConversationCheckpointEmpty {
		t.Fatalf("new launch checkpoint state = %q, want empty", got.ConversationCheckpointState)
	}
	if !got.ConversationCheckpointUnsettled {
		t.Fatal("same-native runtime restart erased unresolved provider turn boundary")
	}
}

func TestActivity_NewCheckpointEpochKeepsLastHumanTimeMonotonic(t *testing.T) {
	lastHumanAt := time.Unix(456, 0).UTC()
	for _, tt := range []struct {
		name           string
		previousLaunch string
		previousNative string
	}{
		{name: "new native identity", previousLaunch: "launch-current", previousNative: "native-old"},
		{name: "new runtime launch", previousLaunch: "launch-old", previousNative: "native-current"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			m, st, _ := newManager()
			rec := working("mer-1")
			rec.Metadata = domain.SessionMetadata{
				RuntimeLaunchID: "launch-current", AgentSessionID: tt.previousNative,
				AgentSessionIDLaunchID: tt.previousLaunch, LatestUserPrompt: "old prompt",
				LatestUserPromptAt: lastHumanAt, LatestAssistantUpdate: "old answer",
				ConversationCheckpointState:      domain.ConversationCheckpointComplete,
				ConversationCheckpointGeneration: tt.previousLaunch,
				ConversationCheckpointNativeID:   tt.previousNative,
			}
			st.sessions[rec.ID] = rec
			if err := m.ApplyActivitySignal(ctx, rec.ID, ports.ActivitySignal{
				Event: "session-start", LaunchID: "launch-current", AgentSessionID: "native-current",
			}); err != nil {
				t.Fatal(err)
			}
			cleared, _, err := st.GetSession(ctx, rec.ID)
			if err != nil {
				t.Fatal(err)
			}
			if !cleared.Metadata.LatestUserPromptAt.Equal(lastHumanAt) ||
				cleared.Metadata.LatestUserPrompt != "" || cleared.Metadata.LatestAssistantUpdate != "" ||
				cleared.Metadata.ConversationCheckpointState != domain.ConversationCheckpointEmpty {
				t.Fatalf("epoch reset mixed old checkpoint with new owner or lost human time: %+v", cleared.Metadata)
			}
			if err := m.ApplyActivitySignal(ctx, rec.ID, ports.ActivitySignal{
				Valid: true, State: domain.ActivityActive, Event: "user-prompt-submit",
				LaunchID: "launch-current", AgentSessionID: "native-current",
				LatestUserPrompt: "new owner prompt", Timestamp: lastHumanAt.Add(-time.Minute),
			}); err != nil {
				t.Fatal(err)
			}
			got, _, err := st.GetSession(ctx, rec.ID)
			if err != nil {
				t.Fatal(err)
			}
			if !got.Metadata.LatestUserPromptAt.Equal(lastHumanAt) ||
				got.Metadata.LatestUserPrompt != "new owner prompt" || got.Metadata.LatestAssistantUpdate != "" ||
				got.Metadata.ConversationCheckpointState != domain.ConversationCheckpointPrompt ||
				got.Metadata.ConversationCheckpointGeneration != "launch-current" ||
				got.Metadata.ConversationCheckpointNativeID != "native-current" {
				t.Fatalf("current owner did not establish an independent checkpoint with monotonic human time: %+v", got.Metadata)
			}
			// The retained time is a session-wide high-water mark, not this
			// owner's clock. A later prompt below it is ordering-ambiguous and
			// its Stop must not validate the previous prompt with a new answer.
			for _, signal := range []ports.ActivitySignal{
				{Valid: true, State: domain.ActivityActive, Event: "user-prompt-submit",
					LaunchID: "launch-current", AgentSessionID: "native-current",
					LatestUserPrompt: "later skewed prompt", Timestamp: lastHumanAt.Add(-time.Second)},
				{Valid: true, State: domain.ActivityIdle, Event: "stop",
					LaunchID: "launch-current", AgentSessionID: "native-current",
					LatestAssistantUpdate: "later answer", Timestamp: lastHumanAt},
			} {
				if err := m.ApplyActivitySignal(ctx, rec.ID, signal); err != nil {
					t.Fatal(err)
				}
			}
			got, _, err = st.GetSession(ctx, rec.ID)
			if err != nil {
				t.Fatal(err)
			}
			if !got.Metadata.ConversationCheckpointUnsettled ||
				got.Metadata.LatestUserPrompt != "new owner prompt" || got.Metadata.LatestAssistantUpdate != "" ||
				!got.Metadata.LatestUserPromptAt.Equal(lastHumanAt) {
				t.Fatalf("ambiguous prompt's Stop admitted a mixed checkpoint: %+v", got.Metadata)
			}
		})
	}
}

func TestActivity_OldRuntimeGenerationCannotReplaceConversationCheckpoint(t *testing.T) {
	m, store, _ := newManager()
	rec := working("mer-1")
	rec.Metadata.RuntimeLaunchID = "launch-current"
	rec.Metadata.AgentSessionID = "native-current"
	rec.Metadata.AgentSessionIDLaunchID = "launch-current"
	rec.Metadata.LatestUserPrompt = "current prompt"
	rec.Metadata.LatestAssistantUpdate = "current answer"
	store.sessions[rec.ID] = rec

	if err := m.ApplyActivitySignal(ctx, rec.ID, ports.ActivitySignal{
		Valid: true, State: domain.ActivityIdle, Event: "stop",
		LaunchID: "launch-old", AgentSessionID: "native-old",
		LatestAssistantUpdate: "late old-generation answer",
	}); err != nil {
		t.Fatalf("ApplyActivitySignal: %v", err)
	}
	if got := store.sessions[rec.ID]; !reflect.DeepEqual(got, rec) {
		t.Fatalf("old generation mutated current checkpoint: got %+v, want %+v", got, rec)
	}
}
