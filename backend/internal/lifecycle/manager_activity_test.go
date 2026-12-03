package lifecycle

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
)

func TestActivity_InvalidIsIgnored(t *testing.T) {
	m, st, _ := newManager()
	st.sessions["mer-1"] = working("mer-1")
	before := st.sessions["mer-1"]
	if err := m.ApplyActivitySignal(ctx, "mer-1", ports.ActivitySignal{Valid: false, State: domain.ActivityIdle}); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(st.sessions["mer-1"], before) {
		t.Fatal("invalid signal must not mutate")
	}
}

func TestActivity_MetadataOnlyStoresAgentSessionIDWithoutChangingActivity(t *testing.T) {
	m, st, _ := newManager()
	rec := working("mer-1")
	rec.Metadata.RuntimeLaunchID = "launch-1"
	rec.FirstSignalAt = time.Now().Add(-time.Minute)
	st.sessions["mer-1"] = rec

	if err := m.ApplyActivitySignal(ctx, "mer-1", ports.ActivitySignal{
		LaunchID: "launch-1", AgentSessionID: "native-session-1",
	}); err != nil {
		t.Fatal(err)
	}
	got := st.sessions["mer-1"]
	if got.Metadata.AgentSessionID != "native-session-1" {
		t.Fatalf("AgentSessionID = %q, want native-session-1", got.Metadata.AgentSessionID)
	}
	if got.Metadata.AgentSessionIDLaunchID != "launch-1" {
		t.Fatalf("AgentSessionIDLaunchID = %q, want launch-1", got.Metadata.AgentSessionIDLaunchID)
	}
	if got.Activity != rec.Activity {
		t.Fatalf("metadata-only hook changed activity: got %+v, want %+v", got.Activity, rec.Activity)
	}
	if !got.FirstSignalAt.Equal(rec.FirstSignalAt) {
		t.Fatalf("metadata-only hook changed FirstSignalAt: got %v, want %v", got.FirstSignalAt, rec.FirstSignalAt)
	}
}

func TestActivity_UserPromptStoresItsSignalTimestamp(t *testing.T) {
	m, st, _ := newManager()
	rec := working("mer-1")
	rec.Metadata.RuntimeLaunchID = "launch-1"
	rec.FirstSignalAt = time.Now().Add(-time.Minute)
	st.sessions[rec.ID] = rec
	signalAt := time.Unix(456, 0).UTC()

	if err := m.ApplyActivitySignal(ctx, rec.ID, ports.ActivitySignal{
		LaunchID: "launch-1", LatestUserPrompt: "eventless payload alias", Timestamp: signalAt.Add(-time.Minute),
	}); err != nil {
		t.Fatal(err)
	}
	got := st.sessions[rec.ID]
	if got.Metadata.LatestUserPrompt != "" || !got.Metadata.LatestUserPromptAt.IsZero() {
		t.Fatalf("eventless payload advanced user fact: %q at %s", got.Metadata.LatestUserPrompt, got.Metadata.LatestUserPromptAt)
	}

	if err := m.ApplyActivitySignal(ctx, rec.ID, ports.ActivitySignal{
		Valid: true, State: rec.Activity.State, Event: "user-prompt-submit", LaunchID: "launch-1",
		LatestUserPrompt: "keep the row compact", Timestamp: signalAt,
	}); err != nil {
		t.Fatal(err)
	}
	got = st.sessions[rec.ID]
	if got.Metadata.LatestUserPrompt != "keep the row compact" || !got.Metadata.LatestUserPromptAt.Equal(signalAt) {
		t.Fatalf("latest user prompt = %q at %s", got.Metadata.LatestUserPrompt, got.Metadata.LatestUserPromptAt)
	}

	repeatedAt := signalAt.Add(time.Minute)
	if err := m.ApplyActivitySignal(ctx, rec.ID, ports.ActivitySignal{
		Valid: true, State: got.Activity.State, Event: "user-prompt-submit", LaunchID: "launch-1",
		LatestUserPrompt: "keep the row compact", Timestamp: repeatedAt,
	}); err != nil {
		t.Fatal(err)
	}
	got = st.sessions[rec.ID]
	if !got.Metadata.LatestUserPromptAt.Equal(repeatedAt) {
		t.Fatalf("repeated user prompt timestamp = %s, want %s", got.Metadata.LatestUserPromptAt, repeatedAt)
	}
}

