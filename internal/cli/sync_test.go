package cli

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/daFish/gogo-meta/internal/config"
	"github.com/daFish/gogo-meta/internal/executor"
	"github.com/daFish/gogo-meta/internal/gitwork"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// syncWorkspace is a gogo workspace of real git repositories. Their origins
// live outside of it, so that no search for checkouts finds them.
type syncWorkspace struct {
	t        *testing.T
	metaDir  string
	origins  string
	projects map[string]string // path -> URL
	ex       executor.Executor
	out      *bytes.Buffer
}

// syncProject is one project of a syncWorkspace.
type syncProject struct {
	t      *testing.T
	dir    string
	origin string // bare repository
	peer   string // working tree for the commits made on origin
}

func newSyncWorkspace(t *testing.T) *syncWorkspace {
	t.Helper()
	isolateGit(t)
	config.SetOverlayFiles(nil)
	w := &syncWorkspace{
		t:        t,
		metaDir:  t.TempDir(),
		origins:  t.TempDir(),
		projects: map[string]string{},
		ex:       newShellExecutor(),
		out:      captureOutput(t),
	}
	require.NoError(t, os.MkdirAll(filepath.Join(w.metaDir, ".git", "info"), 0o755))
	w.configure(`{}`)
	return w
}

// isolateGit keeps the git configuration of the machine out of the test.
func isolateGit(t *testing.T) {
	t.Helper()
	gitConfig := filepath.Join(t.TempDir(), "gitconfig")
	require.NoError(t, os.WriteFile(gitConfig, []byte("[maintenance]\n\tauto = false\n"), 0o644))
	t.Setenv("GIT_CONFIG_GLOBAL", gitConfig)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	for _, role := range []string{"AUTHOR", "COMMITTER"} {
		t.Setenv("GIT_"+role+"_NAME", "Test")
		t.Setenv("GIT_"+role+"_EMAIL", "test@example.com")
	}
}

// configure writes the .gogo of the workspace with the given sync block.
func (w *syncWorkspace) configure(syncBlock string) {
	w.t.Helper()
	entries := make([]string, 0, len(w.projects))
	for _, path := range slices.Sorted(maps.Keys(w.projects)) {
		entries = append(entries, fmt.Sprintf("%q:%q", path, w.projects[path]))
	}
	writeGogo(w.t, w.metaDir, fmt.Sprintf(`{"projects":{%s},"sync":%s}`, strings.Join(entries, ","), syncBlock))
}

// addOrigin creates the origin of a project, with one commit on its default
// branch, and adds the project to the config without cloning it.
func (w *syncWorkspace) addOrigin(path, defaultBranch string) *syncProject {
	w.t.Helper()
	name := strings.ReplaceAll(path, "/", "-")
	p := &syncProject{
		t:      w.t,
		dir:    repoDir(w.metaDir, path),
		origin: filepath.Join(w.origins, name+".git"),
		peer:   filepath.Join(w.origins, name+"-peer"),
	}
	git(w.t, w.origins, "init", "-q", "--template=", "--bare", "-b", defaultBranch, p.origin)
	require.NoError(w.t, os.Mkdir(p.peer, 0o755))
	p.push(map[string]string{"shared.txt": "shared\n", "other.txt": "other\n"})

	w.projects[path] = p.origin
	w.configure(`{}`)
	return p
}

// addProject is addOrigin plus a clone at the configured path.
func (w *syncWorkspace) addProject(path string) *syncProject {
	w.t.Helper()
	p := w.addOrigin(path, "main")
	git(w.t, w.metaDir, "clone", "-q", "--template=", p.origin, p.dir)
	return p
}

// run does what `gogo sync <args>` does up to the point where the process
// exits, and returns the exit code and what was printed.
func (w *syncWorkspace) run(ctx context.Context, args ...string) (code int, out string) {
	w.t.Helper()
	cmd := newSyncCmd()
	require.NoError(w.t, cmd.ParseFlags(args))
	opts, err := readSyncOptions(cmd)
	require.NoError(w.t, err)

	w.out.Reset()
	code, err = runSync(ctx, w.ex, w.metaDir, opts)
	require.NoError(w.t, err)
	return code, ansiColors.ReplaceAllString(w.out.String(), "")
}

func (w *syncWorkspace) sync(args ...string) (code int, out string) {
	w.t.Helper()
	return w.run(context.Background(), args...)
}

var ansiColors = regexp.MustCompile(`\x1b\[[0-9;]*m`)

// messageOf returns what was reported about a project, and checks that it was
// reported exactly once.
func messageOf(t *testing.T, out, path string) string {
	t.Helper()
	lines := regexp.MustCompile(`(?m)^[✓✗⚠] `+regexp.QuoteMeta(path)+` (.*)$`).FindAllStringSubmatch(out, -1)
	require.Len(t, lines, 1, "%s must be reported exactly once in:\n%s", path, out)
	return lines[0][1]
}

// nextStepOf returns the next step printed for a project after the summary, or
// an empty string.
func nextStepOf(t *testing.T, out, path string) string {
	t.Helper()
	_, afterSummary, found := strings.Cut(out, " failed\n")
	if !found {
		assert.NotContains(t, out, "⚠ "+path+": ")
		return ""
	}
	lines := regexp.MustCompile(`(?m)^⚠ `+regexp.QuoteMeta(path)+`: (.*)$`).FindAllStringSubmatch(afterSummary, -1)
	if len(lines) == 0 {
		return ""
	}
	require.Len(t, lines, 1)
	return lines[0][1]
}

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := tryGit(dir, args...)
	require.NoError(t, err, "git %s in %s:\n%s", strings.Join(args, " "), dir, out)
	return out
}

func tryGit(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	return strings.TrimRight(string(out), "\n"), err
}

func (p *syncProject) git(args ...string) string {
	p.t.Helper()
	return git(p.t, p.dir, args...)
}

// latestStashID is the id of the latest stash entry as next steps spell it.
func (p *syncProject) latestStashID() string {
	p.t.Helper()
	id, err := gitwork.ShortID(context.Background(), executor.NewShellExecutor(), p.dir, p.git("rev-parse", "stash@{0}"))
	require.NoError(p.t, err)
	return id
}

// push adds a commit with the given files to the default branch of origin, as
// if somebody else had pushed it.
func (p *syncProject) push(files map[string]string) {
	p.t.Helper()
	commitFiles(p.t, p.peer, files, "--git-dir="+p.origin, "--work-tree="+p.peer)
}

// commit adds a commit with the given files to the current branch.
func (p *syncProject) commit(files map[string]string) {
	p.t.Helper()
	commitFiles(p.t, p.dir, files)
}

func commitFiles(t *testing.T, dir string, files map[string]string, gitOptions ...string) {
	t.Helper()
	names := slices.Sorted(maps.Keys(files))
	for _, name := range names {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(files[name]), 0o644))
	}
	git(t, dir, slices.Concat(gitOptions, []string{"add", "--force", "--"}, names)...)
	git(t, dir, slices.Concat(gitOptions, []string{"commit", "-q", "-m", "change " + strings.Join(names, " ")})...)
}

func (p *syncProject) write(name, content string) {
	p.t.Helper()
	require.NoError(p.t, os.WriteFile(filepath.Join(p.dir, name), []byte(content), 0o644))
}

func (p *syncProject) read(name string) string {
	p.t.Helper()
	content, err := os.ReadFile(filepath.Join(p.dir, name))
	require.NoError(p.t, err)
	return string(content)
}

// ignore ignores a file without a change to the working copy.
func (p *syncProject) ignore(name string) {
	p.t.Helper()
	info := filepath.Join(p.dir, ".git", "info")
	require.NoError(p.t, os.MkdirAll(info, 0o755))
	require.NoError(p.t, os.WriteFile(filepath.Join(info, "exclude"), []byte(name+"\n"), 0o644))
}

func (p *syncProject) hook(name, script string) {
	p.t.Helper()
	hooks := filepath.Join(p.dir, ".git", "hooks")
	require.NoError(p.t, os.MkdirAll(hooks, 0o755))
	require.NoError(p.t, os.WriteFile(filepath.Join(hooks, name), []byte("#!/bin/sh\n"+script+"\n"), 0o755))
}

// head is the current branch, or "HEAD" when it is detached.
func (p *syncProject) head() string {
	p.t.Helper()
	return p.git("rev-parse", "--abbrev-ref", "HEAD")
}

func (p *syncProject) commitOf(ref string) string {
	p.t.Helper()
	return p.git("rev-parse", "--verify", ref)
}

func (p *syncProject) originTip() string {
	p.t.Helper()
	return git(p.t, p.origin, "rev-parse", "HEAD")
}

func (p *syncProject) status() string {
	p.t.Helper()
	return p.git("status", "--porcelain")
}

func (p *syncProject) stashes() []string {
	p.t.Helper()
	list := p.git("stash", "list", "--format=%gs")
	if list == "" {
		return []string{}
	}
	return strings.Split(list, "\n")
}

const olderStash = "On main: older work"

// stashOlderWork leaves a stash entry of the user's own, which no run may touch.
func (p *syncProject) stashOlderWork() {
	p.t.Helper()
	p.write("older.txt", "older\n")
	p.git("stash", "push", "-q", "--include-untracked", "-m", "older work")
	require.Equal(p.t, []string{olderStash}, p.stashes())
}

// startFeature creates feature/x with one commit of its own.
func (p *syncProject) startFeature() {
	p.t.Helper()
	p.git("switch", "-q", "-c", "feature/x")
	p.commit(map[string]string{"feature.txt": "feature\n"})
}

// makeDirty leaves one staged, one unstaged and one untracked change.
func (p *syncProject) makeDirty() {
	p.t.Helper()
	p.write("staged.txt", "staged\n")
	p.git("add", "staged.txt")
	p.write("shared.txt", "shared\nunstaged\n")
	p.write("untracked.txt", "untracked\n")
}

const dirtyStatus = " M shared.txt\nA  staged.txt\n?? untracked.txt"

func (p *syncProject) assertDirtyAsBefore() {
	p.t.Helper()
	assert.Equal(p.t, dirtyStatus, p.status(), "the same changes are staged, unstaged and untracked as before")
	assert.Equal(p.t, "staged\n", p.read("staged.txt"))
	assert.Equal(p.t, "shared\nunstaged\n", p.read("shared.txt"))
	assert.Equal(p.t, "untracked\n", p.read("untracked.txt"))
}

