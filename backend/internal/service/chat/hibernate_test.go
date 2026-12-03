package chat_test

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync/atomic"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
	chatsvc "tallpine.eu/tallpine/backend/internal/service/chat"
	"tallpine.eu/tallpine/backend/internal/storage/sqlite/store"
)

type hibernationConversation struct {
	*fakeConversation
	calls             atomic.Int32
	hostStops         atomic.Int32
	sessionReads      atomic.Int32
	started           chan struct{}
	release           <-chan struct{}
	onEligibilityRead func()
	keepOpen          bool
	markerErr         error
	rejectMarker      bool
	shutdownErr       error
	hostShutdownErr   error
	backgroundRunning bool
	backgroundErr     error
	backgroundChecks  atomic.Int32
	onBackgroundCheck func(context.Context)
}

type hibernationSessionStore struct {
	*store.Store
	conversation *hibernationConversation
}

func (s *hibernationSessionStore) GetSession(ctx context.Context, id domain.SessionID) (domain.SessionRecord, bool, error) {
	s.conversation.sessionReads.Add(1)
	return s.Store.GetSession(ctx, id)
}

func (s *hibernationSessionStore) SetSessionHibernated(ctx context.Context, id domain.SessionID, revision int64, at *time.Time) (bool, error) {
	if at != nil && (s.conversation.markerErr != nil || s.conversation.rejectMarker) {
		return false, s.conversation.markerErr
	}
	return s.Store.SetSessionHibernated(ctx, id, revision, at)
}

func (s *hibernationSessionStore) LatestVisibleUserTurnSettled(ctx context.Context, conversationID string, sessionID domain.SessionID) (bool, error) {
	settled, err := s.Store.LatestVisibleUserTurnSettled(ctx, conversationID, sessionID)
	if err == nil && s.conversation.onEligibilityRead != nil {
		s.conversation.onEligibilityRead()
	}
	return settled, err
}

func (c *hibernationConversation) CanHibernate(ctx context.Context) (bool, error) {
	c.backgroundChecks.Add(1)
	if c.onBackgroundCheck != nil {
		c.onBackgroundCheck(ctx)
	}
	return !c.backgroundRunning, c.backgroundErr
}

func (c *hibernationConversation) Hibernate() error {
	c.calls.Add(1)
	if c.shutdownErr != nil {
		return c.shutdownErr
	}
	if c.started != nil {
		close(c.started)
	}
	if c.release != nil {
		<-c.release
	}
	if c.keepOpen {
		return nil
	}
	return c.Close()
}

func (c *hibernationConversation) SetTitle(context.Context, string) error { return nil }

func (c *hibernationConversation) Compact(context.Context) (ports.ChatCompactionResult, error) {
	return ports.ChatCompactionResult{}, nil
}

func settledHibernationHarness(t *testing.T, state domain.TurnState, gate ...func() bool) (*harness, *hibernationConversation) {
	t.Helper()
	enabled := func() bool { return true }
	if len(gate) != 0 {
		enabled = gate[0]
	}
	return hibernationHarnessWith(t, state, func(opts *chatsvc.Options) { opts.HibernationEnabled = enabled })
}

