package turnnotify

import (
	"context"
	"strings"
	"testing"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
)

func authCount(h *harness) (n int) {
	for _, r := range h.reports.got {
		if r.State == domain.ReportNeedsInput && strings.HasPrefix(r.Note, "[auto] auth_required") && r.Message == "" && r.Synthesized {
			n++
		}
	}
	return n
}

func TestWorkerAuthRequiredReportsNeedsInputOnce(t *testing.T) {
	h := chatHarness()
	h.chat("chat.turn.started", "g1", "", domain.ActivityActive)
	h.chat("chat.account.reauth", "g1", "", domain.ActivityWaitingInput)
	if got := authCount(h); got != 1 || len(h.reports.got) != 1 {
		t.Fatalf("auth reports = %d of %d, want exactly 1", got, len(h.reports.got))
	}
	if n := h.reports.got[0].Note; !strings.Contains(n, "needs login") || !strings.Contains(n, "resume-agent w1") {
		t.Fatalf("note = %q", n)
	}
}

func TestRepeatedAuthFailureInOneEpisodeDoesNotDuplicate(t *testing.T) {
	h := chatHarness()
	for i := 0; i < 3; i++ { // error event, account change and turn completion all signal reauth
		h.chat("chat.turn.started", "g1", "", domain.ActivityActive)
		h.chat("chat.account.reauth", "g1", "", domain.ActivityWaitingInput)
	}
	if got := authCount(h); got != 1 {
		t.Fatalf("auth reports = %d, want 1", got)
	}
}

func TestAuthRecoveryThenNewFailureReportsAgain(t *testing.T) {
	h := chatHarness()
	h.chat("chat.account.reauth", "g1", "", domain.ActivityWaitingInput)
	h.chat("chat.turn.started", "g1", "", domain.ActivityActive)
	h.chat("chat.turn.completed", "g1", "back", domain.ActivityIdle)
	h.chat("chat.account.reauth", "g1", "", domain.ActivityWaitingInput)
	if got := authCount(h); got != 2 {
		t.Fatalf("auth reports = %d, want 2", got)
	}
}

func TestOrchestratorAuthRequiredDoesNotReportToItself(t *testing.T) {
	h := chatHarness()
	r := h.sessions["w1"]
	r.Kind = domain.KindOrchestrator
	h.sessions["w1"] = r
	h.chat("chat.account.reauth", "g1", "", domain.ActivityWaitingInput)
	if len(h.reports.got) != 0 {
		t.Fatalf("reports = %d, want 0", len(h.reports.got))
	}
}

func inputCount(h *harness) (n int) {
	for _, r := range h.reports.got {
		if r.State == domain.ReportNeedsInput && strings.HasPrefix(r.Note, "[auto] input_required") && r.Synthesized {
			n++
		}
	}
	return n
}

func TestPendingApprovalReportsNeedsInputOnce(t *testing.T) {
	h := chatHarness()
	h.chat("chat.turn.started", "g1", "", domain.ActivityActive)
	h.wait("chat.approval.requested", "bash", "committing writes the git index")
	if got := inputCount(h); got != 1 || len(h.reports.got) != 1 {
		t.Fatalf("input reports = %d of %d, want 1", got, len(h.reports.got))
	}
	n := h.reports.got[0].Note
	for _, want := range []string{"approval for bash", "committing writes the git index", "session approve|deny <session>"} {
		if !strings.Contains(n, want) {
			t.Fatalf("note %q lacks %q", n, want)
		}
	}
}

// The orchestrator can decide from the report alone: exact command, request id.
func TestApprovalReportCarriesTheExactCommandAndRequestID(t *testing.T) {
	h := chatHarness()
	h.waitApproval("Run command", "compile in tmp", "go build -o /tmp/x ./cmd/x", "req-9")
	n := h.reports.got[0].Note
	for _, want := range []string{"Command: go build -o /tmp/x ./cmd/x", "Request id: req-9", "compile in tmp"} {
		if !strings.Contains(n, want) {
			t.Fatalf("note %q lacks %q", n, want)
		}
	}
}

func TestApprovalReportWithoutCommandSaysSoAndStaysBounded(t *testing.T) {
	h := chatHarness()
	h.waitApproval("Apply file changes", strings.Repeat("r", 3000), "", "req-1")
	n := h.reports.got[0].Note
	if !strings.Contains(n, "no command") || len([]rune(n)) > 1500 {
		t.Fatalf("note (%d runes) = %q", len([]rune(n)), n)
	}
}

// The worst case must arrive whole: a long reason, a 500-rune command, a long
// request id and a long branch still fit the report limit with the id and the
// command's last characters intact.
func TestApprovalReportKeepsRequestIDAndWholeCommandAtTheLimits(t *testing.T) {
	h := chatHarness()
	rec := h.sessions["w1"]
	rec.Metadata.Branch = "feature/" + strings.Repeat("b", 80)
	h.sessions["w1"] = rec
	command := strings.Repeat("c", 499) + "Z"
	h.waitApproval(strings.Repeat("T", 600), strings.Repeat("r", 3000), command, "req-"+strings.Repeat("9", 80))
	n := h.reports.got[0].Note
	if !strings.Contains(n, "Request id: req-") || !strings.HasSuffix(n, command+"\n<</worker n="+frameNonce(n)+">>") {
		t.Fatalf("note (%d runes) lost the id or cut the command: %q", len([]rune(n)), n)
	}
	if got := len([]rune(n)); got > domain.MaxReportTextCharacters {
		t.Fatalf("note is %d runes, over the report limit", got)
	}
}

