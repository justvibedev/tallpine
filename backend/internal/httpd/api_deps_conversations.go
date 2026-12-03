package httpd

import (
	"tallpine.eu/tallpine/backend/internal/httpd/controllers"
)

// ConversationsDeps backs Chat conversations, approvals, link previews and notifications.
type ConversationsDeps struct {
	// Conversations is nil until a Chat driver is wired; the controller then
	// answers 501 rather than panicking, matching the other optional surfaces.
	Conversations controllers.ConversationService
	// ApprovalNotifier records the notification for an orchestrator-answered prompt.
	ApprovalNotifier controllers.ApprovalNotifier
	// LinkPreview unfurls external URLs for the renderer's hover cards; nil
	// leaves the route answering 501.
	LinkPreview        controllers.LinkPreviewService
	Notifications      controllers.NotificationService
	NotificationStream controllers.NotificationStream
}
