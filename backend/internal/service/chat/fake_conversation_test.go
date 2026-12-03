package chat_test

import (
	"context"
	"fmt"
	"maps"
	"sync"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
)

/* ---- a fake conversation the controller can drive ---------------------- */

type fakeConversation struct {
	// noNetwork makes SandboxAllowsNetwork report a sandbox with no network.
	noNetwork bool
	// networkMode, when set, is the one approval mode whose sandbox has network.
	networkMode            ports.PermissionMode
	events                 chan ports.ChatEvent
	providerConversationID string

	mu        sync.Mutex
	sent      []ports.ChatUserMessage
	caps      ports.ChatCapabilities
	resolved  map[string]ports.ChatDecision
	sendCalls int
	turnSeq   int
	sendErr   error
	// beforeSend runs at the start of SendTurn, outside the fake's lock.
	beforeSend         func()
	onSend             func(providerTurnID string)
	onClose            func()
	closeStarted       chan struct{}
	closeEventsRelease <-chan struct{}
	closeSignalOnce    sync.Once
	closeOnce          sync.Once
}

type deferredConversation struct {
	*fakeConversation
	start func(string) error
}

func (f *deferredConversation) StartDeferredTurn(providerTurnID string) error {
	return f.start(providerTurnID)
}

func (f *deferredConversation) DiscardDeferredTurn(string) {}

func newFakeConversation() *fakeConversation {
	return &fakeConversation{
		events:                 make(chan ports.ChatEvent, 64),
		providerConversationID: "thread-1",
		resolved:               map[string]ports.ChatDecision{},
	}
}

func (f *fakeConversation) ProviderConversationID() string { return f.providerConversationID }

// SandboxAllowsNetwork is the agent sandbox's network, as Codex reports it;
// noNetwork plays a Codex thread in accept-edits or auto.
func (f *fakeConversation) SandboxAllowsNetwork(mode ports.PermissionMode) bool {
	if f.networkMode != "" {
		return mode == f.networkMode
	}
	return !f.noNetwork
}
func (f *fakeConversation) Capabilities() ports.ChatCapabilities {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.caps == nil {
		return productionCaps()
	}
	return maps.Clone(f.caps)
}
func (f *fakeConversation) setCapabilities(caps ports.ChatCapabilities) {
	f.mu.Lock()
	f.caps = maps.Clone(caps)
	f.mu.Unlock()
}
func (f *fakeConversation) Events() <-chan ports.ChatEvent { return f.events }

func (f *fakeConversation) SendTurn(_ context.Context, msg ports.ChatUserMessage) (ports.ChatTurnRef, error) {
	f.mu.Lock()
	if hook := f.beforeSend; hook != nil {
		f.mu.Unlock()
		hook()
		f.mu.Lock()
	}
	f.sendCalls++
	if f.sendErr != nil {
		f.mu.Unlock()
		return ports.ChatTurnRef{}, f.sendErr
	}
	f.sent = append(f.sent, msg)
	f.turnSeq++
	providerTurnID := fmt.Sprintf("provider-turn-%d", f.turnSeq)
	onSend := f.onSend
	f.mu.Unlock()
	if onSend != nil {
		onSend(providerTurnID)
	}
	return ports.ChatTurnRef{ProviderTurnID: providerTurnID}, nil
}

// sentTexts is what actually reached the provider, in order. Queuing is only real
// if a message the user typed mid-turn is absent from this until the turn ends.
func (f *fakeConversation) sentTexts() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	texts := make([]string, 0, len(f.sent))
	for _, msg := range f.sent {
		texts = append(texts, msg.Text)
	}
	return texts
}

func (f *fakeConversation) sentMessages() []ports.ChatUserMessage {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]ports.ChatUserMessage(nil), f.sent...)
}

func (f *fakeConversation) sendCallCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.sendCalls
}

func (f *fakeConversation) Interrupt(context.Context, string) error { return nil }

func (f *fakeConversation) ResolveRequest(_ context.Context, id string, d ports.ChatDecision) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.resolved[id] = d
	return nil
}

