package main

import (
	"bytes"
	"cmp"
	"container/list"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"text/template"
	"time"

	"github.com/fatih/color"
	"go.yaml.in/yaml/v3"
)

// version is injected at build time via -ldflags "-X main.version=...".
var version = ""

// getVersion returns the injected version, falling back to the module version
// recorded by `go install ...@vX.Y.Z`, or "dev" for local builds.
func getVersion() string {
	if version != "" {
		return version
	}
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" && info.Main.Version != "(devel)" {
		return strings.TrimPrefix(info.Main.Version, "v")
	}
	return "dev"
}

// Output policy: stdout carries the result (the list of target files, plus
// their sources with -v); stderr carries status headers and debug logs, which
// are shown only with -v, except for info messages, the dry-run notice and
// errors.

func main() {
	err := run()
	if err != nil {
		color.New(color.FgRed, color.Bold).Fprint(os.Stderr, "* Failed: ")
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	configFlag := flag.String("c", "", "path to "+configFileName+" (default: ./"+configFileName+" if it exists)")
	dryRunFlag := flag.Bool("n", false, "performs a trial run")
	diffFlag := flag.Bool("d", false, "shows a diff of each file that changes (with -n, without writing)")
	noExecFlag := flag.Bool("no-exec", false, "with -n, runs no commands: those of `versions` in "+configFileName+" are skipped (their tags stay unset)")
	rawFlag := flag.Bool("raw", false, "concatenate files without normalizing newlines")
	verboseFlag := flag.Bool("v", false, "shows status headers, debug logs, and sources")
	versionFlag := flag.Bool("V", false, "shows version info")
	flag.Parse()
	if *versionFlag {
		fmt.Println(getVersion())
		return nil
	}

	pwd, err := os.Getwd()
	if err != nil {
		return err
	}

	var raw *bool
	flag.Visit(func(f *flag.Flag) {
		if f.Name == "raw" {
			raw = rawFlag
		}
	})
	app, err := NewApp(pwd, *configFlag, flag.Args(), raw)
	if err != nil {
		return err
	}
	app.verbose = *verboseFlag
	app.dryRun = *dryRunFlag
	app.noExec = *noExecFlag
	if *diffFlag {
		app.diff = os.Stdout
	}

	app.status(color.FgCyan, "Preparing...")
	err = app.Prepare()
	if err != nil {
		return err
	}
	if *dryRunFlag {
		color.New(color.FgYellow, color.Bold).Fprintln(os.Stderr, "* Dry-run mode is enabled.")
	} else {
		app.status(color.FgCyan, "Executing...")
	}
	// A dry run renders the files only to show their diffs.
	if !*dryRunFlag || *diffFlag {
		err = app.Execute()
		if err != nil {
			return err
		}
	}
	app.status(color.FgGreen, "Completed.")
	return nil
}

// Config

const configFileName = "polkadot.yml"

// TagMap maps tag names to values. A tag is active whenever its key is
// present, regardless of its value.
type TagMap map[string]string

// UnmarshalYAML gives an omitted or null value the tag name itself, so that
// `{{if .tag}}` holds in templates, and keeps an explicitly empty string empty.
func (tags *TagMap) UnmarshalYAML(node *yaml.Node) error {
	// Decode through nullable strings to keep the scalar-to-string conversion
	// while telling null apart from an explicitly empty string.
	var values map[string]*string
	if err := node.Decode(&values); err != nil {
		return err
	}
	*tags = make(TagMap, len(values))
	for key, value := range values {
		if value == nil {
			(*tags)[key] = key
		} else {
			(*tags)[key] = *value
		}
	}
	return nil
}

type Config struct {
	Entries    []PathSpec             `yaml:"entries"`
	Tags       TagMap                 `yaml:"tags"`
	Components []PathSpec             `yaml:"components"`
	Raw        *bool                  `yaml:"raw"`
	Versions   map[string]VersionSpec `yaml:"versions"`
	// CheckCommands runs (true) or skips (false) the check_command of rules;
	// unset, a real run with such rules is refused.
	CheckCommands *bool `yaml:"check_commands"`
}

// PathSpec is a file or directory reference in polkadot.yml (`entries`,
// `components`). It is written either as a plain path or as
// {path: ..., optional: true}; an optional path is skipped when it does not
// exist.
type PathSpec struct {
	Path     string `yaml:"path"`
	Optional bool   `yaml:"optional"`
}

func (e *PathSpec) UnmarshalYAML(node *yaml.Node) error {
	switch node.Kind {
	case yaml.ScalarNode:
		*e = PathSpec{Path: node.Value}
	case yaml.MappingNode:
		// node.Decode does not inherit KnownFields, so check keys here.
		for i := 0; i < len(node.Content); i += 2 {
			switch key := node.Content[i].Value; key {
			case "path", "optional":
			default:
				return fmt.Errorf("line %d: unknown field %q", node.Content[i].Line, key)
			}
		}
		type plain PathSpec
		if err := node.Decode((*plain)(e)); err != nil {
			return err
		}
	default:
		return fmt.Errorf("line %d: must be a path or {path, optional}", node.Line)
	}
	if e.Path == "" {
		return fmt.Errorf("line %d: path must not be empty", node.Line)
	}
	return nil
}

// LoadConfig reads a polkadot.yml. Relative paths in it are resolved against
// the directory containing the file. An absent `entries` defaults to entry.yml.
func LoadConfig(path string) (*Config, error) {
	var config Config
	if err := loadYAML(path, &config); err != nil {
		return nil, err
	}
	if config.Entries == nil {
		config.Entries = []PathSpec{{Path: "entry.yml"}}
	}
	baseDir := filepath.Dir(path)
	resolve := func(p string) string {
		if filepath.IsAbs(p) {
			return p
		}
		return filepath.Join(baseDir, p)
	}
	for i := range config.Entries {
		config.Entries[i].Path = resolve(config.Entries[i].Path)
	}
	for i := range config.Components {
		config.Components[i].Path = resolve(config.Components[i].Path)
	}
	for tag, spec := range config.Versions {
		// A bare command name is looked up in PATH; a path is relative to the config.
		if len(spec.Command) > 0 && strings.ContainsAny(spec.Command[0], `/\`) {
			spec.Command = slices.Clone(spec.Command)
			spec.Command[0] = resolve(spec.Command[0])
			config.Versions[tag] = spec
		}
	}
	return &config, nil
}

// NewApp builds an App from CLI inputs. If configPath is empty, ./polkadot.yml
// is used when present; otherwise it falls back to ./entry.yml and args.
// Non-empty args replace the configured components; a non-nil raw overrides
// the configured value.
func NewApp(pwd string, configPath string, args []string, raw *bool) (*App, error) {
	if configPath == "" {
		defaultPath := filepath.Join(pwd, configFileName)
		if _, err := os.Stat(defaultPath); err == nil {
			configPath = defaultPath
		}
	}
	app := &App{
		dotfilesDirPath: pwd,
		entries:         []PathSpec{{Path: filepath.Join(pwd, "entry.yml")}},
		components:      make([]PathSpec, 0, len(args)),
	}
	for _, arg := range args {
		app.components = append(app.components, PathSpec{Path: arg})
	}
	if configPath != "" {
		if !filepath.IsAbs(configPath) {
			configPath = filepath.Join(pwd, configPath)
		}
		config, err := LoadConfig(configPath)
		if err != nil {
			return nil, err
		}
		app.configPath = configPath
		app.dotfilesDirPath = filepath.Dir(configPath)
		app.entries = config.Entries
		app.inlineTags = config.Tags
		if len(args) == 0 {
			app.components = config.Components
		}
		if config.Raw != nil {
			app.rawConcat = *config.Raw
		}
		app.checkCommands = config.CheckCommands
		probes, err := compileVersionProbes(config.Versions)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", configPath, err)
		}
		app.versionProbes = probes
	}
	if raw != nil {
		app.rawConcat = *raw
	}
	return app, nil
}

// Application

type App struct {
	// Input
	configPath      string
	dotfilesDirPath string
	entries         []PathSpec
	inlineTags      TagMap
	components      []PathSpec
	polkaDirPaths   []string // components that exist, set by CheckComponents
	verbose         bool
	dryRun          bool      // render without writing
	diff            io.Writer // if set, receives a diff of each file that changes
	versionProbes   []versionProbe
	noExec          bool  // do not run the commands of versionProbes; requires dryRun
	checkCommands   *bool // check_commands of polkadot.yml
	// Load
	entryTags   TagMap
	tagConf     map[string]TagMap
	ruleConfMap map[string]WeaverRule
	// Expand
	// Collect
	tagMap TagMap
	// Weave
	dotEntries []DotEntry
	// Generate
	rawConcat bool
}

// logf writes a debug log to stderr only in verbose mode.
func (a *App) logf(format string, v ...any) {
	if a.verbose {
		log.Printf(format, v...)
	}
}

// infof writes an informational message to stderr regardless of verbosity.
func (a *App) infof(format string, v ...any) {
	color.New(color.FgCyan).Fprint(os.Stderr, "info: ")
	fmt.Fprintf(os.Stderr, format, v...)
}

// status writes a colored status header to stderr only in verbose mode.
func (a *App) status(attr color.Attribute, msg string) {
	if a.verbose {
		color.New(attr, color.Bold).Fprintln(os.Stderr, "* "+msg)
	}
}

func (a *App) Prepare() error {
	// -no-exec is for looking into dotfiles without running or writing
	// anything; a real run would write files with the version tags left unset.
	// check_command never runs in a dry run, so nothing runs at all.
	if a.noExec && !a.dryRun {
		return errors.New("-no-exec requires -n")
	}
	if a.configPath != "" {
		a.logf("config: %s\n", a.configPath)
	}
	a.logf("dotfiles dir: %s\n", a.dotfilesDirPath)
	a.logf("entry files: %+v\n", a.entries)
	if err := a.CheckComponents(); err != nil {
		return err
	}
	a.logf("component dirs: %+v\n", a.polkaDirPaths)

	entryTags, err := a.LoadEntry()
	if err != nil {
		return err
	}
	entryTags["default"] = "default"
	a.logf("entry tags: %+v\n", entryTags)
	a.entryTags = entryTags

	tagConf, err := a.LoadTags()
	if err != nil {
		return err
	}
	a.tagConf = tagConf

	ruleConf, err := a.LoadRules()
	if err != nil {
		return err
	}
	a.ruleConfMap = ruleConf
	if err := a.checkCheckCommands(); err != nil {
		return err
	}

	acceptedTags, rejectedTags, err := a.Expand()
	if err != nil {
		return err
	}
	a.logf("accepted tags: %+v\n", acceptedTags)
	a.logf("rejected tags: %+v\n", rejectedTags)

	tagMap, err := a.Collect()
	if err != nil {
		return err
	}
	versionTags, err := a.CollectVersions()
	if err != nil {
		return err
	}
	for tag, value := range versionTags {
		tagMap[tag] = value
	}
	a.logf("collected tags: %+v\n", tagMap)
	tagMap["dotfiles"] = a.dotfilesDirPath
	tagMap["gtp"] = "gtp"
	for tag, value := range acceptedTags {
		tagMap[tag] = value
	}
	for tag := range rejectedTags {
		delete(tagMap, tag)
	}
	a.logf("resolved tags: %+v\n", tagMap)
	a.tagMap = tagMap

	wovenEntries, err := a.Weave()
	if err != nil {
		return err
	}
	// A rule without sources is skipped so that it never empties an existing
	// file (e.g. a host-specific fragment that is gated off on this machine).
	dotEntries := make([]DotEntry, 0, len(wovenEntries))
	for _, entry := range wovenEntries {
		if len(entry.Sources) == 0 {
			a.infof("%s: no sources, skipped\n", entry.Path())
			continue
		}
		dotEntries = append(dotEntries, entry)
	}
	for _, entry := range dotEntries {
		if entry.Target.Mode != nil {
			color.New(color.FgBlue).Printf("%s (mode: %o)\n", entry.Path(), *entry.Target.Mode)
		} else {
			color.New(color.FgBlue).Println(entry.Path())
		}
		if a.verbose {
			for _, source := range entry.Sources {
				fmt.Println("- " + source.Path)
			}
		}
	}
	a.dotEntries = dotEntries
	return nil
}

func (a *App) Execute() error {
	err := a.Generate()
	if err != nil {
		return err
	}
	return nil
}

// Application tasks

// CheckComponents verifies that every component path is an existing directory,
// so a typo or a file passed by mistake fails with a clear message instead of
// being silently ignored. A missing optional component is skipped. The
// components to use are stored in polkaDirPaths.
func (a *App) CheckComponents() error {
	a.polkaDirPaths = make([]string, 0, len(a.components))
	for _, component := range a.components {
		dirPath := component.Path
		fi, err := os.Stat(dirPath)
		if errors.Is(err, fs.ErrNotExist) {
			if component.Optional {
				a.logf("skip optional component dir: %s\n", dirPath)
				continue
			}
			return fmt.Errorf("component dir %s: not found", dirPath)
		}
		if err != nil {
			return fmt.Errorf("component dir %s: %w", dirPath, err)
		}
		if !fi.IsDir() {
			return fmt.Errorf("component dir %s: not a directory", dirPath)
		}
		a.polkaDirPaths = append(a.polkaDirPaths, dirPath)
	}
	return nil
}

func (a *App) LoadEntry() (TagMap, error) {
	props := make(TagMap)
	for _, entry := range a.entries {
		var subProps TagMap
		err := loadYAML(entry.Path, &subProps)
		if entry.Optional && errors.Is(err, fs.ErrNotExist) {
			a.logf("skip optional entry file: %s\n", entry.Path)
			continue
		}
		if err != nil {
			return nil, err
		}
		for k, v := range subProps {
			props[k] = v // overwrite
		}
	}
	for k, v := range a.inlineTags {
		props[k] = v // overwrite
	}
	return props, nil
}

func (a *App) Collect() (TagMap, error) {
	collector := Collector{}
	props := make(TagMap)
	for _, dirPath := range a.polkaDirPaths {
		confPath := filepath.Join(dirPath, "paths.yml")
		var pathsConf PathsConf
		err := loadYAML(confPath, &pathsConf)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if err := pathsConf.Validate(); err != nil {
			return nil, fmt.Errorf("%s: %w", confPath, err)
		}
		subProps, err := collector.Collect(pathsConf)
		if err != nil {
			return nil, fmt.Errorf("collect %s: %w", confPath, err)
		}
		for key, value := range subProps {
			props[key] = value
		}
	}
	return props, nil
}

func (a *App) LoadTags() (map[string]TagMap, error) {
	propsDef := make(map[string]TagMap)
	for _, dirPath := range a.polkaDirPaths {
		confPath := filepath.Join(dirPath, "tags.yml")
		var tagConfMap map[string]TagMap
		err := loadYAML(confPath, &tagConfMap)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		for tag, children := range tagConfMap {
			propsDef[tag] = children // overwrite
		}
	}
	return propsDef, nil
}

func (a *App) LoadRules() (map[string]WeaverRule, error) {
	ruleConfMap := make(map[string]WeaverRule)
	for _, dirPath := range a.polkaDirPaths {
		confPath := filepath.Join(dirPath, "rules.yml")
		var rulesConf RulesConf
		err := loadYAML(confPath, &rulesConf)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		for k, v := range rulesConf {
			if v.Dir == "" && len(v.Dirs) == 0 {
				return nil, fmt.Errorf("%s: rule %q: dir or dirs is required", confPath, k)
			}
			if v.Pat == "" {
				return nil, fmt.Errorf("%s: rule %q: pat is required", confPath, k)
			}
			if v.Dir != "" {
				v.Dirs = append(v.Dirs, v.Dir)
			}
			var mode *int = nil
			if v.Mode != "" {
				modeInt, err := strconv.ParseInt(v.Mode, 8, 32)
				if err != nil {
					return nil, fmt.Errorf("%s: rule %q: invalid mode %q: %w", confPath, k, v.Mode, err)
				}
				if modeInt < 0 || modeInt > 0777 {
					return nil, fmt.Errorf("%s: rule %q: mode %q out of range 0-777", confPath, k, v.Mode)
				}
				modeValue := int(modeInt)
				mode = &modeValue
			}
			pat, err := regexp.Compile(v.Pat)
			if err != nil {
				return nil, fmt.Errorf("%s: rule %q: invalid pattern %q: %w", confPath, k, v.Pat, err)
			}
			ruleConfMap[k] = WeaverRule{
				Directories:  v.Dirs,
				Pattern:      pat,
				Mode:         mode,
				CheckCommand: v.CheckCommand,
			}
		}
	}
	return ruleConfMap, nil
}

func (a *App) Weave() ([]DotEntry, error) {
	weaver := Weaver{}
	return weaver.Weave(a.polkaDirPaths, a.tagMap, a.ruleConfMap)
}

func (a *App) Expand() (TagMap, TagMap, error) {
	expander := Expander{}
	acceptedTags, rejectedTags := expander.Expand(a.tagConf, a.entryTags)
	return acceptedTags, rejectedTags, nil
}

// checkCheckCommands makes running the check_command of rules, which come from
// the component directories, an explicit choice in polkadot.yml. Unset, a
// real run with such rules is refused; a dry run, which never runs them, only
// gets a notice.
func (a *App) checkCheckCommands() error {
	if a.checkCommands != nil {
		return nil
	}
	var targets []string
	for target, rule := range a.ruleConfMap {
		if len(rule.CheckCommand) > 0 {
			targets = append(targets, target)
		}
	}
	if len(targets) == 0 {
		return nil
	}
	slices.Sort(targets)
	msg := fmt.Sprintf("rules for %s have check_command; set check_commands in %s to true to run them or false to skip them",
		strings.Join(targets, ", "), configFileName)
	if !a.dryRun {
		return errors.New(msg)
	}
	a.infof("%s\n", msg)
	return nil
}

func (a *App) Generate() error {
	generator := Generator{NormalizeJoin: !a.rawConcat, DryRun: a.dryRun, Diff: a.diff}
	runChecks := a.checkCommands != nil && *a.checkCommands
	for _, entry := range a.dotEntries {
		if !runChecks && len(entry.Target.CheckCommand) > 0 {
			a.logf("%s: check_command skipped (check_commands: false)\n", entry.Path())
			entry.Target.CheckCommand = nil
		}
		if err := generator.Generate(entry, a.tagMap); err != nil {
			return fmt.Errorf("generate %s: %w", entry.Path(), err)
		}
	}
	return nil
}

// Versions

// VersionSpec is an entry of `versions` in polkadot.yml: a command whose output
// gives the version of a tool. The tag is set to the version, only when it is
// in the range [at_least, below) if they are given.
type VersionSpec struct {
	Command  []string `yaml:"command"`  // argv, run without a shell
	Pattern  string   `yaml:"pattern"`  // the version is its first group, or the match
	AtLeast  string   `yaml:"at_least"` // e.g. "3.2"
	Below    string   `yaml:"below"`
	Timeout  string   `yaml:"timeout"` // a Go duration; default 5s
	Optional bool     `yaml:"optional"`
}

type versionProbe struct {
	tag      string
	command  []string
	pattern  *regexp.Regexp
	atLeast  []int // nil if unset
	below    []int // nil if unset
	timeout  time.Duration
	optional bool
}

const (
	defaultVersionTimeout = 5 * time.Second
	maxVersionOutput      = 64 << 10
	// versionCommandEnv is added to the environment of a version command, so
	// that its output does not depend on the locale (bash prints "バージョン"
	// instead of "version" in Japanese). It is shown when the command runs.
	versionCommandEnv = "LC_ALL=C"
)

var (
	// A version tag is used as `{{.tag}}` in templates and in file names,
	// where `.` and `_` have their own meanings.
	versionTagName        = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9]*$`)
	defaultVersionPattern = regexp.MustCompile(`\d+(?:\.\d+)+`)
)

func compileVersionProbes(specs map[string]VersionSpec) ([]versionProbe, error) {
	tags := make([]string, 0, len(specs))
	for tag := range specs {
		tags = append(tags, tag)
	}
	slices.Sort(tags)
	probes := make([]versionProbe, 0, len(tags))
	for _, tag := range tags {
		spec := specs[tag]
		probe := versionProbe{tag: tag, command: spec.Command, pattern: defaultVersionPattern,
			timeout: defaultVersionTimeout, optional: spec.Optional}
		if !versionTagName.MatchString(tag) {
			return nil, fmt.Errorf("versions: %q: the tag must be letters and digits, starting with a letter", tag)
		}
		if len(spec.Command) == 0 || spec.Command[0] == "" {
			return nil, fmt.Errorf("versions: %s: command is required", tag)
		}
		if spec.Pattern != "" {
			pat, err := regexp.Compile(spec.Pattern)
			if err != nil {
				return nil, fmt.Errorf("versions: %s: invalid pattern %q: %w", tag, spec.Pattern, err)
			}
			probe.pattern = pat
		}
		for _, bound := range []struct {
			name  string
			value string
			dst   *[]int
		}{{"at_least", spec.AtLeast, &probe.atLeast}, {"below", spec.Below, &probe.below}} {
			if bound.value == "" {
				continue
			}
			v, err := parseVersion(bound.value)
			if err != nil {
				return nil, fmt.Errorf("versions: %s: %s: %w", tag, bound.name, err)
			}
			*bound.dst = v
		}
		if spec.Timeout != "" {
			d, err := time.ParseDuration(spec.Timeout)
			if err != nil || d <= 0 {
				return nil, fmt.Errorf("versions: %s: invalid timeout %q", tag, spec.Timeout)
			}
			probe.timeout = d
		}
		probes = append(probes, probe)
	}
	return probes, nil
}

// parseVersion parses a version made of dot-separated numbers, such as "3.2".
func parseVersion(s string) ([]int, error) {
	parts := strings.Split(s, ".")
	v := make([]int, len(parts))
	for i, part := range parts {
		n, err := strconv.Atoi(part)
		if err != nil || n < 0 || strings.HasPrefix(part, "+") {
			return nil, fmt.Errorf("%q is not a version of dot-separated numbers", s)
		}
		v[i] = n
	}
	return v, nil
}

// compareVersions compares two versions part by part; missing parts are 0, so
// "3.2" equals "3.2.0".
func compareVersions(a, b []int) int {
	for i := 0; i < max(len(a), len(b)); i++ {
		var x, y int
		if i < len(a) {
			x = a[i]
		}
		if i < len(b) {
			y = b[i]
		}
		if c := cmp.Compare(x, y); c != 0 {
			return c
		}
	}
	return 0
}

// CollectVersions runs the commands of `versions` in polkadot.yml and returns
// the version tags. A command that is not found sets no tag. Each distinct
// command runs once, and is reported on stderr even without -v.
func (a *App) CollectVersions() (TagMap, error) {
	tags := make(TagMap)
	type result struct {
		output string
		err    error
	}
	results := make(map[string]result)
	for _, probe := range a.versionProbes {
		if a.noExec {
			a.infof("%s: not running %q (-no-exec), tag left unset\n", probe.tag, probe.command)
			continue
		}
		if _, err := exec.LookPath(probe.command[0]); err != nil {
			a.logf("%s: %v, tag left unset\n", probe.tag, err)
			continue
		}
		key := strings.Join(probe.command, "\x00")
		res, ok := results[key]
		if !ok {
			a.infof("run %q (%s)\n", probe.command, versionCommandEnv)
			res.output, res.err = runVersionCommand(probe.command, probe.timeout)
			results[key] = res
		}
		version, inRange, err := probe.check(res.output, res.err)
		switch {
		case err != nil && probe.optional:
			a.infof("%s: %v, tag left unset\n", probe.tag, err)
		case err != nil:
			return nil, fmt.Errorf("versions: %s: %q: %w", probe.tag, probe.command, err)
		case !inRange:
			a.logf("%s: version %s out of range, tag left unset\n", probe.tag, version)
		default:
			tags[probe.tag] = version
		}
	}
	return tags, nil
}

// check extracts the version from the output of the probe's command (or its
// error) and reports whether it is in the range [atLeast, below).
func (probe versionProbe) check(output string, runErr error) (version string, inRange bool, err error) {
	if runErr != nil {
		return "", false, runErr
	}
	if version, err = extractVersion(probe.pattern, output); err != nil {
		return "", false, err
	}
	if probe.atLeast == nil && probe.below == nil {
		return version, true, nil
	}
	v, err := parseVersion(version)
	if err != nil {
		return "", false, err
	}
	inRange = (probe.atLeast == nil || compareVersions(v, probe.atLeast) >= 0) &&
		(probe.below == nil || compareVersions(v, probe.below) < 0)
	return version, inRange, nil
}

// runVersionCommand runs command without a shell, with stdin from the null
// device and versionCommandEnv, and returns its stdout and stderr, cut at
// maxVersionOutput.
func runVersionCommand(command []string, timeout time.Duration) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, command[0], command[1:]...)
	cmd.Env = append(os.Environ(), versionCommandEnv)
	output := &limitedBuffer{limit: maxVersionOutput}
	cmd.Stdout = output
	cmd.Stderr = output
	// Do not wait long for children that keep the output open.
	cmd.WaitDelay = time.Second
	err := cmd.Run()
	if ctx.Err() != nil {
		return "", fmt.Errorf("timed out after %v", timeout)
	}
	if err != nil {
		msg := err.Error()
		if trimmed := strings.TrimRight(output.String(), "\n"); trimmed != "" {
			msg += "\n" + trimmed
		}
		return "", errors.New(msg)
	}
	return output.String(), nil
}

