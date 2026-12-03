package controllers_test

import (
	"bytes"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"tallpine.eu/tallpine/backend/internal/config"
	"tallpine.eu/tallpine/backend/internal/daemontoken"
	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/httpd"
	previewutil "tallpine.eu/tallpine/backend/internal/preview"
)

// TestSessionsAPI_PreviewOriginWorkspaceFileWinsOverArtifactNamespaceCollision
// covers the same __ao_artifacts__/ namespace collision as the legacy-route
// test above, but on the isolated-origin PreviewOrigin route — the primary
// Browser route the desktop app actually uses. A stored preview URL pointing
// at that literal path must resolve to the real workspace file that existed
// there before artifact previews did, not to the unrelated artifact
// directory content.
func TestSessionsAPI_PreviewOriginWorkspaceFileWinsOverArtifactNamespaceCollision(t *testing.T) {
	workspace := t.TempDir()
	collidingPath := filepath.Join(workspace, "__ao_artifacts__", "index.html")
	if err := os.MkdirAll(filepath.Dir(collidingPath), 0o755); err != nil {
		t.Fatalf("mkdir workspace collision dir: %v", err)
	}
	if err := os.WriteFile(collidingPath, []byte("workspace content"), 0o644); err != nil {
		t.Fatalf("write workspace file: %v", err)
	}

	artifactDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(artifactDir, "index.html"), []byte("artifact content"), 0o644); err != nil {
		t.Fatalf("write artifact file: %v", err)
	}

	svc := newFakeSessionService()
	s := svc.sessions["tp-1"]
	s.Metadata.WorkspacePath = workspace
	s.Metadata.ArtifactDir = artifactDir
	svc.sessions["tp-1"] = s
	srv := newSessionTestServer(t, svc)

	previewURL, err := previewutil.FileURL(srv.URL, "tp-1", "__ao_artifacts__/index.html")
	if err != nil {
		t.Fatalf("build preview URL: %v", err)
	}
	s = svc.sessions["tp-1"]
	s.Metadata.PreviewURL = previewURL
	svc.sessions["tp-1"] = s

	body, status, _ := doPreviewOriginRequest(t, srv, previewURL, "/")
	if status != http.StatusOK {
		t.Fatalf("GET preview origin = %d, want 200; body=%s", status, body)
	}
	if !bytes.Contains(body, []byte("workspace content")) {
		t.Fatalf("served body = %q, want the colliding workspace file's content, not the artifact directory's", body)
	}
}

// TestSessionsAPI_PreviewOriginArtifactLinkRequestPathWorkspaceFileWins covers
// the fast path in previewOriginEntry that decodes __ao_artifacts__/ directly
// from the incoming request path (added for the Summary panel's artifact
// links, which are built via previewutil.FileURL and navigated to directly —
// independent of any stored session.Metadata.PreviewURL). The sibling test
// above only exercises requestPath "/" against a stored PreviewURL and does
// not reach this fast path at all, so it could not have caught this: a real
// workspace file at the literal requested __ao_artifacts__/ path must still
// win over the artifact directory here too.
func TestSessionsAPI_PreviewOriginArtifactLinkRequestPathWorkspaceFileWins(t *testing.T) {
	workspace := t.TempDir()
	collidingPath := filepath.Join(workspace, "__ao_artifacts__", "index.html")
	if err := os.MkdirAll(filepath.Dir(collidingPath), 0o755); err != nil {
		t.Fatalf("mkdir workspace collision dir: %v", err)
	}
	if err := os.WriteFile(collidingPath, []byte("workspace content"), 0o644); err != nil {
		t.Fatalf("write workspace file: %v", err)
	}

	artifactDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(artifactDir, "index.html"), []byte("artifact content"), 0o644); err != nil {
		t.Fatalf("write artifact file: %v", err)
	}

	svc := newFakeSessionService()
	s := svc.sessions["tp-1"]
	s.Metadata.WorkspacePath = workspace
	s.Metadata.ArtifactDir = artifactDir
	// No PreviewURL stored: an artifact-panel link navigates directly to the
	// origin with the scope encoded in the request path itself.
	svc.sessions["tp-1"] = s
	srv := newSessionTestServer(t, svc)

	linkURL, err := previewutil.FileURL(srv.URL, "tp-1", "__ao_artifacts__/index.html")
	if err != nil {
		t.Fatalf("build artifact link URL: %v", err)
	}

	body, status, _ := doPreviewOriginRequest(t, srv, linkURL, "/__ao_artifacts__/index.html")
	if status != http.StatusOK {
		t.Fatalf("GET artifact link = %d, want 200; body=%s", status, body)
	}
	if !bytes.Contains(body, []byte("workspace content")) {
		t.Fatalf("served body = %q, want the colliding workspace file's content, not the artifact directory's", body)
	}
}

