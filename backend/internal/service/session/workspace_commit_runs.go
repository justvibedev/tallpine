package session

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"tallpine.eu/tallpine/backend/internal/apperr"
)

// commitRun is a chain of ticked commits, each the first parent of the next,
// or ticked commits whose history makes them one range base..last.
type commitRun struct {
	first, last string
	// base is first's first parent, empty for a root commit.
	base string
}

// resolveCommitSelection resolves shas, or the whole range when there are
// none, to one (before, after) pair. Ticked commits split into runs of
// adjacent commits: one run is the plain range base..last, and later runs are
// replayed onto the first in a scratch index. Only objects are written; HEAD,
// the index, the worktree and refs are never touched.
func resolveCommitSelection(ctx context.Context, view resolvedWorkspaceView, shas []string) (WorkspaceCommitSelection, error) {
	selection := WorkspaceCommitSelection{Contiguous: true, Combinable: true, Files: []WorkspaceFileSummary{}, root: view.root}
	if view.rangeBefore == "" || view.TipSHA == "" {
		if len(shas) > 0 {
			return WorkspaceCommitSelection{}, commitNotFound()
		}
		return selection, nil
	}
	if len(shas) == 0 {
		selection.before, selection.after = view.rangeBefore, view.TipSHA
	} else {
		runs, err := selectionCommitRuns(ctx, view, shas)
		if err != nil {
			return WorkspaceCommitSelection{}, err
		}
		selection.before = runs[0].base
		if selection.before == "" {
			tree, ok := workspaceEmptyTree(ctx, view.root)
			if !ok {
				return WorkspaceCommitSelection{}, fmt.Errorf("resolve the empty tree in %s", view.root)
			}
			selection.before = tree
		}
		if len(runs) == 1 {
			selection.after = runs[0].last
		} else {
			if len(runs) > maxSelectionRuns {
				return WorkspaceCommitSelection{}, apperr.Invalid("WORKSPACE_COMMIT_SELECTION_TOO_LARGE", "The selected commits are split into too many separate ranges", map[string]any{"limit": maxSelectionRuns})
			}
			selection.Contiguous = false
			tree, conflict, err := replayCommitRuns(ctx, view.root, runs)
			if err != nil {
				return WorkspaceCommitSelection{}, err
			}
			if conflict != nil {
				selection.Combinable = false
				selection.Conflict = conflict
				selection.before = ""
				return selection, nil
			}
			selection.after = tree
		}
	}
	files, truncated, err := selectionFiles(ctx, view.root, selection.before, selection.after)
	if err != nil {
		return WorkspaceCommitSelection{}, err
	}
	selection.Files = files
	selection.Truncated = truncated
	selection.Summary = workspaceSummaryFromFiles(files)
	return selection, nil
}

func commitNotFound() error {
	return apperr.NotFound("WORKSPACE_COMMIT_NOT_FOUND", "Commit is not available in this workspace comparison")
}

