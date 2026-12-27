package workflow

import "testing"

// Scripts that SKY-WF-063 accepts.
var allowedRemoves = []struct{ name, script string }{
	{"comment line", "# never rm -rf the tree\necho ok"},
	{"indented comment with sudo", "if true; then\n\t# sudo rm -rf /\n\techo ok\nfi"},
	{"rm one quoted file", `rm "$f"`},
	{"rm -f one quoted file", `rm -f "$f"`},
	{"rm -f --", `rm -f -- "$f"`},
	{"rm -f single quoted", `rm -f '.sky-out/gate.sh'`},
	{"rm -f quoted path", `rm -f "$dir/gate.sh"`},
	{"rm -f in a function", "f=1\ncleanup() { rm -f \"$1\"; }"},
	{"rm -f with redirect", `rm -f "$f" 2>/dev/null || true`},
	{"command rm -f", `command rm -f "$f"`},
	{"path rm -f", `/bin/rm -f "$f"`},
	{"command -v rm", `command -v rm >/dev/null`},
	{"mktemp direct", "TMP=$(mktemp -d)\nrm -rf \"$TMP\""},
	{"mktemp braces and quoted substitution", "TMP=\"$(mktemp -d \"${TMPDIR:-/tmp}/a.XXXXXX\")\"\nrm -rf \"${TMP}\""},
	{"mktemp trap", "TMP=$(mktemp -d)\ntrap 'rm -rf \"$TMP\"' EXIT"},
	{"mktemp trap with more commands", "TMP=$(mktemp -d)\ntrap 'rm -rf \"$TMP\"; echo done' EXIT INT"},
	{"mktemp or exit", "TMP=$(mktemp -d) || exit 1\ntrap 'rm -rf \"$TMP\"' EXIT"},
	{"mktemp, function defined later", "TMP=$(mktemp -d)\ncleanup() { rm -rf \"$TMP\"; }\ntrap cleanup EXIT"},
	{"mktemp two targets", "a=$(mktemp)\nb=$(mktemp -d)\nrm -rf \"$a\" \"$b\""},
	{"mktemp two targets without -r", "a=$(mktemp)\nb=$(mktemp)\nrm -f \"$a\" \"$b\""},
	{"local mktemp in a function", "f() {\n  local out\n  out=$(mktemp -d)\n  [ -f x ] || { rm -rf \"$out\"; exit 1; }\n  rm -rf \"$out\"\n}"},
	{"local declaration with mktemp", "f() {\n  local out=$(mktemp -d)\n  rm -rf \"$out\"\n}"},
	{"mktemp next to read of another variable", "tmp=$(mktemp -d)\ntrap 'rm -rf \"$tmp\"' EXIT\nread -r job name <\"$tmp/jobs\""},
}

