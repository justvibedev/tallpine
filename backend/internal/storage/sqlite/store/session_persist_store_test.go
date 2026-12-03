package store_test

import (
	"context"
	"reflect"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/domain"
)

func TestUpdateSessionPreservesConcurrentProvisionState(t *testing.T) {
	for _, tc := range []struct {
		state domain.SessionProvisionState
		cause string
	}{
		{state: domain.SessionProvisionReady},
		{state: domain.SessionProvisionFailed, cause: "agent start failed"},
	} {
		t.Run(string(tc.state), func(t *testing.T) {
			s := newTestStore(t)
			ctx := context.Background()
			seedProject(t, s, "mer")
			rec := sampleRecord("mer")
			rec.ProvisionState = domain.SessionProvisionProvisioning
			created, err := s.CreateSession(ctx, rec)
			if err != nil {
				t.Fatal(err)
			}
			stale, ok, err := s.GetSession(ctx, created.ID)
			if err != nil || !ok {
				t.Fatalf("get session: %v, %v", ok, err)
			}
			if applied, err := s.SetSessionProvisionState(ctx, created.ID, tc.state, tc.cause, created.UpdatedAt.Add(time.Second)); err != nil || !applied {
				t.Fatalf("publish provision state: %v, %v", applied, err)
			}
			published, ok, err := s.GetSession(ctx, created.ID)
			if err != nil || !ok || published.ProvisionState != tc.state || published.ProvisionError != tc.cause {
				t.Fatalf("published provision state: session=%+v ok=%v err=%v", published, ok, err)
			}
			stale.Metadata.Model = "lifecycle update"
			if err := s.UpdateSession(ctx, stale); err != nil {
				t.Fatal(err)
			}
			got, ok, err := s.GetSession(ctx, created.ID)
			if err != nil || !ok {
				t.Fatalf("get updated session: %v, %v", ok, err)
			}
			if got.Metadata.Model != stale.Metadata.Model || got.ProvisionState != tc.state || got.ProvisionError != tc.cause {
				t.Fatalf("stale lifecycle update overwrote provisioning facts: model=%q state=%q error=%q", got.Metadata.Model, got.ProvisionState, got.ProvisionError)
			}
		})
	}
}

func TestSessionPersistsReviewerHarness(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	seedProject(t, s, "mer")
	rec, err := s.CreateSession(ctx, sampleRecord("mer"))
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := s.SetSessionReviewerConfig(ctx, rec.ID, domain.ReviewerCodex, domain.AgentConfig{}, time.Now().UTC()); err != nil || !ok {
		t.Fatalf("set reviewer config = %v, %v", ok, err)
	}
	got, ok, err := s.GetSession(ctx, rec.ID)
	if err != nil || !ok {
		t.Fatalf("get session = %v, %v", ok, err)
	}
	if got.ReviewerHarness != domain.ReviewerCodex {
		t.Fatalf("reviewer harness = %q, want %q", got.ReviewerHarness, domain.ReviewerCodex)
	}
}

func TestSessionPersistsResolvedEffort(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	seedProject(t, s, "mer")
	created, err := s.CreateSession(ctx, sampleRecord("mer"))
	if err != nil {
		t.Fatal(err)
	}
	created.Metadata.Effort = "high"
	if err := s.UpdateSession(ctx, created); err != nil {
		t.Fatal(err)
	}
	got, ok, err := s.GetSession(ctx, created.ID)
	if err != nil || !ok {
		t.Fatalf("get session = %v, %v", ok, err)
	}
	if got.Metadata.Effort != "high" {
		t.Fatalf("effort = %q, want high", got.Metadata.Effort)
	}
}

func TestSessionPersistsDiffBaseMetadata(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	seedProject(t, s, "mer")
	rec := sampleRecord("mer")
	rec.Metadata.DiffBaseSHA = "base-sha-1"
	rec.Metadata.DiffBaseRef = "main"

	created, err := s.CreateSession(ctx, rec)
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	got, ok, err := s.GetSession(ctx, created.ID)
	if err != nil || !ok {
		t.Fatalf("get session: ok=%v err=%v", ok, err)
	}
	if got.Metadata.DiffBaseSHA != "base-sha-1" || got.Metadata.DiffBaseRef != "main" {
		t.Fatalf("created diff base = sha:%q ref:%q", got.Metadata.DiffBaseSHA, got.Metadata.DiffBaseRef)
	}

	got.Metadata.DiffBaseSHA = "base-sha-2"
	got.Metadata.DiffBaseRef = "develop"
	if err := s.UpdateSession(ctx, got); err != nil {
		t.Fatalf("update session: %v", err)
	}
	updated, ok, err := s.GetSession(ctx, created.ID)
	if err != nil || !ok {
		t.Fatalf("get updated session: ok=%v err=%v", ok, err)
	}
	if updated.Metadata.DiffBaseSHA != "base-sha-2" || updated.Metadata.DiffBaseRef != "develop" {
		t.Fatalf("updated diff base = sha:%q ref:%q", updated.Metadata.DiffBaseSHA, updated.Metadata.DiffBaseRef)
	}
}

