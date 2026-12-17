// Package gitstate inspects and fast-forwards a git working copy without ever
// creating a merge commit, rebasing, stashing or switching branches.
//
// It reads machine-readable plumbing rather than porcelain prose: git localizes
// its human-facing messages, and the executor cannot pin LC_ALL without
// replacing the whole environment, so no output parsed here is translatable.
package gitstate

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/daFish/gogo-meta/internal/executor"
)

const (
	detachedMarker = "(detached)"
	initialMarker  = "(initial)"
)

// Status is what `git status --porcelain=v2 --branch` reports about a working
// copy.
type Status struct {
	Head       string // commit id; empty on an unborn branch
	Branch     string // empty when detached
	Detached   bool
	Upstream   string // empty when the branch has no upstream
	Dirty      bool   // any changed, renamed, unmerged or untracked entry
	Conflicted bool   // any unmerged entry
}

// Unborn reports a branch that has no commit yet, which cannot be compared
// against its upstream.
func (s Status) Unborn() bool { return s.Head == "" }

// ParsePorcelainV2 reads the branch headers and entry lines of
// `git status --porcelain=v2 --branch`.
//
// The `# branch.ab` header is deliberately ignored: it is computed against the
// remote-tracking ref as it stood before any fetch, so it is stale exactly when
// it matters. AheadBehind is used instead.
func ParsePorcelainV2(out string) Status {
	var status Status

	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimRight(line, "\r")
		if line == "" {
			continue
		}

		if !strings.HasPrefix(line, "# ") {
			// 1 = changed, 2 = renamed or copied, u = unmerged, ? = untracked.
			switch line[0] {
			case 'u':
				status.Dirty = true
				status.Conflicted = true
			case '1', '2', '?':
				status.Dirty = true
			}
			continue
		}

		header, value, found := strings.Cut(strings.TrimPrefix(line, "# "), " ")
		if !found {
			continue
		}
		switch header {
		case "branch.oid":
			if value != initialMarker {
				status.Head = value
			}
		case "branch.head":
			if value == detachedMarker {
				status.Detached = true
				continue
			}
			status.Branch = value
		case "branch.upstream":
			status.Upstream = value
		}
	}

	return status
}

// Inspect reports the state of the working copy in dir. It changes nothing.
func Inspect(ctx context.Context, ex executor.Executor, dir string) (Status, error) {
	result, err := ex.ExecuteArgs(ctx, "git", []string{"status", "--porcelain=v2", "--branch"}, executor.Options{Cwd: dir})
	if err != nil {
		return Status{}, err
	}
	if result.ExitCode != 0 {
		return Status{}, fmt.Errorf("git status failed: %s", FirstLine(result.Stderr))
	}
	return ParsePorcelainV2(result.Stdout), nil
}

// Fetch updates the remote-tracking refs of dir. It does not touch the working
// tree or the current branch.
func Fetch(ctx context.Context, ex executor.Executor, dir string) (*executor.Result, error) {
	return ex.ExecuteArgs(ctx, "git", []string{"fetch"}, executor.Options{Cwd: dir})
}

// FetchOrigin is Fetch for the origin remote, whichever remote the current
// branch tracks.
func FetchOrigin(ctx context.Context, ex executor.Executor, dir string) (*executor.Result, error) {
	return ex.ExecuteArgs(ctx, "git", []string{"fetch", "origin"}, executor.Options{Cwd: dir})
}

const (
	originHead     = "refs/remotes/origin/HEAD"
	originBranches = "refs/remotes/origin/"
)

// BranchRef is the full name of a local branch.
func BranchRef(branch string) string { return "refs/heads/" + branch }

// OriginRef is the full name of the remote-tracking ref of a branch of origin.
func OriginRef(branch string) string { return originBranches + branch }

// DefaultBranch returns the default branch of origin as the clone recorded it,
// without contacting the remote. It is empty when no branch of origin is
// recorded, or when the recorded branch no longer exists.
func DefaultBranch(ctx context.Context, ex executor.Executor, dir string) (string, error) {
	result, err := ex.ExecuteArgs(ctx, "git", []string{"for-each-ref", "--format=%(symref)", originHead}, executor.Options{Cwd: dir})
	if err != nil {
		return "", err
	}
	if result.ExitCode != 0 {
		return "", fmt.Errorf("git for-each-ref failed: %s", FirstLine(result.Stderr))
	}

	branch, isOriginBranch := strings.CutPrefix(strings.TrimSpace(result.Stdout), originBranches)
	if !isOriginBranch {
		return "", nil
	}
	// The remote chooses this name, and it ends up on a git command line.
	if strings.HasPrefix(branch, "-") {
		return "", fmt.Errorf("unsafe default branch name %q", branch)
	}
	return branch, nil
}

// RecordDefaultBranch asks origin for its default branch and records it for
// DefaultBranch to find.
func RecordDefaultBranch(ctx context.Context, ex executor.Executor, dir string) (*executor.Result, error) {
	return ex.ExecuteArgs(ctx, "git", []string{"remote", "set-head", "origin", "--auto"}, executor.Options{Cwd: dir})
}

