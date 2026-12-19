package gitstate

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/daFish/gogo-meta/internal/executor"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// scriptedExecutor answers each git invocation from a table keyed by the
// subcommand, and records the argv it was asked to run.
type scriptedExecutor struct {
	results map[string]*executor.Result
	err     error
	calls   [][]string
}

func (s *scriptedExecutor) Execute(_ context.Context, _ string, _ executor.Options) (*executor.Result, error) {
	return &executor.Result{}, nil
}

func (s *scriptedExecutor) ExecuteArgs(_ context.Context, _ string, args []string, _ executor.Options) (*executor.Result, error) {
	s.calls = append(s.calls, args)
	if s.err != nil {
		return nil, s.err
	}
	if result, ok := s.results[args[0]]; ok {
		return result, nil
	}
	return &executor.Result{ExitCode: 0}, nil
}

func TestParsePorcelainV2(t *testing.T) {
	tests := []struct {
		name string
		out  string
		want Status
	}{
		{
			name: "clean branch with upstream",
			out: "# branch.oid 4f2a9c\n" +
				"# branch.head main\n" +
				"# branch.upstream origin/main\n" +
				"# branch.ab +0 -0\n",
			want: Status{Head: "4f2a9c", Branch: "main", Upstream: "origin/main"},
		},
		{
			name: "detached HEAD",
			out:  "# branch.oid 4f2a9c\n# branch.head (detached)\n",
			want: Status{Head: "4f2a9c", Detached: true},
		},
		{
			name: "no upstream",
			out:  "# branch.oid 4f2a9c\n# branch.head feature\n",
			want: Status{Head: "4f2a9c", Branch: "feature"},
		},
		{
			name: "unborn branch",
			out:  "# branch.oid (initial)\n# branch.head main\n",
			want: Status{Branch: "main"},
		},
		{
			name: "changed entry marks dirty",
			out: "# branch.oid 4f2a9c\n# branch.head main\n# branch.upstream origin/main\n" +
				"1 .M N... 100644 100644 100644 aaa bbb internal/cli/run.go\n",
			want: Status{Head: "4f2a9c", Branch: "main", Upstream: "origin/main", Dirty: true},
		},
		{
			name: "renamed entry marks dirty",
			out: "# branch.oid 4f2a9c\n# branch.head main\n" +
				"2 R. N... 100644 100644 100644 aaa bbb R100 new\told\n",
			want: Status{Head: "4f2a9c", Branch: "main", Dirty: true},
		},
		{
			name: "unmerged entry marks dirty and conflicted",
			out: "# branch.oid 4f2a9c\n# branch.head main\n" +
				"u UU N... 100644 100644 100644 100644 aaa bbb ccc conflicted.go\n",
			want: Status{Head: "4f2a9c", Branch: "main", Dirty: true, Conflicted: true},
		},
		{
			name: "entries after an unmerged one keep it conflicted",
			out: "# branch.oid 4f2a9c\n# branch.head main\n" +
				"u AA N... 100644 100644 100644 100644 aaa bbb ccc conflicted.go\n? notes.md\n",
			want: Status{Head: "4f2a9c", Branch: "main", Dirty: true, Conflicted: true},
		},
		{
			name: "untracked entry marks dirty",
			out:  "# branch.oid 4f2a9c\n# branch.head main\n? notes.md\n",
			want: Status{Head: "4f2a9c", Branch: "main", Dirty: true},
		},
		{
			name: "empty output",
			out:  "",
			want: Status{},
		},
		{
			name: "carriage returns are tolerated",
			out:  "# branch.oid 4f2a9c\r\n# branch.head main\r\n# branch.upstream origin/main\r\n",
			want: Status{Head: "4f2a9c", Branch: "main", Upstream: "origin/main"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, ParsePorcelainV2(tt.out))
		})
	}
}

func TestParsePorcelainV2IgnoresBranchAB(t *testing.T) {
	// branch.ab is computed before any fetch, so it is stale exactly when it
	// would matter. AheadBehind is the source of truth instead.
	status := ParsePorcelainV2("# branch.oid 4f2a9c\n# branch.head main\n# branch.upstream origin/main\n# branch.ab +9 -9\n")
	assert.Equal(t, Status{Head: "4f2a9c", Branch: "main", Upstream: "origin/main"}, status)
}

func TestStatusUnborn(t *testing.T) {
	assert.True(t, ParsePorcelainV2("# branch.oid (initial)\n# branch.head main\n").Unborn())
	assert.False(t, ParsePorcelainV2("# branch.oid 4f2a9c\n# branch.head main\n").Unborn())
}

