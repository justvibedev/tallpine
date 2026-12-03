package chat

import (
	"context"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
)

// ModelUsage returns the session's cumulative spend by model (see
// modelUsageTotals), with how full the context window is now on the row of the
// model the session runs, so a harness that reports credits and a context
// percentage but no tokens (Kiro) still shows where the session stands. When
// the agent's own record shows more credits than the stream delivered, that
// record is the answer (see transcriptUsage).
func (s *Service) ModelUsage(ctx context.Context, id domain.SessionID) ([]domain.ModelUsage, error) {
	rows, err := s.modelUsageTotals(ctx, id)
	if err != nil {
		return rows, err
	}
	rows = s.transcriptUsage(ctx, id, rows)
	if len(rows) == 0 {
		return rows, nil
	}
	for _, row := range rows {
		if row.ContextPercent != nil {
			return rows, nil // the agent's record already says how full it is
		}
	}
	conversation, err := s.store.ConversationForSession(ctx, id)
	if err != nil || conversation.Usage == nil {
		return rows, nil //nolint:nilerr // the totals stand without a context reading
	}
	fraction := conversation.Usage.ContextFraction()
	if fraction < 0 || conversation.Usage.ContextUsed == 0 {
		return rows, nil
	}
	target := 0
	if len(rows) > 1 {
		target = -1
		model := s.EffectiveModel(ctx, id)
		for i := range rows {
			if rows[i].Model == model {
				target = i
				break
			}
		}
		if target < 0 {
			return rows, nil
		}
	}
	percent := min(fraction*100, 100)
	rows[target].ContextPercent = &percent
	return rows, nil
}

// transcriptUsage replaces the stream-built ledger with the agent's own record
// (Kiro's messages.jsonl) when that record shows more credits: a stream that
// missed a turn's charge, or turns that ran before Tallpine read the charge
// from the stream. It replaces at read time and never adds, so a turn is never
// counted twice. Only drivers whose agent bills in credits read a record.
func (s *Service) transcriptUsage(ctx context.Context, id domain.SessionID, rows []domain.ModelUsage) []domain.ModelUsage {
	if s.drivers == nil {
		return rows
	}
	record, found, err := s.sessions.GetSession(ctx, id)
	if err != nil || !found || record.Metadata.ProviderConversationID == "" {
		return rows
	}
	driver, err := s.drivers.Driver(record.Harness)
	if err != nil {
		return rows
	}
	reader, ok := driver.(ports.ChatTranscriptUsageReader)
	if !ok {
		return rows
	}
	transcript, ok, err := reader.TranscriptModelUsage(ctx, record.Metadata.ProviderConversationID)
	if err != nil {
		s.log.Debug("read agent usage record", "session", id, "error", err)
		return rows
	}
	if !ok || creditTotal(transcript) <= creditTotal(rows) {
		return rows
	}
	return transcript
}

func creditTotal(rows []domain.ModelUsage) float64 {
	var total float64
	for _, row := range rows {
		total += row.Credits
	}
	return total
}