func TestSessionsAPI_PreviewOriginResolvesRootRelativeAssetsFromEntryDirectory(t *testing.T) {
	svc := newFakeSessionService()
	workspace := t.TempDir()
	for _, dir := range []string{
		filepath.Join(workspace, "dist", "assets"),
		filepath.Join(workspace, "dist", "fonts"),
		filepath.Join(workspace, "assets"),
	} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", dir, err)
		}
	}
	files := map[string]string{
		filepath.Join(workspace, "dist", "index.html"):         `<link rel="stylesheet" href="/assets/app.css"><script type="module" src="/assets/app.js"></script>`,
		filepath.Join(workspace, "dist", "assets", "app.css"):  `@font-face { src: url("/fonts/app.woff2") }`,
		filepath.Join(workspace, "dist", "assets", "app.js"):   `document.body.dataset.loaded = "yes"`,
		filepath.Join(workspace, "dist", "fonts", "app.woff2"): "preview-font",
		// A conflicting workspace-root asset proves /assets is mounted relative
		// to the selected deployment directory, not the workspace root.
		filepath.Join(workspace, "assets", "app.css"): "wrong-root",
	}
	for file, contents := range files {
		if err := os.WriteFile(file, []byte(contents), 0o644); err != nil {
			t.Fatalf("write %s: %v", file, err)
		}
	}
	s := svc.sessions["tp-1"]
	s.Metadata = domain.SessionMetadata{WorkspacePath: workspace}
	svc.sessions["tp-1"] = s
	srv := newSessionTestServer(t, svc)

	body, status, _ := doRequest(t, srv, http.MethodPost, "/api/v1/sessions/tp-1/preview", `{"url":"./dist/index.html"}`)
	if status != http.StatusOK {
		t.Fatalf("set preview = %d, want 200; body=%s", status, body)
	}
	var resp struct {
		Session struct {
			PreviewURL string `json:"previewUrl"`
		} `json:"session"`
	}
	mustJSON(t, body, &resp)

	for requestPath, want := range map[string]string{
		"/":                   `/assets/app.css`,
		"/assets/app.css":     `/fonts/app.woff2`,
		"/dist/assets/app.js": `dataset.loaded`,
		"/fonts/app.woff2":    `preview-font`,
	} {
		assetBody, assetStatus, _ := doPreviewOriginRequest(t, srv, resp.Session.PreviewURL, requestPath)
		if assetStatus != http.StatusOK {
			t.Errorf("GET %s = %d, want 200; body=%s", requestPath, assetStatus, assetBody)
			continue
		}
		if !strings.Contains(string(assetBody), want) {
			t.Errorf("GET %s body = %q, want content containing %q", requestPath, assetBody, want)
		}
	}

	// Retain the old API route as a compatibility surface for stored URLs and
	// external callers while new previews use the isolated origin.
	legacyBody, legacyStatus, _ := doRequest(t, srv, http.MethodGet, "/api/v1/sessions/tp-1/preview/files/dist/assets/app.css", "")
	if legacyStatus != http.StatusOK || !strings.Contains(string(legacyBody), "/fonts/app.woff2") {
		t.Fatalf("legacy preview route = %d, body=%q; want existing file response", legacyStatus, legacyBody)
	}
}

