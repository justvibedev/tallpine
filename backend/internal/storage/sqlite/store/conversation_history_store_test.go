package store_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"sync"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
	"tallpine.eu/tallpine/backend/internal/storage/sqlite"
	"tallpine.eu/tallpine/backend/internal/storage/sqlite/store"
)

// The durable half of rollback and of the provider thread title.
//
// These go through the real store because the invariants they protect are the
// database's: a compare-and-set that a manual rename must be able to win, and a
// snapshot that must stop returning prose the agent has forgotten. Neither can be
// demonstrated against a fake.

var histClock = time.Date(2026, 8, 2, 10, 0, 0, 0, time.UTC)

// conversationFixture seeds a project, a chat session and a conversation.
func conversationFixture(t *testing.T) (*sqlite.Store, domain.SessionID, string) {
	t.Helper()
	s := newTestStore(t)
	ctx := context.Background()
	seedProject(t, s, "hist")

	rec := sampleRecord("hist")
	rec.Mode = domain.SessionModeChat
	session, err := s.CreateSession(ctx, rec)
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	conversation, err := s.CreateConversation(ctx, "conv-1", domain.ConversationScopeSession, "hist", session.ID, histClock)
	if err != nil {
		t.Fatalf("create conversation: %v", err)
	}
	if err := s.ClaimChatControllerGeneration(ctx, session.ID, "gen-1"); err != nil {
		t.Fatalf("claim controller generation: %v", err)
	}
	return s, session.ID, conversation.ID
}

func texts(messages []domain.ConversationMessage) []string {
	out := make([]string, 0, len(messages))
	for _, message := range messages {
		out = append(out, message.Text)
	}
	return out
}

func TestAppendUserMessageRejectsChangedPayloadForSameClientID(t *testing.T) {
	s, session, conversation := conversationFixture(t)
	ctx := context.Background()
	first := domain.ConversationMessage{
		ID: "message-1", Text: "review this", Origin: domain.MessageOriginHuman,
		ClientMessageID: "client-1", DeliveryContentJSON: `[{"type":"image","data":"AAAA","mimeType":"image/png"}]`,
	}
	if created, err := s.AppendUserMessage(ctx, conversation, session, "gen-1", first, "turn-1", histClock); err != nil || !created {
		t.Fatalf("first append: created=%v err=%v", created, err)
	}
	for _, tc := range []struct {
		name string
		edit func(*domain.ConversationMessage)
		want error
	}{
		{"identical", func(*domain.ConversationMessage) {}, nil},
		{"changed text", func(m *domain.ConversationMessage) { m.Text = "review something else" }, domain.ErrClientMessageConflict},
		{"changed attachment", func(m *domain.ConversationMessage) {
			m.DeliveryContentJSON = `[{"type":"image","data":"BBBB","mimeType":"image/png"}]`
		}, domain.ErrClientMessageConflict},
		{"changed origin", func(m *domain.ConversationMessage) { m.Origin = domain.MessageOriginAutomation }, domain.ErrClientMessageConflict},
	} {
		t.Run(tc.name, func(t *testing.T) {
			retry := first
			retry.ID = "message-2"
			tc.edit(&retry)
			created, err := s.AppendUserMessage(ctx, conversation, session, "gen-1", retry, "turn-2", histClock)
			if created || !errors.Is(err, tc.want) {
				t.Fatalf("retry: created=%v err=%v, want %v", created, err, tc.want)
			}
		})
	}
	snapshot, err := s.LoadConversationSnapshot(ctx, conversation)
	if err != nil || len(snapshot.Turns) != 1 {
		t.Fatalf("turns after retries = %d, err=%v; want one", len(snapshot.Turns), err)
	}
}

