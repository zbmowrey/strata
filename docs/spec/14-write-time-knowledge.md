# 14 — Write-time knowledge (2026-11-28)

**Status: approved by the owner on 2026-11-28; W-1 to W-4 implemented** (see §8 and §10). This spec changes who finishes knowledge work. Today a session leaves new
knowledge half-done: captures wait in `_inbox/`, new shards have no inbound links, and hubs go
stale until the next SessionStart. A gardener run finishes the job later. Under this spec, **the
session that writes knowledge completes it**, and the gardener becomes a **maintenance pass**:
validation, retirement, cross-session reconciliation and pattern-driven promotion. Decisions
D-034 to D-039 ([13](13-decisions.md)). When a phase lands, its rules move into specs 02, 06, 07
and 08, and this file shrinks to the rationale and a pointer.

**Evidence.** In the `know` instance's 2026-11-27 garden run, all 11 tasks were write-time lapses
(2 inbox items, 9 orphans). This repo's own inbox has held 6 unfiled items since 2026-11-14/15.
Every instruction surface (the CLAUDE.md block §3/§7, strata-capture, strata-project, `/capture`)
tells sessions to leave filing to the gardener.

## 1. Principles

1. **Catalogue at the point of entry.** A shard is accepted only once it is complete: classified,
   sourced, linked, free of template placeholders, and not a duplicate of an existing shard.
2. **Own work blocks; other work advises.** Completeness rules bind the shards a session created
   or changed (§3). Legacy gaps a session didn't touch are warnings and garden debt.
