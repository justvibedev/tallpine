package session

import (
	"context"
	"strings"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/domain"
)

func TestWorkspaceFilesIncludeCommittedBranchDiffAgainstRecordedBase(t *testing.T) {
	t.Parallel()

	repo := newWorkspaceRepo(t)
	base := strings.TrimSpace(runGit(t, repo, "rev-parse", "HEAD"))
	runGit(t, repo, "switch", "-c", "tp/work")
	writeWorkspaceFile(t, repo, "README.md", "hello\ncommitted change\n")
	runGit(t, repo, "add", "README.md")
	runGit(t, repo, "commit", "-m", "agent change")

	st := newFakeStore()
	st.sessions["tp-1"] = domain.SessionRecord{
		ID: "tp-1",
		Metadata: domain.SessionMetadata{
			Branch:        "tp/work",
			WorkspacePath: repo,
			DiffBaseSHA:   base,
			DiffBaseRef:   "main",
		},
	}

	files, err := (&Service{store: st}).ListWorkspaceFiles(context.Background(), "tp-1")
	if err != nil {
		t.Fatal(err)
	}
	byPath := map[string]WorkspaceFileSummary{}
	for _, file := range files.Files {
		byPath[file.Path] = file
	}
	readme := byPath["README.md"]
	if readme.Status != WorkspaceFileModified {
		t.Fatalf("README status = %q, want modified for committed branch diff", readme.Status)
	}
	if readme.Additions == 0 {
		t.Fatalf("README additions = %d, want committed branch additions", readme.Additions)
	}
	if files.CompareMode != WorkspaceCompareBase || files.CompareBaseSHA != base || files.CompareBaseRef != "main" {
		t.Fatalf("compare metadata = mode:%q sha:%q ref:%q, want base %s main", files.CompareMode, files.CompareBaseSHA, files.CompareBaseRef, base)
	}

	detail, err := (&Service{store: st}).GetWorkspaceFile(context.Background(), "tp-1", "README.md", "")
	if err != nil {
		t.Fatal(err)
	}
	if detail.Status != WorkspaceFileModified {
		t.Fatalf("detail status = %q, want modified", detail.Status)
	}
	if !strings.Contains(detail.Diff, "+committed change") {
		t.Fatalf("diff did not include committed branch change:\n%s", detail.Diff)
	}
	if detail.CompareMode != WorkspaceCompareBase || detail.CompareBaseSHA != base || detail.CompareBaseRef != "main" {
		t.Fatalf("detail compare metadata = mode:%q sha:%q ref:%q, want base %s main", detail.CompareMode, detail.CompareBaseSHA, detail.CompareBaseRef, base)
	}
}

func TestWorkspaceFilesRecomputesRecordedRefAfterBaseMoves(t *testing.T) {
	t.Parallel()

	repo := newWorkspaceRepo(t)
	runGit(t, repo, "branch", "-M", "main")
	oldBase := strings.TrimSpace(runGit(t, repo, "rev-parse", "HEAD"))
	runGit(t, repo, "switch", "-c", "tp/work")
	writeWorkspaceFile(t, repo, "agent.go", "package main\n")
	runGit(t, repo, "add", "agent.go")
	runGit(t, repo, "commit", "-m", "agent change")
	runGit(t, repo, "switch", "main")
	writeWorkspaceFile(t, repo, "mainonly.go", "package main\n")
	runGit(t, repo, "add", "mainonly.go")
	runGit(t, repo, "commit", "-m", "main moved")
	newBase := strings.TrimSpace(runGit(t, repo, "rev-parse", "HEAD"))
	runGit(t, repo, "switch", "tp/work")
	runGit(t, repo, "rebase", "main")

	st := newFakeStore()
	st.sessions["tp-1"] = domain.SessionRecord{
		ID: "tp-1",
		Metadata: domain.SessionMetadata{
			WorkspacePath: repo,
			DiffBaseSHA:   oldBase,
			DiffBaseRef:   "main",
		},
	}

	files, err := (&Service{store: st}).ListWorkspaceFiles(context.Background(), "tp-1")
	if err != nil {
		t.Fatal(err)
	}
	if files.CompareBaseSHA != newBase {
		t.Fatalf("compare base = %q, want recomputed merge base %q", files.CompareBaseSHA, newBase)
	}
	byPath := map[string]WorkspaceFileSummary{}
	for _, file := range files.Files {
		byPath[file.Path] = file
	}
	if byPath["agent.go"].Status != WorkspaceFileAdded {
		t.Fatalf("agent.go status = %q, want added", byPath["agent.go"].Status)
	}
	if got := byPath["mainonly.go"]; got.Status != WorkspaceFileUnmodified || got.Additions != 0 || got.Deletions != 0 {
		t.Fatalf("mainonly.go = %#v, want unmodified after recomputing base", got)
	}
}