// selectionCommitRuns checks every SHA belongs to the view's range and splits
// them, oldest first, into runs of adjacent commits. One rev-list call gives
// membership, order and parents.
func selectionCommitRuns(ctx context.Context, view resolvedWorkspaceView, shas []string) ([]commitRun, error) {
	limit := maxSelectionRangeCommits
	if view.RangeMode == WorkspaceRangeRecent {
		limit = maxRecentCommits
	}
	args := append([]string{"rev-list", "--topo-order", "--parents", "--max-count=" + strconv.Itoa(limit)}, view.logArgs...)
	out, err := gitWorkspaceOutput(ctx, view.root, args...)
	if err != nil {
		return nil, err
	}
	position := map[string]int{}
	parents := map[string][]string{}
	for i, line := range strings.Split(strings.TrimSpace(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		position[fields[0]] = i
		parents[fields[0]] = fields[1:]
	}
	firstParent := func(sha string) string {
		if len(parents[sha]) == 0 {
			return ""
		}
		return parents[sha][0]
	}
	ordered := slices.Clone(shas)
	for _, sha := range ordered {
		if _, ok := position[sha]; !ok {
			return nil, commitNotFound()
		}
	}
	// rev-list lists newest first, so the highest position is the oldest.
	slices.SortFunc(ordered, func(a, b string) int { return position[b] - position[a] })
	// A truncated listing hides ancestors, so only a complete one may stand
	// in for the history between the ticked commits.
	if len(position) < limit {
		if run, ok := ancestryClosedRun(parents, view.rangeBefore, ordered); ok {
			return []commitRun{run}, nil
		}
	}
	runs := []commitRun{{first: ordered[0], last: ordered[0], base: firstParent(ordered[0])}}
	for _, sha := range ordered[1:] {
		if run := &runs[len(runs)-1]; firstParent(sha) == run.last {
			run.last = sha
			continue
		}
		runs = append(runs, commitRun{first: sha, last: sha, base: firstParent(sha)})
	}
	return runs, nil
}

// ancestryClosedRun reads ticked commits (oldest first) as one range when the
// history between them allows it, so a merged side branch ticked with its
// merge is one diff rather than runs that each carry the side's changes. The
// newest ticked commit n must reach every other one. The unticked listed
// ancestors of n must then be nothing (the range rangeBefore..n) or exactly
// the listed ancestors of one commit m (the range m..n). Either "before" must
// descend from rangeBefore, as only then are the unlisted ancestors of n
// already in it.
func ancestryClosedRun(parents map[string][]string, rangeBefore string, ordered []string) (commitRun, bool) {
	newest := ordered[len(ordered)-1]
	reach := listedAncestors(parents, newest)
	ticked := map[string]struct{}{}
	for _, sha := range ordered {
		if _, ok := reach[sha]; !ok {
			return commitRun{}, false
		}
		ticked[sha] = struct{}{}
	}
	unticked := map[string]struct{}{}
	for sha := range reach {
		if _, ok := ticked[sha]; !ok {
			unticked[sha] = struct{}{}
		}
	}
	if len(unticked) == 0 {
		return commitRun{first: ordered[0], last: newest, base: rangeBefore}, descendsFrom(parents, reach, rangeBefore)
	}
	// m is the one unticked commit no other unticked commit has as a parent.
	heads := maps.Clone(unticked)
	for sha := range unticked {
		for _, parent := range parents[sha] {
			delete(heads, parent)
		}
	}
	if len(heads) != 1 {
		return commitRun{}, false
	}
	var head string
	for sha := range heads {
		head = sha
	}
	below := listedAncestors(parents, head)
	if len(below) != len(unticked) || !descendsFrom(parents, below, rangeBefore) {
		return commitRun{}, false
	}
	for sha := range below {
		if _, ok := unticked[sha]; !ok {
			return commitRun{}, false
		}
	}
	return commitRun{first: ordered[0], last: newest, base: head}, true
}

// listedAncestors is sha and its ancestors among the listed commits.
func listedAncestors(parents map[string][]string, sha string) map[string]struct{} {
	seen := map[string]struct{}{sha: {}}
	stack := []string{sha}
	for len(stack) > 0 {
		next := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		for _, parent := range parents[next] {
			if _, listed := parents[parent]; !listed {
				continue
			}
			if _, ok := seen[parent]; !ok {
				seen[parent] = struct{}{}
				stack = append(stack, parent)
			}
		}
	}
	return seen
}

// descendsFrom reports whether one of commits has rangeBefore as a parent.
// rangeBefore is never listed, so that is the only way commits reach it.
func descendsFrom(parents map[string][]string, commits map[string]struct{}, rangeBefore string) bool {
	for sha := range commits {
		if slices.Contains(parents[sha], rangeBefore) {
			return true
		}
	}
	return false
}

// replayCommitRuns applies each later run's changes onto the first run's tree
// in a scratch index and writes the combined tree. The scratch index is a
// temporary file, so the session's real index is never read or written. A
// run whose changes do not apply returns a conflict instead of a tree.
func replayCommitRuns(ctx context.Context, root string, runs []commitRun) (string, *WorkspaceCommitSelectionConflict, error) {
	for _, run := range runs[1:] {
		if run.base == "" {
			return "", &WorkspaceCommitSelectionConflict{CommitSHA: run.first, Paths: []string{}, Reason: WorkspaceCommitUnsupportedHistory}, nil
		}
	}
	// Git creates the index (and its .lock) itself inside a private
	// directory, which is removed whole even after a killed git leaves the
	// lock behind.
	dir, err := os.MkdirTemp("", "tallpine-review-idx-*")
	if err != nil {
		return "", nil, fmt.Errorf("reserve a scratch index: %w", err)
	}
	defer func() { _ = os.RemoveAll(dir) }()
	indexPath := filepath.Join(dir, "index")
	// A split index would write its shared part into the repository.
	env := []string{"GIT_INDEX_FILE=" + indexPath}
	if _, err := gitWorkspaceOutputEnv(ctx, root, env, "-c", "core.splitIndex=false", "read-tree", runs[0].last); err != nil {
		return "", nil, err
	}
	for _, run := range runs[1:] {
		paths, err := applyCommitRun(ctx, root, env, run)
		if err != nil {
			return "", nil, err
		}
		if paths != nil {
			return "", &WorkspaceCommitSelectionConflict{CommitSHA: run.first, Paths: paths, Reason: WorkspaceCommitConflict}, nil
		}
	}
	out, err := gitWorkspaceOutputEnv(ctx, root, env, "-c", "core.splitIndex=false", "write-tree")
	if err != nil {
		return "", nil, err
	}
	return strings.TrimSpace(out), nil, nil
}

// applyCommitRun pipes run's patch into the scratch index named by env. It
// returns the paths that did not apply, non-nil exactly when the patch was
// rejected.
func applyCommitRun(ctx context.Context, root string, env []string, run commitRun) ([]string, error) {
	// Explicit prefixes, context, submodule format and no color keep the
	// patch in the shape git apply reads whatever diff configuration the
	// repository carries.
	diff := workspaceGitCommand(ctx, root, "diff", "--binary", "--full-index", "--find-renames", "--no-ext-diff", "--no-textconv", "--no-color", "--unified=3", "--submodule=short", "--ignore-submodules=none", "--src-prefix=a/", "--dst-prefix=b/", run.base, run.last, "--")
	diffStderr := &cappedWorkspaceOutput{Limit: 64 * 1024}
	diff.Stderr = diffStderr
	patch, err := diff.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := diff.Start(); err != nil {
		return nil, err
	}
	reader := bufio.NewReaderSize(patch, 64*1024)
	if _, peekErr := reader.Peek(1); peekErr != nil {
		// An empty patch (a run with no changes) has nothing to apply, and
		// git apply rejects empty input.
		_ = patch.Close()
		if waitErr := diff.Wait(); waitErr != nil {
			return nil, classifyWorkspaceGitError(ctx, waitErr, strings.TrimSpace(diffStderr.String()))
		}
		if !errors.Is(peekErr, io.EOF) {
			return nil, peekErr
		}
		return nil, nil
	}
	apply := workspaceGitCommand(ctx, root, "-c", "core.splitIndex=false", "apply", "--cached", "--whitespace=nowarn")
	apply.Env = append(apply.Env, env...)
	apply.Stdin = reader
	applyStderr := &cappedWorkspaceOutput{Limit: 64 * 1024}
	apply.Stderr = applyStderr
	applyErr := apply.Run()
	// Closing the read side stops a diff that git apply gave up reading.
	_ = patch.Close()
	diffErr := diff.Wait()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if applyErr != nil {
		var exitErr *exec.ExitError
		if !errors.As(applyErr, &exitErr) {
			return nil, applyErr
		}
		return applyConflictPaths(applyStderr.String()), nil
	}
	if diffErr != nil {
		return nil, classifyWorkspaceGitError(ctx, diffErr, strings.TrimSpace(diffStderr.String()))
	}
	return nil, nil
}

// applyConflictLine matches the git apply errors that name a rejected path.
var applyConflictLine = regexp.MustCompile(`^error: (?:patch failed: (.+):\d+|(.+): (?:does not exist in index|already exists in index|patch does not apply))$`)

// applyConflictPaths reads the rejected paths from git apply's stderr,
// deduplicated and capped. It is never nil.
func applyConflictPaths(stderr string) []string {
	paths := []string{}
	seen := map[string]struct{}{}
	for _, line := range strings.Split(stderr, "\n") {
		match := applyConflictLine.FindStringSubmatch(strings.TrimSpace(line))
		if match == nil {
			continue
		}
		path := match[1]
		if path == "" {
			path = match[2]
		}
		if _, ok := seen[path]; ok || !utf8.ValidString(path) {
			continue
		}
		seen[path] = struct{}{}
		paths = append(paths, path)
		if len(paths) == maxSelectionConflictPaths {
			break
		}
	}
	return paths
}