// The persistent host's ACP ids look like acp-request:<64 hex>:<n>. A cut id
// matches nothing, so it must arrive whole while the 500-rune command also
// fits the report limit.
func TestApprovalReportKeepsARealShapedACPRequestIDWhole(t *testing.T) {
	h := chatHarness()
	id := "acp-request:" + strings.Repeat("a1b2c3d4", 8) + ":7"
	command := strings.Repeat("c", 499) + "Z"
	h.waitApproval(strings.Repeat("T", 600), strings.Repeat("r", 3000), command, id)
	n := h.reports.got[0].Note
	if !strings.Contains(n, "Request id: "+id+"\n") || !strings.HasSuffix(n, command+"\n<</worker n="+frameNonce(n)+">>") {
		t.Fatalf("id cut or command cut: %q", n)
	}
	if got := len([]rune(n)); got > domain.MaxReportTextCharacters {
		t.Fatalf("note is %d runes, over the report limit", got)
	}
}

// An id too long to keep whole is not printed cut; the report points at the
// listing command instead.
func TestApprovalReportOmitsAnAbsurdlyLongRequestID(t *testing.T) {
	h := chatHarness()
	id := "req-" + strings.Repeat("9", 200)
	h.waitApproval("Run command", "r", "go build", id)
	n := h.reports.got[0].Note
	if strings.Contains(n, "req-99") || !strings.Contains(n, "session approvals <session>") || !strings.HasSuffix(n, "Command: go build\n<</worker n="+frameNonce(n)+">>") {
		t.Fatalf("note = %q", n)
	}
}

func TestSecondPendingEventInSameEpisodeSendsNone(t *testing.T) {
	h := chatHarness()
	h.wait("chat.approval.requested", "bash", "a")
	h.wait("chat.approval.requested", "edit", "b")
	h.wait("chat.input.requested", "", "which one?")
	if got := inputCount(h); got != 1 {
		t.Fatalf("input reports = %d, want 1", got)
	}
}

func TestNewWaitAfterApprovalResolvedReportsAgain(t *testing.T) {
	h := chatHarness()
	h.wait("chat.approval.requested", "bash", "a")
	h.chat("chat.approval.resolved", "g1", "", domain.ActivityActive)
	h.wait("chat.approval.requested", "bash", "b")
	if got := inputCount(h); got != 2 {
		t.Fatalf("input reports = %d, want 2", got)
	}
}

func TestPendingAgentQuestionReports(t *testing.T) {
	h := chatHarness()
	h.wait("chat.input.requested", "", "Which database should I use?")
	if got := inputCount(h); got != 1 || !strings.Contains(h.reports.got[0].Note, "question: Which database should I use?") {
		t.Fatalf("reports = %#v", h.reports.got)
	}
}

func TestPendingApprovalSkipsSubagentAndOrchestrator(t *testing.T) {
	h := chatHarness()
	_ = h.o.ApplyActivitySignal(context.Background(), "w1", ports.ActivitySignal{
		Valid: true, State: domain.ActivityWaitingInput, Event: "chat.approval.requested",
		ControllerGeneration: "g1", SubagentID: "sub1",
	})
	r := h.sessions["w1"]
	r.Kind = domain.KindOrchestrator
	h.sessions["w1"] = r
	h.wait("chat.approval.requested", "bash", "a")
	if len(h.reports.got) != 0 {
		t.Fatalf("reports = %d, want 0", len(h.reports.got))
	}
}

// restartedHarness is a fresh observer (daemon restart) over the same store.
func restartedHarness(store *dedupReports) *harness {
	h := chatHarness()
	h.o.Reports = store
	return h
}

func TestApprovalNoticeSurvivesDaemonRestartForSamePendingRequest(t *testing.T) {
	store := &dedupReports{seen: map[string]bool{}}
	restartedHarness(store).waitApproval("bash", "w", "ls", "acp-request:abc:1")
	restartedHarness(store).waitApproval("bash", "w", "ls", "acp-request:abc:1")
	if n := len(store.got); n != 1 {
		t.Fatalf("notices = %d, want 1 after restart replay", n)
	}
}

func TestNewApprovalAfterDaemonRestartIsNotified(t *testing.T) {
	store := &dedupReports{seen: map[string]bool{}}
	restartedHarness(store).waitApproval("bash", "w", "ls", "acp-request:abc:1")
	restartedHarness(store).waitApproval("bash", "w", "ls", "acp-request:def:1")
	if n := len(store.got); n != 2 {
		t.Fatalf("notices = %d, want 2", n)
	}
}

func TestApprovalResolvedThenDifferentIDIsNotified(t *testing.T) {
	store := &dedupReports{seen: map[string]bool{}}
	h := restartedHarness(store)
	h.waitApproval("bash", "w", "ls", "acp-request:abc:1")
	h.chat("chat.approval.resolved", "g1", "", domain.ActivityActive)
	h.waitApproval("bash", "w", "ls", "acp-request:abc:2")
	if n := len(store.got); n != 2 {
		t.Fatalf("notices = %d, want 2", n)
	}
}

// frameNonce is the nonce of the note's frame, from its opening line.
func frameNonce(note string) string {
	i := strings.Index(note, " n=")
	if i < 0 || i+11 > len(note) {
		return ""
	}
	return note[i+3 : i+11]
}