// TestWorkspaceFilesExcludeMainChangesMergedInAfterStaleOriginRef reproduces a
// file-count inflation bug: Tallpine never runs `git fetch` against a session
// worktree, so its refs/remotes/origin/main tracking ref can go stale relative
// to the real upstream. When the branch later merges a newer main in (e.g. to
// resolve a merge conflict), recomputing the compare base from that stale ref
// still "succeeds" but lands on an earlier commit than the branch's true
// merge point, so unrelated commits that landed on main afterward leak into
// the diff as if they were part of the PR.
func TestWorkspaceFilesExcludeMainChangesMergedInAfterStaleOriginRef(t *testing.T) {
	t.Parallel()

	repo := newWorkspaceRepo(t)
	runGit(t, repo, "branch", "-M", "main")

	// M1: a commit lands on main before the session spawns. Tallpine records this
	// as the session's origin/main tracking ref at spawn time.
	writeWorkspaceFile(t, repo, "unrelated-1.go", "package main\n")
	runGit(t, repo, "add", "unrelated-1.go")
	runGit(t, repo, "commit", "-m", "unrelated change 1")
	m1 := strings.TrimSpace(runGit(t, repo, "rev-parse", "HEAD"))
	runGit(t, repo, "update-ref", "refs/remotes/origin/main", m1)

	// The session's feature branch forks from here and makes its own change.
	runGit(t, repo, "switch", "-c", "tp/work")
	writeWorkspaceFile(t, repo, "pr-file.go", "package main\n")
	runGit(t, repo, "add", "pr-file.go")
	runGit(t, repo, "commit", "-m", "pr change")

	// M2: an unrelated PR merges into main after the session spawned. Nothing
	// in Tallpine refreshes refs/remotes/origin/main, so it still points at M1.
	runGit(t, repo, "switch", "main")
	writeWorkspaceFile(t, repo, "unrelated-2.go", "package main\n")
	runGit(t, repo, "add", "unrelated-2.go")
	runGit(t, repo, "commit", "-m", "unrelated change 2")
	m2 := strings.TrimSpace(runGit(t, repo, "rev-parse", "HEAD"))

	// The developer resolves a conflict by merging current main into their
	// branch. HEAD gains M2 as an ancestor, but the stale tracking ref doesn't move.
	runGit(t, repo, "switch", "tp/work")
	runGit(t, repo, "merge", "main", "-m", "merge main to resolve conflict")

	st := newFakeStore()
	st.projects["proj"] = domain.ProjectRecord{ID: "proj", Config: domain.ProjectConfig{DefaultBranch: "main"}}
	st.sessions["tp-1"] = domain.SessionRecord{
		ID:        "tp-1",
		ProjectID: "proj",
		Metadata: domain.SessionMetadata{
			WorkspacePath: repo,
			DiffBaseRef:   "origin/main",
		},
	}
	// Tallpine's own PR sync has observed GitHub's current base tip (M2) even though
	// the local origin/main tracking ref hasn't moved.
	st.prs["tp-1"] = []domain.PullRequest{
		{URL: "pr", SessionID: "tp-1", Number: 1, TargetBranch: "main", BaseSHA: m2},
	}

	files, err := (&Service{store: st}).ListWorkspaceFiles(context.Background(), "tp-1")
	if err != nil {
		t.Fatal(err)
	}
	byPath := map[string]WorkspaceFileSummary{}
	for _, file := range files.Files {
		byPath[file.Path] = file
	}
	if byPath["pr-file.go"].Status != WorkspaceFileAdded {
		t.Fatalf("pr-file.go status = %q, want added", byPath["pr-file.go"].Status)
	}
	if got, ok := byPath["unrelated-2.go"]; ok && got.Status != WorkspaceFileUnmodified {
		t.Fatalf("unrelated-2.go leaked into the diff via a stale origin/main tracking ref: %#v (compare base %q)", got, files.CompareBaseSHA)
	}
}

