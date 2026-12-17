package gitwork

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/daFish/gogo-meta/internal/executor"
	"github.com/daFish/gogo-meta/internal/gitstate"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// isolateGit keeps the configuration of the machine out of the test, and the
// test out of the repository it runs in: a git hook that runs the tests exports
// GIT_DIR and GIT_INDEX_FILE.
func isolateGit(t *testing.T) {
	t.Helper()
	for _, variable := range os.Environ() {
		name, value, _ := strings.Cut(variable, "=")
		if strings.HasPrefix(name, "GIT_") {
			t.Setenv(name, value) // restores it after the test
			require.NoError(t, os.Unsetenv(name))
		}
	}
	for name, value := range map[string]string{
		"GIT_CONFIG_GLOBAL":   os.DevNull,
		"GIT_CONFIG_NOSYSTEM": "1",
		"GIT_AUTHOR_NAME":     "Author",
		"GIT_AUTHOR_EMAIL":    "author@example.com",
		"GIT_COMMITTER_NAME":  "Committer",
		"GIT_COMMITTER_EMAIL": "committer@example.com",
		// Background maintenance would race with the removal of the temp dir.
		"GIT_CONFIG_COUNT":   "1",
		"GIT_CONFIG_KEY_0":   "maintenance.auto",
		"GIT_CONFIG_VALUE_0": "false",
	} {
		t.Setenv(name, value)
	}
}

// repo is a throwaway repository, driven by the real git.
type repo struct {
	t   *testing.T
	dir string
}

const story = "one\ntwo\nthree\n"

// newRepo creates a repository on main with story.txt committed.
func newRepo(t *testing.T) repo {
	t.Helper()
	isolateGit(t)
	r := repo{t: t, dir: filepath.Join(t.TempDir(), "repo")}
	require.NoError(t, os.Mkdir(r.dir, 0o755))
	r.git("init", "--quiet", "--initial-branch=main")
	r.commit("story.txt", story)
	return r
}

// clone returns a clone of r, with r as its origin.
func (r repo) clone() repo {
	r.t.Helper()
	clone := repo{t: r.t, dir: filepath.Join(r.t.TempDir(), "clone")}
	r.git("clone", "--quiet", r.dir, clone.dir)
	return clone
}

func (r repo) run(args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = r.dir
	var stdout, stderr strings.Builder
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return "", errors.Join(err, errors.New(stderr.String()))
	}
	return strings.TrimSpace(stdout.String()), nil
}

func (r repo) git(args ...string) string {
	r.t.Helper()
	out, err := r.run(args...)
	require.NoError(r.t, err, "git %s", strings.Join(args, " "))
	return out
}