func TestSessionPersistsDeterministicHandoffInputs(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	seedProject(t, s, "handoff-inputs")
	rec := sampleRecord("handoff-inputs")
	rec.Metadata.LatestUserPrompt = "Please finish the duplicate-listener test."
	rec.Metadata.LatestUserPromptAt = rec.CreatedAt.Add(time.Minute)
	rec.Metadata.LatestAssistantUpdate = "The generation fence is implemented; the test is unfinished."
	rec.Metadata.LatestAssistantUpdateAt = rec.CreatedAt.Add(2 * time.Minute)
	rec.Metadata.NativeIdentityObservedAt = rec.CreatedAt.Add(3 * time.Minute)
	rec.Metadata.NativeTranscriptPath = "/tallpine/transcripts/claude/session.jsonl"
	rec.Metadata.AgentSessionID = "native-session-1"
	rec.Metadata.AgentSessionIDLaunchID = "launch-1"
	rec.Metadata.ConversationCheckpointState = domain.ConversationCheckpointComplete
	rec.Metadata.ConversationCheckpointGeneration = "launch-1"
	rec.Metadata.ConversationCheckpointNativeID = "native-session-1"
	rec.Metadata.ConversationCheckpointUnsettled = true

	created, err := s.CreateSession(ctx, rec)
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	got, ok, err := s.GetSession(ctx, created.ID)
	if err != nil || !ok {
		t.Fatalf("get session: ok=%v err=%v", ok, err)
	}
	if got.Metadata.LatestUserPrompt != rec.Metadata.LatestUserPrompt ||
		!got.Metadata.LatestUserPromptAt.Equal(rec.Metadata.LatestUserPromptAt) ||
		got.Metadata.LatestAssistantUpdate != rec.Metadata.LatestAssistantUpdate ||
		!got.Metadata.LatestAssistantUpdateAt.Equal(rec.Metadata.LatestAssistantUpdateAt) ||
		!got.Metadata.NativeIdentityObservedAt.Equal(rec.Metadata.NativeIdentityObservedAt) ||
		got.Metadata.NativeTranscriptPath != rec.Metadata.NativeTranscriptPath ||
		got.Metadata.AgentSessionIDLaunchID != rec.Metadata.AgentSessionIDLaunchID ||
		got.Metadata.ConversationCheckpointState != rec.Metadata.ConversationCheckpointState ||
		got.Metadata.ConversationCheckpointGeneration != rec.Metadata.ConversationCheckpointGeneration ||
		got.Metadata.ConversationCheckpointNativeID != rec.Metadata.ConversationCheckpointNativeID ||
		got.Metadata.ConversationCheckpointUnsettled != rec.Metadata.ConversationCheckpointUnsettled {
		t.Fatalf("handoff inputs after create = %+v", got.Metadata)
	}

	got.Metadata.LatestUserPrompt = "Now run the focused tests."
	got.Metadata.LatestUserPromptAt = got.Metadata.LatestUserPromptAt.Add(time.Minute)
	got.Metadata.LatestAssistantUpdate = "The regression test has been added."
	got.Metadata.LatestAssistantUpdateAt = got.Metadata.LatestAssistantUpdateAt.Add(time.Minute)
	got.Metadata.NativeIdentityObservedAt = got.Metadata.NativeIdentityObservedAt.Add(time.Minute)
	got.Metadata.NativeTranscriptPath = "/tallpine/transcripts/codex/session.jsonl"
	got.Metadata.AgentSessionIDLaunchID = "launch-2"
	got.Metadata.ConversationCheckpointState = domain.ConversationCheckpointPrompt
	got.Metadata.ConversationCheckpointGeneration = "launch-2"
	got.Metadata.ConversationCheckpointNativeID = "native-session-1"
	got.Metadata.ConversationCheckpointUnsettled = false
	got.UpdatedAt = got.UpdatedAt.Add(time.Second)
	if err := s.UpdateSession(ctx, got); err != nil {
		t.Fatalf("update session: %v", err)
	}
	updated, ok, err := s.GetSession(ctx, created.ID)
	if err != nil || !ok {
		t.Fatalf("get updated session: ok=%v err=%v", ok, err)
	}
	if updated.Metadata.LatestUserPrompt != got.Metadata.LatestUserPrompt ||
		!updated.Metadata.LatestUserPromptAt.Equal(got.Metadata.LatestUserPromptAt) ||
		updated.Metadata.LatestAssistantUpdate != got.Metadata.LatestAssistantUpdate ||
		!updated.Metadata.LatestAssistantUpdateAt.Equal(got.Metadata.LatestAssistantUpdateAt) ||
		!updated.Metadata.NativeIdentityObservedAt.Equal(got.Metadata.NativeIdentityObservedAt) ||
		updated.Metadata.NativeTranscriptPath != got.Metadata.NativeTranscriptPath ||
		updated.Metadata.AgentSessionIDLaunchID != got.Metadata.AgentSessionIDLaunchID ||
		updated.Metadata.ConversationCheckpointState != got.Metadata.ConversationCheckpointState ||
		updated.Metadata.ConversationCheckpointGeneration != got.Metadata.ConversationCheckpointGeneration ||
		updated.Metadata.ConversationCheckpointNativeID != got.Metadata.ConversationCheckpointNativeID ||
		updated.Metadata.ConversationCheckpointUnsettled != got.Metadata.ConversationCheckpointUnsettled {
		t.Fatalf("handoff inputs after update = %+v", updated.Metadata)
	}
	listed, err := s.ListSessions(ctx, created.ProjectID)
	if err != nil || len(listed) != 1 || listed[0].Metadata.LatestUserPrompt != got.Metadata.LatestUserPrompt ||
		!listed[0].Metadata.LatestUserPromptAt.Equal(got.Metadata.LatestUserPromptAt) ||
		listed[0].Metadata.AgentSessionIDLaunchID != got.Metadata.AgentSessionIDLaunchID ||
		listed[0].Metadata.ConversationCheckpointState != got.Metadata.ConversationCheckpointState {
		t.Fatalf("listed handoff inputs = %+v err=%v", listed, err)
	}
}

