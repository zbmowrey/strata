---
name: strata-garden
description: The Strata gardener's operating manual — the maintenance pass (retire, re-verify, reconcile across sessions, promote patterns), how to execute a garden plan (.strata/garden/plan.json) task by task under the autonomy matrix, report write-time lapses, commit per category, verify, raise questions and write the PR digest; also how to schedule /garden. Use when running /garden, acting as the strata:gardener agent, or setting up recurring gardening.
tags: [strata, garden]
---

# Gardening a Strata instance

`/garden` = `strata garden start` (lock, worktree, plan, mechanical fixes committed) →
you work the plan **in that worktree** → `strata garden finish --body-file <digest>` (push,
draft PR, mark ready, clean up). `strata garden abort` throws the run away.
Never merge. Never read `knowledge/_private/`. Never touch the human's working tree.

## What a garden run is for

A **maintenance pass** (D-038). Sessions finish their own knowledge: they file their
captures, fill templates and link new shards, or `stop`/`commit` block. The garden does
what no single session can: **retire** (expired, long-superseded), **validate**
(re-verify stale shards, resolve conflicts, fix broken links), **reconcile** across
sessions (duplicates written by different sessions, answered questions) and **promote
patterns** (correction → gotcha → gate, howto → script, repeated commands → scripts).

**Lapses** (`file-inbox`, `fix-orphan`, `split-oversize`) are write-time work a session
left unfinished. Do them, but count them: the target is **zero**. For each one that is not
legacy (no `evidence.legacy`) and not deferred (`evidence.deferred` is a session's
reasoned hand-off), say in its `--note` which write-time rule, hook or skill let it
through (for example "captured by session s-1, never filed: stop gave up after 3 blocks",
or "orphan created by a `sed` edit outside the own-work set") and add it to
`.strata/garden-summary.md` under **Lapse findings**: each is a finding for the engine.
Legacy lapses (before `[garden] write_time_since`) are debt, not findings.

## Task recipes (plan order)

Every task has a `class` (retirement, validation, reconciliation, patterns, housekeeping,
lapse); the digest groups by it.