// snapshot captures everything a run could change in a project: refs, HEAD,
// stash, index and files.
func (p *syncProject) snapshot() map[string]string {
	p.t.Helper()
	head, _ := tryGit(p.dir, "symbolic-ref", "-q", "HEAD")
	state := map[string]string{
		"HEAD":   head,
		"refs":   p.git("for-each-ref", "--format=%(refname) %(objectname) %(symref)"),
		"stash":  p.git("stash", "list", "--format=%H %gs"),
		"index":  p.git("ls-files", "--stage"),
		"status": p.status(),
	}
	files := os.DirFS(p.dir)
	require.NoError(p.t, fs.WalkDir(files, ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			if entry.Name() == ".git" {
				return fs.SkipDir
			}
			return nil
		}
		content, err := fs.ReadFile(files, path)
		state["file "+path] = string(content)
		return err
	}))
	return state
}

// hookedExecutor runs everything for real and calls its hooks around each git
// command. Either hook may be nil.
type hookedExecutor struct {
	executor.Executor
	before, after func(dir string, args []string)
}

func (h *hookedExecutor) ExecuteArgs(ctx context.Context, name string, args []string, opts executor.Options) (*executor.Result, error) {
	if h.before != nil {
		h.before(opts.Cwd, args)
	}
	result, err := h.Executor.ExecuteArgs(ctx, name, args, opts)
	if h.after != nil {
		h.after(opts.Cwd, args)
	}
	return result, err
}

// recordGit returns the git subcommands that were run in any project.
func (w *syncWorkspace) recordGit() func() []string {
	var mu sync.Mutex
	var subcommands []string
	w.ex = &hookedExecutor{Executor: newShellExecutor(), before: func(_ string, args []string) {
		mu.Lock()
		defer mu.Unlock()
		subcommands = append(subcommands, args[0])
	}}
	return func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(subcommands)
	}
}

func assertNothingMutated(t *testing.T, subcommands []string) {
	t.Helper()
	for _, mutating := range []string{"stash", "switch", "merge", "rebase"} {
		assert.NotContains(t, subcommands, mutating)
	}
}

func TestSyncUpdatesTheDefaultBranchAndRestoresTheWork(t *testing.T) {
	w := newSyncWorkspace(t)
	api := w.addProject("libs/api")
	api.stashOlderWork()
	api.startFeature()
	api.makeDirty()
	feature := api.commitOf("feature/x")
	api.push(map[string]string{"one.txt": "1\n"})
	api.push(map[string]string{"two.txt": "2\n"})

	code, out := w.sync()

	assert.Equal(t, 0, code)
	assert.Equal(t, "main updated (2 commit(s)), back on feature/x, local changes restored", messageOf(t, out, "libs/api"))
	assert.Empty(t, nextStepOf(t, out, "libs/api"))
	assert.Equal(t, "feature/x", api.head())
	assert.Equal(t, api.originTip(), api.commitOf("main"))
	assert.Equal(t, feature, api.commitOf("feature/x"), "the working branch is not rewritten by default")
	api.assertDirtyAsBefore()
	assert.Equal(t, []string{olderStash}, api.stashes())
}

func TestSyncUpdatesFromEveryStartingPoint(t *testing.T) {
	tests := []struct {
		name    string
		prepare func(p *syncProject)
		message string
		head    string
	}{
		{
			name:    "default branch, clean",
			prepare: func(*syncProject) {},
			message: "main updated (1 commit(s))",
			head:    "main",
		},
		{
			name:    "default branch, dirty",
			prepare: (*syncProject).makeDirty,
			message: "main updated (1 commit(s)), local changes restored",
			head:    "main",
		},
		{
			name:    "another branch, clean",
			prepare: (*syncProject).startFeature,
			message: "main updated (1 commit(s)), back on feature/x",
			head:    "feature/x",
		},
		{
			name: "no local default branch",
			prepare: func(p *syncProject) {
				p.startFeature()
				p.git("branch", "-q", "-D", "main")
				p.makeDirty()
			},
			message: "main created, back on feature/x, local changes restored",
			head:    "feature/x",
		},
		{
			name: "failing post-checkout hook",
			prepare: func(p *syncProject) {
				p.startFeature()
				p.makeDirty()
				p.hook("post-checkout", "exit 1")
			},
			message: "main updated (1 commit(s)), back on feature/x, local changes restored",
			head:    "feature/x",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := newSyncWorkspace(t)
			api := w.addProject("api")
			api.stashOlderWork()
			tt.prepare(api)
			before := api.snapshot()
			api.push(map[string]string{"new.txt": "new\n"})

			code, out := w.sync()

			assert.Equal(t, 0, code)
			assert.Equal(t, tt.message, messageOf(t, out, "api"))
			assert.Equal(t, tt.head, api.head())
			assert.Equal(t, api.originTip(), api.commitOf("main"))
			assert.Equal(t, "origin/main", api.git("rev-parse", "--abbrev-ref", "main@{upstream}"))
			assert.Equal(t, before["status"], api.status())
			assert.Equal(t, []string{olderStash}, api.stashes())
		})
	}
}

func TestSyncReturnsToADetachedHead(t *testing.T) {
	w := newSyncWorkspace(t)
	api := w.addProject("api")
	api.startFeature()
	api.git("switch", "-q", "--detach")
	api.makeDirty()
	commit := api.commitOf("HEAD")
	api.push(map[string]string{"new.txt": "new\n"})

	code, out := w.sync("--rebase")

	assert.Equal(t, 0, code)
	assert.Equal(t, "main updated (1 commit(s)), back on commit "+commit[:7]+", local changes restored", messageOf(t, out, "api"))
	assert.Equal(t, "HEAD", api.head())
	assert.Equal(t, commit, api.commitOf("HEAD"), "a detached HEAD is never rebased")
	assert.Equal(t, api.originTip(), api.commitOf("main"))
	api.assertDirtyAsBefore()
}

func TestSyncFollowsWhateverOriginCallsItsDefaultBranch(t *testing.T) {
	w := newSyncWorkspace(t)
	api := w.addOrigin("api", "trunk")
	git(t, w.metaDir, "clone", "-q", "--template=", api.origin, api.dir)
	api.git("switch", "-q", "-c", "main")
	main := api.commitOf("main")
	api.push(map[string]string{"new.txt": "new\n"})

	code, out := w.sync()

	assert.Equal(t, 0, code)
	assert.Equal(t, "trunk updated (1 commit(s)), back on main", messageOf(t, out, "api"))
	assert.Equal(t, api.originTip(), api.commitOf("trunk"))
	assert.Equal(t, main, api.commitOf("main"))
}

func TestSyncLeavesAProjectWithNothingToUpdateAlone(t *testing.T) {
	tests := []struct {
		name    string
		prepare func(p *syncProject)
		args    []string
		message string
	}{
		{name: "default branch", prepare: (*syncProject).makeDirty, message: "main up to date"},
		{
			name: "another branch",
			prepare: func(p *syncProject) {
				p.startFeature()
				p.makeDirty()
			},
			message: "main up to date, on feature/x",
		},
		{
			name:    "unpushed commits",
			prepare: func(p *syncProject) { p.commit(map[string]string{"mine.txt": "mine\n"}) },
			message: "main up to date (ahead 1, not pushed)",
		},
		{
			name: "unpushed commits, on another branch",
			prepare: func(p *syncProject) {
				p.commit(map[string]string{"mine.txt": "mine\n"})
				p.startFeature()
			},
			args:    []string{"--rebase"},
			message: "main up to date (ahead 1, not pushed), on feature/x",
		},
		{
			name: "rebase on, branch already contains the default branch",
			prepare: func(p *syncProject) {
				p.startFeature()
				p.makeDirty()
			},
			args:    []string{"--rebase"},
			message: "main up to date, on feature/x",
		},
		{
			name: "rebase on, no shared history",
			prepare: func(p *syncProject) {
				p.git("switch", "-q", "--orphan", "gh-pages")
				p.commit(map[string]string{"index.html": "page\n"})
			},
			args:    []string{"--rebase"},
			message: "main up to date, on gh-pages, not rebased (no history in common with main)",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := newSyncWorkspace(t)
			api := w.addProject("api")
			api.stashOlderWork()
			tt.prepare(api)
			before := api.snapshot()
			subcommands := w.recordGit()

			code, out := w.sync(tt.args...)

			assert.Equal(t, 0, code)
			assert.Equal(t, tt.message, messageOf(t, out, "api"))
			assert.Equal(t, before, api.snapshot())
			assertNothingMutated(t, subcommands())
		})
	}
}

func TestSyncDoesNotTouchUnfinishedWork(t *testing.T) {
	// Leaves feature/x with a commit that conflicts with one on main.
	conflictingBranches := func(p *syncProject) {
		p.git("switch", "-q", "-c", "feature/x")
		p.commit(map[string]string{"shared.txt": "feature\n"})
		p.git("switch", "-q", "main")
		p.commit(map[string]string{"shared.txt": "main\n"})
	}
	tests := []struct {
		name    string
		prepare func(t *testing.T, p *syncProject)
		message string
		marker  string // must still be in .git afterwards
	}{
		{
			name: "resolved but uncommitted merge",
			prepare: func(t *testing.T, p *syncProject) {
				conflictingBranches(p)
				_, err := tryGit(p.dir, "merge", "feature/x")
				require.Error(t, err)
				p.write("shared.txt", "resolved\n")
				p.git("add", "shared.txt")
			},
			message: "merge in progress — finish or abort it first",
			marker:  "MERGE_HEAD",
		},
		{
			name: "rebase",
			prepare: func(t *testing.T, p *syncProject) {
				conflictingBranches(p)
				_, err := tryGit(p.dir, "rebase", "feature/x")
				require.Error(t, err)
			},
			message: "rebase in progress — finish or abort it first",
			marker:  "rebase-merge",
		},
		{
			name: "cherry-pick",
			prepare: func(t *testing.T, p *syncProject) {
				conflictingBranches(p)
				_, err := tryGit(p.dir, "cherry-pick", "feature/x")
				require.Error(t, err)
			},
			message: "cherry-pick in progress — finish or abort it first",
			marker:  "CHERRY_PICK_HEAD",
		},
		{
			name:    "revert",
			prepare: func(_ *testing.T, p *syncProject) { p.git("revert", "--no-commit", "HEAD") },
			message: "revert in progress — finish or abort it first",
			marker:  "REVERT_HEAD",
		},
		{
			name:    "bisect",
			prepare: func(_ *testing.T, p *syncProject) { p.git("bisect", "start") },
			message: "bisect in progress — finish or abort it first",
			marker:  "BISECT_LOG",
		},
		{
			name: "conflicts of an earlier stash pop",
			prepare: func(t *testing.T, p *syncProject) {
				p.write("shared.txt", "mine\n")
				p.git("stash", "push", "-q")
				p.commit(map[string]string{"shared.txt": "theirs\n"})
				_, err := tryGit(p.dir, "stash", "pop")
				require.Error(t, err)
			},
			message: "unresolved conflicts — resolve them first",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := newSyncWorkspace(t)
			api := w.addProject("api")
			tt.prepare(t, api)
			api.push(map[string]string{"new.txt": "new\n"})
			before := api.snapshot()

			for _, args := range [][]string{{"--dry-run"}, nil} {
				code, out := w.sync(args...)

				assert.Equal(t, 1, code)
				assert.Equal(t, tt.message, messageOf(t, out, "api"))
			}
			assert.Equal(t, before, api.snapshot())
			if tt.marker != "" {
				_, err := os.Stat(filepath.Join(api.dir, ".git", tt.marker))
				assert.NoError(t, err, "git must still be in the middle of the operation")
			}
		})
	}
}

