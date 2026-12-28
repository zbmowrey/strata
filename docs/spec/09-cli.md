# 09 — CLI Reference

Binary: `strata`. All commands run from anywhere inside an instance (repo root discovered by walking up to the directory containing `.strata/config.toml`; `--root` overrides).

## 1. Global flags

| Flag | Meaning |
|---|---|
| `--root DIR` | Instance root (default: discovered) |
| `--format line\|table\|json\|jsonl\|md` | Output format (command-specific default) |
| `--no-color` / `NO_COLOR` | Disable ANSI color (auto-disabled when stdout is not a TTY) |
| `--no-refresh` | Skip index freshness check |
| `--strict-fresh` | Wait for the index lock instead of reading the current snapshot |
| `--quiet` / `-q` | Suppress non-essential stderr |
| `--verbose` / `-v` | Debug logging to stderr |

## 2. Exit codes (contract)

| Code | Meaning |
|---|---|
| 0 | Success |
| 1 | Runtime error |
| 2 | Blocking failure (gates failed; hook wants to block) — matches Claude Code hook semantics |
| 3 | Partial result (e.g., `show` with some ids missing) |
| 4 | Usage error (bad flags, query parse error) |
| 5 | Not an instance / config invalid |
| 6 | Lock held (garden lease live, index strict mode) |
| 7 | Fenced: the caller's garden fence is not the lease's current fence ([07](07-gardener.md) §9.2) |
| 8 | The notes are in a format this release does not know, or `.strata/format` is damaged ([02](02-knowledge.md) §12) |

## 3. Commands

### Retrieval
| Command | Synopsis |
|---|---|
| `search` | `strata search <query…> [--kind K]… [--type T] [--tag T]… [--limit N] [--also Q]… [--explain] [--private] [--archived] [--scope local\|all\|none\|<search scope>,…] [--module local\|all\|<module>,…]` |
| `modules` | `strata modules [list]` · `modules register <name> <path> [--live \| --direct] [--description TEXT] [--include GLOB]…` · `modules sync [<name>…] [--update]` · `modules status` · `modules exports [--ref REF]` ([15](15-modules.md)) |
| `show` | `strata show <id[#section]>… [--stdin] [--links 0-2] [--budget TOKENS] [--meta\|--body\|--brief]` |
| `related` | `strata related <id> [--depth 1\|2] [--limit N]`; `strata related --suggest [--limit N]` (pairs that should probably be linked, [03](03-search.md) §6.3) |
| `context` | `strata context <path>… [--limit N]` |
| `map` | `strata map [domain] [--depth 1-3]` |

A search hit that other shards break on purpose (`departs_from`, [02](02-knowledge.md) §2.4) gets a continuation line directly under its unchanged hit line, `  ↳ departed by: <src1>, <src2> +N`, never truncated (`json`: `"departures": ["<src>", …]`). `show` of such a document appends `## Departures (derived: shards that break this on purpose)` after the body, one `- <src> (<reason>): <what>` line per departing shard; `--meta`/`--brief` print one `departures: N (<ids>)` line instead, an `id#section` show and `--body` nothing (`json`: `"departures": [{"id","reason","what"}]`). Ranking is unaffected ([03](03-search.md) §6.1, §6.2).

