package workflow

import (
	"os"
	"path/filepath"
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
			if !hasCode(diags, "SKY-WF-101") {
				t.Errorf("want SKY-WF-101, got %+v", diags)
			}
		})
	}
}