func TestActivity_MetadataOnlyConfirmsIdentityWithoutCreatingActivityReceipt(t *testing.T) {
	m, st, _ := newManager()
	rec := working("mer-1")
	rec.Metadata.RuntimeLaunchID = "launch-1"
	rec.FirstSignalAt = time.Time{}
	st.sessions["mer-1"] = rec

	if err := m.ApplyActivitySignal(ctx, "mer-1", ports.ActivitySignal{
		Event: "session-start", LaunchID: "launch-1", AgentSessionID: "native-session-1",
	}); err != nil {
		t.Fatal(err)
	}
	got := st.sessions["mer-1"]
	if got.Metadata.AgentSessionID != "native-session-1" || got.Metadata.AgentSessionIDLaunchID != "launch-1" {
		t.Fatalf("metadata-only hook did not confirm current native identity: %+v", got.Metadata)
	}
	if !got.FirstSignalAt.IsZero() {
		t.Fatalf("metadata-only hook created an activity receipt: %v", got.FirstSignalAt)
	}
	if got.Activity != rec.Activity {
		t.Fatalf("metadata-only hook changed activity: got %+v, want %+v", got.Activity, rec.Activity)
	}
}

func TestActivity_SameStateSignalStillStoresAgentSessionID(t *testing.T) {
	m, st, _ := newManager()
	rec := working("mer-1")
	rec.Metadata.RuntimeLaunchID = "launch-1"
	rec.FirstSignalAt = time.Now().Add(-time.Minute)
	st.sessions["mer-1"] = rec

	if err := m.ApplyActivitySignal(ctx, "mer-1", ports.ActivitySignal{
		Valid:          true,
		State:          rec.Activity.State,
		LaunchID:       "launch-1",
		AgentSessionID: "native-session-1",
	}); err != nil {
		t.Fatal(err)
	}
	got := st.sessions["mer-1"]
	if got.Metadata.AgentSessionID != "native-session-1" {
		t.Fatalf("AgentSessionID = %q, want native-session-1", got.Metadata.AgentSessionID)
	}
	if got.Metadata.AgentSessionIDLaunchID != "launch-1" {
		t.Fatalf("AgentSessionIDLaunchID = %q, want launch-1", got.Metadata.AgentSessionIDLaunchID)
	}
	if got.Activity != rec.Activity {
		t.Fatalf("same-state metadata signal changed activity: got %+v, want %+v", got.Activity, rec.Activity)
	}
}

func TestActivity_TerminalReconciliationRequiresUnchangedSnapshot(t *testing.T) {
	m, st, _ := newManager()
	updatedAt := time.Unix(100, 0).UTC()
	rec := working("mer-1")
	rec.Kind = domain.KindWorker
	rec.FirstSignalAt = updatedAt
	rec.UpdatedAt = updatedAt
	st.sessions[rec.ID] = rec
	staleRevision := rec.Revision - 1

	if err := m.ApplyActivitySignal(ctx, rec.ID, ports.ActivitySignal{
		Valid:            true,
		State:            domain.ActivityIdle,
		Event:            "terminal-idle",
		ExpectedRevision: &staleRevision,
	}); err != nil {
		t.Fatal(err)
	}
	if got := st.sessions[rec.ID].Activity.State; got != domain.ActivityActive {
		t.Fatalf("stale reconciliation changed activity to %q", got)
	}

	if err := m.ApplyActivitySignal(ctx, rec.ID, ports.ActivitySignal{
		Valid:            true,
		State:            domain.ActivityIdle,
		Event:            "terminal-idle",
		ExpectedRevision: &rec.Revision,
	}); err != nil {
		t.Fatal(err)
	}
	if got := st.sessions[rec.ID].Activity.State; got != domain.ActivityIdle {
		t.Fatalf("current reconciliation left activity %q", got)
	}

	idleRevision := st.sessions[rec.ID].Revision
	if err := m.ApplyActivitySignal(ctx, rec.ID, ports.ActivitySignal{
		Valid:            true,
		State:            domain.ActivityActive,
		Event:            "terminal-active",
		ExpectedRevision: &idleRevision,
	}); err != nil {
		t.Fatal(err)
	}
	if got := st.sessions[rec.ID].Activity.State; got != domain.ActivityActive {
		t.Fatalf("current idle snapshot did not reconcile to active: %q", got)
	}
}