// RemoteDefaultBranch asks origin for its default branch without recording it.
// It is empty when origin has no commits, or does not know either.
func RemoteDefaultBranch(ctx context.Context, ex executor.Executor, dir string) (string, error) {
	result, err := ex.ExecuteArgs(ctx, "git", []string{"ls-remote", "--symref", "origin", "HEAD"}, executor.Options{Cwd: dir})
	if err != nil {
		return "", err
	}
	if result.ExitCode != 0 {
		return "", errors.New(FirstLine(result.Stderr))
	}
	target, isSymref := strings.CutPrefix(FirstLine(result.Stdout), "ref: refs/heads/")
	if !isSymref {
		return "", nil
	}
	branch, _, _ := strings.Cut(target, "\t")
	return branch, nil
}

// HasOriginBranches reports whether dir has any branch of origin.
func HasOriginBranches(ctx context.Context, ex executor.Executor, dir string) (bool, error) {
	result, err := ex.ExecuteArgs(ctx, "git", []string{"for-each-ref", "--count=1", "--format=%(refname)", originBranches}, executor.Options{Cwd: dir})
	if err != nil {
		return false, err
	}
	if result.ExitCode != 0 {
		return false, fmt.Errorf("git for-each-ref failed: %s", FirstLine(result.Stderr))
	}
	return strings.TrimSpace(result.Stdout) != "", nil
}

// Checkout says where a branch is and which worktree has it checked out.
type Checkout struct {
	Commit   string
	Worktree string // empty when no worktree has it checked out
}

// CheckoutOf looks up a local branch. Only one worktree of a repository can
// have it checked out.
func CheckoutOf(ctx context.Context, ex executor.Executor, dir, branch string) (Checkout, error) {
	ref := BranchRef(branch)
	found, err := ex.ExecuteArgs(ctx, "git", []string{"for-each-ref", "--format=%(objectname)", ref}, executor.Options{Cwd: dir})
	if err != nil {
		return Checkout{}, err
	}
	if found.ExitCode != 0 {
		return Checkout{}, fmt.Errorf("git for-each-ref failed: %s", FirstLine(found.Stderr))
	}
	worktrees, err := ex.ExecuteArgs(ctx, "git", []string{"worktree", "list", "--porcelain"}, executor.Options{Cwd: dir})
	if err != nil {
		return Checkout{}, err
	}
	if worktrees.ExitCode != 0 {
		return Checkout{}, fmt.Errorf("git worktree list failed: %s", FirstLine(worktrees.Stderr))
	}
	// The pattern also matches branches below it, main/x for main, but git does
	// not allow both to exist.
	return Checkout{Commit: strings.TrimSpace(found.Stdout), Worktree: worktreeOn(ref, worktrees.Stdout)}, nil
}

// worktreeOn finds the worktree that has ref checked out in the output of
// git worktree list --porcelain. A bare repository is listed without a branch.
// Its HEAD names one all the same, and %(worktreepath) takes that for a checkout.
func worktreeOn(ref, list string) string {
	worktree := ""
	for _, line := range strings.Split(list, "\n") {
		if path, isPath := strings.CutPrefix(line, "worktree "); isPath {
			worktree = path
		} else if line == "branch "+ref {
			return worktree
		}
	}
	return ""
}

// IsShallow reports whether the history of dir is cut off.
func IsShallow(ctx context.Context, ex executor.Executor, dir string) (bool, error) {
	result, err := ex.ExecuteArgs(ctx, "git", []string{"rev-parse", "--is-shallow-repository"}, executor.Options{Cwd: dir})
	if err != nil {
		return false, err
	}
	if result.ExitCode != 0 {
		return false, fmt.Errorf("git rev-parse failed: %s", FirstLine(result.Stderr))
	}
	return strings.TrimSpace(result.Stdout) == "true", nil
}

// RefExists reports whether ref names a commit in dir.
func RefExists(ctx context.Context, ex executor.Executor, dir, ref string) (bool, error) {
	return answer(ctx, ex, dir, "rev-parse", "--verify", "--quiet", ref+"^{commit}")
}

// ShareHistory reports whether two refs have a common ancestor.
func ShareHistory(ctx context.Context, ex executor.Executor, dir, left, right string) (bool, error) {
	return answer(ctx, ex, dir, "merge-base", left, right)
}

// answer runs a git command that says yes with exit code 0 and no with exit
// code 1.
func answer(ctx context.Context, ex executor.Executor, dir string, args ...string) (bool, error) {
	result, err := ex.ExecuteArgs(ctx, "git", args, executor.Options{Cwd: dir})
	if err != nil {
		return false, err
	}
	switch result.ExitCode {
	case 0:
		return true, nil
	case 1:
		// Also the exit code of a command that was cancelled before it started.
		return false, ctx.Err()
	}
	return false, fmt.Errorf("git %s failed: %s", args[0], FirstLine(result.Stderr))
}