func TestSessionPersistsArtifactMetadata(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	seedProject(t, s, "artifacts")

	rec := sampleRecord("artifacts")
	rec.Metadata.ArtifactDir = "/tmp/tallpine/artifacts/artifacts-1"
	rec.OutputType = domain.SessionOutputArtifact

	created, err := s.CreateSession(ctx, rec)
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	got, ok, err := s.GetSession(ctx, created.ID)
	if err != nil || !ok {
		t.Fatalf("get session: ok=%v err=%v", ok, err)
	}
	if got.Metadata.ArtifactDir != rec.Metadata.ArtifactDir {
		t.Fatalf("artifactDir = %q, want %q", got.Metadata.ArtifactDir, rec.Metadata.ArtifactDir)
	}
	if got.OutputType != domain.SessionOutputArtifact {
		t.Fatalf("outputType = %q, want %q", got.OutputType, domain.SessionOutputArtifact)
	}

	got.UpdatedAt = got.UpdatedAt.Add(time.Second)
	if err := s.UpdateSession(ctx, got); err != nil {
		t.Fatalf("update session: %v", err)
	}
	if applied, err := s.UpdateSessionArtifactOutput(ctx, created.ID, "/tmp/tallpine/artifacts/artifacts-1/final", domain.SessionOutputPR); err != nil || !applied {
		t.Fatalf("update artifact output: applied=%v err=%v", applied, err)
	}
	updated, ok, err := s.GetSession(ctx, created.ID)
	if err != nil || !ok {
		t.Fatalf("get updated session: ok=%v err=%v", ok, err)
	}
	if updated.Metadata.ArtifactDir != "/tmp/tallpine/artifacts/artifacts-1/final" {
		t.Fatalf("updated artifactDir = %q, want the narrow write's value", updated.Metadata.ArtifactDir)
	}
	if updated.OutputType != domain.SessionOutputPR {
		t.Fatalf("updated outputType = %q, want %q", updated.OutputType, domain.SessionOutputPR)
	}
}