func TestInspectRunsReadOnlyPlumbing(t *testing.T) {
	ex := &scriptedExecutor{results: map[string]*executor.Result{
		"status": {ExitCode: 0, Stdout: "# branch.oid 4f2a9c\n# branch.head main\n# branch.upstream origin/main\n"},
	}}

	status, err := Inspect(context.Background(), ex, "/repo")
	require.NoError(t, err)
	assert.Equal(t, "main", status.Branch)
	assert.Equal(t, "origin/main", status.Upstream)
	require.Len(t, ex.calls, 1)
	assert.Equal(t, []string{"status", "--porcelain=v2", "--branch"}, ex.calls[0])
}

func TestInspectReportsFailure(t *testing.T) {
	t.Run("non-zero exit", func(t *testing.T) {
		ex := &scriptedExecutor{results: map[string]*executor.Result{
			"status": {ExitCode: 128, Stderr: "fatal: not a git repository\n"},
		}}
		_, err := Inspect(context.Background(), ex, "/repo")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "not a git repository")
	})

	t.Run("executor error", func(t *testing.T) {
		ex := &scriptedExecutor{err: errors.New("exec boom")}
		_, err := Inspect(context.Background(), ex, "/repo")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "exec boom")
	})
}

func TestAheadBehind(t *testing.T) {
	tests := []struct {
		name       string
		stdout     string
		exitCode   int
		stderr     string
		wantAhead  int
		wantBehind int
		wantErr    string
	}{
		{name: "up to date", stdout: "0\t0\n"},
		{name: "ahead only", stdout: "3\t0\n", wantAhead: 3},
		{name: "behind only", stdout: "0\t5\n", wantBehind: 5},
		{name: "diverged", stdout: "2\t7\n", wantAhead: 2, wantBehind: 7},
		{name: "no upstream", exitCode: 128, stderr: "fatal: no upstream configured\n", wantErr: "no upstream configured"},
		{name: "unparsable", stdout: "who knows\n", wantErr: "unexpected rev-list output"},
		{name: "short output", stdout: "4\n", wantErr: "unexpected rev-list output"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ex := &scriptedExecutor{results: map[string]*executor.Result{
				"rev-list": {ExitCode: tt.exitCode, Stdout: tt.stdout, Stderr: tt.stderr},
			}}

			ahead, behind, err := AheadBehind(context.Background(), ex, "/repo")
			if tt.wantErr != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.wantAhead, ahead)
			assert.Equal(t, tt.wantBehind, behind)
			assert.Equal(t, []string{"rev-list", "--left-right", "--count", "HEAD...@{u}"}, ex.calls[0])
		})
	}
}

func TestFastForwardUsesFFOnly(t *testing.T) {
	ex := &scriptedExecutor{}
	_, err := FastForward(context.Background(), ex, "/repo")
	require.NoError(t, err)
	require.Len(t, ex.calls, 1)
	assert.Equal(t, []string{"merge", "--ff-only", "@{u}"}, ex.calls[0],
		"a merge commit must never be possible")
}

func TestFetchTouchesOnlyRemoteRefs(t *testing.T) {
	ex := &scriptedExecutor{}
	_, err := Fetch(context.Background(), ex, "/repo")
	require.NoError(t, err)
	require.Len(t, ex.calls, 1)
	assert.Equal(t, []string{"fetch"}, ex.calls[0])
}

func TestNoPlumbingRebasesOrStashes(t *testing.T) {
	ex := &scriptedExecutor{results: map[string]*executor.Result{
		"status":   {Stdout: "# branch.oid a\n# branch.head main\n# branch.upstream origin/main\n"},
		"rev-list": {Stdout: "0\t1\n"},
	}}

	ctx := context.Background()
	_, err := Inspect(ctx, ex, "/repo")
	require.NoError(t, err)
	_, err = Fetch(ctx, ex, "/repo")
	require.NoError(t, err)
	_, _, err = AheadBehind(ctx, ex, "/repo")
	require.NoError(t, err)
	_, err = FastForward(ctx, ex, "/repo")
	require.NoError(t, err)

	for _, call := range ex.calls {
		joined := strings.Join(call, " ")
		for _, forbidden := range []string{"rebase", "stash", "checkout", "reset", "pull"} {
			assert.NotContains(t, joined, forbidden, "gitstate must never run git %s", forbidden)
		}
	}
}

