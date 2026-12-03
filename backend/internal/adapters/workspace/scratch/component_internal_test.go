package scratch

import (
	"context"
	"testing"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
)

// validatePathComponent keeps scratch's exact messages after moving onto
// pathx.ValidateComponent, including rejecting a blank value.
func TestValidatePathComponentMessages(t *testing.T) {
	cases := []struct{ value, want string }{
		{"", "scratch workspace: session id is required"},
		{"   ", "scratch workspace: session id is required"},
		{".", `scratch workspace: session id "." must not contain path separators or traversal components`},
		{"..", `scratch workspace: session id ".." must not contain path separators or traversal components`},
		{"a/b", `scratch workspace: session id "a/b" must not contain path separators or traversal components`},
		{`a\b`, `scratch workspace: session id "a\\b" must not contain path separators or traversal components`},
		{"a\x00b", `scratch workspace: session id "a\x00b" must not contain path separators or traversal components`},
		{"sess-1", ""},
	}
	for _, tc := range cases {
		err := validatePathComponent("session id", tc.value)
		got := ""
		if err != nil {
			got = err.Error()
		}
		if got != tc.want {
			t.Errorf("validatePathComponent(%q) = %q, want %q", tc.value, got, tc.want)
		}
	}
}

// A whitespace-only id gets past the == "" guards in managedPath, so only the
// component rule stops it from naming the role directory itself.
func TestWorkspaceRejectsBlankIDs(t *testing.T) {
	ws, err := New(Options{ManagedRoot: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	for _, cfg := range []ports.WorkspaceConfig{
		{ProjectID: "proj", SessionID: "  ", Kind: domain.KindWorker},
		{ProjectID: " ", SessionID: "sess", Kind: domain.KindWorker},
	} {
		if _, err := ws.Create(context.Background(), cfg); err == nil {
			t.Errorf("Create(%+v) succeeded, want blank id rejected", cfg)
		}
	}
}
