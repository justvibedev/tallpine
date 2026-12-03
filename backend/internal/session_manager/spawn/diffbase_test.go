package spawn

import (
	"strings"
	"testing"
)

func TestSpawnDiffBaseRefCandidatesPreferRemoteTrackingDefault(t *testing.T) {
	t.Parallel()

	got := diffBaseRefCandidates("main")
	want := []string{"origin/main", "refs/remotes/origin/main", "main"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("spawn diff candidates = %#v, want %#v", got, want)
	}
}
