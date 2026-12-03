package agent

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
)

type fakeAgent struct {
	err   error
	delay time.Duration
}

type fakeAuthAgent struct {
	fakeAgent
	status    ports.AgentAuthStatus
	authErr   error
	authDelay time.Duration
}

type probeTrackingAgent struct {
	fakeAgent
	onProbe func()
}

type concurrentResolverAgent struct {
	fakeAgent
	active  atomic.Int32
	calls   atomic.Int32
	overlap atomic.Bool
}

type countingResolverAgent struct {
	fakeAgent
	calls atomic.Int32
}

type blockingSubsequentResolverAgent struct {
	fakeAgent
	calls   atomic.Int32
	started chan struct{}
	release chan struct{}
	once    sync.Once
}

type startupPresenceAgent struct {
	fakeAgent
	normalResolveCalls *atomic.Int32
	presenceCalls      *atomic.Int32
	authCalls          *atomic.Int32
}

type identityPendingAgent struct {
	fakeAgent
	normalResolveCalls *atomic.Int32
	presenceCalls      *atomic.Int32
}

type mutableInstallAgent struct {
	fakeAgent
	installed atomic.Bool
}

type invalidatingAgent struct {
	fakeAgent
	calls atomic.Int32
}

type mutableAuthAgent struct {
	fakeAgent
	status    *ports.AgentAuthStatus
	authCalls atomic.Int32
}

type blockingResolverAgent struct {
	fakeAgent
	started chan struct{}
	release chan struct{}
	once    sync.Once
}

type fakeModelCache struct {
	mu      sync.RWMutex
	records map[string]ports.CachedAgentModelCatalog
	puts    int
	putErr  error
}

type fakeSessionUsageLookup struct {
	records []domain.SessionRecord
	err     error
}

func (f fakeSessionUsageLookup) ListAllSessions(context.Context) ([]domain.SessionRecord, error) {
	return f.records, f.err
}

type fakeModelDiscoverer struct {
	mu                     sync.Mutex
	version                string
	catalog                ports.AgentModelCatalog
	err                    error
	discoverCalls          atomic.Int32
	successfulCalls        atomic.Int32
	lastRequest            ports.AgentModelDiscoveryRequest
	fingerprintRequests    atomic.Int32
	lastFingerprintRequest atomic.Pointer[ports.AgentModelDiscoveryRequest]
	delay                  time.Duration
	active                 atomic.Int32
	maxActive              atomic.Int32
	overlap                atomic.Bool
}

type blockingSubsequentModelDiscoverer struct {
	*fakeModelDiscoverer
	started chan struct{}
	release chan struct{}
	once    sync.Once
}

func (f *fakeModelDiscoverer) Discover(ctx context.Context, request ports.AgentModelDiscoveryRequest) (ports.AgentModelCatalog, error) {
	f.discoverCalls.Add(1)
	active := f.active.Add(1)
	for {
		maximum := f.maxActive.Load()
		if active <= maximum || f.maxActive.CompareAndSwap(maximum, active) {
			break
		}
	}
	if active != 1 {
		f.overlap.Store(true)
	}
	defer f.active.Add(-1)
	if f.delay > 0 {
		timer := time.NewTimer(f.delay)
		defer timer.Stop()
		select {
		case <-timer.C:
		case <-ctx.Done():
			return ports.AgentModelCatalog{AgentID: request.AgentID, Models: []ports.AgentModelInfo{}}, ctx.Err()
		}
	}
	f.mu.Lock()
	f.lastRequest = request
	catalog := f.catalog
	discoverErr := f.err
	f.mu.Unlock()
	if catalog.AgentID == "" {
		catalog.AgentID = request.AgentID
	}
	if catalog.Models == nil {
		catalog.Models = []ports.AgentModelInfo{}
	}
	if catalog.FetchedAt.IsZero() {
		catalog.FetchedAt = time.Now().UTC()
	}
	if discoverErr == nil {
		f.successfulCalls.Add(1)
	}
	return catalog, discoverErr
}

func (f *blockingSubsequentModelDiscoverer) Discover(ctx context.Context, request ports.AgentModelDiscoveryRequest) (ports.AgentModelCatalog, error) {
	if f.discoverCalls.Load() > 0 {
		f.once.Do(func() { close(f.started) })
		select {
		case <-f.release:
		case <-ctx.Done():
			return ports.AgentModelCatalog{}, ctx.Err()
		}
	}
	return f.fakeModelDiscoverer.Discover(ctx, request)
}

