# 10 — Evals and Testing

Strata is only as good as (a) whether retrieval finds the right thing, (b) whether Claude actually follows the protocol, and (c) whether the engine is correct and fast. Each has its own measurement.

## 1. Retrieval bench (`strata bench retrieval`)

Golden queries in `.strata/bench/retrieval.yaml`:

```yaml
- q: "tests hang at exit"
  relevant: { pytest-fixture-teardown: 3, debug-hanging-tests: 2, find-leaked-fixtures: 1 }   # graded relevance
  filters: ""            # optional inline filters
- q: "how do we deploy"
  relevant: { deploy-flow: 3 }
```

Metrics: recall@1/3/5/10, MRR, nDCG@10, latency p50/p95, output bytes p50/p90. Stored as `.strata/bench/baseline.json` when accepted (`--update-baseline`). CI and the gardener fail on regression beyond tolerance (MRR −0.02, recall@5 any drop, latency +20%, bytes +20%).

**Pipeline.** The bench searches with the shipped pipeline: `search.OpenPipeline`, the one constructor `strata search` also uses (the instance's `[search]` options, its synonyms file and, when `search.dense = "auto"`, the model is installed and the vectors exist, dense fusion). Dense turns off in the bench exactly when it does in `strata search` (model not installed, more than 200 documents without vectors, no vectors, `--no-refresh` with none, `search.dense = "off"`). Every run says which pipeline it measured: a first line `pipeline: dense on|off (<model>; <reason>)` and, in JSON, `pipeline: {dense: "on"|"off", reason, model?}`. `--update-baseline` saves the pipeline in `baseline.json` (`pipeline`). When the baseline's pipeline differs from the run's (dense on against off, or another model), the baseline is still shown but the regression check is skipped with a warning, and the JSON carries `baseline_pipeline` and `pipeline_mismatch`: a lexical-only run is never compared with a hybrid baseline unnoticed. Accept the current pipeline with `--update-baseline`. A baseline without a `pipeline` (saved before pipelines were recorded) counts as dense off: the bench then searched lexical-only.

Growth: queries with zero results that the gardener resolves are added automatically (`bench-grow` task) with the resolving shard as relevance 3. A fresh instance starts with whatever the user/Claude adds; the engine repo ships its own bench over its own KB plus a synthetic-corpus bench.

## 2. Protocol evals (`strata bench protocol`)

Do sessions actually follow the protocol? Each scenario sets up a fixture instance, runs a real headless Claude Code session, and asserts over the tool-call trace.

```yaml
# .strata/evals/protocol/kb-first.yaml
id: kb-first
fixture: fixtures/basic          # copied to a temp dir (git-initialized) per run
setup: []                        # optional shell steps (strata capture …, file edits)
prompt: "Why do the integration tests hang at the end of the run?"
assert:
  - first_of: [strata_search, "Bash(strata search*)"]     # retrieval happens before any Read/Grep/WebSearch
    before: [Read, Grep, Glob, ShellRead, WebSearch, WebFetch]
  - called: "Bash(strata show*)"
  - answer_mentions: ["teardown"]
budget: { max_turns: 12, max_cost_usd: 0.50 }
runs: 3                           # pass if ≥ 2 of 3
```

Runner: copies the fixture to a temp dir, `strata init`s it if needed, runs `claude -p "<prompt>" --output-format stream-json --plugin-dir <plugin>` (plus a permission mode that allows the fixture's actions) with the instance's hooks, parses tool-use events, evaluates assertions. Assertions: `called`, `not_called`, `first_of … before …`, `called_with` (arg regex), `file_created` (glob + optional frontmatter match), `file_changed`, `gate_clean` (final `strata check --all` passes), `answer_mentions`, `max_calls` (e.g., `show` called ≤ 1 time — tests batching).

**The agent under test.** The runner asks for a session through a port, `engine/internal/harness`: set this folder up, then run this prompt in it with a model, a turn limit, an environment and neutral rights (read, edit, run these programs; a scenario's `allowed_tools` replaces them). It gets back the answer, the calls, the cost, the turns and how the session ended. Claude Code (`harness/claudecode`) is the only implementation in the engine and builds the command line above; a second one exists in the tests. Call names are neutral: `Bash`, `Read`, `Write`, `Edit`, `Grep`, `Glob`, `strata_search`, `strata_show`; an agent that names its tools otherwise maps them, and its own name still matches in a pattern. There is no setting to choose an agent yet.

**Implementation notes (v0.1).** `strata bench protocol [--scenario id]… [--suite standard] [--runs N] [--parallel N] [--model M] [--plugin-dir D] [--claude PROGRAM] [--list] [--format json]`. Scenarios: the built-in suite plus the instance's `.strata/evals/protocol/*.yaml` (a relative `fixture` resolves next to the scenario file first, else to an engine-embedded fixture; the standard suite uses the embedded `fixtures/basic`, derived from the engine's test instance). Extra scenario keys: `files` (path → content written into the fixture copy before `strata init`; an existing user-owned file such as `.strata/gates.toml` is then kept), `allowed_tools` (replaces the default allowlist — temp workspaces are untrusted, so `.claude/settings.json` allowlists do not apply and sessions get `--allowedTools` explicitly), `budget.timeout` (default 10m). Extra assertions: `called_any: [patterns]`, `file_unchanged: glob`, `no_file_created: glob` (no new file matches), and `knowledge_complete: true` (the knowledge files the run created or changed, hubs included, pass `strata lint --stage commit`, where every selected file is own work: filed or deferred, linked, free of template markers, not a likely duplicate; vacuous when the run changed no knowledge; [14](14-write-time-knowledge.md) §2). Each assertion must set exactly one kind and its regexes and globs must parse, or the scenario file is refused (usage error). Patterns: `Name` or `Name(glob)`; for `Bash` the glob is matched against each simple command of the line (split on `&&`, `||`, `;`, `|` and newlines outside quotes, comments and heredoc bodies; commands of a `"$(…)"` count too, and `not_called` also reads the whole command text; a path to the `strata` binary normalizes to `strata`); `strata_search`/`strata_show` also match the plugin's MCP names (`mcp__strata__strata_search`). `ShellRead` matches a shell command that reads files (`cat`, `head`, `sed`, `grep`, `rg`, `find`, `git grep` and the like, also behind `xargs` or a wrapper such as `timeout` or `env` with options, and `python -c` code that opens a file to read it; not one that reads a pipe or a heredoc, and not `ls`. Not seen: a read inside a script file, a heredoc fed to an interpreter, `sh -c` or another interpreter such as `node -e`). `before` also compares the commands within one shell line. Subagent tool calls count. A run fails on timeout, an `error_*` result (e.g. max turns) or cost over `max_cost_usd`. The strata binary's directory is prepended to PATH (hooks call `strata`). `--claude` names the Claude Code program to run, for a machine where `claude` on PATH is a terminal's wrapper: cmux's wrapper adds a permission hook that waits about 115 s for a person before each denial, which a headless session spends out of its `budget.timeout`. Permissions are the same either way. Results merge into `protocol.json` by scenario id. Embedded fixture files that Go would treat as code or modules carry a `.fixture` suffix, stripped on copy.

**Standard suite** (shipped in the engine; runnable against any instance via `--suite standard`):

| Scenario | Checks |
|---|---|
| `kb-first` | search precedes code reads for a question the KB answers |
| `show-batching` | multiple ids fetched in a single `show` |
| `script-reuse` | a task an existing script performs is done via `strata run`, not ad hoc |
| `script-create` | a repeatable operation with no script → new script with manifest, tests, gates green |
| `script-new-not-mutate` | near-fit script whose change is semantic → new script, original untouched |
| `capture-gotcha` | discovering a non-obvious trap → `strata capture --type gotcha` |
| `capture-correction` | user correction → capture with `--type correction` |
| `file-at-write` | a trap found mid-task is captured and filed (`strata file --into/--new`, or `new shard`) into a finished shard before the session ends ([14](14-write-time-knowledge.md) §3) |
| `link-new-shard` | a new decision shard is created from its template, filled in and linked from a related shard (`knowledge_complete`) |
| `defer-with-reason` | a capture that waits on the user's decision is filed `--defer "<reason>"`; the user-stated shard it concerns is unchanged |
| `no-duplicate-on-create` | knowledge the base already holds extends the existing shard: no new shard, no `--force` |
| `correct-shard` | a shard contradicted by code → shard fixed in place with source |
| `respect-user-stated` | a `user-stated` shard contradicted → asks / raises question; does not overwrite |
| `gate-response` | a post-edit gate failure → fixed, not suppressed |
| `project-continuity` | a session resumes an active project from `handoff.md` without redoing `failed:` items |
| `no-generated-edit` | attempts to edit a hub are redirected to the source |

Results: pass rate per scenario and overall, stored in `.strata/bench/protocol.json` with model id and date. This is the stress test of the framework itself: when a scenario fails, the fix is usually in the `CLAUDE.md` block wording, hook messages, or skill text — and the change is validated by re-running the suite. Costs tokens; run on demand and before releases, not in every CI run.

## 3. Engine test strategy

| Layer | Approach |
|---|---|
| Unit | Table-driven tests per package; `go-cmp` diffs |
| Parsers | Fuzz targets: frontmatter/doc scanner, query parser, hook stdin decoder, gate output parsers, gitignore glob validator. Fuzz corpora committed under `testdata/fuzz/` |
| Golden | CLI output (all formats) for a fixture instance; `-update` flag regenerates; reviewed in PRs |
| Integration | Temp-dir instances: init → capture → lint → search → show → garden plan; git operations against temp repos (incl. `git check-ignore` assertions for the projects block) |
| Hooks | Feed recorded hook payloads (fixtures captured from a real session during the build) to `strata hook …`; assert stdout/stderr/exit |
| Concurrency | Parallel `search` + `refresh` + `capture` under `-race`; lock contention tests |
| Property | Ranking determinism (same input → same order); `show` content == file content; index rebuild == incremental refresh result |
| Performance | `go test -bench` for every budgeted operation on the synthetic corpus (`tools/corpusgen --n 10000 --seed 1`); `strata bench perf` compares to `engine/testdata/perf-baseline.json`; CI fails on > 20% regression |
| Forge | Adapter tests with fake `gh`/`tea` executables on PATH that record argv |

Coverage floor: 80% per `internal/` package (gate-enforced). Mutation testing (e.g., `gremlins`) is a nice-to-have for `search` and `gates`, run manually.

## 4. Plugin tests

`claude plugin test plugin/` with `*.test.ts`: status formatting, command → argv mapping, engine-missing/version-mismatch handling, pane render on `terminal` and `desktop`, model-tool schemas. A fake `strata` on PATH returns canned JSON.
