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

// secretOpen starts a secret reference, ${env:NAME}.
const secretOpen = "${env:"

// envField is one text of a workflow that no bash or script process runs:
// skyway sends it to a model, or resolves or shows it itself.
type envField struct {
	name     string
	text     string
	model    bool // skyway sends it to a model
	expanded bool // skyway substitutes $<id>.output in it
	// never says what the field takes instead, when no reference to a node
	// output can reach it.
	never string
	// ownLoop says what $_loop.output holds there, when the field can read the
	// output of its own loop node.
	ownLoop string
	// secrets: skyway expands ${env:NAME} in it. asked: the variable stands
	// there as such a NAME, which skyway reads as a secret.
	secrets, asked bool
	// hint is how the output of another node still gets to the reader.
	hint string
}

const (
	loopBodyOutput  = "holds the previous iteration and stays literal on the first"
	loopUntilOutput = "holds this iteration's output"
)

// lintOutputEnvVars flags SKY_OUTPUT_<ID> in text a model receives and in the
// fields skyway resolves or shows itself (SKY-WF-119, warning). skyway sets
// those variables for bash and script subprocesses only, so anywhere else the
// name stays and the output never arrives. Only ids of this workflow count.
// Command files are not read.
func lintOutputEnvVars(wf *Workflow) []Diagnostic {
	ids := map[string][]string{} // SKY_OUTPUT_ suffix, as skyway maps it
	for i := range wf.Nodes {
		id := wf.Nodes[i].ID
		suffix := strings.ToUpper(strings.ReplaceAll(id, "-", "_"))
		ids[suffix] = append(ids[suffix], id)
	}

	var diags []Diagnostic
	if h := wf.Hooks.PreToolUse; h != nil {
		fields := []envField{{name: "hooks.pre_tool_use.inject", text: h.Inject, model: true}}
		diags = outputEnvFindings("workflow", "a node prompt", &Node{}, fields, ids)
	}
	for i := range wf.Nodes {
		n := &wf.Nodes[i]
		fields, elsewhere := modelFields(n)
		fields = append(fields, configFields(n)...)
		diags = append(diags, outputEnvFindings(fmt.Sprintf("node %q", n.ID), elsewhere, n, fields, ids)...)
	}
	return diags
}

// modelFields lists the texts of n that skyway sends to a model, and names the
// place where $<id>.output does expand for that kind of node. It mirrors
// skyway's internal/runner: a field the runner drops for a kind is not listed.
func modelFields(n *Node) (fields []envField, elsewhere string) {
	if n.Bash != "" || n.BashFile != "" || n.Script != nil {
		return nil, ""
	}
	prompt := envField{name: "prompt", text: n.Prompt, model: true, expanded: true}
	system := envField{name: "system_prompt", text: n.SystemPrompt, model: true}
	var format envField
	if n.OutputFormat != nil {
		format = envField{name: "output_format", text: fmt.Sprint(n.OutputFormat), model: true}
	}
	// runner = "skylence" passes the prompt and nothing else. Spawn and council
	// workers do not inherit it, so it changes nothing for them.
	promptOnly := n.Runner == "skylence" && n.Spawn == nil && n.Council == nil
	if promptOnly {
		system, format = envField{}, envField{}
	}
	workers := func(list string, ws []SpawnWorker) {
		for _, w := range ws {
			fields = append(fields, envField{name: fmt.Sprintf("%s[%s].prompt", list, w.ID), text: w.Prompt, model: true, expanded: true})
		}
	}
	hooks := func() {
		if promptOnly {
			return
		}
		for _, event := range slices.Sorted(maps.Keys(n.Hooks)) {
			for _, h := range n.Hooks[event] {
				fields = append(fields, envField{name: "hooks." + event, text: h.Response, model: true})
			}
		}
	}

	switch n.NodeType() {
	case "prompt", "command", "foreach":
		fields = []envField{prompt, system, format}
		hooks()
		return fields, "the node prompt"
	case "loop":
		// A loop body gets neither system_prompt nor node hooks.
		prompt.ownLoop, format.ownLoop = loopBodyOutput, loopBodyOutput
		return []envField{prompt, format}, "the node prompt"
	case "spawn":
		workers("spawn.workers", n.Spawn.Workers)
		fields = append(fields, envField{name: "spawn.continue_prompt", text: n.Spawn.ContinuePrompt, model: true}, system)
		return fields, "a worker prompt"
	case "council":
		workers("council.members", n.Council.Members)
		fields = append(fields, envField{name: "council.synthesis", text: n.Council.Synthesis, model: true}, system)
		return fields, "a member prompt"
	case "review":
		// The runner builds the prompt itself and drops the ∆ block.
		fields = []envField{system, format}
		hooks()
		return fields, "a prompt node"
	}
	return nil, ""
}