func TestSyncNoticesAMergeStartedDuringTheFetch(t *testing.T) {
	w := newSyncWorkspace(t)
	api := w.addProject("api")
	api.startFeature()
	api.git("switch", "-q", "main")
	api.push(map[string]string{"new.txt": "new\n"})
	w.ex = &hookedExecutor{Executor: newShellExecutor(), before: func(dir string, args []string) {
		if args[0] == "fetch" {
			git(t, dir, "merge", "-q", "--no-ff", "--no-commit", "feature/x")
		}
	}}

	code, out := w.sync()

	assert.Equal(t, 1, code)
	assert.Equal(t, "merge in progress — finish or abort it first", messageOf(t, out, "api"))
	assert.FileExists(t, filepath.Join(api.dir, ".git", "MERGE_HEAD"))
	assert.Empty(t, api.stashes())
}

func TestSyncFetchFailureLeavesTheProjectUntouched(t *testing.T) {
	w := newSyncWorkspace(t)
	api := w.addProject("api")
	api.startFeature()
	api.makeDirty()
	before := api.snapshot()
	require.NoError(t, os.RemoveAll(api.origin))

	code, out := w.sync()

	assert.Equal(t, 1, code)
	assert.Regexp(t, `^fetch failed: \S+`, messageOf(t, out, "api"))
	assert.Equal(t, before, api.snapshot())
}

func TestSyncLooksUpAnUnrecordedDefaultBranch(t *testing.T) {
	forgetDefaultBranch := func(p *syncProject) {
		p.git("remote", "set-head", "origin", "--delete")
		// Newer git versions record the branch again on every fetch.
		p.git("config", "remote.origin.followRemoteHEAD", "never")
	}

	t.Run("origin knows it", func(t *testing.T) {
		w := newSyncWorkspace(t)
		api := w.addProject("api")
		forgetDefaultBranch(api)
		api.startFeature()
		api.push(map[string]string{"new.txt": "new\n"})

		code, out := w.sync()

		assert.Equal(t, 0, code)
		assert.Equal(t, "main updated (1 commit(s)), back on feature/x", messageOf(t, out, "api"))
		assert.Equal(t, api.originTip(), api.commitOf("main"))
	})

	t.Run("origin does not know it", func(t *testing.T) {
		w := newSyncWorkspace(t)
		api := w.addProject("api")
		forgetDefaultBranch(api)
		git(t, api.origin, "symbolic-ref", "HEAD", "refs/heads/gone")
		api.makeDirty()
		before := api.snapshot()

		code, out := w.sync()

		assert.Equal(t, 1, code)
		assert.Equal(t, unknownDefaultBranchMsg, messageOf(t, out, "api"), "a branch called main is not taken for the default")
		assert.Equal(t, before, api.snapshot())
	})

	t.Run("the clone does not fetch it", func(t *testing.T) {
		w := newSyncWorkspace(t)
		api := w.addOrigin("api", "main")
		git(t, api.origin, "branch", "feature/x")
		git(t, w.metaDir, "clone", "-q", "--template=", "--single-branch", "--branch", "feature/x", api.origin, api.dir)

		code, out := w.sync()

		assert.Equal(t, 1, code)
		assert.Equal(t, `the default branch of origin, main, is not fetched by this clone — add it with "git remote set-branches --add origin <branch>"`, messageOf(t, out, "api"))

		// The advice has to work.
		api.git("remote", "set-branches", "--add", "origin", "main")
		code, out = w.sync()
		assert.Equal(t, 0, code)
		assert.Equal(t, "main created, back on feature/x", messageOf(t, out, "api"))
	})

	t.Run("origin has no commits", func(t *testing.T) {
		w := newSyncWorkspace(t)
		empty := filepath.Join(w.origins, "empty.git")
		git(t, w.origins, "init", "-q", "--bare", "-b", "main", empty)
		git(t, w.metaDir, "clone", "-q", empty, filepath.Join(w.metaDir, "api"))
		w.projects["api"] = empty
		w.configure(`{}`)

		code, out := w.sync()

		assert.Equal(t, 1, code)
		assert.Equal(t, noOriginBranchesMsg, messageOf(t, out, "api"))
	})

	t.Run("origin cannot be asked", func(t *testing.T) {
		w := newSyncWorkspace(t)
		api := w.addProject("api")
		forgetDefaultBranch(api)
		w.ex = &hookedExecutor{Executor: newShellExecutor(), after: func(_ string, args []string) {
			if args[0] == "fetch" {
				assert.NoError(t, os.Rename(api.origin, api.origin+".away"))
			}
		}}

		code, out := w.sync()

		assert.Equal(t, 1, code)
		message := messageOf(t, out, "api")
		assert.Regexp(t, `^cannot determine the default branch of origin: .+`, message)
		assert.NotContains(t, message, "set-head", "which would not help")
	})
}

func TestSyncBranchWithoutCommits(t *testing.T) {
	// An empty repository that knows its origin, with HEAD on branch.
	emptyProject := func(w *syncWorkspace, branch string) *syncProject {
		p := w.addOrigin("api", "main")
		git(t, w.metaDir, "init", "-q", "--template=", "-b", branch, p.dir)
		p.git("remote", "add", "origin", p.origin)
		p.git("fetch", "-q", "origin")
		p.git("remote", "set-head", "origin", "--auto")
		return p
	}

	t.Run("default branch is checked out", func(t *testing.T) {
		w := newSyncWorkspace(t)
		api := emptyProject(w, "main")
		api.write("staged.txt", "staged\n")
		api.git("add", "staged.txt")

		code, out := w.sync()

		assert.Equal(t, 0, code)
		assert.Equal(t, "main created", messageOf(t, out, "api"))
		assert.Equal(t, api.originTip(), api.commitOf("main"))
		assert.Equal(t, "shared\n", api.read("shared.txt"))
		assert.Equal(t, "A  staged.txt", api.status())
	})

	t.Run("an ignored file in the way is kept", func(t *testing.T) {
		w := newSyncWorkspace(t)
		api := emptyProject(w, "main")
		api.push(map[string]string{".env": "theirs\n"})
		api.ignore(".env")
		api.write(".env", "mine\n")

		code, out := w.sync()

		assert.Equal(t, 1, code)
		assert.Contains(t, messageOf(t, out, "api"), "cannot check out main")
		assert.Equal(t, "mine\n", api.read(".env"))
		_, err := tryGit(api.dir, "rev-parse", "--verify", "main")
		assert.Error(t, err, "main still has no commits")
	})

	t.Run("another branch is skipped", func(t *testing.T) {
		w := newSyncWorkspace(t)
		api := emptyProject(w, "feature/x")
		before := api.snapshot()

		code, out := w.sync()

		assert.Equal(t, 0, code)
		assert.Equal(t, "feature/x has no commits yet", messageOf(t, out, "api"))
		assert.Equal(t, before, api.snapshot())
	})
}

func TestSyncDivergedDefaultBranchIsLeftAlone(t *testing.T) {
	w := newSyncWorkspace(t)
	api := w.addProject("api")
	api.commit(map[string]string{"mine.txt": "mine\n"})
	main := api.commitOf("main")
	api.startFeature()
	api.makeDirty()
	feature := api.commitOf("feature/x")
	api.push(map[string]string{"one.txt": "1\n"})
	api.push(map[string]string{"two.txt": "2\n"})
	subcommands := w.recordGit()

	code, out := w.sync("--rebase")

	assert.Equal(t, 1, code)
	assert.Equal(t, "main diverged from origin/main (ahead 1, behind 2) — merge or rebase manually", messageOf(t, out, "api"))
	assert.Equal(t, main, api.commitOf("main"))
	assert.Equal(t, feature, api.commitOf("feature/x"))
	api.assertDirtyAsBefore()
	assertNothingMutated(t, subcommands())
}

