# 08 — Claude Integration

How Strata reaches Claude: the `CLAUDE.md` protocol (soft, explains *why*), hooks (hard, deterministic), and the Claude Code plugin (commands, agents, skills, status line, pane, model tools).

**Verification requirement for the builder:** Claude Code's hook payloads, plugin manifest, and mod (function-hooks) API evolve. Before implementing §4–§6, confirm the current contracts — load the `plugin-authoring` skill and grep its `types/claude-code.d.ts`, and consult the Claude Code hooks documentation (the `claude-code-guide` agent can fetch it). Record what you confirmed as `reference` shards in the Strata repo's own KB. Where this spec and the current platform disagree, follow the platform and update this spec.

## 1. Division of responsibility

| Layer | Owns | Lives in | Why there |
|---|---|---|---|
| `CLAUDE.md` managed block | The protocol: what to do and why | instance repo | Travels with the repo; read every session |
| Hooks (`.claude/settings.json`) | Enforcement: gates, resume, advisories | instance repo, written by `strata init` | Anyone who clones gets enforcement, plugin or not (D-017) |
| Plugin `strata` | UX + procedures: slash commands, subagents, skills, status line, pane, model tools | engine repo `plugin/`, installed per user | Generic across repos; versioned with the engine |
| Engine `strata` | All logic | binary on PATH | One implementation; hooks and plugin are thin callers (D-016) |

The plugin never registers enforcement hooks and does not read `.claude/settings.json`: enforcement comes only from the hooks in the repo, so nothing runs twice, and a repo without them (§3, `--no-hooks`) has no enforcement at edit and stop.

## 2. The `CLAUDE.md` managed block

`strata init` inserts this block (rendered from `engine/internal/scaffold/templates/instance/claude-block.md.tmpl`; shown here for a default instance, whose paths and `[scripts] default_runtime` are substituted) between markers. `strata upgrade` replaces only the content between markers; user content outside is never touched, and the marker version changes only when the markers themselves do. The block must stay under ~80 lines: it is loaded into every session. A test keeps this copy identical to the template.

```markdown
<!-- strata:begin v1 — managed by `strata upgrade`; edit outside these markers -->
## Strata — how to work in this repository

Strata here: searchable knowledge (`knowledge/`), scripts (`scripts/`), project memory (`projects/`), blocking gates.

1. **Search before you act** (questions, unfamiliar code, debugging, ad-hoc commands):
   `strata search '<terms>'` → `strata show <id> [<id>…]` (batch ids; `<id>#<section>` for one section)
   → `show --links 1` → code/web. `strata context <path>`: knowledge for a file. Climb only as far
   as needed. If scope matters (average vs peak, staging vs prod), check the other scope and label
   each value. Give only the current note, never a superseded one.
2. **Scripts before improvisation:** repeatable, deterministic work → `strata search '<need> kind:script'`,
   `strata run <id> -- <args>`. Fits: run. Additive change: extend with tests. Risky change: new
   script reusing `scripts/lib/`. Nothing fits and it recurs: `strata new script`. Runtime by
   purpose (Rust latency, Python analysis, Go fast dev/concurrency; outside Go set
   `runtime_justification`). Strict typing; gates decide quality; simple beats a dependency.
3. **Capture and file** non-obvious, reusable lessons (gotcha, decision + reason, how it works,
   user correction → `--type correction`): `strata capture "<what, why, evidence>" [--type …] [--project <slug>]`.
   Not what code or git says; never secrets. Before stopping, file each:
   `strata file <item> --into <id> | --new <domain>/<topic>/<id> | --defer "<why>" | --drop "<why>"`.
   Fill every `<!-- fill: … -->` marker and link the new shard. Duplicates: extend, or `--distinct-from <id>`.
4. **Correct the record:** fix a wrong shard in place (claim, `sources`, `updated`/`verified_at`).
   Never overwrite `trust: user-stated`: `strata questions ask "<q>" --blocking <id>` and tell the user.
   Precedence user-stated > verified > observed > inferred; only user-stated/verified `decision`
   and `standard` shards bind. Can't fix now: `strata flag <id> unclear|contradicts|stale "<why>"`.
