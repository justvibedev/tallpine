package usage

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/storage/sqlite"
)

func TestCollectorRejectsPathOutsideProviderRootAndSymlinkEscape(t *testing.T) {
	store := collectorTestStore(t)
	session := collectorTestSession(t, store, domain.HarnessClaudeCode, "claude-1", false)
	base := t.TempDir()
	root := filepath.Join(base, "projects")
	outside := filepath.Join(base, "outside.jsonl")
	mustNoError(t, os.MkdirAll(root, 0o700))
	mustNoError(t, os.WriteFile(outside, []byte("{}\n"), 0o600))
	collector := NewCollector(store, SourceRoots{ClaudeProjects: root}, nil)
	signal := HookSignal{
		Harness:         domain.HarnessClaudeCode,
		Event:           "session-start",
		NativeSessionID: "claude-1",
		TranscriptPath:  outside,
	}
	if err := collector.RecordHook(context.Background(), session.ID, signal); err == nil {
		t.Fatal("outside path accepted")
	} else if strings.Contains(err.Error(), outside) {
		t.Fatalf("validation error exposed artifact path: %v", err)
	}

	link := filepath.Join(root, "escape.jsonl")
	if err := os.Symlink(outside, link); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	signal.TranscriptPath = link
	if err := collector.RecordHook(context.Background(), session.ID, signal); err == nil {
		t.Fatal("symlink escape accepted")
	}
}

func TestCollectorRejectsHookPathAttributionMismatches(t *testing.T) {
	t.Run("Codex session id", func(t *testing.T) {
		store := collectorTestStore(t)
		session := collectorTestSession(t, store, domain.HarnessCodex, "codex-claimed", false)
		root := filepath.Join(t.TempDir(), "sessions")
		path := filepath.Join(root, "2026", "08", "02", "rollout.jsonl")
		writeUsageFixture(t, path, codexSessionMetaFixture(t, "codex-other", ""))
		collector := NewCollector(store, SourceRoots{CodexSessions: root}, nil)

		err := collector.RecordHook(context.Background(), session.ID, HookSignal{
			Event:           "session-start",
			NativeSessionID: "codex-claimed",
			TranscriptPath:  path,
		})
		if err == nil {
			t.Fatal("Codex path with another session id was accepted")
		}
		assertNoUsageSourcesForSession(t, store, session.ID)
	})

	t.Run("Codex child claimed as root", func(t *testing.T) {
		store := collectorTestStore(t)
		session := collectorTestSession(t, store, domain.HarnessCodex, "codex-child", false)
		root := filepath.Join(t.TempDir(), "sessions")
		path := filepath.Join(root, "2026", "08", "02", "child.jsonl")
		writeUsageFixture(t, path, codexSessionMetaFixture(t, "codex-child", "codex-parent"))
		collector := NewCollector(store, SourceRoots{CodexSessions: root}, nil)

		err := collector.RecordHook(context.Background(), session.ID, HookSignal{
			Event:           "session-start",
			NativeSessionID: "codex-child",
			TranscriptPath:  path,
		})
		if err == nil {
			t.Fatal("Codex child rollout was accepted as a root source")
		}
		assertNoUsageSourcesForSession(t, store, session.ID)
	})

	t.Run("Claude main filename", func(t *testing.T) {
		store := collectorTestStore(t)
		session := collectorTestSession(t, store, domain.HarnessClaudeCode, "claude-claimed", false)
		root := filepath.Join(t.TempDir(), "projects")
		path := filepath.Join(root, "workspace", "claude-other.jsonl")
		writeUsageFixture(t, path, "{}\n")
		collector := NewCollector(store, SourceRoots{ClaudeProjects: root}, nil)

		err := collector.RecordHook(context.Background(), session.ID, HookSignal{
			Event:           "session-start",
			NativeSessionID: "claude-claimed",
			TranscriptPath:  path,
		})
		if err == nil {
			t.Fatal("Claude path with another root filename was accepted")
		}
		assertNoUsageSourcesForSession(t, store, session.ID)
	})

	t.Run("Claude subagent root", func(t *testing.T) {
		store := collectorTestStore(t)
		session := collectorTestSession(t, store, domain.HarnessClaudeCode, "claude-root", false)
		root := filepath.Join(t.TempDir(), "projects")
		path := filepath.Join(root, "workspace", "claude-other", "subagents", "agent-sub-1.jsonl")
		writeUsageFixture(t, path, "{}\n")
		collector := NewCollector(store, SourceRoots{ClaudeProjects: root}, nil)

		err := collector.RecordHook(context.Background(), session.ID, HookSignal{
			Event:                  "subagent-stop",
			NativeSessionID:        "claude-root",
			SubagentID:             "sub-1",
			SubagentTranscriptPath: path,
		})
		if err == nil {
			t.Fatal("Claude subagent path under another root session was accepted")
		}
		assertNoUsageSourcesForSession(t, store, session.ID)
	})

	t.Run("Claude subagent id", func(t *testing.T) {
		store := collectorTestStore(t)
		session := collectorTestSession(t, store, domain.HarnessClaudeCode, "claude-root", false)
		root := filepath.Join(t.TempDir(), "projects")
		path := filepath.Join(root, "workspace", "claude-root", "subagents", "agent-sub-other.jsonl")
		writeUsageFixture(t, path, "{}\n")
		collector := NewCollector(store, SourceRoots{ClaudeProjects: root}, nil)

		err := collector.RecordHook(context.Background(), session.ID, HookSignal{
			Event:                  "subagent-stop",
			NativeSessionID:        "claude-root",
			SubagentID:             "sub-1",
			SubagentTranscriptPath: path,
		})
		if err == nil {
			t.Fatal("Claude subagent path with another agent id was accepted")
		}
		assertNoUsageSourcesForSession(t, store, session.ID)
	})
}

