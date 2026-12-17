package gitwork

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/daFish/gogo-meta/internal/executor"
	"github.com/daFish/gogo-meta/internal/gitstate"
)

const stashRef = "refs/stash"

// StashEntry is an entry of the stash of a repository, which all its worktrees
// share.
type StashEntry struct {
	ID      string
	Message string
}

// KeptError says why Unstash kept a stash entry, and what only the entry has.
type KeptError struct {
	Cause     error    // ErrConflicts when it was applied with conflicts
	Applied   bool     // false when git refused to apply any of it
	Complete  bool     // the working copy has all of it, so the entry is only a copy
	Untracked []string // untracked files that are not back as they were
	Staged    []string // files whose staged version is neither staged nor on disk
	Deleted   []string // files it deletes that are still there
	// Tracked are the files that differ from the entry although git gave up on
	// applying it. It may have merged them with what changed underneath them.
	Tracked []string
}

// errNotStaged means that an entry is applied, but nothing of it is staged.
var errNotStaged = errors.New("cannot stage the changes again")

func (e *KeptError) Error() string { return e.Cause.Error() }
func (e *KeptError) Unwrap() error { return e.Cause }

// Stash saves all local changes of dir, untracked files included, and returns
// the id of the stash entry. The id is empty when git found nothing to save,
// which it does not report as an error. An id together with an error means the
// changes are saved but the working tree may not be clean. Call CheckStash
// first: a stash does not save everything it removes.
func Stash(ctx context.Context, ex executor.Executor, dir, message string) (id string, err error) {
	before, err := latestStash(ctx, ex, dir)
	if err != nil {
		return "", err
	}
	pushErr := run(ctx, ex, dir, "stash", "push", "--include-untracked", "--message", message)

	after, err := latestStash(ctx, ex, dir)
	if err != nil {
		return "", errors.Join(pushErr, err)
	}
	if after == before {
		return "", pushErr
	}
	return after, pushErr
}

// Unstash applies the stash entry with the given id and drops it. Staged
// changes are staged again unless the files changed too much underneath them;
// restaged is false when git could not do that. On any error the entry is kept,
// and once git tried to apply it, the error is a *KeptError.
func Unstash(ctx context.Context, ex executor.Executor, dir, id string) (restaged bool, err error) {
	if _, err := stashName(ctx, ex, dir, id); err != nil {
		return false, err
	}
	before, err := changes(ctx, ex, dir)
	if err != nil {
		return false, err
	}

	restaged = true
	var popErr error
	var after string
	persist(func() (done bool) {
		if popErr, err = runOnEntry(ctx, ex, dir, id, "pop", "--index"); popErr == nil || err != nil {
			return true
		}
		after, err = changes(ctx, ex, dir)
		return err != nil || after != before
	})
	if err != nil {
		return false, errors.Join(popErr, err)
	}
	if popErr == nil {
		return true, nil
	}
	// git gives up before touching anything when it cannot restore the index.
	// The tree need not be clean then: a stash leaves nested repositories and
	// changes inside submodules behind.
	if after == before {
		restaged = false
		popErr, err = unstashUnstaged(ctx, ex, dir, id, popErr)
		if err != nil || popErr == nil {
			return false, err
		}
		if after, err = changes(ctx, ex, dir); err != nil {
			return false, errors.Join(popErr, err)
		}
	}

	kept, err := compareWithEntry(ctx, ex, dir, id)
	if err != nil {
		return false, errors.Join(popErr, err)
	}
	kept.Cause = popErr
	kept.Applied = kept.Applied || after != before
	if gitstate.ParsePorcelainV2(after).Conflicted {
		kept.Cause, kept.Complete = ErrConflicts, false
	}
	if errors.Is(kept, errNotStaged) || errors.Is(kept, ErrConflicts) {
		kept.Tracked, kept.Deleted = nil, nil
	}
	// git also fails over an untracked file that is already there, even when it
	// is the same file. That is always so after a git rm --cached.
	if kept.Complete && (after != before || before == "") {
		return restaged, dropStash(ctx, ex, dir, id)
	}
	return false, kept
}

// unstashUnstaged applies an entry without staging anything. A staged version
// that differs from the file on disk would be lost that way, so the entry is
// kept if it has one.
func unstashUnstaged(ctx context.Context, ex executor.Executor, dir, id string, indexErr error) (popErr, err error) {
	staged, err := separatelyStaged(ctx, ex, dir, id)
	if err != nil {
		return nil, errors.Join(indexErr, err)
	}
	if len(staged) == 0 {
		return runOnEntry(ctx, ex, dir, id, "pop", "--no-index")
	}
	if applyErr, err := runOnEntry(ctx, ex, dir, id, "apply", "--no-index"); applyErr != nil || err != nil {
		return applyErr, err
	}
	return fmt.Errorf("%w: %w", errNotStaged, indexErr), nil
}

