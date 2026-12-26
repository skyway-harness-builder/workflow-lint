package workflow

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
)

const codePromptOutputEnv = "SKY-WF-119"

var outputEnvRe = regexp.MustCompile(`\bSKY_OUTPUT_(\w+)`)

// modelField is one text of a workflow that skyway sends to a model.
type modelField struct {
	name     string
	text     string
	expanded bool // skyway substitutes $<id>.output in it
}

// lintOutputEnvInPrompts flags SKY_OUTPUT_<ID> in text a model receives
// (SKY-WF-119, warning). skyway sets those variables for bash and script
// subprocesses only, so the model reads the name and never the output. Only
// ids of this workflow count. Command files are not read.
func lintOutputEnvInPrompts(wf *Workflow) []Diagnostic {
	ids := map[string][]string{} // SKY_OUTPUT_ suffix, as skyway maps it
	for i := range wf.Nodes {
		id := wf.Nodes[i].ID
		suffix := strings.ToUpper(strings.ReplaceAll(id, "-", "_"))
		ids[suffix] = append(ids[suffix], id)
	}

	var diags []Diagnostic
	if h := wf.Hooks.PreToolUse; h != nil {
		fields := []modelField{{name: "hooks.pre_tool_use.inject", text: h.Inject}}
		diags = outputEnvFindings("workflow", "a node prompt", fields, ids)
	}
	for i := range wf.Nodes {
		n := &wf.Nodes[i]
		fields, elsewhere := modelFields(n)
		diags = append(diags, outputEnvFindings(fmt.Sprintf("node %q", n.ID), elsewhere, fields, ids)...)
	}
	return diags
}

// modelFields lists the texts of n that skyway sends to a model, and names the
// place where $<id>.output does expand for that kind of node. It mirrors
// skyway's internal/runner: a field the runner drops for a kind is not listed.
func modelFields(n *Node) (fields []modelField, elsewhere string) {
	if n.Bash != "" || n.BashFile != "" || n.Script != nil {
		return nil, ""
	}
	prompt := modelField{name: "prompt", text: n.Prompt, expanded: true}
	system := modelField{name: "system_prompt", text: n.SystemPrompt}
	var format modelField
	if n.OutputFormat != nil {
		format = modelField{name: "output_format", text: fmt.Sprint(n.OutputFormat)}
	}
	workers := func(list string, ws []SpawnWorker) {
		for _, w := range ws {
			fields = append(fields, modelField{name: fmt.Sprintf("%s[%s].prompt", list, w.ID), text: w.Prompt, expanded: true})
		}
	}
	hooks := func() {
		for _, event := range slices.Sorted(maps.Keys(n.Hooks)) {
			for _, h := range n.Hooks[event] {
				fields = append(fields, modelField{name: "hooks." + event, text: h.Response})
			}
		}
	}

	switch n.NodeType() {
	case "prompt", "command", "foreach":
		fields = []modelField{prompt, system, format}
		hooks()
		return fields, "the node prompt"
	case "loop":
		// A loop body gets neither system_prompt nor node hooks.
		return []modelField{prompt, format}, "the node prompt"
	case "spawn":
		workers("spawn.workers", n.Spawn.Workers)
		fields = append(fields, modelField{name: "spawn.continue_prompt", text: n.Spawn.ContinuePrompt}, system)
		return fields, "a worker prompt"
	case "council":
		workers("council.members", n.Council.Members)
		fields = append(fields, modelField{name: "council.synthesis", text: n.Council.Synthesis}, system)
		return fields, "a member prompt"
	case "review":
		// The runner builds the prompt itself and drops the ∆ block.
		fields = []modelField{system, format}
		hooks()
		return fields, "a prompt node"
	}
	return nil, ""
}

// outputEnvFindings returns one warning per variable that names a node, across
// all the fields of one subject.
func outputEnvFindings(subject, elsewhere string, fields []modelField, ids map[string][]string) []Diagnostic {
	var suffixes []string
	found := map[string][]string{}   // suffix -> fields holding it
	literal := map[string][]string{} // those where $<id>.output does not expand
	for _, f := range fields {
		for _, m := range outputEnvRe.FindAllStringSubmatch(f.text, -1) {
			suffix := m[1]
			if ids[suffix] == nil || slices.Contains(found[suffix], f.name) {
				continue
			}
			if found[suffix] == nil {
				suffixes = append(suffixes, suffix)
			}
			found[suffix] = append(found[suffix], f.name)
			if !f.expanded {
				literal[suffix] = append(literal[suffix], f.name)
			}
		}
	}

	var diags []Diagnostic
	for _, suffix := range suffixes {
		refs := make([]string, len(ids[suffix]))
		for i, id := range ids[suffix] {
			refs[i] = "$" + id + ".output"
		}
		fix := "use " + strings.Join(refs, " or ")
		if l := literal[suffix]; l != nil {
			fix = fmt.Sprintf("skyway does not expand $<id>.output in %s, so put %s in %s",
				strings.Join(l, ", "), strings.Join(refs, " or "), elsewhere)
		}
		diags = append(diags, Diagnostic{
			Code:     codePromptOutputEnv,
			Severity: "warning",
			Message: fmt.Sprintf("%s: SKY_OUTPUT_%s in %s reaches the model as literal text (only bash and script get SKY_OUTPUT_*); %s",
				subject, suffix, strings.Join(found[suffix], ", "), fix),
		})
	}
	return diags
}