5. **Gates are law:** fix root causes; suppress only with a rule id and reason; never weaken config.
   `strata check --changed`, `strata gates explain <gate>/<rule>`.
6. **Projects** for multi-session work: `strata project new <slug>`, keep `plan.md` current, log
   (`strata project log <slug> --tried "…"`), update `handoff.md` before stopping or compaction;
   `strata resume` shows state.
7. **Leave it better:** never hand-edit generated files (hubs, catalogs, managed blocks); stop and
   commit block until your knowledge is filed, linked and filled. `/garden` (retire, re-verify,
   reconcile, promote) opens a PR.
<!-- strata:end -->
```

**Pending with the project record family** ([05](05-projects.md) §3, §7, not yet implemented): §6 becomes "Projects hold epic-sized work". A feature, bug-fixing session, audit, research question or initiative is a project: `strata project new <slug> --type <profile>`. Record the request verbatim in `request.md`; draft requirements for approval; give every user call, assumption and key (architectural or pivotal) decision a D-n (`strata project decide`), and surface key decisions you made for ratification. Keep `plan.md` current; log tried/failed/learned/decided steps; update `handoff.md` before stopping or compaction. Status lives only in `project.md`.

## 3. Hook wiring (written by `strata init` into `.claude/settings.json`)

`strata init` merges these into the repo's `.claude/settings.json`, preserving all other keys; entries it owns are identified by a command starting with `strata hook`. Commands call `strata` from PATH; there is no fallback, so without the binary on PATH the hooks do not run.

`strata init --no-hooks` writes neither these hooks nor the allowlist (§7) and stores the choice in the new `.strata/config.toml` as `[hooks] wire = false`. `strata init`, `strata upgrade`, `strata doctor --fix` and the gardener honour it; only an explicit `strata perms sync` still writes the allowlist. An existing `config.toml` is user-owned: `init --no-hooks` then applies to that run only and warns which key to set. To opt back in, set `wire = true` and run `strata upgrade`. Hooks already in `settings.json` are not removed.

| Event | Matcher | Command | Blocking? | Timeout |
|---|---|---|---|---|
| `SessionStart` | (all sources) | `strata hook session-start` | no | 10 s |
| `PreToolUse` | `Edit\|Write\|MultiEdit\|NotebookEdit` | `strata hook pre-edit` | only for generated-file / private-tier / owner guards | 5 s |
| `PostToolUse` | `Edit\|Write\|MultiEdit\|NotebookEdit` | `strata hook post-edit` | **yes** (code-quality + structural lint) | 30 s |
| `PreToolUse` | `Bash` | `strata hook pre-bash` | only with `owner_guard` (it also snapshots the changed files for attribution) | 5 s |
| `PostToolUse` | `Bash` | `strata hook post-bash` | no (telemetry and attribution) | 5 s |
| `Stop` | — | `strata hook stop` | **yes** (bounded; [06](06-gates.md) §2.1) + one optional knowledge nudge | 120 s |
| `SubagentStop` | — | `strata hook stop --subagent` | yes (same bound) | 120 s |
| `PreCompact` | — | `strata hook pre-compact` | no (advisory) | 5 s |

No `UserPromptSubmit` hook is installed (no auto-injection; D-006).

## 4. Hook behaviors

All hook adapters: read JSON from stdin (fields such as `session_id`, `cwd`, `hook_event_name`, `tool_name`, `tool_input`, `tool_response`, `stop_hook_active` — verify current names); never crash (any internal error → exit 0 with a one-line stderr warning, except where blocking is the intended outcome); write a `hook` telemetry event with duration; keep per-session state in `.strata/session/<session_id>.json`. That state holds the session's **own-work set** (`knowledge`: the knowledge markdown paths it wrote, generated hubs excluded), which scopes the write-time rules at `stop` ([06](06-gates.md) §2.2, [14](14-write-time-knowledge.md) §2).

### 4.1 `session-start`
Create the session's state (`started`), so that from here on the state is the authoritative own-work record (an empty set means the session wrote no knowledge); refresh the index; run `garden --auto` if enabled; take the garden decision ([07](07-gardener.md) §9.5: report a live run, resume a lost one, or launch on due debt when `[garden] auto_launch = "on"`; launching forks and never waits); then print (stdout → added to context), ≤ 25 lines:
```
strata ▸ 1,204 shards · 37 scripts · 9 playbooks · index fresh (12 ms)
Active projects:
  ci-flake — Next: 1. write find-leaked-fixtures (strata new script testing/find-leaked-fixtures)