func TestSyncPlumbingRunsOnlyWhatItPromises(t *testing.T) {
	const repo = "/repo"
	ctx := context.Background()
	tests := []struct {
		name string
		run  func(ex executor.Executor) error
		want []string // the last command; the ones before it only read
	}{
		{
			"FetchOrigin",
			func(ex executor.Executor) error { _, err := FetchOrigin(ctx, ex, repo); return err },
			[]string{"fetch", "origin"},
		},
		{
			"DefaultBranch",
			func(ex executor.Executor) error { _, err := DefaultBranch(ctx, ex, repo); return err },
			[]string{"for-each-ref", "--format=%(symref)", "refs/remotes/origin/HEAD"},
		},
		{
			"RecordDefaultBranch",
			func(ex executor.Executor) error { _, err := RecordDefaultBranch(ctx, ex, repo); return err },
			[]string{"remote", "set-head", "origin", "--auto"},
		},
		{
			"RefExists",
			func(ex executor.Executor) error { _, err := RefExists(ctx, ex, repo, BranchRef("main")); return err },
			[]string{"rev-parse", "--verify", "--quiet", "refs/heads/main^{commit}"},
		},
		{
			"ShareHistory",
			func(ex executor.Executor) error {
				_, err := ShareHistory(ctx, ex, repo, "HEAD", BranchRef("main"))
				return err
			},
			[]string{"merge-base", "HEAD", "refs/heads/main"},
		},
		{
			"OperationInProgress",
			func(ex executor.Executor) error { _, err := OperationInProgress(ctx, ex, repo); return err },
			[]string{"rev-parse", "--absolute-git-dir"},
		},
		{
			"Compare",
			func(ex executor.Executor) error {
				_, _, err := Compare(ctx, ex, repo, BranchRef("main"), OriginRef("main"))
				return err
			},
			[]string{"rev-list", "--left-right", "--count", "refs/heads/main...refs/remotes/origin/main"},
		},
		{
			"FastForwardTo",
			func(ex executor.Executor) error {
				_, err := FastForwardTo(ctx, ex, repo, OriginRef("main"))
				return err
			},
			[]string{"merge", "--ff-only", "--no-autostash", "--no-overwrite-ignore", "refs/remotes/origin/main"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ex := &scriptedExecutor{results: map[string]*executor.Result{
				"rev-list":  {Stdout: "0\t0\n"},
				"rev-parse": {Stdout: t.TempDir()},
			}}
			require.NoError(t, tt.run(ex))
			require.NotEmpty(t, ex.calls)
			last := len(ex.calls) - 1
			assert.Equal(t, tt.want, ex.calls[last])
			for _, call := range ex.calls[:last] {
				assert.Equal(t, "rev-parse", call[0])
			}

			boom := errors.New("exec boom")
			require.ErrorIs(t, tt.run(&scriptedExecutor{err: boom}), boom)
		})
	}
}

func TestDefaultBranchParsing(t *testing.T) {
	tests := []struct {
		name    string
		result  executor.Result
		want    string
		wantErr string
	}{
		{name: "recorded", result: executor.Result{Stdout: "refs/remotes/origin/main\n"}, want: "main"},
		{name: "name containing a slash", result: executor.Result{Stdout: "refs/remotes/origin/release/2.x\n"}, want: "release/2.x"},
		{name: "nothing recorded"},
		{name: "recorded as a commit instead of a branch", result: executor.Result{Stdout: "\n"}},
		{name: "not a branch of origin", result: executor.Result{Stdout: "refs/heads/main\n"}},
		{name: "a branch of another remote", result: executor.Result{Stdout: "refs/remotes/upstream/main\n"}},
		{name: "name starting with a dash", result: executor.Result{Stdout: "refs/remotes/origin/--force\n"}, wantErr: `unsafe default branch name "--force"`},
		{name: "git fails", result: executor.Result{ExitCode: 128, Stderr: "fatal: not a git repository\n"}, wantErr: "not a git repository"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ex := &scriptedExecutor{results: map[string]*executor.Result{"for-each-ref": &tt.result}}
			branch, err := DefaultBranch(context.Background(), ex, "/repo")
			assert.Equal(t, tt.want, branch)
			if tt.wantErr != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.wantErr)
				return
			}
			require.NoError(t, err)
		})
	}
}

// TestRefQuestionsTellNoFromFailure: git answers "no" with exit code 1, which
// is also what the executor reports for a command it did not get to run.
func TestRefQuestionsTellNoFromFailure(t *testing.T) {
	questions := map[string]func(context.Context, executor.Executor) (bool, error){
		"rev-parse": func(ctx context.Context, ex executor.Executor) (bool, error) {
			return RefExists(ctx, ex, "/repo", BranchRef("main"))
		},
		"merge-base": func(ctx context.Context, ex executor.Executor) (bool, error) {
			return ShareHistory(ctx, ex, "/repo", "HEAD", BranchRef("main"))
		},
	}

	for command, ask := range questions {
		t.Run(command, func(t *testing.T) {
			answer := func(ctx context.Context, result executor.Result) (bool, error) {
				return ask(ctx, &scriptedExecutor{results: map[string]*executor.Result{command: &result}})
			}

			yes, err := answer(context.Background(), executor.Result{Stdout: "4f2a9c"})
			require.NoError(t, err)
			assert.True(t, yes)

			yes, err = answer(context.Background(), executor.Result{ExitCode: 1})
			require.NoError(t, err)
			assert.False(t, yes)

			_, err = answer(context.Background(), executor.Result{ExitCode: 128, Stderr: "fatal: not a git repository\n"})
			require.Error(t, err)
			assert.Contains(t, err.Error(), "not a git repository")

			_, err = answer(context.Background(), executor.Result{ExitCode: 124, TimedOut: true})
			require.Error(t, err)

			cancelled, cancel := context.WithCancel(context.Background())
			cancel()
			_, err = answer(cancelled, executor.Result{ExitCode: 1})
			require.ErrorIs(t, err, context.Canceled)
		})
	}
}