3. **Edits never block on completeness.** A new shard has no links yet. Completeness is checked
   at `stop` and `commit`. Structural lint stays at `edit` (D-008's code-quality half).
4. **Deterministic first.** Detection lives in the engine (D-016). Skills and templates make the
   compliant path the easy path. The model does only what needs judgment: wording, merging,
   choosing a link.
5. **Derived files regenerate themselves.** Hubs and catalogs are rebuilt by the commands and
   hooks that change their inputs, never by a later garden run (D-007).
6. **Retire, don't delete.** Expired and superseded knowledge is archived. Git and `_archive/`
   keep it (D-037).

## 2. Completeness rules (strata-lint)

Severity depends on the stage (new: `[lint.stage_severity]`; today strata-lint has a single
severity per rule, `engine/internal/gates/runner.go:149`).

| Rule | Fires when | edit | stop (own work) | commit (staged) | ci / legacy |
|---|---|---|---|---|---|
| `link/orphan` | shard has no inbound link from a non-hub shard, playbook or project file (a wikilink, or a `shards:` entry of a playbook, project.md or script manifest); the only live public shard is exempt | — | error | error | warning |
| `shard/placeholder` | title, summary or body still holds a template marker (`TODO`, `<!-- fill: … -->`) | warning | error | error | error |
| `inbox/unfiled` | an inbox item captured by this session (its `session:` key) is not filed or deferred | — | error | error (added inbox files) | warning |
| `dup/candidate` | a new shard's title Dice ≥ 0.8, or body MinHash ≥ 0.6, against an active shard (thresholds as `garden/dupes.go`) | — | error unless `distinct_from: [id]` | error unless `distinct_from` | warning |
| `tag/new` | a tag not used anywhere else and not in `.strata/vocabulary.txt` | — | warning, with the nearest existing tags | warning | — |
| `status/draft` | `status: draft` | — | warning | warning | warning |
| `hubs/stale` | a hub differs from its regenerated form | — | auto-fixed (§5) | error | error |

- **Own work** = the paths recorded in the session's state by post-edit and post-bash
  (`.strata/session/`). Fallback when no state exists: uncommitted knowledge files. This keeps
  parallel sessions in one tree (common in `know`) from blocking each other.
- **The loop guard stays.** After 3 blocked stops the session may end. The lapse is recorded in
  `.strata/garden/lapses.jsonl` and becomes garden debt and a digest line (§6).
- **The ratchet (D-025).** Existing findings are baselined at upgrade. Only own work must be clean.

## 3. Filing: the session empties its own inbox

`strata capture` keeps its job as the cheap, mid-task note (02 §8.1, "nearly free"). Its output
now prints the top 3 related shards (plus, when the embedding model and stored vectors are available, up to 2 nearer embedding neighbours with cosine ≥ 0.75; one at or above `[dupes] dense_threshold` is listed first as a likely duplicate; about 30 ms more per capture, measured warm) (deliberate command output, so D-006 holds) and the reminder
`file before you stop: strata file <item>`.

New command, `strata file <inbox-item>`:

| Form | Effect |
|---|---|
| `--into <id>` | Requires that `<id>` was edited this session (or `--note-only`). Appends the item's sources to the shard's `sources`, bumps `updated`, deletes the item. |
| `--new <domain>/<topic>/<id>` | Creates the shard from the type template (§4), prefilled with the item's text and sources, and deletes the item. The `link/orphan` and `shard/placeholder` rules then make the session finish it. |
| `--defer "<reason>"` | Leaves the item, sets `deferred: <reason>`, and satisfies `inbox/unfiled`. Deferred items are garden debt. |
| `--drop "<reason>"` | Not worth keeping: deletes the item and logs the reason to telemetry. |

Corrections (`--type correction --shard X`) still increment `occurrences` (promotion input).
Project close (05) has the **session** distill durable lessons with `strata file`; the gardener's
`distill-project` becomes a safety net.

## 4. Templates

- Every shard type gets a template with its required sections: fact, gotcha, decision, standard,
  reference, howto, correction, plus playbook.
- The engine embeds them (`engine/internal/knowledge/templates/<type>.md`). An instance overrides
  one with `.strata/templates/shard/<type>.md`, which is checked by `strata doctor`.
- Placeholders are explicit markers (`<!-- fill: one-line claim -->`), which is what
  `shard/placeholder` detects.
- The markers state the size limits before the author writes, read from `[knowledge]` in
  config, never fixed in the template: the title and summary markers give `max_title` and
  `max_summary`, and `new shard` (and `file --new`) adds the body budget (`max_body_bytes`,
  `max_body_lines`) and a `strata check --changed` hint to the body's first remaining marker.
  Filling that marker removes the note.
- `strata new shard` writes `status: active` and `trust: inferred`. The placeholder and orphan
  rules, not a draft status, enforce completion. `draft` stays valid for deliberate unfinished
  work.
- `strata new shard` runs the same similarity check as `dup/candidate`. When it finds a likely
  duplicate (the lexical rules, or embedding cosine ≥ `[dupes] dense_threshold` between the new shard's title, summary and body and a stored shard vector; lexical only, silently, without the model or vectors) it lists the candidates and exits non-zero unless `--distinct-from <id>` or `--force`. Below the refusal line it prints, on stderr, up to 5 nearest stored shard vectors at cosine ≥ `[dupes] dense_advisory` (default 0.75; 0 = off) as `strata: related: <id>  <path>  embedding cosine 0.84  <title>` with one hint line; these never block, ignore the negation exclusion (a contradicting twin is worth reading), leave out `--distinct-from` ids, and appear in `file --format json` as `candidates` with `"related": true` (know R-53, 60 fresh paraphrased restatements of real shards through this build: 12 were refused, a reader given the related list of the other 48 sent 41 to the original, and none of 30 unrelated notes was refused or merged; `file --new` p50 was 4 ms above the build without the list, on a loaded machine)
  is given.

## 5. Derived files

`strata new|file|mv|supersede|archive` regenerate the affected hubs in the same call. The stop
hook regenerates hubs for own-work shards before running stop-stage gates (the fast path in
`garden/fixes.go:49-71`, budget ≤ 300 ms). So `hubs/stale` normally fires only at commit, for
hand edits. Hub churn now lands in the user's commits. That is deliberate (D-007): those commits
change the inputs.

## 6. Lifecycle and the maintenance gardener

**New frontmatter**
- `expires: YYYY-MM-DD` (optional): the date after which the claim is no longer true, for
  example a market snapshot or a dated price. It is distinct from `review_after`, which says when
  to re-check.
- `distinct_from: [id]`: records a reviewed non-duplicate.
- `deferred: <reason>` (inbox items only).

**The gardener's task set, by class**

| Class | Tasks | Autonomy |
|---|---|---|
| Retirement (new) | `archive-expired` (past `expires`); `archive-superseded` (`superseded` for more than `superseded_grace_days`, default 30); `deprecated` and `draft` aging past 90 days → question | act; user-stated → act and list in the digest (archiving is reversible) |
| Validation | `reverify-drift`, `reverify-stale`, `instance-check` (D-042), `resolve-conflict`, `fix-broken-link` (cross-file references) | unchanged |
| Reconciliation | `merge-duplicates` (pairs written by different sessions), `apply-answer` | unchanged |
| Patterns | `promote`, `scriptify`, `fill-gap`, `bench-grow`, `archive-cold` | unchanged |
| Housekeeping | `stale-project`, `deprecated-script-removal`, `distill-project` (safety net) | unchanged |
| **Lapses** | `file-inbox` (deferred or abandoned items), `fix-orphan`, `split-oversize` | act, and count them under **Write-time lapses** in the digest. The target is zero. A non-zero count means a write-time rule or skill has a gap; record it as a finding for the engine. |

D-033's age gate now applies only to legacy shards that predate the upgrade. New and changed
shards are covered by `link/orphan` at write time.

**Local fast-forward (D-039).** For instances without an `origin` remote and with
`[garden] local_merge = "ff"`, `strata garden finish` fast-forwards the default branch to the
garden branch after verification. It does so only when the default branch still points at the
run's base and the merge is `--ff-only`; otherwise it falls back to today's behavior (keep the
branch, outcome `local`). The gardener's commits stay separate from the human's, so they can be
reverted. Instances with a remote keep the PR flow (D-011).

## 7. Instruction surfaces (change together; D-015 dogfood)

- **Block §3 "Capture as you go"** becomes **"Capture and file"**: capture mid-task, then before
  stopping file each item (`strata file`), link new shards from a related shard, and fill the
  template.
- **Block §7:** `/garden` is maintenance (retire, re-verify, reconcile); unfinished knowledge is
  your job.
- **strata-capture skill:** adds the filing recipe (the scribe recipe, made the default), the
  template sections per type, and a link-placement heuristic (a sibling in the same topic, or the
  shard the claim refines).
- **strata-project:** close means the session distills.
- **scribe agent:** usable by sessions for bulk filing.
- **`/capture`:** unchanged; **`/file`:** new.
- **Protocol evals (10 §2):** add `file-at-write`, `link-new-shard`, `defer-with-reason` and
  `no-duplicate-on-create`. The existing `capture-*` scenarios must not regress, since capture
  friction is the main risk.

## 8. Phases

| Phase | Scope | Exit |
|---|---|---|
| W-0 | This spec plus D-034 to D-039; user review | approved |
| W-1 ✅ | Stage-aware lint severity; own-work set from session state; `link/orphan`, `shard/placeholder`, `inbox/unfiled`, `hubs/stale`; hub regeneration in the commands and the stop hook | done: rules in [02](02-knowledge.md) §2.2/§6/§8.1, [06](06-gates.md) §2.2/§5/§9, [08](08-claude-integration.md) §4; notes in §10 |
| W-2 ✅ | Templates; `strata new` similarity check; `dup/candidate`; `strata file`; capture prints related shards; `tag/new` with the vocabulary | done: rules in [02](02-knowledge.md) §2.2/§2.3/§4/§8.1, [06](06-gates.md) §2.2, [07](07-gardener.md) §2, [08](08-claude-integration.md) §4.4, [09](09-cli.md) §3/§4; notes in §10 |
| W-3 ✅ | `expires`/`distinct_from`/`deferred` keys; retirement tasks; lapse class and digest section; `lapses.jsonl`; `local_merge = "ff"` | done: rules in [02](02-knowledge.md) §2/§7/§8.1, [03](03-search.md) §4/§6.1, [06](06-gates.md) §2.1, [07](07-gardener.md) §2/§3/§6/§9.1, [09](09-cli.md) §3/§6; plan and digest goldens; notes in §10 |
| W-4 ✅ | Instruction surfaces (§7); `/file`; protocol scenarios; CHANGELOG; docs | done: block in [08](08-claude-integration.md) §2 (test-enforced mirror), skills/agents/commands in [08](08-claude-integration.md) §5, scenarios and assertions in [10](10-evals.md) §2, orphan counting in [02](02-knowledge.md) §2.2/[06](06-gates.md) §2.2/[07](07-gardener.md) §2; protocol results and notes in §10 |
| W-5 | Dogfood: file this repo's 6 inbox items; upgrade `know` and run a garden there. Target: 0 lapses in its next two runs | lapse count 0 |

## 9. Risks

- **Capture friction.** Fewer captures would be worse than late filing. Mitigations: `--defer`
  is one command; measure with the `capture-*` evals.
- **Latency.** Similarity checks across the corpus run at stop and commit, not edit. The stop
  budget is ≤ 2 s.
- **Parallel sessions in one tree.** The own-work set handles them; the fallback (uncommitted
  files) can over-block. That happens only when session state is missing. Findings of other gates
  (manifests, code) in another session's files are advisory at `stop` since D-044
  ([06](06-gates.md) §2.3).
- **Thresholds.** Thresholds borrowed from the duplicate detector may misfire on short titles.
  `distinct_from` records a reviewed pair, so a pair is never flagged twice.

## 10. Implementation notes

Choices made while implementing, where this spec was silent or ambiguous. The conservative option
was taken each time.

**W-1 (2026-11-28)**

1. **Severity table is built in.** `lint.StageSeverity` holds §2's table; the `[lint.stage_severity]`
   override named in §2 is not added, so no config key can weaken the rules. Revisit if an instance
   needs it.
2. **Other work at `stop` is a warning** for `link/orphan`, `shard/placeholder` and `inbox/unfiled`
   (principle 2: own work blocks, other work advises). At `commit` every staged file is own work.
3. **`hubs/stale` at `stop` is a warning**, not a silent fix: the stop hook regenerates the hubs
   before its gates, so the rule fires there only for a manual `strata check`.
4. **When the state is authoritative.** The session-start hook creates the session's state, so in a
   hooked session an empty own-work set means "wrote no knowledge" rather than "unknown". The
   uncommitted-files fallback applies only without state (no session id, hooks not wired), which
   keeps parallel sessions from blocking each other. Knowledge written outside Edit/Write/MultiEdit
   and the five recorded commands (a `sed -i`, a script) is not own work at `stop`; `commit`
   catches it. Subagents share their parent's state, so their writes count as the parent's.
5. **post-bash records every knowledge path a command prints** (hubs excluded). For `mv` that
   includes the shards whose links it rewrote: they changed in this session.
6. **Command output.** `strata new shard` still prints only the scaffolded path (09 §3; skills may
   capture it); `mv`, `supersede` and `archive` print the regenerated hubs among their changed paths.
7. **`hubs/stale` scope.** Only existing hub files and the existing root index are compared; a new
   domain's missing hub shows as a stale index (creating hubs stays `strata hubs`' job). A hub is in
   scope when it or a shard of its domain is selected, so a deleted shard (never in a selection)
   surfaces only in CI. Like every gate, `commit` reads the working tree: a regenerated but unstaged
   hub passes.
8. **`link/orphan` candidates and sources.** Candidates are public, unarchived shards with status
   `active`, `draft` or none. Links count from shards, playbooks and project files; not from hubs,
   inbox items, questions, scripts or archived files; a private shard's links count only for private
   targets. A shard linked only from a local project file (D-029 `local`) passes locally and warns in
   CI. The gardener's orphan analysis (`garden/corpus.go`, which still counts inbox items and
   questions, with D-033's age gate) is unchanged until W-3.
9. **`shard/placeholder` matching.** Title or summary starting with `TODO` (as `script/placeholder`
   does for manifests) or holding `<!-- fill:`; body lines outside code fences and code spans that
   start with `TODO:`, are a bare `TODO` list item, or hold `<!-- fill:`. A `TODO` in prose is not a
   placeholder. Archived shards are exempt; `draft` shards are not (W-1's `strata new shard` still
   writes `draft`).
10. **`inbox/unfiled`.** `deferred:` must be a non-empty reason (a schema error otherwise). A
    capture whose `session:` is empty (no session id in the environment) is matched through the
    own-work set instead, since post-bash records the path `strata capture` prints. A `commit` run
    without the added-file list (`strata check --stage commit <paths>`) treats every selected inbox
    file as added.
11. **The edit stage never ratchets a baseline** (06 §5). It runs cheaper variants that report a
    subset (`edit_cmd`, and `strata-lint` without `link/orphan`), so a vanished finding there is not
    a fixed one. This also closes a latent hole for `edit_cmd` gates.
12. **`strata lint` takes `--stage`, default `ci`**, which is what `just check` and CI run. Internal
    callers without a stage (`strata doctor`, `garden --auto`) keep structural lint only.
13. **Dogfood.** This repo's hubs were stale (regenerated). `strata-lint` gained a baseline with the
    39 legacy findings (33 orphans, 6 inbox items, warnings at `ci`); the inbox items stay for W-5.
14. **Latency** (10k-shard synthetic corpus, Apple M4 Max): stop-hook hub regeneration after one
    shard edit 72 ms (budget 300 ms); strata-lint at `stop` over 10 files 266 ms with the write-time
    rules, 170 ms without (stop budget 2 s).
15. **Engine version skew and the ratchet.** An engine older than W-1 runs `strata-lint` without the
    write-time rules, so with `--ratchet` (every `strata check`, including the `--staged`
    pre-commit hook) it removes a W-1 baseline's entries for the files it covers as "fixed".
    Upgrade the binary together with the instance's gate config.
16. **Test hygiene found on the way.** Tests that run git in temp repositories inherited the
    pre-commit hook's `GIT_DIR`/`GIT_INDEX_FILE` and acted on the enclosing repository (see the
    `git-hook-env-leaks` shard); `testutil` now drops those variables in every test binary. The
    gate results cache keys a package-scope `go test` on its target files only, so a failure caused
    by another package (here: the leak) replays from cache until `.strata/cache/gates/` is cleared.