Inbox 3 · Open questions 1 (strata questions list) · Stale 4 · Garden PR #41 awaiting review
garden ▸ launched (opus, inbox oldest 6d) — strata garden status
⚠ doctor: semgrep 1.80 < pinned 1.95 (strata doctor)
```

### 4.2 `pre-edit`
1. **Guards (blocking, exit 2):** the target is a generated file (header marker or known path) → "generated by strata; edit <source> and run <cmd>"; the target is under `knowledge/_private/` while the session is a gardener run → refuse.
2. **Owner guard (blocking, `[hooks] owner_guard = true`; off by default, D-045):** refuses an edit to a knowledge document with `trust: user-stated`; an edit to `.strata/gates.toml` after which a gate is removed, disabled, advisory, out of a stage or no longer blocking on a timeout (`timeout_blocks`), or the file no longer parses; and an edit to `.strata/config.toml` that turns the guard off. Each is allowed while a question the owner answered with leave names the file, by id or path ([02](02-knowledge.md) §8.2). A question file that carries an owner's answer may not be written or changed at all. **Limit:** a gate narrowed by `applies_to` or `exclude`, or given another `cmd`, is not refused.
3. **Advisory (non-blocking, configurable `[hooks] pre_edit_context = true`):** the first time in a session a given path is edited, if `strata context <path>` has hits, emit ≤ 3 lines (`ℹ strata: 2 shards apply to this file: pytest-fixture-teardown — …`). Never repeated for the same path in a session. This is the only automatic retrieval Strata performs, and it is cheap, narrow, and switchable (D-006).

### 4.3 `post-edit`
Run `edit`-stage gates on the touched file(s) ([06](06-gates.md) §2): fix-mode gates first, then checks. Blocking findings → exit 2 with the formatted findings on stderr (Claude receives them and must fix). Clean → exit 0 silently. Markdown in `knowledge/` → `strata lint` on that file (schema, size, links) is part of this stage; completeness never blocks an edit (`shard/placeholder` is a warning here, D-034). A knowledge markdown path outside `_hubs/` joins the own-work set.

### 4.4 `pre-bash` and `post-bash`
`pre-bash` fingerprints (size and mtime) every file the stop stage would check (`git status`: changed from HEAD or untracked, not ignored; no optional locks) and leaves the snapshot in `.strata/session/<id>.bash/<tool_use_id>.json`. Outside a git work tree, or without a session id, it takes no snapshot. Silent.

With `[hooks] owner_guard = true` it first refuses (exit 2) a command that visibly writes a generated file, or a file the owner guard of §4.2 protects, and one that runs `strata questions answer --owner`. It reads the command text: output redirects, `tee`, `sed -i`, `perl -i`, `cp`, `mv`, `rm`, `dd` and the like, following `cd` and globs. A Bash write to `gates.toml` or `config.toml` is refused whatever it changes, because its result cannot be checked; the Edit tool is the way. **Limit:** a script that opens the file itself, a loop variable, `xargs`, `find -exec`, brace expansion, a `git checkout`, a recursive delete of a directory or a forged environment is not seen, and strata's own commands (`strata archive`, `strata mv`) are not refused. The guard stops a mistake, not a determined forgery.

`post-bash` compares a fresh snapshot with it and **claims** each file whose fingerprint changed (new files included) in the session's state (`files`: path → fingerprint after the change, `via: bash`), except a file whose fingerprint equals another session's `via: edit` claim (that session's Edit wrote it while the command ran). It also records a `bash` telemetry event (program name + normalized hash only; [01](01-architecture.md) §8). Also records `strata run`/`strata search` usage counts for protocol evals. After `strata new|capture|file|mv|supersede|archive`, the knowledge markdown paths the command printed on stdout (one per line, the mutating-command contract; hubs excluded) join the own-work set. Silent. `post-edit` claims the edited file the same way (`via: edit`), after its gates ran.

### 4.5 `stop`
1. If the own-work set holds a path that can change a hub (knowledge markdown outside `_hubs/`, `_inbox/`, `_questions/`, `_private/`), regenerate the hubs ([14](14-write-time-knowledge.md) §5; a failure is reported on stderr and the gates still run).
2. Run `stop`-stage gates on changed files (cached results reused), with the own-work set as `strata-lint`'s scope ([06](06-gates.md) §2.2). Blocking findings → block with findings (bounded by the loop guard). Blocking findings in files another session changed last are not this session's: they never block it and are shown after the report, or alone as a `systemMessage` on a clean stop ([06](06-gates.md) §2.3).
3. **Knowledge nudge** (`[hooks] stop_nudge = "once"|"off"`, default `once`): if gates are clean and this session made code changes or had gate failures or a `correction`-like event, *and* no `capture`/`project log` occurred this session, block **once** with: "Knowledge checkpoint: capture anything non-obvious you learned and file it (strata capture …, then strata file …), and update the project handoff if this is multi-session work — or reply that there is nothing to capture." Never fires twice per session. This is the soft side of D-008: one nudge, trivially satisfiable.

### 4.6 `pre-compact`
Print a reminder (advisory) to update `handoff.md` for active projects; include the last 5 `log.md` entry headlines so the post-compaction context retains the thread.

## 5. The plugin (`plugin/`)

The plugin is a Claude Code mod (function-hooks module in TypeScript) plus markdown assets. It is a thin client: every operation runs `strata … --format json` via `$.process.run` and renders the result.

### 5.1 Manifest and marketplace

- `plugin/.claude-plugin/plugin.json`: `{ "name": "strata", "version": <engine version>, "description": "…", "types": "./types/index.d.ts" }`.
- `plugin/hooks/hooks.json`: `{ "modules": ["./register.ts"] }`.
- Repo root `.claude-plugin/marketplace.json` lists `strata` with `source: "./plugin"`.
- Install: `/plugin marketplace add zbmowrey/strata` then `/plugin install strata@strata`.
- Version of plugin and engine move together; the plugin checks `strata version --format json` at `session.start` and shows a status warning on mismatch.

### 5.2 Slash commands

| Command | Behavior |
|---|---|
| `/garden [--plan-only]` | Runs the gardener judgment phase ([07](07-gardener.md) §3): plan → worktree → `strata:gardener` agent → PR. `--plan-only` prints the plan. |
| `/capture <text>` | `strata capture` with the current project; confirms the inbox id and prints the related shards and the filing reminder. |
| `/file <inbox-item> --into <id> \| --new <domain>/<topic>/<id> \| --defer "<reason>" \| --drop "<reason>" [flags]` | `strata file` (exactly one outcome; other flags pass through to the engine). A refused create (likely duplicate, exit 2) adds how to proceed: extend the shard (`--into`) or `--distinct-from` after review. |
| `/promote <id>` | Asks the gardener agent to evaluate promoting a specific shard down the ladder now (a maintenance decision; it changes nothing). |
| `/bench [retrieval\|protocol]` | Runs the bench; renders metrics vs. baseline. |
| `/strata resume [slug]` | Prints `strata resume`. (Not `/resume`: that name is a Claude Code built-in and registering it is refused.) |
| `/project <new\|list\|close\|handoff> …` | Project lifecycle shortcuts. |
| `/strata` | Opens the Strata pane (§5.4); `/strata doctor` runs doctor; `/strata resume` as above. |

### 5.3 Status line

`$.ui.status(...)`, updated at `session.start`, after each `strata` invocation the plugin observes, and after hook-relevant tool calls: `⛬ 1,204 · inbox 3 · ? 1 · gates ✓` (gates ✗N when the last edit/stop gate run had blocking findings; `garden running since HH:MM` while a run holds a live lease; `garden lost (strata garden resume)` when a run lost its lease; `garden due` when debt is due and there is no run). Open garden PRs, task counts and runs past `max_attempts` are not shown.

### 5.4 Pane

`/strata` opens a pane (`$.ui.open` + `ui.render`): sections for Active projects (with handoff Next), Inbox, Open questions (with links to files), Last gate run (findings), Garden (last run, open PR, plan size), Bench (MRR trend). Read-only plus buttons: "Run /garden", "Refresh". State in `$.state` declared in `types/index.d.ts`.

### 5.5 Model tools (optional, default on)

Register `strata_search` and `strata_show` via `$.tool.register` as typed tools (structured input: query + filters; ids array + options), returning the engine's JSON rendered compactly. Benefits: no Bash permission prompts, schema-validated arguments, easy telemetry. The CLI remains canonical; the protocol text works with either.

| Tool | Input | Engine call | Result |
|---|---|---|---|
| `strata_search` | `query` (required), `filters: string[]`, `limit` (1–50, default 10), `also: string[]` (at most 4), `scope` (a scope name, a comma list, or `all`) | `strata search '<query> <filters…>' --limit N [--also <wording>]… [--scope <scope>] --format json` | one line per hit: `id [kind/type]<markers> — summary`, then `(n of total; strata_show <ids> to read)` when there are more, then one `⚠ strata: <text>` line per warning the engine printed |
| `strata_show` | `ids: string[]` (required; an id may be `id#section`), `links` (0–2), `mode` (`full`\|`brief`\|`meta`\|`body`), `budget` (tokens) | `strata show <ids…> [--links N] [--budget N] [--brief\|--meta\|--body]` | the engine's markdown |

