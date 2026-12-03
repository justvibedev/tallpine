package codexappserver

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/adapters/chatdriver/codexappserver/codexproto"
	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
)

type fakePlugin struct {
	bin        string
	binErr     error
	authStatus ports.AgentAuthStatus
	authErr    error
}

func (f fakePlugin) ResolveBinary(context.Context) (string, error) { return f.bin, f.binErr }
func (f fakePlugin) AuthStatus(context.Context) (ports.AgentAuthStatus, error) {
	return f.authStatus, f.authErr
}

// scriptedServer answers client requests from a canned table and lets a test push
// notifications and server->client requests at the driver.
type scriptedServer struct {
	t        *testing.T
	toClient io.WriteCloser

	mu                sync.Mutex
	responses         map[string]string
	responseSequences map[string][]string
	failures          map[string]string
	seen              []frame
	seenCh            chan frame
}

// replyError scripts a JSON-RPC error for a method, which is how a test exercises a
// provider refusal. app-server answers -32600 for everything it declines.
func (s *scriptedServer) replyError(method string, code int, message string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failures[method] = `{"code":` + strconv.Itoa(code) + `,"message":` + strconv.Quote(message) + `}`
}

func (s *scriptedServer) respondTo(method, resultJSON string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.responses[method] = resultJSON
}

func (s *scriptedServer) respondSequence(method string, results ...string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.responseSequences[method] = append([]string(nil), results...)
}

func (s *scriptedServer) push(raw string) {
	s.t.Helper()
	if _, err := io.WriteString(s.toClient, raw+"\n"); err != nil {
		s.t.Fatalf("push: %v", err)
	}
}

// reply scripts the result for a method. Guarded because the server goroutine
// reads the same map while it is serving the connection.
func (s *scriptedServer) reply(method, result string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.responses[method] = result
}

// sentMethod reports whether the client ever sent a request for the method. Guarded
// because the server goroutine appends to the same slice.
func (s *scriptedServer) sentMethod(method string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, f := range s.seen {
		if f.Method == method {
			return true
		}
	}
	return false
}

// awaitFrame waits for a frame matching pred among everything the client sent.
func (s *scriptedServer) awaitFrame(pred func(frame) bool) frame {
	s.t.Helper()
	deadline := time.After(3 * time.Second)
	for {
		s.mu.Lock()
		for _, f := range s.seen {
			if pred(f) {
				s.mu.Unlock()
				return f
			}
		}
		s.mu.Unlock()
		select {
		case <-s.seenCh:
		case <-deadline:
			s.t.Fatal("timed out waiting for an expected client frame")
			return frame{}
		}
	}
}

// newTestDriver wires a Driver to a scripted server over in-memory pipes, so no
// process is ever spawned.
func newTestDriver(t *testing.T) (*Driver, *scriptedServer) {
	t.Helper()

	clientReads, serverWrites := io.Pipe()
	serverReads, clientWrites := io.Pipe()

	srv := &scriptedServer{
		t:        t,
		toClient: serverWrites,
		responses: map[string]string{
			"initialize":     `{"userAgent":"tp/test","codexHome":"/tmp/.codex"}`,
			"model/list":     `{"data":[{"id":"gpt-test","displayName":"GPT Test","isDefault":true}]}`,
			"thread/start":   `{"thread":{"id":"thread-1"},"model":"gpt-test","cwd":"/tmp/ws"}`,
			"turn/start":     `{"turn":{"id":"turn-1","status":"inProgress","items":[]}}`,
			"turn/interrupt": `{}`,
			"thread/resume":  `{"thread":{"id":"thread-1"}}`,
			"config/read":    `{"config":{}}`,
		},
		responseSequences: map[string][]string{},
		failures:          map[string]string{},
		seenCh:            make(chan frame, 64),
	}

	go func() {
		br := bufio.NewReader(serverReads)
		for {
			line, err := readFrame(br)
			if err != nil {
				return
			}
			if len(line) == 0 {
				continue
			}
			var f frame
			if err := json.Unmarshal(line, &f); err != nil {
				continue
			}

			srv.mu.Lock()
			srv.seen = append(srv.seen, f)
			reply, known := srv.responses[f.Method]
			if sequence := srv.responseSequences[f.Method]; len(sequence) > 0 {
				reply, known = sequence[0], true
				srv.responseSequences[f.Method] = sequence[1:]
			}
			failure, refused := srv.failures[f.Method]
			srv.mu.Unlock()

			select {
			case srv.seenCh <- f:
			default:
			}

			switch {
			case f.ID == nil || f.Method == "":
			case refused:
				srv.push(`{"id":` + string(*f.ID) + `,"error":` + failure + `}`)
			case known:
				srv.push(`{"id":` + string(*f.ID) + `,"result":` + reply + `}`)
			}
		}
	}()

	d := &Driver{
		plugin: fakePlugin{bin: "codex", authStatus: ports.AgentAuthStatusAuthorized},
		log:    slog.New(slog.DiscardHandler),
		versionProbe: func(context.Context, string) (string, error) {
			return "codex-cli 0.146.0", nil
		},
		spawn: func(context.Context, string, string, []string) (*process, error) {
			return &process{
				stdin:  clientWrites,
				stdout: clientReads,
				stop:   func() error { return serverWrites.Close() },
			}, nil
		},
	}
	t.Cleanup(func() { _ = serverWrites.Close() })
	return d, srv
}

