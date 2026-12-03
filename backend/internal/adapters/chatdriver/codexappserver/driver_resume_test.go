package codexappserver

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"tallpine.eu/tallpine/backend/internal/adapters/chatdriver/persistenthost"
	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
)

func TestReconnectAdoptsInitializedHostWithoutNativeResume(t *testing.T) {
	d, srv := newTestDriver(t)
	srv.replyError("initialize", -32600, "Already initialized")
	prepareCalls := 0
	proc, err := d.spawn(context.Background(), "codex", "/tmp/ws", nil)
	if err != nil {
		t.Fatal(err)
	}
	d.persistent = true
	d.connectHost = func(_ context.Context, cfg persistenthost.Config) (*persistenthost.Transport, error) {
		if !cfg.ReconnectOnly {
			t.Fatal("startup reconnect allowed a provider launch")
		}
		return &persistenthost.Transport{
			Stdin: proc.stdin, Stdout: proc.stdout, Reconnected: true, NextRequestID: 41,
		}, nil
	}

	conv, err := d.Reconnect(context.Background(), ports.ChatResumeConfig{
		SessionID: "tallpine-reconnect", ProviderConversationID: "thread-survived",
		DataDir: t.TempDir(), WorkspacePath: "/tmp/ws",
		PrepareEnv: func(context.Context) (map[string]string, error) {
			prepareCalls++
			return map[string]string{"TALLPINE_BROWSER_CAPABILITY": "rotated"}, nil
		},
	})
	if err != nil {
		t.Fatalf("Resume: %v", err)
	}
	defer func() { _ = conv.Close() }()
	if got := conv.ProviderConversationID(); got != "thread-survived" {
		t.Fatalf("provider conversation id = %q", got)
	}
	if prepareCalls != 0 {
		t.Fatalf("live Codex reconnect prepared launch-only environment %d times", prepareCalls)
	}
	if srv.sentMethod("thread/resume") || srv.sentMethod("initialized") {
		t.Fatal("reconnect to an initialized app-server repeated its handshake")
	}
	if !conv.(*conversation).ReconnectedLive() {
		t.Fatal("reconnect to an initialized app-server was not reported live")
	}

	lister := conv.(ports.ChatModelLister)
	if _, err := lister.ListModels(context.Background()); err != nil {
		t.Fatalf("ListModels: %v", err)
	}
	request := srv.awaitFrame(func(f frame) bool { return f.Method == "model/list" })
	// 42 went to the initialize the app-server refused.
	if request.ID == nil || string(*request.ID) != "43" {
		t.Fatalf("first request id after reconnect = %v, want 43", request.ID)
	}
}

// A daemon that stopped before initialize finished leaves a live host whose
// app-server was never initialized. The reconnect initializes it and opens the
// stored thread, instead of adopting a host that answers "Not initialized".
func TestReconnectInitializesAHostThatNeverWas(t *testing.T) {
	d, srv := newTestDriver(t)
	proc, err := d.spawn(context.Background(), "codex", "/tmp/ws", nil)
	if err != nil {
		t.Fatal(err)
	}
	d.persistent = true
	d.connectHost = func(_ context.Context, cfg persistenthost.Config) (*persistenthost.Transport, error) {
		return &persistenthost.Transport{
			Stdin: proc.stdin, Stdout: proc.stdout, Reconnected: true, NextRequestID: 41,
		}, nil
	}

	conv, err := d.Resume(context.Background(), ports.ChatResumeConfig{
		SessionID: "tallpine-uninitialized", ProviderConversationID: "thread-1",
		DataDir: t.TempDir(), WorkspacePath: "/tmp/ws",
	})
	if err != nil {
		t.Fatalf("Resume: %v", err)
	}
	defer func() { _ = conv.Close() }()
	if !srv.sentMethod("initialize") || !srv.sentMethod("thread/resume") {
		t.Fatalf("handshake: initialize=%v resume=%v, want both",
			srv.sentMethod("initialize"), srv.sentMethod("thread/resume"))
	}
	if conv.(*conversation).ReconnectedLive() {
		t.Fatal("an app-server initialized just now was reported as a live reconnect")
	}
}

