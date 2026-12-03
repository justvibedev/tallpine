package cli

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func runSessionUsage(t *testing.T, body string) string {
	t.Helper()
	cfg := setConfigEnv(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/api/v1/sessions/kiro-1/usage" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, body)
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)
	writeRunFileFor(t, cfg, srv)
	out, errOut, err := executeCLI(t, Deps{ProcessAlive: func(int) bool { return true }}, "session", "usage", "kiro-1")
	if err != nil {
		t.Fatalf("session usage failed: %v stderr=%s", err, errOut)
	}
	return out
}

// A Kiro session's credits and context fill show, with a note that Kiro bills
// in credits rather than tokens.
func TestSessionUsageShowsKiroCreditsAndContext(t *testing.T) {
	out := runSessionUsage(t, `{"models":[{"model":"claude-sonnet-5.5","inputTokens":0,"cacheCreationTokens":0,"cacheReadTokens":0,"outputTokens":0,"credits":23.1675,"contextPercent":12,"turns":1}]}`)
	for _, want := range []string{"CONTEXT", "23.17", "12%", "Kiro reports credits, not tokens"} {
		if !strings.Contains(out, want) {
			t.Fatalf("output missing %q:\n%s", want, out)
		}
	}
}

// Token-reporting agents keep the table without the credits note.
func TestSessionUsageTokenRowsHaveNoCreditsNote(t *testing.T) {
	out := runSessionUsage(t, `{"models":[{"model":"claude-opus-5-5","inputTokens":10,"cacheCreationTokens":0,"cacheReadTokens":5,"outputTokens":3,"credits":0,"turns":2}]}`)
	if strings.Contains(out, "credits, not tokens") || !strings.Contains(out, "-") {
		t.Fatalf("unexpected output:\n%s", out)
	}
}
