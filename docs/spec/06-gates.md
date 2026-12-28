# 06 — Gates

Gates are Strata's immune system: deterministic checks that block low-quality code from landing, run at the moment of editing, at the end of a turn, at commit, and in CI. Code-quality gates **block** (D-008).

## 1. Gate model

A gate is one tool invocation with a contract:

```toml
# .strata/gates.toml
[[gate]]
id = "go-lint"
desc = "golangci-lint with the strata profile"
applies_to = ["**/*.go"]
exclude = ["**/testdata/**", "**/*_gen.go"]
stages = ["edit", "stop", "commit", "ci"]
mode = "check"                   # check | fix (fix = may modify files; runs before checks)
blocking = true                  # false = advisory (warn); see ratchet §5
scope = "package"                # file | package | repo — how {targets} is expanded
cmd = ["golangci-lint", "run", "--config", ".golangci.yml", "{targets}"]
edit_cmd = ["golangci-lint", "run", "--fast-only", "{targets}"]   # optional cheaper variant for the edit stage
timeout = "60s"
cache_max_age = "24h"            # optional: a cached result older than this re-runs (for gates fed by outside data, e.g. deps)
parser = "golangci-json"         # how output is parsed into findings (§6)
baseline = ".strata/baselines/go-lint.json"   # optional ratchet baseline
docs = "go-lint-standard"        # shard id explaining the gate (required for custom gates)
```

`{targets}` expands per `scope`: `file` → the changed files; `package` → their containing packages/modules; `repo` → `./...` or the tool's repo-wide default.

A `file`-scope list longer than 128 KiB runs in batches, in order, because the kernel refuses an exec past `ARG_MAX`. The batches' findings are merged and the worst status counts, so one batch that fails or times out is never a cached pass. Each batch has the gate's whole `timeout`. A `file`-scope tool must therefore judge each file on its own.

Additional keys (recorded during the build):

| Key | Meaning |
|---|---|
| `check_cmd` | for `mode = "fix"` gates: the non-modifying variant run when fixes are not allowed (e.g. `gofumpt -l`); without it a fix gate is skipped in that run |
| `workdir` | repo-relative directory the command runs in (`{targets}` are relative to it; tool-reported paths are mapped back to repo-relative) |
| `module` | marker file such as `go.mod` / `pyproject.toml`: matched files are grouped by their nearest ancestor holding it and the gate runs once per group with that directory as `workdir` (files outside any module are skipped). Exclusive with `workdir`. The go and python profiles use it, so instances whose module lives in a subdirectory (e.g. `scripts/go.mod`) work — found by the `script-create` protocol eval. |
| `repo_target` | what `{targets}` expands to for `scope = "repo"` (default `.`; Go uses `./...`) |
| `config_files` | extra files — or directories, hashed recursively — whose content is part of the results-cache key (e.g. `.golangci.yml`, `.strata/semgrep/`) |
| `builtin` | `suppressions` or `strata-lint`: an engine-implemented gate with no `cmd` |
| `lines_regex` | regex for the `lines` parser; named groups `file` (required), `line`, `col`, `severity`, `message` |
| `severity` | default severity for findings whose parser carries none (`exitcode`, `lines`, `sarif`) |
| `timeout_blocks` | `true`: a run that does not finish within `timeout` blocks instead of passing with a warning (default `false`). For gates where an unchecked pass is worse than a rerun, such as a secrets scan. The finding says what happened, how to repeat the check and how to run the tool by hand. A baseline never absorbs it. In the Stop hook the gate ends after 100 s, because Claude Code kills the hook after 120 s and a killed hook blocks nothing; the loop guard of §2.1 still applies. The edit hook has no such limit: Claude Code kills it after 30 s, so a slower gate does not block there. Needs a blocking gate with a `cmd` |
| `disabled` + `reason` | turn a gate off; `reason` is required |

Defaults: `mode = "check"`, `scope = "file"`, `parser = "exitcode"`, `timeout = "60s"`, `stages = ["stop", "commit", "ci"]`, `blocking = true`. A blocking gate blocks on findings of severity `warning` or worse (`strata-lint`: `error` only; its write-time rules take their severity from the stage, §2.2). Infrastructure problems do not block: a tool missing from `PATH` and a timeout are reported as advisory warnings (`tool-missing`, `timeout`), except a timeout of a gate with `timeout_blocks`; output that cannot be parsed from a failing tool is one blocking `tool-failed` finding. So is a golangci report that cannot be decoded, whatever the exit code; no report at all from a tool that exits 0 is a pass.

