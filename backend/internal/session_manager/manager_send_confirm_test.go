package sessionmanager

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/adapters/agent/claudecode"
	"tallpine.eu/tallpine/backend/internal/adapters/agent/codex"
	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
)

func TestSend_ConfirmsAndNudgesUntilActive(t *testing.T) {
	t.Parallel()

	// A signaling harness starts idle. The first nudge (Enter-only Send) should
	// flip the session active, after which confirmActive stops. Net: the
	// initial message plus exactly one nudge.
	st := newFakeStore()
	st.sessions["s1"] = pastStartupGate(domain.SessionRecord{ID: "s1", Harness: "claude-code",
		Activity: domain.Activity{State: domain.ActivityIdle}})
	// A messenger that flips the session active on the first Enter-only nudge,
	// mimicking the agent accepting the prompt.
	msg := &flipOnNudgeMessenger{sessionID: "s1", store: st}
	m := newSendTestManager(t, signalingAgent{}, msg, st)

	if err := m.SendWithOptions(context.Background(), "s1", "do the thing", nil, ports.MessageDeliveryOptions{AuthoredByUser: true}); err != nil {
		t.Fatalf("Send: %v", err)
	}
	if len(msg.msgs) != 2 {
		t.Fatalf("Send calls = %d, want 2 (initial + one nudge)", len(msg.msgs))
	}
	if msg.msgs[0] != "do the thing" {
		t.Fatalf("first msg = %q, want the prompt", msg.msgs[0])
	}
	if msg.msgs[1] != "" {
		t.Fatalf("nudge msg = %q, want empty (Enter-only)", msg.msgs[1])
	}
	if got := st.sessions["s1"].Activity.State; got != domain.ActivityActive {
		t.Fatalf("Activity.State = %q, want active", got)
	}
}

func TestSend_ConfirmBudgetCapsRetries(t *testing.T) {
	t.Parallel()

	// A signaling harness that never goes active must still terminate: at most
	// maxAttempts Sends (initial + maxAttempts-1 nudges), and Send surfaces ErrDeliveryUnconfirmed.
	st := newFakeStore()
	st.sessions["s1"] = pastStartupGate(domain.SessionRecord{ID: "s1", Harness: "claude-code",
		Activity: domain.Activity{State: domain.ActivityIdle}})
	msg := &fakeMessenger{}
	m := newSendTestManager(t, signalingAgent{}, msg, st)
	var logBuf bytes.Buffer
	m.logger = slog.New(slog.NewTextHandler(&logBuf, nil))

	err := m.Send(context.Background(), "s1", "stuck prompt", nil)
	if !errors.Is(err, ErrDeliveryUnconfirmed) {
		t.Fatalf("Send error = %v, want ErrDeliveryUnconfirmed", err)
	}
	if len(msg.msgs) > m.sendConfirm.maxAttempts {
		t.Fatalf("Send calls = %d, want <= %d (budget cap)", len(msg.msgs), m.sendConfirm.maxAttempts)
	}
	if got := st.sessions["s1"].Activity.State; got == domain.ActivityActive {
		t.Fatalf("Activity.State = active, want unchanged (session never went active)")
	}
	logText := logBuf.String()
	if !strings.Contains(logText, "level=WARN") ||
		!strings.Contains(logText, "activity confirmation budget exhausted") ||
		!strings.Contains(logText, "sessionID=s1") ||
		!strings.Contains(logText, "attempts=3") {
		t.Fatalf("log = %q, want exhausted confirmation warning with session and attempt count", logText)
	}
}

func TestSend_ConfirmAcceptsRetainedSubmissionEvidence(t *testing.T) {
	t.Parallel()

	// A user prompt whose UserPromptSubmit hook lands AFTER delivery (advancing
	// LatestUserPromptAt past the delivery instant) but whose turn completes
	// between activity polls leaves the session idle, with Active never observed.
	// Confirmation must treat that later durable submission evidence as success
	// instead of returning a false ErrDeliveryUnconfirmed, which would prompt a
	// duplicate retry of an already-delivered message. The baseline is the
	// delivery instant (options.InteractionAt), so the hook's later write is
	// detectable regardless of when, relative to a store read, it arrives.
	st := newFakeStore()
	base := time.Now()
	st.sessions["s1"] = pastStartupGate(domain.SessionRecord{ID: "s1", Harness: "claude-code",
		Activity: domain.Activity{State: domain.ActivityIdle},
		Metadata: domain.SessionMetadata{LatestUserPromptAt: base}})
	msg := &advancePromptOnNudgeMessenger{sessionID: "s1", store: st, at: base.Add(time.Hour)}
	m := newSendTestManager(t, signalingAgent{}, msg, st)

	if err := m.SendWithOptions(context.Background(), "s1", "do the thing", nil,
		ports.MessageDeliveryOptions{AuthoredByUser: true}); err != nil {
		t.Fatalf("Send error = %v, want nil (retained submission evidence recognized)", err)
	}
	if got := st.sessions["s1"].Activity.State; got == domain.ActivityActive {
		t.Fatalf("Activity.State = active, want it to have stayed idle (evidence path, not the active path)")
	}
}

