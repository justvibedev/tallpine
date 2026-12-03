package turnnotify

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/lifecycle"
	"tallpine.eu/tallpine/backend/internal/ports"
	reportsvc "tallpine.eu/tallpine/backend/internal/service/report"
	"tallpine.eu/tallpine/backend/internal/storage/sqlite"
	"tallpine.eu/tallpine/backend/internal/storage/sqlite/sqlitetest"
)

type durableHarness struct {
	t       *testing.T
	dir     string
	st      *sqlite.Store
	rec     domain.SessionRecord
	now     time.Time
	o       *Observer
	reports *reportsvc.Service
	turn    string
}

func newDurableHarness(t *testing.T, mode domain.SessionMode) *durableHarness {
	t.Helper()
	h := &durableHarness{t: t, dir: t.TempDir(), now: time.Date(2026, 10, 26, 12, 0, 0, 0, time.UTC), turn: "turn-1"}
	var err error
	h.st, err = sqlitetest.Open(h.dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { h.o.Close(); _ = h.st.Close() })
	ctx := context.Background()
	if err = h.st.UpsertProject(ctx, domain.ProjectRecord{ID: "fallback", Path: t.TempDir(), RegisteredAt: h.now}); err != nil {
		t.Fatal(err)
	}
	h.rec, err = h.st.CreateSession(ctx, domain.SessionRecord{ProjectID: "fallback", Kind: domain.KindWorker, Harness: domain.HarnessCodex, Mode: mode, CreatedAt: h.now, UpdatedAt: h.now, Activity: domain.Activity{State: domain.ActivityIdle, LastActivityAt: h.now}, Metadata: domain.SessionMetadata{RuntimeLaunchID: "launch", AgentSessionID: "native", AgentSessionIDLaunchID: "launch", ControllerGeneration: "g1"}})
	if err != nil {
		t.Fatal(err)
	}
	if mode == domain.SessionModeChat {
		if _, err = h.st.CreateConversation(ctx, "conv", domain.ConversationScopeSession, h.rec.ProjectID, h.rec.ID, h.now); err != nil {
			t.Fatal(err)
		}
	}
	h.bind()
	h.start("turn-1")
	return h
}
func (h *durableHarness) bind() {
	h.reports = reportsvc.New(reportsvc.Deps{Store: h.st, Now: func() time.Time { return h.now }})
	h.o = New(Deps{Next: lifecycle.New(h.st, nil), Sessions: h.st, Fallbacks: h.st, Reports: h.reports, Now: func() time.Time { return h.now }})
}
func (h *durableHarness) restart() {
	h.t.Helper()
	h.o.Close()
	if err := h.st.Close(); err != nil {
		h.t.Fatal(err)
	}
	var err error
	h.st, err = sqlite.OpenPreMigrated(h.dir)
	if err != nil {
		h.t.Fatal(err)
	}
	h.bind()
}
func (h *durableHarness) signal(event, text string) {
	h.t.Helper()
	state := domain.ActivityActive
	if event == "stop" {
		state = domain.ActivityIdle
	}
	err := h.o.ApplyActivitySignal(context.Background(), h.rec.ID, ports.ActivitySignal{Valid: true, State: state, Event: event, Timestamp: h.now, LaunchID: "launch", AgentSessionID: "native", ProviderTurnID: h.turn, LatestUserPrompt: text, FinalAssistantMessage: text})
	if err != nil {
		h.t.Fatal(err)
	}
}
func (h *durableHarness) start(turn string) {
	h.t.Helper()
	h.turn = turn
	if h.rec.Mode == domain.SessionModeTUI {
		h.signal("user-prompt-submit", "request "+turn)
		return
	}
	ctx := context.Background()
	rec, _, err := h.st.GetSession(ctx, h.rec.ID)
	if err != nil {
		h.t.Fatal(err)
	}
	if _, err := h.st.AppendUserMessage(ctx, "conv", h.rec.ID, rec.Metadata.ControllerGeneration, domain.ConversationMessage{ID: "message-" + turn, Role: domain.MessageRoleUser, Origin: domain.MessageOriginHuman, Text: "request " + turn, ClientMessageID: turn}, turn, h.now); err != nil {
		h.t.Fatal(err)
	}
	if err := h.st.BindPrimaryChatTurnToProvider(ctx, turn, "provider-"+turn, rec.Metadata.ControllerGeneration, h.now); err != nil {
		h.t.Fatal(err)
	}
}
func (h *durableHarness) complete(text string) {
	h.t.Helper()
	if h.rec.Mode == domain.SessionModeTUI {
		h.signal("stop", text)
		return
	}
	rec, _, err := h.st.GetSession(context.Background(), h.rec.ID)
	if err != nil {
		h.t.Fatal(err)
	}
	_, err = h.st.ProjectProviderEvent(context.Background(), "conv", h.rec.ID, rec.Metadata.ControllerGeneration, "complete-"+h.turn, "turn.completed", "{}", h.now, func(ctx context.Context) error {
		if err := h.st.SettleTurn(ctx, "conv", "provider-"+h.turn, domain.TurnStateCompleted, "", h.now); err != nil {
			return err
		}
		return h.st.RecordChatTurnFallback(ctx, "conv", "provider-"+h.turn, text, h.now)
	})
	if err != nil {
		h.t.Fatal(err)
	}
}
func (h *durableHarness) report(state domain.ReportState) {
	h.t.Helper()
	_, err := h.reports.Create(context.Background(), reportsvc.CreateInput{SessionID: h.rec.ID, State: state, Note: "explicit report"})
	if err != nil {
		h.t.Fatal(err)
	}
}
func (h *durableHarness) pending() []domain.TurnFallback {
	h.t.Helper()
	rows, err := h.st.ListPendingTurnFallbacks(context.Background())
	if err != nil {
		h.t.Fatal(err)
	}
	return rows
}
func (h *durableHarness) autoReports() []domain.ReportRecord {
	h.t.Helper()
	rows, err := h.st.ListReportsByProject(context.Background(), h.rec.ProjectID)
	if err != nil {
		h.t.Fatal(err)
	}
	var result []domain.ReportRecord
	for _, r := range rows {
		if strings.HasPrefix(r.ID, "auto-turn-ended:") {
			result = append(result, r)
		}
	}
	return result
}
func (h *durableHarness) execSQL(statement string) {
	h.t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(h.dir, "ao.db"))
	if err != nil {
		h.t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec(statement); err != nil {
		h.t.Fatal(err)
	}
}

