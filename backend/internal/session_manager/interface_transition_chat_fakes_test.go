package sessionmanager

import (
	"context"
	"time"

	_ "modernc.org/sqlite"

	"tallpine.eu/tallpine/backend/internal/agentpolicy"
	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/lifecycle"
	"tallpine.eu/tallpine/backend/internal/ports"
	"tallpine.eu/tallpine/backend/internal/storage/sqlite"
)

type transitionChat struct {
	log              *[]string
	armed            chan domain.SessionInterfaceTransitionPolicy
	aborted          chan struct{}
	armErr           error
	preparedPolicy   domain.SessionInterfaceTransitionPolicy
	start            ChatStart
	preflightErr     error
	startErr         error
	preflightStarted chan struct{}
	preflightRelease chan struct{}
	relayMessages    []string
	relayIDs         []string
	supportsChat     bool
	switchMarks      []string // account moves that told the chat why its turn stopped
}

type historyPolicyTransitionChat struct {
	*transitionChat
	policies []domain.SessionInterfaceTransitionHistoryPolicy
}

// sqliteTransitionLifecycle keeps this restart regression at the public
// Manager/SQLite boundary without pulling Lifecycle Manager internals into the
// fixture. Every method delegates the durable writes production wiring owns.
type sqliteTransitionLifecycle struct {
	store *sqlite.Store
}

func (*sqliteTransitionLifecycle) PrepareLaunch(domain.SessionID, string) error { return nil }

func (*sqliteTransitionLifecycle) CancelLaunch(domain.SessionID, string) {}

func (*sqliteTransitionLifecycle) ReleaseLaunch(domain.SessionID, string) {}

func (l *sqliteTransitionLifecycle) MarkSpawned(
	ctx context.Context,
	id domain.SessionID,
	metadata domain.SessionMetadata,
) error {
	rec, ok, err := l.store.GetSession(ctx, id)
	if err != nil || !ok {
		if err != nil {
			return err
		}
		return ErrNotFound
	}
	rec.Metadata = preserveCheckpointOnFakeMarkSpawned(rec.Metadata, metadata)
	rec.Activity = domain.Activity{State: domain.ActivityIdle, LastActivityAt: time.Now()}
	rec.FirstSignalAt = time.Now()
	return l.store.UpdateSession(ctx, rec)
}

func (l *sqliteTransitionLifecycle) MarkChatSpawned(
	ctx context.Context,
	id domain.SessionID,
	metadata domain.SessionMetadata,
	boundary domain.ConversationBranch,
) error {
	rec, ok, err := l.store.GetSession(ctx, id)
	if err != nil || !ok {
		if err != nil {
			return err
		}
		return ErrNotFound
	}
	rec.Metadata = preserveCheckpointOnFakeMarkSpawned(rec.Metadata, metadata)
	rec.Activity = domain.Activity{State: domain.ActivityIdle, LastActivityAt: time.Now()}
	rec.FirstSignalAt = time.Now()
	return l.store.CommitChatSpawn(ctx, rec, boundary)
}

func (l *sqliteTransitionLifecycle) ApplyActivitySignal(
	ctx context.Context,
	id domain.SessionID,
	signal ports.ActivitySignal,
) error {
	return lifecycle.New(l.store, nil).ApplyActivitySignal(ctx, id, signal)
}

func (l *sqliteTransitionLifecycle) MarkChatReconnected(
	ctx context.Context,
	id domain.SessionID,
	metadata domain.SessionMetadata,
) error {
	return lifecycle.New(l.store, nil).MarkChatReconnected(ctx, id, metadata)
}

func (l *sqliteTransitionLifecycle) CommitControllerEpoch(
	ctx context.Context,
	id domain.SessionID,
	source, target domain.SessionMode,
	nativeConversationID string,
	_ bool,
) (bool, error) {
	return l.store.CommitSessionControllerEpoch(
		ctx, id, source, target, nativeConversationID, time.Now(),
	)
}

func (l *sqliteTransitionLifecycle) RestoreControllerEpoch(
	ctx context.Context,
	id domain.SessionID,
	source, target domain.SessionMode,
	nativeConversationID string,
	_ bool,
) (bool, error) {
	return l.store.RestoreSessionControllerEpoch(
		ctx, id, source, target, nativeConversationID, time.Now(),
	)
}

func (l *sqliteTransitionLifecycle) MarkTerminated(
	ctx context.Context,
	id domain.SessionID,
) error {
	rec, ok, err := l.store.GetSession(ctx, id)
	if err != nil || !ok {
		if err != nil {
			return err
		}
		return ErrNotFound
	}
	rec.IsTerminated = true
	return l.store.UpdateSession(ctx, rec)
}