func TestOperationInProgressMarkers(t *testing.T) {
	tests := []struct {
		name    string
		markers []string
		want    string
	}{
		{"nothing", nil, ""},
		{"rebase", []string{"rebase-merge/done"}, "rebase"},
		{"rebase with the apply backend", []string{"rebase-apply/rebasing"}, "rebase"},
		{"am", []string{"rebase-apply/applying"}, "am"},
		{"merge", []string{"MERGE_HEAD"}, "merge"},
		{"cherry-pick", []string{"CHERRY_PICK_HEAD"}, "cherry-pick"},
		{"revert", []string{"REVERT_HEAD"}, "revert"},
		{"between two commits of a series", []string{"sequencer/todo"}, "cherry-pick or revert"},
		{"bisect", []string{"BISECT_LOG"}, "bisect"},
		{"a rebase outranks the cherry-pick it runs", []string{"CHERRY_PICK_HEAD", "rebase-merge/done"}, "rebase"},
		{"a cherry-pick outranks the series it belongs to", []string{"CHERRY_PICK_HEAD", "sequencer/todo"}, "cherry-pick"},
		{"leftovers of finished operations", []string{"ORIG_HEAD", "FETCH_HEAD", "MERGE_MSG", "AUTO_MERGE", "REBASE_HEAD"}, ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gitDir := t.TempDir()
			for _, marker := range tt.markers {
				path := filepath.Join(gitDir, filepath.FromSlash(marker))
				require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
				require.NoError(t, os.WriteFile(path, nil, 0o644))
			}
			ex := &scriptedExecutor{results: map[string]*executor.Result{"rev-parse": {Stdout: gitDir + "\n"}}}

			operation, err := OperationInProgress(context.Background(), ex, "/repo")
			require.NoError(t, err)
			assert.Equal(t, tt.want, operation)
		})
	}

	t.Run("not a repository", func(t *testing.T) {
		ex := &scriptedExecutor{results: map[string]*executor.Result{"rev-parse": {ExitCode: 128, Stderr: "fatal: not a git repository\n"}}}
		_, err := OperationInProgress(context.Background(), ex, "/repo")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "not a git repository")
	})
}

// gitRepo is a throwaway repository for what argv cannot prove: how git itself
// answers.
type gitRepo struct {
	t   *testing.T
	dir string
}

// newGitRepo creates a repository on main with one commit, isolated from the
// git configuration of the machine and from the repository the test runs in.
func newGitRepo(t *testing.T, initOptions ...string) gitRepo {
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
		"GIT_EDITOR":          "true",
		// Background maintenance would race with the removal of the temp dir.
		"GIT_CONFIG_COUNT":   "1",
		"GIT_CONFIG_KEY_0":   "maintenance.auto",
		"GIT_CONFIG_VALUE_0": "false",
	} {
		t.Setenv(name, value)
	}

	r := gitRepo{t: t, dir: t.TempDir()}
	_, err := r.run(append([]string{"init", "--quiet", "--initial-branch=main"}, initOptions...)...)
	if err != nil && len(initOptions) > 0 {
		t.Skipf("this git does not support %v", initOptions)
	}
	require.NoError(t, err)
	r.commit("story.txt", "base\n")
	return r
}

func (r gitRepo) clone() gitRepo {
	r.t.Helper()
	clone := gitRepo{t: r.t, dir: filepath.Join(r.t.TempDir(), "clone")}
	r.git("clone", "--quiet", r.dir, clone.dir)
	return clone
}

func (r gitRepo) run(args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = r.dir
	out, err := cmd.Output()
	return strings.TrimSpace(string(out)), err
}

func (r gitRepo) git(args ...string) string {
	r.t.Helper()
	out, err := r.run(args...)
	require.NoError(r.t, err, "git %s", strings.Join(args, " "))
	return out
}

// stops runs a command that is meant to stop halfway.
func (r gitRepo) stops(args ...string) {
	r.t.Helper()
	_, err := r.run(args...)
	require.Error(r.t, err, "git %s", strings.Join(args, " "))
}

func (r gitRepo) write(name, content string) {
	r.t.Helper()
	require.NoError(r.t, os.WriteFile(filepath.Join(r.dir, filepath.FromSlash(name)), []byte(content), 0o644))
}

