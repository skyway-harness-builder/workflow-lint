# workflow-lint

Standalone open-source linter for [Skylence](https://skylence.be) `.sky` workflow files.

## Install

Download a prebuilt binary from [GitHub Releases](https://github.com/skyway-harness-builder/workflow-lint/releases), or build from source:

```sh
go install github.com/skyway-harness-builder/workflow-lint@latest
```

## Usage

```sh
workflow-lint [--format text|json|sarif] [--repo-root <path>] <file|glob>...
```

In a pattern, `**` as a whole path segment matches zero or more directories, anywhere and any number of times (`repos/*/**/*.sky`, `**/workflows/*.sky`). Quote such patterns so your shell passes them through unexpanded.

To name a directory such as `app[1]` literally in front of `**`, write `app\[1]` (`app[[]1]` on Windows, where `\` separates directories).

**Exit codes:** `0` = no problems (or warnings only), `1` = blocking problems found, `2` = tool error.

### `bash_file` nodes

A bash node may carry its script in a separate file via `bash_file = "./script.sh"`
(relative to the `.sky` file) instead of an inline `bash = "..."`. The two are
mutually exclusive. Related lint codes:

- `SKY-WF-099` — both `bash` and `bash_file` set on the same node (blocking; also
  rejected at parse time as `SKY-WF-024`).
- `SKY-WF-100` — `bash_file` references a script that does not exist (blocking).
- `SKY-WF-101` — bash syntax / shellcheck findings in the referenced script
  (warning, non-blocking; does not affect the exit code). shellcheck is used when
  it is on `PATH`; its absence is silent.

### Shell safety

Both codes are errors. A line that holds only a shell comment does not count,
unless the script does not parse or holds a carriage return.

- `SKY-WF-057`: `${env:NAME}` in a place that does not support it, `bash`,
  `bash_file` scripts and `loop.until.bash` included.
- `SKY-WF-063`: a `bash` or `bash_file` node with `rm -r` or `rm -f`, `sudo`, a download piped
  into a shell, or a write under `/etc/`, and no
  `safety = "requires_permission"`.

`rm -r` and `rm -f` pass `SKY-WF-063` in two cases:

- Exactly one quoted file without `-r`: `rm -f "$gate"`.
- Paths the script made itself: `"$tmp"` after `tmp=$(mktemp -d)`, also inside
  a single-quoted `trap`. The `mktemp` must run before the remove or the trap,
  without `-u` and without a redirect other than `2>/dev/null`.
  The name `tmp` may stand nowhere else in the script but in plain reads
  (`$tmp`, `${tmp%/*}`): another assignment, `local tmp`, an argument, a string
  or a here-document that holds the word keeps the finding. Comments and the
  `mktemp` call itself do not count, so `tmp=$(mktemp -d /tmp/x.XXXXXX)` is
  fine. `"$tmp/sub"` does not count.

The finding stays when the parser cannot show one of the two: `eval` in the
script, the `rm` text inside a string or here-document, or a script that does
not parse or is over 128 KB. `source`, or a command name that is not
literal (`"$tool" run`), voids the `mktemp` case.

The check looks for `rm` followed by `-r` or `-f`. Other ways to remove files
are not reported
([#68](https://github.com/skyway-harness-builder/workflow-lint/issues/68)).

### Bash transport (curl / retry)

Semantic rules for outbound HTTP in bash nodes (inline `bash` or resolved
`bash_file` script body):

- `SKY-WF-111` — `curl` without `--fail` or `-f` (warning).
- `SKY-WF-112` — `curl` without `--max-time` or `-m` (warning).

Both read curl's own option syntax: bundled short flags count (`-fsS`, `-sSf`,
`-m5`, `-sm 5`), and only a curl the shell runs as a command is checked, so
`command -v curl` or a curl inside an `echo` string is not.
- `SKY-WF-113` — `retry` on a sink-like node id/script (`send`, `post`,
  `create`, `notify`, `book`, `deliver`, `apply`) — retries belong on
  idempotent reads (warning).
- `SKY-WF-114` — bash body is essentially a single `curl` call; suggests using
  an `http` node instead (info).

### Thinking config

- `SKY-WF-115` — `thinking.mode = "enabled"` (fixed `budget_tokens`) or
  `"disabled"` on a node. Current Claude models reject these with HTTP 400:
  `enabled` on Fable 5.x, Opus 4.7+, Sonnet 5.x and Haiku 5.5; `disabled` on
  Fable 5.x, Opus 5.5 and Sonnet 5.5. Use `thinking = {"mode": "adaptive"}`
  and set `effort` (warning; the field is not forwarded to the CLI yet).

### Hooks and isolation

- `SKY-WF-117` — node `hooks` or `hooks.pre_tool_use.inject` in a workflow
  that does not set `claude.isolation = "loose"` (error). Strict isolation
  (`--bare`, skyway's daemon default) skips these SDK hooks and they have no
  CLI equivalent, so skyway refuses such a run. `hooks.pre_tool_use.deny` and
  `denied_tools` are fine: they become `--disallowed-tools`.

### `ui` files

- `SKY-WF-103` — `ui` resolves to no markdown files (warning).
- `SKY-WF-118` — a resolved `ui` file's frontmatter is not valid YAML (error).
  skyway then ignores the frontmatter, so the dashboard shows no short or long
  description and prints the raw `---` block as body. The usual cause is an
  unquoted `: ` inside a value; quote the value. Values must be strings where
  skyway expects strings (`short_description`, `long_description`).

### `when` conditions

- `SKY-WF-031` (`skyerr.ErrConditionParse`) — a node's `when` can never
  evaluate (error). The grammar is `lhs == 'value'`, `lhs != 'value'` (single
  or double quotes, no quote of the same kind inside), or `true`, `false`, `1`,
  `0` or empty. A condition that is a single `$node.output…` reference or a
  single `{{var}}` placeholder is accepted, since its value decides at run time.
  Lint and skyway's runner share one implementation,
  `workflow.EvaluateCondition`; skyway fails a node whose condition does not
  parse, with `malformed when-condition`. The usual mistake is an unquoted
  right-hand side: `$check.output == done` instead of
  `$check.output == 'done'`.
- `SKY-WF-030` (`skyerr.ErrOutputRefInvalid`) — a `when` references
  `$id.output` for a node the workflow does not define (error). skyway leaves
  an unresolved reference as literal text, so the condition compares the text
  `$id.output` instead of the node's output. Usually a typo in the node id.

### `SKY_OUTPUT_<ID>` outside bash and script

- `SKY-WF-119` — `SKY_OUTPUT_<ID>`, bare, `$…` or `${…}`, naming a node of the
  workflow (upper case, `-` as `_`), in text a model receives or in a field
  skyway resolves or shows itself (warning). Only bash and script processes get
  these variables. What to write instead:

  | field | what works |
  | --- | --- |
  | node, worker and member prompts; `when`, `http.url`, `http.body`, `eval.source`, `loop.until.eval.source`, `invoke.vars`, `foreach.items` | `$id.output` |
  | `system_prompt`, `spawn.continue_prompt`, `council.synthesis`, hook text, `output_format` | `$id.output`, but in the node, worker or member prompt |
  | `emit.payload`, `review.base`, `review.target` | only `{{var}}`, so no node output |
  | `http.headers` | only `${env:NAME}`, so no node output |
  | `wait.prompt`, `approval.prompt`, `approval.on_reject.prompt` | nothing: the text is shown as written |

  A literal `foreach.items` entry takes `$id.output` only when a prompt body
  inserts it with `{{item}}`. A loop node reads its own output as
  `$_loop.output`, in its body and in `loop.until.eval.source`. `${env:NAME}`
  reads declared secrets, so `${env:SKY_OUTPUT_<ID>}` in an `http` field stops
  the run before it starts.

  `$id.output.md` reads JSON field `md` of the output; it stays literal when the
  output has no such field, as with a file name. The named node must be upstream
  (`depends_on`), or the reference can stay literal. An `approval` node sends
  the approver the output of each node in its `depends_on`.

  With `runner = "skylence"` a node passes only its prompt; spawn and council
  workers do not inherit the runner. Bodies of bash and script nodes and command
  files are not checked.

### Output fields that `output_format` does not have

- `SKY-WF-123`: `$id.output.field` names a field that is not in the
  `output_format` of node `id`. skyway leaves such a reference as literal text.
  The message lists the known fields. Nested paths are checked too.

  | `output_format` of the node | finding |
  | --- | --- |
  | `"additionalProperties": false`, or the value is not an object (text, a list) | error |
  | has `properties` and no `additionalProperties` | warning, because JSON Schema then allows other fields |
  | `"additionalProperties": true` or a schema, or no `properties` | none |
  | uses `$ref`, `allOf`, `anyOf`, `oneOf`, `if` or `patternProperties` | none |

  Checked where skyway fills in `$id.output`: the first row of the `SKY-WF-119`
  table. Command files are not checked, nor are references to a `foreach` node,
  whose output is a list of answers.

### `{{var}}` in bash and script text

- `SKY-WF-120` (warning) — skyway does not expand `{{name}}` in `bash`,
  `bash_file`, `loop.until.bash` or a script body. Fix: read the value from the
  environment. In bash write `${SKY_NAME}` (the name in upper case, `.` and `-`
  as `_`) inside double quotes; single quotes and a quoted here-doc stop it, so
  pass the value in another way there. In a script use `os.environ` or
  `process.env`. The message names the variable, or says that no variable
  carries the value. A script that uses the braces on purpose (a template it
  fills in itself) can ignore the warning. Checked names: declared params, GitHub
  trigger vars and `payload.*`, and `item`, `item_index`, `item_total` in a
  `foreach` node; bash comments are left alone.

### Scripts in the wrong workflow

- `SKY-WF-121`: a `bash_file` script reads a `$SKY_OUTPUT_…` variable that
  nothing in the workflow sets (error). skyway sets `SKY_OUTPUT_<ID>` per node
  (upper case, `-` as `_`), `SKY_OUTPUT__LOOP` in a workflow with a loop, and
  `SKY_<NAME>` per run var, so a declared param named `output_dir` gives
  `SKY_OUTPUT_DIR`. Lint cannot see a var the workflow does not declare (`--var`
  on a workflow without params, or `invoke.vars` into a child without them);
  declare it as a param. A variable the script assigns itself is not reported,
  nor is a read in a comment or in single quotes. Inline `bash` is not checked.
  A program that replaces `bash_file` with `bash` before linting gets no
  `SKY-WF-121`.
- `SKY-WF-122` (warning): different `.sky` files of one lint run have
  `bash_file` scripts that are different files with identical content. A script
  that both workflows reach as the same file, through a link too, is not
  reported. To copy a script on purpose, put this line in it:

  ```bash
  # sky-lint: shared
  ```

  Use the line rather than a path outside the workflow directory, which does not
  survive `skyway library install`.

Neither check finds a wrong script whose content is its own; test the workflow
for that.

### Code allocation

`SKY-WF-*` codes here are allocated in sequence; the next free one is
`SKY-WF-124`. `SKY-WF-200`–`SKY-WF-299` are reserved for checks `skyway lint`
runs itself (its concurrency checks are `SKY-WF-201`–`203`), so do not
allocate in that block. Codes registered in `skyerr` (`skyerr.LintCodes`) are
taken too; `TestLocalCodesDoNotCollideWithSkyerr` checks this repo's own codes
against it. Earlier, both sides used `SKY-WF-111`–`113` for different checks,
and `params` declarations shared `SKY-WF-107` with foreach `chain_from`; the
params check is now `SKY-WF-116`.

### Declared workflow params

Workflows may declare typed run inputs in `⊕meta⊕` using `params.<name>.*` keys:

```sky
params.title.type = "string"
params.title.required = true
params.priority.type = "enum"
params.priority.enum = ["low", "high"]
params.priority.default = "low"
```

Supported types are `string`, `number`, `boolean`, and `enum`. Defaults are
validated against the declared type. `{{var}}` references that are neither
declared params nor known trigger-injected vars emit `SKY-WF-108` as a warning
during rollout. Invoke nodes are cross-checked against target workflow params
when lint runs with workflow roots.

### Examples

```sh
# Lint all workflows in the current directory
workflow-lint workflows/*.sky

# JSON output (single flat array across all files)
workflow-lint --format json workflows/*.sky

# SARIF for GitHub Code Scanning
workflow-lint --format sarif --repo-root . workflows/*.sky
```

## GitHub Action

Use [skyway-harness-builder/lint-action](https://github.com/skyway-harness-builder/lint-action) to run this linter in CI.

## License

Apache-2.0. See [LICENSE](LICENSE).