func TestWorkspaceFilesCompareForcePushDivergentHistoryPrefersPRWhenHeadMatches(t *testing.T) {
	t.Parallel()

	repo, head, _, replacementBase := newDivergentForcePushRepo(t)

	st := newFakeStore()
	st.projects["proj"] = domain.ProjectRecord{ID: "proj", Config: domain.ProjectConfig{DefaultBranch: "main"}}
	st.sessions["tp-1"] = domain.SessionRecord{
		ID:        "tp-1",
		ProjectID: "proj",
		Metadata:  domain.SessionMetadata{WorkspacePath: repo, DiffBaseRef: "origin/main"},
	}
	// The PR sync has observed the exact commit the Files tab is displaying.
	st.prs["tp-1"] = []domain.PullRequest{
		{URL: "pr", SessionID: "tp-1", Number: 1, TargetBranch: "main", BaseSHA: replacementBase, HeadSHA: head},
	}

	files, err := (&Service{store: st}).ListWorkspaceFiles(context.Background(), "tp-1")
	if err != nil {
		t.Fatal(err)
	}
	if files.CompareBaseSHA != replacementBase {
		t.Fatalf("compare base = %q, want the PR's replacement base %q when pr.HeadSHA matches local HEAD", files.CompareBaseSHA, replacementBase)
	}
	byPath := map[string]WorkspaceFileSummary{}
	for _, file := range files.Files {
		byPath[file.Path] = file
	}
	if byPath["pr-file.go"].Status != WorkspaceFileAdded {
		t.Fatalf("pr-file.go status = %q, want added", byPath["pr-file.go"].Status)
	}
	if got, ok := byPath["new-main.go"]; ok && got.Status != WorkspaceFileUnmodified {
		t.Fatalf("new-main.go leaked into the diff: %#v", got)
	}
}

func TestWorkspaceFilesCompareForcePushDivergentHistoryKeepsLocalWhenPRHeadStale(t *testing.T) {
	t.Parallel()

	repo, _, staleRef, replacementBase := newDivergentForcePushRepo(t)

	st := newFakeStore()
	st.projects["proj"] = domain.ProjectRecord{ID: "proj", Config: domain.ProjectConfig{DefaultBranch: "main"}}
	st.sessions["tp-1"] = domain.SessionRecord{
		ID:        "tp-1",
		ProjectID: "proj",
		Metadata:  domain.SessionMetadata{WorkspacePath: repo, DiffBaseRef: "origin/main"},
	}
	// The persisted PR snapshot is stale: it still names an earlier local
	// commit, not the branch's current HEAD (which has since merged the
	// force-pushed main).
	st.prs["tp-1"] = []domain.PullRequest{
		{URL: "pr", SessionID: "tp-1", Number: 1, TargetBranch: "main", BaseSHA: replacementBase, HeadSHA: "0000000000000000000000000000000000dead"},
	}

	files, err := (&Service{store: st}).ListWorkspaceFiles(context.Background(), "tp-1")
	if err != nil {
		t.Fatal(err)
	}
	if files.CompareBaseSHA != staleRef {
		t.Fatalf("compare base = %q, want the local ref candidate %q when the PR snapshot's head doesn't match local HEAD", files.CompareBaseSHA, staleRef)
	}
	byPath := map[string]WorkspaceFileSummary{}
	for _, file := range files.Files {
		byPath[file.Path] = file
	}
	if byPath["pr-file.go"].Status != WorkspaceFileAdded {
		t.Fatalf("pr-file.go status = %q, want added", byPath["pr-file.go"].Status)
	}
	// old-main.go predates the stale local candidate itself, so it must not
	// show up as changed against it.
	if got, ok := byPath["old-main.go"]; ok && got.Status != WorkspaceFileUnmodified {
		t.Fatalf("old-main.go = %#v, want unmodified against the stale local candidate", got)
	}
	// new-main.go legitimately postdates the stale local candidate, so
	// falling back to it (rather than trusting the unmatched PR snapshot)
	// correctly reports it as added — this is the expected cost of rejecting
	// a PR snapshot that doesn't describe local HEAD, not a leak.
	if byPath["new-main.go"].Status != WorkspaceFileAdded {
		t.Fatalf("new-main.go = %#v, want added against the stale local candidate", byPath["new-main.go"])
	}
}

