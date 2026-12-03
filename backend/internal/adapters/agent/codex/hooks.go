package codex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"tallpine.eu/tallpine/backend/internal/brand"
	"tallpine.eu/tallpine/backend/internal/hookutil"
	"tallpine.eu/tallpine/backend/internal/ports"
	"tallpine.eu/tallpine/backend/internal/shellquote"
	"tallpine.eu/tallpine/backend/pkg/agentruntime"
)

// Codex (0.136+) never loads hook config from Tallpine's per-session worktrees, so
// Tallpine's hooks ride the launch command as `-c` session-flag config instead of
// workspace files:
//
//   - Project-local `.codex/` layers only load when the directory is trusted,
//     and for linked git worktrees Codex sources hook declarations from the
//     matching `.codex/` folder in the ROOT checkout, not the worktree. A
//     hooks.json written into a Tallpine worktree is therefore dead config.
//   - Hooks passed as `-c 'hooks.<Event>=[...]'` land in Codex's session-flags
//     config layer, which is not trust-gated and aggregates with (never
//     replaces) the user's own hooks from `~/.codex`. They carry no persisted
//     trust hash, so the launch command also passes
//     `--dangerously-bypass-hook-trust` to let them run.
const (
	codexHooksDirName  = ".codex"
	codexHooksFileName = "hooks.json"

	// codexHookCommandPrefix identifies the hook commands Tallpine owns, so the
	// legacy-file cleanup and uninstall recognize Tallpine entries by prefix
	// without an embedded template to diff against.
	codexHookCommandPrefix = "tallpine hooks codex "
	// codexHookTimeout caps how long Codex waits on one Tallpine hook callback. The
	// callback is a loopback POST that normally returns in milliseconds; a
	// tight cap keeps a hung daemon from stalling the agent's turn.
	codexHookTimeout = 5
)

// codexHookFile is the on-disk shape of .codex/hooks.json. It is used by tests
// to decode the written file.
type codexHookFile struct {
	Hooks map[string][]codexMatcherGroup `json:"hooks"`
}

type codexMatcherGroup struct {
	Matcher *string          `json:"matcher,omitempty"`
	Hooks   []codexHookEntry `json:"hooks"`
}

type codexHookEntry struct {
	Type    string `json:"type"`
	Command string `json:"command"`
	Timeout int    `json:"timeout,omitempty"`
}

// codexHookSpec describes one hook Tallpine delivers via launch-command config.
type codexHookSpec struct {
	Event   string
	Command string
	Matcher string
}

// codexManagedHooks is the source of truth for the hooks Tallpine delivers. Event
// names must not contain dots: they are spliced into a dotted `-c` key path,
// and Codex splits that path on every dot without honoring quoting.
var codexManagedHooks = []codexHookSpec{
	{Event: "SessionStart", Command: codexHookCommandPrefix + "session-start"},
	{Event: "UserPromptSubmit", Command: codexHookCommandPrefix + "user-prompt-submit"},
	{Event: "PermissionRequest", Command: codexHookCommandPrefix + "permission-request"},
	// PreToolUse marks the agent active while it runs tools. It does not clear
	// waiting_input: lifecycle suppresses tool events against that sticky state.
	{Event: "PreToolUse", Command: codexHookCommandPrefix + "pre-tool-use"},
	// Current Codex emits the canonical `spawn_agent` tool name. Keep the
	// historical collaboration alias while older installed Codex builds drain
	// their sessions, so both payloads reach the parser.
	{Event: "PostToolUse", Command: codexHookCommandPrefix + "post-tool-use", Matcher: "^(spawn_agent|collaborationspawn_agent)$"},
	{Event: "SubagentStart", Command: codexHookCommandPrefix + "subagent-start"},
	{Event: "SubagentStop", Command: codexHookCommandPrefix + "subagent-stop"},
	{Event: "Stop", Command: codexHookCommandPrefix + "stop"},
	{Event: "SessionEnd", Command: codexHookCommandPrefix + "session-end"},
	{Event: "PreCompact", Command: codexHookCommandPrefix + "pre-compact"},
	{Event: "PostCompact", Command: codexHookCommandPrefix + "post-compact"},
}

// appendSessionHookFlags adds Tallpine's activity hooks to the argv as `-c`
// session-flag config, one flag per managed event. Codex executes command
// hooks through a login shell, which may replace PATH, so every hook invokes
// this exact Tallpine executable instead of relying on a bare `tallpine` lookup.
func appendSessionHookFlags(cmd *[]string) error {
	executable, err := hookExecutable()
	if err != nil {
		return err
	}
	appendSessionHookFlagsForExecutable(cmd, executable)
	return nil
}

func hookExecutable() (string, error) {
	executable, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("resolve Tallpine hook executable: %w", err)
	}
	if !filepath.IsAbs(executable) {
		executable, err = filepath.Abs(executable)
		if err != nil {
			return "", fmt.Errorf("make Tallpine hook executable absolute: %w", err)
		}
	}
	return executable, nil
}