// extractVersion returns the first group of pattern in output, or the whole
// match if it has no group.
func extractVersion(pattern *regexp.Regexp, output string) (string, error) {
	m := pattern.FindStringSubmatch(output)
	if m == nil {
		first, _, _ := strings.Cut(strings.TrimSpace(output), "\n")
		return "", fmt.Errorf("no version matching %q in the output %q", pattern, first)
	}
	if len(m) > 1 {
		return m[1], nil
	}
	return m[0], nil
}

// limitedBuffer keeps the first limit bytes written to it and discards the
// rest without failing, so that a verbose command is not killed by a broken pipe.
type limitedBuffer struct {
	buf   bytes.Buffer
	limit int
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if room := b.limit - b.buf.Len(); room > 0 {
		b.buf.Write(p[:min(len(p), room)])
	}
	return len(p), nil
}

func (b *limitedBuffer) String() string { return b.buf.String() }

// Collect

type PathsConf map[string][]CollectorEntry

type Collector struct{}

type CollectorEntry struct {
	Type string `yaml:"type"`
	Name string `yaml:"name"`
	Path string `yaml:"path"`
}

// Validate checks that every candidate has a known type and that file/dir
// candidates have a path.
func (pc PathsConf) Validate() error {
	for key, entries := range pc {
		for i, entry := range entries {
			switch entry.Type {
			case "exec", "env":
			case "file", "dir":
				if entry.Path == "" {
					return fmt.Errorf("tag %q: candidate %d: type %q requires path", key, i, entry.Type)
				}
			case "":
				return fmt.Errorf("tag %q: candidate %d: type is required", key, i)
			default:
				return fmt.Errorf("tag %q: candidate %d: unknown type %q", key, i, entry.Type)
			}
		}
	}
	return nil
}