func (r repo) write(name, content string) {
	r.t.Helper()
	path := filepath.Join(r.dir, filepath.FromSlash(name))
	require.NoError(r.t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(r.t, os.WriteFile(path, []byte(content), 0o644))
}

func (r repo) read(name string) string {
	r.t.Helper()
	content, err := os.ReadFile(filepath.Join(r.dir, filepath.FromSlash(name)))
	require.NoError(r.t, err)
	return string(content)
}

func (r repo) commit(name, content string) {
	r.t.Helper()
	r.write(name, content)
	r.git("add", "--force", name)
	r.git("commit", "--quiet", "--message", "change "+name)
}

// commitOn commits to another branch, creating it from main when needed, and
// comes back.
func (r repo) commitOn(branch, name, content string) {
	r.t.Helper()
	start := r.branch()
	if _, err := r.run("switch", "--quiet", "--no-guess", branch); err != nil {
		r.git("switch", "--quiet", "--create", branch, "main")
	}
	r.commit(name, content)
	r.git("switch", "--quiet", start)
}

// ignore ignores a path in this working copy only, so that no branch has to
// carry a .gitignore.
func (r repo) ignore(pattern string) {
	r.t.Helper()
	r.write(".git/info/exclude", pattern+"\n")
}

func (r repo) script(name, body string) string {
	r.t.Helper()
	path := filepath.Join(r.dir, filepath.FromSlash(name))
	require.NoError(r.t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(r.t, os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0o755))
	return path
}

func (r repo) nestedRepo(name string) {
	r.t.Helper()
	r.write(name+"/inside.txt", "inside\n")
	nested := repo{t: r.t, dir: filepath.Join(r.dir, name)}
	nested.git("init", "--quiet", "--initial-branch=main")
	nested.git("add", ".")
	nested.git("commit", "--quiet", "--message", "nested")
}

func (r repo) head() string   { r.t.Helper(); return r.git("rev-parse", "HEAD") }
func (r repo) branch() string { r.t.Helper(); return r.git("branch", "--show-current") }

// changes lists every change with its staged and unstaged content ids.
func (r repo) changes() string {
	r.t.Helper()
	return r.git("status", "--porcelain=v2", "--untracked-files=all")
}

func (r repo) staged() []string {
	r.t.Helper()
	return strings.Fields(r.git("diff", "--cached", "--name-only"))
}

func (r repo) stashes() []string {
	r.t.Helper()
	return strings.Fields(r.git("stash", "list", "--format=%H"))
}

func (r repo) status() gitstate.Status {
	r.t.Helper()
	status, err := gitstate.Inspect(context.Background(), shell, r.dir)
	require.NoError(r.t, err)
	return status
}

func (r repo) operation() string {
	r.t.Helper()
	operation, err := gitstate.OperationInProgress(context.Background(), shell, r.dir)
	require.NoError(r.t, err)
	return operation
}

func (r repo) stash(message string) string {
	r.t.Helper()
	id, err := Stash(context.Background(), shell, r.dir, message)
	require.NoError(r.t, err)
	require.NotEmpty(r.t, id)
	return id
}

// unstash is Unstash for tests that do not care whether it staged anything.
func unstash(ctx context.Context, ex executor.Executor, dir, id string) error {
	_, err := Unstash(ctx, ex, dir, id)
	return err
}

var shell = executor.NewShellExecutor()

// interceptor runs the real git, except for the calls it answers itself. A nil
// answer lets the call through.
type interceptor struct {
	executor.Executor
	answer func(call int, args []string) *executor.Result
	after  func(args []string) bool // reports which calls fail once they are done
	calls  int
}

func (i *interceptor) ExecuteArgs(ctx context.Context, name string, args []string, opts executor.Options) (*executor.Result, error) {
	i.calls++
	if result := i.answer(i.calls, args); result != nil {
		return result, nil
	}
	result, err := i.Executor.ExecuteArgs(ctx, name, args, opts)
	if err == nil && i.after != nil && i.after(args) {
		return &executor.Result{ExitCode: 1}, nil
	}
	return result, err
}

func failCall(number int) *interceptor {
	return &interceptor{Executor: shell, answer: func(call int, _ []string) *executor.Result {
		if call == number {
			return &executor.Result{ExitCode: 128, Stderr: "fatal: scripted"}
		}
		return nil
	}}
}

func failCommand(command string) *interceptor {
	return &interceptor{Executor: shell, answer: func(_ int, args []string) *executor.Result {
		if strings.HasPrefix(strings.Join(args, " "), command) {
			return &executor.Result{ExitCode: 128, Stderr: "fatal: scripted"}
		}
		return nil
	}}
}

// failAfterwards runs a command and reports a failure all the same, as the
// executor does when a hook leaves a process behind that holds the output open.
func failAfterwards(command string) *interceptor {
	ex := &interceptor{Executor: shell}
	ex.after = func(args []string) bool { return strings.HasPrefix(strings.Join(args, " "), command) }
	ex.answer = func(int, []string) *executor.Result { return nil }
	return ex
}

// brokenExecutor cannot run anything.
type brokenExecutor struct{ err error }

func (b brokenExecutor) Execute(context.Context, string, executor.Options) (*executor.Result, error) {
	return nil, b.err
}

func (b brokenExecutor) ExecuteArgs(context.Context, string, []string, executor.Options) (*executor.Result, error) {
	return nil, b.err
}

func TestPositionOf(t *testing.T) {
	r := newRepo(t)
	assert.Equal(t, Position{Branch: "main", Commit: r.head()}, PositionOf(r.status()))

	r.git("switch", "--quiet", "--detach")
	assert.Equal(t, Position{Commit: r.head()}, PositionOf(r.status()))
}

func TestPositionString(t *testing.T) {
	tests := []struct {
		name     string
		position Position
		want     string
	}{
		{"branch", Position{Branch: "feature/x", Commit: "4f2a9c01b3d5"}, "feature/x"},
		{"detached", Position{Commit: "4f2a9c01b3d5"}, "commit 4f2a9c0"},
		{"detached at an abbreviated commit", Position{Commit: "4f2a"}, "commit 4f2a"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, tt.position.String())
		})
	}
}

