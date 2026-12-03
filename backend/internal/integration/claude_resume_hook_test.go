package integration

import (
	"bytes"
	"context"
	"log/slog"
	"net"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/agentlaunch"
	"tallpine.eu/tallpine/backend/internal/cli"
	"tallpine.eu/tallpine/backend/internal/config"
	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/httpd"
	"tallpine.eu/tallpine/backend/internal/ports"
	"tallpine.eu/tallpine/backend/internal/runfile"
)

// clearInheritedHostEnv unsets the agent-host identity this test process
// inherited, the same keys the daemon scrubs at startup (see
// agentlaunch.ScrubInheritedHostEnv), and restores them when the test ends.
// Run from inside a Claude Code session, the hook would otherwise read the
// host's CLAUDE_CODE_ENTRYPOINT=sdk-ts and drop the event as a headless side
// run.
func clearInheritedHostEnv(t *testing.T) {
	t.Helper()
	for _, key := range agentlaunch.InheritedHostIdentityKeys(os.Environ()) {
		t.Setenv(key, "")
		if err := os.Unsetenv(key); err != nil {
			t.Fatalf("unset %s: %v", key, err)
		}
	}
}

func TestClaudeResumeHookConfirmsNativeIdentityForCurrentLaunch(t *testing.T) {
	clearInheritedHostEnv(t)
	ctx := context.Background()
	st := newStack(t)
	session, _, _, err := st.sm.Spawn(ctx, ports.SpawnConfig{
		ProjectID: "mer",
		Kind:      domain.KindWorker,
		Branch:    "resume-hook",
		Prompt:    "continue",
	})
	if err != nil {
		t.Fatalf("spawn session: %v", err)
	}
	record, ok, err := st.store.GetSession(ctx, session.ID)
	if err != nil || !ok {
		t.Fatalf("read session: ok=%v err=%v", ok, err)
	}
	record.Metadata.RuntimeLaunchID = "launch-resumed"
	record.Metadata.AgentSessionID = "claude-native"
	record.Metadata.AgentSessionIDLaunchID = "launch-before-resume"
	if err := st.store.UpdateSession(ctx, record); err != nil {
		t.Fatalf("seed resumed session: %v", err)
	}

	server := httptest.NewServer(httpd.NewRouterWithControl(
		config.Config{},
		slog.New(slog.DiscardHandler),
		nil,
		httpd.APIDeps{SessionsDeps: httpd.SessionsDeps{Activity: st.lcm}},
		httpd.ControlDeps{},
	))
	defer server.Close()
	parsed, err := url.Parse(server.URL)
	if err != nil {
		t.Fatalf("parse daemon URL: %v", err)
	}
	_, portText, err := net.SplitHostPort(parsed.Host)
	if err != nil {
		t.Fatalf("split daemon host: %v", err)
	}
	port, err := strconv.Atoi(portText)
	if err != nil {
		t.Fatalf("parse daemon port: %v", err)
	}
	runPath := filepath.Join(t.TempDir(), "running.json")
	if err := runfile.Write(runPath, runfile.Info{
		PID: os.Getpid(), Port: port, StartedAt: time.Unix(100, 0).UTC(),
	}); err != nil {
		t.Fatalf("write daemon run file: %v", err)
	}
	t.Setenv("TALLPINE_RUN_FILE", runPath)
	t.Setenv("TALLPINE_DATA_DIR", t.TempDir())
	t.Setenv("TALLPINE_SESSION_ID", string(session.ID))
	t.Setenv("TALLPINE_RUNTIME_LAUNCH_ID", "launch-resumed")

	var stdout, stderr bytes.Buffer
	command := cli.NewRootCommand(cli.Deps{
		In:           strings.NewReader(`{"source":"resume","session_id":"claude-native"}`),
		Out:          &stdout,
		Err:          &stderr,
		ProcessAlive: func(int) bool { return true },
		Sleep:        func(time.Duration) {},
	})
	command.SetArgs([]string{"hooks", "claude-code", "session-start"})
	if err := command.Execute(); err != nil {
		t.Fatalf("run Claude resume hook: %v\nstderr=%s", err, stderr.String())
	}

	got, ok, err := st.store.GetSession(ctx, session.ID)
	if err != nil || !ok {
		t.Fatalf("read updated session: ok=%v err=%v", ok, err)
	}
	if got.Metadata.AgentSessionID != "claude-native" ||
		got.Metadata.AgentSessionIDLaunchID != "launch-resumed" {
		t.Fatalf("native identity = id:%q launch:%q, want id:%q launch:%q",
			got.Metadata.AgentSessionID,
			got.Metadata.AgentSessionIDLaunchID,
			"claude-native",
			"launch-resumed",
		)
	}
}