// Collect resolves each tag from its candidates in order; the first candidate
// that resolves wins, and a tag with no resolving candidate is left unset.
func (c *Collector) Collect(pathsConf PathsConf) (map[string]string, error) {
	props := make(map[string]string)
	for key, entries := range pathsConf {
		for _, entry := range entries {
			value, ok, err := c.resolve(key, entry)
			if err != nil {
				return nil, fmt.Errorf("tag %q: %w", key, err)
			}
			if ok {
				props[key] = value
				break
			}
		}
	}
	return props, nil
}

func (c *Collector) resolve(key string, entry CollectorEntry) (string, bool, error) {
	name := key
	if entry.Name != "" {
		name = entry.Name
	}
	switch entry.Type {
	case "exec":
		if fullPath, err := exec.LookPath(name); err == nil {
			return fullPath, true, nil
		}
	case "file", "dir":
		filePath, err := expandHome(entry.Path)
		if err != nil {
			return "", false, err
		}
		if fi, err := os.Stat(filePath); err == nil && fi.IsDir() == (entry.Type == "dir") {
			if fullPath, err := filepath.Abs(filePath); err == nil {
				return fullPath, true, nil
			}
		}
	case "env":
		if env := os.Getenv(name); env != "" {
			return env, true, nil
		}
	default:
		return "", false, fmt.Errorf("unknown collector entry type: %s", entry.Type)
	}
	return "", false, nil
}

