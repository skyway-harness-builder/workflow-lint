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
	skyEvent := "trigger.sky_event.event = \"done\"\n"
	schedule := "trigger.schedule.cron = \"0 1 * * *\"\n"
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
		{name: "bash", meta: kw, nodes: sh("echo {{kw}}"), want: [][]string{{`node "r"`, "{{kw}} in bash", "in the environment as SKY_KW: write ${SKY_KW} inside double quotes; single quotes and a quoted here-doc stop the expansion"}}, never: "filter"},
		{name: "blanks", meta: kw, nodes: sh("echo {{ kw }}"), want: [][]string{{"{{ kw }}", "write ${SKY_KW} inside"}}},
		{name: "filter", meta: kw, nodes: sh("echo {{kw|json}}"), want: [][]string{{"{{kw|json}}", "write ${SKY_KW} inside", "the variable holds the plain value, without the |json filter"}}},
		{name: "dots and dashes", meta: dotted, nodes: sh("echo {{a.b-c}}"), want: [][]string{{"write ${SKY_A_B_C} inside"}}},
		{name: "twice in one node", meta: kw, nodes: sh("echo {{kw}} {{ kw|json }}"), want: [][]string{{"{{kw}}"}}},
		{name: "two names", meta: kw, nodes: sh("echo {{kw}} {{other}}"), want: [][]string{{"write ${SKY_KW} inside"}, {"write ${SKY_OTHER} inside"}}},
		{name: "two nodes", meta: kw, nodes: sh("echo {{kw}}") + envNode("s", `bash = "echo {{kw}}"`, ""), want: [][]string{{`node "r"`}, {`node "s"`}}},
		{name: "bash_file", meta: kw, nodes: envNode("r", `bash_file = "./f.sh"`, ""), want: [][]string{{"{{kw}} in bash_file ./f.sh", "write ${SKY_KW} inside"}}},
		{name: "loop until", meta: kw, nodes: envNode("r", "loop.until.bash = \"test {{kw}}\"\nbash = \"true\"", ""), want: [][]string{{"in loop.until.bash", "write ${SKY_KW} inside"}}},
		{name: "loop body", meta: kw, nodes: envNode("r", "loop.until.bash = \"true\"\nbash = \"echo {{kw}}\"", ""), want: [][]string{{"in bash", "write ${SKY_KW} inside"}}},
		{name: "loop body and until", meta: kw, nodes: envNode("r", "loop.until.bash = \"test {{kw}}\"\nbash = \"echo {{kw}}\"", ""), want: [][]string{{"in bash"}}},
		{name: "uv script", meta: kw, nodes: envNode("r", uv, `print("{{kw}}")`), want: [][]string{{"in the script body", "in the environment as SKY_KW", `read it with os.environ["SKY_KW"]`}}, never: "${"},
		{name: "bun script", meta: kw, nodes: envNode("r", bun, "console.log(`{{kw}}`)"), want: [][]string{{"in the script body", "read it with process.env.SKY_KW"}}, never: "${"},
		{name: "foreach bash", nodes: envNode("r", each+`bash = "echo {{item}} {{item_index}} {{item_total}}"`, ""), want: [][]string{{"write ${SKY_ITEM} inside"}, {"write ${SKY_ITEM_INDEX} inside"}, {"write ${SKY_ITEM_TOTAL} inside"}}, never: "set when"},
		{name: "trigger var", meta: gh, nodes: sh("echo {{issue.number}}"), want: [][]string{{"in the environment as SKY_ISSUE_NUMBER when the event carries it: write ${SKY_ISSUE_NUMBER} inside"}}, never: "set when"},
		{name: "pr number", meta: gh, nodes: sh("gh pr diff {{pull_request.number}}"), want: [][]string{{"as SKY_PR_NUMBER when the event carries it: write ${SKY_PR_NUMBER} inside"}}, never: "webhook"},
		{name: "pr title", meta: gh, nodes: sh("echo {{pull_request.title}}"), want: [][]string{{"as SKY_PR_TITLE when the event carries it"}}, never: "webhook"},
		{name: "pr script", meta: gh, nodes: envNode("r", uv, `print("{{pull_request.number}}")`), want: [][]string{{"as SKY_PR_NUMBER when the event carries it: read it with"}}},
		{name: "webhook pr number", meta: gh, nodes: sh("gh pr diff {{pr.number}}"), want: [][]string{{"as SKY_PR_NUMBER when the event carries it: write ${SKY_PR_NUMBER} inside"}}, never: "webhook"},
		{name: "webhook pr title", meta: gh, nodes: sh("echo {{pr.title}}"), want: [][]string{{"as SKY_PR_TITLE when the event carries it: write ${SKY_PR_TITLE} inside"}}, never: "webhook"},
		{name: "other pr name", meta: gh, nodes: sh("echo {{pr}} {{pr.body}}")},
		{name: "repo has no condition", meta: gh, nodes: sh("echo {{repo.full_name}}"), want: [][]string{{"as SKY_REPO_FULL_NAME: write"}}, never: "when the event"},
		{name: "declared has no condition", meta: gh + `params = {"issue.number": {"type": "string"}}` + "\n", nodes: sh("echo {{issue.number}}"), want: [][]string{{"as SKY_ISSUE_NUMBER: write"}}, never: "when the event"},
		{name: "repository full name", meta: gh, nodes: sh("echo {{repository.full_name}}"), want: [][]string{{"write ${SKY_REPO_FULL_NAME} inside", "sets repo.full_name, not repository.full_name"}}},
		{name: "repository clone url", meta: gh, nodes: sh("git clone {{repository.clone_url}}"), want: [][]string{{"write ${SKY_REPO_CLONE_URL} inside"}}},
		{name: "bare repo", meta: gh, nodes: sh("echo {{repo}}"), want: [][]string{{"write ${SKY_REPO_FULL_NAME} inside", "sets repo.full_name, not repo)"}}},
		{name: "payload", meta: skyEvent, nodes: sh("echo {{payload.email}}"), want: [][]string{{"as SKY_PAYLOAD_EMAIL: write ${SKY_PAYLOAD_EMAIL} inside"}}, never: "when the event"},
		{name: "declared date", meta: `params.date.type = "string"` + "\n", nodes: sh("echo {{date}}"), want: [][]string{{"write ${SKY_DATE} inside"}}},
		{name: "never set", meta: gh + skyEvent + schedule, nodes: sh("echo {{action}} {{now}} {{date}} {{time}} {{date.iso}} {{schedule.cron}} {{schedule}} {{event.name}} {{event}}")},
		{name: "declared param beats alias", meta: gh + `params = {"pull_request.number": {"type": "string"}}` + "\n", nodes: sh("echo {{pull_request.number}}"), want: [][]string{{"write ${SKY_PULL_REQUEST_NUMBER} inside"}}, never: "SKY_PR_"},
		{name: "runner overrides repo", meta: "params.repo.type = \"string\"\n", nodes: sh("echo {{repo}}"), want: [][]string{{"the runner sets SKY_REPO itself"}}, never: "use "},
		{name: "after a comment line", meta: kw, nodes: sh(`# note\necho {{kw}}`), want: [][]string{{"write ${SKY_KW} inside"}}},
		{name: "hash in string", meta: kw, nodes: sh(`echo '# {{kw}}'`), want: [][]string{{"write ${SKY_KW} inside"}}},

		{name: "script that does not parse", meta: kw, nodes: sh(`echo {{kw}}\nif true; then echo 'x`), want: [][]string{{"write ${SKY_KW} inside"}}},

		{name: "comment line", meta: kw, nodes: sh(`# {{kw}}\necho ok`)},
		{name: "trailing comment", meta: kw, nodes: sh("echo ok # {{kw}}")},
		{name: "comment in until", meta: kw, nodes: envNode("r", "loop.until.bash = \"true # {{kw}}\"\nbash = \"true\"", "")},
		{name: "closing comment", meta: kw, nodes: sh(`echo ok\n# {{kw}}`)},
		{name: "comment closing a block", meta: kw, nodes: sh(`if true; then\n echo ok\n # {{kw}}\nfi`)},
		{name: "docker format", meta: kw, nodes: sh("docker inspect -f '{{.State.Status}}' c")},
		{name: "gh template", meta: gh, nodes: sh("gh api x --template '{{range .}}{{.title}}{{end}}'")},
		{name: "helm", meta: kw, nodes: sh("echo '{{ .Values.kw }}'")},
		{name: "unknown name", meta: kw, nodes: sh("echo {{var}} {{name}}")},
		{name: "trigger var without its trigger", nodes: sh("echo {{issue.number}} {{pull_request.number}} {{pr.number}} {{pr.title}}")},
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

