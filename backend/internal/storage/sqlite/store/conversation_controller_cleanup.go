package store

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/storage/sqlite/gen"
)

// CleanupOwnedControllerWork settles work only when the closing controller still
// owns its session generation. Branch/interface handoffs start the replacement
// before closing the source, so an unconditional stream-end cleanup would
// otherwise fail the replacement's turns and requests. Project conversations can
// be rebound to another session before the old stream ends; request cleanup is
// therefore scoped through turns handled by this session, not current ownership
// of the conversation.
//
// Startup deliberately uses SettleOrphanedTurns and FailPending* directly: no
// controller owns the abandoned generation then, and that repair must remain
// unconditional.
//
// The queued messages it fails never reached the agent; they are returned so
// the caller can tell each sender (B867), and are labelled undelivered.
func (s *Store) CleanupOwnedControllerWork(
	ctx context.Context,
	session domain.SessionID,
	conversationID, generation string,
	now time.Time,
) (owned bool, undelivered []domain.UndeliveredMessage, err error) {
	if q, ok := ctx.Value(conversationProjectionTxKey{}).(*gen.Queries); ok && q != nil {
		return cleanupOwnedControllerWork(ctx, q, session, conversationID, generation, now)
	}

	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	err = s.inTx(ctx, "clean up owned Chat controller work", func(q *gen.Queries) error {
		var cleanupErr error
		owned, undelivered, cleanupErr = cleanupOwnedControllerWork(
			ctx, q, session, conversationID, generation, now)
		return cleanupErr
	})
	if err != nil {
		return false, nil, err
	}
	return owned, undelivered, nil
}

func cleanupOwnedControllerWork(
	ctx context.Context,
	q *gen.Queries,
	session domain.SessionID,
	conversationID, generation string,
	now time.Time,
) (bool, []domain.UndeliveredMessage, error) {
	owner, err := q.GetSession(ctx, session)
	if err != nil {
		return false, nil, fmt.Errorf("read controller generation for %s: %w", session, err)
	}
	if owner.ControllerGeneration != generation {
		return false, nil, nil
	}
	if err := q.FailOrphanedConversationActivities(ctx,
		gen.FailOrphanedConversationActivitiesParams{
			UpdatedAt: now, HandledBySessionID: session,
		}); err != nil {
		return false, nil, fmt.Errorf("settle orphaned activities for %s: %w", session, err)
	}
	undelivered, err := failOrphanedQueuedTurns(ctx, q, session, now)
	if err != nil {
		return false, nil, err
	}
	if err := q.SettleOrphanedConversationTurns(ctx,
		gen.SettleOrphanedConversationTurnsParams{
			CompletedAt:        sql.NullTime{Time: now, Valid: true},
			HandledBySessionID: session,
		}); err != nil {
		return false, nil, fmt.Errorf("settle orphaned turns for %s: %w", session, err)
	}
	if err := q.FailPendingConversationRequestsForSession(ctx,
		gen.FailPendingConversationRequestsForSessionParams{
			UpdatedAt:            now,
			TargetConversationID: conversationID,
			HandledBySessionID:   session,
		}); err != nil {
		return false, nil, fmt.Errorf("fail pending requests for %s on %s: %w", session, conversationID, err)
	}
	return true, undelivered, nil
}

// failOrphanedQueuedTurns reads, then fails as undelivered, the queued
// messages of a controller that ended. One row per turn: a turn's first user
// message is the one the sender wrote.
func failOrphanedQueuedTurns(
	ctx context.Context,
	q *gen.Queries,
	session domain.SessionID,
	now time.Time,
) ([]domain.UndeliveredMessage, error) {
	rows, err := q.ListOrphanedQueuedConversationTurns(ctx, session)
	if err != nil {
		return nil, fmt.Errorf("list undelivered queued turns for %s: %w", session, err)
	}
	var undelivered []domain.UndeliveredMessage
	seen := map[string]bool{}
	for _, row := range rows {
		if seen[row.ID] {
			continue
		}
		seen[row.ID] = true
		undelivered = append(undelivered, domain.UndeliveredMessage{
			TurnID: row.ID, Text: row.Text, RequestedAt: row.RequestedAt,
			SenderSessionID: domain.SessionID(row.SenderSessionID),
		})
	}
	if err := q.FailOrphanedQueuedConversationTurns(ctx, gen.FailOrphanedQueuedConversationTurnsParams{
		CompletedAt: sql.NullTime{Time: now, Valid: true}, HandledBySessionID: session,
	}); err != nil {
		return nil, fmt.Errorf("fail undelivered queued turns for %s: %w", session, err)
	}
	return undelivered, nil
}
