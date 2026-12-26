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
