package persistenthost

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"strconv"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/testenv"
)

func TestMain(m *testing.M) {
	if len(os.Args) >= 6 && os.Args[1] == "chat-host" {
		protocol := ProtocolRaw
		fingerprint := ""
		separator := 5
		if len(os.Args) > 5 && os.Args[5] == string(ProtocolACP) {
			protocol = ProtocolACP
			if len(os.Args) > 6 {
				fingerprint = os.Args[6]
			}
			separator = 7
		}
		if len(os.Args) <= separator || os.Args[separator] != "--" {
			os.Exit(2)
		}
		ctx, stop := SignalContext(context.Background())
		defer stop()
		err := Run(ctx, Config{
			SessionID: os.Args[2], DataDir: os.Args[3], Workdir: os.Args[4],
			Env: os.Environ(), Argv: os.Args[separator+1:], Protocol: protocol,
			OwnershipFingerprint: fingerprint,
		})
		if err != nil {
			_, _ = fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	testenv.Main(m)
}

func TestProviderHelper(t *testing.T) {
	if os.Getenv("TALLPINE_CHAT_HOST_PROVIDER_HELPER") != "1" {
		return
	}
	if os.Getenv("TALLPINE_CHAT_HOST_ACP_HELPER") == "1" {
		runACPProviderHelper()
		return
	}
	scanner := bufio.NewScanner(os.Stdin)
	for scanner.Scan() {
		var frame struct {
			ID     int64  `json:"id"`
			Method string `json:"method"`
		}
		if json.Unmarshal(scanner.Bytes(), &frame) != nil {
			continue
		}
		if frame.Method == "emit-later" {
			time.Sleep(50 * time.Millisecond)
			_, _ = fmt.Fprintln(os.Stdout, `{"method":"turn/completed","params":{"turn":{"id":"survived"}}}`)
			continue
		}
		if frame.Method == "request-approval" {
			_, _ = fmt.Fprintln(os.Stdout, `{"id":700,"method":"item/commandExecution/requestApproval","params":{"turnId":"turn-live"}}`)
			continue
		}
		if frame.Method == "" && frame.ID == 700 {
			_, _ = fmt.Fprintln(os.Stdout, `{"method":"approval/received","params":{"turnId":"turn-live"}}`)
			continue
		}
		_, _ = fmt.Fprintf(os.Stdout, `{"id":%d,"result":{"pid":%d}}`+"\n", frame.ID, os.Getpid())
	}
	if os.Getenv("TALLPINE_CHAT_HOST_DELAY_EXIT") == "1" {
		time.Sleep(300 * time.Millisecond)
	}
	if os.Getenv("TALLPINE_CHAT_HOST_IGNORE_STDIN") == "1" {
		// Like Cursor and Grok: only a signal ends it.
		time.Sleep(10 * time.Second)
	}
	os.Exit(0)
}

func runACPProviderHelper() {
	scanner := bufio.NewScanner(os.Stdin)
	var parkedPromptID json.RawMessage
	for scanner.Scan() {
		var frame struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		if json.Unmarshal(scanner.Bytes(), &frame) != nil {
			continue
		}
		if frame.Method == "" && string(frame.ID) == `"permission-ledger"` && len(parkedPromptID) > 0 {
			_, _ = fmt.Fprintln(os.Stdout, `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"acp-session-live","update":{"agent_message_chunk":{"content":{"type":"text","text":"approved"}}}}}`)
			_, _ = fmt.Fprintf(os.Stdout, `{"jsonrpc":"2.0","id":%s,"result":{"stopReason":"end_turn"}}`+"\n", parkedPromptID)
			parkedPromptID = nil
			continue
		}
		switch frame.Method {
		case "initialize":
			_, _ = fmt.Fprintf(os.Stdout, `{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":1,"agentCapabilities":{"sessionCapabilities":{"resume":{}}},"authMethods":[]}}`+"\n", frame.ID)
		case "session/new":
			_, _ = fmt.Fprintf(os.Stdout, `{"jsonrpc":"2.0","id":%s,"result":{"sessionId":"acp-session-live"}}`+"\n", frame.ID)
		case "session/prompt":
			_, _ = fmt.Fprintln(os.Stdout, `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"acp-session-live","update":{"agent_message_chunk":{"content":{"type":"text","text":"before restart"}}}}}`)
			if os.Getenv("TALLPINE_CHAT_HOST_ACP_PERMISSION") == "1" {
				parkedPromptID = append(json.RawMessage(nil), frame.ID...)
				_, _ = fmt.Fprintln(os.Stdout, `{"jsonrpc":"2.0","id":"permission-ledger","method":"session/request_permission","params":{"sessionId":"acp-session-live","options":[{"optionId":"allow","name":"Allow","kind":"allow_once"}]}}`)
				continue
			}
			time.Sleep(100 * time.Millisecond)
			_, _ = fmt.Fprintf(os.Stdout, `{"jsonrpc":"2.0","id":%s,"result":{"stopReason":"end_turn","providerPid":%d}}`+"\n", frame.ID, os.Getpid())
		case "pid":
			_, _ = fmt.Fprintf(os.Stdout, `{"jsonrpc":"2.0","id":%s,"result":{"pid":%d}}`+"\n", frame.ID, os.Getpid())
		}
	}
}

func TestACPHostReplaysAcceptedInteractionAfterAttachmentDies(t *testing.T) {
	dataDir := t.TempDir()
	cfg := Config{
		SessionID: "acp-command-ledger", DataDir: dataDir, Workdir: t.TempDir(), Protocol: ProtocolACP,
		Env: append(os.Environ(),
			"TALLPINE_CHAT_HOST_PROVIDER_HELPER=1",
			"TALLPINE_CHAT_HOST_ACP_HELPER=1",
			"TALLPINE_CHAT_HOST_ACP_PERMISSION=1",
		),
		Argv: []string{os.Args[0], "-test.run=TestProviderHelper"},
	}
	done := make(chan error, 1)
	go func() { done <- Run(context.Background(), cfg) }()
	d := awaitDescriptor(t, dataDir, cfg.SessionID)
	t.Cleanup(func() {
		_ = Shutdown(context.Background(), dataDir, cfg.SessionID)
		<-done
	})

	first := awaitAttach(t, d)
	reader := bufio.NewReader(first.Stdout)
	sendFrame(t, first, `{"jsonrpc":"2.0","id":1,"method":"session/prompt","params":{"sessionId":"acp-session-live","prompt":[]}}`)
	_ = readFrame(t, reader) // prompt update
	permission := readFrame(t, reader)
	requestID := frameMetaString(t, permission, ACPRequestIDMetaKey)
	if requestID == "" {
		t.Fatalf("permission has no stable request id: %s", permission)
	}

	conn := first.Stdin.(net.Conn)
	if err := conn.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	sendFrame(t, first, fmt.Sprintf(
		`{"jsonrpc":"2.0","id":99,"method":"_ao/persistent_interaction_command","params":{"requestId":%q,"kind":"approval","decision":{"id":"allow"}}}`,
		requestID,
	))
	accepted := readFrame(t, reader)
	if !bytes.Contains(accepted, []byte(`"id":99`)) || !bytes.Contains(accepted, []byte(`"eventId"`)) {
		t.Fatalf("command acceptance = %s", accepted)
	}
	_ = first.Stdin.Close() // daemon dies before its SDK answers the provider request

	second := awaitAttach(t, d)
	secondReader := bufio.NewReader(second.Stdout)
	replayedUpdate := readFrame(t, secondReader)
	if !bytes.Contains(replayedUpdate, []byte(`"session/update"`)) {
		t.Fatalf("first replay = %s, want prompt update", replayedUpdate)
	}
	replayedPermission := readFrame(t, secondReader)
	if !bytes.Contains(replayedPermission, []byte(`"session/request_permission"`)) {
		t.Fatalf("second replay = %s, want pending permission", replayedPermission)
	}
	replayedCommand := readFrame(t, secondReader)
	if !bytes.Contains(replayedCommand, []byte(`"_ao/persistent_interaction_command"`)) ||
		!bytes.Contains(replayedCommand, []byte(requestID)) {
		t.Fatalf("third replay = %s, want accepted command", replayedCommand)
	}
	_ = second.Stdin.Close()
}

func TestACPHostPreservesPromptCorrelationAndJournal(t *testing.T) {
	dataDir := t.TempDir()
	cfg := Config{
		SessionID: "acp-live", DataDir: dataDir, Workdir: t.TempDir(), Protocol: ProtocolACP,
		Env:  append(os.Environ(), "TALLPINE_CHAT_HOST_PROVIDER_HELPER=1", "TALLPINE_CHAT_HOST_ACP_HELPER=1"),
		Argv: []string{os.Args[0], "-test.run=TestProviderHelper"},
	}
	done := make(chan error, 1)
	go func() { done <- Run(context.Background(), cfg) }()
	d := awaitDescriptor(t, dataDir, cfg.SessionID)
	if d.Protocol != ProtocolACP {
		t.Fatalf("descriptor protocol = %q", d.Protocol)
	}
	first, err := attach(context.Background(), d, false)
	if err != nil {
		t.Fatal(err)
	}
	reader := bufio.NewReader(first.Stdout)
	sendFrame(t, first, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`)
	_ = readFrame(t, reader)
	sendFrame(t, first, `{"jsonrpc":"2.0","id":2,"method":"session/new","params":{"cwd":"/tmp","mcpServers":[]}}`)
	_ = readFrame(t, reader)
	pid := requestProviderPID(t, first, 3, "pid")
	sendFrame(t, first, `{"jsonrpc":"2.0","id":4,"method":"session/prompt","params":{"sessionId":"acp-session-live","prompt":[]}}`)
	update := readFrame(t, reader)
	if !bytes.Contains(update, []byte(`"session/update"`)) || !bytes.Contains(update, []byte(ACPEventIDMetaKey)) {
		t.Fatalf("live update = %s", update)
	}
	_ = first.Stdin.Close()

	second := awaitAttach(t, d)
	if second.ACPState == nil || second.ACPState.SessionID != "acp-session-live" ||
		len(second.ACPState.InitializeResult) == 0 ||
		(!second.ACPState.ActivePrompt && second.ACPState.PendingResultEventID == "") {
		t.Fatalf("reconnect state = %+v", second.ACPState)
	}
	secondReader := bufio.NewReader(second.Stdout)
	replayedUpdate := readFrame(t, secondReader)
	if !bytes.Contains(replayedUpdate, []byte(`"session/update"`)) {
		t.Fatalf("replayed update = %s", replayedUpdate)
	}
	completion := readFrame(t, secondReader)
	if !bytes.Contains(completion, []byte(ACPPromptResultMethod)) ||
		!bytes.Contains(completion, []byte(fmt.Sprintf(`"providerPid":%d`, pid))) {
		t.Fatalf("replayed completion = %s", completion)
	}
	var completed struct {
		Params struct {
			EventID string `json:"eventId"`
		} `json:"params"`
	}
	if err := json.Unmarshal(completion, &completed); err != nil || completed.Params.EventID == "" {
		t.Fatalf("completion event identity: %q: %v", completion, err)
	}
	sendFrame(t, second, fmt.Sprintf(
		`{"jsonrpc":"2.0","method":"_ao/persistent_prompt_ack","params":{"eventId":%q}}`,
		completed.Params.EventID,
	))
	if got := requestProviderPID(t, second, 1, "pid"); got != pid {
		t.Fatalf("provider pid changed across daemon attachment: %d -> %d", pid, got)
	}
	_ = second.Stdin.Close()

	third := awaitAttach(t, d)
	if third.ACPState == nil || third.ACPState.PendingResultEventID != "" || third.ACPState.ActivePrompt {
		t.Fatalf("acknowledged state = %+v", third.ACPState)
	}
	if got := requestProviderPID(t, third, 1, "pid"); got != pid {
		t.Fatalf("provider pid changed after acknowledged replay: %d -> %d", pid, got)
	}
	_ = third.Stdin.Close()
	if err := Shutdown(context.Background(), dataDir, cfg.SessionID); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func sendFrame(t *testing.T, transport *Transport, frame string) {
	t.Helper()
	if _, err := fmt.Fprintln(transport.Stdin, frame); err != nil {
		t.Fatalf("send frame: %v", err)
	}
}

func readFrame(t *testing.T, reader *bufio.Reader) []byte {
	t.Helper()
	line, err := reader.ReadBytes('\n')
	if err != nil {
		t.Fatalf("read frame: %v", err)
	}
	return line
}

func TestHostReconnectsSameProviderAndReplaysDetachedOutput(t *testing.T) {
	dataDir := t.TempDir()
	workdir := t.TempDir()
	cfg := Config{
		SessionID: "project-7",
		DataDir:   dataDir,
		Workdir:   workdir,
		Env:       append(os.Environ(), "TALLPINE_CHAT_HOST_PROVIDER_HELPER=1"),
		Argv:      []string{os.Args[0], "-test.run=TestProviderHelper"},
	}
	hostDone := make(chan error, 1)
	go func() { hostDone <- Run(context.Background(), cfg) }()

	d := awaitDescriptor(t, dataDir, cfg.SessionID)
	first, err := attach(context.Background(), d, false)
	if err != nil {
		t.Fatalf("first attach: %v", err)
	}
	if _, err := attach(context.Background(), d, true); !errors.Is(err, ErrAttached) {
		t.Fatalf("concurrent attach error = %v, want ErrAttached", err)
	}
	pid := requestProviderPID(t, first, 7, "pid")
	if _, err := fmt.Fprintln(first.Stdin, `{"id":8,"method":"emit-later"}`); err != nil {
		t.Fatalf("send delayed frame: %v", err)
	}
	if err := first.Stdin.Close(); err != nil {
		t.Fatalf("detach: %v", err)
	}

	var second *Transport
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		second, err = attach(context.Background(), d, true)
		if err == nil {
			break
		}
		if !errors.Is(err, ErrAttached) {
			t.Fatalf("reattach: %v", err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if second == nil {
		t.Fatal("host never released first controller")
		return
	}
	if !second.Reconnected || second.NextRequestID != 8 {
		t.Fatalf("reattach metadata = reconnected:%v next:%d", second.Reconnected, second.NextRequestID)
	}

	_ = second.Stdin.(interface{ SetReadDeadline(time.Time) error }).SetReadDeadline(time.Now().Add(3 * time.Second))
	line, err := bufio.NewReader(second.Stdout).ReadBytes('\n')
	if err != nil || !json.Valid(line) {
		t.Fatalf("replayed output = %q err=%v", line, err)
	}
	var replay struct {
		Method string `json:"method"`
	}
	_ = json.Unmarshal(line, &replay)
	if replay.Method != "turn/completed" {
		t.Fatalf("replayed method = %q", replay.Method)
	}
	if got := requestProviderPID(t, second, 9, "pid-again"); got != pid {
		t.Fatalf("provider pid changed across daemon detach: %d -> %d", pid, got)
	}
	_ = second.Stdin.Close()
	if err := Shutdown(context.Background(), dataDir, cfg.SessionID); err != nil {
		t.Fatalf("shutdown: %v", err)
	}
	select {
	case err := <-hostDone:
		if err != nil {
			t.Fatalf("host exit: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("host did not exit after explicit shutdown")
	}
}

func TestHostReplaysUnansweredServerRequestAfterDetach(t *testing.T) {
	dataDir := t.TempDir()
	cfg := Config{SessionID: "approval", DataDir: dataDir, Workdir: t.TempDir(),
		Env:  append(os.Environ(), "TALLPINE_CHAT_HOST_PROVIDER_HELPER=1"),
		Argv: []string{os.Args[0], "-test.run=TestProviderHelper"}}
	done := make(chan error, 1)
	go func() { done <- Run(context.Background(), cfg) }()
	d := awaitDescriptor(t, dataDir, cfg.SessionID)
	first, err := attach(context.Background(), d, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fmt.Fprintln(first.Stdin, `{"id":5,"method":"request-approval"}`); err != nil {
		t.Fatal(err)
	}
	firstReader := bufio.NewReader(first.Stdout)
	line, err := firstReader.ReadBytes('\n')
	if err != nil || !bytes.Contains(line, []byte(`"id":700`)) {
		t.Fatalf("first server request = %q err=%v", line, err)
	}
	_ = first.Stdin.Close()

	second := awaitAttach(t, d)
	secondReader := bufio.NewReader(second.Stdout)
	line, err = secondReader.ReadBytes('\n')
	if err != nil || !bytes.Contains(line, []byte(`"id":700`)) {
		t.Fatalf("replayed server request = %q err=%v", line, err)
	}
	if _, err := fmt.Fprintln(second.Stdin, `{"id":700,"result":{"decision":"accept"}}`); err != nil {
		t.Fatal(err)
	}
	line, err = secondReader.ReadBytes('\n')
	if err != nil || !bytes.Contains(line, []byte(`"method":"approval/received"`)) {
		t.Fatalf("provider did not continue after replayed approval = %q err=%v", line, err)
	}
	_ = second.Stdin.Close()
	if err := Shutdown(context.Background(), dataDir, cfg.SessionID); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

type silentHandshake struct {
	conn net.Conn
	err  error
}

func silentHandshakePeer(t *testing.T) (string, <-chan silentHandshake) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	accepted := make(chan silentHandshake, 1)
	go func() {
		conn, acceptErr := listener.Accept()
		if acceptErr == nil {
			_, acceptErr = bufio.NewReader(conn).ReadBytes('\n')
		}
		accepted <- silentHandshake{conn: conn, err: acceptErr}
	}()
	return listener.Addr().String(), accepted
}

func awaitSilentHandshake(t *testing.T, accepted <-chan silentHandshake) net.Conn {
	t.Helper()
	select {
	case result := <-accepted:
		if result.err != nil {
			t.Fatalf("accept silent handshake: %v", result.err)
		}
		return result.conn
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for silent handshake")
		return nil
	}
}

func awaitDescriptor(t *testing.T, dataDir, sessionID string) Descriptor {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		d, err := readDescriptor(dataDir, sessionID)
		if err == nil {
			return d
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("chat host descriptor not published")
	return Descriptor{}
}

func awaitAttach(t *testing.T, d Descriptor) *Transport {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		transport, err := attach(context.Background(), d, true)
		if err == nil {
			return transport
		}
		if !errors.Is(err, ErrAttached) {
			t.Fatalf("attach: %v", err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("host never released detached controller")
	return nil
}

func requestProviderPID(t *testing.T, transport *Transport, id int64, method string) int {
	t.Helper()
	if _, err := fmt.Fprintf(transport.Stdin, `{"id":%d,"method":%q}`+"\n", id, method); err != nil {
		t.Fatalf("provider request: %v", err)
	}
	line, err := bufio.NewReader(transport.Stdout).ReadBytes('\n')
	if err != nil {
		t.Fatalf("provider response: %v", err)
	}
	var response struct {
		ID     int64 `json:"id"`
		Result struct {
			PID int `json:"pid"`
		} `json:"result"`
	}
	if err := json.Unmarshal(line, &response); err != nil {
		t.Fatalf("decode provider response %q: %v", line, err)
	}
	if response.ID != id || response.Result.PID <= 0 {
		t.Fatalf("provider response = id:%d pid:%s", response.ID, strconv.Itoa(response.Result.PID))
	}
	return response.Result.PID
}