func (r gitRepo) read(name string) string {
	r.t.Helper()
	content, err := os.ReadFile(filepath.Join(r.dir, filepath.FromSlash(name)))
	require.NoError(r.t, err)
	return string(content)
}

func (r gitRepo) commit(name, content string) {
	r.t.Helper()
	r.write(name, content)
	r.git("add", "--force", name)
	r.git("commit", "--quiet", "--message", "change "+name)
}

var shell = executor.NewShellExecutor()

func TestDefaultBranchOfAClone(t *testing.T) {
	ctx := context.Background()
	defaultBranch := func(t *testing.T, r gitRepo) string {
		t.Helper()
		branch, err := DefaultBranch(ctx, shell, r.dir)
		require.NoError(t, err)
		return branch
	}

	t.Run("recorded by the clone, read without the remote", func(t *testing.T) {
		r := newGitRepo(t).clone()
		r.git("remote", "set-url", "origin", filepath.Join(t.TempDir(), "gone"))
		assert.Equal(t, "main", defaultBranch(t, r))
	})

	t.Run("name containing a slash", func(t *testing.T) {
		origin := newGitRepo(t)
		origin.git("branch", "--move", "release/2.x")
		assert.Equal(t, "release/2.x", defaultBranch(t, origin.clone()))
	})

	t.Run("name starting with a dash", func(t *testing.T) {
		origin := newGitRepo(t)
		origin.git("update-ref", "refs/heads/--force", "HEAD")
		origin.git("symbolic-ref", "HEAD", "refs/heads/--force")
		r := newGitRepo(t)
		r.git("remote", "add", "origin", origin.dir)
		r.git("fetch", "--quiet", "origin")
		r.git("symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/--force")

		branch, err := DefaultBranch(ctx, shell, r.dir)
		require.Error(t, err)
		assert.Empty(t, branch)
	})

	t.Run("missing, then recorded", func(t *testing.T) {
		r := newGitRepo(t).clone()
		r.git("remote", "set-head", "origin", "--delete")
		assert.Empty(t, defaultBranch(t, r))

		result, err := RecordDefaultBranch(ctx, shell, r.dir)
		require.NoError(t, err)
		assert.Zero(t, result.ExitCode)
		assert.Equal(t, "main", defaultBranch(t, r))
	})

	t.Run("dangling, then recorded", func(t *testing.T) {
		origin := newGitRepo(t)
		r := origin.clone()
		origin.git("branch", "--move", "trunk")
		r.git("update-ref", "-d", OriginRef("main"))
		assert.Empty(t, defaultBranch(t, r))

		_, err := FetchOrigin(ctx, shell, r.dir)
		require.NoError(t, err)
		result, err := RecordDefaultBranch(ctx, shell, r.dir)
		require.NoError(t, err)
		assert.Zero(t, result.ExitCode)
		assert.Equal(t, "trunk", defaultBranch(t, r))
	})

	t.Run("no origin", func(t *testing.T) {
		r := newGitRepo(t)
		assert.Empty(t, defaultBranch(t, r))
		result, err := RecordDefaultBranch(ctx, shell, r.dir)
		require.NoError(t, err)
		assert.NotZero(t, result.ExitCode)
	})
}

func TestRefExistsInARepository(t *testing.T) {
	r := newGitRepo(t)
	r.git("tag", "a-file", r.git("rev-parse", "HEAD:story.txt"))

	for ref, want := range map[string]bool{
		BranchRef("main"):                          true,
		BranchRef("missing"):                       false,
		OriginRef("main"):                          false,
		"refs/tags/a-file":                         false,
		"4f2a9c01b3d54f2a9c01b3d54f2a9c01b3d54f2a": false,
	} {
		exists, err := RefExists(context.Background(), shell, r.dir, ref)
		require.NoError(t, err, ref)
		assert.Equal(t, want, exists, ref)
	}
}

func TestShareHistoryInARepository(t *testing.T) {
	r := newGitRepo(t)
	r.git("switch", "--quiet", "--create", "feature")
	r.commit("feature.txt", "feature\n")
	r.git("switch", "--quiet", "--orphan", "gh-pages")
	r.commit("index.html", "pages\n")

	shared, err := ShareHistory(context.Background(), shell, r.dir, BranchRef("feature"), BranchRef("main"))
	require.NoError(t, err)
	assert.True(t, shared)

	shared, err = ShareHistory(context.Background(), shell, r.dir, BranchRef("gh-pages"), BranchRef("main"))
	require.NoError(t, err)
	assert.False(t, shared)

	_, err = ShareHistory(context.Background(), shell, r.dir, BranchRef("missing"), BranchRef("main"))
	require.Error(t, err)
}

