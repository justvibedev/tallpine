package store_test

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/domain"
)

func TestSessionTerminateOnPRMergePolicyRoundTripAndCDC(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	seedProject(t, s, "mer")
	r, _ := s.CreateSession(ctx, sampleRecord("mer"))

	base, _ := s.LatestSeq(ctx)
	updatedAt := r.UpdatedAt.Add(time.Minute)
	ok, err := s.SetSessionTerminateOnPRMerge(ctx, r.ID, true, updatedAt)
	if err != nil || !ok {
		t.Fatalf("enable terminate-on-merge: ok=%v err=%v", ok, err)
	}
	got, found, err := s.GetSession(ctx, r.ID)
	if err != nil || !found {
		t.Fatalf("get session: found=%v err=%v", found, err)
	}
	if !got.TerminateOnPRMerge || !got.UpdatedAt.Equal(updatedAt) {
		t.Fatalf("policy not persisted: %+v", got)
	}

	evs, err := s.EventsAfter(ctx, base, 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(evs) != 1 || string(evs[0].Type) != "session_updated" {
		t.Fatalf("policy change events = %+v, want one session_updated", evs)
	}
	var payload map[string]any
	if err := json.Unmarshal(evs[0].Payload, &payload); err != nil {
		t.Fatal(err)
	}
	if enabled, ok := payload["terminateOnPrMerge"].(bool); !ok || !enabled {
		t.Fatalf("terminateOnPrMerge payload = %#v, want true", payload["terminateOnPrMerge"])
	}

	ok, err = s.SetSessionTerminateOnPRMerge(ctx, "mer-missing", true, updatedAt)
	if err != nil || ok {
		t.Fatalf("missing policy update: ok=%v err=%v", ok, err)
	}
}

func TestSessionAutoInjectReviewPolicyRoundTripAndCDC(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	seedProject(t, s, "mer")
	r, _ := s.CreateSession(ctx, sampleRecord("mer"))

	base, _ := s.LatestSeq(ctx)
	updatedAt := r.UpdatedAt.Add(time.Minute)
	ok, err := s.SetSessionAutoInjectReview(ctx, r.ID, false, updatedAt)
	if err != nil || !ok {
		t.Fatalf("disable automatic review injection: ok=%v err=%v", ok, err)
	}
	got, found, err := s.GetSession(ctx, r.ID)
	if err != nil || !found {
		t.Fatalf("get session: found=%v err=%v", found, err)
	}
	if got.AutoInjectReview || !got.UpdatedAt.Equal(updatedAt) {
		t.Fatalf("policy not persisted: %+v", got)
	}

	evs, err := s.EventsAfter(ctx, base, 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(evs) != 1 || string(evs[0].Type) != "session_updated" {
		t.Fatalf("policy change events = %+v, want one session_updated", evs)
	}
	var payload map[string]any
	if err := json.Unmarshal(evs[0].Payload, &payload); err != nil {
		t.Fatal(err)
	}
	if enabled, ok := payload["autoInjectReview"].(bool); !ok || enabled {
		t.Fatalf("autoInjectReview payload = %#v, want false", payload["autoInjectReview"])
	}

	ok, err = s.SetSessionAutoInjectReview(ctx, "mer-missing", false, updatedAt)
	if err != nil || ok {
		t.Fatalf("missing policy update: ok=%v err=%v", ok, err)
	}
}

func TestSessionAutoReviewPolicyRoundTripAndCDC(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	seedProject(t, s, "mer")
	r, _ := s.CreateSession(ctx, sampleRecord("mer"))

	base, _ := s.LatestSeq(ctx)
	updatedAt := r.UpdatedAt.Add(time.Minute)
	ok, err := s.SetSessionAutoReview(ctx, r.ID, true, updatedAt)
	if err != nil || !ok {
		t.Fatalf("enable auto review: ok=%v err=%v", ok, err)
	}
	got, found, err := s.GetSession(ctx, r.ID)
	if err != nil || !found {
		t.Fatalf("get session: found=%v err=%v", found, err)
	}
	if !got.AutoReviewEnabled || !got.UpdatedAt.Equal(updatedAt) {
		t.Fatalf("auto review policy not persisted: %+v", got)
	}

	evs, err := s.EventsAfter(ctx, base, 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(evs) != 1 || string(evs[0].Type) != "session_updated" {
		t.Fatalf("auto review policy events = %+v, want one session_updated", evs)
	}
	var payload map[string]any
	if err := json.Unmarshal(evs[0].Payload, &payload); err != nil {
		t.Fatal(err)
	}
	if enabled, ok := payload["autoReviewEnabled"].(bool); !ok || !enabled {
		t.Fatalf("autoReviewEnabled payload = %#v, want true", payload["autoReviewEnabled"])
	}
}

func TestRememberProjectPermissionsPinsExistingSessions(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	seedProject(t, s, "permissions")
	cfg := domain.ProjectConfig{Worker: domain.RoleOverride{AgentConfig: domain.AgentConfig{Permissions: domain.PermissionModeAcceptEdits}}}
	if err := s.UpsertProject(ctx, domain.ProjectRecord{ID: "permissions", Path: "/tmp/permissions", Config: cfg}); err != nil {
		t.Fatal(err)
	}
	var rows []domain.SessionRecord
	for _, tc := range []struct {
		kind  domain.SessionKind
		saved domain.PermissionMode
		want  domain.PermissionMode
	}{{domain.KindWorker, "", domain.PermissionModeAcceptEdits}, {domain.KindOrchestrator, "", domain.PermissionModeDefault}, {domain.KindWorker, domain.PermissionModeAuto, domain.PermissionModeAuto}} {
		rec := sampleRecord("permissions")
		rec.Kind = tc.kind
		rec.Metadata.Permissions = tc.saved
		row, err := s.CreateSession(ctx, rec)
		if err != nil {
			t.Fatal(err)
		}
		row.Mode = domain.NormalizeSessionMode(row.Mode)
		row.ProvisionState = domain.SessionProvisionReady
		row.Metadata.ConversationCheckpointState = domain.ConversationCheckpointEmpty
		row.OutputType = domain.SessionOutputNone
		row.Metadata.Permissions = tc.want
		if tc.saved == "" {
			row.Revision++ // Pinning permissions writes even without changing updated_at.
		}
		rows = append(rows, row)
	}
	if _, ok, err := s.SetProjectPermissions(ctx, "permissions", domain.PermissionModeBypassPermissions); err != nil || !ok {
		t.Fatalf("remember: %v %v", ok, err)
	}
	for _, want := range rows {
		got, ok, err := s.GetSession(ctx, want.ID)
		if err != nil || !ok {
			t.Fatalf("load: %v %v", ok, err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("session mutated beyond permission pin: got %#v want %#v", got, want)
		}
	}
	if _, ok, err := s.SetProjectPermissions(ctx, "permissions", domain.PermissionModeDefault); err != nil || !ok {
		t.Fatalf("second remember: %v %v", ok, err)
	}
	for _, want := range rows {
		got, _, err := s.GetSession(ctx, want.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.Metadata.Permissions != want.Metadata.Permissions {
			t.Fatalf("repinned existing session: %q", got.Metadata.Permissions)
		}
	}
}
