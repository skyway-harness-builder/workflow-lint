package workflow

import (
	"fmt"
	"maps"
	"slices"
	"strings"
)

const codeOutputFieldUnknown = "SKY-WF-123"

// lintOutputFields checks each $<id>.output.<field> against the output_format
// of the node it names (SKY-WF-123). skyway leaves a reference to a field that
// the output does not have as literal text. The fields it reads are those in
// which skyway substitutes references; command files are not read.
func lintOutputFields(wf *Workflow) []Diagnostic {
	schemas := map[string]map[string]any{}
	for i := range wf.Nodes {
		if n := &wf.Nodes[i]; answersInFormat(n) {
			schemas[n.ID] = n.OutputFormat
		}
	}

	var diags []Diagnostic
	for i := range wf.Nodes {
		n := &wf.Nodes[i]
		fields, _ := modelFields(n)
		var refs []string
		in := map[string][]string{} // reference -> names of the fields holding it
		for _, f := range append(fields, configFields(n)...) {
			if !f.expanded {
				continue
			}
			for _, ref := range OutputRefRe.FindAllString(f.text, -1) {
				if in[ref] == nil {
					refs = append(refs, ref)
				}
				if !slices.Contains(in[ref], f.name) {
					in[ref] = append(in[ref], f.name)
				}
			}
		}
		for _, ref := range refs {
			m := OutputRefRe.FindStringSubmatch(ref)
			id := m[1]
			if id == "_loop" && n.Loop != nil {
				id = n.ID
			}
			if schemas[id] == nil || m[2] == "" {
				continue
			}
			problem, severity := fieldProblem(schemas[id], strings.Split(m[2][1:], "."))
			if problem == "" {
				continue
			}
			diags = append(diags, Diagnostic{
				Code:     codeOutputFieldUnknown,
				Severity: severity,
				Message: fmt.Sprintf("node %q: %s in %s: in the output_format of node %q %s",
					n.ID, ref, strings.Join(in[ref], ", "), id, problem),
			})
		}
	}
	return diags
}

// answersInFormat reports whether the output of n is one answer in its
// output_format. The output of a foreach node is a list of answers.
func answersInFormat(n *Node) bool {
	fields, _ := modelFields(n)
	return n.Foreach == nil && slices.ContainsFunc(fields, func(f envField) bool { return f.name == "output_format" })
}

// compositionKeys make a schema say more about its fields than properties does.
var compositionKeys = []string{"$ref", "$dynamicRef", "allOf", "anyOf", "oneOf", "if", "dependentSchemas", "patternProperties"}

// fieldProblem says why the path leads to nothing in an output of this schema,
// or "" when it can lead to a value or the schema does not tell. It is an error
// when the schema rules the field out, and a warning when the schema only does
// not name it: without additionalProperties, JSON Schema allows other fields.
func fieldProblem(schema map[string]any, path []string) (problem, severity string) {
	for i, field := range path {
		if slices.ContainsFunc(compositionKeys, func(k string) bool { return schema[k] != nil }) {
			return "", ""
		}
		at := "the output"
		if i > 0 {
			at = fmt.Sprintf("%q", strings.Join(path[:i], "."))
		}
		if types := schemaTypes(schema); types != nil && !slices.Contains(types, "object") {
			return fmt.Sprintf("%s has type %s, so it has no field %q", at, strings.Join(types, " or "), field), ""
		}
		properties, _ := schema["properties"].(map[string]any)
		next, named := properties[field]
		if !named {
			other, set := schema["additionalProperties"]
			problem = fmt.Sprintf("%s has no field %q; known fields: %s", at, field, strings.Join(slices.Sorted(maps.Keys(properties)), ", "))
			switch {
			case other == false && len(properties) == 0:
				return fmt.Sprintf("%s has no fields", at), ""
			case other == false:
				return problem, ""
			case set || len(properties) == 0:
				return "", ""
			}
			return problem + `. If it can have other fields, set "additionalProperties": true there`, "warning"
		}
		sub, ok := next.(map[string]any)
		if !ok {
			return "", ""
		}
		schema = sub
	}
	return "", ""
}

// schemaTypes returns the types that the schema names, nil when it names none.
func schemaTypes(schema map[string]any) []string {
	switch t := schema["type"].(type) {
	case string:
		return []string{t}
	case []any:
		types := make([]string, len(t))
		for i := range t {
			types[i] = fmt.Sprint(t[i])
		}
		return types
	}
	return nil
}