func TestActivity_RepeatedUserPromptFencesTerminalReconciliation(t *testing.T) {
	m, st, _ := newManager()
	before := time.Unix(100, 0).UTC()
	after := before // Session writes need not move the wall-clock timestamp.
	m.clock = func() time.Time { return after }
	rec := working("mer-1")
	rec.FirstSignalAt = before
	rec.UpdatedAt = before
	st.sessions[rec.ID] = rec

	if err := m.ApplyActivitySignal(ctx, rec.ID, ports.ActivitySignal{
		Valid: true,
		State: domain.ActivityActive,
		Event: "user-prompt-submit",
	}); err != nil {
		t.Fatal(err)
	}
	if got := st.sessions[rec.ID].UpdatedAt; !got.Equal(after) {
		t.Fatalf("updated at = %v, want %v", got, after)
	}

	if err := m.ApplyActivitySignal(ctx, rec.ID, ports.ActivitySignal{
		Valid:            true,
		State:            domain.ActivityIdle,
		Event:            "terminal-idle",
		ExpectedRevision: &rec.Revision,
	}); err != nil {
		t.Fatal(err)
	}
	if got := st.sessions[rec.ID].Activity.State; got != domain.ActivityActive {
		t.Fatalf("fresh prompt was overwritten with %q", got)
	}
}

func TestActivity_BlankAgentSessionIDDoesNotOverwriteMetadata(t *testing.T) {
	m, st, _ := newManager()
	rec := working("mer-1")
	rec.Metadata.AgentSessionID = "existing-native-1"
	st.sessions["mer-1"] = rec

	if err := m.ApplyActivitySignal(ctx, "mer-1", ports.ActivitySignal{
		Valid:          true,
		State:          domain.ActivityActive,
		AgentSessionID: "   ",
	}); err != nil {
		t.Fatal(err)
	}
	if got := st.sessions["mer-1"].Metadata.AgentSessionID; got != "existing-native-1" {
		t.Fatalf("AgentSessionID = %q, want existing-native-1", got)
	}
}

func TestActivity_MissingSessionReturnsNotFound(t *testing.T) {
	m, _, _ := newManager()
	err := m.ApplyActivitySignal(ctx, "missing-1", ports.ActivitySignal{Valid: true, State: domain.ActivityWaitingInput})
	if !errors.Is(err, ports.ErrSessionNotFound) {
		t.Fatalf("err = %v, want ErrSessionNotFound", err)
	}
}

func TestActivity_ExitedPreservesLiveSessionAndRejectsDelayedHooks(t *testing.T) {
	m, st, _ := newManager()
	rec := working("mer-1")
	rec.FirstSignalAt = time.Now().Add(-time.Minute)
	st.sessions["mer-1"] = rec
	m.flights["mer-1"] = &toolFlight{inflight: map[string]string{"tool-1": "Bash"}, blockedCandidate: "tool-1"}

	if err := m.ApplyActivitySignal(ctx, "mer-1", ports.ActivitySignal{Valid: true, State: domain.ActivityExited}); err != nil {
		t.Fatal(err)
	}
	exited := st.sessions["mer-1"]
	if exited.IsTerminated || exited.Activity.State != domain.ActivityExited {
		t.Fatalf("agent exit should preserve live session, got %+v", exited)
	}
	if _, ok := m.flights["mer-1"]; ok {
		t.Fatal("tool-flight state leaked after agent exit")
	}

	if err := m.ApplyActivitySignal(ctx, "mer-1", ports.ActivitySignal{Valid: true, State: domain.ActivityActive}); err != nil {
		t.Fatal(err)
	}
	stillExited := st.sessions["mer-1"]
	if stillExited.IsTerminated || stillExited.Activity.State != domain.ActivityExited {
		t.Fatalf("delayed active signal resurrected exited launch: %+v", stillExited)
	}
}