## 2. Stages

| Stage | Trigger | Targets | Time budget | Blocking mechanism |
|---|---|---|---|---|
| `edit` | PostToolUse on Edit/Write/MultiEdit (and NotebookEdit) | the touched file(s) | ≤ 2 s typical | exit 2 → stderr fed back to Claude, who must fix before moving on |
| `stop` | Stop / SubagentStop hook | all files changed in the working tree vs. `HEAD` (+ untracked, not ignored) | ≤ 60 s | `decision: block` with findings; bounded (§2.1) |
| `commit` | git pre-commit hook installed by `strata init` (`strata check --staged`) | staged files | ≤ 90 s | non-zero exit aborts commit |
| `ci` | GitHub Actions workflow generated by `strata init --ci` | repo | unbounded | failing check |

Order within a stage: `fix`-mode gates first (formatters, auto-fixers), then `check`-mode gates, so Claude never receives a finding a formatter would have fixed. Gates in the same phase run in parallel (bounded by CPU count); output is collated deterministically by gate id.

### 2.1 Stop-stage loop guard

The Stop hook blocks completion while blocking gates fail. To avoid infinite loops: the hook reads `stop_hook_active` and a per-session counter in `.strata/session/<id>.json`. It blocks at most `[gates] stop_max_blocks` (default 3) consecutive times for the *same* finding set; if findings are unchanged after that, it allows the stop, prints a loud summary (`✗ 4 blocking findings unresolved — see strata check`), and records a `gate` telemetry event with `result: abandoned`. When write-time completeness findings (§2.2) are among those still blocking, it also appends a lapse `{at, session, rules: [gate/rule…], paths: […]}` to `.strata/garden/lapses.jsonl` (local, gitignored) and says so; code findings alone record none. Lapses are garden debt and a digest line ([07](07-gardener.md) §6, §9.1). Progress (finding set shrinks) resets the counter.

### 2.2 Stage-aware `strata-lint` (write-time knowledge, D-034)

Structural knowledge lint (schema, size, links, ids) has one severity at every stage. The write-time
completeness rules ([14](14-write-time-knowledge.md) §2) take theirs from the stage and from whose
work a file is:

| Rule | Fires when | edit | stop: own / other | commit | ci |
|---|---|---|---|---|---|
| `link/orphan` | a live public shard has no inbound link: no wikilink from a non-hub shard, a playbook or a project file, and no `shards:` entry in a playbook, a project.md or a script manifest (hubs, inbox items, questions, other frontmatter references such as `supersedes`, archived files and, for a public shard, the private tier do not count; `corpus.Reach`). The only live public shard is exempt: with no other shard nothing could link to it (`corpus.SoleShardExempt`, shared with `fix-orphan`) | — | error / warning | error | warning |
| `shard/placeholder` | the title or summary starts with `TODO` or holds `<!-- fill: … -->`, or a body line outside code is a `TODO:` skeleton line, a bare `TODO` list item, or holds `<!-- fill: … -->` (archived shards exempt) | warning | error / warning | error | error |
| `inbox/unfiled` | an inbox item has no `deferred:` reason (filing deletes it) | — | error / warning | error for added files, else warning | warning |
| `hubs/stale` | an existing hub, or the root index, differs from its regenerated form; in scope when it, or a shard of its domain, is selected | — | warning (the stop hook regenerates first) | error | error |
| `dup/candidate` | a live public shard likely duplicates another live public shard: title trigram Dice ≥ 0.8 or an alias collision, or body MinHash Jaccard ≥ 0.6 (template markers stripped; a title-only match between negated twins and pairs listed in `distinct_from` on either side excluded, a body match stands whatever the negation; one finding per match) | — | error / warning | error | warning |
| `tag/new` | a tag no other shard or playbook uses and `.strata/vocabulary.txt` does not list; the message names up to three nearest existing tags (trigram Dice ≥ 0.3) | — | warning / warning | warning | — |

- **Own work at `stop`** is the set of knowledge paths the session wrote, recorded in
  `.strata/session/<id>.json` by the post-edit and post-bash hooks ([08](08-claude-integration.md)
  §4). For `inbox/unfiled` an item whose `session:` key is the current session is own work too.
  When the session has no state (no session id, hooks not wired), every selected file is own work:
  the stop stage selects only uncommitted files.
