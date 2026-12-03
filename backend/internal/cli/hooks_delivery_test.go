package cli

import (
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/httpd/apitypes"
	"tallpine.eu/tallpine/backend/internal/runfile"
)

func TestHooks_DaemonDownIsBestEffort(t *testing.T) {
	t.Setenv("TALLPINE_SESSION_ID", "tp-7")
	setConfigEnv(t) // no run-file written: daemon is "not running"

	_, _, err := executeCLI(t, Deps{
		In: strings.NewReader(`{"reason":"logout"}`),
	}, "hooks", "claude-code", "session-end")
	if err != nil {
		t.Fatalf("hooks must be best-effort (exit 0) when the daemon is down, got: %v", err)
	}
}

// TestHooks_DeliveryFailureGoesToHooksLog covers the durable failure sink:
// agents swallow hook stderr, so a delivery failure must also land in
// $TALLPINE_DATA_DIR/hooks.log — and a delivered hook must not write the file at all.
func TestHooks_DeliveryFailureGoesToHooksLog(t *testing.T) {
	cases := []struct {
		name    string
		status  int
		body    string
		wantLog bool
		wantIn  []string
	}{
		{
			name:    "daemon error is appended",
			status:  http.StatusInternalServerError,
			body:    `{"error":"internal","code":"BOOM","message":"boom"}`,
			wantLog: true,
			wantIn:  []string{"tallpine hooks claude-code session-end", "session=tp-7"},
		},
		{
			name:   "successful delivery writes nothing",
			status: http.StatusOK,
			body:   `{"ok":true}`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("TALLPINE_SESSION_ID", "tp-7")
			cfg := setConfigEnv(t)
			srv, _ := activityServer(t, tc.status, tc.body)
			writeRunFileFor(t, cfg, srv)

			_, _, err := executeCLI(t, Deps{
				In:           strings.NewReader(`{"reason":"logout"}`),
				ProcessAlive: func(int) bool { return true },
			}, "hooks", "claude-code", "session-end")
			if err != nil {
				t.Fatalf("hooks must exit 0, got: %v", err)
			}

			logPath := filepath.Join(cfg.dataDir, "hooks.log")
			data, err := os.ReadFile(logPath)
			if !tc.wantLog {
				if !errors.Is(err, fs.ErrNotExist) {
					t.Fatalf("hooks.log should not exist after a delivered hook, got err=%v data=%q", err, data)
				}
				return
			}
			if err != nil {
				t.Fatalf("hooks.log not written: %v", err)
			}
			for _, want := range tc.wantIn {
				if !strings.Contains(string(data), want) {
					t.Errorf("hooks.log missing %q:\n%s", want, data)
				}
			}
		})
	}
}

// TestHooks_HooksLogTruncatesPastCap asserts the size guard: an append against
// a hooks.log already past the cap truncates it first, so a persistently
// failing hook cannot grow the file without bound.
func TestHooks_HooksLogTruncatesPastCap(t *testing.T) {
	t.Setenv("TALLPINE_SESSION_ID", "tp-7")
	cfg := setConfigEnv(t) // no run file written: every delivery fails
	logPath := filepath.Join(cfg.dataDir, "hooks.log")
	if err := os.MkdirAll(cfg.dataDir, 0o750); err != nil {
		t.Fatal(err)
	}
	oversized := strings.Repeat("x", maxHooksLogBytes+1)
	if err := os.WriteFile(logPath, []byte(oversized), 0o600); err != nil {
		t.Fatal(err)
	}

	_, _, err := executeCLI(t, Deps{
		In: strings.NewReader(`{"reason":"logout"}`),
	}, "hooks", "claude-code", "session-end")
	if err != nil {
		t.Fatalf("hooks must exit 0, got: %v", err)
	}

	data, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(data) > maxHooksLogBytes {
		t.Fatalf("hooks.log = %d bytes, want truncated below the %d cap", len(data), maxHooksLogBytes)
	}
	if !strings.Contains(string(data), "tallpine hooks claude-code session-end") {
		t.Errorf("truncated hooks.log missing the new failure line:\n%s", data)
	}
}

