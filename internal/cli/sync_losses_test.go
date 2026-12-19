package cli

import (
	"context"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"testing"

	"github.com/daFish/gogo-meta/internal/executor"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// unstartableExecutor makes the calls it selects fail to start, as they do when
// the machine is out of processes. It goes through the real executor: no process
// can start in a directory that does not exist.
type unstartableExecutor struct {
	executor.Executor
	fails func(args []string) bool
	hit   int
}

func (u *unstartableExecutor) ExecuteArgs(ctx context.Context, name string, args []string, opts executor.Options) (*executor.Result, error) {
	if u.fails(args) {
		u.hit++
		opts.Cwd = filepath.Join(opts.Cwd, "does", "not", "exist")
	}
	return u.Executor.ExecuteArgs(ctx, name, args, opts)
}

// usualUmask makes new files readable for everybody, whatever the machine does.
func usualUmask(t *testing.T) {
	t.Helper()
	old := syscall.Umask(0o022)
	t.Cleanup(func() { syscall.Umask(old) })
}

func (p *syncProject) chmod(name string, mode fs.FileMode) {
	p.t.Helper()
	require.NoError(p.t, os.Chmod(filepath.Join(p.dir, name), mode))
}

func (p *syncProject) mode(name string) fs.FileMode {
	p.t.Helper()
	info, err := os.Stat(filepath.Join(p.dir, name))
	require.NoError(p.t, err)
	return info.Mode().Perm()
}

func TestSyncLeavesARepositoryInThePlaceOfATrackedFileAlone(t *testing.T) {
	for name, tt := range map[string]struct {
		symlink    bool
		repository string
	}{
		"of a file":             {repository: "lib"},
		"of a symlink":          {symlink: true, repository: "lib"},
		"of a file, but deeper": {repository: "lib/deeper/repo"},
	} {
		t.Run(name, func(t *testing.T) {
			w := newSyncWorkspace(t)
			api := w.addProject("api")
			api.startFeature()
			lib := filepath.Join(api.dir, "lib")
			if tt.symlink {
				require.NoError(t, os.Symlink("shared.txt", lib))
				api.git("add", "lib")
				api.git("commit", "-q", "-m", "lib")
			} else {
				api.commit(map[string]string{"lib": "lib\n"})
			}
			require.NoError(t, os.Remove(lib))
			nested := filepath.Join(api.dir, tt.repository)
			require.NoError(t, os.MkdirAll(nested, 0o755))
			git(t, nested, "init", "-q", "--template=")
			commitFiles(t, nested, map[string]string{"work.txt": "unpushed\n"})
			work := git(t, nested, "rev-parse", "HEAD")
			api.push(map[string]string{"new.txt": "new\n"})

			code, out := w.sync()

			assert.Equal(t, 1, code)
			assert.Contains(t, messageOf(t, out, "api"), "stashing would delete the repository "+tt.repository+",")
			assert.Equal(t, work, git(t, nested, "rev-parse", "HEAD"))
			assert.Empty(t, api.stashes())
		})
	}
}

func TestSyncKeepsTheStashWhenADeletionIsNotBack(t *testing.T) {
	w := newSyncWorkspace(t)
	api := w.addProject("api")
	require.NoError(t, os.Remove(filepath.Join(api.dir, "other.txt")))
	api.push(map[string]string{"new.txt": "new\n"})
	lock := filepath.Join(api.dir, ".git", "index.lock")
	api.hook("post-merge", `: > "`+lock+`"`) // another git process, from here on

	code, out := w.sync()

	assert.Equal(t, 1, code)
	assert.Contains(t, messageOf(t, out, "api"), "local changes not restored")
	assert.Equal(t, `clear up what stopped git, then run "git stash pop --index" to get your local changes back`, nextStepOf(t, out, "api"))

	// The printed next step has to work as it is.
	require.NoError(t, os.Remove(lock))
	api.git("stash", "pop", "--index")
	assert.Equal(t, " D other.txt", api.status())
}

func TestSyncDoesNotRebaseOverHiddenChanges(t *testing.T) {
	w := newSyncWorkspace(t)
	api := w.addProject("api")
	api.startFeature()
	feature := api.commitOf("feature/x")
	api.git("update-index", "--assume-unchanged", "other.txt")
	api.write("other.txt", "my own\n")
	require.Empty(t, api.status())
	api.push(map[string]string{"new.txt": "new\n"})
	api.git("config", "commit.gpgSign", "true")
	api.git("config", "gpg.program", "false")

	code, out := w.sync("--rebase")

	assert.Equal(t, 0, code)
	assert.Equal(t, "main updated (1 commit(s)), back on feature/x, not rebased (undoing it would discard the changes to other.txt, which --assume-unchanged hides)", messageOf(t, out, "api"))
	assert.Equal(t, "my own\n", api.read("other.txt"))
	assert.Equal(t, feature, api.commitOf("feature/x"))
}

// The file is ignored on the branch but not on main, and git refuses to
// overwrite it even though it is the same.
func TestSyncKeepsAFileThatIsTheSameAsInTheUpdate(t *testing.T) {
	w := newSyncWorkspace(t)
	api := w.addProject("api")
	api.startFeature()
	api.commit(map[string]string{".gitignore": "gen.lock\n"})
	api.write("gen.lock", "generated\n")
	api.push(map[string]string{"gen.lock": "generated\n", "shared.txt": "theirs\n"})

	code, out := w.sync()

	assert.Equal(t, 1, code)
	assert.Contains(t, messageOf(t, out, "api"), "main not updated: fast-forward refused")
	assert.Equal(t, "feature/x", api.head())
	assert.Equal(t, "generated\n", api.read("gen.lock"))
	assert.Empty(t, api.status())
}

func TestSyncDoesNotRebaseAMergeThatDroppedSomething(t *testing.T) {
	for name, merge := range map[string]func(api *syncProject){
		"a file removed in the merge": func(api *syncProject) {
			api.git("merge", "-q", "--no-commit", "--no-ff", "origin/main")
			api.git("rm", "-q", "-f", "unwanted.txt")
			api.git("commit", "-q", "-m", "merge without unwanted.txt")
		},
		"a merge that kept one side": func(api *syncProject) {
			api.git("merge", "-q", "-s", "ours", "-m", "ours", "origin/main")
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newSyncWorkspace(t)
			api := w.addProject("api")
			api.startFeature()
			api.push(map[string]string{"unwanted.txt": "unwanted\n"})
			api.git("fetch", "-q")
			merge(api)
			api.push(map[string]string{"new.txt": "new\n"})

			code, out := w.sync("--rebase")

			assert.Equal(t, 0, code)
			assert.Contains(t, messageOf(t, out, "api"), "back on feature/x, not rebased (a merge commit on it has changes of its own")
			assert.NoFileExists(t, filepath.Join(api.dir, "unwanted.txt"))
		})
	}
}