- **At `commit`** every staged file is own work; `inbox/unfiled` errors only for inbox files the
  commit adds (`git diff --cached --diff-filter=A`), and warns for modified ones.
- **At `ci`** (and `strata lint`, whose `--stage` defaults to `ci`) every finding is legacy.
- Internal callers that pass no stage (`strata doctor`, `garden --auto`) run the structural rules
  only.
- `dup/candidate` uses the detector of the gardener's `merge-duplicates` and of `strata new shard`
  (`textsim.Dupes`, D-016). A reviewed non-duplicate is recorded with `distinct_from: [id]` on
  either shard, which silences the pair in all three.
- **Vocabulary** (`.strata/vocabulary.txt`): tags that are meant to be new, one per line; `#` starts
  a comment; blank lines are ignored; matching is case-insensitive. Listing a tag there silences
  `tag/new` for it ([02](02-knowledge.md) §2.3).


### 2.3 Whose file at `stop` (D-044)

At `stop` a blocking finding blocks only the session whose file it is. Parallel sessions share one
working tree, and the stop stage checks every changed file in it, so without attribution one
session's unfinished file blocks every other session's stop.

- **Claims.** The hooks record every file a session changes in its state (`files`: path →
  fingerprint `size:mtime-ns` right after the change): `post-edit` for Edit/Write/MultiEdit/
  NotebookEdit; `pre-bash` and `post-bash` for Bash, by comparing fingerprints of the changed files
  before and after the command ([08](08-claude-integration.md) §4.4).
- **Not yours** = a file another session holds a *current* claim on (its fingerprint still matches
  the file: that session wrote it last) and this session never claimed. A state written before
  claims existed counts for its `edited` and own-knowledge paths when the file was last written no
  later than that state was saved.
- At `stop`, blocking findings in not-yours files move to the advisory list. The session that owns
  the file is still blocked by them, and `commit` and `ci` are unchanged (every staged file is
  own work).
- **Fail closed.** A finding without a file, or in a file nobody holds a current claim on, blocks as
  before. So every gap in attribution makes the stop stricter, never weaker: a change made outside
  the hooks (a background command that writes after it returned, an MCP tool, a person's editor, a
  process outside Claude Code) blocks every session until someone claims or commits it. A file
  changed in an overlap between two sessions' Bash commands is claimed by both and blocks both.
- `strata check --changed` (no session) is unchanged: every finding blocks.

## 3. Findings and feedback format

All gate output is parsed into normalized findings: `{gate, rule, severity, file, line, col, message, fix_hint, docs}`. What Claude sees on a blocking failure (stderr from the hook, ≤ 40 lines, most severe first, grouped by file):

```
strata gates ✗ 3 blocking findings (edit stage)
engine/internal/search/rank.go
  42:9   go-lint/gocognit   cognitive complexity 27 > 20 in rank() — extract the multiplier logic   [standard: go-complexity-limits]
  88:2   go-lint/errcheck   error return of rows.Close not checked
engine/internal/search/rank_test.go
  10:1   go-fmt             file not gofumpt-formatted (auto-fix failed: syntax error at 12:4)
Fix these, then continue. Explain a gate: strata gates explain go-lint/gocognit
```

`strata gates explain <gate>/<rule>` prints the rule's rationale from the linked shard plus the tool's own documentation pointer. For `strata-lint` rules that the engine documents itself (`alias/shared`, [02](02-knowledge.md) §2.2) it also prints an `about:` line explaining what fires and how to clear it.

## 4. Toolchains per language (the "strict" profile)

`strata init` detects languages present and writes gates for them; `strata init --profile <list>` overrides. Tool versions are pinned in `.strata/tools.toml` and checked by `strata doctor`.

### 4.1 Go

| Gate | Tool | Key settings |
|---|---|---|
| `go-fmt` (fix) | `gofumpt` + `goimports`/`gci` | |
| `go-lint` | `golangci-lint` v2 | enable: `errcheck govet staticcheck unused ineffassign gosec gocyclo(15) gocognit(20) funlen(80 lines/50 stmts) nestif(4) dupl(100) revive errorlint wrapcheck nilerr nilnil bodyclose contextcheck exhaustive gocritic unparam misspell prealloc perfsprint noctx sqlclosecheck testifylint thelper paralleltest(warn) goconst forcetypeassert`; `--fast-only` at edit stage |
| `go-vet` | `go vet` | (also inside golangci; kept for package-scope edit runs if faster) |
| `go-vuln` | `govulncheck ./...` | commit, ci |
| `go-test` | `go test -race -shuffle=on -cover` | stop (affected packages), commit (affected), ci (all) with coverage floor (engine: 80% per internal package) |

