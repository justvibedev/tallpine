package httpd

import (
	"tallpine.eu/tallpine/backend/internal/httpd/controllers"
)

// BacklogDeps backs the backlog, its runs and spawner, cues and automations.
type BacklogDeps struct {
	Backlog        controllers.BacklogService
	BacklogSpawner controllers.BacklogSpawner
	BacklogRuns    controllers.BacklogRunService
	Cues           controllers.CueService
	Automations    controllers.AutomationService
}
