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

func TestChatTurnCompletedThenIdleNotifiesOnce(t *testing.T) {
	h := chatHarness()
	h.chat("chat.turn.started", "g1", "", domain.ActivityActive)
	h.chat("chat.turn.completed", "g1", "fixed the bug", domain.ActivityIdle)
	if len(h.reports.got) != 0 {
		t.Fatal("notified before idle delay")
	}
	h.fire()
	h.chat("chat.turn.completed", "g1", "again", domain.ActivityIdle) // same turn: deduped
	h.fire()
	if len(h.reports.got) != 1 {
		t.Fatalf("reports = %d, want 1", len(h.reports.got))
	}
	if msg := h.reports.got[0].Message; !strings.HasPrefix(msg, "[auto] turn_ended") || !strings.Contains(msg, "fixed the bug") {
		t.Fatalf("message = %q", msg)
	}
}

func TestChatTurnStartedCancelsPendingNotification(t *testing.T) {
	h := chatHarness()
	h.chat("chat.turn.completed", "g1", "", domain.ActivityIdle)
	h.chat("chat.turn.started", "g1", "", domain.ActivityActive)
	h.fire()
	if len(h.reports.got) != 0 {
		t.Fatalf("reports = %d, want 0", len(h.reports.got))
	}
}

func TestChatControllerStoppedNotifiesExited(t *testing.T) {
	h := chatHarness()
	h.chat("chat.turn.started", "g1", "", domain.ActivityActive)
	h.chat("chat.controller.stopped", "g1", "", domain.ActivityExited)
	if len(h.reports.got) != 1 || !strings.HasPrefix(h.reports.got[0].Message, "[auto] exited") {
		t.Fatalf("reports = %+v", h.reports.got)
	}
}

func TestChatFencedSignalsDoNotNotify(t *testing.T) {
	cases := map[string]func(h *harness){
		"stale generation": func(h *harness) {
			h.chat("chat.turn.completed", "old", "", domain.ActivityIdle)
			h.chat("chat.controller.stopped", "old", "", domain.ActivityExited)
		},
		"hook without generation": func(h *harness) {
			h.chat("stop", "", "", domain.ActivityIdle)
			h.chat("session-end", "", "", domain.ActivityExited)
		},
		"disconnected is not an exit": func(h *harness) {
			h.chat("chat.controller.disconnected", "g1", "", domain.ActivityExited)
		},
	}
	for name, run := range cases {
		h := chatHarness()
		run(h)
		h.fire()
		if len(h.reports.got) != 0 {
			t.Fatalf("%s: reports = %d, want 0", name, len(h.reports.got))
		}
	}
}

func chatTurnEndedHarness(f *scriptedFallbacks) *harness {
	h := &harness{reports: &fakeReports{}}
	h.sessions = fakeSessions{"w1": {ID: "w1", ProjectID: "p", Kind: domain.KindWorker, Mode: domain.SessionModeChat, Metadata: domain.SessionMetadata{ControllerGeneration: "g1"}}}
	h.o = New(Deps{Next: nopApplier{}, Sessions: h.sessions, Reports: h.reports, Fallbacks: f,
		AfterFunc: func(d time.Duration, fn func()) stopper {
			tm := &fakeTimer{}
			h.pending = append(h.pending, func() {
				if !tm.stopped {
					fn()
				}
			})
			return tm
		}})
	return h
}

// A failing durable check must prefer a possible duplicate over silence.
func TestChatDurableCheckErrorSendsLegacyNotice(t *testing.T) {
	errDB := errors.New("db busy")
	f := &scriptedFallbacks{results: []error{errDB, errDB}, covered: []bool{false, false}}
	h := chatTurnEndedHarness(f)
	h.chatSignal("chat.turn.started", "")
	h.chatSignal("chat.turn.completed", "result")
	if len(h.pending) != 1 {
		t.Fatalf("legacy timer not armed on error: %d", len(h.pending))
	}
	h.fire()
	if len(h.reports.got) != 1 {
		t.Fatalf("legacy notice reports=%d, want 1", len(h.reports.got))
	}
}

