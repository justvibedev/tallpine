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

func TestInterfaceHandoffPreservesFinalDisposition(t *testing.T) {
	for _, disposition := range []string{"pending", "emitted", "suppressed"} {
		for _, path := range []string{"claim", "rollback", "recovery", "live reconnect"} {
			t.Run(disposition+"/"+path, func(t *testing.T) {
				h := newDurableHarness(t, domain.SessionModeTUI)
				ctx := context.Background()
				h.complete("original final")
				original := h.pending()[0]
				if disposition == "suppressed" {
					h.report(domain.ReportDone)
				}
				if disposition == "emitted" {
					h.now = original.DueAt
					h.o.deliverPending(ctx)
				}
				generation := h.handoff()
				h.restart() // The committed empty-owner epoch must itself preserve the result.
				if disposition == "pending" {
					if p := h.pending(); len(p) != 1 || p[0] != original {
						t.Fatalf("epoch changed final: %+v", p)
					}
				}
				if got := h.handoffGeneration("handoff"); got != generation {
					t.Fatal("restart changed reserved claim")
				}
				if path == "rollback" || path == "recovery" {
					if err := h.st.ClaimChatControllerGeneration(ctx, h.rec.ID, generation); err != nil {
						t.Fatal(err)
					}
					changed, err := h.st.RestoreSessionControllerEpoch(ctx, h.rec.ID, domain.SessionModeChat, domain.SessionModeTUI, "native", h.now)
					if err != nil || !changed {
						t.Fatalf("restore: %v %v", changed, err)
					}
					if path == "recovery" {
						changed, err = h.st.AdvanceSessionInterfaceTransition(ctx, "handoff", domain.SessionInterfaceTransitionSourceStopped,
							domain.SessionInterfaceTransitionRecovery, "native", "DAEMON_RESTARTED", "", h.now)
						if err != nil || !changed {
							t.Fatalf("recovery: %v %v", changed, err)
						}
						h.restart()
						generation = h.handoffGeneration("")
					} else {
						generation = h.handoffGeneration("handoff")
					}
					rec, _, err := h.st.GetSession(ctx, h.rec.ID)
					if err != nil {
						t.Fatal(err)
					}
					rec.Metadata.RuntimeLaunchID = generation
					rec.Metadata.AgentSessionIDLaunchID = generation
					if err = h.st.UpdateSession(ctx, rec); err != nil {
						t.Fatal(err)
					}
				} else {
					if err := h.st.ClaimChatControllerGeneration(ctx, h.rec.ID, generation); err != nil {
						t.Fatal(err)
					}
					if path == "live reconnect" {
						if err := h.st.ClaimLiveChatControllerGeneration(ctx, h.rec.ID, "live-reconnect", ""); err != nil {
							t.Fatal(err)
						}
					}
				}
				h.restart()
				if disposition == "pending" {
					if p := h.pending(); len(p) != 1 || p[0] != original {
						t.Fatalf("claim changed final: %+v", p)
					}
				}
				h.now = original.DueAt
				h.o.deliverPending(ctx)
				h.restart()
				h.o.deliverPending(ctx)
				want := 1
				if disposition == "suppressed" {
					want = 0
				}
				if got := len(h.autoReports()); got != want {
					t.Fatalf("reports=%d want=%d", got, want)
				}
				owns, err := h.st.HasCurrentCompletedTurnFallback(ctx, h.rec.ID)
				if err != nil || !owns {
					t.Fatalf("lost final disposition: %v %v", owns, err)
				}
			})
		}
	}
}

