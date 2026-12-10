---
name: strata-search
description: How to retrieve from Strata efficiently — the retrieval ladder (search → show → links → code), the query language and filters, batching ids into one show, context for files, and finding scripts and past project work. Use before answering questions about this codebase, editing an unfamiliar area, debugging, or running an ad-hoc command.
tags: [strata, search]
---

# Searching Strata

## Ladder — stop at the first rung that answers

1. `strata search '<terms>'` — ranked one-line hits (shards, scripts, playbooks, projects).
2. `strata show <id> <id> …` — **one** call with every id you need, in order.
   `strata show <id>#<section>` · `--brief` (title, summary, first paragraph) ·
   `--budget 1500` (cap tokens) · `--meta` (frontmatter only).
3. `strata show <id> --links 1` or `strata related <id>` — the neighborhood.
4. `strata context <path>…` — knowledge and scripts whose `applies_to` matches files.
5. Code and the web — then capture what you learned, and file it before you stop
   (strata-capture skill).

`strata map [domain] --depth 3` shows the shape of the knowledge base.

## Query language

Whitespace = AND · `OR` (uppercase) · `"exact phrase"` · `-term` excludes · `term*` prefix.

| Filter                                        | Example                                                      |
| --------------------------------------------- | ------------------------------------------------------------ |
| `kind:`                                       | `kind:script`, `kind:project`, `kind:playbook` (repeat = OR) |
| `type:`                                       | `type:gotcha`, `type:decision`, `type:standard`              |
| `tag:` / `-tag:`                              | `tag:pytest -tag:legacy`                                     |
| `domain:` / `topic:`                          | `domain:testing`                                             |
| `status:` / `trust:`                          | `status:any`, `trust:>=verified`                             |
| `side:` / `runtime:`                          | `side:read-only`, `side:<=writes-local`, `runtime:go`        |
| `updated:` `created:` `verified:`             | `updated:>30d`, `updated:2026-01-01..2026-06-30`             |
| `stale:` / `path:` / `project:` / `meta.<k>:` | `stale:true`, `path:knowledge/infra/**`                      |

Every filter has a flag (`--kind`, `--tag`, …); `--explain` shows scoring; `--limit N`.

**Different words than the notes?** Keep the question as written and add 1–2 rewrites in the
notes' likely vocabulary (tool names, technical terms, config keys) in the same call:
`strata search 'how do I stop the box sleeping' --also 'macos pmset sleep disable'`. Hits
interleave round-robin; the question as written always ranks first.

The model tools take the same options: `strata_search` has `also` (a list of up to 4
rewrites) and `limit` (5 is enough for one focused question); `strata_show` takes
`id#section` ids and `budget`. A hit line marks state: `(superseded)`, `(deprecated)`,
`(archived)`, `(expired <date>)`, `[proposed]`, `⚠ stale`, `⚠ drifted`. Prefer current hits.

**Departures.** A `↳ departed by: <a>, <b> +N` line under a hit, or a
`## Departures (derived: shards that break this on purpose)` section at the end of a shown
shard (`departures: N (…)` with `--meta`/`--brief`), means those specific shards break this
general one on purpose (`departs_from` in their frontmatter: a repo contract, a legacy
constraint). The section is derived by the engine, not written in the file; each line says why
and which part does not hold. When you work in a departing shard's context (its repo, app or
component), read that shard first and follow it where the two disagree; elsewhere the general
shard holds.

**Scoped notes.** An instance can declare search scopes (`[[search.scopes]]`): notes about one
app or client that rank lower unless the search is about it. Name the app in the query, run the
search from its repo, or pass `--scope <name>` to lift the demotion (`--scope all` lifts every
scope). A last line `scope <name> demoted N hits: …` means that scope's notes would have
ranked near the top: rerun with `--scope <name>` if you meant it.

## Recipes

```
strata search 'connection leak OR hang type:gotcha'          # known traps
strata search 'deploy config kind:script side:read-only'     # a script for the job
strata search 'flaky retries kind:project'                   # did we try this before?
strata show pytest-fixture-teardown postgres-connection-pool --brief
strata context tests/conftest.py app/db.py
```

No results → loosen (drop filters, synonyms, `term*`), then fall back to code. If the
answer came from outside the knowledge base, `strata capture` it and file it
(`strata file <item> --into <id>` when a hit above should hold it, else `--new`). Prefer
scripts over improvising: `strata run <id> -- <args>`.
