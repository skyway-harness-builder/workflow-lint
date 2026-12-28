package workflow

import (
	"fmt"
	"path/filepath"
	"regexp"

	"github.com/skyway-harness-builder/skyerr"
)

// destructivePatterns are the bash input patterns that trigger SKY-WF-063.
// Must stay in sync with the default rules in internal/runner/safety.go.
var destructivePatterns = []*regexp.Regexp{
	regexp.MustCompile(`rm\s+-[rRf]`),
	regexp.MustCompile(`sudo\s`),
	regexp.MustCompile(`curl.*\|\s*(bash|sh)`),
	regexp.MustCompile(`>\s*/etc/`),
}

// ValidateSafetyClass flags any bash node whose command, inline or in its
// bash_file script, matches a destructive pattern but does not carry
// safety: requires_permission. Comment-only lines and removes that
// provenRemoves shows to be safe do not count. wfPath resolves relative
// bash_file paths, as in ValidateBashFile.
func ValidateSafetyClass(wf *Workflow, wfPath string) []SchemaIssue {
	if wf == nil || len(wf.Nodes) == 0 {
		return nil
	}
	wfDir := filepath.Dir(wfPath)
	var issues []SchemaIssue
	for _, n := range wf.Nodes {
		if n.Safety == "requires_permission" {
			continue
		}
		script, field, label, ok := shellRuleText(&n, wfDir)
		if !ok {
			continue
		}
		var code string
		var proven map[int]bool
		for _, pat := range destructivePatterns {
			if !pat.MatchString(script) {
				continue
			}
			if code == "" { // parse only a script that matches
				code, proven = blankCommentLines(script), provenRemoves(script)
			}
			if runs(pat, script, code, proven) {
				issues = append(issues, SchemaIssue{
					NodeID:  n.ID,
					Pointer: fmt.Sprintf("/nodes/%s/%s", n.ID, field),
					Message: fmt.Sprintf("node %q: %s command matches destructive pattern %q \u2014 add safety: requires_permission or rewrite the command", n.ID, label, pat.String()),
					Code:    skyerr.ErrSafetyClassMissing,
				})
				break
			}
		}
	}
	return issues
}

// runs reports whether pat matches script at a place that counts. code is
// script with its comment-only lines blanked.
func runs(pat *regexp.Regexp, script, code string, proven map[int]bool) bool {
	for _, m := range pat.FindAllStringIndex(script, -1) {
		if script[m[0]] == code[m[0]] && !proven[m[0]] {
			return true
		}
	}
	return false
}
