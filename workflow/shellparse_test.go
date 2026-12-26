package workflow

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// brokenShells are scripts on which the error recovery of mvdan.cc/sh v3.13.1
// panics, in the parser or in a walk over the recovered tree (#58).
var brokenShells = map[string]string{
	"lost minus":      "year=$((year  1))",
	"doubled paren":   `text="$((jq -n x))"`,
	"comment in case": "case x in\n# c\n(",
}

func TestValidateBrokenBashFileDoesNotPanic(t *testing.T) {
	for name, script := range brokenShells {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "f.sh"), []byte(script+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			diags := ValidateBashFile(&Workflow{Nodes: []Node{{ID: "r", BashFile: "f.sh"}}}, filepath.Join(dir, "wf.sky"))
			// shellcheck, when installed, adds SKY-WF-101 findings of its own.
			if !slices.ContainsFunc(diags, func(d Diagnostic) bool {
				return d.Code == "SKY-WF-101" && strings.Contains(d.Message, "bash syntax error")
			}) {
				t.Errorf("want a SKY-WF-101 syntax error, got %+v", diags)
			}
		})
	}
}

func TestValidateBashFileSyntaxMessage(t *testing.T) {
	for name, tt := range map[string]struct{ script, want string }{
		"names the line":   {script: "echo ok\nif true; then\n", want: `node "r": bash syntax error at line 2: `},
		"bash-only syntax": {script: "a=(1 2)\necho \"${a[@]}\"\n"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "f.sh"), []byte(tt.script), 0o600); err != nil {
				t.Fatal(err)
			}
			diags := ValidateBashFile(&Workflow{Nodes: []Node{{ID: "r", BashFile: "f.sh"}}}, filepath.Join(dir, "wf.sky"))
			var got []string
			for _, d := range diags {
				if strings.Contains(d.Message, "bash syntax error") {
					got = append(got, d.Message)
				}
			}
			if tt.want == "" && len(got) != 0 || tt.want != "" && (len(got) != 1 || !strings.HasPrefix(got[0], tt.want)) {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}

// Every place lint parses bash, with and without a {{name}} that makes the
// SKY-WF-120 rule parse the text too.
func TestLintBrokenBashDoesNotPanic(t *testing.T) {
	for name, script := range brokenShells {
		for variant, text := range map[string]string{"plain": script, "placeholder": "echo {{kw}}\n" + script} {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "f.sh"), []byte(text+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			quoted, err := json.Marshal(text)
			if err != nil {
				t.Fatal(err)
			}
			for place, config := range map[string]string{
				"bash":            "bash = " + string(quoted),
				"loop.until.bash": "loop.until.bash = " + string(quoted) + "\nbash = \"true\"",
				"bash_file":       `bash_file = "./f.sh"`,
			} {
				t.Run(name+"/"+variant+"/"+place, func(t *testing.T) {
					got := lintShell(t, filepath.Join(dir, "wf.sky"), "params.kw.type = \"string\"\n", envNode("r", config, ""))
					if want := map[string]int{"plain": 0, "placeholder": 1}[variant]; len(got) != want {
						t.Errorf("got %+v, want %d SKY-WF-120", got, want)
					}
				})
			}
		}
	}
}

// FuzzBashText only asserts that no bash text panics the parse or the walk.
func FuzzBashText(f *testing.F) {
	for _, script := range brokenShells {
		f.Add(script)
	}
	f.Add("")
	f.Add("echo ok # note\n")
	f.Add("if true; then\n  cat <<'EOF'\n# x\nEOF\nfi\n")
	f.Add("case $x in a) ;; esac; y=$((1 + 2)); z=$(echo \"${x#y}\")\n")

	f.Fuzz(func(t *testing.T, s string) {
		mvdanSyntaxDiags("n", s)
		maskShellComments("{{x}}\n" + s)
		maskShellComments(s + "{{x}}")
	})
}