func TestCollectorRejectsCodexChildPathWithWrongParent(t *testing.T) {
	ctx := context.Background()
	store := collectorTestStore(t)
	session := collectorTestSession(t, store, domain.HarnessCodex, "codex-root", false)
	now := time.Unix(1700000000, 0).UTC()
	binding := seedCollectorUsageBinding(t, store, session, "codex-root", domain.UsageBindingActive, now, "")
	root := filepath.Join(t.TempDir(), "sessions")
	path := filepath.Join(root, "2026", "08", "02", "child.jsonl")
	writeUsageFixture(t, path, codexSessionMetaFixture(t, "codex-child", "codex-wrong-parent"))
	collector := NewCollector(store, SourceRoots{CodexSessions: root}, nil)

	if _, err := collector.registerSource(
		ctx,
		binding,
		domain.UsageSourceCodexRollout,
		"codex-child",
		"codex-child",
		path,
		now,
		false,
	); err == nil {
		t.Fatal("Codex child path with another parent was accepted")
	}
	assertNoUsageSourcesForSession(t, store, session.ID)
}

func TestCollectorPersistsCodexChildDirectParent(t *testing.T) {
	const (
		parentID = "11111111-1111-4111-8111-111111111111"
		childID  = "22222222-2222-4222-8222-222222222222"
	)
	ctx := context.Background()
	store := collectorTestStore(t)
	session := collectorTestSession(t, store, domain.HarnessCodex, parentID, false)
	now := time.Unix(1700000000, 0).UTC()
	binding := seedCollectorUsageBinding(t, store, session, parentID, domain.UsageBindingActive, now, "")
	root := filepath.Join(t.TempDir(), "sessions")
	path := filepath.Join(root, "2026", "08", "02", "child.jsonl")
	writeUsageFixture(t, path, codexSessionMetaFixture(t, childID, parentID))
	collector := NewCollector(store, SourceRoots{CodexSessions: root}, nil)

	if _, err := collector.registerSourceWithExpectedParent(
		ctx,
		binding,
		domain.UsageSourceCodexRollout,
		childID,
		childID,
		path,
		now,
		false,
		parentID,
	); err != nil {
		t.Fatalf("register child: %v", err)
	}
	sources, err := store.ListUsageSourcesForBinding(ctx, binding.ID)
	if err != nil || len(sources) != 1 {
		t.Fatalf("child sources = %+v, err=%v", sources, err)
	}
	var state struct {
		Version    int                    `json:"version"`
		SourceKind domain.UsageSourceKind `json:"source_kind"`
		Codex      *struct {
			NativeSessionID string `json:"native_session_id"`
			DirectParentID  string `json:"direct_parent_id"`
		} `json:"codex"`
	}
	mustNoError(t, json.Unmarshal([]byte(sources[0].ParserStateJSON), &state), "decode child parser state")
	if state.Version != 1 || state.SourceKind != domain.UsageSourceCodexRollout ||
		state.Codex == nil || state.Codex.NativeSessionID != childID || state.Codex.DirectParentID != parentID {
		t.Fatalf("child parser state = %s", sources[0].ParserStateJSON)
	}
}

