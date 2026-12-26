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

### `SKY_OUTPUT_<ID>` in prompts

- `SKY-WF-119` — `SKY_OUTPUT_<ID>`, bare, `$…` or `${…}`, in text a model
  receives, where `<ID>` is a node of the workflow (upper case, `-` as `_`)
  (warning). skyway sets these variables for bash and script only, so the model
  reads the name, never the output. Write `$id.output` in a node, worker or
  member prompt. skyway does not expand it in `system_prompt`,
  `spawn.continue_prompt`, `council.synthesis`, hook text or `output_format`.
  The named node must be upstream (`depends_on`), or the reference can stay
  literal. Do not follow it directly with a dot and a word: `$id.output.md`
  reads `md` as a JSON field. With `runner = "skylence"` a node passes only its
  prompt; spawn and council workers do not inherit the runner, so their fields
  are checked as usual. Command files are not checked.

### Code allocation

`SKY-WF-*` codes here are allocated in sequence; the next free one is
`SKY-WF-120`. `SKY-WF-200`–`SKY-WF-299` are reserved for checks `skyway lint`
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