// Under a GitHub trigger a var the webhook sets gets its env name, and any other
// name of the trigger allowlist is reported to have none.
func TestLintShellPlaceholdersGitHubVars(t *testing.T) {
	gh := "trigger.github.events = [\"issue_comment.created\"]\n"
	first := func(t *testing.T, name string) string {
		got := lintShell(t, "wf.sky", gh, envNode("r", `bash = "echo {{`+name+`}}"`, ""))
		if len(got) != 1 {
			t.Fatalf("%s: got %+v, want one finding", name, got)
		}
		return got[0].Message
	}
	for name, env := range map[string]string{
		"repo.full_name": "SKY_REPO_FULL_NAME", "repo.clone_url": "SKY_REPO_CLONE_URL",
		"issue.number": "SKY_ISSUE_NUMBER", "issue.title": "SKY_ISSUE_TITLE", "issue.body": "SKY_ISSUE_BODY",
		"pr.number": "SKY_PR_NUMBER", "pr.title": "SKY_PR_TITLE",
		"check_run.name": "SKY_CHECK_RUN_NAME", "check_run.conclusion": "SKY_CHECK_RUN_CONCLUSION",
		"check_run.html_url": "SKY_CHECK_RUN_HTML_URL", "check_run.head_sha": "SKY_CHECK_RUN_HEAD_SHA",
		"pull_request.number": "SKY_PR_NUMBER", "pull_request.title": "SKY_PR_TITLE",
		"pull_request.head.ref": "SKY_PULL_REQUEST_HEAD_REF", "pull_request.head.sha": "SKY_PULL_REQUEST_HEAD_SHA",
		"pull_request.base.ref": "SKY_PULL_REQUEST_BASE_REF",
	} {
		msg := first(t, name)
		if !strings.Contains(msg, "write ${"+env+"} inside") {
			t.Errorf("%s: %q, want ${%s}", name, msg, env)
		}
		if got, want := strings.Contains(msg, "when the event carries it"), !strings.HasPrefix(name, "repo."); got != want {
			t.Errorf("%s: %q, event condition = %v, want %v", name, msg, got, want)
		}
	}
	for _, name := range []string{
		"pull_request.base.sha", "pull_request.body", "pull_request.head.label", "sender.login", "comment.body", "label.name", "ref", "branch", "sha",
		"release.tag_name", "workflow.name", "issue.user", "check_run.id", "repo.name", "repository.name",
	} {
		msg := first(t, name)
		if !strings.Contains(msg, "no variable carries "+name+":") || strings.Contains(msg, "SKY_") {
			t.Errorf("%s: %q, want no variable", name, msg)
		}
	}
}