func (c *historyPolicyTransitionChat) StartChat(ctx context.Context, cfg ChatStart) (ChatStarted, error) {
	c.policies = append(c.policies, cfg.HistoryPolicy)
	if cfg.HistoryPolicy != domain.SessionInterfaceTransitionHistoryProvider {
		c.start = cfg
		*c.log = append(*c.log, "start:chat")
		return ChatStarted{}, &ports.ChatHistoryUnsettledError{Dimensions: []ports.ChatHistoryMismatchDimension{
			ports.ChatHistoryMismatchUntrustedUserText,
			ports.ChatHistoryMismatchUntrustedAssistantText,
		}}
	}
	return c.transitionChat.StartChat(ctx, cfg)
}

// checkpointAwareHistoryTransitionChat models the public Chat replay seam: a
// strict launch fails only while the session still carries the poisoned legacy
// checkpoint. This prevents the transition test from manufacturing the same
// failure after rollback has accidentally erased the fact it was meant to
// recover from.
type checkpointAwareHistoryTransitionChat struct {
	*transitionChat
	store    *transitionStore
	policies []domain.SessionInterfaceTransitionHistoryPolicy
}

func (c *checkpointAwareHistoryTransitionChat) StartChat(
	ctx context.Context,
	cfg ChatStart,
) (ChatStarted, error) {
	c.policies = append(c.policies, cfg.HistoryPolicy)
	rec := c.store.sessions[cfg.SessionID]
	checkpoint := rec.Metadata
	if cfg.HistoryPolicy == domain.SessionInterfaceTransitionHistoryStrict &&
		checkpoint.ConversationCheckpointState == domain.ConversationCheckpointLegacy &&
		(checkpoint.LatestUserPrompt != "" || checkpoint.LatestAssistantUpdate != "") {
		c.start = cfg
		*c.log = append(*c.log, "start:chat")
		return ChatStarted{}, &ports.ChatHistoryUnsettledError{Dimensions: []ports.ChatHistoryMismatchDimension{
			ports.ChatHistoryMismatchUntrustedUserText,
			ports.ChatHistoryMismatchUntrustedAssistantText,
		}}
	}
	return c.transitionChat.StartChat(ctx, cfg)
}

func (c *transitionChat) SupportsChat(_ domain.AgentHarness) bool {
	return c.supportsChat
}

func (c *transitionChat) PreflightChat(
	ctx context.Context,
	_ domain.AgentHarness,
	_ ports.PermissionMode,
	_ agentpolicy.Decision,
) error {
	if c.preflightStarted != nil {
		select {
		case c.preflightStarted <- struct{}{}:
		default:
		}
	}
	if c.preflightRelease != nil {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-c.preflightRelease:
		}
	}
	return c.preflightErr
}

func (c *transitionChat) StartChat(ctx context.Context, cfg ChatStart) (ChatStarted, error) {
	var err error
	cfg, err = prepareTestChatStart(ctx, cfg)
	if err != nil {
		return ChatStarted{}, err
	}
	c.start = cfg
	*c.log = append(*c.log, "start:chat")
	if c.startErr != nil {
		return ChatStarted{}, c.startErr
	}
	started := ChatStarted{ProviderConversationID: cfg.ProviderConversationID, ControllerGeneration: "chat-generation"}
	if cfg.ControllerGeneration != "" {
		started.ControllerGeneration = cfg.ControllerGeneration
	}
	if cfg.ControllerReady != nil {
		if _, err := cfg.ControllerReady(started); err != nil {
			return ChatStarted{}, err
		}
	}
	return started, nil
}

func (*transitionChat) StartChatTurn(context.Context, domain.SessionID, string) (string, error) {
	return "", nil
}

func (c *transitionChat) RelaySessionChatTurn(_ context.Context, _ domain.SessionID, text, clientMessageID string, _ ports.MessageDeliveryOptions) (string, error) {
	c.relayMessages = append(c.relayMessages, text)
	c.relayIDs = append(c.relayIDs, clientMessageID)
	return "", nil
}

func (*transitionChat) HasLiveChatController(domain.SessionID) bool { return false }

func (c *transitionChat) StopChat(_ context.Context, _ domain.SessionID) error {
	*c.log = append(*c.log, "stop:chat")
	return nil
}

func (c *transitionChat) ArmChatHandoff(_ context.Context, _ domain.SessionID, policy domain.SessionInterfaceTransitionPolicy) error {
	select {
	case c.armed <- policy:
	default:
	}
	return c.armErr
}

func (c *transitionChat) MarkAccountSwitch(_ context.Context, _ domain.SessionID, accountID string) error {
	c.switchMarks = append(c.switchMarks, accountID)
	return nil
}

func (c *transitionChat) PrepareChatHandoff(_ context.Context, _ domain.SessionID, policy domain.SessionInterfaceTransitionPolicy) error {
	c.preparedPolicy = policy
	*c.log = append(*c.log, "prepare:chat:"+string(policy))
	return nil
}

func (c *transitionChat) AbortChatHandoff(domain.SessionID) {
	select {
	case c.aborted <- struct{}{}:
	default:
	}
}

func (c *transitionChat) QueueChatPrompt(_ context.Context, _ domain.SessionID, _ string) (string, error) {
	return "", nil
}

func (c *transitionChat) DrainChatQueue(_ context.Context, _ domain.SessionID) error {
	return nil
}