// GitGuardThreadConfig is the per-thread config that makes every shell command in
// a Codex chat pass through Tallpine's git guard. The app-server ignores the
// --dangerously-bypass-hook-trust flag and leaves hooks from -c untrusted, so the
// hook and the trust bypass both ride thread/start, where Codex honors them
// (verified live on codex-cli 0.167.0). Only the guard is delivered: chat activity
// comes over the protocol, so the terminal's activity hooks would report it twice.
func GitGuardThreadConfig() map[string]any {
	executable, err := hookExecutable()
	if err != nil {
		executable = brand.CLIName
	}
	hook := map[string]any{"type": "command", "command": shellQuoteHookExecutable(executable) + " hooks codex git-guard", "timeout": codexHookTimeout}
	return map[string]any{
		"bypass_hook_trust": true,
		"hooks":             map[string]any{"PreToolUse": []any{map[string]any{"hooks": []any{hook}}}},
	}
}

func appendSessionHookFlagsForExecutable(cmd *[]string, executable string) {
	prefix := shellQuoteHookExecutable(executable) + " hooks codex "
	for _, spec := range codexManagedHooks {
		action := strings.TrimPrefix(spec.Command, codexHookCommandPrefix)
		matcher := ""
		if spec.Matcher != "" {
			matcher = "matcher=" + agentruntime.CodexTOMLBasicString(spec.Matcher) + ","
		}
		flag := fmt.Sprintf(`hooks.%s=[{%shooks=[{type="command",command=%s,timeout=%d}]}]`,
			spec.Event, matcher, agentruntime.CodexTOMLBasicString(prefix+action), codexHookTimeout)
		*cmd = append(*cmd, "-c", flag)
	}
}

func shellQuoteHookExecutable(executable string) string {
	if runtime.GOOS == "windows" {
		// Codex invokes command hooks through PowerShell on Windows. A bare quoted
		// path (`"C:\...\tallpine.exe"`) parses as a string expression, not an invocation,
		// so SessionStart/UserPromptSubmit/Stop all fail before tallpine.exe runs
		// ("Unexpected token 'hooks'"). Prefixing the quoted path with the call
		// operator `& ` turns it into a command invocation that runs the binary.
		return `& "` + executable + `"`
	}
	return shellquote.Single(executable)
}

// appendWorkspaceTrustFlag marks the session's worktree as a trusted Codex
// project for this invocation only, so spawns into never-before-trusted repos
// don't hang on the interactive "Do you trust this directory?" prompt.
//
// The override is shaped as a single `projects={...}` value (not a dotted
// `projects."<path>".trust_level` key) because Codex splits `-c` key paths on
// every dot without honoring quoted segments, which corrupts path keys. The
// inline table deep-merges with the user's persisted projects map. Both the
// literal and symlink-resolved paths are trusted because Codex looks trust up
// by the canonicalized cwd first and the literal path second (on macOS the two
// commonly differ, e.g. /tmp vs /private/tmp).
func appendWorkspaceTrustFlag(cmd *[]string, workspacePath string) {
	*cmd = append(*cmd, agentruntime.CodexWorkspaceTrustArgs(workspacePath)...)
}

// GetAgentHooks installs no active workspace files — Codex never loads them
// from Tallpine's worktrees (see the package comment above); activity hooks ride the
// launch command instead. It strips hook entries that older Tallpine versions wrote
// into the worktree-local .codex/hooks.json so reused or restored worktrees
// don't keep dead Tallpine config, preserving user-defined hooks.
func (p *Plugin) GetAgentHooks(ctx context.Context, cfg ports.WorkspaceHookConfig) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if strings.TrimSpace(cfg.WorkspacePath) == "" {
		return errors.New("codex.GetAgentHooks: WorkspacePath is required")
	}
	if err := removeLegacyWorkspaceHooks(cfg.WorkspacePath); err != nil {
		return fmt.Errorf("codex.GetAgentHooks: %w", err)
	}
	return nil
}

// UninstallHooks removes Tallpine's legacy Codex hooks from the workspace-local
// .codex/hooks.json file, leaving user-defined hooks untouched. A missing file
// is a no-op.
func (p *Plugin) UninstallHooks(ctx context.Context, workspacePath string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if strings.TrimSpace(workspacePath) == "" {
		return errors.New("codex.UninstallHooks: workspacePath is required")
	}
	if err := removeLegacyWorkspaceHooks(workspacePath); err != nil {
		return fmt.Errorf("codex.UninstallHooks: %w", err)
	}
	return nil
}

// removeLegacyWorkspaceHooks strips Tallpine-owned entries from a workspace-local
// hooks.json left behind by older Tallpine versions. Files without one are untouched.
func removeLegacyWorkspaceHooks(workspacePath string) error {
	hooksPath := codexHooksPath(workspacePath)
	if _, err := os.Stat(hooksPath); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	topLevel, rawHooks, err := readCodexHooks(hooksPath)
	if err != nil {
		return err
	}

	changed := false
	for event, raw := range rawHooks {
		var groups []codexMatcherGroup
		if err := json.Unmarshal(raw, &groups); err != nil {
			return fmt.Errorf("parse %s hooks: %w", event, err)
		}
		kept := removeCodexManagedHooks(groups)
		if countCodexHooks(kept) == countCodexHooks(groups) {
			continue
		}
		changed = true
		if len(kept) == 0 {
			delete(rawHooks, event)
			continue
		}
		data, err := json.Marshal(kept)
		if err != nil {
			return fmt.Errorf("encode %s hooks: %w", event, err)
		}
		rawHooks[event] = data
	}
	if !changed {
		return nil
	}
	return writeCodexHooks(hooksPath, topLevel, rawHooks)
}