type cancelAwareModelDiscoverer struct{ started chan struct{} }

func (d *cancelAwareModelDiscoverer) Discover(ctx context.Context, request ports.AgentModelDiscoveryRequest) (ports.AgentModelCatalog, error) {
	close(d.started)
	<-ctx.Done()
	return ports.AgentModelCatalog{AgentID: request.AgentID}, ctx.Err()
}
func (*cancelAwareModelDiscoverer) CatalogFingerprint(context.Context, ports.AgentModelDiscoveryRequest) string {
	return "v1"
}
func (*cancelAwareModelDiscoverer) Manual(agentID string) ports.AgentModelCatalog {
	return ports.AgentModelCatalog{AgentID: agentID, Models: []ports.AgentModelInfo{}}
}

func (f *fakeModelDiscoverer) CatalogFingerprint(_ context.Context, request ports.AgentModelDiscoveryRequest) string {
	f.fingerprintRequests.Add(1)
	f.lastFingerprintRequest.Store(&request)
	return f.version
}

func (f *fakeModelDiscoverer) Manual(agentID string) ports.AgentModelCatalog {
	return ports.AgentModelCatalog{
		AgentID:          agentID,
		SelectionMode:    ports.ModelSelectionText,
		Models:           []ports.AgentModelInfo{},
		CustomModelEntry: ports.CustomModelEntryDirect,
		AllowCustom:      true,
		Source:           "manual",
		FetchedAt:        time.Now().UTC(),
	}
}

func (f *fakeModelCache) GetAgentModelCatalog(_ context.Context, agentID, projectID string) (ports.CachedAgentModelCatalog, bool, error) {
	f.mu.RLock()
	defer f.mu.RUnlock()
	record, ok := f.records[agentID+"\x00"+projectID]
	return record, ok, nil
}

func (f *fakeModelCache) ListAgentModelCatalogsByAgent(_ context.Context, agentID string) ([]ports.CachedAgentModelCatalog, error) {
	f.mu.RLock()
	defer f.mu.RUnlock()
	records := make([]ports.CachedAgentModelCatalog, 0)
	for _, record := range f.records {
		if record.AgentID == agentID {
			records = append(records, record)
		}
	}
	return records, nil
}

func (f *fakeModelCache) UpsertAgentModelCatalog(_ context.Context, record ports.CachedAgentModelCatalog) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.putErr != nil {
		return f.putErr
	}
	if f.records == nil {
		f.records = map[string]ports.CachedAgentModelCatalog{}
	}
	f.records[record.AgentID+"\x00"+record.ProjectID] = record
	f.puts++
	return nil
}

