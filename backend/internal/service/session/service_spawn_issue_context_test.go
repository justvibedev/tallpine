package session

import (
	"context"
	"errors"
	"strings"
	"testing"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
)

func TestSpawnEnrichesIssueContextFromTracker(t *testing.T) {
	t.Parallel()

	st := newFakeStore()
	st.projects["mer"] = domain.ProjectRecord{ID: "mer", RepoOriginURL: "https://github.com/acme/repo.git"}
	fc := &fakeCommander{}
	tracker := &fakeTracker{issue: domain.Issue{
		ID:        domain.TrackerID{Provider: domain.TrackerProviderGitHub, Native: "acme/repo#42"},
		Title:     "Fix generated prompts",
		Body:      "Prompt files should include standing instructions.",
		State:     domain.IssueInProgress,
		URL:       "https://github.com/acme/repo/issues/42",
		Labels:    []string{"bug", "prompts"},
		Assignees: []string{"dev"},
	}}
	svc := NewWithDeps(Deps{Manager: fc, Store: st, Tracker: tracker})

	if _, _, _, err := svc.Spawn(context.Background(), ports.SpawnConfig{ProjectID: "mer", Kind: domain.KindWorker, IssueID: "42"}); err != nil {
		t.Fatalf("Spawn: %v", err)
	}
	if len(tracker.ids) != 1 || tracker.ids[0].Provider != domain.TrackerProviderGitHub || tracker.ids[0].Native != "acme/repo#42" {
		t.Fatalf("tracker ids = %+v, want github acme/repo#42", tracker.ids)
	}
	issueContext := fc.spawnedCfg.IssueContext
	for _, want := range []string{
		"Issue: acme/repo#42",
		"Title: Fix generated prompts",
		"State: in_progress",
		"URL: https://github.com/acme/repo/issues/42",
		"Labels: bug, prompts",
		"Assignees: dev",
		"Body:\nPrompt files should include standing instructions.",
	} {
		if !strings.Contains(issueContext, want) {
			t.Fatalf("IssueContext missing %q:\n%s", want, issueContext)
		}
	}
}

func TestSpawnIssueContextFetchFailureFallsBack(t *testing.T) {
	t.Parallel()

	st := newFakeStore()
	st.projects["mer"] = domain.ProjectRecord{ID: "mer", RepoOriginURL: "https://github.com/acme/repo"}
	fc := &fakeCommander{}
	tracker := &fakeTracker{err: errors.New("tracker unavailable")}
	svc := NewWithDeps(Deps{Manager: fc, Store: st, Tracker: tracker})

	if _, _, _, err := svc.Spawn(context.Background(), ports.SpawnConfig{ProjectID: "mer", Kind: domain.KindWorker, IssueID: "42"}); err != nil {
		t.Fatalf("Spawn: %v", err)
	}
	if len(tracker.ids) != 1 {
		t.Fatalf("tracker calls = %d, want 1", len(tracker.ids))
	}
	if fc.spawnedCfg.IssueContext != "" {
		t.Fatalf("IssueContext = %q, want fallback empty context", fc.spawnedCfg.IssueContext)
	}
}

// TestSpawnPreservesIssueIDWhenTrackerIsNil covers the issue #2685 boundary: when
// the daemon wiring cannot build a GitHub tracker (no token), it hands the session
// service a true-nil ports.Tracker. Spawn must still create the session, preserve
// IssueID, and skip only the GitHub issue-context enrichment — not panic on a
// typed-nil tracker the way the pre-fix wiring did.
func TestSpawnPreservesIssueIDWhenTrackerIsNil(t *testing.T) {
	t.Parallel()

	st := newFakeStore()
	st.projects["mer"] = domain.ProjectRecord{ID: "mer", RepoOriginURL: "https://github.com/acme/repo"}
	fc := &fakeCommander{}
	svc := NewWithDeps(Deps{Manager: fc, Store: st, Tracker: nil})

	if _, _, _, err := svc.Spawn(context.Background(), ports.SpawnConfig{ProjectID: "mer", Kind: domain.KindWorker, IssueID: "107"}); err != nil {
		t.Fatalf("Spawn: %v", err)
	}
	if fc.spawnedCfg.IssueID != "107" {
		t.Fatalf("IssueID = %q, want 107 preserved", fc.spawnedCfg.IssueID)
	}
	if fc.spawnedCfg.IssueContext != "" {
		t.Fatalf("IssueContext = %q, want empty (no tracker enrichment)", fc.spawnedCfg.IssueContext)
	}
}

