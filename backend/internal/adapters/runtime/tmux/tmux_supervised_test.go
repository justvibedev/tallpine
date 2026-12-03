package tmux

import (
	"context"
	"os/exec"
	"testing"

	"tallpine.eu/tallpine/backend/internal/ports"
)

func TestIsSupervisedProcessAliveFindsExactDescendant(t *testing.T) {
	r, fr := newTestRuntime(0)
	fr.outputs = [][]byte{
		[]byte("100\n"),
		[]byte("100 1 /bin/sh -c launch\n101 100 /opt/tallpine agent-process supervise --session sess-1 --launch launch-2 -- codex\n102 101 codex\n"),
	}

	alive, err := r.IsSupervisedProcessAlive(context.Background(), ports.RuntimeHandle{ID: "sess-1"}, ports.SupervisedProcessRef{
		SessionID: "sess-1",
		LaunchID:  "launch-2",
	})
	if err != nil || !alive {
		t.Fatalf("IsSupervisedProcessAlive = (%v, %v), want (true, nil)", alive, err)
	}
	if len(fr.calls) != 2 || fr.calls[1].name != "ps" {
		t.Fatalf("calls = %#v, want tmux pane lookup followed by ps", fr.calls)
	}
}

func TestIsExactSupervisedProcessAliveTreatsMissingSessionAsDead(t *testing.T) {
	r, fr := newTestRuntime(0)
	fr.outputs = [][]byte{[]byte("can't find session: sess-1")}
	fr.err = &exec.ExitError{}
	alive, err := r.IsExactSupervisedProcessAlive(context.Background(), ports.RuntimeHandle{ID: "sess-1"}, ports.SupervisedProcessRef{
		SessionID: "sess-1", LaunchID: "launch-1",
	})
	if err != nil || alive {
		t.Fatalf("IsExactSupervisedProcessAlive = (%v, %v), want missing/dead", alive, err)
	}
}

func TestIsSupervisedProcessAliveRejectsStaleAndUnrelatedProcesses(t *testing.T) {
	entries, err := parseProcessTable("100 1 /bin/sh\n101 100 /opt/tallpine agent-process supervise --session sess-1 --launch launch-old -- codex\n102 101 codex\n200 1 /opt/tallpine agent-process supervise --session sess-1 --launch launch-new -- codex\n201 200 codex\n")
	if err != nil {
		t.Fatal(err)
	}
	if containsExactSupervisedWorkload(entries, 100, "sess-1", "launch-new") {
		t.Fatal("stale descendant or matching process outside the pane tree was accepted")
	}
	if containsManagedWorkload(entries, 100, "sess-1", "launch-new") {
		t.Fatal("stale supervised generation was accepted as a manual workload")
	}
	if !containsExactSupervisedWorkload(entries, 100, "sess-1", "launch-old") {
		t.Fatal("exact supervised descendant was not found")
	}
}

func TestExactSupervisedWorkloadFindsReviewerSupervisorWithHandleIdentity(t *testing.T) {
	entries, err := parseProcessTable("100 1 /bin/zsh -i\n101 100 /opt/tallpine agent-process supervise --session review-worker-7 --activity-review review-7 --launch launch-3 -- codex\n102 101 codex\n")
	if err != nil {
		t.Fatal(err)
	}
	if !containsExactSupervisedWorkload(entries, 100, "review-worker-7", "launch-3") {
		t.Fatal("exact supervised reviewer descendant was not found")
	}
	if containsExactSupervisedWorkload(entries, 100, "review-worker-8", "launch-3") {
		t.Fatal("reviewer supervisor with a different handle was accepted")
	}
	if containsExactSupervisedWorkload(entries, 100, "review-worker-7", "launch-old") {
		t.Fatal("reviewer supervisor with a different launch was accepted")
	}
}