func TestSyncRebase(t *testing.T) {
	assertOnTopOf := func(t *testing.T, p *syncProject, base string) {
		t.Helper()
		assert.Equal(t, p.commitOf(base), p.commitOf("feature/x~1"), "the one commit of the branch sits on top of %s", base)
		assert.Equal(t, "feature\n", p.read("feature.txt"))
	}

	t.Run("onto the updated default branch", func(t *testing.T) {
		w := newSyncWorkspace(t)
		api := w.addProject("api")
		api.stashOlderWork()
		api.startFeature()
		api.makeDirty()
		api.push(map[string]string{"new.txt": "new\n"})

		code, out := w.sync("--rebase")

		assert.Equal(t, 0, code)
		assert.Equal(t, "main updated (1 commit(s)), feature/x rebased onto main, local changes restored", messageOf(t, out, "api"))
		assert.Equal(t, "feature/x", api.head())
		assert.Equal(t, api.originTip(), api.commitOf("main"))
		assertOnTopOf(t, api, "main")
		api.assertDirtyAsBefore()
		assert.Equal(t, []string{olderStash}, api.stashes())
	})

	t.Run("when the default branch was already current", func(t *testing.T) {
		w := newSyncWorkspace(t)
		api := w.addProject("api")
		api.startFeature()
		api.push(map[string]string{"new.txt": "new\n"})
		api.git("fetch", "-q", "origin", "main:main")

		code, out := w.sync("--rebase")

		assert.Equal(t, 0, code)
		assert.Equal(t, "main up to date, feature/x rebased onto main", messageOf(t, out, "api"))
		assertOnTopOf(t, api, "main")
	})

	t.Run("onto unpushed commits of the default branch", func(t *testing.T) {
		w := newSyncWorkspace(t)
		api := w.addProject("api")
		api.startFeature()
		api.git("switch", "-q", "main")
		api.commit(map[string]string{"mine.txt": "mine\n"})
		api.git("switch", "-q", "feature/x")

		code, out := w.sync("--rebase")

		assert.Equal(t, 0, code)
		assert.Equal(t, "main up to date (ahead 1, not pushed), feature/x rebased onto main", messageOf(t, out, "api"))
		assertOnTopOf(t, api, "main")
	})

	t.Run("onto a default branch that did not exist locally", func(t *testing.T) {
		w := newSyncWorkspace(t)
		api := w.addProject("api")
		api.startFeature()
		api.git("branch", "-q", "-D", "main")
		api.push(map[string]string{"new.txt": "new\n"})

		code, out := w.sync("--rebase")

		assert.Equal(t, 0, code)
		assert.Equal(t, "main created, feature/x rebased onto main", messageOf(t, out, "api"))
		assertOnTopOf(t, api, "main")
	})

	t.Run("never when a commit would overwrite an ignored file", func(t *testing.T) {
		w := newSyncWorkspace(t)
		api := w.addProject("api")
		api.startFeature()
		api.commit(map[string]string{".env": "committed by mistake\n"})
		api.git("rm", "-q", ".env")
		api.git("commit", "-q", "-m", "remove it")
		api.ignore(".env")
		api.write(".env", "my own\n")
		feature := api.commitOf("feature/x")
		api.push(map[string]string{"new.txt": "new\n"})

		code, out := w.sync("--rebase")

		assert.Equal(t, 0, code)
		assert.Equal(t, "main updated (1 commit(s)), back on feature/x, not rebased (a commit of it would overwrite .env, which is ignored)", messageOf(t, out, "api"))
		assert.Equal(t, "my own\n", api.read(".env"))
		assert.Equal(t, feature, api.commitOf("feature/x"))
	})

	t.Run("never when a merge commit has changes of its own", func(t *testing.T) {
		w := newSyncWorkspace(t)
		api := w.addProject("api")
		api.git("switch", "-q", "-c", "topic")
		api.commit(map[string]string{"topic.txt": "topic\n"})
		api.git("switch", "-q", "main")
		api.startFeature()
		api.git("merge", "-q", "--no-ff", "--no-commit", "topic")
		api.commit(map[string]string{"fix.txt": "made in the merge\n"})
		feature := api.commitOf("feature/x")
		api.push(map[string]string{"new.txt": "new\n"})

		code, out := w.sync("--rebase")

		assert.Equal(t, 0, code)
		assert.Equal(t, "main updated (1 commit(s)), back on feature/x, not rebased (a merge commit on it has changes of its own, which would be dropped)", messageOf(t, out, "api"))
		assert.Equal(t, feature, api.commitOf("feature/x"))
	})

	t.Run("never in a clone that is too shallow", func(t *testing.T) {
		w := newSyncWorkspace(t)
		api := w.addOrigin("api", "main")
		git(t, api.origin, "branch", "feature/x")
		api.push(map[string]string{"new.txt": "new\n"})
		git(t, w.metaDir, "clone", "-q", "--template=", "--depth", "1", "--no-single-branch", "file://"+api.origin, api.dir)
		api.git("switch", "-q", "feature/x")

		code, out := w.sync("--rebase")

		assert.Equal(t, 0, code)
		assert.Equal(t, `main up to date, on feature/x, not rebased (the history of this shallow clone is too short, "git fetch --unshallow" gets the rest)`, messageOf(t, out, "api"))
		api.git("fetch", "-q", "--unshallow")
		_, out = w.sync("--rebase")
		assert.Equal(t, "main up to date, feature/x rebased onto main", messageOf(t, out, "api"))
	})

	t.Run("never without a shared history", func(t *testing.T) {
		w := newSyncWorkspace(t)
		api := w.addProject("api")
		api.git("switch", "-q", "--orphan", "gh-pages")
		api.commit(map[string]string{"index.html": "page\n"})
		pages := api.commitOf("gh-pages")
		api.push(map[string]string{"new.txt": "new\n"})

		code, out := w.sync("--rebase")

		assert.Equal(t, 0, code)
		assert.Equal(t, "main updated (1 commit(s)), back on gh-pages, not rebased (no history in common with main)", messageOf(t, out, "api"))
		assert.Equal(t, api.originTip(), api.commitOf("main"))
		assert.Equal(t, pages, api.commitOf("gh-pages"))
	})
}

func TestSyncRebaseConflictIsLeftToTheUser(t *testing.T) {
	tests := []struct {
		name     string
		prepare  func(p *syncProject)
		message  string
		nextStep string
		stashes  []string
	}{
		{
			name:     "with local changes",
			prepare:  func(p *syncProject) { p.write("untracked.txt", "untracked\n") },
			message:  "main updated (1 commit(s)), rebase of feature/x onto main stopped on conflicts, local changes kept in the stash",
			nextStep: `resolve the conflicts and run "git rebase --continue", then "git stash pop --index" to get your local changes back`,
			stashes:  []string{"On feature/x: gogo sync: local changes on feature/x", olderStash},
		},
		{
			name:     "without local changes",
			prepare:  func(*syncProject) {},
			message:  "main updated (1 commit(s)), rebase of feature/x onto main stopped on conflicts",
			nextStep: `resolve the conflicts and run "git rebase --continue"`,
			stashes:  []string{olderStash},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := newSyncWorkspace(t)
			api, web := w.addProject("api"), w.addProject("web")
			api.stashOlderWork()
			api.git("switch", "-q", "-c", "feature/x")
			api.commit(map[string]string{"shared.txt": "feature\n"})
			feature := api.commitOf("feature/x")
			tt.prepare(api)
			api.push(map[string]string{"shared.txt": "theirs\n"})
			web.startFeature()
			web.push(map[string]string{"new.txt": "new\n"})

			code, out := w.sync("--rebase", "--sequential")

			assert.Equal(t, 1, code)
			assert.Equal(t, tt.message, messageOf(t, out, "api"))
			assert.Equal(t, tt.nextStep, nextStepOf(t, out, "api"))
			assert.DirExists(t, filepath.Join(api.dir, ".git", "rebase-merge"), "the rebase is left in progress")
			assert.Equal(t, "UU shared.txt", api.status(), "local changes are not applied on top of it")
			assert.Equal(t, tt.stashes, api.stashes())
			assert.Equal(t, api.originTip(), api.commitOf("main"))
			assert.Equal(t, "main updated (1 commit(s)), feature/x rebased onto main", messageOf(t, out, "web"), "the other project is not affected")

			// The printed next step has to work as it is.
			api.write("shared.txt", "resolved\n")
			api.git("add", "shared.txt")
			api.git("-c", "core.editor=true", "rebase", "--continue")
			if len(tt.stashes) > 1 {
				api.git("stash", "pop", "--index")
				assert.Equal(t, "untracked\n", api.read("untracked.txt"))
			}
			assert.Equal(t, "feature/x", api.head())
			assert.NotEqual(t, feature, api.commitOf("feature/x"))
			assert.Equal(t, []string{olderStash}, api.stashes())
		})
	}
}

func TestSyncUndoesARebaseThatFailsWithoutConflicts(t *testing.T) {
	w := newSyncWorkspace(t)
	api := w.addProject("api")
	api.stashOlderWork()
	api.startFeature()
	api.makeDirty()
	feature := api.commitOf("feature/x")
	api.push(map[string]string{"new.txt": "new\n"})
	api.git("config", "commit.gpgSign", "true")
	api.git("config", "gpg.program", "false")

	code, out := w.sync("--rebase")

	assert.Equal(t, 1, code)
	assert.Regexp(t, `^main updated \(1 commit\(s\)\), back on feature/x, rebase onto main failed and was undone: .+, local changes restored$`, messageOf(t, out, "api"))
	assert.Empty(t, nextStepOf(t, out, "api"))
	assert.Equal(t, "feature/x", api.head())
	assert.Equal(t, feature, api.commitOf("feature/x"))
	assert.NoDirExists(t, filepath.Join(api.dir, ".git", "rebase-merge"))
	api.assertDirtyAsBefore()
	assert.Equal(t, []string{olderStash}, api.stashes())
}

// stuckRebaseExecutor cannot abort a rebase.
type stuckRebaseExecutor struct{ executor.Executor }

func (s *stuckRebaseExecutor) ExecuteArgs(ctx context.Context, name string, args []string, opts executor.Options) (*executor.Result, error) {
	if slices.Equal(args, []string{"rebase", "--abort"}) {
		return &executor.Result{ExitCode: 128, Stderr: "fatal: scripted"}, nil
	}
	return s.Executor.ExecuteArgs(ctx, name, args, opts)
}

func TestSyncRebaseThatCanNeitherFinishNorBeUndone(t *testing.T) {
	w := newSyncWorkspace(t)
	api := w.addProject("api")
	api.startFeature()
	api.makeDirty()
	feature := api.commitOf("feature/x")
	api.push(map[string]string{"new.txt": "new\n"})
	api.git("config", "commit.gpgSign", "true")
	api.git("config", "gpg.program", "false")
	w.ex = &stuckRebaseExecutor{newShellExecutor()}

	code, out := w.sync("--rebase")

	assert.Equal(t, 1, code)
	assert.Regexp(t, `^main updated \(1 commit\(s\)\), rebase of feature/x onto main stopped: .+, local changes kept in the stash$`, messageOf(t, out, "api"))
	assert.Equal(t, `run "git rebase --continue" to finish the rebase or "git rebase --abort" to undo it, then "git stash pop --index" to get your local changes back`, nextStepOf(t, out, "api"))
	assert.Len(t, api.stashes(), 1)

	// The printed next step has to work as it is.
	api.git("rebase", "--abort")
	api.git("stash", "pop", "--index")
	assert.Equal(t, feature, api.commitOf("feature/x"))
	api.assertDirtyAsBefore()
}

func TestSyncLocalChangesThatConflictWithTheUpdate(t *testing.T) {
	w := newSyncWorkspace(t)
	api, web := w.addProject("api"), w.addProject("web")
	api.stashOlderWork()
	api.write("shared.txt", "mine\n")
	api.push(map[string]string{"shared.txt": "theirs\n"})
	web.push(map[string]string{"new.txt": "new\n"})

	code, out := w.sync("--sequential")

	assert.Equal(t, 1, code)
	assert.Equal(t, "main updated (1 commit(s)), local changes restored with conflicts", messageOf(t, out, "api"))
	assert.Equal(t, `resolve the conflicts, then run "git stash drop" (your changes are kept in the stash until then)`, nextStepOf(t, out, "api"))
	assert.Equal(t, api.originTip(), api.commitOf("main"))
	assert.Equal(t, "UU shared.txt", api.status())
	assert.Contains(t, api.read("shared.txt"), "mine\n")
	assert.Contains(t, api.read("shared.txt"), "theirs\n")
	assert.Equal(t, []string{"On main: gogo sync: local changes on main", olderStash}, api.stashes())

	assert.Equal(t, "main updated (1 commit(s))", messageOf(t, out, "web"), "the other project is not affected")
	assert.Empty(t, nextStepOf(t, out, "web"))
	assert.Equal(t, web.originTip(), web.commitOf("main"))
}