func TestActivity_UserPromptResumesExitedWorkload(t *testing.T) {
	m, st, _ := newManager()
	rec := working("mer-1")
	rec.Activity.State = domain.ActivityExited
	rec.Metadata.RuntimeLaunchID = "launch-2"
	st.sessions["mer-1"] = rec
	signalAt := time.Unix(123, 0).UTC()

	if err := m.ApplyActivitySignal(ctx, "mer-1", ports.ActivitySignal{
		Valid:     true,
		State:     domain.ActivityActive,
		Event:     "user-prompt-submit",
		Timestamp: signalAt,
		LaunchID:  "launch-2",
	}); err != nil {
		t.Fatal(err)
	}

	got := st.sessions["mer-1"]
	if got.IsTerminated || got.Activity.State != domain.ActivityActive {
		t.Fatalf("valid prompt did not resume exited workload: %+v", got)
	}
	if !got.Activity.LastActivityAt.Equal(signalAt) {
		t.Fatalf("last activity = %v, want %v", got.Activity.LastActivityAt, signalAt)
	}
}

func TestActivity_StaleUserPromptDoesNotResumeExitedWorkload(t *testing.T) {
	m, st, _ := newManager()
	rec := working("mer-1")
	rec.Activity.State = domain.ActivityExited
	rec.Metadata.RuntimeLaunchID = "launch-2"
	st.sessions["mer-1"] = rec

	if err := m.ApplyActivitySignal(ctx, "mer-1", ports.ActivitySignal{
		Valid:    true,
		State:    domain.ActivityActive,
		Event:    "user-prompt-submit",
		LaunchID: "launch-1",
	}); err != nil {
		t.Fatal(err)
	}
	if got := st.sessions["mer-1"]; !reflect.DeepEqual(got, rec) {
		t.Fatalf("stale prompt resumed exited workload: %+v", got)
	}
}

func TestActivity_CurrentChatControllerResumesExitedWorkload(t *testing.T) {
	signals := []ports.ActivitySignal{
		{Valid: true, State: domain.ActivityActive, Event: "chat.turn.started", ControllerGeneration: "gen-current"},
		{Valid: true, State: domain.ActivityIdle, Event: "chat.turn.completed", ControllerGeneration: "gen-current"},
		{Valid: true, State: domain.ActivityWaitingInput, Event: "chat.input.requested", ControllerGeneration: "gen-current"},
	}
	for _, signal := range signals {
		m, st, _ := newManager()
		st.sessions["mer-1"] = domain.SessionRecord{
			ID: "mer-1", ProjectID: "mer", Mode: domain.SessionModeChat,
			Metadata: domain.SessionMetadata{ControllerGeneration: "gen-current"},
			Activity: domain.Activity{State: domain.ActivityExited},
		}
		if err := m.ApplyActivitySignal(ctx, "mer-1", signal); err != nil {
			t.Fatalf("event %q: %v", signal.Event, err)
		}
		if got := st.sessions["mer-1"].Activity.State; got != signal.State {
			t.Fatalf("event %q left state %q, want %q", signal.Event, got, signal.State)
		}
	}
}

func TestActivity_LivenessProbeResumesExitedWorkload(t *testing.T) {
	m, st, _ := newManager()
	rec := working("mer-1")
	rec.Activity.State = domain.ActivityExited
	rec.Metadata.RuntimeLaunchID = "launch-2"
	st.sessions["mer-1"] = rec
	signalAt := time.Unix(123, 0).UTC()

	if err := m.ApplyActivitySignal(ctx, "mer-1", ports.ActivitySignal{
		Valid:     true,
		State:     domain.ActivityIdle,
		Event:     "liveness-probe",
		Timestamp: signalAt,
		LaunchID:  "launch-2",
	}); err != nil {
		t.Fatal(err)
	}

	got := st.sessions["mer-1"]
	if got.IsTerminated || got.Activity.State != domain.ActivityIdle {
		t.Fatalf("liveness probe did not reconcile exited workload: %+v", got)
	}
	if !got.Activity.LastActivityAt.Equal(signalAt) {
		t.Fatalf("last activity = %v, want %v", got.Activity.LastActivityAt, signalAt)
	}
}