// Expand

type Expander struct{}

type tagItem struct {
	Tag        string
	Value      string
	Depth      int
	Negative   bool
	Importance int
}

func makeTagItem(rawTag string, value string, depth int) tagItem {
	negative := false
	importance := 0
	tag := rawTag
	if strings.HasPrefix(tag, "!") {
		exclamationCount := 0
		for _, c := range tag {
			if c == '!' {
				exclamationCount++
			} else {
				break
			}
		}
		negative = exclamationCount%2 == 1
		tag = rawTag[exclamationCount:]
		importance = exclamationCount
	}
	return tagItem{
		Tag:        tag,
		Value:      value,
		Depth:      depth,
		Negative:   negative,
		Importance: importance,
	}
}

func (e *Expander) walk(tagConf map[string]TagMap, entryTags TagMap) []tagItem {
	queue := list.New()
	for k, v := range entryTags {
		queue.PushBack(makeTagItem(k, v, 0))
	}
	seenTags := make(map[string]int)
	tagItems := make([]tagItem, 0)

	// breadth first search
	for queue.Len() > 0 {
		item := queue.Remove(queue.Front()).(tagItem)
		tagItems = append(tagItems, item)

		if depth, ok := seenTags[item.Tag]; ok {
			if depth < item.Depth {
				continue
			}
		}
		seenTags[item.Tag] = item.Depth

		if item.Negative {
			continue
		}

		newTags := tagConf[item.Tag]
		for newTag, v := range newTags {
			item := makeTagItem(newTag, v, item.Depth+1)
			queue.PushBack(item)
		}
	}

	// order by importance desc, depth (, tag, value)
	slices.SortFunc(tagItems, func(a, b tagItem) int {
		importance := cmp.Compare(b.Importance, a.Importance)
		if importance != 0 {
			return importance
		}
		depth := cmp.Compare(a.Depth, b.Depth)
		if depth != 0 {
			return depth
		}
		tag := cmp.Compare(a.Tag, b.Tag)
		if tag != 0 {
			return tag
		}
		return cmp.Compare(a.Value, b.Value)
	})

	// dedup
	uniqTagItems := make([]tagItem, 0)
	uniqTags := make(map[string]struct{})
	for _, item := range tagItems {
		if _, ok := uniqTags[item.Tag]; ok {
			continue
		}
		uniqTags[item.Tag] = struct{}{}
		uniqTagItems = append(uniqTagItems, item)
	}

	return uniqTagItems
}