func TestPendingFinalSurvivesObserverRecreation(t *testing.T) {
	for _, mode := range []domain.SessionMode{domain.SessionModeChat, domain.SessionModeTUI} {
		t.Run(string(mode), func(t *testing.T) {
			h := newDurableHarness(t, mode)
			h.complete(strings.Repeat("界", domain.TurnFallbackExcerptCharacters+100))
			delay := DefaultIdleDelay
			if mode == domain.SessionModeChat {
				delay = domain.ChatTurnFallbackDelay()
			}
			due := h.now.Add(delay)
			h.now = h.now.Add(time.Second)
			h.restart()
			p := h.pending()
			if len(p) != 1 || !p[0].DueAt.Equal(due) || len([]rune(p[0].Excerpt)) != domain.TurnFallbackExcerptCharacters {
				t.Fatalf("pending=%+v", p)
			}
			h.o.deliverPending(context.Background())
			if len(h.autoReports()) != 0 {
				t.Fatal("delivered before original deadline")
			}
			h.now = due
			h.o.deliverPending(context.Background())
			h.restart()
			h.o.deliverPending(context.Background())
			if rows := h.autoReports(); len(rows) != 1 {
				t.Fatalf("reports=%d, want 1", len(rows))
			}
			if len(h.pending()) != 0 {
				t.Fatal("emitted completion still pending")
			}
		})
	}
}

