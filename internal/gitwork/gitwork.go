// Package gitwork moves the work in a git working copy out of the way and back:
// it stashes local changes, switches branches and rebases. Package gitstate
// holds the operations that do none of that.
//
// Except for Stash, everything here expects a working tree without changes,
// apart from those a stash leaves behind.
//
// No decision here depends on what git prints, because git localizes its
// messages. They depend on exit codes and on the state git leaves behind.
package gitwork

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/daFish/gogo-meta/internal/executor"
	"github.com/daFish/gogo-meta/internal/gitstate"
)

// ErrConflicts is returned when an operation left conflicts in the working
// tree for the user to resolve.
var ErrConflicts = errors.New("conflicts")

// ErrPositionUnknown is returned when a switch failed and git could not tell
// where HEAD is now. It may have moved.
var ErrPositionUnknown = errors.New("cannot tell which branch is checked out")

// Position is what HEAD points at: a branch, or a commit when it is detached.
type Position struct {
	Branch string // empty when detached
	Commit string
}

// PositionOf returns the position a status was taken at.
func PositionOf(status gitstate.Status) Position {
	return Position{Branch: status.Branch, Commit: status.Head}
}

func (p Position) String() string {
	if p.Branch != "" {
		return p.Branch
	}
	const shortCommitLength = 7
	return "commit " + p.Commit[:min(shortCommitLength, len(p.Commit))]
}

// SwitchTo switches dir to a branch. Unlike a plain git switch it refuses to
// overwrite ignored files: the way back would delete them, and no stash has a
// copy.
func SwitchTo(ctx context.Context, ex executor.Executor, dir, branch string) error {
	target := destination{position: Position{Branch: branch}, ref: gitstate.BranchRef(branch)}
	return switchHead(ctx, ex, dir, target, "--no-overwrite-ignore", "--no-guess", branch)
}

// SwitchToNew creates a branch that tracks a remote-tracking ref and switches
// dir to it, under the same rules as SwitchTo.
func SwitchToNew(ctx context.Context, ex executor.Executor, dir, branch, upstream string) error {
	target := destination{position: Position{Branch: branch}, ref: upstream}
	return switchHead(ctx, ex, dir, target, "--no-overwrite-ignore", "--track", "--create", branch, upstream)
}

// SwitchToCommit detaches HEAD at a commit, under the same rules as SwitchTo.
func SwitchToCommit(ctx context.Context, ex executor.Executor, dir, commit string) error {
	target := destination{position: Position{Commit: commit}, ref: commit}
	return switchHead(ctx, ex, dir, target, "--no-overwrite-ignore", "--detach", commit)
}

// Return switches dir back to a position it was at before. Failing here leaves
// the project on the wrong branch, so it tries more than once.
func Return(ctx context.Context, ex executor.Executor, dir string, position Position) error {
	target, args := destination{position, position.Commit}, []string{"--detach", position.Commit}
	if position.Branch != "" {
		target.ref, args = gitstate.BranchRef(position.Branch), []string{"--no-guess", position.Branch}
	}
	var err error
	persist(func() (done bool) {
		err = switchHead(ctx, ex, dir, target, args...)
		return err == nil
	})
	return err
}

// persist tries a step that puts work back a few times. An editor that
// refreshes its view locks the index for a moment, and git does not wait.
func persist(try func() (done bool)) {
	const attempts = 3
	for attempt := 1; !try() && attempt < attempts; attempt++ {
		time.Sleep(100 * time.Millisecond)
	}
}

// destination is where a switch is meant to end up, and the ref whose files it
// checks out.
type destination struct {
	position Position
	ref      string
}

// switchHead runs git switch and decides by where HEAD ends up. The exit code
// alone is not enough: git passes on the one of the post-checkout hook, which
// runs after the switch is complete.
func switchHead(ctx context.Context, ex executor.Executor, dir string, target destination, args ...string) error {
	inTheWay, err := presentFiles(ctx, ex, dir, target.ref)
	if err != nil {
		return err
	}
	switchErr := run(ctx, ex, dir, append([]string{"switch"}, args...)...)
	if switchErr == nil {
		return nil
	}
	var status gitstate.Status
	persist(func() (done bool) {
		status, err = gitstate.Inspect(ctx, ex, dir)
		return err == nil
	})
	if err != nil {
		return fmt.Errorf("%w; %w: %w", switchErr, ErrPositionUnknown, err)
	}
	// HEAD can name a branch that does not exist yet.
	reached := status.Branch == target.position.Branch && !status.Unborn()
	if target.position.Branch == "" {
		reached = status.Detached && status.Head == target.position.Commit
	}
	if reached {
		return nil
	}
	return undo(ctx, ex, dir, target.ref, inTheWay, switchErr)
}