func TestRecordSessionLatestUserPromptIsNarrowAndMonotonic(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	seedProject(t, s, "prompt-fence")
	created, err := s.CreateSession(ctx, sampleRecord("prompt-fence"))
	if err != nil {
		t.Fatalf("create session: %v", err)
	}

	ownerAt := created.UpdatedAt.Add(2 * time.Second)
	created.Harness = domain.HarnessCodex
	created.Metadata.RuntimeLaunchID = "target-generation"
	created.Metadata.LatestAssistantUpdate = "target already owns this row"
	created.Metadata.ConversationCheckpointState = domain.ConversationCheckpointComplete
	created.Metadata.ConversationCheckpointGeneration = "target-generation"
	created.Metadata.ConversationCheckpointNativeID = "target-native"
	created.Metadata.ConversationCheckpointUnsettled = true
	created.Activity = domain.Activity{State: domain.ActivityIdle, LastActivityAt: ownerAt}
	created.UpdatedAt = ownerAt
	if err := s.UpdateSession(ctx, created); err != nil {
		t.Fatalf("record newer target owner: %v", err)
	}

	if changed, err := s.RecordSessionLatestUserPrompt(ctx, created.ID, "stale source prompt", ownerAt.Add(-time.Second)); err != nil || changed {
		t.Fatalf("stale prompt write = changed %v, err %v", changed, err)
	}
	current, ok, err := s.GetSession(ctx, created.ID)
	if err != nil || !ok {
		t.Fatalf("get after stale write: ok=%v err=%v", ok, err)
	}
	if current.Harness != domain.HarnessCodex || current.Metadata.RuntimeLaunchID != "target-generation" || current.Metadata.LatestUserPrompt != "" {
		t.Fatalf("stale prompt changed durable owner: %+v", current)
	}

	promptAt := ownerAt.Add(time.Second)
	if changed, err := s.RecordSessionLatestUserPrompt(ctx, created.ID, "continue the target work", promptAt); err != nil || !changed {
		t.Fatalf("fresh prompt write = changed %v, err %v", changed, err)
	}
	current, _, _ = s.GetSession(ctx, created.ID)
	if current.Metadata.LatestUserPrompt != "continue the target work" || !current.Metadata.LatestUserPromptAt.Equal(promptAt) || current.Harness != domain.HarnessCodex ||
		current.Metadata.RuntimeLaunchID != "target-generation" || current.Metadata.LatestAssistantUpdate != "" ||
		current.Metadata.ConversationCheckpointState != domain.ConversationCheckpointLegacy ||
		current.Metadata.ConversationCheckpointGeneration != "" ||
		current.Metadata.ConversationCheckpointNativeID != "" ||
		!current.Metadata.ConversationCheckpointUnsettled {
		t.Fatalf("pane prompt checkpoint or owner facts = %+v", current)
	}

	current.IsTerminated = true
	current.UpdatedAt = promptAt.Add(time.Second)
	if err := s.UpdateSession(ctx, current); err != nil {
		t.Fatalf("terminate session: %v", err)
	}
	if changed, err := s.RecordSessionLatestUserPrompt(ctx, created.ID, "must not resurrect", promptAt.Add(2*time.Second)); err != nil || changed {
		t.Fatalf("terminated prompt write = changed %v, err %v", changed, err)
	}
}

func TestSessionPersistsBrowserCapabilityVerifier(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	seedProject(t, s, "mer")
	rec := sampleRecord("mer")
	rec.Metadata.BrowserCapabilityVerifier = "one-way-verifier"

	created, err := s.CreateSession(ctx, rec)
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	got, ok, err := s.GetSession(ctx, created.ID)
	if err != nil || !ok {
		t.Fatalf("get session: ok=%v err=%v", ok, err)
	}
	if got.Metadata.BrowserCapabilityVerifier != "one-way-verifier" {
		t.Fatalf("created verifier = %q", got.Metadata.BrowserCapabilityVerifier)
	}

	got.Metadata.BrowserCapabilityVerifier = "rotated-verifier"
	if err := s.UpdateSession(ctx, got); err != nil {
		t.Fatalf("update session: %v", err)
	}
	updated, ok, err := s.GetSession(ctx, created.ID)
	if err != nil || !ok {
		t.Fatalf("get updated session: ok=%v err=%v", ok, err)
	}
	if updated.Metadata.BrowserCapabilityVerifier != "rotated-verifier" {
		t.Fatalf("updated verifier = %q", updated.Metadata.BrowserCapabilityVerifier)
	}
}