func (h *durableHarness) exit() {
	h.t.Helper()
	rec, _, err := h.st.GetSession(context.Background(), h.rec.ID)
	if err != nil {
		h.t.Fatal(err)
	}
	signal := ports.ActivitySignal{Valid: true, State: domain.ActivityExited, Event: "session-end", Timestamp: h.now}
	if rec.Mode == domain.SessionModeChat {
		signal.ControllerGeneration = rec.Metadata.ControllerGeneration
	} else {
		signal.LaunchID, signal.AgentSessionID = rec.Metadata.RuntimeLaunchID, rec.Metadata.AgentSessionID
	}
	if err := h.o.ApplyActivitySignal(context.Background(), h.rec.ID, signal); err != nil {
		h.t.Fatal(err)
	}
}

func TestDurableCompletionAndExitReportOnce(t *testing.T) {
	for _, mode := range []domain.SessionMode{domain.SessionModeChat, domain.SessionModeTUI} {
		for _, order := range []string{"completion-first", "exit-first"} {
			for _, restart := range []bool{false, true} {
				name := string(mode) + "/" + order
				if restart {
					name += "/restart"
				}
				t.Run(name, func(t *testing.T) {
					h := newDurableHarness(t, mode)
					h.complete("the committed final result")
					intent := h.pending()[0]
					if order == "completion-first" {
						h.now = intent.DueAt
						h.o.deliverPending(context.Background())
						if restart {
							h.restart()
						}
						h.exit()
					} else {
						h.exit()
						if restart {
							h.restart()
						}
						h.now = intent.DueAt
						h.o.deliverPending(context.Background())
					}
					h.restart()
					h.exit() // a repeated end-of-stream after restart is also harmless
					h.o.deliverPending(context.Background())
					rows, err := h.st.ListReportsByProject(context.Background(), h.rec.ProjectID)
					if err != nil || len(rows) != 1 || rows[0].ID != intent.ID || !strings.Contains(rows[0].Message, "the committed final result") {
						t.Fatalf("completion/exit reports=%+v err=%v", rows, err)
					}
					if !rows[0].AvailableAt.After(rows[0].CreatedAt) {
						t.Fatalf("durable turn_ended is due at once (%v); it must wait the quiet window (B192)", rows[0].AvailableAt)
					}
				})
			}
		}
	}
}

func TestOldDurableCompletionDoesNotHideLaterExit(t *testing.T) {
	for _, mode := range []domain.SessionMode{domain.SessionModeChat, domain.SessionModeTUI} {
		for _, next := range []string{"turn", "generation", "pane-work"} {
			if mode == domain.SessionModeChat && next == "pane-work" {
				continue
			}
			t.Run(string(mode)+"/"+next, func(t *testing.T) {
				h := newDurableHarness(t, mode)
				h.complete("old final")
				h.now = h.now.Add(time.Minute)
				h.o.deliverPending(context.Background())
				h.now = h.now.Add(time.Second)
				ctx := context.Background()
				switch next {
				case "turn":
					h.start("new-turn")
				case "pane-work":
					rec, _, err := h.st.GetSession(ctx, h.rec.ID)
					if err != nil {
						t.Fatal(err)
					}
					if applied, err := h.st.RecordSessionLatestUserPrompt(ctx, h.rec.ID, "new work", rec.UpdatedAt.Add(time.Second)); err != nil || !applied {
						t.Fatalf("new pane work: applied=%v err=%v", applied, err)
					}
				case "generation":
					rec, _, err := h.st.GetSession(ctx, h.rec.ID)
					if err != nil {
						t.Fatal(err)
					}
					rec.Metadata.ControllerGeneration, rec.Metadata.RuntimeLaunchID = "new-controller", "new-launch"
					if err := h.st.UpdateSession(ctx, rec); err != nil {
						t.Fatal(err)
					}
				}
				h.restart()
				h.exit()
				rows, err := h.st.ListReportsByProject(ctx, h.rec.ProjectID)
				if err != nil || len(rows) != 2 {
					t.Fatalf("old completion hid later exit: reports=%+v err=%v", rows, err)
				}
			})
		}
	}
}