func TestWorkspaceFilesCompareKeepsNewerRefCandidateOverOlderPR(t *testing.T) {
	t.Parallel()

	repo := newWorkspaceRepo(t)
	runGit(t, repo, "branch", "-M", "main")
	older := strings.TrimSpace(runGit(t, repo, "rev-parse", "HEAD"))

	writeWorkspaceFile(t, repo, "newer-main.go", "package main\n")
	runGit(t, repo, "add", "newer-main.go")
	runGit(t, repo, "commit", "-m", "main advanced further than the PR snapshot knows")
	newer := strings.TrimSpace(runGit(t, repo, "rev-parse", "HEAD"))
	runGit(t, repo, "update-ref", "refs/remotes/origin/main", newer)

	runGit(t, repo, "switch", "-c", "tp/work")
	writeWorkspaceFile(t, repo, "pr-file.go", "package main\n")
	runGit(t, repo, "add", "pr-file.go")
	runGit(t, repo, "commit", "-m", "pr change")

	st := newFakeStore()
	st.projects["proj"] = domain.ProjectRecord{ID: "proj", Config: domain.ProjectConfig{DefaultBranch: "main"}}
	st.sessions["tp-1"] = domain.SessionRecord{
		ID:        "tp-1",
		ProjectID: "proj",
		Metadata:  domain.SessionMetadata{WorkspacePath: repo, DiffBaseRef: "origin/main"},
	}
	// The PR sync hasn't caught up to main's latest commit yet.
	st.prs["tp-1"] = []domain.PullRequest{
		{URL: "pr", SessionID: "tp-1", Number: 1, TargetBranch: "main", BaseSHA: older},
	}

	files, err := (&Service{store: st}).ListWorkspaceFiles(context.Background(), "tp-1")
	if err != nil {
		t.Fatal(err)
	}
	if files.CompareBaseSHA != newer {
		t.Fatalf("compare base = %q, want the newer ref-based candidate %q regardless of candidate order", files.CompareBaseSHA, newer)
	}
	byPath := map[string]WorkspaceFileSummary{}
	for _, file := range files.Files {
		byPath[file.Path] = file
	}
	if got, ok := byPath["newer-main.go"]; ok && got.Status != WorkspaceFileUnmodified {
		t.Fatalf("newer-main.go leaked into the diff via a stale PR base: %#v", got)
	}
}

