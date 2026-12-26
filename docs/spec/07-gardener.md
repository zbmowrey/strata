# 07 — Gardener

The gardener is Strata's metabolism: the process that consolidates, repairs, reorganizes, and hardens the instance — autonomously — and delivers every change as a reviewable pull request. It comes to the human only for genuine conflict, risk, or ambiguity (D-010).

## 1. Two phases

| Phase | Who | Cost | Trigger |
|---|---|---|---|
| **Deterministic** (`strata garden`) | the Go engine | free (no model calls), ≤ 5 s | every `/garden`; also its safe subset (`--auto`) at SessionStart when the index refreshes, and in CI |
| **Judgment** (`/garden`) | the `strata:gardener` subagent, driven by the plugin command | tokens | on demand via `/garden`; optionally on a schedule the user sets up; or auto-launched as a detached headless run at SessionStart when garden debt is due and `[garden] auto_launch = "on"` (§9, D-031) |

The deterministic phase does every mechanical fix itself and produces a **plan** (`.strata/garden/plan.json`) of tasks that need judgment. The judgment phase executes the plan.

## 2. Deterministic phase

`strata garden [--plan] [--auto] [--format json]`:

- no flag: run the analyses and write the plan; mechanical fixes are not applied (safe in the human's tree).
- `--auto`: apply the mechanical fixes only. At SessionStart the hook runs it **incrementally** — only when the index refresh found changes, and only for what those paths can affect (per-file normalization of changed shards, hubs when shards changed, catalogs + allowlist when scripts changed, the projects block when a `project.md` changed) — so the hook stays within its 300 ms budget.
- `--plan`: apply the mechanical fixes and write the plan (what `/garden` runs inside its worktree). Requires the run lease (§9.2); exit 6 when another run holds it.

**Instance checks (D-042).** An instance can add its own checks to the plan with `[[garden.checks]]` entries in `.strata/config.toml` (`name`, `run`, `timeout`, `priority`, `note`; [09](09-cli.md) §6), for example a retrieval gate suite that catches a content change degrading search. They run only when the plan is written: `--plan`, and `garden start`/`garden launch`, which build it in the worktree. `--auto` never runs them (SessionStart stays fast); the read-only analysis lists each as "not run (runs with --plan)" (`checks[].status = "not-run"` in json). Each check runs with `sh -c` in the instance root, one after another, under its `timeout` (default 10m; the whole process group is killed), with `STRATA_GARDEN=1` and `STRATA_NO_AUTOLAUNCH=1` in its environment. Exit 0 plans nothing. A non-zero exit or a timeout plans one `instance-check` task. The plan's `checks` list records every outcome (`pass`, `fail`, `timeout`) with its duration. **Trust:** the commands come from the instance's own config, the same trust as the gate commands in `.strata/gates.toml` ([06](06-gates.md)): anyone who can change the config can already run code through a gate, so the engine runs them without asking. Review config changes as you review code.

Sessions the gardener starts set `STRATA_GARDEN=1`; the `pre-edit` hook then refuses writes under `knowledge/_private/`, and the analyses never read the private tier.

**Auto-applied mechanical fixes** (`--auto` applies them in the working tree; within `/garden` they are applied in the garden worktree):

- Rebuild/refresh the index; prune telemetry past retention.
- Regenerate hubs, script catalogs, the `.gitignore` projects block, the permission allowlist (not when `[hooks] wire = false`).
- Fix broken wikilinks with an unambiguous target (renamed id present in `aliases`; single trigram match ≥ 0.9).
- Normalize frontmatter (key order, date formats, tag case, trailing whitespace) — content-preserving.
- Remove fixed findings from gate baselines; delete empty baselines older than 14 days.

**Analyses → plan tasks:**

| Task type | Class | Detection | Default risk |
|---|---|---|---|
| `file-inbox` | lapse | each `_inbox/` item (deferred or abandoned by its session; evidence carries a `deferred` reason) | low |
| `merge-duplicates` | reconciliation | title/alias trigram similarity ≥ 0.8 **or** body MinHash Jaccard ≥ 0.6 between two shards (`evidence.signal: lexical`), **or** stored-embedding cosine ≥ `[dupes] dense_threshold` (default 0.88; `signal: dense`, a *possible* duplicate to compare, at most `max_dense_tasks` per plan, closest first); never a pair listed in `distinct_from`, nor one differing by negation unless its bodies match | low (medium if either is `user-stated`) |
| `split-oversize` | lapse | size-limit warnings/errors | low |
| `fix-orphan` | lapse | shard nothing makes reachable, counted as `link/orphan` counts ([06](06-gates.md) §2.2): wikilinks from live shards, playbooks and project files, and `shards:` lists of playbooks, project.md files and script manifests; hubs, inbox items, questions, archived files and other frontmatter references (`supersedes`, `superseded_by`) do not count; the only live public shard is exempt. D-033's age gate (`[garden] orphan_min_age_days`, default 30) applies only to legacy shards, created before `[garden] write_time_since` (D-038), which carry `evidence.legacy: true` | low |
| `reverify-drift` | validation | source drift: an active shard has a `kind: file` source ([02](02-knowledge.md) §2.1) whose file changed since the source was recorded, or no longer exists. A source with a `hash` drifts when the file's current content hash differs (the working-tree file, or the blob at the rev for `<dir> <rev>:<path>`): a change on the `at` day counts, a touch or an identical rewrite does not. A source without one drifts when the file changed after its `at` date (same day is not drift). For a cited markdown file with frontmatter a change confined to the frontmatter is not drift (R-83): the hash covers the body only, and when the recorded version can be found in the file's git history (the newest of its last 50 versions whose raw bytes or body hash to the recorded `hash`, or without a hash the last version committed on or before `at`) and its body equals the current one, the source is not flagged. One task per shard; `evidence.sources` lists each drifted source as `{ref, at, via, …}` with `via` = `hash` (plus `hash`, the recorded one, and `current`), `git` (plus `last_change`: last commit touching the path, `git log -1 --format=%cs [<rev>] -- <path>`), `mtime` (plus `last_change`; outside a git work tree, or untracked) or `missing` (the file is gone, hashed or not; a working-tree path that the checkout lacks is first looked up as an untracked file of the main work tree, which a garden worktree never has, and then on `origin/HEAD`, where it counts when neither `HEAD` nor the merge base has it, or when only the merge base has it and `origin/HEAD` has since deleted it and added it again, so a file that only the branch deleted stays `missing`; it is judged by what is found there, and `read` names that file, which `strata sources stamp` reads too) or `directory` (a hashed source whose path is now a directory: a hash is only recorded for files, so a folder replaced the file, and the suggested action says to cite the file in it); when a source drifted by hash the suggested action ends with re-stamping (`strata sources stamp <id>`); a glob or brace-list source ([02](02-knowledge.md) §2.1) is judged as the set of files it names and gives one entry, with `files` (how many it names now) and `changed` (up to 10 names of files that changed after `at`, were added or removed, or are missing; with a `hash`, a change on the `at` day itself is flagged but not named); `missing` then means that a listed file, or every match of a glob, is gone, and `read` is not given; `evidence.unresolved` lists refs that could not be resolved (placeholders `<`, free text, a glob that matches nothing and never did or only directories, a set over the limits of [02](02-knowledge.md) §2.1, an unknown rev), which are never flagged. A `<name>@<semver>:<path>` source (a file in a published package version) cannot drift and appears in neither list. Read-only (stat, read, `git log`, `git cat-file`), cached per (repo, rev, path) and probed in parallel; plan-only, never part of per-edit lint. `[garden] source_drift` (default `true`) turns it off. Planned before `reverify-stale` because a changed file is concrete evidence, where age is only a prior | medium |
| `reverify-stale` | validation | stale per [02](02-knowledge.md) §7; includes `verify.script` if present. Without a script the suggested action asks, as for `reverify-drift`, for two readers blind to each other: `verified_at` moves only when both find every claim true | low (high if verification fails on `user-stated`) |
| `instance-check` | validation | a `[[garden.checks]]` command exited non-zero or timed out (above). Target `check:<name>`; evidence `{check, command, exit_code (or "timeout"), duration, output_tail (last 4 KB of combined output), note}`; the suggested action is the check's `note` | the check's `priority` (default medium) |
| `archive-cold` | patterns | cold per [02](02-knowledge.md) §7 | low |
| `archive-expired` | retirement | public shard past its `expires` date, any status but `superseded` and `archived` | low; user-stated too (D-037) |
| `archive-superseded` | retirement | `status: superseded` with `updated` more than `[garden] superseded_grace_days` (default 30) ago | low; user-stated too (D-037) |
| `aging-draft` | retirement | `status: draft` with `updated` more than `[garden] aging_days` (default 90) ago | → question |
| `aging-deprecated` | retirement | `status: deprecated` with `updated` more than `aging_days` ago | → question |
| `review-flag` | validation | a document readers reported with `strata flag <id> unclear\|contradicts\|stale "<why>"` in the last 90 days and nobody has closed with `strata flag <id> resolved "<what was done>"` (a later flag reopens it; a missing or archived document plans nothing). Flags are local telemetry events (`flag`: `id`, `kind`, `why` ≤ 300 chars), so they need `[telemetry] enabled`; they stay in the raw log for the 90 days whatever `[telemetry] retention` is ([01](01-architecture.md) §8). Evidence `{path, flags, sessions, kinds, reasons (latest 3), last}`; ranked by flag count | low |
| `fill-gap` | patterns | zero-result queries recurring ≥ 2× in 30 days | low |
| `distill-project` | housekeeping | project done (not archived) whose project.md `shards:` list is empty or has an entry that resolves to no shard (by id or alias, either tier; evidence `unresolved_shards`); a non-empty list that resolves in full means the session distilled at close ([14](14-write-time-knowledge.md) §7) and plans nothing. Also `_adhoc` log entries > 30 days old | low |
| `promote` | patterns | see §4 | varies |
| `scriptify` | patterns | `bash` telemetry: same normalized command hash ≥ 10× across ≥ 3 sessions on ≥ 3 days, program not in the skip list, not dismissed; the top 5 by sessions × repeats (`[garden.scriptify]`) | low |
| `fix-broken-link` | validation | ambiguous broken links | medium |
| `resolve-conflict` | validation | two active claims (`fact`, `standard`, `gotcha`) about the same code or topic (a shared `applies_to` glob, or the same domain and topic with ≥ 2 shared tags) that hold two statements making the same claim and disagreeing (see *Conflict detection* below; confirmed by the agent). Sharing a topic is not enough. A pair is not raised when either shard lists the other in `compatible_with`; resolving a false positive adds each id to the other's list, so the review persists across runs and clones. Evidence: `titles`, the two `claims` and `differs` (`polarity` or `value`) | high |
| `apply-answer` | reconciliation | `_questions/` items newly `answered` | low |
| `stale-project` | housekeeping | active project, no log activity in 30 days | → question |
| `deprecated-script-removal` | housekeeping | deprecated script, 0 runs in 90 days (raw `script_run` events, and the per-script run counts of days past the retention) | low |
| `bench-grow` | patterns | resolved `fill-gap` tasks → new bench queries | low |

**Classes** ([14](14-write-time-knowledge.md) §6, D-038). The gardener is a maintenance pass: *retirement*, *validation*, *reconciliation*, *patterns* and *housekeeping*. The *lapse* tasks are write-time work a session left unfinished (filing, linking, splitting); the gardener still does them as a safety net, and the digest counts them under **Write-time lapses** with a target of zero (§6). Retirement archives with `strata archive` (never deletes) as plan tasks, not mechanical fixes, so `garden --auto` in the human's tree never retires anything. `aging-*` tasks are always questions.

Each task: `{id, type, class, risk, targets[], evidence{…}, suggested_action, rank?, escalate?}`; the plan adds `classes` (tasks per class) beside `counts` (tasks per type). Plan output is deterministic and diffable: tasks sorted by the table order above, then `rank` (highest first; only `merge-duplicates` and `scriptify` set it), then id; ids are `<type>:<targets joined by +>` (qualified with `#<detail>` when one target has several tasks of a type, e.g. `fix-broken-link:api-retries#old-id`). Telemetry-derived targets are `query:<normalized query>` and `bash:<hash>`; project targets are `project:<slug>`. A type listed in `[garden] escalate` gets `escalate: true` and risk `question`.

Implementation notes (v0.1): duplicate titles use trigram Dice over lowercase titles via an inverted index (trigrams shared by > 400 titles are skipped), plus "alias equals the other's id"; bodies use 64-permutation MinHash over single words (the set of distinct words; 3-word shingles, used before, missed 85% of copies with 1 word in 10 changed, know L-036) with 16×4 LSH banding; a pair whose title and summary differ by negation is a `resolve-conflict` candidate, not a duplicate, when it matches by title or embedding only; a body match stands and is reported on its body score alone (know R-58: before, 38 of 100 verbatim copies of know shards filed under a neutral title went unflagged; after, 100 of 100, no new finding on know, and 20 of 20 seeded same-body negated twins still reach `resolve-conflict`). The detector (`textsim.Dupes`) is shared with the `dup/candidate` lint rule and `strata new shard` (D-016); template placeholders are stripped before comparison. The dense signal is used by the gardener, `strata new shard`, `strata file --new` and `strata capture`; the lint rule stays lexical (a hook cannot afford to load the model to re-embed an edited shard, and a possible duplicate is not a gate failure). `archive-cold` and `deprecated-script-removal` are only judged when telemetry reaches back over the whole window (a new instance has no usage history). `fill-gap` needs the zero-result query in telemetry (`[telemetry] store_queries`); `bench-grow` = a former gap query that now has results and is absent from `.strata/bench/retrieval.yaml`. Link repair rewrites only wikilinks with exactly one candidate at Dice ≥ 0.9 over ids; frontmatter link fields become tasks.

**Conflict detection.** Each claim's title, summary sentences and body lines (fenced code and headings skipped) are split into statements at sentence ends, semicolons and commas, so a second clause's negation does not cancel the first's. A statement keeps its content words (lower-cased, plural -s folded, articles, prepositions, auxiliaries, modals and quantifiers dropped; a code span is one opaque word; wikilinks and § section references dropped), its values (a token with a digit, with the next content word as its unit) and its polarity (odd or even count of negation words — `not`, `never`, `no`, `without`, `…n't` — and negative antonyms such as `disabled`, `optional`, `forbidden`, `after`, each folded onto its positive member; `after` before a number with a unit of time, as in "expire after 5 minutes", states a duration and is left out). Two statements make the same claim when they share at least `[garden] conflict_min_shared_words` (default 3) content words and either at most `conflict_max_word_diff` (default 1) words are in only one of them, or one holds all the other's words plus at most `conflict_max_extra_words` (default 3, a qualifier such as "between runs"); a swapped word ("job start" against "job payloads") is a different claim. They disagree when their polarity differs, or when each holds a value the other lacks in one unit class. Known time, size and percent units (also attached: `30s`, `80%`, `7-day`) are converted to a base unit first, so "60 minutes" agrees with "1 hour" and "23 hours" does not agree with "1 day". Sizes are equal when they match in 1024s or in thousands ("2 GB" with "2048 MB" and "2000 MB"), and a month or a year may be 5% off a fixed unit, since its length varies ("30 days", "1 month"). `10,000` is one number; `80,443` after a word such as "ports" is two. "After" before a number with a unit of time ("expire after 5 minutes") states a duration and does not flip polarity; before a clock time, a date or a count it does. Any other word after a number is a counted noun and is compared only with itself (3 nodes, 5 nodes), and a bare number only with a bare number. So "ports 80 and 443" agrees with "port 443" and "120 seconds" does not clash with "200 MB". Differing values are not raised when the statements name different attributes: each holds a counterpart of the other's qualifier (connect/read/write/idle, staging/production, primary/replica, access/refresh and the like; the `qualifiers` list, compared after synonyms such as prod/production and max/maximum are folded onto one word), or one value is an interval and the other a run time or a lifetime ("rebuilt every 24 hours", "a rebuild takes 40 minutes"). A value pair may also be reworded ("remembers idempotency ids for 36 hours" against "idempotency window is 60 hours"): two statements of equal polarity that each state a value *with a unit* the other lacks, in one unit class, are raised when they share at least two content words and at least 40% of their distinct content words, unless they differ by one word swapped in place ("read timeout" against "write timeout"), which names another thing. On know's L-189 corpus this plans 5 of 6 reworded value pairs (before: 0) with no new false conflict; on know itself (686 claims, 9,285 related pairs) it adds one pair to 11, a false one. On the 40 pairs of an independent review (know ERG-1732, the `review-` pairs of the fixture, chosen to be hard) it plans 10 of 18 contradictions and 6 of 22 non-contradictions; before units, `after` and attributes were handled, 9 and 10. On 40 pairs written blind to the rule by a model asked to reword freely (know ERG-1734), it plans 1 of 18 contradictions and 0 of 22 others (before synonyms were folded, 0 and 0). The rule finds notes that share vocabulary, not free paraphrase. A record code is not a value: "Evidence grade: L-096 C" and "Evidence grade: L-104 C" do not disagree. A code is an upper-case prefix and a number whose prefix carries at least 10 different numbers across the instance's claims, so AES-128 still clashes with AES-256. Codes joined into one word ("L-001/L-002", "L-032/033", "A-01..A-12", also with `+`, `–` or `…`) are codes when every part is one; a bare number after a code takes its prefix. The other values and the polarity count as before, so "60 seconds (ERG-12)" clashes with "90 seconds (ERG-34)"; what this gives up is a contradiction about which record something points to ("tracked in R-76", "tracked in R-83"). On know (2026-12-24) it takes the plan from 34 conflicts to 5. What stays out of reach: synonyms ("purged after 400 days", "retention is 90 days") and scopes named by other words (unit tests, browser tests). No model or network is used. Before this rule a pair was raised when the whole title+summary of exactly one side held a negation word and the titles shared two words; on the testbed instance that planned 889 tasks (compatible_with ignored), none of a reviewed 25 a contradiction, while finding 9 of 40 planted contradictions (and 7 of 22 non-contradictions). The statement rule plans 10 there (0 of the 25) and finds 39 of 40 planted contradictions in `engine/internal/garden/testdata/conflicts.json` (0 of 22 topic-similar non-contradictions); the 10 held-out pairs written after tuning scored 8 of 10 before one unit fix. Lexical matching misses contradictions that need reasoning ("consumers must be idempotent because messages are redelivered" against "messages are never redelivered").

**Dense duplicate candidates.** Paraphrased duplicates share few trigrams and shingles, so the detector also compares the embeddings the index already stores (one vector per shard, [embeddings](../embeddings.md)): a pair of live shards whose cosine is ≥ `[dupes] dense_threshold` is a candidate. The plan embeds nothing: it reads stored vectors, a shard without one is compared lexically only, and with no vectors, `search.dense = "off"` or `dense_threshold = 0` the rules are the lexical ones, silently. A garden worktree starts with an empty index, so the plan reads the main instance's vectors when its own index has none. `distinct_from` and the negation exclusion apply as they do to title pairs. A task's evidence carries `signal` (`lexical`, `lexical+dense` or `dense`), the `cosine`, and for a dense-only pair `linked` (one already links to the other, usually a deliberate sibling). Lexical pairs sort first, then dense-only pairs by cosine; beyond `max_dense_tasks` (default 10) the rest are dropped with a plan warning. A dense-only task reads "possible duplicate (embedding cosine 0.91): compare, then merge or declare distinct_from": the gardener never merges one unread, and a pair found distinct gets `distinct_from` so it does not return. The default 0.88 was chosen on a 693-shard instance (239,778 pairs: 0 at ≥ 0.95, 2 at ≥ 0.92, 4 at ≥ 0.90, 12 at ≥ 0.88, 45 at ≥ 0.85; 9 candidates after the exclusions); precision at that threshold is not yet measured, so treat it as a starting point. The scan is exact over every pair (about 0.1 s at 700 shards; it grows with the square of the shard count).

**Scriptify candidates.** A plan that lists every command repeated three times buries the rest (185 of 244 tasks on one instance), so the bar is high and the list short. A normalized command is a candidate when it ran `min_repeats` times (10) in `min_sessions` sessions (3) on `min_days` distinct days (3), its program (`first_token`) is not in `skip` (navigation and inspection such as `cd`, `ls`, `cat`, `git`, `grep`, `rg`, `find`, `sed`; script runners such as `go`, `python3`, `node`, `make`, `just`; `strata` itself is always skipped, so commands already run through `strata run` never count), and its typical length is at least `min_length` bytes (20). Candidates are ranked by sessions × repeats and the plan keeps `max_tasks` (5; 0 plans none). Evidence: `first_token`, `count`, `sessions`, `days`, `typical_length`. **The task cannot show the command**: telemetry stores a hash and the program name, never the command ([01](01-architecture.md) §8, [11](11-security.md) §6), so a scriptify task is a prompt to recognise a habit, not a specification. The gardener writes the script when it knows which command this is and otherwise dismisses the task. Two limits follow from the same rule: a compound command is filed under its first program (`cd repo && kubectl …` counts as `cd` and is skipped), and telemetry lives in the main tree, so these tasks appear in `strata garden` there and not in a garden worktree's plan.

**Dismissals.** `strata garden dismiss <task-id> [--reason "…"]` records a scriptify task in `.strata/garden/dismissed.jsonl` (one `{id, at, reason}` line; local and gitignored like the telemetry it judges; written to the main instance even from a garden worktree). A dismissed task is never planned again and the next candidate takes its place; deleting the line brings it back. Only `scriptify` tasks can be dismissed: every other task is resolved by changing the knowledge base (`distinct_from` for duplicates, `compatible_with` for conflicts).

## 3. Judgment phase (`/garden`)

The plugin's `/garden` command runs:

1. **Lease.** Acquire the run lease `.strata/garden.lock` (one garden at a time per repo, §9.2). A live lease → stop with a message; an expired one → resume that run instead of starting a new one (§9.3).
2. **Plan.** `strata garden --plan --format json`. If the plan is empty and no mechanical fixes were applied, report "garden is tidy" and stop.
3. **Worktree.** Create a git worktree at `.strata/worktrees/garden-<YYYYMMDD-HHMM>` on a new branch `garden/<YYYYMMDD-HHMM>` from the default branch's latest remote head. The human's working tree is never touched (D-011).
4. **Execute.** Spawn the `strata:gardener` subagent in the worktree with the plan; it is pinned to `[garden] model` (default Opus, effort `[garden] effort`, default `medium`; D-032) whatever model the calling session runs. It records each task's outcome with `strata garden task` (§9.3), which also refreshes the lease heartbeat. It works task by task under the autonomy matrix (§5), using the same CLI, scripts, and gates as any session.
5. **Commit.** One commit per task category, conventional style: `garden(knowledge): file 7 inbox items`, `garden(scripts): add find-leaked-fixtures`, `garden(gates): promote fixture-teardown rule (advisory)`. Each body lists task ids and evidence. Attribution trailers per the repository's convention.
6. **Verify.** `strata check --all` (all blocking gates green) and `strata bench retrieval` (MRR must not drop by more than `[garden] bench_tolerance`, default 0.02; recall@5 must not drop). Failures → fix or drop the offending commit (revert within the branch) and record why in the digest.
7. **PR.** Push the branch; open a **draft** PR via the forge adapter with the digest (§6) as the body. When verification is green and all commits are in, **mark the PR ready for review** (`gh pr ready` / Forgejo equivalent). The human reviews and merges; the gardener **never merges** (D-011). In a repository without an `origin` remote there is nothing to push to: `finish` keeps the branch for local review, saves the digest as `digest.md` in the run directory, releases the worktree and lease, and records the outcome `local` (which counts as a finished run for garden debt). With `[garden] local_merge = "ff"` (default off; D-039) it first tries to fast-forward the default branch to the garden branch, only when the default branch still points at the run's base (`base_sha` in the lease): with `git merge --ff-only` in the main tree when the branch is checked out there (git aborts rather than overwrite local changes), with `git update-ref` against the expected old value when it is not checked out, and not at all when another worktree has it checked out. Success removes the worktree, deletes the branch and records `local-ff` (a finished run); any refusal falls back to `local` and says why. Nothing is forced, and the gardener's commits stay separate, so `git revert <base>..<head>` undoes them. `Start` skips the open-PR lookup in that case. `finish` and `abort` also work from inside the garden worktree; they resolve the main instance through the worktree's fence.
8. **Escalate.** Questions raised (§5) are written to `knowledge/_questions/` in the branch and listed at the top of the PR body.
9. **Clean up.** Remove the worktree; release the lock; emit a summary to the session (and status line).

**Engine helpers.** Steps 1–3 and 7–9 are engine commands so the plugin stays a thin client (lease, resume and launch are specified in §9):

- `strata garden start [--launcher manual|headless] [--format json]` — acquires the lease (§9.2; live → exit 6; expired → exit 6 with the hint `strata garden resume`), fetches `origin/<default>` when a remote exists, adds the worktree and branch, runs `garden --plan` inside it, drops tasks whose evidence paths are touched by open garden PRs (`forge.FindOpen(branch_prefix)`), and commits the mechanical fixes as `garden(fixes): …`. Output: `{"v":2,"run":id,"fence":n,"tidy":bool,"worktree","branch","base","plan_file","counts":{…},"tasks":n,"skipped":[ids],"open_prs":[{number,url,branch}]}`. When tidy (no tasks, no fixes) it cleans up itself.
- `strata garden finish [--fence N] [--title T] [--body-file F] [--no-ready] [--format json]` — from the main tree. The supervisor and the plugin pass the fence they got from `start`/`resume`; a stale one is refused with exit 7 (§9.2). First looks for an open PR on the branch and reuses it, so a retried finish is safe. If the branch has no commits beyond the base it cleans up and reports `nothing to propose`; otherwise pushes the branch, opens a **draft** PR via the forge adapter with the digest as the body, marks it ready unless `--no-ready`, removes the worktree and the marker. Missing forge CLI → pushes and prints the compare URL. Output: `{"v":1,"pr":{number,url},"compare_url":…,"ready":bool}`.
- `strata garden abort` — removes the worktree, deletes the unpushed local branch, removes the lease and marks the run `aborted` in history. Explicit only: nothing calls it automatically on a run that has commits.
- Hooks treat any instance rooted under `.strata/worktrees/garden-*` (or `STRATA_GARDEN=1`) as a gardener session (private-tier guard).

If a previous garden PR is still open: the new run bases on the default branch, and skips tasks whose targets are touched by the open PR (to avoid conflicting PRs), noting them in the digest.

## 4. Promotion (hardening the ladder)

| From → to | Signal | Action |
|---|---|---|
| inbox → shard | always (filing) | create/merge shard |
| correction → gotcha | correction `occurrences` ≥ 2 | convert to `gotcha` with Symptom/Cause/Fix |
| shard → playbook | `howto` exceeding size limits, or ≥ 3 shards consistently `show`n together (telemetry co-access) | draft a skill linking the shards |
| shard/howto → script | `scriptify` signal; or a `howto` whose steps are all commands | write the script per [04](04-scriptorium.md) §9 |
| gotcha/standard → gate | `occurrences` ≥ 3; or `standard` with `## Enforcement: none yet`; or recurring gate-adjacent failures | write the rule (semgrep/lint config/strata lint rule), add to `gates.toml`, link `gates:` both ways |
| gate advisory → blocking | the codebase has had zero findings for the gate for 7 days, or all findings are auto-fixable in the same PR | flip `blocking = true` |

Every promotion links both directions (shard ↔ script/gate) so the ladder is navigable.

## 5. Autonomy matrix

### 5.1 Acts autonomously

- Filing the inbox; merging duplicates (non-`user-stated`); splitting oversize shards; fixing orphans and links; regenerating derived files.
- Re-verifying stale shards and updating `verified_at`, or correcting `observed`/`inferred` shards when evidence (script output, code, sources) contradicts them.
- Archiving cold shards (never deleting them).
- Distilling project logs into shards.
- Writing **new** scripts (all gates green, tests included); extending `owner: gardener` scripts additively.
- Adding gates under the ratchet rule (§5.2); flipping advisory → blocking when the codebase is clean.
- Growing the bench with resolved gap queries.
- Removing deprecated scripts with zero usage.

### 5.2 The ratchet rule for new gates

A gardener-added gate may be `blocking` immediately only if the current codebase produces zero findings, or every finding is auto-fixed within the same PR. Otherwise it lands as `blocking = false` (advisory) or with a baseline, and is flipped later (§4).

### 5.3 Escalates (raises a question; does not act)

- Any change that would overwrite, contradict, or delete a `user-stated` shard.
- Conflicts between two sources of equal or higher trust that no script/code inspection can settle.
- Deleting anything other than exact duplicates or zero-usage deprecated scripts.
- Modifying a `user`-owned script, or changing any script's interface, output contract, or side-effect class.
- Anything involving a `network` or `destructive` script's behavior.
- Anything touching `knowledge/_private/` (the gardener does not read the private tier at all).
- Closing or pausing a project.
- A new gate that would block and whose findings cannot be mechanically fixed.
- Any task where the agent's own confidence is low after investigation — ambiguity is a valid reason to ask.

Instances may tighten (never loosen beyond this) via `[garden] escalate = [...]` in config.

## 6. Digest (PR body)

```markdown
## Garden 2026-11-08 06:00

**Needs you:** 1 question → knowledge/_questions/q-20261108-fixture-scope.md

| Area | Changes |
|---|---|
| Knowledge | filed 7 inbox items (3 new shards, 4 merged), merged 2 duplicates, split 1, archived 4 cold |
| Corrections | 2 shards corrected from evidence (links) |
| Scripts | + find-leaked-fixtures (read-only, Python — justification: AST) |
| Gates | + semgrep:fixture-teardown (advisory; 3 existing findings) |
| Bench | MRR 0.84 → 0.86 · recall@5 0.95 → 0.96 · +3 queries |

### Learned this cycle
- [[pytest-fixture-teardown]] — Session-scoped DB fixtures leak connections unless torn down.
…
### Skipped / deferred
- merge `a` + `b`: both user-stated → question raised.
```

The engine renders the digest at finish (§9.3) from the gardener's summary and the run's ledger: a status line, then **Questions raised**, **Retired** (archive-expired and archive-superseded tasks done, user-stated ones flagged, D-037), **Done**, **Skipped / deferred**, and always a **Write-time lapses: N (target 0)** section ([14](14-write-time-knowledge.md) §6): the run's lapse-class tasks by type (`file-inbox`, `fix-orphan`, `split-oversize`; legacy and deferred noted) and the *abandoned stops* it covered, i.e. lines of `.strata/garden/lapses.jsonl` recorded after the previous finished run started and before this one did, each with its session, rules and paths. A non-zero count means a write-time rule or skill has a gap; the gardener records it as a finding for the engine.

## 7. Scheduling

`/garden` is the interface. Strata does not install schedules itself. The user may ask Claude to create a scheduled task (cloud routine or local cron/loop) that runs `/garden`; the `strata-garden` skill documents how. The deterministic subset (`strata garden --auto`) is cheap enough to run at SessionStart (configurable; default on) and in CI (report-only).

**Auto-launch (D-031, amends D-018).** An instance may opt in with `[garden] auto_launch = "on"` (default `"off"`; the engine repo sets it on). The SessionStart hook then launches a detached, headless garden run when garden debt is due (§9). This is not a schedule: nothing runs while no session starts, it is driven by measured debt, and it fires at most `[garden] launch_per_day` times a day. Its output is still a PR the human reviews (D-011).

## 8. Forge adapter

`internal/forge` abstracts PR operations: `CreateDraft`, `MarkReady`, `Comment`, `FindOpen(prefix)`. Implementations: `gh` (GitHub) and `tea` (Forgejo/Gitea), selected by `[garden] forge = "auto"|"github"|"forgejo"` (auto = inspect the `origin` remote host). The adapter shells out to the CLI (no tokens handled by Strata). Missing CLI → the gardener pushes the branch and prints the compare URL instead.

Implementation notes (Phase 9): `gh` runs `gh pr create --draft --head --base --title --body`, `gh pr ready`, `gh pr comment --body`, and `gh pr list --state open --json number,url,headRefName,files` (prefix-filtered in Go; `files` lets the gardener skip tasks touched by an open garden PR). `tea` runs `tea pulls create --draft …--description` (Gitea/Forgejo drafts are `WIP: `-prefixed titles), `tea pulls edit --ready <index>`, `tea comment <index> <body>`, and `tea pulls list --fields index,url,head --output json` (no file list). A missing CLI is the typed `forge.ErrNoCLI`; the caller then pushes and prints `forge.CompareURL(remote, base, branch)` (`https://<host>/<owner>/<repo>/compare/<base>...<branch>`, from https, ssh:// and scp-style remotes).

## 9. Autonomous runs: debt, lease, resume, launch

A garden run must be able to start without a human, survive being lost (crash, killed terminal, sleep, reboot), and never run twice at once. Progress lives on disk and in git, never only in an agent's context. Decisions: D-031 (detached headless launch), D-032 (model), D-033 (orphans).

### 9.1 Garden debt

Garden debt is computed cheaply enough for the SessionStart budget (no forge calls, no plan run): the inbox directory scan, the counts in the last written plan (`.strata/garden/plan.json`), the run history (`.strata/garden/history.jsonl`, one line per attempt: `{run, attempt, launcher, model, started, ended, outcome, pr, tasks_done, tasks_left}`; local, gitignored) and the lapses file (`.strata/garden/lapses.jsonl`, one line per session whose stop hook gave up with write-time findings: `{at, session, rules[], paths[]}`; local, gitignored; [06](06-gates.md) §2.1). A lapse is *unresolved* until a run that started after it finishes.

Debt is **due** when any of:

| Signal | Default |
|---|---|
| oldest `_inbox/` item older than `[garden] debt_inbox_days` | 3 days |
| actionable plan tasks (excluding `escalate`/question tasks) ≥ `[garden] debt_tasks` | 10 |
| last finished run older than `[garden] debt_days`, and inbox, actionable tasks or unresolved lapses > 0 | 7 days |

A plan generated before the last finished run is spent and contributes no tasks. An instance with no finished run is judged on the first two signals only, so a single fresh capture never triggers a garden.

`strata status --format json` reports `garden_debt: {due, reasons[], inbox, inbox_oldest_days, tasks, lapses, last_run_days}`. The session-start line and the status line show it (08 §4.1, §5.3).

### 9.2 The run lease

`.strata/garden.lock` is a lease, not a bare marker (JSON, `v: 2`):

```json
{"v":2,"run":"20261114-1210","fence":3,"attempt":2,
 "owner":{"pid":48211,"host":"zm-mbp","launcher":"headless","model":"opus","session":"…"},
 "started":"…","heartbeat_at":"…","ttl":"30m",
 "branch":"garden/20261114-1210","worktree":"/abs/.strata/worktrees/garden-20261114-1210-a2",
 "base":"main","base_ref":"…","plan_hash":"…"}
```

- **Mutation.** Every read-modify-write of the lease (acquire, heartbeat, takeover, release) happens under a short-held mutex: the exclusively created file `.strata/garden.lock.mu`. Waiters poll for up to 2 s, then exit 6. A mutex file older than 10 s is debris from a crashed holder and is removed. This works where flock does not (the engine's flock is a no-op on Windows).
- **Acquire.** Under the mutex: no lease → write one (`fence 1`, `attempt 1`). Present and live → exit 6. Present and expired → exit 6 with the `strata garden resume` hint.
- **Live** means `now − heartbeat_at < ttl` (`[garden] lease_ttl`, default 30 min). On the same host, a dead `owner.pid` also makes the lease expired, without waiting for the ttl.
- **Heartbeat.** Every `strata` command whose instance root is the run's worktree refreshes `heartbeat_at` (atomic temp-file + rename) when its fence matches. The heartbeat therefore measures *progress*: a hung agent stops producing it, no matter how long its process lives. The headless supervisor (§9.4) does not heartbeat on its own behalf.
- **Fence.** A number that increases on every takeover. The worktree's fence (`{run, main, fence}`) lives in its git directory (`.git/worktrees/<name>/strata-garden.json`, found through the worktree's `.git` file). Git never tracks it, the gardener's `git add -A` never sees it, and it disappears with the worktree. Every gardener write through the engine (`garden task`, `garden --plan`, `garden finish --fence N`) is refused with **exit 7** when its fence is not the lease's current fence. Commits go through the worktree's git pre-commit hook (`strata check --staged`), which applies the same fence check, so a stale gardener's commit is aborted. Resume also removes the stale worktree (§9.3). A gardener that wakes up after its lease was taken over cannot write, so two gardeners never commit to the same branch.
- **Takeover.** Under the mutex, the taker re-reads the lease, confirms it is still expired with the same fence, and writes the new lease (`fence+1`, `attempt+1`, new owner) by atomic rename. Two takers therefore serialize: the second sees a live lease.
- **Scope.** The lease is local to one clone (gitignored). Across machines and clones, the open-PR check in `garden start` remains the guard: tasks touching paths in an open garden PR are dropped.

### 9.3 Durable progress and resume

Run state lives outside the worktree, in `.strata/garden/runs/<run>/`: `plan.json` (the plan at start), `progress.json` (`{task_id: {status: pending|in_progress|done|skipped|escalated, tries, note}}`), the run log, `verify.json` (the last verification result) and any salvage patches. Losing the worktree loses only uncommitted edits. The PR digest (§6) is **rendered by the engine** at finish from `progress.json` notes, the branch's commits and raised questions, plus an optional summary the gardener writes to `.strata/garden-summary.md` in the worktree. The gardener needs no write access outside its worktree.

- `strata garden task start|done|skip|escalate <task-id> [--note …]` updates `progress.json` and heartbeats the lease. Tasks must be **idempotent**: before acting, the gardener checks whether the target state already holds (inbox item already filed, link already fixed), so redoing an interrupted task is safe.
- `strata garden resume [--force]` (the hook and `launch` call it for an expired lease; `--force` lets a human take over a live one):
  1. Take over the lease (§9.2). If the old owner's pid is alive on this host, SIGTERM it and wait up to 10 s.
  2. Create a fresh worktree from the run's branch (`…-a<attempt>`). The branch is the durable record; the old worktree may be missing.
  3. **Salvage** uncommitted changes from the old worktree, if it still exists: apply the diff to the new worktree and run `edit`/`stop`-stage gates on those files. Clean → commit `garden(resume): salvage <n> files`. Not clean → save `runs/<run>/salvage-a<attempt>.patch` and record it in the digest. Then remove the old worktree.
  4. Reset any `in_progress` task to `pending` and increment its `tries`. A task with `tries ≥ 2` is **poison**: mark it `skipped`, raise a question citing it, and list it in the digest.
  5. Emit the same JSON as `garden start`, plus `"resumed": true` and the remaining tasks. The gardener continues from there.
- **Already pushed or PR'd.** `finish` reuses an existing open PR for the branch. A run whose PR exists and whose tasks are all settled is just finished.
- **Give up.** When `attempt > [garden] max_attempts` (default 3), the run is marked `stuck` in history with `.strata/garden/last-failure` (last log tail, poison tasks, salvage files). Auto-launch stops for this run, and session start shows `garden stuck — strata garden status`. A human resumes (`garden resume --force`) or aborts.
- `strata doctor --fix` never deletes a resumable run. Expired lease with commits or salvageable changes → report "resumable: strata garden resume". Nothing to salvage → clear the lease and remove the worktree.

`strata garden status [--format json]` shows the lease (owner, fence, attempt, heartbeat age), progress counts, the last history lines, and the debt.

### 9.4 Headless launch

`strata garden launch [--resume] [--dry-run] [--format json]` starts a detached supervisor (`strata garden supervise`, new session/process group, output to `runs/<run>/run.log`) and returns immediately. The supervisor:

1. Exits with outcome `deferred` (recorded in history, no lease taken) when ≥ `[garden] max_open_prs` (default 1) garden PRs are already open, so unreviewed PRs never pile up.
2. Runs `garden start --launcher headless`, or `garden resume` with `--resume`. Tidy → records `tidy` and exits.
3. Runs the agent in the worktree (its working directory): `claude -p <prompt> --model <[garden] model> --effort <[garden] effort> --permission-mode acceptEdits [--agent <[garden] agent>] --allowedTools <generated>`. The flags were verified against Claude Code 2.1.325. `[garden] agent` defaults to `strata:gardener`, so the plugin's agent and skills drive the session; set it to `""` when the plugin is not installed. The environment carries `STRATA_GARDEN=1`, `STRATA_GARDEN_RUN` and `STRATA_NO_AUTOLAUNCH=1`. The prompt is rendered from an engine template: the plan file, the remaining tasks and any previous verification failures, and the rule to record each task with `strata garden task`. Unattended `bypassPermissions` is refused by Claude Code, so this permission mode is the supported form.
4. **Allowlist (generated, minimal):** the instance's `perms.Allowlist` (read and capture commands, read-only scripts by id) plus `Read`, `Glob`, `Grep`, `Agent(strata:scout)`, `strata new|questions ask|questions show|garden task|scripts list|gates explain|bench retrieval|archive|supersede|hubs|sources stamp`, and the local git subcommands `status|diff|log|show|add|commit|mv|rm`. The read-only scout is the one subagent a headless gardener may start: the two blind readers a note needs before a stamp. `Edit`/`Write` are deliberately *not* allowlisted: `acceptEdits` approves edits inside the working directory (the worktree) only, so an edit elsewhere needs a prompt that a headless run cannot answer. There is no `git push`, no forge CLI and no `strata garden finish|abort|resume`: publishing is the supervisor's job.
5. Kills the agent when the lease heartbeat is older than `lease_ttl` (hung) or the run exceeds `[garden] max_run` (default 90 min). Records outcome `timeout`. A later session resumes the run.
6. On agent exit 0 with no `pending` tasks: runs verification (§3 step 6) by calling the `strata` binary itself in the worktree (`check --all`, `bench retrieval`). Green → `garden finish --fence <n>` with the rendered digest; records outcome `pr` and the PR number. Red → writes `runs/<run>/verify.json`, records `failed-verify` and publishes nothing. The resumed run's prompt starts with the verification failures, so the gardener fixes them or drops the offending commit (§3 step 6). On any other exit: records `failed` and leaves the lease to expire, so the next session start resumes it.

The supervisor never merges (D-011), and it is the only process that pushes.

### 9.5 SessionStart decision

The `session-start` hook (08 §4.1) runs this within its 300 ms budget. Launching forks the supervisor and does not wait for it.

1. Skip entirely in gardener sessions (`STRATA_GARDEN=1` or a root under `.strata/worktrees/garden-*`), when `STRATA_NO_AUTOLAUNCH=1` (set by `bench protocol` and CI), and when `auto_launch = "off"`. With it off, the debt line is still printed when debt is due.
2. Lease live → print `garden ▸ running <age> (<n>/<m> tasks) — strata garden status`.
3. Lease expired, run not stuck → `garden launch --resume`; print `garden ▸ resuming run <id> (attempt <k>)`.
4. Run stuck → print the stuck line; launch nothing.
5. Debt due and fewer than `launch_per_day` launches today (history) → `garden launch`; print `garden ▸ launched (<model>, <reasons>)`.
6. Otherwise print nothing about the garden.

### 9.6 Failure modes

| Failure | Result |
|---|---|
| Two sessions start at once | One wins the exclusive create; the other sees a live lease. |
| Two sessions find the same expired lease | One wins the takeover file; the other sees a live lease. |
| Agent hangs (no strata calls) | Heartbeat ages past `lease_ttl`; the supervisor kills it; the next session resumes. |
| Machine sleeps or reboots mid-run | Lease expires; pid is gone; resume salvages the worktree and continues. |
| Old gardener wakes after a takeover | Every write is fenced out (exit 7); it can no longer commit or publish. |
| Worktree deleted by hand | Resume recreates it from the branch; only uncommitted edits are lost. |
| Same task crashes the run twice | Poison: skipped, escalated as a question, listed in the digest. |
| Run keeps failing | Stuck after `max_attempts`; auto-launch stops for it; a human decides. |
| Push succeeded, PR creation failed | `finish` retries; an existing PR is reused. |
| PRs awaiting review | Launch defers while `max_open_prs` are open. |
| Forge CLI missing | As §8: push, print the compare URL, record it in history. |