func TestSend_CoordinationDeliveryIgnoresPromptEvidence(t *testing.T) {
	t.Parallel()

	// A coordination (tallpine send) delivery deliberately leaves LatestUserPromptAt
	// unchanged, so that marker is the wrong evidence for it: an advance during
	// the confirm window can only come from an unrelated concurrent user prompt,
	// and crediting it would falsely confirm a coordination send. Here the nudge
	// advances LatestUserPromptAt but no coordination checkpoint is recorded, so
	// confirmation must still exhaust its budget and surface ErrDeliveryUnconfirmed.
	st := newFakeStore()
	base := time.Now().Add(-time.Hour)
	st.sessions["s1"] = pastStartupGate(domain.SessionRecord{ID: "s1", Harness: "claude-code",
		Activity: domain.Activity{State: domain.ActivityIdle},
		Metadata: domain.SessionMetadata{LatestUserPromptAt: base}})
	msg := &advancePromptOnNudgeMessenger{sessionID: "s1", store: st, at: time.Now()}
	m := newSendTestManager(t, signalingAgent{}, msg, st)

	err := m.Send(context.Background(), "s1", "status update please", nil)
	if !errors.Is(err, ErrDeliveryUnconfirmed) {
		t.Fatalf("Send error = %v, want ErrDeliveryUnconfirmed (coordination send ignores prompt evidence)", err)
	}
}

func TestSend_NoNudgeWhenBlockedAppearsMidWait(t *testing.T) {
	t.Parallel()

	// The permission dialog can appear between polls (e.g. the delivered prompt
	// itself triggered a tool approval). The confirm loop must abort on the
	// first blocked observation instead of nudging after the deadline.
	st := newFakeStore()
	st.sessions["s1"] = pastStartupGate(domain.SessionRecord{ID: "s1", Harness: "claude-code",
		Activity: domain.Activity{State: domain.ActivityIdle}})
	msg := &blockOnSendMessenger{sessionID: "s1", store: st}
	m := newSendTestManager(t, signalingAgent{}, msg, st)

	if err := m.Send(context.Background(), "s1", "run the migration", nil); err != nil {
		t.Fatalf("Send: %v", err)
	}
	if len(msg.msgs) != 1 {
		t.Fatalf("Send calls = %d, want 1 (blocked observed mid-confirm, no nudge)", len(msg.msgs))
	}
}

func TestSend_StillNudgesWhenWaitingInput(t *testing.T) {
	t.Parallel()

	// waiting_input (an idle prompt awaiting the next instruction) is the
	// PRIMARY nudge scenario: a long-idle worker with an unsubmitted pasted
	// draft. The decision-safety guard must not disable it.
	st := newFakeStore()
	st.sessions["s1"] = pastStartupGate(domain.SessionRecord{ID: "s1", Harness: "claude-code",
		Activity: domain.Activity{State: domain.ActivityWaitingInput}})
	msg := &flipOnNudgeMessenger{sessionID: "s1", store: st}
	m := newSendTestManager(t, signalingAgent{}, msg, st)

	if err := m.Send(context.Background(), "s1", "do the thing", nil); err != nil {
		t.Fatalf("Send: %v", err)
	}
	if len(msg.msgs) != 2 {
		t.Fatalf("Send calls = %d, want 2 (initial + one nudge for waiting_input)", len(msg.msgs))
	}
	if msg.msgs[1] != "" {
		t.Fatalf("nudge msg = %q, want empty (Enter-only)", msg.msgs[1])
	}
}