func TestSyncUntrackedFileThatTheUpdateTracks(t *testing.T) {
	w := newSyncWorkspace(t)
	api := w.addProject("api")
	api.write("new.txt", "mine\n")
	api.write("other.txt", "other\nmine\n")
	api.push(map[string]string{"new.txt": "theirs\n"})

	code, out := w.sync()

	assert.Equal(t, 1, code)
	assert.Contains(t, messageOf(t, out, "api"), "main updated (1 commit(s)), local changes not fully restored: ")
	id := api.latestStashID()
	assert.Equal(t, `copy your own new.txt out of the stash ("git show '`+id+`^3:<file>'"), then run "git stash drop" (your changes are kept in the stash until then)`, nextStepOf(t, out, "api"))
	assert.Equal(t, "theirs\n", api.read("new.txt"))
	assert.Equal(t, "other\nmine\n", api.read("other.txt"), "the rest of the changes is restored")
	assert.Len(t, api.stashes(), 1)
	assert.Equal(t, "mine", api.git("show", id+"^3:new.txt"), "the version of the user is still in the stash")
}

// Once the conflicts are resolved nothing looks missing, so the next step has to
// name whatever else only the stash has.
func TestSyncNamesWhatAConflictHides(t *testing.T) {
	w := newSyncWorkspace(t)
	api := w.addProject("api")
	api.write("shared.txt", "mine\n")
	api.write("new.txt", "my own\n")
	api.push(map[string]string{"shared.txt": "theirs\n", "new.txt": "theirs\n"})

	code, out := w.sync()

	assert.Equal(t, 1, code)
	assert.Equal(t, "main updated (1 commit(s)), local changes restored with conflicts", messageOf(t, out, "api"))
	id := api.latestStashID()
	assert.Equal(t, `resolve the conflicts, copy your own new.txt out of the stash ("git show '`+id+`^3:<file>'"), then run "git stash drop" (your changes are kept in the stash until then)`, nextStepOf(t, out, "api"))
	assert.Equal(t, "my own", api.git("show", id+"^3:new.txt"))
}

func TestSyncStagedChangesThatCannotBeStagedAgain(t *testing.T) {
	const updated = "one\ntwo, updated\nthree\n"
	setup := func(t *testing.T, staged, onDisk string) (*syncWorkspace, *syncProject) {
		t.Helper()
		w := newSyncWorkspace(t)
		api := w.addProject("api")
		api.push(map[string]string{"story.txt": "one\ntwo\nthree\n"})
		api.git("pull", "-q")
		api.write("story.txt", staged)
		api.git("add", "story.txt")
		api.write("story.txt", onDisk)
		api.push(map[string]string{"story.txt": updated})
		return w, api
	}

	t.Run("the file has all of them", func(t *testing.T) {
		w, api := setup(t, "zero\none\ntwo\nthree\n", "zero\none\ntwo\nthree\n")

		code, out := w.sync()

		assert.Equal(t, 0, code)
		assert.Equal(t, "main updated (1 commit(s)), local changes restored, but no longer staged", messageOf(t, out, "api"))
		assert.Equal(t, "zero\n"+updated, api.read("story.txt"))
		assert.Equal(t, " M story.txt", api.status())
		assert.Empty(t, api.stashes())
	})

	t.Run("only the index had them", func(t *testing.T) {
		w, api := setup(t, "one\nstaged only\nthree\n", "zero\none\ntwo\nthree\n")

		code, out := w.sync()

		assert.Equal(t, 1, code)
		assert.Contains(t, messageOf(t, out, "api"), "local changes not fully restored: cannot stage the changes again: ")
		id := api.latestStashID()
		assert.Equal(t, `copy what you had staged in story.txt out of the stash ("git show '`+id+`^2:<file>'"), then run "git stash drop" (your changes are kept in the stash until then)`, nextStepOf(t, out, "api"))
		assert.Equal(t, "one\nstaged only\nthree", api.git("show", id+"^2:story.txt"))
		assert.Equal(t, "zero\n"+updated, api.read("story.txt"))
	})
}

func TestSyncRefusesToStashWhatAStashWouldLose(t *testing.T) {
	w := newSyncWorkspace(t)
	api := w.addProject("api")
	api.startFeature()
	api.makeDirty()
	api.git("update-index", "--assume-unchanged", "other.txt")
	api.write("other.txt", "my own\n")
	api.push(map[string]string{"new.txt": "new\n"})
	main := api.commitOf("main")

	for _, args := range [][]string{{"--dry-run"}, {}} {
		code, out := w.sync(args...)

		assert.Equal(t, 1, code)
		assert.Contains(t, messageOf(t, out, "api"), "stashing would discard the changes to other.txt")
		assert.Equal(t, "my own\n", api.read("other.txt"))
		assert.Equal(t, "feature/x", api.head())
		assert.Equal(t, main, api.commitOf("main"))
		api.assertDirtyAsBefore()
		assert.Empty(t, api.stashes())
	}
}

func TestSyncKeepsThePermissionsOfPrivateFiles(t *testing.T) {
	w := newSyncWorkspace(t)
	api := w.addProject("api")
	api.write("key.pem", "key\n")
	key := filepath.Join(api.dir, "key.pem")
	require.NoError(t, os.Chmod(key, 0o600))
	api.push(map[string]string{"new.txt": "new\n"})

	code, _ := w.sync()

	assert.Equal(t, 0, code)
	info, err := os.Stat(key)
	require.NoError(t, err)
	assert.Equal(t, fs.FileMode(0o600), info.Mode().Perm())
}

func TestSyncUndoesAHalfDoneFastForward(t *testing.T) {
	w := newSyncWorkspace(t)
	api := w.addProject("api")
	api.startFeature()
	api.makeDirty()
	api.push(map[string]string{"new.txt": "new\n", "shared.txt": "shared\n\n\n\ntheirs\n"})
	before := api.commitOf("main")
	lock := filepath.Join(api.dir, ".git", "refs", "heads", "main.lock")
	require.NoError(t, os.WriteFile(lock, nil, 0o644))

	code, out := w.sync()

	assert.Equal(t, 1, code)
	assert.Regexp(t, `^main not updated: fast-forward refused: .+, back on feature/x, local changes restored$`, messageOf(t, out, "api"))
	assert.Equal(t, "feature/x", api.head())
	assert.Equal(t, before, api.commitOf("main"))
	api.assertDirtyAsBefore()
	assert.Empty(t, api.stashes())
}

// What an earlier run left in the stash is easily forgotten: the project looks
// like any other that is up to date.
func TestSyncPointsAtChangesAnEarlierRunLeftInTheStash(t *testing.T) {
	w := newSyncWorkspace(t)
	api := w.addProject("api")
	api.startFeature()
	api.makeDirty()
	api.git("stash", "push", "-q", "--include-untracked", "-m", "gogo sync: local changes on feature/x")

	code, out := w.sync()

	assert.Equal(t, 0, code)
	assert.Equal(t, "main up to date, on feature/x", messageOf(t, out, "api"))
	assert.Contains(t, out, `⚠ api: the stash still has local changes of an earlier run, made on feature/x: go there and run "git stash pop --index", or run "git stash drop" if you have them already`)
	api.git("stash", "pop", "--index")
	api.assertDirtyAsBefore()

	_, out = w.sync()
	assert.NotContains(t, out, "earlier run")
}

func TestSyncNeverOverwritesIgnoredFiles(t *testing.T) {
	tests := []struct {
		name    string
		prepare func(p *syncProject)
		args    []string
		message string
		main    string // where main ends up
	}{
		{
			name: "tracked by the local default branch",
			prepare: func(p *syncProject) {
				p.git("switch", "-q", "-c", "feature/x")
				p.git("switch", "-q", "main")
				p.push(map[string]string{".env": "theirs\n"})
				p.git("pull", "-q")
				p.git("switch", "-q", "feature/x")
			},
			message: `^cannot switch to main: .+, local changes restored$`,
		},
		{
			name: "tracked by the local default branch, only a rebase is due",
			prepare: func(p *syncProject) {
				p.startFeature()
				p.push(map[string]string{".env": "theirs\n"})
				p.git("fetch", "-q", "origin", "main:main")
			},
			args:    []string{"--rebase"},
			message: `^cannot switch to main: .+, local changes restored$`,
		},
		{
			name: "added by the update",
			prepare: func(p *syncProject) {
				p.startFeature()
				p.push(map[string]string{".env": "theirs\n"})
			},
			args:    []string{"--rebase"},
			message: `^main not updated: fast-forward refused: .+, back on feature/x, local changes restored$`,
		},
		{
			name:    "added by the update, on the default branch",
			prepare: func(p *syncProject) { p.push(map[string]string{".env": "theirs\n"}) },
			message: `^main not updated: fast-forward refused: .+, local changes restored$`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := newSyncWorkspace(t)
			api := w.addProject("api")
			api.stashOlderWork()
			tt.prepare(api)
			// Something to fast-forward to in every case but the rebase-only one.
			if len(tt.args) == 0 {
				api.push(map[string]string{"new.txt": "new\n"})
			}
			api.ignore(".env")
			api.write(".env", "mine\n")
			api.makeDirty()
			head, main, tip := api.head(), api.commitOf("main"), api.commitOf("HEAD")

			code, out := w.sync(tt.args...)

			assert.Equal(t, 1, code)
			assert.Regexp(t, tt.message, messageOf(t, out, "api"))
			assert.Equal(t, "mine\n", api.read(".env"))
			assert.Equal(t, head, api.head())
			assert.Equal(t, tip, api.commitOf("HEAD"))
			assert.Equal(t, main, api.commitOf("main"))
			api.assertDirtyAsBefore()
			assert.Equal(t, []string{olderStash}, api.stashes())
		})
	}
}

