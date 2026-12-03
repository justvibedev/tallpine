package store_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/domain"
)

// Regression: the sessions.harness CHECK must allow the 'fake' harness (added
// in migration 0024) so fake-driven e2e sessions can be created.
func TestSessionCreateAllowsFakeHarness(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	seedProject(t, s, "mer")
	rec := sampleRecord("mer")
	rec.Harness = domain.HarnessFake
	if _, err := s.CreateSession(ctx, rec); err != nil {
		t.Fatalf("create fake-harness session: %v", err)
	}
}

func TestClientRequestSessionBindsOneWorkerAndPreparedPromotionCannotStealKey(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	seedProject(t, s, "mer")
	rec := sampleRecord("mer")
	rec.ClientRequestID, rec.ClientRequestHash = "draft-1", "v1:payload"
	var wg sync.WaitGroup
	var ids [2]domain.SessionID
	var fresh [2]bool
	var errs [2]error
	for i := range ids {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			created, inserted, err := s.CreateClientRequestSession(ctx, rec)
			ids[i], fresh[i], errs[i] = created.ID, inserted, err
		}(i)
	}
	wg.Wait()
	if errs[0] != nil || errs[1] != nil || ids[0] != ids[1] || fresh[0] == fresh[1] {
		t.Fatalf("concurrent create: ids=%v fresh=%v errors=%v", ids, fresh, errs)
	}
	if err := s.CommitClientRequestSession(ctx, ids[0]); err != nil {
		t.Fatal(err)
	}
	bound, found, err := s.GetSessionByClientRequestID(ctx, "draft-1")
	if err != nil || !found || bound.ID != ids[0] || bound.ClientRequestHash != "v1:payload" || !bound.ClientRequestCommitted {
		t.Fatalf("binding = %+v, found=%v, err=%v", bound, found, err)
	}
	prep := sampleRecord("mer")
	prep.IsTaskPreparation = true
	prep, err = s.CreateSession(ctx, prep)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.PromoteTaskPreparation(ctx, prep.ID, rec); err == nil {
		t.Fatal("prepared promotion stole an existing request key")
	}
	still, found, err := s.GetSessionByClientRequestID(ctx, "draft-1")
	if err != nil || !found || still.ID != ids[0] {
		t.Fatalf("binding after rejected promotion = %+v, found=%v, err=%v", still, found, err)
	}
}

