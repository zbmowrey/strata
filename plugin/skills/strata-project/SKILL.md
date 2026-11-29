---
name: strata-project
description: Strata project lifecycle for multi-session work — creating a project, keeping plan.md current, logging the chronicle (tried/failed/worked/learned/decided/blocked/next/note), writing handoff.md before stopping or compaction, resuming, pausing, and closing (distilling durable lessons into shards yourself first). Use when work will span sessions, when resuming work, or before context compaction.
tags: [strata, projects]
---

# Projects: multi-session memory

Projects live in `projects/<slug>/` (local-only, gitignored): `project.md` (goal),
`plan.md`, `log.md` (append-only chronicle), `handoff.md` (where things stand).

## Start

```
strata resume                                   # what's active, each project's Next
strata project new ci-flake "Eliminate CI flakiness" --goal "50 green runs, no retries"
```

Keep `plan.md` a short checklist; edit it as the plan changes.

## Log as you go — negative knowledge matters most

```
strata project log ci-flake --tried "pytest -x --timeout 30 on the integration suite"
strata project log ci-flake --failed "raising the timeout only hides the hang"
strata project log ci-flake --learned "db_session fixture never closes its pool"
strata project log ci-flake --decided "explicit teardown instead of a longer timeout"
strata project log ci-flake --next "write find-leaked-fixtures"
```

Prefixes: tried, failed, worked, learned, decided, blocked, next, note. No slug → `_adhoc`.
Lines from one session within 30 minutes group into one dated entry. Durable lessons also
go to the knowledge base (`strata capture … --project ci-flake`), filed before you stop
like any capture (strata-capture skill).

## Handoff — before stopping, and when context is about to be compacted

`strata project handoff <slug>` rewrites `handoff.md`, pre-filling _Don't redo_ from
`failed:` lines. Then make it accurate:

```markdown
## State — what is done and verified, in 2–4 lines

## Next — numbered, concrete first steps (commands, ids)

## Open threads

## Don't redo — dead ends and why
```

A fresh session must be able to continue from `strata resume` alone.

## Lifecycle

`strata project list` (stale flagged) · `strata project show <slug>` ·
`strata project pause <slug>` / `strata project activate <slug>` ·
`strata project track <slug> <glob>` (version a project file, only on explicit request).

## Close — you distill, then close

Distilling is the session's job, not the gardener's. Before `strata project close <slug>`:

1. Read `log.md` and `handoff.md` for what will still be true next month: `learned:`,
   `decided:` and `failed:` lines (dead ends are knowledge too).
2. For each durable lesson, extend the shard that holds it, or capture it and
   `strata file <item> --into <id>` / `--new <domain>/<topic>/<id>`; fill the template and
   link it (strata-capture skill). Use `kind: session` sources pointing at `log.md`.
   Many lessons → hand them to the `strata:scribe` agent.
3. List the shard ids in `project.md`'s `shards:` (that list also links them).
4. `strata check --changed` clean, then `strata project close <slug>` (sets `done`).

The gardener's `distill-project` task is a safety net, not the plan: it is planned only
for a done project whose `shards:` list is empty or names a shard that does not exist.
