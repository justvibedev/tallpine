package httpd

import (
	"tallpine.eu/tallpine/backend/internal/httpd/controllers"
	"tallpine.eu/tallpine/backend/internal/peeradmit"
	"tallpine.eu/tallpine/backend/internal/presence"
)

// MobileDeps backs the phone: the mobile controller, pairing identity, push, presence and the device roster.
type MobileDeps struct {
	Mobile *controllers.MobileController
	// MobileFeatureEnabled is the mobile feature flag; see ControlDeps.
	MobileFeatureEnabled func() bool
	// Presence tracks which mobile devices are currently running the app.
	// Nil disables presence tracking (the roster then reports every device offline).
	Presence *presence.Tracker
	// DeviceRoster and DeviceLive back the desktop-only mobile device roster.
	DeviceRoster controllers.DeviceRoster
	DeviceLive   controllers.LiveSet
	// HostID is this machine's stable, machine-bound identity, served by the
	// unauthenticated GET /api/v1/identity probe so a phone can confirm which
	// machine answered before presenting a credential.
	HostID string
	// Endpoints reports how this daemon can currently be reached, for the
	// phone's endpoint-refresh route.
	Endpoints controllers.EndpointSource
	Push      controllers.PushRegistry
	// PeerCheck records which processes present daemon tokens (B631). Nil
	// records nothing.
	PeerCheck *peeradmit.Checker
}
