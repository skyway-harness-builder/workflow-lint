package workflow

import (
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

// parseBash parses bash text and stops at the first syntax error, returning it
// with what was parsed up to there. It is the only place in this package that
// builds a shell parser: syntax.RecoverErrors must not be set, because in
// mvdan.cc/sh v3.13.1 the recovery panics on some broken scripts, as does a
// walk over some of the trees it returns (#58).
func parseBash(script, name string, opts ...syntax.ParserOption) (*syntax.File, error) {
	opts = append(opts, syntax.Variant(syntax.LangBash))
	return syntax.NewParser(opts...).Parse(strings.NewReader(script), name)
}

// shellRuleText returns the shell text of n as SKY-WF-048, 057 and 063 read it,
// the node field that holds it and the name messages give it. In a bash_file
// script the lines that are only a comment are blanked: they never run.
func shellRuleText(n *Node, wfDir string) (text, field, label string, ok bool) {
	text, ok = resolveBashScript(n, wfDir)
	if n.BashFile == "" {
		return text, "bash", "bash", ok
	}
	return blankCommentLines(text), "bash_file", "bash_file " + n.BashFile, ok
}

// blankCommentLines blanks each comment that stands alone on its line and keeps
// the line breaks. A # line in a here-doc is not a comment and stays. A script
// that does not parse, an unclosed here-doc included, is returned whole.
func blankCommentLines(script string) string {
	file, err := parseBash(script, "", syntax.KeepComments(true))
	if err != nil {
		return script
	}
	out := []byte(script)
	syntax.Walk(file, func(node syntax.Node) bool {
		if c, ok := node.(*syntax.Comment); ok {
			start := int(c.Pos().Offset())
			lineStart := strings.LastIndexByte(script[:start], '\n') + 1
			if strings.TrimLeft(script[lineStart:start], " \t") == "" {
				for i := start; i < int(c.End().Offset()) && out[i] != '\n'; i++ {
					out[i] = ' '
				}
			}
		}
		return true
	})
	return string(out)
}