- `also` is the CLI's repeated `--also` ([09](09-cli.md)): other wordings of the same question, merged round-robin after the query. The tool description tells the model when to use it: when the question's words probably differ from the notes', pass 2–3 rewrites in the notes' likely vocabulary (measured on paraphrased questions: nDCG 0.20 → 0.54), and one focused question needs `limit` 5. Blank wordings are dropped and the list is cut to four before the call (the engine refuses both).
- The hit line carries every state marker of the CLI's line output, from the JSON fields `status`, `expired`/`expires`, `proposed` and `stale`, in this order: ` (superseded)` \| ` (deprecated)` \| ` (archived)`, ` (expired <date>)`, ` [proposed]`, ` ⚠ stale`, ` ⚠ drifted`. A hit with `departures` is followed by a continuation line `  ↳ departed by: <src1>, <src2> +N`, as in the CLI. Example: `old-deploy-flow [shard/howto] (superseded) ⚠ stale — Deploy with the legacy script`. The score is left out (token cost). The search JSON has no replacement id for a superseded shard; `strata_show` gives it (`superseded_by`).
- `strata_show` passes ids to the engine unchanged, so `id#section` shows one section of a long shard (the engine tries the whole string as an id or alias first, then splits at the last `#`).

### 5.6 Subagents (`plugin/agents/*.md`, namespaced `strata:<name>`)

