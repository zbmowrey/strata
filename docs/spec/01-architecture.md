# 01 — Architecture

## 1. Two kinds of repository

| | Engine repository | Instance repository |
|---|---|---|
| What | `github.com/zbmowrey/strata` — this repo | Any repo where `strata init` has been run |
| Contains | Go engine source, the Claude Code plugin, scaffold templates, specs | Knowledge, scripts, projects, config — that repo's content |
| Versioned by | semver tags (`v0.x.y`) | its own history; pins a minimum engine version in `.strata/config.toml` |

The engine repository is **also** an instance (dogfooding, D-015): it has its own `knowledge/`, `scripts/`, `.strata/`, and a Strata-managed block in its `CLAUDE.md`.

## 2. Engine repository layout

```
strata/
├── README.md  LICENSE  PROMPT.md  CLAUDE.md
├── justfile                      # build, install, test, check, bench, release, plugin targets
├── .github/workflows/            # ci.yml (gates + tests + bench), release.yml
├── .claude-plugin/
│   └── marketplace.json          # marketplace listing; entry "strata" → ./plugin
├── docs/spec/                    # this specification
├── engine/                       # ALL Go source lives here (single Go module)
│   ├── go.mod                    # module github.com/zbmowrey/strata/engine
│   ├── cmd/strata/main.go        # thin: wires cobra root, calls internal/cli
│   ├── internal/
│   │   ├── cli/                  # cobra commands; argument parsing and output only
│   │   ├── config/               # .strata/config.toml load/validate/defaults
│   │   ├── corpus/               # walking, file classification, change detection
│   │   ├── doc/                  # frontmatter + body scanner, wikilinks, headings, sections
│   │   ├── schema/               # JSON-schema-equivalent validation for each kind
│   │   ├── index/                # SQLite FTS5 store, migrations, incremental refresh
│   │   ├── search/               # query language parser, ranking, result assembly
│   │   ├── render/               # line/table/json/jsonl/md renderers, budgets, truncation
│   │   ├── graph/                # link graph, BFS expansion, orphan/broken-link analysis
│   │   ├── knowledge/            # shard create/move/supersede, hubs, inbox, questions
│   │   ├── hubs/                 # pure hub rendering (shared by knowledge and lint's hubs/stale)
│   │   ├── scripts/              # manifests, catalogs, build cache, run wrapper
│   │   ├── projects/             # project lifecycle, chronicle append, gitignore block
│   │   ├── gates/                # gate config, runner, baselines, stage selection
│   │   ├── hooks/                # Claude Code hook adapters (stdin JSON → actions → stdout/exit)
│   │   ├── garden/               # deterministic gardener: analyses → plan.json
│   │   ├── telemetry/            # JSONL event writer/reader, stats
│   │   ├── bench/                # retrieval bench, protocol eval harness
│   │   ├── forge/                # gh / tea adapters (PRs, ready-for-review)
│   │   ├── scaffold/             # go:embed templates for init/upgrade; CLAUDE.md block
│   │   ├── perms/                # .claude/settings.json allowlist generator
│   │   ├── doctor/               # environment + instance health checks
│   │   ├── fsutil/               # atomic writes, file locks, managed-block editing
│   │   ├── gitenv/               # drops git's hook variables from child processes run in other repositories
│   │   └── version/              # build info, min-version checks, migrations registry
│   ├── testdata/                 # fixtures, golden outputs, fuzz corpora
│   └── tools/corpusgen/          # synthetic 10k+ corpus generator for perf tests
├── plugin/                       # Claude Code plugin (TypeScript hooks module + md assets)
│   ├── .claude-plugin/plugin.json
│   ├── hooks/hooks.json          # { "modules": ["./register.ts"] }
│   ├── hooks/register.ts         # thin: every action shells out to `strata`
│   ├── types/index.d.ts          # $.state contract
│   ├── agents/*.md               # gardener, scout, scribe, scriptsmith, verifier
│   ├── skills/*/SKILL.md         # strata-capture, strata-scriptsmith, strata-garden, strata-project
│   └── *.test.ts                 # claude plugin test
├── knowledge/  scripts/  .strata/  .claude/   # dogfood instance content
└── projects/                     # local-only (gitignored), incl. the build's own project
```