func TestAppendUserMessageConcurrentClientPayloadCollision(t *testing.T) {
	s, session, conversation := conversationFixture(t)
	ctx := context.Background()
	start := make(chan struct{})
	results := make(chan error, 2)
	var workers sync.WaitGroup
	for _, suffix := range []string{"first", "second"} {
		workers.Add(1)
		go func() {
			defer workers.Done()
			<-start
			created, err := s.AppendUserMessage(ctx, conversation, session, "gen-1", domain.ConversationMessage{
				ID: "message-" + suffix, Text: suffix, Origin: domain.MessageOriginHuman,
				ClientMessageID: "shared-key", ClientPayloadHash: "hash-" + suffix,
			}, "turn-"+suffix, histClock)
			if err == nil && !created {
				err = fmt.Errorf("same key and different payload was treated as a duplicate")
			}
			results <- err
		}()
	}
	close(start)
	workers.Wait()
	close(results)
	var accepted, conflicted int
	for err := range results {
		switch {
		case err == nil:
			accepted++
		case errors.Is(err, domain.ErrClientMessageConflict):
			conflicted++
		default:
			t.Fatalf("concurrent append = %v", err)
		}
	}
	if accepted != 1 || conflicted != 1 {
		t.Fatalf("accepted=%d conflicts=%d, want one each", accepted, conflicted)
	}
	snapshot, err := s.LoadConversationSnapshot(ctx, conversation)
	if err != nil || len(snapshot.Turns) != 1 {
		t.Fatalf("turns after concurrent append = %d, err=%v; want one", len(snapshot.Turns), err)
	}
}

func TestAppendUserMessageTracksOnlyLatestHumanMessage(t *testing.T) {
	s, sessionID, conversationID := conversationFixture(t)
	ctx := context.Background()
	humanAt := histClock.Add(time.Minute)
	before, ok, err := s.GetSession(ctx, sessionID)
	if err != nil || !ok {
		t.Fatalf("get session before human message: ok=%v err=%v", ok, err)
	}
	before.Metadata.LatestUserPrompt = "stale terminal prompt"
	before.Metadata.LatestUserPromptAt = histClock
	before.Metadata.LatestAssistantUpdate = "stale terminal answer"
	before.Metadata.ConversationCheckpointState = domain.ConversationCheckpointComplete
	before.Metadata.ConversationCheckpointGeneration = "terminal-generation"
	before.Metadata.ConversationCheckpointNativeID = "terminal-native"
	if err := s.UpdateSession(ctx, before); err != nil {
		t.Fatalf("seed stale checkpoint: %v", err)
	}

	created, err := s.AppendUserMessage(ctx, conversationID, sessionID, "gen-1", domain.ConversationMessage{
		ID: "human-message", Text: "please tighten the sidebar", Origin: domain.MessageOriginHuman,
	}, "human-turn", humanAt)
	if err != nil || !created {
		t.Fatalf("append human message: created=%v err=%v", created, err)
	}
	rec, ok, err := s.GetSession(ctx, sessionID)
	if err != nil || !ok {
		t.Fatalf("get session after human message: ok=%v err=%v", ok, err)
	}
	if rec.Metadata.LatestUserPrompt != "please tighten the sidebar" || !rec.Metadata.LatestUserPromptAt.Equal(humanAt) {
		t.Fatalf("latest human message = %q at %s", rec.Metadata.LatestUserPrompt, rec.Metadata.LatestUserPromptAt)
	}
	if rec.Metadata.LatestAssistantUpdate != "" ||
		rec.Metadata.ConversationCheckpointState != domain.ConversationCheckpointLegacy ||
		rec.Metadata.ConversationCheckpointGeneration != "" ||
		rec.Metadata.ConversationCheckpointNativeID != "" {
		t.Fatalf("human message retained stale checkpoint pairing: %+v", rec.Metadata)
	}

	automationAt := humanAt.Add(time.Minute)
	created, err = s.AppendUserMessage(ctx, conversationID, sessionID, "gen-1", domain.ConversationMessage{
		ID: "automation-message", Text: "automated review follow-up", Origin: domain.MessageOriginAutomation,
	}, "automation-turn", automationAt)
	if err != nil || !created {
		t.Fatalf("append automation message: created=%v err=%v", created, err)
	}
	rec, _, _ = s.GetSession(ctx, sessionID)
	if rec.Metadata.LatestUserPrompt != "please tighten the sidebar" || !rec.Metadata.LatestUserPromptAt.Equal(humanAt) {
		t.Fatalf("automation replaced latest human message = %q at %s", rec.Metadata.LatestUserPrompt, rec.Metadata.LatestUserPromptAt)
	}
	if rec.Metadata.LatestAssistantUpdate != "" || rec.Metadata.ConversationCheckpointState != domain.ConversationCheckpointLegacy {
		t.Fatalf("automation changed human checkpoint state: %+v", rec.Metadata)
	}

	feedbackAt := automationAt.Add(time.Minute)
	created, err = s.AppendUserMessage(ctx, conversationID, sessionID, "gen-1", domain.ConversationMessage{
		ID: "annotation-feedback", Text: "move this control closer to the heading",
		Origin: domain.MessageOriginAutomation, AuthoredByUser: true,
	}, "annotation-turn", feedbackAt)
	if err != nil || !created {
		t.Fatalf("append user-authored annotation: created=%v err=%v", created, err)
	}
	rec, _, _ = s.GetSession(ctx, sessionID)
	if rec.Metadata.LatestUserPrompt != "move this control closer to the heading" || !rec.Metadata.LatestUserPromptAt.Equal(feedbackAt) {
		t.Fatalf("latest user-authored feedback = %q at %s", rec.Metadata.LatestUserPrompt, rec.Metadata.LatestUserPromptAt)
	}
	snapshot, err := s.LoadConversationSnapshot(ctx, conversationID)
	if err != nil {
		t.Fatalf("load conversation snapshot: %v", err)
	}
	if got := snapshot.Messages[len(snapshot.Messages)-1].Origin; got != domain.MessageOriginAutomation {
		t.Fatalf("annotation delivery origin = %q, want automation", got)
	}
}