func TestSpawnIssueContextSkipsUnresolvableIssueRef(t *testing.T) {
	t.Parallel()

	st := newFakeStore()
	st.projects["mer"] = domain.ProjectRecord{ID: "mer", RepoOriginURL: "https://github.com/acme/repo"}
	fc := &fakeCommander{}
	tracker := &fakeTracker{}
	svc := NewWithDeps(Deps{Manager: fc, Store: st, Tracker: tracker})

	if _, _, _, err := svc.Spawn(context.Background(), ports.SpawnConfig{ProjectID: "mer", Kind: domain.KindWorker, IssueID: "not-an-issue"}); err != nil {
		t.Fatalf("Spawn: %v", err)
	}
	if len(tracker.ids) != 0 {
		t.Fatalf("tracker calls = %d, want 0", len(tracker.ids))
	}
	if fc.spawnedCfg.IssueContext != "" {
		t.Fatalf("IssueContext = %q, want empty", fc.spawnedCfg.IssueContext)
	}
}

// TestSpawnIssueContextRoutesGitLabProviderToGitLabTracker covers the
// GitLab SCM-origin routing: when the project's SCM origin resolves to
// GitLab, trackerIDForIssue constructs a GitLab TrackerID (not a GitHub one)
// and the multi-tracker dispatches it to the GitLab adapter. The tracker IS
// called — the old behavior (skip, no GitHub fallback) is replaced by
// correct GitLab routing. fakeSCM.ParseRepository routes gitlab.com to
// provider "gitlab" via providerKey.
func TestSpawnIssueContextRoutesGitLabProviderToGitLabTracker(t *testing.T) {
	t.Parallel()

	st := newFakeStore()
	st.projects["mer"] = domain.ProjectRecord{ID: "mer", RepoOriginURL: "https://gitlab.com/acme/repo.git"}
	fc := &fakeCommander{}
	tracker := &fakeTracker{issue: domain.Issue{
		ID:    domain.TrackerID{Provider: domain.TrackerProviderGitLab, Native: "acme/repo#42"},
		Title: "GitLab issue",
		Body:  "This should appear in a GitLab project's prompt.",
		State: domain.IssueOpen,
		URL:   "https://gitlab.com/acme/repo/-/issues/42",
	}}
	svc := NewWithDeps(Deps{Manager: fc, Store: st, Tracker: tracker, SCM: fakeSCM{}})

	if _, _, _, err := svc.Spawn(context.Background(), ports.SpawnConfig{ProjectID: "mer", Kind: domain.KindWorker, IssueID: "42"}); err != nil {
		t.Fatalf("Spawn: %v", err)
	}
	// The tracker must be called with a GitLab TrackerID — not skipped.
	if len(tracker.ids) != 1 {
		t.Fatalf("tracker calls = %d, want 1 (GitLab project must route to GitLab tracker)", len(tracker.ids))
	}
	if tracker.ids[0].Provider != domain.TrackerProviderGitLab {
		t.Fatalf("tracker id provider = %q, want %q", tracker.ids[0].Provider, domain.TrackerProviderGitLab)
	}
	if tracker.ids[0].Native != "acme/repo#42" {
		t.Fatalf("tracker id native = %q, want %q", tracker.ids[0].Native, "acme/repo#42")
	}
	// Issue context must be enriched with GitLab issue content.
	if fc.spawnedCfg.IssueContext == "" {
		t.Fatal("IssueContext empty, want GitLab issue enrichment")
	}
	for _, want := range []string{
		"Issue: acme/repo#42",
		"Title: GitLab issue",
		"State: open",
		"URL: https://gitlab.com/acme/repo/-/issues/42",
		"Body:",
	} {
		if !strings.Contains(fc.spawnedCfg.IssueContext, want) {
			t.Fatalf("IssueContext missing %q:\n%s", want, fc.spawnedCfg.IssueContext)
		}
	}
}

