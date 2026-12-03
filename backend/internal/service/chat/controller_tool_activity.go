package chat

import (
	"context"
	"strings"
	"time"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
)

// Tool-use event names shared with the terminal hooks (lifecycle's tool
// flight and step ring read them), so a Chat session's tool calls feed the
// same activity facts a terminal session's hooks do.
const (
	toolStartedEvent = "pre-tool-use"
	toolDoneEvent    = "post-tool-use"
	toolFailedEvent  = "post-tool-use-failure"
)

// maxOpenTools bounds openTools so calls whose completion never arrives cannot
// grow it without bound; hitting it starts the set over.
const maxOpenTools = 128

// maxToolNameRunes bounds the tool label lifecycle stores per step.
const maxToolNameRunes = 80

// reportToolActivity reports the running primary turn's tool calls to
// lifecycle: the first started snapshot of a call as a tool start, its
// completion as a tool end. Lifecycle refreshes the session's last activity
// from them and the turn notifier watches them for calls that run too long
// (B868). Reasoning, plans and other non-tool activity are not tool calls.
func (c *Controller) reportToolActivity(ctx context.Context, event ports.ChatEvent, now time.Time) {
	if event.Kind != ports.ChatEventActivityStarted && event.Kind != ports.ChatEventActivityCompleted {
		return
	}
	switch event.ActivityKind {
	case domain.ActivityKindCommand, domain.ActivityKindFileChange, domain.ActivityKindMCPTool:
	default:
		return
	}
	if event.ProviderItemID == "" || event.ProviderTurnID == "" {
		return
	}
	name := strings.TrimSpace(event.Summary)
	if runes := []rune(name); len(runes) > maxToolNameRunes {
		name = string(runes[:maxToolNameRunes-1]) + "…"
	}
	if name == "" {
		name = string(event.ActivityKind)
	}
	c.mu.Lock()
	primary := event.ProviderTurnID == c.pendingTurnID &&
		(event.ProviderConversationID == "" || event.ProviderConversationID == c.conv.ProviderConversationID())
	startedName, open := c.openTools[event.ProviderItemID]
	toolEvent := ""
	switch {
	case !primary:
	case event.Kind == ports.ChatEventActivityStarted && !open:
		if c.openTools == nil || len(c.openTools) >= maxOpenTools {
			c.openTools = map[string]string{}
		}
		c.openTools[event.ProviderItemID] = name
		toolEvent = toolStartedEvent
	case event.Kind == ports.ChatEventActivityCompleted && open:
		delete(c.openTools, event.ProviderItemID)
		// The step lifecycle closes is keyed by id; keep the started label.
		name = startedName
		toolEvent = toolDoneEvent
		if event.ActivityStatus == domain.ActivityStatusFailed || event.ActivityStatus == domain.ActivityStatusCancelled {
			toolEvent = toolFailedEvent
		}
	}
	c.mu.Unlock()
	if toolEvent == "" {
		return
	}
	c.reportActivitySignal(ctx, ports.ActivitySignal{
		State: domain.ActivityActive, Event: toolEvent, Timestamp: now,
		ToolUseID: event.ProviderItemID, ToolName: name, ToolInput: approvalCommand(event.Detail),
	})
}

// closeOpenTools ends the tool calls still open when a primary turn starts or
// ends: a call the provider never completed cannot outlive its turn, and an
// open step would read as the session's current tool forever. Called while the
// session is still active, so lifecycle records each end.
func (c *Controller) closeOpenTools(ctx context.Context, now time.Time) {
	c.mu.Lock()
	open := c.openTools
	c.openTools = nil
	c.mu.Unlock()
	for id, name := range open {
		c.reportActivitySignal(ctx, ports.ActivitySignal{
			State: domain.ActivityActive, Event: toolFailedEvent, Timestamp: now, ToolUseID: id, ToolName: name,
		})
	}
}