### 4.2 Python

| Gate | Tool | Key settings |
|---|---|---|
| `py-fmt` (fix) | `ruff format`, `ruff check --fix` (safe fixes only) | |
| `py-lint` | `ruff check` | `select = ["ALL"]`, ignore only documented conflicts (D203/D213, COM812, ISC001); `mccabe.max-complexity = 10`; `pylint.max-args = 6`; includes `S` (bandit) rules |
| `py-types` | `pyright --strict` (or `basedpyright`) | `reportMissingTypeStubs = error`; no `Any` leaks |
| `py-audit` | `pip-audit` | commit, ci; audits the pins uv exports from `uv.lock` (else resolves from `pyproject.toml`), and builds no environment; a stale lock fails; git and URL dependencies are listed as skipped |
| `py-test` | `pytest -q` with `pytest-cov` | coverage floor 80% for `lib/py`; one process per Python script (each has its own `main`) and one for the rest, with `scripts/lib/py` on `PYTHONPATH`. A `--cov-fail-under` in the root `addopts` would apply to each process, so keep a coverage floor in a separate gate |

### 4.3 TypeScript (plugin, TS scripts)

| Gate | Tool | Key settings |
|---|---|---|
| `ts-fmt` (fix) | `prettier` (or `biome format`) | |
| `ts-types` | `tsc --noEmit` | `strict`, `noUncheckedIndexedAccess`, `exactOptionalPropertyTypes`, `noImplicitOverride`, `useUnknownInCatchVariables` |
| `ts-lint` | `eslint` + `typescript-eslint` `strictTypeChecked` + `stylisticTypeChecked` + `eslint-plugin-sonarjs` (cognitive complexity 15) | |
| `ts-deadcode` | `knip` | ci |
| `ts-test` | `vitest` / `claude plugin test` | |

### 4.4 Rust (if present)

`rustfmt --edition 2024` (fix) · `cargo clippy --all-targets -- -D warnings -W clippy::pedantic` · `cargo deny check` · `cargo audit` · `cargo test`. All but rustfmt run per crate (`module = "Cargo.toml"`), so one-crate-per-script layouts work. Scaffolded crates also set `unsafe_code = "forbid"` and `clippy::unwrap_used`.

### 4.5 Shell, config, docs

`shfmt` (fix) · `shellcheck` · `taplo fmt/check` (TOML) · `yamlfmt` / `yamllint` · `typos` (all text) · `strata lint` (knowledge, manifests, projects frontmatter, links, sizes).

### 4.6 Cross-cutting security

