package review

import (
	"context"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
)

type fakeReviewer struct {
	gotInv           ports.ReviewInvocation
	workingDirectory string
	env              map[string]string
}

type recordingReviewChatStop struct {
	ReviewerChatController
	stopped      string
	interrupted  string
	interruptErr error
}

func (c *recordingReviewChatStop) StopReviewChat(_ context.Context, reviewID string) error {
	c.stopped = reviewID
	return nil
}

func (c *recordingReviewChatStop) InterruptReviewChat(_ context.Context, reviewID string) error {
	c.interrupted = reviewID
	return c.interruptErr
}

func (f *fakeReviewer) ReviewCommand(_ context.Context, inv ports.ReviewInvocation) (ports.ReviewCommandSpec, error) {
	f.gotInv = inv
	return ports.ReviewCommandSpec{Argv: []string{"greptile", "review"}, Env: f.env, WorkingDirectory: f.workingDirectory}, nil
}
func (f *fakeReviewer) ReviewMessage(_ context.Context, inv ports.ReviewInvocation) (string, error) {
	f.gotInv = inv
	return inv.Prompt, nil
}

type reviewerCommandFunc struct {
	reviewer      *fakeReviewer
	reviewCommand func(context.Context, ports.ReviewInvocation) (ports.ReviewCommandSpec, error)
}

func (f reviewerCommandFunc) ReviewCommand(ctx context.Context, inv ports.ReviewInvocation) (ports.ReviewCommandSpec, error) {
	return f.reviewCommand(ctx, inv)
}

func (f reviewerCommandFunc) ReviewMessage(ctx context.Context, inv ports.ReviewInvocation) (string, error) {
	return f.reviewer.ReviewMessage(ctx, inv)
}

type fakePreLaunchReviewer struct {
	fakeReviewer
	prelaunched bool
	gotPre      ports.ReviewInvocation
}

func (f *fakePreLaunchReviewer) PreLaunch(_ context.Context, inv ports.ReviewInvocation) error {
	f.prelaunched = true
	f.gotPre = inv
	return nil
}

type fakeCancellableReviewer struct {
	fakeReviewer
	cancelled  bool
	cancelErr  error
	mode       ports.ReviewCancelMode
	interrupts int
	message    string
	input      string
	inputs     []string
}

type fakeRestoringReviewer struct {
	fakeReviewer
	restored    bool
	gotRestore  ports.ReviewInvocation
	restoreSpec ports.ReviewCommandSpec
	restoreOK   bool
	restoreErr  error
}

func (f *fakeRestoringReviewer) ReviewRestoreCommand(_ context.Context, inv ports.ReviewInvocation) (ports.ReviewCommandSpec, bool, error) {
	f.restored = true
	f.gotRestore = inv
	if f.restoreErr != nil {
		return ports.ReviewCommandSpec{}, false, f.restoreErr
	}
	if !f.restoreOK {
		return ports.ReviewCommandSpec{}, false, nil
	}
	if len(f.restoreSpec.Argv) > 0 || f.restoreSpec.InitialMessage != "" || f.restoreSpec.AgentSessionID != "" || f.restoreSpec.NativeResumed {
		return f.restoreSpec, true, nil
	}
	return ports.ReviewCommandSpec{
		Argv:          []string{"agent", "resume", inv.AgentSessionID},
		NativeResumed: true,
	}, true, nil
}

func (f *fakeCancellableReviewer) ReviewCancel(context.Context) (ports.ReviewCancelSpec, error) {
	f.cancelled = true
	if f.cancelErr != nil {
		return ports.ReviewCancelSpec{}, f.cancelErr
	}
	mode := f.mode
	if mode == "" {
		mode = ports.ReviewCancelInterrupt
	}
	return ports.ReviewCancelSpec{Mode: mode, Interrupts: f.interrupts, Message: f.message, Input: f.input, Inputs: f.inputs}, nil
}

type fakeReviewerForPreflight struct {
	CommandErr error
	Argv       []string
	Preflight  func(context.Context, string) error
}

type fakeReviewerWithLaunchSpec struct {
	spec  ports.ReviewCommandSpec
	hints ports.PromptReadinessHints
}

func (f *fakeReviewerWithLaunchSpec) ReviewCommand(context.Context, ports.ReviewInvocation) (ports.ReviewCommandSpec, error) {
	return f.spec, nil
}
func (f *fakeReviewerWithLaunchSpec) ReviewMessage(_ context.Context, inv ports.ReviewInvocation) (string, error) {
	return inv.Prompt, nil
}
func (f *fakeReviewerWithLaunchSpec) ReviewPromptReadinessHints(context.Context) (ports.PromptReadinessHints, error) {
	return f.hints, nil
}