func hibernationHarnessWith(t *testing.T, state domain.TurnState, configure func(*chatsvc.Options)) (*harness, *hibernationConversation) {
	t.Helper()
	conv := &hibernationConversation{fakeConversation: newFakeConversation()}
	st := openStore(t)
	h := &harness{st: st, conv: conv.fakeConversation, activity: &recordingActivity{}, clock: time.Date(2026, 8, 2, 10, 0, 0, 0, time.UTC)}
	var nextID atomic.Int32
	opts := chatsvc.Options{
		Store: st, Reader: fullSnapshotReader(st), Sessions: &hibernationSessionStore{Store: st, conversation: conv},
		Drivers:  fakeRegistry{driver: fakeDriver{conv: conv}},
		Activity: h.activity, Log: slog.New(slog.DiscardHandler), Now: h.now,
		NewID: func() string { return fmt.Sprintf("hibernate-%d", nextID.Add(1)) },
		StopProviderHost: func(context.Context, domain.SessionID) error {
			conv.hostStops.Add(1)
			if conv.hostShutdownErr != nil {
				return conv.hostShutdownErr
			}
			return conv.Close()
		},
	}
	configure(&opts)
	h.svc = chatsvc.New(opts)
	ctx := context.Background()
	ctrl, err := h.svc.Start(ctx, chatsvc.StartConfig{SessionID: testSession, ProjectID: testProject, Harness: domain.HarnessCodex, WorkspacePath: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	h.ctrl = ctrl
	t.Cleanup(func() { _ = h.svc.Stop(context.Background(), testSession) })
	if state != "" {
		if _, err := h.svc.Send(ctx, testSession, ports.ChatUserMessage{Text: "do work", ClientMessageID: "hibernate-1"}); err != nil {
			t.Fatal(err)
		}
		conv.emit(
			ports.ChatEvent{Kind: ports.ChatEventTurnStarted, ProviderTurnID: "provider-turn-1"},
			ports.ChatEvent{Kind: ports.ChatEventTurnCompleted, ProviderTurnID: "provider-turn-1", TurnState: state},
		)
		h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool {
			return len(s.Turns) == 1 && s.Turns[0].State == state
		})
		// The durable receipt precedes the projector releasing its dispatch lock.
		if err := h.svc.DrainQueued(ctx, testSession); err != nil {
			t.Fatal(err)
		}
	}
	rec, found, err := h.st.GetSession(ctx, testSession)
	if err != nil || !found {
		t.Fatalf("get session = %v, %v", found, err)
	}
	rec.Kind = domain.KindWorker
	rec.Activity = domain.Activity{State: domain.ActivityIdle, LastActivityAt: h.now()}
	rec.Metadata.ProviderConversationID = conv.ProviderConversationID()
	if err := h.st.UpdateSession(ctx, rec); err != nil {
		t.Fatal(err)
	}
	h.advance(30 * time.Second)
	return h, conv
}

func TestHibernationGateKeepsCompletedIdleProviderWarmUntilEnabled(t *testing.T) {
	t.Parallel()

	var enabled atomic.Bool
	h, conv := settledHibernationHarness(t, domain.TurnStateCompleted, enabled.Load)
	var eligibilityReads atomic.Int32
	conv.onEligibilityRead = func() { eligibilityReads.Add(1) }
	ctx := context.Background()
	if stopped, err := h.svc.HibernateChat(ctx, testSession); err != nil || stopped || conv.calls.Load() != 0 || !h.svc.HasLiveChatController(testSession) {
		t.Fatalf("disabled hibernation: stopped=%v err=%v calls=%d live=%v", stopped, err, conv.calls.Load(), h.svc.HasLiveChatController(testSession))
	}
	if got := eligibilityReads.Load(); got != 0 {
		t.Fatalf("disabled hibernation read %d turn outcomes, want 0", got)
	}
	if got := conv.backgroundChecks.Load(); got != 0 {
		t.Fatalf("disabled hibernation checked provider background work %d times", got)
	}
	enabled.Store(true)
	if stopped, err := h.svc.HibernateChat(ctx, testSession); err != nil || !stopped || conv.calls.Load() != 1 {
		t.Fatalf("enabled hibernation: stopped=%v err=%v calls=%d", stopped, err, conv.calls.Load())
	}
	if got := eligibilityReads.Load(); got != 1 {
		t.Fatalf("enabled hibernation read %d turn outcomes, want 1", got)
	}
}

func TestHibernateChatKeepsBackgroundWorkAlive(t *testing.T) {
	t.Parallel()

	for _, fail := range []bool{false, true} {
		t.Run(fmt.Sprintf("inventory_error=%v", fail), func(t *testing.T) {
			h, conv := settledHibernationHarness(t, domain.TurnStateCompleted)
			conv.backgroundRunning = !fail
			if fail {
				conv.backgroundErr = errors.New("background inventory unavailable")
			}
			ctx := context.Background()
			stopped, err := h.svc.HibernateChat(ctx, testSession)
			if stopped || !errors.Is(err, conv.backgroundErr) || conv.calls.Load() != 0 || !h.svc.HasLiveChatController(testSession) {
				t.Fatalf("background work: stopped=%v err=%v calls=%d live=%v", stopped, err, conv.calls.Load(), h.svc.HasLiveChatController(testSession))
			}
			rec, _, err := h.st.GetSession(ctx, testSession)
			if err != nil || rec.HibernatedAt != nil {
				t.Fatalf("background work recorded shutdown intent: at=%v err=%v", rec.HibernatedAt, err)
			}
			conv.backgroundRunning, conv.backgroundErr = false, nil
			if stopped, err := h.svc.HibernateChat(ctx, testSession); err != nil || !stopped || conv.calls.Load() != 1 {
				t.Fatalf("background work ended: stopped=%v err=%v calls=%d", stopped, err, conv.calls.Load())
			}
		})
	}
}

func TestKillDoesNotWaitForProviderSend(t *testing.T) {
	h, conv := settledHibernationHarness(t, domain.TurnStateCompleted)
	started, release := make(chan struct{}), make(chan struct{})
	conv.onSend = func(string) { close(started); <-release }
	sent := make(chan error, 1)
	go func() {
		_, err := h.svc.Send(context.Background(), testSession, ports.ChatUserMessage{Text: "stuck", ClientMessageID: "stuck-send"})
		sent <- err
	}()
	<-started
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	err := h.svc.Stop(ctx, testSession)
	close(release)
	<-sent
	if err != nil {
		t.Fatalf("Kill waited for the provider call: %v", err)
	}
}

func TestHibernateMarkerFailureKeepsProviderAlive(t *testing.T) {
	t.Parallel()

	for _, conflict := range []bool{false, true} {
		t.Run(fmt.Sprint(conflict), func(t *testing.T) {
			h, conv := settledHibernationHarness(t, domain.TurnStateCompleted)
			conv.rejectMarker = conflict
			if !conflict {
				conv.markerErr = errors.New("database write failed")
			}
			_, _ = h.svc.HibernateChat(context.Background(), testSession)
			if conv.calls.Load() != 0 || !h.svc.HasLiveChatController(testSession) {
				t.Fatalf("provider stopped without a durable sleep marker: stops=%d live=%v", conv.calls.Load(), h.svc.HasLiveChatController(testSession))
			}
		})
	}
}

func TestHibernationGateRechecksAfterEligibilityRead(t *testing.T) {
	t.Parallel()

	var enabled atomic.Bool
	enabled.Store(true)
	h, conv := settledHibernationHarness(t, domain.TurnStateCompleted, enabled.Load)
	conv.onEligibilityRead = func() { enabled.Store(false) }
	stopped, err := h.svc.HibernateChat(context.Background(), testSession)
	if err != nil || stopped || conv.calls.Load() != 0 || !h.svc.HasLiveChatController(testSession) {
		t.Fatalf("hibernation disabled during eligibility read: stopped=%v err=%v calls=%d live=%v", stopped, err, conv.calls.Load(), h.svc.HasLiveChatController(testSession))
	}
}

func TestHibernateChatKeepsCompletedIdleSessionResumable(t *testing.T) {
	t.Parallel()

	h, conv := settledHibernationHarness(t, domain.TurnStateCompleted)
	ctx := context.Background()
	hibernated, err := h.svc.HibernateChat(ctx, testSession)
	if err != nil || !hibernated {
		rec, _, _ := h.st.GetSession(ctx, testSession)
		t.Fatalf("HibernateChat = %v, %v; controller=%q activity=%q nativeID=%q", hibernated, err,
			h.ctrl.State(), rec.Activity.State, rec.Metadata.ProviderConversationID)
	}
	rec, found, err := h.st.GetSession(ctx, testSession)
	if err != nil || !found || rec.HibernatedAt == nil || rec.Activity.State != domain.ActivityIdle || rec.IsTerminated {
		t.Fatalf("hibernated record = %+v, %v, %v", rec, found, err)
	}
	if conv.calls.Load() != 1 {
		t.Fatalf("provider hibernations = %d, want 1", conv.calls.Load())
	}
	snapshot, err := h.svc.Snapshot(ctx, testSession)
	if err != nil || snapshot.Controller != ports.ChatControllerHibernated {
		t.Fatalf("cold snapshot controller = %q, %v", snapshot.Controller, err)
	}
}

func TestStopClearsHibernationEvenWhenHostStopFails(t *testing.T) {
	t.Parallel()

	h, _ := settledHibernationHarness(t, domain.TurnStateCompleted)
	ctx := context.Background()
	if slept, err := h.svc.HibernateChat(ctx, testSession); err != nil || !slept {
		t.Fatalf("HibernateChat = %v, %v", slept, err)
	}
	hostErr := errors.New("host stop failed")
	svc := chatsvc.New(chatsvc.Options{
		Sessions:         h.st,
		StopProviderHost: func(context.Context, domain.SessionID) error { return hostErr },
	})
	if err := svc.Stop(ctx, testSession); !errors.Is(err, hostErr) {
		t.Fatalf("Stop = %v, want host error", err)
	}
	rec, _, err := h.st.GetSession(ctx, testSession)
	if err != nil || rec.HibernatedAt != nil {
		t.Fatalf("marker after failed stop = %v, err=%v", rec.HibernatedAt, err)
	}
}

func TestFailedHibernateCanBeKilledThroughHostShutdown(t *testing.T) {
	t.Parallel()

	h, conv := settledHibernationHarness(t, domain.TurnStateCompleted)
	conv.shutdownErr = errors.New("shutdown acknowledgement lost")
	conv.hostShutdownErr = errors.New("host still unreachable")
	ctx := context.Background()
	if slept, err := h.svc.HibernateChat(ctx, testSession); slept || !errors.Is(err, conv.shutdownErr) {
		t.Fatalf("hibernate = %v, %v", slept, err)
	}
	rec, _, err := h.st.GetSession(ctx, testSession)
	if err != nil || rec.HibernatedAt == nil {
		t.Fatalf("shutdown intent lost = %+v, %v", rec.HibernatedAt, err)
	}
	if turn, err := h.svc.QueueUserMessage(ctx, testSession, ports.ChatUserMessage{Text: "pending during shutdown"}); err != nil || turn.State != domain.TurnStateQueued {
		t.Fatalf("queue during failed shutdown = %+v, %v", turn, err)
	}
	conv.hostShutdownErr = nil
	if err := h.svc.Stop(ctx, testSession); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.NextQueuedTurn(ctx, h.ctrl.ConversationID()); !errors.Is(err, domain.ErrNoQueuedTurn) {
		t.Fatalf("explicit Kill left a queued message: %v", err)
	}
	rec, _, err = h.st.GetSession(ctx, testSession)
	if err != nil || rec.HibernatedAt != nil || h.svc.HasLiveChatController(testSession) || conv.hostStops.Load() != 2 {
		t.Fatalf("explicit Kill did not retire failed hibernation: %+v, %v", rec.HibernatedAt, err)
	}
}

func TestFailedHibernateConfirmsHostShutdownBeforeReturning(t *testing.T) {
	t.Parallel()

	for _, timeout := range []bool{false, true} {
		t.Run(fmt.Sprintf("timeout=%v", timeout), func(t *testing.T) {
			h, conv := settledHibernationHarness(t, domain.TurnStateCompleted)
			if timeout {
				conv.keepOpen = true
			} else {
				conv.shutdownErr = errors.New("shutdown acknowledgement lost")
			}
			slept, err := h.svc.HibernateChat(context.Background(), testSession)
			if err != nil || !slept || conv.hostStops.Load() != 1 || h.svc.HasLiveChatController(testSession) {
				t.Fatalf("failed shutdown did not recover: slept=%v err=%v hostStops=%d live=%v", slept, err, conv.hostStops.Load(), h.svc.HasLiveChatController(testSession))
			}
			rec, _, err := h.st.GetSession(context.Background(), testSession)
			if err != nil || rec.HibernatedAt == nil {
				t.Fatalf("confirmed shutdown lost native resume intent: %+v, %v", rec.HibernatedAt, err)
			}
		})
	}
}

func TestBackgroundInventoryDoesNotBlockChatOperations(t *testing.T) {
	t.Parallel()

	for _, operation := range []string{"open", "send", "kill"} {
		t.Run(operation, func(t *testing.T) {
			h, conv := settledHibernationHarness(t, domain.TurnStateCompleted)
			started := make(chan struct{})
			release := make(chan struct{})
			conv.onBackgroundCheck = func(context.Context) {
				close(started)
				<-release
			}
			done := make(chan error, 1)
			go func() {
				_, err := h.svc.HibernateChat(context.Background(), testSession)
				done <- err
			}()
			<-started
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			var err error
			switch operation {
			case "open":
				err = h.svc.SetChatView(ctx, testSession, "opened-during-inventory", true)
			case "send":
				_, err = h.svc.Send(ctx, testSession, ports.ChatUserMessage{Text: "new work", ClientMessageID: "during-inventory"})
			case "kill":
				err = h.svc.Stop(ctx, testSession)
			}
			close(release)
			if shutdownErr := <-done; shutdownErr != nil {
				t.Fatal(shutdownErr)
			}
			if err != nil || conv.calls.Load() != 0 {
				t.Fatalf("operation blocked or invalidated check slept: operation=%s error=%v shutdowns=%d", operation, err, conv.calls.Load())
			}
		})
	}
}

func TestAcceptedRenameDoesNotRequireProviderNotification(t *testing.T) {
	t.Parallel()

	h, conv := settledHibernationHarness(t, domain.TurnStateCompleted)
	ctx := context.Background()
	const title = "Renamed session"
	if _, err := h.svc.SetTitle(ctx, testSession, title); err != nil {
		t.Fatal(err)
	}
	snapshot, err := h.svc.Snapshot(ctx, testSession)
	if err != nil || snapshot.Conversation.ProviderTitle != title {
		t.Fatalf("accepted title not persisted: %+v err=%v", snapshot.Conversation, err)
	}
	if hibernated, err := h.svc.HibernateChat(ctx, testSession); err != nil || !hibernated || conv.calls.Load() != 1 {
		t.Fatalf("hibernate after accepted rename = %v, %v; stops=%d", hibernated, err, conv.calls.Load())
	}
}

func TestHibernateChatRechecksActivityBeforeStoppingProvider(t *testing.T) {
	t.Parallel()

	h, conv := settledHibernationHarness(t, domain.TurnStateCompleted)
	conv.onEligibilityRead = func() {
		rec, found, err := h.st.GetSession(context.Background(), testSession)
		if err != nil || !found {
			t.Fatalf("get concurrent activity = %v, %v", found, err)
		}
		rec.Activity.State = domain.ActivityBlocked
		if err := h.st.UpdateSession(context.Background(), rec); err != nil {
			t.Fatal(err)
		}
	}
	hibernated, err := h.svc.HibernateChat(context.Background(), testSession)
	if err != nil || hibernated || conv.calls.Load() != 0 {
		t.Fatalf("HibernateChat after activity change = %v, %v; provider calls = %d", hibernated, err, conv.calls.Load())
	}
}

func TestHibernateChatWaitsForAcceptedCompaction(t *testing.T) {
	t.Parallel()

	h, conv := settledHibernationHarness(t, domain.TurnStateCompleted)
	caps := conv.Capabilities()
	caps[ports.ChatCapabilityCompaction] = true
	conv.setCapabilities(caps)
	ctx := context.Background()
	if _, err := h.svc.Compact(ctx, testSession); err != nil {
		t.Fatal(err)
	}
	if hibernated, err := h.svc.HibernateChat(ctx, testSession); err != nil || hibernated || conv.calls.Load() != 0 {
		t.Fatalf("hibernate during accepted compaction = %v, %v; provider stops = %d", hibernated, err, conv.calls.Load())
	}
	turn, err := h.svc.Send(ctx, testSession, ports.ChatUserMessage{Text: "after compaction", ClientMessageID: "after-compaction"})
	if err != nil || turn.State != domain.TurnStateQueued {
		t.Fatalf("send during accepted compaction = %+v, %v, want queued", turn, err)
	}
	if got := conv.sentTexts(); len(got) != 1 {
		t.Fatalf("provider sends during accepted compaction = %v", got)
	}
	conv.emit(
		ports.ChatEvent{Kind: ports.ChatEventTurnStarted, ProviderTurnID: "compact-turn"},
		ports.ChatEvent{Kind: ports.ChatEventTurnCompleted, ProviderTurnID: "compact-turn", TurnState: domain.TurnStateCompleted},
	)
	h.awaitSnapshot(t, func(store.ConversationSnapshot) bool { return len(conv.sentTexts()) == 2 })
	if got := conv.sentTexts(); got[1] != "after compaction" {
		t.Fatalf("queued message after compaction = %v", got)
	}
}

func TestHibernateChatFinalGateRejectsUnfinishedWork(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name  string
		state domain.TurnState
		add   func(*testing.T, *harness, *hibernationConversation)
	}{
		{name: "no turn"},
		{name: "queued", state: domain.TurnStateCompleted, add: func(t *testing.T, h *harness, _ *hibernationConversation) {
			t.Helper()
			created, err := h.st.AppendUserMessage(context.Background(), h.ctrl.ConversationID(), testSession, h.ctrl.Generation(),
				domain.ConversationMessage{ID: "queued-message", Text: "more work", Origin: domain.MessageOriginDaemon}, "queued-turn", h.now())
			if err != nil || !created {
				t.Fatalf("append queued turn = %v, %v", created, err)
			}
		}},
		{name: "running", state: domain.TurnStateCompleted, add: func(t *testing.T, h *harness, _ *hibernationConversation) {
			t.Helper()
			if err := h.st.AdoptProviderTurn(context.Background(), h.ctrl.ConversationID(), testSession, h.ctrl.Generation(),
				"running-turn", "provider-running", h.now()); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "pending approval", state: domain.TurnStateCompleted, add: func(t *testing.T, h *harness, c *hibernationConversation) {
			t.Helper()
			c.emit(ports.ChatEvent{Kind: ports.ChatEventApprovalRequested, ProviderTurnID: "provider-turn-1",
				ProviderItemID: "approval", RequestID: "approval", Summary: "Approve command",
				Decisions: []ports.ChatDecisionOption{{ID: "allow", Label: "Allow", Kind: ports.ChatDecisionAllowOnce}}})
			h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool {
				return len(s.Activities) != 0 && s.Activities[len(s.Activities)-1].Status == domain.ActivityStatusPending
			})
		}},
		{name: "pending input", state: domain.TurnStateCompleted, add: func(t *testing.T, h *harness, c *hibernationConversation) {
			t.Helper()
			c.emit(ports.ChatEvent{Kind: ports.ChatEventInputRequested, ProviderTurnID: "provider-turn-1",
				ProviderItemID: "input", RequestID: "input", Input: &ports.ChatInputRequest{Message: "Choose a value"}})
			h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool {
				return len(s.Activities) != 0 && s.Activities[len(s.Activities)-1].Status == domain.ActivityStatusPending
			})
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, conv := settledHibernationHarness(t, tc.state)
			if tc.add != nil {
				tc.add(t, h, conv)
			}
			hibernated, err := h.svc.HibernateChat(context.Background(), testSession)
			if err != nil || hibernated || conv.calls.Load() != 0 {
				t.Fatalf("HibernateChat = %v, %v; provider calls = %d", hibernated, err, conv.calls.Load())
			}
			rec, found, err := h.st.GetSession(context.Background(), testSession)
			if err != nil || !found || rec.HibernatedAt != nil {
				t.Fatalf("session marker after rejected hibernation = %+v, %v, %v", rec.HibernatedAt, found, err)
			}
		})
	}
}