func TestStash(t *testing.T) {
	ctx := context.Background()

	t.Run("saves staged, unstaged and untracked changes", func(t *testing.T) {
		r := newRepo(t)
		head := r.head()
		r.write("staged.txt", "staged\n")
		r.git("add", "staged.txt")
		r.write("story.txt", "changed\n")
		r.write("docs/untracked.txt", "untracked\n")

		id, err := Stash(ctx, shell, r.dir, "gogo: work in progress")
		require.NoError(t, err)

		assert.Equal(t, []string{id}, r.stashes())
		assert.Contains(t, r.git("stash", "list", "--format=%gs"), "gogo: work in progress")
		assert.Empty(t, r.changes())
		assert.Equal(t, story, r.read("story.txt"))
		assert.NoFileExists(t, filepath.Join(r.dir, "docs", "untracked.txt"))
		assert.Equal(t, head, r.head())
		assert.Equal(t, "main", r.branch())
	})

	t.Run("nothing to save", func(t *testing.T) {
		r := newRepo(t)
		id, err := Stash(ctx, shell, r.dir, "nothing")
		require.NoError(t, err)
		assert.Empty(t, id)
		assert.Empty(t, r.stashes())
	})

	t.Run("nothing to save with an older entry present", func(t *testing.T) {
		r := newRepo(t)
		r.write("story.txt", "older work\n")
		older := r.stash("older")

		id, err := Stash(ctx, shell, r.dir, "nothing")
		require.NoError(t, err)
		assert.Empty(t, id, "the older entry is not the caller's")
		assert.Equal(t, []string{older}, r.stashes())
	})

	t.Run("leaves ignored files in place", func(t *testing.T) {
		r := newRepo(t)
		r.ignore(".env")
		r.write(".env", "secret\n")
		r.write("story.txt", "changed\n")

		r.stash("work")
		assert.Equal(t, "secret\n", r.read(".env"))
	})

	t.Run("leaves a nested repository alone", func(t *testing.T) {
		r := newRepo(t)
		r.nestedRepo("nested")

		r.write("story.txt", "changed\n")

		id := r.stash("work")
		assert.Equal(t, story, r.read("story.txt"))
		assert.Equal(t, "inside\n", r.read("nested/inside.txt"))
		assert.DirExists(t, filepath.Join(r.dir, "nested", ".git"))

		require.NoError(t, unstash(ctx, shell, r.dir, id))
		assert.Equal(t, "changed\n", r.read("story.txt"))
	})

	t.Run("a nested repository is the only change", func(t *testing.T) {
		r := newRepo(t)
		r.nestedRepo("nested")

		id, err := Stash(ctx, shell, r.dir, "work")
		require.NoError(t, err)
		if id != "" { // git may save an entry without content
			require.NoError(t, unstash(ctx, shell, r.dir, id))
		}
		assert.Equal(t, "inside\n", r.read("nested/inside.txt"))
		assert.Empty(t, r.stashes())
	})

	t.Run("git refuses", func(t *testing.T) {
		r := newRepo(t)
		r.write("story.txt", "changed\n")
		r.write(".git/index.lock", "")

		id, err := Stash(ctx, shell, r.dir, "work")
		require.Error(t, err)
		assert.Empty(t, id)
		assert.Empty(t, r.stashes())
		assert.Equal(t, "changed\n", r.read("story.txt"))
	})

	t.Run("saved, but the working tree could not be cleaned", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root removes files from read-only directories")
		}
		r := newRepo(t)
		r.write("story.txt", "changed\n")
		r.write("locked/untracked.txt", "untracked\n")
		locked := filepath.Join(r.dir, "locked")
		require.NoError(t, os.Chmod(locked, 0o555))
		t.Cleanup(func() { assert.NoError(t, os.Chmod(locked, 0o755)) })

		id, err := Stash(ctx, shell, r.dir, "work")
		require.Error(t, err)
		require.NotEmpty(t, id)
		assert.Equal(t, []string{id}, r.stashes())

		require.Error(t, unstash(ctx, shell, r.dir, id), "git does not apply an entry over the files it left behind")
		assert.Equal(t, []string{id}, r.stashes())
		assert.Equal(t, "changed\n", r.read("story.txt"))
		assert.Equal(t, "untracked\n", r.read("locked/untracked.txt"))
	})
}

func TestStashNeverMistakesAFailedLookupForAnAnswer(t *testing.T) {
	const lookupBefore, lookupAfter = 1, 3

	t.Run("before saving", func(t *testing.T) {
		r := newRepo(t)
		r.write("story.txt", "older work\n")
		older := r.stash("older")

		id, err := Stash(context.Background(), failCall(lookupBefore), r.dir, "nothing")
		require.Error(t, err)
		assert.Empty(t, id, "the older entry is not the caller's")
		assert.Equal(t, []string{older}, r.stashes())
	})

	t.Run("after saving", func(t *testing.T) {
		r := newRepo(t)
		r.write("story.txt", "changed\n")

		_, err := Stash(context.Background(), failCall(lookupAfter), r.dir, "work")
		require.Error(t, err, "an empty id without an error means that nothing was saved")
		assert.Len(t, r.stashes(), 1)
	})

	t.Run("cancelled", func(t *testing.T) {
		r := newRepo(t)
		r.write("story.txt", "changed\n")
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		_, err := Stash(ctx, shell, r.dir, "work")
		require.Error(t, err)
		assert.Empty(t, r.stashes())
		assert.Equal(t, "changed\n", r.read("story.txt"))
	})
}

