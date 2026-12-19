# gogo-meta

A modern Go CLI for managing multi-repository projects. Reimplementation of [gogo-meta](https://github.com/daFish/gogo-meta/tree/44344a19bfc70995b142f49a51316dbe126e9f8f), originally written in TypeScript and rewritten in Go from commit `44344a19bfc70995b142f49a51316dbe126e9f8f` of the TS codebase.

## Project Overview

gogo-meta allows developers to manage multiple git repositories as a unified system. It executes commands across all child repositories defined in a `.gogo` configuration file.

## Tech Stack

- **Language**: Go 1.24+
- **CLI Framework**: cobra
- **YAML**: go.yaml.in/yaml/v4
- **Terminal Styling**: fatih/color
- **Testing**: testing (stdlib) + testify
- **Linting**: golangci-lint v2
- **Build**: Makefile with ldflags version injection

## Project Structure

```
cmd/gogo/
└── main.go                # Entry point, version injection via ldflags

internal/
├── cli/
│   ├── root.go            # Root command, persistent flags, overlay preRun
│   ├── helpers.go         # Shared flag helpers (addFilterFlags, resolveFilterOptions, etc.)
│   ├── init.go            # gogo init
│   ├── exec.go            # gogo exec
│   ├── run.go             # gogo run
│   ├── validate.go        # gogo validate
│   ├── migrate.go         # gogo migrate
│   ├── update.go          # gogo update, and the move + clone + per-project pipeline shared with gogo sync
│   ├── sync.go            # gogo sync (update the default branch, return, optionally rebase)
│   ├── lock.go            # lock on a git directory, so that two gogo sync runs take turns
│   ├── clone.go           # shared clone phase (gogo update, gogo sync, gogo git update)
│   ├── hints.go           # shared user-facing hints
│   ├── git.go             # gogo git (parent command)
│   ├── git_clone.go       # gogo git clone
│   ├── git_update.go      # gogo git update
│   ├── git_status.go      # gogo git status
│   ├── git_pull.go        # gogo git pull
│   ├── git_push.go        # gogo git push
│   ├── git_branch.go      # gogo git branch
│   ├── git_checkout.go    # gogo git checkout
│   ├── git_commit.go      # gogo git commit
│   ├── project.go         # gogo project (parent command)
│   ├── project_create.go  # gogo project create
│   ├── project_import.go  # gogo project import
│   ├── npm.go             # gogo npm (parent command)
│   ├── npm_install.go     # gogo npm install / ci
│   ├── npm_link.go        # gogo npm link
│   └── npm_run.go         # gogo npm run
├── config/
│   ├── config.go          # Types, read/write, merge, find-up, validation, overlay
│   ├── config_test.go
│   ├── gogo.schema.json   # JSON Schema of the config files, embedded
│   ├── schema.go          # Schema validation, YAML conversion, error translation
│   ├── schema_test.go
│   ├── gitignore.go       # addToGitignore helper
│   └── gitignore_test.go
├── executor/
│   ├── executor.go        # Executor interface, shell command execution
│   └── executor_test.go
├── filter/
│   ├── filter.go          # Include/exclude filtering
│   └── filter_test.go
├── gitstate/
│   ├── gitstate.go        # porcelain=v2 inspection, default branch, fetch, ahead/behind, --ff-only
│   └── gitstate_test.go
├── gitwork/
│   ├── gitwork.go         # branch switching, fast-forward, rebase (the mutating half of gitstate)
│   ├── gitwork_test.go
│   ├── stash.go           # stash and unstash, and what only a kept entry still has
│   ├── losses.go          # what git would destroy without saying so, undoing half-done steps
│   └── losses_test.go
├── loop/
│   ├── loop.go            # Sequential + parallel orchestration (output in config order), RunEach worker pool
│   └── loop_test.go
├── output/
│   ├── output.go          # Terminal formatting, symbols, summary
│   ├── output_test.go
│   ├── progress.go        # TTY-only spinner/progress line for long phases and parallel loops
│   └── progress_test.go
└── ssh/
    ├── ssh.go             # SSH host extraction, known_hosts
    └── ssh_test.go
```

## Commands

```bash
make help           # Show all available targets
make build          # Build the gogo binary to dist/gogo
make docker         # Build the gogo container image locally (Dockerfile.local)
make fmt            # Run go fmt
make lint           # Run golangci-lint
make test           # Run all tests
make test-coverage  # Run tests and generate coverage report (coverage/)
make clean          # Remove build artifacts (dist/, coverage/)
make all            # Clean, lint, test-coverage, then build
```

## CLI Usage

```bash
gogo init                          # Create .gogo file
gogo exec "<command>" [--sequential]  # Run command across repos (parallel by default)
gogo exec --group foo "<command>"  # Restrict to the projects of group foo
gogo run [name]                    # Run predefined command from .gogo
gogo validate                      # Validate config file(s)
gogo update [--dry-run]            # Converge working copy: move + clone + fast-forward
gogo sync [--dry-run] [--rebase]   # Like update, but for the default branch; keeps branch and local changes
gogo migrate [--dry-run]           # Move/rename working-copy dirs to match config
gogo git clone <url>               # Clone meta + children
gogo git update                    # Clone missing repos
gogo git status|pull|push|branch|checkout|commit
gogo project create|import
gogo npm install|ci|link|run

# Global options
gogo -f .gogo.devops exec "..."    # Merge additional config file
gogo -f a.yaml -f b.yaml exec "..."  # Multiple overlays
gogo --group foo,bar exec "..."    # Filter by named group(s) from the config
gogo --concurrency 2 exec "..."    # Parallel with at most 2 workers
gogo --sequential exec "..."       # One project at a time
```

## Code Conventions

- Follow idiomatic Go patterns and standard project layout
- Use `internal/` for all non-exported packages
- Use the `Executor` interface for testability (mock in tests, real shell in production)
- Use `context.Context` for cancellation and timeout propagation
- Use `sync.WaitGroup` + channels for parallel execution
- Use `0o755` / `0o644` octal literal style
- Handle errors explicitly — no ignored return values (enforced by errcheck linter)
- Use `fatih/color` for terminal styling (not other color libraries)
- Custom `UnmarshalJSON` / `UnmarshalYAML` on `CommandConfig` to handle the string | object union type
- `internal/config/gogo.schema.json` is the single definition of the config's structure (keys, types, value ranges); every config field change updates the schema in the same commit (enforced by the drift test `TestSchemaMatchesConfigStructs`), and `config.Validate` only keeps rules the schema cannot guarantee: logic such as safe paths and blank names, or effects of YAML decoding such as dropped null list items. YAML and JSON follow identical rules: YAML scalars are checked with the type YAML resolves them to (`2024` is a number, `yes` a string), never coerced to the Go field's type, and a repeated key is an error in both formats

## Testing Patterns

- Unit tests use `t.TempDir()` for filesystem isolation
- Mock `executor.Executor` interface to avoid real shell commands in loop tests
- Override `output.Writer` / `output.ErrWriter` to suppress and capture console output in tests
- Table-driven tests with `testify/assert` and `testify/require`
- Integration tests verify command behavior end-to-end
- Tests that run git must not see an inherited `GIT_DIR` or `GIT_INDEX_FILE`, which git
  exports to hooks: `TestMain` or `isolateGit` removes every `GIT_*` variable

## Configuration Files

### .gogo (project config)

Supports both JSON (`.gogo`) and YAML (`.gogo.yaml` / `.gogo.yml`) formats.
Precedence: `.gogo` > `.gogo.yaml` > `.gogo.yml`.

```json
{
  "projects": {
    "path/to/repo": "git@github.com:org/repo.git"
  },
  "ignore": [".git", "node_modules"],
  "groups": {
    "foo": ["path/to/repo"]
  },
  "commands": {
    "build": "npm run build",
    "test": { "cmd": "npm test", "parallel": true },
    "deploy": { "cmd": "make deploy", "groups": ["foo"], "parallel": false }
  },
  "execution": {
    "mode": "parallel",
    "concurrency": 4
  },
  "sync": {
    "rebase": false
  }
}
```

```yaml
projects:
  path/to/repo: git@github.com:org/repo.git
ignore:
  - .git
  - node_modules
groups:
  foo:
    - path/to/repo
commands:
  build: npm run build
  test:
    cmd: npm test
    parallel: true
  deploy:
    cmd: make deploy
    groups:
      - foo
    parallel: false
execution:
  mode: parallel
  concurrency: 4
sync:
  rebase: false
```

### Groups

Groups are named sets of project paths. They are resolved to project paths by
`config.ResolveGroups` and applied as the first stage of `filter.Apply`
(`Options.GroupOnly`), so they intersect with the other filters.

Group and command cross-references are checked lazily, not while reading a
config: `Validate` covers a single file structurally, `ResolveGroups` reports
bad references when a group is actually used, and `config.ValidateReferences`
checks them for `gogo validate` — against the *merged* config plus every config
file found in the cwd and next to the primary one, so an overlay that was not
loaded still counts.
Reading stays permissive about these cross-references because an overlay may
group projects declared in the base config and vice versa. It is not permissive
about unknown keys: the schema rejects them in every file, overlays included.

### Execution

Loop commands run in parallel by default (`loop.DefaultConcurrency` workers).
`resolveExecution` (`internal/cli/helpers.go`) decides mode and concurrency
independently, each from the first source that sets it: `--parallel` /
`--sequential` / `--concurrency`, then `commands.<name>` (`gogo run` only), then
the merged config's `execution` block, then the built-in default. A flag counts
only when it was passed (`Changed`), so loop commands load the config before
resolving. `MergeConfigs` merges `execution` and `sync` key by key.
`gogo git commit` ignores all three flags and always runs sequentially;
`gogo sync` serializes only its rebases. Both can prompt for commit signing.

A parallel `loop.Loop` prints each project's block once that project and every
earlier one are done, so the output matches a sequential run; anything printed
while an `output.Progress` line is shown goes through `Progress.Print`.

### Converging the working copy

`gogo update` makes the working copy match the config: it moves projects checked
out at another path, clones the missing ones, and fast-forwards the rest.
`gogo migrate` and `gogo git update` remain as the single-purpose primitives it
is composed from. `gogo sync` runs the same pipeline with another per-project
phase (see below).

The three phases share `planMigration` (`internal/cli/migrate.go`), which buckets
every selected project into `present`, `moves`, `missing`, `ambiguous` or
`conflicts`. Remotes are matched through `giturl.Canonical` (ssh/https, `.git`
suffix, trailing slash, host case), never as raw strings; the configured URL
is still what `git clone` receives. A project belongs to exactly one bucket and is reported exactly
once: `converge` carries a mutable pull set through the phases rather than
re-planning from disk after the moves, since a re-plan would reclassify projects
an earlier phase already reported.

The pull phase of `gogo update` never merges, rebases, stashes or switches
branches. It reads `git status --porcelain=v2 --branch` through
`internal/gitstate` — machine output, because git localizes its prose and the
executor cannot pin `LC_ALL` — then fetches and advances with
`git merge --ff-only @{u}`. A dirty working tree is not a gate; git's own refusal
is what guards it.

What `gogo sync` reports beyond `gogo update` (`pullStrategy.reportsLess`) is kept
out of the latter on purpose, so that its output stays the same.

### Syncing the default branch

`gogo sync` (`internal/cli/sync.go`) passes its own per-project function into the
pipeline of `update.go`; planning, moving, cloning and reporting are shared, so a
change there affects both commands. Per project it stashes, switches to the
default branch, fast-forwards it to `origin/<default>`, returns, optionally
rebases the working branch, and unstashes. `--rebase` beats `sync.rebase`, which
beats the default (off).

Rules that must not be broken:

- `internal/gitstate` never stashes, rebases or switches branches; that belongs in
  `internal/gitwork`. `gogo update` uses `gitstate` only.
- The state git leaves behind decides, not messages, and not an exit code alone:
  `git stash push` exits 0 when it saved nothing, and a failing `post-checkout`
  hook makes a completed switch exit non-zero. A command that could not be started
  is `executor.ErrNotStarted`, never an exit code, which would pass for an answer. A
  stash is popped by its id, never as "the latest entry", and the id is looked up
  again right before every use (`runOnEntry`). A printed next step relies on the latest entry only
  when `gitwork.OwnsLatestStash` says so.
- A stash entry is only dropped when everything in it is back. `gitwork.Unstash`
  otherwise returns a `KeptError` that lists what only the entry has, and the next
  step names those files before it says `git stash drop`.
- What git destroys without saying so is looked for beforehand: `CheckStash` before
  a stash, `CheckRebase` before a rebase. A switch or fast-forward that stopped
  half-way is undone, but only files that are exactly as in its target are touched,
  and none that were there before (`presentFiles`).
- File names are read with `names`, which does not trim: a name can start with a
  space. Names in a printed command go through `shellQuote`.
- All checks, the fetch and the comparison come before the first change. From that
  change on (the stash, or the switch when the tree is clean) everything runs under
  `context.WithoutCancel`, so nothing is cancellable and Ctrl-C or SIGHUP cannot
  strand a stash.
- Everything from the first inspection on happens under the lock of the repository
  (`lockRepository`), which worktrees and other gogo processes share.
- Every failure after the stash still returns and unstashes, unless the return
  failed or a rebase is still in progress: then the stash is kept, not applied. When
  git cannot tell where HEAD is (`gitwork.ErrPositionUnknown`), returning comes first.
- A rebase only runs after the guarded switch to the default branch succeeded, even
  when that branch has nothing to update: `git switch --no-overwrite-ignore`
  refuses to overwrite ignored files, `git rebase` has no such option.
- The default branch comes from `origin/HEAD`, or from asking origin when nothing
  is recorded. It is never guessed.
- The function given to `loop.RunEach` never returns an error, which would cancel
  the other projects.