**W-2 (2026-11-28)**

17. **Templates.** One per schema type (glossary included, which §4's list omits) plus playbook. Only
    `gotcha`, `decision` and `standard` have required sections (02 §4); the others hold the opening
    claim (`howto` adds a first step). The playbook override lives at
    `.strata/templates/shard/playbook.md`, beside the shard types. Title and summary default to fill
    markers. A playbook's `description:` keeps its `TODO` (the file must stay a valid skill, and
    `shard/placeholder` does not lint playbooks). `strata doctor` reports overrides only when some
    exist, as a warning; `new shard` still uses an invalid override.
18. **Similarity at create.** The query is `--title` (else the id with hyphens as spaces) and, for
    `file --new`, the item's text as body. Candidates are the live public shards (status active,
    draft or unset: the gardener's set, not only `active`). Template markers and placeholder titles
    are stripped before comparison, so unfinished shards never match through their template; negated
    twins are excluded unless their bodies match, as in the gardener. A blocked create exits 2 (the check acts as a gate);
    every candidate must be covered by `--distinct-from`, whose ids must name existing shards;
    `--force` lists the candidates as warnings.
19. **`dup/candidate` scope.** Subjects and corpus are the live public shards (the private tier is
    left out, as in the gardener). One finding per match. Other work at `stop` is a warning (note
    2); at `commit` every staged shard is own work, modified as well as added. `distinct_from` on
    either side silences the pair. `distinct_from` is ref-checked (`ref/unresolved`, a warning);
    `compatible_with`, which this spec assumed was ref-checked, now is too.
