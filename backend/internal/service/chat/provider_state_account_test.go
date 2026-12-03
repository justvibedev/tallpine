package chat_test

import (
	"context"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
	"tallpine.eu/tallpine/backend/internal/storage/sqlite/store"
)

/* ---- account ----------------------------------------------------------- */

// Account reports arrive in pieces, so they merge. Writing each straight through
// would mean a session whose tokens expired lost its plan label, and one that
// changed plan looked like its credentials were fine again.
func TestAccountReportsMergeRatherThanReplace(t *testing.T) {
	t.Parallel()

	h := newHarness(t)

	h.conv.emit(ports.ChatEvent{
		Kind:    ports.ChatEventAccountChanged,
		Account: &ports.ChatAccount{AuthMode: "chatgpt", PlanLabel: "pro"},
	})
	h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool {
		return s.Conversation.Account != nil && s.Conversation.Account.PlanLabel == "pro"
	})

	h.conv.emit(ports.ChatEvent{
		Kind:    ports.ChatEventAccountChanged,
		Account: &ports.ChatAccount{ReauthRequired: true, ReauthReason: "unauthorized"},
	})

	snapshot := h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool {
		return s.Conversation.Account != nil && s.Conversation.Account.ReauthRequiredAt != nil &&
			countActivities(s, domain.ActivityKindSystem) == 1
	})
	account := snapshot.Conversation.Account
	if account.AuthMode != "chatgpt" || account.PlanLabel != "pro" {
		t.Fatalf("a credential demand blanked what Tallpine already knew: %+v", account)
	}
	if account.ReauthReason != "unauthorized" {
		t.Errorf("reason = %q", account.ReauthReason)
	}

	// The one account fact the user has to act on gets a row: a turn that failed
	// because the provider wanted a login it could not get is otherwise
	// indistinguishable from any other failed turn.
	row := firstActivityOfKind(snapshot, domain.ActivityKindSystem)
	if row.Summary != "The provider needs you to sign in again" {
		t.Fatalf("summary = %q", row.Summary)
	}
	if row.Status != domain.ActivityStatusFailed {
		t.Errorf("status = %q", row.Status)
	}

	// A repeated demand updates the notice rather than filling the timeline with it.
	h.conv.emit(ports.ChatEvent{
		Kind:    ports.ChatEventAccountChanged,
		Account: &ports.ChatAccount{ReauthRequired: true, ReauthReason: "unauthorized"},
	})
	time.Sleep(100 * time.Millisecond)
	again, err := h.st.LoadConversationSnapshot(context.Background(), h.ctrl.ConversationID())
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if n := countActivities(again, domain.ActivityKindSystem); n != 1 {
		t.Fatalf("system rows = %d, want the notice to be updated in place", n)
	}
}

func TestAccountRecoveryClearsPersistentReauthenticationState(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.conv.emit(ports.ChatEvent{Kind: ports.ChatEventAccountChanged, Account: &ports.ChatAccount{
		ReauthRequired: true, ReauthReason: "expired",
	}})
	h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool {
		return s.Conversation.Account != nil && s.Conversation.Account.ReauthRequiredAt != nil
	})
	h.advance(time.Second)
	h.conv.emit(
		ports.ChatEvent{Kind: ports.ChatEventTurnStarted, ProviderTurnID: "recovery"},
		ports.ChatEvent{Kind: ports.ChatEventTurnCompleted, ProviderTurnID: "recovery", TurnState: domain.TurnStateCompleted},
	)
	snapshot := h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool {
		return s.Conversation.Account != nil && s.Conversation.Account.ReauthRequiredAt == nil
	})
	account := snapshot.Conversation.Account
	if account.ReauthReason != "" || account.AuthenticationState != "authenticated" || account.AuthVerifiedAt == nil {
		t.Fatalf("recovered account = %+v", account)
	}
	if account.LastAuthFailureReason != "expired" || account.LastAuthFailureAt == nil || countActivities(snapshot, domain.ActivityKindSystem) != 1 {
		t.Fatalf("recovery lost failure history: %+v", snapshot)
	}
}