func TestWorkspaceFilesCompareMissingRefKeepsRecordedSHAOverOlderPR(t *testing.T) {
	t.Parallel()

	repo := newWorkspaceRepo(t)
	runGit(t, repo, "branch", "-M", "main")

	writeWorkspaceFile(t, repo, "older.go", "package main\n")
	runGit(t, repo, "add", "older.go")
	runGit(t, repo, "commit", "-m", "older main point")
	older := strings.TrimSpace(runGit(t, repo, "rev-parse", "HEAD"))

	writeWorkspaceFile(t, repo, "newer.go", "package main\n")
	runGit(t, repo, "add", "newer.go")
	runGit(t, repo, "commit", "-m", "newer recorded point")
	recorded := strings.TrimSpace(runGit(t, repo, "rev-parse", "HEAD"))

	runGit(t, repo, "switch", "-c", "tp/work")
	writeWorkspaceFile(t, repo, "pr-file.go", "package main\n")
	runGit(t, repo, "add", "pr-file.go")
	runGit(t, repo, "commit", "-m", "pr change")

	st := newFakeStore()
	st.projects["proj"] = domain.ProjectRecord{ID: "proj", Config: domain.ProjectConfig{DefaultBranch: "main"}}
	// No DiffBaseRef recorded — only the spawn-time recorded SHA.
	st.sessions["tp-1"] = domain.SessionRecord{
		ID:        "tp-1",
		ProjectID: "proj",
		Metadata:  domain.SessionMetadata{WorkspacePath: repo, DiffBaseSHA: recorded},
	}
	// A stale PR snapshot whose base predates the session's recorded base.
	st.prs["tp-1"] = []domain.PullRequest{
		{URL: "pr", SessionID: "tp-1", Number: 1, TargetBranch: "main", BaseSHA: older},
	}

	files, err := (&Service{store: st}).ListWorkspaceFiles(context.Background(), "tp-1")
	if err != nil {
		t.Fatal(err)
	}
	if files.CompareBaseSHA != recorded {
		t.Fatalf("compare base = %q, want recordedSHA %q (newer than the stale PR base) even with no recorded ref", files.CompareBaseSHA, recorded)
	}
	byPath := map[string]WorkspaceFileSummary{}
	for _, file := range files.Files {
		byPath[file.Path] = file
	}
	if got, ok := byPath["newer.go"]; ok && got.Status != WorkspaceFileUnmodified {
		t.Fatalf("newer.go leaked into the diff via a stale PR base: %#v", got)
	}
}

func TestWorkspaceFilesCompareRejectsPRBaseWithNoCommonAncestor(t *testing.T) {
	t.Parallel()

	repo := newWorkspaceRepo(t)
	runGit(t, repo, "branch", "-M", "main")
	base := strings.TrimSpace(runGit(t, repo, "rev-parse", "HEAD"))

	// An orphan commit sharing no history with main: it exists locally (as if
	// fetched for some unrelated reason) but has no common ancestor with HEAD.
	runGit(t, repo, "checkout", "--orphan", "unrelated-history")
	runGit(t, repo, "rm", "-rf", ".")
	writeWorkspaceFile(t, repo, "unrelated-root.go", "package main\n")
	runGit(t, repo, "add", "unrelated-root.go")
	runGit(t, repo, "commit", "-m", "unrelated root commit")
	unrelated := strings.TrimSpace(runGit(t, repo, "rev-parse", "HEAD"))

	runGit(t, repo, "checkout", "main")
	runGit(t, repo, "switch", "-c", "tp/work")
	writeWorkspaceFile(t, repo, "pr-file.go", "package main\n")
	runGit(t, repo, "add", "pr-file.go")
	runGit(t, repo, "commit", "-m", "pr change")

	st := newFakeStore()
	st.projects["proj"] = domain.ProjectRecord{ID: "proj", Config: domain.ProjectConfig{DefaultBranch: "main"}}
	st.sessions["tp-1"] = domain.SessionRecord{
		ID:        "tp-1",
		ProjectID: "proj",
		Metadata:  domain.SessionMetadata{WorkspacePath: repo, DiffBaseSHA: base, DiffBaseRef: "main"},
	}
	st.prs["tp-1"] = []domain.PullRequest{
		{URL: "pr", SessionID: "tp-1", Number: 1, TargetBranch: "main", BaseSHA: unrelated},
	}

	files, err := (&Service{store: st}).ListWorkspaceFiles(context.Background(), "tp-1")
	if err != nil {
		t.Fatal(err)
	}
	if files.CompareBaseSHA == unrelated {
		t.Fatalf("compare base resolved to the unrelated PR SHA %q, which shares no history with HEAD", unrelated)
	}
	byPath := map[string]WorkspaceFileSummary{}
	for _, file := range files.Files {
		byPath[file.Path] = file
	}
	if byPath["pr-file.go"].Status != WorkspaceFileAdded {
		t.Fatalf("pr-file.go status = %q, want added", byPath["pr-file.go"].Status)
	}
	// A raw two-tree diff against the unrelated commit would make the
	// orphan's file appear "added" in the session's diff.
	if got, ok := byPath["unrelated-root.go"]; ok && got.Status != WorkspaceFileUnmodified {
		t.Fatalf("unrelated-root.go leaked into the diff via the rejected PR base: %#v", got)
	}
}