func TestClientRequestIdentitySurvivesNormalSessionReads(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	seedProject(t, s, "mer")
	rec := sampleRecord("mer")
	rec.ClientRequestID, rec.ClientRequestHash = "retry-key", "v1:payload"
	created, _, err := s.CreateClientRequestSession(ctx, rec)
	if err != nil {
		t.Fatal(err)
	}
	for _, committed := range []bool{false, true} {
		if committed {
			if err := s.CommitClientRequestSession(ctx, created.ID); err != nil {
				t.Fatal(err)
			}
		}
		got, found, err := s.GetSession(ctx, created.ID)
		if err != nil || !found {
			t.Fatalf("get session: found=%v err=%v", found, err)
		}
		project, err := s.ListSessions(ctx, "mer")
		if err != nil {
			t.Fatal(err)
		}
		all, err := s.ListAllSessions(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if len(project) != 1 || len(all) != 1 {
			t.Fatalf("session counts: project=%d all=%d", len(project), len(all))
		}
		for _, read := range []domain.SessionRecord{got, project[0], all[0]} {
			if read.ID != created.ID || read.ClientRequestID != rec.ClientRequestID ||
				read.ClientRequestHash != rec.ClientRequestHash || read.ClientRequestCommitted != committed {
				t.Fatalf("request identity lost: got %+v, committed=%v", read, committed)
			}
		}
	}
}

func TestSessionCreateAllowsPrimeAgentHarness(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	seedProject(t, s, "mer")
	rec := sampleRecord("mer")
	rec.Harness = domain.AgentHarness("prime-agent")
	if _, err := s.CreateSession(ctx, rec); err != nil {
		t.Fatalf("create prime-agent-harness session: %v", err)
	}
}

func TestSessionCreateAndReadFXHarness(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	seedProject(t, s, "fx-project")
	rec := sampleRecord("fx-project")
	rec.Harness = domain.AgentHarness("fx")
	created, err := s.CreateSession(ctx, rec)
	if err != nil {
		t.Fatalf("create fx session: %v", err)
	}
	got, ok, err := s.GetSession(ctx, created.ID)
	if err != nil || !ok || got.Harness != domain.AgentHarness("fx") {
		t.Fatalf("read fx session = %+v, %v, %v", got, ok, err)
	}
}

func TestSessionRoundTripsOpenCodeHarnessVersions(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	seedProject(t, s, "opencode-project")

	for index, harness := range []domain.AgentHarness{"opencode", "opencode-v2"} {
		rec := sampleRecord("opencode-project")
		rec.Harness = harness
		created, err := s.CreateSession(ctx, rec)
		if err != nil {
			t.Fatalf("create %q session: %v", harness, err)
		}
		got, ok, err := s.GetSession(ctx, created.ID)
		if err != nil || !ok {
			t.Fatalf("read %q session: exists=%v err=%v", harness, ok, err)
		}
		if got.Harness != harness {
			t.Fatalf("session %d harness = %q, want %q", index, got.Harness, harness)
		}
	}
}

// Regression: the sessions.harness CHECK must allow the 'kimchi' harness (added
// in migration 0054) so Kimchi sessions can be created.
func TestSessionCreateAllowsKimchiHarness(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	seedProject(t, s, "mer")
	rec := sampleRecord("mer")
	rec.Harness = domain.AgentHarness("kimchi")
	if _, err := s.CreateSession(ctx, rec); err != nil {
		t.Fatalf("create kimchi-harness session: %v", err)
	}
}

func TestSessionCreateAssignsPerProjectID(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	seedProject(t, s, "mer")
	seedProject(t, s, "tp")

	r1, err := s.CreateSession(ctx, sampleRecord("mer"))
	if err != nil {
		t.Fatal(err)
	}
	r2, _ := s.CreateSession(ctx, sampleRecord("mer"))
	r3, _ := s.CreateSession(ctx, sampleRecord("tp"))
	if r1.ID != "mer-1" || r2.ID != "mer-2" || r3.ID != "tp-1" {
		t.Fatalf("ids = %s, %s, %s; want mer-1, mer-2, tp-1", r1.ID, r2.ID, r3.ID)
	}
	got, ok, err := s.GetSession(ctx, "mer-1")
	if err != nil || !ok {
		t.Fatalf("get: ok=%v err=%v", ok, err)
	}
	if got.Activity.State != domain.ActivityActive || got.IsTerminated ||
		got.Harness != domain.HarnessClaudeCode || got.Metadata.Branch != "feat/x" {
		t.Fatalf("round-trip mismatch: %+v", got)
	}
	if list, _ := s.ListSessions(ctx, "mer"); len(list) != 2 {
		t.Fatalf("list mer = %d, want 2", len(list))
	}
	if all, _ := s.ListAllSessions(ctx); len(all) != 3 {
		t.Fatalf("list all = %d, want 3", len(all))
	}
}

func TestSessionCreateAssignsStandaloneIDsWithoutProject(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()

	first, err := s.CreateSession(ctx, sampleRecord(""))
	if err != nil {
		t.Fatal(err)
	}
	second, err := s.CreateSession(ctx, sampleRecord(""))
	if err != nil {
		t.Fatal(err)
	}
	if first.ID != "standalone-1" || second.ID != "standalone-2" {
		t.Fatalf("standalone ids = %q, %q", first.ID, second.ID)
	}
	if first.ProjectID != "" || !first.IsStandalone() {
		t.Fatalf("standalone project = %q", first.ProjectID)
	}
	conversation, err := s.CreateConversation(
		ctx,
		"conversation-standalone-1",
		domain.ConversationScopeSession,
		"",
		first.ID,
		time.Now().UTC(),
	)
	if err != nil {
		t.Fatalf("create standalone conversation: %v", err)
	}
	if conversation.ProjectID != "" {
		t.Fatalf("standalone conversation project = %q", conversation.ProjectID)
	}
	notification, inserted, err := s.CreateNotification(ctx, domain.NotificationRecord{
		ID:        "notification-standalone-1",
		SessionID: first.ID,
		Type:      domain.NotificationNeedsInput,
		Title:     "Input needed",
		Status:    domain.NotificationUnread,
		CreatedAt: time.Now().UTC(),
	})
	if err != nil || !inserted {
		t.Fatalf("create standalone notification: inserted=%v err=%v", inserted, err)
	}
	if notification.ProjectID != "" {
		t.Fatalf("standalone notification project = %q", notification.ProjectID)
	}
	events, err := s.EventsAfter(ctx, 0, 10)
	if err != nil {
		t.Fatalf("read standalone change log: %v", err)
	}
	if len(events) < 2 {
		t.Fatalf("standalone change log has %d events, want session creates", len(events))
	}
	for _, event := range events {
		if event.ProjectID != "" {
			t.Fatalf("standalone change event project = %q", event.ProjectID)
		}
	}
	rows, err := s.ListSessions(ctx, "")
	if err != nil || len(rows) != 2 {
		t.Fatalf("ListSessions(empty) = %d rows, err=%v", len(rows), err)
	}
}

func TestSessionCreateAvoidsStandaloneProjectCollisionAfterProjectSession(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	seedProject(t, s, "standalone")

	projectSession, err := s.CreateSession(ctx, sampleRecord("standalone"))
	if err != nil {
		t.Fatalf("create project session: %v", err)
	}
	standaloneSession, err := s.CreateSession(ctx, sampleRecord(""))
	if err != nil {
		t.Fatalf("create standalone session: %v", err)
	}
	if projectSession.ID != "standalone-1" {
		t.Fatalf("project session id = %q, want standalone-1", projectSession.ID)
	}
	if standaloneSession.ID != "standalone-2" {
		t.Fatalf("standalone session id = %q, want standalone-2", standaloneSession.ID)
	}
	if standaloneSession.ProjectID != "" || !standaloneSession.IsStandalone() {
		t.Fatalf("standalone project = %q", standaloneSession.ProjectID)
	}
}

func TestSessionCreateAvoidsStandaloneProjectCollisionAfterStandaloneSession(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	seedProject(t, s, "standalone")

	standaloneSession, err := s.CreateSession(ctx, sampleRecord(""))
	if err != nil {
		t.Fatalf("create standalone session: %v", err)
	}
	projectSession, err := s.CreateSession(ctx, sampleRecord("standalone"))
	if err != nil {
		t.Fatalf("create project session: %v", err)
	}
	if standaloneSession.ID != "standalone-1" {
		t.Fatalf("standalone session id = %q, want standalone-1", standaloneSession.ID)
	}
	if projectSession.ID != "standalone-2" {
		t.Fatalf("project session id = %q, want standalone-2", projectSession.ID)
	}
	if projectSession.ProjectID != "standalone" || projectSession.IsStandalone() {
		t.Fatalf("project session project = %q", projectSession.ProjectID)
	}
}

// TestDeleteSessionOnlyRemovesSeedRows covers Bug 4's storage-layer guarantee:
// DeleteSession removes a session row only when the row is still in seed state
// (no workspace, no runtime handle, no agent session id, no prompt, not
// terminated). Rows that already carry spawn output are immutable so the
// no-resurrection guarantee for live sessions still holds.
func TestDeleteSessionOnlyRemovesSeedRows(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	seedProject(t, s, "mer")

	now := time.Now().UTC().Truncate(time.Second)
	seed := domain.SessionRecord{
		ProjectID: "mer",
		Kind:      domain.KindWorker,
		Harness:   domain.HarnessClaudeCode,
		Activity:  domain.Activity{State: domain.ActivityIdle, LastActivityAt: now},
		CreatedAt: now,
		UpdatedAt: now,
	}
	tests := []struct {
		name        string
		record      domain.SessionRecord
		prepare     func(*domain.SessionRecord)
		wantDeleted bool
		wantPresent bool
	}{
		{
			name:        "seed row",
			record:      seed,
			wantDeleted: true,
		},
		{
			name:        "spawn output",
			record:      sampleRecord("mer"),
			wantPresent: true,
		},
		{
			name:   "terminated row",
			record: seed,
			prepare: func(rec *domain.SessionRecord) {
				rec.IsTerminated = true
			},
			wantPresent: true,
		},
		{
			name:   "recorded user interaction",
			record: sampleRecord("mer"),
			prepare: func(rec *domain.SessionRecord) {
				// Keep the legacy seed predicates empty; the durable interaction
				// fact alone is observable progress and must prevent deletion.
				rec.Metadata.WorkspacePath = ""
				rec.Metadata.LatestUserPrompt = "Continue the task."
			},
			wantPresent: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			created, err := s.CreateSession(ctx, tt.record)
			if err != nil {
				t.Fatalf("create session: %v", err)
			}
			if tt.prepare != nil {
				tt.prepare(&created)
				if err := s.UpdateSession(ctx, created); err != nil {
					t.Fatalf("prepare session: %v", err)
				}
			}
			deleted, err := s.DeleteSession(ctx, created.ID)
			if err != nil {
				t.Fatalf("delete session: %v", err)
			}
			if deleted != tt.wantDeleted {
				t.Fatalf("DeleteSession deleted=%v, want %v", deleted, tt.wantDeleted)
			}
			if _, ok, err := s.GetSession(ctx, created.ID); err != nil || ok != tt.wantPresent {
				t.Fatalf("session after DeleteSession: ok=%v err=%v, want present=%v", ok, err, tt.wantPresent)
			}
		})
	}
}

func TestConcurrentSessionCreateAssignsUniqueNums(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	seedProject(t, s, "mer")

	const n = 20
	var wg sync.WaitGroup
	ids := make([]string, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			r, err := s.CreateSession(ctx, sampleRecord("mer"))
			if err != nil {
				t.Errorf("create: %v", err)
				return
			}
			ids[i] = string(r.ID)
		}(i)
	}
	wg.Wait()

	seen := map[string]bool{}
	for _, id := range ids {
		if id == "" || seen[id] {
			t.Fatalf("duplicate or empty id: %q in %v", id, ids)
		}
		seen[id] = true
	}
	if all, _ := s.ListAllSessions(ctx); len(all) != n {
		t.Fatalf("created %d sessions, want %d", len(all), n)
	}
}
