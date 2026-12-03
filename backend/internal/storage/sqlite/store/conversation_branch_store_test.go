package store_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/storage/sqlite"
	"tallpine.eu/tallpine/backend/internal/storage/sqlite/store"
)

var testNow = time.Date(2026, 8, 9, 12, 0, 0, 0, time.UTC)

func seededChatConversation(t *testing.T) (*sqlite.Store, domain.SessionRecord, domain.ConversationRecord) {
	t.Helper()
	ctx := context.Background()
	s := newTestStore(t)
	seedProject(t, s, "branches")

	rec := sampleRecord("branches")
	rec.Mode = domain.SessionModeChat
	rec.Metadata.ProviderConversationID = "thread-root"
	rec.Metadata.ControllerGeneration = "generation-root"
	session, err := s.CreateSession(ctx, rec)
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	conversation, err := s.CreateConversation(
		ctx, "conversation-branches", domain.ConversationScopeSession,
		"branches", session.ID, testNow,
	)
	if err != nil {
		t.Fatalf("CreateConversation: %v", err)
	}
	return s, session, conversation
}

func seedBranchTurns(t *testing.T, s *sqlite.Store, session domain.SessionRecord, conversation domain.ConversationRecord) {
	t.Helper()
	ctx := context.Background()
	created, err := s.AppendUserMessage(ctx, conversation.ID, session.ID, "generation-root", domain.ConversationMessage{
		ID: "message-1", Origin: domain.MessageOriginHuman, Text: "first prompt",
		ClientMessageID: "client-1", DeliveryContentJSON: `[{"type":"text","text":"first prompt"}]`,
	}, "turn-1", testNow)
	if err != nil || !created {
		t.Fatalf("AppendUserMessage turn-1: created=%v err=%v", created, err)
	}
	if err := s.BindTurnToProvider(ctx, "turn-1", "provider-turn-1", testNow); err != nil {
		t.Fatalf("BindTurnToProvider turn-1: %v", err)
	}
	if err := s.SettleAssistantMessage(ctx, conversation.ID, "assistant-1", "provider-turn-1", "first answer", "message-assistant-1", testNow); err != nil {
		t.Fatalf("SettleAssistantMessage turn-1: %v", err)
	}
	created, err = s.AppendUserMessage(ctx, conversation.ID, session.ID, "generation-root", domain.ConversationMessage{
		ID: "message-2", Origin: domain.MessageOriginHuman, Text: "second prompt",
		ClientMessageID: "client-2", DeliveryContentJSON: `[{"type":"text","text":"second prompt"},{"type":"image","url":"data:image/png;base64,AA=="}]`,
	}, "turn-2", testNow.Add(time.Minute))
	if err != nil || !created {
		t.Fatalf("AppendUserMessage turn-2: created=%v err=%v", created, err)
	}
}