func TestSend_NoNudgeWhenBlockedAppearsBeforeNudge(t *testing.T) {
	t.Parallel()

	// The TOCTOU the per-poll check cannot cover: the session is not blocked on
	// waitForActive's final poll, but a permission dialog lands in the gap
	// before the Enter-only nudge. The just-in-time re-read in confirmActive
	// must catch it — exactly one Send, no nudge.
	st := newFakeStore()
	st.sessions["s1"] = pastStartupGate(domain.SessionRecord{ID: "s1", Harness: "claude-code",
		Activity: domain.Activity{State: domain.ActivityIdle}})
	// blockAfterFirstReadStore flips the session to blocked on read #4. The
	// deterministic read sequence (attemptDeadline 0 makes waitForActive do
	// exactly one poll): #1 Deliver's pre-paste read, #2 Send's harness lookup,
	// #3 waitForActive's poll (idle → timeout), #4 the JIT pre-nudge re-read —
	// which is the first to see blocked, landing the flip in the exact
	// post-final-poll / pre-nudge window this test exists to cover.
	bst := &blockAfterFirstReadStore{fakeStore: st, id: "s1"}
	msg := &fakeMessenger{}
	m := New(Deps{
		Runtime: &fakeRuntime{}, Agents: singleAgent{signalingAgent{}}, Workspace: &fakeWorkspace{},
		Store: bst, Messenger: msg, Lifecycle: &fakeLCM{store: st},
		LookPath: func(string) (string, error) { return "/bin/true", nil },
	})
	m.sendConfirm = sendConfirmConfig{pollInterval: time.Millisecond, attemptDeadline: 0, maxAttempts: 3}

	if err := m.Send(context.Background(), "s1", "run the migration", nil); err != nil {
		t.Fatalf("Send: %v", err)
	}
	if len(msg.msgs) != 1 {
		t.Fatalf("Send calls = %d, want 1 (blocked appeared before nudge, JIT re-read caught it)", len(msg.msgs))
	}
	if bst.reads < 4 {
		t.Fatalf("GetSession reads = %d, want >= 4 (the JIT pre-nudge re-read must have run)", bst.reads)
	}
}

func TestSend_SkipsConfirmForSubmitOnlyHarness(t *testing.T) {
	t.Parallel()

	// A harness that submits but cannot report blocked (for example Kiro) is
	// NOT nudge-safe: confirmActive must be skipped entirely, so an Enter can
	// never reach a permission dialog the harness could not have signalled.
	st := newFakeStore()
	st.sessions["s1"] = pastStartupGate(domain.SessionRecord{ID: "s1", Harness: domain.HarnessKiro,
		Activity: domain.Activity{State: domain.ActivityIdle}})
	msg := &fakeMessenger{}
	m := newSendTestManager(t, submitOnlyAgent{}, msg, st)

	if err := m.Send(context.Background(), "s1", "do the thing", nil); err != nil {
		t.Fatalf("Send: %v", err)
	}
	if len(msg.msgs) != 1 {
		t.Fatalf("Send calls = %d, want 1 (submit-only harness must not be nudged)", len(msg.msgs))
	}
}

func TestHarnessNudgeSafe(t *testing.T) {
	t.Parallel()

	m := New(Deps{Agents: singleAgent{agent: fakeAgent{}}})
	if m.harnessNudgeSafe("claude-code") {
		t.Fatalf("hookless agent reported as nudge-safe")
	}
	m2 := New(Deps{Agents: singleAgent{agent: signalingAgent{}}})
	if !m2.harnessNudgeSafe("claude-code") {
		t.Fatalf("submit+blocked agent not reported as nudge-safe")
	}
	m3 := New(Deps{Agents: singleAgent{agent: submitOnlyAgent{}}})
	if m3.harnessNudgeSafe("claude-code") {
		t.Fatalf("submit-only agent (no blocked signal) reported as nudge-safe")
	}
	m4 := New(Deps{Agents: missingAgents{}})
	if m4.harnessNudgeSafe("claude-code") {
		t.Fatalf("unresolved harness reported as nudge-safe")
	}
}

func TestSwitchTargetsOnlyRetryEnterWhenActivitySignalsMakeItSafe(t *testing.T) {
	t.Parallel()

	agents := testAgentRegistry{
		domain.HarnessClaudeCode: claudecode.New(),
		domain.HarnessCodex:      codex.New(),
	}
	m := New(Deps{Agents: agents})

	cases := []struct {
		harness domain.AgentHarness
		want    bool
	}{
		{domain.HarnessClaudeCode, true},
		{domain.HarnessCodex, false},
	}
	for _, tc := range cases {
		t.Run(string(tc.harness), func(t *testing.T) {
			if got := m.harnessNudgeSafe(tc.harness); got != tc.want {
				t.Fatalf("harnessNudgeSafe(%q) = %v, want %v", tc.harness, got, tc.want)
			}
		})
	}
}

func TestSendEmptyNudgeDoesNotBecomeCoordinationPrompt(t *testing.T) {
	t.Parallel()

	st := newFakeStore()
	st.sessions["s1"] = pastStartupGate(domain.SessionRecord{ID: "s1", Harness: "claude-code"})
	messenger := &fakeMessenger{}
	m := newSendTestManager(t, fakeAgent{}, messenger, st)
	if err := m.Send(context.Background(), "s1", "", nil); err != nil {
		t.Fatal(err)
	}
	if len(messenger.msgs) != 1 || messenger.msgs[0] != "" {
		t.Fatalf("empty nudge=%v", messenger.msgs)
	}
	if !st.sessions["s1"].Metadata.LatestUserPromptAt.IsZero() {
		t.Fatal("nudge counted as human direction")
	}
}
