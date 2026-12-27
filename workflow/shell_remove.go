package workflow

import (
	"fmt"
	"path"
	"regexp"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

// A remove passes SKY-WF-063 when the parsed script shows that it can only hit
// one quoted, named file, or a path the script made itself with mktemp.
// Everything the parser cannot show counts against it.

// removeTextRe is the rm form matched as text: it also catches an rm that
// stands in a string or a here-document.
var removeTextRe = regexp.MustCompile(`rm\s+-[rRf]`)

// rmWordRe finds any rm in a text the parser cannot vouch for.
var rmWordRe = regexp.MustCompile("(?:^|[\\s;&|(){}/\\\\\"'`])rm\\s")

// shellSet are variables bash writes on its own: by read and select without a
// name, by getopts and by cd.
var shellSet = map[string]bool{
	"COPROC": true, "MAPFILE": true, "OLDPWD": true, "OPTARG": true, "OPTIND": true,
	"PWD": true, "REPLY": true, "_": true,
}

// commandWrappers run the command named in their arguments.
var commandWrappers = map[string]bool{
	"busybox": true, "chronic": true, "doas": true, "env": true, "exec": true,
	"flock": true, "ionice": true, "nice": true, "parallel": true, "nohup": true, "setsid": true, "stdbuf": true,
	"sudo": true, "time": true, "timeout": true, "xargs": true,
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
	file   *syntax.File
	base   int  // offset of the code in the script, when exact
	at     int  // offset in the script where the string stands, -1 for the script
	exact  bool // offsets map onto the script, so a command can be proven safe
	inTrap bool
}

type removeScan struct {
	script  string
	vars    map[string]*shellVar
	queue   []shellCode
	removes []removeCall
	proven  []span // command words of removes that are shown to be safe
	blind   bool   // a variable can change out of sight
	noProof bool   // nothing can be proven: eval, or rm itself is redefined
	bad     int    // offset of the first remove that needs permission, or -1
}

type removeCall struct {
	words []*syntax.Word // rm and its arguments
	code  shellCode
	pos   int
}

// unsafeRemove returns the line of the first remove in script that needs
// safety: requires_permission, or "".
func unsafeRemove(script string) string {
	s := &removeScan{script: script, vars: map[string]*shellVar{}, bad: -1}
	file, err := parseBash(script, "")
	if err != nil || strings.Contains(script, "\r") {
		for _, re := range []*regexp.Regexp{rmWordRe, removeTextRe} {
			if m := re.FindStringIndex(script); m != nil {
				s.flag(m[0])
			}
		}
		return s.line()
	}

	s.queue = []shellCode{{file: file, at: -1, exact: true}}
	for i := 0; i < len(s.queue); i++ { // collect adds the code held in strings
		s.collect(s.queue[i])
	}
	for _, r := range s.removes {
		if !s.safe(r) {
			s.flag(r.pos)
		} else if r.code.exact && !s.noProof {
			w := r.words[0]
			s.proven = append(s.proven, span{r.code.base + int(w.Pos().Offset()), r.code.base + int(w.End().Offset())})
		}
	}
	text := blankCommentLines(script)
	for _, m := range removeTextRe.FindAllStringIndex(text, -1) {
		if !s.isProven(m[0]) {
			s.flag(m[0])
			break
		}
	}
	return s.line()
}

func (s *removeScan) flag(pos int) {
	if s.bad < 0 || pos < s.bad {
		s.bad = pos
	}
}

func (s *removeScan) line() string {
	if s.bad < 0 {
		return ""
	}
	from := strings.LastIndexByte(s.script[:s.bad], '\n') + 1
	text, _, _ := strings.Cut(s.script[from:], "\n")
	return fmt.Sprintf("line %d: %s", strings.Count(s.script[:from], "\n")+1, strings.TrimSpace(text))
}

func (s *removeScan) isProven(pos int) bool {
	for _, p := range s.proven {
		if pos >= p.from && pos < p.to {
			return true
		}
	}
	return false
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

// call records what one command writes, removes or runs from a string.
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
		s.removes = append(s.removes, removeCall{words: words, code: code, pos: pos})
	case "eval":
		s.noProof = true
		var parts []string
		for _, w := range args {
			lit, ok := wordLit(w)
			if !ok {
				return
			}
			parts = append(parts, lit)
		}
		s.run(strings.Join(parts, " "), pos, false)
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
	case "bash", "sh", "zsh", "dash":
		for i, w := range args {
			if lit, ok := wordLit(w); ok && strings.HasPrefix(lit, "-") && strings.HasSuffix(lit, "c") && i+1 < len(args) {
				if body, ok := wordLit(args[i+1]); ok {
					s.run(body, pos, false)
				}
				break
			}
		}
	case "find":
		for i, w := range args {
			switch lit, _ := wordLit(w); lit {
			case "-delete":
				s.flag(pos)
			case "-exec", "-execdir", "-ok", "-okdir":
				if i+1 < len(args) && isRm(args[i+1]) {
					s.flag(pos)
				}
			}
		}
	default:
		if commandWrappers[base] {
			for _, w := range args {
				if isRm(w) {
					s.flag(pos)
				}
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
	if len(action.Parts) == 1 {
		if q, ok := action.Parts[0].(*syntax.SglQuoted); ok && !q.Dollar && code.exact {
			file, err := parseBash(q.Value, "")
			if err != nil {
				s.unreadable(q.Value, pos)
				return
			}
			s.queue = append(s.queue, shellCode{file: file, base: code.base + int(q.Pos().Offset()) + 1, at: pos, exact: true, inTrap: true})
			return
		}
	}
	if lit, ok := wordLit(action); ok {
		s.run(lit, pos, true)
		return
	}
	// The action is built when the trap is set: it can hold anything.
	s.unreadable(s.script[code.base+int(action.Pos().Offset()):code.base+int(action.End().Offset())], pos)
}

// run queues code held in a string. Nothing in it can be proven safe.
func (s *removeScan) run(body string, pos int, inTrap bool) {
	file, err := parseBash(body, "")
	if err != nil {
		s.unreadable(body, pos)
		return
	}
	s.queue = append(s.queue, shellCode{file: file, at: pos, inTrap: inTrap})
}

func (s *removeScan) unreadable(body string, pos int) {
	s.blind = true
	if rmWordRe.MatchString(body) {
		s.flag(pos)
	}
}

// safe reports whether an rm can only hit the script's own mktemp paths, or
// one named file without -r.
func (s *removeScan) safe(r removeCall) bool {
	var targets []*syntax.Word
	force, recursive, flags := false, false, true
	for _, w := range r.words[1:] {
		lit, ok := wordLit(w)
		if !flags || !ok || !strings.HasPrefix(lit, "-") || lit == "-" {
			targets = append(targets, w)
			continue
		}
		switch lit {
		case "--":
			flags = false
		case "--force":
			force = true
		case "--recursive":
			recursive = true
		case "--verbose", "--interactive":
		default:
			for _, c := range lit[1:] {
				switch c {
				case 'f':
					force = true
				case 'r', 'R':
					recursive = true
				case 'v', 'i':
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
	own := r.code.exact
	for _, t := range targets {
		own = own && s.owns(t, pos, r.code.inTrap)
	}
	if own {
		return true
	}
	if recursive || len(targets) != 1 {
		return false
	}
	// Without -f an unquoted plain name was never reported.
	quoted, one := oneName(targets[0])
	return one && (quoted || !force)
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

// oneName reports whether w can expand to one name at most, with no pattern
// match, and whether the whole word is quoted.
func oneName(w *syntax.Word) (quoted, one bool) {
	quoted, one = true, true
	for _, part := range w.Parts {
		switch p := part.(type) {
		case *syntax.Lit:
			quoted = false
			for i := 0; i < len(p.Value); i++ {
				if p.Value[i] == '\\' {
					i++
				} else if strings.IndexByte("*?[{", p.Value[i]) >= 0 {
					one = false
				}
			}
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
	return quoted, one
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

func isRm(w *syntax.Word) bool {
	lit, ok := wordLit(w)
	return ok && path.Base(lit) == "rm"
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