// AreHooksInstalled reports whether any legacy Tallpine Codex hook is still present
// in the workspace-local hooks file. A missing file means none are installed.
func (p *Plugin) AreHooksInstalled(ctx context.Context, workspacePath string) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if strings.TrimSpace(workspacePath) == "" {
		return false, errors.New("codex.AreHooksInstalled: workspacePath is required")
	}

	hooksPath := codexHooksPath(workspacePath)
	if _, err := os.Stat(hooksPath); errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	_, rawHooks, err := readCodexHooks(hooksPath)
	if err != nil {
		return false, fmt.Errorf("codex.AreHooksInstalled: %w", err)
	}

	for event, raw := range rawHooks {
		var groups []codexMatcherGroup
		if err := json.Unmarshal(raw, &groups); err != nil {
			return false, fmt.Errorf("codex.AreHooksInstalled: parse %s hooks: %w", event, err)
		}
		for _, group := range groups {
			for _, hook := range group.Hooks {
				if isCodexManagedHook(hook.Command) {
					return true, nil
				}
			}
		}
	}
	return false, nil
}

func codexHooksPath(workspacePath string) string {
	return filepath.Join(workspacePath, codexHooksDirName, codexHooksFileName)
}

// readCodexHooks loads the hooks file into a top-level raw map plus the decoded
// "hooks" sub-map, preserving keys Tallpine doesn't manage. A missing or empty
// file yields empty maps.
func readCodexHooks(hooksPath string) (topLevel, rawHooks map[string]json.RawMessage, err error) {
	topLevel = map[string]json.RawMessage{}
	rawHooks = map[string]json.RawMessage{}

	data, err := os.ReadFile(hooksPath) //nolint:gosec // path built from caller-owned workspace dir
	if errors.Is(err, os.ErrNotExist) {
		return topLevel, rawHooks, nil
	}
	if err != nil {
		return nil, nil, fmt.Errorf("read %s: %w", hooksPath, err)
	}
	if strings.TrimSpace(string(data)) == "" {
		return topLevel, rawHooks, nil
	}
	if err := json.Unmarshal(data, &topLevel); err != nil {
		return nil, nil, fmt.Errorf("parse %s: %w", hooksPath, err)
	}
	if hooksRaw, ok := topLevel["hooks"]; ok {
		if err := json.Unmarshal(hooksRaw, &rawHooks); err != nil {
			return nil, nil, fmt.Errorf("parse hooks in %s: %w", hooksPath, err)
		}
	}
	return topLevel, rawHooks, nil
}

// writeCodexHooks folds rawHooks back into topLevel and writes the file. An
// empty hooks map drops the "hooks" key entirely.
func writeCodexHooks(hooksPath string, topLevel, rawHooks map[string]json.RawMessage) error {
	if len(rawHooks) == 0 {
		delete(topLevel, "hooks")
	} else {
		hooksJSON, err := json.Marshal(rawHooks)
		if err != nil {
			return fmt.Errorf("encode hooks: %w", err)
		}
		topLevel["hooks"] = hooksJSON
	}

	if err := os.MkdirAll(filepath.Dir(hooksPath), 0o750); err != nil {
		return fmt.Errorf("create hook dir: %w", err)
	}
	data, err := json.MarshalIndent(topLevel, "", "  ")
	if err != nil {
		return fmt.Errorf("encode %s: %w", hooksPath, err)
	}
	data = append(data, '\n')
	if err := hookutil.AtomicWriteFile(hooksPath, data, 0o600); err != nil {
		return fmt.Errorf("write %s: %w", hooksPath, err)
	}
	return nil
}

func isCodexManagedHook(command string) bool {
	return brand.IsHookCommand(command, codexHookCommandPrefix)
}

// countCodexHooks totals the hook entries across groups so the legacy cleanup
// can tell whether stripping Tallpine entries changed anything, including removals
// inside a group that survives.
func countCodexHooks(groups []codexMatcherGroup) int {
	total := 0
	for _, group := range groups {
		total += len(group.Hooks)
	}
	return total
}

// removeCodexManagedHooks strips Tallpine hook entries from every group,
// dropping any group left without hooks.
func removeCodexManagedHooks(groups []codexMatcherGroup) []codexMatcherGroup {
	result := make([]codexMatcherGroup, 0, len(groups))
	for _, group := range groups {
		kept := make([]codexHookEntry, 0, len(group.Hooks))
		for _, hook := range group.Hooks {
			if !isCodexManagedHook(hook.Command) {
				kept = append(kept, hook)
			}
		}
		if len(kept) > 0 {
			group.Hooks = kept
			result = append(result, group)
		}
	}
	return result
}
