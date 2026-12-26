package workflow

import (
	"fmt"
	"path/filepath"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

const codeShellPlaceholder = "SKY-WF-120"

// githubWebhookVars are the vars the GitHub webhook sets. Source: skyway
// internal/webhook/github.go at b77fc50, lines 79-80 (repo), 108-110 (issue),
// 131-132 (pr) and 165-170 (check_run). pull_request.head.ref, .head.sha and
// .base.ref come with the change for binary#718: only skyway releases that
// include it set them.
var githubWebhookVars = map[string]bool{
	"repo.full_name": true, "repo.clone_url": true,
	"issue.number": true, "issue.title": true, "issue.body": true,
	"pr.number": true, "pr.title": true,
	"pull_request.head.ref": true, "pull_request.head.sha": true, "pull_request.base.ref": true,
	"check_run.name": true, "check_run.conclusion": true, "check_run.html_url": true, "check_run.head_sha": true,
}

// githubVarAliases maps a name authors write to the webhook var that holds its
// value. pull_request.number and .title point at pr.*, which older and newer
// releases both set.
var githubVarAliases = map[string]string{
	"pull_request.number":  "pr.number",
	"pull_request.title":   "pr.title",
	"repository.full_name": "repo.full_name",
	"repository.clone_url": "repo.clone_url",
	"repo":                 "repo.full_name",
}

// unsetTriggerVar reports a trigger allowlist name that no trigger sets and that
// other tools' templates are likely to use.
func unsetTriggerVar(name string) bool {
	head, _, _ := strings.Cut(name, ".")
	switch head {
	case "action", "now", "date", "time", "schedule", "event":
		return true
	}
	return false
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
		check := func(where, text string, read func(env string) string) {
			for _, m := range placeholderRe.FindAllStringSubmatch(text, -1) {
				name, filter := m[1], m[2]
				_, declared := wf.Params[name]
				item := n.Foreach != nil && itemVar(name)
				if seen[name] || !(declared || item || triggerVar(name) && !unsetTriggerVar(name)) {
					continue
				}
				seen[name] = true

				source, note := name, ""
				switch {
				case declared, item, githubWebhookVars[name], strings.HasPrefix(name, "payload."):
				case githubVarAliases[name] != "":
					source = githubVarAliases[name]
					note = fmt.Sprintf(" (the GitHub webhook sets %s, not %s)", source, name)
				default:
					source = ""
				}
				// The webhook sets these only when the payload holds the object. This
				// replaces the alias note: newer releases set pull_request.* too.
				switch head, _, _ := strings.Cut(source, "."); head {
				case "issue", "pr", "pull_request", "check_run":
					if !declared {
						note = " when the event carries it"
					}
				}

				fix := fmt.Sprintf("no variable carries %s: the trigger does not set it", name)
				if source != "" {
					env := strings.TrimSuffix(VarsAsEnv(map[string]string{source: ""})[0], "=")
					switch env {
					case "SKY_REPO", "SKY_WORKSPACE_DIR", "SKY_USER_DIR":
						fix = "no variable carries its value: the runner sets " + env + " itself, to a directory; rename " + name
					default:
						fix = fmt.Sprintf("the value is in the environment as %s%s: %s", env, note, read(env))
						if filter != "" {
							fix += "; the variable holds the plain value, without the |" + filter + " filter"
						}
					}
				}
				diags = append(diags, Diagnostic{
					Code:     codeShellPlaceholder,
					Severity: "warning",
					Message:  fmt.Sprintf("node %q: skyway does not expand %s in %s; %s", n.ID, m[0], where, fix),
				})
			}
		}
		// One wording for bash, without looking up where the {{name}} stands. In an
		// unquoted here-doc the value expands without quotes, and quotes added there
		// land in the text.
		bashRead := func(env string) string {
			return "write ${" + env + "} inside double quotes; single quotes and a quoted here-doc stop the expansion, so pass it in another way there"
		}

		if script, ok := resolveBashScript(n, wfDir); ok {
			where := "bash"
			if n.Bash == "" {
				where = "bash_file " + n.BashFile
			}
			check(where, maskShellComments(script), bashRead)
		}
		if n.Loop != nil {
			check("loop.until.bash", maskShellComments(n.Loop.Until.Bash), bashRead)
		}
		if n.Script != nil {
			check("the script body", n.Prompt, func(env string) string {
				if n.Script.Runtime == "bun" {
					return "read it with process.env." + env
				}
				return fmt.Sprintf(`read it with os.environ["%s"]`, env)
			})
		}
	}
	return diags
}

// maskShellComments blanks the comments of a bash script, so that a {{name}}
// written in one stays quiet. It parses only a script that holds a {{name}}.
// In a script that does not parse, a comment after the error, in the broken
// statement or directly above it can stay unmasked.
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
