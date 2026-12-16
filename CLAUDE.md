# Strata — engine repository

This repository builds **Strata**, a drop-in operating layer for Claude Code (knowledge base, script library, project memory, quality gates, gardener, plugin).

- The design is in `docs/spec/` and is authoritative. Settled decisions: `docs/spec/13-decisions.md`.
- The build is driven by `PROMPT.md`. If asked to build, run, or continue the build, read `PROMPT.md` and follow it exactly — including its continuity rules (`projects/strata-v1/handoff.md` first after any compaction).
- Go source lives only in `engine/`. The Claude Code plugin lives in `plugin/`. Use the root `justfile` for build, install, test, and check.
- Never merge PRs, push to `main`, or tag releases without the user's explicit go-ahead.
- When the user asks you to merge a PR, run `just merge <PR>`. It updates the branch, waits for the required checks, and squash-merges with `--admin`. The admin bypass covers only the `main-review` ruleset (reviews, code owners); `main-baseline` (CI, up-to-date branch, linear history) has no bypass. For Dependabot PRs, approve first (`gh pr review <PR> --approve`), then `just merge <PR>`.

Once Strata is built (Phase 11), `strata init` adds a managed protocol block below this line; keep the content above it.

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