// A row committed after the timer was armed owns the notice.
func TestChatRowAppearingBeforeTimerSkipsLegacyNotice(t *testing.T) {
	f := &scriptedFallbacks{results: []error{errors.New("db busy"), nil}, covered: []bool{false, true}}
	h := chatTurnEndedHarness(f)
	h.chatSignal("chat.turn.started", "")
	h.chatSignal("chat.turn.completed", "result")
	if len(h.pending) != 1 {
		t.Fatalf("legacy timer not armed: %d", len(h.pending))
	}
	h.fire()
	if len(h.reports.got) != 0 {
		t.Fatalf("legacy notice duplicated a durable row: %+v", h.reports.got)
	}
}

// A DeepSeek Harness Chat worker reports turn_ended through the same Chat
// controller lifecycle events as claude-code and codex; nothing is gated on the
// harness.
func TestDeepSeekChatTurnCompletedNotifiesOnce(t *testing.T) {
	h := chatHarness()
	r := h.sessions["w1"]
	r.Harness = domain.HarnessDeepSeek
	h.sessions["w1"] = r
	h.chat("chat.turn.started", "g1", "", domain.ActivityActive)
	h.chat("chat.turn.completed", "g1", "dsh finished", domain.ActivityIdle)
	h.fire()
	if len(h.reports.got) != 1 {
		t.Fatalf("reports = %d, want 1", len(h.reports.got))
	}
	if msg := h.reports.got[0].Message; !strings.HasPrefix(msg, "[auto] turn_ended") || !strings.Contains(msg, "dsh finished") {
		t.Fatalf("message = %q", msg)
	}
}

// B317: the legacy idle-timer path also reports a limit stop as a pause.
func TestChatTurnStoppedByUsageLimitReportsPause(t *testing.T) {
	h := chatHarness()
	until := time.Date(2026, 11, 2, 1, 20, 0, 0, time.UTC)
	h.chat("chat.turn.started", "g1", "", domain.ActivityActive)
	_ = h.o.ApplyActivitySignal(context.Background(), "w1", ports.ActivitySignal{
		Valid: true, State: domain.ActivityIdle, Event: "chat.turn.completed", ControllerGeneration: "g1",
		FinalAssistantMessage: "Mapping the Codex TOML helpers... next", UsageLimitPausedUntil: until, UsageLimitAutoResume: true,
	})
	h.fire()
	if len(h.reports.got) != 1 {
		t.Fatalf("reports = %d, want 1", len(h.reports.got))
	}
	msg := h.reports.got[0].Message
	if !strings.HasPrefix(msg, "[auto] usage_limited") || !strings.Contains(msg, "paused until 2026-11-02T01:20:00Z") || strings.Contains(msg, "Mapping") {
		t.Fatalf("message = %q", msg)
	}
}

// An unarmed limit stop must not promise an automatic resume.
func TestChatUsageLimitStopWithoutAutoResumeSaysSo(t *testing.T) {
	h := chatHarness()
	h.chat("chat.turn.started", "g1", "", domain.ActivityActive)
	_ = h.o.ApplyActivitySignal(context.Background(), "w1", ports.ActivitySignal{
		Valid: true, State: domain.ActivityIdle, Event: "chat.turn.completed", ControllerGeneration: "g1",
		UsageLimitPausedUntil: time.Date(2026, 11, 2, 1, 20, 0, 0, time.UTC),
	})
	h.fire()
	if len(h.reports.got) != 1 || strings.Contains(h.reports.got[0].Message, "resumes automatically") ||
		!strings.Contains(h.reports.got[0].Message, "NOT resume by itself") {
		t.Fatalf("reports = %+v", h.reports.got)
	}
}