func TestConversationBranchRootAndEditAnchorPersist(t *testing.T) {
	ctx := context.Background()
	s, session, conversation := seededChatConversation(t)
	if conversation.ActiveBranchID != conversation.ID+":root" {
		t.Fatalf("active branch = %q, want root", conversation.ActiveBranchID)
	}

	root, err := s.ConversationBranch(ctx, conversation.ID, conversation.ActiveBranchID)
	if err != nil {
		t.Fatalf("ConversationBranch: %v", err)
	}
	if !root.Active || root.SessionID != session.ID || root.ProviderConversationID != "thread-root" {
		t.Fatalf("root branch = %+v", root)
	}

	seedBranchTurns(t, s, session, conversation)
	page, err := s.LoadConversationSnapshotPage(ctx, conversation.ID, 0, 1)
	if err != nil {
		t.Fatalf("LoadConversationSnapshotPage: %v", err)
	}
	if !page.HasMoreBefore || page.NativeForkAvailableAfterSequence != 1 {
		t.Fatalf("bounded page native fork threshold = %d hasMore=%v, want 1/true",
			page.NativeForkAvailableAfterSequence, page.HasMoreBefore)
	}
	anchor, err := s.ConversationEditAnchor(ctx, conversation.ID, "turn-2")
	if err != nil {
		t.Fatalf("ConversationEditAnchor: %v", err)
	}
	if anchor.ConversationID != conversation.ID || anchor.SourceBranchID != conversation.ActiveBranchID ||
		anchor.ReplacedTurnID != "turn-2" || anchor.PreviousProviderTurnID != "provider-turn-1" ||
		anchor.ForkAfterSequence != 2 {
		t.Fatalf("edit anchor = %+v", anchor)
	}
	wantDelivery := `[{"type":"text","text":"second prompt"},{"type":"image","url":"data:image/png;base64,AA=="}]`
	if anchor.OriginalDeliveryContentJSON != wantDelivery {
		t.Fatalf("delivery content = %q, want %q", anchor.OriginalDeliveryContentJSON, wantDelivery)
	}

	first, err := s.ConversationEditAnchor(ctx, conversation.ID, "turn-1")
	if err != nil {
		t.Fatalf("ConversationEditAnchor first prompt: %v", err)
	}
	if first.PreviousProviderTurnID != "" || first.ForkAfterSequence != 0 {
		t.Fatalf("first prompt anchor = %+v", first)
	}
}

func TestConversationBranchZeroStrategyPersistsAsNative(t *testing.T) {
	ctx := context.Background()
	s, _, conversation := seededChatConversation(t)
	root, err := s.ConversationBranch(ctx, conversation.ID, conversation.ActiveBranchID)
	if err != nil {
		t.Fatalf("ConversationBranch root: %v", err)
	}
	if root.Strategy != domain.ConversationBranchStrategyNative {
		t.Fatalf("root strategy = %q, want native", root.Strategy)
	}
	child := domain.ConversationBranch{
		ID:                     "branch-zero-strategy",
		ConversationID:         conversation.ID,
		ProviderConversationID: "thread-zero-strategy",
		ParentBranchID:         conversation.ActiveBranchID,
	}
	if err := s.CreateConversationBranch(ctx, child, testNow.Add(time.Minute)); err != nil {
		t.Fatalf("CreateConversationBranch: %v", err)
	}
	got, err := s.ConversationBranch(ctx, conversation.ID, child.ID)
	if err != nil {
		t.Fatalf("ConversationBranch child: %v", err)
	}
	if got.Strategy != domain.ConversationBranchStrategyNative {
		t.Fatalf("child strategy = %q, want native", got.Strategy)
	}
}

func TestConversationBranchPreservesEmptyLegacyProviderScope(t *testing.T) {
	ctx := context.Background()
	s, session, conversation := seededChatConversation(t)
	legacy := domain.ConversationBranch{
		ID: "legacy-root", ConversationID: conversation.ID, SessionID: session.ID,
		ProviderConversationID: "legacy-thread", CreatedAt: testNow,
	}
	if err := s.CreateConversationBranch(ctx, legacy, testNow); err != nil {
		t.Fatalf("CreateConversationBranch legacy root: %v", err)
	}
	got, err := s.ConversationBranch(ctx, conversation.ID, legacy.ID)
	if err != nil {
		t.Fatalf("ConversationBranch legacy root: %v", err)
	}
	if got.ProviderScopeID != "" {
		t.Fatalf("legacy provider scope = %q, want empty compatibility namespace", got.ProviderScopeID)
	}
}