func TestSyncKeepsTheStashWhenItCannotSwitchBack(t *testing.T) {
	tests := []struct {
		name     string
		dirty    bool
		message  string
		nextStep string
		stashes  []string
	}{
		{
			name:     "with local changes",
			dirty:    true,
			message:  `^main updated \(1 commit\(s\)\), cannot switch back to feature/x: .+, local changes kept in the stash$`,
			nextStep: `clear up what stopped git and run "git switch feature/x", then "git stash pop --index" to get your local changes back`,
			stashes:  []string{"On feature/x: gogo sync: local changes on feature/x", olderStash},
		},
		{
			name:     "without local changes",
			message:  `^main updated \(1 commit\(s\)\), cannot switch back to feature/x: .+$`,
			nextStep: `clear up what stopped git and run "git switch feature/x"`,
			stashes:  []string{olderStash},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := newSyncWorkspace(t)
			api := w.addProject("api")
			api.stashOlderWork()
			api.startFeature()
			feature := api.commitOf("feature/x")
			if tt.dirty {
				api.makeDirty()
			}
			api.push(map[string]string{"new.txt": "new\n"})
			api.hook("post-merge", "echo generated > feature.txt")

			code, out := w.sync("--rebase")

			assert.Equal(t, 1, code)
			assert.Regexp(t, tt.message, messageOf(t, out, "api"))
			assert.Equal(t, tt.nextStep, nextStepOf(t, out, "api"))
			assert.Equal(t, "main", api.head())
			assert.Equal(t, "?? feature.txt", api.status(), "no local changes are applied to the wrong branch")
			assert.Equal(t, feature, api.commitOf("feature/x"))
			assert.Equal(t, tt.stashes, api.stashes())

			// The printed next step has to work as it is.
			require.NoError(t, os.Remove(filepath.Join(api.dir, "feature.txt")))
			api.git("switch", "feature/x")
			if tt.dirty {
				api.git("stash", "pop", "--index")
				api.assertDirtyAsBefore()
			}
			assert.Equal(t, []string{olderStash}, api.stashes())
		})
	}
}

func TestSyncStopsWhenTheChangesCannotBeStashed(t *testing.T) {
	w := newSyncWorkspace(t)
	api := w.addProject("api")
	api.stashOlderWork()
	api.startFeature()
	api.makeDirty()
	api.push(map[string]string{"new.txt": "new\n"})
	main := api.commitOf("main")
	stashLock := filepath.Join(api.dir, ".git", "refs", "stash.lock")
	require.NoError(t, os.WriteFile(stashLock, nil, 0o644))

	code, out := w.sync()

	require.NoError(t, os.Remove(stashLock))
	assert.Equal(t, 1, code)
	assert.Regexp(t, `^stash failed: .+`, messageOf(t, out, "api"))
	assert.Empty(t, nextStepOf(t, out, "api"))
	assert.Equal(t, "feature/x", api.head())
	assert.Equal(t, main, api.commitOf("main"))
	api.assertDirtyAsBefore()
	assert.Equal(t, []string{olderStash}, api.stashes())
}

// failingStashExecutor reports the first git stash push as failed although it
// worked, like one that is killed while it cleans the working tree.
type failingStashExecutor struct{ executor.Executor }

func (f *failingStashExecutor) ExecuteArgs(ctx context.Context, name string, args []string, opts executor.Options) (*executor.Result, error) {
	result, err := f.Executor.ExecuteArgs(ctx, name, args, opts)
	if err == nil && args[0] == "stash" && args[1] == "push" {
		return &executor.Result{ExitCode: 1, Stderr: "killed"}, nil
	}
	return result, err
}

func TestSyncRestoresChangesOfAStashThatReportedAnError(t *testing.T) {
	w := newSyncWorkspace(t)
	api := w.addProject("api")
	api.stashOlderWork()
	api.startFeature()
	api.makeDirty()
	api.push(map[string]string{"new.txt": "new\n"})
	main := api.commitOf("main")
	w.ex = &failingStashExecutor{newShellExecutor()}

	code, out := w.sync()

	assert.Equal(t, 1, code)
	assert.Equal(t, "stash failed: killed, local changes restored", messageOf(t, out, "api"))
	assert.Equal(t, "feature/x", api.head())
	assert.Equal(t, main, api.commitOf("main"))
	api.assertDirtyAsBefore()
	assert.Equal(t, []string{olderStash}, api.stashes())
}

func TestSyncInterrupted(t *testing.T) {
	tests := []struct {
		name  string
		at    []string // a git command in the first project
		after bool     // interrupt once it is done rather than when it starts
	}{
		{name: "before the project is inspected", at: []string{"rev-parse", "--git-common-dir"}},
		{name: "during the inspection", at: []string{"status"}},
		{name: "during the fetch", at: []string{"fetch"}},
		{name: "while the default branch is looked for", at: []string{"rev-parse", "--verify"}},
		{name: "while the branches are compared", at: []string{"rev-list"}},
		{name: "right before the first change", at: []string{"rev-list"}, after: true},
	}
	setup := func(t *testing.T) (w *syncWorkspace, api, web *syncProject) {
		w = newSyncWorkspace(t)
		api, web = w.addProject("api"), w.addProject("web")
		for _, p := range []*syncProject{api, web} {
			p.stashOlderWork()
			p.startFeature()
			p.makeDirty()
			p.push(map[string]string{"new.txt": "new\n"})
		}
		return w, api, web
	}
	interruptAt := func(w *syncWorkspace, dir string, at []string, after bool) context.Context {
		ctx, cancel := context.WithCancel(context.Background())
		w.t.Cleanup(cancel)
		interrupt := func(cwd string, args []string) {
			if cwd == dir && len(args) >= len(at) && slices.Equal(args[:len(at)], at) {
				cancel()
			}
		}
		hooked := &hookedExecutor{Executor: newShellExecutor()}
		if after {
			hooked.after = interrupt
		} else {
			hooked.before = interrupt
		}
		w.ex = hooked
		return ctx
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w, api, web := setup(t)
			apiMain, webMain := api.commitOf("main"), web.commitOf("main")

			code, out := w.run(interruptAt(w, api.dir, tt.at, tt.after), "--sequential")

			assert.Equal(t, 1, code)
			for path, p := range map[string]*syncProject{"api": api, "web": web} {
				assert.Equal(t, interruptedMsg, messageOf(t, out, path))
				assert.Equal(t, "feature/x", p.head())
				p.assertDirtyAsBefore()
				assert.Equal(t, []string{olderStash}, p.stashes())
			}
			assert.Equal(t, apiMain, api.commitOf("main"))
			assert.Equal(t, webMain, web.commitOf("main"))
		})
	}

	t.Run("while the working copy is inspected", func(t *testing.T) {
		w, api, web := setup(t)
		before := []map[string]string{api.snapshot(), web.snapshot()}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		w.ex = &hookedExecutor{Executor: newShellExecutor(), before: func(string, []string) { cancel() }}

		_, err := runSync(ctx, w.ex, w.metaDir, syncOptions{})

		require.EqualError(t, err, interruptedMsg)
		assert.NotContains(t, w.out.String(), "different repository", "a killed git is no sign of one")
		assert.Equal(t, before, []map[string]string{api.snapshot(), web.snapshot()})
	})

	for _, at := range [][]string{{"stash", "push"}, {"merge"}, {"rebase"}} {
		t.Run("project in progress is finished, at "+strings.Join(at, " "), func(t *testing.T) {
			w, api, web := setup(t)
			webMain := web.commitOf("main")

			code, out := w.run(interruptAt(w, api.dir, at, false), "--sequential", "--rebase")

			assert.Equal(t, 1, code)
			assert.Equal(t, "main updated (1 commit(s)), feature/x rebased onto main, local changes restored", messageOf(t, out, "api"))
			assert.Equal(t, "feature/x", api.head())
			assert.Equal(t, api.originTip(), api.commitOf("main"))
			api.assertDirtyAsBefore()
			assert.Equal(t, []string{olderStash}, api.stashes())

			assert.Equal(t, interruptedMsg, messageOf(t, out, "web"))
			assert.Equal(t, webMain, web.commitOf("main"))
			web.assertDirtyAsBefore()
			assert.Equal(t, []string{olderStash}, web.stashes())
		})
	}
}

func TestSyncDryRunChangesNothing(t *testing.T) {
	tests := []struct {
		name    string
		prepare func(p *syncProject)
		args    []string
		message string
	}{
		{
			name:    "default branch, clean",
			prepare: func(*syncProject) {},
			message: "would update main: fast-forward",
		},
		{
			name:    "default branch, dirty",
			prepare: (*syncProject).makeDirty,
			args:    []string{"--rebase"},
			message: "would update main: stash local changes, fast-forward, restore local changes",
		},
		{
			name: "another branch",
			prepare: func(p *syncProject) {
				p.startFeature()
				p.makeDirty()
			},
			message: "would update main: stash local changes, switch to main, fast-forward, switch back to feature/x, restore local changes",
		},
		{
			name: "another branch with rebase",
			prepare: func(p *syncProject) {
				p.startFeature()
				p.makeDirty()
			},
			args:    []string{"--rebase"},
			message: "would update main: stash local changes, switch to main, fast-forward, switch back to feature/x, rebase it onto main, restore local changes",
		},
		{
			name: "no shared history",
			prepare: func(p *syncProject) {
				p.git("switch", "-q", "--orphan", "gh-pages")
				p.commit(map[string]string{"index.html": "page\n"})
			},
			args:    []string{"--rebase"},
			message: "would update main: switch to main, fast-forward, switch back to gh-pages",
		},
		{
			name: "no local default branch",
			prepare: func(p *syncProject) {
				p.startFeature()
				p.git("branch", "-q", "-D", "main")
			},
			message: "would update main: create main from origin/main, switch back to feature/x",
		},
		{
			name: "default branch not recorded",
			prepare: func(p *syncProject) {
				p.startFeature()
				p.git("remote", "set-head", "origin", "--delete")
			},
			message: "would look up the default branch of origin and update it",
		},
		{
			name: "another branch without commits",
			prepare: func(p *syncProject) {
				p.git("switch", "-q", "--orphan", "feature/x")
			},
			message: "feature/x has no commits yet",
		},
		{
			name: "default branch without commits",
			prepare: func(p *syncProject) {
				p.git("switch", "-q", "--orphan", "temporary")
				p.git("branch", "-q", "-D", "main")
				p.git("symbolic-ref", "HEAD", "refs/heads/main")
			},
			message: "would create main",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := newSyncWorkspace(t)
			api := w.addProject("api")
			api.stashOlderWork()
			tt.prepare(api)
			api.push(map[string]string{"new.txt": "new\n"})
			before := api.snapshot()
			subcommands := w.recordGit()

			code, out := w.sync(append([]string{"--dry-run"}, tt.args...)...)

			assert.Equal(t, 0, code)
			assert.Equal(t, tt.message, messageOf(t, out, "api"))
			assert.Contains(t, out, "Dry run: nothing was changed.")
			assert.Equal(t, before, api.snapshot())
			assertNothingMutated(t, subcommands())
			assert.NotContains(t, subcommands(), "fetch")
		})
	}
}

