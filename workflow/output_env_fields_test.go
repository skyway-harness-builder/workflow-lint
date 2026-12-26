package workflow

import (
	"strings"
	"testing"
)

// A field skyway resolves or shows itself. No finding in one may say the text
// reaches a model.
func TestLintOutputEnvInConfigFields(t *testing.T) {
	scan := envNode("scan", `bash = "echo hi"`, "")
	emit := `emit = {"name": "e.done", "payload": {"p": "$SKY_OUTPUT_SCAN"}}`
	items := `foreach.items = ["a", "$SKY_OUTPUT_SCAN", "$SKY_OUTPUT_SCAN"]`
	until := "\nloop.until.eval.equals = \"x\""
	tests := []struct {
		name  string
		nodes string
		want  [][]string
		never string
	}{
		{
			name:  "http url and body",
			nodes: envNode("r", "http.url = \"https://example.com/$SKY_OUTPUT_SCAN\"\nhttp.body = \"$SKY_OUTPUT_SCAN\"", ""),
			want:  [][]string{{`node "r": SKY_OUTPUT_SCAN in http.url, http.body stays literal text`, "; use $scan.output"}},
		},
		{
			name:  "http headers",
			nodes: envNode("r", "http.url = \"https://example.com\"\nhttp.headers = {\"X-B\": \"$SKY_OUTPUT_SCAN\", \"X-A\": \"${SKY_OUTPUT_SCAN}\"}", ""),
			want: [][]string{{
				"in http.headers.X-A, http.headers.X-B stays",
				"; http.headers.X-A takes only ${env:NAME}; http.headers.X-B takes only ${env:NAME}, so no node output can go there",
			}},
			never: "$scan.output",
		},
		{name: "eval source", nodes: envNode("r", "eval.source = \"$SKY_OUTPUT_SCAN\"\neval.equals = \"x\"", ""), want: [][]string{{"in eval.source stays", "use $scan.output"}}},
		{name: "strings skyway resolves nothing in", nodes: envNode("r", "eval.source = \"a\"\neval.equals = \"$SKY_OUTPUT_SCAN\"", "") + envNode("c", `cancel.reason = "$SKY_OUTPUT_SCAN"`, "")},
		{
			name:  "until source",
			nodes: envNode("r", "bash = \"echo $SKY_OUTPUT_SCAN\"\nloop.until.eval.source = \"$SKY_OUTPUT_SCAN\""+until, ""),
			want:  [][]string{{"in loop.until.eval.source stays", "use $scan.output"}},
		},
		{
			name:  "until source with own id",
			nodes: envNode("r", "bash = \"echo\"\nloop.until.eval.source = \"$SKY_OUTPUT_R\""+until, ""),
			want:  [][]string{{"use $_loop.output; $_loop.output holds this iteration's output"}},
			never: "output in loop.until.eval.source",
		},
		{
			name:  "own id in loop body and until source",
			nodes: envNode("r", "loop.until.eval.source = \"$SKY_OUTPUT_R\""+until, "$SKY_OUTPUT_R"),
			want: [][]string{{
				"SKY_OUTPUT_R in prompt, loop.until.eval.source stays",
				"use $_loop.output; in the loop body $_loop.output holds the previous iteration and stays literal on the first; in loop.until.eval.source it holds this iteration's output",
			}},
		},
		{
			name:  "invoke vars",
			nodes: envNode("r", "invoke.target = \"child\"\ninvoke.vars = {\"b\": \"$SKY_OUTPUT_SCAN\", \"a\": \"$SKY_OUTPUT_SCAN\"}", ""),
			want:  [][]string{{"in invoke.vars.a, invoke.vars.b stays", "use $scan.output"}},
		},
		{
			name:  "foreach items reference",
			nodes: envNode("r", "foreach.items = \"$SKY_OUTPUT_SCAN\"\nbash = \"echo\"", ""),
			want:  [][]string{{"in foreach.items stays", "use $scan.output"}},
		},
		{
			name:  "foreach entry with a prompt body",
			nodes: envNode("r", items, "{{item}}"),
			want:  [][]string{{"in foreach.items stays", "use $scan.output"}},
		},
		{
			name:  "foreach entry with a bash body",
			nodes: envNode("r", items+"\nbash = \"echo\"", ""),
			want:  [][]string{{"skyway uses a literal foreach.items entry as written, so no node output can go there"}},
			never: "$scan.output",
		},
		{
			name:  "emit payload",
			nodes: envNode("r", emit, "go"),
			want:  [][]string{{"in emit.payload.p stays", "; emit.payload.p takes only {{var}}, so no node output can go there"}},
			never: "$scan.output",
		},
		{
			name:  "emit on a bash node",
			nodes: envNode("r", "bash = \"echo $SKY_OUTPUT_SCAN\"\n"+emit, ""),
			want:  [][]string{{"SKY_OUTPUT_SCAN in emit.payload.p stays"}},
		},
		{
			name:  "emit on a script node",
			nodes: envNode("r", "script = {\"runtime\": \"bun\"}\n"+emit, "process.env.SKY_OUTPUT_SCAN"),
			want:  [][]string{{"SKY_OUTPUT_SCAN in emit.payload.p stays"}},
		},
		{
			name:  "prompt and emit",
			nodes: envNode("r", emit, "$SKY_OUTPUT_SCAN.md"),
			want: [][]string{{
				"in prompt, emit.payload.p stays literal text",
				"; use $scan.output in prompt; $scan.output.md reads JSON field",
				"; emit.payload.p takes only {{var}}",
			}},
		},
		{
			name:  "system_prompt and emit",
			nodes: envNode("r", "system_prompt = \"$SKY_OUTPUT_SCAN\"\n"+emit, "go"),
			want:  [][]string{{"put $scan.output in the node prompt; emit.payload.p takes only"}},
		},
		{
			name:  "when and system_prompt",
			nodes: envNode("r", "when = \"$SKY_OUTPUT_SCAN == 'x'\"\nsystem_prompt = \"$SKY_OUTPUT_SCAN\"", "go"),
			want:  [][]string{{"in system_prompt, when stays", "; use $scan.output in when; skyway does not expand $<id>.output in system_prompt, so put $scan.output in the node prompt"}},
		},
		{
			name:  "no dot note where nothing works",
			nodes: envNode("r", `emit = {"name": "e.done", "payload": {"p": "$SKY_OUTPUT_SCAN.md"}}`, "go"),
			want:  [][]string{{"emit.payload.p takes only"}},
			never: "JSON field",
		},
		{
			name:  "no dot note from a field that gets no reference",
			nodes: envNode("r", `emit = {"name": "e.done", "payload": {"p": "$SKY_OUTPUT_SCAN.md"}}`, "$SKY_OUTPUT_SCAN"),
			want:  [][]string{{"use $scan.output in prompt"}},
			never: "JSON field",
		},
		{
			name:  "no dot note from the own id before the node runs",
			nodes: envNode("r", "when = \"$SKY_OUTPUT_R.md == 'x'\"\nloop.until.bash = \"true\"", "$SKY_OUTPUT_R"),
			want:  [][]string{{"a node has no output of its own yet in when"}},
			never: "JSON field",
		},
		{
			name:  "dot and word in a url",
			nodes: envNode("r", `http.url = "https://example.com/$SKY_OUTPUT_SCAN.json"`, ""),
			want:  [][]string{{`$scan.output.json reads JSON field "json"`}},
		},
		{
			name:  "when on a bash node",
			nodes: envNode("r", "when = \"$SKY_OUTPUT_SCAN == 'x'\"\nbash = \"echo\"", ""),
			want:  [][]string{{"in when stays", "use $scan.output"}},
		},
		{
			name:  "own id in when of a loop",
			nodes: envNode("r", "when = \"$SKY_OUTPUT_R == 'x'\"\nloop.until.bash = \"true\"", "go"),
			want:  [][]string{{"a node has no output of its own yet"}},
			never: "_loop",
		},
		{
			name:  "own id in a loop body and its when",
			nodes: envNode("r", "when = \"$SKY_OUTPUT_R == 'x'\"\nloop.until.bash = \"true\"", "$SKY_OUTPUT_R"),
			want: [][]string{{
				"use $_loop.output in prompt; $_loop.output holds the previous iteration",
				"; a node has no output of its own yet in when",
			}},
		},
		{
			name:  "dot and word in when",
			nodes: envNode("r", "when = \"$SKY_OUTPUT_SCAN.status == 'ok'\"\nbash = \"echo\"", ""),
			want:  [][]string{{`use $scan.output; $scan.output.status reads JSON field "status" of the output, else stays literal, as in a file name`}},
			never: "do not",
		},
		{
			name:  "header asked for as a secret",
			nodes: envNode("r", "http.url = \"https://example.com\"\nhttp.headers = {\"X-T\": \"${env:SKY_OUTPUT_SCAN}\"}", ""),
			want:  [][]string{{"SKY_OUTPUT_SCAN in http.headers.X-T: ${env:NAME} reads declared secrets, not node outputs, so the run refuses to start; http.headers.X-T takes only ${env:NAME}, so no node output can go there"}},
			never: "literal",
		},
		{
			name:  "url and body asked for as a secret",
			nodes: envNode("r", "http.url = \"https://example.com/${env:SKY_OUTPUT_SCAN}.json\"\nhttp.body = \"$SKY_OUTPUT_SCAN\"", ""),
			want:  [][]string{{"in http.url, http.body: ${env:NAME} reads declared secrets, not node outputs, so the run refuses to start; use $scan.output, without ${env:}", `$scan.output.json reads JSON field "json"`}},
			never: "stays literal text",
		},
		{
			name:  "foreach entry with a command body",
			nodes: envNode("r", items+"\ncommand = \"fix\"", ""),
			want:  [][]string{{"in foreach.items stays", "use $scan.output"}},
		},
		{name: "emit on an http node", nodes: envNode("r", "http.url = \"https://example.com\"\n"+emit, ""), want: [][]string{{"in emit.payload.p stays"}}},
		{name: "emit on an approval node", nodes: envNode("r", "approval = {\"prompt\": \"ok?\"}\n"+emit, ""), want: [][]string{{"in emit.payload.p stays"}}},
		{name: "emit on a review node", nodes: envNode("r", "review = {}\n"+emit, ""), want: [][]string{{"in emit.payload.p stays"}}},
		{
			name:  "approval prompt and depends_on",
			nodes: envNode("r", `approval = {"prompt": "$SKY_OUTPUT_SCAN"}`, ""),
			want:  [][]string{{"so no node output can go there; a node listed in depends_on has its output sent to the approver"}},
		},
		{name: "wait prompt gets no depends_on advice", nodes: envNode("r", `wait.prompt = "$SKY_OUTPUT_SCAN"`, ""), want: [][]string{{"wait.prompt"}}, never: "depends_on"},
		{name: "own id in approval prompt", nodes: envNode("r", `approval = {"prompt": "$SKY_OUTPUT_R"}`, ""), want: [][]string{{"approval.prompt as written"}}, never: "depends_on"},
		{
			name:  "wait prompt",
			nodes: envNode("r", `wait.prompt = "$SKY_OUTPUT_SCAN"`, ""),
			want:  [][]string{{"the approver sees wait.prompt as written, so no node output can go there"}},
			never: "$scan.output",
		},
		{
			name:  "approval texts",
			nodes: envNode("r", `approval = {"prompt": "$SKY_OUTPUT_SCAN", "on_reject": {"prompt": "$SKY_OUTPUT_SCAN"}}`, ""),
			want: [][]string{{
				"the approver sees approval.prompt as written",
				"skyway returns approval.on_reject.prompt as written",
			}},
			never: "$scan.output",
		},
		{
			name:  "review base and target",
			nodes: envNode("r", `review = {"base": "$SKY_OUTPUT_SCAN", "target": "$SKY_OUTPUT_SCAN"}`, ""),
			want:  [][]string{{"review.base takes only {{var}}", "review.target takes only {{var}}"}},
			never: "$scan.output",
		},
		{name: "unknown id", nodes: envNode("r", "when = \"$SKY_OUTPUT_NOPE == 'x'\"\nemit = {\"name\": \"e.done\", \"payload\": {\"p\": \"$SKY_OUTPUT_NOPE\"}}", "go")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := lintOutputEnv(t, "env.sky", "secrets = [\"SKY_OUTPUT_SCAN\"]\n", scan+tt.nodes)
			if len(got) != len(tt.want) {
				t.Fatalf("got %d findings, want %d: %+v", len(got), len(tt.want), got)
			}
			for i, subs := range tt.want {
				for _, sub := range subs {
					if !strings.Contains(got[i].Message, sub) {
						t.Errorf("message %q does not contain %q", got[i].Message, sub)
					}
				}
				if n := strings.Count(got[i].Message, "no node output can go there"); n > 1 {
					t.Errorf("message %q says %d times that no output can go there", got[i].Message, n)
				}
				for _, never := range []string{"reaches the model", tt.never} {
					if never != "" && strings.Contains(got[i].Message, never) {
						t.Errorf("message %q must not contain %q", got[i].Message, never)
					}
				}
			}
		})
	}
}
