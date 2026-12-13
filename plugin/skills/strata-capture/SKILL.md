---
name: strata-capture
description: What to capture into the Strata knowledge base and how to finish it before you stop — capture triggers, the capture command, filing each capture (strata file --into/--new/--defer/--drop), typed shard templates, linking a new shard, duplicates and distinct_from, corrections, shard anatomy (frontmatter, sections, sources, trust, size), and good vs bad examples. Use when you learned something non-obvious, the user corrected you, you have inbox items to file, or you are writing or editing a shard.
tags: [strata, knowledge]
---

# Capturing and filing knowledge

The session that writes knowledge finishes it. Capture is the cheap mid-task note; before
you stop, every capture you made is filed and every shard you created is filled in and
linked. `stop` and `commit` block on your own unfinished knowledge (legacy gaps only warn).

## 1. Capture when you learn it

Capture **immediately** when you learn something non-obvious and reusable:
a gotcha (symptom → cause → fix), a decision and its reason, how something really works,
a fact you had to dig for, a correction from the user. Do **not** capture what the code or
git history already says, transient state, or secrets (record _where_ a secret lives).

```
strata capture "pytest hangs at exit: session-scoped db fixture never closes its pool; add teardown" \
  --type gotcha --tags pytest,database --source file:tests/conftest.py --project ci-flake
strata capture "user: deploys happen Tuesdays only, never Fridays" --type correction \
  --shard deploy-schedule --source "user:said in session"
```

The item lands in `knowledge/_inbox/` and is searchable at once. Capture prints its path,
up to three `related:` shards (merge candidates) and the `strata file` reminder.
`--type correction --shard <id>` also bumps that shard's `occurrences` (promotion input).

## 2. File each capture before you stop

Search for a home first: `strata search '<key terms>' kind:shard`, plus the `related:` lines.

| Situation                                           | Do                                                                                                                                       |
| --------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------- |
| An existing shard holds the idea, or should         | Edit that shard (sharpen the claim, add the evidence), then `strata file <item> --into <id>`: it appends the item's sources, deletes it. |
| A new idea                                          | `strata file <item> --new <domain>/<topic>/<id> --title "…" --summary "…"` (prefilled from the item), then finish it (§3).               |
| Needs a decision or evidence you can't get now      | `strata file <item> --defer "<what is missing>"`: it stays for the gardener and counts as garden debt.                                   |
| Not worth keeping (wrong, transient, already known) | `strata file <item> --drop "<why>"`: deletes it; the reason goes to telemetry.                                                           |

- `--into` refuses a shard you did not edit this session; add `--note-only` when the item
  adds evidence but no wording.
- Prefer `--into` over a new near-duplicate. Defer only for a real blocker, never to save
  time: every deferral is reported as a lapse. Drop what you would not keep.
- Many items at once (a project close, a long session): give the item paths to the
  `strata:scribe` agent; it follows this recipe.

## 3. Finish a new shard

`strata file --new` and `strata new shard <domain>/<topic>/<id> --type <type> --title "…"
--summary "…"` write the type's template (`status: active`, `trust: inferred`). Replace
**every** `<!-- fill: … -->` marker; `shard/placeholder` blocks until you do.

- Every type: first paragraph = the claim in ≤ 3 sentences.
- gotcha: `## Symptom` / `## Cause` / `## Fix` · decision: `## Context` / `## Decision` /
  `## Alternatives` / `## Consequences` · standard: `## Rule` / `## Rationale` /
  `## Enforcement` (`none yet` = a promotion signal) · howto: numbered steps (≤ 10; longer
  → playbook) · reference: cite the material in `sources` · fact, glossary, correction:
  the claim only.

**Link it** (`link/orphan` blocks an unlinked shard you wrote). Add `[[new-id]]` to the
`## See also` of the shard the claim refines or depends on, else of a sibling in the same
topic (`strata search '<terms> domain:<domain> topic:<topic>'`). Edit that shard, not a
hub: hubs are generated and do not count. Then link out from the new shard to what it
builds on. An id in a playbook's, project.md's or script manifest's `shards:` also counts.