// nextEvent returns the next event of interest, skipping ones the test does not
// assert on.
func nextEvent(t *testing.T, events <-chan ports.ChatEvent, want ports.ChatEventKind) ports.ChatEvent {
	t.Helper()
	deadline := time.After(3 * time.Second)
	for {
		select {
		case ev, ok := <-events:
			if !ok {
				t.Fatalf("event stream closed while waiting for %q", want)
			}
			if ev.Kind == want {
				return ev
			}
		case <-deadline:
			t.Fatalf("timed out waiting for event %q", want)
			return ports.ChatEvent{}
		}
	}
}

func TestStartCompletesHandshakeAndOpensThread(t *testing.T) {
	d, srv := newTestDriver(t)

	conv, err := d.Start(context.Background(), ports.ChatStartConfig{
		SessionID:     "tp-1",
		WorkspacePath: "/tmp/ws",
		Model:         "gpt-test",
		Effort:        "high",
		Permissions:   ports.PermissionModeDefault,
		SystemPrompt:  "standing rules",
		Ephemeral:     true,
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() { _ = conv.Close() }()

	if got := conv.ProviderConversationID(); got != "thread-1" {
		t.Fatalf("provider conversation id = %q, want thread-1", got)
	}

	// initialized must be notified, or the provider never leaves handshake.
	srv.awaitFrame(func(f frame) bool { return f.Method == "initialized" && f.ID == nil })

	start := srv.awaitFrame(func(f frame) bool { return f.Method == "thread/start" })
	var params struct {
		Cwd                   string            `json:"cwd"`
		ApprovalPolicy        string            `json:"approvalPolicy"`
		Sandbox               string            `json:"sandbox"`
		DeveloperInstructions string            `json:"developerInstructions"`
		Model                 string            `json:"model"`
		Config                map[string]string `json:"config"`
		Ephemeral             bool              `json:"ephemeral"`
	}
	if err := json.Unmarshal(start.Params, &params); err != nil {
		t.Fatalf("thread/start params: %v", err)
	}
	if params.Cwd != "/tmp/ws" {
		t.Errorf("cwd = %q", params.Cwd)
	}
	if params.DeveloperInstructions != "standing rules" {
		t.Errorf("developerInstructions = %q", params.DeveloperInstructions)
	}
	if params.Model != "gpt-test" || params.Config["model_reasoning_effort"] != "high" {
		t.Errorf("model tuning = %#v", params)
	}
	if !params.Ephemeral {
		t.Error("thread/start did not mark the background conversation ephemeral")
	}
	var rawParams map[string]json.RawMessage
	if err := json.Unmarshal(start.Params, &rawParams); err != nil {
		t.Fatalf("thread/start raw params: %v", err)
	}
	if _, ok := rawParams["reasoningEffort"]; ok {
		t.Fatal("thread/start sent unsupported top-level reasoningEffort")
	}
	// Default permissions must match what Tallpine already gives a Codex TUI session.
	if params.ApprovalPolicy != "never" || params.Sandbox != "danger-full-access" {
		t.Errorf("default posture = %q/%q, want never/danger-full-access", params.ApprovalPolicy, params.Sandbox)
	}
}

// A relative cwd would put the agent in a directory relative to app-server's own
// process, silently editing the wrong tree.
func TestStartRejectsRelativeWorkspacePath(t *testing.T) {
	d, _ := newTestDriver(t)
	_, err := d.Start(context.Background(), ports.ChatStartConfig{WorkspacePath: "workspace"})
	if err == nil || !strings.Contains(err.Error(), "absolute") {
		t.Fatalf("err = %v, want a rejection naming the absolute-path requirement", err)
	}
}

func TestSendTurnCarriesIdempotencyKey(t *testing.T) {
	d, srv := newTestDriver(t)
	conv, err := d.Start(context.Background(), ports.ChatStartConfig{WorkspacePath: "/tmp/ws"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() { _ = conv.Close() }()

	ref, err := conv.SendTurn(context.Background(), ports.ChatUserMessage{
		Text:            "what changed?",
		ClientMessageID: "client-msg-7",
		Origin:          domain.MessageOriginHuman,
	})
	if err != nil {
		t.Fatalf("SendTurn: %v", err)
	}
	if ref.ProviderTurnID != "turn-1" {
		t.Fatalf("turn id = %q", ref.ProviderTurnID)
	}

	sent := srv.awaitFrame(func(f frame) bool { return f.Method == "turn/start" })
	var params struct {
		ThreadID            string `json:"threadId"`
		ClientUserMessageID string `json:"clientUserMessageId"`
		Input               []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"input"`
	}
	if err := json.Unmarshal(sent.Params, &params); err != nil {
		t.Fatalf("turn/start params: %v", err)
	}
	if params.ThreadID != "thread-1" {
		t.Errorf("threadId = %q", params.ThreadID)
	}
	if params.ClientUserMessageID != "client-msg-7" {
		t.Errorf("clientUserMessageId = %q, want the caller's key", params.ClientUserMessageID)
	}
	if len(params.Input) != 1 || params.Input[0].Text != "what changed?" {
		t.Errorf("input = %+v", params.Input)
	}
}

// An empty send is a caller bug, not a way to nudge the agent: there is no
// keystroke concept in Chat mode.
func TestSendTurnRejectsEmptyText(t *testing.T) {
	d, _ := newTestDriver(t)
	conv, err := d.Start(context.Background(), ports.ChatStartConfig{WorkspacePath: "/tmp/ws"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() { _ = conv.Close() }()

	if _, err := conv.SendTurn(context.Background(), ports.ChatUserMessage{Text: "  "}); err == nil {
		t.Fatal("expected empty text to be rejected")
	}
}

func TestNotificationsBecomeNeutralEvents(t *testing.T) {
	d, srv := newTestDriver(t)
	conv, err := d.Start(context.Background(), ports.ChatStartConfig{WorkspacePath: "/tmp/ws"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() { _ = conv.Close() }()

	srv.push(`{"method":"turn/started","params":{"threadId":"thread-1","turn":{"id":"turn-1","status":"inProgress","items":[]}}}`)
	srv.push(`{"method":"item/agentMessage/delta","params":{"turnId":"turn-1","itemId":"m1","delta":"hello"}}`)
	srv.push(`{"method":"turn/completed","params":{"threadId":"thread-1","turn":{"id":"turn-1","status":"completed","items":[]}}}`)

	if ev := nextEvent(t, conv.Events(), ports.ChatEventMessageDelta); ev.Delta != "hello" {
		t.Fatalf("delta = %q", ev.Delta)
	}
	if ev := nextEvent(t, conv.Events(), ports.ChatEventTurnCompleted); ev.TurnState != domain.TurnStateCompleted {
		t.Fatalf("turn state = %q", ev.TurnState)
	}
}

func TestReloadMCPServersReturnsCompletePagedInventory(t *testing.T) {
	d, srv := newTestDriver(t)
	srv.respondTo(codexproto.MethodConfigMcpServerReload, `{}`)
	srv.respondSequence(codexproto.MethodMcpServerStatusList,
		`{"data":[{"name":"github","authStatus":"notLoggedIn","serverInfo":{"name":"github","version":"1"},"resourceTemplates":[],"resources":[],"tools":{}},{"name":"failed","authStatus":"unknown","resourceTemplates":[],"resources":[],"tools":{}}],"nextCursor":"page-2"}`,
		`{"data":[{"name":"playwright","authStatus":"notLoggedIn","serverInfo":{"name":"playwright","version":"1"},"resourceTemplates":[],"resources":[],"tools":{}}]}`,
	)
	conv, err := d.Start(context.Background(), ports.ChatStartConfig{WorkspacePath: t.TempDir()})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() { _ = conv.Close() }()

	result, err := conv.(ports.ChatMCPReloader).ReloadMCPServers(context.Background())
	if err != nil {
		t.Fatalf("ReloadMCPServers: %v", err)
	}
	if !result.Authoritative {
		t.Fatal("successful complete inventory was not authoritative")
	}
	if len(result.Servers) != 2 || result.Servers[0].Name != "github" || result.Servers[1].Name != "playwright" {
		t.Fatalf("servers = %+v, want both pages in order", result.Servers)
	}

	srv.mu.Lock()
	var requests []frame
	for _, request := range srv.seen {
		if request.Method == codexproto.MethodMcpServerStatusList {
			requests = append(requests, request)
		}
	}
	srv.mu.Unlock()
	if len(requests) != 2 {
		t.Fatalf("inventory requests = %d, want 2", len(requests))
	}
	var first, second codexproto.ListMcpServerStatusParams
	if err := json.Unmarshal(requests[0].Params, &first); err != nil {
		t.Fatalf("decode first inventory params: %v", err)
	}
	if err := json.Unmarshal(requests[1].Params, &second); err != nil {
		t.Fatalf("decode second inventory params: %v", err)
	}
	if first.Detail == nil || *first.Detail != codexproto.McpServerStatusDetailToolsAndAuthOnly {
		t.Fatalf("detail = %v, want toolsAndAuthOnly", first.Detail)
	}
	if first.ThreadID == nil || *first.ThreadID != "thread-1" {
		t.Fatalf("threadId = %v, want thread-1", first.ThreadID)
	}
	if first.Cursor != nil {
		t.Fatalf("first cursor = %v, want absent", first.Cursor)
	}
	if second.Cursor == nil || *second.Cursor != "page-2" {
		t.Fatalf("second cursor = %v, want page-2", second.Cursor)
	}
}

func TestReloadMCPServersMarksFailedInventoryUnavailable(t *testing.T) {
	d, srv := newTestDriver(t)
	srv.respondTo(codexproto.MethodConfigMcpServerReload, `{}`)
	srv.replyError(codexproto.MethodMcpServerStatusList, -32602, "inventory unavailable")
	conv, err := d.Start(context.Background(), ports.ChatStartConfig{WorkspacePath: t.TempDir()})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() { _ = conv.Close() }()

	result, err := conv.(ports.ChatMCPReloader).ReloadMCPServers(context.Background())
	if err != nil {
		t.Fatalf("ReloadMCPServers: %v", err)
	}
	if result.Authoritative || len(result.Servers) != 0 {
		t.Fatalf("result = %+v, want unavailable inventory", result)
	}
}

// app-server multiplexes child-agent thread notifications over the root
// connection. The adapter's fallback target must remain the root turn; otherwise
// an interrupt without an explicit id can stop a child and leave the requested
// root work running.
func TestNestedThreadDoesNotReplaceRootActiveTurn(t *testing.T) {
	d, srv := newTestDriver(t)
	conv, err := d.Start(context.Background(), ports.ChatStartConfig{WorkspacePath: "/tmp/ws"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() { _ = conv.Close() }()

	srv.push(`{"method":"turn/started","params":{"threadId":"thread-1","turn":{"id":"root-turn","status":"inProgress","items":[]}}}`)
	srv.push(`{"method":"turn/started","params":{"threadId":"child-thread-1","turn":{"id":"child-turn","status":"inProgress","items":[]}}}`)
	root := nextEvent(t, conv.Events(), ports.ChatEventTurnStarted)
	child := nextEvent(t, conv.Events(), ports.ChatEventTurnStarted)
	if root.ProviderConversationID != "thread-1" || child.ProviderConversationID != "child-thread-1" {
		t.Fatalf("normalized lifecycle threads = root %q child %q", root.ProviderConversationID, child.ProviderConversationID)
	}

	if err := conv.Interrupt(context.Background(), ""); err != nil {
		t.Fatalf("Interrupt: %v", err)
	}
	sent := srv.awaitFrame(func(f frame) bool { return f.Method == "turn/interrupt" })
	var params struct {
		ThreadID string `json:"threadId"`
		TurnID   string `json:"turnId"`
	}
	if err := json.Unmarshal(sent.Params, &params); err != nil {
		t.Fatalf("decode turn/interrupt params: %v", err)
	}
	if params.ThreadID != "thread-1" || params.TurnID != "root-turn" {
		t.Fatalf("interrupt target = %q/%q, want thread-1/root-turn", params.ThreadID, params.TurnID)
	}
}

// When the process dies, the stream must say so rather than just going quiet.
func TestControllerStopIsAnnounced(t *testing.T) {
	d, srv := newTestDriver(t)
	conv, err := d.Start(context.Background(), ports.ChatStartConfig{WorkspacePath: "/tmp/ws"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}

	_ = srv.toClient.Close()

	ev := nextEvent(t, conv.Events(), ports.ChatEventControllerState)
	if ev.ControllerState != ports.ChatControllerStopped {
		t.Fatalf("controller state = %q, want stopped", ev.ControllerState)
	}
	_ = conv.Close()
}