// configFields lists the other texts of n: the ones skyway resolves or shows
// itself, whatever the node runs. It mirrors skyway's internal/runner too.
// Strings in which skyway resolves nothing (eval.equals, cancel.reason, a lock
// key) are not listed.
func configFields(n *Node) []envField {
	resolved := func(name, text string) envField {
		return envField{name: name, text: text, expanded: true}
	}
	takes := func(name, text, what string) envField {
		return envField{name: name, text: text, never: name + " takes only " + what}
	}
	asWritten := func(name, text, who string) envField {
		return envField{name: name, text: text, never: who + " " + name + " as written"}
	}
	withSecrets := func(f envField) envField {
		f.secrets = true
		return f
	}
	fields := []envField{resolved("when", n.When)}
	switch n.NodeType() {
	case "http":
		fields = append(fields, withSecrets(resolved("http.url", n.HTTP.URL)), withSecrets(resolved("http.body", n.HTTP.Body)))
		for _, k := range slices.Sorted(maps.Keys(n.HTTP.Headers)) {
			fields = append(fields, withSecrets(takes("http.headers."+k, n.HTTP.Headers[k], "${env:NAME}")))
		}
	case "eval":
		fields = append(fields, resolved("eval.source", n.Eval.Source))
	case "loop":
		if e := n.Loop.Until.Eval; e != nil {
			f := resolved("loop.until.eval.source", e.Source)
			f.ownLoop = loopUntilOutput
			fields = append(fields, f)
		}
	case "invoke":
		for _, k := range slices.Sorted(maps.Keys(n.Invoke.Vars)) {
			fields = append(fields, resolved("invoke.vars."+k, n.Invoke.Vars[k]))
		}
	case "wait":
		fields = append(fields, asWritten("wait.prompt", n.Wait.Prompt, "the approver sees"))
	case "approval":
		prompt := asWritten("approval.prompt", n.Approval.Prompt, "the approver sees")
		prompt.hint = "a node listed in depends_on has its output sent to the approver"
		fields = append(fields, prompt)
		if r := n.Approval.OnReject; r != nil {
			fields = append(fields, asWritten("approval.on_reject.prompt", r.Prompt, "skyway returns"))
		}
	case "review":
		fields = append(fields, takes("review.base", n.Review.Base, "{{var}}"), takes("review.target", n.Review.Target, "{{var}}"))
	}
	if n.Foreach != nil {
		fields = append(fields, foreachFields(n)...)
	}
	if n.Emit != nil {
		for _, k := range slices.Sorted(maps.Keys(n.Emit.Payload)) {
			fields = append(fields, takes("emit.payload."+k, n.Emit.Payload[k], "{{var}}"))
		}
	}
	return fields
}

// foreachFields lists foreach.items: one reference string, or literal entries.
// skyway resolves nothing in an entry, but a prompt body that inserts {{item}}
// then resolves a $<id>.output it holds.
func foreachFields(n *Node) []envField {
	const name = "foreach.items"
	switch items := n.Foreach.Items.(type) {
	case string:
		return []envField{{name: name, text: items, expanded: true}}
	case []any:
		fields := make([]envField, len(items))
		for i, item := range items {
			fields[i] = envField{name: name, text: fmt.Sprint(item), expanded: true}
			if n.Prompt == "" && n.Command == "" {
				fields[i] = envField{name: name, text: fmt.Sprint(item), never: "skyway uses a literal " + name + " entry as written"}
			}
		}
		return fields
	}
	return nil
}