// A repeated auth mode is an account refresh, not a credential change. Its
// timestamp must not fence off a completed recovery when a persisted demand is
// reconciled later on the read path.
func TestAccountRefreshPreservesAuthenticationRecoveryEvidence(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.conv.emit(ports.ChatEvent{Kind: ports.ChatEventAccountChanged, Account: &ports.ChatAccount{
		AuthMode: "chatgpt", PlanLabel: "pro", ReauthRequired: true, ReauthReason: "expired",
	}})
	failed := h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool {
		return s.Conversation.Account != nil && s.Conversation.Account.ReauthRequiredAt != nil
	}).Conversation.Account
	if failed.AuthChangedAt == nil {
		t.Fatal("initial auth mode did not establish a cutoff")
	}
	h.advance(time.Second)
	h.conv.emit(
		ports.ChatEvent{Kind: ports.ChatEventTurnStarted, ProviderTurnID: "recovery"},
		ports.ChatEvent{Kind: ports.ChatEventTurnCompleted, ProviderTurnID: "recovery", TurnState: domain.TurnStateCompleted},
	)
	recovered := h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool {
		return s.Conversation.Account.ReauthRequiredAt == nil
	}).Conversation.Account
	h.advance(time.Second)
	h.conv.emit(ports.ChatEvent{Kind: ports.ChatEventAccountChanged, Account: &ports.ChatAccount{
		AuthMode: "chatgpt", PlanLabel: "team",
	}})
	refreshed := h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool {
		return s.Conversation.Account.PlanLabel == "team"
	}).Conversation.Account
	if refreshed.AuthChangedAt == nil || !refreshed.AuthChangedAt.Equal(*failed.AuthChangedAt) {
		t.Fatalf("unchanged mode moved the recovery cutoff: before=%v after=%v", failed.AuthChangedAt, refreshed.AuthChangedAt)
	}
	if refreshed.AuthVerifiedAt == nil || !refreshed.AuthVerifiedAt.Equal(*recovered.AuthVerifiedAt) || refreshed.AuthenticationState != "authenticated" {
		t.Fatalf("account refresh lost verified authentication: %+v", refreshed)
	}
	// Model the outstanding demand in a persisted projection awaiting lazy
	// reconciliation, retaining the later account refresh's cutoff and plan.
	refreshed.ReauthRequiredAt = failed.ReauthRequiredAt
	refreshed.ReauthReason = failed.ReauthReason
	refreshed.AuthenticationState = "required"
	refreshed.AuthVerifiedAt = nil
	if err := h.st.RecordAccount(context.Background(), h.ctrl.ConversationID(), *refreshed, h.now()); err != nil {
		t.Fatal(err)
	}
	snapshot, err := h.st.LoadConversationSnapshotPage(context.Background(), h.ctrl.ConversationID(), 0, 1)
	if err != nil {
		t.Fatal(err)
	}
	account := snapshot.Conversation.Account
	if account.ReauthRequiredAt != nil || account.AuthenticationState != "authenticated" || account.PlanLabel != "team" || account.LastAuthFailureReason != "expired" {
		t.Fatalf("late account refresh prevented persisted recovery: %+v", account)
	}
	// A real mode change still invalidates earlier verification and establishes
	// a new barrier that excludes that recovery turn.
	h.advance(time.Second)
	h.conv.emit(ports.ChatEvent{Kind: ports.ChatEventAccountChanged, Account: &ports.ChatAccount{
		AuthMode: "apikey", PlanLabel: "api",
	}})
	changed := h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool {
		return s.Conversation.Account.AuthMode == "apikey"
	}).Conversation.Account
	if changed.AuthChangedAt == nil || !changed.AuthChangedAt.After(*recovered.AuthVerifiedAt) || changed.AuthVerifiedAt != nil || changed.AuthenticationState != "unknown" {
		t.Fatalf("changed auth mode retained stale verification: %+v", changed)
	}
}

func TestAuthenticationRecoveryRejectsOldAndUnverifiedSuccess(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.conv.emit(ports.ChatEvent{Kind: ports.ChatEventTurnStarted, ProviderTurnID: "old"})
	h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool { return len(s.Turns) == 1 })
	h.advance(time.Second)
	h.conv.emit(ports.ChatEvent{Kind: ports.ChatEventError, Err: ports.ErrChatAuthRequired})
	snapshot := h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool {
		return s.Conversation.Account != nil && s.Conversation.Account.ReauthRequiredAt != nil
	})
	failureID := snapshot.Conversation.Account.AuthFailureID
	h.advance(time.Second)
	h.conv.emit(
		ports.ChatEvent{Kind: ports.ChatEventTurnCompleted, ProviderTurnID: "old", TurnState: domain.TurnStateCompleted},
		ports.ChatEvent{Kind: ports.ChatEventAccountChanged, Account: &ports.ChatAccount{ReauthRecovered: true}},
		ports.ChatEvent{Kind: ports.ChatEventAccountChanged, Account: &ports.ChatAccount{PlanLabel: "new-plan"}},
	)
	snapshot = h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool {
		return s.Conversation.Account.PlanLabel == "new-plan"
	})
	if snapshot.Conversation.Account.AuthFailureID != failureID || snapshot.Conversation.Account.ReauthRequiredAt == nil {
		t.Fatalf("old success/partial report cleared failure: %+v", snapshot.Conversation.Account)
	}
	h.conv.emit(
		ports.ChatEvent{Kind: ports.ChatEventTurnStarted, ProviderTurnID: "child", ProviderConversationID: "child-thread"},
		ports.ChatEvent{Kind: ports.ChatEventTurnCompleted, ProviderTurnID: "child", ProviderConversationID: "child-thread", TurnState: domain.TurnStateCompleted},
		ports.ChatEvent{Kind: ports.ChatEventThreadState, ThreadState: &ports.ChatThreadState{Status: domain.ThreadStatusIdle}},
	)
	snapshot = h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool { return s.Conversation.ThreadState != nil })
	if snapshot.Conversation.Account.ReauthRequiredAt == nil {
		t.Fatal("child-thread success cleared root authentication failure")
	}
}