func TestInterfaceHandoffRejectsUnrelatedClaims(t *testing.T) {
	for _, scenario := range []string{"wrong target", "later replacement", "stale transition", "fresh epoch"} {
		t.Run(scenario, func(t *testing.T) {
			h := newDurableHarness(t, domain.SessionModeTUI)
			ctx := context.Background()
			h.complete("old final")
			generation := h.handoff()
			rec, _, err := h.st.GetSession(ctx, h.rec.ID)
			if err != nil {
				t.Fatal(err)
			}
			if scenario == "stale transition" {
				got, err := h.st.TurnFallbackHandoffGeneration(ctx, rec.ID, rec.ControllerOwner(), "wrong-saga")
				if err != nil || got != "" {
					t.Fatalf("stale saga authorized %q: %v", got, err)
				}
			}
			if scenario == "later replacement" {
				if err = h.st.ClaimChatControllerGeneration(ctx, h.rec.ID, generation); err != nil {
					t.Fatal(err)
				}
			}
			if scenario == "fresh epoch" {
				rec.Metadata.ProviderConversationID = "different-native"
				if err = h.st.UpdateSession(ctx, rec); err != nil {
					t.Fatal(err)
				}
			} else if err = h.st.ClaimChatControllerGeneration(ctx, h.rec.ID, "unrelated-generation"); err != nil {
				t.Fatal(err)
			}
			h.restart()
			if p := h.pending(); len(p) != 0 {
				t.Fatalf("unrelated claim adopted %+v", p)
			}
			owns, err := h.st.HasCurrentCompletedTurnFallback(ctx, h.rec.ID)
			if err != nil || owns {
				t.Fatalf("old final hides new exit: %v %v", owns, err)
			}
		})
	}
}

func TestInterfaceHandoffEpochRollbackAndNewWork(t *testing.T) {
	h := newDurableHarness(t, domain.SessionModeTUI)
	ctx := context.Background()
	h.complete("keep this final")
	original := h.pending()[0]
	h.execSQL(`CREATE TRIGGER reject_carry BEFORE UPDATE OF carry_transition_id ON turn_fallbacks BEGIN SELECT RAISE(ABORT, 'carry failed'); END`)
	_, _, err := h.st.CreateSessionInterfaceTransition(ctx, domain.SessionInterfaceTransition{ID: "handoff", SessionID: h.rec.ID,
		SourceMode: domain.SessionModeTUI, TargetMode: domain.SessionModeChat, Policy: domain.SessionInterfaceTransitionDrain,
		HistoryPolicy: domain.SessionInterfaceTransitionHistoryStrict, Phase: domain.SessionInterfaceTransitionSourceStopped,
		NativeConversationID: "native", CreatedAt: h.now, UpdatedAt: h.now})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = h.st.CommitSessionControllerEpoch(ctx, h.rec.ID, domain.SessionModeTUI, domain.SessionModeChat, "native", h.now); err == nil {
		t.Fatal("carry failure did not roll back epoch")
	}
	h.restart()
	rec, _, err := h.st.GetSession(ctx, h.rec.ID)
	if err != nil || rec.Mode != domain.SessionModeTUI {
		t.Fatalf("epoch leaked: %+v %v", rec, err)
	}
	if p := h.pending(); len(p) != 1 || p[0] != original {
		t.Fatalf("rollback lost final: %+v", p)
	}
	h.execSQL(`DROP TRIGGER reject_carry`)
	if changed, err := h.st.CommitSessionControllerEpoch(ctx, h.rec.ID, domain.SessionModeTUI, domain.SessionModeChat, "native", h.now); err != nil || !changed {
		t.Fatalf("epoch retry: %v %v", changed, err)
	}
	generation := h.handoffGeneration("handoff")
	if err := h.st.ClaimChatControllerGeneration(ctx, h.rec.ID, generation); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.CreateConversation(ctx, "handoff-chat", domain.ConversationScopeSession, h.rec.ProjectID, h.rec.ID, h.now); err != nil {
		t.Fatal(err)
	}
	h.execSQL(`CREATE TRIGGER reject_intake BEFORE INSERT ON conversation_messages BEGIN SELECT RAISE(ABORT, 'intake failed'); END`)
	msg := domain.ConversationMessage{ID: "new-message", Role: domain.MessageRoleUser, Origin: domain.MessageOriginHuman, Text: "new work", ClientMessageID: "new"}
	if _, err := h.st.AppendUserMessage(ctx, "handoff-chat", h.rec.ID, generation, msg, "new-turn", h.now); err == nil {
		t.Fatal("intake failure ignored")
	}
	if p := h.pending(); len(p) != 1 || p[0] != original {
		t.Fatalf("failed intake retired final: %+v", p)
	}
	h.execSQL(`DROP TRIGGER reject_intake`)
	if _, err := h.st.AppendUserMessage(ctx, "handoff-chat", h.rec.ID, generation, msg, "new-turn", h.now); err != nil {
		t.Fatal(err)
	}
	h.restart()
	if p := h.pending(); len(p) != 0 {
		t.Fatalf("accepted Chat work kept old final: %+v", p)
	}
}