func TestCodexHibernateStopsAppServerAndNativeResumesThread(t *testing.T) {
	d, firstServer := newTestDriver(t)
	workspace := t.TempDir()
	first, err := d.Start(context.Background(), ports.ChatStartConfig{
		SessionID: "hibernate-codex", WorkspacePath: workspace,
	})
	if err != nil {
		t.Fatal(err)
	}
	threadID := first.ProviderConversationID()
	if _, err := first.SendTurn(context.Background(), ports.ChatUserMessage{Text: "first turn"}); err != nil {
		t.Fatal(err)
	}
	firstServer.push(`{"method":"turn/started","params":{"threadId":"thread-1","turn":{"id":"turn-1","status":"inProgress","items":[]}}}`)
	firstServer.push(`{"method":"turn/completed","params":{"threadId":"thread-1","turn":{"id":"turn-1","status":"completed","items":[]}}}`)
	if completed := nextEvent(t, first.Events(), ports.ChatEventTurnCompleted); completed.TurnState != domain.TurnStateCompleted {
		t.Fatalf("first turn state = %q", completed.TurnState)
	}
	stopped := false
	provider := first.(*conversation)
	provider.proc.terminate = func() error {
		stopped = true
		return provider.proc.stop()
	}
	if err := first.(ports.ChatProviderHibernator).Hibernate(); err != nil {
		t.Fatal(err)
	}
	if !stopped {
		t.Fatal("hibernate detached the controller but left app-server alive")
	}

	replacement, server := newTestDriver(t)
	server.reply("turn/start", `{"turn":{"id":"turn-2","status":"inProgress","items":[]}}`)
	resumed, err := replacement.Resume(context.Background(), ports.ChatResumeConfig{
		SessionID: "hibernate-codex", WorkspacePath: workspace, ProviderConversationID: threadID,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resumed.Close() }()
	if resumed.ProviderConversationID() != threadID || !server.sentMethod("thread/resume") {
		t.Fatal("replacement app-server did not resume the same Codex thread")
	}
	second, err := resumed.SendTurn(context.Background(), ports.ChatUserMessage{Text: "second turn", ClientMessageID: "after-hibernate"})
	if err != nil || second.ProviderTurnID != "turn-2" {
		t.Fatalf("second turn = %+v, %v", second, err)
	}
	request := server.awaitFrame(func(f frame) bool { return f.Method == "turn/start" })
	var params struct {
		ThreadID            string `json:"threadId"`
		ClientUserMessageID string `json:"clientUserMessageId"`
	}
	if err := json.Unmarshal(request.Params, &params); err != nil {
		t.Fatal(err)
	}
	if params.ThreadID != threadID || params.ClientUserMessageID != "after-hibernate" || server.sentMethod("thread/start") {
		t.Fatalf("second turn targeted %q with key %q; fresh thread started=%v",
			params.ThreadID, params.ClientUserMessageID, server.sentMethod("thread/start"))
	}
}

func TestResumeDoesNotCompeteWithAttachedHostDuringDaemonOverlap(t *testing.T) {
	d, srv := newTestDriver(t)
	d.persistent = true
	d.connectHost = func(context.Context, persistenthost.Config) (*persistenthost.Transport, error) {
		return nil, persistenthost.ErrAttached
	}
	_, err := d.Resume(context.Background(), ports.ChatResumeConfig{
		SessionID: "tallpine-overlap", ProviderConversationID: "thread-live",
		DataDir: t.TempDir(), WorkspacePath: "/tmp/ws",
	})
	if err == nil || !errors.Is(err, persistenthost.ErrAttached) {
		t.Fatalf("Resume error = %v, want attached-host refusal", err)
	}
	if !errors.Is(err, ports.ErrChatRecoveryInconclusive) {
		t.Fatalf("Resume error = %v, want recovery-inconclusive classification", err)
	}
	if srv.sentMethod("initialize") || srv.sentMethod("thread/resume") {
		t.Fatal("daemon overlap launched a competing direct provider")
	}
}

// Resume must not quietly become a fresh thread: that would present unrelated
// history as continuous.
func TestResumeFailureDoesNotFallBackToStart(t *testing.T) {
	d, srv := newTestDriver(t)
	srv.mu.Lock()
	delete(srv.responses, "thread/resume")
	srv.mu.Unlock()

	// Answer thread/resume with an error instead.
	go func() {
		f := srv.awaitFrame(func(f frame) bool { return f.Method == "thread/resume" })
		srv.push(`{"id":` + string(*f.ID) + `,"error":{"code":-32602,"message":"unknown thread"}}`)
	}()

	_, err := d.Resume(context.Background(), ports.ChatResumeConfig{
		SessionID:              "tp-1",
		ProviderConversationID: "thread-gone",
		WorkspacePath:          "/tmp/ws",
	})
	if !errors.Is(err, ports.ErrChatResumeFailed) {
		t.Fatalf("err = %v, want ErrChatResumeFailed", err)
	}

	srv.mu.Lock()
	defer srv.mu.Unlock()
	for _, f := range srv.seen {
		if f.Method == "thread/start" {
			t.Fatal("driver fell back to thread/start after a failed resume")
		}
	}
}

func TestResumeReappliesWorkspaceAndStandingInstructions(t *testing.T) {
	d, srv := newTestDriver(t)
	conv, err := d.Resume(context.Background(), ports.ChatResumeConfig{
		SessionID:              "tp-1",
		ProviderConversationID: "thread-1",
		WorkspacePath:          "/tmp/ws",
		Model:                  "selected-resume-model",
		Effort:                 "high",
		SystemPrompt:           "current Tallpine standing instructions",
	})
	if err != nil {
		t.Fatalf("Resume: %v", err)
	}
	defer func() { _ = conv.Close() }()

	resume := srv.awaitFrame(func(f frame) bool { return f.Method == "thread/resume" })
	var params struct {
		ThreadID              string            `json:"threadId"`
		Cwd                   string            `json:"cwd"`
		Model                 string            `json:"model"`
		Config                map[string]string `json:"config"`
		DeveloperInstructions string            `json:"developerInstructions"`
	}
	if err := json.Unmarshal(resume.Params, &params); err != nil {
		t.Fatalf("thread/resume params: %v", err)
	}
	if params.ThreadID != "thread-1" || params.Cwd != "/tmp/ws" {
		t.Fatalf("thread resume identity = %#v", params)
	}
	if params.Model != "selected-resume-model" {
		t.Fatalf("thread resume model = %q, want selected-resume-model", params.Model)
	}
	if params.Config["model_reasoning_effort"] != "high" {
		t.Fatalf("thread resume effort config = %q, want high", params.Config["model_reasoning_effort"])
	}
	var rawParams map[string]json.RawMessage
	if err := json.Unmarshal(resume.Params, &rawParams); err != nil {
		t.Fatalf("thread/resume raw params: %v", err)
	}
	if _, ok := rawParams["reasoningEffort"]; ok {
		t.Fatal("thread/resume sent unsupported top-level reasoningEffort")
	}
	if params.DeveloperInstructions != "current Tallpine standing instructions" {
		t.Fatalf("developerInstructions = %q", params.DeveloperInstructions)
	}
}

func TestResumeRequiresStoredThreadID(t *testing.T) {
	d, _ := newTestDriver(t)
	_, err := d.Resume(context.Background(), ports.ChatResumeConfig{WorkspacePath: "/tmp/ws"})
	if !errors.Is(err, ports.ErrChatResumeFailed) {
		t.Fatalf("err = %v, want ErrChatResumeFailed", err)
	}
}

func TestReconnectMissingHostNeverLaunchesProvider(t *testing.T) {
	driver := New(fakePlugin{binErr: errors.New("provider installation is unavailable")}, nil)
	_, err := driver.Reconnect(context.Background(), ports.ChatResumeConfig{
		SessionID: "stopped", ProviderConversationID: "thread", DataDir: t.TempDir(), WorkspacePath: t.TempDir(),
		PrepareEnv: func(context.Context) (map[string]string, error) {
			t.Fatal("health check rotated launch credentials")
			return nil, nil
		},
	})
	if !errors.Is(err, ports.ErrChatHostNotRunning) {
		t.Fatalf("error=%v", err)
	}
}