func (f *fakeConversation) Close() error {
	f.mu.Lock()
	onClose := f.onClose
	closeStarted := f.closeStarted
	closeEventsRelease := f.closeEventsRelease
	f.mu.Unlock()
	if onClose != nil {
		onClose()
	}
	if closeStarted != nil {
		f.closeSignalOnce.Do(func() { close(closeStarted) })
	}
	closeEvents := func() {
		f.closeOnce.Do(func() { close(f.events) })
	}
	if closeEventsRelease != nil {
		go func() {
			<-closeEventsRelease
			closeEvents()
		}()
		return nil
	}
	closeEvents()
	return nil
}

func (f *fakeConversation) emit(events ...ports.ChatEvent) {
	for _, event := range events {
		f.events <- event
	}
}

func (f *fakeConversation) decisionFor(id string) (ports.ChatDecision, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	d, ok := f.resolved[id]
	return d, ok
}

func conversationReconnectedLive(conversation ports.ChatConversation) bool {
	reconnected, ok := conversation.(ports.ChatLiveReconnector)
	return ok && reconnected.ReconnectedLive()
}

type reviewerModelConversation struct{ *fakeConversation }

func (c reviewerModelConversation) ListModels(context.Context) ([]ports.ChatModel, error) {
	return []ports.ChatModel{{ID: "review-model", DisplayName: "Review model", Efforts: []string{"high"}}}, nil
}

// configOptionConversation models a provider that owns its own session config
// (e.g. Claude Code's model picker), so SetConfigOption has a real surface to
// drive.
type configOptionConversation struct {
	*fakeConversation
	mu      sync.Mutex
	applied []ports.ChatConfigOptionValue
}

func (c *configOptionConversation) ListConfigOptions(context.Context) ([]ports.ChatConfigOption, error) {
	return c.catalog(), nil
}

func (c *configOptionConversation) SetConfigOption(_ context.Context, _ string, value ports.ChatConfigOptionValue) ([]ports.ChatConfigOption, error) {
	c.mu.Lock()
	c.applied = append(c.applied, value)
	c.mu.Unlock()
	return c.catalog(), nil
}

// catalog reflects the most recently applied model select, the way a provider
// reports the post-change state back.
func (c *configOptionConversation) catalog() []ports.ChatConfigOption {
	c.mu.Lock()
	defer c.mu.Unlock()
	current := ""
	if len(c.applied) > 0 {
		current = c.applied[len(c.applied)-1].Select
	}
	return []ports.ChatConfigOption{{
		ID: "model", Category: "model",
		Type:    ports.ChatConfigOptionSelect,
		Current: ports.ChatConfigOptionValue{Select: current},
	}}
}

type completionOnInterruptConversation struct{ *fakeConversation }

func (c *completionOnInterruptConversation) Interrupt(_ context.Context, turn string) error {
	// ACP completes its prompt goroutine from the same cancellation handshake;
	// this event can therefore be queued before session/cancel returns.
	c.emit(ports.ChatEvent{
		Kind: ports.ChatEventTurnCompleted, ProviderTurnID: turn,
		TurnState: domain.TurnStateInterrupted,
	})
	return nil
}

// interruptRecorder answers turn/interrupt the way the provider does: it refuses
// any turn it has not been told to consider active.
type interruptRecorder struct {
	*fakeConversation
	activeMu sync.Mutex
	active   map[string]bool
	attempts []string
}

// blockingDispatchConversation exposes the interval in which Send owns sendMu
// but has not yet published pendingTurnID. Stop must wait for dispatch and then
// retain the normal provider-ack grace period.
type blockingDispatchConversation struct {
	*interruptRecorder
	sendStarted chan struct{}
	releaseSend chan struct{}
	attempted   chan struct{}
	startOnce   sync.Once
	attemptOnce sync.Once
}

func newBlockingDispatchConversation() *blockingDispatchConversation {
	return &blockingDispatchConversation{
		interruptRecorder: newInterruptRecorder(),
		sendStarted:       make(chan struct{}),
		releaseSend:       make(chan struct{}),
		attempted:         make(chan struct{}),
	}
}

func (c *blockingDispatchConversation) SendTurn(
	ctx context.Context,
	msg ports.ChatUserMessage,
) (ports.ChatTurnRef, error) {
	c.startOnce.Do(func() { close(c.sendStarted) })
	select {
	case <-c.releaseSend:
		return c.fakeConversation.SendTurn(ctx, msg)
	case <-ctx.Done():
		return ports.ChatTurnRef{}, ctx.Err()
	}
}