| Agent | Purpose | Tools | Notes |
|---|---|---|---|
| `gardener` | Executes garden plans under the autonomy matrix | all | Loads `strata-garden` skill; never merges; escalates per [07](07-gardener.md) §5.3; frontmatter pins `model: opus` (D-032) rather than `inherit`; headless runs pass `[garden] model`/`effort` explicitly ([07](07-gardener.md) §9.4) |
| `scout` | KB-first read-only research: answers a question using search → show → code, returns ids + conclusion | read-only + Bash(strata search/show/context) | Terse returns with shard ids, not dumps |
| `scribe` | Turns raw findings, inbox items and chronicles into finished shards (template filled, sourced, linked, not a duplicate) and files each item with `strata file` | Read, Write, Edit, Bash(strata …) | Used by sessions for bulk filing and project distillation before close ([14](14-write-time-knowledge.md) §7), and by the gardener |
| `scriptsmith` | Writes or extends scripts per [04](04-scriptorium.md) §9 | all | Must leave all gates green |
| `verifier` | Runs gates/tests/bench and reviews a change against standards shards | read-only + Bash(strata check, tests) | Returns pass/fail + findings |

### 5.7 Skills (`plugin/skills/*/SKILL.md`)

`strata-capture` (what to capture, then the write-time recipe: file each capture with `strata file`, fill the type's template, link the new shard, handle likely duplicates, defer or drop; shard anatomy; good and bad examples) · `strata-scriptsmith` (the script creation protocol) · `strata-garden` (the gardener's operating manual: the maintenance pass, task handling per type, lapse reporting, autonomy matrix, commit/PR conventions, scheduling `/garden`) · `strata-project` (project lifecycle, chronicle and handoff discipline; at close the session distills durable lessons itself) · `strata-search` (retrieval ladder, query language, batching). Plugin skills are not indexed: only the repo's own skills, in the folders of `[paths] skills` (default `.claude/skills`), are indexed as playbooks.