// TestCompareNamedRefs compares branches that are not checked out.
func TestCompareNamedRefs(t *testing.T) {
	origin := newGitRepo(t)
	r := origin.clone()
	r.commit("one.txt", "1\n")
	r.commit("two.txt", "2\n")
	origin.commit("three.txt", "3\n")
	r.git("fetch", "--quiet")
	r.git("switch", "--quiet", "--create", "feature", OriginRef("main"))

	ahead, behind, err := Compare(context.Background(), shell, r.dir, BranchRef("main"), OriginRef("main"))
	require.NoError(t, err)
	assert.Equal(t, 2, ahead)
	assert.Equal(t, 1, behind)

	ahead, behind, err = Compare(context.Background(), shell, r.dir, OriginRef("main"), BranchRef("main"))
	require.NoError(t, err)
	assert.Equal(t, 1, ahead)
	assert.Equal(t, 2, behind)

	_, _, err = Compare(context.Background(), shell, r.dir, BranchRef("missing"), OriginRef("main"))
	require.Error(t, err)
}

func TestFastForwardToInARepository(t *testing.T) {
	ctx := context.Background()
	// behindClone lacks one commit of origin, which changes story.txt and adds
	// .env.
	behindClone := func(t *testing.T) gitRepo {
		t.Helper()
		origin := newGitRepo(t)
		r := origin.clone()
		origin.write(".env", "theirs\n")
		origin.git("add", ".env")
		origin.commit("story.txt", "theirs\n")
		r.git("fetch", "--quiet")
		return r
	}

	t.Run("advances the branch", func(t *testing.T) {
		r := behindClone(t)
		r.git("branch", "--unset-upstream")
		result, err := FastForwardTo(ctx, shell, r.dir, OriginRef("main"))
		require.NoError(t, err)
		assert.Zero(t, result.ExitCode)
		assert.Equal(t, r.git("rev-parse", OriginRef("main")), r.git("rev-parse", BranchRef("main")))
		assert.Equal(t, "theirs\n", r.read("story.txt"))
	})

	refusals := []struct {
		name     string
		obstruct func(gitRepo)
		file     string
		want     string
	}{
		{
			"diverged",
			func(r gitRepo) { r.commit("other.txt", "mine\n") },
			"other.txt", "mine\n",
		},
		{
			"an untracked file is in the way",
			func(r gitRepo) { r.write(".env", "mine\n") },
			".env", "mine\n",
		},
		{
			"an ignored file is in the way",
			func(r gitRepo) { r.write(".git/info/exclude", ".env\n"); r.write(".env", "mine\n") },
			".env", "mine\n",
		},
		{
			"local changes are in the way",
			func(r gitRepo) { r.write("story.txt", "mine\n") },
			"story.txt", "mine\n",
		},
		{
			"local changes are in the way, with merge.autoStash",
			func(r gitRepo) { r.git("config", "merge.autoStash", "true"); r.write("story.txt", "mine\n") },
			"story.txt", "mine\n",
		},
	}
	for _, tt := range refusals {
		t.Run("refuses: "+tt.name, func(t *testing.T) {
			r := behindClone(t)
			tt.obstruct(r)
			head := r.git("rev-parse", "HEAD")

			result, err := FastForwardTo(ctx, shell, r.dir, OriginRef("main"))
			require.NoError(t, err)
			assert.NotZero(t, result.ExitCode)
			assert.Equal(t, head, r.git("rev-parse", "HEAD"))
			assert.Equal(t, tt.want, r.read(tt.file))
			assert.Empty(t, r.git("stash", "list"))
		})
	}
}

func TestFastForwardToNeedsACommitToStartFrom(t *testing.T) {
	origin := newGitRepo(t)
	origin.commit(".env", "theirs\n")
	r := origin.clone()
	r.git("switch", "--quiet", "--orphan", "empty")
	r.write(".git/info/exclude", ".env\n")
	r.write(".env", "mine\n")

	_, err := FastForwardTo(context.Background(), shell, r.dir, OriginRef("main"))
	require.Error(t, err, "git merge overwrites ignored files on a branch without commits, whatever its options say")
	assert.Equal(t, "mine\n", r.read(".env"))
}

// doneButFailedExecutor reports a merge as failed although it is complete, as
// happens when a hook leaves a process running.
type doneButFailedExecutor struct{ executor.Executor }

func (d doneButFailedExecutor) ExecuteArgs(ctx context.Context, name string, args []string, opts executor.Options) (*executor.Result, error) {
	result, err := d.Executor.ExecuteArgs(ctx, name, args, opts)
	if err == nil && args[0] == "merge" {
		return &executor.Result{ExitCode: 1}, nil
	}
	return result, err
}

func TestFastForwardToGoesByWhereTheBranchIs(t *testing.T) {
	origin := newGitRepo(t)
	r := origin.clone()
	origin.commit("story.txt", "theirs\n")
	r.git("fetch", "--quiet")

	result, err := FastForwardTo(context.Background(), doneButFailedExecutor{shell}, r.dir, OriginRef("main"))
	require.NoError(t, err)
	assert.Zero(t, result.ExitCode)
	assert.Equal(t, r.git("rev-parse", OriginRef("main")), r.git("rev-parse", "HEAD"))
}