// Reading a session's account again launches the provider CLI, so an ordinary
// successful turn must not ask for it, even when the driver reports "recovered"
// after every success. A refusal asks, and so does the success that clears it.
func TestAccountRecheckOnlyOnRefusalAndRecovery(t *testing.T) {
	h := newHarness(t)
	// barrier waits until every earlier event's after-commit effects ran: the
	// projector handles one event at a time, so a later event's commit implies it.
	barrier := func(status domain.ThreadStatus) {
		t.Helper()
		h.conv.emit(ports.ChatEvent{Kind: ports.ChatEventThreadState, ThreadState: &ports.ChatThreadState{Status: status}})
		h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool {
			return s.Conversation.ThreadState != nil && s.Conversation.ThreadState.Status == status
		})
	}
	awaitChecks := func(want int32) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for h.accountChecks.Load() < want && time.Now().Before(deadline) {
			time.Sleep(5 * time.Millisecond)
		}
		if got := h.accountChecks.Load(); got != want {
			t.Fatalf("account rechecks = %d, want %d", got, want)
		}
	}
	for _, turn := range []string{"ok-1", "ok-2", "ok-3"} {
		h.conv.emit(
			ports.ChatEvent{Kind: ports.ChatEventTurnStarted, ProviderTurnID: turn},
			ports.ChatEvent{Kind: ports.ChatEventTurnCompleted, ProviderTurnID: turn, TurnState: domain.TurnStateCompleted},
			ports.ChatEvent{Kind: ports.ChatEventAccountChanged, Account: &ports.ChatAccount{ReauthRecovered: true}},
		)
	}
	barrier(domain.ThreadStatusActive)
	awaitChecks(0)

	h.advance(time.Second)
	h.conv.emit(ports.ChatEvent{Kind: ports.ChatEventError, Err: ports.ErrChatAuthRequired})
	h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool {
		return s.Conversation.Account != nil && s.Conversation.Account.ReauthRequiredAt != nil
	})
	awaitChecks(1)

	h.advance(time.Second)
	h.conv.emit(
		ports.ChatEvent{Kind: ports.ChatEventTurnStarted, ProviderTurnID: "recovered"},
		ports.ChatEvent{Kind: ports.ChatEventTurnCompleted, ProviderTurnID: "recovered", TurnState: domain.TurnStateCompleted},
	)
	h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool { return s.Conversation.Account.ReauthRequiredAt == nil })
	awaitChecks(2)

	// Once recovered, success is ordinary again.
	h.conv.emit(
		ports.ChatEvent{Kind: ports.ChatEventTurnStarted, ProviderTurnID: "ok-4"},
		ports.ChatEvent{Kind: ports.ChatEventTurnCompleted, ProviderTurnID: "ok-4", TurnState: domain.TurnStateCompleted},
		ports.ChatEvent{Kind: ports.ChatEventAccountChanged, Account: &ports.ChatAccount{ReauthRecovered: true}},
	)
	barrier(domain.ThreadStatusIdle)
	awaitChecks(2)
}

func TestNewAuthenticationFailureAfterRecoveryHasNewIdentity(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.conv.emit(ports.ChatEvent{Kind: ports.ChatEventError, Err: ports.ErrChatAuthRequired})
	s := h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool { return s.Conversation.Account != nil })
	firstID := s.Conversation.Account.AuthFailureID
	h.advance(time.Second)
	h.conv.emit(
		ports.ChatEvent{Kind: ports.ChatEventTurnStarted, ProviderTurnID: "ok"},
		ports.ChatEvent{Kind: ports.ChatEventTurnCompleted, ProviderTurnID: "ok", TurnState: domain.TurnStateCompleted},
	)
	h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool { return s.Conversation.Account.ReauthRequiredAt == nil })
	h.conv.emit(ports.ChatEvent{Kind: ports.ChatEventError, Err: ports.ErrChatAuthRequired})
	s = h.awaitSnapshot(t, func(s store.ConversationSnapshot) bool { return s.Conversation.Account.ReauthRequiredAt != nil })
	if s.Conversation.Account.AuthFailureID == firstID || s.Conversation.Account.AuthenticationState != "required" {
		t.Fatalf("new failure = %+v", s.Conversation.Account)
	}
}