func (f *fakeReviewerForPreflight) ReviewCommand(_ context.Context, _ ports.ReviewInvocation) (ports.ReviewCommandSpec, error) {
	if f.CommandErr != nil {
		return ports.ReviewCommandSpec{}, f.CommandErr
	}
	return ports.ReviewCommandSpec{Argv: f.Argv}, nil
}

func (f *fakeReviewerForPreflight) ReviewMessage(_ context.Context, _ ports.ReviewInvocation) (string, error) {
	return "", nil
}

func (f *fakeReviewerForPreflight) ReviewPreflight(ctx context.Context, workspacePath string) error {
	if f.Preflight == nil {
		return nil
	}
	return f.Preflight(ctx, workspacePath)
}

type fakeReviewerResolver struct {
	reviewer ports.Reviewer
	ok       bool
}

func (f fakeReviewerResolver) Reviewer(domain.ReviewerHarness) (ports.Reviewer, bool) {
	return f.reviewer, f.ok
}

type fakeAgentAuthResolver struct {
	status ports.AgentAuthStatus
	ok     bool
	err    error
}

func (f fakeAgentAuthResolver) AuthStatus(context.Context, domain.ReviewerHarness) (ports.AgentAuthStatus, bool, error) {
	return f.status, f.ok, f.err
}

type fakeRuntime struct {
	createCfg         ports.RuntimeConfig
	createErr         error
	sentMsg           string
	sentMsgs          []string
	sentInput         string
	sentInputs        []string
	sentTo            string
	alive             bool
	unsupervisedAlive bool
	supervisedRecord  bool
	interrupt         string
	interrupts        int
	destroyed         string
	destroyedAll      []string
	destroyedBefore   []string
	destroyBefore     bool
	created           bool
	output            string
	outputReads       int
	exactRef          ports.SupervisedProcessRef
}

func (f *fakeRuntime) Create(_ context.Context, cfg ports.RuntimeConfig) (ports.RuntimeHandle, error) {
	f.createCfg = cfg
	f.created = true
	if f.createErr != nil {
		return ports.RuntimeHandle{}, f.createErr
	}
	return ports.RuntimeHandle{ID: string(cfg.SessionID)}, nil
}
func (f *fakeRuntime) Destroy(_ context.Context, handle ports.RuntimeHandle) error {
	f.destroyed = handle.ID
	f.destroyedAll = append(f.destroyedAll, handle.ID)
	if !f.created {
		f.destroyBefore = true
		f.destroyedBefore = append(f.destroyedBefore, handle.ID)
	}
	return nil
}
func (f *fakeRuntime) IsAlive(_ context.Context, _ ports.RuntimeHandle) (bool, error) {
	return f.alive, nil
}
func (f *fakeRuntime) IsChildAlive(_ context.Context, _ ports.RuntimeHandle) (bool, error) {
	return f.alive, nil
}
func (f *fakeRuntime) IsUnsupervisedReviewerAlive(_ context.Context, _ ports.RuntimeHandle) (bool, error) {
	return f.unsupervisedAlive, nil
}
func (f *fakeRuntime) IsExactSupervisedProcessAlive(_ context.Context, _ ports.RuntimeHandle, ref ports.SupervisedProcessRef) (bool, error) {
	f.exactRef = ref
	return f.alive, nil
}
func (f *fakeRuntime) HasSupervisedProcessRecord(_ context.Context, _ ports.RuntimeHandle) (bool, error) {
	return f.supervisedRecord, nil
}
func (f *fakeRuntime) GetOutput(_ context.Context, _ ports.RuntimeHandle, _ int) (string, error) {
	f.outputReads++
	return f.output, nil
}
func (f *fakeRuntime) Interrupt(_ context.Context, handle ports.RuntimeHandle) error {
	f.interrupt = handle.ID
	f.interrupts++
	return nil
}
func (f *fakeRuntime) SendInput(_ context.Context, handle ports.RuntimeHandle, input string) error {
	f.sentTo = handle.ID
	f.sentInput = input
	f.sentInputs = append(f.sentInputs, input)
	return nil
}
func (f *fakeRuntime) SendMessage(_ context.Context, handle ports.RuntimeHandle, msg string) error {
	f.sentTo = handle.ID
	f.sentMsg = msg
	f.sentMsgs = append(f.sentMsgs, msg)
	return nil
}

type recordingReviewBatch struct {
	ReviewerChatController
	reviewID, batchID string
}

func (c *recordingReviewBatch) SendReviewChat(_ context.Context, reviewID, _ string, batchID string) error {
	c.reviewID, c.batchID = reviewID, batchID
	return nil
}