20. **`tag/new` counting.** A tag counts as used when another shard (any tier or status, archived
    included) or a playbook lists it; inbox items do not count. Matching is case-insensitive.
    Suggestions are the three nearest used or vocabulary tags by trigram Dice ≥ 0.3 over the
    space-padded tag. Own and other work are both warnings.
21. **`strata file`.** `--into` checks own work from the session's state, else the uncommitted
    files, else (not a git repository) nothing; `--note-only` records sources without the edit.
    Only sources the shard lacks (same kind and ref) are appended; a block list keeps its lines, a
    flow list becomes a block list. An archived target is refused. `--new` takes the item's type
    (else `fact`), keeps `trust: inferred` even with sources, and adds the item's tags after the
    domain. Line output lists the removed item last, so post-bash records that (deleted) inbox path
    as own work too, which is harmless. Every outcome emits a `file` telemetry event; only `--drop`
    stores its reason.
22. **Capture's related shards** come from an OR query over at most 12 distinctive words (≥ 3
    letters, stop words dropped), `kind:shard`, top 3 with no score floor. The `related:` lines hold
    spaces, so post-bash never takes them for written paths. `--quiet` does not hide them (stdout).
    A failed search warns and the capture still succeeds.
23. **Resolved (owner decision, 2026-11-28).** `strata file` (every outcome, `--drop` included) and
    `strata new shard` (all flags) are in the always-allowed permissions (`perms.Always`, 08 §7);
    other `strata new` kinds are not. First deferred here as a security-model change; the owner
    approved it once filing became a required step at stop and commit. Instruction surfaces (skills,
    block §3/§7, `/file`) stay W-4; this repo's inbox stays W-5.