// FastForward advances the current branch of dir to ref under the rules of
// gitstate.FastForwardTo.
func FastForward(ctx context.Context, ex executor.Executor, dir, ref string) error {
	inTheWay, err := presentFiles(ctx, ex, dir, ref)
	if err != nil {
		return err
	}
	if err := failure(gitstate.FastForwardTo(ctx, ex, dir, ref)); err != nil {
		return undo(ctx, ex, dir, ref, inTheWay, err)
	}
	return nil
}

// undo cleans up after a switch or fast-forward to ref that failed with cause,
// and returns what there is to report. inTheWay is what presentFiles returned
// before the step.
func undo(ctx context.Context, ex executor.Executor, dir, ref string, inTheWay []string, cause error) error {
	if err := undoPartial(ctx, ex, dir, ref, inTheWay); err != nil {
		return fmt.Errorf("%w; some of its files may be left in the working tree: %w", cause, err)
	}
	return cause
}

// Rebase rebases the current branch of dir onto ref. A rebase that stops on
// conflicts is left in progress and reported as ErrConflicts. One that fails
// for any other reason is aborted, which restores the branch; inProgress is
// true when even that did not work. The caller has to make sure that no other
// rebase is in progress, which would be aborted in its place, and to call
// CheckRebase.
func Rebase(ctx context.Context, ex executor.Executor, dir, ref string) (inProgress bool, err error) {
	// An autostash that conflicts would be left behind without an error.
	rebaseErr := run(ctx, ex, dir, "rebase", "--quiet", "--no-autostash", ref)
	if rebaseErr == nil {
		return false, nil
	}

	status, err := gitstate.Inspect(ctx, ex, dir)
	if err != nil {
		return true, errors.Join(rebaseErr, err)
	}
	if status.Conflicted {
		return true, ErrConflicts
	}

	// Fails when the rebase never started, so the state decides, not the error.
	_ = run(ctx, ex, dir, "rebase", "--abort")
	operation, err := gitstate.OperationInProgress(ctx, ex, dir)
	if err != nil {
		return true, errors.Join(rebaseErr, err)
	}
	if operation != "" {
		return true, rebaseErr
	}
	// A hook that leaves a process running makes a complete rebase look failed.
	if _, lacking, err := gitstate.Compare(ctx, ex, dir, "HEAD", ref); err == nil && lacking == 0 {
		return false, nil
	}
	return false, rebaseErr
}

func run(ctx context.Context, ex executor.Executor, dir string, args ...string) error {
	return failure(ex.ExecuteArgs(ctx, "git", args, executor.Options{Cwd: dir}))
}

// output runs git and returns what it printed. A nil env is the environment of
// this process.
func output(ctx context.Context, ex executor.Executor, dir string, env []string, args ...string) (string, error) {
	raw, err := rawOutput(ctx, ex, dir, env, args...)
	return strings.TrimSpace(raw), err
}

func rawOutput(ctx context.Context, ex executor.Executor, dir string, env []string, args ...string) (string, error) {
	result, err := ex.ExecuteArgs(ctx, "git", args, executor.Options{Cwd: dir, Env: env, RawStdout: true})
	if err := failure(result, err); err != nil {
		return "", err
	}
	return result.Stdout, nil
}

// names is output for a git command that lists names ending in NUL. Nothing is
// trimmed, because a name can start or end with whitespace.
func names(ctx context.Context, ex executor.Executor, dir string, env []string, args ...string) ([]string, error) {
	list, err := rawOutput(ctx, ex, dir, env, args...)
	if err != nil {
		return nil, err
	}
	return strings.FieldsFunc(list, func(r rune) bool { return r == 0 }), nil
}

// failure turns an unsuccessful git run into an error that fits on a
// per-project status line.
func failure(result *executor.Result, err error) error {
	switch {
	case err != nil:
		return err
	case result.TimedOut:
		return fmt.Errorf("timed out after %s", executor.DefaultTimeout)
	case result.ExitCode == 0:
		return nil
	}
	if line := gitstate.FirstLine(result.Stderr); line != "" {
		return errors.New(line + listedFiles(line, result.Stderr))
	}
	return fmt.Errorf("git exited with code %d", result.ExitCode)
}

// listedFiles returns the files git lists below a message that ends in a colon,
// each on an indented line of its own.
func listedFiles(message, stderr string) string {
	if !strings.HasSuffix(message, ":") {
		return ""
	}
	var files []string
	for _, line := range strings.Split(stderr, "\n") {
		if file, indented := strings.CutPrefix(line, "\t"); indented {
			files = append(files, strings.TrimSpace(file))
		}
	}
	if len(files) == 0 {
		return ""
	}
	const shown = 3
	if len(files) > shown {
		files = append(files[:shown], fmt.Sprintf("and %d more", len(files)-shown))
	}
	return " " + strings.Join(files, ", ")
}
