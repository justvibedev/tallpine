package store_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/domain"
)

func TestCDCTriggersPopulateChangeLog(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	seedProject(t, s, "mer")

	r, _ := s.CreateSession(ctx, sampleRecord("mer"))
	// a real state change logs; a metadata-only change does not (WHEN guard).
	r.Activity.State = domain.ActivityIdle
	_ = s.UpdateSession(ctx, r)
	r.Metadata.Prompt = "only metadata changed"
	_ = s.UpdateSession(ctx, r)
	// a PR insert logs too.
	_ = s.WritePR(ctx, domain.PullRequest{URL: "pr1", SessionID: r.ID, UpdatedAt: r.UpdatedAt}, nil, nil)

	evs, err := s.EventsAfter(ctx, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	var types []string
	for _, e := range evs {
		if e.ProjectID != "mer" {
			t.Fatalf("event project = %s, want mer", e.ProjectID)
		}
		types = append(types, string(e.Type))
	}
	want := []string{"session_created", "session_updated", "pr_created"}
	if len(types) != 3 || types[0] != want[0] || types[1] != want[1] || types[2] != want[2] {
		t.Fatalf("change_log event types = %v, want %v (metadata-only update suppressed)", types, want)
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(evs[0].Payload), &payload); err != nil {
		t.Fatalf("session payload JSON: %v", err)
	}
	if _, ok := payload["isTerminated"].(bool); !ok {
		t.Fatalf("isTerminated payload type = %T, want bool", payload["isTerminated"])
	}
	maxSeq, _ := s.LatestSeq(ctx)
	if maxSeq != int64(len(evs)) {
		t.Fatalf("max seq = %d, want %d", maxSeq, len(evs))
	}
}

func TestSetSessionPreviewURLBumpsRevisionAndFiresCDCOnSameURL(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	seedProject(t, s, "mer")
	r, _ := s.CreateSession(ctx, sampleRecord("mer"))

	base, _ := s.LatestSeq(ctx)
	now := time.Now().UTC()
	for i := 0; i < 2; i++ {
		ok, err := s.SetSessionPreviewURL(ctx, r.ID, "http://localhost:5173/", now.Add(time.Duration(i)*time.Second))
		if err != nil || !ok {
			t.Fatalf("set preview url (call %d): ok=%v err=%v", i, ok, err)
		}
	}

	got, found, err := s.GetSession(ctx, r.ID)
	if err != nil || !found {
		t.Fatalf("get session: found=%v err=%v", found, err)
	}
	if got.Metadata.PreviewURL != "http://localhost:5173/" {
		t.Fatalf("preview url = %q, want persisted target", got.Metadata.PreviewURL)
	}
	if got.Metadata.PreviewRevision != 2 {
		t.Fatalf("preview revision = %d, want 2 after two sets", got.Metadata.PreviewRevision)
	}

	// Both sets fire session_updated even though the URL never changed — the
	// revision bump is what trips the trigger, so a same-URL `tallpine preview` re-run
	// still reaches the browser panel.
	evs, err := s.EventsAfter(ctx, base, 100)
	if err != nil {
		t.Fatal(err)
	}
	updates := 0
	for _, e := range evs {
		if string(e.Type) == "session_updated" {
			updates++
		}
	}
	if updates != 2 {
		t.Fatalf("session_updated events = %d, want 2 (one per same-URL set)", updates)
	}
}

func TestRenameSessionFiresCDCEvent(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	seedProject(t, s, "mer")
	r, _ := s.CreateSession(ctx, sampleRecord("mer"))

	base, _ := s.LatestSeq(ctx)
	renamedAt := r.UpdatedAt.Add(time.Minute)
	if ok, err := s.RenameSession(ctx, r.ID, "Fix flaky tests", renamedAt); err != nil || !ok {
		t.Fatalf("rename: ok=%v err=%v", ok, err)
	}

	// A rename must reach the live SSE stream: display_name is in the
	// sessions_cdc_update WHEN guard, so the rename writes exactly one
	// session_updated row. The event is an invalidation-only nudge (renderer
	// consumers refetch the workspace and read the new name from durable
	// state), so we assert the fan-out fired, not the payload contents — the
	// payload carries the shared {id,activity,isTerminated,preview*} shape
	// common to every session_updated emitter.
	evs, err := s.EventsAfter(ctx, base, 100)
	if err != nil {
		t.Fatal(err)
	}
	var payloads []json.RawMessage
	for _, e := range evs {
		if string(e.Type) == "session_updated" {
			payloads = append(payloads, e.Payload)
		}
	}
	if len(payloads) != 1 {
		t.Fatalf("session_updated events = %d, want 1 after rename", len(payloads))
	}
	var payload map[string]any
	if err := json.Unmarshal(payloads[0], &payload); err != nil {
		t.Fatalf("session_updated payload JSON: %v", err)
	}
	if payload["id"] != string(r.ID) {
		t.Fatalf("payload id = %v, want %q", payload["id"], r.ID)
	}
	if _, carried := payload["displayName"]; carried {
		t.Fatalf("session_updated must stay invalidation-only; payload should not carry displayName: %v", payload)
	}
}

func TestSessionPinFiresCDCEvent(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	seedProject(t, s, "mer")
	r, _ := s.CreateSession(ctx, sampleRecord("mer"))

	base, _ := s.LatestSeq(ctx)
	pinnedAt := r.UpdatedAt.Add(time.Minute)
	if ok, err := s.SetSessionPinned(ctx, r.ID, true, &pinnedAt, pinnedAt); err != nil || !ok {
		t.Fatalf("pin: ok=%v err=%v", ok, err)
	}

	evs, err := s.EventsAfter(ctx, base, 100)
	if err != nil {
		t.Fatal(err)
	}
	var payloads []json.RawMessage
	for _, e := range evs {
		if string(e.Type) == "session_updated" {
			payloads = append(payloads, e.Payload)
		}
	}
	if len(payloads) != 1 {
		t.Fatalf("session_updated events = %d, want 1 after pin", len(payloads))
	}
	var payload map[string]any
	if err := json.Unmarshal(payloads[0], &payload); err != nil {
		t.Fatalf("session_updated payload JSON: %v", err)
	}
	if payload["id"] != string(r.ID) {
		t.Fatalf("payload id = %v, want %q", payload["id"], r.ID)
	}
	if isPinned, ok := payload["isPinned"].(bool); !ok || !isPinned {
		t.Fatalf("payload isPinned = %v, want true", payload["isPinned"])
	}
}