func (e *Expander) Expand(tagConf map[string]TagMap, entryTags TagMap) (acceptedTags TagMap, rejectedTags TagMap) {
	tagItems := e.walk(tagConf, entryTags)

	acceptedTags = make(TagMap)
	rejectedTags = make(TagMap)

	for _, item := range tagItems {
		if item.Negative {
			rejectedTags[item.Tag] = item.Value
		} else {
			acceptedTags[item.Tag] = item.Value
		}
	}

	return acceptedTags, rejectedTags
}

// Weave

type RulesConf map[string]WeaverEntry

type Weaver struct{}

type WeaverEntry struct {
	Dir          string   `yaml:"dir"`
	Dirs         []string `yaml:"dirs"`
	Pat          string   `yaml:"pat"`
	Mode         string   `yaml:"mode"`
	CheckCommand []string `yaml:"check_command"` // argv, run without a shell
}

type WeaverRule struct {
	Directories  []string
	Pattern      *regexp.Regexp
	Mode         *int
	CheckCommand []string
}

type DotSource struct {
	Name string
	Path string
	Tags []string
}

type DotTarget struct {
	Path         string
	Mode         *int
	CheckCommand []string
}

type DotEntry struct {
	Sources []DotSource
	Target  DotTarget
}

func (e *DotEntry) Path() string {
	return e.Target.Path
}

