package lintfmt

import (
	"bytes"
	"encoding/json"
	"testing"
)

func TestLintSARIF_empty(t *testing.T) {
	log := LintSARIF(nil, "")
	if log.Version != "2.1.0" {
		t.Errorf("version: got %q, want 2.1.0", log.Version)
	}
	if len(log.Runs) != 1 {
		t.Fatalf("runs: got %d, want 1", len(log.Runs))
	}
	if log.Runs[0].Tool.Driver.Name != "sky-lint" {
		t.Errorf("driver.name: got %q, want sky-lint", log.Runs[0].Tool.Driver.Name)
	}
	if len(log.Runs[0].Results) != 0 {
		t.Errorf("results: expected empty for no diagnostics")
	}
}

func TestLintSARIF_withDiags(t *testing.T) {
	diags := []LintDiagnostic{
		{File: "/repo/.sky/workflows/test.sky", Line: 5, Message: "step id required", Rule: "SKY-WF-002"},
		{File: "/repo/.sky/workflows/test.sky", Line: 0, Message: "file-level error", Rule: "SKY-WF-001"},
	}
	log := LintSARIF(diags, "/repo")

	if len(log.Runs[0].Results) != 2 {
		t.Fatalf("results: got %d, want 2", len(log.Runs[0].Results))
	}

	r0 := log.Runs[0].Results[0]
	if r0.RuleID != "SKY-WF-002" {
		t.Errorf("ruleId: got %q, want SKY-WF-002", r0.RuleID)
	}
	if r0.Level != "error" {
		t.Errorf("level: got %q, want error", r0.Level)
	}
	if len(r0.Locations) != 1 {
		t.Fatalf("locations: got %d", len(r0.Locations))
	}
	uri := r0.Locations[0].PhysicalLocation.ArtifactLocation.URI
	if uri != ".sky/workflows/test.sky" {
		t.Errorf("uri: got %q, want .sky/workflows/test.sky", uri)
	}
	if r0.Locations[0].PhysicalLocation.Region == nil {
		t.Error("region: expected non-nil for line > 0")
	} else if r0.Locations[0].PhysicalLocation.Region.StartLine != 5 {
		t.Errorf("startLine: got %d, want 5", r0.Locations[0].PhysicalLocation.Region.StartLine)
	}

	r1 := log.Runs[0].Results[1]
	if r1.Locations[0].PhysicalLocation.Region != nil {
		t.Error("region: expected nil for line == 0")
	}

	rules := log.Runs[0].Tool.Driver.Rules
	if len(rules) != 2 {
		t.Errorf("rules: got %d, want 2", len(rules))
	}
}

func TestLintSARIF_severityLevels(t *testing.T) {
	diags := []LintDiagnostic{
		{File: "a.sky", Rule: "SKY-WF-045"},
		{File: "a.sky", Rule: "SKY-WF-111", Severity: "warning"},
		{File: "a.sky", Rule: "SKY-WF-114", Severity: "info"},
	}
	results := LintSARIF(diags, "").Runs[0].Results
	for i, want := range []string{"error", "warning", "note"} {
		if results[i].Level != want {
			t.Errorf("%s: level %q, want %q", diags[i].Rule, results[i].Level, want)
		}
	}
}

func TestLintSARIF_validJSON(t *testing.T) {
	diags := []LintDiagnostic{
		{File: "test.sky", Line: 1, Message: "test", Rule: "SKY-WF-001"},
	}
	log := LintSARIF(diags, "")
	var buf bytes.Buffer
	if err := json.NewEncoder(&buf).Encode(log); err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(buf.Bytes(), &m); err != nil {
		t.Fatalf("not valid JSON: %v\n%s", err, buf.String())
	}
	if m["version"] != "2.1.0" {
		t.Errorf("version: got %v", m["version"])
	}
}