func TestConversationBranchInheritsNearestExplicitProviderScope(t *testing.T) {
	ctx := context.Background()
	s, session, conversation := seededChatConversation(t)
	seedBranchTurns(t, s, session, conversation)
	approximate := domain.ConversationBranch{
		ID:                     "branch-approximate",
		ConversationID:         conversation.ID,
		SessionID:              session.ID,
		ProviderConversationID: "thread-approximate",
		ParentBranchID:         conversation.ActiveBranchID,
		ReplacedTurnID:         "turn-2",
		ForkAfterSequence:      2,
		ProviderScopeID:        "scope-approximate",
	}
	if err := s.CreateConversationBranch(ctx, approximate, testNow.Add(time.Minute)); err != nil {
		t.Fatalf("CreateConversationBranch approximate: %v", err)
	}
	nested := domain.ConversationBranch{
		ID:                     "branch-native-under-approximate",
		ConversationID:         conversation.ID,
		SessionID:              session.ID,
		ProviderConversationID: "thread-native-under-approximate",
		ParentBranchID:         approximate.ID,
		ReplacedTurnID:         "turn-2",
		ForkAfterSequence:      2,
	}
	if err := s.CreateConversationBranch(ctx, nested, testNow.Add(2*time.Minute)); err != nil {
		t.Fatalf("CreateConversationBranch nested: %v", err)
	}

	got, err := s.ConversationBranch(ctx, conversation.ID, nested.ID)
	if err != nil {
		t.Fatalf("ConversationBranch nested: %v", err)
	}
	if got.ProviderScopeID != approximate.ProviderScopeID {
		t.Fatalf("nested provider scope = %q, want inherited %q", got.ProviderScopeID, approximate.ProviderScopeID)
	}
	if got.ProviderBindingID != conversation.ActiveBranchID {
		t.Fatalf("nested provider binding = %q, want root %q", got.ProviderBindingID, conversation.ActiveBranchID)
	}
}

func TestConversationEditAnchorSeparatesBindingReplayFloorFromOpaqueScope(t *testing.T) {
	ctx := context.Background()
	s, session, conversation := seededChatConversation(t)
	seedBranchTurns(t, s, session, conversation)
	approximate := domain.ConversationBranch{
		ID:                     "branch-approximate-anchor",
		ConversationID:         conversation.ID,
		SessionID:              session.ID,
		ProviderConversationID: "thread-approximate-anchor",
		ParentBranchID:         conversation.ActiveBranchID,
		ReplacedTurnID:         "turn-2",
		ForkAfterSequence:      2,
		ProviderScopeID:        "scope-approximate-anchor",
	}
	if err := s.CreateConversationBranch(ctx, approximate, testNow.Add(time.Minute)); err != nil {
		t.Fatalf("CreateConversationBranch: %v", err)
	}
	activateTestBranch(t, s, session, conversation, approximate.ID, approximate.ProviderConversationID, "generation-approximate")
	appendBranchPrompt(t, s, session, conversation, "generation-approximate", "b-edited", "B edited")
	if err := s.BindTurnToProvider(ctx, "turn-b-edited", "provider-turn-b-edited", testNow); err != nil {
		t.Fatalf("BindTurnToProvider edited B: %v", err)
	}
	appendBranchPrompt(t, s, session, conversation, "generation-approximate", "c", "C")

	editedAnchor, err := s.ConversationEditAnchor(ctx, conversation.ID, "turn-b-edited")
	if err != nil {
		t.Fatalf("ConversationEditAnchor edited B: %v", err)
	}
	if editedAnchor.PreviousProviderTurnID != "" {
		t.Fatalf("edited-B previous provider turn = %q, want none from before fresh scope", editedAnchor.PreviousProviderTurnID)
	}
	if editedAnchor.ReplayFloorSequence != 0 {
		t.Fatalf("edited-B replay floor = %d, want root binding floor 0", editedAnchor.ReplayFloorSequence)
	}
	laterAnchor, err := s.ConversationEditAnchor(ctx, conversation.ID, "turn-c")
	if err != nil {
		t.Fatalf("ConversationEditAnchor C: %v", err)
	}
	if laterAnchor.PreviousProviderTurnID != "provider-turn-b-edited" {
		t.Fatalf("C previous provider turn = %q, want provider-turn-b-edited", laterAnchor.PreviousProviderTurnID)
	}
	if laterAnchor.ReplayFloorSequence != 0 {
		t.Fatalf("C replay floor = %d, want root binding floor 0", laterAnchor.ReplayFloorSequence)
	}
}

