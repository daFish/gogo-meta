# gogo-meta

[![Checks](https://github.com/daFish/gogo-meta/actions/workflows/checks.yml/badge.svg?branch=main)](https://github.com/daFish/gogo-meta/actions/workflows/checks.yml?query=branch%3Amain)
[![Goreleaser](https://github.com/daFish/gogo-meta/actions/workflows/goreleaser.yml/badge.svg?branch=main)](https://github.com/daFish/gogo-meta/actions/workflows/goreleaser.yml?query=branch%3Amain)
[![Release](https://img.shields.io/github/v/release/daFish/gogo-meta)](https://github.com/daFish/gogo-meta/releases)
[![GHCR](https://img.shields.io/badge/ghcr.io-container-blue)](https://github.com/daFish/gogo-meta/pkgs/container/gogo-meta)

A modern Go CLI for managing multi-repository projects. Execute commands across multiple git repositories simultaneously.

Reimplementation of [gogo-meta](https://github.com/daFish/gogo-meta/tree/44344a19bfc70995b142f49a51316dbe126e9f8f) — originally written in TypeScript and now rewritten in Go with near-identical CLI behavior (see [Differences from the TypeScript version](#differences-from-the-typescript-version)).

> **Upgrading from the TypeScript version (v1.x / v2.x)?** See the [upgrade guide](UPGRADE.md) for step-by-step migration instructions and the behavior changes in v3.

## Features

- Clone entire project ecosystems with one command
- Converge the working copy on the configuration with one command (`gogo update`)
- Update the default branch of every project without losing your place: your branch and uncommitted changes are restored (`gogo sync`)
- Execute arbitrary commands across all repositories
- Parallel execution by default, with a sequential opt-out per config, command or call
- Flexible filtering (include/exclude by name or pattern)
- NPM operations across all projects
- Symlink projects for local development
- JSON and YAML configuration formats
- Multiple config files with `-f` flag (like Docker Compose)

## Differences from the TypeScript version

The Go rewrite is behavior-compatible with the TypeScript original for all valid inputs,
apart from a few intentional divergences. Most of them harden security and robustness:

- **Built-in commands run without a shell.** Internal `git` / `npm` / `ssh-keyscan`
  invocations execute as argument vectors, not through `/bin/sh -c`. The TypeScript version
  interpolated values (including project URLs read from `.gogo`) into a shell string, which
  allowed command injection / remote code execution when cloning an untrusted meta
  repository. `gogo exec` and `gogo run` still run shell commands — that is their purpose.
- **Project paths are validated.** Project keys in `.gogo` (and the `folder` argument of
  `gogo project create` / `gogo project import`) must be relative and stay within the
  repository; absolute paths and `..` traversal are rejected. The TypeScript version
  performed no such check, so a malicious `.gogo` could create or move directories outside
  the repository.
- **`gogo init` has no `-f` shorthand.** Use `--force`. (The global `-f` / `--file` overlay
  flag is unchanged.) The TypeScript CLI accepted `-f` for both, which the Go CLI framework
  cannot express without a flag collision.
- **Commands run in parallel by default.** Commands that run in every project (`exec`,
  `run`, `git status`, `git pull`, `npm install`, …) use 4 workers unless told otherwise;
  the TypeScript version ran them one project at a time unless `--parallel` was passed.
  `--sequential`, or `mode: sequential` in the config's [`execution`](#execution) block,
  restores that. `gogo git commit` stays sequential.

## Installation

### Pre-built Binary (recommended)

Get the most recent [release from GitHub](https://github.com/daFish/gogo-meta/releases).

### Docker (not recommended)

```bash
docker pull ghcr.io/dafish/gogo-meta
```

When using Docker, mount your working directory and SSH keys so gogo can access your repositories:

```bash
docker run -it --rm \
  -v "$PWD":/workspace \
  -v "$HOME/.ssh":/root/.ssh:ro \
  -w /workspace \
  ghcr.io/dafish/gogo-meta <command>
```

Any `gogo` command shown in this README can be run via Docker by replacing `gogo` with the `docker run` call above. For convenience, you can create a shell alias:

```bash
alias gogo='docker run -it --rm -v "$PWD":/workspace -v "$HOME/.ssh":/root/.ssh:ro -w /workspace ghcr.io/dafish/gogo-meta'
```

### From source

```bash
git clone https://github.com/daFish/gogo-meta.git
cd gogo-meta
make build
```

The binary is built to `dist/gogo`. Add it to your `$PATH` or move it to a directory in your `$PATH`:

```bash
mv dist/gogo /usr/local/bin/
```

## Quick Start

```bash
# Initialize a new meta repository
gogo init

# Import existing repositories
gogo project import api git@github.com:org/api.git
gogo project import web git@github.com:org/web.git

# Clone a meta repository (includes all children)
gogo git clone git@github.com:org/meta-repo.git

# Bring every project into the state .gogo describes:
# move renamed ones, clone missing ones, fast-forward the rest
gogo update

# Run commands across all projects (in parallel, 4 at a time)
gogo exec "npm install"
gogo exec "git status" --sequential
```

## Configuration

### .gogo

The config file defines child repositories, ignore patterns, groups, predefined commands, how commands are executed and the defaults of `gogo sync`. Both JSON and YAML formats are supported.

gogo looks for config files in the following order of precedence: `.gogo` (JSON) > `.gogo.yaml` > `.gogo.yml`. The first file found is used.

> **Note:** every config file is validated against the [config schema](#schema) before gogo uses it. A file with an unknown key, a value of the wrong type or a repeated key is rejected, and gogo runs nothing until it is fixed.

#### JSON format (.gogo)

```json
{
  "projects": {
    "api": "git@github.com:org/api.git",
    "web": "git@github.com:org/web.git",
    "libs/shared": "git@github.com:org/shared.git"
  },
  "ignore": [".git", "node_modules", ".vagrant", ".vscode"],
  "groups": {
    "frontend": ["web"],
    "backend": ["api", "libs/shared"]
  },
  "commands": {
    "build": "npm run build",
    "test": {
      "cmd": "npm test",
      "concurrency": 2,
      "description": "Run tests in all projects"
    },
    "deploy": {
      "cmd": "npm run deploy",
      "parallel": false,
      "includeOnly": ["api", "web"]
    },
    "migrate": {
      "cmd": "npm run migrate",
      "groups": ["backend"]
    }
  },
  "execution": {
    "mode": "parallel",
    "concurrency": 8
  },
  "sync": {
    "rebase": false
  }
}
```

#### YAML format (.gogo.yaml)

```yaml
# Main services
projects:
  api: git@github.com:org/api.git
  web: git@github.com:org/web.git
  libs/shared: git@github.com:org/shared.git

ignore:
  - .git
  - node_modules
  - .vagrant
  - .vscode

# Named sets of projects, targetable with --group
groups:
  frontend:
    - web
  backend:
    - api
    - libs/shared

# Predefined commands
commands:
  build: npm run build
  test:
    cmd: npm test
    concurrency: 2
    description: Run tests in all projects
  deploy:
    cmd: npm run deploy
    parallel: false
    includeOnly:
      - api
      - web
  migrate:
    cmd: npm run migrate
    groups:
      - backend

# How commands run in all projects (see Execution below)
execution:
  mode: parallel
  concurrency: 8

# Defaults of gogo sync (see Sync below)
sync:
  rebase: false
```

### Schema

Every config file is validated against a JSON Schema,
[`internal/config/gogo.schema.json`](internal/config/gogo.schema.json), before
gogo uses it: the primary config, `.gogo.local` and every `-f` overlay, in
both formats. The schema is the one definition of the config's keys, their
types and their allowed values. Unknown keys are an error at every level, so a
typo such as `paralel` or `group:` fails loudly instead of being silently
ignored. `gogo validate` reports such a file as an error, and every other
command refuses to run until it is fixed. The messages name the file, the
location in it and what is wrong:

```text
$ gogo git status
✗ .gogo: unknown key "group" (allowed: $schema, projects, ignore, groups, commands, execution, sync)
✗ .gogo: commands.build.concurrency: must be >= 1 (got 0)
✗ .gogo: commands.test: unknown key "paralel" (allowed: cmd, description, parallel, concurrency, groups, includeOnly, excludeOnly, includePattern, excludePattern)
✗ .gogo.local: execution: unknown key "mdoe" (allowed: mode, concurrency)
```

`gogo validate` lists the same problems under each file it checks.

JSON and YAML files follow the same rules. A value must have the type the
schema gives its key, in both formats, so in YAML quote anything that should be
a string but reads as a number or a boolean (`"2024"`, `"true"`), and write
booleans as `true`/`false`, not `yes`/`no`. A key may appear only once in each
object, in JSON as in YAML.

The schema is published with every release from v4.0.0 on, so editors can
offer completion and inline errors for the gogo version you have installed
(`gogo --version`).
Reference it from a JSON config with the `$schema` key, which gogo accepts and
keeps when it rewrites the file:

```json
{
  "$schema": "https://raw.githubusercontent.com/daFish/gogo-meta/v<version>/internal/config/gogo.schema.json",
  "projects": {}
}
```

In YAML, use a `yaml-language-server` comment:

```yaml
# yaml-language-server: $schema=https://raw.githubusercontent.com/daFish/gogo-meta/v<version>/internal/config/gogo.schema.json
projects: {}
```

### Groups

A group is a named set of projects. Define groups in the config file and target
them with `--group` instead of spelling out directories every time:

```bash
# Run in every project of group "backend"
gogo exec --group backend "npm test"

# Several groups at once — the union of their projects
gogo exec --group backend,frontend "npm test"

# Works for every command that takes filters
gogo git status --group backend
gogo npm install --group frontend --sequential
```

Rules:

- Group members are project paths exactly as they appear under `projects`.
- Multiple groups are combined as a union; duplicates are collapsed.
- `--group` combines with the other filters via AND, so
  `--group backend --exclude-only libs/shared` runs in the backend projects
  except `libs/shared`.
- Predefined commands can name their groups via `groups` (see `migrate` above).
  A `--group` flag on the command line replaces the groups from the config.
- An unknown group name, or a group listing a project that is not configured,
  is reported when the group is used, so a group referring to a project from an
  overlay that is not loaded does not get in the way of unrelated commands.
  `gogo validate` checks every group up front and resolves the members against
  every config file it finds — in the current directory and next to the primary
  config — whether or not they were loaded.

### Execution

Every command that runs in all projects runs them in parallel by default, at
most 4 at a time. The top-level `execution` block changes that default for the
whole workspace:

```text
execution:
  mode: sequential   # parallel (default) | sequential
  concurrency: 2     # default: 4; only used in parallel mode
```

| Key           | Values                                 | Default    |
| ------------- | -------------------------------------- | ---------- |
| `mode`        | `parallel` or `sequential`             | `parallel` |
| `concurrency` | Maximum number of projects run at once | `4`        |

An empty block (`execution: {}`, or `execution:` with no value in YAML) sets
nothing. The mode and the concurrency are each taken from the first of these
sources that sets them:

| Source (most specific first)           | Mode                          | Concurrency         |
| -------------------------------------- | ----------------------------- | ------------------- |
| 1. Command line                        | `--parallel` / `--sequential` | `--concurrency <n>` |
| 2. `commands.<name>` (`gogo run` only) | `parallel: true\|false`       | `concurrency: <n>`  |
| 3. `execution` from the merged config  | `mode: parallel\|sequential`  | `concurrency: <n>`  |
| 4. Built-in default                    | parallel                      | 4                   |

So a predefined command with `parallel: false` (`deploy` above) stays
sequential while everything else runs in parallel, and `--sequential` beats
every config file. `--parallel` and `--sequential` cannot be used together, and
`--concurrency` must be at least 1.

The block can sit in the shared `.gogo`, in a `-f` overlay or in your
[`.gogo.local`](#personal-overlay-gogolocal), and is merged key by key: with
`concurrency: 2` in `.gogo` and only `mode: sequential` in `.gogo.local`, gogo
runs sequentially, and `--parallel` then runs with 2 workers.

**Output.** A parallel run prints each project's output as a whole, in the
order of the config, as soon as that project and every project listed before it
have finished. The output reads exactly like a sequential run, while the
projects still run concurrently. While a parallel run is in progress, a
terminal shows a progress line that names the project the output is waiting
on, so a slow project near the top does not look like a hang:
`⠋ Running 5/12, waiting on backend (3s)`. Piped output and CI logs get no
progress line. `gogo update`, `gogo sync` and `gogo git update` print their own
report instead.

**Rate-limited git hosts.** Several concurrent ssh connections can trip
`MaxStartups` or a rate limit on some git hosts, which shows up as failed
`git pull` or `git fetch` calls. Lower `execution.concurrency`, or set
`mode: sequential`, in `.gogo` for everyone or in `.gogo.local` for just your
machine, instead of passing `--concurrency` on every call.

`gogo git commit` always runs one project at a time, whatever the config and
the flags say, because commit hooks and signing expect one commit at a time.
The rebases of [`gogo sync`](#gogo-sync) run one at a time for the same reason;
everything else that command does follows the settings above.

### Sync

The top-level `sync` block sets the defaults of [`gogo sync`](#gogo-sync) for
the whole workspace:

```text
sync:
  rebase: true   # default: false
```

| Key      | Values                                                                     | Default |
| -------- | -------------------------------------------------------------------------- | ------- |
| `rebase` | `true` or `false`: rebase working branches onto the updated default branch | `false` |

The setting applies to every project that is not on its default branch; there is
no setting per project. Read [Rebasing](#rebasing-the-working-branch) before you
turn it on in a shared config: it rewrites commits.

An empty block (`sync: {}`, or `sync:` with no value in YAML) sets nothing. The
value is taken from the first of these sources that sets it: `--rebase` or
`--rebase=false` on the command line, `sync.rebase` from the merged config, and
the built-in default, which is off. So with `rebase: true` in `.gogo`, anyone can
opt out with `rebase: false` in their
[`.gogo.local`](#personal-overlay-gogolocal), or for one run with
`gogo sync --rebase=false`.

### Multiple Config Files

For large projects you can split configuration across multiple files and merge them at runtime using the `-f, --file` flag:

```bash
# Load primary .gogo plus additional projects from .gogo.devops
gogo -f .gogo.devops exec "npm test"

# Multiple overlays are applied in order
gogo -f .gogo.devops -f .gogo.extra git status
```

Overlay files follow the same format as the primary config (JSON or YAML). When merging:
- **Projects**: overlay entries are added; on key conflict the overlay wins
- **Ignore**: arrays are concatenated and deduplicated
- **Groups**: overlay entries are added; on name conflict the overlay wins
  (the overlay's project list replaces the base one)
- **Commands**: overlay entries are added; on key conflict the overlay wins
- **Execution** and **Sync**: merged key by key; a key the overlay sets wins, a
  key it leaves out keeps the base value

A group in an overlay may list projects defined in the base config, and vice
versa. At runtime group members are checked against the merged configuration;
`gogo validate` checks them against every config file it finds, so a split that
only resolves with `-f` still validates without it.

Overlay paths are resolved relative to the directory containing the primary config file.

Write commands (`project create`, `project import`) only modify the primary config file — overlay projects are never absorbed into it.

### Personal overlay: `.gogo.local`

A `.gogo.local` file sitting next to the primary config is **auto-merged on every normal command** (no `-f` needed) — think of it like `docker-compose.override.yml`. Its filename follows the primary's format: `.gogo.local` beside a JSON `.gogo`, `.gogo.local.yaml` beside a `.gogo.yaml`. Merge order is **primary → `.gogo.local` → `-f` overlays**.

Use it for personal additions: extra repos only you work with, a shared template you'd rather not pass with `-f` every time, or your own [`execution`](#execution) or [`sync`](#sync) setting (for example `mode: sequential` when your git host limits concurrent connections, or `rebase: true` to rebase on your machine only) without touching the shared `.gogo`. It is **not** merged by write commands (`project create`, `project import`, `git clone`), so your personal projects never leak into the shared `.gogo`.

#### Two-layer ignore model

The ignore destination mirrors the config layer, so personal choices never pollute the shared repo:

| What | Ignored via |
|------|-------------|
| The `.gogo.local` file itself | shared `.gitignore` (like `.env`; each dev keeps their own uncommitted) — added automatically by `gogo init`, `project import`, and `migrate` |
| Project dirs from the **shared** config (`.gogo`) | shared, tracked `.gitignore` |
| Project dirs from **`.gogo.local`** | `.git/info/exclude` — git's per-repo, uncommitted ignore; **never shared** |

`gogo git update` auto-adds local-only project directories to `.git/info/exclude`, so a personal repo cloned into the umbrella stays out of `git status` without touching the shared `.gitignore`.

> If a `.gogo.local.*` file exists in a format that doesn't match the primary (e.g. `.gogo.local.yaml` beside a JSON `.gogo`), gogo prints a warning that it will not be merged.

> **Note:** the merged config is the effective config — a `.gogo.local` with invalid JSON/YAML, or with a key the [schema](#schema) does not know, makes **every** gogo command fail until you fix or remove the file. gogo fails loudly here on purpose: silently ignoring a broken overlay would run commands against a different project set than you think you have.

Because gogo finds `.gogo.local` on its own, it gets the same ownership check as the primary config: a `.gogo.local` owned by another user is refused rather than merged. See [SECURITY.md](SECURITY.md).

## Commands

### Global Options

These options are available for most commands:

| Option                      | Description                                                                   |
| --------------------------- | ----------------------------------------------------------------------------- |
| `-f, --file <path>`         | Additional config file to merge (repeatable)                                  |
| `--group <names>`           | Only target projects of the named group(s) (comma-separated)                  |
| `--include-only <dirs>`     | Only target specified directories (comma-separated)                           |
| `--exclude-only <dirs>`     | Exclude specified directories (comma-separated)                               |
| `--include-pattern <regex>` | Include directories matching regex pattern                                    |
| `--exclude-pattern <regex>` | Exclude directories matching regex pattern                                    |
| `--parallel`                | Run in parallel (default unless the config sets `execution.mode: sequential`) |
| `--sequential`              | Run one project at a time                                                     |
| `--concurrency <n>`         | Maximum parallel processes (default: 4, or `execution.concurrency`)           |

Commands that run in all projects run in parallel unless the config or
`--sequential` says otherwise; see [Execution](#execution).

---

### `gogo init`

Initialize a new gogo-meta repository by creating a config file.

```bash
gogo init                  # Create .gogo (JSON, default)
gogo init --format yaml    # Create .gogo.yaml (YAML)
gogo init --force          # Overwrite existing config file
```

| Option              | Description                                    |
| ------------------- | ---------------------------------------------- |
| `-f, --force`       | Overwrite existing config file                 |
| `--format <format>` | Config file format: `json` (default) or `yaml` |

---

### `gogo exec <command>`

Execute an arbitrary command in all project directories.

```bash
# Run in every project, 4 at a time (the default)
gogo exec "npm test"

# Run in one project after another
gogo exec "npm install" --sequential

# Run with limited concurrency
gogo exec "npm run build" --concurrency 2

# Filter to specific projects
gogo exec "git status" --include-only api,web

# Target a group defined in the config
gogo exec "echo hello" --group backend

# Exclude projects
gogo exec "npm install" --exclude-only docs

# Use regex patterns
gogo exec "npm test" --include-pattern "^libs/"
```

| Option                      | Description                                  |
| --------------------------- | -------------------------------------------- |
| `--group <names>`           | Only target projects of the named group(s)   |
| `--include-only <dirs>`     | Only run in specified directories            |
| `--exclude-only <dirs>`     | Skip specified directories                   |
| `--include-pattern <regex>` | Include directories matching pattern         |
| `--exclude-pattern <regex>` | Exclude directories matching pattern         |
| `--parallel`                | Run in parallel, overriding `execution.mode` |
| `--sequential`              | Run one project at a time                    |
| `--concurrency <n>`         | Max parallel processes (default: 4)          |

---

### `gogo run [name]`

Run a predefined command from the `.gogo` file.

```bash
# List available commands
gogo run
gogo run --list

# Run a predefined command
gogo run build

# Override config options with CLI flags
gogo run test --sequential
gogo run deploy --include-only api

# Commands can define defaults in .gogo:
# - parallel: true/false (false keeps the command sequential)
# - concurrency: number
# - groups: array of group names
# - includeOnly/excludeOnly: array of directories
# - includePattern/excludePattern: regex patterns
# CLI flags override these config defaults
```

| Option                      | Description                                                   |
| --------------------------- | ------------------------------------------------------------- |
| `-l, --list`                | List all available commands                                   |
| `--group <names>`           | Only target projects of the named group(s) (overrides config) |
| `--include-only <dirs>`     | Only run in specified directories (overrides config)          |
| `--exclude-only <dirs>`     | Skip specified directories (overrides config)                 |
| `--include-pattern <regex>` | Include directories matching pattern (overrides config)       |
| `--exclude-pattern <regex>` | Exclude directories matching pattern (overrides config)       |
| `--parallel`                | Run in parallel (overrides config)                            |
| `--sequential`              | Run one project at a time (overrides config)                  |
| `--concurrency <n>`         | Max parallel processes (overrides config, default: 4)         |

---

### `gogo git clone <url>`

Clone a meta repository and all its child repositories.

```bash
# Clone to directory matching repo name
gogo git clone git@github.com:org/meta-repo.git

# Clone to custom directory
gogo git clone git@github.com:org/meta-repo.git -d my-project
```

| Option                  | Description           |
| ----------------------- | --------------------- |
| `-d, --directory <dir>` | Target directory name |

---

### `gogo git update`

Clone any child repositories defined in `.gogo` that don't exist locally.

```bash
gogo git update
gogo git update --sequential
gogo git update --include-only api,web
```

| Option                  | Description                                    |
| ----------------------- | ---------------------------------------------- |
| `--group <names>`       | Only target projects of the named group(s)     |
| `--include-only <dirs>` | Only update specified projects                 |
| `--exclude-only <dirs>` | Skip specified projects                        |
| `--parallel`            | Clone in parallel, overriding `execution.mode` |
| `--sequential`          | Clone one project at a time                    |
| `--concurrency <n>`     | Max parallel clones (default: 4)               |

---

### `gogo git status`

Show git status across all repositories.

```bash
gogo git status
gogo git status --sequential
gogo git status --include-only api
```

| Option                  | Description                                  |
| ----------------------- | -------------------------------------------- |
| `--group <names>`       | Only target projects of the named group(s)   |
| `--include-only <dirs>` | Only check specified projects                |
| `--exclude-only <dirs>` | Skip specified projects                      |
| `--parallel`            | Run in parallel, overriding `execution.mode` |
| `--sequential`          | Run one project at a time                    |
| `--concurrency <n>`     | Max parallel processes (default: 4)          |

---

### `gogo git pull`

Pull changes in all repositories.

```bash
gogo git pull
gogo git pull --concurrency 2
```

| Option                  | Description                                   |
| ----------------------- | --------------------------------------------- |
| `--group <names>`       | Only target projects of the named group(s)    |
| `--include-only <dirs>` | Only pull specified projects                  |
| `--exclude-only <dirs>` | Skip specified projects                       |
| `--parallel`            | Pull in parallel, overriding `execution.mode` |
| `--sequential`          | Pull one project at a time                    |
| `--concurrency <n>`     | Max parallel pulls (default: 4)               |

---

### `gogo git push`

Push changes in all repositories.

```bash
gogo git push
gogo git push --include-only api,web
```

| Option                  | Description                                   |
| ----------------------- | --------------------------------------------- |
| `--group <names>`       | Only target projects of the named group(s)    |
| `--include-only <dirs>` | Only push specified projects                  |
| `--exclude-only <dirs>` | Skip specified projects                       |
| `--parallel`            | Push in parallel, overriding `execution.mode` |
| `--sequential`          | Push one project at a time                    |
| `--concurrency <n>`     | Max parallel pushes (default: 4)              |

---

### `gogo git branch [name]`

List, create, or delete branches across all repositories.

```bash
# List branches
gogo git branch

# List all branches (including remote)
gogo git branch --all

# Create a new branch
gogo git branch feature/new-feature

# Delete a branch
gogo git branch feature/old-feature --delete
```

| Option                  | Description                                  |
| ----------------------- | -------------------------------------------- |
| `-d, --delete`          | Delete the specified branch                  |
| `-a, --all`             | List all branches (local and remote)         |
| `--group <names>`       | Only target projects of the named group(s)   |
| `--include-only <dirs>` | Only target specified projects               |
| `--exclude-only <dirs>` | Skip specified projects                      |
| `--parallel`            | Run in parallel, overriding `execution.mode` |
| `--sequential`          | Run one project at a time                    |
| `--concurrency <n>`     | Max parallel processes (default: 4)          |

---

### `gogo git checkout <branch>`

Checkout a branch in all repositories.

```bash
# Checkout existing branch
gogo git checkout main

# Create and checkout new branch
gogo git checkout -b feature/new-feature
```

| Option                  | Description                                  |
| ----------------------- | -------------------------------------------- |
| `-b, --create`          | Create the branch if it doesn't exist        |
| `--group <names>`       | Only target projects of the named group(s)   |
| `--include-only <dirs>` | Only target specified projects               |
| `--exclude-only <dirs>` | Skip specified projects                      |
| `--parallel`            | Run in parallel, overriding `execution.mode` |
| `--sequential`          | Run one project at a time                    |
| `--concurrency <n>`     | Max parallel processes (default: 4)          |

---

### `gogo git commit`

Commit changes in all repositories with the same message.

```bash
gogo git commit -m "Update dependencies"
gogo git commit -m "Fix bug" --include-only api
```

Commits always run one project at a time, regardless of `execution.mode` and
`--parallel`: commit hooks and commit signing (such as a GPG passphrase prompt)
expect one commit at a time.

| Option                  | Description                                |
| ----------------------- | ------------------------------------------ |
| `-m, --message <msg>`   | Commit message (required)                  |
| `--group <names>`       | Only target projects of the named group(s) |
| `--include-only <dirs>` | Only commit in specified projects          |
| `--exclude-only <dirs>` | Skip specified projects                    |

---

### `gogo project create <folder> <url>`

Create and initialize a new child repository.

```bash
gogo project create libs/new-lib git@github.com:org/new-lib.git
```

This will:

1. Create the directory
2. Initialize git
3. Add the remote origin
4. Add the project to `.gogo`
5. Add the path to `.gitignore`

---

### `gogo project import <folder> [url]`

Import an existing repository as a child project.

```bash
# Clone and import a remote repository
gogo project import api git@github.com:org/api.git

# Import an existing local directory (reads remote from git)
gogo project import existing-folder

# Register without cloning (clone later with gogo git update)
gogo project import api git@github.com:org/api.git --no-clone
```

| Option       | Description                                 |
| ------------ | ------------------------------------------- |
| `--no-clone` | Register project in `.gogo` without cloning |

This will:

1. Clone the repository (if URL provided and directory doesn't exist, unless `--no-clone`)
2. Add the project to `.gogo`
3. Add the path to `.gitignore` (unless `--no-clone`)

---

### `gogo npm install`

Run `npm install` in all projects.

```bash
gogo npm install
gogo npm i  # Alias
gogo npm install --sequential
```

| Option                  | Description                                  |
| ----------------------- | -------------------------------------------- |
| `--group <names>`       | Only target projects of the named group(s)   |
| `--include-only <dirs>` | Only install in specified projects           |
| `--exclude-only <dirs>` | Skip specified projects                      |
| `--parallel`            | Run in parallel, overriding `execution.mode` |
| `--sequential`          | Run one project at a time                    |
| `--concurrency <n>`     | Max parallel installs (default: 4)           |

---

### `gogo npm ci`

Run `npm ci` in all projects (clean install from lockfile).

```bash
gogo npm ci
gogo npm ci --concurrency 2
```

| Option                  | Description                                  |
| ----------------------- | -------------------------------------------- |
| `--group <names>`       | Only target projects of the named group(s)   |
| `--include-only <dirs>` | Only run in specified projects               |
| `--exclude-only <dirs>` | Skip specified projects                      |
| `--parallel`            | Run in parallel, overriding `execution.mode` |
| `--sequential`          | Run one project at a time                    |
| `--concurrency <n>`     | Max parallel processes (default: 4)          |

---

### `gogo npm link`

Create npm links between projects for local development.

```bash
# Create global npm links for all projects
gogo npm link

# Create symlinks between all interdependent projects
gogo npm link --all
```

| Option                  | Description                                              |
| ----------------------- | -------------------------------------------------------- |
| `--all`                 | Link all projects bidirectionally (symlink dependencies) |
| `--group <names>`       | Only target projects of the named group(s)               |
| `--include-only <dirs>` | Only link specified projects                             |
| `--exclude-only <dirs>` | Skip specified projects                                  |

---

### `gogo npm run <script>`

Run an npm script in all projects.

```bash
# Run in all projects, 4 at a time
gogo npm run build

# Run in one project after another
gogo npm run test --sequential

# Only run if script exists
gogo npm run lint --if-present
```

| Option                  | Description                                   |
| ----------------------- | --------------------------------------------- |
| `--if-present`          | Only run if the script exists in package.json |
| `--group <names>`       | Only target projects of the named group(s)    |
| `--include-only <dirs>` | Only run in specified projects                |
| `--exclude-only <dirs>` | Skip specified projects                       |
| `--parallel`            | Run in parallel, overriding `execution.mode`  |
| `--sequential`          | Run one project at a time                     |
| `--concurrency <n>`     | Max parallel processes (default: 4)           |

---

### `gogo validate`

Validate all config files in the current directory.

```bash
gogo validate
```

Checks `.gogo`, `.gogo.yaml`, and `.gogo.yml` files for valid syntax and validates them against the [config schema](#schema): unknown keys, wrong types and out-of-range values are reported with their location.

---

### `gogo update`

Converge the working copy on the configuration in one run: move projects that
are checked out at another path, clone the ones that are missing, and
fast-forward the rest.

```bash
gogo update                    # move, clone and fast-forward everything
gogo update --dry-run          # show what would happen, change nothing
gogo update --sequential       # clone and fast-forward one project at a time
gogo update --no-pull          # only move and clone
gogo update --group backend    # restrict to a group
```

| Option                   | Description                                                      |
| ------------------------ | ---------------------------------------------------------------- |
| `--dry-run`              | Show what would be done without changing anything                |
| `--no-migrate`           | Do not move projects checked out at another path                 |
| `--no-clone`             | Do not clone projects that are missing                           |
| `--no-pull`              | Do not fast-forward projects that are present                    |
| `--parallel`             | Clone and fast-forward concurrently, overriding `execution.mode` |
| `--sequential`           | Clone and fast-forward one project at a time                     |
| `--concurrency <n>`      | Max parallel processes (default: 4)                              |
| `--group <names>`        | Only target projects of the named group(s)                       |
| `--include-only <dirs>`  | Only update specified projects                                   |
| `--exclude-only <dirs>`  | Skip specified projects                                          |
| `--include-pattern <re>` | Include projects matching a regex                                |
| `--exclude-pattern <re>` | Exclude projects matching a regex                                |

**What it never does.** `gogo update` does not merge, rebase, stash, or switch
branches. Each present project is fetched and then advanced with
`git merge --ff-only`, so a project that has diverged from its upstream is
reported and left untouched for you to resolve. It only advances the branch each
project is on; to update the default branch while you work on another one, use
[`gogo sync`](#gogo-sync).

A dirty working tree is not a reason to skip a project: the fast-forward is
attempted, and git itself refuses it when your local changes would be
overwritten. Work in progress that does not overlap the incoming changes
survives.

| Situation                          | Result                                        |
| ---------------------------------- | --------------------------------------------- |
| Behind upstream                    | `updated (N commit(s))`                       |
| Up to date, or ahead only          | `up to date` — nothing is pushed for you      |
| Diverged from upstream             | **failed** — resolve it manually              |
| Detached HEAD, or no upstream      | skipped, and the run still succeeds           |
| Occupied by a different repository | **failed** — no move is applied for any project |

Exit code is `1` when any project failed, `0` otherwise. Projects that were
skipped never cause a non-zero exit.

Passing `--no-migrate --no-clone --no-pull` together is an error: there would be
nothing left to do.

---

### `gogo sync`

Converge the working copy like [`gogo update`](#gogo-update), but fast-forward the
**default branch** of every project instead of the branch it is on, and put you
back on your branch with your uncommitted changes restored. It needs git 2.27 or
newer.

```bash
gogo sync                    # move, clone and update every default branch
gogo sync --dry-run          # show what would happen, change nothing
gogo sync --rebase           # also rebase working branches onto the default branch
gogo sync --rebase=false     # do not rebase, whatever the config says
gogo sync --group backend    # restrict to a group
```

| Option                   | Description                                                               |
| ------------------------ | ------------------------------------------------------------------------- |
| `--dry-run`              | List the steps for each project without changing anything                 |
| `--no-migrate`           | Do not move projects checked out at another path                          |
| `--no-clone`             | Do not clone projects that are missing                                    |
| `--rebase`               | Rebase working branches onto the default branch, overriding `sync.rebase` |
| `--parallel`             | Clone and sync concurrently, overriding `execution.mode`                  |
| `--sequential`           | Clone and sync one project at a time                                      |
| `--concurrency <n>`      | Max parallel processes (default: 4)                                       |
| `--group <names>`        | Only target projects of the named group(s)                                |
| `--include-only <dirs>`  | Only sync specified projects                                              |
| `--exclude-only <dirs>`  | Skip specified projects                                                   |
| `--include-pattern <re>` | Include projects matching a regex                                         |
| `--exclude-pattern <re>` | Exclude projects matching a regex                                         |

Projects that moved are renamed and missing ones are cloned, exactly as in
`gogo update`. Each remaining project is fetched, and when there is something to
update, gogo:

1. stashes your uncommitted changes, untracked files included
2. switches to the default branch, creating it if there is no local one
3. fast-forwards it to `origin/<default>`
4. switches back to the branch or commit you were on
5. rebases that branch onto the default branch, if
   [rebasing](#rebasing-the-working-branch) is on
6. restores your changes; what was staged is staged again where git can do so

Steps that do not apply are left out, and a working copy with nothing to update is
not touched. Ignored files are not stashed: if the default branch tracks a file
that is ignored on yours (a `.env`, say), gogo reports the project as failed
rather than overwrite it. Once gogo has started to change a project, neither
Ctrl-C nor closing the terminal interrupts it: that project is finished first, so
no work is left behind in a stash. If gogo was killed all the same, the next run
tells you about the changes that are still in the stash. Two runs in the same
repository take turns.

| Situation                                                | Result                                                                  |
| -------------------------------------------------------- | ----------------------------------------------------------------------- |
| Default branch behind origin                             | `main updated (N commit(s)), back on feature/x, local changes restored` |
| No local default branch                                  | `main created`, tracking origin                                         |
| Nothing to update                                        | `main up to date` — the working copy is not touched                     |
| Default branch ahead only                                | `main up to date (ahead N, not pushed)` — nothing is pushed for you     |
| Default branch diverged from origin                      | **failed** — untouched and not rebased, resolve it manually             |
| Default branch checked out in another worktree           | updated there if that is a project too, otherwise **failed**            |
| Working branch rebased                                   | `feature/x rebased onto main`                                           |
| Rebase asked for, but not safe or not possible           | `not rebased (<reason>)`, see [below](#rebasing-the-working-branch)     |
| Detached HEAD                                            | default branch updated, then the same commit is checked out again       |
| On another branch without commits                        | skipped, and the run still succeeds                                     |
| Merge, rebase, cherry-pick, revert or bisect in progress | **failed** — untouched, finish or abort it first                        |
| Unresolved conflicts from before                         | **failed** — untouched, resolve them first                              |
| Stashing would lose something                            | **failed** — untouched, see [below](#what-a-stash-does-not-keep)        |
| Default branch of origin unknown or not fetched          | **failed** — untouched, the message says what to run                    |
| Origin has no commits                                    | **failed** — untouched                                                  |
| git refuses a step                                       | **failed** — back on your branch, local changes restored                |
| Conflicts while rebasing or restoring changes            | **failed** — left for you to resolve, see below                         |
| Occupied by a different repository                       | **failed** — no move is applied for any project                         |

Exit code is `1` when any project failed, `0` otherwise. Projects that were
skipped never cause a non-zero exit. A dry run does not contact the remotes, so it
lists the steps that would run if there is something to update. What it can tell
without them, such as a default branch that already diverged, fails the dry run as
it would fail the real one.

**Which branch is the default branch.** The one recorded in `origin/HEAD`, which
git sets when it clones. gogo asks origin only when nothing is recorded, and
never guesses a name: if origin does not say either, the project fails. The
record does not follow a rename on the server, so after the default branch was
renamed, refresh it:

```bash
git remote set-head origin --auto               # in one project
gogo exec "git remote set-head origin --auto"   # in every project
```

**Your working branch is not pulled.** `gogo sync` does not update it from its own
upstream, so commits others pushed to `origin/feature/x` do not arrive. Use
`gogo update` for that, and do so before you rebase a branch others push to.
Nothing is ever pushed.

#### Conflicts

gogo never resolves a conflict. It leaves the project as git left it, keeps the
entry of anything it stashed, exits with `1` and prints the next step for each
affected project after the summary:

- **Restoring your changes conflicts.** This can happen when you work directly on
  the default branch, or after a rebase. The changes are applied with conflict
  markers. Resolve them, do whatever else the next step lists, then run
  `git stash drop`; until then your changes are also kept in the stash.
- **The rebase conflicts.** The rebase is left in progress, and changes that were
  stashed are *not* applied on top of it. Resolve the conflicts and run
  `git rebase --continue`. Only if the printed next step says so, run
  `git stash pop --index` afterwards to get your local changes back: when gogo
  stashed nothing, that command would apply an older stash of yours.
- **An untracked file now exists in the updated branch.** Everything else is
  restored, but your version of that file stays in the stash entry. The next step
  names the file and the entry. Copy it out before you drop the entry, for
  example with `git show '4f2a9c0^3:notes.txt' > my-notes.txt`.
- **Staged changes cannot be staged again.** Your files are restored. If you had
  staged a version that differs from the file, that version stays in the stash
  entry, and the next step names it (`git show '4f2a9c0^2:<file>'`).

The stash entry is also kept, and not applied, when gogo cannot switch back to
your branch, so your changes never land on the wrong one. Worktrees of one
repository share its stash, so there the next steps name the entry by its id
instead of relying on it being the latest.

#### What a stash does not keep

A git stash does not save everything it removes. gogo looks for these cases first
and leaves the project untouched when it finds one:

- changes to a file marked `git update-index --assume-unchanged`. Mark it with
  `--skip-worktree` instead, which git respects.
- an ignored file or a git repository in the place of a tracked file, for example in
  a directory that replaced it
- a nested repository that git does not recognize as one, because its `.git`
  directory is damaged

Some things no check can save. They only matter for projects that have uncommitted
changes and something to update:

- What a clean filter removes from a file, such as notebook outputs stripped by
  `nbstripout`, is gone from the restored file. Line endings can change in the same
  way with `core.autocrlf`.
- Empty directories, a commit message prepared by `git merge --squash`, and the
  permissions of tracked files beyond the executable bit are not restored. Those of
  untracked files that not everybody may read, such as keys, and of directories with
  untracked files that not everybody may enter are. When your changes stay in the
  stash, the next step has the `chmod` commands to run after you restore them.

#### Rebasing the working branch

Off by default. Turn it on for one run with `--rebase`, or for every run with
[`sync.rebase`](#sync). Know what it does before you do:

- It applies to **every project that is not on its default branch**, long-lived
  branches such as `develop` or `release/1.x` included. To leave a project out,
  exclude it from the run with a filter.
- It **rewrites commits**. A branch that was already pushed needs a force push
  afterwards (`git push --force-with-lease`). gogo does not do that for you, and
  `gogo git push` is rejected for such a branch. Merge commits on the branch are
  flattened, as with any plain `git rebase`.
- It **leaves a branch alone** when git would lose something without a word: when a
  merge commit on it is not what git makes of its parents, because it resolved
  conflicts or left something out, when it merged more than two branches at once,
  when a file marked `--assume-unchanged` has changes, or when one of its commits has
  a file that is ignored and present now. The result says `not rebased` and why. Run
  `git rebase` yourself if that is what you want. Branches with merge commits need
  git 2.35 or later.
- It runs whenever the branch lacks commits of the default branch, even if this
  run fetched nothing new.
- Rebases run one project at a time, even with `--parallel`, because they can
  trigger commit signing.

A branch that shares no history with the default branch, such as `gh-pages`, is
never rebased, and neither is one in a shallow clone whose history is too short, or
anything in a project whose default branch has diverged from origin. If a rebase fails for a reason other than conflicts, such as
commit signing, gogo aborts it and restores your branch and your changes.

---

### `gogo migrate`

Move/rename working-copy directories to match the configuration.

```bash
gogo migrate           # Rename directories to match .gogo config paths
gogo migrate --dry-run # Show what would be moved without making any changes
```

| Option      | Description                                               |
| ----------- | --------------------------------------------------------- |
| `--dry-run` | Show what would be moved without changing anything        |

---

## Examples

### Setting Up a New Meta Repository

```bash
mkdir my-project && cd my-project
gogo init
gogo project import backend git@github.com:org/backend.git
gogo project import frontend git@github.com:org/frontend.git
gogo project import shared git@github.com:org/shared.git
gogo npm install
```

### Daily Development Workflow

```bash
# Start of day: pull all changes
gogo git pull

# Check status across all repos
gogo git status

# Create feature branch everywhere
gogo git checkout -b feature/my-feature

# Update the default branch everywhere without leaving the feature branch
gogo sync

# Run tests
gogo npm run test

# Commit changes
gogo git commit -m "Add feature"

# Push changes
gogo git push
```

### Working with Specific Projects

```bash
# Only work with API and shared libs
gogo exec "npm test" --include-only api,libs/shared

# Exclude documentation from builds
gogo npm run build --exclude-only docs

# Target all libs
gogo git status --include-pattern "^libs/"
```

## Development

### Prerequisites

- Go 1.24 or higher
- Git

### Build Commands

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

### Project Structure

```
./
├── cmd/gogo/          # Entry point
├── internal/
│   ├── cli/           # Cobra command definitions
│   ├── config/        # Config parsing, merging, validation
│   ├── executor/      # Shell command execution
│   ├── filter/        # Include/exclude filtering
│   ├── gitstate/      # Git inspection, fetch and fast-forward
│   ├── gitwork/       # Git stash, branch switching and rebase
│   ├── loop/          # Multi-repo orchestration
│   ├── output/        # Terminal formatting
│   └── ssh/           # SSH host key management
├── Makefile
├── .golangci.yml
└── go.mod
```

## Security

gogo runs arbitrary shell commands from the `.gogo` file (`gogo run`) and from the command line (`gogo exec`). Only run gogo in meta-repositories you trust. See [SECURITY.md](SECURITY.md) for the full trust model and the built-in hardening.

## Requirements

- Go 1.24 or higher
- Git (2.27 or newer for `gogo sync`)

## License

MIT