func TestUnstash(t *testing.T) {
	ctx := context.Background()

	t.Run("restores staged and unstaged parts separately", func(t *testing.T) {
		r := newRepo(t)
		r.commit("removed.txt", "to be removed\n")
		r.commitOn("other", "elsewhere.txt", "elsewhere\n")

		r.write("story.txt", "staged\ntwo\nthree\n")
		r.write("added.txt", "added\n")
		r.git("add", "story.txt", "added.txt")
		r.git("rm", "--quiet", "removed.txt")
		r.write("story.txt", "staged\ntwo\nunstaged\n")
		r.write("untracked.txt", "untracked\n")
		before := r.changes()

		id := r.stash("work")
		r.git("switch", "--quiet", "other")
		r.git("switch", "--quiet", "main")
		require.NoError(t, unstash(ctx, shell, r.dir, id))

		assert.Equal(t, before, r.changes())
		assert.Equal(t, "staged\ntwo\nthree", r.git("show", ":story.txt"))
		assert.Equal(t, "staged\ntwo\nunstaged\n", r.read("story.txt"))
		assert.Equal(t, "untracked\n", r.read("untracked.txt"))
		assert.Empty(t, r.stashes())
	})

	for name, leftover := range map[string]func(repo){
		"the index cannot be restored":                             func(repo) {},
		"the index cannot be restored next to a nested repository": func(r repo) { r.nestedRepo("nested") },
	} {
		t.Run(name, func(t *testing.T) {
			r := newRepo(t)
			leftover(r)
			r.write("story.txt", "zero\none\ntwo\nthree\n")
			r.git("add", "story.txt")
			id := r.stash("work")
			r.commit("story.txt", "one\ntwo, updated\nthree\n")

			restaged, err := Unstash(ctx, shell, r.dir, id)
			require.NoError(t, err)
			assert.False(t, restaged)

			assert.Equal(t, "zero\none\ntwo, updated\nthree\n", r.read("story.txt"))
			assert.Empty(t, r.staged(), "restored, but no longer staged")
			assert.Empty(t, r.stashes())
		})

		t.Run(name+" and has a version that is nowhere else", func(t *testing.T) {
			r := newRepo(t)
			leftover(r)
			r.write("story.txt", "one\nstaged\nthree\n")
			r.git("add", "story.txt")
			r.write("story.txt", "zero\none\ntwo\nthree\n")
			id := r.stash("work")
			r.commit("story.txt", "one\ntwo, updated\nthree\n")

			restaged, err := Unstash(ctx, shell, r.dir, id)
			kept := requireKept(t, err)
			assert.False(t, restaged)
			assert.Equal(t, []string{"story.txt"}, kept.Staged)
			assert.Empty(t, kept.Tracked, "the file itself is restored")
			assert.False(t, kept.Complete)

			assert.Equal(t, "zero\none\ntwo, updated\nthree\n", r.read("story.txt"))
			assert.Equal(t, []string{id}, r.stashes())
			assert.Equal(t, "one\nstaged\nthree", r.git("show", id+"^2:story.txt"))
		})
	}

	t.Run("nothing is staged, with stash.index", func(t *testing.T) {
		r := newRepo(t)
		r.git("config", "stash.index", "true")
		r.write("story.txt", "zero\none\ntwo\nthree\n")
		r.git("add", "story.txt")
		id := r.stash("work")
		r.commit("story.txt", "one\ntwo, updated\nthree\n")

		require.NoError(t, unstash(ctx, shell, r.dir, id))
		assert.Equal(t, "zero\none\ntwo, updated\nthree\n", r.read("story.txt"))
		assert.Empty(t, r.stashes())
	})

	for _, kind := range []string{"branch", "tag"} {
		t.Run("a "+kind+" is called stash", func(t *testing.T) {
			r := newRepo(t)
			r.git(kind, "stash")
			r.write("story.txt", "changed\n")

			id := r.stash("work")
			require.NoError(t, unstash(ctx, shell, r.dir, id))
			assert.Equal(t, "changed\n", r.read("story.txt"))
			assert.Empty(t, r.git("for-each-ref", "refs/stash"))
		})
	}

	t.Run("a file was removed from the index only", func(t *testing.T) {
		r := newRepo(t)
		r.commit("local.txt", "kept on disk\n")
		r.git("rm", "--quiet", "--cached", "local.txt")
		before := r.changes()
		id := r.stash("work")

		restaged, err := Unstash(ctx, shell, r.dir, id)
		require.NoError(t, err, "everything is back, whatever git says")
		assert.True(t, restaged)
		assert.Equal(t, before, r.changes())
		assert.Equal(t, "kept on disk\n", r.read("local.txt"))
		assert.Empty(t, r.stashes())
	})

	t.Run("the index is locked for a moment", func(t *testing.T) {
		r := newRepo(t)
		r.write("story.txt", "changed\n")
		id := r.stash("work")
		pops := 0
		ex := &interceptor{Executor: shell, answer: func(_ int, args []string) *executor.Result {
			if len(args) > 1 && args[1] == "pop" {
				pops++
				if pops == 1 {
					return &executor.Result{ExitCode: 1, Stderr: "fatal: index.lock exists"}
				}
			}
			return nil
		}}

		restaged, err := Unstash(ctx, ex, r.dir, id)
		require.NoError(t, err)
		assert.True(t, restaged)
		assert.Equal(t, "changed\n", r.read("story.txt"))
		assert.Empty(t, r.stashes())
	})

	t.Run("git refuses to touch anything", func(t *testing.T) {
		r := newRepo(t)
		r.write("story.txt", "changed\n")
		id := r.stash("work")
		r.write("story.txt", "in the way\n")

		kept := requireKept(t, unstash(ctx, shell, r.dir, id))
		assert.False(t, kept.Applied)
		assert.Equal(t, "in the way\n", r.read("story.txt"))
		assert.Equal(t, []string{id}, r.stashes())
	})

	for name, stage := range map[string]bool{
		"unstaged changes conflict": false,
		"staged changes conflict":   true,
	} {
		t.Run(name, func(t *testing.T) {
			r := newRepo(t)
			r.write("story.txt", "one\nmine\nthree\n")
			if stage {
				r.git("add", "story.txt")
			}
			id := r.stash("work")
			r.commit("story.txt", "one\ntheirs\nthree\n")

			require.ErrorIs(t, unstash(ctx, shell, r.dir, id), ErrConflicts)

			assert.True(t, r.status().Conflicted)
			assert.Contains(t, r.read("story.txt"), "mine")
			assert.Contains(t, r.read("story.txt"), "theirs")
			assert.Equal(t, []string{id}, r.stashes())
		})
	}

	t.Run("an untracked file became tracked", func(t *testing.T) {
		r := newRepo(t)
		r.write("story.txt", "changed\n")
		r.write("notes.txt", "mine\n")
		id := r.stash("work")
		r.commit("notes.txt", "theirs\n")

		err := unstash(ctx, shell, r.dir, id)
		kept := requireKept(t, err)
		require.NotErrorIs(t, err, ErrConflicts, "there is nothing to resolve in the working tree")
		assert.Equal(t, []string{"notes.txt"}, kept.Untracked)
		assert.True(t, kept.Applied)

		assert.False(t, r.status().Conflicted)
		assert.Equal(t, "changed\n", r.read("story.txt"))
		assert.Equal(t, "theirs\n", r.read("notes.txt"))
		assert.Equal(t, []string{id}, r.stashes())
		assert.Equal(t, "mine", r.git("show", id+"^3:notes.txt"), "the entry still has the file")
	})

	t.Run("a conflict and an untracked file that became tracked", func(t *testing.T) {
		r := newRepo(t)
		r.write("story.txt", "one\nmine\nthree\n")
		r.write("notes.txt", "mine\n")
		id := r.stash("work")
		r.write("notes.txt", "theirs\n")
		r.git("add", "notes.txt")
		r.commit("story.txt", "one\ntheirs\nthree\n")

		kept := requireKept(t, unstash(ctx, shell, r.dir, id))
		require.ErrorIs(t, kept, ErrConflicts)
		assert.Equal(t, []string{"notes.txt"}, kept.Untracked, "resolving the conflict does not bring it back")
		assert.Empty(t, kept.Tracked, "the conflict markers show the difference")
		assert.Equal(t, []string{id}, r.stashes())
	})

	t.Run("the entry is no longer the latest", func(t *testing.T) {
		r := newRepo(t)
		r.write("story.txt", "mine\n")
		id := r.stash("mine")
		r.write("story.txt", "somebody else's\n")
		newer := r.stash("somebody else's")

		require.NoError(t, unstash(ctx, shell, r.dir, id))
		assert.Equal(t, "mine\n", r.read("story.txt"))
		assert.Equal(t, []string{newer}, r.stashes())
	})

	t.Run("the entry is gone", func(t *testing.T) {
		r := newRepo(t)
		r.write("story.txt", "somebody else's\n")
		other := r.stash("somebody else's")
		r.write("story.txt", "mine\n")
		id := r.stash("mine")
		r.git("stash", "drop", "--quiet")

		require.Error(t, unstash(ctx, shell, r.dir, id))
		assert.Equal(t, []string{other}, r.stashes())
		assert.Empty(t, r.changes())
	})

	t.Run("git cannot be asked what happened", func(t *testing.T) {
		r := newRepo(t)
		r.write("story.txt", "one\nmine\nthree\n")
		id := r.stash("work")
		r.commit("story.txt", "one\ntheirs\nthree\n")

		require.Error(t, unstash(ctx, failCommand("status"), r.dir, id))
		assert.Equal(t, []string{id}, r.stashes())
	})
}