func TestDurableExitRetainsRetryableCompletion(t *testing.T) {
	for _, mode := range []domain.SessionMode{domain.SessionModeChat, domain.SessionModeTUI} {
		t.Run(string(mode), func(t *testing.T) {
			h := newDurableHarness(t, mode)
			h.complete("retry this final")
			intent := h.pending()[0]
			h.execSQL("CREATE TRIGGER reject_fallback BEFORE INSERT ON reports BEGIN SELECT RAISE(ABORT, 'injected report failure'); END")
			h.exit()
			if pending := h.pending(); len(pending) != 1 || !pending[0].DueAt.Equal(intent.DueAt) {
				t.Fatalf("exit changed pending deadline: %+v", pending)
			}
			h.now = intent.DueAt
			h.o.deliverPending(context.Background())
			if len(h.pending()) != 1 {
				t.Fatal("failed write consumed completion")
			}
			h.restart()
			h.execSQL("DROP TRIGGER reject_fallback")
			h.o.deliverPending(context.Background())
			h.restart()
			h.exit()
			rows, err := h.st.ListReportsByProject(context.Background(), h.rec.ProjectID)
			if err != nil || len(rows) != 1 || rows[0].ID != intent.ID {
				t.Fatalf("retry reports=%+v err=%v", rows, err)
			}
		})
	}
}

func TestDurableHandledCompletionSuppressesExitAfterReattachment(t *testing.T) {
	for _, mode := range []domain.SessionMode{domain.SessionModeChat, domain.SessionModeTUI} {
		for _, explicit := range []bool{false, true} {
			name := string(mode) + "/emitted"
			if explicit {
				name = string(mode) + "/explicit"
			}
			t.Run(name, func(t *testing.T) {
				h := newDurableHarness(t, mode)
				h.complete("final")
				if explicit {
					h.report(domain.ReportDone)
				} else {
					h.now = h.now.Add(time.Minute)
					h.o.deliverPending(context.Background())
				}
				h.restart()
				if mode == domain.SessionModeChat {
					if err := h.st.ClaimLiveChatControllerGeneration(context.Background(), h.rec.ID, "reattached", ""); err != nil {
						t.Fatal(err)
					}
				}
				h.exit()
				h.now = h.now.Add(time.Minute)
				h.o.deliverPending(context.Background())
				rows, err := h.st.ListReportsByProject(context.Background(), h.rec.ProjectID)
				if err != nil || len(rows) != 1 {
					t.Fatalf("handled result repeated after exit: %+v err=%v", rows, err)
				}
			})
		}
	}
}

func TestSuppressionWithoutExistingIntent(t *testing.T) {
	for _, mode := range []domain.SessionMode{domain.SessionModeChat, domain.SessionModeTUI} {
		for _, state := range []domain.ReportState{domain.ReportDone, domain.ReportNeedsInput, domain.ReportStuck, domain.ReportCheckpoint} {
			t.Run(string(mode)+"/"+string(state), func(t *testing.T) {
				h := newDurableHarness(t, mode)
				ctx := context.Background()
				h.restart()
				if mode == domain.SessionModeChat {
					// Simulate a pre-ledger turn; the exact live claim reconstructs it.
					h.execSQL("DELETE FROM turn_fallbacks")
					// Neither live attachment has completed this running turn yet.
					for _, generation := range []string{"reattach-1", "reattach-2"} {
						if err := h.st.ClaimLiveChatControllerGeneration(ctx, h.rec.ID, generation, h.turn); err != nil {
							t.Fatal(err)
						}
						h.restart()
					}
				} else {
					// An upgrade can retain accepted native checkpoint facts without a ledger.
					h.execSQL("DELETE FROM turn_fallbacks")
				}
				h.report(state)
				h.restart()
				h.complete("first final")
				h.restart()
				h.now = h.now.Add(time.Minute)
				h.o.deliverPending(ctx)
				want := 0
				if state == domain.ReportCheckpoint {
					want = 1
				}
				if rows := h.autoReports(); len(rows) != want {
					t.Fatalf("fallbacks=%+v want=%d", rows, want)
				}
				// The prior report may never suppress a genuinely later turn.
				h.start("turn-2")
				h.complete("later final")
				h.restart()
				h.now = h.now.Add(time.Minute)
				h.o.deliverPending(ctx)
				rows := h.autoReports()
				if len(rows) != want+1 {
					t.Fatalf("later fallbacks=%+v want=%d", rows, want+1)
				}
			})
		}
	}
}

