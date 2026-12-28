package workflow

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func writeFiles(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for rel, content := range files {
		full := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// scriptWorkflow renders a workflow from envNode blocks.
func scriptWorkflow(nodes ...string) string {
	return "⊕meta⊕\nname = \"w\"\n⊕⊕\n\n" + strings.Join(nodes, "")
}

func TestLintScriptOutputReads(t *testing.T) {
	check := envNode("check", `bash_file = "./check.sh"`, "")
	scan := envNode("code-scan", `bash = "echo hi"`, "")
	loop := envNode("again", "bash = \"echo\"\nloop.until.bash = \"true\"", "")
	tests := []struct {
		name   string
		meta   string   // added to the meta block
		nodes  []string // added to the check node
		script string
		want   []string // variables reported
	}{
		// skyway sets SKY_<KEY> per var, so these params give SKY_OUTPUT_ names.
		{name: "declared param", meta: "params.output_dir.type = \"string\"\n", script: `echo "$SKY_OUTPUT_DIR"`},
		{name: "declared param with a dash", meta: "params.Output-dir.type = \"string\"\n", script: `echo "$SKY_OUTPUT_DIR"`},
		{name: "another param", meta: "params.output_dir.type = \"string\"\n", script: `echo "$SKY_OUTPUT_FILE"`, want: []string{"SKY_OUTPUT_FILE"}},
		{name: "quoted read name", script: "read -r \"SKY_OUTPUT_A\" 'SKY_OUTPUT_B'\necho $SKY_OUTPUT_A $SKY_OUTPUT_B"},
		{name: "quoted printf -v name", script: "printf -v \"SKY_OUTPUT_A\" x\necho $SKY_OUTPUT_A"},
		{name: "printf -vNAME", script: "printf -vSKY_OUTPUT_A x\necho $SKY_OUTPUT_A"},
		{name: "builtin and command read", script: "builtin read -r SKY_OUTPUT_A\ncommand read -r SKY_OUTPUT_B\necho $SKY_OUTPUT_A $SKY_OUTPUT_B"},
		{name: "arithmetic command", script: "(( SKY_OUTPUT_A = 1 ))\n(( SKY_OUTPUT_B += 1 ))\n(( SKY_OUTPUT_C++ ))\n(( --SKY_OUTPUT_D ))\necho $SKY_OUTPUT_A $SKY_OUTPUT_B $SKY_OUTPUT_C $SKY_OUTPUT_D"},
		{name: "let", script: "let SKY_OUTPUT_A=1\necho $SKY_OUTPUT_A"},
		{name: "arithmetic for", script: "for ((SKY_OUTPUT_A=0; SKY_OUTPUT_A<1; SKY_OUTPUT_A++)); do echo $SKY_OUTPUT_A; done"},
		{name: "arithmetic comparison assigns nothing", script: "(( SKY_OUTPUT_A == 1 ))\necho $SKY_OUTPUT_A", want: []string{"SKY_OUTPUT_A"}},
		{name: "dollar", script: `echo "$SKY_OUTPUT_REVIEW"`, want: []string{"SKY_OUTPUT_REVIEW"}},
		{name: "braces with default", script: `echo "${SKY_OUTPUT_REVIEW:-none}"`, want: []string{"SKY_OUTPUT_REVIEW"}},
		{name: "once per script, in order", script: "echo $SKY_OUTPUT_B ${#SKY_OUTPUT_A}\necho $SKY_OUTPUT_B", want: []string{"SKY_OUTPUT_B", "SKY_OUTPUT_A"}},
		{name: "indirect", script: `echo "${!SKY_OUTPUT_A}"`, want: []string{"SKY_OUTPUT_A"}},
		{name: "unquoted here-doc", script: "cat <<EOF\n$SKY_OUTPUT_A\nEOF", want: []string{"SKY_OUTPUT_A"}},
		{name: "node of the workflow", nodes: []string{scan}, script: `echo "$SKY_OUTPUT_CODE_SCAN" "$SKY_OUTPUT_CHECK"`},
		{name: "lower case is another variable", nodes: []string{scan}, script: `echo "$SKY_OUTPUT_code_scan"`, want: []string{"SKY_OUTPUT_code_scan"}},
		{name: "loop variable in a workflow with a loop", nodes: []string{loop}, script: `echo "$SKY_OUTPUT__LOOP"`},
		{name: "loop variable without a loop", script: `echo "$SKY_OUTPUT__LOOP"`, want: []string{"SKY_OUTPUT__LOOP"}},
		{name: "comment", script: "# $SKY_OUTPUT_A\necho ok # ${SKY_OUTPUT_B}"},
		{name: "single quotes and quoted here-doc", script: "echo '$SKY_OUTPUT_A' \\$SKY_OUTPUT_B\ncat <<'EOF'\n$SKY_OUTPUT_C\nEOF"},
		{name: "name without expansion", script: `printenv SKY_OUTPUT_A`},
		{name: "prefix listing", script: `echo "${!SKY_OUTPUT_@}" "${!SKY_OUTPUT_A*}" "$SKY_OUTPUT_"`},
		{name: "assigned", script: "SKY_OUTPUT_A=1\nexport SKY_OUTPUT_B=2\necho $SKY_OUTPUT_A $SKY_OUTPUT_B"},
		{name: "assigned later in a function", script: "f() { local SKY_OUTPUT_A=1; }\necho $SKY_OUTPUT_A"},
		{name: "assigned by builtins", script: "read -r SKY_OUTPUT_A SKY_OUTPUT_B\nprintf -v SKY_OUTPUT_C x\nmapfile -t SKY_OUTPUT_D\nfor SKY_OUTPUT_E in 1; do :; done\necho $SKY_OUTPUT_A $SKY_OUTPUT_B $SKY_OUTPUT_C $SKY_OUTPUT_D $SKY_OUTPUT_E"},
		{name: "assigned by default expansion", script: ": \"${SKY_OUTPUT_A:=x}\"\necho $SKY_OUTPUT_A"},
		{name: "export without value assigns nothing", script: "export SKY_OUTPUT_A\necho $SKY_OUTPUT_A", want: []string{"SKY_OUTPUT_A"}},
		{name: "printf without -v assigns nothing", script: `printf '%s' SKY_OUTPUT_A "$SKY_OUTPUT_A"`, want: []string{"SKY_OUTPUT_A"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			writeFiles(t, dir, map[string]string{"check.sh": "#!/bin/bash\n" + tt.script + "\n"})
			raw := strings.Replace(scriptWorkflow(append([]string{check}, tt.nodes...)...), "⊕⊕", tt.meta+"⊕⊕", 1)
			diags := LintBytes(filepath.Join(dir, "workflow.sky"), []byte(raw))
			// A workflow that fails an earlier check never reaches SKY-WF-121.
			for _, d := range diags {
				if d.Severity == "" && d.Code != "SKY-WF-121" {
					t.Fatalf("unexpected blocking diagnostic: %+v", d)
				}
			}
			got := codeDiags(diags, "SKY-WF-121")
			if len(got) != len(tt.want) {
				t.Fatalf("got %+v, want %v", got, tt.want)
			}
			for i, name := range tt.want {
				want := `node "check": bash_file "./check.sh" reads ` + name + ","
				if !strings.HasPrefix(got[i].Message, want) || got[i].Severity != "" {
					t.Errorf("got %+v, want an error starting with %q", got[i], want)
				}
			}
		})
	}
}

// A script that does not parse is SKY-WF-101's, and a missing one SKY-WF-100's.
func TestLintScriptOutputReadsSkips(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{"broken.sh": "echo $SKY_OUTPUT_A\nif\n"})
	for _, script := range []string{"./broken.sh", "./missing.sh"} {
		raw := scriptWorkflow(envNode("check", `bash_file = "`+script+`"`, ""))
		diags := LintBytes(filepath.Join(dir, "workflow.sky"), []byte(raw))
		if got := codeDiags(diags, "SKY-WF-121"); len(got) != 0 || len(diags) == 0 {
			t.Errorf("%s: got %+v, want other findings and no SKY-WF-121", script, diags)
		}
	}
}

// skyway's loader replaces the bash_file line with bash = <script> before it
// lints. That node is inline bash, which SKY-WF-121 leaves alone.
func TestLintScriptOutputReadsExpandedSource(t *testing.T) {
	raw := scriptWorkflow(envNode("check", `bash = "echo $SKY_OUTPUT_REVIEW"`, ""))
	if got := codeDiags(LintBytes("w.sky", []byte(raw)), "SKY-WF-121"); len(got) != 0 {
		t.Errorf("got %+v, want no SKY-WF-121", got)
	}
}

func TestLintSharedScripts(t *testing.T) {
	one := scriptWorkflow(envNode("check", `bash_file = "./check.sh"`, ""))
	two := scriptWorkflow(
		envNode("check", `bash_file = "./check.sh"`, ""),
		envNode("again", `bash_file = "./copy.sh"`, ""),
	)
	outside := scriptWorkflow(envNode("check", `bash_file = "../check.sh"`, ""))
	const body = "#!/bin/bash\necho ok\n"
	const marked = "#!/bin/bash\n  # sky-lint: shared\necho ok\n"
	tests := []struct {
		name  string
		files map[string]string
		links map[string]string // new path -> old path, symlinked
		hard  map[string]string // new path -> old path, hard linked
		lint  []string
		want  [][]string // per finding, the files it names, in order
	}{
		{
			name:  "identical scripts",
			files: map[string]string{"a/w.sky": one, "a/check.sh": body, "b/w.sky": one, "b/check.sh": body},
			lint:  []string{"b/w.sky", "a/w.sky"},
			want:  [][]string{{"a/check.sh", "a/w.sky", "b/check.sh", "b/w.sky"}},
		},
		{
			name: "one finding per content, sorted",
			files: map[string]string{
				"a/w.sky": one, "a/check.sh": "echo z\n", "b/w.sky": one, "b/check.sh": "echo z\n",
				"c/w.sky": one, "c/check.sh": body, "d/w.sky": one, "d/check.sh": body, "e/w.sky": one, "e/check.sh": body,
			},
			lint: []string{"e/w.sky", "d/w.sky", "c/w.sky", "b/w.sky", "a/w.sky"},
			want: [][]string{{"a/check.sh", "a/w.sky", "b/check.sh", "b/w.sky"}, {"c/check.sh", "c/w.sky", "d/check.sh", "d/w.sky", "e/check.sh", "e/w.sky"}},
		},
		{
			name:  "different content",
			files: map[string]string{"a/w.sky": one, "a/check.sh": body, "b/w.sky": one, "b/check.sh": body + "\n"},
			lint:  []string{"a/w.sky", "b/w.sky"},
		},
		{
			name:  "one file used by two workflows",
			files: map[string]string{"check.sh": body, "a/w.sky": outside, "b/w.sky": outside},
			lint:  []string{"a/w.sky", "b/w.sky"},
		},
		{
			name:  "symlinked script",
			files: map[string]string{"a/w.sky": one, "a/check.sh": body, "b/w.sky": one},
			links: map[string]string{"b/check.sh": "a/check.sh"},
			lint:  []string{"a/w.sky", "b/w.sky"},
		},
		{
			name:  "two nodes of one workflow",
			files: map[string]string{"a/w.sky": two, "a/check.sh": body, "a/copy.sh": body},
			lint:  []string{"a/w.sky"},
		},
		{
			name:  "same workflow twice",
			files: map[string]string{"a/w.sky": two, "a/check.sh": body, "a/copy.sh": body},
			links: map[string]string{"link.sky": "a/w.sky"},
			lint:  []string{"a/w.sky", "a/w.sky", "a/../a/w.sky", "link.sky"},
		},
		{
			name:  "copy next to a shared file",
			files: map[string]string{"check.sh": body, "a/w.sky": outside, "b/w.sky": outside, "c/w.sky": one, "c/check.sh": body},
			lint:  []string{"a/w.sky", "b/w.sky", "c/w.sky"},
			want:  [][]string{{"check.sh", "a/w.sky", "check.sh", "b/w.sky", "c/check.sh", "c/w.sky"}},
		},
		{
			name:  "marker",
			files: map[string]string{"a/w.sky": one, "a/check.sh": marked, "b/w.sky": one, "b/check.sh": marked},
			lint:  []string{"a/w.sky", "b/w.sky"},
		},
		{
			name:  "hard linked script",
			files: map[string]string{"a/w.sky": one, "a/check.sh": body, "b/w.sky": one},
			hard:  map[string]string{"b/check.sh": "a/check.sh"},
			lint:  []string{"a/w.sky", "b/w.sky"},
		},
		// Where the file system tells the cases apart, the other spelling is a
		// missing file, and there is no finding either.
		{
			name: "one script, two letter cases",
			files: map[string]string{
				"check.sh": body, "a/w.sky": outside,
				"b/w.sky": scriptWorkflow(envNode("check", `bash_file = "../Check.sh"`, "")),
			},
			lint: []string{"a/w.sky", "b/w.sky"},
		},
		{
			name:  "one workflow, two letter cases",
			files: map[string]string{"a/w.sky": two, "a/check.sh": body, "a/copy.sh": body},
			lint:  []string{"a/w.sky", "A/w.sky"},
		},
		{
			name:  "unreadable workflow and missing script",
			files: map[string]string{"a/w.sky": one, "b/w.sky": "nonsense"},
			lint:  []string{"a/w.sky", "b/w.sky", "c/w.sky"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			writeFiles(t, ".", tt.files)
			for link, old := range tt.links {
				abs, err := filepath.Abs(old)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(abs, link); err != nil {
					t.Skip("no symlinks:", err)
				}
			}
			for link, old := range tt.hard {
				if err := os.Link(old, link); err != nil {
					t.Skip("no hard links:", err)
				}
			}
			got := LintSharedScripts(tt.lint)
			if len(got) != len(tt.want) {
				t.Fatalf("got %+v, want %d findings", got, len(tt.want))
			}
			for i, files := range tt.want {
				d := got[i]
				// The finding is filed under the first workflow it names.
				sky := files[slices.IndexFunc(files, func(f string) bool { return strings.HasSuffix(f, ".sky") })]
				if d.Code != "SKY-WF-122" || d.Severity != "warning" || filepath.ToSlash(d.File) != sky {
					t.Errorf("got %+v", d)
				}
				rest := filepath.ToSlash(d.Message)
				for _, f := range files {
					_, after, ok := strings.Cut(rest, f)
					if !ok {
						t.Errorf("message %q does not name %v in order", d.Message, files)
						break
					}
					rest = after
				}
			}
		})
	}
}
