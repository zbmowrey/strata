# 04 — Scriptorium

The Scriptorium is Strata's hard procedural memory: a catalogued library of deterministic, tested, side-effect-classified scripts that Claude finds and runs instead of improvising.

## 1. When a script is required

Claude must look for a script (`strata search '<need> kind:script'`) whenever an operation is **repeatable** and **can be deterministic**: transforms, audits, formatting, code generation, data fetch/normalize, release steps, environment checks, report generation, anything Claude has done (or will do) more than once.

| Situation | Action |
|---|---|
| A script fits | Run it (`strata run <id> -- args` or its direct invocation). |
| A script nearly fits; change is additive and backward-compatible; tests cover current behavior | Extend it (new flag/option), add tests, keep existing behavior byte-identical. |
| A script nearly fits but the change alters semantics, interface, output format, or side-effect class — or callers can't be enumerated | **Create a new script**, reusing shared code from `scripts/lib/`. Never fork by copy-paste: extract the common part into `lib/` first. |
| No script exists and the operation will plausibly recur | Create one (`strata new script`). |
| Genuinely one-off | Run ad hoc; if it recurs, the `bash` repetition detector will flag it for the gardener. |

## 2. Layout

```
scripts/
├── <domain>/<name>/
│   ├── script.yaml          # manifest (required)
│   ├── main.go | main.py    # entry point (runtime-specific)
│   ├── *_test.go | test_*.py
│   └── testdata/            # fixtures, golden outputs
├── lib/go/<pkg>/            # shared Go packages (module github.com/<org>/<repo>/scripts)
├── lib/py/strata_lib/       # shared Python package (installed in the uv project)
├── go.mod  go.sum           # one Go module for all Go scripts
├── pyproject.toml uv.lock   # one uv project for all Python scripts
└── CATALOG.md               # GENERATED
```

Script id = `<name>`; names are globally unique across domains (lint-enforced), kebab-case, verb-first (`find-leaked-fixtures`, `normalize-csv`, `check-migrations`).

## 3. Manifest (`script.yaml`)

```yaml
id: find-leaked-fixtures
summary: Detect pytest fixtures that acquire resources without teardown.   # ≤ 160 chars
description: |
  Parses conftest.py and test modules with the Python AST; reports fixtures that open
  connections/files/sockets without a yield-teardown or finalizer.
status: active               # draft|active|deprecated
replaced_by: null            # set when deprecated
runtime: python              # go|python|rust|typescript|bash
runtime_justification: >     # REQUIRED when runtime != [scripts] default_runtime (see §5)
  Needs the Python `ast` module to parse Python sources faithfully; no Go equivalent.
entry: main.py
usage: find-leaked-fixtures [--path DIR] [--format text|json]
examples:
  - cmd: strata run find-leaked-fixtures -- --path tests/
    explain: Scan the whole test tree, human-readable output.
  - cmd: strata run find-leaked-fixtures -- --format json | jq '.[] | .file'
    explain: Machine-readable for piping.
inputs:  [{ name: --path, type: dir, default: ".", desc: "root to scan" }]
outputs: [{ kind: stdout, format: "text|json", desc: "one finding per line / JSON array" }]
exit_codes: { 0: no findings, 1: findings present, 2: usage or runtime error }
side_effect: read-only       # read-only|writes-local|network|destructive
writes: []                   # globs it may write (required for writes-local, and for destructive without network hosts)
network: []                  # hosts it may contact (required if network)
idempotent: true
deterministic: true          # same inputs → same outputs (no time/random/network dependence)
requires: [uv]               # external tools on PATH
env: []                      # env vars read (names only; never values)
timeout: 60s
tags: [testing, pytest]
aliases: [fixture-leaks]
applies_to: ["tests/**"]
shards: [pytest-fixture-teardown]   # knowledge this implements
tests: [test_main.py]
owner: gardener              # gardener|user — user-owned scripts are never modified autonomously
```

Validated by `strata lint` against the compiled schema. The manifest is the single source of the script's documentation; `CATALOG.md` and `strata show <script-id>` render from it.

## 4. Side-effect classes

| Class | Meaning | Permission handling ([08](08-claude-integration.md) §7) | `strata run` behavior |
|---|---|---|---|
| `read-only` | Reads files/state; writes only to stdout/stderr | auto-allowed | runs |
| `writes-local` | Writes files inside the repo (declared `writes` globs) | auto-allowed | runs; post-run check that only declared globs changed (git status diff, §4.1) — violation = error + telemetry |
| `network` | Contacts declared hosts; may write locally | prompt (not allowlisted) | runs; prints hosts first |
| `destructive` | Deletes/overwrites data, mutates external systems, irreversible | never allowlisted | requires `--yes`; prints a summary of what will happen first |

A `destructive` script that changes only remote data lists those hosts in `network:` and may leave `writes` empty; with neither, lint fails (`script/writes`). The post-run write check covers `writes-local` only, so a destructive script's `writes` are declarations, not verified.

### 4.1 Whose write (D-047)