func TestProjectConversationRebindsAcrossOrchestratorReplacement(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	seedProject(t, s, "project-chat")

	firstRecord := sampleRecord("project-chat")
	firstRecord.Kind = domain.KindOrchestrator
	firstRecord.Mode = domain.SessionModeChat
	first, err := s.CreateSession(ctx, firstRecord)
	if err != nil {
		t.Fatalf("create first orchestrator: %v", err)
	}
	conversation, err := s.CreateConversation(ctx, "project-conversation", domain.ConversationScopeProject,
		"project-chat", first.ID, histClock)
	if err != nil {
		t.Fatalf("create project conversation: %v", err)
	}

	secondRecord := sampleRecord("project-chat")
	secondRecord.Kind = domain.KindOrchestrator
	secondRecord.Mode = domain.SessionModeChat
	second, err := s.CreateSession(ctx, secondRecord)
	if err != nil {
		t.Fatalf("create replacement orchestrator: %v", err)
	}
	rebound, err := s.CreateConversation(ctx, "must-not-be-used", domain.ConversationScopeProject,
		"project-chat", second.ID, histClock.Add(time.Minute))
	if err != nil {
		t.Fatalf("rebind project conversation: %v", err)
	}
	if rebound.ID != conversation.ID || rebound.SessionID != second.ID {
		t.Fatalf("rebound = %+v, want conversation %s on session %s", rebound, conversation.ID, second.ID)
	}
	lookup, err := s.ConversationForSession(ctx, second.ID)
	if err != nil || lookup.ID != conversation.ID {
		t.Fatalf("replacement lookup = %+v, %v; want %s", lookup, err, conversation.ID)
	}
	if _, err := s.ConversationForSession(ctx, first.ID); !errors.Is(err, store.ErrConversationNotFound) {
		t.Fatalf("retired orchestrator still owns project conversation: %v", err)
	}
}

// Older builds opened a session-scoped row while an orchestrator provisioned and
// a project row when its controller started, binding both to the session (#6523).
// The project row holds the live transcript, so lookups must not return the
// older provisioning row that only kept the stranded opening prompt.
func TestConversationForSessionPrefersProjectNarrativeOverProvisioningRow(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	seedProject(t, s, "split-chat")

	record := sampleRecord("split-chat")
	record.Kind = domain.KindOrchestrator
	record.Mode = domain.SessionModeChat
	orchestrator, err := s.CreateSession(ctx, record)
	if err != nil {
		t.Fatalf("create orchestrator: %v", err)
	}
	provisioning, err := s.CreateConversation(ctx, "provisioning-row", domain.ConversationScopeSession,
		"split-chat", orchestrator.ID, histClock)
	if err != nil {
		t.Fatalf("create provisioning conversation: %v", err)
	}
	project, err := s.CreateConversation(ctx, "project-row", domain.ConversationScopeProject,
		"split-chat", orchestrator.ID, histClock.Add(time.Minute))
	if err != nil {
		t.Fatalf("create project conversation: %v", err)
	}
	if provisioning.ID == project.ID {
		t.Fatalf("fixture did not split the session: both rows are %s", project.ID)
	}

	lookup, err := s.ConversationForSession(ctx, orchestrator.ID)
	if err != nil {
		t.Fatalf("lookup split orchestrator: %v", err)
	}
	if lookup.ID != project.ID || lookup.Scope != domain.ConversationScopeProject {
		t.Fatalf("lookup = %s (%s), want project conversation %s", lookup.ID, lookup.Scope, project.ID)
	}
}