func TestConversationBranchRootLearnsFreshProviderConversationID(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	seedProject(t, s, "fresh-branch")
	rec := sampleRecord("fresh-branch")
	rec.Mode = domain.SessionModeChat
	session, err := s.CreateSession(ctx, rec)
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	conversation, err := s.CreateConversation(ctx, "fresh-conversation", domain.ConversationScopeSession,
		"fresh-branch", session.ID, testNow)
	if err != nil {
		t.Fatalf("CreateConversation: %v", err)
	}

	session.Metadata.ProviderConversationID = "thread-created-after-conversation"
	session.Metadata.ControllerGeneration = "generation-fresh"
	if err := s.UpdateSession(ctx, session); err != nil {
		t.Fatalf("UpdateSession controller result: %v", err)
	}
	root, err := s.ConversationBranch(ctx, conversation.ID, conversation.ActiveBranchID)
	if err != nil {
		t.Fatalf("ConversationBranch: %v", err)
	}
	if root.ProviderConversationID != session.Metadata.ProviderConversationID {
		t.Fatalf("root provider conversation = %q, want %q",
			root.ProviderConversationID, session.Metadata.ProviderConversationID)
	}
}

func TestActivateConversationBranchMovesProviderAndGenerationTogether(t *testing.T) {
	ctx := context.Background()
	s, session, conversation := seededChatConversation(t)
	seedBranchTurns(t, s, session, conversation)
	branch := domain.ConversationBranch{
		ID:                     "branch-child",
		ConversationID:         conversation.ID,
		ProviderConversationID: "thread-child",
		ParentBranchID:         conversation.ActiveBranchID,
		ForkAfterTurnID:        "turn-1",
		ReplacedTurnID:         "turn-2",
		ForkAfterSequence:      2,
	}
	if err := s.CreateConversationBranch(ctx, branch, testNow); err != nil {
		t.Fatalf("CreateConversationBranch: %v", err)
	}
	if err := s.ActivateConversationBranch(ctx, session.ID, conversation.ID, branch.ID, "thread-child", "generation-child", testNow); err != nil {
		t.Fatalf("ActivateConversationBranch: %v", err)
	}
	got, found, err := s.GetSession(ctx, session.ID)
	if err != nil || !found {
		t.Fatalf("GetSession: found=%v err=%v", found, err)
	}
	if got.Metadata.ProviderConversationID != "thread-child" || got.Metadata.ControllerGeneration != "generation-child" {
		t.Fatalf("session controller metadata = %+v", got.Metadata)
	}
	branches, err := s.ConversationBranches(ctx, conversation.ID)
	if err != nil {
		t.Fatalf("ConversationBranches: %v", err)
	}
	if len(branches) != 2 {
		t.Fatalf("branches = %+v", branches)
	}
	byID := map[string]domain.ConversationBranch{}
	for _, gotBranch := range branches {
		byID[gotBranch.ID] = gotBranch
	}
	if byID[conversation.ActiveBranchID].Active || !byID[branch.ID].Active || byID[branch.ID].SessionID != session.ID {
		t.Fatalf("branches = %+v", branches)
	}

	created, err := s.AppendUserMessage(ctx, conversation.ID, session.ID, "generation-child", domain.ConversationMessage{
		ID: "message-replacement", Origin: domain.MessageOriginHuman, Text: "edited second prompt",
		ClientMessageID: "client-replacement",
	}, "turn-replacement", testNow.Add(2*time.Minute))
	if err != nil || !created {
		t.Fatalf("AppendUserMessage replacement: created=%v err=%v", created, err)
	}
	if err := s.UpdateConversationBranchReplacement(ctx, branch.ID, "turn-replacement"); err != nil {
		t.Fatalf("UpdateConversationBranchReplacement: %v", err)
	}
	child, err := s.ConversationBranch(ctx, conversation.ID, branch.ID)
	if err != nil || child.ReplacementTurnID != "turn-replacement" {
		t.Fatalf("child branch = %+v err=%v", child, err)
	}
}

