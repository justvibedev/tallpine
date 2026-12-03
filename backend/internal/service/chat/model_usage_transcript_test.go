package chat_test

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
	chatsvc "tallpine.eu/tallpine/backend/internal/service/chat"
)

// transcriptDriver is a chat driver whose agent keeps its own spend record, as
// Kiro does in messages.jsonl.
type transcriptDriver struct {
	fakeDriver
	usage     []domain.ModelUsage
	requested *string
}

var _ ports.ChatTranscriptUsageReader = transcriptDriver{}

func (d transcriptDriver) TranscriptModelUsage(_ context.Context, id string) ([]domain.ModelUsage, bool, error) {
	*d.requested = id
	return d.usage, true, nil
}

func transcriptUsageService(t *testing.T, h *harness, record []domain.ModelUsage, requested *string) *chatsvc.Service {
	t.Helper()
	session, _, err := h.st.GetSession(context.Background(), testSession)
	if err != nil {
		t.Fatal(err)
	}
	session.Metadata.ProviderConversationID = "sess_4ff37ed1"
	if err := h.st.UpdateSession(context.Background(), session); err != nil {
		t.Fatal(err)
	}
	return chatsvc.New(chatsvc.Options{
		Store: h.st, Reader: fullSnapshotReader(h.st), PageReader: boundedSnapshotReader(h.st), Sessions: h.st,
		Drivers: fakeRegistry{driver: transcriptDriver{usage: record, requested: requested}},
		Log:     slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
}

// The stream missed a turn's charge (or the turns ran before Tallpine read
// credits from it): the agent's own record, with more credits, is the answer.
// It replaces the ledger rather than adding to it.
func TestModelUsagePrefersAgentRecordWithMoreCredits(t *testing.T) {
	h := newHarnessForHarness(t, domain.HarnessKiro)
	ctx := context.Background()
	conversation, err := h.st.ConversationForSession(ctx, testSession)
	if err != nil {
		t.Fatal(err)
	}
	if err := h.st.AddModelUsage(ctx, conversation.ID, []domain.ModelUsage{{Model: "claude-sonnet-5.5", Credits: 2.2, Turns: 1}}, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	pct := 12.02
	var requested string
	svc := transcriptUsageService(t, h, []domain.ModelUsage{{Model: "claude-sonnet-5.5", Credits: 23.17, ContextPercent: &pct, Turns: 2}}, &requested)
	rows, err := svc.ModelUsage(ctx, testSession)
	if err != nil || len(rows) != 1 {
		t.Fatalf("rows=%v err=%v", rows, err)
	}
	if requested != "sess_4ff37ed1" || rows[0].Credits != 23.17 || rows[0].Turns != 2 || rows[0].ContextPercent == nil || *rows[0].ContextPercent != pct {
		t.Fatalf("requested %q, rows %+v", requested, rows[0])
	}
}

// When the stream already recorded at least as much, the ledger stands.
func TestModelUsageKeepsLedgerWhenAgentRecordHasNoMoreCredits(t *testing.T) {
	h := newHarnessForHarness(t, domain.HarnessKiro)
	ctx := context.Background()
	conversation, err := h.st.ConversationForSession(ctx, testSession)
	if err != nil {
		t.Fatal(err)
	}
	if err := h.st.AddModelUsage(ctx, conversation.ID, []domain.ModelUsage{{Model: "claude-sonnet-5.5", Credits: 5, Turns: 1}}, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	var requested string
	svc := transcriptUsageService(t, h, []domain.ModelUsage{{Model: "claude-sonnet-5.5", Credits: 4, Turns: 2}}, &requested)
	rows, err := svc.ModelUsage(ctx, testSession)
	if err != nil || len(rows) != 1 || rows[0].Credits != 5 || rows[0].Turns != 1 {
		t.Fatalf("rows=%+v err=%v", rows, err)
	}
}