### 5.8 Implementation notes (v0.1)

- Status line comes from `strata status --session <id> --format json` (session id from `$.session.id()`); the garden states are those of §5.3. Refreshed at session start, after main-loop Edit/Write, after Bash calls running `strata`, and when a garden run ends.
- `/garden` runs `strata garden start`, then `$.agent.spawn({ subagentType: 'strata:gardener', cwd: <worktree>, prompt })`; a `turn.complete` hook for that agent writes its final answer (the digest) to `<worktree>/.strata/garden/digest.md` and runs `strata garden finish --body-file …`. If the spawn is refused, the command prints instructions for the main agent. `/garden finish` and `/garden abort` are manual fallbacks.
- `/capture` files into the single active project (else `_adhoc`); `/file` is a thin caller of `strata file` (D-016) and validates only that one outcome flag is given; `strata_show` returns the engine's markdown; `/promote` spawns `strata:gardener` in evaluate-only mode; the pane's Bench section shows a hint until bench data exists.
- Agent frontmatter `tools` takes tool names only, so per-command Bash limits (scout, verifier) are stated in the agent prompt.
- The mod API types are vendored at `plugin/vendor/claude-code.d.ts` so `tsc` runs without the engine; `no-misused-promises` runs with `checksVoidReturn: false` (that check took minutes per file on `on(...)` registrations).

## 6. Plugin quality bar

TypeScript strict profile ([06](06-gates.md) §4.3); `claude plugin validate plugin/` clean; `tsc -p plugin` clean; `claude plugin test plugin/` covering: status text formatting, command → CLI argv mapping, JSON error handling (engine missing, engine error, version mismatch), pane rendering on `terminal` and `desktop` surfaces.

## 7. Permissions (`strata perms sync`)

Not generated when `[hooks] wire = false` (§3), except by this command. Generates a managed set of `permissions.allow` entries in `.claude/settings.json` (identified by a marker list in `.strata/perms.lock` so only Strata-owned entries are rewritten):

- Always: `Bash(strata search:*)`, `Bash(strata show:*)`, `Bash(strata context:*)`, `Bash(strata related:*)`, `Bash(strata map:*)`, `Bash(strata capture:*)`, `Bash(strata check:*)`, `Bash(strata lint:*)`, `Bash(strata resume:*)`, `Bash(strata project:*)`, `Bash(strata questions list:*)`, `Bash(strata file:*)`, `Bash(strata new shard:*)`, `Bash(strata flag:*)`.
- `strata file` (every outcome: `--into`, `--new`, `--defer`, `--drop`) and `strata new shard` (all its flags) are the write-time filing step that stop and commit require ([14](14-write-time-knowledge.md) §3); they write only under `knowledge/` and are always allowed (owner decision, 2026-11-28; 14 §10 note 23). Other `strata new` kinds (`script`, `playbook`) are not.
- Per script with `side_effect` `read-only` or `writes-local`: `Bash(strata run <id>:*)`.
- Never: `network` or `destructive` scripts, `strata garden` (runs via `/garden` with its own flow), `strata gates baseline --accept`.
