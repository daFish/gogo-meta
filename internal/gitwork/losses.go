package gitwork

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"unicode"

	"github.com/daFish/gogo-meta/internal/executor"
	"github.com/daFish/gogo-meta/internal/gitstate"
)

// CheckStash returns an error when stashing the changes of dir would destroy
// something that git neither saves nor mentions.
func CheckStash(ctx context.Context, ex executor.Executor, dir string) error {
	for _, check := range []func(context.Context, executor.Executor, string) error{
		checkHiddenChanges, checkReplacedFiles, checkBrokenRepositories,
	} {
		if err := check(ctx, ex, dir); err != nil {
			return err
		}
	}
	return nil
}

// checkHiddenChanges looks for changes to files marked --assume-unchanged. A
// stash does not save them, and then resets the files.
func checkHiddenChanges(ctx context.Context, ex executor.Executor, dir string) error {
	files, err := names(ctx, ex, dir, nil, "ls-files", "-v", "-z")
	if err != nil {
		return err
	}
	var marked []string
	for _, file := range files {
		// A lower-case tag means assume-unchanged, and s that the file is marked
		// --skip-worktree as well, which protects it.
		if tag, name := rune(file[0]), file[2:]; unicode.IsLower(tag) && tag != 's' {
			marked = append(marked, name)
		}
	}
	if len(marked) == 0 {
		return nil
	}

	changed, err := changesIgnoringMarks(ctx, ex, dir)
	if err != nil {
		return err
	}
	if hidden := intersect(marked, changed); len(hidden) > 0 {
		return fmt.Errorf(`stashing would discard the changes to %s, which --assume-unchanged hides — mark it with "git update-index --skip-worktree" instead`, hidden[0])
	}
	return nil
}

// changesIgnoringMarks lists the changed files of dir whether or not they are
// marked --assume-unchanged. It works on a copy of the index, because git
// removes the marks on the way.
func changesIgnoringMarks(ctx context.Context, ex executor.Executor, dir string) ([]string, error) {
	path, err := output(ctx, ex, dir, nil, "rev-parse", "--git-path", "index")
	if err != nil {
		return nil, err
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(dir, path)
	}
	temp, err := os.MkdirTemp("", "gogo-sync-")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(temp) }()
	copied := filepath.Join(temp, "index")
	if err := copyFile(copied, path); err != nil {
		return nil, err
	}
	return refreshedDifferences(ctx, ex, dir, indexFile(copied), "--really-refresh")
}

func copyFile(target, source string) error {
	from, err := os.Open(source)
	if err != nil {
		return err
	}
	defer func() { _ = from.Close() }()
	to, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(to, from)
	return errors.Join(err, to.Close())
}

// checkReplacedFiles looks for ignored files in the place of tracked ones: in a
// directory that replaced a file, or a file that replaced a directory. A stash
// puts the tracked files back and deletes what is in the way.
func checkReplacedFiles(ctx context.Context, ex executor.Executor, dir string) error {
	gone, err := names(ctx, ex, dir, nil, "diff-index", "--name-only", "--no-renames", "--diff-filter=D", "-z", "HEAD")
	if err != nil {
		return err
	}
	seen := map[string]bool{}
	query := []string{"ls-files", "--others", "--ignored", "--exclude-standard", "-z", "--"}
	for _, file := range gone {
		if place := replacement(dir, file); place != "" && !seen[place] {
			seen[place] = true
			query = append(query, literal(place))
		}
	}
	if len(seen) == 0 {
		return nil
	}
	ignored, err := names(ctx, ex, dir, nil, query...)
	if err != nil || len(ignored) == 0 {
		return err
	}
	return fmt.Errorf("stashing would delete %s, which is ignored and in the place of a tracked file — move it away first", ignored[0])
}

// replacement returns what is on disk where a file that is gone should be: a
// directory of the same name, or a file instead of one of its directories.
func replacement(dir, file string) string {
	if info, err := os.Lstat(filepath.Join(dir, file)); err == nil {
		if info.IsDir() {
			return file
		}
		return ""
	}
	for parent := filepath.Dir(file); parent != "."; parent = filepath.Dir(parent) {
		if info, err := os.Lstat(filepath.Join(dir, parent)); err == nil {
			if info.IsDir() {
				return ""
			}
			return parent
		}
	}
	return ""
}

// checkBrokenRepositories looks for nested repositories that git does not
// recognize. It takes their files for untracked ones, and a stash saves those
// but deletes the .git directory.
func checkBrokenRepositories(ctx context.Context, ex executor.Executor, dir string) error {
	untracked, err := untrackedFiles(ctx, ex, dir)
	if err != nil {
		return err
	}
	seen := map[string]bool{}
	for _, file := range untracked {
		for parent := filepath.Dir(file); parent != "." && !seen[parent]; parent = filepath.Dir(parent) {
			seen[parent] = true
			if _, err := os.Lstat(filepath.Join(dir, parent, ".git")); err == nil {
				return fmt.Errorf("stashing would delete %s, which git does not recognize as a repository — repair it or move it away first", filepath.Join(parent, ".git"))
			}
		}
	}
	return nil
}

// untrackedFiles lists what a stash saves as untracked. A nested repository
// ends in a slash and is left out, because a stash leaves it alone.
func untrackedFiles(ctx context.Context, ex executor.Executor, dir string) ([]string, error) {
	listed, err := names(ctx, ex, dir, nil, "ls-files", "--others", "--exclude-standard", "-z")
	if err != nil {
		return nil, err
	}
	var files []string
	for _, name := range listed {
		if !strings.HasSuffix(name, "/") {
			files = append(files, name)
		}
	}
	return files, nil
}