func TestBranchActivationScopesNativeHistoryFacts(t *testing.T) {
	for _, nativeID := range []string{"thread-root", "thread-child"} {
		t.Run(nativeID, func(t *testing.T) {
			ctx := context.Background()
			s, session, conversation := seededChatConversation(t)
			session.Metadata.AgentSessionID = "thread-root"
			session.Metadata.LatestUserPrompt = "continue"
			session.Metadata.LatestUserPromptAt = testNow
			session.Metadata.LatestAssistantUpdate = "old answer"
			session.Metadata.LatestAssistantUpdateAt = testNow
			session.Metadata.NativeTranscriptPath = "/old/transcript.jsonl"
			if err := s.UpdateSession(ctx, session); err != nil {
				t.Fatal(err)
			}
			branch := domain.ConversationBranch{
				ID: "child", ConversationID: conversation.ID, ParentBranchID: conversation.ActiveBranchID,
				ProviderConversationID: nativeID,
			}
			if err := s.CreateAndActivateConversationBranch(ctx, session.ID, branch, "child-generation", testNow.Add(time.Minute)); err != nil {
				t.Fatal(err)
			}
			got, found, err := s.GetSession(ctx, session.ID)
			if err != nil || !found {
				t.Fatalf("GetSession: found=%v err=%v", found, err)
			}
			meta := got.Metadata
			if meta.AgentSessionID != nativeID || meta.ProviderConversationID != nativeID || meta.ControllerGeneration != "child-generation" {
				t.Fatalf("native owner not moved with branch: %+v", meta)
			}
			if nativeID == "thread-root" {
				if meta.LatestUserPrompt != "continue" || !meta.LatestUserPromptAt.Equal(testNow) ||
					meta.LatestAssistantUpdate != "old answer" || !meta.LatestAssistantUpdateAt.Equal(testNow) ||
					meta.NativeTranscriptPath != "/old/transcript.jsonl" {
					t.Fatalf("same native owner lost checkpoint: %+v", meta)
				}
			} else if meta.LatestUserPrompt != "" || !meta.LatestUserPromptAt.Equal(testNow) ||
				meta.LatestAssistantUpdate != "" || !meta.LatestAssistantUpdateAt.IsZero() || meta.NativeTranscriptPath != "" {
				t.Fatalf("new native owner inherited checkpoint or lost last human activity time: %+v", meta)
			}
		})
	}
}

func TestActivateConversationBranchRollsBackWhenSessionCannotMove(t *testing.T) {
	ctx := context.Background()
	s, session, conversation := seededChatConversation(t)
	seedBranchTurns(t, s, session, conversation)
	branch := domain.ConversationBranch{
		ID: "branch-child", ConversationID: conversation.ID,
		ProviderConversationID: "thread-child", ParentBranchID: conversation.ActiveBranchID,
		ForkAfterTurnID: "turn-1", ReplacedTurnID: "turn-2", ForkAfterSequence: 2,
	}
	if err := s.CreateConversationBranch(ctx, branch, testNow); err != nil {
		t.Fatalf("CreateConversationBranch: %v", err)
	}
	session.IsTerminated = true
	if err := s.UpdateSession(ctx, session); err != nil {
		t.Fatalf("terminate session: %v", err)
	}
	if err := s.ActivateConversationBranch(ctx, session.ID, conversation.ID, branch.ID, "thread-child", "generation-child", testNow); err == nil {
		t.Fatal("ActivateConversationBranch succeeded for a terminated session")
	}
	root, err := s.ConversationBranch(ctx, conversation.ID, conversation.ActiveBranchID)
	if err != nil || !root.Active {
		t.Fatalf("root after refused activation = %+v err=%v", root, err)
	}
	child, err := s.ConversationBranch(ctx, conversation.ID, branch.ID)
	if err != nil || child.Active {
		t.Fatalf("child after refused activation = %+v err=%v", child, err)
	}
}