func requireKept(t *testing.T, err error) *KeptError {
	t.Helper()
	var kept *KeptError
	require.ErrorAs(t, err, &kept)
	return kept
}

func TestOwnsLatestStash(t *testing.T) {
	ctx := context.Background()
	r := newRepo(t)
	r.write("story.txt", "older\n")
	older := r.stash("older")
	r.write("story.txt", "newer\n")
	newer := r.stash("newer")

	owns := func(id string) bool {
		owned, err := OwnsLatestStash(ctx, shell, r.dir, id)
		require.NoError(t, err)
		return owned
	}
	assert.True(t, owns(newer))
	assert.False(t, owns(older))

	r.git("worktree", "add", "--quiet", "-b", "other", filepath.Join(t.TempDir(), "worktree"))
	assert.False(t, owns(newer), "the other worktree can add an entry at any time")
}

// About one in 27 commits has a short id of digits only.
func TestShortIDIsNotTakenForAnEntryNumber(t *testing.T) {
	ctx := context.Background()
	r := newRepo(t)
	r.write("story.txt", "edited\n")
	original := r.stash("original")

	id := original
	for attempt := 0; !isNumber(r.git("rev-parse", "--short", id)); attempt++ {
		require.Less(t, attempt, 1000)
		id = r.git("commit-tree", original+"^{tree}", "-p", original+"^1", "-p", original+"^2", "-m", strconv.Itoa(attempt))
	}
	r.git("stash", "store", "--message", "same changes", id)

	short, err := ShortID(ctx, shell, r.dir, id)

	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(id, short))
	r.git("stash", "apply", "--index", short)
	assert.Equal(t, "edited\n", r.read("story.txt"))
}

func TestStashEntries(t *testing.T) {
	r := newRepo(t)
	entries, err := StashEntries(context.Background(), shell, r.dir)
	require.NoError(t, err)
	assert.Empty(t, entries)

	r.write("story.txt", "older\n")
	older := r.stash("older work")
	r.write("story.txt", "newer\n")
	newer := r.stash("newer work")

	entries, err = StashEntries(context.Background(), shell, r.dir)
	require.NoError(t, err)
	assert.Equal(t, []StashEntry{
		{ID: newer, Message: "On main: newer work"},
		{ID: older, Message: "On main: older work"},
	}, entries)
}

// failingHook makes the post-checkout hook fail, and with it the exit code of
// every git switch that completes.
func (r repo) failingHook() {
	r.t.Helper()
	r.script(".git/hooks/post-checkout", "exit 3")
	_, err := r.run("switch", "--quiet", r.branch())
	require.Error(r.t, err, "the hook must decide the exit code for the test to mean anything")
}