func (f *concurrentResolverAgent) ResolveBinary(ctx context.Context) (string, error) {
	f.calls.Add(1)
	if f.active.Add(1) != 1 {
		f.overlap.Store(true)
	}
	defer f.active.Add(-1)
	select {
	case <-time.After(5 * time.Millisecond):
		return "agent", nil
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func (f *countingResolverAgent) ResolveBinary(ctx context.Context) (string, error) {
	f.calls.Add(1)
	return f.fakeAgent.ResolveBinary(ctx)
}

func (f *blockingSubsequentResolverAgent) ResolveBinary(ctx context.Context) (string, error) {
	if f.calls.Add(1) == 1 {
		return f.fakeAgent.ResolveBinary(ctx)
	}
	f.once.Do(func() { close(f.started) })
	select {
	case <-f.release:
		return f.fakeAgent.ResolveBinary(ctx)
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func (f *mutableInstallAgent) ResolveBinary(context.Context) (string, error) {
	if !f.installed.Load() {
		return "", ports.ErrAgentBinaryNotFound
	}
	return "agent", nil
}

func (f *invalidatingAgent) InvalidateBinaryResolution() {
	f.calls.Add(1)
}

func (f *mutableAuthAgent) AuthStatus(context.Context) (ports.AgentAuthStatus, error) {
	f.authCalls.Add(1)
	return *f.status, nil
}

func (f *blockingResolverAgent) ResolveBinary(ctx context.Context) (string, error) {
	f.once.Do(func() { close(f.started) })
	select {
	case <-f.release:
		return "agent", nil
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func (f fakeAgent) GetConfigSpec(context.Context) (ports.ConfigSpec, error) {
	return ports.ConfigSpec{}, nil
}

func (f fakeAgent) GetLaunchCommand(ctx context.Context, _ ports.LaunchConfig) ([]string, error) {
	if f.delay > 0 {
		select {
		case <-time.After(f.delay):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if f.err != nil {
		return nil, f.err
	}
	return []string{"agent"}, nil
}

func (f fakeAgent) ResolveBinary(ctx context.Context) (string, error) {
	if f.delay > 0 {
		select {
		case <-time.After(f.delay):
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	if f.err != nil {
		return "", f.err
	}
	return "agent", nil
}

func (f probeTrackingAgent) ResolveBinary(ctx context.Context) (string, error) {
	if f.onProbe != nil {
		f.onProbe()
	}
	return f.fakeAgent.ResolveBinary(ctx)
}

func (f fakeAgent) GetPromptDeliveryStrategy(context.Context, ports.LaunchConfig) (ports.PromptDeliveryStrategy, error) {
	return ports.PromptDeliveryInCommand, nil
}

func (f fakeAgent) GetAgentHooks(context.Context, ports.WorkspaceHookConfig) error {
	return nil
}

func (f fakeAgent) GetRestoreCommand(context.Context, ports.RestoreConfig) ([]string, bool, error) {
	return nil, false, nil
}

func (f fakeAgent) SessionInfo(context.Context, ports.SessionRef) (ports.SessionInfo, bool, error) {
	return ports.SessionInfo{}, false, nil
}

func (f fakeAuthAgent) AuthStatus(ctx context.Context) (ports.AgentAuthStatus, error) {
	if f.authDelay > 0 {
		select {
		case <-time.After(f.authDelay):
		case <-ctx.Done():
			return ports.AgentAuthStatusUnknown, ctx.Err()
		}
	}
	return f.status, f.authErr
}

func (f startupPresenceAgent) ResolveBinary(context.Context) (string, error) {
	f.normalResolveCalls.Add(1)
	return "", errors.New("normal resolution must not run during startup")
}

func (f startupPresenceAgent) ResolveBinaryPresence(context.Context) (string, error) {
	f.presenceCalls.Add(1)
	return "/usr/local/bin/muse", nil
}

func (f startupPresenceAgent) AuthStatus(context.Context) (ports.AgentAuthStatus, error) {
	f.authCalls.Add(1)
	return ports.AgentAuthStatusAuthorized, nil
}

func (f identityPendingAgent) ResolveBinary(ctx context.Context) (string, error) {
	f.normalResolveCalls.Add(1)
	return f.fakeAgent.ResolveBinary(ctx)
}

func (f identityPendingAgent) ResolveBinaryPresence(context.Context) (string, error) {
	f.presenceCalls.Add(1)
	return "", ports.ErrAgentBinaryIdentityUnknown
}

func harnessAgent(id, label string, err error) ports.HarnessAgent {
	return ports.HarnessAgent{
		Harness: domain.AgentHarness(id),
		Name:    label,
		Agent:   fakeAgent{err: err},
	}
}

func harnessAuthAgent(id, label string, status ports.AgentAuthStatus, err error) ports.HarnessAgent {
	return ports.HarnessAgent{
		Harness: domain.AgentHarness(id),
		Name:    label,
		Agent:   fakeAuthAgent{fakeAgent: fakeAgent{}, status: status, authErr: err},
	}
}

func signInRequiredDiscoverer() *fakeModelDiscoverer {
	return &fakeModelDiscoverer{
		version: "v1",
		err:     fmt.Errorf("kiro model discovery: %w", ports.ErrAgentModelDiscoverySignInRequired),
	}
}

func (f *fakeModelDiscoverer) signIn(models ...ports.AgentModelInfo) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.err = nil
	f.catalog = ports.AgentModelCatalog{SelectionMode: ports.ModelSelectionCatalog, Models: models, Source: "cli"}
}

func (f *fakeModelDiscoverer) signOut() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.err = fmt.Errorf("kiro model discovery: %w", ports.ErrAgentModelDiscoverySignInRequired)
}