// outputEnvFindings returns one warning per variable that names a node, across
// all the fields of one subject. self is the node holding the fields.
func outputEnvFindings(subject, elsewhere string, self *Node, fields []envField, ids map[string][]string) []Diagnostic {
	var suffixes []string
	found := map[string][]envField{} // suffix -> fields holding it
	dotted := map[string]string{}    // word a replaced reference would read as a JSON field
	for _, f := range fields {
		for _, m := range outputEnvRe.FindAllStringSubmatchIndex(f.text, -1) {
			suffix := f.text[m[2]:m[3]]
			if ids[suffix] == nil {
				continue
			}
			// A field that no reference can stand in gets none, so no dot note.
			replaceable := f.never == "" && (f.ownLoop != "" || otherRefs(ids[suffix], self) != nil)
			if replaceable && dotted[suffix] == "" {
				dotted[suffix] = fieldAfter(f.text[:m[0]], f.text[m[1]:])
			}
			i := slices.IndexFunc(found[suffix], func(g envField) bool { return g.name == f.name })
			if i < 0 {
				if found[suffix] == nil {
					suffixes = append(suffixes, suffix)
				}
				i = len(found[suffix])
				found[suffix] = append(found[suffix], f)
			}
			if f.secrets && strings.HasSuffix(f.text[:m[0]], secretOpen) {
				found[suffix][i].asked = true
			}
		}
	}

	var diags []Diagnostic
	for _, suffix := range suffixes {
		var names []string
		reaches, asked := "reaches the model as", false
		for _, f := range found[suffix] {
			names = append(names, f.name)
			asked = asked || f.asked
			if !f.model {
				reaches = "stays"
			}
		}
		what := " " + reaches + " literal text (only bash and script get SKY_OUTPUT_*)"
		if asked {
			what = ": ${env:NAME} reads declared secrets, not node outputs, so the run refuses to start"
		}
		diags = append(diags, Diagnostic{
			Code:     codePromptOutputEnv,
			Severity: "warning",
			Message: fmt.Sprintf("%s: SKY_OUTPUT_%s in %s%s; %s",
				subject, suffix, strings.Join(names, ", "), what,
				outputEnvFix(otherRefs(ids[suffix], self), elsewhere, found[suffix], dotted[suffix])),
		})
	}
	return diags
}

// otherRefs returns the references to the nodes in ids, self excluded.
func otherRefs(ids []string, self *Node) []string {
	var refs []string
	for _, id := range ids {
		if id != self.ID {
			refs = append(refs, "$"+id+".output")
		}
	}
	return refs
}

// outputEnvFix says, for each of the fields holding one variable, what to write
// instead. refs is empty when the variable names the node itself.
func outputEnvFix(refs []string, elsewhere string, fields []envField, dotted string) string {
	// direct: the use fields outside the model texts that take the reference as is.
	var use, direct, moved, early, never, hints, loops []string
	unwrap := false // a use field has the variable inside ${env:}
	for _, f := range fields {
		switch {
		case f.never != "":
			never = append(never, f.never)
			if f.hint != "" && refs != nil {
				hints = append(hints, f.hint)
			}
		case refs == nil && f.ownLoop == "":
			early = append(early, f.name)
		default:
			use = append(use, f.name)
			unwrap = unwrap || f.asked
			if !f.expanded {
				moved = append(moved, f.name)
			} else if !f.model {
				direct = append(direct, f.name)
			}
			if refs == nil && !slices.Contains(loops, f.ownLoop) {
				loops = append(loops, f.ownLoop)
			}
		}
	}

	var parts []string
	mixed := len(early)+len(never) > 0
	if use != nil {
		if refs == nil {
			refs = []string{"$_loop.output"}
		}
		ref := strings.Join(refs, " or ")
		switch {
		case moved != nil:
			if direct != nil {
				parts = append(parts, fmt.Sprintf("use %s in %s", ref, strings.Join(direct, ", ")))
			}
			parts = append(parts, fmt.Sprintf("skyway does not expand $<id>.output in %s, so put %s in %s",
				strings.Join(moved, ", "), ref, elsewhere))
		case mixed:
			parts = append(parts, fmt.Sprintf("use %s in %s", ref, strings.Join(use, ", ")))
		default:
			parts = append(parts, "use "+ref)
		}
		if unwrap {
			parts[len(parts)-1] += ", without ${env:}"
		}
		// Two loop fields are the body, listed first, and loop.until.eval.source.
		switch len(loops) {
		case 1:
			parts = append(parts, "$_loop.output "+loops[0])
		case 2:
			parts = append(parts, "in the loop body $_loop.output "+loops[0], "in loop.until.eval.source it "+loops[1])
		}
		if dotted != "" {
			parts = append(parts, fmt.Sprintf("%s.%s reads JSON field %q of the output, else stays literal, as in a file name", refs[0], dotted, dotted))
		}
	}
	if early != nil {
		s := "a node has no output of its own yet"
		if use != nil || never != nil {
			s += " in " + strings.Join(early, ", ")
		}
		parts = append(parts, s)
	}
	if never != nil {
		parts = append(parts, strings.Join(never, "; ")+", so no node output can go there")
	}
	return strings.Join(append(parts, hints...), "; ")
}

// fieldAfter returns the word that would follow $<id>.output once the variable
// between before and after is replaced by it, or "".
func fieldAfter(before, after string) string {
	if strings.HasSuffix(before, "${") || strings.HasSuffix(before, secretOpen) {
		after = strings.TrimPrefix(after, "}")
	}
	if m := fieldPathRe.FindStringSubmatch(after); m != nil {
		return m[1]
	}
	return ""
}