func TestBrowserCapabilityRotationIsNarrowAndControllerOwnerFenced(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	seedProject(t, s, "mer")
	rec := sampleRecord("mer")
	rec.Mode = domain.SessionModeChat
	rec.Metadata.ProviderConversationID = "thread-1"
	rec.Metadata.ControllerGeneration = "generation-1"
	created, err := s.CreateSession(ctx, rec)
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	expected := created.ControllerOwner()

	concurrent := created
	concurrent.Metadata.Model = "newer model"
	concurrent.Activity = domain.Activity{State: domain.ActivityActive, LastActivityAt: created.UpdatedAt.Add(2 * time.Second)}
	concurrent.UpdatedAt = created.UpdatedAt.Add(2 * time.Second)
	if err := s.UpdateSession(ctx, concurrent); err != nil {
		t.Fatalf("UpdateSession concurrent facts: %v", err)
	}
	applied, err := s.UpdateBrowserCapabilityVerifier(
		ctx, created.ID, expected, "verifier-2",
	)
	if err != nil || !applied {
		t.Fatalf("UpdateBrowserCapabilityVerifier: applied=%v err=%v", applied, err)
	}
	updated, ok, err := s.GetSession(ctx, created.ID)
	if err != nil || !ok {
		t.Fatalf("GetSession: ok=%v err=%v", ok, err)
	}
	if updated.Metadata.BrowserCapabilityVerifier != "verifier-2" ||
		updated.Metadata.Model != concurrent.Metadata.Model || updated.Activity != concurrent.Activity ||
		!updated.UpdatedAt.Equal(concurrent.UpdatedAt) {
		t.Fatalf("narrow verifier update changed unrelated facts: got=%+v", updated)
	}

	if err := s.ClaimChatControllerGeneration(
		ctx, created.ID, "generation-2"); err != nil {
		t.Fatalf("ClaimChatControllerGeneration: %v", err)
	}
	applied, err = s.UpdateBrowserCapabilityVerifier(
		ctx, created.ID, expected, "stale-verifier",
	)
	if err != nil || applied {
		t.Fatalf("stale owner verifier update: applied=%v err=%v", applied, err)
	}
	updated, _, err = s.GetSession(ctx, created.ID)
	if err != nil {
		t.Fatalf("GetSession after stale update: %v", err)
	}
	if updated.Metadata.BrowserCapabilityVerifier != "verifier-2" {
		t.Fatalf("stale owner replaced verifier with %q", updated.Metadata.BrowserCapabilityVerifier)
	}
}

func TestSessionRenameUpdatesDisplayName(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	seedProject(t, s, "mer")
	r, _ := s.CreateSession(ctx, sampleRecord("mer"))

	renamedAt := r.UpdatedAt.Add(time.Minute)
	ok, err := s.RenameSession(ctx, r.ID, "Fix flaky tests", renamedAt)
	if err != nil || !ok {
		t.Fatalf("rename: ok=%v err=%v", ok, err)
	}
	got, _, _ := s.GetSession(ctx, r.ID)
	if got.DisplayName != "Fix flaky tests" || !got.UpdatedAt.Equal(renamedAt) {
		t.Fatalf("rename not persisted: %+v", got)
	}

	if changed, err := s.RenameSessionIfDisplayName(ctx, r.ID, "stale name", "Generated title", renamedAt.Add(time.Minute)); err != nil || changed {
		t.Fatalf("conditional stale rename: changed=%v err=%v", changed, err)
	}
	if changed, err := s.RenameSessionIfDisplayName(ctx, r.ID, "Fix flaky tests", "Generated title", renamedAt.Add(time.Minute)); err != nil || !changed {
		t.Fatalf("conditional rename: changed=%v err=%v", changed, err)
	}
	got, _, _ = s.GetSession(ctx, r.ID)
	if got.DisplayName != "Generated title" {
		t.Fatalf("conditional rename not persisted: %+v", got)
	}
	got.IsTerminated = true
	if err := s.UpdateSession(ctx, got); err != nil {
		t.Fatalf("terminate session: %v", err)
	}
	if changed, err := s.RenameSessionIfDisplayName(ctx, r.ID, "Generated title", "Too late", renamedAt.Add(2*time.Minute)); err != nil || changed {
		t.Fatalf("conditional terminated rename: changed=%v err=%v", changed, err)
	}

	ok, err = s.RenameSession(ctx, "mer-missing", "Missing", renamedAt)
	if err != nil {
		t.Fatalf("rename missing: %v", err)
	}
	if ok {
		t.Fatal("rename missing ok=true, want false")
	}
}

