package brand

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// aoLiteral matches a quoted string that starts with the official AO prefix:
// "ao.x", 'ao-x', `ao:x`. Group 1 is the literal up to the first character
// that cannot be part of a key.
var aoLiteral = regexp.MustCompile("[\"'`](ao[.:-][A-Za-z0-9_.:-]*)")

// aoTestPath marks fixtures and tests, whose ids and sample keys are not
// identity the product ships.
var aoTestPath = regexp.MustCompile(`\.test\.|\.spec\.|/e2e/|/test/|/__tests__/|/__mocks__/|fixture|mock-data`)

// frozenAOLiterals lists every ao-prefixed literal the frontend and packages
// ship (decision n9 of the B883 code-health plan). They are frozen, not
// renamed: each names stored state, a host label or a link scheme that
// existing installs already use, and renaming one would lose that state. New
// literals use the Tallpine prefix; a new ao literal fails
// TestNoNewAOLiterals.
var frozenAOLiterals = map[string]string{
	// Desktop renderer localStorage keys, declared in
	// frontend/src/renderer/lib/storage-keys.ts. Stored values stay readable.
	"ao.sidebar.open": "renderer storage key", "ao.rail.expanded": "renderer storage key",
	"ao.remoteHosts": "renderer storage key", "ao.diagnostics": "renderer storage key",
	"ao.sideChats": "renderer storage key", "ao.terminalCopyOnSelect": "renderer storage key",
	"ao.theme": "renderer and mobile storage key", "ao.theme-style": "renderer and mobile storage key",
	"ao.windowTranslucency": "renderer storage key", "ao.developerMode": "retired key read by its migration",
	"ao.terminal.fontSize": "renderer storage key", "ao-sidebar-w": "renderer storage key",
	"ao.inspector.widthPx": "renderer storage key", "ao.workspace.browser.canvasWidthPx": "renderer storage key",
	"ao.sidebar.expanded-projects": "renderer storage key", "ao.sidebar.project-order": "renderer storage key",
	"ao.sidebar.pending-created-projects": "renderer storage key", "ao.sidebar.pinned-projects": "renderer storage key",
	"ao.project-history": "renderer storage key", "ao.clone.lastDestinationParent": "renderer storage key",
	"ao.import.lastRemoteUrl": "renderer storage key", "ao.backlog.captureProject": "renderer storage key",
	"ao.chatLastModel.v1": "renderer storage key", "ao.chat.modelFavorites": "renderer storage key",
	"ao.recentModels.v1": "renderer storage key", "ao.taskComposer.preferences.v1": "renderer storage key",
	"ao.agentModels.v1:": "renderer storage key prefix", "ao.chat.draft:": "renderer storage key prefix",
	"ao.chat.draft.active:": "renderer storage key prefix", "ao:mcp-notice-shown:": "renderer storage key prefix",
	"ao.files.diffStyle": "renderer storage key", "ao.files.viewed.": "renderer storage key prefix",
	"ao.harness-update-dismissals.v1": "renderer storage key", "ao.cues.lastRun.": "renderer storage key prefix",
	"ao.mobile.keepAwake": "renderer storage key",

	// Mobile app storage keys (packages/mobile/lib). Stored values stay readable.
	"ao.activeHost": "mobile storage key", "ao.activeProject": "mobile storage key",
	"ao.hosts": "mobile storage key", "ao.hostToken.": "mobile storage key prefix",
	"ao.serverConfig": "mobile storage key", "ao.serverPassword": "mobile storage key",
	"ao.installId": "mobile storage key", "ao.localNetworkConfirmed": "mobile storage key",
	"ao.onboardingSkipped": "mobile storage key", "ao.pendingUnpair.": "mobile storage key prefix",
	"ao.pendingUnpairIds": "mobile storage key", "ao.pushPendingUnregister": "mobile storage key",
	"ao.pushRegistration": "mobile storage key", "ao.chat.draft.": "mobile storage key prefix",
	"ao.chat.events.": "mobile storage key prefix", "ao.chat.pending.": "mobile storage key prefix",
	"ao.chat.reviewPromptCollapsed:": "mobile storage key prefix", "ao.chatRenderHeights.v1": "mobile storage key",
	"ao.quoted-draft.v1:": "mobile storage key prefix",

	// Wire names other parts of an install already use.
	"ao:":                  "mobile chat link scheme for daemon-sent automation links",
	"ao-theme":             "render-frame theme hash parameter read by served artifacts",
	"ao-":                  "prefix of temporary browser partitions cleaned up from older runs",
	"ao-host":              "wake-helper host identifier",
	"ao-preview":           "preview proxy host label",
	"ao-preview-":          "preview proxy host label prefix",
	"ao-preview-artifact":  "artifact preview host label",
	"ao-preview-artifact.": "artifact preview host label prefix",
	"ao.db":                "the official AO database file named in docs",
}

// TestNoNewAOLiterals fails on an ao-prefixed literal in the shipped frontend
// or packages code that is not frozen above (CLAUDE.md: never reintroduce ao).
func TestNoNewAOLiterals(t *testing.T) {
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git not available")
	}
	root := repoRoot(t)
	out, err := exec.Command(git, "-C", root, "ls-files", "-z", "--", "frontend", "packages").Output()
	if err != nil {
		t.Skipf("not a git checkout: %v", err)
	}
	var hits []string
	seen := map[string]bool{}
	for rel := range strings.SplitSeq(string(out), "\x00") {
		if rel == "" || aoTestPath.MatchString(rel) || strings.HasSuffix(rel, "package-lock.json") {
			continue
		}
		info, err := os.Lstat(filepath.Join(root, rel))
		if err != nil || !info.Mode().IsRegular() || info.Size() > 2<<20 {
			continue
		}
		data, err := os.ReadFile(filepath.Join(root, rel))
		if err != nil || bytes.IndexByte(data, 0) >= 0 {
			continue
		}
		for i, line := range strings.Split(string(data), "\n") {
			for _, m := range aoLiteral.FindAllStringSubmatch(line, -1) {
				seen[m[1]] = true
				if _, ok := frozenAOLiterals[m[1]]; !ok {
					hits = append(hits, rel+":"+strconv.Itoa(i+1)+": "+m[1])
				}
			}
		}
	}
	sort.Strings(hits)
	if len(hits) > 0 {
		t.Fatalf("%d new ao-prefixed literal(s); use the tallpine prefix (storage keys go in frontend/src/renderer/lib/storage-keys.ts):\n%s", len(hits), strings.Join(hits, "\n"))
	}
	// A frozen literal nobody ships any more leaves the list with its last user.
	var stale []string
	for literal := range frozenAOLiterals {
		if !seen[literal] {
			stale = append(stale, literal)
		}
	}
	sort.Strings(stale)
	if len(stale) > 0 {
		t.Fatalf("frozen ao literal(s) no longer used; remove them from frozenAOLiterals: %s", strings.Join(stale, ", "))
	}
}