func TestSyncDryRunFailsWhereTheRunWould(t *testing.T) {
	w := newSyncWorkspace(t)
	api := w.addProject("api")
	api.commit(map[string]string{"mine.txt": "mine\n"})
	api.push(map[string]string{"new.txt": "new\n"})
	api.git("fetch", "-q")
	before := api.snapshot()

	for _, args := range [][]string{{"--dry-run"}, {}} {
		code, out := w.sync(args...)
		assert.Equal(t, 1, code)
		assert.Equal(t, "main diverged from origin/main (ahead 1, behind 1) — merge or rebase manually", messageOf(t, out, "api"))
		assert.Equal(t, before, api.snapshot())
	}
}

func TestSyncDryRunFailsOnAnOccupiedPath(t *testing.T) {
	w := newSyncWorkspace(t)
	api := w.addProject("api")
	w.addProject("web")
	w.projects["api"] = filepath.Join(w.origins, "elsewhere.git")
	w.configure(`{}`)
	before := api.snapshot()

	code, out := w.sync("--dry-run")

	assert.Equal(t, 1, code)
	assert.Contains(t, messageOf(t, out, "api"), "occupied by a different repository")
	assert.Equal(t, "would update main: fast-forward", messageOf(t, out, "web"))
	assert.Equal(t, before, api.snapshot())
}

func TestSyncRebaseSetting(t *testing.T) {
	tests := []struct {
		name       string
		gogo       string
		local      string
		args       []string
		wantRebase bool
	}{
		{name: "off by default", gogo: `{}`},
		{name: "null block", gogo: `null`},
		{name: "--rebase", gogo: `{}`, args: []string{"--rebase"}, wantRebase: true},
		{name: "on in .gogo", gogo: `{"rebase":true}`, wantRebase: true},
		{name: "on in .gogo.local", gogo: `{}`, local: `{"rebase":true}`, wantRebase: true},
		{name: ".gogo.local turns it off", gogo: `{"rebase":true}`, local: `{"rebase":false}`},
		{name: ".gogo.local without the key keeps .gogo", gogo: `{"rebase":true}`, local: `{}`, wantRebase: true},
		{name: "--rebase beats .gogo", gogo: `{"rebase":false}`, args: []string{"--rebase"}, wantRebase: true},
		{name: "--rebase beats .gogo.local", gogo: `{"rebase":true}`, local: `{"rebase":false}`, args: []string{"--rebase"}, wantRebase: true},
		{name: "--rebase=false beats .gogo", gogo: `{"rebase":true}`, args: []string{"--rebase=false"}},
		{name: "--rebase=false beats .gogo.local", gogo: `{}`, local: `{"rebase":true}`, args: []string{"--rebase=false"}},
	}

	w := newSyncWorkspace(t)
	api := w.addProject("api")
	main := api.commitOf("main")
	api.startFeature()
	feature := api.commitOf("feature/x")
	api.push(map[string]string{"new.txt": "new\n"})

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			api.git("reset", "-q", "--hard", feature)
			api.git("branch", "-q", "--force", "main", main)
			w.configure(tt.gogo)
			local := fmt.Sprintf(`{"sync":%s}`, cmp.Or(tt.local, "null"))
			require.NoError(t, os.WriteFile(filepath.Join(w.metaDir, ".gogo.local"), []byte(local), 0o644))

			code, out := w.sync(tt.args...)

			assert.Equal(t, 0, code)
			message := "main updated (1 commit(s)), back on feature/x"
			if tt.wantRebase {
				message = "main updated (1 commit(s)), feature/x rebased onto main"
			}
			assert.Equal(t, message, messageOf(t, out, "api"))
			_, err := tryGit(api.dir, "merge-base", "--is-ancestor", "main", "feature/x")
			assert.Equal(t, tt.wantRebase, err == nil, "feature/x contains main")
		})
	}
}

func TestSyncReportsEveryProjectOnce(t *testing.T) {
	w := newSyncWorkspace(t)
	moved := w.addProject("moved")
	conflicting := w.addProject("moved-conflicting")
	behind := w.addProject("present")
	diverged := w.addProject("diverged")
	w.addOrigin("missing", "main")

	require.NoError(t, os.Mkdir(filepath.Join(w.metaDir, "old"), 0o755))
	for _, name := range []string{"moved", "moved-conflicting"} {
		require.NoError(t, os.Rename(filepath.Join(w.metaDir, name), filepath.Join(w.metaDir, "old", name)))
	}
	conflicting.dir = filepath.Join(w.metaDir, "old", "moved-conflicting")
	conflicting.write("shared.txt", "mine\n")
	conflicting.push(map[string]string{"shared.txt": "theirs\n"})
	diverged.commit(map[string]string{"mine.txt": "mine\n"})
	for _, p := range []*syncProject{moved, behind, diverged} {
		p.push(map[string]string{"new.txt": "new\n"})
	}

	code, out := w.sync("--dry-run")
	assert.Equal(t, 0, code)
	assert.Equal(t, "would move from old/moved, would update main: fast-forward", messageOf(t, out, "moved"))
	assert.Equal(t, "would clone", messageOf(t, out, "missing"))
	assert.DirExists(t, filepath.Join(w.metaDir, "old", "moved"))
	assert.NoDirExists(t, filepath.Join(w.metaDir, "missing"))

	code, out = w.sync()

	assert.Equal(t, 1, code)
	assert.Equal(t, "moved from old/moved, main updated (1 commit(s))", messageOf(t, out, "moved"))
	assert.Equal(t, "moved from old/moved-conflicting, main updated (1 commit(s)), local changes restored with conflicts", messageOf(t, out, "moved-conflicting"))
	assert.Contains(t, nextStepOf(t, out, "moved-conflicting"), "git stash drop")
	assert.Equal(t, "main updated (1 commit(s))", messageOf(t, out, "present"))
	assert.Contains(t, messageOf(t, out, "diverged"), "main diverged from origin/main")
	assert.Equal(t, "cloned", messageOf(t, out, "missing"))
	assert.Contains(t, out, "3/5 projects succeeded, 2 failed")
	assert.FileExists(t, filepath.Join(w.metaDir, "missing", "shared.txt"))
}

func TestSyncOptOuts(t *testing.T) {
	w := newSyncWorkspace(t)
	w.addOrigin("missing", "main")
	w.addProject("moved")
	require.NoError(t, os.Rename(filepath.Join(w.metaDir, "moved"), filepath.Join(w.metaDir, "elsewhere")))

	code, out := w.sync("--no-clone", "--no-migrate")

	assert.Equal(t, 1, code)
	assert.Equal(t, "not cloned (--no-clone)", messageOf(t, out, "missing"))
	assert.Equal(t, "found at elsewhere — run without --no-migrate to move it", messageOf(t, out, "moved"))
}

func TestSyncProjectNestedInAnother(t *testing.T) {
	w := newSyncWorkspace(t)
	parent, child := w.addProject("parent"), w.addProject("parent/child")
	for _, p := range []*syncProject{parent, child} {
		p.startFeature()
		p.write("shared.txt", "mine\n")
		p.push(map[string]string{"new.txt": "new\n"})
	}

	code, out := w.sync()

	assert.Equal(t, 0, code)
	for path, p := range map[string]*syncProject{"parent": parent, "parent/child": child} {
		assert.Equal(t, "main updated (1 commit(s)), back on feature/x, local changes restored", messageOf(t, out, path))
		assert.Equal(t, "feature/x", p.head())
		assert.Equal(t, "mine\n", p.read("shared.txt"))
		assert.Empty(t, p.stashes())
	}
}

// Worktrees share one stash, and only one of them can have main checked out.
func TestSyncProjectsThatAreWorktreesOfOneRepository(t *testing.T) {
	w := newSyncWorkspace(t)
	api := w.addProject("api")
	api.startFeature()
	paths := []string{"api", "api-a", "api-b", "api-c"}
	worktrees := map[string]*syncProject{"api": api}
	for _, path := range paths[1:] {
		dir := filepath.Join(w.metaDir, path)
		api.git("worktree", "add", "-q", "-b", "feature/"+path, dir)
		worktrees[path] = &syncProject{t: t, dir: dir}
		w.projects[path] = api.origin
	}
	w.configure(`{}`)
	for path, p := range worktrees {
		p.write("shared.txt", "changed in "+path+"\n")
	}
	api.push(map[string]string{"new.txt": "new\n"})

	code, out := w.sync("--concurrency", "4")

	assert.Equal(t, 0, code)
	assert.Equal(t, 1, strings.Count(out, "main updated (1 commit(s))"), "the first one updates it for all")
	for path, p := range worktrees {
		messageOf(t, out, path)
		assert.Equal(t, "changed in "+path+"\n", p.read("shared.txt"))
	}
	assert.Equal(t, api.originTip(), api.commitOf("main"))
	assert.Empty(t, api.stashes())
}

// Each of them can add to the stash they share, so the next steps must name the
// entry rather than take the latest.
func TestSyncNextStepsInWorktreesOfOneRepository(t *testing.T) {
	w := newSyncWorkspace(t)
	worktrees := map[string]*syncProject{"api": w.addProject("api")}
	api := worktrees["api"]
	api.git("switch", "-q", "-c", "work/api")
	webDir := filepath.Join(w.metaDir, "web")
	api.git("worktree", "add", "-q", "-b", "work/web", webDir)
	worktrees["web"] = &syncProject{t: t, dir: webDir}
	w.projects["web"] = api.origin
	w.configure(`{}`)
	for path, p := range worktrees {
		p.commit(map[string]string{"shared.txt": "committed in " + path + "\n"})
		p.write("untracked.txt", "written in "+path+"\n")
	}
	api.push(map[string]string{"shared.txt": "theirs\n"})

	code, out := w.sync("--rebase")

	assert.Equal(t, 1, code)
	restore := regexp.MustCompile(`"git (stash apply --index [0-9a-f]+)"`)
	for path, p := range worktrees {
		command := restore.FindStringSubmatch(nextStepOf(t, out, path))
		require.NotNil(t, command, "%s: %s", path, nextStepOf(t, out, path))
		p.write("shared.txt", "resolved\n")
		p.git("add", "shared.txt")
		p.git("-c", "core.editor=true", "rebase", "--continue")
		p.git(strings.Fields(command[1])...)
		assert.Equal(t, "written in "+path+"\n", p.read("untracked.txt"))
	}
	assert.Len(t, api.stashes(), 2)

	_, out = w.sync()
	dropStep := regexp.MustCompile(`drop the stash entry ([0-9a-f]+), whose number "git stash list --format='%gd %h'" shows`).FindStringSubmatch(out)
	require.NotNil(t, dropStep, out)
	assert.Regexp(t, `(?m)^stash@\{\d\} `+dropStep[1]+`$`, api.git("stash", "list", "--format=%gd %h"))
}

