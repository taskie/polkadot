package main

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/fatih/color"
	"go.yaml.in/yaml/v3"
)

func TestExpander(t *testing.T) {
	t.Run("regular", func(t *testing.T) {
		// GIVEN:
		e := Expander{}
		tagConf := map[string]TagMap{
			"linux": {
				"systemctl": "/usr/bin/systemctl",
			},
			"arch": {
				"pacman": "pacman",
			},
			"emacs": {
				"emacsd": "emacsd",
			},
		}
		entryTags := TagMap{
			"linux":  "linux",
			"arch":   "arch",
			"pacman": "/usr/bin/pacman",
			"emacs":  "/usr/bin/emacs",
		}
		// WHEN:
		acceptTags, rejectTags := e.Expand(tagConf, entryTags)
		// THEN:
		expectedAcceptTags := TagMap{
			"linux":     "linux",
			"systemctl": "/usr/bin/systemctl",
			"arch":      "arch",
			"pacman":    "/usr/bin/pacman",
			"emacs":     "/usr/bin/emacs",
			"emacsd":    "emacsd",
		}
		expectedRejectTags := TagMap{}
		if !reflect.DeepEqual(acceptTags, expectedAcceptTags) {
			t.Errorf("acceptTags: got %v, want %v", acceptTags, expectedAcceptTags)
		}
		if !reflect.DeepEqual(rejectTags, expectedRejectTags) {
			t.Errorf("rejectTags: got %v, want %v", rejectTags, expectedRejectTags)
		}
	})
	t.Run("hasRejectedTags", func(t *testing.T) {
		// GIVEN:
		e := Expander{}
		tagConf := map[string]TagMap{
			"linux": {
				"systemctl": "/usr/bin/systemctl",
			},
			"arch": {
				"pacman": "pacman",
			},
			"emacs": {
				"emacsd": "emacsd",
			},
		}
		entryTags := TagMap{
			"linux":      "linux",
			"arch":       "arch",
			"pacman":     "/usr/bin/pacman",
			"emacs":      "/usr/bin/emacs",
			"!emacsd":    "!emacsd",
			"!systemctl": "!systemctl",
		}
		// WHEN:
		acceptTags, rejectTags := e.Expand(tagConf, entryTags)
		// THEN:
		expectedAcceptTags := TagMap{
			"arch":   "arch",
			"emacs":  "/usr/bin/emacs",
			"linux":  "linux",
			"pacman": "/usr/bin/pacman",
		}
		expectedRejectTags := TagMap{
			"emacsd":    "!emacsd",
			"systemctl": "!systemctl",
		}
		if !reflect.DeepEqual(acceptTags, expectedAcceptTags) {
			t.Errorf("acceptTags: got %v, want %v", acceptTags, expectedAcceptTags)
		}
		if !reflect.DeepEqual(rejectTags, expectedRejectTags) {
			t.Errorf("rejectTags: got %v, want %v", rejectTags, expectedRejectTags)
		}
	})
	t.Run("hasDoubleNegative", func(t *testing.T) {
		// GIVEN:
		e := Expander{}
		tagConf := map[string]TagMap{
			"linux": {
				"systemctl": "/usr/bin/systemctl",
			},
			"arch": {
				"pacman":      "pacman",
				"!!systemctl": "/usr/bin/systemctl",
			},
			"emacs": {
				"emacsd": "emacsd",
			},
		}
		entryTags := TagMap{
			"linux":      "linux",
			"arch":       "arch",
			"pacman":     "/usr/bin/pacman",
			"!systemctl": "!systemctl",
			"emacs":      "/usr/bin/emacs",
			"!emacsd":    "!emacsd",
		}
		// WHEN:
		acceptTags, rejectTags := e.Expand(tagConf, entryTags)
		// THEN:
		expectedAcceptTags := TagMap{
			"arch":      "arch",
			"emacs":     "/usr/bin/emacs",
			"linux":     "linux",
			"pacman":    "/usr/bin/pacman",
			"systemctl": "/usr/bin/systemctl",
		}
		expectedRejectTags := TagMap{
			"emacsd": "!emacsd",
		}
		if !reflect.DeepEqual(acceptTags, expectedAcceptTags) {
			t.Errorf("acceptTags: got %v, want %v", acceptTags, expectedAcceptTags)
		}
		if !reflect.DeepEqual(rejectTags, expectedRejectTags) {
			t.Errorf("rejectTags: got %v, want %v", rejectTags, expectedRejectTags)
		}
	})
}