func TestSessionRuntimeLaunchIDRoundTrip(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	seedProject(t, s, "mer")
	rec := sampleRecord("mer")
	rec.Metadata.RuntimeHandleID = "tmux-1"
	rec.Metadata.RuntimeLaunchID = "launch-1"

	created, err := s.CreateSession(ctx, rec)
	if err != nil {
		t.Fatal(err)
	}
	if created.Metadata.RuntimeLaunchID != "launch-1" {
		t.Fatalf("created launch id = %q", created.Metadata.RuntimeLaunchID)
	}
	created.Metadata.RuntimeLaunchID = "launch-2"
	if err := s.UpdateSession(ctx, created); err != nil {
		t.Fatal(err)
	}
	got, found, err := s.GetSession(ctx, created.ID)
	if err != nil || !found {
		t.Fatalf("get: found=%v err=%v", found, err)
	}
	if got.Metadata.RuntimeLaunchID != "launch-2" {
		t.Fatalf("updated launch id = %q", got.Metadata.RuntimeLaunchID)
	}
	listed, err := s.ListSessions(ctx, "mer")
	if err != nil || len(listed) != 1 || listed[0].Metadata.RuntimeLaunchID != "launch-2" {
		t.Fatalf("listed sessions = %+v err=%v", listed, err)
	}
}

func TestSessionUpdateActivityAndTermination(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	seedProject(t, s, "mer")
	r, _ := s.CreateSession(ctx, sampleRecord("mer"))

	r.Activity = domain.Activity{State: domain.ActivityWaitingInput, LastActivityAt: r.CreatedAt}
	r.IsTerminated = true
	if err := s.UpdateSession(ctx, r); err != nil {
		t.Fatal(err)
	}
	got, _, _ := s.GetSession(ctx, r.ID)
	if got.Activity.State != domain.ActivityWaitingInput || !got.IsTerminated {
		t.Fatalf("update not persisted: %+v", got)
	}

	got.IsTerminated = false
	got.Activity.State = domain.ActivityActive
	_ = s.UpdateSession(ctx, got)
	again, _, _ := s.GetSession(ctx, r.ID)
	if again.IsTerminated || again.Activity.State != domain.ActivityActive {
		t.Fatalf("activity/termination should update, got %+v", again)
	}
}

func TestSessionFirstSignalRoundTrip(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	seedProject(t, s, "mer")
	r, _ := s.CreateSession(ctx, sampleRecord("mer"))

	// Fresh sessions have no signal receipt: NULL round-trips as zero time.
	got, _, _ := s.GetSession(ctx, r.ID)
	if !got.FirstSignalAt.IsZero() {
		t.Fatalf("fresh session has receipt: %v", got.FirstSignalAt)
	}

	stamp := time.Now().UTC().Truncate(time.Second)
	got.FirstSignalAt = stamp
	if err := s.UpdateSession(ctx, got); err != nil {
		t.Fatal(err)
	}
	again, _, _ := s.GetSession(ctx, r.ID)
	if !again.FirstSignalAt.Equal(stamp) {
		t.Fatalf("receipt not persisted: got %v want %v", again.FirstSignalAt, stamp)
	}

	// Clearing it (spawn/restore re-proves the hook pipeline) round-trips too.
	again.FirstSignalAt = time.Time{}
	if err := s.UpdateSession(ctx, again); err != nil {
		t.Fatal(err)
	}
	final, _, _ := s.GetSession(ctx, r.ID)
	if !final.FirstSignalAt.IsZero() {
		t.Fatalf("receipt not cleared: %v", final.FirstSignalAt)
	}
}