// TestWorkspaceFilesCompareRejectsPRBaseWithNoCommonAncestorAndNoLocalCandidate
// is the sharpest form of the no-common-ancestor problem: with no recorded
// ref or recorded SHA to fall back on, a PR base whose merge-base derivation
// fails must not be returned as a raw, unrelated SHA.
func TestWorkspaceFilesCompareRejectsPRBaseWithNoCommonAncestorAndNoLocalCandidate(t *testing.T) {
	t.Parallel()

	repo := newWorkspaceRepo(t)
	runGit(t, repo, "branch", "-M", "main")

	runGit(t, repo, "checkout", "--orphan", "unrelated-history")
	runGit(t, repo, "rm", "-rf", ".")
	writeWorkspaceFile(t, repo, "unrelated-root.go", "package main\n")
	runGit(t, repo, "add", "unrelated-root.go")
	runGit(t, repo, "commit", "-m", "unrelated root commit")
	unrelated := strings.TrimSpace(runGit(t, repo, "rev-parse", "HEAD"))

	runGit(t, repo, "checkout", "main")
	writeWorkspaceFile(t, repo, "pr-file.go", "package main\n")
	runGit(t, repo, "add", "pr-file.go")
	runGit(t, repo, "commit", "-m", "pr change")

	st := newFakeStore()
	st.projects["proj"] = domain.ProjectRecord{ID: "proj", Config: domain.ProjectConfig{DefaultBranch: "does-not-exist"}}
	// No recorded ref, no recorded SHA: the PR base is the only candidate.
	st.sessions["tp-1"] = domain.SessionRecord{
		ID:        "tp-1",
		ProjectID: "proj",
		Metadata:  domain.SessionMetadata{WorkspacePath: repo},
	}
	st.prs["tp-1"] = []domain.PullRequest{
		{URL: "pr", SessionID: "tp-1", Number: 1, TargetBranch: "does-not-exist", BaseSHA: unrelated},
	}

	files, err := (&Service{store: st}).ListWorkspaceFiles(context.Background(), "tp-1")
	if err != nil {
		t.Fatal(err)
	}
	if files.CompareBaseSHA == unrelated {
		t.Fatalf("compare base resolved to the unrelated, raw PR SHA %q with no local candidate to fall back on", files.CompareBaseSHA)
	}
	byPath := map[string]WorkspaceFileSummary{}
	for _, file := range files.Files {
		byPath[file.Path] = file
	}
	if got, ok := byPath["unrelated-root.go"]; ok && got.Status != WorkspaceFileUnmodified {
		t.Fatalf("unrelated-root.go leaked into the diff via the rejected raw PR base: %#v", got)
	}
}

func TestWorkspaceFilesPRFallbackPrefersDefaultTargetPR(t *testing.T) {
	t.Parallel()

	repo := newWorkspaceRepo(t)
	runGit(t, repo, "branch", "-M", "main")
	rootBase := strings.TrimSpace(runGit(t, repo, "rev-parse", "HEAD"))
	runGit(t, repo, "switch", "-c", "tp/root")
	writeWorkspaceFile(t, repo, "lower.go", "package main\n")
	runGit(t, repo, "add", "lower.go")
	runGit(t, repo, "commit", "-m", "lower stack change")
	childBase := strings.TrimSpace(runGit(t, repo, "rev-parse", "HEAD"))
	writeWorkspaceFile(t, repo, "upper.go", "package main\n")
	runGit(t, repo, "add", "upper.go")
	runGit(t, repo, "commit", "-m", "upper stack change")

	st := newFakeStore()
	st.projects["mer"] = domain.ProjectRecord{ID: "mer", Config: domain.ProjectConfig{DefaultBranch: "main"}}
	st.sessions["tp-1"] = domain.SessionRecord{
		ID:        "tp-1",
		ProjectID: "mer",
		Metadata:  domain.SessionMetadata{WorkspacePath: repo},
	}
	st.prs["tp-1"] = []domain.PullRequest{
		{URL: "child", SessionID: "tp-1", Number: 2, TargetBranch: "tp/root", BaseSHA: childBase, UpdatedAt: time.Unix(200, 0)},
		{URL: "root", SessionID: "tp-1", Number: 1, TargetBranch: "main", BaseSHA: rootBase, UpdatedAt: time.Unix(100, 0)},
	}

	files, err := (&Service{store: st}).ListWorkspaceFiles(context.Background(), "tp-1")
	if err != nil {
		t.Fatal(err)
	}
	if files.CompareBaseSHA != rootBase || files.CompareBaseRef != "main" {
		t.Fatalf("compare base = sha:%q ref:%q, want root PR %s main", files.CompareBaseSHA, files.CompareBaseRef, rootBase)
	}
	byPath := map[string]WorkspaceFileSummary{}
	for _, file := range files.Files {
		byPath[file.Path] = file
	}
	if byPath["lower.go"].Status != WorkspaceFileAdded || byPath["upper.go"].Status != WorkspaceFileAdded {
		t.Fatalf("stack files = lower:%#v upper:%#v, want both visible from root PR base", byPath["lower.go"], byPath["upper.go"])
	}
}