// PrivateFiles are untracked files that not everybody may read, such as keys.
type PrivateFiles map[string]fs.FileMode

// FindPrivateFiles returns the private files of dir. A stash saves nothing of
// their permissions but the executable bit.
func FindPrivateFiles(ctx context.Context, ex executor.Executor, dir string) (PrivateFiles, error) {
	untracked, err := untrackedFiles(ctx, ex, dir)
	if err != nil {
		return nil, err
	}
	private := PrivateFiles{}
	for _, name := range untracked {
		path := filepath.Join(dir, name)
		const readableByAll = 0o044
		if info, err := os.Lstat(path); err == nil && info.Mode().IsRegular() && info.Mode()&readableByAll != readableByAll {
			private[path] = info.Mode().Perm()
		}
	}
	return private, nil
}

// Protect gives the files that are there the permissions they had.
func (p PrivateFiles) Protect() error {
	var failures []error
	for path, mode := range p {
		if info, err := os.Lstat(path); err != nil || !info.Mode().IsRegular() {
			continue
		}
		if err := os.Chmod(path, mode); err != nil {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}

// CheckRebase returns an error when rebasing the current branch of dir onto ref
// would lose something without a conflict: changes that were made in a merge
// commit, which git leaves out, or an ignored file that a commit of the branch
// has as well, which git overwrites. ref itself is not looked at; switching to
// it first is what protects the files it tracks.
func CheckRebase(ctx context.Context, ex executor.Executor, dir, ref string) (loss, err error) {
	commits := ref + "..HEAD"
	madeInMerges, err := output(ctx, ex, dir, nil, "log", "--no-show-signature", "--format=", "--merges", "--cc", "--no-ext-diff", "--no-textconv", commits, "--")
	if err != nil {
		return nil, err
	}
	if madeInMerges != "" {
		return errors.New("a merge commit on it has changes of its own, which would be dropped"), nil
	}

	replayed, err := names(ctx, ex, dir, nil, "log", "--no-show-signature", "--format=", "--name-only", "--no-renames", "-z", commits, "--")
	if err != nil {
		return nil, err
	}
	ignored, err := names(ctx, ex, dir, nil, "ls-files", "--others", "--ignored", "--exclude-standard", "--directory", "-z")
	if err != nil {
		return nil, err
	}
	for _, file := range replayed {
		for _, name := range ignored {
			if overwrites(dir, file, name) {
				return fmt.Errorf("a commit of it would overwrite %s, which is ignored", name), nil
			}
		}
	}
	return nil, nil
}

// overwrites reports whether checking out file destroys something ignored. A
// directory that is ignored as a whole ends in a slash.
func overwrites(dir, file, ignored string) bool {
	name, isDir := strings.CutSuffix(ignored, "/")
	switch {
	case file == name, strings.HasPrefix(name, file+"/"):
		return true
	case !strings.HasPrefix(file, name+"/"):
		return false
	case !isDir:
		return true
	}
	_, err := os.Lstat(filepath.Join(dir, file))
	return err == nil
}

// undoPartial puts back what a switch or fast-forward to ref did to a clean
// working tree before it failed. git writes the files first and moves HEAD
// last, and a lock, a hook or a filter can stop it in between. Only files that
// are now exactly as in ref are touched.
func undoPartial(ctx context.Context, ex executor.Executor, dir, ref string) error {
	for _, needed := range []string{"HEAD", ref} {
		if exists, err := gitstate.RefExists(ctx, ex, dir, needed); err != nil || !exists {
			return err
		}
	}
	touched, err := names(ctx, ex, dir, nil, "diff-tree", "-r", "--name-only", "--no-renames", "-z", "HEAD", ref)
	if err != nil {
		return err
	}
	changed, err := names(ctx, ex, dir, nil, "diff-index", "--name-only", "--no-renames", "-z", "HEAD")
	if err != nil {
		return err
	}
	untracked, err := untrackedFiles(ctx, ex, dir)
	if err != nil {
		return err
	}
	tracked, added := intersect(touched, changed), intersect(touched, untracked)
	if len(tracked)+len(added) == 0 {
		return nil
	}
	edited, err := differingFiles(ctx, ex, dir, ref)
	if err != nil {
		return err
	}
	removed, err := names(ctx, ex, dir, nil, "diff-tree", "-r", "--name-only", "--no-renames", "--diff-filter=D", "-z", "HEAD", ref)
	if err != nil {
		return err
	}
	for _, name := range removed {
		if _, err := os.Lstat(filepath.Join(dir, name)); err == nil {
			edited = append(edited, name)
		}
	}
	for _, name := range without(added, edited) {
		if err := os.Remove(filepath.Join(dir, name)); err != nil {
			return err
		}
	}
	return restoreFiles(ctx, ex, dir, without(tracked, edited))
}

// restoreFiles resets files to HEAD, in the index and on disk. The list goes
// through a file, because it can be too long for a command line.
func restoreFiles(ctx context.Context, ex executor.Executor, dir string, files []string) error {
	if len(files) == 0 {
		return nil
	}
	list, err := os.CreateTemp("", "gogo-sync-")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(list.Name()) }()
	for _, file := range files {
		if _, err := list.WriteString(literal(file) + "\x00"); err != nil {
			return errors.Join(err, list.Close())
		}
	}
	if err := list.Close(); err != nil {
		return err
	}
	return run(ctx, ex, dir, "restore", "--source=HEAD", "--staged", "--worktree",
		"--pathspec-from-file="+list.Name(), "--pathspec-file-nul")
}

// literal is the pathspec of exactly one file or directory, whatever characters
// its name has.
func literal(path string) string { return ":(literal)" + path }