func TestSyncDefaultBranchCheckedOutInAnotherWorktree(t *testing.T) {
	// The project is on feature/x, and main is checked out in other.
	setup := func(t *testing.T, other string) (*syncWorkspace, *syncProject) {
		t.Helper()
		w := newSyncWorkspace(t)
		api := w.addProject("api")
		api.startFeature()
		api.git("worktree", "add", "-q", filepath.Join(w.metaDir, other), "main")
		api.makeDirty()
		return w, api
	}

	t.Run("a project that comes later", func(t *testing.T) {
		w, api := setup(t, "web")
		w.projects["web"] = api.origin
		w.configure(`{}`)
		api.push(map[string]string{"new.txt": "new\n"})

		code, out := w.sync("--sequential", "--rebase")

		assert.Equal(t, 0, code)
		assert.Equal(t, "main updated (1 commit(s))", messageOf(t, out, "web"))
		assert.Equal(t, "main up to date, feature/x rebased onto main, local changes restored", messageOf(t, out, "api"))
		assert.Equal(t, "feature/x", api.head())
		assert.Equal(t, api.commitOf("main"), api.commitOf("feature/x~1"))
		api.assertDirtyAsBefore()
		assert.Empty(t, api.stashes())
	})

	t.Run("nothing gogo manages", func(t *testing.T) {
		w, api := setup(t, "elsewhere")
		api.push(map[string]string{"new.txt": "new\n"})
		main := api.commitOf("main")

		code, out := w.sync()

		assert.Equal(t, 1, code)
		assert.Regexp(t, `^main is checked out in .*elsewhere and can only be updated there$`, messageOf(t, out, "api"))
		assert.Equal(t, main, api.commitOf("main"))
		api.assertDirtyAsBefore()
		assert.Empty(t, api.stashes())
	})

	t.Run("dry run", func(t *testing.T) {
		w, _ := setup(t, "elsewhere")

		code, out := w.sync("--dry-run")
		assert.Equal(t, 0, code)
		assert.Regexp(t, `^main is checked out in .*elsewhere and can only be updated there$`, messageOf(t, out, "api"))

		_, out = w.sync("--dry-run", "--rebase")
		assert.Regexp(t, `^main is checked out in .*elsewhere and can only be updated there, would update feature/x: stash local changes, rebase it onto main, restore local changes$`, messageOf(t, out, "api"))
	})
}

func TestSyncWaitsForAnotherRun(t *testing.T) {
	setup := func(t *testing.T) (w *syncWorkspace, api *syncProject, release func()) {
		t.Helper()
		w = newSyncWorkspace(t)
		api = w.addProject("api")
		api.startFeature()
		api.makeDirty()
		api.push(map[string]string{"new.txt": "new\n"})
		release, err := lockDirectory(context.Background(), filepath.Join(api.dir, ".git"))
		require.NoError(t, err)
		return w, api, release
	}

	t.Run("until it is done", func(t *testing.T) {
		w, api, release := setup(t)
		var released atomic.Bool
		time.AfterFunc(200*time.Millisecond, func() {
			released.Store(true)
			release()
		})
		w.ex = &hookedExecutor{Executor: newShellExecutor(), before: func(_ string, args []string) {
			if args[0] == "status" || args[0] == "fetch" {
				assert.True(t, released.Load(), "git %s while the other run is at work", args[0])
			}
		}}

		code, out := w.sync()

		assert.Equal(t, 0, code)
		assert.Equal(t, "main updated (1 commit(s)), back on feature/x, local changes restored", messageOf(t, out, "api"))
		api.assertDirtyAsBefore()
	})

	t.Run("or it is interrupted", func(t *testing.T) {
		w, api, release := setup(t)
		defer release()
		before := api.snapshot()
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()

		code, out := w.run(ctx)

		assert.Equal(t, 1, code)
		assert.Equal(t, interruptedMsg, messageOf(t, out, "api"))
		assert.Equal(t, before, api.snapshot())
	})
}

func TestLockDirectory(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()

	release, err := lockDirectory(ctx, dir)
	require.NoError(t, err)
	impatient, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
	defer cancel()
	_, err = lockDirectory(impatient, dir)
	require.ErrorIs(t, err, context.DeadlineExceeded)

	release()
	release, err = lockDirectory(ctx, dir)
	require.NoError(t, err)
	release()

	release, err = lockDirectory(ctx, filepath.Join(dir, "missing"))
	require.NoError(t, err, "git reports what is wrong with the directory")
	release()
}

// A git status that refreshes the index of a nested project on the side would
// stop the worker that is busy with it.
func TestSyncRunsGitWithoutOptionalLocks(t *testing.T) {
	w := newSyncWorkspace(t)
	api := w.addProject("api")
	api.startFeature()
	api.makeDirty()
	api.push(map[string]string{"new.txt": "new\n"})
	ex := &environmentExecutor{Executor: newShellExecutor()}
	w.ex = ex

	code, _ := w.sync("--sequential")

	assert.Equal(t, 0, code)
	assert.NotEmpty(t, ex.environments)
	for _, environment := range ex.environments {
		assert.Contains(t, environment, "GIT_OPTIONAL_LOCKS=0")
		assert.Greater(t, len(environment), 1, "the rest of the environment is passed on")
	}
}

type environmentExecutor struct {
	executor.Executor
	mu           sync.Mutex
	environments [][]string
}

func (e *environmentExecutor) ExecuteArgs(ctx context.Context, name string, args []string, opts executor.Options) (*executor.Result, error) {
	e.mu.Lock()
	e.environments = append(e.environments, opts.Env)
	e.mu.Unlock()
	return e.Executor.ExecuteArgs(ctx, name, args, opts)
}

func TestFileList(t *testing.T) {
	assert.Equal(t, "a.txt, b c.txt", fileList([]string{"a.txt", "b c.txt"}))
	assert.Equal(t, `"a\nb.txt"`, fileList([]string{"a\nb.txt"}), "stays on one line")
	assert.Equal(t, "1, 2, 3, 4, 5, and 2 more", fileList([]string{"1", "2", "3", "4", "5", "6", "7"}))
}

func TestSyncCheckoutThatIsConfiguredTwice(t *testing.T) {
	w := newSyncWorkspace(t)
	api := w.addProject("api")
	w.projects["./api"] = api.origin
	w.configure(`{}`)
	api.startFeature()
	api.makeDirty()
	api.push(map[string]string{"new.txt": "new\n"})

	code, out := w.sync()

	assert.Equal(t, 0, code)
	assert.ElementsMatch(t, []string{
		"main updated (1 commit(s)), back on feature/x, local changes restored",
		"main up to date, on feature/x",
	}, []string{messageOf(t, out, "api"), messageOf(t, out, "./api")})
	api.assertDirtyAsBefore()
	assert.Empty(t, api.stashes())
}

// overlapExecutor measures how many runs of one git subcommand overlap.
type overlapExecutor struct {
	executor.Executor
	subcommand string

	mu            sync.Mutex
	running, most int
}

func (o *overlapExecutor) ExecuteArgs(ctx context.Context, name string, args []string, opts executor.Options) (*executor.Result, error) {
	if args[0] != o.subcommand {
		return o.Executor.ExecuteArgs(ctx, name, args, opts)
	}
	o.mu.Lock()
	o.running++
	o.most = max(o.most, o.running)
	o.mu.Unlock()
	defer func() {
		o.mu.Lock()
		o.running--
		o.mu.Unlock()
	}()
	time.Sleep(50 * time.Millisecond)
	return o.Executor.ExecuteArgs(ctx, name, args, opts)
}

func TestSyncRunsInParallelExceptForRebases(t *testing.T) {
	for subcommand, wantOverlap := range map[string]bool{"rebase": false, "fetch": true, "switch": true} {
		t.Run(subcommand, func(t *testing.T) {
			w := newSyncWorkspace(t)
			paths := []string{"a", "b", "c", "d"}
			for _, path := range paths {
				p := w.addProject(path)
				p.startFeature()
				p.push(map[string]string{"new.txt": "new\n"})
			}
			w.configure(`{"rebase":true}`)
			ex := &overlapExecutor{Executor: newShellExecutor(), subcommand: subcommand}
			w.ex = ex

			code, out := w.sync()

			assert.Equal(t, 0, code)
			for _, path := range paths {
				assert.Equal(t, "main updated (1 commit(s)), feature/x rebased onto main", messageOf(t, out, path))
			}
			assert.Equal(t, wantOverlap, ex.most > 1, "%d overlapping runs of git %s", ex.most, subcommand)
		})
	}
}

func TestSyncCommandLine(t *testing.T) {
	root := func(args ...string) error {
		cmd := NewRootCommand("test")
		cmd.SetArgs(args)
		return cmd.Execute()
	}

	t.Run("runs in the current workspace", func(t *testing.T) {
		w := newSyncWorkspace(t)
		api, web := w.addProject("api"), w.addProject("web")
		for _, p := range []*syncProject{api, web} {
			p.startFeature()
			p.push(map[string]string{"new.txt": "new\n"})
		}
		webMain := web.commitOf("main")
		initTestChdir(t, w.metaDir)

		require.NoError(t, root("sync", "--rebase", "--include-only", "api"))

		assert.Equal(t, api.originTip(), api.commitOf("main"))
		assert.Equal(t, api.commitOf("main"), api.commitOf("feature/x~1"))
		assert.Equal(t, webMain, web.commitOf("main"), "filtered out")
	})

	t.Run("rejects what it does not support", func(t *testing.T) {
		w := newSyncWorkspace(t)
		api := w.addProject("api")
		api.push(map[string]string{"new.txt": "new\n"})
		before := api.snapshot()
		initTestChdir(t, w.metaDir)

		for _, args := range [][]string{{"--no-pull"}, {"api"}, {"--rebase=perhaps"}, {"--parallel", "--sequential"}} {
			assert.Error(t, root(append([]string{"sync"}, args...)...), "gogo sync %s", strings.Join(args, " "))
		}
		assert.Equal(t, before, api.snapshot())
	})
}
