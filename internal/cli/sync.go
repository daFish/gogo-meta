package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode"

	"github.com/daFish/gogo-meta/internal/config"
	"github.com/daFish/gogo-meta/internal/executor"
	"github.com/daFish/gogo-meta/internal/gitstate"
	"github.com/daFish/gogo-meta/internal/gitwork"
	"github.com/spf13/cobra"
)

const (
	interruptedMsg          = "interrupted before anything was changed"
	unknownDefaultBranchMsg = `cannot determine the default branch of origin — set it with "git remote set-head origin <branch>"`
	noOriginBranchesMsg     = "origin has no commits yet"
	stashKeptMsg            = "local changes kept in the stash"

	// stashMessage marks the stash entries gogo sync makes, followed by where
	// the changes were made.
	stashMessage = "gogo sync: local changes on "
)

type syncOptions struct {
	updateOptions
	Rebase *bool // nil when --rebase was not passed
}

// rebaseWorkingBranch decides whether working branches are rebased, from the
// first source that sets it: the flag, the sync block of the merged config, and
// the built-in default, which is off.
func (o syncOptions) rebaseWorkingBranch(cfg config.MetaConfig) bool {
	if o.Rebase != nil {
		return *o.Rebase
	}
	rebase, _ := cfg.Sync.RebaseWorkingBranch()
	return rebase
}

func newSyncCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "sync",
		Short: "Update the default branch of every project and put your work back on top",
		Long: `Converge the working copy like gogo update, but fast-forward the default branch
of every project instead of the branch it is on.

Projects that moved are renamed to their configured path and projects that are
missing are cloned. In the rest, uncommitted changes are stashed, the default
branch is fast-forwarded to origin, and your branch and your changes are
restored. A project with nothing to update is not touched.

With --rebase, or sync.rebase in the configuration, the branch you are on is
rebased onto the default branch as well. Conflicts are left for you to resolve;
the next step for each affected project is printed after the summary.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			opts, err := readSyncOptions(cmd)
			if err != nil {
				return err
			}
			cwd, err := os.Getwd()
			if err != nil {
				return err
			}
			return exitOnFailure(runSync(cmd.Context(), newShellExecutor(), cwd, opts))
		},
	}

	addUpdateFlags(cmd)
	cmd.Flags().Bool("rebase", false, "Rebase working branches onto the updated default branch (default: sync.rebase, or off)")
	return cmd
}

func readSyncOptions(cmd *cobra.Command) (syncOptions, error) {
	shared, err := readUpdateOptions(cmd)
	if err != nil {
		return syncOptions{}, err
	}
	opts := syncOptions{updateOptions: shared}

	if value, passed := passedFlag(cmd, "rebase"); passed {
		rebase, err := strconv.ParseBool(value)
		if err != nil {
			return syncOptions{}, err
		}
		opts.Rebase = &rebase
	}
	return opts, nil
}

func runSync(ctx context.Context, ex executor.Executor, cwd string, opts syncOptions) (int, error) {
	return converge(ctx, backgroundGit{ex}, cwd, opts.updateOptions, func(cfg config.MetaConfig) pullStrategy {
		syncer := &projectSyncer{rebaseWorkingBranch: opts.rebaseWorkingBranch(cfg)}
		return pullStrategy{label: "Syncing", pull: syncer.sync}
	})
}

// backgroundGit runs git without the locks it can do without. Otherwise a git
// status in one project gets in the way of a project nested in it, which another
// worker is busy with.
type backgroundGit struct{ executor.Executor }

func (b backgroundGit) ExecuteArgs(ctx context.Context, name string, args []string, opts executor.Options) (*executor.Result, error) {
	if len(opts.Env) == 0 {
		opts.Env = os.Environ()
	}
	opts.Env = append(slices.Clone(opts.Env), "GIT_OPTIONAL_LOCKS=0")
	return b.Executor.ExecuteArgs(ctx, name, args, opts)
}

// projectSyncer updates the default branch of a project and puts the work in
// progress back where it was.
type projectSyncer struct {
	rebaseWorkingBranch bool

	// A rebase creates commits, and signing prompts expect one at a time.
	rebasing sync.Mutex
	// One *sync.Mutex per repository, by its git directory.
	repositories sync.Map
	// The ids of the stash entries this run made.
	stashed sync.Map
}

// sync brings one project up to date.
func (s *projectSyncer) sync(ctx context.Context, ex executor.Executor, dir string, dryRun bool) pullOutcome {
	unlock, err := s.lockRepository(ctx, ex, dir)
	if err != nil {
		return untouched(ctx, err)
	}
	defer unlock()

	outcome := s.syncLocked(ctx, ex, dir, dryRun)
	if outcome.nextStep == "" {
		outcome.nextStep = s.leftoverStep(ctx, ex, dir)
	}
	return outcome
}

// syncLocked is sync for the only one at work in the repository. Until execute
// it only inspects and fetches, so every outcome before that leaves the working
// copy as it was.
func (s *projectSyncer) syncLocked(ctx context.Context, ex executor.Executor, dir string, dryRun bool) pullOutcome {
	if ctx.Err() != nil {
		return pullOutcome{class: outcomeFailed, message: interruptedMsg}
	}
	status, err := inspectForSync(ctx, ex, dir)
	if err != nil {
		return untouched(ctx, err)
	}
	if dryRun {
		return s.preview(ctx, ex, dir, status)
	}

	defaultBranch, err := fetchDefaultBranch(ctx, ex, dir)
	if err != nil {
		return untouched(ctx, err)
	}
	// The fetch can take long enough for somebody to commit, switch or start a
	// merge in the meantime.
	status, err = inspectForSync(ctx, ex, dir)
	if err != nil {
		return untouched(ctx, err)
	}
	if status.Unborn() {
		return checkOutUnborn(ctx, ex, dir, status.Branch, defaultBranch)
	}

	plan, err := s.plan(ctx, ex, dir, status, defaultBranch)
	if err != nil {
		return untouched(ctx, err)
	}
	if !plan.changesAnything() {
		return pullOutcome{class: outcomeOK, message: plan.upToDateMessage()}
	}
	if plan.behind > 0 && plan.heldBy != "" {
		return pullOutcome{class: outcomeBlocked, message: plan.heldMessage()}
	}
	if plan.dirty {
		if err := gitwork.CheckStash(ctx, ex, dir); err != nil {
			return untouched(ctx, err)
		}
	}
	if ctx.Err() != nil {
		return pullOutcome{class: outcomeFailed, message: interruptedMsg}
	}
	// An interrupted run must not leave anybody's work behind in a stash.
	return s.execute(context.WithoutCancel(ctx), ex, dir, plan)
}

// lockRepository makes everybody who syncs one repository take turns: the
// projects of this run that are worktrees of it, and other runs of gogo sync.
// They share its stash, so one could otherwise restore the changes of the
// other, and only one of them can have the default branch checked out.
func (s *projectSyncer) lockRepository(ctx context.Context, ex executor.Executor, dir string) (unlock func(), err error) {
	gitDir := sharedGitDir(ctx, ex, dir)
	lock, _ := s.repositories.LoadOrStore(gitDir, &sync.Mutex{})
	mutex := lock.(*sync.Mutex)
	mutex.Lock()

	unlockDir, err := lockDirectory(ctx, gitDir)
	if err != nil {
		mutex.Unlock()
		return nil, err
	}
	return func() {
		unlockDir()
		mutex.Unlock()
	}, nil
}

// sharedGitDir returns the git directory that all worktrees of a repository
// have in common, or dir itself when git cannot tell.
func sharedGitDir(ctx context.Context, ex executor.Executor, dir string) string {
	result, err := ex.ExecuteArgs(ctx, "git", []string{"rev-parse", "--git-common-dir"}, executor.Options{Cwd: dir})
	if err != nil || result.ExitCode != 0 {
		return dir
	}
	gitDir := strings.TrimSpace(result.Stdout)
	if !filepath.IsAbs(gitDir) {
		gitDir = filepath.Join(dir, gitDir)
	}
	if resolved, err := filepath.EvalSymlinks(gitDir); err == nil {
		return resolved
	}
	return gitDir
}

// untouched reports a project that was left alone because of err. A git command
// killed by an interrupt fails without saying why, so that is checked first.
func untouched(ctx context.Context, err error) pullOutcome {
	if ctx.Err() != nil {
		return pullOutcome{class: outcomeFailed, message: interruptedMsg}
	}
	return pullOutcome{class: outcomeFailed, message: err.Error()}
}

// inspectForSync returns the status of a working copy, or an error when it is
// in a state that stashing would lose.
func inspectForSync(ctx context.Context, ex executor.Executor, dir string) (gitstate.Status, error) {
	status, err := gitstate.Inspect(ctx, ex, dir)
	if err != nil {
		return gitstate.Status{}, fmt.Errorf("inspect failed: %w", err)
	}
	operation, err := gitstate.OperationInProgress(ctx, ex, dir)
	if err != nil {
		return gitstate.Status{}, fmt.Errorf("inspect failed: %w", err)
	}
	if operation != "" {
		return gitstate.Status{}, fmt.Errorf("%s in progress — finish or abort it first", operation)
	}
	if status.Conflicted {
		return gitstate.Status{}, errors.New("unresolved conflicts — resolve them first")
	}
	return status, nil
}

func fetchDefaultBranch(ctx context.Context, ex executor.Executor, dir string) (string, error) {
	if err := fetchFailure(gitstate.FetchOrigin(ctx, ex, dir)); err != nil {
		return "", err
	}

	branch, err := gitstate.DefaultBranch(ctx, ex, dir)
	if err == nil && branch == "" {
		if _, err = gitstate.RecordDefaultBranch(ctx, ex, dir); err == nil {
			branch, err = gitstate.DefaultBranch(ctx, ex, dir)
		}
	}
	if err == nil && branch == "" {
		return "", explainUnknownDefaultBranch(ctx, ex, dir)
	}
	if err != nil {
		return "", fmt.Errorf("cannot determine the default branch of origin: %w", err)
	}
	return branch, nil
}

// explainUnknownDefaultBranch finds out why there is no default branch on
// record, because what helps depends on it.
func explainUnknownDefaultBranch(ctx context.Context, ex executor.Executor, dir string) error {
	branch, err := gitstate.RemoteDefaultBranch(ctx, ex, dir)
	if err != nil {
		return fmt.Errorf("cannot determine the default branch of origin: %w", err)
	}
	if branch != "" {
		return fmt.Errorf(`the default branch of origin, %s, is not fetched by this clone — add it with "git remote set-branches --add origin <branch>"`, branch)
	}
	hasBranches, err := gitstate.HasOriginBranches(ctx, ex, dir)
	if err != nil {
		return fmt.Errorf("cannot determine the default branch of origin: %w", err)
	}
	if !hasBranches {
		return errors.New(noOriginBranchesMsg)
	}
	return errors.New(unknownDefaultBranchMsg)
}

// checkOutUnborn checks out the default branch when HEAD is on it but it has no
// commits yet. A fast-forward would do the same, except that on such a branch
// git merge overwrites ignored files even with --no-overwrite-ignore.
func checkOutUnborn(ctx context.Context, ex executor.Executor, dir, branch, defaultBranch string) pullOutcome {
	if branch != defaultBranch {
		return pullOutcome{class: outcomeSkipped, message: noCommitsMsg(branch)}
	}
	if ctx.Err() != nil {
		return pullOutcome{class: outcomeFailed, message: interruptedMsg}
	}

	err := gitwork.SwitchToNew(context.WithoutCancel(ctx), ex, dir, branch, gitstate.OriginRef(branch))
	if err != nil {
		return pullOutcome{class: outcomeFailed, message: fmt.Sprintf("cannot check out %s: %v", branch, err)}
	}
	return pullOutcome{class: outcomeOK, message: branch + " created"}
}

func noCommitsMsg(branch string) string { return branch + " has no commits yet" }

// syncPlan is what a project needs after its remote was fetched.
type syncPlan struct {
	start         gitwork.Position
	dirty         bool
	defaultBranch string
	create        bool   // there is no local default branch yet
	ahead, behind int    // local default branch compared to origin
	heldBy        string // another worktree that has the default branch checked out
	defaultCommit string // where the local default branch is
	rebase        bool
	notRebased    string // why a rebase that was asked for is left out
}

func (s *projectSyncer) plan(ctx context.Context, ex executor.Executor, dir string, status gitstate.Status, defaultBranch string) (syncPlan, error) {
	plan := syncPlan{start: gitwork.PositionOf(status), dirty: status.Dirty, defaultBranch: defaultBranch}
	local, remote := gitstate.BranchRef(defaultBranch), gitstate.OriginRef(defaultBranch)

	exists, err := gitstate.RefExists(ctx, ex, dir, local)
	if err != nil {
		return syncPlan{}, fmt.Errorf("compare failed: %w", err)
	}
	plan.create = !exists
	if exists {
		plan.ahead, plan.behind, err = gitstate.Compare(ctx, ex, dir, local, remote)
		if err != nil {
			return syncPlan{}, fmt.Errorf("compare failed: %w", err)
		}
	}
	if exists && !plan.onDefaultBranch() {
		checkout, err := gitstate.CheckoutOf(ctx, ex, dir, defaultBranch)
		if err != nil {
			return syncPlan{}, fmt.Errorf("compare failed: %w", err)
		}
		plan.heldBy, plan.defaultCommit = checkout.Worktree, checkout.Commit
	}
	if plan.ahead > 0 && plan.behind > 0 {
		return syncPlan{}, fmt.Errorf("%s diverged from origin/%s (ahead %d, behind %d) — merge or rebase manually", defaultBranch, defaultBranch, plan.ahead, plan.behind)
	}
	if !s.mayRebase(plan.start, defaultBranch) {
		return plan, nil
	}

	updated := remote
	if plan.ahead > 0 {
		updated = local
	}
	related, err := gitstate.ShareHistory(ctx, ex, dir, "HEAD", updated)
	if err != nil {
		return syncPlan{}, fmt.Errorf("compare failed: %w", err)
	}
	if !related {
		plan.notRebased, err = explainUnrelated(ctx, ex, dir, defaultBranch)
		return plan, err
	}
	_, lacking, err := gitstate.Compare(ctx, ex, dir, "HEAD", updated)
	if err != nil {
		return syncPlan{}, fmt.Errorf("compare failed: %w", err)
	}
	if lacking == 0 {
		return plan, nil
	}
	loss, err := gitwork.CheckRebase(ctx, ex, dir, updated)
	if err != nil {
		return syncPlan{}, fmt.Errorf("compare failed: %w", err)
	}
	if loss != nil {
		plan.notRebased = loss.Error()
		return plan, nil
	}
	plan.rebase = true
	return plan, nil
}

func explainUnrelated(ctx context.Context, ex executor.Executor, dir, defaultBranch string) (string, error) {
	shallow, err := gitstate.IsShallow(ctx, ex, dir)
	if err != nil {
		return "", fmt.Errorf("compare failed: %w", err)
	}
	if shallow {
		return `the history of this shallow clone is too short, "git fetch --unshallow" gets the rest`, nil
	}
	return "no history in common with " + defaultBranch, nil
}

func (s *projectSyncer) mayRebase(start gitwork.Position, defaultBranch string) bool {
	return s.rebaseWorkingBranch && start.Branch != "" && start.Branch != defaultBranch
}

func (p syncPlan) onDefaultBranch() bool { return p.start.Branch == p.defaultBranch }

func (p syncPlan) heldMessage() string {
	return fmt.Sprintf("%s is checked out in %s and can only be updated there", p.defaultBranch, p.heldBy)
}

func (p syncPlan) changesAnything() bool { return p.create || p.behind > 0 || p.rebase }

// defaultBranchResult says what became of the default branch once the plan is
// carried out.
func (p syncPlan) defaultBranchResult() string {
	switch {
	case p.create:
		return p.defaultBranch + " created"
	case p.behind > 0:
		return fmt.Sprintf("%s updated (%d commit(s))", p.defaultBranch, p.behind)
	case p.ahead > 0:
		return fmt.Sprintf("%s up to date (ahead %d, not pushed)", p.defaultBranch, p.ahead)
	}
	return p.defaultBranch + " up to date"
}

func (p syncPlan) upToDateMessage() string {
	report := syncReport{}
	report.note(p.defaultBranchResult())
	if !p.onDefaultBranch() {
		report.note("on " + p.start.String())
	}
	p.noteMissingRebase(&report)
	return report.outcome().message
}

func (p syncPlan) noteMissingRebase(report *syncReport) {
	if p.notRebased != "" {
		report.note(fmt.Sprintf("not rebased (%s)", p.notRebased))
	}
}

// syncReport collects what happened to a project, in order.
type syncReport struct {
	events   []string
	class    outcomeClass
	nextStep string
}

// note adds an event. An error can have more than one line, a status cannot.
func (r *syncReport) note(event string) {
	r.events = append(r.events, strings.ReplaceAll(event, "\n", "; "))
}

func (r *syncReport) fail(event string) {
	r.note(event)
	r.class = outcomeFailed
}

func (r *syncReport) outcome() pullOutcome {
	return pullOutcome{class: r.class, message: strings.Join(r.events, ", "), nextStep: r.nextStep}
}

// execute carries out a plan. ctx must not be cancelable: from the stash on,
// every step has to get its chance to put the work back.
func (s *projectSyncer) execute(ctx context.Context, ex executor.Executor, dir string, plan syncPlan) pullOutcome {
	report := &syncReport{}

	stashID := ""
	var private gitwork.PrivateFiles
	if plan.dirty {
		var err error
		if private, err = gitwork.FindPrivateFiles(ctx, ex, dir); err == nil {
			stashID, err = gitwork.Stash(ctx, ex, dir, stashMessage+plan.start.String())
		}
		if stashID != "" {
			s.stashed.Store(stashID, true)
		}
		if err != nil {
			report.fail(fmt.Sprintf("stash failed: %v", err))
			if stashID != "" {
				restoreLocalChanges(ctx, ex, dir, stashID, private, report)
			}
			return report.outcome()
		}
	}

	settled := s.updateAndReturn(ctx, ex, dir, plan, report)
	switch {
	case stashID == "":
	case settled:
		restoreLocalChanges(ctx, ex, dir, stashID, private, report)
	default:
		report.note(stashKeptMsg)
		report.nextStep += ", then " + restoreStep(referToStash(ctx, ex, dir, stashID), private)
	}
	return report.outcome()
}

// updateAndReturn updates the default branch, goes back to where the project
// was and rebases if the plan says so. It reports whether the project is
// settled there. If it is not, local changes must not be applied, and the next
// step is set.
func (s *projectSyncer) updateAndReturn(ctx context.Context, ex executor.Executor, dir string, plan syncPlan, report *syncReport) (settled bool) {
	if plan.onDefaultBranch() {
		fastForwardDefaultBranch(ctx, ex, dir, plan, report)
		return true
	}

	if err := switchToDefaultBranch(ctx, ex, dir, plan); err != nil {
		report.fail(fmt.Sprintf("cannot switch to %s: %v", plan.defaultBranch, err))
		return !errors.Is(err, gitwork.ErrPositionUnknown) || returnToStart(ctx, ex, dir, plan, report)
	}
	updated := fastForwardDefaultBranch(ctx, ex, dir, plan, report)
	if !returnToStart(ctx, ex, dir, plan, report) {
		return false
	}
	if updated && plan.rebase {
		return s.rebase(ctx, ex, dir, plan, report)
	}

	report.note("back on " + plan.start.String())
	plan.noteMissingRebase(report)
	return true
}

// returnToStart goes back to where the project was. If that fails, it sets the
// next step.
func returnToStart(ctx context.Context, ex executor.Executor, dir string, plan syncPlan, report *syncReport) (returned bool) {
	if err := gitwork.Return(ctx, ex, dir, plan.start); err != nil {
		report.fail(fmt.Sprintf("cannot switch back to %s: %v", plan.start, err))
		report.nextStep = fmt.Sprintf(`clear up what stopped git and run "%s"`, switchCommand(plan.start))
		return false
	}
	return true
}

// switchToDefaultBranch also runs when only a rebase is due: it refuses to
// overwrite ignored files, which git rebase would do without asking. The branch
// itself is not needed then, which is just as well if another worktree has it.
func switchToDefaultBranch(ctx context.Context, ex executor.Executor, dir string, plan syncPlan) error {
	switch {
	case plan.create:
		return gitwork.SwitchToNew(ctx, ex, dir, plan.defaultBranch, gitstate.OriginRef(plan.defaultBranch))
	case plan.heldBy != "":
		return gitwork.SwitchToCommit(ctx, ex, dir, plan.defaultCommit)
	}
	return gitwork.SwitchTo(ctx, ex, dir, plan.defaultBranch)
}

func fastForwardDefaultBranch(ctx context.Context, ex executor.Executor, dir string, plan syncPlan, report *syncReport) (updated bool) {
	if plan.behind > 0 {
		if err := gitwork.FastForward(ctx, ex, dir, gitstate.OriginRef(plan.defaultBranch)); err != nil {
			report.fail(fmt.Sprintf("%s not updated: fast-forward refused: %v", plan.defaultBranch, err))
			return false
		}
	}
	report.note(plan.defaultBranchResult())
	return true
}

func switchCommand(position gitwork.Position) string {
	if position.Branch == "" {
		return "git switch --detach " + position.Commit
	}
	return "git switch " + shellQuote(position.Branch)
}

// shellQuote quotes a word for a command that somebody will paste into a shell,
// if it needs that. Branch and file names can have any character in them.
func shellQuote(word string) string {
	isSpecial := func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && !strings.ContainsRune("_-./@%+=:,", r)
	}
	if word != "" && strings.IndexFunc(word, isSpecial) < 0 {
		return word
	}
	return "'" + strings.ReplaceAll(word, "'", `'\''`) + "'"
}

// rebase rebases the working branch onto the default branch. Like
// updateAndReturn it reports whether the project is settled.
func (s *projectSyncer) rebase(ctx context.Context, ex executor.Executor, dir string, plan syncPlan, report *syncReport) (settled bool) {
	s.rebasing.Lock()
	inProgress, err := gitwork.Rebase(ctx, ex, dir, gitstate.BranchRef(plan.defaultBranch))
	s.rebasing.Unlock()

	switch {
	case err == nil:
		report.note(fmt.Sprintf("%s rebased onto %s", plan.start, plan.defaultBranch))
		return true
	case !inProgress:
		report.fail(fmt.Sprintf("back on %s, rebase onto %s failed and was undone: %v", plan.start, plan.defaultBranch, err))
		return true
	case errors.Is(err, gitwork.ErrConflicts):
		report.fail(fmt.Sprintf("rebase of %s onto %s stopped on conflicts", plan.start, plan.defaultBranch))
		report.nextStep = `resolve the conflicts and run "git rebase --continue"`
	default:
		report.fail(fmt.Sprintf("rebase of %s onto %s stopped: %v", plan.start, plan.defaultBranch, err))
		report.nextStep = `run "git rebase --continue" to finish the rebase or "git rebase --abort" to undo it`
	}
	return false
}

func restoreLocalChanges(ctx context.Context, ex executor.Executor, dir, stashID string, private gitwork.PrivateFiles, report *syncReport) {
	restaged, err := gitwork.Unstash(ctx, ex, dir, stashID)
	var kept *gitwork.KeptError
	switch {
	case err == nil && restaged:
		report.note("local changes restored")
	case err == nil:
		report.note("local changes restored, but no longer staged")
	case errors.As(err, &kept):
		reportKeptStash(kept, referToStash(ctx, ex, dir, stashID), private, report)
	default:
		report.fail(fmt.Sprintf("local changes not restored: %v", err))
		report.nextStep = "run " + restoreStep(referToStash(ctx, ex, dir, stashID), private)
	}
	if err := private.Protect(dir); err != nil {
		report.fail(fmt.Sprintf("permissions not restored: %v", err))
	}
}

// restoreStep says how to get the changes of a stash entry that was not applied.
// git does not restore the permissions of private files, so it names those too.
func restoreStep(stash stashReference, private gitwork.PrivateFiles) string {
	step := fmt.Sprintf(`"%s" to get your local changes back`, stash.restore)
	if len(private) == 0 {
		return step
	}
	const shown = 5
	var commands []string
	for _, name := range private.Names()[:min(shown, len(private))] {
		commands = append(commands, fmt.Sprintf(`"chmod %o %s"`, private[name].Perm(), shellQuote(name)))
	}
	if len(private) > shown {
		commands = append(commands, fmt.Sprintf("the same for %d more", len(private)-shown))
	}
	return step + " and, because git makes your private files readable for everybody, " + strings.Join(commands, ", ")
}

// reportKeptStash says what is left to do about changes that could not be
// restored completely. Whatever only the stash entry has comes before dropping
// it.
func reportKeptStash(kept *gitwork.KeptError, stash stashReference, private gitwork.PrivateFiles, report *syncReport) {
	var steps []string
	switch {
	case errors.Is(kept, gitwork.ErrConflicts):
		report.fail("local changes restored with conflicts")
		steps = append(steps, "resolve the conflicts")
	case kept.Complete:
		report.fail("local changes still in place")
		report.nextStep = "nothing is missing, the stash entry is only a copy: " + stash.drop
		return
	case !kept.Applied:
		report.fail(fmt.Sprintf("local changes not restored: %v", kept))
		report.nextStep = "clear up what stopped git, then run " + restoreStep(stash, private)
		return
	default:
		report.fail(fmt.Sprintf("local changes not fully restored: %v", kept))
	}

	if len(kept.Untracked) > 0 {
		steps = append(steps, fmt.Sprintf(`copy your own %s out of the stash ("git show '%s^3:<file>'")`, fileList(kept.Untracked), stash.id))
	}
	if len(kept.Staged) > 0 {
		steps = append(steps, fmt.Sprintf(`copy what you had staged in %s out of the stash ("git show '%s^2:<file>'")`, fileList(kept.Staged), stash.id))
	}
	if len(kept.Deleted) > 0 {
		steps = append(steps, fmt.Sprintf("delete %s again", fileList(kept.Deleted)))
	}
	if len(kept.Tracked) > 0 {
		steps = append(steps, fmt.Sprintf(`compare %s with your version in the stash ("git show '%s:<file>'")`, fileList(kept.Tracked), stash.id))
	}
	report.nextStep = fmt.Sprintf("%s, then %s (your changes are kept in the stash until then)", strings.Join(steps, ", "), stash.drop)
}

// fileList names the first few files.
func fileList(files []string) string {
	const shown = 5
	named := make([]string, 0, shown+1)
	for _, file := range files[:min(shown, len(files))] {
		if quoted := strconv.Quote(file); quoted != `"`+file+`"` {
			file = quoted
		}
		named = append(named, file)
	}
	if len(files) > shown {
		named = append(named, fmt.Sprintf("and %d more", len(files)-shown))
	}
	return strings.Join(named, ", ")
}

// stashReference is how a next step refers to a stash entry.
type stashReference struct {
	id      string
	restore string // a command
	drop    string // an instruction
}

// referToStash prefers the short commands. They take whatever entry is the
// latest when they are run, so without that certainty the entry is named by its
// id, which git stash drop does not accept.
func referToStash(ctx context.Context, ex executor.Executor, dir, stashID string) stashReference {
	id, err := gitwork.ShortID(ctx, ex, dir, stashID)
	if err != nil {
		id = stashID
	}
	if bare, err := gitwork.OwnsLatestStash(ctx, ex, dir, stashID); err == nil && bare {
		return stashReference{id: id, restore: "git stash pop --index", drop: `run "git stash drop"`}
	}
	return stashReference{
		id:      id,
		restore: "git stash apply --index " + id,
		drop:    fmt.Sprintf(`drop the stash entry %s, whose number "git stash list --format='%%gd %%h'" shows`, id),
	}
}

// leftoverStep points at local changes an earlier run left in the stash,
// because it was killed or because nobody followed up on its conflicts.
func (s *projectSyncer) leftoverStep(ctx context.Context, ex executor.Executor, dir string) string {
	entries, err := gitwork.StashEntries(ctx, ex, dir)
	if err != nil {
		return ""
	}
	for _, entry := range entries {
		_, origin, isOurs := strings.Cut(entry.Message, ": "+stashMessage)
		if _, isNew := s.stashed.Load(entry.ID); !isOurs || isNew {
			continue
		}
		stash := referToStash(ctx, ex, dir, entry.ID)
		return fmt.Sprintf(`the stash still has local changes of an earlier run, made on %s: go there and run "%s", or %s if you have them already`, origin, stash.restore, stash.drop)
	}
	return ""
}

// preview lists the steps a run would take if there is something to update,
// which only a fetch can tell.
func (s *projectSyncer) preview(ctx context.Context, ex executor.Executor, dir string, status gitstate.Status) pullOutcome {
	defaultBranch, err := gitstate.DefaultBranch(ctx, ex, dir)
	if err != nil {
		return untouched(ctx, fmt.Errorf("cannot determine the default branch of origin: %w", err))
	}
	if defaultBranch == "" {
		return pullOutcome{class: outcomeOK, message: "would look up the default branch of origin and update it"}
	}
	if status.Unborn() {
		if status.Branch != defaultBranch {
			return pullOutcome{class: outcomeSkipped, message: noCommitsMsg(status.Branch)}
		}
		return pullOutcome{class: outcomeOK, message: "would create " + defaultBranch}
	}

	plan, err := s.plan(ctx, ex, dir, status, defaultBranch)
	if err != nil {
		return untouched(ctx, err)
	}
	if plan.dirty {
		if err := gitwork.CheckStash(ctx, ex, dir); err != nil {
			return untouched(ctx, err)
		}
	}
	return pullOutcome{class: outcomeOK, message: s.previewMessage(plan)}
}

func (s *projectSyncer) previewMessage(plan syncPlan) string {
	var steps []string
	add := func(applies bool, names ...string) {
		if applies {
			steps = append(steps, names...)
		}
	}
	elsewhere := !plan.onDefaultBranch()
	held := plan.heldBy != ""
	rebase := s.mayRebase(plan.start, plan.defaultBranch) && plan.notRebased == ""
	stash := plan.dirty && (rebase || !held)

	add(stash, "stash local changes")
	add(plan.create, fmt.Sprintf("create %s from origin/%s", plan.defaultBranch, plan.defaultBranch))
	add(elsewhere && !plan.create && !held, "switch to "+plan.defaultBranch)
	add(!plan.create && !held, "fast-forward")
	add(elsewhere && !held, "switch back to "+plan.start.String())
	add(rebase, fmt.Sprintf("rebase it onto %s", plan.defaultBranch))
	add(stash, "restore local changes")

	if !held {
		return fmt.Sprintf("would update %s: %s", plan.defaultBranch, strings.Join(steps, ", "))
	}
	message := plan.heldMessage()
	if len(steps) > 0 {
		message += ", would update " + plan.start.String() + ": " + strings.Join(steps, ", ")
	}
	return message
}