func TestUncorrelatedTerminalReportDoesNotSuppressLaterIdentifiedFinal(t *testing.T) {
	h := newDurableHarness(t, domain.SessionModeTUI)
	// Neither a start ledger nor an accepted native checkpoint identifies the
	// work that produced this report. A later Stop cannot retroactively do so.
	h.execSQL("DELETE FROM turn_fallbacks")
	h.execSQL("UPDATE sessions SET conversation_checkpoint_state = 'legacy', conversation_checkpoint_turn_id = ''")
	h.report(domain.ReportDone)
	h.restart()
	h.turn = "unseen-later-turn"
	h.complete("later identified final")
	h.restart()
	h.now = h.now.Add(time.Minute)
	h.o.deliverPending(context.Background())
	h.restart()
	h.o.deliverPending(context.Background())
	if rows := h.autoReports(); len(rows) != 1 || !strings.Contains(rows[0].Message, "later identified final") {
		t.Fatalf("uncorrelated report hid/repeated a later final: %+v", rows)
	}
}

func TestLiveReclaimIntentAndGenerationCommitTogether(t *testing.T) {
	h := newDurableHarness(t, domain.SessionModeChat)
	// Simulate an accepted pre-ledger turn that reclaim must reconstruct.
	h.execSQL("DELETE FROM turn_fallbacks")
	h.execSQL("CREATE TRIGGER reject_reclaim BEFORE INSERT ON turn_fallbacks BEGIN SELECT RAISE(ABORT, 'injected reclaim failure'); END")
	if err := h.st.ClaimLiveChatControllerGeneration(context.Background(), h.rec.ID, "replacement", h.turn); err == nil {
		t.Fatal("claim ignored intent failure")
	}
	h.restart()
	rec, _, err := h.st.GetSession(context.Background(), h.rec.ID)
	if err != nil || rec.Metadata.ControllerGeneration != "g1" {
		t.Fatalf("partial generation claim: %+v %v", rec.Metadata, err)
	}
}

func TestUntrustedCheckpointCannotReconstructSuppression(t *testing.T) {
	for _, invalid := range []string{
		"conversation_checkpoint_generation = 'retired-launch'",
		"conversation_checkpoint_native_id = 'other-thread'",
		"conversation_checkpoint_unsettled = 1",
	} {
		t.Run(invalid, func(t *testing.T) {
			h := newDurableHarness(t, domain.SessionModeTUI)
			h.execSQL("DELETE FROM turn_fallbacks")
			h.execSQL("UPDATE sessions SET " + invalid)
			h.report(domain.ReportDone)
			h.restart()
			h.complete("unsuppressed final")
			h.restart()
			h.now = h.now.Add(time.Minute)
			h.o.deliverPending(context.Background())
			if rows := h.autoReports(); len(rows) != 1 {
				t.Fatalf("untrusted checkpoint suppressed final: %+v", rows)
			}
		})
	}
}

