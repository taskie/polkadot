# Changelog

All notable changes to this project are documented in this file.
It is generated from the commit history by [git-cliff](https://git-cliff.org).

## [0.2.0] - 2026-12-10

### Features

- Set missingkey=zero on template to render undefined keys as empty string (2d94a85)
- Join fragments with one blank line and collapse excess newlines, add -raw to disable (fd62923)
- Add polkadot.yml config (-c) to specify entry files, inline tags, and components (ab24cb8)
- Add -v flag; quiet by default, results to stdout and diagnostics to stderr (602af0a)
- Inject version at build time via ldflags with build-info fallback (faf7da7)
- Support optional entry files via {path, optional} in polkadot.yml entries (eaceb73)
- Decode all YAML strictly and validate required fields in rules.yml and paths.yml (adf1f1e)
- Support optional components via {path, optional} in polkadot.yml (799cce6)
- **BREAKING** Default only null tag values to the tag name and keep explicit empty strings (00da85a)
- Add check_command to rules.yml to verify generated content with an argv before replacing the file, run only with check_commands: true in polkadot.yml (5fd7f7c)
- Leave generated files with identical content and mode untouched to keep their mtime (b9125ae)
- Add -d to show a unified diff of each changed file, without writing when combined with -n (5dcfa9a)
- Add versions to polkadot.yml to set tags from tool versions extracted by regexp, with at_least/below ranges and -no-exec for dry runs (8d0ead4)

### Bug Fixes

- Skip env collector entry when environment variable is unset (da2f55a)
- Use regexp.Compile instead of MustCompile to return error on invalid pattern (2d86733)
- Use 0755 for MkdirAll and propagate its error (b33e83c)
- Replace string path concatenation with filepath.Join (6449df8)
- Wrap errors with context throughout pipeline (1923c24)
- Rewrite expandHome using os.UserHomeDir and filepath.Join (7b54193)
- Write generated files atomically via temp file and rename, applying mode to existing files (9719199)
- Only skip missing base dir in Weaver.Walk and propagate other walk errors (8685e09)
- Use first resolving candidate in paths.yml instead of the last (4f2b39e)
- Validate component dirs upfront and report missing or non-directory paths clearly (34eef8e)
- Normalize newlines only at fragment joins and keep blank lines inside plain fragments (b3079e0)
- Match rule patterns against slash-separated relative paths on every OS (03e7566)

### Refactor

- Use filepath.WalkDir instead of filepath.Walk in Weaver (6a5b9c9)
- Replace stringInSlice with slices.Contains (2a45f0f)
- Consolidate config file loading into loadYAML and only skip missing files (466496d)
- Use maps.Copy, slices.Sorted(maps.Keys), range over int, and bytes.Lines now that Go 1.27 is required (9210ebc)

## [0.1.0] - 2024-01-02

- **BREAKING** `paths.yml` takes a list of candidates per tag; add the `file` and `dir` types.
- Support double negation (`!!tag`) in tags and `mode` in `rules.yml`.

## [0.0.3] - 2021-12-01

- Add the `env` type to `paths.yml`; build with Go modules and release with GoReleaser.

## [0.0.2a] - 2017-02-02

- Use the current directory as the dotfiles root and add `-V`.

## [0.0.1] - 2017-02-02

- Initial release: generate dotfiles by concatenating tag-gated fragments.