func TestWorkspaceFilesPRFallbackUsesMergeBaseWhenTargetBranchAdvances(t *testing.T) {
	t.Parallel()

	repo := newWorkspaceRepo(t)
	runGit(t, repo, "branch", "-M", "main")
	forkBase := strings.TrimSpace(runGit(t, repo, "rev-parse", "HEAD"))
	runGit(t, repo, "switch", "-c", "tp/work")
	writeWorkspaceFile(t, repo, "worker.go", "package main\n")
	runGit(t, repo, "add", "worker.go")
	runGit(t, repo, "commit", "-m", "worker change")
	runGit(t, repo, "switch", "main")
	writeWorkspaceFile(t, repo, "mainonly.go", "package main\n")
	runGit(t, repo, "add", "mainonly.go")
	runGit(t, repo, "commit", "-m", "main advanced independently")
	prBaseSHA := strings.TrimSpace(runGit(t, repo, "rev-parse", "HEAD"))
	runGit(t, repo, "switch", "tp/work")

	st := newFakeStore()
	st.projects["mer"] = domain.ProjectRecord{ID: "mer", Config: domain.ProjectConfig{DefaultBranch: "main"}}
	st.sessions["tp-1"] = domain.SessionRecord{
		ID:        "tp-1",
		ProjectID: "mer",
		Metadata:  domain.SessionMetadata{WorkspacePath: repo},
	}
	st.prs["tp-1"] = []domain.PullRequest{
		{URL: "pr", SessionID: "tp-1", Number: 1, TargetBranch: "main", BaseSHA: prBaseSHA, UpdatedAt: time.Unix(100, 0)},
	}

	files, err := (&Service{store: st}).ListWorkspaceFiles(context.Background(), "tp-1")
	if err != nil {
		t.Fatal(err)
	}
	if files.CompareBaseSHA != forkBase || files.CompareBaseRef != "main" {
		t.Fatalf("compare base = sha:%q ref:%q, want merge base %s main", files.CompareBaseSHA, files.CompareBaseRef, forkBase)
	}
	byPath := map[string]WorkspaceFileSummary{}
	for _, file := range files.Files {
		byPath[file.Path] = file
	}
	if byPath["worker.go"].Status != WorkspaceFileAdded {
		t.Fatalf("worker.go = %#v, want added", byPath["worker.go"])
	}
	if got, ok := byPath["mainonly.go"]; ok {
		t.Fatalf("mainonly.go = %#v, want excluded once compare resolves to the merge base instead of the advanced target tip", got)
	}
}