// A first orchestrator controller takes over the prompts queued while it
// provisioned (#6523). The rebind and the move are one transaction, the rows keep
// their IDs so a client's turn ids still resolve, and they land after the context
// boundary in queue order.
func TestFirstOrchestratorControllerMovesProvisioningQueue(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	seedProject(t, s, "adopt-chat")

	earlierRecord := sampleRecord("adopt-chat")
	earlierRecord.Kind = domain.KindOrchestrator
	earlierRecord.Mode = domain.SessionModeChat
	earlier, err := s.CreateSession(ctx, earlierRecord)
	if err != nil {
		t.Fatalf("create earlier orchestrator: %v", err)
	}
	project, err := s.CreateConversation(ctx, "project-row", domain.ConversationScopeProject,
		"adopt-chat", earlier.ID, histClock)
	if err != nil {
		t.Fatalf("create project conversation: %v", err)
	}
	if _, err := s.AppendUserMessage(ctx, project.ID, earlier.ID, "gen-earlier", domain.ConversationMessage{
		ID: "earlier-message", Text: "earlier orchestrator work", Origin: domain.MessageOriginHuman,
		ClientMessageID: "client-delivered",
	}, "earlier-turn", histClock); err != nil {
		t.Fatalf("seed project history: %v", err)
	}
	if err := s.SettleTurnByID(ctx, "earlier-turn", domain.TurnStateCompleted, "", histClock); err != nil {
		t.Fatalf("settle project history: %v", err)
	}

	record := sampleRecord("adopt-chat")
	record.Kind = domain.KindOrchestrator
	record.Mode = domain.SessionModeChat
	record.ProvisionState = domain.SessionProvisionProvisioning
	orchestrator, err := s.CreateSession(ctx, record)
	if err != nil {
		t.Fatalf("create orchestrator: %v", err)
	}
	provisioning, err := s.CreateConversation(ctx, "provisioning-row", domain.ConversationScopeSession,
		"adopt-chat", orchestrator.ID, histClock)
	if err != nil {
		t.Fatalf("create provisioning conversation: %v", err)
	}
	excerpt, err := json.Marshal([]ports.ChatContent{{Type: "excerpt", Excerpt: &ports.ChatExcerptContext{
		Reference: ports.ChatExcerptReference{ConversationID: provisioning.ID, MessageID: "queued-message-0", Text: "brief"},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	for i, queued := range []struct{ text, clientID, content string }{
		{"opening brief", "client-0", string(excerpt)},
		{"follow-up", "client-1", ""},
		{"already delivered", "client-delivered", ""},
		{"interrupted drain", "client-3", ""},
	} {
		if _, err := s.AppendUserMessage(ctx, provisioning.ID, orchestrator.ID, "", domain.ConversationMessage{
			ID: fmt.Sprintf("queued-message-%d", i), Text: queued.text, Origin: domain.MessageOriginHuman,
			ClientMessageID: queued.clientID, DeliveryContentJSON: queued.content,
		}, fmt.Sprintf("queued-turn-%d", i), histClock.Add(time.Duration(i+1)*time.Second)); err != nil {
			t.Fatalf("queue %q: %v", queued.text, err)
		}
	}
	editReceipt := domain.ConversationQueuedEditDelivery{ClientMessageID: "edit-1", RequestHash: "edit-hash"}
	if err := s.UpdateQueuedTurnMessage(ctx, provisioning.ID, "queued-turn-1", "edited follow-up", "", 0,
		histClock.Add(10*time.Second), editReceipt); err != nil {
		t.Fatalf("edit queued follow-up: %v", err)
	}
	// A drain that reserved a turn and then died leaves promotion_started_at set.
	// That turn moves too, rather than staying where no lookup can find it.
	if _, err := s.ReserveQueuedTurnForPromotion(ctx, provisioning.ID, "queued-turn-3", histClock.Add(20*time.Second)); err != nil {
		t.Fatalf("reserve queued turn for an interrupted drain: %v", err)
	}

	reset := domain.ConversationActivity{
		ID: "context-reset", Kind: domain.ActivityKindSystem, Status: domain.ActivityStatusCompleted,
		Summary: "Agent context reset.", ProviderItemID: domain.ConversationContextResetProviderItemID(orchestrator.ID),
	}
	opened, err := s.CreateProjectConversationAdoptingQueue(ctx, "unused-id", "adopt-chat", orchestrator.ID,
		reset, histClock.Add(time.Minute))
	if err != nil {
		t.Fatalf("open project conversation adopting the queue: %v", err)
	}
	if opened.ID != project.ID {
		t.Fatalf("opened conversation = %s, want project row %s", opened.ID, project.ID)
	}
	if lookup, err := s.ConversationForSession(ctx, orchestrator.ID); err != nil || lookup.ID != project.ID {
		t.Fatalf("lookup after adoption = %s, %v; want project row", lookup.ID, err)
	}

	page, err := s.LoadConversationSnapshotPage(ctx, project.ID, 0, 50)
	if err != nil {
		t.Fatal(err)
	}
	var texts []string
	for _, message := range page.Messages {
		texts = append(texts, message.Text)
		if message.Sequence > opened.LatestSequence {
			t.Fatalf("message %s at sequence %d, past the returned latest %d", message.ID, message.Sequence, opened.LatestSequence)
		}
	}
	if !reflect.DeepEqual(texts, []string{"opening brief", "edited follow-up", "interrupted drain"}) {
		t.Fatalf("visible project messages = %q, want the queued prompts after the boundary, in order", texts)
	}
	for _, id := range []string{"queued-turn-0", "queued-turn-1", "queued-turn-3"} {
		turn, err := s.TurnByID(ctx, id)
		if err != nil || turn.ConversationID != project.ID || turn.State != domain.TurnStateQueued {
			t.Fatalf("turn %s after adoption = %+v, %v; want queued in the project row under the same id", id, turn, err)
		}
	}
	next, err := s.NextQueuedTurn(ctx, project.ID)
	if err != nil || next.TurnID != "queued-turn-0" {
		t.Fatalf("next queued turn = %+v, %v; want the opening brief first", next, err)
	}
	var moved []ports.ChatContent
	if err := json.Unmarshal([]byte(next.DeliveryContentJSON), &moved); err != nil || len(moved) != 1 ||
		moved[0].Excerpt == nil || moved[0].Excerpt.Reference.ConversationID != project.ID {
		t.Fatalf("moved excerpt content = %s (%v), want its reference on the project row", next.DeliveryContentJSON, err)
	}
	if err := s.UpdateQueuedTurnMessage(ctx, project.ID, "queued-turn-1", "edited follow-up", "", 0,
		histClock.Add(2*time.Minute), editReceipt); err != nil {
		t.Fatalf("retried edit after adoption = %v, want the receipt to keep it idempotent", err)
	}

	// The prompt that already reached the project row under its client id stays
	// behind, settled, so nothing queued is left in a row no lookup returns.
	duplicate, err := s.TurnByID(ctx, "queued-turn-2")
	if err != nil || duplicate.ConversationID != provisioning.ID || duplicate.State == domain.TurnStateQueued {
		t.Fatalf("duplicate turn = %+v, %v; want it settled in the provisioning row", duplicate, err)
	}
	source, err := s.LoadConversationSnapshot(ctx, provisioning.ID)
	if err != nil {
		t.Fatal(err)
	}
	if source.Conversation.SessionID != "" {
		t.Fatalf("provisioning row still bound to %s", source.Conversation.SessionID)
	}

	again, err := s.CreateProjectConversationAdoptingQueue(ctx, "unused-id", "adopt-chat", orchestrator.ID,
		reset, histClock.Add(3*time.Minute))
	if err != nil || again.LatestSequence != opened.LatestSequence {
		t.Fatalf("retried start = latest %d, %v; want nothing more to move (latest %d)",
			again.LatestSequence, err, opened.LatestSequence)
	}
}

func TestSettleTurnStopsStreamingAssistantMessages(t *testing.T) {
	s, session, conversation := conversationFixture(t)
	ctx := context.Background()
	turnID := "turn-streaming"
	providerTurnID := "provider-" + turnID

	created, err := s.AppendUserMessage(ctx, conversation, session, "gen-1", domain.ConversationMessage{
		ID: turnID + "-msg", Text: "do the work", Origin: domain.MessageOriginHuman,
	}, turnID, histClock)
	if err != nil || !created {
		t.Fatalf("append user message: created=%v err=%v", created, err)
	}
	if err := s.BindTurnToProvider(ctx, turnID, providerTurnID, histClock); err != nil {
		t.Fatalf("bind turn: %v", err)
	}
	if err := s.AppendAssistantDelta(ctx, conversation, "assistant-item", providerTurnID, "the answer so far", "delta-1", histClock); err != nil {
		t.Fatalf("append assistant delta: %v", err)
	}

	if err := s.SettleTurn(ctx, conversation, providerTurnID, domain.TurnStateCompleted, "", histClock.Add(time.Minute)); err != nil {
		t.Fatalf("settle turn: %v", err)
	}
	snapshot, err := s.LoadConversationSnapshot(ctx, conversation)
	if err != nil {
		t.Fatalf("load snapshot: %v", err)
	}
	if len(snapshot.Messages) != 2 {
		t.Fatalf("messages = %+v, want user and assistant", snapshot.Messages)
	}
	for _, message := range snapshot.Messages {
		if message.Role == domain.MessageRoleAssistant && message.Streaming {
			t.Fatal("assistant message remained streaming after its turn completed")
		}
	}
}

func TestFailPendingInputsDoesNotTouchApprovals(t *testing.T) {
	s, _, conversation := conversationFixture(t)
	ctx := context.Background()
	for _, activity := range []domain.ConversationActivity{
		{ID: "input", Kind: domain.ActivityKindUserInput, Status: domain.ActivityStatusPending,
			Summary: "Choose", RequestID: "input-request", ProviderItemID: "input-item"},
		{ID: "approval", Kind: domain.ActivityKindApproval, Status: domain.ActivityStatusPending,
			Summary: "Run command", RequestID: "approval-request", ProviderItemID: "approval-item"},
	} {
		if err := s.UpsertActivity(ctx, conversation, "", activity, histClock); err != nil {
			t.Fatalf("UpsertActivity(%s): %v", activity.ID, err)
		}
	}
	if err := s.FailPendingInputs(ctx, conversation, histClock.Add(time.Minute)); err != nil {
		t.Fatalf("FailPendingInputs: %v", err)
	}
	snapshot, err := s.LoadConversationSnapshot(ctx, conversation)
	if err != nil {
		t.Fatalf("LoadConversationSnapshot: %v", err)
	}
	states := make(map[string]domain.ActivityStatus, len(snapshot.Activities))
	for _, activity := range snapshot.Activities {
		states[activity.ID] = activity.Status
	}
	if states["input"] != domain.ActivityStatusFailed || states["approval"] != domain.ActivityStatusPending {
		t.Fatalf("activity states = %#v", states)
	}
}

func TestCleanupOwnedControllerWorkIsGenerationFenced(t *testing.T) {
	s, session, conversation := conversationFixture(t)
	ctx := context.Background()
	created, err := s.AppendUserMessage(ctx, conversation, session, "gen-1", domain.ConversationMessage{
		ID: "owned-cleanup-message", Text: "keep the replacement alive", Origin: domain.MessageOriginHuman,
		ClientMessageID: "owned-cleanup-client",
	}, "owned-cleanup-turn", histClock)
	if err != nil || !created {
		t.Fatalf("AppendUserMessage: created=%v err=%v", created, err)
	}
	if err := s.BindTurnToProvider(ctx, "owned-cleanup-turn", "owned-provider-turn", histClock); err != nil {
		t.Fatalf("BindTurnToProvider: %v", err)
	}
	for _, activity := range []domain.ConversationActivity{
		{ID: "owned-approval", Kind: domain.ActivityKindApproval, Status: domain.ActivityStatusPending,
			Summary: "Approve", RequestID: "owned-approval-request", ProviderItemID: "owned-approval-item"},
		{ID: "owned-input", Kind: domain.ActivityKindUserInput, Status: domain.ActivityStatusPending,
			Summary: "Answer", RequestID: "owned-input-request", ProviderItemID: "owned-input-item"},
	} {
		if err := s.UpsertActivity(ctx, conversation, "owned-provider-turn", activity, histClock); err != nil {
			t.Fatalf("UpsertActivity(%s): %v", activity.ID, err)
		}
	}

	owned, _, err := s.CleanupOwnedControllerWork(
		ctx, session, conversation, "stale-generation", histClock.Add(time.Minute))
	if err != nil || owned {
		t.Fatalf("stale CleanupOwnedControllerWork: owned=%v err=%v", owned, err)
	}
	assertCleanupState := func(wantTurn domain.TurnState, wantActivity domain.ActivityStatus) {
		t.Helper()
		snapshot, loadErr := s.LoadConversationSnapshot(ctx, conversation)
		if loadErr != nil {
			t.Fatalf("LoadConversationSnapshot: %v", loadErr)
		}
		turnState := domain.TurnState("")
		for _, turn := range snapshot.Turns {
			if turn.ID == "owned-cleanup-turn" {
				turnState = turn.State
			}
		}
		if turnState != wantTurn {
			t.Errorf("owned turn state = %q, want %q", turnState, wantTurn)
		}
		states := make(map[string]domain.ActivityStatus, len(snapshot.Activities))
		for _, activity := range snapshot.Activities {
			states[activity.ID] = activity.Status
		}
		for _, id := range []string{"owned-approval", "owned-input"} {
			if states[id] != wantActivity {
				t.Errorf("%s status = %q, want %q", id, states[id], wantActivity)
			}
		}
	}
	assertCleanupState(domain.TurnStateRunning, domain.ActivityStatusPending)

	owned, _, err = s.CleanupOwnedControllerWork(
		ctx, session, conversation, "gen-1", histClock.Add(2*time.Minute))
	if err != nil || !owned {
		t.Fatalf("owned CleanupOwnedControllerWork: owned=%v err=%v", owned, err)
	}
	assertCleanupState(domain.TurnStateFailed, domain.ActivityStatusFailed)
}

func TestCleanupOwnedControllerWorkOnlySettlesReboundSessionWork(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	seedProject(t, s, "cleanup-rebind")

	createSession := func() domain.SessionID {
		t.Helper()
		rec := sampleRecord("cleanup-rebind")
		rec.Mode = domain.SessionModeChat
		created, err := s.CreateSession(ctx, rec)
		if err != nil {
			t.Fatalf("CreateSession: %v", err)
		}
		return created.ID
	}
	oldSession := createSession()
	conversation, err := s.CreateConversation(ctx, "cleanup-rebind-conversation",
		domain.ConversationScopeProject, "cleanup-rebind", oldSession, histClock)
	if err != nil {
		t.Fatalf("CreateConversation(old): %v", err)
	}
	if err := s.ClaimChatControllerGeneration(ctx, oldSession, "old-generation"); err != nil {
		t.Fatalf("ClaimChatControllerGeneration(old): %v", err)
	}

	seedWork := func(session domain.SessionID, generation, label string, at time.Time) {
		t.Helper()
		turnID := label + "-turn"
		providerTurnID := label + "-provider-turn"
		created, appendErr := s.AppendUserMessage(ctx, conversation.ID, session, generation,
			domain.ConversationMessage{
				ID: label + "-message", Text: label, Origin: domain.MessageOriginHuman,
				ClientMessageID: label + "-client-message",
			}, turnID, at)
		if appendErr != nil || !created {
			t.Fatalf("AppendUserMessage(%s): created=%v err=%v", label, created, appendErr)
		}
		if bindErr := s.BindTurnToProvider(ctx, turnID, providerTurnID, at); bindErr != nil {
			t.Fatalf("BindTurnToProvider(%s): %v", label, bindErr)
		}
		for _, activity := range []domain.ConversationActivity{
			{
				ID: label + "-approval", Kind: domain.ActivityKindApproval,
				Status: domain.ActivityStatusPending, Summary: "Approve",
				RequestID: label + "-approval-request", ProviderItemID: label + "-approval-item",
			},
			{
				ID: label + "-input", Kind: domain.ActivityKindUserInput,
				Status: domain.ActivityStatusPending, Summary: "Answer",
				RequestID: label + "-input-request", ProviderItemID: label + "-input-item",
			},
		} {
			if activityErr := s.UpsertActivity(ctx, conversation.ID, providerTurnID, activity, at); activityErr != nil {
				t.Fatalf("UpsertActivity(%s): %v", activity.ID, activityErr)
			}
		}
	}
	seedWork(oldSession, "old-generation", "old", histClock)

	newSession := createSession()
	if _, err := s.CreateConversation(ctx, "ignored", domain.ConversationScopeProject,
		"cleanup-rebind", newSession, histClock.Add(time.Minute)); err != nil {
		t.Fatalf("CreateConversation(new): %v", err)
	}
	if err := s.ClaimChatControllerGeneration(ctx, newSession, "new-generation"); err != nil {
		t.Fatalf("ClaimChatControllerGeneration(new): %v", err)
	}
	seedWork(newSession, "new-generation", "new", histClock.Add(time.Minute))

	owned, _, err := s.CleanupOwnedControllerWork(ctx, oldSession, conversation.ID,
		"old-generation", histClock.Add(2*time.Minute))
	if err != nil || !owned {
		t.Fatalf("CleanupOwnedControllerWork(old): owned=%v err=%v", owned, err)
	}

	snapshot, err := s.LoadConversationSnapshot(ctx, conversation.ID)
	if err != nil {
		t.Fatalf("LoadConversationSnapshot: %v", err)
	}
	turnStates := make(map[string]domain.TurnState, len(snapshot.Turns))
	for _, turn := range snapshot.Turns {
		turnStates[turn.ID] = turn.State
	}
	if turnStates["old-turn"] != domain.TurnStateFailed ||
		turnStates["new-turn"] != domain.TurnStateRunning {
		t.Fatalf("turn states = %#v", turnStates)
	}
	activityStates := make(map[string]domain.ActivityStatus, len(snapshot.Activities))
	for _, activity := range snapshot.Activities {
		activityStates[activity.ID] = activity.Status
	}
	for _, id := range []string{"old-approval", "old-input"} {
		if activityStates[id] != domain.ActivityStatusFailed {
			t.Errorf("%s status = %q, want failed", id, activityStates[id])
		}
	}
	for _, id := range []string{"new-approval", "new-input"} {
		if activityStates[id] != domain.ActivityStatusPending {
			t.Errorf("%s status = %q, want pending", id, activityStates[id])
		}
	}
}

func TestAppendUserMessagePersistsContinuation(t *testing.T) {
	s, sessionID, conversationID := conversationFixture(t)
	ctx := context.Background()

	if created, err := s.AppendUserMessage(ctx, conversationID, sessionID, "gen-1", domain.ConversationMessage{
		ID: "asked", Text: "write the migration", Origin: domain.MessageOriginHuman,
	}, "turn-asked", histClock.Add(time.Minute)); err != nil || !created {
		t.Fatalf("append question: created=%v err=%v", created, err)
	}
	if created, err := s.AppendUserMessage(ctx, conversationID, sessionID, "gen-1", domain.ConversationMessage{
		ID: "continued", Text: "Continue from where you stopped.", Origin: domain.MessageOriginHuman, Continuation: true,
	}, "turn-continued", histClock.Add(2*time.Minute)); err != nil || !created {
		t.Fatalf("append continuation: created=%v err=%v", created, err)
	}

	snapshot, err := s.LoadConversationSnapshot(ctx, conversationID)
	if err != nil {
		t.Fatalf("load conversation snapshot: %v", err)
	}
	continuation := map[string]bool{}
	for _, message := range snapshot.Messages {
		continuation[message.ID] = message.Continuation
	}
	if continuation["asked"] || !continuation["continued"] {
		t.Fatalf("continuation by message = %v, want only the continue marked", continuation)
	}
}