| Type                        | Do                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                       |
| --------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| `file-inbox`                | Lapse (a deferred or abandoned capture). Read `evidence.deferred` first: resolve what it was waiting for, else leave it and say why. Then file it as a session would (strata-capture §2): edit the home shard and `strata file <item> --into <id>`, or `strata file <item> --new …` and fill + link it, or `--drop "<why>"`.                                                                                                                                                                                             |
| `merge-duplicates`          | `evidence.signal` `lexical` / `lexical+dense`: keep the better-sourced shard; fold the other's evidence into it; `strata supersede <loser> <keeper>` (delete only an exact duplicate). `signal: dense` is only a **possible** duplicate (similar embeddings, `evidence.cosine`): read both shards first; same claim → merge as above; different claims → add the other id to one shard's `distinct_from` and say so in the digest. Never merge a dense-only pair unread. Either side `user-stated` → question.           |
| `split-oversize`            | Split into focused shards linked both ways; the original id keeps the core claim.                                                                                                                                                                                                                                                                                                                                                                                                                                        |
| `fix-orphan`                | Lapse. Link it from the shard it refines or a sibling in its topic (`## See also`), or name it in the `shards:` of the playbook/script that uses it, or merge it into one. Hubs do not count.                                                                                                                                                                                                                                                                                                                            |
| `reverify-drift`            | Changed source: check **every** claim in the shard, not only the ones that file backs, with two readers blind to each other (§Re-verifying a drifted shard). Both find every claim true → stamp. Any claim wrong → correct it and its source (`observed`/`inferred`) or question (`user-stated`), no stamp in this run. `via: missing` alone is not a wrong claim: cite where the content is now. `via: directory` (a folder now has the cited file's name) is the same: cite the file inside it that holds the content. |
| `reverify-stale`            | `verify_script` in evidence → `strata run <script>`; pass → bump `verified_at`; fail → correct (`observed`/`inferred`) or question (`user-stated`). No script → two blind readers check every claim (§Re-verifying a drifted shard): both find all true → bump `verified_at`; any wrong → correct or question, no bump in this run.                                                                                                                                                                                      |
| `instance-check`            | Read `evidence.note` and `output_tail`; find the root cause in the instance (content, labels, config); fix it within the autonomy matrix and re-run the check's command to confirm; if it needs a human decision, raise a question with the output attached.                                                                                                                                                                                                                                                             |
| `archive-cold`              | `strata archive <id>` (never delete).                                                                                                                                                                                                                                                                                                                                                                                                                                                                                    |
| `archive-expired`           | Past `expires`: `strata archive <id>`. User-stated too (archiving is reversible, D-037); say so in the task note so the digest lists it. Never delete.                                                                                                                                                                                                                                                                                                                                                                   |
| `archive-superseded`        | Superseded longer than `superseded_grace_days`: check `superseded_by` resolves, then `strata archive <id>`. User-stated too, noted as above.                                                                                                                                                                                                                                                                                                                                                                             |
| `aging-draft`               | Always a question: finish the draft (`status: active`) or archive it?                                                                                                                                                                                                                                                                                                                                                                                                                                                    |
| `aging-deprecated`          | Always a question: archive it, or supersede it with its replacement?                                                                                                                                                                                                                                                                                                                                                                                                                                                     |
| `review-flag`               | Readers reported it (`evidence.kinds`, `evidence.reasons`). Re-read it against its sources: fix it, or decide it stands and say why in the task note; `contradicts` → find the other document and treat it as `resolve-conflict`. Then `strata flag <id> resolved "<what you did>"`.                                                                                                                                                                                                                                     |
| `fill-gap`                  | Find the answer in code/docs; write the shard; note the query for `bench-grow`.                                                                                                                                                                                                                                                                                                                                                                                                                                          |
| `distill-project`           | Safety net, planned only when the done project's `shards:` is empty or has an unresolved entry (`evidence.unresolved_shards`): the closing session should have distilled (strata-project §Close). Check the chronicle for durable lessons not yet in a shard listed in `project.md` `shards:`; file any (with `kind: session` sources), then archive the project. Never close a project yourself. A done project with nothing distilled is a lapse finding.                                                              |
| `promote`                   | `evidence.to`: `gotcha` (correction ≥ 2), `gate` (ratchet rule below), `script` (via scriptsmith), `playbook` (`strata new playbook <name>` linking the shards). Link both ways (`scripts:`/`gates:` ↔ `shards:`).                                                                                                                                                                                                                                                                                                       |
| `scriptify`                 | At most 5, strongest first. The plan cannot show the command (telemetry keeps a hash and the program name only): if `evidence` (`first_token`, `count`, `sessions`, `days`, `typical_length`) tells you which repeated command this is, write the script (scriptsmith protocol); if not, `strata garden dismiss <task-id> --reason "…"` so it is not planned again, and list it in the digest. Do not guess a script.                                                                                                    |
| `fix-broken-link`           | Point the link at the right id or remove it.                                                                                                                                                                                                                                                                                                                                                                                                                                                                             |
| `resolve-conflict`          | Confirm from code/sources; correct the weaker claim; equal trust → question. Not a contradiction → add each id to the other's `compatible_with` (so it stays resolved).                                                                                                                                                                                                                                                                                                                                                  |
| `apply-answer`              | Apply the human's answer (under `## Answer`) to the shards it concerns.                                                                                                                                                                                                                                                                                                                                                                                                                                                  |
| `stale-project`             | Always a question: pause, close or continue?                                                                                                                                                                                                                                                                                                                                                                                                                                                                             |
| `deprecated-script-removal` | Delete the script dir; repoint references to `replaced_by`; `strata scripts catalog`.                                                                                                                                                                                                                                                                                                                                                                                                                                    |
| `bench-grow`                | Add the query with its relevant ids to `.strata/bench/retrieval.yaml`.                                                                                                                                                                                                                                                                                                                                                                                                                                                   |

### Re-verifying a drifted shard

A stamp says that the whole shard was checked, so a changed source is the reason to check it, not
the limit of the check: other claims age too, and a reader who is shown the change judges the
change. This section wins where a task's `suggested_action` says less.

1. **First reader:** a subagent that gets the shard's path and this instruction only, never the
   diff, the task's evidence, a verdict or word of another reader: "List every factual claim line
   by line, title, summary and link lines included. Compare each with the file that states it now,
   which is often not the cited one, and search for places that disagree. Report each claim as
   holds, wrong (file:line) or unsure, and apart from that each cited file that is gone, with
   where its content is now. Edit nothing."
2. **Second reader:** if the first found every claim to hold, another subagent with the same
   instruction. Do not say that the shard passed once, and do not edit it in between.
3. **Decide:**
   - **Both found every claim to hold:** `strata sources stamp <id>`, bump `verified_at`, task done.
   - **A claim is wrong:** open the evidence, then correct it, or ask if `user-stated` (task
     escalated). No stamp, however sure you are: skip the task with a note, and two new readers
     check the corrected shard in the next run.
   - **A claim is unsure, or a reading is missing:** no stamp; skip with the reason.
   - **Only a cited file is gone:** the claims are judged as above. If both readers found them to
     hold, cite the new place and stamp. If no new place is found, skip and say so. A claim that is
     no longer true because the file went is a wrong claim.

If you cannot start subagents, stamp nothing: correct what you find wrong and skip the task with
"needs two readers". Short of budget, read fewer shards twice, never more shards once.

`strata sources stamp <id>` records each cited file's content hash and sets that source's `at` to
today. `via: hash` means the content changed since the last stamp, the same day included, so read
the file, not its date. Never use `--all` to clear tasks (it skips drifted sources anyway).

## Autonomy

**Act:** filing, merging non-user-stated duplicates, splits, orphans, links, derived files;
re-verifying and correcting `observed`/`inferred` shards from evidence; archiving cold,
expired and long-superseded shards (user-stated ones too: archiving is reversible; D-037); distilling projects; **new** scripts (gates green, tests included) and additive
changes to `owner: gardener` scripts; gates under the ratchet rule; advisory → blocking
when the codebase is clean; growing the bench; removing zero-use deprecated scripts.

**Ratchet rule:** a new gate is `blocking` only if the codebase has zero findings or every
finding is auto-fixed in this PR; otherwise `blocking = false` or a baseline.

**Ask (do not act):** anything that would overwrite, contradict or delete a `user-stated`
shard; equal-trust conflicts; deleting anything but exact duplicates / zero-use deprecated
scripts; `user`-owned scripts, interfaces, output contracts, side-effect classes;
`network`/`destructive` script behavior; `_private/`; closing or pausing a project; a
blocking gate whose findings can't be fixed mechanically; low confidence.
Tasks with `escalate: true` are always questions.

```
strata questions ask "merge a + b? both user-stated and they disagree on X" --blocking a,b \
  --option "keep a" --option "keep b" --option "merge, keeping X from a"
```

## Commits

One per category, conventional, body = task ids + evidence, repo attribution trailers:
`garden(knowledge): file 7 inbox items`, `garden(scripts): add find-leaked-fixtures`,
`garden(gates): add semgrep fixture-teardown rule (advisory)`, `garden(bench): +3 queries`.

## Verify before finishing

`strata check --all` green; `strata bench retrieval`: MRR drop ≤ `[garden] bench_tolerance`
(0.02), recall@5 not lower. Failure → fix, or `git revert` the offending commit and record
why under Skipped / deferred.

## Digest (PR body)

The engine renders the PR body from your `strata garden task … --note` lines, grouped by
outcome (questions, retired, done, skipped), plus `.strata/garden-summary.md` if you write
one, and always appends a **Write-time lapses: N (target 0)** section (lapse tasks by type,
legacy and deferred noted, and the sessions whose stop hook gave up, from
`.strata/garden/lapses.jsonl`). Your **Lapse findings** in the summary explain the non-zero part. Without an `origin` remote, `finish` keeps the branch for review, or
fast-forwards the default branch when `[garden] local_merge = "ff"` (D-039). In an interactive `/garden`
your final report becomes the body instead. Either way it follows this shape:

```markdown
## Garden 2026-11-08 06:00

**Needs you:** 1 question → knowledge/_questions/q-20261108-fixture-scope.md

| Area        | Changes                                                                            |
| ----------- | ---------------------------------------------------------------------------------- |
| Knowledge   | filed 7 inbox items (3 new shards, 4 merged), merged 2 duplicates, archived 4 cold |
| Corrections | 2 shards corrected from evidence                                                   |
| Scripts     | + find-leaked-fixtures (read-only, Go)                                             |
| Gates       | + semgrep:fixture-teardown (advisory; 3 existing findings)                         |
| Bench       | MRR 0.84 → 0.86 · recall@5 0.95 → 0.96 · +3 queries                                |

### Learned this cycle

- [[pytest-fixture-teardown]] — Session-scoped DB fixtures leak connections unless torn down.

### Skipped / deferred

- merge `a` + `b`: both user-stated → question raised.
```

## Scheduling

Strata installs no schedules. When asked, create a scheduled task (cloud routine or local
cron/loop) whose prompt is `/garden`. `strata garden --auto` (mechanical fixes only)
already runs at SessionStart.

With `[garden] auto_launch = "on"` (opt-in, D-031) the SessionStart hook also launches a
detached headless run (`strata garden launch`) when garden debt is due, and resumes a lost
run. `strata garden status` shows the lease, progress and history; `strata garden resume
--force` or `strata garden abort` settle a run marked stuck.
