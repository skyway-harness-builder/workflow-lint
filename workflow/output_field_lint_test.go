package workflow

import (
	"fmt"
	"strings"
	"testing"
)

func TestLintOutputFields(t *testing.T) {
	const (
		open   = `{"type": "object", "properties": {"title": {"type": "string"}, "meta": {"type": "object", "properties": {"lang": {}}, "additionalProperties": false}, "tags": {"type": "array"}, "any": {}, "yes": true}}`
		closed = `{"type": "object", "properties": {"title": {}, "body": {}}, "additionalProperties": false}`
	)
	// plan answers in the format; then the nodes that read it.
	plan := func(format string) string { return envNode("plan", "output_format = "+format, "plan it") }
	reads := func(ref string) string { return envNode("r", `depends_on = ["plan"]`, "read "+ref+".") }
	tests := []struct {
		name     string
		nodes    string
		severity string
		want     []string // one entry per finding: what its message must hold
	}{
		{"known field", plan(closed) + reads("$plan.output.title"), "", nil},
		{"whole output", plan(closed) + reads("$plan.output"), "", nil},
		{"closed schema", plan(closed) + reads("$plan.output.titel"), "", []string{`node "r": $plan.output.titel in prompt: in the output_format of node "plan" the output has no field "titel"; known fields: body, title`}},
		{"schema that does not say", plan(open) + reads("$plan.output.titel"), "warning", []string{`no field "titel"; known fields: any, meta, tags, title, yes. If it can have other fields, set "additionalProperties": true there`}},
		{"nested field", plan(open) + reads("$plan.output.meta.lang"), "", nil},
		{"nested typo", plan(open) + reads("$plan.output.meta.lnag"), "", []string{`"meta" has no field "lnag"; known fields: lang`}},
		{"field of text", plan(open) + reads("$plan.output.title.md"), "", []string{`"title" has type string, so it has no field "md"`}},
		{"index of a list", plan(open) + reads("$plan.output.tags.0"), "", []string{`"tags" has type array, so it has no field "0"`}},
		{"field of anything", plan(open) + reads("$plan.output.any.x $plan.output.yes.x"), "", nil},
		{"output that is a list", plan(`{"type": "array", "items": {}}`) + reads("$plan.output.title"), "", []string{`the output has type array, so it has no field "title"`}},
		{"object or null", plan(`{"type": ["object", "null"], "properties": {"a": {}}, "additionalProperties": false}`) + reads("$plan.output.a $plan.output.b"), "", []string{`no field "b"; known fields: a`}},
		{"text or null", plan(`{"type": ["string", "null"]}`) + reads("$plan.output.a"), "", []string{`type string or null`}},
		{"no fields at all", plan(`{"type": "object", "additionalProperties": false}`) + reads("$plan.output.a"), "", []string{`the output has no fields`}},
		{"no fields named", plan(`{"type": "object"}`) + reads("$plan.output.a"), "", nil},
		{"other fields allowed", plan(`{"properties": {"a": {}}, "additionalProperties": true}`) + reads("$plan.output.b"), "", nil},
		{"other fields of a type", plan(`{"properties": {"a": {}}, "additionalProperties": {"type": "string"}}`) + reads("$plan.output.b"), "", nil},
		{"composed schema", plan(`{"properties": {"a": {}}, "anyOf": [{"properties": {"b": {}}}]}`) + reads("$plan.output.b"), "", nil},
		{"no output_format", envNode("plan", "", "plan it") + reads("$plan.output.b"), "", nil},
		{"unknown node", plan(closed) + reads("$plam.output.b"), "", nil},
		{"output_format that nothing reads", envNode("plan", "bash = \"echo '{}'\"\noutput_format = "+closed, "") + reads("$plan.output.b"), "", nil},
		{"foreach gives a list of answers", envNode("plan", "foreach.items = [\"a\"]\noutput_format = "+closed, "plan {{item}}") + reads("$plan.output.b"), "", nil},
		{"bash text", plan(closed) + envNode("r", `bash = "echo '$plan.output.b'"`, ""), "", nil},
		{"when", plan(closed) + envNode("r", "depends_on = [\"plan\"]\nwhen = \"$plan.output.b == 'x'\"\nbash = \"true\"", ""), "", []string{"$plan.output.b in when"}},
		{"one finding for a node", plan(closed) + envNode("r", "depends_on = [\"plan\"]\nwhen = \"$plan.output.b == 'x'\"", "$plan.output.b and $plan.output.b, $plan.output.c"), "", []string{"$plan.output.b in prompt, when", "$plan.output.c in prompt"}},
		{"http and invoke", plan(closed) + envNode("h", `http = {"url": "https://x.test/$plan.output.b", "method": "GET"}`, "") + envNode("i", `invoke = {"target": "other", "vars": {"v": "$plan.output.b"}}`, ""), "", []string{"in http.url", "in invoke.vars.v"}},
		{"own output of a loop", envNode("r", "loop = {\"max\": 2, \"until\": {\"eval\": {\"source\": \"$_loop.output.dnoe\", \"equals\": \"yes\"}}}\noutput_format = "+strings.Replace(closed, "title", "done", 1), "last time: $_loop.output.done"), "", []string{`$_loop.output.dnoe in loop.until.eval.source: in the output_format of node "r"`}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			diags := LintBytes("w.sky", []byte("⊕meta⊕\nname = \"fields\"\n⊕⊕\n\n"+tt.nodes))
			got := codeDiags(diags, "SKY-WF-123")
			for _, d := range diags {
				if d.Severity == "" && d.Code != "SKY-WF-123" {
					t.Fatalf("unexpected blocking diagnostic: %+v", d)
				}
			}
			if len(got) != len(tt.want) {
				t.Fatalf("got %+v, want %d findings", got, len(tt.want))
			}
			for i, want := range tt.want {
				if !strings.Contains(got[i].Message, want) || got[i].Severity != tt.severity {
					t.Errorf("got %s, want severity %q and %q", fmt.Sprintf("%q %s", got[i].Severity, got[i].Message), tt.severity, want)
				}
			}
		})
	}
}
