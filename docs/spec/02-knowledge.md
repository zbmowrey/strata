# 02 — Knowledge

The knowledge arm is Strata's semantic memory: atomic, linked, searchable markdown files ("shards") under `knowledge/`.

## 1. Shards

A shard is **one idea**: one fact, one gotcha, one decision, one standard, one procedure. If a shard needs a second H2 section that could stand on its own, it is two shards.

- Path: `knowledge/<domain>/<topic>/<id>.md`. `domain` and `topic` are **derived from the path**, never stored in frontmatter (no drift). One level of `topic` is required; deeper nesting is allowed but discouraged.
- **Filename stem is the id.** Ids are globally unique across `knowledge/` (lint-enforced). This is what makes `[[id]]` resolve identically in Strata and in Obsidian.
- Id format: lowercase kebab-case, `^[a-z0-9]+(-[a-z0-9]+)*$`, 3–64 chars, descriptive (`pytest-fixture-teardown`, not `note-17`).
- Moving a shard between folders never changes its id. Renaming an id uses `strata mv <old> <new>`, which rewrites every inbound link and every frontmatter key that holds shard ids (`departs_from` entries included, §2.4), rewrites each `sources` entry whose `ref` is exactly the renamed file's path (its hash and date stay), and adds `<old>` to `aliases`. It does not touch a `ref` that holds more than that path (a line, an anchor, an annotation, a revision) or the arguments of a `verify` script: a script that takes a shard id should also accept an alias.

## 2. Frontmatter schema

```yaml
---
id: pytest-fixture-teardown           # required; == filename stem
title: DB fixtures need explicit teardown   # required; ≤ 80 chars
summary: Session-scoped DB fixtures leak connections unless torn down; tests then hang at exit.  # required; one line, ≤ 160 chars; shown in search results
type: gotcha                           # required; see §3
tags: [testing, pytest, database]      # required (≥ 1); Obsidian-native
aliases: [fixture-leak, hanging-tests] # optional; Obsidian-native; searched with high weight
status: active                         # required; draft|active|superseded|deprecated|archived
trust: observed                        # required; user-stated|verified|observed|inferred (see 11)
created: 2026-11-07                    # required; ISO date
updated: 2026-11-07                    # required; ISO date; bumped on every content change
sources:                               # required for trust ≥ observed; see §2.1
  - { kind: session, ref: "projects/ci-flake/log.md#2026-11-07", at: 2026-11-07 }
verified_at: 2026-11-07                # optional; last time the claim was confirmed true
review_after: 180d                     # optional; duration; defaults by type (§7)
expires: 2027-03-31                    # optional; YYYY-MM-DD after which the claim no longer holds (§7); not a re-check date
verify: { script: check-fixture-teardown, args: ["--all"] }  # optional; script that re-verifies the claim
applies_to: ["tests/**/conftest.py"]   # optional; globs of code this shard is about (drives `strata context` and the pre-edit advisory); ~/ globs name code in another repository; a `decision` without it draws a lint warning, and `applies_to: []` records that it governs no path
scripts: [find-leaked-fixtures]        # optional; scripts that implement/enforce this
gates: [semgrep:fixture-teardown]      # optional; gates that enforce this
supersedes: [old-fixture-advice]       # optional
compatible_with: [fixture-scope-advice] # optional; shards reviewed side by side with this one and found not to contradict it (suppresses resolve-conflict for the pair)
distinct_from: [fixture-teardown-order] # optional; shards reviewed side by side with this one and found not to duplicate it (suppresses dup/candidate and merge-duplicates for the pair)
link_declined: [fixture-naming]        # optional; shards read side by side with this one and found to need no link (hides the pair from `strata related --suggest`, nothing else; 03 §6.3)
departs_from:                          # optional; general shards this one breaks on purpose (§2.4)
  db-fixture-scope-default: { reason: contract, what: "fixtures here are module-scoped; the session rule does not hold" }
superseded_by: null                    # set when status=superseded
occurrences: 2                         # optional; gotcha/correction recurrence count — promotion signal
sensitive: false                       # optional; true only valid under knowledge/_private/
---
```

### 2.1 Sources