// Scripts that SKY-WF-063 rejects: each could remove something else.
var rejectedRemoves = []struct{ name, script string }{
	{"rm -f two files", `rm -f "$a" "$b"`},
	{"rm -f quoted and plain file", `rm -f "$gate" .sky-out/v.md`},
	{"rm one own and one foreign", "a=$(mktemp)\nrm -f \"$a\" \"$b\""},
	{"rm -f plain file", "rm -f build.log"},
	{"rm -f unquoted", `rm -f $f`},
	{"rm -f wildcard after quoted", `rm -f "$TMP"/*`},
	{"rm mktemp wildcard", "TMP=$(mktemp -d)\nrm -rf \"$TMP\"/*"},
	{"rm mktemp subpath", "TMP=$(mktemp -d)\nrm -rf \"$TMP/sub\""},
	{"rm mktemp unquoted", "TMP=$(mktemp -d)\nrm -rf $TMP"},
	{"rm mktemp and home", "TMP=$(mktemp -d)\nrm -rf \"$TMP\" \"$HOME\""},
	{"rm -r one file", `rm -r "$d"`},
	{"rm -rf foreign", `rm -rf "$d"`},
	{"rm array", `rm -f "${files[@]}"`},
	{"rm all args", `rm -f "$@"`},
	{"rm array default", `rm -f "${x:-$@}"`},
	{"rm command output", `rm -f "$(ls)"`},
	{"escaped rm", `\rm -rf "$d"`},
	{"xargs -0 rm -f", `ls | xargs -0 rm -f`},
	{"eval beside own remove", "eval \"$x\"\nTMP=$(mktemp -d)\nrm -rf \"$TMP\""},
	{"eval beside one file", "eval \"$x\"\nrm -f \"$f\""},
	{"git rm", "git rm -rf dir"},
	{"rm in a string", `echo "rm -rf /"`},
	{"comment text in a string", "echo \"\n# x\" | sh -s 'rm -rf /'"},
	{"comment text in a here-doc", "bash <<EOF\n# rm -rf /\nEOF"},
	{"comment after code", "echo ok # rm -rf /"},
	{"does not parse", "rm -f \"$f\"\n("},
	{"does not parse, comment", "# rm -rf /\n("},
	{"carriage return", "rm -f \"$f\"\r\n"},
	{"carriage return, comment", "# rm -rf /\r\necho"},
	{"function given the path", "TMP=$(mktemp -d)\nclean() { rm -rf \"$1\"; }\nclean \"$TMP\""},
	{"function named rm", "rm() { command rm -r \"$@\"; }\nrm -f \"$f\""},
	{"alias rm", "alias rm='rm -r'\nrm -f \"$f\""},
	{"function named mktemp", "mktemp() { echo /; }\nTMP=$(mktemp)\nrm -rf \"$TMP\""},
	{"variable from outside", `rm -rf "$TMP"`},
	{"trap with no mktemp", `trap 'rm -rf "$TMP"' EXIT`},
	{"rm before mktemp", "rm -rf \"$TMP\"\nTMP=$(mktemp -d)"},
	{"trap before mktemp", "trap 'rm -rf \"$TMP\"' EXIT\nTMP=$(mktemp -d)"},
	{"function before mktemp", "c() { rm -rf \"$TMP\"; }\nc\nTMP=$(mktemp -d)"},
	{"conditional mktemp", "[ -n \"$x\" ] && TMP=$(mktemp -d)\nrm -rf \"$TMP\""},
	{"mktemp in if", "if x; then TMP=$(mktemp -d); fi\nrm -rf \"$TMP\""},
	{"mktemp in a subshell", "(TMP=$(mktemp -d))\nrm -rf \"$TMP\""},
	{"mktemp in a pipeline", "TMP=$(mktemp -d) | cat\nrm -rf \"$TMP\""},
	{"mktemp in the background", "TMP=$(mktemp -d) &\nrm -rf \"$TMP\""},
	{"prefix mktemp", "TMP=$(mktemp -d) true\nrm -rf \"$TMP\""},
	{"mktemp fallback", "TMP=$(mktemp -d) || TMP=/\nrm -rf \"$TMP\""},
	{"fallback inside substitution", "TMP=$(mktemp -d || echo /)\nrm -rf \"$TMP\""},
	{"substitution with more", "TMP=$(mktemp -d)/..\nrm -rf \"$TMP\""},
	{"assigned twice", "TMP=$(mktemp -d)\nTMP=$HOME\nrm -rf \"$TMP\""},
	{"assigned twice by mktemp", "TMP=$(mktemp -d)\nTMP=$(mktemp -d)\nrm -rf \"$TMP\""},
	{"appended", "TMP=$(mktemp -d)\nTMP+=/..\nrm -rf \"$TMP\""},
	{"assigned after the trap", "TMP=$(mktemp -d)\ntrap 'rm -rf \"$TMP\"' EXIT\nTMP=/"},
	{"assigned in the trap", "TMP=$(mktemp -d)\ntrap 'TMP=/; rm -rf \"$TMP\"' EXIT"},
	{"assigned in another trap", "TMP=$(mktemp -d)\ntrap 'TMP=/' DEBUG\nrm -rf \"$TMP\""},
	{"computed trap", "TMP=$(mktemp -d)\ntrap \"$x\" DEBUG\nrm -rf \"$TMP\""},
	{"double-quoted trap", "TMP=$(mktemp -d)\ntrap \"rm -rf $TMP\" EXIT"},
	{"export", "TMP=$(mktemp -d)\nexport TMP\nrm -rf \"$TMP\""},
	{"export with value", "export TMP=$(mktemp -d)\nrm -rf \"$TMP\""},
	{"read", "TMP=$(mktemp -d)\nread -r TMP\nrm -rf \"$TMP\""},
	{"read array", "TMP=$(mktemp -d)\nread -ra TMP\nrm -rf \"$TMP\""},
	{"read computed name", "TMP=$(mktemp -d)\nread -r \"$n\"\nrm -rf \"$TMP\""},
	{"builtin read", "TMP=$(mktemp -d)\nbuiltin read TMP\nrm -rf \"$TMP\""},
	{"for", "TMP=$(mktemp -d)\nfor TMP in /; do :; done\nrm -rf \"$TMP\""},
	{"printf -v", "TMP=$(mktemp -d)\nprintf -v TMP /\nrm -rf \"$TMP\""},
	{"mapfile", "TMP=$(mktemp -d)\nmapfile TMP\nrm -rf \"$TMP\""},
	{"getopts", "TMP=$(mktemp -d)\ngetopts a TMP\nrm -rf \"$TMP\""},
	{"unset", "TMP=$(mktemp -d)\nunset TMP\nrm -rf \"$TMP\""},
	{"default assignment", "TMP=$(mktemp -d)\n: \"${TMP:=/}\"\nrm -rf \"$TMP\""},
	{"arithmetic", "TMP=$(mktemp -d)\n((TMP=1))\nrm -rf \"$TMP\""},
	{"redirect name", "TMP=$(mktemp -d)\nexec {TMP}>x\nrm -rf \"$TMP\""},
	{"bare read", "REPLY=$(mktemp -d)\nread -r\nrm -rf \"$REPLY\""},
	{"cd changes PWD", "PWD=$(mktemp -d)\ncd /\nrm -rf \"$PWD\""},
	{"nameref", "TMP=$(mktemp -d)\ndeclare -n r=TMP\nr=/\nrm -rf \"$TMP\""},
	{"source", "TMP=$(mktemp -d)\nsource ./x\nrm -rf \"$TMP\""},
	{"dot", "TMP=$(mktemp -d)\n. ./x\nrm -rf \"$TMP\""},
	{"local elsewhere", "TMP=$(mktemp -d)\nf() { local TMP=/; rm -rf \"$TMP\"; }"},
	{"local after mktemp", "f() {\n  TMP=$(mktemp -d)\n  local TMP\n  rm -rf \"$TMP\"\n}"},
	{"trap on a local", "f() {\n  local t\n  t=$(mktemp -d)\n  trap 'rm -rf \"$t\"' EXIT\n}"},
	{"local used outside its function", "f() { local t=$(mktemp -d); }\nf\nrm -rf \"$t\""},
}

