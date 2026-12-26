package workflow

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func lintShell(t *testing.T, path, meta, nodes string) []Diagnostic {
	t.Helper()
	diags := LintBytes(path, []byte("⊕meta⊕\nname = \"shell\"\n"+meta+"⊕⊕\n\n"+nodes))
	for _, d := range diags {
		if d.Severity == "" {
			t.Fatalf("unexpected blocking diagnostic: %+v", d)
		}
	}
	got := codeDiags(diags, "SKY-WF-120")
	for _, d := range got {
		if d.Severity != "warning" {
			t.Fatalf("severity = %q, want warning: %+v", d.Severity, d)
		}
	}
	return got
}

func TestLintShellPlaceholders(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "f.sh"), []byte("#!/bin/sh\n# {{other}} is a comment\necho {{kw}}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	kw := "params.kw.type = \"string\"\nparams.other.type = \"string\"\n"
	dotted := `params = {"a.b-c": {"type": "string"}}` + "\n"
	gh := "trigger.github.events = [\"pull_request.opened\"]\n"
	each := `foreach.items = ["x"]` + "\n"
	uv := `script = {"runtime": "uv"}`
	bun := `script = {"runtime": "bun"}`
	sh := func(text string) string { return envNode("r", "bash = \""+text+"\"", "") }

	tests := []struct {
		name  string
		meta  string
		nodes string
		want  [][]string // one entry per finding: substrings its message must hold
		never string     // substring no message may hold
	}{
		{name: "bash", meta: kw, nodes: sh("echo {{kw}}"), want: [][]string{{`node "r"`, "{{kw}} in bash", `use "$SKY_KW"`}}},
		{name: "blanks", meta: kw, nodes: sh("echo {{ kw }}"), want: [][]string{{"{{ kw }}", `"$SKY_KW"`}}},
		{name: "filter", meta: kw, nodes: sh("echo {{kw|json}}"), want: [][]string{{"{{kw|json}}", `"$SKY_KW"`}}},
		{name: "dots and dashes", meta: dotted, nodes: sh("echo {{a.b-c}}"), want: [][]string{{`"$SKY_A_B_C"`}}},
		{name: "twice in one node", meta: kw, nodes: sh("echo {{kw}} {{ kw|json }}"), want: [][]string{{"{{kw}}"}}},
		{name: "two names", meta: kw, nodes: sh("echo {{kw}} {{other}}"), want: [][]string{{`"$SKY_KW"`}, {`"$SKY_OTHER"`}}},
		{name: "two nodes", meta: kw, nodes: sh("echo {{kw}}") + envNode("s", `bash = "echo {{kw}}"`, ""), want: [][]string{{`node "r"`}, {`node "s"`}}},
		{name: "bash_file", meta: kw, nodes: envNode("r", `bash_file = "./f.sh"`, ""), want: [][]string{{"{{kw}} in bash_file ./f.sh", `"$SKY_KW"`}}},
		{name: "loop until", meta: kw, nodes: envNode("r", "loop.until.bash = \"test {{kw}}\"\nbash = \"true\"", ""), want: [][]string{{"in loop.until.bash", `"$SKY_KW"`}}},
		{name: "loop body", meta: kw, nodes: envNode("r", "loop.until.bash = \"true\"\nbash = \"echo {{kw}}\"", ""), want: [][]string{{"in bash", `"$SKY_KW"`}}},
		{name: "loop body and until", meta: kw, nodes: envNode("r", "loop.until.bash = \"test {{kw}}\"\nbash = \"echo {{kw}}\"", ""), want: [][]string{{"in bash"}}},
		{name: "uv script", meta: kw, nodes: envNode("r", uv, `print("{{kw}}")`), want: [][]string{{"in the script body", `os.environ["SKY_KW"]`}}},
		{name: "bun script", meta: kw, nodes: envNode("r", bun, "console.log(`{{kw}}`)"), want: [][]string{{"in the script body", "process.env.SKY_KW"}}},
		{name: "foreach bash", nodes: envNode("r", each+`bash = "echo {{item}} {{item_index}} {{item_total}}"`, ""), want: [][]string{{`"$SKY_ITEM"`}, {`"$SKY_ITEM_INDEX"`}, {`"$SKY_ITEM_TOTAL"`}}, never: "set when"},
		{name: "trigger var", meta: gh, nodes: sh("echo {{issue.number}}"), want: [][]string{{`use "$SKY_ISSUE_NUMBER"`, "set when the run has a var named issue.number"}}},
		{name: "pr number", meta: gh, nodes: sh("gh pr diff {{pull_request.number}}"), want: [][]string{{`use "$SKY_PR_NUMBER"`, "sets pr.number, not pull_request.number"}}, never: "SKY_PULL"},
		{name: "pr title", meta: gh, nodes: sh("echo {{pull_request.title}}"), want: [][]string{{`use "$SKY_PR_TITLE"`}}, never: "SKY_PULL"},
		{name: "pr field with no variable", meta: gh, nodes: sh("git checkout {{pull_request.head.ref}}"), want: [][]string{{"no variable carries pull_request.head.ref"}}, never: "SKY_"},
		{name: "declared param beats alias", meta: gh + `params = {"pull_request.number": {"type": "string"}}` + "\n", nodes: sh("echo {{pull_request.number}}"), want: [][]string{{`use "$SKY_PULL_REQUEST_NUMBER"`}}, never: "SKY_PR_"},
		{name: "runner overrides repo", meta: "params.repo.type = \"string\"\n", nodes: sh("echo {{repo}}"), want: [][]string{{"the runner sets SKY_REPO itself"}}, never: "use "},
		{name: "after a comment line", meta: kw, nodes: sh(`# note\necho {{kw}}`), want: [][]string{{`"$SKY_KW"`}}},
		{name: "hash in string", meta: kw, nodes: sh(`echo '# {{kw}}'`), want: [][]string{{`"$SKY_KW"`}}},

		{name: "script that does not parse", meta: kw, nodes: sh(`echo {{kw}}\nif true; then echo 'x`), want: [][]string{{`"$SKY_KW"`}}},

		{name: "comment line", meta: kw, nodes: sh(`# {{kw}}\necho ok`)},
		{name: "trailing comment", meta: kw, nodes: sh("echo ok # {{kw}}")},
		{name: "comment in until", meta: kw, nodes: envNode("r", "loop.until.bash = \"true # {{kw}}\"\nbash = \"true\"", "")},
		{name: "closing comment", meta: kw, nodes: sh(`echo ok\n# {{kw}}`)},
		{name: "comment closing a block", meta: kw, nodes: sh(`if true; then\n echo ok\n # {{kw}}\nfi`)},
		{name: "docker format", meta: kw, nodes: sh("docker inspect -f '{{.State.Status}}' c")},
		{name: "gh template", meta: gh, nodes: sh("gh api x --template '{{range .}}{{.title}}{{end}}'")},
		{name: "helm", meta: kw, nodes: sh("echo '{{ .Values.kw }}'")},
		{name: "unknown name", meta: kw, nodes: sh("echo {{var}} {{name}}")},
		{name: "trigger var without its trigger", nodes: sh("echo {{issue.number}} {{pull_request.number}}")},
		{name: "item outside foreach", nodes: sh("echo {{item}}") + envNode("s", each+`bash = "true"`, "")},
		{name: "prompt", meta: kw, nodes: envNode("r", "", "read {{kw}}")},
		{name: "env var", meta: kw, nodes: sh("echo $SKY_KW ${SKY_KW}")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := lintShell(t, filepath.Join(dir, "wf.sky"), tt.meta, tt.nodes)
			if len(got) != len(tt.want) {
				t.Fatalf("got %d findings %+v, want %d", len(got), got, len(tt.want))
			}
			for i, parts := range tt.want {
				for _, part := range parts {
					if !strings.Contains(got[i].Message, part) {
						t.Errorf("finding %d = %q, want it to hold %q", i, got[i].Message, part)
					}
				}
				if tt.never != "" && strings.Contains(got[i].Message, tt.never) {
					t.Errorf("finding %d = %q, must not hold %q", i, got[i].Message, tt.never)
				}
			}
		})
	}
}