`kind` ∈ `user` (the human said so; `ref` = short quote or context), `url`, `file` (repo path + optional line/anchor), `commit` (sha), `session` (project log anchor), `script` (script id + invocation that verified it), `doc` (external doc title/version). `at` is the date observed. Sources are what make correction possible: a shard without a source can't be re-verified.

A `file` ref takes one of three forms that are read from disk: a path relative to the instance root (`engine/internal/x.go`); an absolute path or one starting `~/` (`~/code/nas/CLAUDE.md`); or `<dir> <rev>:<path>`, the path as of a git revision in the repository at `<dir>` (`~/code/k8s origin/main:docs/nas.md`), for a branch the working tree does not hold. Cite the working-tree path rather than a commit: a commit sha as the rev (`<dir> <sha>:<path>`, or the legacy `<dir>@<sha>:<path>`) is ignored and `<dir>/<path>` is read, because a pinned commit never changes and so cannot show drift. `<path>@<sha>` (a path inside a git checkout pinned to a commit, with no colon: `~/code/tube/docs/a.md@f509f54`) is read the same way: when the suffix after the last `@` is 7 to 40 lowercase hex digits, the path before it lies inside a git work tree (it or a parent directory holds `.git`) and no file is literally named so, the sha is dropped and the working-tree path is read; otherwise the whole text stays a path. A fourth form is not read at all: `<name>@<semver>:<path>` (`laravel-rust@0.1.4:src/foo.rs`), a file in a published package version, where `<name>` holds no path separator and the version is `MAJOR.MINOR.PATCH` with an optional pre-release or build suffix. A published version never changes, so such a source cannot drift: it takes no `hash`, is never reported missing and is never planned for re-verification; the engine does not look the package up in any registry. If a directory named `<name>@<semver>` exists in the instance root, the ref is a path inside it as usual. A trailing ` (…)` annotation, a `#anchor` and a `:N` / `:N-M` line suffix may follow and are ignored when the file is resolved. The anchor may be a heading as written, with spaces, colons and brackets (`docs/a.md#Userland: busybox (boot scripts)`): everything after the first `#` belongs to it when the text before holds no space or `://` and either has a file extension or names an existing file. Before a bare number (`next.js#12 merged`, an issue or pull request) the file must exist, and `<dir> <rev>:<path>` wins when a directory of that name, `#` included, exists. A plain path that itself holds a space (`~/Library/Application Support/x/run.sh`, with or without `@<sha>`) is read only when a file of that name exists; otherwise it counts as free text, so such a file is not reported when it is deleted. In `<dir> <rev>:<path>` neither part may hold a space. A ref may also name several files with a glob or a brace list, in any of the forms read from disk: `~/code/k8s/infra/*/values.yaml`, `~/code/k8s origin/main:infra/{tube,shelf}/tls.yaml`, `~/code/{tube,shelf}/CLAUDE.md`. Brace lists expand first, nested ones included, as in a shell (`{a}` and `${X}` are not lists); `*` matches within one path segment and `**` across segments, in the path only, and `[` and `?` are ordinary characters. In a git work tree, and at a rev, a glob matches tracked files, and files on disk only when no tracked file matches (in a linked worktree also the main work tree's untracked files); outside git it matches files on disk. A search on disk reads at most 2000 directories, skips `.git` and `node_modules`, and follows no link to a directory when the glob has `**`. A link to a directory, a submodule and a file deleted but not committed are left out of the set. The files are checked as one set, of at most 64: more than that says too little about which file backs the claim. Cite one file per source where you can, since any change in the set flags the shard. Refs that hold a placeholder (`<`) or free text, a glob that matches nothing and never did in git history or matches only directories, and a set that is too large are allowed but cannot be checked. A `file` source may carry `hash`: the content hash of the cited file when the source was recorded or last verified, written as `xxh3:` plus 16 lowercase hex digits (XXH3-64 of the file's raw bytes, except that for a markdown file (`.md`, `.markdown`, `.mdx`) that opens with a YAML frontmatter block it covers only the body after the block, since tooling rewrites frontmatter (key order, `verified_at`, stamped hashes) without changing a claim; it detects change and is not a security digest). For a glob or brace list it is the XXH3-64 of one line per file, sorted by name: the file's own source hash, two spaces, and its name as the ref spells it (relative to the instance root for a relative ref, else with `~/` for home), so it is the same in every work tree; so a changed, added, removed or renamed file changes it. A hash recorded before v0.1.42 covers a markdown file's raw bytes and still matches while the file is unchanged; a re-stamp records the body hash. `strata lint` rejects a malformed `hash` and a `hash` on any other kind (`type`). Nobody writes it by hand: **`strata sources stamp <id>…`** records it for each `file` source of the given shards that resolves to an existing file, or to a set of them (for `<dir> <rev>:<path>`, the blob at that rev) and sets that source's `at` to today (`--keep-dates` leaves `at`; `--missing-only` leaves sources that already have a hash). Sources it cannot hash are skipped and counted by reason: `not-file` (another kind), `unresolvable` (placeholder, free text, a glob that matches nothing), `too-many` (a glob or brace list of more than 64 files, or a disk search of more than 2000 directories), `missing` (for a brace list, any file it lists), `directory`, `unreadable` (read or git failure, unknown rev), `versioned` (a file in a published package version). `--source <ref>` (repeatable; with ids, not `--all`) stamps only the sources whose `ref` is exactly that text and leaves the shards' other sources, their `hash` and `at` included, as they are; a ref that none of the given shards cites is a usage error (exit 4) and nothing is written. It edits only those sources' `hash` and `at`, keeping every other byte of the file when the list is in block style (a flow-style `sources: [...]` list, or items with comments, are re-rendered as a block list of flow maps); it does not touch `updated` or `verified_at`, which record that someone re-read the shard. `--all` stamps every live shard, for adopting hashes, and skips (`drifted`) any source whose own evidence says the file already changed (its hash differs, or it has no hash and the file changed after `at`), so a bulk run cannot bless a stale shard.