// operationMarkers are the files git keeps in its directory while an operation
// is unfinished. A rebase also leaves CHERRY_PICK_HEAD behind, so it is first;
// git am shares its directory with the rebase backend of the same name. The
// markers that are refs are no files in a repository with reftable storage.
var operationMarkers = []struct {
	file, operation string
	isRef           bool
}{
	{file: "rebase-merge", operation: "rebase"},
	{file: "rebase-apply/applying", operation: "am"},
	{file: "rebase-apply", operation: "rebase"},
	{file: "MERGE_HEAD", operation: "merge"},
	{file: "CHERRY_PICK_HEAD", operation: "cherry-pick", isRef: true},
	{file: "REVERT_HEAD", operation: "revert", isRef: true},
	{file: "sequencer", operation: "cherry-pick or revert"},
	{file: "BISECT_LOG", operation: "bisect"},
}

// OperationInProgress names the git operation dir is in the middle of, or
// returns an empty string. git status does not report it in its
// machine-readable format, and a merge whose conflicts are all resolved looks
// like any other staged change there.
func OperationInProgress(ctx context.Context, ex executor.Executor, dir string) (string, error) {
	result, err := ex.ExecuteArgs(ctx, "git", []string{"rev-parse", "--absolute-git-dir"}, executor.Options{Cwd: dir})
	if err != nil {
		return "", err
	}
	if result.ExitCode != 0 {
		return "", fmt.Errorf("git rev-parse failed: %s", FirstLine(result.Stderr))
	}

	gitDir := strings.TrimSpace(result.Stdout)
	hasFile := func(name string) bool {
		_, err := os.Stat(filepath.Join(gitDir, name))
		return err == nil
	}
	reftable := hasFile("reftable")
	for _, marker := range operationMarkers {
		found := hasFile(marker.file)
		if reftable && marker.isRef {
			if found, err = RefExists(ctx, ex, dir, marker.file); err != nil {
				return "", err
			}
		}
		if found {
			return marker.operation, nil
		}
	}
	return "", nil
}

// AheadBehind counts the commits the current branch has that its upstream does
// not, and the other way round.
func AheadBehind(ctx context.Context, ex executor.Executor, dir string) (ahead, behind int, err error) {
	return Compare(ctx, ex, dir, "HEAD", "@{u}")
}

// Compare counts the commits left has that right does not, and the other way
// round.
func Compare(ctx context.Context, ex executor.Executor, dir, left, right string) (ahead, behind int, err error) {
	result, err := ex.ExecuteArgs(ctx, "git", []string{"rev-list", "--left-right", "--count", left + "..." + right}, executor.Options{Cwd: dir})
	if err != nil {
		return 0, 0, err
	}
	if result.ExitCode != 0 {
		return 0, 0, fmt.Errorf("%s", FirstLine(result.Stderr))
	}

	fields := strings.Fields(result.Stdout)
	if len(fields) != 2 {
		return 0, 0, fmt.Errorf("unexpected rev-list output %q", strings.TrimSpace(result.Stdout))
	}
	if ahead, err = strconv.Atoi(fields[0]); err != nil {
		return 0, 0, fmt.Errorf("unexpected rev-list output %q", strings.TrimSpace(result.Stdout))
	}
	if behind, err = strconv.Atoi(fields[1]); err != nil {
		return 0, 0, fmt.Errorf("unexpected rev-list output %q", strings.TrimSpace(result.Stdout))
	}
	return ahead, behind, nil
}

// FastForward advances the current branch to its upstream. git refuses when the
// move is not a fast-forward, and when local or untracked changes would be
// overwritten, so it never produces conflict markers. The exception is
// merge.autoStash, which makes git stash local changes and apply them again.
func FastForward(ctx context.Context, ex executor.Executor, dir string) (*executor.Result, error) {
	return ex.ExecuteArgs(ctx, "git", []string{"merge", "--ff-only", "@{u}"}, executor.Options{Cwd: dir})
}

// FastForwardTo advances the current branch to ref under the same rules as
// FastForward. It also refuses to overwrite ignored files, which git otherwise
// replaces without asking, and to stash local changes when merge.autoStash is
// set, because putting them back can conflict. A branch without commits is an
// error: there git overwrites ignored files whatever its options say.
func FastForwardTo(ctx context.Context, ex executor.Executor, dir, ref string) (*executor.Result, error) {
	hasCommits, err := RefExists(ctx, ex, dir, "HEAD")
	if err != nil {
		return nil, err
	}
	if !hasCommits {
		return nil, errors.New("the current branch has no commits yet")
	}
	result, err := ex.ExecuteArgs(ctx, "git", []string{"merge", "--ff-only", "--no-autostash", "--no-overwrite-ignore", ref}, executor.Options{Cwd: dir})
	if err != nil || result.ExitCode == 0 {
		return result, err
	}
	// A hook that leaves a process running makes a complete merge look failed.
	if ahead, behind, err := Compare(ctx, ex, dir, "HEAD", ref); err == nil && ahead == 0 && behind == 0 {
		return &executor.Result{}, nil
	}
	return result, nil
}

// FirstLine reduces git's stderr to its first non-empty line, which is the part
// worth putting on a per-project status line.
func FirstLine(s string) string {
	for _, line := range strings.Split(s, "\n") {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			return trimmed
		}
	}
	return ""
}
