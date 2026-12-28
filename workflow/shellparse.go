package workflow

import (
	"errors"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

// maxParsed bounds what the parser is given: deep nesting overflows the stack,
// which no caller can recover from.
const maxParsed = 128 << 10

var errTooLarge = errors.New("script too large to parse")

// parseBash parses bash text and stops at the first syntax error, returning it
// with what was parsed up to there. It is the only place in this package that
// builds a shell parser: syntax.RecoverErrors must not be set, because in
// mvdan.cc/sh v3.13.1 the recovery panics on some broken scripts, as does a
// walk over some of the trees it returns (#58).
func parseBash(script, name string, opts ...syntax.ParserOption) (*syntax.File, error) {
	if len(script) > maxParsed {
		return &syntax.File{}, errTooLarge
	}
	opts = append(opts, syntax.Variant(syntax.LangBash))
	return syntax.NewParser(opts...).Parse(strings.NewReader(script), name)
}

// shellRuleText returns the shell text of n that SKY-WF-048, 057 and 063 read,
// the node field that holds it and the name messages give it.
func shellRuleText(n *Node, wfDir string) (text, field, label string, ok bool) {
	text, ok = resolveBashScript(n, wfDir)
	if n.BashFile == "" {
		return text, "bash", "bash", ok
	}
	return text, "bash_file", "bash_file " + n.BashFile, ok
}

// blankCommentLines blanks each comment that stands alone on its line and keeps
// the line breaks: it never runs. A # line in a here-doc or a string is not a
// comment and stays. A script that does not parse is returned whole, and so is
// one with a carriage return: there the parser and bash can end a here-doc on
// different lines.
func blankCommentLines(script string) string {
	file, err := parseBash(script, "", syntax.KeepComments(true))
	if err != nil || strings.Contains(script, "\r") {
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
