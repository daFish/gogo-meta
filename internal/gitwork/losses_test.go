package gitwork

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/daFish/gogo-meta/internal/executor"
	"github.com/daFish/gogo-meta/internal/gitstate"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCheckStash(t *testing.T) {
	ctx := context.Background()

	t.Run("accepts what a stash saves or leaves alone", func(t *testing.T) {
		r := newRepo(t)
		r.commit("removed.txt", "removed\n")
		r.commit("replaced", "a file\n")
		r.commit("marked.txt", "marked\n")
		r.ignore(".env")
		r.git("update-index", "--assume-unchanged", "marked.txt")
		r.write(".env", "secret\n")
		r.write("story.txt", "changed\n")
		r.write("docs/untracked.txt", "untracked\n")
		r.git("rm", "--quiet", "removed.txt")
		require.NoError(t, os.Remove(filepath.Join(r.dir, "replaced")))
		r.write("replaced/untracked.txt", "untracked\n")
		r.nestedRepo("nested")

		require.NoError(t, CheckStash(ctx, shell, r.dir))
		assert.Contains(t, r.git("ls-files", "-v", "marked.txt"), "h ", "the mark is still there")
	})

	t.Run("edits hidden by --assume-unchanged", func(t *testing.T) {
		r := newRepo(t)
		r.commit("local.conf", "shared\n")
		r.git("update-index", "--assume-unchanged", "local.conf")
		r.write("local.conf", "my own\n")
		r.write("story.txt", "changed\n")

		require.ErrorContains(t, CheckStash(ctx, shell, r.dir), "local.conf")

		// The way out the message names.
		r.git("update-index", "--skip-worktree", "local.conf")
		require.NoError(t, CheckStash(ctx, shell, r.dir))
		id := r.stash("work")
		require.NoError(t, unstash(ctx, shell, r.dir, id))
		assert.Equal(t, "my own\n", r.read("local.conf"))
		assert.Equal(t, "changed\n", r.read("story.txt"))
	})

	t.Run("an ignored file in a directory that replaced a file", func(t *testing.T) {
		r := newRepo(t)
		r.commit("data", "a file\n")
		r.ignore("*.env")
		require.NoError(t, os.Remove(filepath.Join(r.dir, "data")))
		r.write("data/local.env", "secret\n")

		require.ErrorContains(t, CheckStash(ctx, shell, r.dir), "data/local.env")
	})

	t.Run("an ignored file that replaced a directory", func(t *testing.T) {
		r := newRepo(t)
		r.commit("data/a/b.txt", "in a directory\n")
		r.ignore("data")
		require.NoError(t, os.RemoveAll(filepath.Join(r.dir, "data")))
		r.write("data", "secret\n")

		require.ErrorContains(t, CheckStash(ctx, shell, r.dir), "data")
	})

	t.Run("a nested repository that git does not recognize", func(t *testing.T) {
		r := newRepo(t)
		r.nestedRepo("lib/nested")
		r.write("lib/nested/.git/HEAD", "")

		require.ErrorContains(t, CheckStash(ctx, shell, r.dir), filepath.Join("lib", "nested", ".git"))
	})
}

func TestPrivateFiles(t *testing.T) {
	ctx := context.Background()
	r := newRepo(t)
	key := filepath.Join(r.dir, "key.pem")
	r.write("key.pem", "key\n")
	r.write("notes.txt", "notes\n")
	require.NoError(t, os.Chmod(key, 0o600))

	private, err := FindPrivateFiles(ctx, shell, r.dir)
	require.NoError(t, err)
	assert.Len(t, private, 1)

	id := r.stash("work")
	require.NoError(t, private.Protect(r.dir), "files that are not there are no problem")
	require.NoError(t, unstash(ctx, shell, r.dir, id))
	require.NoError(t, private.Protect(r.dir))

	info, err := os.Stat(key)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
}

