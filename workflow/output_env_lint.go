package workflow

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
)

const codePromptOutputEnv = "SKY-WF-119"

var (
	outputEnvRe = regexp.MustCompile(`\bSKY_OUTPUT_(\w+)`)
	// What skyway reads as a JSON field path when it follows $<id>.output.
	fieldPathRe = regexp.MustCompile(`^\.([\w-]+)`)
)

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
		diags = outputEnvFindings("workflow", "a node prompt", &Node{}, fields, ids)
	}
	for i := range wf.Nodes {
		n := &wf.Nodes[i]
		fields, elsewhere := modelFields(n)
		diags = append(diags, outputEnvFindings(fmt.Sprintf("node %q", n.ID), elsewhere, n, fields, ids)...)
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
	// runner = "skylence" passes the prompt and nothing else. Spawn and council
	// workers do not inherit it, so it changes nothing for them.
	promptOnly := n.Runner == "skylence" && n.Spawn == nil && n.Council == nil
	if promptOnly {
		system, format = modelField{}, modelField{}
	}
	workers := func(list string, ws []SpawnWorker) {
		for _, w := range ws {
			fields = append(fields, modelField{name: fmt.Sprintf("%s[%s].prompt", list, w.ID), text: w.Prompt, expanded: true})
		}
	}
	hooks := func() {
		if promptOnly {
			return
		}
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
// all the fields of one subject. self is the node holding the fields.
func outputEnvFindings(subject, elsewhere string, self *Node, fields []modelField, ids map[string][]string) []Diagnostic {
	var suffixes []string
	found := map[string][]string{}   // suffix -> fields holding it
	literal := map[string][]string{} // those where $<id>.output does not expand
	dotted := map[string]string{}    // word a replaced reference would read as a JSON field
	for _, f := range fields {
		for _, m := range outputEnvRe.FindAllStringSubmatchIndex(f.text, -1) {
			suffix := f.text[m[2]:m[3]]
			if ids[suffix] == nil {
				continue
			}
			if f.expanded && dotted[suffix] == "" {
				dotted[suffix] = fieldAfter(f.text[:m[0]], f.text[m[1]:])
			}
			if slices.Contains(found[suffix], f.name) {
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
		var refs []string
		for _, id := range ids[suffix] {
			if id != self.ID {
				refs = append(refs, "$"+id+".output")
			}
		}
		ownLoop := refs == nil && self.Loop != nil
		if ownLoop {
			refs = []string{"$_loop.output"}
		}
		ref := strings.Join(refs, " or ")
		var fix string
		switch l := literal[suffix]; {
		case refs == nil:
			fix = "a node has no output of its own yet"
		case l != nil:
			fix = fmt.Sprintf("skyway does not expand $<id>.output in %s, so put %s in %s",
				strings.Join(l, ", "), ref, elsewhere)
		default:
			fix = "use " + ref
		}
		if ownLoop {
			fix += "; $_loop.output holds the previous iteration and stays literal on the first"
		}
		if w := dotted[suffix]; w != "" && refs != nil {
			fix += fmt.Sprintf("; %s.%s is read as JSON field %q and stays literal, so do not follow the reference directly with a dot and a word", refs[0], w, w)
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

// fieldAfter returns the word that would follow $<id>.output once the variable
// between before and after is replaced by it, or "".
func fieldAfter(before, after string) string {
	if strings.HasSuffix(before, "${") {
		after = strings.TrimPrefix(after, "}")
	}
	if m := fieldPathRe.FindStringSubmatch(after); m != nil {
		return m[1]
	}
	return ""
}