`engine/` is the single home for Go source (user requirement). The `justfile` at the repo root drives everything (§11).

## 3. Instance layout (what `strata init` creates)

All paths are configurable in `.strata/config.toml`; these are defaults.

```
<repo>/
├── CLAUDE.md                     # user content + <!-- strata:begin --> managed block <!-- strata:end -->
├── .gitleaks.toml                # user content + # >>> strata:derived managed allowlist (06 §8)
├── knowledge/                    # Obsidian-compatible vault (open this folder or the repo root)
│   ├── <domain>/<topic>/<id>.md  # shards; filename stem == id (globally unique)
│   ├── _hubs/hub-<domain>.md     # GENERATED domain maps (hand-written intro above marker preserved)
│   ├── _inbox/<ts>-<slug>.md     # captures awaiting filing
│   ├── _questions/<id>.md        # escalations awaiting a human answer
│   ├── _archive/<domain>/...     # archived shards (excluded from default search)
│   └── _private/                 # sensitive tier — gitignored, local-only (see 11)
├── scripts/
│   ├── <domain>/<name>/          # script.yaml + source + tests
│   ├── lib/go/  lib/py/          # shared code (DRY)
│   ├── go.mod                    # Go scripts module (if any Go scripts)
│   ├── pyproject.toml            # uv project for Python scripts (if any)
│   └── CATALOG.md                # GENERATED; per-domain CATALOG.md files when > 50 scripts
├── projects/                     # local-only working memory (see 05)
├── .claude/
│   ├── settings.json             # hooks (managed keys) + generated permission allowlist
│   └── skills/<name>/SKILL.md    # playbooks (indexed as kind:playbook)
└── .strata/
    ├── config.toml               # instance config (committed)
    ├── gates.toml                # gate definitions (committed)
    ├── tools.toml                # pinned tool versions (committed)
    ├── baselines/<gate>.json     # ratchet baselines (committed)
    ├── bench/retrieval.yaml      # golden queries (committed)
    ├── bench/baseline.json       # last accepted bench metrics (committed)
    ├── evals/protocol/*.yaml     # protocol eval scenarios (committed)
    ├── synonyms.txt              # query expansion (committed)
    ├── index.db  index.db-wal    # GENERATED (gitignored)
    ├── telemetry/YYYY-MM-DD.jsonl  # local only (gitignored); rollup/YYYY-MM.json = counts of expired days
    ├── session/<session_id>.json # hook session state (gitignored)
    ├── garden/plan.json  garden.lock   # gitignored
    └── bin/                      # compiled script cache (gitignored)
```

Underscore-prefixed directories in `knowledge/` are system directories; shards never live in them except `_archive/` and `_private/`.

## 4. Components and data flow

```
                ┌─────────────── Claude Code session ────────────────┐
                │  CLAUDE.md protocol   plugin (commands, agents,     │
                │                       skills, status, pane, tools)  │
                └──────┬──────────────────────┬─────────────────────┬─┘
             Bash /    │ hooks (stdin JSON)   │ $.process.run        │ edits files
             tools     ▼                      ▼                      ▼
        ┌──────────────────────────── strata (Go binary) ─────────────────────────┐
        │ cli ─▶ search ─▶ index (SQLite FTS5) ◀─ refresh ◀─ corpus ◀─ doc/schema │
        │  │                     ▲                                                │
        │  ├─▶ knowledge / scripts / projects  (write paths: atomic, locked)      │
        │  ├─▶ gates ─▶ external tools (gofumpt, golangci-lint, ruff, semgrep…)   │
        │  ├─▶ hooks adapters ─▶ gates / search / projects / telemetry            │
        │  ├─▶ garden (analyses over index + telemetry + git) ─▶ plan.json        │
        │  ├─▶ forge (gh | tea) ─▶ PRs                                            │
        │  └─▶ telemetry (append JSONL)                                           │
        └─────────────────────────────────────────────────────────────────────────┘
                ▲                                    │
                └──────── markdown + yaml in git ◀───┘   (source of truth)
```

**Invariant:** every write the engine makes to source-of-truth files is (a) atomic (write temp + rename), (b) under an advisory file lock where concurrent writers are possible, and (c) leaves the file schema-valid. Generated files carry a header comment `<!-- GENERATED by strata — edit <source> instead -->` and the pre-edit hook refuses manual edits to them (D-019).