| Gate | Tool | Stages |
|---|---|---|
| `secrets` | `gitleaks protect --staged` / `gitleaks detect` | edit (file), commit, ci |
| `sast` | `semgrep` with `p/default` + language packs + `.strata/semgrep/*.yml` custom rules (taint-mode rules for command injection, path traversal, SQL injection, SSRF) | stop (changed files), commit, ci |
| `deps` | `osv-scanner` on each lockfile, passed by name (a walk of the repository obeys git's ignore rules and finds nothing in a garden worktree) | commit, ci |
| `suppressions` | built-in | edit, commit — see §7 |

Custom semgrep rules shipped by Strata include: no `shell=True` / `sh -c` with interpolation; no `curl … | sh` in scripts; no reading files under `knowledge/_private/` from scripts; no network calls from scripts declared `read-only` (heuristic, by import/call patterns).

## 5. Baselines and the ratchet

Dropping Strata into an existing repo must not produce a wall of errors that blocks all work. Baselines solve this:

- `strata gates baseline <gate>` records current findings as `{rule, file, fingerprint}` (fingerprint = hash of rule + normalized source line + enclosing symbol, stable under unrelated line shifts).
- With a baseline, a gate **blocks only on findings not in the baseline**. Baselined findings are reported as a count (`+ 212 baselined`).
- **Ratchet:** the baseline may only shrink. `strata check` rewrites the baseline file when findings disappear (fixed findings are removed, only for files the run covered, and only when that gate's run produced no new findings: baselined findings that vanish while new ones appear usually mean the tool's environment degraded, e.g. a missing virtualenv turning type errors into import errors; `--no-ratchet` disables this); the `edit` stage never shrinks a baseline, because it runs cheaper variants (`edit_cmd`, `strata-lint` without its stop-stage rules) that report a subset; the `commit` stage shrinks only a built-in gate's (`strata-lint`, `suppressions`; for the files it checked), because an external tool in a degraded environment can miss findings that still exist; a result replayed from the cache (§8), for any module of the gate, never does, because its key does not cover the tool's environment and it can lack findings a run would report now (when a fix's clean result is already cached, `strata check --all --no-cache` removes the entry); hooks never rewrite baselines. Adding entries requires `strata gates baseline <gate> --accept` (a human/gardener-PR act, never done by the edit hook); without `--accept` the command reports what would be added.
- A gate with an empty baseline for 14 days has its baseline file deleted by the gardener.
- New gates proposed by the gardener start as `blocking = false` (advisory) or with a baseline, then are flipped to blocking only when the current codebase passes ([07](07-gardener.md) §5.2).

## 6. Output parsers

Built-in parsers normalize tool output: `golangci-json`, `ruff-json`, `pyright-json`, `eslint-json`, `tsc-text`, `semgrep-sarif`, `gitleaks-json`, `shellcheck-json`, `clippy-json`, `go-test-json`, `sarif` (generic), `lines` (regex `file:line:col: message`), `exitcode` (no parse; whole output as one finding). Adding a gate for an unsupported tool uses `sarif` if the tool emits SARIF, else `lines` with a configurable regex.

## 7. Suppressions

Inline suppressions (`//nolint`, `# noqa`, `// eslint-disable`, `# nosemgrep`, `#[allow]`) are allowed only with a rule id and a reason:

```go
//nolint:gosec // G304: path is validated by repo.SafeJoin above; see [[path-safety]]
```

The built-in `suppressions` gate rejects bare suppressions, suppressions without a reason ≥ 15 chars, and file-wide/blanket suppressions. Disabling a gate in config requires a `reason` key and is reported by `strata doctor`.

## 8. Performance and caching

- Edit-stage gates must keep their *typical* latency under 2 s; gates with no fast mode are stage-restricted (`stages` without `edit`).
- Results cache: `(gate, tool version, config hash, target content hash)` → findings, stored in `.strata/cache/gates/`. The tool version is approximated by the resolved binary's path, size and mtime (no extra `--version` process per run); the config hash covers the gate definition, the expanded argv and `config_files`; repo-scope gates key every file their tool can read: every file git lists (tracked or untracked-not-ignored) under the gate's `workdir` by content, and every other regular file there (found by walking the working tree, `.git/` skipped) by path, size and mtime. Neither applies `applies_to`/`exclude`, which decide when the gate runs, not what its tool reads: the tool runs in its workdir and reads, and reports, everything there; findings are never filtered by `applies_to`/`exclude`. Both lists, the content hashing and the walk, run at most once per workdir per check run (again after each fix gate) and are shared by every repo-scope gate: the snapshot is taken when the run starts (or the first repo-scope gate needs it), so a file changed while the run's gates execute keys the next run, not this one. If git cannot list the files, the run's repo-scope gates are not cached at all (a miss, never a key built from an incomplete snapshot). Two deliberate trade-offs: a same-size rewrite of a gitignored file that also keeps the mtime (`cp -p`, `touch -r`, `rsync -t`) is not seen, and symlinks are neither walked nor keyed (a symlinked directory's contents, or a link's retargeting, do not invalidate a result). Strata's own machine-local data (every path of the generated `strata:local` `.gitignore` block, `scaffold.LocalIgnores`, except the user-owned `<knowledge>/_private/`: `.strata/index.db*`, `index.lock`, `knowledge.lock`, `garden.lock`, `garden.lock.mu`, `telemetry/`, `session/`, `cache/`, `bin/`, `cargo-target/`, `garden/`, `worktrees/`, `<scripts>/.venv/` and `<scripts>/**/target/`; `scaffold.DerivedPaths`) is left out of the key, so strata's writes during a hook-driven gate cycle never invalidate a result. Because the key does not see those paths, **repo-scope tools must be configured not to read them**, or a cached result can go stale; the engine never removes a tool's findings for being there. The shipped default does this for gitleaks: `strata init`/`strata upgrade` keep a managed `# >>> strata:derived` block in `.gitleaks.toml` (created extending the default rules when missing) whose `[[allowlists]]` `paths` are exactly those paths, anchored at the scan target, in the config file of every enabled repo-scope gate whose `argv[0]` is gitleaks (the file it names with `--config`/`-c`, resolved from its `workdir`, else `.gitleaks.toml`; a config outside the repository is reported as a warning, never edited). gitleaks refuses a config that has both the legacy top-level `[allowlist]` table and `[[allowlists]]`, so upgrade first migrates `[allowlist]` mechanically to `[[allowlists]]` (same keys: `description`, `paths`, `regexes`, `commits`, `stopwords`, `regexTarget`; a comment marks the migration); an `[allowlist]` it cannot migrate safely (other keys, dotted or inline keys, a file that does not parse, a rewrite that does not parse back to the same tables) leaves the file untouched and is reported as a warning. The allowlist regexes assume the gate scans `.` and so reports paths relative to the repository root (the shipped `gitleaks dir {targets}` with the default `repo_target`); an absolute `repo_target` or a non-empty `workdir` for a gitleaks gate makes gitleaks report other paths that the block does not match, so such a gate must keep strata's derived data out by its own config. A git-listed directory (a submodule's gitlink) is not content-hashed; the walk keys its files. Keys cover only the gate's `workdir`: a tool that reads files above it must list them in `config_files`. Fix-mode runs are never cached. A gate with `cache_max_age` (a duration; the shipped `deps` gate sets `24h`) treats a cached result older than that as a miss, because its answer depends on data outside the key (the advisory database) and the key alone would keep a pass valid forever. Unchanged inputs skip re-running (big win for Stop stage after edit stage already ran).
- A repo-scope gate with the gitleaks parser never uses the generic result cache. Its key hashes every tracked file and still misses part of what gitleaks reads (`.git`, rules outside the repository, a file's access rights), and a hit would skip the checks below. For `gitleaks dir .`, which judges each file on its own, the engine records which files a scan found clean and gives gitleaks only the rest. Coverage is that of the whole-tree scan: tracked, untracked and git-ignored files alike.
  - Findings are kept in `.strata/cache/gates/gitleaks-found-<gate>` with a digest of the rules and of their file's content. When a later scan times out or fails, a finding is reported again if its file holds that content and the rules are the same, so a known secret cannot pass that way. A finding whose file could not be read after the scan is repeated while the file exists, until a scan completes. When the file changed while the scan ran, what it holds now may not be what gitleaks read: the finding is kept with that content but marked unsure, and is dropped once a scan completes that finds nothing in the file while it held the same content before and after and was not touched in between.
  - The Stop hook gives a scan 100 s when a finding that still holds will block the stop anyway (not in the baseline, nor in a file another session changed last, and the loop guard of §2.1 has not given up). The scan then ends with a `timeout` warning and the finding is reported, and the block message says the list may be incomplete (as it does after any time limit of a secrets scan that does not itself block). Claude Code kills the hook after 120 s ([08](08-claude-integration.md)), and a killed hook reports nothing. A gate with `timeout_blocks` always gets this limit. In every other case, and in `strata check`, only the gate's `timeout` applies. Another gate that runs longer than 120 s still gets the hook killed.
  - A file is skipped only when a scan under the same rules found it clean: by path, size, mtime and ctime, else by path and content. On APFS and the usual Linux filesystems every rewrite moves the ctime, also one that restores the mtime; exFAT does not, so there a same-size rewrite that restores the mtime is seen only by the next daily whole scan (below). Files changed in the last 2 s are always compared by content. Files with findings are never recorded, so they are scanned and reported on every run.
  - Exit 0 does not prove that gitleaks read a file: it skips what it cannot open. A scan is therefore recorded only when (1) every line gitleaks logged is known to be harmless (`TRC`, `DBG`, `INF`, `leaks found`); (2) the binary, config and ignore file have the same content, size, mtime and ctime after the scan as before; (3) for an incremental scan, every copy still holds the bytes it was given; (4) every file a whole scan reports is one the engine's own walk found. An incremental scan that fails one of these is followed at once by a whole scan, and what it had already found is still reported unless that whole scan completes and can be trusted. A whole scan that fails one is not recorded, so a repository where gitleaks always warns (a file it may not read) is scanned whole every time.
  - The tree is scanned whole again when the last whole scan began 24 hours ago or more. That bounds what leaves no trace: a file gitleaks fails to open without logging it, or a change behind a wrapper that still reports the same version.
  - The rules include the gitleaks binary (path, size, mtime, SHA-256), the output of `gitleaks version`, argv, config and `.gitleaksignore`. A change starts a whole scan. If the version probe fails or outlasts the gate's `timeout`, Strata scans the whole tree without recording it.
  - The record at `.strata/cache/gates/gitleaks-clean-<rules>` holds digests and the whole scan time. The user's Strata cache beside `gitleaks.lock` holds one SHA-256 digest per checkout covering both the rules key and the complete record. Working tree and staged checks require a matching digest. Missing or mismatched verification data costs a whole scan. A new linked worktree can borrow verified content digests from the main checkout.
  - Strata checks content before batching changed files into private directories under `.strata/cache/gates/`. Each batch holds up to 64 MiB or one larger file alone. Strata streams the copies, scans them with the repository's config and ignore file, checks afterwards that they still hold the same bytes, and removes each batch before the next. The gate's `timeout` applies to each batch, and a batch that times out or fails does not stop the next. A file that changes between lookup and copy is judged by the bytes copied. A file that is gone, or that this user may not read, is left out, stays off the record and is tried again on every run. If it can be read again before the run ends, the tree is scanned whole. Only a complete run updates the record.
  - The tree is scanned whole, in place, when there is no record yet or it is due (above), with `--no-cache`, and whenever the result might not split by file: a gate `workdir`, a flag the engine does not know, a `--log-level` that hides warnings, `GITLEAKS_CONFIG`/`GITLEAKS_CONFIG_TOML`, a config that extends another file, one without `useDefault = true` (gitleaks skips `.git` only through its default allowlist), or one without the current `strata:derived` block.
  - gitleaks runs under `nice -n 10` with `GOMAXPROCS` at a third of the CPUs (at least 4; a value set by the user wins). Runs in one repository take turns, and one whole-tree scan runs at a time per user. A run that has waited for the gate's `timeout` for another repository's scan, or three times that for runs in its own (about the longest one of them can take), scans anyway: a scan is delayed, never skipped.
- At the commit stage, a repo-scope gate using the gitleaks parser and running `gitleaks dir .`
  without a `module` also reads blobs for paths added or changed in the Git index under its
  workdir. Once a staged path triggers the gate, `applies_to` and `exclude` do not filter the staged
  scan. Staged deletions and submodule pointers add no blobs to scan. Gates that invoke a wrapper
  under another name, use file scope, or run per module keep their working-tree behavior.
  - The usual path selection still determines when to check the working tree. A current clean
    record for the same path and bytes under the same rules lets the gate skip the staged copy.
    Otherwise gitleaks reads the staged bytes at their original relative paths in a private
    temporary directory. It uses the working-tree configuration, ignore files and baselines. The
    configuration and baseline files are not themselves part of the staged scan.
    This catches staged content even after the working-tree file has been edited, deleted or
    moved. The staged scan covers the index changes for this commit, with no history scan.
  - Findings from both scans are combined. Errors reading or scanning the staged copies block the
    commit under the gate's normal blocking rules. A timeout is a warning unless the gate sets `timeout_blocks`.
    Strata removes the temporary copy on completion or a handled interrupt. When a staged scan
    makes a new copy, it removes copies more than an hour old from the same temporary directory.
- The `sast` gate gives semgrep `--jobs 2`. Its default, about one job per core, cost 3 to 8 times the CPU on a 14-core machine for the same findings, and rules hit semgrep's own 5 s timeout more often. Scans take no lock: at two jobs, several fit beside each other, and a queue would only delay commits.
- `strata check --changed|--staged|--all|<paths>` is the manual entry point and is exactly what hooks call.

## 9. Engine repo gates

The Strata engine repository runs the strict profile for Go + TypeScript + shell + docs + security, at blocking level, with **no baselines** (greenfield) except `strata-lint`'s: the write-time rules' legacy findings (orphan shards and inbox items that predate spec 14) are baselined in `.strata/baselines/strata-lint.json` (D-025), so only own work must be clean. Additional requirements: coverage ≥ 80% per `internal/` package, fuzz targets for every parser (`doc`, `search` query, frontmatter, hook stdin), benchmarks for every budgeted operation ([01](01-architecture.md) §7), and `go test -race` clean.