**Duplicates.** `strata new shard` and `file --new` refuse a likely duplicate (similar
title, alias or body, or, where the embedding model is installed, a paraphrase: "embedding
cosine 0.91") and list the candidates. `strata capture` marks such a shard among its
`related:` lines as "likely duplicate". Extend the existing shard instead (`--into`); only
if it really is a different claim, pass `--distinct-from <id>` (recorded as
`distinct_from`, so the pair is never flagged again). `--force` is a last resort.

`strata check --changed` must be clean before you stop.

## Fix the record in place

A shard is wrong → correct it now: fix the claim, add the evidence to `sources`, bump
`updated` (and `verified_at` if you confirmed it). Never overwrite `trust: user-stated` —
`strata questions ask "<question>" --blocking <id> --option "…" --option "…"` and tell the user. Precedence:
user-stated > verified > observed > inferred. When the user corrects a shard: fix it (if
not user-stated), capture `--type correction --shard <id>`, then file that `--into <id>`.

## Shard anatomy

- One idea per shard; filename stem == `id` (kebab-case, globally unique).
- Required: `id, title (≤ 80), summary (≤ 160, one line), type, tags (≥ 1), status, trust,
created, updated`; `sources` (kind ∈ user/url/file/commit/session/script/doc, `ref`, `at`)
  for trust ≥ observed. Prefer existing tags (`tag/new` warns on a new one).
- Cite the `file` that backs each concrete value (version, size, count, IP, setting). A value
  with no file behind it can't be re-checked. Cite the working-tree path
  (`~/code/k8s/docs/cnpg.md`), not a commit: a pinned sha never drifts, so it hides staleness,
  and git may delete it.
- After you write or re-verify a shard against the files it cites, run
  `strata sources stamp <id>`: it records each cited file's content hash (`hash: "xxh3:…"`) and
  sets that source's `at` to today. Never type a hash yourself. From then on a change to the
  file, the same day included, marks the shard `(drifted)` in search and plans the garden's
  `reverify-drift`. Stamp only what you checked: a stamp says "this shard matches the file as
  it is now". Without a hash, drift falls back to the file's last change date against `at`.
- A specific shard that deliberately breaks a general one (a repo contract against a fleet
  principle) records it on the **specific** shard, never the general one:
  `departs_from: { webhooks-principle: { reason: contract, what: "no retries or signatures; a failed send is dropped" } }`.
  `reason` comes from `[knowledge] departure_reasons` when the instance sets it; `what` is one
  clause (≤ 120 chars) naming the part of the target that does not hold. Search and show derive
  the inverse on the general shard. Only for deliberate departures: an accidental gap is a bug
  to fix or a shard to correct, not a departure. `strata lint` checks the shape, the target id,
  the reason and `what` (`departs/*`, errors).
- Useful: `aliases` (other names people search), `applies_to` (code globs → pre-edit
  advisory), `scripts:`/`gates:` (enforcement), `verify: {script: …}`, `review_after`,
  `expires: YYYY-MM-DD` (a dated claim; archived after that day).
- Body after the claim: only sections that add value: `## Why`, `## How to apply`,
  `## Evidence`, `## See also` (`[[id]]` links).
- Limits (defaults; `[knowledge]` in `.strata/config.toml` may change them, and a new shard's
  fill markers state the instance's values): title ≤ 80 chars, summary ≤ 160 chars, body ≤ 120
  lines and ≤ 6144 bytes. Longer → split into linked shards; long procedures → playbook; long
  code → script. Run `strata check --changed` before you commit.

## Good vs bad

Good: _"Session-scoped DB fixtures leak connections unless torn down; tests then hang at
exit."_ — specific, causal, sourced, tagged, `applies_to: ["tests/**/conftest.py"]`, linked
from `[[hanging-test-diagnosis]]`.

Bad: _"Be careful with fixtures."_ (vague) · a pasted 300-line log (state the finding, cite
the log) · _"The API uses JWT"_ when `auth/jwt.go` says so plainly (the code already tells)
· a capture left in the inbox at stop, or deferred with "later".
