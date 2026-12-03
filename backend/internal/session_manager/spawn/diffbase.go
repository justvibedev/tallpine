package spawn

import (
	"context"
	"strings"

	tallpineprocess "tallpine.eu/tallpine/backend/internal/process"
)

// ResolveDiffBase returns the commit a new session's diff is measured from and
// the ref it came from: the merge base with the default branch, preferring its
// remote-tracking ref, else HEAD.
func ResolveDiffBase(ctx context.Context, root, defaultBranch string) (string, string) {
	for _, ref := range diffBaseRefCandidates(defaultBranch) {
		if sha, ok := gitSingleLine(ctx, root, "merge-base", "HEAD", ref); ok {
			return sha, ref
		}
	}
	if sha, ok := gitSingleLine(ctx, root, "rev-parse", "HEAD"); ok {
		return sha, "HEAD"
	}
	return "", ""
}

func diffBaseRefCandidates(defaultBranch string) []string {
	defaultBranch = strings.TrimSpace(defaultBranch)
	if defaultBranch == "" {
		return nil
	}
	seen := map[string]struct{}{}
	var refs []string
	add := func(ref string) {
		ref = strings.TrimSpace(ref)
		if ref == "" {
			return
		}
		if _, ok := seen[ref]; ok {
			return
		}
		seen[ref] = struct{}{}
		refs = append(refs, ref)
	}
	if !strings.HasPrefix(defaultBranch, "origin/") && !strings.HasPrefix(defaultBranch, "refs/") {
		add("origin/" + defaultBranch)
		add("refs/remotes/origin/" + defaultBranch)
	}
	add(defaultBranch)
	return refs
}

func gitSingleLine(ctx context.Context, root string, args ...string) (string, bool) {
	cmd := tallpineprocess.CommandContext(ctx, "git", append([]string{"-C", root}, args...)...)
	out, err := cmd.Output()
	if err != nil {
		return "", false
	}
	value := strings.TrimSpace(string(out))
	return value, value != ""
}