func TestSyncWorktreeOfABareClone(t *testing.T) {
	w := newSyncWorkspace(t)
	api := w.addOrigin("api", "main")
	bare := filepath.Join(w.origins, "layout", ".bare")
	git(t, w.origins, "clone", "-q", "--template=", "--bare", api.origin, bare)
	git(t, bare, "config", "remote.origin.fetch", "+refs/heads/*:refs/remotes/origin/*")
	git(t, bare, "fetch", "-q", "origin")
	git(t, bare, "worktree", "add", "-q", "-b", "feature/x", api.dir, "main")
	api.makeDirty()
	api.push(map[string]string{"new.txt": "new\n"})

	code, out := w.sync()

	assert.Equal(t, 0, code)
	assert.Equal(t, "main updated (1 commit(s)), back on feature/x, local changes restored", messageOf(t, out, "api"))
	assert.Equal(t, api.originTip(), api.commitOf("main"))
	api.assertDirtyAsBefore()
}

func TestSyncNamesPrivateFilesThatStayInTheStash(t *testing.T) {
	usualUmask(t)
	w := newSyncWorkspace(t)
	api := w.addProject("api")
	api.git("switch", "-q", "-c", "feature/x")
	api.commit(map[string]string{"shared.txt": "ours\n"})
	require.NoError(t, os.Mkdir(filepath.Join(api.dir, "my secrets"), 0o700))
	api.write("my secrets/token", "token\n")
	api.write("key.pem", "key\n")
	api.chmod("key.pem", 0o600)
	api.push(map[string]string{"shared.txt": "theirs\n"})

	_, out := w.sync("--rebase")

	step := nextStepOf(t, out, "api")
	assert.Equal(t, `resolve the conflicts and run "git rebase --continue", then "git stash pop --index" to get your local changes back and, because git makes your private files readable for everybody, "chmod 600 key.pem", "chmod 700 'my secrets'"`, step)

	// The printed next step has to work as it is.
	api.write("shared.txt", "resolved\n")
	api.git("add", "shared.txt")
	api.git("-c", "core.editor=true", "rebase", "--continue")
	api.git("stash", "pop", "--index")
	for _, command := range regexp.MustCompile(`"(chmod [^"]*)"`).FindAllStringSubmatch(step, -1) {
		api.shell(command[1])
	}
	assert.Equal(t, fs.FileMode(0o600), api.mode("key.pem"))
	assert.Equal(t, fs.FileMode(0o700), api.mode("my secrets"))
}