func TestRejectedPromptDoesNotRetireFinal(t *testing.T) {
	for _, scenario := range []string{"stale", "duplicate", "nested", "wrong launch"} {
		t.Run(scenario, func(t *testing.T) {
			h := newDurableHarness(t, domain.SessionModeTUI)
			ctx := context.Background()
			h.complete("original final")
			original := h.pending()[0]
			signal := ports.ActivitySignal{Valid: true, State: domain.ActivityActive, Event: "user-prompt-submit", Timestamp: h.now.Add(time.Second), LaunchID: "launch", AgentSessionID: "native", LatestUserPrompt: "new prompt"}
			switch scenario {
			case "stale":
				signal.Timestamp = h.now.Add(-time.Second)
			case "duplicate":
				signal.Timestamp = h.now
				signal.LatestUserPrompt = "request turn-1"
			case "nested":
				signal.SubagentID = "child"
			case "wrong launch":
				signal.LaunchID = "old-launch"
			}
			if err := h.o.ApplyActivitySignal(ctx, h.rec.ID, signal); err != nil {
				t.Fatal(err)
			}
			h.restart()
			if p := h.pending(); len(p) != 1 || p[0] != original {
				t.Fatalf("rejected prompt retired final: %+v", p)
			}
		})
	}
}

func TestPreparedHandoffPublicationPreservesFinalAtomically(t *testing.T) {
	for _, disposition := range []string{"pending", "emitted", "suppressed"} {
		for _, failure := range []string{"none", "history", "claim"} {
			t.Run(disposition+"/"+failure, func(t *testing.T) {
				h := newDurableHarness(t, domain.SessionModeTUI)
				ctx := context.Background()
				h.complete("original prepared final")
				original := h.pending()[0]
				if disposition == "suppressed" {
					h.report(domain.ReportDone)
				}
				if disposition == "emitted" {
					h.now = original.DueAt
					h.o.deliverPending(ctx)
				}
				generation := h.handoff()
				conversation, err := h.st.CreateConversation(ctx, "prepared-conversation", domain.ConversationScopeSession, h.rec.ProjectID, h.rec.ID, h.now)
				if err != nil {
					t.Fatal(err)
				}
				rec, _, err := h.st.GetSession(ctx, h.rec.ID)
				if err != nil {
					t.Fatal(err)
				}
				rec.Metadata.ControllerGeneration = generation
				branch := domain.ConversationBranch{ID: "prepared-branch", ConversationID: conversation.ID, SessionID: rec.ID,
					ProviderConversationID: "native", ParentBranchID: conversation.ActiveBranchID, ProviderScopeID: "prepared-branch", ProviderIDsScoped: true, CreatedAt: h.now}
				if failure == "claim" {
					h.execSQL(`CREATE TRIGGER reject_owner_claim BEFORE UPDATE OF owner_claimed ON turn_fallbacks WHEN NEW.owner_claimed=1 BEGIN SELECT RAISE(ABORT, 'claim failed'); END`)
				}
				prepare := func(txCtx context.Context) error {
					if err := h.st.AdoptProviderTurn(txCtx, conversation.ID, rec.ID, generation, "imported-turn", "imported-provider-turn", h.now); err != nil {
						return err
					}
					if err := h.st.SettleTurn(txCtx, conversation.ID, "imported-provider-turn", domain.TurnStateCompleted, "", h.now); err != nil {
						return err
					}
					if failure == "history" {
						return errors.New("history failed")
					}
					return nil
				}
				err = h.st.CommitChatSpawnPrepared(ctx, rec, branch, nil, prepare)
				if (err != nil) != (failure != "none") {
					t.Fatalf("publication error=%v", err)
				}
				h.restart()
				current, _, err := h.st.GetSession(ctx, rec.ID)
				if err != nil {
					t.Fatal(err)
				}
				snapshot, err := h.st.LoadConversationSnapshot(ctx, conversation.ID)
				if err != nil {
					t.Fatal(err)
				}
				if failure != "none" {
					if current.Metadata.ControllerGeneration != "" || len(snapshot.Turns) != 0 || snapshot.Conversation.ActiveBranchID != conversation.ActiveBranchID {
						t.Fatal("failed publication leaked ownership or history")
					}
					if got := h.handoffGeneration("handoff"); got != generation {
						t.Fatal("failed publication changed reservation")
					}
					if failure == "claim" {
						h.execSQL(`DROP TRIGGER reject_owner_claim`)
					}
				} else if current.Metadata.ControllerGeneration != generation || len(snapshot.Turns) != 1 {
					t.Fatal("publication did not commit together")
				}
				if disposition == "pending" {
					if p := h.pending(); len(p) != 1 || p[0] != original {
						t.Fatalf("publication changed final: %+v", p)
					}
				}
				h.now = original.DueAt
				h.o.deliverPending(ctx)
				h.restart()
				h.o.deliverPending(ctx)
				want := 1
				if disposition == "suppressed" {
					want = 0
				}
				if got := len(h.autoReports()); got != want {
					t.Fatalf("reports=%d want=%d", got, want)
				}
			})
		}
	}
}