### Knowledge
| Command | Synopsis |
|---|---|
| `new shard` | `strata new shard <domain>/<topic>/<id> --type T [--title …] [--summary …] [--distinct-from id]… [--force]` → scaffolded file path (from the type template, [02](02-knowledge.md) §4; hubs regenerated in the same call). Likely duplicates are listed on stderr and exit 2 unless each is covered by `--distinct-from` or `--force` is given |
| `capture` | `strata capture [--module <name>] "<text>" [--type T] [--tags a,b] [--source kind:ref] [--project slug] [--shard id]` → the item path (first line), then up to 3 `related: <id>  <title>` lines (shards sharing at least two of the text's distinctive words) and `file before you stop: strata file <item> …`; `--format json`: `{"v":1,"path","related":[{id,type,title,path,score}],"file"}`; with `--module` the lines print `<name>:<id>` and each related entry adds that as `show_id` (`id` stays the target for `file --into`) |
| `file` | `strata file [--module <name>] <inbox-item> (--into <id> [--note-only] \| --new <domain>/<topic>/<id> [--type T] [--title …] [--summary …] [--distinct-from id]… [--force] \| --defer "<reason>" \| --drop "<reason>")` → the changed paths (hubs included), then the removed item; `--format json`: `{"v":1,"outcome","item","shard","written","removed","candidates"}`. `--into` needs `<id>` in the session's own work (else the uncommitted files) unless `--note-only` ([02](02-knowledge.md) §8.1) |
| `mv` | `strata mv <old-id> <new-id>` (rewrites links, adds alias, regenerates hubs; prints every changed path) |
| `supersede` | `strata supersede <old-id> <new-id>` (regenerates hubs) |
| `archive` | `strata archive <id>…` (regenerates hubs) |
| `lint` | `strata lint [--module <name>] [paths…] [--fix] [--kind K] [--stage edit\|stop\|commit\|ci]` (the write-time rules' severity, default `ci`; [06](06-gates.md) §2.2) |
| `hubs` | `strata hubs [--module <name>]` (regenerate) |
| `sources stamp` | `strata sources stamp [<id>…] [--all] [--source <ref>]… [--missing-only] [--keep-dates]` records the content hash (`hash: "xxh3:<16 hex>"`) of each cited file in the shards' `kind: file` sources and sets their `at` to today ([02](02-knowledge.md) §2.1); ids or `--all`, not both; `--source <ref>` (with ids) stamps only the source with that exact ref. The file read may lie outside the checkout: a ref may name a path in another directory or repository, and a file that the checkout lacks is read from the main work tree when it is untracked there, or from the remote's default branch as last fetched when it came there, or came back, after the checked-out branch left it (the file the garden's drift check reads, [07](07-gardener.md) §2); nothing outside the shards is written. Prints the written paths, one `skipped (<reason>) <shard>: <ref>` line per source it could not stamp (`not-file`, `has-hash` and `versioned` are only counted), then `stamped N sources in M shards · U unchanged · K skipped (<reason> n, …)`; `--format json`: `{"v":1,"written":[…],"shards","stamped","unchanged","skipped":{"<reason>":n},"details":[{shard,ref,reason}]}`. Reasons: `not-file`, `unresolvable`, `too-many`, `missing`, `directory`, `unreadable`, `has-hash` (`--missing-only`), `drifted` (`--all`) |
| `questions` | `strata questions list\|show <id>\|ask "<q>" [--blocking id…]\|answer <id> [--owner]\|apply <id>` |

### Scripts
| Command | Synopsis |
|---|---|
| `new script` | `strata new script <domain>/<name> [--runtime go\|python\|rust]` (pick by purpose, D-041) |
| `run` | `strata run <id> [--yes] [-- args…]` |
| `scripts list` | `strata scripts list [--domain D] [--side S]` |
| `scripts build` | `strata scripts build [<id>…\|--all]` (Go and Rust; skips or refuses scripts with `build: pinned`) |
| `scripts install` | `strata scripts install <id> --candidate DIR --sha256 HASH` (pinned scripts only; verified candidate, atomic, prior binary retained) |
| `scripts rollback` | `strata scripts rollback <id> [--sha256 HASH]` (pinned scripts only; restores the retained previous binary) |
| `scripts catalog` | `strata scripts catalog` (regenerate) |

### Playbooks
`strata new playbook <name>` · indexed automatically; found via `search kind:playbook`.

### Projects
`strata project new <slug> "<title>" --type feature\|bugfix\|audit\|research\|initiative --goal "…" [--spawned-from <slug>]` · `project list [--all]` · `project show <slug>` · `project set <slug> key=value… [--reason "…"]` · `project log <slug> [--tried\|--failed\|--worked\|--learned\|--decided\|--blocked\|--next\|--note] "<text>"` · `project handoff <slug>` · `project decide <slug> "<title>" --by user\|claude\|joint [--key] [--status …] [--supersedes D-n]` · `project ratify <slug> D-n [--reject]` · `project approve <slug> requirements\|spec` · `project source <slug> "<title>" --type … --ref … --reliability …` · `project add <slug> <file\|kind>` · `project renumber <slug> <ID> --to <ID>` · `project pause\|activate\|close [--force] <slug>` · `project track <slug> <glob>…` · `resume [<slug>]` · `gitignore sync`. See [05](05-projects.md).

### Gates
`strata check [--changed\|--staged\|--all\|<paths…>] [--stage edit\|stop\|commit\|ci] [--fix]` · `gates list` · `gates explain <gate>[/<rule>]` · `gates baseline <gate> [--accept]`.

### Gardener
`strata garden [--plan] [--auto] [--format json]` (deterministic phase; judgment phase is `/garden` in the plugin). Run control ([07](07-gardener.md) §3, §9): `garden start [--launcher manual|headless]` · `garden finish [--fence N] […]` (without an `origin` remote: keeps the branch, or with `local_merge = "ff"` fast-forwards the default branch when it still points at the run's base; json adds `branch`, `digest`, `merged`) · `garden abort` · `garden resume [--force]` · `garden task start|done|skip|escalate <task-id> [--note …]` · `garden status` · `garden dismiss <task-id> [--reason …]` (never plan this scriptify task again; 07 §2) · `garden launch [--resume] [--dry-run]` (`garden supervise` is internal).

### Claude integration
`strata hook <session-start\|pre-edit\|post-edit\|pre-bash\|post-bash\|stop\|pre-compact> [--subagent]` (reads stdin JSON) · `strata perms sync`.

### Embeddings
`strata embed install [--from DIR]` (download the pinned model, ~134 MB, sha256-verified, atomic per file, idempotent; the only networked command; `--from` copies a local directory instead) · `embed status` (installed?, path, size, model id, `search.dense`, documents with vectors; `--format json`) · `embed index` (refresh, then embed every shard and inbox item that lacks a vector; search does this on demand, a bounded part at a time) · `embed remove` (delete the model directory). See [embeddings](../embeddings.md).

### Bench, telemetry
`strata bench retrieval [--update-baseline]` · `strata bench protocol [--scenario id]… [--model …]` · `strata bench perf` (engine repo) · `strata telemetry stats [--since 30d]` · `strata telemetry trail [<session>] [--since 7d]` · `strata telemetry prune [--dry-run]` · `strata telemetry split [--dry-run]`.

`telemetry stats` reports event counts, distinct sessions, the top 10 bash programs (`first_token`), search count and zero-result rate, hook latency p50/p95 per hook, and pass/fail/other per gate (`--format json`: `{"v":1,"since":…,"stats":{…}}`). It reads every daily and monthly file in the window, and adds shown ids, how many of them the engine joined to a search, their median rank, and the days and events already rolled up inside the window (`shows`, `shows_joined`, `median_rank`, `rolled_days`, `rolled_events`). `telemetry trail` prints one session's searches in time order (time, `q:<qid>`, hit count, query), each followed by the documents shown from it with their rank, then the shows no search of the session listed; `<session>` may be a prefix and defaults to the current session; shows logged before 0.1.31 are placed by the latest earlier search whose top ids list them and marked `inferred` (`--format json`: `{"v":1,"trail":{…}}`). `telemetry prune` applies `[telemetry] retention` (01 §8): expired days are counted into `rollup/YYYY-MM.json` and their raw events deleted, except flags younger than 90 days; it reports the count on stderr only, and `--dry-run` lists the files it would delete or rewrite and writes nothing. `telemetry split` rewrites monthly files as daily files (`--dry-run` lists them). `strata show --q <qid>` names the search the ids came from; it is optional (01 §8).

### Lifecycle
`strata status [--session id] [--format json]` — cheap snapshot for status lines (counts, last edit/stop gate result of the session, active `/garden` run). `strata init [--profile go,python,ts,…] [--projects-vcs local|records|all] [--ci] [--scripts] [--no-hooks] [--dry-run]` · `strata upgrade [--dry-run]` · `strata doctor [--fix]` · `strata version [--format json]` · `strata completion <shell>`.

`init` is idempotent: re-running it adds missing pieces and never overwrites user-owned files (it prints what it skipped). `--dry-run` prints the full change list. `--no-hooks` leaves `.claude/settings.json` alone and is stored in the new config as `[hooks] wire = false`, which later runs honour ([08](08-claude-integration.md) §3). Without `--projects-vcs` and with no configured value, `init` prompts on a TTY and otherwise defaults to `local` with a notice; Claude must ask the user before running `init` ([05](05-projects.md) §5.1).

## 4. `strata doctor` checks

Engine version ≥ `min_version`; note format known (`.strata/format`, reported only on a mismatch, and then the only other check: [02](02-knowledge.md) §12); plugin installed and version-matched (from Claude Code's `plugins/installed_plugins.json`; a warning, since the hooks enforce without the plugin); hooks present in `.claude/settings.json` (unless `[hooks] wire = false`); `CLAUDE.md` managed block present and current; required tools present at pinned versions (`tools.toml`); index healthy; git pre-commit hook installed; `.gitignore` managed blocks current; no disabled gates without reasons; shard template overrides (`.strata/templates/shard/<type>.md`: a known type, body only, the type's required sections, at least one `<!-- fill: … -->` marker; reported only when overrides exist); embeddings (`search.dense` off; or with `"auto"`: model not installed → info, `strata embed install`; partly installed → warning, installed but some documents lack vectors → `strata embed index` (`--fix` embeds them), installed and indexed); lint summary (counts by severity); open questions; garden lease: live, resumable (expired with commits or salvageable changes → "resumable: strata garden resume"), or debris (expired, nothing to salvage → offer to clear); a `stuck` run is reported with `.strata/garden/last-failure`. `--fix` applies safe fixes (regenerate managed blocks, install missing git hook, clear stale lock) and prints install commands for missing tools (it never installs system tools itself).

## 5. Output conventions

- Human formats are stable enough to read, not to parse; `json`/`jsonl` are versioned contracts (`"v": 1` at top level) covered by golden tests.
- No output to stdout on success for mutating commands except the affected paths/ids (one per line) — scriptable.
- Color only on TTY; widths adapt to `$COLUMNS`; never emit lines longer than the terminal width in `line` format.

## 6. Configuration reference (`.strata/config.toml`)

```toml
[engine]
min_version = "0.1.0"

[paths]
knowledge = "knowledge"
scripts = "scripts"
projects = "projects"
skills = [".claude/skills"]

[knowledge]
max_body_lines = 120
max_body_bytes = 6144
max_summary = 160
extra_required = []
departure_reasons = []    # vocabulary of departs_from reasons (02 §2.4), e.g. ["contract", "legacy"]; empty accepts any non-empty reason
review_after = { fact = "180d", gotcha = "365d", howto = "180d", reference = "90d", standard = "365d", glossary = "365d", correction = "365d" }
cold_after = "180d"

[search]
default_limit = 10
module_limit = 0 # extra keyword hits per declared module (0..200), zero keeps searches local
weights = { title = 10, aliases = 8, summary = 5, tags = 4, headings = 3, body = 1 }
kind_boost = { shard = 1.0, playbook = 1.0, script = 1.0, hub = 0.6, project = 0.9, inbox = 0.8, question = 0.7 }
synonyms = ".strata/synonyms.txt"
phrase_synonyms = false   # match multi-word synonym phrases (≤4 query tokens), not single tokens only
relax_gate_df = 0         # >0: the any-term fallback only scores docs holding a term with df ≤ this fraction (all terms still scored); engages only when that limit is ≥ 50 docs; 0.01 cut p95 at 100k from 129 to 20 ms
tag_drive = false         # true: a tag filter with ≤ 100 docs drives the plan (FTS probed per tagged doc); results identical; tag-filtered p95 at 100k 208 → 42 ms
skip_counts = false       # true: skip count queries whose answer is known (relaxed total; totals below the candidate pool); results identical; 100k p95 35 → 31 ms
dense = "auto"            # "auto" (default): fuse local embedding similarity with the lexical ranking (03 §4 step 7) when the model is installed (`strata embed install`); "off": lexical only. See docs/embeddings.md
fuzzy_ranked = false      # true: when a query word has no index hit, pick typo candidates by trigram bm25 over the missing words (not the first rows by document id) and score similarity on those words only; the typo stage then runs only for a missing word; at 100k typo-id recall@1 0 → 0.79, typo-name 0.01 → 0.78
drift_check = true        # mark listed/shown shards whose cited file no longer matches a source's `hash` (03 §6.1); one stat per cited file of the hits returned; no ranking effect
scope_demote = 0.5        # default multiplier for a hit in a search scope that the request did not activate (03 §4a); > 0, ≤ 1

# Search scopes (03 §4a). None by default: no demotion. Names: [a-z0-9][a-z0-9_-]*, not local/all/none or a removed name (01 §10).
# [[search.scopes]]
# name = "tube"
# paths = ["knowledge/code/tube/**"]   # members: globs on the root-relative path, and/or
# topics = ["tube"]                    # documents with one of these topics (paths or topics required)
# exempt = ["knowledge/code/tube/overview.md"]  # globs taken back out
# terms = ["tube", "yt-dlp"]           # query words or phrases that activate the scope
# repos = ["~/code/tube"]              # working directories that activate it
# demote = 0.5                         # overrides scope_demote for this scope

[scripts]
default_runtime = "go"     # scaffold default only; choose runtimes by purpose (D-041)
catalog_split_at = 50

[projects]
stale_after = "30d"
adhoc_retention = "30d"
vcs = "local"                # local | records | all (05 §5)
max_tracked_source = "1MiB"
assumed_stale_after = "7d"
# [projects.profiles.<name>] required = […], optional = […]   (05 §9)

[gates]
stop_max_blocks = 3
edit_budget = "2s"

[hooks]
pre_edit_context = true
stop_nudge = "once"          # once | off
owner_guard = false          # refuse edits to user-stated documents and gates switched off (08 §4.2)
session_start_garden_auto = true
wire = true                  # false (init --no-hooks): never write hooks or the allowlist to .claude/settings.json

[garden]
forge = "auto"               # auto | github | forgejo
branch_prefix = "garden/"
bench_tolerance = 0.02
escalate = []                # extra task types to always escalate
auto_launch = "off"          # off | on — debt-driven headless launch at SessionStart (D-031)
model = "opus"               # gardener model (D-032); effort below
effort = "medium"            # low | medium | high | xhigh | max
agent = "strata:gardener"    # Claude Code agent for headless runs ("" = none)
lease_ttl = "30m"            # heartbeat age after which a run is considered lost
max_run = "90m"              # supervisor kills the agent after this
max_attempts = 3             # resumes before a run is marked stuck
max_open_prs = 1             # launch defers while this many garden PRs are open
launch_per_day = 1
orphan_min_age_days = 30     # D-033; applies to shards created before write_time_since (D-038)
write_time_since = ""        # YYYY-MM-DD the instance adopted write-time completeness; `strata init` sets today
superseded_grace_days = 30   # archive-superseded after this many days since updated (D-037)
aging_days = 90              # draft/deprecated older than this → question
local_merge = "off"          # off | ff — fast-forward the default branch at a remote-less finish (D-039)
source_drift = true          # plan reverify-drift when a `kind: file` source's content hash differs, or (no hash) it changed after its `at` (07 §2)
conflict_min_shared_words = 3 # resolve-conflict: content words two statements must share to be one claim (07 §2)
conflict_max_word_diff = 1   # … and at most this many words in only one of them
conflict_max_extra_words = 3 # … or one holds all the other's words plus at most this many (a qualifier)
debt_inbox_days = 3          # debt is due when any threshold is crossed (07 §9.1)
debt_tasks = 10
debt_days = 7

# [[garden.checks]]           # instance checks run when the plan is written (07 §2, D-042); repeatable
# name = "retrieval-gates"    # required, unique slug → task instance-check:check:<name>
# run = "strata bench retrieval --suite gates"   # required; `sh -c` in the instance root
# timeout = "10m"             # default 10m; a timeout fails the check
# priority = "medium"         # low | medium | high → the task's risk
# note = "what the gardener should do when it fails"

[garden.scriptify]           # which repeated bash commands become scriptify tasks (07 §2)
min_repeats = 10             # same normalized command at least this many times …
min_sessions = 3             # … in this many sessions …
min_days = 3                 # … on this many distinct days
min_length = 20              # skip commands whose typical length is below this many bytes
max_tasks = 5                # tasks per plan, ranked by sessions × repeats; 0 = none
skip = ["cd", "ls", "cat", "git", "grep", "rg", "find", "echo", "sed", "head", "tail", "go", "python3", "…"]  # programs never planned (full default: config.DefaultScriptifySkip); `strata` is always skipped

[dupes]
dense_threshold = 0.88       # embedding cosine at or above which two shards are duplicate candidates (gardener, new shard, file --new, capture); 0 = lexical rules only; needs the model and stored vectors (docs/embeddings.md)
dense_advisory = 0.75        # embedding cosine at or above which `new shard` and `file --new` list up to 5 nearest shards as "related:" to check (never blocks; negation ignored); 0 = off; must not exceed dense_threshold (know R-53)
max_dense_tasks = 10         # dense-only merge-duplicates tasks per garden plan, closest first

[telemetry]
enabled = true
retention = "30d"             # raw events kept; older days stay as counts in telemetry/rollup/

# Modules (15). None by default.
# [[modules]]
# name = "pool"
# description = "Hockey pool rules and scoring"
# path = "~/code/pool"
# paths = []                  # keep only these exported files

[export]
paths = []                    # globs under paths.knowledge other repositories may copy; empty = none
```