func TestCheckRebase(t *testing.T) {
	ctx := context.Background()
	main := gitstate.BranchRef("main")
	newFeature := func(t *testing.T) repo {
		t.Helper()
		r := newRepo(t)
		r.git("switch", "--quiet", "--create", "feature")
		r.commit("feature.txt", "feature\n")
		r.commitOn("main", "main.txt", "main\n")
		return r
	}
	check := func(t *testing.T, r repo) error {
		t.Helper()
		loss, err := CheckRebase(ctx, shell, r.dir, main)
		require.NoError(t, err)
		return loss
	}

	t.Run("plain commits next to unrelated ignored files", func(t *testing.T) {
		r := newFeature(t)
		r.commit("second.txt", "second\n")
		r.ignore("*.env")
		r.write("local.env", "secret\n")
		r.write("build/out.env", "secret\n")
		require.NoError(t, check(t, r))
	})

	t.Run("a merge without changes of its own", func(t *testing.T) {
		r := newFeature(t)
		r.git("merge", "--quiet", "--no-edit", "main")
		r.commitOn("main", "story.txt", "main again\n")
		require.NoError(t, check(t, r))
	})

	t.Run("a merge with changes of its own", func(t *testing.T) {
		r := newFeature(t)
		r.commitOn("topic", "topic.txt", "topic\n")
		r.git("merge", "--quiet", "--no-commit", "--no-ff", "topic")
		r.commit("fix.txt", "made in the merge\n")
		require.ErrorContains(t, check(t, r), "merge commit")
	})

	t.Run("a merge that settled a conflict by keeping a file", func(t *testing.T) {
		r := newFeature(t)
		r.commit("story.txt", "feature\n")
		r.git("switch", "--quiet", "main")
		r.git("rm", "--quiet", "story.txt")
		r.git("commit", "--quiet", "--message", "remove the story")
		r.git("switch", "--quiet", "feature")
		_, err := r.run("merge", "--quiet", "main")
		require.Error(t, err)
		r.git("add", "story.txt")
		r.git("commit", "--quiet", "--message", "keep the story")
		r.commitOn("main", "second.txt", "main again\n")
		require.ErrorContains(t, check(t, r), "merge commit")
	})

	t.Run("a merge of more than two branches", func(t *testing.T) {
		r := newFeature(t)
		r.commitOn("topic-1", "topic-1.txt", "topic\n")
		r.commitOn("topic-2", "topic-2.txt", "topic\n")
		r.git("merge", "--quiet", "--message", "octopus", "topic-1", "topic-2")
		require.ErrorContains(t, check(t, r), "more than two parents")
	})

	t.Run("a merge that git cannot compare", func(t *testing.T) {
		r := newFeature(t)
		r.git("merge", "--quiet", "--no-edit", "main")
		r.commitOn("main", "second.txt", "main again\n")
		loss, err := CheckRebase(ctx, failCommand("log --no-show-signature --format= --merges"), r.dir, main)
		require.NoError(t, err)
		require.ErrorContains(t, loss, "cannot tell")
	})

	for name, ignored := range map[string]struct{ pattern, file, committed string }{
		"the same file":              {".env", ".env", ".env"},
		"in a directory of the same": {"build/", "build/out.txt", "build/out.txt"},
		"below a committed file":     {"*.env", "data/local.env", "data"},
		"above a committed file":     {"data", "data", "data/file.txt"},
	} {
		t.Run("an ignored file is in the way: "+name, func(t *testing.T) {
			r := newFeature(t)
			r.commit(ignored.committed, "committed\n")
			r.commit("unrelated.txt", "so that more than one commit is looked at\n")
			r.git("rm", "--quiet", ignored.committed)
			r.git("commit", "--quiet", "--message", "remove it again")
			r.ignore(ignored.pattern)
			r.write(ignored.file, "secret\n")

			require.Error(t, check(t, r))
		})
	}
}