Drift is judged per source. With a `hash`, the source has drifted when the file's current content hash differs: exact, so a change on the `at` day counts and a touch or an identical rewrite does not. Without one, the gardener compares the file's last change (git commit date, else mtime) with `at`, at day precision. For a glob or brace list without a hash the date rule applies to each file it names, and a file that a commit removed from a glob after `at` counts too. Either way it plans `reverify-drift` when the file changed or is gone ([07](07-gardener.md) §2), and `strata search` / `strata show` mark a shard with a drifted hashed source `(drifted)` ([03](03-search.md) §6.1). So **after you verify a shard against a file, run `strata sources stamp <id>`** (or, without hashes, bump the source's `at`), as you bump `verified_at`; a source left at its first observation makes every later edit to the file look like drift.

### 2.2 Validation

`strata lint` validates every shard against the schema (compiled into the engine; instance-level extra required fields allowed via `[knowledge] extra_required`). Errors are blocking at the edit stage for the touched file and at commit/CI for all files. Unknown frontmatter keys are a warning (allows user extensions; Obsidian adds its own keys). `departs_from` has its own rules (§2.4).

Beyond the schema, the **write-time completeness rules** (D-034) check that knowledge is finished: `link/orphan` (a live public shard needs an inbound link: a wikilink from a non-hub shard, a playbook or a project file, or its id in the `shards:` list of a playbook, a project.md or a script manifest; the only live public shard is exempt, since nothing exists to link to it), `shard/placeholder` (no `TODO` skeleton or `<!-- fill: … -->` marker left in title, summary or body), `inbox/unfiled` (§8.1), `hubs/stale` (§6), `dup/candidate` (a shard whose title or body likely duplicates another live shard, unless `distinct_from` records the review) and `tag/new` (a tag no other shard or playbook uses, unless `.strata/vocabulary.txt` lists it; a warning). They never block an edit; they block the session's own work at `stop` and staged files at `commit`, and advise for legacy gaps. Severity per stage: [06](06-gates.md) §2.2.

**Shared aliases** (`alias/shared`, a warning at every stage, never blocking). An alias should name
one document. When several shards, hubs, questions, scripts or playbooks declare the same alias
(compared by `schema.AliasKey`: lowercased, surrounding whitespace dropped, the key the index stores
aliases by; inner whitespace is kept), the index still resolves it by a fixed rule (`alias_owner`,
[03](03-search.md) §3: a document whose id it is, else the best kind, then the lowest id), so
`strata show <alias>`, the exact-match short-circuit and links reach one document and never the
others. `strata lint` reports the alias on every declarer, naming the other declarers and the
document it resolves to:
`alias "deploy" is also declared by "beta" (knowledge/x/beta.md); it resolves to "alpha" (best kind, then lowest id)`.
Keep the alias only on the one document the phrase names. Inbox items and project files are not
checked. The rule is advisory because existing instances hold such aliases (the ratchet makes a rule
blocking only once the codebase is clean, [06](06-gates.md) §5); a deliberate case is baselined
like any finding (`strata gates baseline strata-lint --accept`). `strata gates explain
strata-lint/alias/shared` prints the rule's explanation.

### 2.3 Tag vocabulary

Tags are a shared vocabulary: reuse an existing tag before inventing one. `tag/new` warns about a tag
no other shard or playbook uses and names the nearest existing tags. A tag that is meant to be new
goes in `.strata/vocabulary.txt`, one per line (`#` comments and blank lines are ignored; matching is
case-insensitive), which silences the warning for it.

### 2.4 Departures

A specific shard can break a general one on purpose: a repo's contract ("this service sends
webhooks without retries or signatures") overrides a principle ("webhooks: retry with backoff, sign
payloads"). The specific shard records it in `departs_from`, a mapping of document id to
`{ reason, what }`: `reason` says why (from `[knowledge] departure_reasons` when the instance
sets that list, else any word), and `what` is one clause, at most 120 characters, naming the part
of the general shard that does not hold. Record only deliberate departures, never an accidental gap
(that is a bug or a stale shard).

Only the specific shard is written. The inverse ("these shards break me") is **derived, never
stored** in the general shard's file: markdown is the source of truth and everything else is
regenerable (D-007), so a departure lives in one place, is added or removed with one edit, and the
general shard does not have to change (or be re-verified) when an exception appears. The index keeps
the edges in a `departures` table ([03](03-search.md) §3), and `search` and `show` present them
with the general shard: a `↳ departed by: …` line under its search hit and a derived
`## Departures (derived: shards that break this on purpose)` section after its body
([03](03-search.md) §6.1, §6.2). Only live public shards count as sources (not archived, superseded,
deprecated or private). The `what` text and the reasons never enter BM25, the embedding text or any
ranking feature: rankings are identical with and without `departs_from`. `meta.` filters reach
the entries like any other frontmatter: `meta.departs_from.<id>.reason:contract`.

`strata lint` checks every entry (all errors): `departs/shape` (not a mapping of id to
`{ reason, what }`, or another key inside an entry), `departs/unknown-target` (no document has the
id; an alias is named with its id in the hint), `departs/reason` (missing, or outside
`departure_reasons`), `departs/what` (missing, empty, longer than 120 characters or more than one
line) and `departs/self` (a shard departing from itself).

## 3. Types

| Type | Holds | Normative? | Default `review_after` |
|---|---|---|---|
| `fact` | A true statement about this repo/system/domain | no | 180d |
| `gotcha` | A trap, its symptom, cause, and fix | no | 365d |
| `howto` | A short procedure (≤ 10 steps); longer → playbook | no | 180d |
| `decision` | A choice made, alternatives, and why (ADR) | **yes** | never (superseded instead) |
| `standard` | A rule the codebase follows + how it is checked | **yes** | 365d |
| `reference` | Distilled external material (API notes, vendor docs) | no | 90d |
| `glossary` | A domain term and its precise meaning | no | 365d |
| `correction` | A recorded mistake + the right answer (often promoted to gotcha) | no | 365d |

**Normative** types (`decision`, `standard`) direct behavior. Only `trust: user-stated` or `trust: verified` normative shards are binding; an `inferred` standard is a proposal and is rendered with a `[proposed]` marker in search output ([11](11-security.md) §2).

## 4. Body conventions

- First paragraph: the claim, stated plainly, in ≤ 3 sentences. Search snippets and `show --brief` use it.
- Optional sections, in this order, only when they add value: `## Why`, `## How to apply`, `## Evidence`, `## See also`.
- `gotcha`: `## Symptom`, `## Cause`, `## Fix`.
- `decision`: `## Context`, `## Decision`, `## Alternatives`, `## Consequences`.
- `standard`: `## Rule`, `## Rationale`, `## Enforcement` (names the gate/script; "none yet" is a promotion signal).
- **Templates** (D-036): `strata new shard` writes the type's template, which holds these sections
  with explicit placeholders (`<!-- fill: … -->`) that `shard/placeholder` flags until they are
  replaced. The engine embeds one per type and one for playbooks
  (`engine/internal/knowledge/templates/<type>.md`); an instance overrides one with
  `.strata/templates/shard/<type>.md` (`playbook.md` for playbooks). An override is the body only
  (the engine writes the frontmatter), keeps the type's required sections and holds at least one
  fill marker; `strata doctor` checks this. `fact`, `howto`, `reference`, `glossary` and
  `correction` templates hold the opening claim only (`howto` adds a first numbered step).
  A new shard gets `status: active` and `trust: inferred`; the placeholder and orphan rules, not a
  draft status, make the session finish it (`draft` stays valid for deliberate unfinished work).
- **No duplicate on create.** `strata new shard` (and `strata file --new`) first runs the
  `dup/candidate` detector against the live shards; likely duplicates are listed on stderr and
  block the create (exit 2) unless each is reviewed with `--distinct-from <id>` (written as
  `distinct_from`) or `--force` is given.
- Inline `[[wikilinks]]` are first-class edges in the link graph; `[[id#Heading]]` and `[[id|label]]` are supported.
- Code blocks are allowed but keep them short; long code belongs in a script.

## 5. Size limits (the sharding forcing function)

| Limit | Default | Severity |
|---|---|---|
| Body lines (excluding frontmatter, blank lines, code fences' contents counted at 0.5) | 120 | error |
| Body bytes | 6,144 | error |
| `summary` length | 160 chars | error |
| `title` length | 80 chars | error |
| H2 sections | 6 | warning |
| Outbound links | 30 | warning |

Limits are configurable per instance but the defaults are deliberate. An oversize shard at the edit stage produces a blocking lint error with the hint: *"split into focused shards; see `strata new shard --help`"*. (Shard lint is part of the knowledge arm but blocks like code — it is a **structural** check, not a knowledge-capture nudge; D-008.)

## 6. Hubs

`knowledge/_hubs/hub-<domain>.md` is generated by `strata hubs` (and by the gardener). The filename stem equals the hub id (`hub-<domain>`), so `[[hub-testing]]` resolves in Obsidian too (D-009):

```markdown
---
id: hub-testing
title: Testing
summary: Map of everything known about testing in this repository.
type: index
...
---
Hand-written intro is preserved here.

<!-- strata:hub:begin — GENERATED, do not edit below -->
## pytest  (12)
- [[pytest-fixture-teardown]] — Session-scoped DB fixtures leak connections unless torn down…
...
<!-- strata:hub:end -->
```

Topics are sorted by shard count desc, shards by `updated` desc. Superseded/archived shards are excluded. Hubs are regenerated by the calls that change their inputs: `strata new shard`, `file`, `mv`, `supersede` and `archive` in the same call, and the stop hook for the session's own-work shards ([14](14-write-time-knowledge.md) §5). `hubs/stale` catches hand edits at commit and in CI. A root `knowledge/_hubs/index.md` (id `index`, fully generated) lists domains with counts and one-line descriptions (taken from each hub's `summary`). `strata map` renders the same tree in the terminal.

## 7. Lifecycle and staleness

```
draft ──▶ active ──▶ superseded (superseded_by set; kept, de-ranked)
                 └──▶ deprecated (no replacement; kept, de-ranked)
                 └──▶ archived (moved to _archive/; excluded from default search)
```

- **Stale** = `today > (verified_at or updated) + review_after`. Stale shards are flagged in search output (`⚠ stale`) and become gardener tasks: if `verify.script` exists, the gardener runs it and bumps `verified_at` on success or opens a correction task on failure; otherwise it re-checks against sources.
- **Expired** = `today > expires`. `expires` is for claims that are true only until a date (a market snapshot, a dated price or quota); `review_after` asks for a re-check, `expires` says the claim lapses. Expired shards rank no higher than deprecated ones (status multiplier 0.5), search lines show `(expired YYYY-MM-DD)`, `show` marks them `[expired YYYY-MM-DD]`, and the gardener archives them (`archive-expired`, user-stated ones included; D-037).
- **Retirement** (D-037): a `superseded` shard is archived `[garden] superseded_grace_days` (default 30) after its `updated` date; a `draft` or `deprecated` shard untouched for `[garden] aging_days` (default 90) becomes a question for the owner. Retirement archives, never deletes ([07](07-gardener.md) §2).
- **Cold** = no `search`/`show` hits in telemetry for 180 days and no inbound links. Cold shards are archive candidates (never deleted).
- **Deletion** is reserved for exact duplicates (after merge) and content that was wrong with no historical value — and is always via the gardener PR, never silent.

## 8. Inbox, questions, archive

### 8.1 Inbox (`knowledge/_inbox/`)

`strata capture "text" [--type gotcha|fact|correction|…] [--tags a,b] [--source …] [--project slug]` writes `_inbox/<YYYYMMDD-HHMMSS>-<slug>.md` with minimal frontmatter (`type`, `captured`, `session`, `project`, `sources`) and the raw text. Captures have **no size or schema requirements** beyond that — capture must be nearly free. Inbox items are searchable (`kind:inbox`) so a fresh capture is retrievable immediately. **The session that captured an item files it before it stops** (D-035): merge it into an existing shard or create a new one, then delete the item; or leave it with `deferred: <reason>` (an optional inbox key) for the gardener. `inbox/unfiled` enforces this: an error at `stop` for the session's own captures (its `session:` key, or an inbox path in its own-work set) and at `commit` for added inbox files; a warning otherwise. The gardener files deferred and abandoned items. `strata file <item>` does each outcome in one call: `--into <id>` (after merging the item's content into `<id>`, a shard this session edited; `--note-only` records only the sources) appends the item's sources to the shard, bumps `updated` and deletes the item; `--new <domain>/<topic>/<id>` creates the shard from its type template, prefilled with the item's text, sources and tags, and deletes the item; `--defer "<reason>"` sets `deferred:`; `--drop "<reason>"` deletes the item and logs the reason to telemetry. `strata capture` prints the item's path, then up to three related shards (merge targets; an OR query over the text's distinctive words, keeping shards that share at least two of them, or one for a one-word text; deliberate output under D-006) and the reminder `file before you stop: strata file <item> …`.