// Removes the text match never reported. This rule only takes findings away, so
// they stay unreported (issue #68).
var unreportedRemoves = []struct{ name, script string }{
	{"rm two files", `rm "$a" "$b"`},
	{"rm unquoted", `rm $f`},
	{"rm wildcard", `rm *.log`},
	{"rm --recursive", `rm --recursive --force "$d"`},
	{"rm -v -rf", `rm -v -rf "$d"`},
	{"rm flag after target", `rm "$d" -rf`},
	{"rm quoted flag", `rm "-rf" "$d"`},
	{"rm brace", `rm {a,b}`},
	{"quoted rm", `"rm" -rf "$d"`},
	{"xargs rm", `ls | xargs rm`},
	{"env rm", `env rm a b`},
	{"find -delete", `find "$d" -delete`},
	{"find -exec rm", `find . -exec rm {} +`},
	{"bash -c", `bash -c 'rm a b'`},
	{"eval string", `eval 'rm a b'`},
	{"double-quoted trap, no -f", "trap \"rm $a $b\" EXIT"},
	{"parallel rm", "ls | parallel rm"},
	{"computed trap inside bash -c", "echo a long first line that the string does not have\nbash -c 'trap \"rm $x\" EXIT'"},
	{"rm quoted prefix", `rm "$f"/x`},
	{"rm one plain file", "rm build.log"},
	{"comment line between rm and its flags", "rm\n# x\n-rf /"},
	{"xargs rm in a mktemp script", "TMP=$(mktemp -d)\nls | xargs rm"},
}

