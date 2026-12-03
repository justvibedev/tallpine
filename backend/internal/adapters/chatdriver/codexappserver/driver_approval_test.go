package codexappserver

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"tallpine.eu/tallpine/backend/internal/agentpolicy"
	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
)

// The whole approval design in one test: the provider blocks on a server->client
// request, Tallpine surfaces it with the provider's own decision list, and the user's
// choice is what unblocks the turn.
func TestApprovalIsParkedUntilResolved(t *testing.T) {
	d, srv := newTestDriver(t)
	conv, err := d.Start(context.Background(), ports.ChatStartConfig{WorkspacePath: "/tmp/ws"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() { _ = conv.Close() }()

	// Shaped after a real captured approval: no requestId field, so the JSON-RPC
	// id is the only correlation key, and decline is not on offer.
	srv.push(`{"id":0,"method":"item/commandExecution/requestApproval","params":{` +
		`"threadId":"thread-1","turnId":"turn-1","itemId":"exec-1",` +
		`"command":"/bin/zsh -lc 'date -u'","cwd":"/tmp/ws",` +
		`"availableDecisions":["accept",{"acceptWithExecpolicyAmendment":{"execpolicy_amendment":["date","-u"]}},"cancel"]}}`)

	ev := nextEvent(t, conv.Events(), ports.ChatEventApprovalRequested)
	if ev.RequestID != "0" {
		t.Fatalf("request id = %q, want the JSON-RPC id 0", ev.RequestID)
	}
	if ev.ProviderTurnID != "turn-1" {
		t.Fatalf("provider turn id = %q, want turn-1", ev.ProviderTurnID)
	}
	if ev.ActivityStatus != domain.ActivityStatusPending {
		t.Errorf("status = %q, want pending", ev.ActivityStatus)
	}
	if ev.Summary != "Run date -u" {
		t.Errorf("summary = %q, want the shell wrapper stripped", ev.Summary)
	}

	var ids []string
	for _, opt := range ev.Decisions {
		ids = append(ids, opt.ID)
	}
	want := []string{"accept", "acceptWithExecpolicyAmendment", "cancel"}
	if strings.Join(ids, ",") != strings.Join(want, ",") {
		t.Fatalf("decisions = %v, want %v (from the provider's own list)", ids, want)
	}
	wantKinds := []ports.ChatDecisionKind{
		ports.ChatDecisionAllowOnce, ports.ChatDecisionAllowAlways, ports.ChatDecisionRejectOnce,
	}
	for i, option := range ev.Decisions {
		if option.Kind != wantKinds[i] {
			t.Fatalf("decision %q kind = %q, want %q", option.ID, option.Kind, wantKinds[i])
		}
	}

	// Nothing has been answered yet, so the provider is still blocked.
	srv.mu.Lock()
	for _, f := range srv.seen {
		if f.ID != nil && string(*f.ID) == "0" {
			srv.mu.Unlock()
			t.Fatal("approval was answered before the user decided")
		}
	}
	srv.mu.Unlock()

	if err := conv.ResolveRequest(context.Background(), "0", ports.ChatDecision{ID: "accept"}); err != nil {
		t.Fatalf("ResolveRequest: %v", err)
	}

	reply := srv.awaitFrame(func(f frame) bool { return f.ID != nil && string(*f.ID) == "0" && f.Method == "" })
	var payload struct {
		Decision string `json:"decision"`
	}
	if err := json.Unmarshal(reply.Result, &payload); err != nil {
		t.Fatalf("reply not decodable: %v (%s)", err, reply.Result)
	}
	if payload.Decision != "accept" {
		t.Fatalf("decision sent = %q", payload.Decision)
	}
}

// A structured decision must round-trip exactly, or the provider rejects it.
// A structured decision must round-trip with the parameters the provider attached
// to it. The client sends an id and nothing else — it has no way to reconstruct
// an execpolicy amendment — so Tallpine answers with the provider's own payload for the
// option that was offered.
func TestStructuredDecisionIsAnsweredWithTheProvidersOwnPayload(t *testing.T) {
	d, srv := newTestDriver(t)
	conv, err := d.Start(context.Background(), ports.ChatStartConfig{WorkspacePath: "/tmp/ws"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() { _ = conv.Close() }()

	// The real captured shape: a mix of plain and object-shaped decisions.
	srv.push(`{"id":3,"method":"item/commandExecution/requestApproval","params":{"command":"ls","availableDecisions":["accept",{"acceptWithExecpolicyAmendment":{"execpolicy_amendment":["ls"]}},"cancel"]}}`)
	ev := nextEvent(t, conv.Events(), ports.ChatEventApprovalRequested)

	if err := conv.ResolveRequest(context.Background(), ev.RequestID, ports.ChatDecision{
		ID: "acceptWithExecpolicyAmendment",
	}); err != nil {
		t.Fatalf("ResolveRequest: %v", err)
	}

	reply := srv.awaitFrame(func(f frame) bool { return f.ID != nil && string(*f.ID) == "3" && f.Method == "" })
	if !strings.Contains(string(reply.Result), "execpolicy_amendment") {
		t.Fatalf("the provider's own decision payload was not echoed: %s", reply.Result)
	}
}

// A decision the provider never offered is consent Tallpine would be inventing. It must
// be refused, and — just as important — the request must stay pending so the
// user's real answer still has something to answer.
func TestDecisionNotOfferedIsRefusedAndLeavesTheRequestPending(t *testing.T) {
	d, srv := newTestDriver(t)
	conv, err := d.Start(context.Background(), ports.ChatStartConfig{WorkspacePath: "/tmp/ws"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() { _ = conv.Close() }()

	// Note there is no decline on offer, which is a real captured case.
	srv.push(`{"id":4,"method":"item/commandExecution/requestApproval","params":{"command":"rm -rf /","availableDecisions":["accept","cancel"]}}`)
	ev := nextEvent(t, conv.Events(), ports.ChatEventApprovalRequested)

	err = conv.ResolveRequest(context.Background(), ev.RequestID, ports.ChatDecision{ID: "decline"})
	if !errors.Is(err, ports.ErrChatDecisionNotOffered) {
		t.Fatalf("err = %v, want ErrChatDecisionNotOffered", err)
	}

	// The request survived the bad answer, so the offered decision still works.
	if err := conv.ResolveRequest(context.Background(), ev.RequestID, ports.ChatDecision{ID: "cancel"}); err != nil {
		t.Fatalf("a refused decision consumed the request: %v", err)
	}
	reply := srv.awaitFrame(func(f frame) bool { return f.ID != nil && string(*f.ID) == "4" && f.Method == "" })
	if !strings.Contains(string(reply.Result), "cancel") {
		t.Fatalf("reply did not carry the offered decision: %s", reply.Result)
	}
}

// Answering a request that is no longer waiting is ordinary — two clients can
// watch the same approval — so it comes back typed rather than as a raw failure.
func TestResolvingAnUnknownRequestIsTyped(t *testing.T) {
	d, _ := newTestDriver(t)
	conv, err := d.Start(context.Background(), ports.ChatStartConfig{WorkspacePath: "/tmp/ws"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() { _ = conv.Close() }()

	err = conv.ResolveRequest(context.Background(), "no-such-request", ports.ChatDecision{ID: "accept"})
	if !errors.Is(err, ports.ErrChatRequestNotPending) {
		t.Fatalf("err = %v, want ErrChatRequestNotPending", err)
	}
}

// A card the user clicks after the request is gone must fail, never resolve
// something newer.
func TestResolveUnknownRequestIsRefused(t *testing.T) {
	d, _ := newTestDriver(t)
	conv, err := d.Start(context.Background(), ports.ChatStartConfig{WorkspacePath: "/tmp/ws"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() { _ = conv.Close() }()

	err = conv.ResolveRequest(context.Background(), "999", ports.ChatDecision{ID: "accept"})
	if err == nil {
		t.Fatal("expected resolving an unknown request to fail")
	}
}

// Answering a request Tallpine does not model could consent to something on the user's
// behalf, so it must be refused with an error instead.
func TestUnmodelledServerRequestIsRefused(t *testing.T) {
	d, srv := newTestDriver(t)
	conv, err := d.Start(context.Background(), ports.ChatStartConfig{WorkspacePath: "/tmp/ws"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() { _ = conv.Close() }()

	srv.push(`{"id":11,"method":"mcpServer/elicitation/request","params":{}}`)

	reply := srv.awaitFrame(func(f frame) bool { return f.ID != nil && string(*f.ID) == "11" && f.Method == "" })
	if reply.Error == nil {
		t.Fatalf("unmodelled request was answered with a result: %s", reply.Result)
	}
}

func TestApprovalSettingsMirrorTUIPosture(t *testing.T) {
	for _, tc := range []struct {
		readOnly                  bool
		mode                      ports.PermissionMode
		policy, sandbox, reviewer string
	}{
		{false, ports.PermissionModeDefault, "never", "danger-full-access", "user"},
		{false, ports.PermissionModeBypassPermissions, "never", "danger-full-access", "user"},
		{false, ports.PermissionModeAcceptEdits, "on-request", "workspace-write", "user"},
		{false, ports.PermissionModeAuto, "on-request", "workspace-write", "auto_review"},
		{false, ports.PermissionMode("nonsense"), "never", "danger-full-access", "user"},
		{true, ports.PermissionModeAuto, "never", "read-only", "user"},
	} {
		policy, sandbox, reviewer := launchApprovalSettings(agentpolicy.Decision{}, tc.mode, tc.readOnly)
		if policy != tc.policy || sandbox != tc.sandbox || reviewer != tc.reviewer {
			t.Errorf("approval settings(%q, readOnly=%t) = %q/%q/%q, want %q/%q/%q", tc.mode, tc.readOnly, policy, sandbox, reviewer, tc.policy, tc.sandbox, tc.reviewer)
		}
	}
}
