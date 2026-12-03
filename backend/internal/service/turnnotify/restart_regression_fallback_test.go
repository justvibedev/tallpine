package turnnotify

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
)

func TestFallbackSuppressionSurvivesRestart(t *testing.T) {
	for _, mode := range []domain.SessionMode{domain.SessionModeChat, domain.SessionModeTUI} {
		for _, state := range []domain.ReportState{domain.ReportDone, domain.ReportNeedsInput, domain.ReportStuck, domain.ReportCheckpoint} {
			for _, before := range []bool{true, false} {
				name := string(mode) + "/" + string(state)
				if before {
					name += "/before"
				} else {
					name += "/after"
				}
				t.Run(name, func(t *testing.T) {
					h := newDurableHarness(t, mode)
					if before {
						h.report(state)
						h.restart()
					}
					h.complete("final result")
					if !before {
						h.report(state)
					}
					h.restart()
					h.now = h.now.Add(time.Minute)
					h.o.deliverPending(context.Background())
					want := 0
					if state == domain.ReportCheckpoint {
						want = 1
					}
					if got := len(h.autoReports()); got != want {
						t.Fatalf("reports=%d want=%d", got, want)
					}
				})
			}
		}
	}
}
func TestFallbackReportWriteFailureRetriesAtomically(t *testing.T) {
	h := newDurableHarness(t, domain.SessionModeChat)
	h.complete("final")
	h.now = h.now.Add(time.Minute)
	h.execSQL("CREATE TRIGGER reject_fallback BEFORE INSERT ON reports BEGIN SELECT RAISE(ABORT, 'injected report failure'); END")
	h.o.deliverPending(context.Background())
	if len(h.pending()) != 1 {
		t.Fatal("failed report consumed intent")
	}
	h.restart()
	h.execSQL("DROP TRIGGER reject_fallback")
	h.o.deliverPending(context.Background())
	h.restart()
	h.o.deliverPending(context.Background())
	if len(h.autoReports()) != 1 {
		t.Fatal("retry did not create exactly one report")
	}
}
func TestFallbackCompletionTransactionRollsBack(t *testing.T) {
	h := newDurableHarness(t, domain.SessionModeChat)
	ctx := context.Background()
	injected := errors.New("crash before commit")
	_, err := h.st.ProjectProviderEvent(ctx, "conv", h.rec.ID, "g1", "completion", "turn.completed", "{}", h.now, func(tx context.Context) error {
		if err := h.st.SettleTurn(tx, "conv", "provider-turn-1", domain.TurnStateCompleted, "", h.now); err != nil {
			return err
		}
		if err := h.st.RecordChatTurnFallback(tx, "conv", "provider-turn-1", "final", h.now); err != nil {
			return err
		}
		return injected
	})
	if !errors.Is(err, injected) {
		t.Fatal(err)
	}
	h.restart()
	if len(h.pending()) != 0 {
		t.Fatal("uncommitted intent survived")
	}
	h.complete("final")
	h.restart()
	if len(h.pending()) != 1 {
		t.Fatal("committed completion lost its intent")
	}
}
func TestNewWorkFencesRecoveredFallback(t *testing.T) {
	for _, mode := range []domain.SessionMode{domain.SessionModeChat, domain.SessionModeTUI} {
		t.Run(string(mode), func(t *testing.T) {
			h := newDurableHarness(t, mode)
			h.complete("old answer")
			h.now = h.now.Add(time.Second)
			h.start("turn-2")
			h.restart()
			h.now = h.now.Add(time.Minute)
			h.o.deliverPending(context.Background())
			if len(h.autoReports()) != 0 {
				t.Fatal("old result passed newer work fence")
			}
			h.report(domain.ReportCheckpoint)
			h.complete("new final")
			h.restart()
			h.now = h.now.Add(time.Minute)
			h.o.deliverPending(context.Background())
			rows := h.autoReports()
			if len(rows) != 1 || !strings.Contains(rows[0].Message, "new final") {
				t.Fatalf("reports=%+v", rows)
			}
		})
	}
}
func TestChatReattachmentPreservesCommittedFallback(t *testing.T) {
	h := newDurableHarness(t, domain.SessionModeChat)
	h.complete("committed final")
	h.restart()
	if err := h.st.ClaimLiveChatControllerGeneration(context.Background(), h.rec.ID, "replacement-attachment", ""); err != nil {
		t.Fatal(err)
	}
	h.now = h.now.Add(time.Minute)
	h.o.deliverPending(context.Background())
	if len(h.autoReports()) != 1 {
		t.Fatal("reattachment dropped completion")
	}
}

func TestDuplicateTerminalCompletionKeepsOriginalIntent(t *testing.T) {
	h := newDurableHarness(t, domain.SessionModeTUI)
	h.complete("original final")
	first := h.pending()[0]
	h.now = h.now.Add(10 * time.Second)
	h.complete("duplicate must not replace text")
	h.restart()
	pending := h.pending()
	if len(pending) != 1 || pending[0].ID != first.ID || !pending[0].DueAt.Equal(first.DueAt) || pending[0].Excerpt != "original final" {
		t.Fatalf("duplicate changed intent: %+v", pending)
	}
}