func TestSwitchTo(t *testing.T) {
	ctx := context.Background()

	t.Run("switches to a branch", func(t *testing.T) {
		r := newRepo(t)
		r.commitOn("feature/x", "feature.txt", "feature\n")
		require.NoError(t, SwitchTo(ctx, shell, r.dir, "feature/x"))
		assert.Equal(t, "feature/x", r.branch())
	})

	t.Run("a failing post-checkout hook does not undo a switch", func(t *testing.T) {
		r := newRepo(t)
		r.commitOn("feature", "feature.txt", "feature\n")
		r.failingHook()
		require.NoError(t, SwitchTo(ctx, shell, r.dir, "feature"))
		assert.Equal(t, "feature", r.branch())
	})

	t.Run("refuses to overwrite an ignored file", func(t *testing.T) {
		r := newRepo(t)
		r.commitOn("tracks-env", ".env", "theirs\n")
		r.ignore(".env")
		r.write(".env", "mine\n")

		require.Error(t, SwitchTo(ctx, shell, r.dir, "tracks-env"))
		assert.Equal(t, "main", r.branch())
		assert.Equal(t, "mine\n", r.read(".env"))
	})

	t.Run("refuses to overwrite a file in an ignored directory", func(t *testing.T) {
		r := newRepo(t)
		r.commitOn("tracks-build", "build/out.txt", "theirs\n")
		r.ignore("build/")
		r.write("build/out.txt", "mine\n")

		require.Error(t, SwitchTo(ctx, shell, r.dir, "tracks-build"))
		assert.Equal(t, "main", r.branch())
		assert.Equal(t, "mine\n", r.read("build/out.txt"))
	})

	t.Run("a branch held by another worktree", func(t *testing.T) {
		r := newRepo(t)
		r.git("worktree", "add", "--quiet", "-b", "held", filepath.Join(t.TempDir(), "worktree"))
		require.Error(t, SwitchTo(ctx, shell, r.dir, "held"))
		assert.Equal(t, "main", r.branch())
	})

	t.Run("a branch without commits cannot be switched to", func(t *testing.T) {
		r := newRepo(t)
		r.git("switch", "--quiet", "--orphan", "empty")
		require.Error(t, SwitchTo(ctx, shell, r.dir, "empty"))
	})

	t.Run("never creates a branch", func(t *testing.T) {
		origin := newRepo(t)
		origin.commitOn("only-on-origin", "feature.txt", "feature\n")
		r := origin.clone()

		require.Error(t, SwitchTo(ctx, shell, r.dir, "only-on-origin"))
		assert.Equal(t, "main", r.branch())
		assert.Equal(t, "main", r.git("branch", "--format=%(refname:short)"))
	})
}

func TestSwitchToNew(t *testing.T) {
	ctx := context.Background()
	newClone := func(t *testing.T) repo {
		t.Helper()
		origin := newRepo(t)
		origin.commitOn("develop", ".env", "theirs\n")
		return origin.clone()
	}

	t.Run("creates a branch that tracks origin", func(t *testing.T) {
		r := newClone(t)
		require.NoError(t, SwitchToNew(ctx, shell, r.dir, "develop", gitstate.OriginRef("develop")))

		status := r.status()
		assert.Equal(t, "develop", status.Branch)
		assert.Equal(t, "origin/develop", status.Upstream)
		assert.Equal(t, r.git("rev-parse", gitstate.OriginRef("develop")), status.Head)
	})

	t.Run("a failing post-checkout hook does not undo it", func(t *testing.T) {
		r := newClone(t)
		r.failingHook()
		require.NoError(t, SwitchToNew(ctx, shell, r.dir, "develop", gitstate.OriginRef("develop")))
		assert.Equal(t, "develop", r.status().Branch)
		assert.Equal(t, "origin/develop", r.status().Upstream)
	})

	t.Run("refuses to overwrite an ignored file", func(t *testing.T) {
		r := newClone(t)
		r.ignore(".env")
		r.write(".env", "mine\n")

		require.Error(t, SwitchToNew(ctx, shell, r.dir, "develop", gitstate.OriginRef("develop")))
		assert.Equal(t, "main", r.branch())
		assert.Equal(t, "mine\n", r.read(".env"))
		assert.Equal(t, "main", r.git("branch", "--format=%(refname:short)"), "no half-made branch is left behind")
	})

	t.Run("HEAD is on the branch, which has no commits yet", func(t *testing.T) {
		r := newClone(t)
		r.git("switch", "--quiet", "--orphan", "develop")
		r.ignore(".env")
		r.write(".env", "mine\n")

		require.Error(t, SwitchToNew(ctx, shell, r.dir, "develop", gitstate.OriginRef("develop")))
		assert.True(t, r.status().Unborn())
		assert.Equal(t, "mine\n", r.read(".env"))

		require.NoError(t, os.Remove(filepath.Join(r.dir, ".env")))
		require.NoError(t, SwitchToNew(ctx, shell, r.dir, "develop", gitstate.OriginRef("develop")))
		assert.Equal(t, r.git("rev-parse", gitstate.OriginRef("develop")), r.head())
		assert.Equal(t, "origin/develop", r.status().Upstream)
	})

	t.Run("the branch exists", func(t *testing.T) {
		r := newClone(t)
		r.git("branch", "--no-track", "develop", "main")

		require.Error(t, SwitchToNew(ctx, shell, r.dir, "develop", gitstate.OriginRef("develop")))
		assert.Equal(t, "main", r.branch())
		assert.Equal(t, r.git("rev-parse", "main"), r.git("rev-parse", "develop"))
	})
}