func (w *Weaver) Weave(polkaDirPaths []string, tagMap TagMap, ruleConfMap map[string]WeaverRule) ([]DotEntry, error) {
	sourcesMap := make(map[string][]DotSource)
	targetMap := make(map[string]DotTarget)
	for outFile, ruleConf := range ruleConfMap {
		sourceArrayMap := make(map[string][]DotSource)
		for _, dir := range ruleConf.Directories {
			for _, rootDir := range polkaDirPaths {
				baseDir := filepath.Join(rootDir, dir)
				sourceMap, err := w.Walk(baseDir, tagMap, ruleConf)
				if err != nil {
					return nil, err
				}
				for name, source := range sourceMap {
					_, ok := sourceArrayMap[name]
					if !ok {
						sourceArrayMap[name] = make([]DotSource, 0)
					}
					sourceArrayMap[name] = append(sourceArrayMap[name], source)
				}
			}
		}
		sources := mergeSourceArrayMap(sourceArrayMap)
		sourcesMap[outFile] = sources
		targetMap[outFile] = DotTarget{
			Path:         outFile,
			Mode:         ruleConf.Mode,
			CheckCommand: ruleConf.CheckCommand,
		}
	}
	dotEntries := dotMapsToEntries(sourcesMap, targetMap)
	return dotEntries, nil
}

func (w *Weaver) Walk(baseDir string, tagMap TagMap, ruleConf WeaverRule) (map[string]DotSource, error) {
	sourceMap := make(map[string]DotSource)
	err := filepath.WalkDir(
		baseDir,
		func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				// A component does not need to have every rule's directory.
				if path == baseDir && errors.Is(err, fs.ErrNotExist) {
					return nil
				}
				return err
			}
			if d.IsDir() {
				return nil
			}
			// Match pat against a slash-separated path on every OS.
			rel, err := filepath.Rel(baseDir, path)
			if err != nil {
				return err
			}
			name := filepath.ToSlash(rel)
			if ruleConf.Pattern.MatchString(name) {
				tags := extractTagsFromPath(name)
				for _, tag := range tags {
					if _, ok := tagMap[tag]; !ok {
						return nil
					}
				}
				sourceMap[name] = DotSource{
					Name: name,
					Path: path,
					Tags: tags,
				}
			}
			return nil
		})
	if err != nil {
		return nil, fmt.Errorf("walk %s: %w", baseDir, err)
	}
	return sourceMap, nil
}

func removeDuplicatedDotSource(sources []DotSource) []DotSource {
	set := make(map[string]struct{})
	list := make([]DotSource, 0)
	for _, source := range sources {
		if _, ok := set[source.Path]; !ok {
			set[source.Path] = struct{}{}
			list = append(list, source)
		}
	}
	return list
}

func mergeSourceArrayMap(sourceArrayMap map[string][]DotSource) (sources []DotSource) {
	var names []string
	for name := range sourceArrayMap {
		names = append(names, name)
	}
	slices.Sort(names)

	for _, name := range names {
		sourceArray := sourceArrayMap[name]
		sources = append(sources, sourceArray...)
	}
	sources = removeDuplicatedDotSource(sources)
	return
}

// Stabilizes the order of dot entries.
func dotMapsToEntries(sourcesMap map[string][]DotSource, targetMap map[string]DotTarget) []DotEntry {
	entries := make([]DotEntry, 0, len(sourcesMap))
	for outFilePath, sources := range sourcesMap {
		target := targetMap[outFilePath]
		entry := DotEntry{Sources: sources, Target: target}
		entries = append(entries, entry)
	}
	slices.SortFunc(entries, func(a, b DotEntry) int {
		return cmp.Compare(a.Path(), b.Path())
	})
	return entries
}

// Generate

var excessNewlines = regexp.MustCompile(`\n{3,}`)

type Generator struct {
	NormalizeJoin bool
	DryRun        bool      // render without writing
	Diff          io.Writer // if set, receives a diff of each file that changes
}

func isTemplate(source DotSource) bool {
	return slices.Contains(source.Tags, "gtp")
}

func (g *Generator) appendDotGtp(w io.Writer, source DotSource, tagMap TagMap) error {
	tpl, err := template.ParseFiles(source.Path)
	if err != nil {
		return fmt.Errorf("parse template %s: %w", source.Path, err)
	}
	tpl = tpl.Option("missingkey=zero")
	if err := tpl.Execute(w, tagMap); err != nil {
		return fmt.Errorf("execute template %s: %w", source.Path, err)
	}
	return nil
}

func (g *Generator) appendDotText(w io.Writer, source DotSource, tagMap TagMap) error {
	inFile, err := os.Open(source.Path)
	if err != nil {
		return fmt.Errorf("open %s: %w", source.Path, err)
	}
	defer inFile.Close()
	if _, err = io.Copy(w, inFile); err != nil {
		return fmt.Errorf("copy %s: %w", source.Path, err)
	}
	return nil
}

func (g *Generator) appendDot(w io.Writer, source DotSource, tagMap TagMap) error {
	var err error = nil
	if isTemplate(source) {
		err = g.appendDotGtp(w, source, tagMap)
	} else {
		err = g.appendDotText(w, source, tagMap)
	}
	return err
}

