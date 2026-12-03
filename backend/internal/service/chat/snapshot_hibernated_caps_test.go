package chat_test

import (
	"context"
	"fmt"
	"log/slog"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
	chatsvc "tallpine.eu/tallpine/backend/internal/service/chat"
)

// A hibernated controller has no live provider to compact or roll back, so every
// snapshot builder withholds those two capabilities while it is hibernated and
// keeps the rest. Clients read capabilities only; the daemon owns this rule.
func TestHibernatedSnapshotsWithholdCompactionAndRollback(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	st := openStore(t)
	now := time.Now().UTC()
	const reviewID = "review-hibernated-caps"
	if err := st.UpsertReview(ctx, domain.Review{ID: reviewID, SessionID: testSession, ProjectID: testProject,
		Harness: domain.ReviewerCodex, InterfaceMode: domain.ReviewerInterfaceChat, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	caps := productionCaps()
	caps[ports.ChatCapabilityCompaction] = true
	caps[ports.ChatCapabilityRollback] = true
	worker, reviewer := newFakeConversation(), newFakeConversation()
	worker.setCapabilities(caps)
	reviewer.setCapabilities(caps)
	ids, started := 0, 0
	svc := chatsvc.New(chatsvc.Options{Store: st, Sessions: st, Reader: fullSnapshotReader(st), PageReader: boundedSnapshotReader(st),
		Log:   slog.New(slog.DiscardHandler),
		NewID: func() string { ids++; return fmt.Sprintf("hibernated-caps-%d", ids) },
		// Start is called worker first, then reviewer (the loop below).
		Drivers: fakeRegistry{driver: fakeDriver{start: func(ports.ChatStartConfig) (ports.ChatConversation, error) {
			started++
			if started > 1 {
				return reviewer, nil
			}
			return worker, nil
		}}}})
	t.Cleanup(func() { svc.StopAll(context.Background()) })
	for _, owner := range []domain.ConversationOwner{domain.SessionConversationOwner(testSession), domain.ReviewConversationOwner(reviewID)} {
		if _, err := svc.Start(ctx, chatsvc.StartConfig{Owner: owner, SessionID: testSession, ProjectID: testProject,
			Harness: domain.HarnessCodex, WorkspacePath: t.TempDir()}); err != nil {
			t.Fatal(err)
		}
	}

	builders := map[string]func() (chatsvc.Snapshot, error){
		"Snapshot":          func() (chatsvc.Snapshot, error) { return svc.Snapshot(ctx, testSession) },
		"SnapshotPage":      func() (chatsvc.Snapshot, error) { return svc.SnapshotPage(ctx, testSession, 0, 10) },
		"SnapshotForReview": func() (chatsvc.Snapshot, error) { return svc.SnapshotForReview(ctx, reviewID) },
	}
	assertCaps := func(phase string, wantState ports.ChatControllerState, wantWithheld bool) {
		t.Helper()
		for name, build := range builders {
			var snapshot chatsvc.Snapshot
			for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(2 * time.Millisecond) {
				var err error
				snapshot, err = build()
				if err == nil && snapshot.Controller == wantState {
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("%s %s: controller = %q, err = %v; want %q", name, phase, snapshot.Controller, err, wantState)
				}
			}
			for _, c := range []ports.ChatCapability{ports.ChatCapabilityCompaction, ports.ChatCapabilityRollback} {
				if snapshot.Capabilities.Has(c) == wantWithheld {
					t.Fatalf("%s %s: capability %s present = %v, want %v", name, phase, c, snapshot.Capabilities.Has(c), !wantWithheld)
				}
			}
			for c := range productionCaps() {
				if !snapshot.Capabilities.Has(c) {
					t.Fatalf("%s %s: capability %s dropped; only compaction and rollback are withheld", name, phase, c)
				}
			}
		}
	}

	assertCaps("ready", ports.ChatControllerReady, false)
	for _, provider := range []*fakeConversation{worker, reviewer} {
		provider.emit(ports.ChatEvent{Kind: ports.ChatEventControllerState, ControllerState: ports.ChatControllerHibernated})
	}
	assertCaps("hibernated", ports.ChatControllerHibernated, true)
	if !worker.Capabilities().Has(ports.ChatCapabilityCompaction) {
		t.Fatal("the provider's own capability set must not be mutated by the snapshot filter")
	}
}
