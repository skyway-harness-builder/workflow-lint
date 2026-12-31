package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestExpandPatterns_doublestar(t *testing.T) {
	// Build a temp tree: root/a/b/c/one.sky  root/a/two.sky  root/a/b/ignore.txt
	tmp := t.TempDir()
	mkfile := func(rel string) {
		full := filepath.Join(tmp, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mkfile("a/b/c/one.sky")
	mkfile("a/two.sky")
	mkfile("a/b/ignore.txt")

	// Run from within tmp so relative paths work.
	orig, _ := os.Getwd()
	t.Cleanup(func() { os.Chdir(orig) }) //nolint:errcheck
	if err := os.Chdir(tmp); err != nil {
		t.Fatal(err)
	}

	files, err := expandPatterns([]string{"**/*.sky"})
	if err != nil {
		t.Fatalf("expandPatterns: %v", err)
	}

	want := []string{
		filepath.Join("a", "b", "c", "one.sky"),
		filepath.Join("a", "two.sky"),
	}
	slices.Sort(files)
	slices.Sort(want)

	if len(files) != len(want) {
		t.Fatalf("got %v, want %v", files, want)
	}
	for i := range want {
		if files[i] != want[i] {
			t.Errorf("files[%d] = %q, want %q", i, files[i], want[i])
		}
	}
}

func TestExpandPatterns_doublestar_withPrefix(t *testing.T) {
	tmp := t.TempDir()
	mkfile := func(rel string) {
		full := filepath.Join(tmp, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mkfile("meta/audit/workflows/foo/workflow.sky")
	mkfile("meta/authoring/workflows/bar/workflow.sky")
	mkfile("other/workflow.sky") // outside meta — should not match

	orig, _ := os.Getwd()
	t.Cleanup(func() { os.Chdir(orig) }) //nolint:errcheck
	if err := os.Chdir(tmp); err != nil {
		t.Fatal(err)
	}

	files, err := expandPatterns([]string{"meta/**/*.sky"})
	if err != nil {
		t.Fatalf("expandPatterns: %v", err)
	}

	for _, f := range files {
		if filepath.Dir(filepath.Dir(f)) == "other" {
			t.Errorf("unexpected match outside prefix: %s", f)
		}
	}
	if len(files) != 2 {
		t.Fatalf("got %d files, want 2: %v", len(files), files)
	}
}

// chdirTree creates the files under a temp dir, makes it the working directory,
// and returns it.
func chdirTree(t *testing.T, files ...string) string {
	t.Helper()
	tmp := t.TempDir()
	for _, rel := range files {
		full := filepath.Join(tmp, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(tmp)
	return tmp
}

type expandCase struct {
	patterns []string
	want     []string // slash-separated, sorted
}

func checkExpand(t *testing.T, cases []expandCase) {
	t.Helper()
	for _, c := range cases {
		t.Run(strings.Join(c.patterns, " "), func(t *testing.T) {
			files, err := expandPatterns(c.patterns)
			if err != nil {
				t.Fatalf("expandPatterns: %v", err)
			}
			var got []string
			for _, f := range files {
				got = append(got, filepath.ToSlash(f))
			}
			slices.Sort(got)
			if !slices.Equal(got, c.want) {
				t.Errorf("got %q, want %q", got, c.want)
			}
		})
	}
}

// The shapes of workflow-lint#46.
func TestExpandPatterns_doublestarAnyPosition(t *testing.T) {
	chdirTree(t,
		"workflows/root.sky",
		"a/b/workflows/deep.sky",
		"a/b/workflows/sub/below.sky",
		"repos/stray.sky",
		"repos/r1/one.sky",
		"repos/r1/x/y/two.sky",
		"c/top.sky",
		"c/y/zero.sky",
		"c/d/e/y/far.sky",
		"c/d/y/z/below.sky",
	)
	checkExpand(t, []expandCase{
		{[]string{"**/workflows/*.sky"}, []string{"a/b/workflows/deep.sky", "workflows/root.sky"}},
		{[]string{"repos/*/**/*.sky"}, []string{"repos/r1/one.sky", "repos/r1/x/y/two.sky"}},
		{[]string{"c/**/y/*.sky"}, []string{"c/d/e/y/far.sky", "c/y/zero.sky"}},
		{[]string{"c/**/nope/**/*.sky"}, nil},
		{[]string{"**/b/**/sub/*.sky"}, []string{"a/b/workflows/sub/below.sky"}},
		{[]string{"c/**/d/**/y/**/*.sky"}, []string{"c/d/e/y/far.sky", "c/d/y/z/below.sky"}},
		{[]string{"c/**/**/top.sky"}, []string{"c/top.sky"}},
		{[]string{"c/**/y/**"}, []string{"c/d/e/y/far.sky", "c/d/y/z/below.sky", "c/y/zero.sky"}},
	})
}

// Shapes that already worked, and "**" inside a longer segment.
func TestExpandPatterns_unchanged(t *testing.T) {
	tmp := chdirTree(t,
		"top.sky",
		".sky/w.sky",
		".sky/n/deep.sky",
		"dir/a.sky",
		"dir/sub/b.txt",
		"a/x.sky",
		"a/.sky",
	)
	abs := filepath.ToSlash(tmp)
	all := []string{".sky/n/deep.sky", ".sky/w.sky", "a/.sky", "a/x.sky", "dir/a.sky", "top.sky"}
	under := []string{"dir/a.sky", "dir/sub/b.txt"}
	checkExpand(t, []expandCase{
		{[]string{"**/*.sky"}, all},
		{[]string{"./**/*.sky"}, all},
		{[]string{"**//*.sky"}, all},
		{[]string{".sky/**/*.sky"}, []string{".sky/n/deep.sky", ".sky/w.sky"}},
		{[]string{"dir/**"}, under},
		{[]string{"dir/**/"}, under},
		{[]string{abs + "/dir/**/*.sky"}, []string{abs + "/dir/a.sky"}},
		{[]string{"dir/*.sky"}, []string{"dir/a.sky"}},
		{[]string{"top.sky"}, []string{"top.sky"}},
		{[]string{"top.sky/**/*.sky"}, []string{"top.sky"}},
		{[]string{"nope/**/*.sky", "top.sky"}, []string{"top.sky"}},
		{[]string{"dir/*.sky", "dir/**/*.sky"}, []string{"dir/a.sky"}},

		// Not doublestars: the walk root is the text before the first "**" and
		// base names are matched against the text after the last one.
		{[]string{"**.sky"}, []string{"a/.sky"}},
		{[]string{"dir**"}, under},
		{[]string{"a/**.sky"}, []string{"a/.sky"}},
	})
}

func TestExpandPatterns_toolErrors(t *testing.T) {
	chdirTree(t, "a.sky")
	for _, patterns := range [][]string{
		{"missing.sky"},
		{"**/["},
		{"nope/**/[/*.sky"},
		// Malformed past the point where filepath.Match stops reading.
		{"**/a*[", "a.sky"},
		{"**/a*[/*.sky", "a.sky"},
		// A valid segment whose tail, cut after "**", is not.
		{"[**[]", "a.sky"},
		// The same without "**", where filepath.Glob does the matching.
		{"z*[", "a.sky"},
		{"z*[/*.sky", "a.sky"},
		// Only the text before "**" is bad; the cut tail is fine.
		{"[/a**", "a.sky"},
	} {
		if files, err := expandPatterns(patterns); err == nil {
			t.Errorf("expandPatterns(%q) = %q, want an error", patterns, files)
		}
	}
}

// What a segment before or after "**" means.
func TestExpandPatterns_segments(t *testing.T) {
	chdirTree(t,
		"app[1]/b.sky",
		"a-b/c.sky",
		"repos/README.md",
		"repos/r1/x.sky",
	)
	cases := []expandCase{
		{[]string{"app[[]1]/**/*.sky"}, []string{"app[1]/b.sky"}},
		{[]string{"repos/*/**"}, []string{"repos/r1/x.sky"}},
		{[]string{"repos/**/./*.sky"}, []string{"repos/r1/x.sky"}},
	}
	if filepath.Separator != '\\' { // elsewhere a backslash escapes
		cases = append(cases,
			expandCase{[]string{`app\[1]/**/*.sky`}, []string{"app[1]/b.sky"}},
			expandCase{[]string{`a\-b/**/*.sky`}, []string{"a-b/c.sky"}},
		)
	}
	checkExpand(t, cases)
}

// The fixed leading directories are the walk root.
func TestExpandPatterns_walkRoot(t *testing.T) {
	chdirTree(t, "workflows/sub/a.sky", "other/b.sky")
	checkExpand(t, []expandCase{
		{[]string{"workflows/**/*.sky"}, []string{"workflows/sub/a.sky"}},
	})

	// A walk from higher up would not follow this symlink.
	if err := os.Symlink("workflows", "alias"); err != nil {
		t.Skipf("symlink: %v", err)
	}
	checkExpand(t, []expandCase{
		{[]string{"alias/sub/**/*.sky"}, []string{"alias/sub/a.sky"}},
	})
}

// A warning-only finding (SKY-WF-119) leaves the exit code at 0.
func TestRun_promptOutputEnvWarningExitsZero(t *testing.T) {
	file := filepath.Join(t.TempDir(), "workflow.sky")
	src := "⊕meta⊕\nname = \"env\"\n⊕⊕\n\n§scan§\nbash = \"echo hi\"\n§§\n\n§r§\n§§\n\n∆r∆\n$SKY_OUTPUT_SCAN\n∆∆\n"
	if err := os.WriteFile(file, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := os.CreateTemp(t.TempDir(), "stdout")
	if err != nil {
		t.Fatal(err)
	}
	orig := os.Stdout
	os.Stdout = out
	code := run([]string{file})
	os.Stdout = orig
	got, err := os.ReadFile(out.Name())
	if err != nil {
		t.Fatal(err)
	}
	if code != 0 || !strings.Contains(string(got), "SKY-WF-119") {
		t.Errorf("exit = %d, output = %q; want 0 with SKY-WF-119", code, got)
	}
}

// A warning-only finding (SKY-WF-120) leaves the exit code at 0.
func TestRun_shellPlaceholderWarningExitsZero(t *testing.T) {
	file := filepath.Join(t.TempDir(), "workflow.sky")
	src := "⊕meta⊕\nname = \"shell\"\nparams.url.type = \"string\"\n⊕⊕\n\n§fetch§\nbash = \"echo {{url}}\"\n§§\n"
	if err := os.WriteFile(file, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := os.CreateTemp(t.TempDir(), "stdout")
	if err != nil {
		t.Fatal(err)
	}
	orig := os.Stdout
	os.Stdout = out
	code := run([]string{file})
	os.Stdout = orig
	got, err := os.ReadFile(out.Name())
	if err != nil {
		t.Fatal(err)
	}
	if code != 0 || strings.Count(string(got), "SKY-WF-") != 1 || !strings.Contains(string(got), "SKY-WF-120") {
		t.Errorf("exit = %d, output = %q; want 0 with only SKY-WF-120", code, got)
	}
}

// writeTree writes each file of files under dir.
func writeTree(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for rel, content := range files {
		full := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// runStdout runs the CLI and returns its exit code and standard output.
func runStdout(t *testing.T, args ...string) (int, string) {
	t.Helper()
	out, err := os.CreateTemp(t.TempDir(), "stdout")
	if err != nil {
		t.Fatal(err)
	}
	orig := os.Stdout
	os.Stdout = out
	code := run(args)
	os.Stdout = orig
	got, err := os.ReadFile(out.Name())
	if err != nil {
		t.Fatal(err)
	}
	return code, string(got)
}

const oneScriptWorkflow = "⊕meta⊕\nname = \"w\"\n⊕⊕\n\n§check§\nbash_file = \"./check.sh\"\n§§\n"

// SKY-WF-121 is an error.
func TestRun_unknownOutputReadExitsOne(t *testing.T) {
	dir := t.TempDir()
	writeTree(t, dir, map[string]string{
		"workflow.sky": oneScriptWorkflow,
		"check.sh":     "#!/bin/bash\necho \"$SKY_OUTPUT_REVIEW\"\n",
	})
	code, got := runStdout(t, filepath.Join(dir, "workflow.sky"))
	if code != 1 || !strings.Contains(got, "SKY-WF-121") {
		t.Errorf("exit = %d, output = %q; want 1 with SKY-WF-121", code, got)
	}
}

// SKY-WF-122 is a warning, and every output format carries it.
func TestRun_sharedScriptWarns(t *testing.T) {
	dir := t.TempDir()
	writeTree(t, dir, map[string]string{
		"a/workflow.sky": oneScriptWorkflow,
		"a/check.sh":     "#!/bin/bash\necho ok\n",
		"b/workflow.sky": oneScriptWorkflow,
		"b/check.sh":     "#!/bin/bash\necho ok\n",
	})
	for _, format := range []string{"text", "json", "sarif"} {
		code, got := runStdout(t, "--format", format, filepath.Join(dir, "*", "workflow.sky"))
		if code != 0 || !strings.Contains(got, "SKY-WF-122") {
			t.Errorf("%s: exit = %d, output = %q; want 0 with SKY-WF-122", format, code, got)
		}
	}
}

// SKY-WF-123 is an error when the output_format rules the field out, and a
// warning when it only does not name it.
func TestRun_unknownOutputField(t *testing.T) {
	for extra, want := range map[string]int{"": 0, `, "additionalProperties": false`: 1} {
		file := filepath.Join(t.TempDir(), "workflow.sky")
		src := "⊕meta⊕\nname = \"w\"\n⊕⊕\n\n§plan§\noutput_format = {\"type\": \"object\", \"properties\": {\"title\": {}}" + extra +
			"}\n§§\n\n∆plan∆\nplan it\n∆∆\n\n§r§\ndepends_on = [\"plan\"]\n§§\n\n∆r∆\nread $plan.output.titel\n∆∆\n"
		if err := os.WriteFile(file, []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}
		if code, got := runStdout(t, file); code != want || strings.Count(got, "SKY-WF-") != 1 || !strings.Contains(got, "SKY-WF-123") {
			t.Errorf("%q: exit = %d, output = %q; want %d with only SKY-WF-123", extra, code, got, want)
		}
	}
}