func TestSessionWorktreesRoundTrip(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	seedProject(t, s, "ws")
	rec, err := s.CreateSession(ctx, sampleRecord("ws"))
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	rows := []domain.SessionWorktreeRecord{
		{SessionID: rec.ID, RepoName: domain.RootWorkspaceRepoName, Branch: "tp/ws-1", BaseSHA: "root-base", BaseRef: "refs/remotes/origin/trunk", CreationSHA: "root-created", WorktreePath: "/managed/ws/ws-1", State: "active"},
		{SessionID: rec.ID, RepoName: "api", Branch: "tp/ws-1", BaseSHA: "api-base", BaseRef: "refs/remotes/origin/dev", CreationSHA: "api-created", WorktreePath: "/managed/ws/ws-1/api", PreservedRef: "refs/ao/preserved/ws-1", State: "removed"},
	}
	for _, row := range rows {
		if err := s.UpsertSessionWorktree(ctx, row); err != nil {
			t.Fatalf("upsert worktree %s: %v", row.RepoName, err)
		}
	}
	got, err := s.ListSessionWorktrees(ctx, rec.ID)
	if err != nil {
		t.Fatalf("list worktrees: %v", err)
	}
	if !reflect.DeepEqual(got, rows) {
		t.Fatalf("worktrees = %#v, want %#v", got, rows)
	}
	one, ok, err := s.GetSessionWorktree(ctx, rec.ID, "api")
	if err != nil || !ok || one.PreservedRef != "refs/ao/preserved/ws-1" {
		t.Fatalf("get api = %#v ok=%v err=%v", one, ok, err)
	}
	rows[1].State = "active"
	rows[1].PreservedRef = ""
	if err := s.UpsertSessionWorktree(ctx, rows[1]); err != nil {
		t.Fatalf("update api worktree: %v", err)
	}
	one, ok, err = s.GetSessionWorktree(ctx, rec.ID, "api")
	if err != nil || !ok || one.State != "active" || one.PreservedRef != "" {
		t.Fatalf("updated api = %#v ok=%v err=%v", one, ok, err)
	}
	if err := s.DeleteSessionWorktrees(ctx, rec.ID); err != nil {
		t.Fatalf("delete worktrees: %v", err)
	}
	got, err = s.ListSessionWorktrees(ctx, rec.ID)
	if err != nil || len(got) != 0 {
		t.Fatalf("after delete = %#v err=%v", got, err)
	}
}

// TestUpsertSessionWorktreeEmptyStateDefaultsToActive exercises the guard in
// UpsertSessionWorktree: when State is left at its zero value "", the store
// must default it to "active" so the SQLite CHECK constraint is satisfied.
// Without the guard, the generated upsert would insert "" and the CHECK would
// reject it. This test catches any regression that removes that guard.
func TestUpsertSessionWorktreeEmptyStateDefaultsToActive(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	seedProject(t, s, "sw")
	rec, err := s.CreateSession(ctx, sampleRecord("sw"))
	if err != nil {
		t.Fatalf("create session: %v", err)
	}

	// State is intentionally left at zero value "" to exercise the guard.
	row := domain.SessionWorktreeRecord{
		SessionID:    rec.ID,
		RepoName:     domain.RootWorkspaceRepoName,
		Branch:       "tp/sw-1",
		BaseSHA:      "abc123",
		WorktreePath: "/managed/sw/sw-1",
	}
	if err := s.UpsertSessionWorktree(ctx, row); err != nil {
		t.Fatalf("upsert with empty State: %v", err)
	}

	got, ok, err := s.GetSessionWorktree(ctx, rec.ID, domain.RootWorkspaceRepoName)
	if err != nil {
		t.Fatalf("get worktree: %v", err)
	}
	if !ok {
		t.Fatal("worktree row not found after upsert")
	}
	if got.State != "active" {
		t.Fatalf("State = %q, want %q", got.State, "active")
	}
}

