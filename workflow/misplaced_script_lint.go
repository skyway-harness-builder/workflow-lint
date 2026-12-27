package workflow

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

// Both checks find a bash_file script that ended up in the wrong workflow.
const (
	codeUnknownOutputRead = "SKY-WF-121"
	codeSharedScript      = "SKY-WF-122"
)

// sharedScriptRe is the line that says a script is copied on purpose.
var sharedScriptRe = regexp.MustCompile(`(?m)^[ \t]*# sky-lint: shared[ \t\r]*$`)

// lintScriptOutputReads flags a bash_file script that reads SKY_OUTPUT_<ID>
// when no node of the workflow maps to <ID> (SKY-WF-121). skyway sets one such
// variable per node (runner outputsAsEnv) and, inside a loop, SKY_OUTPUT__LOOP.
// A caller that puts the script into bash and drops bash_file gets no finding.
func lintScriptOutputReads(wf *Workflow, wfPath string) []Diagnostic {
	set := map[string]bool{}
	for i := range wf.Nodes {
		n := &wf.Nodes[i]
		set["SKY_OUTPUT_"+strings.ToUpper(strings.ReplaceAll(n.ID, "-", "_"))] = true
		if n.Loop != nil {
			set["SKY_OUTPUT__LOOP"] = true
		}
	}

	wfDir := filepath.Dir(wfPath)
	var diags []Diagnostic
	for i := range wf.Nodes {
		n := &wf.Nodes[i]
		if n.BashFile == "" {
			continue
		}
		script, ok := resolveBashScript(n, wfDir)
		if !ok {
			continue
		}
		for _, name := range outputReads(script) {
			if set[name] {
				continue
			}
			diags = append(diags, Diagnostic{
				Code: codeUnknownOutputRead,
				Message: fmt.Sprintf("node %q: bash_file %q reads %s, but no node of this workflow sets it; the script may belong to another workflow",
					n.ID, n.BashFile, name),
			})
		}
	}
	return diags
}

// outputReads returns the SKY_OUTPUT_ variables that script expands and never
// assigns itself, each once, in the order of their first read. Comments and
// single-quoted text hold no expansion. A script that does not parse gives
// none: SKY-WF-101 reports it.
func outputReads(script string) []string {
	file, err := parseBash(script, "")
	if err != nil {
		return nil
	}
	var reads []string
	assigned := map[string]bool{}
	syntax.Walk(file, func(node syntax.Node) bool {
		switch x := node.(type) {
		case *syntax.ParamExp:
			// Names is ${!prefix*}, which lists names and reads no value.
			if x.Param == nil || x.Names != 0 {
				break
			}
			name := x.Param.Value
			if suffix, ok := strings.CutPrefix(name, "SKY_OUTPUT_"); !ok || suffix == "" {
				break
			}
			if x.Exp != nil && (x.Exp.Op == syntax.AssignUnset || x.Exp.Op == syntax.AssignUnsetOrNull) {
				assigned[name] = true
			}
			if !slices.Contains(reads, name) {
				reads = append(reads, name)
			}
		case *syntax.Assign:
			if !x.Naked && x.Name != nil {
				assigned[x.Name.Value] = true
			}
		case *syntax.WordIter:
			assigned[x.Name.Value] = true
		case *syntax.CallExpr:
			for _, name := range builtinAssigns(x.Args) {
				assigned[name] = true
			}
		}
		return true
	})
	return slices.DeleteFunc(reads, func(name string) bool { return assigned[name] })
}

// builtinAssigns returns the words of a command that may name a variable it
// assigns: any argument of read, mapfile, readarray and getopts, and the one
// after printf -v.
func builtinAssigns(args []*syntax.Word) []string {
	if len(args) == 0 {
		return nil
	}
	switch args[0].Lit() {
	case "read", "mapfile", "readarray", "getopts":
		names := make([]string, 0, len(args)-1)
		for _, a := range args[1:] {
			names = append(names, a.Lit())
		}
		return names
	case "printf":
		if len(args) > 2 && args[1].Lit() == "-v" {
			return []string{args[2].Lit()}
		}
	}
	return nil
}

// scriptUse is one bash_file script as one workflow refers to it.
type scriptUse struct {
	workflow string // the .sky path as given
	script   string // the script path as the workflow reaches it
	resolved string // the script path with symlinks resolved
}

// LintSharedScripts warns when different .sky files of one lint run have
// bash_file scripts that are different files with identical content
// (SKY-WF-122), once per content. A "# sky-lint: shared" line silences it.
// Files it cannot read or parse are left to Lint.
func LintSharedScripts(paths []string) []Diagnostic {
	seen := map[string]bool{}
	byContent := map[string][]scriptUse{}
	for _, path := range slices.Sorted(slices.Values(paths)) {
		sky := resolvedPath(path)
		if seen[sky] {
			continue
		}
		seen[sky] = true
		raw, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		wf, err := Parse(bytes.NewReader(raw))
		if err != nil {
			continue
		}
		used := map[string]bool{} // two nodes may run the same file
		for i := range wf.Nodes {
			script := wf.Nodes[i].BashFile
			if script == "" {
				continue
			}
			if !filepath.IsAbs(script) {
				script = filepath.Join(filepath.Dir(path), script)
			}
			resolved := resolvedPath(script)
			if used[resolved] {
				continue
			}
			used[resolved] = true
			content, err := os.ReadFile(script)
			if err != nil || sharedScriptRe.Match(content) {
				continue
			}
			byContent[string(content)] = append(byContent[string(content)], scriptUse{path, script, resolved})
		}
	}

	var diags []Diagnostic
	for _, uses := range byContent {
		// With two workflows and two files among the uses, at least one pair
		// differs in both.
		first := uses[0]
		if !slices.ContainsFunc(uses, func(u scriptUse) bool { return u.workflow != first.workflow }) ||
			!slices.ContainsFunc(uses, func(u scriptUse) bool { return u.resolved != first.resolved }) {
			continue
		}
		names := make([]string, len(uses))
		for i, u := range uses {
			names[i] = fmt.Sprintf("%s (%s)", u.script, u.workflow)
		}
		diags = append(diags, Diagnostic{
			File:     first.workflow,
			Code:     codeSharedScript,
			Severity: "warning",
			Message: fmt.Sprintf("identical bash_file scripts in different workflows: %s; one may be in the wrong workflow. If the copy is on purpose, add the line \"# sky-lint: shared\" to the script",
				strings.Join(names, ", ")),
		})
	}
	slices.SortFunc(diags, func(a, b Diagnostic) int { return strings.Compare(a.Message, b.Message) })
	return diags
}

// resolvedPath is path made absolute with symlinks resolved, or path itself
// where that fails.
func resolvedPath(path string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		return path
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return abs
	}
	return resolved
}
