// sky-workflow-lint lints .sky workflow files and reports diagnostics as text,
// JSON, or SARIF. It is the standalone public analogue of the sky lint command.
//
// Usage:
//
//	sky-workflow-lint [--format text|json|sarif] [--repo-root <path>] <file|glob>...
//
// Exit codes:
//
//	0  no diagnostics found
//	1  one or more diagnostics found
//	2  tool error (unreadable file, bad flag, etc.)
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/skyway-harness-builder/workflow-lint/lintfmt"
	"github.com/skyway-harness-builder/workflow-lint/workflow"
)

// version is set at build time via -ldflags "-X main.version=<tag>".
var version = "dev"

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	fs := flag.NewFlagSet("sky-workflow-lint", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	format := fs.String("format", "text", "output format: text, json, or sarif")
	repoRoot := fs.String("repo-root", "", "repo root for SARIF URI normalisation (optional)")

	if err := fs.Parse(args); err != nil {
		return 2
	}

	switch *format {
	case "text", "json", "sarif":
	default:
		fmt.Fprintf(os.Stderr, "sky-workflow-lint: unknown format %q (want text, json, or sarif)\n", *format)
		return 2
	}

	patterns := fs.Args()
	if len(patterns) == 0 {
		fmt.Fprintln(os.Stderr, "sky-workflow-lint: no files specified")
		fs.Usage()
		return 2
	}

	// Expand globs and collect unique paths.
	files, toolErr := expandPatterns(patterns)
	if toolErr != nil {
		fmt.Fprintf(os.Stderr, "sky-workflow-lint: %v\n", toolErr)
		return 2
	}
	if len(files) == 0 {
		fmt.Fprintln(os.Stderr, "sky-workflow-lint: no files matched the given patterns")
		return 2
	}

	// Lint all files. Collect all diagnostics before emitting anything so that
	// --format json emits a single flat array (not one array per file).
	var found []workflow.Diagnostic
	hasToolErr := false

	for _, f := range files {
		raw, err := workflow.Lint(f)
		if err != nil {
			fmt.Fprintf(os.Stderr, "sky-workflow-lint: %s: %v\n", f, err)
			hasToolErr = true
			continue
		}
		found = append(found, raw...)
	}
	found = append(found, workflow.LintSharedScripts(files)...)

	var diags []lintfmt.LintDiagnostic
	for _, d := range found {
		diags = append(diags, lintfmt.LintDiagnostic{
			File:     d.File,
			Line:     d.Line,
			Message:  d.Message,
			Rule:     d.Code,
			Severity: d.Severity,
		})
	}

	switch *format {
	case "text":
		for _, d := range diags {
			if d.Line > 0 {
				fmt.Printf("%s:%d: [%s] %s\n", d.File, d.Line, d.Rule, d.Message)
			} else {
				fmt.Printf("%s: [%s] %s\n", d.File, d.Rule, d.Message)
			}
		}
	case "json":
		// Always emit a single flat array. This is the primary reason this tool exists
		// as a standalone binary (binary issue #280).
		out := diags
		if out == nil {
			out = []lintfmt.LintDiagnostic{}
		}
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(out); err != nil {
			fmt.Fprintf(os.Stderr, "sky-workflow-lint: encode json: %v\n", err)
			return 2
		}
	case "sarif":
		log := lintfmt.LintSARIF(diags, *repoRoot)
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(log); err != nil {
			fmt.Fprintf(os.Stderr, "sky-workflow-lint: encode sarif: %v\n", err)
			return 2
		}
	}

	if hasToolErr {
		return 2
	}
	// Only blocking diagnostics flip the exit code; "warning" and "info"
	// severity findings (e.g. SKY-WF-101, SKY-WF-111..114) are advisory and exit 0.
	for _, d := range diags {
		if d.Severity != "warning" && d.Severity != "info" {
			return 1
		}
	}
	return 0
}