// shell runs a command the way somebody who pastes it does.
func (p *syncProject) shell(command string) {
	p.t.Helper()
	cmd := exec.Command("sh", "-c", command)
	cmd.Dir = p.dir
	out, err := cmd.CombinedOutput()
	require.NoError(p.t, err, "%s:\n%s", command, out)
}

func TestSyncKeepsThePermissionsOfPrivatePaths(t *testing.T) {
	usualUmask(t)
	w := newSyncWorkspace(t)
	api := w.addProject("api")
	require.NoError(t, os.MkdirAll(filepath.Join(api.dir, "secrets", "public"), 0o755))
	api.write("secrets/public/key", "key\n")
	api.chmod("secrets", 0o700)
	api.write(" id_rsa", "key\n")
	api.chmod(" id_rsa", 0o600)
	api.push(map[string]string{"new.txt": "new\n"})

	code, _ := w.sync()

	assert.Equal(t, 0, code)
	assert.Equal(t, fs.FileMode(0o700), api.mode("secrets"))
	assert.Equal(t, fs.FileMode(0o755), api.mode("secrets/public"))
	assert.Equal(t, fs.FileMode(0o600), api.mode(" id_rsa"), "the name starts with a space")
}

func TestSyncNeverPopsTheStashOfSomebodyElse(t *testing.T) {
	w := newSyncWorkspace(t)
	api := w.addProject("api")
	other := filepath.Join(w.origins, "other-worktree")
	api.git("worktree", "add", "-q", "-b", "elsewhere", other)
	api.write("shared.txt", "mine\n")
	require.NoError(t, os.WriteFile(filepath.Join(other, "other.txt"), []byte("somebody else's\n"), 0o644))
	api.push(map[string]string{"new.txt": "new\n"})

	// Another git process holds the index during the first attempt. Before the
	// second one, somebody stashes in the other worktree.
	lock := filepath.Join(api.dir, ".git", "index.lock")
	pops := 0
	isPop := func(args []string) bool { return len(args) > 1 && args[0] == "stash" && args[1] == "pop" }
	w.ex = &hookedExecutor{
		Executor: newShellExecutor(),
		before: func(_ string, args []string) {
			if !isPop(args) {
				return
			}
			pops++
			if pops == 1 {
				require.NoError(t, os.WriteFile(lock, nil, 0o644))
			}
		},
		after: func(_ string, args []string) {
			if isPop(args) && pops == 1 {
				require.NoError(t, os.Remove(lock))
				git(t, other, "stash", "push", "-q", "-m", "somebody else")
			}
		},
	}

	code, _ := w.sync()

	assert.Equal(t, 0, code)
	assert.Equal(t, 2, pops)
	assert.Equal(t, []string{"On elsewhere: somebody else"}, api.stashes())
	assert.Equal(t, "mine\n", api.read("shared.txt"))
	assert.Equal(t, "other\n", api.read("other.txt"))
}