func TestReturn(t *testing.T) {
	ctx := context.Background()

	positions := map[string]func(repo){
		"to a branch": func(r repo) { r.git("switch", "--quiet", "feature/x") },
		"to a commit": func(r repo) { r.git("switch", "--quiet", "--detach", "feature/x") },
	}
	for name, goThere := range positions {
		t.Run(name, func(t *testing.T) {
			r := newRepo(t)
			r.commitOn("feature/x", "feature.txt", "feature\n")
			r.ignore(".env")
			r.write(".env", "mine\n")
			goThere(r)
			start := PositionOf(r.status())

			require.NoError(t, SwitchTo(ctx, shell, r.dir, "main"))
			require.NoError(t, Return(ctx, shell, r.dir, start))

			assert.Equal(t, start, PositionOf(r.status()))
			assert.Equal(t, "mine\n", r.read(".env"))
		})

		t.Run(name+" with a failing post-checkout hook", func(t *testing.T) {
			r := newRepo(t)
			r.commitOn("feature/x", "feature.txt", "feature\n")
			r.failingHook()
			_, _ = r.run("switch", "--quiet", "--detach", "feature/x")
			start := PositionOf(r.status())
			if strings.HasSuffix(name, "branch") {
				start.Branch = "feature/x"
			}

			require.NoError(t, SwitchTo(ctx, shell, r.dir, "main"))
			require.NoError(t, Return(ctx, shell, r.dir, start))
			assert.Equal(t, start, PositionOf(r.status()))
		})

		t.Run(name+" is refused when it would overwrite local changes", func(t *testing.T) {
			r := newRepo(t)
			r.commitOn("feature/x", "story.txt", "feature\n")
			goThere(r)
			start := PositionOf(r.status())
			require.NoError(t, SwitchTo(ctx, shell, r.dir, "main"))
			r.write("story.txt", "mine\n")

			require.Error(t, Return(ctx, shell, r.dir, start))
			assert.Equal(t, "main", r.branch())
			assert.Equal(t, "mine\n", r.read("story.txt"))
		})
	}

	t.Run("a branch at the same commit is not the detached position", func(t *testing.T) {
		r := newRepo(t)
		r.write(".git/index.lock", "")
		require.Error(t, Return(ctx, shell, r.dir, Position{Commit: r.head()}))
		assert.Equal(t, "main", r.branch())
	})

	t.Run("the branch was taken by another worktree in the meantime", func(t *testing.T) {
		r := newRepo(t)
		r.commitOn("feature", "feature.txt", "feature\n")
		start := Position{Branch: "feature", Commit: r.git("rev-parse", "feature")}
		r.git("worktree", "add", "--quiet", filepath.Join(t.TempDir(), "worktree"), "feature")

		require.Error(t, Return(ctx, shell, r.dir, start))
		assert.Equal(t, "main", r.branch())
	})

	t.Run("a branch without commits is gone once it was left", func(t *testing.T) {
		r := newRepo(t)
		r.git("switch", "--quiet", "--orphan", "empty")
		start := PositionOf(r.status())
		require.NoError(t, SwitchTo(ctx, shell, r.dir, "main"))

		require.Error(t, Return(ctx, shell, r.dir, start))
		assert.Equal(t, "main", r.branch())
	})

	t.Run("never recreates a branch from origin", func(t *testing.T) {
		origin := newRepo(t)
		origin.commitOn("feature", "feature.txt", "feature\n")
		r := origin.clone()

		require.Error(t, Return(ctx, shell, r.dir, Position{Branch: "feature"}))
		assert.Equal(t, "main", r.git("branch", "--format=%(refname:short)"))
	})
}

