package workflow

import (
	"path"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

// SKY-WF-063 matches rm as text. A match is dropped only when the parsed script
// shows that the command can hit nothing but one quoted, named file, or paths
// the script made itself with mktemp. When that cannot be shown, it stays.

// shellSet are variables bash writes on its own: by read and select without a
// name, by getopts and by cd.
var shellSet = map[string]bool{
	"COPROC": true, "MAPFILE": true, "OLDPWD": true, "OPTARG": true, "OPTIND": true,
	"PWD": true, "REPLY": true, "_": true,
}

type span struct{ from, to int }

// madeVar is one `name=$(mktemp ...)` that runs before everything in its span:
// the rest of the statement list it stands in.
type madeVar struct {
	span
	fn    *syntax.FuncDecl
	local bool
}

type bareLocal struct {
	fn  *syntax.FuncDecl
	pos int
}

type shellVar struct {
	made    []madeVar
	locals  []bareLocal
	changed bool // written by anything but mktemp
}

// shellCode is the script itself, or code it holds in a string.
type shellCode struct {
	file  *syntax.File
	base  int  // offset of the code in the script, when exact
	at    int  // offset in the script where the string stands, -1 for the script
	exact bool // offsets map onto the script, so a command can be proven safe
}

type removeScan struct {
	vars    map[string]*shellVar
	queue   []shellCode
	removes []removeCall
	blind   bool // a variable can change out of sight
	noProof bool // nothing can be proven: eval, or rm itself is redefined
}

type removeCall struct {
	words []*syntax.Word // rm and its arguments
	code  shellCode
}

// provenRemoves returns the offsets in script of the rm commands that are shown
// to be safe. There are none when the script does not parse or holds a carriage
// return: there the parser and bash can end a here-doc on different lines.
func provenRemoves(script string) map[int]bool {
	file, err := parseBash(script, "")
	if err != nil || strings.Contains(script, "\r") {
		return nil
	}
	s := &removeScan{vars: map[string]*shellVar{}}
	s.queue = []shellCode{{file: file, at: -1, exact: true}}
	for i := 0; i < len(s.queue); i++ { // collect adds the code held in traps
		s.collect(s.queue[i])
	}
	if s.noProof {
		return nil
	}
	proven := map[int]bool{}
	for _, r := range s.removes {
		if r.code.exact && s.safe(r) {
			// The text rm is the end of the command word: rm, /bin/rm, \rm.
			proven[r.code.base+int(r.words[0].End().Offset())-len("rm")] = true
		}
	}
	return proven
}

func (s *removeScan) variable(name string) *shellVar {
	name, _, _ = strings.Cut(name, "[")
	v := s.vars[name]
	if v == nil {
		v = &shellVar{}
		s.vars[name] = v
	}
	return v
}

func (s *removeScan) change(name string) { s.variable(name).changed = true }

// collect records every write to a variable and every remove in one piece of code.
func (s *removeScan) collect(code shellCode) {
	var stack []syntax.Node
	var funcs []*syntax.FuncDecl
	first := map[*syntax.Assign]span{} // assignments that run before the rest of their list
	syntax.Walk(code.file, func(node syntax.Node) bool {
		if node == nil {
			if _, ok := stack[len(stack)-1].(*syntax.FuncDecl); ok {
				funcs = funcs[:len(funcs)-1]
			}
			stack = stack[:len(stack)-1]
			return true
		}
		stack = append(stack, node)
		var fn *syntax.FuncDecl
		if len(funcs) > 0 {
			fn = funcs[len(funcs)-1]
		}
		if code.at < 0 {
			for _, list := range stmtLists(node) {
				firstAssigns(list, first)
			}
		}
		switch n := node.(type) {
		case *syntax.FuncDecl:
			funcs = append(funcs, n)
			if n.Name != nil {
				s.noProof = s.noProof || n.Name.Value == "rm"
				s.blind = s.blind || n.Name.Value == "mktemp"
			}
		case *syntax.CallExpr:
			for _, a := range n.Assigns {
				s.assign(a, first, fn, len(n.Args) == 0, false)
			}
			s.call(n, code)
		case *syntax.DeclClause:
			s.declare(n, first, fn)
		case *syntax.WordIter:
			s.change(n.Name.Value)
		case *syntax.CoprocClause:
			if n.Name != nil {
				name, ok := wordLit(n.Name)
				s.blind = s.blind || !ok
				s.change(name)
			}
		case *syntax.Redirect:
			if n.N != nil && strings.HasPrefix(n.N.Value, "{") {
				s.change(strings.Trim(n.N.Value, "{}"))
			}
		case *syntax.ParamExp:
			if n.Param != nil && n.Exp != nil && (n.Exp.Op == syntax.AssignUnset || n.Exp.Op == syntax.AssignUnsetOrNull) {
				s.change(n.Param.Value)
			}
		case *syntax.BinaryArithm:
			switch n.Op {
			case syntax.Assgn, syntax.AddAssgn, syntax.SubAssgn, syntax.MulAssgn, syntax.QuoAssgn, syntax.RemAssgn,
				syntax.AndAssgn, syntax.OrAssgn, syntax.XorAssgn, syntax.ShlAssgn, syntax.ShrAssgn:
				s.changeArithm(n.X)
			}
		case *syntax.UnaryArithm:
			if n.Op == syntax.Inc || n.Op == syntax.Dec {
				s.changeArithm(n.X)
			}
		}
		return true
	})
}

func (s *removeScan) changeArithm(x syntax.ArithmExpr) {
	syntax.Walk(x, func(node syntax.Node) bool {
		if l, ok := node.(*syntax.Lit); ok {
			s.change(l.Value)
		}
		return true
	})
}

func stmtLists(node syntax.Node) [][]*syntax.Stmt {
	switch n := node.(type) {
	case *syntax.File:
		return [][]*syntax.Stmt{n.Stmts}
	case *syntax.Block:
		return [][]*syntax.Stmt{n.Stmts}
	case *syntax.Subshell:
		return [][]*syntax.Stmt{n.Stmts}
	case *syntax.CmdSubst:
		return [][]*syntax.Stmt{n.Stmts}
	case *syntax.ProcSubst:
		return [][]*syntax.Stmt{n.Stmts}
	case *syntax.IfClause:
		return [][]*syntax.Stmt{n.Cond, n.Then}
	case *syntax.WhileClause:
		return [][]*syntax.Stmt{n.Cond, n.Do}
	case *syntax.ForClause:
		return [][]*syntax.Stmt{n.Do}
	case *syntax.CaseItem:
		return [][]*syntax.Stmt{n.Stmts}
	}
	return nil
}

// firstAssigns records the assignments that every later statement of the list
// runs after: a plain one, or the left end of a && or || chain.
func firstAssigns(list []*syntax.Stmt, first map[*syntax.Assign]span) {
	for _, st := range list {
		if st.Background || st.Coprocess {
			continue
		}
		left := st
		for {
			b, ok := left.Cmd.(*syntax.BinaryCmd)
			if !ok || (b.Op != syntax.AndStmt && b.Op != syntax.OrStmt) {
				break
			}
			left = b.X
		}
		if left.Negated || left.Background {
			continue
		}
		after := span{int(left.End().Offset()), int(list[len(list)-1].End().Offset())}
		switch c := left.Cmd.(type) {
		case *syntax.CallExpr:
			if len(c.Args) == 0 {
				for _, a := range c.Assigns {
					first[a] = after
				}
			}
		case *syntax.DeclClause:
			for _, a := range c.Args {
				first[a] = after
			}
		}
	}
}

// assign records one write. Only a first assignment from mktemp makes a path
// the script owns.
func (s *removeScan) assign(a *syntax.Assign, first map[*syntax.Assign]span, fn *syntax.FuncDecl, plain, local bool) {
	if a.Name == nil {
		return
	}
	after, ok := first[a]
	if ok && plain && !a.Append && a.Index == nil && a.Array == nil && isMktemp(a.Value) {
		v := s.variable(a.Name.Value)
		v.made = append(v.made, madeVar{span: after, fn: fn, local: local})
		return
	}
	s.change(a.Name.Value)
}

func (s *removeScan) declare(d *syntax.DeclClause, first map[*syntax.Assign]span, fn *syntax.FuncDecl) {
	flags := ""
	for _, a := range d.Args {
		if a.Name != nil {
			continue
		}
		lit, ok := wordLit(a.Value)
		if !ok || !strings.HasPrefix(lit, "-") && !strings.HasPrefix(lit, "+") {
			s.blind = true // a computed name
			continue
		}
		flags += lit[1:]
	}
	s.blind = s.blind || strings.Contains(flags, "n") // a nameref writes another name
	local := d.Variant.Value == "local" && flags == "" && fn != nil
	for _, a := range d.Args {
		switch {
		case a.Name == nil:
		case local && a.Naked:
			v := s.variable(a.Name.Value)
			v.locals = append(v.locals, bareLocal{fn, int(a.Pos().Offset())})
		default:
			s.assign(a, first, fn, local, true)
		}
	}
}

// call records what one command writes or removes.
func (s *removeScan) call(c *syntax.CallExpr, code shellCode) {
	words := c.Args
	if len(words) == 0 {
		return
	}
	pos := code.at
	if pos < 0 {
		pos = int(c.Pos().Offset())
	}
	name, ok := wordLit(words[0])
	for ok && (name == "command" || name == "builtin") {
		words = words[1:]
		for len(words) > 0 {
			flag, lit := wordLit(words[0])
			if !lit || !strings.HasPrefix(flag, "-") {
				break
			}
			if strings.ContainsAny(flag, "vV") {
				return // a lookup, nothing runs
			}
			words = words[1:]
		}
		if len(words) == 0 {
			return
		}
		name, ok = wordLit(words[0])
	}
	args := words[1:]
	if !ok { // a computed command name may be read or unset
		for _, w := range args {
			if lit, ok := wordLit(w); ok {
				n, _, _ := strings.Cut(lit, "=")
				s.change(n)
			}
		}
		return
	}

	switch base := path.Base(name); base {
	case "rm":
		s.removes = append(s.removes, removeCall{words: words, code: code})
	case "eval":
		s.noProof = true
	case "source", ".":
		s.blind = true
	case "alias":
		for _, w := range args {
			lit, ok := wordLit(w)
			s.noProof = s.noProof || !ok || strings.HasPrefix(lit, "rm=") || strings.HasPrefix(lit, "mktemp=")
		}
	case "trap":
		s.trap(args, code, pos)
	case "read", "mapfile", "readarray", "unset", "getopts":
		s.writes(base, args)
	case "wait", "printf":
		flag := map[string]string{"wait": "-p", "printf": "-v"}[base]
		for i, w := range args {
			lit, ok := wordLit(w)
			switch {
			case ok && lit == flag && i+1 < len(args):
				target, ok := wordLit(args[i+1])
				s.blind = s.blind || !ok
				s.change(target)
			case ok && base == "printf" && strings.HasPrefix(lit, "-v") && len(lit) > 2:
				s.change(lit[2:])
			}
		}
	}
}

// writes records the variables a builtin such as read or unset sets.
func (s *removeScan) writes(builtin string, args []*syntax.Word) {
	if builtin == "getopts" && len(args) > 0 {
		args = args[1:] // the option string
	}
	flag := ""
	for _, w := range args {
		lit, ok := wordLit(w)
		if ok {
			s.change(lit)
		} else if !strings.HasPrefix(flag, "-") || !strings.ContainsAny(flag[len(flag)-1:], "pdnNtui") {
			s.blind = true // a computed name
		}
		flag = lit
	}
}

// trap reads the action of a trap: what it writes counts, and an rm in a
// single-quoted one runs later and can be proven.
func (s *removeScan) trap(args []*syntax.Word, code shellCode, pos int) {
	for len(args) > 0 {
		lit, ok := wordLit(args[0])
		if !ok || !strings.HasPrefix(lit, "-") || lit == "-" {
			break
		}
		args = args[1:]
	}
	if len(args) < 2 {
		return
	}
	action := args[0]
	body, ok := wordLit(action)
	if !ok { // built when the trap is set: it can hold anything
		s.blind = true
		return
	}
	file, err := parseBash(body, "")
	if err != nil {
		s.blind = true
		return
	}
	next := shellCode{file: file, at: pos}
	if len(action.Parts) == 1 {
		if q, ok := action.Parts[0].(*syntax.SglQuoted); ok && !q.Dollar && code.exact {
			next.base, next.exact = code.base+int(q.Pos().Offset())+1, true
		}
	}
	s.queue = append(s.queue, next)
}

// safe reports whether an rm can only hit the script's own mktemp paths, or
// one quoted file without -r.
func (s *removeScan) safe(r removeCall) bool {
	var targets []*syntax.Word
	recursive, flags := false, true
	for _, w := range r.words[1:] {
		lit, ok := wordLit(w)
		if !flags || !ok || !strings.HasPrefix(lit, "-") || lit == "-" {
			targets = append(targets, w)
			continue
		}
		switch lit {
		case "--":
			flags = false
		case "--recursive":
			recursive = true
		case "--force", "--verbose", "--interactive":
		default:
			for _, c := range lit[1:] {
				switch c {
				case 'r', 'R':
					recursive = true
				case 'f', 'v', 'i':
				default:
					return false
				}
			}
		}
	}
	if len(targets) == 0 {
		return false
	}
	pos := r.code.at
	if pos < 0 {
		pos = int(r.words[0].Pos().Offset())
	}
	own := true
	for _, t := range targets {
		own = own && s.owns(t, pos, r.code.at >= 0)
	}
	return own || !recursive && len(targets) == 1 && oneQuotedName(targets[0])
}

// owns reports whether w is "$name" and, at pos, name can only hold what the
// script got from its one mktemp.
func (s *removeScan) owns(w *syntax.Word, pos int, inTrap bool) bool {
	name := soleVar(w)
	v := s.vars[name]
	if s.blind || s.noProof || shellSet[name] || v == nil || v.changed || len(v.made) != 1 {
		return false
	}
	m := v.made[0]
	if pos < m.from || pos >= m.to {
		return false
	}
	for _, l := range v.locals {
		if l.fn != m.fn || l.pos >= m.from {
			return false
		}
	}
	// A trap runs after the function returned, where a local is gone.
	return !inTrap || !m.local && len(v.locals) == 0
}

// soleVar returns name when w is exactly "$name" or "${name}".
func soleVar(w *syntax.Word) string {
	if len(w.Parts) != 1 {
		return ""
	}
	q, ok := w.Parts[0].(*syntax.DblQuoted)
	if !ok || q.Dollar || len(q.Parts) != 1 {
		return ""
	}
	p, ok := q.Parts[0].(*syntax.ParamExp)
	if !ok || p.Param == nil || p.Excl || p.Length || p.Width || p.Index != nil ||
		p.Slice != nil || p.Repl != nil || p.Names != 0 || p.Exp != nil {
		return ""
	}
	return p.Param.Value
}

// oneQuotedName reports whether w is quoted as a whole and can only expand to
// one name.
func oneQuotedName(w *syntax.Word) bool {
	one := true
	for _, part := range w.Parts {
		switch p := part.(type) {
		case *syntax.SglQuoted:
		case *syntax.DblQuoted:
			syntax.Walk(p, func(node syntax.Node) bool {
				switch n := node.(type) {
				case *syntax.CmdSubst:
					one = false
				case *syntax.ParamExp:
					one = one && !manyWords(n)
				}
				return true
			})
		default:
			one = false
		}
	}
	return one
}

// manyWords reports whether p can expand to several words inside double quotes.
func manyWords(p *syntax.ParamExp) bool {
	if p.Excl || p.Names != 0 || p.Param == nil || p.Param.Value == "@" || p.Param.Value == "*" {
		return true
	}
	if w, ok := p.Index.(*syntax.Word); ok {
		lit, _ := wordLit(w)
		return lit == "@" || lit == "*"
	}
	return false
}

// isMktemp reports whether w is $(mktemp ...), quoted or not.
func isMktemp(w *syntax.Word) bool {
	if w == nil || len(w.Parts) != 1 {
		return false
	}
	part := w.Parts[0]
	if q, ok := part.(*syntax.DblQuoted); ok && len(q.Parts) == 1 {
		part = q.Parts[0]
	}
	sub, ok := part.(*syntax.CmdSubst)
	if !ok || sub.TempFile || sub.ReplyVar || len(sub.Stmts) != 1 {
		return false
	}
	st := sub.Stmts[0]
	for _, r := range st.Redirs {
		if r.N == nil || r.N.Value != "2" {
			return false
		}
	}
	c, ok := st.Cmd.(*syntax.CallExpr)
	if !ok || st.Negated || st.Background || len(c.Assigns) != 0 || len(c.Args) == 0 {
		return false
	}
	name, ok := wordLit(c.Args[0])
	return ok && path.Base(name) == "mktemp"
}

// wordLit returns the text of a word that needs no expansion.
func wordLit(w *syntax.Word) (string, bool) {
	if w == nil {
		return "", false
	}
	var b strings.Builder
	for _, part := range w.Parts {
		switch p := part.(type) {
		case *syntax.Lit:
			for i := 0; i < len(p.Value); i++ {
				if p.Value[i] == '\\' && i+1 < len(p.Value) {
					i++
				}
				b.WriteByte(p.Value[i])
			}
		case *syntax.SglQuoted:
			if p.Dollar {
				return "", false
			}
			b.WriteString(p.Value)
		case *syntax.DblQuoted:
			for _, inner := range p.Parts {
				l, ok := inner.(*syntax.Lit)
				if !ok {
					return "", false
				}
				b.WriteString(l.Value)
			}
		default:
			return "", false
		}
	}
	return b.String(), true
}