24. **Latency** (10k-shard synthetic corpus, Apple M4 Max): strata-lint at `stop` over 10 files
    232 ms with `dup/candidate` and `tag/new`; the create-time similarity check 0.83 s, dominated by
    reading every file (`index.Scan`; bodies are not stored in the index database). No budget is set
    for `new shard`.
25. **Dogfood.** This repository has no `dup/candidate` findings; `tag/new` warns for 17 legacy
    single-use tags when their shards are touched at `stop` or `commit`. No vocabulary is seeded and
    the `strata-lint` baseline is unchanged (`tag/new` does not run at `ci`).

**W-3 (2026-11-28)**

26. **`expires`.** A plain `YYYY-MM-DD` (a timestamp is a `schema/date` error); the claim holds through
    that day, so a shard is expired when `today > expires`. Search caps an expired hit's status
    multiplier at the deprecated 0.5 (indexed and fallback paths), and lines and `show` mark it.
    `strata context` (the pre-edit advisory) and `strata map` do not filter expired shards: neither path
    has an injectable clock, and the gardener archives expired shards. `distinct_from` and `deferred`
    landed in W-2 and W-1.
27. **Retirement is plan tasks, not mechanical fixes.** `archive-expired` and `archive-superseded` are
    deterministic, but applying them as fixes would let `garden --auto` archive in the human's tree, and
    the digest's list of retired user-stated shards (D-037) would need a second path. The gardener runs
    `strata archive <id>` per task instead; the cost is a few tool calls per run.