func TestHibernateChatSettledTurn(t *testing.T) {
	t.Parallel()

	for _, state := range []domain.TurnState{
		domain.TurnStateFailed,
		domain.TurnStateInterrupted,
		domain.TurnStateRecovered,
	} {
		t.Run(string(state), func(t *testing.T) {
			h, conv := settledHibernationHarness(t, state)
			hibernated, err := h.svc.HibernateChat(context.Background(), testSession)
			if err != nil || !hibernated || conv.calls.Load() != 1 {
				t.Fatalf("HibernateChat = %v, %v; provider calls = %d", hibernated, err, conv.calls.Load())
			}
			rec, found, err := h.st.GetSession(context.Background(), testSession)
			if err != nil || !found || rec.HibernatedAt == nil {
				t.Fatalf("session marker after hibernation = %+v, %v, %v", rec.HibernatedAt, found, err)
			}
		})
	}
}

// A repeated client message id appends nothing, so the receipt must not claim a
// second delivery: the original may still be queued.
func TestRelaySessionChatTurnReceiptReportsDuplicateClientMessageID(t *testing.T) {
	t.Parallel()

	h, _ := settledHibernationHarness(t, domain.TurnStateCompleted)
	ctx := context.Background()
	first, err := h.svc.RelaySessionChatTurnReceipt(ctx, testSession, "hi", "dup-1", ports.MessageDeliveryOptions{})
	if err != nil || first.ID == "" || first.Outcome == ports.MessageDuplicate {
		t.Fatalf("first receipt = %+v, %v; want a delivered/queued turn id", first, err)
	}
	second, err := h.svc.RelaySessionChatTurnReceipt(ctx, testSession, "hi", "dup-1", ports.MessageDeliveryOptions{})
	if err != nil || second.Outcome != ports.MessageDuplicate || second.ID != "" {
		t.Fatalf("second receipt = %+v, %v; want duplicate with no id", second, err)
	}
}