func TestSyncDoesNotTakeAFailedStartForAnAnswer(t *testing.T) {
	t.Run("whether anything was stashed", func(t *testing.T) {
		w := newSyncWorkspace(t)
		api := w.addProject("api")
		api.startFeature()
		api.makeDirty()
		api.push(map[string]string{"new.txt": "new\n"})
		pushed := false
		ex := &unstartableExecutor{Executor: newShellExecutor()}
		ex.fails = func(args []string) bool {
			if args[0] == "stash" && args[1] == "push" {
				pushed = true
				return false
			}
			return pushed && ex.hit == 0
		}
		w.ex = ex

		code, out := w.sync()

		assert.Equal(t, 1, code)
		assert.Equal(t, 1, ex.hit)
		assert.Contains(t, messageOf(t, out, "api"), "stash failed: "+executor.ErrNotStarted.Error())
		assert.Contains(t, nextStepOf(t, out, "api"), `run "git stash pop --index"`)
		assert.Equal(t, "feature/x", api.head())
		api.git("stash", "pop", "--index")
		api.assertDirtyAsBefore()
	})

	t.Run("whether the entry has untracked files", func(t *testing.T) {
		w := newSyncWorkspace(t)
		api := w.addProject("api")
		api.write("notes.txt", "mine\n")
		api.push(map[string]string{"notes.txt": "theirs\n"})
		ex := &unstartableExecutor{Executor: newShellExecutor()}
		ex.fails = func(args []string) bool {
			return args[0] == "rev-parse" && strings.HasSuffix(args[len(args)-1], "^3^{commit}")
		}
		w.ex = ex

		code, _ := w.sync()

		assert.Equal(t, 1, code)
		assert.Equal(t, 1, ex.hit)
		require.Len(t, api.stashes(), 1)
		assert.Equal(t, "mine", api.git("show", "stash@{0}^3:notes.txt"))
	})
}

// The post-checkout hook makes git report a failure although the switch is
// complete, and then git status does not work either.
func TestSyncNeverAppliesChangesToTheWrongBranch(t *testing.T) {
	for name, tt := range map[string]struct {
		failures int
		code     int
		message  string
	}{
		"git status fails once":       {1, 0, `^main updated \(1 commit\(s\)\), back on feature/x, local changes restored$`},
		"git status fails repeatedly": {3, 1, `^cannot switch to main: .*, local changes restored$`},
	} {
		t.Run(name, func(t *testing.T) {
			w := newSyncWorkspace(t)
			api := w.addProject("api")
			api.startFeature()
			api.makeDirty()
			api.push(map[string]string{"new.txt": "new\n"})
			api.hook("post-checkout", "exit 1")
			switched := false
			ex := &unstartableExecutor{Executor: newShellExecutor()}
			ex.fails = func(args []string) bool {
				switched = switched || args[0] == "switch"
				return switched && args[0] == "status" && ex.hit < tt.failures
			}
			w.ex = ex

			code, out := w.sync()

			assert.Equal(t, tt.code, code)
			assert.Equal(t, tt.failures, ex.hit)
			assert.Regexp(t, tt.message, messageOf(t, out, "api"))
			assert.Equal(t, "feature/x", api.head())
			api.assertDirtyAsBefore()
			assert.Empty(t, api.stashes())
		})
	}
}

func TestSyncNextStepQuotesTheBranch(t *testing.T) {
	for _, branch := range []string{"fix(api)", "x;id>pwned", "it's"} {
		t.Run(branch, func(t *testing.T) {
			w := newSyncWorkspace(t)
			api := w.addProject("api")
			api.git("switch", "-q", "-c", branch)
			api.commit(map[string]string{"feature.txt": "feature\n"})
			api.push(map[string]string{"new.txt": "new\n"})
			api.hook("post-merge", "echo generated > feature.txt")

			_, out := w.sync()

			// The printed next step has to work as it is.
			step := regexp.MustCompile(`run "(.*)"$`).FindStringSubmatch(nextStepOf(t, out, "api"))
			require.Len(t, step, 2)
			require.NoError(t, os.Remove(filepath.Join(api.dir, "feature.txt")))
			api.shell(step[1])
			assert.NoFileExists(t, filepath.Join(api.dir, "pwned"))
			assert.Equal(t, branch, api.git("branch", "--show-current"))
		})
	}
}

func TestShellQuote(t *testing.T) {
	for word, want := range map[string]string{
		"feature/x":  "feature/x",
		"a b":        "'a b'",
		"it's":       `'it'\''s'`,
		"$(id)":      "'$(id)'",
		"größe-1.0":  "größe-1.0",
		"":           "''",
		"~user":      "'~user'",
		"x\nsecond":  "'x\nsecond'",
		"user@x+y=z": "user@x+y=z",
	} {
		assert.Equal(t, want, shellQuote(word))
	}
}
