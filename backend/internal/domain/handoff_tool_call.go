package domain

import (
	"bytes"
	"encoding/json"
	"strings"
)

// Limits on what `tallpine session history` carries of a turn's tool calls. A
// long turn runs hundreds of tools whose output alone could fill a page, so each
// call keeps a clipped input and output and a turn keeps only its latest calls.
const (
	HandoffToolCallLimit     = 40
	handoffToolInputLimit    = 300
	handoffToolOutputLimit   = 600
	handoffToolFileListLimit = 20
)

// HandoffToolCallFromActivity reads one timeline activity as a tool call: a
// shell command, a file change, an MCP or other agent tool, or an error the
// provider reported. Any other activity (reasoning, plan, usage, approvals,
// system markers) is not a tool call and reports false.
//
// It reads the provider-neutral detail every chat driver writes: `command` for
// commands, `files[].path` for file changes, `arguments` (Codex) or `input`
// (ACP: Claude, Kiro, OpenCode) for tools, and `output`, `result`, `error` or
// `message` for what came back.
func HandoffToolCallFromActivity(activity ConversationActivity) (HandoffToolCall, bool) {
	switch activity.Kind {
	case ActivityKindCommand, ActivityKindFileChange, ActivityKindMCPTool, ActivityKindError:
	default:
		return HandoffToolCall{}, false
	}
	var detail map[string]json.RawMessage
	_ = json.Unmarshal(activity.Detail, &detail)
	call := HandoffToolCall{Kind: activity.Kind, Status: activity.Status, Summary: strings.TrimSpace(activity.Summary)}
	var input string
	switch activity.Kind {
	case ActivityKindCommand:
		input = detailText(detail["command"])
	case ActivityKindFileChange:
		input = fileChangePaths(detail["files"])
	case ActivityKindMCPTool:
		input = detailText(detail["arguments"])
		if input == "" {
			input = detailText(detail["input"])
		}
	}
	call.Input = clipHandoffText(strings.Join(strings.Fields(SanitizeControlChars(input)), " "), handoffToolInputLimit, handoffLineClipMarker)
	output := activity.CommandOutput
	for _, key := range []string{"output", "result", "error", "message"} {
		if strings.TrimSpace(output) != "" {
			break
		}
		output = detailText(detail[key])
	}
	if activity.Kind == ActivityKindError && output == call.Summary {
		output = ""
	}
	call.Output = clipHandoffText(strings.TrimSpace(SanitizeControlChars(output)), handoffToolOutputLimit, handoffClipMarker)
	return call, true
}

// detailText is a detail value as text: a JSON string unquoted, anything else
// but null as compact JSON.
func detailText(raw json.RawMessage) string {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return ""
	}
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return text
	}
	var compact bytes.Buffer
	if json.Compact(&compact, raw) != nil {
		return string(raw)
	}
	return compact.String()
}

func fileChangePaths(raw json.RawMessage) string {
	var files []struct {
		Path string `json:"path"`
	}
	if json.Unmarshal(raw, &files) != nil {
		return ""
	}
	paths := make([]string, 0, min(len(files), handoffToolFileListLimit))
	for _, file := range files {
		if path := strings.TrimSpace(file.Path); path != "" && len(paths) < handoffToolFileListLimit {
			paths = append(paths, path)
		}
	}
	return strings.Join(paths, ", ")
}