// concatDots writes the fragments in order. With NormalizeJoin, newlines around
// each fragment are trimmed, fragments that render empty are dropped, the rest
// are separated by one blank line, and the output ends with a single newline.
// Blank lines inside a plain fragment are kept as they are; in a rendered
// template, where an {{if}} block that is false leaves its blank lines behind,
// runs of blank lines are collapsed into one.
func (g *Generator) concatDots(w io.Writer, sources []DotSource, tagMap TagMap) error {
	if !g.NormalizeJoin {
		for _, source := range sources {
			if err := g.appendDot(w, source, tagMap); err != nil {
				return err
			}
		}
		return nil
	}
	written := false
	for _, source := range sources {
		var buf bytes.Buffer
		if err := g.appendDot(&buf, source, tagMap); err != nil {
			return err
		}
		content := bytes.Trim(buf.Bytes(), "\n")
		if isTemplate(source) {
			content = excessNewlines.ReplaceAll(content, []byte("\n\n"))
		}
		if len(content) == 0 {
			continue
		}
		if written {
			if _, err := io.WriteString(w, "\n\n"); err != nil {
				return err
			}
		}
		if _, err := w.Write(content); err != nil {
			return err
		}
		written = true
	}
	if written {
		if _, err := io.WriteString(w, "\n"); err != nil {
			return err
		}
	}
	return nil
}

func (g *Generator) Generate(dotEntry DotEntry, tagMap TagMap) error {
	// expand ~/
	outFilePath, err := expandHome(dotEntry.Path())
	if err != nil {
		return err
	}

	mode := 0644
	if dotEntry.Target.Mode != nil {
		mode = *dotEntry.Target.Mode
	}
	var buf bytes.Buffer
	if err := g.concatDots(&buf, dotEntry.Sources, tagMap); err != nil {
		return err
	}
	if g.Diff != nil {
		if err := writeFileDiff(g.Diff, dotEntry.Path(), outFilePath, buf.Bytes(), os.FileMode(mode)); err != nil {
			return err
		}
	}
	if g.DryRun {
		return nil
	}
	// Leave an identical file alone, so its mtime is kept and no check runs.
	if sameFile(outFilePath, buf.Bytes(), os.FileMode(mode)) {
		return nil
	}
	dir := filepath.Dir(outFilePath)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return fmt.Errorf("mkdir %s: %w", dir, err)
	}
	var verify func(string) error
	if len(dotEntry.Target.CheckCommand) > 0 {
		verify = func(tmpPath string) error { return runCheck(dotEntry.Target.CheckCommand, tmpPath) }
	}
	return writeFileAtomic(outFilePath, buf.Bytes(), os.FileMode(mode), verify)
}

// writeFileDiff writes a unified diff from the file at path, following
// symlinks, to content and mode, labeled with name. A missing file is diffed
// as /dev/null; a mode change is shown in the labels. Nothing is written if
// the file already has that content and mode.
func writeFileDiff(w io.Writer, name string, path string, content []byte, mode os.FileMode) error {
	oldLabel, newLabel := name, name
	var current []byte
	fi, err := os.Stat(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		oldLabel = "/dev/null"
	case err != nil:
		return err
	default:
		if current, err = os.ReadFile(path); err != nil {
			return fmt.Errorf("read %s: %w", path, err)
		}
		if !sameMode(fi.Mode(), mode) {
			oldLabel = fmt.Sprintf("%s\t(mode %o)", name, fi.Mode().Perm())
			newLabel = fmt.Sprintf("%s\t(mode %o)", name, mode)
		} else if bytes.Equal(current, content) {
			return nil
		}
	}
	bold := color.New(color.Bold)
	bold.Fprintf(w, "--- %s\n", oldLabel)
	bold.Fprintf(w, "+++ %s\n", newLabel)
	for _, line := range unifiedDiff(current, content, 3) {
		switch line[0] {
		case '@':
			color.New(color.FgCyan).Fprint(w, line)
		case '-':
			color.New(color.FgRed).Fprint(w, line)
		case '+':
			color.New(color.FgGreen).Fprint(w, line)
		default:
			fmt.Fprint(w, line)
		}
	}
	return nil
}

// unifiedDiff returns the hunks of a unified diff from a to b with the given
// number of context lines, one string per output line including its newline.
// It is nil if a and b are equal.
func unifiedDiff(a, b []byte, context int) []string {
	ops := diffLines(splitLines(a), splitLines(b))
	var out []string
	// aPos[i] and bPos[i] count the lines of a and b before ops[i].
	aPos := make([]int, len(ops)+1)
	bPos := make([]int, len(ops)+1)
	for i, op := range ops {
		aPos[i+1], bPos[i+1] = aPos[i], bPos[i]
		if op.kind != '+' {
			aPos[i+1]++
		}
		if op.kind != '-' {
			bPos[i+1]++
		}
	}
	for i := 0; i < len(ops); {
		if ops[i].kind == ' ' {
			i++
			continue
		}
		// Extend the hunk while the next change is within 2*context lines.
		start := max(0, i-context)
		end := i
		for j := i; j < len(ops); j++ {
			if ops[j].kind != ' ' {
				end = j + 1
			} else if j-end >= 2*context {
				break
			}
		}
		end = min(len(ops), end+context)
		out = append(out, fmt.Sprintf("@@ -%s +%s @@\n",
			hunkRange(aPos[start], aPos[end]-aPos[start]),
			hunkRange(bPos[start], bPos[end]-bPos[start])))
		for _, op := range ops[start:end] {
			line := string(op.kind) + op.line
			if !strings.HasSuffix(op.line, "\n") {
				line += "\n\\ No newline at end of file\n"
			}
			out = append(out, line)
		}
		i = end
	}
	return out
}

// hunkRange formats the start and length of a hunk as diff -u does.
func hunkRange(before, length int) string {
	switch length {
	case 0:
		return fmt.Sprintf("%d,0", before)
	case 1:
		return strconv.Itoa(before + 1)
	default:
		return fmt.Sprintf("%d,%d", before+1, length)
	}
}

type diffOp struct {
	kind byte   // ' ', '-' or '+'
	line string // including its newline, if any
}

// splitLines splits b after each newline; the last line may lack one.
func splitLines(b []byte) []string {
	var lines []string
	for len(b) > 0 {
		i := bytes.IndexByte(b, '\n')
		if i < 0 {
			lines = append(lines, string(b))
			break
		}
		lines = append(lines, string(b[:i+1]))
		b = b[i+1:]
	}
	return lines
}