func TestRemoteDefaultBranch(t *testing.T) {
	ctx := context.Background()
	origin := newGitRepo(t)
	r := origin.clone()
	origin.git("branch", "--move", "main", "release/1.x")

	branch, err := RemoteDefaultBranch(ctx, shell, r.dir)
	require.NoError(t, err)
	assert.Equal(t, "release/1.x", branch)
	recorded, err := DefaultBranch(ctx, shell, r.dir)
	require.NoError(t, err)
	assert.Equal(t, "main", recorded, "asking records nothing")

	origin.git("symbolic-ref", "HEAD", "refs/heads/gone")
	branch, err = RemoteDefaultBranch(ctx, shell, r.dir)
	require.NoError(t, err)
	assert.Empty(t, branch)

	r.git("remote", "set-url", "origin", filepath.Join(r.dir, "missing"))
	_, err = RemoteDefaultBranch(ctx, shell, r.dir)
	require.Error(t, err)
}

func TestHasOriginBranches(t *testing.T) {
	ctx := context.Background()
	origin := newGitRepo(t)
	for dir, want := range map[string]bool{origin.dir: false, origin.clone().dir: true} {
		has, err := HasOriginBranches(ctx, shell, dir)
		require.NoError(t, err)
		assert.Equal(t, want, has)
	}
}

func TestCheckoutOf(t *testing.T) {
	ctx := context.Background()
	r := newGitRepo(t)
	main := r.git("rev-parse", "main")
	r.git("switch", "--quiet", "--create", "feature/x")
	r.commit("story.txt", "feature\n")

	checkout, err := CheckoutOf(ctx, shell, r.dir, "main")
	require.NoError(t, err)
	assert.Equal(t, Checkout{Commit: main}, checkout)

	other, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	other = filepath.Join(other, "with a space")
	r.git("worktree", "add", "--quiet", other, "main")
	checkout, err = CheckoutOf(ctx, shell, r.dir, "main")
	require.NoError(t, err)
	assert.Equal(t, Checkout{Commit: main, Worktree: other}, checkout)
}

func TestIsShallow(t *testing.T) {
	ctx := context.Background()
	origin := newGitRepo(t)
	origin.commit("story.txt", "second\n")
	shallow := gitRepo{t: t, dir: filepath.Join(t.TempDir(), "shallow")}
	origin.git("clone", "--quiet", "--depth", "1", "file://"+origin.dir, shallow.dir)

	for dir, want := range map[string]bool{origin.dir: false, shallow.dir: true} {
		got, err := IsShallow(ctx, shell, dir)
		require.NoError(t, err)
		assert.Equal(t, want, got)
	}
}

func TestQuestionsReportFailure(t *testing.T) {
	ctx := context.Background()
	failing := &scriptedExecutor{results: map[string]*executor.Result{}}
	for _, command := range []string{"ls-remote", "for-each-ref", "rev-parse"} {
		failing.results[command] = &executor.Result{ExitCode: 128, Stderr: "fatal: boom\n"}
	}
	boom := errors.New("exec boom")
	for name, ask := range map[string]func(executor.Executor) error{
		"RemoteDefaultBranch": func(ex executor.Executor) error { _, err := RemoteDefaultBranch(ctx, ex, "/repo"); return err },
		"HasOriginBranches":   func(ex executor.Executor) error { _, err := HasOriginBranches(ctx, ex, "/repo"); return err },
		"CheckoutOf":          func(ex executor.Executor) error { _, err := CheckoutOf(ctx, ex, "/repo", "main"); return err },
		"IsShallow":           func(ex executor.Executor) error { _, err := IsShallow(ctx, ex, "/repo"); return err },
	} {
		require.ErrorContains(t, ask(failing), "fatal: boom", name)
		require.ErrorIs(t, ask(&scriptedExecutor{err: boom}), boom, name)
	}
}

// newDisagreement is on main, which changes the same line as the first of the
// two commits of branch theirs.
func newDisagreement(t *testing.T, initOptions ...string) gitRepo {
	t.Helper()
	r := newGitRepo(t, initOptions...)
	r.git("switch", "--quiet", "--create", "theirs")
	r.commit("story.txt", "theirs\n")
	r.commit("second.txt", "second\n")
	r.git("switch", "--quiet", "main")
	r.commit("story.txt", "ours\n")
	return r
}

func (r gitRepo) resolve() {
	r.t.Helper()
	r.write("story.txt", "resolved\n")
	r.git("add", "story.txt")
}

func operationOf(t *testing.T, r gitRepo) string {
	t.Helper()
	operation, err := OperationInProgress(context.Background(), shell, r.dir)
	require.NoError(t, err)
	return operation
}