func TestConversationBranchRejectsCrossConversationReferences(t *testing.T) {
	ctx := context.Background()
	s, session, conversation := seededChatConversation(t)
	seedBranchTurns(t, s, session, conversation)

	otherRecord := sampleRecord("branches")
	otherRecord.Mode = domain.SessionModeChat
	otherRecord.Metadata.ProviderConversationID = "thread-other"
	otherSession, err := s.CreateSession(ctx, otherRecord)
	if err != nil {
		t.Fatalf("CreateSession other: %v", err)
	}
	otherConversation, err := s.CreateConversation(ctx, "conversation-other", domain.ConversationScopeSession,
		"branches", otherSession.ID, testNow)
	if err != nil {
		t.Fatalf("CreateConversation other: %v", err)
	}
	created, err := s.AppendUserMessage(ctx, otherConversation.ID, otherSession.ID, "generation-other",
		domain.ConversationMessage{ID: "message-other", Origin: domain.MessageOriginHuman, Text: "other"},
		"turn-other", testNow)
	if err != nil || !created {
		t.Fatalf("AppendUserMessage other: created=%v err=%v", created, err)
	}

	for _, tc := range []struct {
		name   string
		branch domain.ConversationBranch
	}{
		{
			name: "parent",
			branch: domain.ConversationBranch{
				ID: "branch-wrong-parent", ConversationID: conversation.ID,
				ProviderConversationID: "thread-wrong-parent", ParentBranchID: otherConversation.ActiveBranchID,
			},
		},
		{
			name: "fork turn",
			branch: domain.ConversationBranch{
				ID: "branch-wrong-fork", ConversationID: conversation.ID,
				ProviderConversationID: "thread-wrong-fork", ParentBranchID: conversation.ActiveBranchID,
				ForkAfterTurnID: "turn-other", ReplacedTurnID: "turn-2",
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := s.CreateConversationBranch(ctx, tc.branch, testNow); err == nil {
				t.Fatalf("CreateConversationBranch accepted cross-conversation %s", tc.name)
			}
		})
	}

	valid := domain.ConversationBranch{
		ID: "branch-valid", ConversationID: conversation.ID,
		ProviderConversationID: "thread-valid", ParentBranchID: conversation.ActiveBranchID,
		ForkAfterTurnID: "turn-1", ReplacedTurnID: "turn-2", ForkAfterSequence: 2,
	}
	if err := s.CreateConversationBranch(ctx, valid, testNow); err != nil {
		t.Fatalf("CreateConversationBranch valid: %v", err)
	}
	if err := s.UpdateConversationBranchReplacement(ctx, valid.ID, "turn-other"); err == nil {
		t.Fatal("UpdateConversationBranchReplacement accepted a turn from another conversation")
	}
	got, err := s.ConversationBranch(ctx, conversation.ID, valid.ID)
	if err != nil || got.ReplacementTurnID != "" {
		t.Fatalf("branch after refused replacement = %+v err=%v", got, err)
	}
}

func TestConversationEditAnchorRejectsMissingOrNonHumanTurn(t *testing.T) {
	ctx := context.Background()
	s, _, conversation := seededChatConversation(t)
	if _, err := s.ConversationEditAnchor(ctx, conversation.ID, "missing"); !errors.Is(err, store.ErrConversationTurnNotFound) {
		t.Fatalf("missing edit anchor error = %v", err)
	}
}

func TestEditDeliveryReservationHasOneConcurrentWinner(t *testing.T) {
	ctx := context.Background()
	s, _, conversation := seededChatConversation(t)
	const workers = 8
	created := make(chan bool, workers)
	errs := make(chan error, workers)
	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, won, err := s.ReserveEditDelivery(
				ctx, conversation.ID, "edit-concurrent", `{"sourceTurnId":"turn-1","text":"edited"}`, testNow)
			created <- won
			errs <- err
		}()
	}
	wg.Wait()
	close(created)
	close(errs)
	winners := 0
	for err := range errs {
		if err != nil {
			t.Fatalf("ReserveEditDelivery: %v", err)
		}
	}
	for won := range created {
		if won {
			winners++
		}
	}
	if winners != 1 {
		t.Fatalf("reservation winners = %d, want exactly one", winners)
	}
}

