package httpd

import (
	"tallpine.eu/tallpine/backend/internal/httpd/controllers"
)

// ShellDeps backs shell terminals, directory browsing, the browser panel and preview servers.
type ShellDeps struct {
	ShellTerminals           controllers.ShellTerminalService
	ShellPreviewCapabilities controllers.ShellPreviewCapabilityValidator
	Directories              controllers.DirectoryBrowserService
	BrowserLive              *BrowserLiveHub
	Browser                  controllers.BrowserService
	PreviewServer            controllers.ManagedPreviewServer
}
