package httpd

import (
	"tallpine.eu/tallpine/backend/internal/httpd/controllers"
)

// PlansDeps backs orchestrator planning: item plans, owner asks, durable intents and the merge digest.
type PlansDeps struct {
	// BacklogPlans serves item plans (B205); nil serves 501.
	BacklogPlans controllers.BacklogPlanService
	// OwnerAsks serves tracked owner asks (B698); nil serves 501.
	OwnerAsks controllers.OwnerAskService
	Intents   controllers.IntentStore
	Merges    controllers.MergesService
}