// expandPatterns expands each pattern. Patterns containing "**" are handled
// via walkDoublestar; all others use filepath.Glob. Patterns without glob
// metacharacters that don't match an existing file are returned as a tool error.
func expandPatterns(patterns []string) ([]string, error) {
	seen := map[string]bool{}
	var files []string

	for _, p := range patterns {
		var (
			matches []string
			err     error
		)
		if strings.Contains(p, "**") {
			matches, err = walkDoublestar(p)
		} else if err = checkSegments(strings.Split(filepath.ToSlash(p), "/")); err == nil {
			matches, err = filepath.Glob(p)
		}
		if err != nil {
			return nil, fmt.Errorf("invalid glob %q: %w", p, err)
		}
		if len(matches) == 0 {
			// If the pattern contains no glob metacharacters it was a literal
			// filename; treat as a tool error.
			if !containsGlob(p) {
				return nil, fmt.Errorf("%s: no such file", p)
			}
			// A glob that matches nothing is silently skipped.
			continue
		}
		for _, m := range matches {
			if !seen[m] {
				seen[m] = true
				files = append(files, m)
			}
		}
	}
	return files, nil
}

// checkSegments reports a malformed pattern segment. path.Match reads a bad
// pattern to its end; filepath.Match and filepath.Glob can stop at a mismatch.
func checkSegments(segs []string) error {
	for _, s := range segs {
		if _, err := path.Match(filepath.ToSlash(s), ""); err != nil {
			return err
		}
	}
	return nil
}

// walkDoublestar expands a pattern containing "**". A "**" that is a whole path
// segment matches zero or more directories, anywhere in the pattern and any
// number of times, and the other segments follow filepath.Match, except that a
// ".." after a glob never matches. Inside a longer segment ("**.sky", "a**") it
// is not a doublestar: a pattern with no whole "**" segment walks the text before
// the first "**" and matches base names against the text after the last one.
func walkDoublestar(pattern string) ([]string, error) {
	// prefix is the walk root, want is what paths below it must match.
	var prefix string
	var want []string
	segs := strings.Split(filepath.ToSlash(pattern), "/")
	if slices.Contains(segs, "**") {
		// A backslash left after ToSlash is an escape, so filepath.Match reads it.
		meta := slices.IndexFunc(segs, func(s string) bool {
			return containsGlob(s) || strings.Contains(s, `\`)
		})
		prefix = strings.Join(segs[:meta], "/")
		if meta > 0 {
			prefix += "/"
		}
		want = slices.DeleteFunc(slices.Clone(segs[meta:]), func(s string) bool { return s == "" || s == "." })
	} else {
		prefix = pattern[:strings.Index(pattern, "**")]
		tail := pattern[strings.LastIndex(pattern, "**")+2:]
		tail = strings.TrimPrefix(tail, "/")
		tail = strings.TrimPrefix(tail, string(filepath.Separator))
		want = []string{"**"}
		if tail != "" {
			want = append(want, tail)
		}
	}
	// want is checked too because the tail above may cut a segment.
	if err := checkSegments(slices.Concat(segs, want)); err != nil {
		return nil, err
	}

	root := filepath.Clean(prefix)
	var matches []string
	err := filepath.WalkDir(root, func(file string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil || d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(root, file)
		if err != nil {
			return err
		}
		if rel == "." {
			rel = d.Name() // the root is itself a file
		}
		if matchSegments(want, strings.Split(filepath.ToSlash(rel), "/")) {
			matches = append(matches, file)
		}
		return nil
	})
	return matches, err
}

// matchSegments reports whether the path segments in name match pat, where a
// "**" element of pat stands for any number of segments, none included. A final
// "**" takes at least the file name, so "a/*/**" does not list the file a/b.
func matchSegments(pat, name []string) bool {
	p, n := 0, 0
	star, resume := -1, 0 // the last "**" in pat, and where in name it ends
	for n < len(name) {
		if p < len(pat) && pat[p] == "**" {
			star, resume = p, n
			p++
			continue
		}
		if p < len(pat) {
			// The error is always nil: walkDoublestar validated pat.
			if ok, _ := filepath.Match(pat[p], name[n]); ok {
				p++
				n++
				continue
			}
		}
		if star < 0 {
			return false
		}
		resume++
		p, n = star+1, resume
	}
	return p == len(pat)
}

func containsGlob(s string) bool {
	for _, c := range s {
		if c == '*' || c == '?' || c == '[' {
			return true
		}
	}
	return false
}