`--type correction` additionally increments `occurrences` on any shard named with `--shard <id>` and emits a `correction` telemetry event.

### 8.2 Questions (`knowledge/_questions/`)

Escalations that need a human. One file per question:

```yaml
---
id: q-20261107-fixture-scope
status: open            # open|answered|withdrawn
raised_by: gardener     # gardener|claude
raised: 2026-11-07
blocking: [pytest-fixture-teardown]   # shards/tasks waiting on the answer
---
## Question
Shard [[x]] (user-stated) says A; script `y` output shows B. Which is correct?
## Options
1. A is still correct — `y` is wrong.  2. B is correct — update [[x]].
## Answer
<!-- human writes here; then: strata questions answer <id> -->
```

`strata questions ask "<question>" [--blocking <ids>] [--option "<choice>"]…` writes the file; each `--option` becomes a numbered line under `## Options` (with none, the section says to answer in your own words). `strata questions list` shows open questions; the SessionStart summary shows the count; the plugin status line shows the count; garden PR bodies list newly raised ones. When answered, the gardener applies the answer and records it as a `trust: user-stated` source.

**The owner's own answer** (D-045). `strata questions answer <id> --owner` shows the question and reads the answer from the terminal, then asks whether agents may change the files listed under `blocking`. It writes `answered_by: owner` and `allows_edit: true|false`. It is refused without a terminal and inside a coding agent's session (Claude Code and Codex mark theirs in the environment). Only such an answer, with leave given, lets an edit past `[hooks] owner_guard` ([08](08-claude-integration.md) §4.2); `strata questions apply <id>` ends the leave. An answer an agent wrote down for the owner, without `--owner`, counts as before for everything else. To ask about a file that is not a document, put its path under `--blocking`: `--blocking .strata/gates.toml`.

