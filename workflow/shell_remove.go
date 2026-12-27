package workflow

import (
	"bytes"
	"path"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

// SKY-WF-063 matches rm as text. A match is dropped only when the parsed script
// shows that the command can hit nothing but one quoted, named file, or paths
// the script made itself with mktemp. When that cannot be shown, it stays.
//
// A variable holds the script's own path only when its name stands nowhere but
// in its one `name=$(mktemp ...)` and in plain reads, so the ways bash can
// write it need no list. Made for scripts written in good faith: a name put
// together at run time (read T""MP) is out of scope.

// shellSet are names bash writes on its own, besides every BASH_ name.
var shellSet = map[string]bool{
	"COPROC": true, "MAPFILE": true, "OLDPWD": true, "OPTARG": true, "OPTIND": true,
	"PWD": true, "REPLY": true, "_": true,
	"DIRSTACK": true, "EPOCHREALTIME": true, "EPOCHSECONDS": true, "EUID": true,
	"FUNCNAME": true, "GROUPS": true, "HISTCMD": true, "LINENO": true, "PIPESTATUS": true,
	"PPID": true, "RANDOM": true, "SECONDS": true, "SRANDOM": true, "UID": true,
}

type span struct{ from, to int }

// madeVar is one name=$(mktemp ...). The value runs in a subshell, before the
// name is set, so the name may stand in it.
type madeVar struct{ value, after span }

// shellCode is the script itself, or the action of a trap in it.
type shellCode struct {
	file  *syntax.File
	base  int  // offset of the code in the script, when exact
	at    int  // offset of the trap in the script, -1 for the script
	exact bool // offsets map onto the script
}

type removeCall struct {
	words []*syntax.Word // rm and its arguments
	code  shellCode
}

type removeScan struct {
	script  string
	bare    []byte // the script with its comments blanked
	queue   []shellCode
	removes []removeCall
	made    map[string][]madeVar // the mktemp assignments of each name
	reads   map[int]bool         // offsets of a name in a plain read or its mktemp assignment
	plain   map[string]bool      // names checked by onlyRead
	blind   bool                 // any variable can change out of sight
	noProof bool                 // nothing can be proven
}

// provenRemoves returns the offsets in script of the rm commands that are shown
// to be safe. There are none when the script does not parse or holds a carriage
// return: there the parser and bash can end a here-doc on different lines.
func provenRemoves(script string) map[int]bool {
	file, err := parseBash(script, "", syntax.KeepComments(true))
	if err != nil || strings.Contains(script, "\r") {
		return nil
	}
	s := &removeScan{script: script, bare: []byte(script), made: map[string][]madeVar{}, reads: map[int]bool{}, plain: map[string]bool{}}
	s.queue = []shellCode{{file: file, at: -1, exact: true}}
	for i := 0; i < len(s.queue); i++ { // collect adds the trap actions
		s.collect(s.queue[i])
	}
	if s.noProof {
		return nil
	}
	proven := map[int]bool{}
	for _, r := range s.removes {
		if s.safe(r) {
			// The text rm is the end of the command word: rm, /bin/rm, \rm.
			proven[r.code.base+int(r.words[0].End().Offset())-len("rm")] = true
		}
	}
	return proven
}

func (s *removeScan) collect(code shellCode) {
	syntax.Walk(code.file, func(node syntax.Node) bool {
		if code.at < 0 {
			for _, list := range stmtLists(node) {
				s.firstAssigns(list)
			}
		}
		switch n := node.(type) {
		case *syntax.Comment:
			if code.exact {
				for i := code.base + int(n.Pos().Offset()); i < code.base+int(n.End().Offset()) && s.script[i] != '\n'; i++ {
					s.bare[i] = ' '
				}
			}
		case *syntax.ParamExp:
			assigns := n.Exp != nil && (n.Exp.Op == syntax.AssignUnset || n.Exp.Op == syntax.AssignUnsetOrNull)
			if code.exact && n.Param != nil && !assigns {
				// Arithmetic has name[i] without a $: that can be a write.
				i := code.base + int(n.Param.Pos().Offset())
				before := strings.TrimRight(s.script[:i], "#!")
				if strings.HasSuffix(before, "$") || strings.HasSuffix(before, "${") {
					s.reads[i] = true
				}
			}
		case *syntax.FuncDecl:
			if n.Name != nil {
				s.noProof = s.noProof || n.Name.Value == "rm"
				s.blind = s.blind || n.Name.Value == "mktemp"
			}
		case *syntax.CallExpr:
			s.call(n, code)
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

// firstAssigns records the mktemp assignments that every later statement of the
// list runs after: a plain one, or the left end of a && or || chain.
func (s *removeScan) firstAssigns(list []*syntax.Stmt) {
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
		c, ok := left.Cmd.(*syntax.CallExpr)
		if !ok || len(c.Args) != 0 {
			continue
		}
		after := span{int(left.End().Offset()), int(list[len(list)-1].End().Offset())}
		for _, a := range c.Assigns {
			if a.Name != nil && !a.Append && a.Index == nil && a.Array == nil && isMktemp(a.Value) {
				value := span{int(a.Value.Pos().Offset()), int(a.Value.End().Offset())}
				s.made[a.Name.Value] = append(s.made[a.Name.Value], madeVar{value, after})
				s.reads[int(a.Name.Pos().Offset())] = true
			}
		}
	}
}

// call records a remove, and the commands that can write what no text shows.
func (s *removeScan) call(c *syntax.CallExpr, code shellCode) {
	words := c.Args
	name := ""
	for len(words) > 0 {
		lit, ok := wordLit(words[0])
		if ok && strings.HasPrefix(lit, "-") && name != "" {
			if strings.ContainsAny(lit, "vV") {
				return // command -v looks a name up
			}
		} else if name = lit; name != "command" && name != "builtin" {
			break
		}
		words = words[1:]
	}
	if len(words) == 0 {
		return
	}
	if name == "" {
		s.blind = true // a computed command name can be source
		return
	}
	switch path.Base(name) {
	case "rm":
		if code.exact {
			s.removes = append(s.removes, removeCall{words, code})
		}
	case "eval":
		s.noProof = true
	case "source", ".":
		s.blind = true
	case "alias":
		for _, w := range words[1:] {
			lit, ok := wordLit(w)
			s.noProof = s.noProof || !ok || strings.HasPrefix(lit, "rm=") || strings.HasPrefix(lit, "mktemp=")
		}
	case "trap":
		s.trap(words[1:], c, code)
	}
}

// trap queues the action of a trap. Only a single-quoted one maps onto the
// script, so only its reads and removes count.
func (s *removeScan) trap(args []*syntax.Word, c *syntax.CallExpr, code shellCode) {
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
	body, ok := wordLit(args[0])
	file, err := parseBash(body, "", syntax.KeepComments(true))
	if !ok || err != nil { // built at run time, or not readable: it can hold anything
		s.blind = true
		return
	}
	next := shellCode{file: file, at: code.at}
	if next.at < 0 {
		next.at = int(c.Pos().Offset())
	}
	if len(args[0].Parts) == 1 {
		if q, ok := args[0].Parts[0].(*syntax.SglQuoted); ok && !q.Dollar && code.exact {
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
		switch {
		case !flags || !ok || !strings.HasPrefix(lit, "-") || lit == "-":
			targets = append(targets, w)
		case lit == "--":
			flags = false
		case strings.Trim(lit[1:], "frR") != "":
			return false
		default:
			recursive = recursive || strings.ContainsAny(lit, "rR")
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
		own = own && s.owns(soleVar(t), pos)
	}
	return own || !recursive && len(targets) == 1 && oneQuotedName(targets[0])
}

// owns reports whether, at pos, name can only hold what the script got from its
// one mktemp.
func (s *removeScan) owns(name string, pos int) bool {
	made := s.made[name]
	if s.blind || shellSet[name] || strings.HasPrefix(name, "BASH_") ||
		len(made) != 1 || pos < made[0].after.from || pos >= made[0].after.to {
		return false
	}
	only, seen := s.plain[name]
	if !seen {
		only = s.onlyRead([]byte(name), made[0].value)
		s.plain[name] = only
	}
	return only
}

// onlyRead reports whether every place where name stands as a word is a plain
// read, its mktemp assignment or a part of that mktemp call.
func (s *removeScan) onlyRead(name []byte, value span) bool {
	for end := 0; ; {
		i := bytes.Index(s.bare[end:], name)
		if i < 0 {
			return true
		}
		i += end
		end = i + len(name)
		if end < len(s.bare) && isNameByte(s.bare[end]) {
			continue
		}
		start := i
		for start > 0 && isNameByte(s.bare[start-1]) {
			start--
		}
		// In -aNAME the name follows flags, not the start of another name.
		if start < i && (start == 0 || s.bare[start-1] != '-') {
			continue
		}
		if !s.reads[i] && (i < value.from || i >= value.to) {
			return false
		}
	}
}

func isNameByte(c byte) bool {
	return c == '_' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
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

// isMktemp reports whether w is $(mktemp ...), quoted or not, in a form that
// prints a new path or nothing.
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
		to, _ := wordLit(r.Word)
		if r.Op != syntax.RdrOut || r.N == nil || r.N.Value != "2" || to != "/dev/null" {
			return false
		}
	}
	c, ok := st.Cmd.(*syntax.CallExpr)
	if !ok || st.Negated || st.Background || len(c.Assigns) != 0 || len(c.Args) == 0 {
		return false
	}
	for _, a := range c.Args[1:] {
		lit, _ := wordLit(a)
		short := strings.HasPrefix(lit, "-") && !strings.HasPrefix(lit, "--")
		if short && strings.Contains(lit, "u") || lit == "--dry-run" || lit == "--help" || lit == "--version" {
			return false
		}
	}
	name, _ := wordLit(c.Args[0])
	return name == "mktemp" || name == "/bin/mktemp" || name == "/usr/bin/mktemp"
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