func TestHooks_DaemonErrorIsSwallowed(t *testing.T) {
	t.Setenv("TALLPINE_SESSION_ID", "tp-7")
	cfg := setConfigEnv(t)
	srv, _ := activityServer(t, http.StatusInternalServerError,
		`{"error":"internal","code":"BOOM","message":"boom"}`)
	writeRunFileFor(t, cfg, srv)

	_, errOut, err := executeCLI(t, Deps{
		In:           strings.NewReader(`{"reason":"logout"}`),
		ProcessAlive: func(int) bool { return true },
	}, "hooks", "claude-code", "session-end")
	if err != nil {
		t.Fatalf("hooks must exit 0 even on a daemon error, got: %v", err)
	}
	if !strings.Contains(errOut, "tallpine hooks") {
		t.Errorf("expected the failure surfaced to stderr, got %q", errOut)
	}
}

func TestHooks_DaemonNotRunningStaysOutOfStderr(t *testing.T) {
	cases := []struct {
		name  string
		setup func(t *testing.T, cfg testConfig)
		alive func(int) bool
	}{
		{
			name: "stale run-file",
			setup: func(t *testing.T, cfg testConfig) {
				if err := runfile.Write(cfg.runFile, runfile.Info{
					PID: 999999, Port: 3101, StartedAt: time.Unix(100, 0).UTC(),
				}); err != nil {
					t.Fatalf("write run-file: %v", err)
				}
			},
			alive: func(int) bool { return false },
		},
		{
			name:  "no run-file",
			setup: func(t *testing.T, cfg testConfig) {},
			alive: func(int) bool { return true },
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("TALLPINE_SESSION_ID", "tp-7")
			cfg := setConfigEnv(t)
			tc.setup(t, cfg)

			_, errOut, err := executeCLI(t, Deps{
				In:           strings.NewReader(`{"reason":"logout"}`),
				ProcessAlive: tc.alive,
			}, "hooks", "claude-code", "session-end")
			if err != nil {
				t.Fatalf("hooks must exit 0 when the daemon is down, got: %v", err)
			}
			if errOut != "" {
				t.Errorf("daemon-down must not reach the agent's stderr, got %q", errOut)
			}

			logged, err := os.ReadFile(filepath.Join(cfg.dataDir, hooksLogName))
			if err != nil {
				t.Fatalf("daemon-down must still be recorded in hooks.log: %v", err)
			}
			if !strings.Contains(string(logged), "daemon is not running") {
				t.Errorf("hooks.log missing the daemon-down notice, got %q", logged)
			}
		})
	}
}

func TestHooksSessionDeliveryPreservesCoordinationOrigin(t *testing.T) {
	t.Setenv("TALLPINE_SESSION_ID", "tallpine-worker")
	t.Setenv("TALLPINE_RUNTIME_LAUNCH_ID", "launch-1")
	cfg := setConfigEnv(t)
	srv, capture := activityServer(t, http.StatusOK, `{"ok":true}`)
	writeRunFileFor(t, cfg, srv)
	payload, _ := json.Marshal(map[string]string{"session_id": "native-1", "prompt": domain.WrapSessionDelivery("session-send:1", "orchestrator direction")})
	_, _, err := executeCLI(t, Deps{In: strings.NewReader(string(payload)), ProcessAlive: func(int) bool { return true }}, "hooks", "claude-code", "user-prompt-submit")
	if err != nil {
		t.Fatal(err)
	}
	var req apitypes.SetActivityRequest
	if err := json.Unmarshal([]byte(capture.body), &req); err != nil {
		t.Fatal(err)
	}
	if req.ConversationCheckpointOrigin != "coordination" || req.CoordinationID != "session-send:1" || req.LatestUserPrompt != "" {
		t.Fatalf("hook facts=%+v", req)
	}
}

func TestHooks_StalledDaemonFailsOpenWithinBudget(t *testing.T) {
	t.Setenv("TALLPINE_SESSION_ID", "tp-7")
	cfg := setConfigEnv(t)
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(release) })
	writeRunFileFor(t, cfg, srv)
	previous := hookReportBudget
	hookReportBudget = 100 * time.Millisecond
	t.Cleanup(func() { hookReportBudget = previous })

	started := time.Now()
	_, _, err := executeCLI(t, Deps{
		In:           strings.NewReader(`{"session_id":"native-1","tool_name":"Bash","tool_use_id":"tu-1"}`),
		ProcessAlive: func(int) bool { return true },
	}, "hooks", "claude-code", "pre-tool-use")
	if err != nil {
		t.Fatalf("a stalled daemon must not fail the hook: %v", err)
	}
	if elapsed := time.Since(started); elapsed > 2*time.Second {
		t.Fatalf("hook held the tool call for %s on a stalled daemon, want about the %s budget", elapsed, hookReportBudget)
	}
}
