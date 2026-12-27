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

// lintScriptOutputReads flags a bash_file script that reads a SKY_OUTPUT_ name
// that nothing in the workflow sets (SKY-WF-121). skyway sets SKY_OUTPUT_<ID>
// per node (runner outputsAsEnv), SKY_OUTPUT__LOOP inside a loop, and SKY_<KEY>
// per run var (VarsAsEnv), so a param named output_dir gives SKY_OUTPUT_DIR.
// Lint sees only the declared vars. A caller that puts the script into bash and
// drops bash_file gets no finding.
func lintScriptOutputReads(wf *Workflow, wfPath string) []Diagnostic {
	set := map[string]bool{}
	for i := range wf.Nodes {
		n := &wf.Nodes[i]
		set["SKY_OUTPUT_"+strings.ToUpper(strings.ReplaceAll(n.ID, "-", "_"))] = true
		if n.Loop != nil {
			set["SKY_OUTPUT__LOOP"] = true
		}
	}

	for name := range wf.Params {
		set["SKY_"+SanitizeVarKey(name)] = true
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
		case *syntax.BinaryArithm:
			switch x.Op {
			case syntax.Assgn, syntax.AddAssgn, syntax.SubAssgn, syntax.MulAssgn, syntax.QuoAssgn,
				syntax.RemAssgn, syntax.AndAssgn, syntax.OrAssgn, syntax.XorAssgn, syntax.ShlAssgn,
				syntax.ShrAssgn, syntax.AndBoolAssgn, syntax.OrBoolAssgn, syntax.XorBoolAssgn, syntax.PowAssgn:
				assigned[arithmName(x.X)] = true
			}
		case *syntax.UnaryArithm:
			if x.Op == syntax.Inc || x.Op == syntax.Dec {
				assigned[arithmName(x.X)] = true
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

// arithmName is the variable that an arithmetic operand names, or "".
func arithmName(e syntax.ArithmExpr) string {
	if w, ok := e.(*syntax.Word); ok {
		return w.Lit()
	}
	return ""
}

// builtinAssigns returns the words of a command that may name a variable it
// assigns: any argument of read, mapfile, readarray and getopts, and the name
// that printf -v takes, also behind builtin or command.
func builtinAssigns(args []*syntax.Word) []string {
	for len(args) > 0 && (args[0].Lit() == "builtin" || args[0].Lit() == "command") {
		args = args[1:]
	}
	if len(args) == 0 {
		return nil
	}
	switch args[0].Lit() {
	case "read", "mapfile", "readarray", "getopts":
		names := make([]string, 0, len(args)-1)
		for _, a := range args[1:] {
			names = append(names, unquotedLit(a))
		}
		return names
	case "printf":
		if len(args) > 2 && args[1].Lit() == "-v" {
			return []string{unquotedLit(args[2])}
		}
		if len(args) > 1 {
			if name, ok := strings.CutPrefix(args[1].Lit(), "-v"); ok {
				return []string{name}
			}
		}
	}
	return nil
}

// unquotedLit is the text of a word that is one literal, quoted or not.
func unquotedLit(w *syntax.Word) string {
	if len(w.Parts) == 1 {
		switch p := w.Parts[0].(type) {
		case *syntax.SglQuoted:
			return p.Value
		case *syntax.DblQuoted:
			if len(p.Parts) == 1 {
				if l, ok := p.Parts[0].(*syntax.Lit); ok {
					return l.Value
				}
			}
		}
	}
	return w.Lit()
}

// scriptUse is one bash_file script as one workflow refers to it.
type scriptUse struct {
	workflow string      // the .sky path as given
	script   string      // the script path as the workflow reaches it
	file     os.FileInfo // the file behind script, for os.SameFile
}

// hasFile reports whether files holds file under any of its names: a link of
// either kind, or another letter case where the file system ignores it.
func hasFile(files []os.FileInfo, file os.FileInfo) bool {
	return slices.ContainsFunc(files, func(f os.FileInfo) bool { return os.SameFile(f, file) })
}

// LintSharedScripts warns when different .sky files of one lint run have
// bash_file scripts that are different files with identical content
// (SKY-WF-122), once per content. A "# sky-lint: shared" line silences it.
// Files it cannot read or parse are left to Lint.
func LintSharedScripts(paths []string) []Diagnostic {
	var seen []os.FileInfo // the .sky files
	byContent := map[string][]scriptUse{}
	for _, path := range slices.Sorted(slices.Values(paths)) {
		sky, err := os.Stat(path)
		if err != nil || hasFile(seen, sky) {
			continue
		}
		seen = append(seen, sky)
		raw, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		wf, err := Parse(bytes.NewReader(raw))
		if err != nil {
			continue
		}
		var used []os.FileInfo // two nodes may run the same file
		for i := range wf.Nodes {
			script := wf.Nodes[i].BashFile
			if script == "" {
				continue
			}
			if !filepath.IsAbs(script) {
				script = filepath.Join(filepath.Dir(path), script)
			}
			file, err := os.Stat(script)
			if err != nil || hasFile(used, file) {
				continue
			}
			used = append(used, file)
			content, err := os.ReadFile(script)
			if err != nil || sharedScriptRe.Match(content) {
				continue
			}
			byContent[string(content)] = append(byContent[string(content)], scriptUse{path, script, file})
		}
	}

	var diags []Diagnostic
	for _, uses := range byContent {
		// With two workflows and two files among the uses, at least one pair
		// differs in both.
		first := uses[0]
		if !slices.ContainsFunc(uses, func(u scriptUse) bool { return u.workflow != first.workflow }) ||
			!slices.ContainsFunc(uses, func(u scriptUse) bool { return !os.SameFile(u.file, first.file) }) {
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
