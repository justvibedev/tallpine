package controllers_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"tallpine.eu/tallpine/backend/internal/apperr"
	"tallpine.eu/tallpine/backend/internal/config"
	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/httpd"
)

type fakeDesktopWorkspaceService struct {
	path string
	err  error
}

func (f fakeDesktopWorkspaceService) WorkspaceLocation(context.Context, domain.SessionID) (string, error) {
	return f.path, f.err
}

func (f fakeDesktopWorkspaceService) ArtifactLocation(context.Context, domain.SessionID) (string, error) {
	return f.path, f.err
}

func desktopWorkspaceServer(t *testing.T, svc fakeDesktopWorkspaceService) *httptest.Server {
	t.Helper()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	server := httptest.NewServer(httpd.NewRouterWithControl(config.Config{}, log, nil, httpd.APIDeps{
		SessionsDeps: httpd.SessionsDeps{DesktopWorkspaces: svc},
	}, httpd.ControlDeps{}))
	t.Cleanup(server.Close)
	return server
}

func TestDesktopWorkspaceLocationReturnsPathToLoopbackSupervisor(t *testing.T) {
	server := desktopWorkspaceServer(t, fakeDesktopWorkspaceService{path: "/tmp/tallpine/worktrees/tp-1"})
	body, status, headers := doRequest(t, server, http.MethodGet, "/api/v1/desktop/sessions/tp-1/workspace", "")
	assertJSON(t, headers)
	if status != http.StatusOK {
		t.Fatalf("GET desktop workspace = %d, want 200; body=%s", status, body)
	}
	if !containsAll(body, `"sessionId":"tp-1"`, `"workspacePath":"/tmp/tallpine/worktrees/tp-1"`) {
		t.Fatalf("unexpected body: %s", body)
	}
}

func TestDesktopWorkspaceLocationPreservesServiceNotFound(t *testing.T) {
	server := desktopWorkspaceServer(t, fakeDesktopWorkspaceService{
		err: apperr.NotFound("SESSION_WORKSPACE_NOT_FOUND", "Session workspace is not available"),
	})
	body, status, _ := doRequest(t, server, http.MethodGet, "/api/v1/desktop/sessions/tp-1/workspace", "")
	assertErrorCode(t, body, status, http.StatusNotFound, "SESSION_WORKSPACE_NOT_FOUND")
}

func TestDesktopWorkspaceLocationSurfacesServiceFailure(t *testing.T) {
	server := desktopWorkspaceServer(t, fakeDesktopWorkspaceService{err: errors.New("storage unavailable")})
	body, status, _ := doRequest(t, server, http.MethodGet, "/api/v1/desktop/sessions/tp-1/workspace", "")
	assertErrorCode(t, body, status, http.StatusInternalServerError, "INTERNAL_ERROR")
}

func TestDesktopArtifactLocationReturnsDirToLoopbackSupervisor(t *testing.T) {
	server := desktopWorkspaceServer(t, fakeDesktopWorkspaceService{path: "/tmp/tallpine/artifacts/tp-1"})
	body, status, headers := doRequest(t, server, http.MethodGet, "/api/v1/desktop/sessions/tp-1/artifacts", "")
	assertJSON(t, headers)
	if status != http.StatusOK {
		t.Fatalf("GET desktop artifacts = %d, want 200; body=%s", status, body)
	}
	if !containsAll(body, `"sessionId":"tp-1"`, `"artifactDir":"/tmp/tallpine/artifacts/tp-1"`) {
		t.Fatalf("unexpected body: %s", body)
	}
}

func TestDesktopArtifactLocationPreservesServiceNotFound(t *testing.T) {
	server := desktopWorkspaceServer(t, fakeDesktopWorkspaceService{
		err: apperr.NotFound("SESSION_ARTIFACTS_NOT_FOUND", "This session has no artifacts folder yet."),
	})
	body, status, _ := doRequest(t, server, http.MethodGet, "/api/v1/desktop/sessions/tp-1/artifacts", "")
	assertErrorCode(t, body, status, http.StatusNotFound, "SESSION_ARTIFACTS_NOT_FOUND")
}