// compareWithEntry finds out what a stash entry has that the working copy does
// not, whatever git reported about applying it.
func compareWithEntry(ctx context.Context, ex executor.Executor, dir, id string) (*KeptError, error) {
	base, index, untracked := id+"^1", id+"^2", id+"^3"
	var kept KeptError

	hasUntracked, err := gitstate.RefExists(ctx, ex, dir, untracked)
	if err != nil {
		return nil, err
	}
	if hasUntracked {
		if kept.Untracked, err = differingFiles(ctx, ex, dir, untracked); err != nil {
			return nil, err
		}
	}

	staged, err := separatelyStaged(ctx, ex, dir, id)
	if err != nil {
		return nil, err
	}
	notStaged, err := names(ctx, ex, dir, nil, "diff-index", "--cached", "--name-only", "--no-renames", "-z", index)
	if err != nil {
		return nil, err
	}
	kept.Staged = intersect(staged, notStaged)

	changed, err := names(ctx, ex, dir, nil, "diff-tree", "-r", "--name-only", "--no-renames", "-z", base, id)
	if err != nil {
		return nil, err
	}
	differing, err := differingFiles(ctx, ex, dir, id)
	if err != nil {
		return nil, err
	}
	kept.Tracked = intersect(changed, differing)
	if kept.Deleted, err = undeletedFiles(ctx, ex, dir, id, hasUntracked); err != nil {
		return nil, err
	}
	kept.Applied = len(kept.Tracked)+len(kept.Deleted) == 0
	kept.Complete = kept.Applied && len(kept.Untracked) == 0 && len(kept.Staged) == 0
	return &kept, nil
}

// undeletedFiles lists the files that a stash entry deletes but that are still
// there. One that the entry has as untracked as well is meant to be.
func undeletedFiles(ctx context.Context, ex executor.Executor, dir, id string, hasUntracked bool) ([]string, error) {
	deleted, err := names(ctx, ex, dir, nil, "diff-tree", "-r", "--name-only", "--no-renames", "--diff-filter=D", "-z", id+"^1", id)
	if err != nil {
		return nil, err
	}
	if hasUntracked {
		untracked, err := names(ctx, ex, dir, nil, "ls-tree", "-r", "--name-only", "--full-tree", "-z", id+"^3")
		if err != nil {
			return nil, err
		}
		deleted = without(deleted, untracked)
	}
	return slices.DeleteFunc(deleted, func(name string) bool {
		info, err := os.Lstat(filepath.Join(dir, name))
		return err != nil || info.IsDir()
	}), nil
}

// separatelyStaged lists the files of a stash entry that were staged in another
// version than the one on disk.
func separatelyStaged(ctx context.Context, ex executor.Executor, dir, id string) ([]string, error) {
	base, index := id+"^1", id+"^2"
	staged, err := names(ctx, ex, dir, nil, "diff-tree", "-r", "--name-only", "--no-renames", "--diff-filter=d", "-z", base, index)
	if err != nil {
		return nil, err
	}
	edited, err := names(ctx, ex, dir, nil, "diff-tree", "-r", "--name-only", "--no-renames", "-z", index, id)
	if err != nil {
		return nil, err
	}
	return intersect(staged, edited), nil
}

// changes lists every change in dir in git's machine-readable format.
func changes(ctx context.Context, ex executor.Executor, dir string) (string, error) {
	return output(ctx, ex, dir, nil, "status", "--porcelain=v2")
}

// StashEntries returns all stash entries, the latest first. It only reads.
func StashEntries(ctx context.Context, ex executor.Executor, dir string) ([]StashEntry, error) {
	exists, err := gitstate.RefExists(ctx, ex, dir, stashRef)
	if err != nil || !exists {
		return nil, err
	}
	list, err := output(ctx, ex, dir, nil, "log", "--walk-reflogs", "--no-show-signature", "--format=%H %gs", stashRef, "--")
	if err != nil {
		return nil, err
	}
	var entries []StashEntry
	for _, line := range strings.Split(list, "\n") {
		if id, message, _ := strings.Cut(line, " "); id != "" {
			entries = append(entries, StashEntry{ID: id, Message: message})
		}
	}
	return entries, nil
}