func TestHalfDoneSteps(t *testing.T) {
	ctx := context.Background()

	// newUpdate is on main, with a branch that changes, adds and removes a file.
	newUpdate := func(t *testing.T) repo {
		t.Helper()
		r := newRepo(t)
		r.commit("removed.txt", "removed\n")
		r.git("switch", "--quiet", "--create", "update")
		r.commit("story.txt", "updated\n")
		r.commit("docs/added.txt", "added\n")
		r.git("rm", "--quiet", "removed.txt")
		r.git("commit", "--quiet", "--message", "remove")
		r.git("switch", "--quiet", "main")
		return r
	}
	steps := map[string]func(repo) error{
		"a fast-forward": func(r repo) error { return FastForward(ctx, shell, r.dir, "update") },
		"a switch":       func(r repo) error { return SwitchTo(ctx, shell, r.dir, "update") },
	}
	for name, step := range steps {
		t.Run(name+" that cannot move HEAD", func(t *testing.T) {
			r := newUpdate(t)
			lock := ".git/refs/heads/main.lock"
			if name == "a switch" {
				lock = ".git/HEAD.lock"
			}
			r.write(lock, "")
			r.nestedRepo("nested")
			head, changes := r.head(), r.changes()

			require.Error(t, step(r))

			assert.Equal(t, head, r.head())
			assert.Equal(t, changes, r.changes())
			assert.Equal(t, story, r.read("story.txt"))
			assert.Equal(t, "removed\n", r.read("removed.txt"))
		})

		t.Run(name+" stopped by a filter", func(t *testing.T) {
			r := newUpdate(t)
			r.write(".git/info/attributes", "*.txt filter=broken\n")
			r.git("config", "filter.broken.required", "true")
			r.git("config", "filter.broken.clean", "cat")
			r.git("config", "filter.broken.smudge", `case %f in docs*) exit 1;; *) cat;; esac`)
			changes := r.changes()

			require.Error(t, step(r))

			assert.Equal(t, "main", r.branch())
			assert.Equal(t, changes, r.changes())
			assert.Equal(t, story, r.read("story.txt"))
		})
	}

	t.Run("what somebody wrote in the meantime is kept", func(t *testing.T) {
		r := newUpdate(t)
		r.write("story.txt", "mine\n")
		r.write("docs/added.txt", "mine as well\n")

		require.Error(t, FastForward(ctx, shell, r.dir, "update"))
		assert.Equal(t, "mine\n", r.read("story.txt"))
		assert.Equal(t, "mine as well\n", r.read("docs/added.txt"))
	})

	t.Run("a hook leaves a process behind", func(t *testing.T) {
		r := newUpdate(t)
		require.NoError(t, FastForward(ctx, failAfterwards("merge"), r.dir, "update"))
		assert.Equal(t, r.git("rev-parse", "update"), r.head())
	})

	t.Run("the cause is reported", func(t *testing.T) {
		r := newUpdate(t)
		err := FastForward(ctx, failCommand("merge"), r.dir, "update")
		require.EqualError(t, err, "fatal: scripted")
	})
}

func TestSwitchToCommit(t *testing.T) {
	ctx := context.Background()

	t.Run("detaches although another worktree has the branch", func(t *testing.T) {
		r := newRepo(t)
		commit := r.head()
		r.git("switch", "--quiet", "--create", "feature")
		r.commit("feature.txt", "feature\n")
		r.git("worktree", "add", "--quiet", filepath.Join(t.TempDir(), "worktree"), "main")

		require.NoError(t, SwitchToCommit(ctx, shell, r.dir, commit))
		assert.Equal(t, Position{Commit: commit}, PositionOf(r.status()))
	})

	t.Run("refuses to overwrite an ignored file", func(t *testing.T) {
		r := newRepo(t)
		r.commitOn("tracks-env", ".env", "theirs\n")
		r.ignore(".env")
		r.write(".env", "mine\n")

		require.Error(t, SwitchToCommit(ctx, shell, r.dir, r.git("rev-parse", "tracks-env")))
		assert.Equal(t, "main", r.branch())
		assert.Equal(t, "mine\n", r.read(".env"))
	})
}

func TestReturnTriesAgain(t *testing.T) {
	r := newRepo(t)
	r.commitOn("feature", "feature.txt", "feature\n")
	switches := 0
	ex := &interceptor{Executor: shell, answer: func(_ int, args []string) *executor.Result {
		if args[0] == "switch" {
			switches++
			if switches == 1 {
				return &executor.Result{ExitCode: 128, Stderr: "fatal: index.lock exists"}
			}
		}
		return nil
	}}

	require.NoError(t, Return(context.Background(), ex, r.dir, Position{Branch: "feature"}))
	assert.Equal(t, "feature", r.branch())
}