func TestCollector(t *testing.T) {
	c := Collector{}

	t.Run("env/set", func(t *testing.T) {
		t.Setenv("POLKADOT_TEST_VAR", "/test/path")
		props, err := c.Collect(PathsConf{
			"mykey": []CollectorEntry{{Type: "env", Name: "POLKADOT_TEST_VAR"}},
		})
		if err != nil {
			t.Fatal(err)
		}
		if got := props["mykey"]; got != "/test/path" {
			t.Errorf("got %q, want %q", got, "/test/path")
		}
	})

	t.Run("env/unset", func(t *testing.T) {
		props, err := c.Collect(PathsConf{
			"mykey": []CollectorEntry{{Type: "env", Name: "POLKADOT_TEST_NEVER_SET_XYZABC"}},
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := props["mykey"]; ok {
			t.Error("expected key to be absent for unset env var")
		}
	})

	t.Run("file/exists", func(t *testing.T) {
		p := filepath.Join(t.TempDir(), "file.txt")
		os.WriteFile(p, nil, 0644)
		props, err := c.Collect(PathsConf{
			"myfile": []CollectorEntry{{Type: "file", Path: p}},
		})
		if err != nil {
			t.Fatal(err)
		}
		if props["myfile"] == "" {
			t.Error("expected myfile to be set")
		}
	})

	t.Run("file/missing", func(t *testing.T) {
		props, err := c.Collect(PathsConf{
			"myfile": []CollectorEntry{{Type: "file", Path: "/nonexistent/path/file.txt"}},
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := props["myfile"]; ok {
			t.Error("expected key to be absent for missing file")
		}
	})

	t.Run("file/rejects_dir", func(t *testing.T) {
		props, err := c.Collect(PathsConf{
			"myfile": []CollectorEntry{{Type: "file", Path: t.TempDir()}},
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := props["myfile"]; ok {
			t.Error("expected key to be absent when path is a directory")
		}
	})

	t.Run("dir/exists", func(t *testing.T) {
		props, err := c.Collect(PathsConf{
			"mydir": []CollectorEntry{{Type: "dir", Path: t.TempDir()}},
		})
		if err != nil {
			t.Fatal(err)
		}
		if props["mydir"] == "" {
			t.Error("expected mydir to be set")
		}
	})

	t.Run("dir/rejects_file", func(t *testing.T) {
		p := filepath.Join(t.TempDir(), "file.txt")
		os.WriteFile(p, nil, 0644)
		props, err := c.Collect(PathsConf{
			"mydir": []CollectorEntry{{Type: "dir", Path: p}},
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := props["mydir"]; ok {
			t.Error("expected key to be absent when path is a file")
		}
	})

	t.Run("exec/found", func(t *testing.T) {
		props, err := c.Collect(PathsConf{
			"sh": []CollectorEntry{{Type: "exec"}},
		})
		if err != nil {
			t.Fatal(err)
		}
		if props["sh"] == "" {
			t.Skip("sh not found in PATH")
		}
		if !filepath.IsAbs(props["sh"]) {
			t.Errorf("expected absolute path, got %q", props["sh"])
		}
	})

	t.Run("exec/missing", func(t *testing.T) {
		props, err := c.Collect(PathsConf{
			"nonexistent_binary_xyzabc": []CollectorEntry{{Type: "exec"}},
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := props["nonexistent_binary_xyzabc"]; ok {
			t.Error("expected key to be absent for missing binary")
		}
	})

	t.Run("order/first_resolving_candidate_wins", func(t *testing.T) {
		t.Setenv("POLKADOT_TEST_SK", "sk")
		t.Setenv("POLKADOT_TEST_FZF", "fzf")
		props, err := c.Collect(PathsConf{
			"fzf": []CollectorEntry{
				{Type: "env", Name: "POLKADOT_TEST_SK"},
				{Type: "env", Name: "POLKADOT_TEST_FZF"},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		if props["fzf"] != "sk" {
			t.Errorf("fzf = %q, want %q", props["fzf"], "sk")
		}
	})

	t.Run("order/falls_through_unresolved_candidates", func(t *testing.T) {
		t.Setenv("POLKADOT_TEST_FZF", "fzf")
		props, err := c.Collect(PathsConf{
			"fzf": []CollectorEntry{
				{Type: "env", Name: "POLKADOT_TEST_NEVER_SET_XYZABC"},
				{Type: "exec", Name: "polkadot-no-such-command"},
				{Type: "dir", Path: "/nonexistent/dir"},
				{Type: "env", Name: "POLKADOT_TEST_FZF"},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		if props["fzf"] != "fzf" {
			t.Errorf("fzf = %q, want %q", props["fzf"], "fzf")
		}
	})

	t.Run("order/resolved_candidate_stops_evaluation", func(t *testing.T) {
		t.Setenv("POLKADOT_TEST_SK", "sk")
		props, err := c.Collect(PathsConf{
			"fzf": []CollectorEntry{
				{Type: "env", Name: "POLKADOT_TEST_SK"},
				{Type: "bogus"}, // never reached
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		if props["fzf"] != "sk" {
			t.Errorf("fzf = %q, want %q", props["fzf"], "sk")
		}
	})
}

func TestWeaver(t *testing.T) {
	anyPat := regexp.MustCompile(`.*`)
	w := Weaver{}

	t.Run("walk/missing_base_dir_is_skipped", func(t *testing.T) {
		sourceMap, err := w.Walk(filepath.Join(t.TempDir(), "nope"), TagMap{}, WeaverRule{Pattern: anyPat})
		if err != nil {
			t.Fatal(err)
		}
		if len(sourceMap) != 0 {
			t.Errorf("sourceMap = %v, want empty", sourceMap)
		}
	})

	t.Run("walk/unreadable_subdir_is_error", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("permissions are not enforced for root")
		}
		dir := t.TempDir()
		sub := filepath.Join(dir, "sub")
		os.Mkdir(sub, 0755)
		os.WriteFile(filepath.Join(sub, "a.conf"), []byte("a"), 0644)
		os.Chmod(sub, 0)
		t.Cleanup(func() { os.Chmod(sub, 0755) })

		if _, err := w.Walk(dir, TagMap{}, WeaverRule{Pattern: anyPat}); err == nil {
			t.Error("expected error for unreadable subdirectory")
		}
	})

	t.Run("walk/nested_names_use_slashes", func(t *testing.T) {
		dir := t.TempDir()
		writeFile(t, filepath.Join(dir, "sub", "deep", "config_linux.conf"), "content")

		pat := regexp.MustCompile(`^sub/deep/config`)
		sourceMap, err := w.Walk(dir, TagMap{"linux": "linux"}, WeaverRule{Pattern: pat})
		if err != nil {
			t.Fatal(err)
		}
		source, ok := sourceMap["sub/deep/config_linux.conf"]
		if !ok || len(sourceMap) != 1 {
			t.Fatalf("sourceMap = %v, want only sub/deep/config_linux.conf", sourceMap)
		}
		if !reflect.DeepEqual(source.Tags, []string{"linux"}) {
			t.Errorf("tags = %v, want [linux]", source.Tags)
		}
	})

	t.Run("tag_gating/accepts_matching", func(t *testing.T) {
		dir := t.TempDir()
		os.WriteFile(filepath.Join(dir, "config_linux.conf"), []byte("content"), 0644)

		sourceMap, err := w.Walk(dir, TagMap{"linux": "linux"}, WeaverRule{Pattern: anyPat})
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := sourceMap["config_linux.conf"]; !ok {
			t.Error("expected config_linux.conf to be included")
		}
	})

	t.Run("tag_gating/rejects_missing_tag", func(t *testing.T) {
		dir := t.TempDir()
		os.WriteFile(filepath.Join(dir, "config_linux.conf"), []byte("content"), 0644)

		sourceMap, err := w.Walk(dir, TagMap{}, WeaverRule{Pattern: anyPat})
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := sourceMap["config_linux.conf"]; ok {
			t.Error("expected config_linux.conf to be excluded")
		}
	})

	t.Run("tag_gating/requires_all_tags", func(t *testing.T) {
		dir := t.TempDir()
		os.WriteFile(filepath.Join(dir, "config_linux_arch.conf"), []byte("content"), 0644)

		sourceMap, err := w.Walk(dir, TagMap{"linux": "linux"}, WeaverRule{Pattern: anyPat})
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := sourceMap["config_linux_arch.conf"]; ok {
			t.Error("expected config_linux_arch.conf to be excluded when arch tag is missing")
		}
	})

	t.Run("pattern_filtering", func(t *testing.T) {
		dir := t.TempDir()
		os.WriteFile(filepath.Join(dir, "match.conf"), []byte("content"), 0644)
		os.WriteFile(filepath.Join(dir, "skip.txt"), []byte("content"), 0644)

		pat := regexp.MustCompile(`\.conf$`)
		sourceMap, err := w.Walk(dir, TagMap{}, WeaverRule{Pattern: pat})
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := sourceMap["match.conf"]; !ok {
			t.Error("expected match.conf to be included")
		}
		if _, ok := sourceMap["skip.txt"]; ok {
			t.Error("expected skip.txt to be excluded by pattern")
		}
	})

	t.Run("sort_stability", func(t *testing.T) {
		root := t.TempDir()
		dotsDir := filepath.Join(root, "dots")
		os.MkdirAll(dotsDir, 0755)
		os.WriteFile(filepath.Join(dotsDir, "b_source.conf"), []byte("b"), 0644)
		os.WriteFile(filepath.Join(dotsDir, "a_source.conf"), []byte("a"), 0644)

		ruleConfMap := map[string]WeaverRule{
			"/tmp/b": {Directories: []string{"dots"}, Pattern: regexp.MustCompile(`b_source`)},
			"/tmp/a": {Directories: []string{"dots"}, Pattern: regexp.MustCompile(`a_source`)},
		}
		entries, err := w.Weave([]string{root}, TagMap{}, ruleConfMap)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 2 {
			t.Fatalf("expected 2 entries, got %d", len(entries))
		}
		if entries[0].Path() != "/tmp/a" || entries[1].Path() != "/tmp/b" {
			t.Errorf("unexpected order: %q, %q", entries[0].Path(), entries[1].Path())
		}
	})
}

func TestGenerator(t *testing.T) {
	g := Generator{NormalizeJoin: true}

	t.Run("text/concatenation", func(t *testing.T) {
		dir := t.TempDir()
		p1 := filepath.Join(dir, "a.conf")
		p2 := filepath.Join(dir, "b.conf")
		os.WriteFile(p1, []byte("aaa\n"), 0644)
		os.WriteFile(p2, []byte("bbb\n"), 0644)

		out := filepath.Join(dir, "out.conf")
		entry := DotEntry{
			Sources: []DotSource{
				{Name: "a.conf", Path: p1, Tags: []string{}},
				{Name: "b.conf", Path: p2, Tags: []string{}},
			},
			Target: DotTarget{Path: out},
		}
		if err := g.Generate(entry, nil); err != nil {
			t.Fatal(err)
		}
		content, _ := os.ReadFile(out)
		if string(content) != "aaa\n\nbbb\n" {
			t.Errorf("got %q, want %q", string(content), "aaa\n\nbbb\n")
		}
	})

	t.Run("gtp/template_rendering", func(t *testing.T) {
		dir := t.TempDir()
		p := filepath.Join(dir, "config_gtp.conf")
		os.WriteFile(p, []byte(`home={{.home}}`), 0644)

		out := filepath.Join(dir, "out.conf")
		entry := DotEntry{
			Sources: []DotSource{
				{Name: "config_gtp.conf", Path: p, Tags: []string{"gtp"}},
			},
			Target: DotTarget{Path: out},
		}
		if err := g.Generate(entry, TagMap{"home": "/home/user"}); err != nil {
			t.Fatal(err)
		}
		content, _ := os.ReadFile(out)
		if string(content) != "home=/home/user\n" {
			t.Errorf("got %q, want %q", string(content), "home=/home/user\n")
		}
	})

	t.Run("normalize_join/strips_extra_newlines", func(t *testing.T) {
		dir := t.TempDir()
		p1 := filepath.Join(dir, "a.conf")
		p2 := filepath.Join(dir, "b.conf")
		os.WriteFile(p1, []byte("aaa\n\n\n"), 0644)
		os.WriteFile(p2, []byte("bbb"), 0644)

		out := filepath.Join(dir, "out.conf")
		entry := DotEntry{
			Sources: []DotSource{
				{Name: "a.conf", Path: p1, Tags: []string{}},
				{Name: "b.conf", Path: p2, Tags: []string{}},
			},
			Target: DotTarget{Path: out},
		}
		gn := Generator{NormalizeJoin: true}
		if err := gn.Generate(entry, nil); err != nil {
			t.Fatal(err)
		}
		content, _ := os.ReadFile(out)
		if string(content) != "aaa\n\nbbb\n" {
			t.Errorf("got %q, want %q", string(content), "aaa\n\nbbb\n")
		}
	})

	t.Run("normalize_join/adds_missing_newline", func(t *testing.T) {
		dir := t.TempDir()
		p1 := filepath.Join(dir, "a.conf")
		p2 := filepath.Join(dir, "b.conf")
		os.WriteFile(p1, []byte("aaa"), 0644)
		os.WriteFile(p2, []byte("bbb"), 0644)

		out := filepath.Join(dir, "out.conf")
		entry := DotEntry{
			Sources: []DotSource{
				{Name: "a.conf", Path: p1, Tags: []string{}},
				{Name: "b.conf", Path: p2, Tags: []string{}},
			},
			Target: DotTarget{Path: out},
		}
		gn := Generator{NormalizeJoin: true}
		if err := gn.Generate(entry, nil); err != nil {
			t.Fatal(err)
		}
		content, _ := os.ReadFile(out)
		if string(content) != "aaa\n\nbbb\n" {
			t.Errorf("got %q, want %q", string(content), "aaa\n\nbbb\n")
		}
	})

	t.Run("normalize_join/keeps_blank_lines_inside_fragment", func(t *testing.T) {
		dir := t.TempDir()
		p := filepath.Join(dir, "a.py")
		os.WriteFile(p, []byte("import os\n\n\ndef f():\n    pass\n"), 0644)

		out := filepath.Join(dir, "out.py")
		entry := DotEntry{
			Sources: []DotSource{{Name: "a.py", Path: p, Tags: []string{}}},
			Target:  DotTarget{Path: out},
		}
		gn := Generator{NormalizeJoin: true}
		if err := gn.Generate(entry, nil); err != nil {
			t.Fatal(err)
		}
		content, _ := os.ReadFile(out)
		if want := "import os\n\n\ndef f():\n    pass\n"; string(content) != want {
			t.Errorf("got %q, want %q", string(content), want)
		}
	})

	t.Run("normalize_join/trims_fragments_and_collapses_blank_lines_in_templates", func(t *testing.T) {
		dir := t.TempDir()
		write := func(name, content string) DotSource {
			p := filepath.Join(dir, name)
			os.WriteFile(p, []byte(content), 0644)
			source := DotSource{Name: name, Path: p, Tags: []string{}}
			if strings.Contains(name, "_gtp") {
				source.Tags = []string{"gtp"}
			}
			return source
		}
		out := filepath.Join(dir, "out.conf")
		entry := DotEntry{
			Sources: []DotSource{
				write("a.conf", "\n\naaa\n"),
				write("b_gtp.conf", "top\n{{if .x}}\nxxx\n{{end}}\n\n{{if .y}}\nyyy\n{{end}}\n\nbottom\n"),
				write("c_gtp.conf", "{{if .x}}ccc{{end}}\n"),
				write("d.conf", "\nddd"),
			},
			Target: DotTarget{Path: out},
		}
		gn := Generator{NormalizeJoin: true}
		for _, tc := range []struct {
			tags TagMap
			want string
		}{
			{TagMap{}, "aaa\n\ntop\n\nbottom\n\nddd\n"},
			{TagMap{"x": "x"}, "aaa\n\ntop\n\nxxx\n\nbottom\n\nccc\n\nddd\n"},
		} {
			if err := gn.Generate(entry, tc.tags); err != nil {
				t.Fatal(err)
			}
			content, _ := os.ReadFile(out)
			if string(content) != tc.want {
				t.Errorf("tags %v: got %q, want %q", tc.tags, string(content), tc.want)
			}
		}
	})

	t.Run("normalize_join/raw_preserves_content", func(t *testing.T) {
		dir := t.TempDir()
		p1 := filepath.Join(dir, "a.conf")
		p2 := filepath.Join(dir, "b.conf")
		os.WriteFile(p1, []byte("aaa\n\n"), 0644)
		os.WriteFile(p2, []byte("bbb"), 0644)

		out := filepath.Join(dir, "out.conf")
		entry := DotEntry{
			Sources: []DotSource{
				{Name: "a.conf", Path: p1, Tags: []string{}},
				{Name: "b.conf", Path: p2, Tags: []string{}},
			},
			Target: DotTarget{Path: out},
		}
		gr := Generator{NormalizeJoin: false}
		if err := gr.Generate(entry, nil); err != nil {
			t.Fatal(err)
		}
		content, _ := os.ReadFile(out)
		if string(content) != "aaa\n\nbbb" {
			t.Errorf("got %q, want %q", string(content), "aaa\n\nbbb")
		}
	})

	t.Run("gtp/missingkey_zero", func(t *testing.T) {
		dir := t.TempDir()
		p := filepath.Join(dir, "config_gtp.conf")
		os.WriteFile(p, []byte(`val={{.undefined}}`), 0644)

		out := filepath.Join(dir, "out.conf")
		entry := DotEntry{
			Sources: []DotSource{
				{Name: "config_gtp.conf", Path: p, Tags: []string{"gtp"}},
			},
			Target: DotTarget{Path: out},
		}
		if err := g.Generate(entry, TagMap{}); err != nil {
			t.Fatal(err)
		}
		content, _ := os.ReadFile(out)
		if string(content) != "val=\n" {
			t.Errorf("got %q, want %q", string(content), "val=\n")
		}
	})
}

// TestHelperCheck is not a test: it is the check command run by
// TestGeneratorWrite through the test binary. It fails when the file contains
// "bad" and records the file name it was given.
func TestHelperCheck(t *testing.T) {
	if os.Getenv("POLKADOT_HELPER_CHECK") != "1" {
		t.Skip("helper process")
	}
	args := flagArgs()
	path := args[len(args)-1]
	content, err := os.ReadFile(path)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	if log := os.Getenv("POLKADOT_HELPER_LOG"); log != "" {
		os.WriteFile(log, []byte(strings.Join(args, " ")), 0644)
	}
	if strings.Contains(string(content), "bad") {
		fmt.Fprintf(os.Stderr, "%s: bad content\n", filepath.Base(path))
		os.Exit(1)
	}
	os.Exit(0)
}

// flagArgs returns the arguments after "--" in the command line.
func flagArgs() []string {
	for i, arg := range os.Args {
		if arg == "--" {
			return os.Args[i+1:]
		}
	}
	return nil
}

func TestGeneratorWrite(t *testing.T) {
	t.Setenv("POLKADOT_HELPER_CHECK", "1")
	helper := []string{os.Args[0], "-test.run=^TestHelperCheck$", "--"}
	g := Generator{NormalizeJoin: true}
	generate := func(t *testing.T, out string, content string, check []string) error {
		t.Helper()
		src := filepath.Join(t.TempDir(), "a.conf")
		writeFile(t, src, content)
		entry := DotEntry{
			Sources: []DotSource{{Name: "a.conf", Path: src, Tags: []string{}}},
			Target:  DotTarget{Path: out, CheckCommand: check},
		}
		return g.Generate(entry, TagMap{})
	}

	t.Run("passing_check_writes_file", func(t *testing.T) {
		dir := t.TempDir()
		out := filepath.Join(dir, "out.conf")
		log := filepath.Join(t.TempDir(), "log")
		t.Setenv("POLKADOT_HELPER_LOG", log)
		if err := generate(t, out, "good\n", append(slices.Clone(helper), "-x", "{}")); err != nil {
			t.Fatal(err)
		}
		content, _ := os.ReadFile(out)
		if string(content) != "good\n" {
			t.Errorf("got %q, want %q", content, "good\n")
		}
		// {} is replaced with a temporary file in the same directory that keeps the extension.
		args, _ := os.ReadFile(log)
		fields := strings.Fields(string(args))
		if len(fields) != 2 || fields[0] != "-x" || filepath.Dir(fields[1]) != dir || filepath.Ext(fields[1]) != ".conf" {
			t.Errorf("check args = %q", args)
		}
	})

	t.Run("placeholder_only_as_whole_argument", func(t *testing.T) {
		out := filepath.Join(t.TempDir(), "out.conf")
		log := filepath.Join(t.TempDir(), "log")
		t.Setenv("POLKADOT_HELPER_LOG", log)
		if err := generate(t, out, "good\n", append(slices.Clone(helper), "-x={}")); err != nil {
			t.Fatal(err)
		}
		args, _ := os.ReadFile(log)
		if fields := strings.Fields(string(args)); len(fields) != 2 || fields[0] != "-x={}" || filepath.Ext(fields[1]) != ".conf" {
			t.Errorf("check args = %q, want -x={} kept and the path appended", args)
		}
	})

	t.Run("sh_takes_the_path_as_an_argument", func(t *testing.T) {
		if _, err := exec.LookPath("sh"); err != nil {
			t.Skip(err)
		}
		// A directory name that would break the script if the path were pasted into it.
		dir := filepath.Join(t.TempDir(), "a b;$(false)")
		out := filepath.Join(dir, "out.conf")
		check := []string{"sh", "-c", `grep -q good "$1"`, "sh"}
		if err := generate(t, out, "good\n", check); err != nil {
			t.Fatal(err)
		}
		if err := generate(t, out, "bad\n", check); err == nil {
			t.Error("expected the check to fail")
		}
		if content, _ := os.ReadFile(out); string(content) != "good\n" {
			t.Errorf("got %q, want %q", content, "good\n")
		}
	})

	t.Run("path_is_appended_without_placeholder", func(t *testing.T) {
		out := filepath.Join(t.TempDir(), "out.conf")
		log := filepath.Join(t.TempDir(), "log")
		t.Setenv("POLKADOT_HELPER_LOG", log)
		if err := generate(t, out, "good\n", helper); err != nil {
			t.Fatal(err)
		}
		args, _ := os.ReadFile(log)
		if fields := strings.Fields(string(args)); len(fields) != 1 || filepath.Ext(fields[0]) != ".conf" {
			t.Errorf("check args = %q", args)
		}
	})

	t.Run("failing_check_keeps_existing_file", func(t *testing.T) {
		dir := t.TempDir()
		out := filepath.Join(dir, "out.conf")
		writeFile(t, out, "keep\n")
		err := generate(t, out, "bad\n", helper)
		if err == nil {
			t.Fatal("expected error")
		}
		if !strings.Contains(err.Error(), "bad content") {
			t.Errorf("error does not include the check output: %v", err)
		}
		content, _ := os.ReadFile(out)
		if string(content) != "keep\n" {
			t.Errorf("got %q, want %q", content, "keep\n")
		}
		if ents, _ := os.ReadDir(dir); len(ents) != 1 {
			t.Errorf("leftover files: %v", ents)
		}
	})

	t.Run("identical_file_is_left_alone", func(t *testing.T) {
		out := filepath.Join(t.TempDir(), "out.conf")
		writeFile(t, out, "same\n")
		old := time.Now().Add(-time.Hour).Truncate(time.Second)
		os.Chtimes(out, old, old)
		// The check would fail, so it must not run either.
		if err := generate(t, out, "same\n", []string{"polkadot-no-such-command"}); err != nil {
			t.Fatal(err)
		}
		if fi, _ := os.Stat(out); !fi.ModTime().Equal(old) {
			t.Errorf("mtime = %v, want %v", fi.ModTime(), old)
		}
	})

	t.Run("same_content_with_other_mode_is_rewritten", func(t *testing.T) {
		out := filepath.Join(t.TempDir(), "out.conf")
		writeFile(t, out, "same\n")
		os.Chmod(out, 0600)
		if err := generate(t, out, "same\n", nil); err != nil {
			t.Fatal(err)
		}
		if fi, _ := os.Stat(out); fi.Mode().Perm() != 0644 {
			t.Errorf("mode = %o, want %o", fi.Mode().Perm(), 0644)
		}
	})

	t.Run("missing_command_fails", func(t *testing.T) {
		out := filepath.Join(t.TempDir(), "out.conf")
		if err := generate(t, out, "good\n", []string{"polkadot-no-such-command"}); err == nil {
			t.Fatal("expected error")
		}
		if _, err := os.Stat(out); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("out was written: %v", err)
		}
	})
}

func TestUnifiedDiff(t *testing.T) {
	for _, tc := range []struct {
		name string
		a, b string
		want string
	}{
		{"equal", "a\nb\n", "a\nb\n", ""},
		{
			// Matches diff -u: the changes are 8 lines apart, more than twice the context.
			"two_hunks_and_missing_newline",
			"1\n2\n3\n4\n5\n6\n7\n8\n9\n10\n11\n12\n",
			"1\n2\n3\n4\nfive\n6\n7\n8\n9\n10\n11\n12\nadded",
			"@@ -2,7 +2,7 @@\n 2\n 3\n 4\n-5\n+five\n 6\n 7\n 8\n" +
				"@@ -10,3 +10,4 @@\n 10\n 11\n 12\n+added\n\\ No newline at end of file\n",
		},
		{"new_file", "", "x\ny\n", "@@ -0,0 +1,2 @@\n+x\n+y\n"},
		{"one_line_left", "a\nb\n", "a\n", "@@ -1,2 +1 @@\n a\n-b\n"},
		{"newline_added_at_end", "a", "a\n", "@@ -1 +1 @@\n-a\n\\ No newline at end of file\n+a\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := strings.Join(unifiedDiff([]byte(tc.a), []byte(tc.b), 3), "")
			if got != tc.want {
				t.Errorf("got\n%s\nwant\n%s", got, tc.want)
			}
		})
	}
}

func TestGeneratorDiff(t *testing.T) {
	color.NoColor = true
	generate := func(t *testing.T, out string, content string, dryRun bool) string {
		t.Helper()
		src := filepath.Join(t.TempDir(), "a.conf")
		writeFile(t, src, content)
		var diff bytes.Buffer
		g := Generator{NormalizeJoin: true, DryRun: dryRun, Diff: &diff}
		entry := DotEntry{
			Sources: []DotSource{{Name: "a.conf", Path: src, Tags: []string{}}},
			Target:  DotTarget{Path: out},
		}
		if err := g.Generate(entry, TagMap{}); err != nil {
			t.Fatal(err)
		}
		return diff.String()
	}

	t.Run("dry_run_shows_diff_without_writing", func(t *testing.T) {
		out := filepath.Join(t.TempDir(), "out.conf")
		writeFile(t, out, "old\n")
		got := generate(t, out, "new\n", true)
		want := "--- " + out + "\n+++ " + out + "\n@@ -1 +1 @@\n-old\n+new\n"
		if got != want {
			t.Errorf("got %q, want %q", got, want)
		}
		if content, _ := os.ReadFile(out); string(content) != "old\n" {
			t.Errorf("dry run wrote %q", content)
		}
	})

	t.Run("new_file_in_new_dir", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "sub")
		out := filepath.Join(dir, "out.conf")
		if got, want := generate(t, out, "new\n", true), "--- /dev/null\n+++ "+out+"\n@@ -0,0 +1 @@\n+new\n"; got != want {
			t.Errorf("got %q, want %q", got, want)
		}
		if _, err := os.Stat(dir); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("dry run created the directory: %v", err)
		}
	})

	t.Run("mode_change_only", func(t *testing.T) {
		out := filepath.Join(t.TempDir(), "out.conf")
		writeFile(t, out, "same\n")
		os.Chmod(out, 0600)
		want := "--- " + out + "\t(mode 600)\n+++ " + out + "\t(mode 644)\n"
		if got := generate(t, out, "same\n", true); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	})

	t.Run("identical_file_shows_nothing", func(t *testing.T) {
		out := filepath.Join(t.TempDir(), "out.conf")
		writeFile(t, out, "same\n")
		if got := generate(t, out, "same\n", true); got != "" {
			t.Errorf("got %q, want no diff", got)
		}
	})

	t.Run("diff_then_write", func(t *testing.T) {
		out := filepath.Join(t.TempDir(), "out.conf")
		writeFile(t, out, "old\n")
		if got := generate(t, out, "new\n", false); !strings.Contains(got, "+new\n") {
			t.Errorf("got %q, want a diff", got)
		}
		if content, _ := os.ReadFile(out); string(content) != "new\n" {
			t.Errorf("got %q, want %q", content, "new\n")
		}
	})
}

func writeFile(t *testing.T, path string, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
}

func TestNewApp(t *testing.T) {
	boolPtr := func(b bool) *bool { return &b }

	t.Run("fallback_without_config", func(t *testing.T) {
		pwd := t.TempDir()

		app, err := NewApp(pwd, "", []string{"common"}, nil)
		if err != nil {
			t.Fatal(err)
		}
		if app.dotfilesDirPath != pwd {
			t.Errorf("dotfilesDirPath = %q, want %q", app.dotfilesDirPath, pwd)
		}
		if want := []PathSpec{{Path: filepath.Join(pwd, "entry.yml")}}; !reflect.DeepEqual(app.entries, want) {
			t.Errorf("entries = %v, want %v", app.entries, want)
		}
		if want := []PathSpec{{Path: "common"}}; !reflect.DeepEqual(app.components, want) {
			t.Errorf("components = %v, want %v", app.components, want)
		}
	})

	t.Run("resolves_paths_relative_to_config", func(t *testing.T) {
		pwd := t.TempDir()
		root := t.TempDir()
		abs := t.TempDir() // absolute on every OS, unlike /abs on Windows
		configPath := filepath.Join(root, "polkadot.yml")
		writeFile(t, configPath, "entries: [entry.yml, {path: hosts/a.yml, optional: true}]\ncomponents: [common, '"+abs+"', {path: local, optional: true}]\n")

		app, err := NewApp(pwd, configPath, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		if app.dotfilesDirPath != root {
			t.Errorf("dotfilesDirPath = %q, want %q", app.dotfilesDirPath, root)
		}
		want := []PathSpec{
			{Path: filepath.Join(root, "entry.yml")},
			{Path: filepath.Join(root, "hosts/a.yml"), Optional: true},
		}
		if !reflect.DeepEqual(app.entries, want) {
			t.Errorf("entries = %v, want %v", app.entries, want)
		}
		wantComponents := []PathSpec{
			{Path: filepath.Join(root, "common")},
			{Path: abs},
			{Path: filepath.Join(root, "local"), Optional: true},
		}
		if !reflect.DeepEqual(app.components, wantComponents) {
			t.Errorf("components = %v, want %v", app.components, wantComponents)
		}
	})

	t.Run("discovers_config_in_pwd", func(t *testing.T) {
		pwd := t.TempDir()
		writeFile(t, filepath.Join(pwd, "polkadot.yml"), "components: [common]\n")

		app, err := NewApp(pwd, "", nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		if want := []PathSpec{{Path: filepath.Join(pwd, "entry.yml")}}; !reflect.DeepEqual(app.entries, want) {
			t.Errorf("entries = %v, want %v", app.entries, want)
		}
		if want := []PathSpec{{Path: filepath.Join(pwd, "common")}}; !reflect.DeepEqual(app.components, want) {
			t.Errorf("components = %v, want %v", app.components, want)
		}
	})

	t.Run("empty_entries_disables_default", func(t *testing.T) {
		pwd := t.TempDir()
		writeFile(t, filepath.Join(pwd, "polkadot.yml"), "entries: []\n")

		app, err := NewApp(pwd, "", nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		if len(app.entries) != 0 {
			t.Errorf("entries = %v, want empty", app.entries)
		}
	})

	t.Run("cli_overrides_config", func(t *testing.T) {
		pwd := t.TempDir()
		writeFile(t, filepath.Join(pwd, "polkadot.yml"), "components: [common]\nraw: true\n")

		app, err := NewApp(pwd, "", []string{"other"}, boolPtr(false))
		if err != nil {
			t.Fatal(err)
		}
		if want := []PathSpec{{Path: "other"}}; !reflect.DeepEqual(app.components, want) {
			t.Errorf("components = %v, want %v", app.components, want)
		}
		if app.rawConcat {
			t.Error("expected -raw=false to override raw: true")
		}
	})

	t.Run("config_raw_applies", func(t *testing.T) {
		pwd := t.TempDir()
		writeFile(t, filepath.Join(pwd, "polkadot.yml"), "raw: true\n")

		app, err := NewApp(pwd, "", nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		if !app.rawConcat {
			t.Error("expected raw: true to enable rawConcat")
		}
	})

	t.Run("rejects_invalid_entries", func(t *testing.T) {
		for _, content := range []string{
			"entries: [{path: a.yml, optinal: true}]\n",
			"entries: [{optional: true}]\n",
			"entries: [\"\"]\n",
			"entries: [[a.yml]]\n",
			"components: [{path: common, optinal: true}]\n",
			"components: [{optional: true}]\n",
		} {
			pwd := t.TempDir()
			writeFile(t, filepath.Join(pwd, "polkadot.yml"), content)

			if _, err := NewApp(pwd, "", nil, nil); err == nil {
				t.Errorf("expected error for %q", content)
			}
		}
	})

	t.Run("empty_config_file", func(t *testing.T) {
		pwd := t.TempDir()
		writeFile(t, filepath.Join(pwd, "polkadot.yml"), "")

		app, err := NewApp(pwd, "", nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		if want := []PathSpec{{Path: filepath.Join(pwd, "entry.yml")}}; !reflect.DeepEqual(app.entries, want) {
			t.Errorf("entries = %v, want %v", app.entries, want)
		}
	})

	t.Run("rejects_unknown_keys", func(t *testing.T) {
		pwd := t.TempDir()
		writeFile(t, filepath.Join(pwd, "polkadot.yml"), "component: [common]\n")

		if _, err := NewApp(pwd, "", nil, nil); err == nil {
			t.Error("expected error for unknown key")
		}
	})
}

func TestLoadEntry(t *testing.T) {
	t.Run("null_defaults_to_tag_name_and_empty_string_stays", func(t *testing.T) {
		for _, tc := range []struct {
			name    string
			content string
			want    string
		}{
			{"omitted_flow", `{"x"}`, "x"},
			{"omitted_block", "x:\n", "x"},
			{"explicit_null", "x: null\n", "x"},
			{"tilde", "x: ~\n", "x"},
			{"empty_string", "x: \"\"\n", ""},
			{"string", "x: value\n", "value"},
			{"scalar", "x: 42\n", "42"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				path := filepath.Join(t.TempDir(), "entry.yml")
				writeFile(t, path, tc.content)
				app := App{entries: []PathSpec{{Path: path}}}
				got, err := app.LoadEntry()
				if err != nil {
					t.Fatal(err)
				}
				if want := (TagMap{"x": tc.want}); !reflect.DeepEqual(got, want) {
					t.Errorf("tags = %#v, want %#v", got, want)
				}
			})
		}
	})

	t.Run("merges_in_order_with_inline_tags_last", func(t *testing.T) {
		dir := t.TempDir()
		base := filepath.Join(dir, "entry.yml")
		host := filepath.Join(dir, "host.yml")
		os.WriteFile(base, []byte("linux:\narch:\nemacs: /usr/bin/emacs\n"), 0644)
		os.WriteFile(host, []byte("arch: \"!arch\"\neditor: vim\n"), 0644)
		app := App{
			entries:    []PathSpec{{Path: base}, {Path: host}},
			inlineTags: TagMap{"editor": "", "wsl": "wsl"},
		}

		props, err := app.LoadEntry()
		if err != nil {
			t.Fatal(err)
		}
		want := TagMap{
			"linux":  "linux",
			"arch":   "!arch",
			"emacs":  "/usr/bin/emacs",
			"editor": "",
			"wsl":    "wsl",
		}
		if !reflect.DeepEqual(props, want) {
			t.Errorf("props = %v, want %v", props, want)
		}
	})

	t.Run("missing_file_is_error", func(t *testing.T) {
		app := App{entries: []PathSpec{{Path: filepath.Join(t.TempDir(), "nope.yml")}}}
		if _, err := app.LoadEntry(); err == nil {
			t.Error("expected error for missing entry file")
		}
	})

	t.Run("missing_optional_file_is_skipped", func(t *testing.T) {
		dir := t.TempDir()
		base := filepath.Join(dir, "entry.yml")
		os.WriteFile(base, []byte("linux:\n"), 0644)
		app := App{entries: []PathSpec{
			{Path: base},
			{Path: filepath.Join(dir, "entry.local.yml"), Optional: true},
		}}

		props, err := app.LoadEntry()
		if err != nil {
			t.Fatal(err)
		}
		if want := (TagMap{"linux": "linux"}); !reflect.DeepEqual(props, want) {
			t.Errorf("props = %v, want %v", props, want)
		}
	})

	t.Run("existing_optional_file_is_loaded", func(t *testing.T) {
		dir := t.TempDir()
		local := filepath.Join(dir, "entry.local.yml")
		os.WriteFile(local, []byte("wsl:\n"), 0644)
		app := App{entries: []PathSpec{{Path: local, Optional: true}}}

		props, err := app.LoadEntry()
		if err != nil {
			t.Fatal(err)
		}
		if want := (TagMap{"wsl": "wsl"}); !reflect.DeepEqual(props, want) {
			t.Errorf("props = %v, want %v", props, want)
		}
	})
}

func TestGetVersion(t *testing.T) {
	t.Run("injected", func(t *testing.T) {
		orig := version
		t.Cleanup(func() { version = orig })
		version = "1.2.3"
		if got := getVersion(); got != "1.2.3" {
			t.Errorf("getVersion() = %q, want %q", got, "1.2.3")
		}
	})

	t.Run("fallback", func(t *testing.T) {
		orig := version
		t.Cleanup(func() { version = orig })
		version = ""
		if got := getVersion(); got == "" {
			t.Error("getVersion() returned empty string")
		}
	})
}

func TestWriteFileAtomic(t *testing.T) {
	listDir := func(t *testing.T, dir string) []string {
		t.Helper()
		ents, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, e := range ents {
			names = append(names, e.Name())
		}
		return names
	}

	t.Run("creates_file_with_mode", func(t *testing.T) {
		dir := t.TempDir()
		out := filepath.Join(dir, "out")

		if err := writeFileAtomic(out, []byte("new\n"), 0640, nil); err != nil {
			t.Fatal(err)
		}
		content, _ := os.ReadFile(out)
		if string(content) != "new\n" {
			t.Errorf("got %q, want %q", content, "new\n")
		}
		st, _ := os.Stat(out)
		if st.Mode().Perm() != 0640 {
			t.Errorf("mode = %o, want %o", st.Mode().Perm(), 0640)
		}
		if names := listDir(t, dir); !reflect.DeepEqual(names, []string{"out"}) {
			t.Errorf("leftover files: %v", names)
		}
	})

	t.Run("replaces_existing_file_and_updates_mode", func(t *testing.T) {
		dir := t.TempDir()
		out := filepath.Join(dir, "out")
		os.WriteFile(out, []byte("old content that is longer\n"), 0600)

		if err := writeFileAtomic(out, []byte("new\n"), 0644, nil); err != nil {
			t.Fatal(err)
		}
		content, _ := os.ReadFile(out)
		if string(content) != "new\n" {
			t.Errorf("got %q, want %q", content, "new\n")
		}
		st, _ := os.Stat(out)
		if st.Mode().Perm() != 0644 {
			t.Errorf("mode = %o, want %o", st.Mode().Perm(), 0644)
		}
	})

	t.Run("writes_through_symlink", func(t *testing.T) {
		dir := t.TempDir()
		real := filepath.Join(dir, "real")
		link := filepath.Join(dir, "link")
		os.WriteFile(real, []byte("old\n"), 0644)
		if err := os.Symlink(real, link); err != nil {
			t.Skip(err)
		}

		if err := writeFileAtomic(link, []byte("new\n"), 0644, nil); err != nil {
			t.Fatal(err)
		}
		if fi, _ := os.Lstat(link); fi.Mode()&os.ModeSymlink == 0 {
			t.Error("symlink was replaced by a regular file")
		}
		content, _ := os.ReadFile(real)
		if string(content) != "new\n" {
			t.Errorf("got %q, want %q", content, "new\n")
		}
	})

	t.Run("failure_keeps_existing_file", func(t *testing.T) {
		dir := t.TempDir()
		out := filepath.Join(dir, "out")
		os.WriteFile(out, []byte("keep\n"), 0644)
		// A directory at the rename target makes the rename fail.
		target := filepath.Join(dir, "target")
		os.Mkdir(target, 0755)
		os.WriteFile(filepath.Join(target, "x"), nil, 0644)

		if err := writeFileAtomic(target, []byte("new\n"), 0644, nil); err == nil {
			t.Fatal("expected error")
		}
		if names := listDir(t, dir); !reflect.DeepEqual(names, []string{"out", "target"}) {
			t.Errorf("leftover files: %v", names)
		}
		content, _ := os.ReadFile(out)
		if string(content) != "keep\n" {
			t.Errorf("got %q, want %q", content, "keep\n")
		}
	})
}

func TestLoadRulesValidation(t *testing.T) {
	load := func(t *testing.T, content string) (map[string]WeaverRule, error) {
		t.Helper()
		dir := t.TempDir()
		os.WriteFile(filepath.Join(dir, "rules.yml"), []byte(content), 0644)
		app := App{polkaDirPaths: []string{dir}}
		return app.LoadRules()
	}

	t.Run("accepts_valid_rules", func(t *testing.T) {
		rules, err := load(t, `
'distribute/.bashrc':
  dirs: ['sh.d', 'bash.d']
  pat: '\.(?:ba)?sh$'
'distribute/.local/bin/findup':
  dir: 'bin'
  pat: '^findup$'
  mode: 755
`)
		if err != nil {
			t.Fatal(err)
		}
		if mode := rules["distribute/.local/bin/findup"].Mode; mode == nil || *mode != 0755 {
			t.Errorf("mode = %v, want 0755", mode)
		}
	})

	t.Run("accepts_check_command_list", func(t *testing.T) {
		rules, err := load(t, `
a:
  dir: d
  pat: x
  check_command: [sh, -c, 'zsh -n "$1"', sh, '{}']
`)
		if err != nil {
			t.Fatal(err)
		}
		if got, want := rules["a"].CheckCommand, []string{"sh", "-c", `zsh -n "$1"`, "sh", "{}"}; !reflect.DeepEqual(got, want) {
			t.Errorf("check_command = %q, want %q", got, want)
		}
	})

	for _, c := range []struct{ name, content string }{
		{"unknown_field", "~/.x:\n  dir: d\n  pattern: x\n"},
		{"missing_dir", "~/.x:\n  pat: x\n"},
		{"missing_pat", "~/.x:\n  dir: d\n"},
		{"mode_out_of_range", "~/.x:\n  dir: d\n  pat: x\n  mode: 1000\n"},
		{"invalid_pattern", "~/.x:\n  dir: d\n  pat: '('\n"},
		{"duplicate_key", "~/.x:\n  dir: d\n  pat: x\n~/.x:\n  dir: e\n  pat: y\n"},
		{"check_command_string", "~/.x:\n  dir: d\n  pat: x\n  check_command: zsh -n {}\n"},
		{"old_check_field", "~/.x:\n  dir: d\n  pat: x\n  check: [zsh, -n]\n"},
	} {
		t.Run("rejects_"+c.name, func(t *testing.T) {
			if _, err := load(t, c.content); err == nil {
				t.Errorf("expected error for %q", c.content)
			}
		})
	}
}

func TestLoadPathsValidation(t *testing.T) {
	collect := func(t *testing.T, content string) (TagMap, error) {
		t.Helper()
		dir := t.TempDir()
		os.WriteFile(filepath.Join(dir, "paths.yml"), []byte(content), 0644)
		app := App{polkaDirPaths: []string{dir}}
		return app.Collect()
	}

	t.Run("accepts_valid_paths", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("HOME", home)
		os.Mkdir(filepath.Join(home, ".cargo"), 0755)
		t.Setenv("POLKADOT_TEST_ENV", "value")

		props, err := collect(t, `
cargo:
  - type: dir
    path: ~/.cargo
fzf:
  - type: exec
    name: polkadot-no-such-command
myenv:
  - type: env
    name: POLKADOT_TEST_ENV
nothing:
`)
		if err != nil {
			t.Fatal(err)
		}
		want := TagMap{
			"cargo": filepath.Join(home, ".cargo"),
			"myenv": "value",
		}
		if !reflect.DeepEqual(props, want) {
			t.Errorf("props = %v, want %v", props, want)
		}
	})

	for _, c := range []struct{ name, content string }{
		{"unknown_field", "x:\n  - type: exec\n    nmae: y\n"},
		{"missing_type", "x:\n  - name: y\n"},
		{"unknown_type", "x:\n  - type: command\n"},
		{"dir_without_path", "x:\n  - type: dir\n"},
		{"file_without_path", "x:\n  - type: file\n"},
	} {
		t.Run("rejects_"+c.name, func(t *testing.T) {
			if _, err := collect(t, c.content); err == nil {
				t.Errorf("expected error for %q", c.content)
			}
		})
	}
}

func TestLoadYAML(t *testing.T) {
	t.Run("missing_file_is_not_exist", func(t *testing.T) {
		var v TagMap
		err := loadYAML(filepath.Join(t.TempDir(), "nope.yml"), &v)
		if !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("err = %v, want fs.ErrNotExist", err)
		}
	})

	t.Run("components_skip_missing_files", func(t *testing.T) {
		app := App{polkaDirPaths: []string{t.TempDir()}}
		if _, err := app.LoadTags(); err != nil {
			t.Errorf("LoadTags: %v", err)
		}
		if _, err := app.LoadRules(); err != nil {
			t.Errorf("LoadRules: %v", err)
		}
		if _, err := app.Collect(); err != nil {
			t.Errorf("Collect: %v", err)
		}
	})

	t.Run("components_fail_on_unreadable_files", func(t *testing.T) {
		dir := t.TempDir()
		for _, name := range []string{"tags.yml", "rules.yml", "paths.yml"} {
			os.Mkdir(filepath.Join(dir, name), 0755) // a directory cannot be read as a file
		}
		app := App{polkaDirPaths: []string{dir}}
		if _, err := app.LoadTags(); err == nil {
			t.Error("LoadTags: expected error")
		}
		if _, err := app.LoadRules(); err == nil {
			t.Error("LoadRules: expected error")
		}
		if _, err := app.Collect(); err == nil {
			t.Error("Collect: expected error")
		}
	})
}

func TestApp(t *testing.T) {
	t.Run("tag_values_through_generation", func(t *testing.T) {
		root := t.TempDir()
		comp := filepath.Join(root, "common")
		out := filepath.Join(root, "out.conf")
		t.Setenv("POLKADOT_TEST_X", "collected value")
		writeFile(t, filepath.Join(root, "entry.yml"), `{"x", "parent", "override": "old", "!rejected"}`)
		writeFile(t, filepath.Join(root, "polkadot.yml"), "tags: {inline, override}\ncomponents: [common]\n")
		writeFile(t, filepath.Join(comp, "tags.yml"), "parent: {child, empty: \"\", value: explicit, rejected, '!rejectedChild'}\n")
		writeFile(t, filepath.Join(comp, "paths.yml"), "x: [{type: env, name: POLKADOT_TEST_X}]\n")
		writeFile(t, filepath.Join(comp, "rules.yml"), out+":\n  dir: dots\n  pat: \\.conf$\n")
		writeFile(t, filepath.Join(comp, "dots", "config_x_child_inline_override_gtp.conf"),
			`{{if .x}}{{.x}}{{end}}|{{if .child}}{{.child}}{{end}}|{{if not .empty}}empty{{end}}|{{.value}}|{{.undefined}}`)

		app, err := NewApp(root, "", nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := app.Prepare(); err != nil {
			t.Fatal(err)
		}
		want := TagMap{
			"x": "x", "parent": "parent", "override": "override", "inline": "inline", "child": "child",
			"empty": "", "value": "explicit", "default": "default", "gtp": "gtp", "dotfiles": root,
		}
		if !reflect.DeepEqual(app.tagMap, want) {
			t.Errorf("tags = %#v, want %#v", app.tagMap, want)
		}
		if err := app.Execute(); err != nil {
			t.Fatal(err)
		}
		content, err := os.ReadFile(out)
		if err != nil {
			t.Fatal(err)
		}
		if string(content) != "x|child|empty|explicit|\n" {
			t.Errorf("output = %q, want %q", content, "x|child|empty|explicit|\n")
		}
	})

	t.Run("rule_without_sources_keeps_existing_file", func(t *testing.T) {
		root := t.TempDir()
		comp := filepath.Join(root, "common")
		os.MkdirAll(filepath.Join(comp, "bash"), 0755)
		os.WriteFile(filepath.Join(comp, "bash", "00_linux.sh"), []byte("linux\n"), 0644)
		gated := filepath.Join(root, "gated")
		missing := filepath.Join(root, "missing")
		written := filepath.Join(root, "written")
		os.WriteFile(gated, []byte("keep gated\n"), 0644)
		os.WriteFile(missing, []byte("keep missing\n"), 0644)
		os.WriteFile(filepath.Join(comp, "rules.yml"), []byte(
			gated+":\n  dir: bash\n  pat: \\.sh$\n"+
				missing+":\n  dir: nonexistent\n  pat: \\.sh$\n"+
				written+":\n  dir: bash\n  pat: ^00_\n"), 0644)
		os.WriteFile(filepath.Join(root, "entry.yml"), []byte("arch:\n"), 0644)

		// The linux tag is not declared, so every *_linux fragment is gated off.
		app := App{
			dotfilesDirPath: root,
			entries:         []PathSpec{{Path: filepath.Join(root, "entry.yml")}},
			components:      []PathSpec{{Path: comp}},
		}
		if err := app.Prepare(); err != nil {
			t.Fatal(err)
		}
		if len(app.dotEntries) != 0 {
			t.Errorf("dotEntries = %v, want none", app.dotEntries)
		}
		if err := app.Execute(); err != nil {
			t.Fatal(err)
		}
		for path, want := range map[string]string{gated: "keep gated\n", missing: "keep missing\n"} {
			if got, _ := os.ReadFile(path); string(got) != want {
				t.Errorf("%s = %q, want %q", path, got, want)
			}
		}
		if _, err := os.Stat(written); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s should not be created, stat err = %v", written, err)
		}
	})

	t.Run("rule_with_sources_is_generated", func(t *testing.T) {
		root := t.TempDir()
		comp := filepath.Join(root, "common")
		os.MkdirAll(filepath.Join(comp, "bash"), 0755)
		os.WriteFile(filepath.Join(comp, "bash", "00_linux.sh"), []byte("linux\n"), 0644)
		out := filepath.Join(root, "out")
		os.WriteFile(filepath.Join(comp, "rules.yml"), []byte(out+":\n  dir: bash\n  pat: \\.sh$\n"), 0644)
		os.WriteFile(filepath.Join(root, "entry.yml"), []byte("linux:\n"), 0644)

		app := App{
			dotfilesDirPath: root,
			entries:         []PathSpec{{Path: filepath.Join(root, "entry.yml")}},
			components:      []PathSpec{{Path: comp}},
		}
		if err := app.Prepare(); err != nil {
			t.Fatal(err)
		}
		if err := app.Execute(); err != nil {
			t.Fatal(err)
		}
		if got, _ := os.ReadFile(out); string(got) != "linux\n" {
			t.Errorf("out = %q, want %q", got, "linux\n")
		}
	})
}

func TestCheckComponents(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "entry.yml")
	os.WriteFile(file, []byte("linux:\n"), 0644)
	missing := filepath.Join(dir, "nope")

	for _, c := range []struct {
		name       string
		components []PathSpec
		wantPaths  []string
		wantErr    string
	}{
		{"ok", []PathSpec{{Path: dir}}, []string{dir}, ""},
		{"none", nil, []string{}, ""},
		{"file", []PathSpec{{Path: dir}, {Path: file}}, nil, "component dir " + file + ": not a directory"},
		{"missing", []PathSpec{{Path: missing}}, nil, "component dir " + missing + ": not found"},
		{"optional_missing_is_skipped", []PathSpec{{Path: dir}, {Path: missing, Optional: true}}, []string{dir}, ""},
		{"optional_existing_is_used", []PathSpec{{Path: dir, Optional: true}}, []string{dir}, ""},
		{"optional_file_is_still_error", []PathSpec{{Path: file, Optional: true}}, nil, "component dir " + file + ": not a directory"},
	} {
		t.Run(c.name, func(t *testing.T) {
			app := App{components: c.components}
			err := app.CheckComponents()
			if c.wantErr != "" {
				if err == nil || err.Error() != c.wantErr {
					t.Errorf("err = %v, want %q", err, c.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if !reflect.DeepEqual(app.polkaDirPaths, c.wantPaths) {
				t.Errorf("polkaDirPaths = %v, want %v", app.polkaDirPaths, c.wantPaths)
			}
		})
	}
}

// TestHelperVersion is not a test: it is the version command run by
// TestVersions through the test binary. The arguments after "--" are
// `<exit code> <sleep> <output...>`; each run appends a line to
// POLKADOT_HELPER_LOG.
func TestHelperVersion(t *testing.T) {
	if os.Getenv("POLKADOT_HELPER_VERSION") != "1" {
		t.Skip("helper process")
	}
	args := flagArgs()
	if log := os.Getenv("POLKADOT_HELPER_LOG"); log != "" {
		f, _ := os.OpenFile(log, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
		fmt.Fprintln(f, strings.Join(args, " "))
		f.Close()
	}
	code, _ := strconv.Atoi(args[0])
	d, _ := time.ParseDuration(args[1])
	time.Sleep(d)
	output := strings.Join(args[2:], " ")
	if output == "$LC_ALL" {
		output = "locale " + os.Getenv("LC_ALL")
	}
	fmt.Println(output)
	os.Exit(code)
}

func TestVersionParsing(t *testing.T) {
	for _, tc := range []struct {
		a, b string
		want int
	}{
		{"3.2", "3.2.0", 0},
		{"3.10", "3.9", 1},
		{"2.43.0", "2.5", 1},
		{"1", "1.0.1", -1},
	} {
		a, errA := parseVersion(tc.a)
		b, errB := parseVersion(tc.b)
		if errA != nil || errB != nil {
			t.Fatalf("parse %q, %q: %v, %v", tc.a, tc.b, errA, errB)
		}
		if got := compareVersions(a, b); got != tc.want {
			t.Errorf("compare %q %q = %d, want %d", tc.a, tc.b, got, tc.want)
		}
	}
	for _, s := range []string{"", "3.", "3.x", "v3", "3.3a", "-1", "+1"} {
		if _, err := parseVersion(s); err == nil {
			t.Errorf("parseVersion(%q): expected error", s)
		}
	}

	for _, tc := range []struct {
		pattern, output, want string
	}{
		{"", "tmux 3.4\n", "3.4"},
		{"", "git version 2.43.0\n", "2.43.0"},
		{"", "GNU bash, version 5.2.21(1)-release (x86_64-pc-linux-gnu)\n", "5.2.21"},
		{"", "zsh 5.9 (x86_64-pc-linux-gnu)\n", "5.9"},
		{"", "NVIM v0.9.5\nBuild type: Release\n", "0.9.5"},
		{`tmux (\S+)`, "tmux 3.3a\n", "3.3a"},
		{`tmux (\d+(?:\.\d+)*)`, "tmux 3.3a\n", "3.3"},
		{`\d+`, "foo 12\n", "12"},
		{`(?m)^Version: (.+)$`, "Name: x\nVersion: 1.2-beta\n", "1.2-beta"},
	} {
		pattern := defaultVersionPattern
		if tc.pattern != "" {
			pattern = regexp.MustCompile(tc.pattern)
		}
		got, err := extractVersion(pattern, tc.output)
		if err != nil || got != tc.want {
			t.Errorf("extractVersion(%q, %q) = %q, %v, want %q", tc.pattern, tc.output, got, err, tc.want)
		}
	}
	if _, err := extractVersion(defaultVersionPattern, "no version here\n"); err == nil {
		t.Error("expected error without a version in the output")
	}
}

func TestVersions(t *testing.T) {
	t.Setenv("POLKADOT_HELPER_VERSION", "1")
	helper := func(code int, sleep string, output ...string) []string {
		return append([]string{os.Args[0], "-test.run=^TestHelperVersion$", "--", strconv.Itoa(code), sleep}, output...)
	}
	collect := func(t *testing.T, specs map[string]VersionSpec, noExec bool) (TagMap, error) {
		t.Helper()
		probes, err := compileVersionProbes(specs)
		if err != nil {
			t.Fatal(err)
		}
		app := App{versionProbes: probes, noExec: noExec}
		return app.CollectVersions()
	}

	t.Run("sets_tags_in_range_and_runs_each_command_once", func(t *testing.T) {
		log := filepath.Join(t.TempDir(), "log")
		t.Setenv("POLKADOT_HELPER_LOG", log)
		tmux := helper(0, "0s", "tmux", "3.4")
		tags, err := collect(t, map[string]VersionSpec{
			"tmuxversion": {Command: tmux},
			"tmux32":      {Command: tmux, AtLeast: "3.2"},
			"tmux35":      {Command: tmux, AtLeast: "3.5"},
			"tmux3":       {Command: tmux, AtLeast: "3", Below: "4"},
			"tmuxold":     {Command: tmux, Below: "3.4"},
			"tmuxname":    {Command: tmux, Pattern: `^(\w+)`},
		}, false)
		if err != nil {
			t.Fatal(err)
		}
		want := TagMap{"tmuxversion": "3.4", "tmux32": "3.4", "tmux3": "3.4", "tmuxname": "tmux"}
		if !reflect.DeepEqual(tags, want) {
			t.Errorf("tags = %v, want %v", tags, want)
		}
		if runs, _ := os.ReadFile(log); strings.Count(string(runs), "\n") != 1 {
			t.Errorf("command ran %d times, want once", strings.Count(string(runs), "\n"))
		}
	})

	t.Run("runs_with_c_locale", func(t *testing.T) {
		t.Setenv("LC_ALL", "ja_JP.UTF-8")
		tags, err := collect(t, map[string]VersionSpec{"loc": {Command: helper(0, "0s", "$LC_ALL"), Pattern: `locale (\S+)`}}, false)
		if err != nil || tags["loc"] != "C" {
			t.Errorf("tags = %v, err = %v, want LC_ALL=C", tags, err)
		}
	})

	t.Run("missing_command_sets_no_tag", func(t *testing.T) {
		tags, err := collect(t, map[string]VersionSpec{"x": {Command: []string{"polkadot-no-such-command", "-V"}}}, false)
		if err != nil || len(tags) != 0 {
			t.Errorf("tags = %v, err = %v, want none", tags, err)
		}
	})

	t.Run("no_exec_requires_dry_run", func(t *testing.T) {
		log := filepath.Join(t.TempDir(), "log")
		t.Setenv("POLKADOT_HELPER_LOG", log)
		root := t.TempDir()
		config, _ := yaml.Marshal(map[string]any{
			"entries":  []string{},
			"versions": map[string]any{"tool": map[string]any{"command": helper(0, "0s", "1.0")}},
		})
		writeFile(t, filepath.Join(root, "polkadot.yml"), string(config))
		app, err := NewApp(root, "", nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		app.noExec = true
		if err := app.Prepare(); err == nil || !strings.Contains(err.Error(), "-no-exec requires -n") {
			t.Errorf("err = %v, want -no-exec requires -n", err)
		}
		app.dryRun = true
		if err := app.Prepare(); err != nil {
			t.Fatal(err)
		}
		if _, ok := app.tagMap["tool"]; ok {
			t.Error("the version tag was set with -no-exec")
		}
		if _, err := os.Stat(log); !errors.Is(err, fs.ErrNotExist) {
			t.Error("the command ran with -no-exec")
		}
	})

	t.Run("no_exec_runs_nothing", func(t *testing.T) {
		log := filepath.Join(t.TempDir(), "log")
		t.Setenv("POLKADOT_HELPER_LOG", log)
		tags, err := collect(t, map[string]VersionSpec{"x": {Command: helper(0, "0s", "1.0")}}, true)
		if err != nil || len(tags) != 0 {
			t.Errorf("tags = %v, err = %v, want none", tags, err)
		}
		if _, err := os.Stat(log); !errors.Is(err, fs.ErrNotExist) {
			t.Error("the command ran with -no-exec")
		}
	})

	for _, tc := range []struct {
		name string
		spec VersionSpec
		msg  string
	}{
		{"failing_command", VersionSpec{Command: helper(3, "0s", "broken")}, "broken"},
		{"timeout", VersionSpec{Command: helper(0, "10s", "1.0"), Timeout: "200ms"}, "timed out"},
		{"no_version", VersionSpec{Command: helper(0, "0s", "unknown")}, "no version"},
		{"range_on_non_numeric", VersionSpec{Command: helper(0, "0s", "tmux 3.3a"), Pattern: `tmux (\S+)`, AtLeast: "3"}, "3.3a"},
	} {
		t.Run(tc.name+"_is_error", func(t *testing.T) {
			_, err := collect(t, map[string]VersionSpec{"x": tc.spec}, false)
			if err == nil || !strings.Contains(err.Error(), tc.msg) {
				t.Errorf("err = %v, want one mentioning %q", err, tc.msg)
			}
		})
		t.Run(tc.name+"_is_skipped_if_optional", func(t *testing.T) {
			spec := tc.spec
			spec.Optional = true
			tags, err := collect(t, map[string]VersionSpec{"x": spec}, false)
			if err != nil || len(tags) != 0 {
				t.Errorf("tags = %v, err = %v, want none", tags, err)
			}
		})
	}

	for _, tc := range []struct {
		name string
		yml  string
	}{
		{"dotted_tag", "versions: {tmux.version: {command: [tmux, -V]}}\n"},
		{"underscored_tag", "versions: {tmux_32: {command: [tmux, -V]}}\n"},
		{"missing_command", "versions: {tmux: {at_least: '3.2'}}\n"},
		{"string_command", "versions: {tmux: {command: tmux -V}}\n"},
		{"invalid_pattern", "versions: {tmux: {command: [tmux, -V], pattern: '('}}\n"},
		{"invalid_at_least", "versions: {tmux: {command: [tmux, -V], at_least: 3.x}}\n"},
		{"invalid_timeout", "versions: {tmux: {command: [tmux, -V], timeout: 5}}\n"},
		{"unknown_field", "versions: {tmux: {command: [tmux, -V], min: '3.2'}}\n"},
	} {
		t.Run("rejects_"+tc.name, func(t *testing.T) {
			root := t.TempDir()
			writeFile(t, filepath.Join(root, "polkadot.yml"), tc.yml)
			if _, err := NewApp(root, "", nil, nil); err == nil {
				t.Errorf("expected error for %q", tc.yml)
			}
		})
	}

	t.Run("pipeline", func(t *testing.T) {
		root := t.TempDir()
		// A relative command path is resolved against the directory of polkadot.yml.
		if err := os.MkdirAll(filepath.Join(root, "bin"), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(os.Args[0], filepath.Join(root, "bin", "probe")); err != nil {
			t.Skip(err)
		}
		probe := append([]string{"./bin/probe"}, helper(0, "0s", "tool 2.5.1")[1:]...)
		comp := filepath.Join(root, "common")
		out := filepath.Join(root, "out.conf")
		writeFile(t, filepath.Join(root, "entry.yml"), "{'!tool3'}\n")
		config, _ := yaml.Marshal(map[string]any{
			"components": []string{"common"},
			"versions": map[string]any{
				"tool":   map[string]any{"command": probe},
				"tool2":  map[string]any{"command": probe, "at_least": "2"},
				"tool3":  map[string]any{"command": probe, "at_least": "2.5"},
				"tool26": map[string]any{"command": probe, "at_least": "2.6"},
			},
		})
		writeFile(t, filepath.Join(root, "polkadot.yml"), string(config))
		writeFile(t, filepath.Join(comp, "paths.yml"), "tool: [{type: env, name: HOME}]\n")
		writeFile(t, filepath.Join(comp, "rules.yml"), out+":\n  dir: dots\n  pat: \\.conf$\n")
		writeFile(t, filepath.Join(comp, "dots", "a_tool2_gtp.conf"), "tool {{.tool}}{{if .tool26}} new{{end}}\n")
		writeFile(t, filepath.Join(comp, "dots", "b_tool3.conf"), "rejected\n")

		app, err := NewApp(root, "", nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := app.Prepare(); err != nil {
			t.Fatal(err)
		}
		if err := app.Execute(); err != nil {
			t.Fatal(err)
		}
		// versions override paths.yml, and an entry can still reject a version tag.
		content, _ := os.ReadFile(out)
		if string(content) != "tool 2.5.1\n" {
			t.Errorf("output = %q, want %q", content, "tool 2.5.1\n")
		}
	})
}

func TestCheckCommands(t *testing.T) {
	t.Setenv("POLKADOT_HELPER_CHECK", "1")
	check := []string{os.Args[0], "-test.run=^TestHelperCheck$", "--"}
	// setup writes dotfiles whose rule for out has a check_command that fails
	// on "bad" content, and a polkadot.yml with the given check_commands line.
	setup := func(t *testing.T, checkCommands string) (root string, out string) {
		t.Helper()
		root = t.TempDir()
		out = filepath.Join(root, "out.conf")
		comp := filepath.Join(root, "common")
		writeFile(t, filepath.Join(root, "polkadot.yml"), "entries: []\ncomponents: [common]\n"+checkCommands)
		rules, _ := yaml.Marshal(map[string]any{
			out: map[string]any{"dir": "dots", "pat": `\.conf$`, "check_command": check},
		})
		writeFile(t, filepath.Join(comp, "rules.yml"), string(rules))
		writeFile(t, filepath.Join(comp, "dots", "a.conf"), "bad\n")
		writeFile(t, out, "keep\n")
		return root, out
	}
	run := func(t *testing.T, root string, dryRun bool) error {
		t.Helper()
		app, err := NewApp(root, "", nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		app.dryRun = dryRun
		if err := app.Prepare(); err != nil || dryRun {
			return err
		}
		return app.Execute()
	}
	content := func(t *testing.T, path string) string {
		t.Helper()
		b, _ := os.ReadFile(path)
		return string(b)
	}

	t.Run("unset_refuses_a_real_run", func(t *testing.T) {
		root, out := setup(t, "")
		err := run(t, root, false)
		if err == nil || !strings.Contains(err.Error(), "check_commands") || !strings.Contains(err.Error(), out) {
			t.Errorf("err = %v, want one naming %s and check_commands", err, out)
		}
		if got := content(t, out); got != "keep\n" {
			t.Errorf("out = %q, want it untouched", got)
		}
	})

	t.Run("unset_allows_a_dry_run", func(t *testing.T) {
		root, out := setup(t, "")
		if err := run(t, root, true); err != nil {
			t.Fatal(err)
		}
		if got := content(t, out); got != "keep\n" {
			t.Errorf("out = %q, want it untouched", got)
		}
	})

	t.Run("true_runs_the_check", func(t *testing.T) {
		root, out := setup(t, "check_commands: true\n")
		if err := run(t, root, false); err == nil || !strings.Contains(err.Error(), "bad content") {
			t.Errorf("err = %v, want the check to fail", err)
		}
		if got := content(t, out); got != "keep\n" {
			t.Errorf("out = %q, want it untouched", got)
		}
	})

	t.Run("false_skips_the_check", func(t *testing.T) {
		root, out := setup(t, "check_commands: false\n")
		if err := run(t, root, false); err != nil {
			t.Fatal(err)
		}
		if got := content(t, out); got != "bad\n" {
			t.Errorf("out = %q, want it written without the check", got)
		}
	})
}