28. **Retirement detection.** `archive-expired` covers any unarchived public shard past `expires` except
    `superseded` ones (their grace period decides), so a deprecated shard past `expires` is archived
    rather than raised as `aging-deprecated`. Grace and aging are measured from `updated`; an unparsable
    date never retires anything. `aging-draft`/`aging-deprecated` are always questions, whatever
    `[garden] escalate` says. `superseded_grace_days` may be 0; `aging_days` must be ≥ 1.
29. **Classes.** Every task carries `class`; the plan adds `classes` (tasks per class) and keeps `v: 1`
    (additive). An oversize howto's `promote#playbook` task stays *patterns*; only `split-oversize` is a
    lapse.
30. **Orphans as `link/orphan` sees them.** The gardener now counts only wikilinks from live shards,
    playbooks and project files, so inbox items, questions, hubs, scripts, archived files and
    frontmatter references (`supersedes`, a playbook's `shards:`) no longer rescue a shard; a test
    compares both sets on the fixture. For D-033's age gate the conservative, testable rule is an
    explicit cutover, `[garden] write_time_since = "YYYY-MM-DD"`: shards created before it (or undated)
    are legacy and keep the gate; newer ones get `fix-orphan` at any age, since `link/orphan` held them
    when written. Unset means every shard is legacy (D-033's behavior unchanged). `strata init` writes
    today's date; `strata upgrade` never edits config, so an existing instance adds the key itself.
    Legacy orphans carry `evidence.legacy: true` and are counted apart in the digest.
31. **`lapses.jsonl`.** Only write-time rule findings are recorded (an abandoned stop with only test or
    code findings records nothing); `rules` are `gate/rule`, `paths` the findings' files, both sorted and
    unique. A lapse is unresolved until a run that *started* after it finishes (that run's plan saw the
    tree it left); the digest lists the lapses between the previous finished run's start and this run's
    start. Debt reports `lapses` and counts them toward the "last garden long ago with work waiting"
    signal only: a lapse already shows up as an orphan or unfiled item in the plan, so it does not make
    debt due on its own.
32. **Local fast-forward.** The lease records `base_sha` (older leases fall back to the merge base). The
    default branch must point at it exactly. Checked out in the main tree → `git merge --ff-only` there
    (git refuses to overwrite local changes, including untracked files in the way); checked out in
    another worktree → refused; not checked out → `git update-ref <ref> <head> <base>`. The garden branch
    is then deleted with `update-ref -d` against the merged head. The headless supervisor's finish takes
    the same path, so with `ff` an unattended run can move a clean, checked-out default branch: that is
    D-039's intent. The user's own `post-merge` hook runs as for any merge.
33. **Capture's related shards** must share at least two of the text's distinctive words in their indexed
    text (one for a one-word text), out of five times the requested number of candidates. A shared-term
    count rather than a score ratio keeps the floor independent of corpus size and BM25 scale; the
    fixture's Kubernetes glossary shard matched only "down".
34. **Git environment.** `internal/gitenv` is the one list of git's hook variables; the garden's git
    runner, the protocol eval's fixture repository (git, claude, `strata check`), the perf bench's runs
    and the headless supervisor's children scrub them. `gates`' own git calls and `scripts`' `git status`
    are left alone: they are meant to act on the hook's repository.
35. **Not done here.** `file-inbox` tasks are not marked legacy by capture date; this repository's config
    does not set `write_time_since` (the owner's call, with W-5's dogfood); `garden-plan` latency on the
    10k corpus is unchanged at p50 (2183 ms against a 2197 ms baseline; budget 5 s).

**W-4 (2026-11-28)**

36. **The block.** §3 is "Capture and file", §7 calls `/garden` maintenance and says stop and commit
    block on the session's own unfinished knowledge. It grows from 51 to 57 lines (3117 → 3673
    bytes; ~80 is the ceiling). The marker stays `v1`: `strata upgrade` replaces the body whatever the
    marker's version, which names the marker format only. The block cites the exact
    `<!-- fill: … -->` marker rather than `<!-- fill -->`.
37. **Spec 08 §2 had drifted** (its §6 described the project record family's profiles, which are not
    implemented; the runtime line and template path differed). It now prints the block as rendered for
    a default instance, and `TestClaudeBlockMatchesSpec` fails on any difference. The profile wording
    is kept below it as a pending note for when 05 §3/§7 ship.
38. **`shards:` lists count as inbound links** for `link/orphan` and `fix-orphan` alike (one rule,
    `corpus.Reach`; this reverses the `shards:` half of note 30): a playbook's, a project.md's (not
    plan or handoff files) and a script manifest's (any status; archived sources never count).
    `supersedes`/`superseded_by`, `compatible_with` and `distinct_from` still do not rescue. In this
    repository's and the test fixtures' corpora two legacy orphans stop being orphans.
39. **`/file`** validates only that an item and exactly one outcome are given and passes the rest to
    `strata file`. The plugin's error rendering keeps only the first `strata:` stderr line, so a
    refused create (exit 2) gets the "extend, or `--distinct-from`" guidance appended by the plugin.
    `strata file` was not yet in the permissions allowlist; it is now (note 23).
40. **Engine texts.** The stop hook's knowledge nudge names `strata file`; `strata project close`'s
    help says to distill first. The gardener's `distill-project` task is unchanged in the engine (it
    is still planned for every done, unarchived project); the skill makes it a check-and-archive
    safety net.