func TestRebase(t *testing.T) {
	ctx := context.Background()
	main := gitstate.BranchRef("main")

	// divergedFeature is on a feature branch that lacks one commit of main.
	divergedFeature := func(t *testing.T) repo {
		t.Helper()
		r := newRepo(t)
		r.git("switch", "--quiet", "--create", "feature")
		r.commit("feature.txt", "feature\n")
		r.commitOn("main", "main.txt", "main\n")
		return r
	}
	requireUntouched := func(t *testing.T, r repo, head string) {
		t.Helper()
		assert.Equal(t, "feature", r.branch())
		assert.Equal(t, head, r.head())
		assert.Empty(t, r.operation())
	}

	t.Run("a hook leaves a process behind", func(t *testing.T) {
		r := divergedFeature(t)
		ex := failAfterwards("rebase --quiet")

		inProgress, err := Rebase(ctx, ex, r.dir, main)
		require.NoError(t, err, "the rebase is complete, whatever the exit code")
		assert.False(t, inProgress)
		assert.Equal(t, r.git("rev-parse", "main"), r.git("rev-parse", "HEAD~1"))
	})

	t.Run("replays the branch", func(t *testing.T) {
		r := divergedFeature(t)
		inProgress, err := Rebase(ctx, shell, r.dir, main)
		require.NoError(t, err)
		assert.False(t, inProgress)

		assert.Equal(t, "feature", r.branch())
		assert.Equal(t, r.git("rev-parse", "main"), r.git("rev-parse", "HEAD~1"))
		assert.Equal(t, "feature\n", r.read("feature.txt"))
		assert.Equal(t, "main\n", r.read("main.txt"))
	})

	t.Run("stops on conflicts", func(t *testing.T) {
		r := divergedFeature(t)
		r.commit("main.txt", "mine\n")

		inProgress, err := Rebase(ctx, shell, r.dir, main)
		require.ErrorIs(t, err, ErrConflicts)
		assert.True(t, inProgress)
		assert.Equal(t, "rebase", r.operation())
		assert.True(t, r.status().Conflicted)
	})

	t.Run("a commit cannot be signed", func(t *testing.T) {
		r := divergedFeature(t)
		head := r.head()
		r.git("config", "commit.gpgsign", "true")
		r.git("config", "gpg.program", r.script(".git/failing-gpg", "exit 1"))

		inProgress, err := Rebase(ctx, shell, r.dir, main)
		require.Error(t, err)
		require.NotErrorIs(t, err, ErrConflicts)
		assert.False(t, inProgress)
		requireUntouched(t, r, head)
		assert.Empty(t, r.changes())
	})

	t.Run("a failed rebase that cannot be aborted", func(t *testing.T) {
		r := divergedFeature(t)
		r.git("config", "commit.gpgsign", "true")
		r.git("config", "gpg.program", r.script(".git/failing-gpg", "exit 1"))

		inProgress, err := Rebase(ctx, failCommand("rebase --abort"), r.dir, main)
		require.Error(t, err)
		require.NotErrorIs(t, err, ErrConflicts)
		assert.True(t, inProgress)
		assert.Equal(t, "rebase", r.operation())
	})

	t.Run("git cannot be asked what happened", func(t *testing.T) {
		for _, question := range []string{"status", "rev-parse"} {
			r := divergedFeature(t)
			r.commit("main.txt", "mine\n")
			if question == "rev-parse" {
				r.script(".git/hooks/pre-rebase", "exit 1")
			}
			inProgress, err := Rebase(ctx, failCommand(question), r.dir, main)
			require.Error(t, err, question)
			assert.True(t, inProgress, "%s: assume the worst", question)
		}
	})

	refusals := map[string]func(repo){
		"local changes are in the way":         func(r repo) { r.write("feature.txt", "changed\n") },
		"the pre-rebase hook refuses":          func(r repo) { r.script(".git/hooks/pre-rebase", "exit 1") },
		"the target does not exist":            func(r repo) { r.git("branch", "--quiet", "--delete", "--force", "main") },
		"local changes, with rebase.autoStash": func(r repo) { r.git("config", "rebase.autoStash", "true"); r.write("feature.txt", "changed\n") },
	}
	for name, obstruct := range refusals {
		t.Run("refused before it starts: "+name, func(t *testing.T) {
			r := divergedFeature(t)
			head := r.head()
			obstruct(r)
			changes := r.changes()

			inProgress, err := Rebase(ctx, shell, r.dir, main)
			require.Error(t, err)
			require.NotErrorIs(t, err, ErrConflicts)
			assert.False(t, inProgress)
			requireUntouched(t, r, head)
			assert.Equal(t, changes, r.changes())
			assert.Empty(t, r.stashes())
		})
	}
}

func TestExecutorErrorsAreReported(t *testing.T) {
	ctx := context.Background()
	boom := errors.New("exec boom")
	ex := brokenExecutor{err: boom}

	_, stashErr := Stash(ctx, ex, "/repo", "work")
	_, unstashErr := Unstash(ctx, ex, "/repo", "4f2a9c")
	_, rebaseErr := Rebase(ctx, ex, "/repo", "refs/heads/main")
	for name, err := range map[string]error{
		"Stash":       stashErr,
		"Unstash":     unstashErr,
		"SwitchTo":    SwitchTo(ctx, ex, "/repo", "main"),
		"SwitchToNew": SwitchToNew(ctx, ex, "/repo", "main", "refs/remotes/origin/main"),
		"Return":      Return(ctx, ex, "/repo", Position{Branch: "main"}),
		"Rebase":      rebaseErr,
	} {
		require.ErrorIs(t, err, boom, name)
	}
}

func TestFailure(t *testing.T) {
	boom := errors.New("exec boom")
	tests := []struct {
		name   string
		result *executor.Result
		err    error
		want   string
	}{
		{name: "success", result: &executor.Result{Stderr: "warning: harmless"}},
		{name: "executor error", err: boom, want: "exec boom"},
		{name: "timeout", result: &executor.Result{ExitCode: 124, TimedOut: true, Stderr: "half a line"}, want: "timed out after 5m0s"},
		{name: "first line of stderr", result: &executor.Result{ExitCode: 1, Stderr: "\nfatal: boom\nhint: try again\n"}, want: "fatal: boom"},
		{name: "files listed below", result: &executor.Result{ExitCode: 1, Stderr: "error: overwritten:\n\ta.txt\n\tb c.txt\nPlease move them.\n"}, want: "error: overwritten: a.txt, b c.txt"},
		{name: "many files listed below", result: &executor.Result{ExitCode: 1, Stderr: "error: overwritten:\n\ta\n\tb\n\tc\n\td\n\te\n"}, want: "error: overwritten: a, b, c, and 2 more"},
		{name: "silent", result: &executor.Result{ExitCode: 3}, want: "git exited with code 3"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := failure(tt.result, tt.err)
			if tt.want == "" {
				require.NoError(t, err)
				return
			}
			require.EqualError(t, err, tt.want)
		})
	}
}