func TestSessionsAPI_PreviewOriginErrorContract(t *testing.T) {
	svc := newFakeSessionService()
	workspace := t.TempDir()
	if err := os.WriteFile(filepath.Join(workspace, "index.html"), []byte("preview"), 0o644); err != nil {
		t.Fatalf("write index: %v", err)
	}
	s := svc.sessions["tp-1"]
	s.Metadata = domain.SessionMetadata{WorkspacePath: workspace}
	svc.sessions["tp-1"] = s
	srv := newSessionTestServer(t, svc)
	validURL := mustPreviewFileURL(t, srv, "tp-1", "index.html")

	tests := []struct {
		name       string
		method     string
		previewURL string
		path       string
		wantStatus int
		wantCode   string
		wantAllow  string
	}{
		{name: "method", method: http.MethodPost, previewURL: validURL, path: "/", wantStatus: http.StatusMethodNotAllowed, wantCode: "METHOD_NOT_ALLOWED", wantAllow: "GET, HEAD"},
		{name: "unknown session", method: http.MethodGet, previewURL: mustPreviewFileURL(t, srv, "tallpine-missing", "index.html"), path: "/", wantStatus: http.StatusNotFound, wantCode: "SESSION_NOT_FOUND"},
		{name: "missing asset", method: http.MethodGet, previewURL: validURL, path: "/missing.css", wantStatus: http.StatusNotFound, wantCode: "PREVIEW_FILE_NOT_FOUND"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			body, status, headers := doPreviewOriginMethod(t, srv, tc.method, tc.previewURL, tc.path)
			if status != tc.wantStatus {
				t.Fatalf("status = %d, want %d; body=%s", status, tc.wantStatus, body)
			}
			if got := headers.Get("Allow"); got != tc.wantAllow {
				t.Fatalf("Allow = %q, want %q", got, tc.wantAllow)
			}
			var got struct {
				Code      string `json:"code"`
				RequestID string `json:"requestId"`
			}
			mustJSON(t, body, &got)
			if got.Code != tc.wantCode || got.RequestID == "" {
				t.Fatalf("error = %#v, want code %q and requestId", got, tc.wantCode)
			}
		})
	}

	empty := t.TempDir()
	s = svc.sessions["tp-1"]
	s.Metadata = domain.SessionMetadata{WorkspacePath: empty}
	svc.sessions["tp-1"] = s
	body, status, _ := doPreviewOriginRequest(t, srv, validURL, "/")
	assertErrorCode(t, body, status, http.StatusNotFound, "NO_PREVIEW_ENTRY")
}

func TestSessionsAPI_PreviewOriginsIsolateConcurrentSessionsAndSurviveRouterRestart(t *testing.T) {
	svc := newFakeSessionService()
	previewURLs := make(map[domain.SessionID]string)
	for _, tc := range []struct {
		id      domain.SessionID
		content string
	}{{id: "tp-1", content: "session-one"}, {id: "tp-2", content: "session-two"}} {
		workspace := t.TempDir()
		if err := os.WriteFile(filepath.Join(workspace, "index.html"), []byte(`<link rel="stylesheet" href="/theme.css">`), 0o644); err != nil {
			t.Fatalf("write index: %v", err)
		}
		if err := os.WriteFile(filepath.Join(workspace, "theme.css"), []byte(tc.content), 0o644); err != nil {
			t.Fatalf("write theme: %v", err)
		}
		s := domain.Session{SessionRecord: domain.SessionRecord{ID: tc.id, Kind: domain.KindWorker}}
		s.Metadata = domain.SessionMetadata{WorkspacePath: workspace}
		svc.sessions[tc.id] = s
	}

	srv := newSessionTestServer(t, svc)
	for id := range svc.sessions {
		body, status, _ := doRequest(t, srv, http.MethodPost, "/api/v1/sessions/"+string(id)+"/preview", `{}`)
		if status != http.StatusOK {
			t.Fatalf("set preview %s = %d, want 200; body=%s", id, status, body)
		}
		var resp struct {
			Session struct {
				PreviewURL string `json:"previewUrl"`
			} `json:"session"`
		}
		mustJSON(t, body, &resp)
		previewURLs[id] = resp.Session.PreviewURL
	}

	for id, want := range map[domain.SessionID]string{"tp-1": "session-one", "tp-2": "session-two"} {
		body, status, _ := doPreviewOriginRequest(t, srv, previewURLs[id], "/theme.css")
		if status != http.StatusOK || string(body) != want {
			t.Fatalf("session %s asset = %d, %q; want 200, %q", id, status, body, want)
		}
	}

	// A new router has no in-memory preview registry. The persisted URL and
	// session workspace are sufficient to reconstruct the same virtual root.
	restarted := newSessionTestServer(t, svc)
	body, status, _ := doPreviewOriginRequest(t, restarted, previewURLs["tp-1"], "/theme.css")
	if status != http.StatusOK || string(body) != "session-one" {
		t.Fatalf("asset after router restart = %d, %q; want 200, session-one", status, body)
	}
}