func TestUnidentifiedNewPromptRetiresPreviousResult(t *testing.T) {
	for _, disposition := range []string{"pending", "emitted", "suppressed"} {
		t.Run(disposition, func(t *testing.T) {
			h := newDurableHarness(t, domain.SessionModeTUI)
			h.complete("old final")
			if disposition == "emitted" {
				h.now = h.now.Add(time.Minute)
				h.o.deliverPending(context.Background())
			}
			if disposition == "suppressed" {
				h.report(domain.ReportDone)
			}
			h.now = h.now.Add(time.Second)
			h.turn = ""
			h.signal("user-prompt-submit", "new unidentified work")
			h.restart()
			h.now = h.now.Add(time.Minute)
			h.o.deliverPending(context.Background())
			wantOld := 0
			if disposition == "emitted" {
				wantOld = 1
			}
			if got := len(h.autoReports()); got != wantOld {
				t.Fatalf("stale fallback count=%d want=%d", got, wantOld)
			}
			if owns, err := h.st.HasCurrentCompletedTurnFallback(context.Background(), h.rec.ID); err != nil || owns {
				t.Fatalf("old result still owns notification=%v err=%v", owns, err)
			}
			h.exit()
			rows, err := h.st.ListReportsByProject(context.Background(), h.rec.ProjectID)
			if err != nil {
				t.Fatal(err)
			}
			exits := 0
			for _, row := range rows {
				if strings.HasPrefix(row.ID, "auto-exited:") {
					exits++
				}
			}
			if exits != 1 {
				t.Fatalf("new work exits=%d", exits)
			}
		})
	}
}

func TestNewPromptRetirementRollsBackWithActivity(t *testing.T) {
	h := newDurableHarness(t, domain.SessionModeTUI)
	h.complete("old final")
	h.execSQL("CREATE TRIGGER reject_retirement BEFORE UPDATE OF disposition ON turn_fallbacks WHEN NEW.disposition = 'superseded' BEGIN SELECT RAISE(ABORT, 'retirement failed'); END")
	h.now = h.now.Add(time.Second)
	signal := ports.ActivitySignal{Valid: true, State: domain.ActivityActive, Event: "user-prompt-submit", Timestamp: h.now, LaunchID: "launch", AgentSessionID: "native", LatestUserPrompt: "new work"}
	if err := h.o.ApplyActivitySignal(context.Background(), h.rec.ID, signal); err == nil {
		t.Fatal("retirement failure accepted prompt")
	}
	h.restart()
	rec, _, err := h.st.GetSession(context.Background(), h.rec.ID)
	if err != nil || rec.Activity.State != domain.ActivityIdle || rec.Metadata.LatestUserPrompt == "new work" || len(h.pending()) != 1 {
		t.Fatalf("partial retirement: %+v err=%v", rec, err)
	}
	h.execSQL("DROP TRIGGER reject_retirement")
	if err := h.o.ApplyActivitySignal(context.Background(), h.rec.ID, signal); err != nil {
		t.Fatal(err)
	}
	if len(h.pending()) != 0 {
		t.Fatal("retry failed to retire")
	}
}

func (h *durableHarness) handoff() string {
	h.t.Helper()
	ctx := context.Background()
	_, created, err := h.st.CreateSessionInterfaceTransition(ctx, domain.SessionInterfaceTransition{
		ID: "handoff", SessionID: h.rec.ID, SourceMode: domain.SessionModeTUI, TargetMode: domain.SessionModeChat,
		Policy: domain.SessionInterfaceTransitionDrain, HistoryPolicy: domain.SessionInterfaceTransitionHistoryStrict,
		Phase: domain.SessionInterfaceTransitionSourceStopped, NativeConversationID: "native", CreatedAt: h.now, UpdatedAt: h.now,
	})
	if err != nil || !created {
		h.t.Fatalf("create handoff: %v %v", created, err)
	}
	changed, err := h.st.CommitSessionControllerEpoch(ctx, h.rec.ID, domain.SessionModeTUI, domain.SessionModeChat, "native", h.now)
	if err != nil || !changed {
		h.t.Fatalf("commit epoch: %v %v", changed, err)
	}
	return h.handoffGeneration("handoff")
}
func (h *durableHarness) handoffGeneration(transition string) string {
	h.t.Helper()
	ctx := context.Background()
	rec, _, err := h.st.GetSession(ctx, h.rec.ID)
	if err != nil {
		h.t.Fatal(err)
	}
	generation, err := h.st.TurnFallbackHandoffGeneration(ctx, rec.ID, rec.ControllerOwner(), transition)
	if err != nil || generation == "" {
		h.t.Fatalf("handoff generation=%q err=%v", generation, err)
	}
	return generation
}
