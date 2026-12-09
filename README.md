# polkadot

[![ci](https://github.com/taskie/polkadot/actions/workflows/ci.yml/badge.svg)](https://github.com/taskie/polkadot/actions/workflows/ci.yml)
[![codecov](https://codecov.io/gh/taskie/polkadot/branch/main/graph/badge.svg)](https://codecov.io/gh/taskie/polkadot)

An application to generate dotfiles from https://github.com/taskie/dotfiles .

## Usage

```
polkadot [-c <polkadot.yml>] [-n] [-d] [-no-exec] [-raw] [-v] [-V] [<component-dir> ...]
```

- `-c` — path to a `polkadot.yml` config (default: `./polkadot.yml` if present).
- `-n` — dry run; resolve everything but don't write any files.
- `-d` — show a unified diff of each file that would change; with `-n`, nothing
  is written.
- `-no-exec` — with `-n` (required), run no commands at all: the `versions`
  commands of `polkadot.yml` are skipped and their tags stay unset. For looking
  into dotfiles you do not trust yet, e.g. `polkadot -n -d -no-exec`.
- `-raw` — concatenate fragments without normalizing newlines.
- `-v` — verbose; show status headers, debug logs, and each target's sources.
- `-V` — print the version and exit.

The positional arguments are *component directories* that hold the fragments
and config to assemble. If given, they replace `components` in `polkadot.yml`.

Without a `polkadot.yml`, `polkadot` runs from your dotfiles root (the current
working directory), which must contain `entry.yml`.

### Example

Lay out a dotfiles repo like this:

```
dotfiles/
├── entry.yml            # tags that describe this machine
└── common/              # a component directory
    ├── tags.yml         # tag dependency graph
    ├── rules.yml        # which fragments build which output files
    ├── paths.yml        # resolve tag values from the host
    └── bash/
        ├── 00-base.sh         # always included
        ├── 10-linux_linux.sh  # included only when the `linux` tag is set
        └── 20-prompt_gtp.sh   # rendered as a Go template (`gtp` tag)
```

`entry.yml` activates the tags for the current host. An omitted (`null`) value
defaults to the tag name; an explicitly empty string (`""`) stays empty:

```yaml
linux:
arch:
```

`common/rules.yml` maps an output file to the fragments that compose it:

```yaml
~/.bashrc:
  dir: /bash
  pat: \.sh$
  mode: "644"
  check_command: [bash, -n, "{}"]  # optional: keep the old file if this fails
```

`check_command` is an argv run without a shell on a temporary file holding the
new content; polkadot stops without replacing the file if the command fails.
An argument that is exactly `{}` is replaced with the file's path (as in
`find -exec`); without one, the path is appended. For a shell, take the path as
`"$1"` rather than pasting it into the script:
`[sh, -c, 'zsh -n "$1" && grep -q compinit "$1"', sh]`.

As `rules.yml` comes from the component directories, `check_command` runs only
when `polkadot.yml` sets `check_commands: true`; `false` skips it. Left unset,
a run with such rules is refused (a dry run, which never runs them, only warns).

`common/paths.yml` resolves tag values by probing the system:

```yaml
emacs:
  - type: exec   # value becomes the absolute path found via `which`
```

Generate the dotfiles:

```sh
cd path/to/dotfiles
polkadot -n common     # preview what would be written
polkadot -n -d common  # ...and how each file would change
polkadot common        # write the files (here, ~/.bashrc)
```

### `polkadot.yml`

Instead of passing everything on the command line, put a `polkadot.yml` in the
dotfiles root. Relative paths in it are resolved against its own directory, so
it works from any cwd:

```yaml
entries:            # merged in order, later wins (default: [entry.yml])
  - entry.yml
  - hosts/myhost.yml
  - path: entry.local.yml   # skipped if it does not exist
    optional: true
tags:               # inline entry tags, merged last
  wsl:
components:         # component dirs, later ones override earlier ones
  - common
  - path: private   # skipped if it does not exist
    optional: true
raw: false          # same as -raw
check_commands: true  # run the check_command of rules (false: skip them)
versions:           # tags from the versions of tools (see below)
  tmux32: {command: [tmux, -V], at_least: "3.2"}
```

```sh
polkadot -c ~/dotfiles/polkadot.yml -n
```

For each output file, matching fragments are concatenated in sorted order with
one blank line between them (`-raw` joins them verbatim); a
fragment is included only when every tag encoded in its filename
(`name_tag1_tag2.ext`) is active. Fragments tagged `gtp` are rendered with Go's
`text/template`, receiving the resolved tag map as their data, so
`{{if .linux}}` tests for an active tag. An undefined tag renders as an empty
string, as does a tag set to `""`, which still activates matching fragments.

See [ARCHITECTURE.md](ARCHITECTURE.md) for the full pipeline.

#### `versions`

`versions` in `polkadot.yml` sets tags from the versions of tools, so that a
fragment can depend on one (`tmux.d/extended-keys_tmux32.conf`) without a
runtime check such as `if-shell`:

```yaml
versions:
  tmuxversion: {command: [tmux, -V]}                   # "3.4"
  tmux32: {command: [tmux, -V], at_least: "3.2"}       # set only for >= 3.2
  tmux2: {command: [tmux, -V], at_least: "2", below: "3"}
  bash: {command: [bash, --version], pattern: 'version (\d+\.\d+)'}
```

- `command` is an argv run without a shell, with stdin from `/dev/null`,
  `LC_ALL=C`, and a `timeout` (default `5s`). A bare name is looked up in
  `PATH`; a path is relative to `polkadot.yml`. Each distinct command runs once
  and is reported on stderr (`info: run ["tmux" "-V"] (LC_ALL=C)`). If the
  command is not found, the tag is not set.
- The version is the first group of `pattern`, or its whole match; by default
  the first `\d+(\.\d+)+` in the output.
- `at_least` / `below` set the tag only when the version is in that range,
  compared as dot-separated numbers (`3.2` = `3.2.0` < `3.10`); the version must
  then be such numbers, so capture only them (`'tmux (\d+(?:\.\d+)*)'` for
  `tmux 3.3a`).
- A failing command, a timeout, or no version in the output is an error,
  unless `optional: true`.
- The tag name must be letters and digits, to work as `{{.tmux32}}` and in file
  names. These tags override `paths.yml`, and an entry can reject one
  (`!tmux32`).
- Only `polkadot.yml` can declare commands, not the component directories.
  They run with `-n` too; use `-n -no-exec` to run none.

## License

Apache 2.0
