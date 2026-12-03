package httpd

import (
	"io"
	"log/slog"
	"net/http"
	"sort"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"tallpine.eu/tallpine/backend/internal/config"
	"tallpine.eu/tallpine/backend/internal/httpd/controllers"
)

// normalizeRoutePattern blanks parameter names (routeParam, in
// lan_plain_refused_test.go): rule patterns and mounted routes may name the
// same segment differently ({id} vs {projectId}).
func normalizeRoutePattern(pattern string) string {
	return routeParam.ReplaceAllString(pattern, "{}")
}

// mountedAPIRoutes chi-walks the real router, as apispec's
// TestRouteSpecParity does, and returns "METHOD /normalized/route" keys.
func mountedAPIRoutes(t *testing.T) map[string]bool {
	t.Helper()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	deps := APIDeps{MobileDeps: MobileDeps{Mobile: &controllers.MobileController{}}}
	router := NewRouterWithControl(config.Config{}, log, nil, deps, ControlDeps{})
	mounted := map[string]bool{}
	err := chi.Walk(router, func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		mounted[strings.ToUpper(method)+" "+normalizeRoutePattern(route)] = true
		return nil
	})
	if err != nil {
		t.Fatalf("walk routes: %v", err)
	}
	if len(mounted) == 0 {
		t.Fatal("no routes mounted; router wiring changed?")
	}
	return mounted
}

// unmountedAgentRules lists every method+pattern of rules that no mounted route
// serves.
func unmountedAgentRules(rules []agentRule, mounted map[string]bool) []string {
	var missing []string
	for _, rule := range rules {
		for _, method := range strings.Split(rule.methods, ",") {
			key := method + " " + normalizeRoutePattern(rule.pattern)
			if !mounted[key] {
				missing = append(missing, key)
			}
		}
	}
	sort.Strings(missing)
	return missing
}

// Every agentRules entry names a route the daemon actually mounts, so a route
// rename or a typo in the security table cannot silently leave a rule that
// matches nothing (and the renamed route closed or, worse, a stale rule open
// for a later route of that shape).
func TestAgentRulesMatchMountedRoutes(t *testing.T) {
	mounted := mountedAPIRoutes(t)
	if missing := unmountedAgentRules(agentRules, mounted); len(missing) > 0 {
		t.Fatalf("agentRules entries with no mounted route:\n  %s", strings.Join(missing, "\n  "))
	}
}

// The check itself fails when a rule's path is renamed.
func TestAgentRulesRouteCheckCatchesRename(t *testing.T) {
	mounted := mountedAPIRoutes(t)
	renamed := append([]agentRule(nil), agentRules...)
	renamed[0].pattern += "-renamed"
	if missing := unmountedAgentRules(renamed, mounted); len(missing) != 1 {
		t.Fatalf("renamed rule not reported: %v", missing)
	}
}