func TestActivity_StaleLaunchSignalIsIgnored(t *testing.T) {
	m, st, _ := newManager()
	rec := working("mer-1")
	rec.Metadata.RuntimeLaunchID = "launch-2"
	st.sessions["mer-1"] = rec
	before := st.sessions["mer-1"]
	if err := m.ApplyActivitySignal(ctx, "mer-1", ports.ActivitySignal{Valid: true, State: domain.ActivityExited, LaunchID: "launch-1"}); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(st.sessions["mer-1"], before) {
		t.Fatalf("stale process exit mutated session: %+v", st.sessions["mer-1"])
	}
}

func TestActivity_NewLaunchSignalWaitsForMarkSpawned(t *testing.T) {
	m, st, _ := newManager()
	rec := working("mer-1")
	rec.Activity.State = domain.ActivityExited
	rec.Metadata.RuntimeLaunchID = "launch-old"
	st.sessions["mer-1"] = rec

	if err := m.PrepareLaunch("mer-1", "launch-new"); err != nil {
		t.Fatal(err)
	}
	signalAt := time.Unix(123, 0).UTC()
	signalDone := make(chan error, 1)
	go func() {
		signalDone <- m.ApplyActivitySignal(ctx, "mer-1", ports.ActivitySignal{
			Valid:     true,
			State:     domain.ActivityActive,
			Timestamp: signalAt,
			LaunchID:  "launch-new",
		})
	}()

	select {
	case err := <-signalDone:
		t.Fatalf("new-generation signal completed before MarkSpawned: %v", err)
	case <-time.After(25 * time.Millisecond):
	}

	if err := m.MarkSpawned(ctx, "mer-1", domain.SessionMetadata{
		RuntimeHandleID: "tmux-mer-1",
		RuntimeLaunchID: "launch-new",
	}); err != nil {
		t.Fatal(err)
	}
	if err := <-signalDone; err != nil {
		t.Fatal(err)
	}

	got := st.sessions["mer-1"]
	if got.IsTerminated || got.Activity.State != domain.ActivityActive {
		t.Fatalf("early signal was not applied after spawn commit: %+v", got)
	}
	if got.Metadata.RuntimeLaunchID != "launch-new" {
		t.Fatalf("runtime launch id = %q, want launch-new", got.Metadata.RuntimeLaunchID)
	}
	if !got.FirstSignalAt.Equal(signalAt) {
		t.Fatalf("first signal at = %v, want %v", got.FirstSignalAt, signalAt)
	}
}

func TestActivity_CancelledLaunchReleasesAndRejectsEarlySignal(t *testing.T) {
	m, st, _ := newManager()
	rec := working("mer-1")
	rec.Activity.State = domain.ActivityExited
	rec.Metadata.RuntimeLaunchID = "launch-old"
	st.sessions["mer-1"] = rec

	if err := m.PrepareLaunch("mer-1", "launch-new"); err != nil {
		t.Fatal(err)
	}
	signalDone := make(chan error, 1)
	go func() {
		signalDone <- m.ApplyActivitySignal(ctx, "mer-1", ports.ActivitySignal{
			Valid:    true,
			State:    domain.ActivityActive,
			LaunchID: "launch-new",
		})
	}()

	m.CancelLaunch("mer-1", "launch-new")
	if err := <-signalDone; err != nil {
		t.Fatal(err)
	}
	if got := st.sessions["mer-1"]; !reflect.DeepEqual(got, rec) {
		t.Fatalf("cancelled launch signal mutated durable state: %+v", got)
	}
}

func TestPrepareLaunchRejectsOverlappingGeneration(t *testing.T) {
	m, _, _ := newManager()
	if err := m.PrepareLaunch("mer-1", "launch-1"); err != nil {
		t.Fatal(err)
	}
	if err := m.PrepareLaunch("mer-1", "launch-1"); err != nil {
		t.Fatalf("same generation should be idempotent: %v", err)
	}
	if err := m.PrepareLaunch("mer-1", "launch-2"); err == nil {
		t.Fatal("overlapping generation was accepted")
	}
	m.CancelLaunch("mer-1", "launch-1")
}