func TestContainsUnsupervisedReviewerWorkloadDistinguishesExitedProcesses(t *testing.T) {
	tests := []struct {
		name  string
		table string
		want  bool
	}{
		{
			name:  "live legacy reviewer",
			table: "100 1 /bin/zsh -c reviewer\n101 100 codex review --pr 7\n",
			want:  true,
		},
		{
			name:  "preserved interactive shell",
			table: "100 1 /bin/zsh -i\n",
			want:  false,
		},
		{
			name:  "supervised exit sink",
			table: "100 1 /bin/zsh -c launch\n101 100 cat\n",
			want:  false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			entries, err := parseProcessTable(tt.table)
			if err != nil {
				t.Fatal(err)
			}
			if got := containsUnsupervisedReviewerWorkload(entries, 100); got != tt.want {
				t.Fatalf("containsUnsupervisedReviewerWorkload = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestIsUnsupervisedReviewerAliveRejectsSupervisedExitSink(t *testing.T) {
	r, fr := newTestRuntime(0)
	fr.outputs = [][]byte{
		nil,
		[]byte("100\n"),
		[]byte("100 1 /bin/zsh -c launch\n101 100 cat\n"),
	}
	alive, err := r.IsUnsupervisedReviewerAlive(context.Background(), ports.RuntimeHandle{ID: "review-worker-7"})
	if err != nil || alive {
		t.Fatalf("IsUnsupervisedReviewerAlive = (%v, %v), want (false, nil)", alive, err)
	}
}

func TestExactSupervisedWorkloadRejectsSupervisorReportingExitedChild(t *testing.T) {
	entries, err := parseProcessTable("100 1 /bin/sh\n101 100 /opt/tallpine agent-process supervise --session sess-1 --launch launch-2 -- codex\n")
	if err != nil {
		t.Fatal(err)
	}
	if containsExactSupervisedWorkload(entries, 100, "sess-1", "launch-2") {
		t.Fatal("supervisor without a managed child was accepted as a live target")
	}
	if !containsManagedWorkload(entries, 100, "sess-1", "launch-2") {
		t.Fatal("ordinary reaper should retain a supervisor while it reports the child exit")
	}
}

func TestIsSupervisedProcessAliveFindsManualRelaunchFromPreservedShell(t *testing.T) {
	entries, err := parseProcessTable("100 1 /bin/zsh -i\n101 100 codex resume native-1\n102 101 codex worker\n")
	if err != nil {
		t.Fatal(err)
	}
	if !containsManagedWorkload(entries, 100, "sess-1", "launch-2") {
		t.Fatal("workload relaunched from the preserved shell was not found")
	}
}

func TestIsExactSupervisedProcessAliveRejectsManualRelaunchFromPreservedShell(t *testing.T) {
	r, fr := newTestRuntime(0)
	fr.outputs = [][]byte{
		nil,
		[]byte("100\n"),
		[]byte("100 1 /bin/zsh -i\n101 100 codex resume native-1\n102 101 codex worker\n"),
	}
	alive, err := r.IsExactSupervisedProcessAlive(context.Background(), ports.RuntimeHandle{ID: "sess-1"}, ports.SupervisedProcessRef{
		SessionID: "sess-1",
		LaunchID:  "launch-2",
	})
	if err != nil || alive {
		t.Fatalf("IsExactSupervisedProcessAlive = (%v, %v), want (false, nil)", alive, err)
	}
}

func TestHasSupervisedProcessRecordDistinguishesLegacyPane(t *testing.T) {
	r, fr := newTestRuntime(0)
	fr.outputs = [][]byte{
		nil,
		[]byte("100\n"),
		[]byte("100 1 /bin/zsh -i\n101 100 codex resume native-1\n"),
	}
	tracked, err := r.HasSupervisedProcessRecord(context.Background(), ports.RuntimeHandle{ID: "sess-1"})
	if err != nil || tracked {
		t.Fatalf("HasSupervisedProcessRecord = (%v, %v), want legacy/untracked", tracked, err)
	}
}

func TestHasSupervisedProcessRecordFindsTallpineReviewerSupervisor(t *testing.T) {
	r, fr := newTestRuntime(0)
	fr.outputs = [][]byte{
		nil,
		[]byte("100\n"),
		[]byte("100 1 /bin/zsh -i\n101 100 /opt/tallpine agent-process supervise --review review-1 --launch launch-2 -- codex\n102 101 codex\n"),
	}
	tracked, err := r.HasSupervisedProcessRecord(context.Background(), ports.RuntimeHandle{ID: "review-pane"})
	if err != nil || !tracked {
		t.Fatalf("HasSupervisedProcessRecord = (%v, %v), want supervised", tracked, err)
	}
}

func TestHasSupervisedProcessRecordTreatsMissingSessionAsUntracked(t *testing.T) {
	r, fr := newTestRuntime(0)
	fr.outputs = [][]byte{[]byte("can't find session: sess-1")}
	fr.err = &exec.ExitError{}
	tracked, err := r.HasSupervisedProcessRecord(context.Background(), ports.RuntimeHandle{ID: "sess-1"})
	if err != nil || tracked {
		t.Fatalf("HasSupervisedProcessRecord = (%v, %v), want missing/untracked", tracked, err)
	}
	if len(fr.calls) != 1 || fr.calls[0].args[0] != "has-session" {
		t.Fatalf("calls = %#v, want missing-session probe only", fr.calls)
	}
}

func TestProbeFencedRuntimeExactProcessMatchIsAlive(t *testing.T) {
	r, fr := newTestRuntime(0)
	fr.outputs = [][]byte{
		nil,
		[]byte("100\n"),
		[]byte("100 1 /bin/zsh -i\n101 100 /opt/tallpine agent-process supervise --session sess-1 --launch launch-2 -- codex\n102 101 codex worker\n"),
	}

	got := r.ProbeFencedRuntime(context.Background(), ports.FencedRuntimeRef{
		Handle: ports.RuntimeHandle{ID: "sess-1"}, SessionID: "sess-1", Generation: "launch-2",
	})
	if got.Liveness != ports.FencedAlive || got.Reason != ports.FencedReasonExactMatch {
		t.Fatalf("ProbeFencedRuntime exact process = %+v, want alive/exact_match", got)
	}
}

func TestProbeFencedRuntimeAmbiguousIdentityIsUnknown(t *testing.T) {
	r, fr := newTestRuntime(0)
	fr.outputs = [][]byte{
		nil,
		[]byte("100\n"),
		[]byte("100 1 /bin/zsh -i\n101 100 /opt/tallpine agent-process supervise --session sess-1 --launch launch-other -- codex\n102 101 codex worker\n"),
	}

	got := r.ProbeFencedRuntime(context.Background(), ports.FencedRuntimeRef{
		Handle: ports.RuntimeHandle{ID: "sess-1"}, SessionID: "sess-1", Generation: "launch-2",
	})
	if got.Liveness != ports.FencedUnknown || got.Reason != ports.FencedReasonGenerationMismatch {
		t.Fatalf("ProbeFencedRuntime ambiguous process = %+v, want unknown/generation_mismatch", got)
	}
}

func TestProbeFencedRuntimeExactSupervisorWithoutChildIsDead(t *testing.T) {
	r, fr := newTestRuntime(0)
	fr.outputs = [][]byte{
		nil,
		[]byte("100\n"),
		[]byte("100 1 /bin/zsh -i\n101 100 /opt/tallpine agent-process supervise --session sess-1 --launch launch-2 -- codex\n"),
	}

	got := r.ProbeFencedRuntime(context.Background(), ports.FencedRuntimeRef{
		Handle: ports.RuntimeHandle{ID: "sess-1"}, SessionID: "sess-1", Generation: "launch-2",
	})
	if got.Liveness != ports.FencedDead || got.Reason != ports.FencedReasonExactAbsent {
		t.Fatalf("ProbeFencedRuntime exited exact process = %+v, want dead/exact_absent", got)
	}
}

func TestProbeFencedRuntimeManualRelaunchWithoutSupervisorIsUnknown(t *testing.T) {
	r, fr := newTestRuntime(0)
	fr.outputs = [][]byte{
		nil,
		[]byte("100\n"),
		[]byte("100 1 /bin/zsh -i\n101 100 codex resume native-1\n102 101 codex worker\n"),
	}

	got := r.ProbeFencedRuntime(context.Background(), ports.FencedRuntimeRef{
		Handle: ports.RuntimeHandle{ID: "sess-1"}, SessionID: "sess-1", Generation: "launch-2",
	})
	if got.Liveness != ports.FencedUnknown || got.Reason != ports.FencedReasonIdentityMissing {
		t.Fatalf("ProbeFencedRuntime manual relaunch = %+v, want unknown/identity_missing", got)
	}
}

func TestProbeFencedRuntimeMalformedProcessRowIsUnknown(t *testing.T) {
	r, fr := newTestRuntime(0)
	fr.outputs = [][]byte{
		nil,
		[]byte("100\n"),
		[]byte("100 1 /bin/zsh -i\n101 100\n"),
	}

	got := r.ProbeFencedRuntime(context.Background(), ports.FencedRuntimeRef{
		Handle: ports.RuntimeHandle{ID: "sess-1"}, SessionID: "sess-1", Generation: "launch-2",
	})
	if got.Liveness != ports.FencedUnknown || got.Reason != ports.FencedReasonProbeFailed {
		t.Fatalf("ProbeFencedRuntime malformed scan = %+v, want unknown/probe_failed", got)
	}
}

func TestProbeFencedRuntimeMultipleSupervisorGenerationsIsUnknown(t *testing.T) {
	r, fr := newTestRuntime(0)
	fr.outputs = [][]byte{
		nil,
		[]byte("100\n"),
		[]byte("100 1 /bin/zsh -i\n101 100 /opt/tallpine agent-process supervise --session sess-1 --launch launch-2 -- codex\n201 100 /opt/tallpine agent-process supervise --session sess-1 --launch launch-other -- codex\n202 201 codex worker\n"),
	}

	got := r.ProbeFencedRuntime(context.Background(), ports.FencedRuntimeRef{
		Handle: ports.RuntimeHandle{ID: "sess-1"}, SessionID: "sess-1", Generation: "launch-2",
	})
	if got.Liveness != ports.FencedUnknown || got.Reason != ports.FencedReasonGenerationMismatch {
		t.Fatalf("ProbeFencedRuntime multi-generation scan = %+v, want unknown/generation_mismatch", got)
	}
}

func TestIsSupervisedProcessAliveRejectsBarePreservedShell(t *testing.T) {
	entries, err := parseProcessTable("100 1 /bin/zsh -i\n")
	if err != nil {
		t.Fatal(err)
	}
	if containsManagedWorkload(entries, 100, "sess-1", "launch-2") {
		t.Fatal("bare preserved shell was accepted as a live workload")
	}
}

func TestIsSupervisedProcessAliveRejectsInvalidPanePID(t *testing.T) {
	r, fr := newTestRuntime(0)
	fr.outputs = [][]byte{[]byte("not-a-pid\n")}

	if _, err := r.IsSupervisedProcessAlive(context.Background(), ports.RuntimeHandle{ID: "sess-1"}, ports.SupervisedProcessRef{}); err == nil {
		t.Fatal("invalid pane pid should remain an inconclusive probe error")
	}
}