// OwnsLatestStash reports whether a bare git stash pop or drop in dir takes the
// entry with the given id. With more than one worktree that is never certain,
// because each of them can add an entry to the same stash.
func OwnsLatestStash(ctx context.Context, ex executor.Executor, dir, id string) (bool, error) {
	latest, err := latestStash(ctx, ex, dir)
	if err != nil || latest != id {
		return false, err
	}
	worktrees, err := output(ctx, ex, dir, nil, "worktree", "list", "--porcelain")
	if err != nil {
		return false, err
	}
	return strings.Count("\n"+worktrees, "\nworktree ") == 1, nil
}

// ShortID abbreviates the id of a commit the way git does, but never to digits
// only: git stash takes those for the number of an entry.
func ShortID(ctx context.Context, ex executor.Executor, dir, id string) (string, error) {
	short, err := output(ctx, ex, dir, nil, "rev-parse", "--short", id)
	if err != nil {
		return "", err
	}
	for isNumber(short) && len(short) < len(id) {
		short = id[:len(short)+1]
	}
	return short, nil
}

func isNumber(s string) bool { return strings.Trim(s, "0123456789") == "" }

func latestStash(ctx context.Context, ex executor.Executor, dir string) (string, error) {
	entries, err := StashEntries(ctx, ex, dir)
	if err != nil || len(entries) == 0 {
		return "", err
	}
	return entries[0].ID, nil
}

// stashName finds the stash@{n} of an id, so that an entry somebody else pushed
// in the meantime is never popped in its place. It is spelled out in full,
// because a branch or tag may be called stash.
func stashName(ctx context.Context, ex executor.Executor, dir, id string) (string, error) {
	entries, err := StashEntries(ctx, ex, dir)
	if err != nil {
		return "", err
	}
	i := slices.IndexFunc(entries, func(entry StashEntry) bool { return entry.ID == id })
	if i < 0 {
		return "", fmt.Errorf("stash entry %s is gone", id)
	}
	return fmt.Sprintf("%s@{%d}", stashRef, i), nil
}

// runOnEntry runs a git stash command on the entry with the given id. It looks
// up the name every time, right before it is used: whoever runs git stash in any
// worktree of the repository renumbers the entries. err means that the command
// did not run.
func runOnEntry(ctx context.Context, ex executor.Executor, dir, id, command string, options ...string) (commandErr, err error) {
	entry, err := stashName(ctx, ex, dir, id)
	if err != nil {
		return nil, err
	}
	return run(ctx, ex, dir, slices.Concat([]string{"stash", command}, options, []string{entry})...), nil
}

func dropStash(ctx context.Context, ex executor.Executor, dir, id string) error {
	dropErr, err := runOnEntry(ctx, ex, dir, id, "drop", "--quiet")
	return errors.Join(dropErr, err)
}

// differingFiles lists the files of a tree that are missing from the working
// tree or have other content there. It leaves the index of dir alone.
func differingFiles(ctx context.Context, ex executor.Executor, dir, tree string) ([]string, error) {
	temp, err := os.MkdirTemp("", "gogo-sync-")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(temp) }()

	index := indexFile(filepath.Join(temp, "index"))
	if _, err := output(ctx, ex, dir, index, "read-tree", tree); err != nil {
		return nil, err
	}
	return refreshedDifferences(ctx, ex, dir, index, "--refresh")
}

// refreshedDifferences lists the files that differ from a temporary index. The
// refresh fails when there are any, which is the question, not an error.
func refreshedDifferences(ctx context.Context, ex executor.Executor, dir string, index []string, refresh string) ([]string, error) {
	if _, err := ex.ExecuteArgs(ctx, "git", []string{"update-index", "-q", refresh}, executor.Options{Cwd: dir, Env: index}); err != nil {
		return nil, err
	}
	return names(ctx, ex, dir, index, "diff-files", "--name-only", "-z")
}

// indexFile is the environment that makes git use another index file.
func indexFile(path string) []string { return append(os.Environ(), "GIT_INDEX_FILE="+path) }

func intersect(left, right []string) []string {
	inRight := make(map[string]bool, len(right))
	for _, name := range right {
		inRight[name] = true
	}
	return slices.DeleteFunc(slices.Clone(left), func(name string) bool { return !inRight[name] })
}

func without(names, excluded []string) []string {
	isExcluded := make(map[string]bool, len(excluded))
	for _, name := range excluded {
		isExcluded[name] = true
	}
	return slices.DeleteFunc(slices.Clone(names), func(name string) bool { return isExcluded[name] })
}