func TestCollectorDoesNotDoubleAttributeCodexChildAsRoot(t *testing.T) {
	ctx := context.Background()
	store := collectorTestStore(t)
	parentSession := collectorTestSession(t, store, domain.HarnessCodex, "codex-parent", false)
	root := filepath.Join(t.TempDir(), "sessions")
	childPath := filepath.Join(root, "2026", "08", "02", "child.jsonl")
	writeUsageFixture(t, childPath, codexSessionMetaFixture(t, "codex-child", "codex-parent"))
	collector := NewCollector(store, SourceRoots{CodexSessions: root}, nil)
	now := time.Unix(1700000000, 0).UTC()
	parentBinding := seedCollectorUsageBinding(
		t, store, parentSession, "codex-parent", domain.UsageBindingActive, now, "",
	)
	if _, err := collector.registerSource(
		ctx,
		parentBinding,
		domain.UsageSourceCodexRollout,
		"codex-child",
		"codex-child",
		childPath,
		now,
		false,
	); err != nil {
		t.Fatalf("register child under parent: %v", err)
	}

	childSession := collectorTestSession(t, store, domain.HarnessCodex, "codex-child", false)
	if err := collector.RecordHook(ctx, childSession.ID, HookSignal{
		Event:           "session-start",
		NativeSessionID: "codex-child",
		TranscriptPath:  childPath,
	}); err == nil {
		t.Fatal("child rollout was also accepted as a root source")
	}
	parentSources, err := store.ListUsageSourcesForBinding(ctx, parentBinding.ID)
	if err != nil || len(parentSources) != 1 || parentSources[0].SubagentID != "codex-child" {
		t.Fatalf("parent sources = %+v, err=%v", parentSources, err)
	}
	assertNoUsageSourcesForSession(t, store, childSession.ID)
}

func TestCollectorAttributionMismatchDoesNotReplaceExistingSource(t *testing.T) {
	ctx := context.Background()
	store := collectorTestStore(t)
	session := collectorTestSession(t, store, domain.HarnessCodex, "codex-root", false)
	root := filepath.Join(t.TempDir(), "sessions")
	path := filepath.Join(root, "2026", "08", "02", "rollout.jsonl")
	writeUsageFixture(t, path, codexSessionMetaFixture(t, "codex-root", ""))
	collector := NewCollector(store, SourceRoots{CodexSessions: root}, nil)
	signal := HookSignal{
		Event:           "session-start",
		NativeSessionID: "codex-root",
		TranscriptPath:  path,
	}
	mustNoError(t, collector.RecordHook(ctx, session.ID, signal), "register original source")
	binding, ok, err := store.GetUsageBinding(ctx, session.ID, session.Harness, "codex-root")
	if err != nil || !ok {
		t.Fatalf("binding: ok=%v err=%v", ok, err)
	}
	sources, err := store.ListUsageSourcesForBinding(ctx, binding.ID)
	if err != nil || len(sources) != 1 {
		t.Fatalf("original sources=%+v err=%v", sources, err)
	}
	original := sources[0]
	replacement := path + ".replacement"
	writeUsageFixture(t, replacement, codexSessionMetaFixture(t, "codex-other", ""))
	mustNoError(t, os.Rename(replacement, path))

	if err := collector.RecordHook(ctx, session.ID, signal); err == nil {
		t.Fatal("mismatched replacement was accepted")
	}
	sources, err = store.ListUsageSourcesForBinding(ctx, binding.ID)
	if err != nil || len(sources) != 1 {
		t.Fatalf("sources after rejection=%+v err=%v", sources, err)
	}
	if sources[0].ID != original.ID || sources[0].State != original.State ||
		sources[0].LastErrorCode != original.LastErrorCode {
		t.Fatalf("original source changed after rejection: before=%+v after=%+v", original, sources[0])
	}
}

func assertNoUsageSourcesForSession(t *testing.T, store *sqlite.Store, sessionID domain.SessionID) {
	t.Helper()
	bindings, err := store.ListUsageBindingsForSession(context.Background(), sessionID)
	mustNoError(t, err)
	for _, binding := range bindings {
		sources, err := store.ListUsageSourcesForBinding(context.Background(), binding.ID)
		mustNoError(t, err)
		if len(sources) != 0 {
			t.Fatalf("unexpected usage sources: %+v", sources)
		}
	}
}