func TestTerminalFallbackActivityCASAndIntentAreAtomic(t *testing.T) {
	h := newDurableHarness(t, domain.SessionModeTUI)
	h.execSQL("CREATE TRIGGER reject_completion BEFORE UPDATE OF completed_at ON turn_fallbacks BEGIN SELECT RAISE(ABORT, 'injected completion failure'); END")
	err := h.o.ApplyActivitySignal(context.Background(), h.rec.ID, ports.ActivitySignal{Valid: true, State: domain.ActivityIdle, Event: "stop", Timestamp: h.now, LaunchID: "launch", AgentSessionID: "native", ProviderTurnID: h.turn, FinalAssistantMessage: "final"})
	if err == nil {
		t.Fatal("failed intent write accepted completion")
	}
	h.restart()
	rec, _, err := h.st.GetSession(context.Background(), h.rec.ID)
	if err != nil || rec.Activity.State != domain.ActivityActive || len(h.pending()) != 0 {
		t.Fatalf("partial completion: %+v err=%v", rec.Activity, err)
	}
	h.execSQL("DROP TRIGGER reject_completion")
	h.complete("final")
	if len(h.pending()) != 1 {
		t.Fatal("retry lost completion")
	}
}

func TestRetiredTerminalOwnerAndPaneWorkFenceFallback(t *testing.T) {
	for _, scenario := range []string{"launch", "thread", "pane-work", "terminated"} {
		t.Run(scenario, func(t *testing.T) {
			h := newDurableHarness(t, domain.SessionModeTUI)
			h.complete("old final")
			ctx := context.Background()
			rec, _, err := h.st.GetSession(ctx, h.rec.ID)
			if err != nil {
				t.Fatal(err)
			}
			switch scenario {
			case "launch":
				rec.Metadata.RuntimeLaunchID = "new-launch"
			case "thread":
				rec.Metadata.AgentSessionID = "new-thread"
			case "terminated":
				rec.IsTerminated = true
			case "pane-work":
				if _, err = h.st.RecordSessionLatestUserPrompt(ctx, h.rec.ID, "new work", rec.UpdatedAt.Add(time.Second)); err != nil {
					t.Fatal(err)
				}
			}
			if scenario != "pane-work" {
				if err = h.st.UpdateSession(ctx, rec); err != nil {
					t.Fatal(err)
				}
			}
			h.restart()
			h.now = h.now.Add(time.Minute)
			h.o.deliverPending(ctx)
			if len(h.autoReports()) != 0 {
				t.Fatal("stale completion emitted")
			}
		})
	}
}

func TestIntentionalRetirementDoesNotInventExitOrEraseCommittedFinal(t *testing.T) {
	h := newDurableHarness(t, domain.SessionModeTUI)
	h.complete("committed final")
	if err := h.o.ApplyActivitySignal(context.Background(), h.rec.ID, ports.ActivitySignal{Valid: true, State: domain.ActivityExited, Event: "session-end", Timestamp: h.now, LaunchID: "launch", AgentSessionID: "native", IntentionalStop: true}); err != nil {
		t.Fatal(err)
	}
	h.restart()
	h.now = h.now.Add(time.Minute)
	h.o.deliverPending(context.Background())
	reports, err := h.st.ListReportsByProject(context.Background(), h.rec.ProjectID)
	if err != nil || len(reports) != 1 || !strings.HasPrefix(reports[0].Message, "[auto] turn_ended") {
		t.Fatalf("reports=%+v err=%v", reports, err)
	}
}

func TestAmbiguousClaudeQueueDoesNotCreateGuessedDurableIdentity(t *testing.T) {
	h := newDurableHarness(t, domain.SessionModeTUI)
	ctx := context.Background()
	rec, _, err := h.st.GetSession(ctx, h.rec.ID)
	if err != nil {
		t.Fatal(err)
	}
	rec.Harness = domain.HarnessClaudeCode
	if err = h.st.UpdateSession(ctx, rec); err != nil {
		t.Fatal(err)
	}
	for _, submission := range []string{"submission-1", "submission-2"} {
		if err = h.o.ApplyActivitySignal(ctx, h.rec.ID, ports.ActivitySignal{Valid: true, State: domain.ActivityActive, Event: "user-prompt-submit", Timestamp: h.now, LaunchID: "launch", AgentSessionID: "native", ProviderTurnID: "reused-anchor", SubmissionID: submission, LatestUserPrompt: submission}); err != nil {
			t.Fatal(err)
		}
	}
	h.report(domain.ReportDone)
	for _, text := range []string{"first answer", "later final"} {
		if err = h.o.ApplyActivitySignal(ctx, h.rec.ID, ports.ActivitySignal{Valid: true, State: domain.ActivityIdle, Event: "stop", Timestamp: h.now, LaunchID: "launch", AgentSessionID: "native", ProviderTurnID: "reused-anchor", FinalAssistantMessage: text}); err != nil {
			t.Fatal(err)
		}
	}
	// This path is explicitly unsupported for durable recovery. Reused anchors
	// must not become one ledger row which overwrites or suppresses a later final.
	if len(h.pending()) != 0 {
		t.Fatal("ambiguous completion manufactured a durable identity")
	}
}

func TestNewChatOwnerFencesCommittedFallback(t *testing.T) {
	h := newDurableHarness(t, domain.SessionModeChat)
	h.complete("old owner final")
	if err := h.st.ClaimChatControllerGeneration(context.Background(), h.rec.ID, "new-provider"); err != nil {
		t.Fatal(err)
	}
	h.restart()
	h.now = h.now.Add(time.Minute)
	h.o.deliverPending(context.Background())
	if len(h.autoReports()) != 0 {
		t.Fatal("old generation survived genuine replacement")
	}
}
