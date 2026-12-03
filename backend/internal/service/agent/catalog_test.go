package agent

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
)

func successfulModelDiscoverer() *fakeModelDiscoverer {
	return &fakeModelDiscoverer{version: "v1", catalog: ports.AgentModelCatalog{
		SelectionMode: ports.ModelSelectionCatalog,
		Models:        []ports.AgentModelInfo{{ID: "model-one", Label: "Model One"}},
		AllowCustom:   true,
		Source:        "cli",
	}}
}

func cachedModelRecord(t *testing.T, agentID, _ string, validatedAt time.Time, stale bool) ports.CachedAgentModelCatalog {
	t.Helper()
	catalog := ports.AgentModelCatalog{
		AgentID: agentID, SelectionMode: ports.ModelSelectionCatalog,
		Models: []ports.AgentModelInfo{{ID: "cached-model"}}, AllowCustom: true,
		Source: "cli", FetchedAt: validatedAt, ValidatedAt: validatedAt, Stale: stale,
	}
	data, err := json.Marshal(catalog)
	if err != nil {
		t.Fatal(err)
	}
	return ports.CachedAgentModelCatalog{AgentID: agentID, CatalogJSON: string(data), FetchedAt: validatedAt}
}

// Catalog browsing must not wait on recency hints used only by task pickers.
type forbiddenCatalogSessionLookup struct{}

func (forbiddenCatalogSessionLookup) ListAllSessions(context.Context) ([]domain.SessionRecord, error) {
	panic("catalog-only read scanned session history")
}