func shellNodes(script string) map[string]Node {
	return map[string]Node{
		"bash":            {ID: "n", Bash: script},
		"loop.until.bash": {ID: "n", Loop: &LoopConfig{Until: LoopCondition{Bash: script}}},
	}
}

func safetyHits(script, safety string) int {
	return len(ValidateSafetyClass(&Workflow{Nodes: []Node{{ID: "n", Bash: script, Safety: safety}}}))
}

// textMatched is the check as it was: any pattern anywhere in the text.
func textMatched(script string) bool {
	for _, pat := range destructivePatterns {
		if pat.MatchString(script) {
			return true
		}
	}
	return false
}

func TestSafetyClassRemoves(t *testing.T) {
	for _, tc := range allowedRemoves {
		if got := safetyHits(tc.script, ""); got != 0 {
			t.Errorf("%s: want no issue, got %d\n%s", tc.name, got, tc.script)
		}
	}
	for _, tc := range rejectedRemoves {
		if got := safetyHits(tc.script, ""); got != 1 {
			t.Errorf("%s: want 1 issue, got %d\n%s", tc.name, got, tc.script)
		}
		if !textMatched(tc.script) {
			t.Errorf("%s: a new finding, the text match never reported it", tc.name)
		}
		if got := safetyHits(tc.script, "requires_permission"); got != 0 {
			t.Errorf("%s: requires_permission did not suppress", tc.name)
		}
	}
	for _, tc := range unreportedRemoves {
		if got := safetyHits(tc.script, ""); got != 0 || textMatched(tc.script) {
			t.Errorf("%s: want no issue and no text match, got %d\n%s", tc.name, got, tc.script)
		}
	}
}

func TestSecretsInShellComments(t *testing.T) {
	for _, tc := range []struct {
		name, script string
		want         int
	}{
		{"comment line", "# ${env:TOKEN}\necho ok", 0},
		{"indented comment", "if x; then\n  # ${env:TOKEN}\n  :\nfi", 0},
		{"comment ending in a backslash", "# ${env:TOKEN} \\\necho ok", 0},
		{"code", `echo ${env:TOKEN}`, 1},
		{"comment after code", `echo ok # ${env:TOKEN}`, 1},
		{"hash line in a here-doc", "cat <<EOF\n# ${env:TOKEN}\nEOF", 1},
		{"hash line in a string", "echo \"\n# ${env:TOKEN}\"", 1},
		{"does not parse", "# ${env:TOKEN}\n(", 1},
		{"carriage return", "# ${env:TOKEN}\r\necho", 1},
	} {
		for field, n := range shellNodes(tc.script) {
			if got := ValidateSecrets(&Workflow{Nodes: []Node{n}}); len(got) != tc.want {
				t.Errorf("%s (%s): issues = %d, want %d: %v", tc.name, field, len(got), tc.want, got)
			}
		}
	}
}

// No input may stop the linter or make it report what the text match did not.
func FuzzShellRules(f *testing.F) {
	for _, tc := range allowedRemoves {
		f.Add(tc.script)
	}
	for _, tc := range rejectedRemoves {
		f.Add(tc.script)
	}
	f.Add("rm\n# x\n-rf /")
	f.Fuzz(func(t *testing.T, script string) {
		if safetyHits(script, "") != 0 && !textMatched(script) {
			t.Errorf("new finding: %q", script)
		}
	})
}