func TestSessionRequestedOutputRoundTripsAndSurvivesUpdate(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	seedProject(t, s, "outputs")
	rec := sampleRecord("outputs")
	rec.RequestedOutput = domain.RequestedOutputArtifact
	created, err := s.CreateSession(ctx, rec)
	if err != nil {
		t.Fatal(err)
	}
	got, ok, err := s.GetSession(ctx, created.ID)
	if err != nil || !ok {
		t.Fatalf("load: %v %v", ok, err)
	}
	if got.RequestedOutput != domain.RequestedOutputArtifact {
		t.Fatalf("RequestedOutput = %q, want artifact", got.RequestedOutput)
	}
	// A generic update from a record without the field must not clear it.
	got.RequestedOutput = ""
	got.DisplayName = "renamed"
	if err := s.UpdateSession(ctx, got); err != nil {
		t.Fatal(err)
	}
	reloaded, _, err := s.GetSession(ctx, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.RequestedOutput != domain.RequestedOutputArtifact {
		t.Fatalf("RequestedOutput after update = %q, want artifact", reloaded.RequestedOutput)
	}
	plain, err := s.CreateSession(ctx, sampleRecord("outputs"))
	if err != nil {
		t.Fatal(err)
	}
	if plain.RequestedOutput != "" {
		t.Fatalf("default RequestedOutput = %q, want empty", plain.RequestedOutput)
	}
}

func TestClaimChatControllerGenerationPreservesRecency(t *testing.T) {
	st := newTestStore(t)
	seedProject(t, st, "restart")
	rec := sampleRecord("restart")
	rec.Mode = domain.SessionModeChat
	rec.Metadata.ControllerGeneration = "before"
	before, err := st.CreateSession(context.Background(), rec)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.ClaimChatControllerGeneration(context.Background(), before.ID, "after"); err != nil {
		t.Fatal(err)
	}
	after, _, err := st.GetSession(context.Background(), before.ID)
	if err != nil {
		t.Fatal(err)
	}
	if after.Metadata.ControllerGeneration != "after" || !after.UpdatedAt.Equal(before.UpdatedAt) || after.Activity != before.Activity {
		t.Fatalf("claim changed user-visible facts: before=%+v after=%+v", before, after)
	}
}

// The chat surface refetches a session on session_updated, so publishing a
// start's checklist must persist it and fire that event exactly when it changes.
func TestSessionProvisionStepsRoundTripAndCDC(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	seedProject(t, s, "mer")
	r, err := s.CreateSession(ctx, sampleRecord("mer"))
	if err != nil {
		t.Fatal(err)
	}
	if len(r.ProvisionSteps) != 0 {
		t.Fatalf("new session steps = %+v, want none", r.ProvisionSteps)
	}

	base, _ := s.LatestSeq(ctx)
	at := r.UpdatedAt.Add(time.Second)
	steps := []domain.SessionProvisionStep{
		{ID: domain.SessionProvisionStepWorktree, Status: domain.SessionProvisionStepDone, StartedAt: &at, EndedAt: &at},
		{ID: domain.SessionProvisionStepAgent, Status: domain.SessionProvisionStepRunning, StartedAt: &at},
	}
	if err := s.SetSessionProvisionSteps(ctx, r.ID, steps, at); err != nil {
		t.Fatal(err)
	}
	got, found, err := s.GetSession(ctx, r.ID)
	if err != nil || !found {
		t.Fatalf("get session: found=%v err=%v", found, err)
	}
	if len(got.ProvisionSteps) != 2 ||
		got.ProvisionSteps[0].ID != domain.SessionProvisionStepWorktree || got.ProvisionSteps[0].Status != domain.SessionProvisionStepDone ||
		got.ProvisionSteps[0].EndedAt == nil || !got.ProvisionSteps[0].EndedAt.Equal(at) ||
		got.ProvisionSteps[1].ID != domain.SessionProvisionStepAgent || got.ProvisionSteps[1].Status != domain.SessionProvisionStepRunning ||
		got.ProvisionSteps[1].EndedAt != nil {
		t.Fatalf("steps did not round-trip: %+v", got.ProvisionSteps)
	}
	evs, err := s.EventsAfter(ctx, base, 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(evs) != 1 || string(evs[0].Type) != "session_updated" {
		t.Fatalf("checklist events = %+v, want one session_updated", evs)
	}

	base, _ = s.LatestSeq(ctx)
	if err := s.SetSessionProvisionSteps(ctx, r.ID, steps, at.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if evs, err := s.EventsAfter(ctx, base, 100); err != nil || len(evs) != 0 {
		t.Fatalf("unchanged checklist events = %+v err=%v, want none", evs, err)
	}
}

func TestUpdateSessionDoesNotOverwriteArtifactOutputColumns(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	seedProject(t, s, "mer")
	created, err := s.CreateSession(ctx, sampleRecord("mer"))
	if err != nil {
		t.Fatal(err)
	}
	stale, ok, err := s.GetSession(ctx, created.ID)
	if err != nil || !ok {
		t.Fatalf("get session: %v, %v", ok, err)
	}
	if applied, err := s.UpdateSessionArtifactOutput(ctx, created.ID, "/data/artifacts/x", domain.SessionOutputArtifact); err != nil || !applied {
		t.Fatalf("narrow write: %v, %v", applied, err)
	}
	stale.Metadata.Model = "stale full-row write"
	if err := s.UpdateSession(ctx, stale); err != nil {
		t.Fatal(err)
	}
	got, ok, err := s.GetSession(ctx, created.ID)
	if err != nil || !ok {
		t.Fatalf("get session: %v, %v", ok, err)
	}
	if got.Metadata.Model != stale.Metadata.Model {
		t.Fatalf("model = %q, want the full-row write applied", got.Metadata.Model)
	}
	if got.OutputType != domain.SessionOutputArtifact || got.Metadata.ArtifactDir != "/data/artifacts/x" {
		t.Fatalf("stale UpdateSession clobbered output columns: type=%q dir=%q", got.OutputType, got.Metadata.ArtifactDir)
	}
}