func TestCarriedFinalSuppressionAndRetry(t *testing.T) {
	for _, state := range []domain.ReportState{domain.ReportDone, domain.ReportNeedsInput, domain.ReportStuck, domain.ReportCheckpoint} {
		t.Run(string(state), func(t *testing.T) {
			h := newDurableHarness(t, domain.SessionModeTUI)
			ctx := context.Background()
			h.complete("carried answer")
			original := h.pending()[0]
			generation := h.handoff()
			if err := h.st.ClaimChatControllerGeneration(ctx, h.rec.ID, generation); err != nil {
				t.Fatal(err)
			}
			h.report(state)
			h.restart()
			h.now = original.DueAt
			if state == domain.ReportCheckpoint {
				h.execSQL(`CREATE TRIGGER reject_report BEFORE INSERT ON reports BEGIN SELECT RAISE(ABORT, 'report failed'); END`)
				h.o.deliverPending(ctx)
				h.restart()
				if p := h.pending(); len(p) != 1 || p[0] != original {
					t.Fatalf("failed report changed carried final: %+v", p)
				}
				h.execSQL(`DROP TRIGGER reject_report`)
			}
			h.o.deliverPending(ctx)
			h.restart()
			h.o.deliverPending(ctx)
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

// Chat turns without a committed completion row (interrupted, auth-wait,
// unrecorded) must keep the legacy idle timer instead of going silent.
func TestChatDurableSignalRequiresCompletedRow(t *testing.T) {
	h := newDurableHarness(t, domain.SessionModeChat)
	ctx := context.Background()
	if h.o.durableSignal(ctx, h.rec.ID, ports.ActivitySignal{}) {
		t.Fatal("turn without a completed durable row disabled the legacy timer")
	}
	h.complete("final")
	if !h.o.durableSignal(ctx, h.rec.ID, ports.ActivitySignal{}) {
		t.Fatal("completed durable row did not own the notice")
	}
}

// A Chat turn without a durable row (interrupted/unrecorded) gets the legacy
// idle notice after the delay. The next turn's durable completion must add
// exactly one notice of its own, and neither may be repeated afterwards.
func TestChatLegacyIdleNoticeThenDurableTurnNotDuplicated(t *testing.T) {
	h := newDurableHarness(t, domain.SessionModeChat)
	var timers []func()
	h.o.AfterFunc = func(d time.Duration, f func()) stopper {
		tm := &fakeTimer{}
		timers = append(timers, func() {
			if !tm.stopped {
				f()
			}
		})
		return tm
	}
	chatSignal := func(event, text string) {
		t.Helper()
		err := h.o.ApplyActivitySignal(context.Background(), h.rec.ID, ports.ActivitySignal{Valid: true, State: domain.ActivityIdle, Event: event, Timestamp: h.now, ControllerGeneration: "g1", FinalAssistantMessage: text})
		if err != nil {
			t.Fatal(err)
		}
	}
	chatSignal("chat.turn.started", "")
	chatSignal("chat.turn.completed", "interrupted partial")
	if len(timers) != 1 {
		t.Fatalf("legacy timer armed %d times, want 1", len(timers))
	}
	h.now = h.now.Add(DefaultIdleDelay)
	timers[0]()
	if got := len(noticeReports(h)); got != 1 {
		t.Fatalf("legacy notice reports=%d, want 1", got)
	}
	// Redelivery of the same completion, and a delivery sweep, add nothing.
	chatSignal("chat.turn.completed", "interrupted partial")
	h.o.deliverPending(context.Background())
	if got := len(noticeReports(h)); got != 1 {
		t.Fatalf("duplicate legacy notice: %d", got)
	}
	h.start("turn-2")
	chatSignal("chat.turn.started", "")
	h.complete("final")
	chatSignal("chat.turn.completed", "final")
	if len(timers) != 1 {
		t.Fatalf("durable turn armed the legacy timer (%d timers)", len(timers))
	}
	h.now = h.now.Add(domain.TurnFallbackDelay)
	h.o.deliverPending(context.Background())
	h.o.deliverPending(context.Background())
	if got := len(noticeReports(h)); got != 2 {
		t.Fatalf("turn-ended notices=%d, want 2 (one per turn): %+v", got, noticeReports(h))
	}
}

func noticeReports(h *durableHarness) []domain.ReportRecord {
	h.t.Helper()
	rows, err := h.st.ListReportsByProject(context.Background(), h.rec.ProjectID)
	if err != nil {
		h.t.Fatal(err)
	}
	var result []domain.ReportRecord
	for _, r := range rows {
		if strings.Contains(r.Message, "turn_ended") {
			result = append(result, r)
		}
	}
	return result
}

// B317: a turn stopped by the usage limit reaches the orchestrator as a pause,
// not as an idle worker quoting its earlier message.
func TestUsageLimitedFallbackReportsPauseNotLastMessage(t *testing.T) {
	h := newDurableHarness(t, domain.SessionModeChat)
	until := h.now.Add(23 * time.Minute)
	h.complete(domain.UsageLimitFallbackExcerpt(until, true))
	h.now = h.now.Add(time.Minute)
	h.o.deliverPending(context.Background())
	reports := h.autoReports()
	if len(reports) != 1 {
		t.Fatalf("reports = %d, want 1", len(reports))
	}
	msg := reports[0].Message
	if !strings.Contains(msg, "usage_limited") || !strings.Contains(msg, "paused until "+until.UTC().Format(time.RFC3339)) ||
		strings.Contains(msg, "went idle") || strings.Contains(msg, "Last message") {
		t.Fatalf("message = %q", msg)
	}
}
