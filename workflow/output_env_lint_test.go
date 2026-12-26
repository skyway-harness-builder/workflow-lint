package workflow

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// envNode renders one node: its config lines and, when body is set, its ∆ block.
func envNode(id, config, body string) string {
	s := "§" + id + "§\n" + config + "\n§§\n\n"
	if body != "" {
		s += "∆" + id + "∆\n" + body + "\n∆∆\n\n"
	}
	return s
}

func lintOutputEnv(t *testing.T, path, meta, nodes string) []Diagnostic {
	t.Helper()
	diags := LintBytes(path, []byte("⊕meta⊕\nname = \"env\"\n"+meta+"⊕⊕\n\n"+nodes))
	for _, d := range diags {
		if d.Severity == "" {
			t.Fatalf("unexpected blocking diagnostic: %+v", d)
		}
	}
	return codeDiags(diags, "SKY-WF-119")
}

func TestLintOutputEnvInPrompts(t *testing.T) {
	scan := envNode("scan", `bash = "echo hi"`, "")
	loose := "claude.isolation = \"loose\"\n"
	format := `output_format = {"type": "object", "description": "SKY_OUTPUT_SCAN"}`
	tests := []struct {
		name  string
		meta  string
		nodes string
		want  [][]string // one entry per finding: substrings its message must hold
		never string     // substring no message may hold
	}{
		{name: "bare", nodes: envNode("r", "", "read SKY_OUTPUT_SCAN"), want: [][]string{{`node "r"`, "SKY_OUTPUT_SCAN in prompt", "use $scan.output"}}},
		{name: "dollar", nodes: envNode("r", "", "read $SKY_OUTPUT_SCAN"), want: [][]string{{"use $scan.output"}}},
		{name: "braces", nodes: envNode("r", "", "read ${SKY_OUTPUT_SCAN}"), want: [][]string{{"use $scan.output"}}},
		{name: "once per node and id", nodes: envNode("r", "", "$SKY_OUTPUT_SCAN ${SKY_OUTPUT_SCAN}\nSKY_OUTPUT_SCAN"), want: [][]string{{"use $scan.output"}}},
		{name: "once per node", nodes: envNode("r", "", "$SKY_OUTPUT_SCAN") + envNode("s", "", "$SKY_OUTPUT_SCAN"), want: [][]string{{`node "r"`}, {`node "s"`}}},
		{name: "dashed id", nodes: envNode("code-scan", `bash = "echo"`, "") + envNode("r", "", "$SKY_OUTPUT_CODE_SCAN"), want: [][]string{{"use $code-scan.output"}}},
		{name: "colliding ids", nodes: envNode("a-b", `bash = "echo"`, "") + envNode("a_b", `bash = "echo"`, "") + envNode("r", "", "$SKY_OUTPUT_A_B"), want: [][]string{{"$a-b.output or $a_b.output"}}},
		{name: "unknown id", nodes: envNode("r", "", "$SKY_OUTPUT_NOPE and SKY_OUTPUT_<ID>")},
		{name: "longer name", nodes: envNode("r", "", "$SKY_OUTPUT_SCANNER $SKY_OUTPUT_SCAN_2 MY_SKY_OUTPUT_SCAN $SKY_OUTPUT_scan")},
		{name: "bash", nodes: envNode("r", `bash = "echo $SKY_OUTPUT_SCAN"`, "")},
		{name: "script", nodes: envNode("r", `script = {"runtime": "bun"}`, "console.log(process.env.SKY_OUTPUT_SCAN)")},
		{name: "foreach script", nodes: envNode("r", "foreach.items = [\"a\"]\nscript = {\"runtime\": \"bun\"}\nsystem_prompt = \"$SKY_OUTPUT_SCAN\"", "")},
		{name: "loop bash", nodes: envNode("r", "loop.until.bash = \"true\"\nbash = \"echo $SKY_OUTPUT_SCAN\"", "")},
		{
			name:  "approver text",
			nodes: envNode("r", `approval = {"prompt": "$SKY_OUTPUT_SCAN", "on_reject": {"prompt": "$SKY_OUTPUT_SCAN"}}`, "") + envNode("w", `wait.prompt = "$SKY_OUTPUT_SCAN"`, ""),
			want:  [][]string{{`node "r"`, "the approver sees approval.prompt as written"}, {`node "w"`, "the approver sees wait.prompt as written"}},
			never: "reaches the model",
		},
		{name: "loop", nodes: envNode("r", `loop.until.bash = "true"`, "$SKY_OUTPUT_SCAN"), want: [][]string{{"use $scan.output"}}},
		{name: "foreach", nodes: envNode("r", `foreach.items = ["a"]`, "$SKY_OUTPUT_SCAN"), want: [][]string{{"use $scan.output"}}},
		{
			name:  "spawn worker",
			nodes: envNode("r", `spawn.workers = [{"id": "x", "prompt": "$SKY_OUTPUT_SCAN"}, {"id": "y", "prompt": "$SKY_OUTPUT_SCAN"}]`, ""),
			want:  [][]string{{"spawn.workers[x].prompt, spawn.workers[y].prompt", "use $scan.output"}},
		},
		{
			name:  "spawn continue_prompt",
			nodes: envNode("r", "spawn.workers = [{\"id\": \"x\", \"prompt\": \"go\"}]\nspawn.continue_prompt = \"$SKY_OUTPUT_SCAN\"", ""),
			want:  [][]string{{"does not expand $<id>.output in spawn.continue_prompt", "$scan.output in a worker prompt"}},
		},
		{
			name:  "council",
			nodes: envNode("r", "council.members = [{\"id\": \"x\", \"prompt\": \"$SKY_OUTPUT_SCAN\"}]\ncouncil.synthesis = \"sum\"", ""),
			want:  [][]string{{"council.members[x].prompt", "use $scan.output"}},
		},
		{
			name:  "council synthesis",
			nodes: envNode("r", "council.members = [{\"id\": \"x\", \"prompt\": \"go\"}]\ncouncil.synthesis = \"$SKY_OUTPUT_SCAN\"", ""),
			want:  [][]string{{"does not expand $<id>.output in council.synthesis", "$scan.output in a member prompt"}},
		},
		{
			name:  "system_prompt",
			nodes: envNode("r", `system_prompt = "$SKY_OUTPUT_SCAN"`, "go"),
			want:  [][]string{{"does not expand $<id>.output in system_prompt", "$scan.output in the node prompt"}},
		},
		{
			name:  "prompt and system_prompt",
			nodes: envNode("r", `system_prompt = "$SKY_OUTPUT_SCAN"`, "$SKY_OUTPUT_SCAN"),
			want:  [][]string{{"in prompt, system_prompt", "does not expand $<id>.output in system_prompt"}},
		},
		{name: "loop drops system_prompt", nodes: envNode("r", "loop.until.bash = \"true\"\nsystem_prompt = \"$SKY_OUTPUT_SCAN\"", "go")},
		{
			name:  "output_format",
			nodes: envNode("r", `output_format = {"type": "object", "description": "first\nSKY_OUTPUT_SCAN"}`, "go"),
			want:  [][]string{{"does not expand $<id>.output in output_format"}},
		},
		{
			name:  "node hook",
			meta:  loose,
			nodes: envNode("r", `hooks = {"pre_tool_use": [{"response": "see $SKY_OUTPUT_SCAN"}]}`, "go"),
			want:  [][]string{{"does not expand $<id>.output in hooks.pre_tool_use"}},
		},
		{
			name:  "workflow hook",
			meta:  loose + "hooks.pre_tool_use.inject = \"$SKY_OUTPUT_SCAN\"\n",
			nodes: envNode("r", "", "go"),
			want:  [][]string{{"workflow: SKY_OUTPUT_SCAN in hooks.pre_tool_use.inject", "$scan.output in a node prompt"}},
		},
		{
			name:  "review",
			nodes: envNode("r", "review = {}\nsystem_prompt = \"$SKY_OUTPUT_SCAN\"", "ignored $SKY_OUTPUT_SCAN"),
			want:  [][]string{{"in system_prompt reaches", "$scan.output in a prompt node"}},
		},
		{name: "command node", nodes: envNode("r", `command = "fix"`, "$SKY_OUTPUT_SCAN"), want: [][]string{{"in prompt", "use $scan.output"}}},
		{
			name:  "spawn system_prompt",
			nodes: envNode("r", "spawn.workers = [{\"id\": \"x\", \"prompt\": \"go\"}]\nsystem_prompt = \"$SKY_OUTPUT_SCAN\"", ""),
			want:  [][]string{{"does not expand $<id>.output in system_prompt", "$scan.output in a worker prompt"}},
		},
		{
			name:  "council system_prompt",
			nodes: envNode("r", "council.members = [{\"id\": \"x\", \"prompt\": \"go\"}]\ncouncil.synthesis = \"sum\"\nsystem_prompt = \"$SKY_OUTPUT_SCAN\"", ""),
			want:  [][]string{{"does not expand $<id>.output in system_prompt", "$scan.output in a member prompt"}},
		},
		{
			name:  "loop output_format",
			nodes: envNode("r", "loop.until.bash = \"true\"\n"+format, "go"),
			want:  [][]string{{"in output_format"}},
		},
		{name: "review output_format", nodes: envNode("r", "review = {}\n"+format, ""), want: [][]string{{"in output_format"}}},
		{name: "loop bash config", nodes: envNode("r", "loop.until.bash = \"true\"\nbash = \"echo\"\n"+format, "")},
		{name: "foreach bash config", nodes: envNode("r", "foreach.items = [\"a\"]\nbash = \"echo\"\nsystem_prompt = \"$SKY_OUTPUT_SCAN\"", "")},
		{
			name:  "dot and word",
			nodes: envNode("r", "", "open blog/$SKY_OUTPUT_SCAN.md now"),
			want:  [][]string{{"use $scan.output", `$scan.output.md is read as JSON field "md" and stays literal`, "directly with a dot and a word"}},
		},
		{
			name:  "braces then dot and word",
			nodes: envNode("r", "", "${SKY_OUTPUT_SCAN}.md"),
			want:  [][]string{{`$scan.output.md is read as JSON field "md"`}},
		},
		{
			name:  "later occurrence has dot and word",
			nodes: envNode("r", "", "$SKY_OUTPUT_SCAN into blog/$SKY_OUTPUT_SCAN.md"),
			want:  [][]string{{`$scan.output.md is read as JSON field "md"`}},
		},
		{
			name:  "dot and word where nothing expands",
			nodes: envNode("r", `system_prompt = "blog/$SKY_OUTPUT_SCAN.md"`, "go"),
			want:  [][]string{{"does not expand $<id>.output in system_prompt", `$scan.output.md is read as JSON field "md"`}},
		},
		{name: "own id then dot and word", nodes: envNode("r", "", "$SKY_OUTPUT_R.md"), want: [][]string{{"a node has no output of its own yet"}}, never: "JSON field"},
		{
			name:  "one of two colliding ids",
			nodes: envNode("a_b", `bash = "echo"`, "") + envNode("a-b", "", "$SKY_OUTPUT_A_B"),
			want:  [][]string{{`node "a-b"`, "use $a_b.output"}},
			never: "$a-b.output",
		},
		{
			name:  "skylence council keeps system_prompt",
			nodes: envNode("r", "runner = \"skylence\"\ncouncil.members = [{\"id\": \"x\", \"prompt\": \"go\"}]\ncouncil.synthesis = \"sum\"\nsystem_prompt = \"$SKY_OUTPUT_SCAN\"", ""),
			want:  [][]string{{"in system_prompt"}},
		},
		{name: "dot and digit", nodes: envNode("r", "", "v$SKY_OUTPUT_SCAN.2"), want: [][]string{{`JSON field "2"`}}},
		{name: "dot and dash", nodes: envNode("r", "", "$SKY_OUTPUT_SCAN.-old"), want: [][]string{{`JSON field "-old"`}}},
		{name: "dot and underscore", nodes: envNode("r", "", "$SKY_OUTPUT_SCAN._v2"), want: [][]string{{`JSON field "_v2"`}}},
		{name: "sentence end", nodes: envNode("r", "", "read $SKY_OUTPUT_SCAN. Then stop."), want: [][]string{{"use $scan.output"}}, never: "JSON field"},
		{
			name:  "own id in a loop",
			nodes: envNode("r", `loop.until.bash = "true"`, "$SKY_OUTPUT_R"),
			want:  [][]string{{"use $_loop.output; $_loop.output holds the previous iteration and stays literal on the first"}},
			never: "$r.output",
		},
		{name: "own id", nodes: envNode("r", "", "$SKY_OUTPUT_R"), want: [][]string{{"a node has no output of its own yet"}}, never: "$r.output"},
		{name: "own id in system_prompt", nodes: envNode("r", `system_prompt = "$SKY_OUTPUT_R"`, "go"), want: [][]string{{"a node has no output of its own yet"}}, never: "$r.output"},
		{
			name:  "own id then dot and word in a loop body",
			nodes: envNode("r", `loop.until.bash = "true"`, "$SKY_OUTPUT_R.md"),
			want:  [][]string{{`$_loop.output.md is read as JSON field "md"`}},
		},
		{
			name:  "own id twice in a loop body",
			nodes: envNode("r", "loop.until.bash = \"true\"\noutput_format = {\"description\": \"$SKY_OUTPUT_R\"}", "$SKY_OUTPUT_R"),
			want:  [][]string{{"so put $_loop.output in the node prompt; $_loop.output holds"}},
			never: "on the first; $_loop.output",
		},
		{
			name:  "skylence prompt",
			nodes: envNode("r", "runner = \"skylence\"\nsystem_prompt = \"$SKY_OUTPUT_SCAN\"", "$SKY_OUTPUT_SCAN"),
			want:  [][]string{{"SKY_OUTPUT_SCAN in prompt reaches"}},
			never: "system_prompt",
		},
		{
			name:  "skylence drops the rest",
			meta:  loose,
			nodes: envNode("r", "runner = \"skylence\"\nsystem_prompt = \"$SKY_OUTPUT_SCAN\"\nhooks = {\"pre_tool_use\": [{\"response\": \"$SKY_OUTPUT_SCAN\"}]}\n"+format, "go"),
		},
		{name: "skylence loop", nodes: envNode("r", "runner = \"skylence\"\nloop.until.bash = \"true\"\n"+format, "go")},
		{
			name:  "skylence spawn keeps system_prompt",
			nodes: envNode("r", "runner = \"skylence\"\nspawn.workers = [{\"id\": \"x\", \"prompt\": \"go\"}]\nsystem_prompt = \"$SKY_OUTPUT_SCAN\"", ""),
			want:  [][]string{{"in system_prompt"}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := lintOutputEnv(t, "env.sky", tt.meta, scan+tt.nodes)
			if len(got) != len(tt.want) {
				t.Fatalf("got %d findings, want %d: %+v", len(got), len(tt.want), got)
			}
			for i, subs := range tt.want {
				if got[i].Severity != "warning" {
					t.Errorf("severity = %q, want warning", got[i].Severity)
				}
				for _, sub := range subs {
					if !strings.Contains(got[i].Message, sub) {
						t.Errorf("message %q does not contain %q", got[i].Message, sub)
					}
				}
				if tt.never != "" && strings.Contains(got[i].Message, tt.never) {
					t.Errorf("message %q must not contain %q", got[i].Message, tt.never)
				}
			}
		})
	}
}

func TestLintOutputEnvBashFile(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "run.sh"), []byte("#!/bin/bash\necho \"$SKY_OUTPUT_SCAN\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	nodes := envNode("scan", `bash = "echo hi"`, "") + envNode("r", `bash_file = "./run.sh"`, "")
	if got := lintOutputEnv(t, filepath.Join(dir, "workflow.sky"), "", nodes); len(got) != 0 {
		t.Fatalf("got %+v, want no SKY-WF-119", got)
	}
}