### 8.3 Archive (`knowledge/_archive/`)

Mirrors the domain tree. Archived shards keep their ids (links still resolve; `show` marks them archived). Search excludes them unless `--archived` or `status:archived`.

## 9. Playbooks (Claude Code skills)

Procedures that need judgment live as Claude Code skills in `.claude/skills/<name>/SKILL.md` (repo-specific) and in the plugin (Strata's own). Strata indexes the repo's skills (the `[paths] skills` folders), not the plugin's, as `kind:playbook` using the skill's `name` and `description` frontmatter plus body, so `strata search` finds them alongside shards and scripts. Strata does not add required frontmatter to skills (they must remain valid skills); optional `tags`, `aliases`, `scripts`, `shards` keys are read if present. `strata new playbook <name>` scaffolds one.

## 10. Writing rules (what goes in, what stays out)

**Capture** when the knowledge is: non-obvious; likely to matter again; true beyond this one moment; and not cheaply derivable from the code, git history, or tool output.

**Do not capture**: what the code says plainly; what `git log` records; ephemeral task state (that belongs in the project log); secrets (ever — they go nowhere in `knowledge/`, not even `_private/`; use the secret manager and record only *where* the secret lives).

**Correct in place.** When a shard is wrong: fix it now, add the evidence to `sources`, bump `updated` and `verified_at`. If the correct version is a different claim with its own history, create the new shard and mark the old one `superseded`. Never silently overwrite a `user-stated` shard — raise a question ([07](07-gardener.md) §5).

**One owner per fact.** If a fact appears in two shards, one of them links to the other instead of repeating it. Duplicate detection ([07](07-gardener.md) §3) enforces this.

## 11. Commands (summary; full reference in 09)

`strata new shard <domain>/<topic>/<id>` · `strata capture` · `strata file <item>` · `strata mv` · `strata supersede <old> <new>` · `strata archive <id>` · `strata lint [--fix]` · `strata hubs` · `strata questions list|show|answer` · `strata map`.

## 12. Format version and stability

The rules below are in force since 2026-12-25 (D-046). The format of that day is **format 1**.

**The number.** `.strata/format` holds one whole number for the whole instance, not one per note. No file means format 1, so an instance needs none until its notes are migrated. Anything else in the file (nothing, a word, `0`, a merge conflict) is an error, never format 1. The index has its own number ([03](03-search.md)); it is rebuilt on a mismatch and needs no policy.

**A newer number stops the program.** A release that finds a higher number than it knows neither writes nor reads the notes: every command that opens the instance, search, show, lint and the index refresh included, exits 8 ([09](09-cli.md) §2) and names the number found, the number it knows and that a newer release is needed. Reading stops too because an older release would index renamed fields as empty and answer from that. The same holds for a damaged number and for a module, whose number `strata modules sync` reads at the pinned commit.

- `strata version`, `strata help` and `strata doctor` still work and name the mismatch. Doctor runs no other check of the notes then, and `--fix` changes nothing.
- Hooks write nothing and run no gates. The refusals of the pre-edit and pre-bash hooks stay; no other edit is blocked. Session start tells the model, pre-edit and stop tell the user, and every hook says it on stderr. The git pre-commit hook runs `strata check`, so it refuses the commit.
- `[engine] min_version` is no substitute: only `strata doctor` compares it.

**What is breaking.** A change is breaking if a value that one release uses can no longer be found, or means something else, when the release before or after it reads the same note: renaming or removing a key the engine reads, making an optional key required, removing an allowed value, changing what a value or a default means. Not breaking: a new optional key; a new allowed value (older releases reject it by name, so the changelog says which release it needs); a stricter check that only warns, or is baselined, for notes nobody touched.

**A breaking change is an exception.** It needs the owner's decision, the next format number and, from 1.0 on, a new major version. It also needs:

1. **A migration both ways,** forward and back, in the release that brings the format. It changes only what the format needs (no reformatting, no new `updated`). The way back works from the migrated notes alone; a change that cannot be undone that way keeps the old value under another key until the window closes. It checks every note before it writes the first, refuses what it would have to guess, and can be repeated. Before release it goes forward and back on a copy of the largest instance without loss; on a live instance it is one commit of its own.
2. **A window.** The new release reads the old and the new format, writes the new one only in migrated instances, and lint warns about old forms there. The window closes on conditions, not on a date: every instance is migrated, no open branch or worktree holds the old form, and each instance has had a release with the warning. After that an old form is an error that names the migration command. The changelog of the closing release names the form it drops.

No format 2 exists, so neither a migration command nor a window is built.