## 5. Process model

- `strata` is a short-lived CLI process. No daemon in v1 (D-004). Every invocation that reads the index performs a **freshness check** (§6) first, so the index is never stale from the caller's point of view.
- Hook invocations are the same binary (`strata hook <event>`), which reads the hook JSON from stdin.
- The plugin never re-implements logic: it calls `strata ... --format json` via `$.process.run` and renders results (D-016).

## 6. Index freshness and concurrency

- **Change detection:** parallel directory walk (bounded worker pool, `GOMAXPROCS`), compare `(path, size, mtime_ns)` against the `files` table. Changed or new files are re-read and hashed (xxh3); a hash match updates only mtime. Deleted paths are removed. Target: freshness check on an unchanged 10k-file corpus ≤ 15 ms warm.
- **Writer exclusivity:** SQLite in WAL mode; refresh runs in a single write transaction guarded by `flock` on `.strata/index.lock`. Readers never block. If the lock is held, a reader proceeds on the current snapshot unless `--strict-fresh`. `search` and `show` run all their statements in one read transaction, so a refresh that commits meanwhile cannot change the rowids they join on.
- **Schema versioning:** `PRAGMA user_version` holds the index schema version; mismatch triggers a full rebuild (the index is disposable).
- **Corruption:** any SQLite error on open, or a damaged page met by the freshness check or by `search`/`show` → delete, rebuild, retry once, and warn.
- **Fallback:** if SQLite is unavailable or the rebuild fails, `search` degrades to a parallel in-process scan with the same ranking signals minus BM25 statistics, and prints a warning to stderr.

## 7. Performance budgets (requirements, benchmarked in CI)

Measured on the synthetic corpus from `engine/tools/corpusgen` (10,000 shards averaging 3 KB, 300 scripts, 50 playbooks, 2,000 links) on an Apple-silicon laptop; CI uses relative regression thresholds (≤ 20% regression vs. stored baseline fails).

| Operation | Budget (p95) |
|---|---|
| Process start → first output (`strata version`) | 10 ms |
| Freshness check, no changes | 15 ms |
| `search` (warm, incl. freshness) | 50 ms |
| `show` 10 ids | 30 ms |
| `show --links 1` (≤ 40 docs) | 60 ms |
| Incremental refresh, 10 changed files | 80 ms |
| Full rebuild, 10k shards | 3 s |
| `hook post-edit` overhead excluding external tools | 25 ms |
| `hook session-start` total | 300 ms |
| `garden --plan` (deterministic analyses) | 5 s |

**At 100k shards** (`corpusgen --n 100000 --seed 1`, with `search.relax_gate_df = 0.01`), `strata bench perf --corpus DIR` applies a second set of budgets, chosen by corpus size (50,000 files and up). There is no stored baseline at this size (`--update-baseline` refuses it), and CI does not run it.

| Operation | Budget (p95) | Measured p95, two runs |
|---|---|---|
| Freshness check, no changes | 220 ms | 91 and 144 ms |
| `search` (incl. freshness) | 280 ms | 184 and 199 ms |
| `show` 10 ids | 280 ms | 146 and 151 ms |
| `show --links 1` | 280 ms | 107 and 125 ms |
| Incremental refresh, 10 changed files | 350 ms | 202 and 215 ms |
| Full rebuild | 40 s | 16.7 and 19.4 s (5 samples each) |
| `hook post-edit` | 25 ms | 15 and 15 ms |
| `hook session-start` | 500 ms | 202 and 235 ms |

Measured 2026-12-24 on an Apple M4 Max (14 cores, 36 GB, macOS), 40 samples per operation, two runs back to back. The machine was in ordinary use, **not idle** (load average 11 to 15), so the figures are still upper bounds, and the budgets stay as they were. Under full load on 2026-12-22 (load average 73 to 116) `search` had p95 253 ms and a rebuild took 36.7 s. On know's `synth-corpus` (100k shards, seed 1, its 1,000 labelled queries) the quietest 40 consecutive searches of that day had p95 225 ms, and 43 ms with `--no-refresh`: the freshness walk is most of the time, and lowering it is know R-16 F-1. `version` keeps its 10 ms budget (6.6 and 21.7 ms measured; p50 5.9 and 6.7 ms). `garden --plan` took 45 and 47 s (p50) and has no budget at this size.