func (c *blockingDispatchConversation) Interrupt(ctx context.Context, turn string) error {
	c.attemptOnce.Do(func() { close(c.attempted) })
	return c.interruptRecorder.Interrupt(ctx, turn)
}

// blockingInterruptRefusalConversation holds the provider refusal open so a
// message can arrive after Stop began but before reconciliation runs.
type blockingInterruptRefusalConversation struct {
	*fakeConversation
	started     chan struct{}
	release     chan struct{}
	startedOnce sync.Once
	releaseOnce sync.Once
}

func newBlockingInterruptRefusalConversation() *blockingInterruptRefusalConversation {
	return &blockingInterruptRefusalConversation{
		fakeConversation: newFakeConversation(),
		started:          make(chan struct{}),
		release:          make(chan struct{}),
	}
}

func (c *blockingInterruptRefusalConversation) Interrupt(ctx context.Context, _ string) error {
	c.startedOnce.Do(func() { close(c.started) })
	select {
	case <-c.release:
		return ports.ErrChatNoActiveTurn
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (c *blockingInterruptRefusalConversation) unblock() {
	c.releaseOnce.Do(func() { close(c.release) })
}

// completionBeforeRefusalConversation lets the committed completion win the
// controller's send lock before the provider's stale refusal reaches Interrupt.
type completionBeforeRefusalConversation struct {
	*fakeConversation
	emitted     chan struct{}
	release     chan struct{}
	emittedOnce sync.Once
	releaseOnce sync.Once
}

func newCompletionBeforeRefusalConversation() *completionBeforeRefusalConversation {
	return &completionBeforeRefusalConversation{
		fakeConversation: newFakeConversation(),
		emitted:          make(chan struct{}),
		release:          make(chan struct{}),
	}
}

func (c *completionBeforeRefusalConversation) Interrupt(ctx context.Context, turn string) error {
	c.emittedOnce.Do(func() {
		c.emit(ports.ChatEvent{
			Kind: ports.ChatEventTurnCompleted, ProviderTurnID: turn,
			TurnState: domain.TurnStateCompleted,
		})
		close(c.emitted)
	})
	select {
	case <-c.release:
		return ports.ErrChatNoActiveTurn
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (c *completionBeforeRefusalConversation) unblock() {
	c.releaseOnce.Do(func() { close(c.release) })
}

func newInterruptRecorder() *interruptRecorder {
	return &interruptRecorder{fakeConversation: newFakeConversation(), active: map[string]bool{}}
}

func (r *interruptRecorder) markActive(turn string) {
	r.activeMu.Lock()
	defer r.activeMu.Unlock()
	r.active[turn] = true
}

func (r *interruptRecorder) Interrupt(_ context.Context, turn string) error {
	r.activeMu.Lock()
	defer r.activeMu.Unlock()
	r.attempts = append(r.attempts, turn)
	if !r.active[turn] {
		return ports.ErrChatNoActiveTurn
	}
	return nil
}

func (r *interruptRecorder) attemptCount() int {
	r.activeMu.Lock()
	defer r.activeMu.Unlock()
	return len(r.attempts)
}

// compactingConversation is a provider that can reclaim context. The plain fake
// deliberately cannot, so the unsupported path stays exercised by every other test.
type compactingConversation struct {
	*fakeConversation

	compactMu sync.Mutex
	calls     int
}

func newCompactingConversation() *compactingConversation {
	conv := &compactingConversation{fakeConversation: newFakeConversation()}
	caps := productionCaps()
	caps[ports.ChatCapabilityCompaction] = true
	conv.setCapabilities(caps)
	return conv
}

func (c *compactingConversation) Compact(context.Context) (ports.ChatCompactionResult, error) {
	c.compactMu.Lock()
	defer c.compactMu.Unlock()
	c.calls++
	// What is about to be reclaimed, not what was: the real provider accepts the
	// request and does the work as its own turn afterwards.
	return ports.ChatCompactionResult{TokensBefore: 15650}, nil
}

func (c *compactingConversation) compactCalls() int {
	c.compactMu.Lock()
	defer c.compactMu.Unlock()
	return c.calls
}