func TestOperationInProgressInARepository(t *testing.T) {
	tests := []struct {
		name  string
		start func(gitRepo)
		want  string
		abort []string
	}{
		{"merge", func(r gitRepo) { r.stops("merge", "theirs") }, "merge", []string{"merge", "--abort"}},
		{"rebase", func(r gitRepo) { r.stops("rebase", "theirs") }, "rebase", []string{"rebase", "--abort"}},
		{"rebase with the apply backend", func(r gitRepo) { r.stops("rebase", "--apply", "theirs") }, "rebase", []string{"rebase", "--abort"}},
		{
			"am",
			func(r gitRepo) {
				patch := filepath.Join(r.t.TempDir(), "patch")
				require.NoError(r.t, os.WriteFile(patch, []byte(r.git("format-patch", "--stdout", "-1", "theirs~1")+"\n"), 0o644))
				r.stops("am", "--quiet", patch)
			},
			"am",
			[]string{"am", "--abort"},
		},
		{"cherry-pick", func(r gitRepo) { r.stops("cherry-pick", "theirs~1") }, "cherry-pick", []string{"cherry-pick", "--abort"}},
		{"revert", func(r gitRepo) { r.git("revert", "--no-commit", "HEAD") }, "revert", []string{"revert", "--abort"}},
		{
			"between two commits of a series",
			func(r gitRepo) {
				r.stops("cherry-pick", "main..theirs")
				r.resolve()
				r.git("commit", "--quiet", "--message", "resolved")
			},
			"cherry-pick or revert",
			[]string{"cherry-pick", "--quit"},
		},
		{"bisect", func(r gitRepo) { r.git("bisect", "start") }, "bisect", []string{"bisect", "reset"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := newDisagreement(t)
			require.Empty(t, operationOf(t, r))
			tt.start(r)
			assert.Equal(t, tt.want, operationOf(t, r))
			r.git(tt.abort...)
			assert.Empty(t, operationOf(t, r))
		})
	}

	t.Run("a resolved merge has no unmerged entries but is unfinished", func(t *testing.T) {
		r := newDisagreement(t)
		r.stops("merge", "theirs")
		status, err := Inspect(context.Background(), shell, r.dir)
		require.NoError(t, err)
		assert.True(t, status.Conflicted)

		r.resolve()
		status, err = Inspect(context.Background(), shell, r.dir)
		require.NoError(t, err)
		assert.False(t, status.Conflicted)
		assert.Equal(t, "merge", operationOf(t, r))
	})

	t.Run("a linked worktree has operations of its own", func(t *testing.T) {
		r := newDisagreement(t)
		linked := gitRepo{t: t, dir: filepath.Join(t.TempDir(), "linked")}
		r.git("worktree", "add", "--quiet", "-b", "linked", linked.dir)

		linked.stops("merge", "theirs")
		assert.Equal(t, "merge", operationOf(t, linked))
		assert.Empty(t, operationOf(t, r))

		linked.git("merge", "--abort")
		r.stops("cherry-pick", "theirs~1")
		assert.Empty(t, operationOf(t, linked))
		assert.Equal(t, "cherry-pick", operationOf(t, r))
	})
}

// TestOperationInProgressWithReftable covers the ref storage that keeps
// CHERRY_PICK_HEAD and REVERT_HEAD in its tables instead of in files.
func TestOperationInProgressWithReftable(t *testing.T) {
	for name, start := range map[string]func(gitRepo){
		"merge":       func(r gitRepo) { r.stops("merge", "theirs") },
		"rebase":      func(r gitRepo) { r.stops("rebase", "theirs") },
		"cherry-pick": func(r gitRepo) { r.stops("cherry-pick", "theirs~1"); r.resolve() },
		"revert":      func(r gitRepo) { r.git("revert", "--no-commit", "HEAD") },
	} {
		t.Run(name, func(t *testing.T) {
			r := newDisagreement(t, "--ref-format=reftable")
			require.Empty(t, operationOf(t, r))
			linked := gitRepo{t: t, dir: filepath.Join(t.TempDir(), "linked")}
			r.git("worktree", "add", "--quiet", "-b", "linked", linked.dir)

			start(linked)
			assert.Equal(t, name, operationOf(t, linked))
			assert.Empty(t, operationOf(t, r))
			start(r)
			assert.Equal(t, name, operationOf(t, r))
		})
	}
}

func TestFirstLine(t *testing.T) {
	tests := []struct {
		in   string
		want string
	}{
		{in: "fatal: boom\nhint: try again\n", want: "fatal: boom"},
		{in: "\n\n  fatal: indented\n", want: "fatal: indented"},
		{in: "", want: ""},
		{in: "\n\n", want: ""},
	}
	for _, tt := range tests {
		assert.Equal(t, tt.want, FirstLine(tt.in))
	}
}