// TestSpawnIssueContextFromGitLabTracker verifies end-to-end enrichment when
// the issue ID is a full GitLab issue URL
// (https://gitlab.com/owner/repo/-/issues/N). The URL is parsed to the native
// "owner/repo#N" form and dispatched to the GitLab tracker adapter.
func TestSpawnIssueContextFromGitLabTracker(t *testing.T) {
	t.Parallel()

	st := newFakeStore()
	st.projects["mer"] = domain.ProjectRecord{ID: "mer", RepoOriginURL: "https://gitlab.com/acme/repo.git"}
	fc := &fakeCommander{}
	tracker := &fakeTracker{issue: domain.Issue{
		ID:        domain.TrackerID{Provider: domain.TrackerProviderGitLab, Native: "acme/repo#42"},
		Title:     "Fix GitLab CI",
		Body:      "Pipeline is broken.",
		State:     domain.IssueInProgress,
		URL:       "https://gitlab.com/acme/repo/-/issues/42",
		Labels:    []string{"bug", "ci"},
		Assignees: []string{"dev"},
	}}
	svc := NewWithDeps(Deps{Manager: fc, Store: st, Tracker: tracker, SCM: fakeSCM{}})

	if _, _, _, err := svc.Spawn(context.Background(), ports.SpawnConfig{ProjectID: "mer", Kind: domain.KindWorker, IssueID: "https://gitlab.com/acme/repo/-/issues/42"}); err != nil {
		t.Fatalf("Spawn: %v", err)
	}
	if len(tracker.ids) != 1 {
		t.Fatalf("tracker calls = %d, want 1", len(tracker.ids))
	}
	if tracker.ids[0].Provider != domain.TrackerProviderGitLab {
		t.Fatalf("tracker id provider = %q, want %q", tracker.ids[0].Provider, domain.TrackerProviderGitLab)
	}
	if tracker.ids[0].Native != "acme/repo#42" {
		t.Fatalf("tracker id native = %q, want %q", tracker.ids[0].Native, "acme/repo#42")
	}
	if tracker.ids[0].Host != "" {
		t.Fatalf("tracker id host = %q, want empty (gitlab.com zero value)", tracker.ids[0].Host)
	}
	issueContext := fc.spawnedCfg.IssueContext
	for _, want := range []string{
		"Issue: acme/repo#42",
		"Title: Fix GitLab CI",
		"State: in_progress",
		"URL: https://gitlab.com/acme/repo/-/issues/42",
		"Labels: bug, ci",
		"Assignees: dev",
		"Body:",
		"Pipeline is broken.",
	} {
		if !strings.Contains(issueContext, want) {
			t.Fatalf("IssueContext missing %q:\n%s", want, issueContext)
		}
	}
}

// TestSpawnIssueContextFromSelfManagedGitLabTracker verifies that a
// self-managed GitLab URL (https://gitlab.internal/...) produces a
// TrackerID with Host set to "gitlab.internal" and is dispatched to the
// GitLab tracker.
func TestSpawnIssueContextFromSelfManagedGitLabTracker(t *testing.T) {
	t.Parallel()

	st := newFakeStore()
	st.projects["mer"] = domain.ProjectRecord{ID: "mer", RepoOriginURL: "https://gitlab.internal/acme/repo.git"}
	fc := &fakeCommander{}
	tracker := &fakeTracker{issue: domain.Issue{
		ID:    domain.TrackerID{Provider: domain.TrackerProviderGitLab, Native: "acme/repo#42", Host: "gitlab.internal"},
		Title: "Self-managed issue",
		Body:  "Body text.",
		State: domain.IssueOpen,
		URL:   "https://gitlab.internal/acme/repo/-/issues/42",
	}}
	svc := NewWithDeps(Deps{Manager: fc, Store: st, Tracker: tracker, SCM: fakeSCM{}})

	if _, _, _, err := svc.Spawn(context.Background(), ports.SpawnConfig{ProjectID: "mer", Kind: domain.KindWorker, IssueID: "https://gitlab.internal/acme/repo/-/issues/42"}); err != nil {
		t.Fatalf("Spawn: %v", err)
	}
	if len(tracker.ids) != 1 {
		t.Fatalf("tracker calls = %d, want 1", len(tracker.ids))
	}
	if tracker.ids[0].Provider != domain.TrackerProviderGitLab {
		t.Fatalf("tracker id provider = %q, want %q", tracker.ids[0].Provider, domain.TrackerProviderGitLab)
	}
	if tracker.ids[0].Native != "acme/repo#42" {
		t.Fatalf("tracker id native = %q, want %q", tracker.ids[0].Native, "acme/repo#42")
	}
	if tracker.ids[0].Host != "gitlab.internal" {
		t.Fatalf("tracker id host = %q, want %q", tracker.ids[0].Host, "gitlab.internal")
	}
}