func TestWorkspaceFilesReportCommittedDeletionsAgainstRecordedBase(t *testing.T) {
	t.Parallel()

	repo := newWorkspaceRepo(t)
	base := strings.TrimSpace(runGit(t, repo, "rev-parse", "HEAD"))
	runGit(t, repo, "switch", "-c", "tp/work")
	runGit(t, repo, "rm", "src/app.go")
	runGit(t, repo, "commit", "-m", "delete app")

	st := newFakeStore()
	st.sessions["tp-1"] = domain.SessionRecord{
		ID:       "tp-1",
		Metadata: domain.SessionMetadata{WorkspacePath: repo, DiffBaseSHA: base, DiffBaseRef: "main"},
	}

	files, err := (&Service{store: st}).ListWorkspaceFiles(context.Background(), "tp-1")
	if err != nil {
		t.Fatal(err)
	}
	byPath := map[string]WorkspaceFileSummary{}
	for _, file := range files.Files {
		byPath[file.Path] = file
	}
	if byPath["src/app.go"].Status != WorkspaceFileDeleted {
		t.Fatalf("src/app.go summary = %#v, want deleted", byPath["src/app.go"])
	}

	detail, err := (&Service{store: st}).GetWorkspaceFile(context.Background(), "tp-1", "src/app.go", "")
	if err != nil {
		t.Fatal(err)
	}
	if !detail.Deleted || detail.Status != WorkspaceFileDeleted || !strings.Contains(detail.Diff, "deleted file mode") {
		t.Fatalf("deleted detail = %#v diff:\n%s", detail, detail.Diff)
	}
}

func TestWorkspaceFilesKeepBaseStatusWhenCommittedAddedFileIsModified(t *testing.T) {
	t.Parallel()

	repo := newWorkspaceRepo(t)
	base := strings.TrimSpace(runGit(t, repo, "rev-parse", "HEAD"))
	runGit(t, repo, "switch", "-c", "tp/work")
	writeWorkspaceFile(t, repo, "new.go", "package main\n")
	runGit(t, repo, "add", "new.go")
	runGit(t, repo, "commit", "-m", "add file")
	writeWorkspaceFile(t, repo, "new.go", "package main\n\nfunc Later() {}\n")

	st := newFakeStore()
	st.sessions["tp-1"] = domain.SessionRecord{
		ID:       "tp-1",
		Metadata: domain.SessionMetadata{WorkspacePath: repo, DiffBaseSHA: base, DiffBaseRef: "main"},
	}

	files, err := (&Service{store: st}).ListWorkspaceFiles(context.Background(), "tp-1")
	if err != nil {
		t.Fatal(err)
	}
	byPath := map[string]WorkspaceFileSummary{}
	for _, file := range files.Files {
		byPath[file.Path] = file
	}
	if byPath["new.go"].Status != WorkspaceFileAdded {
		t.Fatalf("new.go status = %q, want added from base diff despite HEAD status", byPath["new.go"].Status)
	}
}

func TestWorkspaceFilesReportRenamesAgainstRecordedBase(t *testing.T) {
	t.Parallel()

	repo := newWorkspaceRepo(t)
	base := strings.TrimSpace(runGit(t, repo, "rev-parse", "HEAD"))
	runGit(t, repo, "switch", "-c", "tp/work")
	runGit(t, repo, "mv", "src/app.go", "src/main.go")
	runGit(t, repo, "commit", "-m", "rename app")

	st := newFakeStore()
	st.sessions["tp-1"] = domain.SessionRecord{
		ID: "tp-1",
		Metadata: domain.SessionMetadata{
			WorkspacePath: repo,
			DiffBaseSHA:   base,
			DiffBaseRef:   "main",
		},
	}

	files, err := (&Service{store: st}).ListWorkspaceFiles(context.Background(), "tp-1")
	if err != nil {
		t.Fatal(err)
	}
	var renamed WorkspaceFileSummary
	for _, file := range files.Files {
		if file.Path == "src/main.go" {
			renamed = file
			break
		}
	}
	if renamed.Status != WorkspaceFileRenamed || renamed.PreviousPath != "src/app.go" {
		t.Fatalf("renamed summary = %#v, want R src/app.go -> src/main.go", renamed)
	}

	detail, err := (&Service{store: st}).GetWorkspaceFile(context.Background(), "tp-1", "src/main.go", "")
	if err != nil {
		t.Fatal(err)
	}
	if detail.Status != WorkspaceFileRenamed || detail.PreviousPath != "src/app.go" {
		t.Fatalf("renamed detail = %#v, want previous path src/app.go", detail)
	}
	if !strings.Contains(detail.Diff, "rename from src/app.go") || !strings.Contains(detail.Diff, "rename to src/main.go") {
		t.Fatalf("rename diff missing rename headers:\n%s", detail.Diff)
	}
}