## 8. Telemetry

Local, append-only JSONL, one file per UTC day: `.strata/telemetry/YYYY-MM-DD.jsonl`; gitignored. Never transmitted anywhere. Each event: `{ts, v, session, event, ...fields}`. Files named `YYYY-MM.jsonl` are the monthly files engines before 0.1.31 wrote; every reader takes both, and `strata telemetry split` rewrites them as daily files (optional).

**Retention.** `[telemetry] retention` (default 30 days: these are Strata's own logs, and the analyses that need longer read counts), applied by the gardener and `strata telemetry prune`. Whole UTC days expire: a day is past the window when it ended before the start of the day of now minus the retention. An expired day is first counted into `.strata/telemetry/rollup/YYYY-MM.json` and then its raw events are deleted (a daily file whole; a monthly file loses the expired lines). A rollup day holds counts only: events per name, sessions, searches, zero-result searches, shown ids, shown ids joined to a search, per-document shown and surfaced counts, and per-script run counts. It never holds query text, filters, session ids or any other free text. The gardener's cold-shard window (`cold_after`, 180 days) and idle-script window (90 days) read the rollups, so they are longer than the retention. The analyses that need query text, command hashes or sessions (gaps, bench growth, scriptify, co-access) see the raw events only, so at most the retention.

**Flags outlive the retention.** A `flag` event is a reader's report waiting for the gardener ([07](07-gardener.md) §2, `review-flag`), not a usage record. A flag younger than 90 days stays in the raw log whatever the retention: an expired day that has some is rewritten to hold only its flag lines, and the file goes when the last of them is 90 days old. The day's rollup counts them once, with the day's other events.

**Joining a show to its search.** Every search event carries a query id (`qid`: 5 characters, derived from the time and the query), printed last on the listing's footer line as `q:<qid>` (JSON: `qid`; nothing with telemetry off). `strata show` joins each shown id to a search itself and records it in `from`: the search named by `--q <qid>` or `STRATA_QID` when one is given, otherwise the latest search of the same session in the last 24 hours that listed the id. So the caller passes nothing. To keep `show` fast the session's listings are also appended to a small cache file per session, `.strata/telemetry/join/<hash of the session id>.jsonl` (`show` reads its last 256 KB, several hundred searches; `prune` removes files idle for 24 hours); the daily event files stay the record. With no session id only an explicit query id is used. `strata telemetry trail [<session>]` prints one session's searches with the shows joined to each.

| Event | Fields | Consumer |
|---|---|---|
| `search` | qid, query, filters, n_results, top_ids[≤5], more_ids (listed ids at ranks 6 to 50), zero (bool), ms | gaps list, bench growth, hit counts, the show join |
| `show` | ids, missing, bytes, from[{id, qid, rank, how: flag\|env\|session}] (joined ids only) | hit counts, cold-shard detection, usage analysis |
| `script_run` | id, exit, ms, side_effect | usage, flaky-script detection |
| `gate` | gate, stage, files_n, result, rules[{id,count}] | recurring-failure promotion |
| `hook` | hook (the hook event, e.g. `post-edit`; `event` is the envelope key), ms, outcome | performance, protocol evals |
| `capture` | kind, type, project | capture rate |
| `bash` | first_token, normalized_hash, length | repeated-command → scriptify candidates |
| `correction` | shard_id? | mistake ledger |

`bash` events never store the full command — only the program name and a hash of the normalized command (numbers/paths/quoted strings replaced with placeholders), enough to detect repetition without retaining content.

## 9. Configuration

`.strata/config.toml` — all keys optional; defaults compiled into the engine; `strata doctor` validates unknown keys, and `strata search` names each `[search]` key the build does not have. Full reference in [09-cli.md](09-cli.md) §6. Key sections: `[engine] min_version`, `[paths]`, `[knowledge]` (size limits, required fields, ttl defaults), `[search]` (weights, default limit, synonyms file), `[scripts]`, `[projects]`, `[gates]`, `[garden]` (autonomy overrides, branch prefix, forge), `[hooks]` (advisory toggles), `[telemetry]`, `[[modules]]` and `[export]` ([15](15-modules.md)).

## 10. Other repositories

A repository reads another one's notes as a **module**: declared under `[[modules]]`, allowed by the other side's `[export]`, copied at a pinned commit and searched with `--module` ([15](15-modules.md)). There is no hub repository that searches its children live. Writes never cross repositories; the gardener operates on one repository at a time.

**Removed: fleet search.** `strata search --scope fleet` and its `[federation]` setting searched other repositories live and merged by score. Nobody used it, and merging stores by score ranked worst of what was measured ([15](15-modules.md) §4). A config that still has `[federation]` loads: the setting is ignored and each command prints one warning on stderr that names modules (not with `--quiet`). `--scope fleet` is a usage error (exit 4) that says the same, and `fleet` stays reserved as a search-scope name.

## 11. Build, install, and release (engine repo `justfile`)

| Target | Does |
|---|---|
| `just build` | `go build` with `-trimpath -ldflags "-s -w -X version..."` → `./bin/strata` |
| `just install` | build, then install to `$(go env GOPATH)/bin` (or `PREFIX`) and print the path |
| `just test` | `go test -race -shuffle=on ./...` with coverage profile |
| `just check` | every gate (format check, lint, vuln, semgrep, gitleaks, typos, tsc/eslint for plugin, strata lint) — identical to CI |
| `just fmt` | apply all formatters |
| `just bench` | perf benchmarks vs. baseline + retrieval bench |
| `just plugin-check` | `claude plugin validate plugin/` + `tsc` + `claude plugin test plugin/` |
| `just release VERSION` | check versions and CHANGELOG, push the `vX.Y.Z` + `engine/vX.Y.Z` tags; `release.yml` then runs goreleaser (darwin/linux/windows × arm64/amd64), signs `checksums.txt` with cosign (keyless) and attaches build provenance to a draft GitHub release |
| `just doctor` | run `strata doctor` against this repo |

End users install with `go install github.com/zbmowrey/strata/engine/cmd/strata@latest` (or a release binary / Homebrew tap later) and add the plugin with `/plugin marketplace add zbmowrey/strata` then `/plugin install strata@strata`.

## 12. Dependencies (engine)

Keep the dependency graph small and audited. Proposed (verify current versions and health during the build; record choices as decision shards):

| Need | Choice | Notes |
|---|---|---|
| CLI | `github.com/spf13/cobra` | completions, help; flags via pflag |
| SQLite + FTS5 | `modernc.org/sqlite` (pure Go) | must confirm FTS5 + trigram tokenizer are compiled in; fallback `github.com/ncruces/go-sqlite3` |
| YAML | `github.com/goccy/go-yaml` | `gopkg.in/yaml.v3` is unmaintained |
| TOML | `github.com/pelletier/go-toml/v2` | |
| Hashing | `github.com/zeebo/xxh3` | change detection |
| Glob | `github.com/bmatcuk/doublestar/v4` | `**` globs for applies_to, gates |
| Fuzzy | in-house (trigram + Damerau-Levenshtein on ids) | no dependency |
| Unicode normalization | `golang.org/x/text` | NFD for the embedding tokenizer's accent stripping (D-040) |
| mmap, sysctl, file locks | `golang.org/x/sys` | memory-maps the embedding weights; P-core count on darwin |
| Markdown | in-house scanner (frontmatter, headings, wikilinks, code fences) | fuzz-tested; no full CommonMark parser needed |
| Testing | stdlib `testing`, `github.com/google/go-cmp` | golden files under `testdata/` |

No CGO (D-003). Static binaries for all targets.

## 13. Error model

- User-facing errors: one line `strata: <what failed>: <why> (hint: <fix>)` on stderr; `--format json` emits `{"error": {...}}` on stdout as well.
- Exit codes are a contract ([09-cli.md](09-cli.md) §2), including hook-specific semantics.
- Every internal error is wrapped with context (`fmt.Errorf("...: %w", err)`); `errorlint` and `wrapcheck` gates enforce this.
- No panics escape `main`; a recover wrapper converts them to exit 1 with a bug-report hint.