func TestBeginEditProviderWorkUsesCurrentConversationOwner(t *testing.T) {
	for _, tt := range []struct {
		name       string
		scope      domain.ConversationScope
		rebind     bool
		stale      bool
		mode       domain.SessionMode
		terminated bool
		wantErr    bool
	}{
		{name: "worker", scope: domain.ConversationScopeSession, mode: domain.SessionModeChat},
		{name: "orchestrator", scope: domain.ConversationScopeProject, mode: domain.SessionModeChat},
		{name: "rebound orchestrator", scope: domain.ConversationScopeProject, rebind: true, mode: domain.SessionModeChat},
		{name: "previous orchestrator", scope: domain.ConversationScopeProject, rebind: true, stale: true, mode: domain.SessionModeChat, wantErr: true},
		{name: "stale generation", scope: domain.ConversationScopeSession, stale: true, mode: domain.SessionModeChat, wantErr: true},
		{name: "terminal owner", scope: domain.ConversationScopeProject, mode: domain.SessionModeTUI, wantErr: true},
		{name: "terminated owner", scope: domain.ConversationScopeProject, mode: domain.SessionModeChat, terminated: true, wantErr: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			s := newTestStore(t)
			seedProject(t, s, "edit-owner")
			rec := sampleRecord("edit-owner")
			rec.Mode = tt.mode
			rec.Metadata.ControllerGeneration = "generation-source"
			source, err := s.CreateSession(ctx, rec)
			if err != nil {
				t.Fatal(err)
			}
			conversation, err := s.CreateConversation(ctx, "edit-owner-conversation", tt.scope, source.ProjectID, source.ID, testNow)
			if err != nil {
				t.Fatal(err)
			}
			owner := source
			if tt.rebind {
				rec.Metadata.ControllerGeneration = "generation-target"
				owner, err = s.CreateSession(ctx, rec)
				if err != nil {
					t.Fatal(err)
				}
				rebound, err := s.CreateConversation(ctx, "unused", tt.scope, owner.ProjectID, owner.ID, testNow.Add(time.Minute))
				if err != nil || rebound.ID != conversation.ID {
					t.Fatalf("rebind: conversation=%+v err=%v", rebound, err)
				}
			}
			owner.Mode, owner.IsTerminated = tt.mode, tt.terminated
			if err := s.UpdateSession(ctx, owner); err != nil {
				t.Fatal(err)
			}
			if _, won, err := s.ReserveEditDelivery(ctx, conversation.ID, "edit-client", "{}", testNow); err != nil || !won {
				t.Fatalf("reserve: won=%v err=%v", won, err)
			}
			generation := owner.Metadata.ControllerGeneration
			if tt.stale {
				generation = "stale-generation"
				if tt.rebind {
					generation = source.Metadata.ControllerGeneration
				}
			}
			err = s.BeginEditProviderWork(ctx, conversation.ID, "edit-client", generation)
			if (err != nil) != tt.wantErr {
				t.Fatalf("begin provider work: err=%v, wantErr=%v", err, tt.wantErr)
			}
			if !tt.wantErr {
				if err := s.BeginEditProviderWork(ctx, conversation.ID, "edit-client", generation); err == nil {
					t.Fatal("same reservation started provider work twice")
				}
			}
		})
	}
}