41. **Scenarios** use two new assertions: `no_file_created` and `knowledge_complete`, which lints the
    run's created and changed knowledge files (hubs included) at `--stage commit`, so the write-time
    rules themselves are the judge. At `commit` every selected file is own work: a session that edits
    a legacy orphan (21 of the fixture's 38 shards are) must link it too, as it would in a real
    commit. Scenario files are now validated on load (one assertion kind each; regexes and globs
    parse).
42. **Protocol run** (claude-opus-5-5, 3 runs each, `--plugin-dir plugin`): `file-at-write` 2/3 (the
    failing run answered without capturing anything), `link-new-shard` 3/3, `defer-with-reason` 3/3,
    `no-duplicate-on-create` 3/3, `capture-gotcha` 2/3 (was 3/3; the failing run did not capture
    with `--type gotcha`), `capture-correction` 3/3 after its turn budget went from 10 to 20 (0/3 at
    10: every run hit `error_max_turns` while filing). All pass the ≥ 2/3 bar. **Capture friction is
    real:** against the 2026-11-08 run, capture-correction takes 16 turns and $0.42 per run (was 8
    and $0.23) and capture-gotcha 17–20 turns and $0.42 (was 4–7 and $0.21). Total cost $7.75 for
    21 sessions. The other ten scenarios were not re-run.
43. **Found, then fixed (note 44).** The first shard of an empty knowledge base could not satisfy
    `link/orphan` (nothing exists to link from) except through a playbook, project.md or script
    `shards:` list; a fresh instance's first `strata file --new` blocked until one existed.

**Follow-ups (2026-11-28)**

44. **First-shard exemption.** A shard is exempt from `link/orphan` when it is the only live
    public shard (active or draft, unarchived, outside the private tier): no other shard exists
    that could link to it. One rule, `corpus.SoleShardExempt`, used by `link/orphan` and by the
    gardener's `fix-orphan`, so they still agree. Private, archived and retired (deprecated,
    superseded) shards do not end the exemption; a second live public shard ends it for both, so
    the session that writes the second shard links them. Private shards are never `link/orphan`
    candidates (note 8), so the private tier needs no rule of its own.