// diffLines returns an edit script from a to b based on their longest common
// subsequence. The common prefix and suffix are cut first, so a small change to
// a large file stays cheap.
func diffLines(a, b []string) []diffOp {
	prefix := 0
	for prefix < len(a) && prefix < len(b) && a[prefix] == b[prefix] {
		prefix++
	}
	suffix := 0
	for suffix < len(a)-prefix && suffix < len(b)-prefix && a[len(a)-1-suffix] == b[len(b)-1-suffix] {
		suffix++
	}
	am, bm := a[prefix:len(a)-suffix], b[prefix:len(b)-suffix]
	n, m := len(am), len(bm)
	// lcs[i*(m+1)+j] is the length of the LCS of am[i:] and bm[j:].
	lcs := make([]int32, (n+1)*(m+1))
	for i := n - 1; i >= 0; i-- {
		for j := m - 1; j >= 0; j-- {
			if am[i] == bm[j] {
				lcs[i*(m+1)+j] = lcs[(i+1)*(m+1)+j+1] + 1
			} else {
				lcs[i*(m+1)+j] = max(lcs[(i+1)*(m+1)+j], lcs[i*(m+1)+j+1])
			}
		}
	}
	ops := make([]diffOp, 0, len(a)+len(b))
	for _, line := range a[:prefix] {
		ops = append(ops, diffOp{' ', line})
	}
	i, j := 0, 0
	for i < n || j < m {
		switch {
		case i < n && j < m && am[i] == bm[j]:
			ops = append(ops, diffOp{' ', am[i]})
			i++
			j++
		case j == m || (i < n && lcs[(i+1)*(m+1)+j] >= lcs[i*(m+1)+j+1]):
			ops = append(ops, diffOp{'-', am[i]})
			i++
		default:
			ops = append(ops, diffOp{'+', bm[j]})
			j++
		}
	}
	for _, line := range a[len(a)-suffix:] {
		ops = append(ops, diffOp{' ', line})
	}
	return ops
}

// sameMode reports whether a file with mode current already has the
// permissions want, as far as the OS keeps them: on Windows, os.Chmod only
// sets the read-only attribute from the owner-writable bit.
func sameMode(current, want os.FileMode) bool {
	if runtime.GOOS == "windows" {
		return current&0200 == want&0200
	}
	return current.Perm() == want.Perm()
}

// sameFile reports whether path, following symlinks, is a regular file that
// already has exactly content and mode.
func sameFile(path string, content []byte, mode os.FileMode) bool {
	fi, err := os.Stat(path)
	if err != nil || !fi.Mode().IsRegular() || !sameMode(fi.Mode(), mode) {
		return false
	}
	current, err := os.ReadFile(path)
	return err == nil && bytes.Equal(current, content)
}

// runCheck runs the check_command of a rule, an argv run without a shell, on
// the file at path. An argument that is exactly `{}` is replaced with path, as
// in find -exec; if there is none, path is appended. A `{}` inside a longer
// argument is left alone, so the path never becomes part of a script given to
// `sh -c`, which should take it as "$1" instead.
func runCheck(check []string, path string) error {
	args := slices.Clone(check)
	found := false
	for i, arg := range args {
		if arg == "{}" {
			args[i] = path
			found = true
		}
	}
	if !found {
		args = append(args, path)
	}
	output, err := exec.Command(args[0], args[1:]...).CombinedOutput()
	if err != nil {
		msg := fmt.Sprintf("check_command %q: %v", check, err)
		if trimmed := bytes.TrimRight(output, "\n"); len(trimmed) > 0 {
			msg += "\n" + string(trimmed)
		}
		return errors.New(msg)
	}
	return nil
}

// writeFileAtomic writes content to a temporary file in the same directory and
// renames it over path, so a failure never leaves a partially written file.
// If path is a symlink, the file it points to is replaced and the link is kept.
// The mode is applied exactly (regardless of umask), also to existing files.
// A non-nil verify is called with the temporary file, which keeps the extension
// of path, before the rename; if it fails, path is left untouched.
func writeFileAtomic(path string, content []byte, mode os.FileMode, verify func(string) error) (err error) {
	if fi, err := os.Lstat(path); err == nil && fi.Mode()&os.ModeSymlink != 0 {
		resolved, err := filepath.EvalSymlinks(path)
		if err != nil {
			return fmt.Errorf("resolve symlink %s: %w", path, err)
		}
		path = resolved
	}
	tmpFile, err := os.CreateTemp(filepath.Dir(path), ".polkadot-*-"+filepath.Base(path))
	if err != nil {
		return fmt.Errorf("create temp for %s: %w", path, err)
	}
	tmpPath := tmpFile.Name()
	defer func() {
		if err != nil {
			tmpFile.Close()
			os.Remove(tmpPath)
		}
	}()
	if _, err = tmpFile.Write(content); err != nil {
		return fmt.Errorf("write %s: %w", tmpPath, err)
	}
	if err = tmpFile.Chmod(mode); err != nil {
		return fmt.Errorf("chmod %s: %w", tmpPath, err)
	}
	if err = tmpFile.Close(); err != nil {
		return fmt.Errorf("close %s: %w", tmpPath, err)
	}
	if verify != nil {
		if err = verify(tmpPath); err != nil {
			return err
		}
	}
	if err = os.Rename(tmpPath, path); err != nil {
		return fmt.Errorf("rename %s to %s: %w", tmpPath, path, err)
	}
	return nil
}

// Utils

// loadYAML reads and strictly decodes the YAML file at path. A missing file is
// reported as an error wrapping fs.ErrNotExist, so optional files can be
// skipped with errors.Is while other read errors still fail.
func loadYAML(path string, v any) error {
	buf, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read %s: %w", path, err)
	}
	if err := decodeYAML(buf, v); err != nil {
		return fmt.Errorf("parse %s: %w", path, err)
	}
	return nil
}

// decodeYAML decodes a YAML document strictly: unknown struct fields and
// duplicate keys are errors. An empty document decodes to the zero value.
func decodeYAML(buf []byte, v any) error {
	decoder := yaml.NewDecoder(bytes.NewReader(buf))
	decoder.KnownFields(true)
	if err := decoder.Decode(v); err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	return nil
}

func expandHome(path string) (string, error) {
	if !strings.HasPrefix(path, "~/") {
		return path, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("expand home: %w", err)
	}
	return filepath.Join(home, path[2:]), nil
}

func toBasenameWithoutExt(path string, recursive bool) (basename string) {
	basename = filepath.Base(path)
	oldlen := len(basename)
	for {
		basename = strings.TrimSuffix(basename, filepath.Ext(basename))
		if oldlen <= len(basename) || !recursive {
			break
		}
		oldlen = len(basename)
	}
	return
}

func extractTagsFromPath(path string) (tags []string) {
	basename := toBasenameWithoutExt(path, true)
	tags = strings.Split(basename, "_")[1:]
	return
}
