package workflow

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/skyway-harness-builder/skyerr"
)

// destructivePatterns are the bash input patterns that trigger SKY-WF-063,
// besides the removes unsafeRemove finds.
var destructivePatterns = []*regexp.Regexp{
	regexp.MustCompile(`sudo\s`),
	regexp.MustCompile(`curl.*\|\s*(bash|sh)`),
	regexp.MustCompile(`>\s*/etc/`),
}

// ValidateSafetyClass flags any bash or loop.until.bash text that runs a
// destructive command in a node without safety: requires_permission. Lines
// that hold only a comment do not count.
func ValidateSafetyClass(wf *Workflow) []SchemaIssue {
	if wf == nil || len(wf.Nodes) == 0 {
		return nil
	}
	var issues []SchemaIssue
	for _, n := range wf.Nodes {
		if n.Safety == "requires_permission" {
			continue
		}
		for _, body := range []struct{ field, script string }{{"bash", n.Bash}, {"loop/until/bash", loopUntilBash(&n)}} {
			if body.script == "" {
				continue
			}
			if why := destructiveCommand(body.script); why != "" {
				issues = append(issues, SchemaIssue{
					NodeID:  n.ID,
					Pointer: fmt.Sprintf("/nodes/%s/%s", n.ID, body.field),
					Message: fmt.Sprintf("node %q: %s command %s; add safety: requires_permission or rewrite the command", n.ID, strings.ReplaceAll(body.field, "/", "."), why),
					Code:    skyerr.ErrSafetyClassMissing,
				})
				break
			}
		}
	}
	return issues
}

func loopUntilBash(n *Node) string {
	if n.Loop == nil {
		return ""
	}
	return n.Loop.Until.Bash
}

// destructiveCommand says what in script needs permission, or "".
func destructiveCommand(script string) string {
	if line := unsafeRemove(script); line != "" {
		return "removes more than one quoted file or its own mktemp path (" + line + ")"
	}
	text := blankCommentLines(script)
	for _, pat := range destructivePatterns {
		if pat.MatchString(text) {
			return fmt.Sprintf("matches destructive pattern %q", pat.String())
		}
	}
	return ""
}
