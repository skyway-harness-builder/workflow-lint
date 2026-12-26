package workflow

import (
	"fmt"
	"path/filepath"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

const codeShellPlaceholder = "SKY-WF-120"

// githubVarAliases maps a {{name}} authors write to the var the GitHub webhook
// sets for it. Source: skyway internal/webhook/github.go:131-132, which sets
// pr.number and pr.title and no pull_request.* var.
var githubVarAliases = map[string]string{
	"pull_request.number": "pr.number",
	"pull_request.title":  "pr.title",
}

// lintShellPlaceholders flags {{name}} in bash and script text (SKY-WF-120,
// warning). skyway never expands templates there, so that vars such as an issue
// title cannot turn into code: the value arrives in the environment instead.
// Only declared params, trigger vars and foreach item vars are flagged, since
// docker, gh, helm and others use {{ }} for their own templates. script.deps
// is not checked: the parser already rejects {{ there (SKY-WF-052).
func lintShellPlaceholders(wf *Workflow, wfPath string) []Diagnostic {
	wfDir := filepath.Dir(wfPath)
	triggerVar := triggerVarAllowlist(wf)
	itemVar := foreachVarAllowlist(wf)
	var diags []Diagnostic

	for i := range wf.Nodes {
		n := &wf.Nodes[i]
		seen := map[string]bool{}
		check := func(where, text string, advice func(name string) string) {
			for _, m := range placeholderRe.FindAllStringSubmatch(text, -1) {
				name := m[1]
				_, declared := wf.Params[name]
				if seen[name] || !(declared || triggerVar(name) || n.Foreach != nil && itemVar(name)) {
					continue
				}
				seen[name] = true
				diags = append(diags, Diagnostic{
					Code:     codeShellPlaceholder,
					Severity: "warning",
					Message:  fmt.Sprintf("node %q: skyway does not expand %s in %s; %s", n.ID, m[0], where, advice(name)),
				})
			}
		}
		// shellAdvice words the fix around how the text reads a variable.
		shellAdvice := func(read func(env string) string) func(string) string {
			return func(name string) string {
				_, declared := wf.Params[name]
				source, note := name, ""
				switch {
				case declared || n.Foreach != nil && itemVar(name):
				case wf.Trigger.GitHub != nil && strings.HasPrefix(name, "pull_request."):
					alias, ok := githubVarAliases[name]
					if !ok {
						return "no variable carries " + name + ": the GitHub webhook does not set it"
					}
					source, note = alias, fmt.Sprintf(" (the GitHub webhook sets %s, not %s)", alias, name)
				default:
					note = " (set when the run has a var named " + name + ")"
				}
				env := strings.TrimSuffix(VarsAsEnv(map[string]string{source: ""})[0], "=")
				switch env {
				case "SKY_REPO", "SKY_WORKSPACE_DIR", "SKY_USER_DIR":
					return "no variable carries its value: the runner sets " + env + " itself, to a directory; rename " + name
				}
				return read(env) + note
			}
		}
		bashAdvice := shellAdvice(func(env string) string { return fmt.Sprintf(`use "$%s"`, env) })

		if script, ok := resolveBashScript(n, wfDir); ok {
			where := "bash"
			if n.Bash == "" {
				where = "bash_file " + n.BashFile
			}
			check(where, maskShellComments(script), bashAdvice)
		}
		if n.Loop != nil {
			check("loop.until.bash", maskShellComments(n.Loop.Until.Bash), bashAdvice)
		}
		if n.Script != nil {
			check("the script body", n.Prompt, shellAdvice(func(env string) string {
				if n.Script.Runtime == "bun" {
					return "read process.env." + env
				}
				return fmt.Sprintf(`read os.environ["%s"]`, env)
			}))
		}
	}
	return diags
}

// maskShellComments blanks the comments of a bash script, so that a {{name}}
// written in one stays quiet. It parses only a script that holds a {{name}}.
// Comments after a syntax error are left as they are.
func maskShellComments(script string) string {
	if !placeholderRe.MatchString(script) {
		return script
	}
	// A syntax error only shortens the tree, so the mask stops there.
	file, _ := parseBash(script, "", syntax.KeepComments(true))
	out := []byte(script)
	syntax.Walk(file, func(node syntax.Node) bool {
		if c, ok := node.(*syntax.Comment); ok {
			for i := c.Pos().Offset(); i < c.End().Offset() && i < uint(len(out)); i++ {
				out[i] = ' '
			}
		}
		return true
	})
	return string(out)
}