Sessions share one working tree, so the check also sees what others saved during the run. It excuses a path only when another session **surely** wrote it; then the path is a warning that names the session, and the script's own exit code decides. All of these must hold:

- that session claims the path through Edit/Write ([06](06-gates.md) §2.3) and the claim's fingerprint still fits the file;
- the file was last written after the run began;
- that session was there when the run began: it had hook state, and telemetry shows no `session-start` of it since (a session that starts or resumes during the run may be the script's own child, such as `claude -p --resume`). With telemetry off nothing is excused; a `session-start` hook that failed leaves no event and goes unnoticed;
- the running session is known, has hook state, and never claimed the path itself.

A claim from comparing files around a Bash command is not enough: it may have caught this script's write. Every other undeclared path stays a violation (exit 1). Its message says "<id> or another session wrote …" and gives the script's own exit code; with `--format json` the error object adds `undeclared`, `script_exit` and, when there are any, `other_sessions` (path → session).

Limits: a claim shows who wrote a file **last**. If the script wrote a path and another session then edited the same path during the run, or the script wrote it between that edit and the claim its hook records (the edit-stage gates run first, so this can take seconds), the path is excused; the warning still names it. A fingerprint is size and mtime, so a `chmod` or `git rm --cached` by the script on a path the other session edited during the run is excused too. The check catches mistakes; it is no defence against a script that forges `.strata/session/` or file times.

A script's class is the **maximum** effect of any code path. Changing a script's class is a semantic change (→ new script or explicit user approval).

## 5. Runtimes

Pick the runtime that best fits the script's purpose (D-041). `[scripts] default_runtime` (Go unless the instance sets it) is only what `strata new script` uses when no `--runtime` is given; it is not a preference. A script in any other runtime declares `runtime_justification` (lint-enforced, ≥ 40 chars) naming the purpose that runtime serves; the scaffold writes a TODO for it only when the runtime differs from the default.

| Runtime | Choose it when | Toolchain |
|---|---|---|
| Rust | Low latency or low resource use is the main requirement: hot paths, indexing, large parses, memory-bound or long-running work | one crate per script (its own `[workspace]` root) depending on `lib/rust`; `strata run` builds with a shared `CARGO_TARGET_DIR` (`.strata/cargo-target/`) |
| Python | Data science or analysis is central: pandas/polars, numpy/scipy, statistics, ML, the Python AST, PDF/OCR | `uv` project at `scripts/`; Python ≥ 3.12 |
| Go | Fast development, flexibility or concurrency matter most: CLIs, glue, I/O-bound work, orchestrating other scripts | module at `scripts/go.mod` |
| TypeScript | Only a JS ecosystem will do (browser automation, a JS SDK, the Claude Code plugin API) | `pnpm` + `tsx` at `scripts/ts/` |
| Bash | Glue ≤ 40 lines with no logic beyond sequencing commands | `shellcheck` + `shfmt`; `set -euo pipefail` mandatory |

**Composition.** Mix runtimes when one job has parts with different needs. Split them along the `--format json` contract (§6): an operator, usually in Go, calls Python and Rust components as subprocesses through the lib `exec` helper (`strata run <id> -- --format json`, so each call keeps its side-effect policy). Each component is its own script with its own manifest, tests and gates.

**Quality bar, the same for every runtime.**
- Strict static typing. No `Any`, untyped values or unchecked casts that escape the code (`pyright --strict`; `tsc --strict`; clippy pedantic; Go's compiler plus `forcetypeassert`).
- Deterministic tools decide quality, not opinion: formatters, strict linters, complexity limits and tests run as blocking gates.
- Simple beats complex: the fewest moving parts that meet the need.
- Custom beats overhead: for a small, focused need, write the few lines rather than adding a framework or dependency (`lib/rust` is standard library only for this reason).
- Performance is a requirement where it matters. Measure it, don't assume it.

Gates per runtime are defined in [06-gates.md](06-gates.md) §4.

## 6. Shared code (DRY)

- Any logic used by two scripts lives in `scripts/lib/<runtime>/`. Lint (`dupl` for Go, a jscpd-style duplicate detector across runtimes) flags duplicated blocks ≥ 50 tokens between scripts.
- `lib/go` starter packages created by `strata init --scripts`: `cli` (flag parsing conventions, `--format text|json`, exit-code helpers), `out` (stable JSON/text writers), `repo` (repo root discovery, path safety), `exec` (safe subprocess with timeouts, no shell), `fsx` (atomic writes).
- `lib/rust` (crate `strata_lib`, standard library only) mirrors them too: `cli`, `out` (a `Value` type with sorted-key JSON), `repo`, `exec` (argv + timeout) and `fsx`.
- `lib/py/strata_lib` mirrors the same conventions (modules `cli`, `out`, `repo`, `proc` — named to avoid shadowing the `exec` builtin — and `fsx`); `strata run` puts `scripts/lib/py` on `PYTHONPATH`. With the Python lib, Strata writes a root `pyrightconfig.json` whose `extraPaths` names it, unless the repository already configures pyright.
- Conventions all scripts follow: `--help` is generated from the manifest `usage`; `--format json` for machine output; errors on stderr; exit codes per manifest; no interactive prompts unless `destructive`; no network unless declared; never read secrets from files in the repo.

## 7. Running and building

`strata run <id> [-- args…]`:

1. Resolve manifest; verify `requires` tools exist (fail with install hint).
2. Enforce side-effect policy (§4).
3. Go: use the cached binary at `.strata/bin/<id>` if its recorded source hash (script dir + `lib/go` + `go.sum`) is current; otherwise `go build` into the cache first (first run pays compile cost; subsequent runs start in ~5 ms). `strata scripts build [--all]` prebuilds.
4. Rust: the same cache, keyed by the script crate (its `Cargo.toml`/`Cargo.lock`) + `lib/rust`; a miss runs `cargo build --release --bin <id>` with `CARGO_TARGET_DIR=.strata/cargo-target`, so shared dependencies compile once across scripts. An `SDKROOT` that Apple's `/usr/bin/git` chose for a hook is not passed on (it can be too new for the selected Xcode's linker); one the user set is. `strata scripts build` prebuilds Go and Rust.
5. **`build: pinned`** (optional manifest key; `auto` or absent = the behaviour above). A pinned script is never compiled by strata: `strata run` and `scripts build <id> [--force]` refuse to compile it, `scripts build --all` skips it, and a missing binary is an error. Only `strata scripts install <id> --candidate DIR --sha256 HASH` replaces its binary: the candidate's `manifest.json` (schema 1) must name exactly that hash, carry a source head and inputs digest, record a reproducible rebuild and no dirty inputs, and the binary (a regular, non-symlink file) must hash to it. The bytes hashed are the bytes written (atomic rename, then read back); the displaced binary is kept in `.strata/bin/.retained/<id>/<sha256>` (newest 5) and `strata scripts rollback <id> [--sha256 HASH]` restores it. `.strata/bin/<id>.install.json` records hash, size, mtime, provenance and the all-files SourceHash at install. `strata run` of a pinned script runs the installed binary and warns on stderr when the source tree changed since install (every file counts, tests included: over-reporting beats assuming what the compiler reads), when the binary no longer matches its record, or when there is no record. Any other `build:` value fails lint and is treated as pinned at run time. Install and rollback hold the script's build lock (exit 6 if it stays busy).
5. Python: `uv run --project scripts python <entry>` (uv's cache makes warm starts fast).
6. Apply `timeout`; stream stdout/stderr; propagate exit code.
7. Emit `script_run` telemetry.

Direct invocation (`go run`, `uv run …`) also works; `strata run` is preferred because it enforces policy and records usage.

## 8. Catalogs

`scripts/CATALOG.md` is generated by `strata scripts catalog` (and by the gardener):

- ≤ 50 scripts: one table — `id | summary | side effect | runtime | usage`.
- > 50 scripts: the root catalog lists domains with counts and links; each `scripts/<domain>/CATALOG.md` holds the table for that domain. (This is the "multiple indices" sharding of the manifest; the search index is the primary discovery path regardless.)

## 9. Creating a script (the scriptsmith protocol)

`strata new script <domain>/<name> [--runtime go|python|rust]` scaffolds the directory, a manifest with all required keys (placeholders that fail lint until filled), an entry point using `lib` conventions, and a failing test. Done means:

1. Manifest complete and lint-clean; `side_effect` honest.
2. Tests cover the happy path, at least one error path, and the `--format json` contract (golden file).
3. All gates for its runtime pass (format, lint, type check, complexity, security, tests).
4. `deterministic: true` scripts have a test proving identical output across two runs.
5. Linked from the shard(s) it implements (`scripts:` key) and vice versa (`shards:`).
6. Catalog regenerated; `strata search` finds it by its summary terms.

## 10. Deprecation

Set `status: deprecated` and `replaced_by: <id>`. `strata run` on a deprecated script prints a warning naming the replacement. The gardener removes deprecated scripts with zero runs in 90 days (via PR).

## 11. Implementation notes (recorded during the build)

- `strata run` exit codes: the script's own exit code is propagated; a refused destructive run (no `--yes`) exits 4 (usage); a missing `requires` tool, a timeout, an unknown runtime or side effect, or a writes-local violation exits 1 with a hint (the violation's message carries the script's own exit code, §4.1).
- The writes-local post-check diffs `git status --porcelain --untracked-files=all` before and after the run. Paths already dirty before the run are not re-attributed, `.strata/` is ignored, and outside a git repository the check is skipped with a warning.
- `strata new script` creates the scripts module file (`go.mod` / `pyproject.toml`) and the `lib` starters when missing (never overwriting), so a scaffold always compiles. The Go module path comes from an existing `scripts/go.mod`, else the `origin` remote (`github.com/<o>/<r>/scripts`), else `strata.local/<repo>/scripts`. Scaffolded manifests start as `status: draft` with TODO placeholders (lint rule `script/placeholder`), and the scaffolded test fails until written.
- `strata scripts build` compiles only Go scripts; the cache stamp `.strata/bin/<id>.hash` is an xxh3-128 over the script directory, `scripts/lib/go`, `go.mod` and `go.sum`.
