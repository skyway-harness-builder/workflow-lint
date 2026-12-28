package workflow

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeScriptWorkflow writes the scripts next to a workflow made of nodes and
// returns its path and source.
func writeScriptWorkflow(t *testing.T, scripts map[string]string, nodes string) (string, []byte) {
	t.Helper()
	dir := t.TempDir()
	for name, body := range scripts {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return filepath.Join(dir, "workflow.sky"), []byte("⊕meta⊕\nname = \"scripts\"\n⊕⊕\n\n" + nodes)
}

// shellRuleMessages returns the messages of SKY-WF-048, 057 and 063.
func shellRuleMessages(diags []Diagnostic) []string {
	var out []string
	for _, d := range diags {
		switch d.Code {
		case "SKY-WF-048", "SKY-WF-057", "SKY-WF-063":
			out = append(out, d.Code+" "+d.Message)
		}
	}
	return out
}

func TestShellRulesReadBashFile(t *testing.T) {
	path, src := writeScriptWorkflow(t,
		map[string]string{
			"sink.sh":   "eval \"$SKY_OUTPUT_GEN\"\n",
			"rm.sh":     "rm -rf x\n",
			"secret.sh": "echo ${env:TOKEN}\n",
		},
		envNode("gen", "", "write a command")+
			envNode("sink", `bash_file = "./sink.sh"`, "")+
			envNode("clean", `bash_file = "./rm.sh"`, "")+
			envNode("secret", `bash_file = "./secret.sh"`, ""))

	want := []string{
		"SKY-WF-048 node sink: bash_file ./sink.sh sink (eval) receives $SKY_OUTPUT_GEN from a prompt/command node \u2014 treat prompt output as data, not code",
		"SKY-WF-057 node secret: ${env:TOKEN} is not supported in /nodes/secret/bash_file (./secret.sh) \u2014 use mcp_servers or http node headers/url/body",
		"SKY-WF-063 node clean: node \"clean\": bash_file ./rm.sh command matches destructive pattern \"rm\\\\s+-[rRf]\" \u2014 add safety: requires_permission or rewrite the command",
	}
	got := shellRuleMessages(LintBytes(path, src))
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("got:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// shellRuleFindings runs the three validators on nodes and returns
// "pointer: message" for each finding.
func shellRuleFindings(t *testing.T, wfPath string, nodes ...Node) []string {
	t.Helper()
	wf := &Workflow{Nodes: append([]Node{{ID: "gen", Prompt: "write a command"}}, nodes...)}
	var issues []SchemaIssue
	issues = append(issues, ValidateBashTrust(wf, wfPath)...)
	issues = append(issues, ValidateSecrets(wf, wfPath)...)
	issues = append(issues, ValidateSafetyClass(wf, wfPath)...)
	var out []string
	for _, si := range issues {
		out = append(out, si.Pointer+": "+si.Message)
	}
	return out
}

func wantFindings(t *testing.T, got []string, want ...string) {
	t.Helper()
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("got:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

const allThree = "eval \"$SKY_OUTPUT_GEN\"\necho ${env:TOKEN}\nrm -rf x\n"

func TestShellRulesInlineBashUnchanged(t *testing.T) {
	got := shellRuleFindings(t, "", Node{ID: "r", Bash: "# rm -rf x\n" + allThree})
	wantFindings(t, got,
		"/nodes/r/bash: bash sink (eval) receives $SKY_OUTPUT_GEN from a prompt/command node \u2014 treat prompt output as data, not code",
		"/nodes/r/bash: ${env:TOKEN} is not supported in /nodes/r/bash \u2014 use mcp_servers or http node headers/url/body",
		`/nodes/r/bash: node "r": bash command matches destructive pattern "rm\\s+-[rRf]" `+"\u2014 add safety: requires_permission or rewrite the command",
	)
}

// scriptFindings is what allThree yields from the script ./f.sh.
var scriptFindings = []string{
	"/nodes/r/bash_file: bash_file ./f.sh sink (eval) receives $SKY_OUTPUT_GEN from a prompt/command node \u2014 treat prompt output as data, not code",
	"/nodes/r/bash_file: ${env:TOKEN} is not supported in /nodes/r/bash_file (./f.sh) \u2014 use mcp_servers or http node headers/url/body",
	`/nodes/r/bash_file: node "r": bash_file ./f.sh command matches destructive pattern "rm\\s+-[rRf]" ` + "\u2014 add safety: requires_permission or rewrite the command",
}

func TestShellRulesBashFileSources(t *testing.T) {
	path, _ := writeScriptWorkflow(t, map[string]string{"f.sh": allThree}, "")
	dir := filepath.Dir(path)

	t.Run("relative to the workflow", func(t *testing.T) {
		wantFindings(t, shellRuleFindings(t, path, Node{ID: "r", BashFile: "./f.sh"}), scriptFindings...)
	})
	t.Run("absolute", func(t *testing.T) {
		if got := shellRuleFindings(t, "", Node{ID: "r", BashFile: filepath.Join(dir, "f.sh")}); len(got) != 3 {
			t.Fatalf("got %q, want 3 findings", got)
		}
	})
	// skyway puts the script text into Bash and leaves BashFile set.
	t.Run("expanded into the node", func(t *testing.T) {
		wantFindings(t, shellRuleFindings(t, path, Node{ID: "r", Bash: "# rm -rf y\n" + allThree, BashFile: "./f.sh"}), scriptFindings...)
	})
	t.Run("missing", func(t *testing.T) {
		wantFindings(t, shellRuleFindings(t, path, Node{ID: "r", BashFile: "./gone.sh"}))
	})
	t.Run("unreadable", func(t *testing.T) {
		wantFindings(t, shellRuleFindings(t, path, Node{ID: "r", BashFile: "."}))
	})
	t.Run("requires_permission silences 063 only", func(t *testing.T) {
		got := shellRuleFindings(t, path, Node{ID: "r", BashFile: "./f.sh", Safety: "requires_permission"})
		wantFindings(t, got, scriptFindings[:2]...)
	})
	t.Run("sink in a loop body skips loop.until.bash in 048", func(t *testing.T) {
		loop := &LoopConfig{}
		loop.Until.Bash = `eval "$SKY_OUTPUT_GEN"`
		wf := &Workflow{Nodes: []Node{{ID: "gen", Prompt: "p"}, {ID: "r", BashFile: "./f.sh", Loop: loop}}}
		if got := ValidateBashTrust(wf, path); len(got) != 1 || got[0].Pointer != "/nodes/r/bash_file" {
			t.Fatalf("got %+v, want one finding on bash_file", got)
		}
	})
}

func TestShellRulesBashFileComments(t *testing.T) {
	const text = `eval "$SKY_OUTPUT_GEN" ${env:TOKEN} rm -rf x`
	all := []string{"048", "057", "063"}
	rows := []struct {
		name   string
		script string
		want   []string
	}{
		{"comment only lines", "#!/bin/bash\n# " + text + "\n  \t# " + text + "\ntrue\n", nil},
		{"command below a comment", "# clean up\nrm -rf x\n", []string{"063"}},
		{"comment inside a command substitution", "x=$(\n# " + text + "\ntrue\n)\n", nil},
		// 048 strips every # before it matches, here as in inline bash.
		{"# line in a here-doc", "cat <<EOF | bash\n# " + text + "\nEOF\n", []string{"057", "063"}},
		{"# line in a quoted here-doc", "cat <<'EOF'\n# " + text + "\nEOF\n", []string{"057", "063"}},
		{"unclosed here-doc", "cat <<EOF\n# " + text + "\n", []string{"057", "063"}},
		{"script that does not parse", "# " + text + "\nif then\n", []string{"057", "063"}},
		{"# line in a quoted string", "echo \"\n# rm -rf x\n\"\n", []string{"063"}},
		{"trailing comment", "true # " + text + "\n", []string{"057", "063"}},
		{"trailing comment after a continued word", "echo a\\\n# rm -rf x\n", []string{"063"}},
		{"all three below a comment", "# header\n" + allThree, all},
	}
	for _, row := range rows {
		t.Run(row.name, func(t *testing.T) {
			path, _ := writeScriptWorkflow(t, map[string]string{"f.sh": row.script}, "")
			wf := &Workflow{Nodes: []Node{{ID: "gen", Prompt: "p"}, {ID: "r", BashFile: "f.sh"}}}
			var got []string
			if len(ValidateBashTrust(wf, path)) > 0 {
				got = append(got, "048")
			}
			if len(ValidateSecrets(wf, path)) > 0 {
				got = append(got, "057")
			}
			if len(ValidateSafetyClass(wf, path)) > 0 {
				got = append(got, "063")
			}
			wantFindings(t, got, row.want...)
		})
	}
}

func TestBlankCommentLinesKeepsLines(t *testing.T) {
	for in, want := range map[string]string{
		"# one\necho a # two\n\t# three\necho b\n": "     \necho a # two\n\t       \necho b\n",
		// The parser counts the newline after a trailing backslash into the comment.
		"# a \\\nrm -rf x\n": "     \nrm -rf x\n",
	} {
		if got := blankCommentLines(in); got != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
}

// The rules of #65 hold for a bash_file script as they do for inline bash. Each
// row has no finding, or one, only because of the rule it names.
func TestShellRulesBashFileAllowances(t *testing.T) {
	// Over maxParsed nothing is parsed, so no rule can take a finding away.
	padding := strings.Repeat("echo ok\n", maxParsed/8+1)
	rows := []struct {
		name   string
		script string
		want   []string
	}{
		{"own mktemp path", "tmp=$(mktemp -d)\ntrap 'rm -rf \"$tmp\"' EXIT\n", nil},
		{"one quoted file", "rm -f \"$gate\"\n", nil},
		{"comment only lines", "# rm -rf x ${env:TOKEN}\ntrue\n", nil},
		{"own mktemp path over the size limit", "tmp=$(mktemp -d)\nrm -rf \"$tmp\"\n" + padding, []string{"063"}},
		{"one quoted file over the size limit", "rm -f \"$gate\"\n" + padding, []string{"063"}},
		{"comment only lines over the size limit", "# rm -rf x ${env:TOKEN}\n" + padding, []string{"057", "063"}},
	}
	for _, row := range rows {
		t.Run(row.name, func(t *testing.T) {
			path, _ := writeScriptWorkflow(t, map[string]string{"f.sh": row.script}, "")
			wf := &Workflow{Nodes: []Node{{ID: "r", BashFile: "f.sh"}}}
			var got []string
			if len(ValidateSecrets(wf, path)) > 0 {
				got = append(got, "057")
			}
			if len(ValidateSafetyClass(wf, path)) > 0 {
				got = append(got, "063")
			}
			wantFindings(t, got, row.want...)
		})
	}
}