func TestCompleteEditDeliveryRollsBackBranchMutationWhenResultCannotSettle(t *testing.T) {
	ctx := context.Background()
	s, session, conversation := seededChatConversation(t)
	seedBranchTurns(t, s, session, conversation)
	child := domain.ConversationBranch{
		ID: "branch-edit-atomic", ConversationID: conversation.ID, SessionID: session.ID,
		ProviderConversationID: "thread-edit-atomic", ParentBranchID: conversation.ActiveBranchID,
		ForkAfterTurnID: "turn-1", ReplacedTurnID: "turn-2", ForkAfterSequence: 2,
	}
	if err := s.CreateConversationBranch(ctx, child, testNow.Add(time.Minute)); err != nil {
		t.Fatalf("CreateConversationBranch: %v", err)
	}
	activateTestBranch(t, s, session, conversation, child.ID, child.ProviderConversationID, "generation-edit")
	appendBranchPrompt(t, s, session, conversation, "generation-edit", "replacement", "edited second prompt")
	turn, err := s.TurnByID(ctx, "turn-replacement")
	if err != nil {
		t.Fatalf("TurnByID: %v", err)
	}
	if _, created, err := s.ReserveEditDelivery(
		ctx, conversation.ID, "edit-atomic", `{"sourceTurnId":"turn-2","text":"edited second prompt"}`, testNow); err != nil || !created {
		t.Fatalf("ReserveEditDelivery: created=%v err=%v", created, err)
	}

	// The branch update executes first inside CompleteEditDelivery. Settling an
	// absent handle then fails, and the transaction must undo that first write.
	err = s.CompleteEditDelivery(ctx, conversation.ID, "missing-edit-handle",
		conversation.ActiveBranchID, child.ID, turn, testNow.Add(2*time.Minute))
	if err == nil {
		t.Fatal("CompleteEditDelivery unexpectedly settled a missing reservation")
	}
	gotBranch, err := s.ConversationBranch(ctx, conversation.ID, child.ID)
	if err != nil {
		t.Fatalf("ConversationBranch after rollback: %v", err)
	}
	if gotBranch.ReplacementTurnID != "" {
		t.Fatalf("branch replacement survived failed transaction: %q", gotBranch.ReplacementTurnID)
	}
	delivery, found, err := s.EditDelivery(ctx, conversation.ID, "edit-atomic")
	if err != nil || !found || delivery.State != domain.ConversationEditReserved {
		t.Fatalf("delivery after rollback = %+v found=%v err=%v, want reserved", delivery, found, err)
	}

	if err := s.CompleteEditDelivery(ctx, conversation.ID, "edit-atomic",
		conversation.ActiveBranchID, child.ID, turn, testNow.Add(3*time.Minute)); err != nil {
		t.Fatalf("CompleteEditDelivery valid: %v", err)
	}
	gotBranch, err = s.ConversationBranch(ctx, conversation.ID, child.ID)
	if err != nil || gotBranch.ReplacementTurnID != turn.ID {
		t.Fatalf("completed branch = %+v err=%v", gotBranch, err)
	}
	delivery, found, err = s.EditDelivery(ctx, conversation.ID, "edit-atomic")
	if err != nil || !found || delivery.State != domain.ConversationEditAccepted || delivery.Turn.ID != turn.ID {
		t.Fatalf("completed delivery = %+v found=%v err=%v", delivery, found, err)
	}
}

func appendBranchPrompt(
	t *testing.T,
	s *sqlite.Store,
	session domain.SessionRecord,
	conversation domain.ConversationRecord,
	generation, suffix, text string,
) {
	t.Helper()
	created, err := s.AppendUserMessage(context.Background(), conversation.ID, session.ID, generation,
		domain.ConversationMessage{
			ID: "message-" + suffix, Origin: domain.MessageOriginHuman, Text: text,
			ClientMessageID: "client-" + suffix,
		}, "turn-"+suffix, testNow)
	if err != nil || !created {
		t.Fatalf("AppendUserMessage %s: created=%v err=%v", suffix, created, err)
	}
}

func activateTestBranch(
	t *testing.T,
	s *sqlite.Store,
	session domain.SessionRecord,
	conversation domain.ConversationRecord,
	branchID, providerID, generation string,
) {
	t.Helper()
	if err := s.ActivateConversationBranch(context.Background(), session.ID, conversation.ID,
		branchID, providerID, generation, testNow); err != nil {
		t.Fatalf("ActivateConversationBranch %s: %v", branchID, err)
	}
}