// A preview origin mounts the stored entry's directory at its root, so a URL
// that names no secret can still resolve into a credential directory. Without
// the install token, the served path itself must not be a secret.
func TestPreviewOriginHidesSecretEntryDirectoryFromTokenlessReads(t *testing.T) {
	const token = "preview-install-token-0123456789abcdef"
	workspace := t.TempDir()
	for file, text := range map[string]string{
		".aws/report.html":             "private report",
		".aws/credentials":             "secret",
		".storybook-static/index.html": "storybook",
	} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(workspace, file)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(workspace, file), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	svc := newFakeSessionService()
	s := svc.sessions["tp-1"]
	s.Metadata = domain.SessionMetadata{WorkspacePath: workspace, PreviewURL: ".aws/report.html"}
	svc.sessions["tp-1"] = s
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	srv := httptest.NewServer(httpd.NewRouterWithControl(config.Config{AllowedOrigins: []string{"app://renderer"}}, log, nil,
		httpd.APIDeps{SessionsDeps: httpd.SessionsDeps{Sessions: svc}}, httpd.ControlDeps{DaemonToken: token}))
	t.Cleanup(srv.Close)
	previewURL, err := previewutil.FileURL(srv.URL, "tp-1", ".aws/report.html")
	if err != nil {
		t.Fatal(err)
	}
	preview, _ := url.Parse(previewURL)

	get := func(path string, withToken bool) (int, string) {
		t.Helper()
		req, err := http.NewRequest(http.MethodGet, srv.URL+path, http.NoBody)
		if err != nil {
			t.Fatal(err)
		}
		req.Host = preview.Host
		if withToken {
			req.Header.Set(daemontoken.Header, token)
		}
		resp, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(body)
	}
	for _, path := range []string{"/", "/report.html", "/credentials"} {
		if status, body := get(path, false); status != http.StatusNotFound || !strings.Contains(body, "PREVIEW_FILE_NOT_FOUND") {
			t.Errorf("tokenless GET %s = %d %q, want the missing-file 404", path, status, body)
		}
	}
	if status, body := get("/credentials", true); status != http.StatusOK || body != "secret" {
		t.Fatalf("GET /credentials with the token = %d %q", status, body)
	}

	// An ordinary dot-directory entry still serves without the token.
	s.Metadata.PreviewURL = ".storybook-static/index.html"
	svc.sessions["tp-1"] = s
	if status, body := get("/", false); status != http.StatusOK || body != "storybook" {
		t.Fatalf("tokenless GET / of a .storybook-static entry = %d %q", status, body)
	}
}

// The desktop Browser tab opens workspace-file links as
// /preview/files/<path> without the install token (useSessionBrowserLink ->
// openInBrowser(attachmentURL(...))). Ordinary dotfiles must still serve there;
// only credential-bearing files are refused.
func TestBrowserTabWorkspaceFileLinksServeOrdinaryDotfilesTokenless(t *testing.T) {
	workspace := t.TempDir()
	for file, text := range map[string]string{
		".github/workflows/ci.yml":    "on: push",
		".claude/settings.json":       "{}",
		".env.example":                "API_KEY=",
		".tallpine/attachments/a.txt": "attached",
		".env":                        "API_KEY=secret",
		".tallpine/launch.json":       "{}",
		".git/config":                 "[remote]",
		"index.html":                  "<p>hi</p>",
	} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(workspace, file)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(workspace, file), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	svc := newFakeSessionService()
	s := svc.sessions["tp-1"]
	s.Metadata = domain.SessionMetadata{WorkspacePath: workspace}
	svc.sessions["tp-1"] = s
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	srv := httptest.NewServer(httpd.NewRouterWithControl(config.Config{AllowedOrigins: []string{"app://renderer"}}, log, nil,
		httpd.APIDeps{SessionsDeps: httpd.SessionsDeps{Sessions: svc}}, httpd.ControlDeps{DaemonToken: "browser-tab-install-token-0123456789"}))
	t.Cleanup(srv.Close)
	for file, want := range map[string]string{
		".github/workflows/ci.yml":    "on: push",
		".claude/settings.json":       "{}",
		".env.example":                "API_KEY=",
		".tallpine/attachments/a.txt": "attached",
		".env":                        "",
		".tallpine/launch.json":       "",
		".git/config":                 "",
	} {
		// The Browser tab loads the isolated origin the daemon handed out,
		// which carries the session capability and needs no token.
		origin, err := previewutil.FileURL(srv.URL, "tp-1", "index.html")
		if err != nil {
			t.Fatal(err)
		}
		body, status, _ := doPreviewOriginRequest(t, srv, origin, "/"+file)
		if want == "" {
			if status != http.StatusNotFound || !strings.Contains(string(body), "PREVIEW_FILE_NOT_FOUND") {
				t.Errorf("tokenless %s = %d %s, want the missing-file 404", file, status, body)
			}
			continue
		}
		if status != http.StatusOK || string(body) != want {
			t.Errorf("tokenless %s = %d %q, want 200 %q", file, status, body, want)
		}
	}
}