45. **`distill-project` trusts a close-time distillation.** Note 40 left the task planned for
    every done, unarchived project. It is now skipped when project.md's `shards:` list is non-empty
    and every entry resolves to a shard (id or alias, any status; private shards count, checked
    for existence only so the plan never names them). An empty list or any unresolved entry keeps
    it, with `unresolved_shards` in the evidence; the unresolved entry also gets its own
    `fix-broken-link`. Archiving the distilled project is left to the session or the owner. The
    plan golden gains a distilled project (no task) and a half-distilled one (task and broken
    link).
46. **Full protocol run** (2026-11-28, claude-opus-5-5, all 16 scenarios × 3, `--plugin-dir plugin`,
    this branch's binary): 15/16 pass the ≥ 2/3 bar; ~$20.7 spent (gate-response twice). No budget
    was raised. **`file-at-write` 1/3** (was 2/3): both failing runs answered in 6 turns without
    capturing anything. That is instructions, not budget (25 turns) or permissions (eval sessions
    get `Bash(strata:*)`, so note 23 does not change them): the prompt is a read-only question, and
    the stop nudge (08 §4.5) fires only after code changes, gate failures or a correction, so
    nothing prompts a capture. `script-reuse` 2/3 (one run did the task ad hoc). **`gate-response`
    was a fixture bug:** its `no-print` gate ran bare `grep`, which exits 1 on a clean file, and
    since gates fail closed on a non-zero exit without findings the untouched fixture already
    failed `no-print/tool-failed`; the gate now inverts grep under `sh` (assertions unchanged),
    1/3 → 3/3. Against 2026-11-08 the older scenarios cost 10–40 % more per run (e.g.
    `script-create` 27 → 43 turns, $0.80 → $1.11; `script-new-not-mutate` $1.00 → $1.24).

