# Changelog

All notable changes to Strata. The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/);
versions follow [Semantic Versioning](https://semver.org/). The engine (`strata` binary) and the
Claude Code plugin are versioned together.

## [Unreleased]

### Added

- **A gate can block when it runs out of time.** With `timeout_blocks = true` in `gates.toml`, a run that does not finish
  blocks and says how to repeat the check, also by hand, instead of passing with a warning. A baseline cannot absorb it,
  and the owner guard refuses an edit that turns it off. Meant for secrets scans; no gate has it by default. An older
  strata refuses a `gates.toml` with this key, so install first ([06-gates](docs/spec/06-gates.md) §1, ERG-3491).

### Fixed

- **A broken linter report is an error, and a cut check is not replayed.** A golangci report that cannot be decoded
  now fails the gate as a tool error also on exit 0, where it passed. Gate results cached by an older strata, which may
  hold partial findings of a killed tool or such a false pass, are not read again, so the first run after the upgrade
  is cold. A report that lists findings after a secrets scan reached a time limit says the list may be incomplete
  ([06-gates](docs/spec/06-gates.md) §1 and §8, ERG-3443, ERG-3402).
- **One failing module no longer hides the others.** `strata search --module a,b` lists the stores that work, exits 3 and
  names the failed ones in `error.modules`. A `show` with a missing id prints one JSON object instead of two. Automatic
  search lists the modules it left out in `skipped`, and a missing live checkout points to `strata modules status`
  instead of `strata init` ([15-modules](docs/spec/15-modules.md) §4, ERG-3473).
- **Module commands name the right store.** `search` and `show` warn when a module's index refresh was skipped,
  `lint --module` keeps `--module` in its repair hints, and `capture --module` prints related ids that `strata show` can
  open (JSON: `show_id`) (ERG-3474).
- **Module listings cost less and miss better.** `show --budget` covers all stores together, a search of one module keeps
  its suggestions, automatic listings no longer compute unused ones, and `show --brief` prints each module's note once
  (ERG-3475).
- **A successful check no longer reads as failed.** The `strata check` summary shows `<gate>:advisory` when a gate has
  findings and none blocks. A killed tool or an unusable baseline still shows `fail`. JSON and exit codes are
  unchanged (ERG-3414).
- **The secrets gate checks what is committed.** At the commit stage a `gitleaks dir .` gate read only the working
  tree, so a staged secret passed when the file was then cleaned, deleted or moved, or staged in part. It now scans the
  staged content too, also when the Strata root is a subfolder of the git repository. Content the tree scan found clean
  is not scanned twice. A gate with a `module` still reads only the working tree (ERG-3291).
- **One large changed file no longer costs a whole secrets scan.** A touched file over 64 MiB, or that much changed in
  total, sent every file back through gitleaks. The gate now compares content first and scans what really changed in
  batches. The record of clean files must match a digest kept in the user's cache, outside the checkout; the rules also
  cover the bytes and the reported version of gitleaks; and the generic result cache is no longer
  used for secrets. A finding is reported again when a later scan times out. A config without `useDefault = true` is always
  scanned whole. The first scan after the upgrade is a whole one ([06-gates](docs/spec/06-gates.md) §8, ERG-3339).
- **A slow secrets scan no longer hides a known finding or blames a clean file.** When a known finding will block the
  stop anyway, the Stop hook now ends the scan after 100 s and reports it, before Claude Code kills the hook at 120 s. A
  secret removed while a scan ran could be recorded against the cleaned file, which later timeouts then refused for good;
  a completed scan now clears that ([06-gates](docs/spec/06-gates.md) §8, ERG-3402).
- **Type changes reach the changed and staged gates.** A symlink or gitlink replaced
  by a regular file (git status T) was not checked by the stop and commit stages,
  so a secret in it was not scanned.

### Fixed

- **A gate checks a file list of any length.** A `file`-scope gate got every changed file in one command, and past the
  kernel's `ARG_MAX` (1 MiB on macOS) the tool never started. Long lists now run in batches of at most 128 KiB with their
  findings merged ([06-gates](docs/spec/06-gates.md) §1, ERG-3238).

## [0.3.0] - 2026-12-27

### Added

- **Live module search.** Register a local provider with `--live` to search its current
  exports, including uncommitted changes. No sync or pinned copy is needed.
- **Direct access for trusted repositories.** Register with `--direct` to query the
  app's own index, including unexported records. Use `--module <name>` with
  `capture`, `file`, `lint` and `hubs` to work in the selected app. Existing
  snapshot registrations remain pinned. See the [module guide](docs/spec/15-modules.md).

- **A plain search can list module notes too.** With `module_limit = 2` under `[search]`, `strata search` keeps the
  whole local listing and adds up to two keyword hits from each registered module, each group under its own header. The
  default, 0, keeps searches local, and so does `--module local`. A module that is not synced is left out with a warning.
  Session start names the modules a search includes. `strata modules list --format json` has each module's path
  ([15-modules](docs/spec/15-modules.md) §4, ERG-2952).
- **A search names the `[search]` settings its build does not have.** They were ignored without a word unless
  `--verbose` was given, so an older build could drop results unnoticed (ERG-2952).

### Changed

- **An everyday search shows the script that fits.** `strata search` lists the best-matching script within the first
  five rows, as one extra row, so `--limit N` can return N + 1 rows and no note loses its place. A script that shares
  only a few of the query's words is no longer listed. On know, the right script is in the first five for 66 of 89
  requests (21 before), and `--kind script` puts it first for 74 (65 before). Scripts now have embedding vectors; the
  next searches add them, or run `strata embed index`. Without the embedding model nothing changes (know ERG-2949).

## [0.2.0] - 2026-12-26

**Migration.** Replace `strata search --scope fleet` with `strata search --module <name>`.
Remove the old `[federation]` setting. Register each provider and sync its exported notes
as described in the [module guide](docs/spec/15-modules.md). Ordinary searches stay local.

### Added

- **Discover and register modules.** `strata modules list` (also `strata modules`) shows registered
  names and descriptions, including providers that are offline or have never synced.
  `strata modules register <name> <path> --description "…"` adds a local declaration.
  Repeat `--include` to narrow the export. Run `strata modules sync <name>` separately to copy notes.

- **`link_declined: [id]` keeps a turned-down pair out of `strata related --suggest`.** Put it on either of the two notes
  after reading both; the pair comes back when the key goes, and a renamed note is followed through its alias. It
  changes nothing else: not search, not the duplicate or conflict checks. The key is optional, so the note format stays
  1; an older release only warns about an unknown key and lists the pair again.
- **An older Strata stops at notes of a newer format.** `.strata/format` holds the format number of an instance's notes;
  no file means format 1, so nothing changes for an existing instance. When the number is newer than the release knows,
  or damaged, every command that uses the notes exits with the new code 8 and says which number it found, which it
  knows and that a newer release is needed. `version`, `help` and `doctor` still work and name the mismatch; the hooks
  say so and keep only their refusals. The policy for format changes is in
  [docs/spec/02-knowledge.md](docs/spec/02-knowledge.md) §12 (D-046).
- **`[hooks] owner_guard` (off by default) holds three rules by a hook.** Agents may not edit a `trust: user-stated`
  document, switch off a gate in `.strata/gates.toml`, or write a generated file through Bash. The first two are
  allowed when the owner answered a question that names the file. The owner answers with the new
  `strata questions answer <id> --owner`, which needs a terminal and refuses to run in an agent's session (D-045).
- **Modules: read another repository's notes at a pinned commit.** A repository declares
  `[[modules]]`, and the other one allows it with `[export] paths`; `strata modules sync` copies only the
  exported notes, `strata search --module <name>` searches them and `strata show <name>:<id>` reads one.
  A note the other repository deletes or makes private is withdrawn from older pins too. Nothing is
  written in the other repository, its scripts are not run, and a search without `--module` is unchanged
  ([docs/spec/15-modules.md](docs/spec/15-modules.md)).
- **`strata related --suggest` lists pairs of notes that should probably be linked,** best first, with both titles and
  a score. It mixes shared links and tags with the stored embeddings, the ranking know's R-33 tested: a blind judge
  accepted 26 of 50 pairs, so an agent decides on each one. It only lists and never writes a link.
- **Decisions about other repositories reach the reader (know lab L-077, roadmap R-69/R-70).**
  `strata context` no longer refuses a path outside the instance: it matches it against
  `applies_to` globs that start with `~/` (for example `~/code/k8s/infra/tube/**`). The pre-edit
  advisory does the same when Claude edits a file in another repository. In know's lab, a code
  reviewer given the decision notes for the changed paths raised objections to recorded decisions
  in 2 of 60 reviews instead of 30, with no planted bug missed.
- **Lint warning `decision/applies-to`.** A `type: decision` shard without `applies_to` is
  warned about (non-blocking): `strata context` cannot surface it. `applies_to: []` records that
  it governs no path.

### Changed

- **The protocol evals reach their agent through a port (know R-21).** `strata bench protocol` asks "run this prompt in this
  folder" of an interface; Claude Code is its first implementation, with the same command line as before. Scenario files,
  flags and results are unchanged, and there is no setting for another agent yet.
- **Blocking messages name the way out.** Findings that gave none now carry a hint (a gate tool that failed,
  an `exit` gate, a fix-mode gate run without `--fix`, a Go package that failed to build, a bad baseline or
  unreadable file), and the edit-guard messages say what to do (gardener writes to the private
  tier, generated catalogs, managed blocks, hubs, which now name `strata hubs`, and the projects `.gitignore` block,
  which named a command that does not exist and now names `strata gitignore sync`). What blocks is unchanged.
- **The secrets gate scans only what changed.** A repo-scope `gitleaks dir .` gate now skips files that an
  earlier scan found clean under the same rules, with the same coverage as before (tracked, untracked and
  git-ignored files). On a 43k-file repository a commit's scan went from about 318 to 2.5 CPU seconds. A
  change to the gitleaks binary, its config or `.gitleaksignore` scans the whole tree again, and so does the
  first scan after 24 hours. A scan is recorded only when gitleaks logged no problem, the rules did not change
  meanwhile and every file it was given is still there. Whole scans run one at a time, at low priority and on a
  third of the CPUs; runs queued in one repository wait for the first and reuse its result. No configuration
  change is needed.
- **The sast gate runs semgrep with two jobs.** Semgrep starts about one job per core by default, and the extra jobs
  mostly cost CPU. On a 14-core Mac, scans of 273 to 844 files in four repositories took 23 to 119 CPU seconds, and 7 to 15
  with `--jobs 2`, no slower and with the same findings. Semgrep's own 5-second rule timeout, which skips a rule
  on a file without a warning, was hit less often, though it still happens on slow files when the machine is
  overloaded. New instances get the flag from the template. In an existing one, add `"--jobs", "2"` to the `sast`
  gate's `cmd` in `.strata/gates.toml` by hand.
- **A remote-only `destructive` script no longer has to invent `writes`:** lint accepts `side_effect: destructive` with an empty `writes` list when `network` hosts are declared (`script/writes` still fires when both are empty). `strata run` still refuses it without `--yes`.
- **Lexical and embedding results now count equally in search.** The embedding list used to get weight 5 when no
  document matched every query word, so one long page that lists everything, such as a generated hub, could change the
  ranking of every other note. On know's 428 judged questions nDCG@10 rises from 0.555 to 0.576; on 190 sealed ones from
  0.524 to 0.600, with 132 fewer tokens read per question. `--explain` still prints `gate=strict|relaxed`; it changes
  no rank.

### Removed

- **Fleet search: `strata search --scope fleet` and the `[federation]` setting.** Modules (`[[modules]]`, `--module`) are the
  one way to use another repository's notes; fleet search had no user and ranked worse. A config that still has
  `[federation]` keeps working: the setting is ignored and every command prints one warning that names modules until it
  is deleted. `--scope fleet` is a usage error that says the same. The scopes `local`, `all`, `none` and your own are
  unchanged ([docs/spec/01-architecture.md](docs/spec/01-architecture.md) §10).

### Fixed

- **`strata mv` rewrites every list that names the renamed note.** It left the old id in `distinct_from`,
  `compatible_with` and `link_declined`, so a reviewed pair was forgotten and `strata lint` warned about an id that
  does not resolve. It also renames the entry in `departs_from`, which `strata lint` reported as an error; the order,
  comments and values of that mapping stay as written. A `sources` entry whose `ref` is exactly the renamed file's
  path now names the new path; its hash, date and comments stay.
- **`strata doctor` wraps a long line instead of cutting it.** The end of a message, such as "a newer release is
  needed", and the fix after it were lost on a narrow terminal. The JSON output is unchanged.
- **The garden plan, its manual and the spec now give one rule for re-checking a note.** The plan's text for
  `reverify-stale` without a verify script still said "bump `verified_at` or correct it"; it now asks for two readers
  blind to each other, as the manual does. The texts for both re-check tasks say that a wrong `user-stated` note becomes
  a question. The spec's list of what a headless gardener may run was missing `Agent(strata:scout)` and six `strata`
  commands; the list itself did not change.
- **The garden's file check is quick after many deletions, and stops misreading two rare cases.** Files deleted in the
  garden's commit but still in a main checkout that is not up to date cost several git calls each; git now lists each
  repository once. A file, or the only match of a glob, that `origin` deleted and added again is read there instead of
  being called missing. A hashed source whose file was replaced by a folder of the same name is flagged with
  `via: directory`; it was only listed as unresolved.
- The `strata-garden` skill's `reverify-drift` row says what `via: directory` means and what the gardener does: cite
  the file inside the folder that holds the content.
- **A garden run can follow the two-reader rule.** The gardener had no way to start a subagent, so every drifted note was
  skipped with "needs two readers". It may now start `strata:scout`, the read-only agent, and no other kind in a headless
  run. The plan's text for `reverify-drift`, and the manual for `reverify-stale` without a verify script, ask for the same check.
- **Search by meaning no longer switches off after a large merge.** When more than 200 documents lacked a vector, a search added
  none and used words only until someone ran `strata embed index` (3.5 hours on know on 2026-12-25). Now every search adds up
  to 200, for at most 10 seconds, and the next one continues: 315 changed notes were done after three searches on a busy Mac.
  The 10 seconds also bound smaller gaps, which could take 23 s or more in one search. While vectors are missing each search
  says how many, and results stay lexical until three quarters of the documents have one, since fewer rank worse than none.
  `strata bench retrieval` embeds everything first, whatever the number.
- **The plugin's `strata_search` tool shows the engine's warnings.** It dropped them whenever the search succeeded, so
  nobody saw that search by meaning was off.
- **A Rust script builds inside a git hook on a Mac with a newer SDK than Xcode.** Apple's `/usr/bin/git` hands its hooks
  the SDK of the Command Line Tools, which the linker of an older selected Xcode cannot read (`linking with cc failed`).
  The build now drops that choice, so `rustc` uses the selected toolchain's SDK. An `SDKROOT` you set yourself stays.
- **A source that names a heading with spaces can now drift.** A ref such as `docs/a.md#Some heading` was cut at its
  first space, read as `<dir> <rev>:<path>` and given up, so the garden, the search marker and `strata sources stamp`
  skipped it. The heading is now dropped first. A path that itself holds a space is read when a file of that name exists.
  On a copy of know, 81 more sources (45 notes) become checkable; 16 of them cite a deleted file, and the plan gains 10 flagged
  notes (124 to 134).
- **A source that cites files with a glob or a brace list can now drift.** The garden skipped refs such as
  `infra/*/values.yaml` or `infra/{tube,shelf}/tls.yaml`, so a note that rests on them was never planned for
  re-verification through them. It now checks the files they name as one set (at most 64), by date or by hash, and the
  evidence names the files that changed. `strata sources stamp` records one hash for the set. A ref that still cannot be
  resolved is listed as `unresolved`, as before. On a copy of know, 22 of its 34 such refs (20 notes) become
  checkable and the plan gains 6 flagged notes (176 to 182). The search marker does not check these refs.
- **`strata init --no-hooks` is remembered.** A new `config.toml` stores the choice as `[hooks] wire = false`, and
  `init`, `upgrade`, `doctor --fix` and the gardener no longer add the hooks or the permission allowlist. For an instance
  set up earlier with `--no-hooks`, add that key by hand: `init --no-hooks` warns but does not edit an existing `config.toml`.
- **The `kb-first` eval sees files read through the shell.** `cat`, `grep`, `rg` and similar before the first search now fail
  it, also within one shell line (new pattern `ShellRead`). So do reads behind options or a wrapper (`timeout -k 5 10 cat`,
  `env -u X cat`, `git -c x=y grep`, `xargs cat <<EOF`) and `python -c` code that opens a file.
- **Six spec statements now match the code:** the hook fallback path, the plugin's hook check, the `strata_search` input, the
  status line's garden states, plugin skills in the index, and when the engine starts `claude`.
- **A commit no longer drops baseline entries for findings that still exist.** `strata check --staged` could
  replay a cached result, recorded while the gate's tool saw an incomplete environment, and take the findings
  it lacked as fixed. The commit stage now shrinks only the baselines of built-in gates, and a cached result
  never shrinks one at any stage. `strata check --all` still removes entries whose findings are gone; add
  `--no-cache` when the clean result is already cached.
- **A record code is no longer read as a value in the garden's conflict check.** "Evidence grade: L-096 C" and "Evidence
  grade: L-104 C" were planned as a contradiction. A prefix with at least 10 different numbers across an instance's claims now
  counts as a series of records, whose codes are not compared. Other values and negations in the same statements still are.
  On know the plan falls from 34 conflicts to 5; no configuration key changed.
- **Joined record codes are no longer read as a value in the garden's conflict check.** "L-001/L-002", "L-032/033" and
  "A-01..A-12" are now codes, as each is alone, when every part is one; before, two notes that cited different pairs could be
  planned as a contradiction.
- **The garden no longer reports a cited file as gone when only the checkout lacks it.** It now looks for an untracked file in
  the main work tree, which a garden worktree never has, and for a file that came to the remote's default branch after the
  checked-out branch left it. The task's evidence names the file it read (`read`), and `strata sources stamp` reads the same
  one. A file that the branch or the checkout deleted is still reported.
- **A search or `show` running while a shard is re-indexed no longer loses that shard.** Each request runs
  several SQL statements joined by rowid, and re-indexing a file gives its documents new rowids, so a refresh
  committed between two statements dropped the edited document from the results without a warning. Every
  request now reads one snapshot of the index (one read transaction), and so does the related-shards hint of
  `strata capture`. A test commits a refresh before every read of a request in turn, so CI catches a loss each time.
- **Two indexes of the same notes now rank ties the same way (know lab L-092).** Notes with equal embedding similarity
  were ordered by rowid, which records when the index saw each file, so a cold rebuild and a long-lived index could
  swap notes of identical text. They now order by document id, and so do ties at the 400-name limit of the typo stage.
  With `fuzzy_ranked` the typo query costs about the same. Without it, and for "did you mean" after an empty search,
  it now reads every trigram match: about 3 ms more at 10,000 shards and up to 40 ms at 100,000.
- **`strata bench perf --update-baseline` refuses a corpus of 50,000 files or more.** It used to overwrite the
  10k baseline with 100k figures, although baselines are compared on the 10k corpus only.
- **A damaged page in the index's file table is repaired.** Damage there fails the freshness check rather than
  the query, so the existing repair never ran and every later search used the slower full scan with a
  different ranking. Opening the index now rebuilds it, with the usual "index was corrupt" warning.
- **The garden plans `resolve-conflict` for notes that state one thing with a different value in
  different words** ("Ledger remembers idempotency ids for 36 hours", "Ledger idempotency window is
  60 hours"). The detector asked for near-identical wording (at most one differing word), so on
  know's L-189 corpus it planned none of the six such pairs; it now plans five, and the false
  conflicts stay at one. Both notes must state a unit; no configuration key changed.
- **Garden conflicts compare amounts, not spellings.** Time and size values are converted to one unit
  first ("60 minutes" agrees with "1 hour", "2 GB" with "2048 MB" and "2000 MB"), "expire after 5
  minutes" no longer counts as a negation, synonyms such as prod and production are one word, and
  values of different attributes (connect and idle timeout, an interval and a run time) are not
  compared. On 40 review pairs it plans 6 of 22 non-contradictions, was 10, and 10 of 18 contradictions,
  was 9.
- **A search that names a project finds its records.** With dense search on, project records (handoff, plan,
  log entries) have no vectors and sank below every shard that does. When the query holds a project's slug, the
  3 best lexical matches among its records now join the fusion as a list of their own. A slug of one word, or one
  that is also the id of a shard or other document (usually an app), counts only beside the word "project". On know's 40 project questions the right record is in the top 5 for 36 (0 before), with no
  significant change on its 428-question gate suite. `--explain` shows the named project rank.
- **The engine's tests pass with `GOFLAGS=-trimpath`,** so its pre-commit hook no longer rejects every commit on
  a machine that sets it.

### Added

- **Recovery tests, run by `just test` and CI** (know R-16 S-1, S-2, S-3, S-5): searches during edits, a refresh
  killed with SIGKILL before its commit, every page of the index damaged in turn, and a disk that fills up
  during a refresh.
- **Performance budgets at 100k shards.** `strata bench perf --corpus DIR` applies them to a corpus of 50,000
  files or more, without the 10k baseline (docs/spec/01-architecture.md §7).

### Added

- **`strata bench protocol --claude <program>`** runs the evals with that Claude Code program instead of the
  `claude` on PATH, for terminals whose wrapper delays each permission denial.

### Fixed

- **A new Python script passes its own gates.** `py-test` runs each script's tests in their own process, so a
  second script's `test_main.py` no longer collides with the first; `strata new script` and `strata init` write a
  `pyrightconfig.json` that finds `strata_lib` (only when the repository has no pyright configuration); the
  scaffolded files are ruff-formatted. Existing instances: copy the new `py-test` `cmd` into `gates.toml`.
- **Protocol evals read quoted commands whole.** A `;`, `|`, `&&` or newline inside a quoted note no longer
  splits the command, so a correct `strata capture "a; b" --type gotcha` counts.
- **The python profile's `py-audit` gate no longer crashes with some uv-managed Pythons.** uv resolves the pins
  and pip-audit only looks them up; no virtual environment is built. Dev groups and workspace members are
  audited too, a stale `uv.lock` fails, and git dependencies are listed as skipped. Existing instances keep their `gates.toml`:
  copy the new `cmd` from `strata init` output to get the fix.

## [0.1.44] - 2026-12-16

### Changed

- **Managed CLAUDE.md block compressed 42%** (4505 to 2613 characters): all seven rules kept, prose and repeated wording dropped. Run `strata upgrade` to refresh an instance.

## [0.1.43] - 2026-12-16

### Changed

- **Plugin agent descriptions shortened** (gardener, scout, scribe, scriptsmith, verifier): description text loaded into every session drops from 1842 to 976 characters, trigger conditions kept.

## [0.1.42] - 2026-12-15

### Fixed

- **A frontmatter-only change to a cited markdown file is no longer drift (R-83).** A source `hash` on a
  `.md` / `.markdown` / `.mdx` file now covers the body after its YAML frontmatter, so the garden's run-start
  normalize (which reorders keys such as `verified_at`) and `strata sources stamp` on one shard no longer
  drift every shard that cites it. Hashes recorded earlier cover the raw bytes: they still match an
  unchanged file, and when the file changed the garden looks up the recorded version in git history (last
  50 versions) and flags it only if the body differs. Sources without a hash get the same body check
  against the last version committed on or before `at`. `sources stamp` writes the body hash and
  `--all` no longer skips such sources as drifted. The search drift marker's cache table is now
  `source_stat2` (it stores both hashes).

- **`strata init` scaffolds a `_typos.toml` that ignores source hashes.** The typos gate read the hex in
  `hash: "xxh3:<16 hex>"` as words (about one stamped hash in 27 holds a hex run that typos corrects) and failed
  `strata check`. Init now creates `_typos.toml` with `extend-ignore-re = ['xxh3:[0-9a-f]{16}']` when the
  repo has no `_typos.toml`, `typos.toml` or `.typos.toml` of its own.

## [0.1.41] - 2026-12-13

### Changed

- **`strata project log` accepts several flags in one call.** `--tried "a" --learned "b"` appends one
  chronicle line per flag, in the flag-list order, and prints the log path once. It used to refuse
  with "pass exactly one of --…", which workers hit about 34 times in 30 sessions in a week.

## [0.1.40] - 2026-12-13

### Changed

- **The `hubs/stale` fix hint names the whole fix:** `strata hubs && git add knowledge/_hubs`, then
  retry the commit. Running `strata hubs` alone left the regenerated hubs unstaged, so the commit
  was blocked a second time.

## [0.1.39] - 2026-12-13

### Changed

- **New shards state the size limits where the author writes.** The title and summary fill
  markers now read `max_title` and `max_summary` from `[knowledge]` in config instead of fixed
  numbers, and `strata new shard` and `strata file --new` add the body budget (`max_body_bytes`,
  `max_body_lines`) with a `strata check --changed` hint to the body's first remaining fill marker,
  which filling it removes. `size/summary` and `size/body-bytes` were the most frequent blocking
  findings in the testbed's weekly retro (86 and 64 hits).

## [0.1.38] - 2026-12-11

### Added

- **`strata lint` warns when more than one document declares an alias (`alias/shared`).** Since
  0.1.36 a shared alias resolves by a fixed rule (a document whose id it is, else the best kind,
  then the lowest id), so the answer is stable, but usually some of the declarers are the wrong
  document for the phrase. The new rule reports the alias on every declaring shard, hub, question,
  script and playbook, naming the other declarers and the document `alias_owner` picks, with the
  hint to keep the alias on the one document the phrase names. It is a warning at every stage and
  never blocks (on the testbed instance it reports 75 warnings over 36 shared aliases, a count
  falling as those aliases are cleaned); a deliberate case is baselined like any finding.
  `strata gates explain strata-lint/alias/shared` explains it: the explain command now prints an
  `about:` line for `strata-lint` rules the engine documents.

### Changed

- **Aliases are stored trimmed as well as lowercased.** The index and the new lint rule share one
  key (`schema.AliasKey`); an alias quoted with surrounding spaces now matches its trimmed form,
  and an empty alias is no longer stored. The kind order for id and alias ownership now lives in
  one place (`corpus.OwnerOrder`), from which the SQL `alias_owner` view's ranking is generated.

## [0.1.37] - 2026-12-11

### Fixed

- **One session's unfinished file no longer blocks every other session's stop.** The stop stage
  checks every changed file in the working tree, so with parallel sessions in one tree (eight
  Claude workers in the testbed) an untracked manifest with placeholders from one task blocked all
  of them. The hooks now claim each file a session changes: `post-edit` for Edit and Write, and a
  new `pre-bash` hook plus `post-bash` for Bash, by fingerprinting the changed files before and
  after each command. At `stop`, blocking findings in a file another session wrote last, and this
  one never touched, are shown as a "not yours" advisory instead of blocking; the owning session
  is still blocked, and `commit` and `ci` are unchanged. A file no session holds a current claim
  on still blocks everyone (fail closed). Run `strata upgrade` to wire `pre-bash`;
  `post-bash`'s timeout rises from 2 s to 5 s. D-044, spec 06 §2.3.

## [0.1.36] - 2026-12-11

### Fixed

- **An alias that several documents declare now resolves the same way whatever the index's
  history.** The `aliases` table held one row per alias, and the first document indexed with it
  kept it: a cold build followed file-walk order, an incremental index its own history, and
  deleting or editing the owner dropped the alias even though another document still declared it
  (`strata show <alias>` then opened another document or exited 3). A replay of 50 git-history
  checkouts on the testbed instance found the incremental index differing from a cold rebuild at
  29 steps, every difference an alias row. The table now keeps every (alias, document) pair, and
  a new `alias_owner` view picks the owner on read: an exact id match first, then the best kind
  by the id-collision rank (shard, hub, question, script, playbook, inbox, project), then the
  lowest id. `show`, the exact-match short-circuit in search and link resolution in the graph
  read it. The index schema version rises from 3 to 4, so the first command after upgrading
  rebuilds the index (with `--no-refresh` it is refused until then, as for every schema change).

- **`drifted_sources` lists the changed refs in the order the shard writes them.** It followed
  Go map order, so two identical searches could return the same refs in a different order.

## [0.1.35] - 2026-12-11

### Fixed

- **`search --scope fleet --private` no longer returns a federation member's private documents.**
  The request reached every member unchanged, so a member's `knowledge/_private/` notes were
  returned and their ids written to the hub's telemetry, against spec 11 section 3 (the private
  tier never enters federation). Members are now searched with the private tier off; `--private`
  still includes the hub's own.

## [0.1.34] - 2026-12-10

### Fixed

- **The garden no longer plans `resolve-conflict` for shards that only share a topic.** The
  detector raised a pair when one side's title and summary held a negation word anywhere and the
  titles shared two words; on the testbed instance that planned 889 tasks, and none of 25 reviewed
  was a contradiction. It now aligns the two shards' statements (title, summary and body clauses)
  and raises a pair only when two statements make the same claim and disagree in polarity (a
  negation or an antonym such as disabled/enabled) or in a value of one unit (60 against 90
  seconds, PostgreSQL 15 against 16). On the same corpus 10 tasks are planned (0 of the 25). In the
  new fixture of planted contradictions it finds 39 of 40 and plans none of 22 topic-similar
  non-contradictions; the old rule found 9 and planned 7. Evidence now carries the two `claims` and
  `differs`. New `[garden]` keys `conflict_min_shared_words` (3), `conflict_max_word_diff` (1) and
  `conflict_max_extra_words` (3); no existing key changed.

- **A test that runs a fake tool no longer fails with "text file busy".** The tests wrote an
  executable and ran it while other tests forked, so a forked child could still hold the file open
  (seen once in CI on `TestModuleGatesRunPerModule`). Fake tools are now written by
  `testutil.WriteExecutable`, which holds `syscall.ForkLock` while the file is open.

## [0.1.33] - 2026-12-10

### Fixed

- **Source refs `<path>@<sha>` and `<name>@<semver>:<path>` no longer plan false drift (know
  roadmap R-83).** The garden read both forms as paths that do not exist and planned
  `reverify-drift` with `via: missing`. `<path>@<sha>` (a path inside a git checkout pinned to a
  commit, no colon) is now read like `<dir>@<sha>:<path>`: when the suffix is 7 to 40 hex digits,
  the path lies inside a git work tree and no file is literally named so, the working-tree file is
  checked. `<name>@<semver>:<path>` (a file in a published package version, such as
  `laravel-rust@0.1.4:src/foo.rs`) is immutable: it is never drifted, missing or unresolved in a
  garden plan, search does not check it, and `strata sources stamp` skips it as `versioned`. No
  registry is read. A directory named `<name>@<semver>` in the instance root keeps the old reading.

### Added

- **`strata sources stamp <id> --source <ref>`** stamps only the source with that ref (the exact
  text in the shard's frontmatter; repeatable) and leaves the shard's other sources' `hash` and `at`
  unchanged. A ref that none of the given shards cites is a usage error and nothing is written.
  Without the flag the command behaves as before.

### Security

- Go toolchain 1.27.4 → 1.27.5 for four advisories (among them GO-2026-7052, net/http, and GO-2026-7038, encoding/json) in the
  standard library, flagged by govulncheck.

## [0.1.32] - 2026-12-10

### Fixed

- **`--no-refresh` no longer empties an index of another schema version (know lab L-082).** A
  version mismatch rebuilds the index, but with `--no-refresh` nothing filled the new one: the
  command deleted the old index, exited 0 and printed `no results`. It now leaves the index alone
  and exits 1 with `index schema version mismatch: the index has schema version 2, this strata
  reads 3`, and a hint to run once without `--no-refresh`. The default path is unchanged (rebuild,
  then answer).

- **A headless garden pass can run its own recipes (know lab L-085).** `strata garden launch` now
  allows the gardener `strata archive`, `strata supersede`, `strata hubs` and `strata sources stamp`,
  the commands the garden skill's recipes name. Without them a headless pass on a corpus with 24
  planted defects verified 11 against their sources, reconciled none and escalated 19 of 33 tasks;
  with them it reconciled 20 and seeded-question accuracy rose from 45 to 69 of 72 (post hoc run).

## [0.1.31] - 2026-12-10

### Added

- **Usage logs that can be joined (know roadmap R-52).** Every search event carries a query id
  (`qid`, 5 characters) and every listed id (`top_ids` stays the first 5; `more_ids` holds ranks 6
  to 50). The listing prints the id last on its footer line (`q:<qid>`; JSON: `qid`). `strata show`
  joins each shown id to a search by itself and records `from: [{id, qid, rank, how}]` on the show
  event: the search named by the new `--q <qid>` flag or `STRATA_QID` when given, otherwise the
  latest search of the same session in the last 24 hours that listed the id. The caller passes
  nothing. The session's listings are cached in `.strata/telemetry/join/` (one small file per
  session, removed by `prune` after 24 idle hours), so `show` does not scan the day's events.
- **`strata telemetry trail [<session>]`**: one session's searches in time order with the shows
  joined to each (id and rank), then the shows no search listed. `telemetry stats` adds shown ids,
  joined shows, the median rank and the days already rolled up.
- **`strata telemetry prune --dry-run`** and **`strata telemetry split [--dry-run]`** (rewrite the
  old monthly files as daily files; optional).
- **Related shards at create time (`[dupes] dense_advisory`, default 0.75).** `strata new shard` and
  `strata file --new` print, on stderr, up to 5 stored shards whose embedding cosine to the new text
  is at or above the floor and below the refusal threshold: `strata: related: <id>  <path>
  embedding cosine 0.84  <title>`, then one hint line. They never block, ignore the negation
  exclusion, skip `--distinct-from` ids, and appear in `file --format json` under `candidates` with
  `"related": true`. `dense_advisory = 0` restores the previous output; without the model or stored
  vectors nothing is printed. Measured in know R-53: the refusal at 0.88 catches few paraphrased
  restatements (the stored vector covers a shard's first 256 tokens, and the negation exclusion drops
  a third of pairs), while a reader shown the related list picks out the original.

### Changed

- **Telemetry is one file per UTC day** (`.strata/telemetry/YYYY-MM-DD.jsonl`), not one per month.
  Readers take daily and monthly files together; nothing is migrated on upgrade.
- **Retention default is 30 days (was 180), and expired days are kept as counts.** Whole days
  expire. Before its raw events are deleted a day is counted into
  `.strata/telemetry/rollup/YYYY-MM.json`: events per name, sessions, searches, zero-result
  searches, shown and joined ids, per-document shown and surfaced counts and per-script run
  counts; never query text, filters, session ids or other free text. The gardener's cold-shard
  (180 days) and idle-script (90 days) analyses read these counts, so their windows are unchanged.
  Reader flags (`strata flag`) stay in the raw log for their 90 days whatever the retention. The
  analyses that need query text, command hashes or sessions (gaps, bench growth, scriptify,
  co-access) now see 30 days. Set `[telemetry] retention = "180d"` to keep the old window. The
  first `strata telemetry prune` or garden run after the upgrade rolls up and deletes everything
  older than 30 days; `strata telemetry prune --dry-run` lists it first.

## [0.1.30] - 2026-12-10

### Added

- **The CLAUDE.md block tells readers to check for the other scope.** One sentence under "Search
  before you act": if the answer could depend on scope (average vs peak, staging vs production),
  check for the other scope and label each value; give only the current value when a note is
  superseded. Measured in know (L-071) on 27 planted pairs where the question's own search showed
  one of two valid notes: answers giving both values rose from 0.17 to 0.56 (Haiku 5.5) and from
  0.24 to 0.82 (Sonnet 5.5), for 9 to 14% more tokens on ordinary questions and no loss of
  accuracy there. Existing instances pick it up with `strata upgrade` (managed block).

- **`strata flag <id> unclear|contradicts|stale "<why>"`.** A reader's one-line report on a document
  it could not fix on the spot. Nothing is blocked and no human is asked (that is
  `strata questions ask`): the flag is a local telemetry event, and the gardener plans a
  `review-flag` task (validation, low risk) for each document with open flags in the last 90 days,
  carrying the kinds, the latest three reasons and the session count.
  `strata flag <id> resolved "<what was done>"` closes them; a later flag reopens the document.
  The CLAUDE.md block names the command and it is on the generated allowlist. Measured in know
  (L-025): given one neutral line about the command, blind readers flagged 81 of 87 planted
  defective notes they retrieved (93%) and none of 256 clean ones.

### Changed

- **The duplicate check catches edited copies.** Body MinHash now hashes single words instead of
  3-word shingles (`textsim.ShingleWords`). With 3-word shingles a copy with 1 word in 10 changed
  scored about 0.57, under the 0.6 threshold: on duplicates planted from 200 real shards (know
  L-036) the check flagged 15% of such copies and no paraphrase that kept the note's vocabulary.
  With single words it flags all of both, with no false pair on the planted set and none among
  934 real shards (closest pair 0.47). `strata new shard`, the `dup/candidate` lint rule and the
  gardener's merge-duplicates task share the detector, so all three change. Reported `body MinHash`
  values shift (goldens updated); thresholds are unchanged.

## [0.1.29] - 2026-12-09

### Added

- **`departs_from`: a specific shard names the general shards it breaks on purpose.** A
  frontmatter mapping of document id to `{ reason, what }` (`what`: one clause, at most 120
  characters, naming the part that does not hold), written only on the specific shard. The inverse
  is derived from the index, never stored (D-007): `strata show` of the general shard appends
  `## Departures (derived: shards that break this on purpose)` after the body (`--meta`/`--brief`:
  one `departures: N (…)` line; `id#section` and `--body`: nothing), a search hit gets a
  continuation line `  ↳ departed by: a, b +N` under its unchanged hit line (never truncated),
  and both JSON outputs carry `departures`. Only
  live public shards count as sources. Lint errors: `departs/shape`, `departs/unknown-target`,
  `departs/reason` (vocabulary from the new `[knowledge] departure_reasons`; empty accepts any
  reason), `departs/what`, `departs/self`. The relation never reaches BM25, the embedding text
  or any ranking feature; a test proves rankings and scores are identical with and without it,
  lexical and fused. The plugin's `strata_search` hit lines get the same continuation line.
- **Dotted `meta.` filters.** `meta.departs_from.<id>.reason:contract` reaches into a mapping;
  a dotted key was rejected as a search term before.

### Fixed

- **`fuzzy_ranked` results no longer depend on edit history.** A query word that misses as a
  phrase while each of its parts matches (`domain's`) sent the typo stage down the unranked path,
  which reads the first 400 names in rowid order. Editing a shard re-inserts it at a new rowid, so
  any frontmatter edit (found with `departs_from` on 25 know shards: 15 of 424 bench queries
  reordered) could move it past that cut and drop it as a bm25=0 typo candidate. With
  `fuzzy_ranked`, the typo stage now runs only for a misspelled word, as documented.

### Changed

- **Index schema version 3** (the `departures` table): existing indexes rebuild once on first use.

## [0.1.28] - 2026-12-08

### Added

- **Model tools reach what the CLI has.** `strata_search` takes `also` (up to 4 other wordings of
  the question; measured in know on paraphrased questions: nDCG 0.20 → 0.54, and 1 of 1,262 real
  searches used it because the tool could not) and `scope`. `strata_show` takes `budget`, and its
  description says an id may be `id#section`. A hit line now carries every state marker the CLI
  prints: `(superseded)`, `(deprecated)`, `(archived)`, `(expired DATE)`, `[proposed]`, `⚠ stale`,
  `⚠ drifted`. Before, only stale survived, so a superseded shard looked current.
- **Search scopes.** `[[search.scopes]]` declares a set of documents about one subject (an app, a
  client) by path or topic. A member ranks lower (`scope_demote`, default 0.5, or the scope's own
  `demote`) unless the request activates the scope: a scope term in the query or an `--also`
  wording, a working directory inside one of its repos, or `--scope <name>` (`all` lifts every
  scope). The factor applies to the final ranking score, after fusion; exact id and alias pins are
  not demoted; `--explain` shows it. Off unless configured: results are byte-identical without scopes.
- **Content hashes for cited files.** A `kind: file` source may carry `hash: "xxh3:…"`.
  `strata sources stamp [<id>…] [--all] [--missing-only] [--keep-dates]` records it. With a hash,
  garden drift compares content: a same-day edit is caught, and a touch or an identical rewrite is
  not flagged. Sources without a hash keep the date rule. `strata search` marks a listed hit
  `(drifted)` and `strata show` names the changed source; only the hits returned are checked, one
  stat per cited file (`[search] drift_check`, default on; no ranking effect).
- **Duplicate candidates from embeddings.** A pair of shards with cosine similarity at or above
  `[dupes] dense_threshold` (default 0.88; 0 turns it off) becomes a `merge-duplicates` task marked
  `signal: dense`, worded as a possible duplicate, at most `max_dense_tasks` (10), highest first.
  `strata capture` lists dense neighbours among its related shards, and `strata new shard` /
  `strata file --new` refuse a near-duplicate as they do a lexical one. Without vectors or the
  model, everything stays lexical.
- **`strata garden dismiss <task-id> [--reason]`** keeps a task out of later plans.

### Changed

- **`scriptify` garden tasks have a bar and a cap.** A repeated command is proposed only after
  `min_repeats` 10 across `min_sessions` 3 and `min_days` 3, if at least `min_length` 20 characters
  and not started by a navigation or inspection program (`[garden.scriptify] skip`); at most
  `max_tasks` 5, strongest first. In know this took the plan from 188 scriptify tasks to 1.
  Telemetry keeps only a hash and the program name, so the task says the command cannot be shown.

### Fixed

- **`strata bench retrieval` runs the shipped search pipeline.** It built a searcher without the
  embedding model, so the bench and its regression check measured lexical-only search while
  `strata search` fused dense retrieval. The CLI and the bench now share one constructor
  (`search.OpenPipeline`). The bench prints and saves the pipeline (`dense on|off`, the reason), and
  skips the regression check with a warning when the baseline was made with a different pipeline.

## [0.1.27] - 2026-12-05

### Fixed

- **A shard's `gates:` entries resolve against gate ids.** The garden looked them up as documents,
  so naming any configured gate (`gates: [shard-todo-wording]`) raised a `fix-broken-link` task.
  An entry now passes when it is a gate id in `.strata/gates.toml`, or `<id>/<rule>` or
  `<id>:<rule>`; only an unknown gate is a broken link.

## [0.1.26] - 2026-12-05

### Added

- **`strata questions ask --option "<choice>"`** (repeatable) lists the choices under `## Options`,
  numbered. With none, the section says to answer in your own words; it no longer writes a
  `1. TODO` placeholder that the completeness lint then flags. The garden's poison-task questions
  now offer their three choices.

### Fixed

- **File sources pinned to a commit now resolve.** `<dir>@<sha>:<path>` (written by agents in
  know: 1,024 of 1,043 drifting sources) was read as a working-tree path and reported missing on
  every garden run, and `<dir> <sha>:<path>` could never drift. A commit sha as the rev is now
  ignored and the working-tree file `<dir>/<path>` is checked. The capture skill, scribe and
  spec say to cite the working-tree path instead of a commit.

## [0.1.25] - 2026-12-05

### Fixed

- **Listings never cut an id.** `search`, `related`, `scripts` and `project list` padded the id column
  to 40 runes and truncated longer ids with "…", so a reader could not pass the id to `show`. In
  know, 17 documents have ids over 40 runes, and an L-020 verifier lost two hits this way. Ids now
  overflow their column instead (`render.PadKeep`); the title or summary is shortened to fit the
  line width.

## [0.1.24] - 2026-12-04

### Fixed

- **Superseded, deprecated and expired documents are demoted in dense fusion too.** The
  status multiplier (superseded 0.3, deprecated 0.5, draft 0.8, expired capped at 0.5)
  applied only to the lexical score. The dense list ranks raw cosine, so a superseded
  near-duplicate of the current shard took dense rank 2 and, at the relaxed-gate dense weight 5,
  fused into the top 3. Each document's dense RRF term is now scaled by its status multiplier.
  In know's L-012/R-30 (40 planted superseded twins, 49 affected questions), twins in the top 5
  fell from 31 questions to 3 and nDCG@10 rose +0.022 (p 0.0001). The live 322-question suite
  was unchanged (+0.001, p 0.55). Scaling the cosine instead was tried and rejected: cosines sit
  in a narrow band, so it over-demoted drafts.

## [0.1.23] - 2026-12-04

### Added

- **`strata search --also '<wording>'` (D-043).** Runs up to 4 other wordings of the same
  question in one call (one process, one index handle and embedder) and interleaves the
  rankings round-robin, the question as written first, without duplicates, cut to `--limit`.
  Every wording gets the flag filters and the first query's inline filters. JSON hits carry
  `via` (the wording that found them first) and the result carries `also`; `--explain` prints
  `via`; telemetry records `n_also`. In know's R-29 experiment, agent rewrites searched as extra
  subqueries raised vocabulary-mismatch nDCG@10 from 0.20 to 0.54; this makes the tactic one
  call instead of three. On know's 322-question suite the merged top 5 equals the three-call
  merge on every question; at the same listing size answers found are identical and wall time
  per question falls 37% (68 → 43 ms p50). The strata-search skill shows it.

## [0.1.22] - 2026-12-03

### Added

- **Instance-defined garden checks (D-042).** `[[garden.checks]]` entries in
  `.strata/config.toml` (`name`, `run`, `timeout` default 10m, `priority` low|medium|high
  default medium, `note`) are run with `sh -c` in the instance root when the plan is written
  (`strata garden --plan`, `garden start`/`launch`), with `STRATA_GARDEN=1` and
  `STRATA_NO_AUTOLAUNCH=1` set. A non-zero exit or a timeout plans one `instance-check` task
  (class validation, planned right after `reverify-stale`, risk = priority) whose evidence carries
  the command, exit code (or `"timeout"`), duration, the last 4 KB of combined output and the
  note. `--auto` never runs them, and plain `strata garden` lists them as "not run (runs with
  --plan)". The plan gains a `checks` list of outcomes. Lets an instance run, say, its retrieval
  gate suite while gardening, so a content change that degrades search is caught. The
  strata-garden skill has the `instance-check` recipe.

## [0.1.21] - 2026-12-02

### Fixed

- **Repo-scope gates no longer replay stale cached results when a gitignored file changes.**
  The cache key hashed only the files of git's list (tracked plus untracked-not-ignored) that
  the gate's `applies_to`/`exclude` matched, but a tool that walks the tree (`gitleaks dir .`)
  also reads ignored files and files the gate does not match. Moving a gitignored `.env`
  out of the repo kept replaying its 16 secrets findings until `--no-cache`; worse, adding a
  secret to an ignored file would not invalidate a clean cached pass. The key now content-hashes
  every git-listed file under the gate's `workdir` whatever `applies_to`/`exclude` say (an
  edit to an excluded, tracked `vendor/v.txt` now invalidates the result), and also covers
  every other regular file there, found by walking the working tree and
  keyed by path, size and mtime so large ignored trees (`.venv`, `node_modules`) stay cheap.
  Neither list honours `applies_to`/`exclude`, because the tool reads those files anyway and
  reports what it finds there; only `.git/` and strata's derived data are skipped. Symlinks
  are neither walked nor keyed. The snapshot (each git-listed file read once, plus the walk)
  is taken at most once per workdir per check run and shared by every repo-scope gate; the
  walk reads directories with `getattrlistbulk` on macOS. Measured key cost per check run:
  about 40 ms on a 912-file repo with ~1k ignored files, about 0.5 s on a 775-file repo with
  224k ignored files (node_modules), of which the walk is ~0.34 s and hashing ~16 ms.
- **The secrets gate no longer flags strata's own derived data.** Shard-id sequences in
  `.strata/telemetry/*.jsonl` tripped `generic-api-key`. The repo-scope cache key leaves out
  strata's derived data (every path of the generated `strata:local` `.gitignore` block except
  `knowledge/_private/`: `.strata/index.db*`, `index.lock`, `knowledge.lock`, `garden.lock`,
  `garden.lock.mu`, `telemetry/`, `session/`, `cache/`, `bin/`, `cargo-target/`, `garden/`,
  `worktrees/`, `scripts/.venv/` and `scripts/**/target/`), so repo-scope tools must not read it
  either. `strata init` and `strata upgrade` now keep a managed `# >>> strata:derived` block in
  `.gitleaks.toml` (created, extending gitleaks' default rules, when missing) with one
  `[[allowlists]]` entry for exactly those paths, in the config file of every repo-scope gate
  in `.strata/gates.toml` that runs gitleaks (the file its `--config`/`-c` names, else
  `.gitleaks.toml`; a config outside the repository is reported, not edited). The regexes
  assume the gate scans `.` from the repository root; a gitleaks gate with an absolute
  `repo_target` or a non-empty `workdir` is not covered.
  **Existing instances:** run `strata upgrade`. **A legacy top-level `[allowlist]` table is
  migrated to `[[allowlists]]`** (same keys, with a comment marking the migration) before the
  block is added, because gitleaks 8.25+ refuses a config that has both (`[allowlist] is
  deprecated, it cannot be used alongside [[allowlists]]`) and the secrets gate would stop
  scanning. An `[allowlist]` that cannot be migrated safely (unknown keys, dotted or inline
  keys, a file that does not parse) is left untouched and `strata upgrade` prints a warning:
  convert it by hand, then upgrade again. Any other repo-scope tool that walks the tree must
  likewise be configured to skip those paths. The engine never removes a tool's findings for
  being in derived data. User files such as `.env` and `knowledge/_private/` are still scanned.
  A git-listed directory (a submodule's gitlink) is no longer content-hashed in the key; the
  walk keys its files.
- **Repo-scope gates run uncached when git cannot list the files**, instead of keying a
  partial snapshot (every file treated as ignored). `workdir = "./sub"` (or `"sub/"`) is now
  cleaned to `sub`, so its git-listed files are matched and content-hashed.

### Changed

- **Runtimes are chosen by purpose, not by a house default (D-041, supersedes D-002's script
  half).** Rust when low latency or low resource use is the priority, Python when data science
  or analysis is central, Go for fast development, concurrency and orchestration. Mixing is
  expected: a Go operator calling Rust and Python scripts through `--format json` is a normal
  design. `[scripts] default_runtime` now only picks the scaffold. The protocol block, the
  scriptsmith skill and agent, and spec 04 §5 state the rule and a shared quality bar (strict
  typing; formatters, linters, complexity limits and tests as the judges; simple beats
  complex; a few lines of custom code beat a dependency for a small need).
- **`script/runtime-justification` asks for the purpose served.** The hint used to say
  "explain why Go is not suitable"; it now names the chosen runtime's purpose.
- **Scaffolds write a `runtime_justification` TODO only when the runtime differs from the
  default** (it was always written for Python, even when Python was the default).
- **Rust gate profile runs per crate** (`module = "Cargo.toml"`), uses edition 2024 for
  rustfmt, and tests with `cargo test` instead of requiring `cargo-nextest`.

### Added

- **Rust scripts are first-class.** `strata new script <d>/<n> --runtime rust` scaffolds a
  crate on a new standard-library-only `scripts/lib/rust` (`cli`, `out`, `repo`, `exec`,
  `fsx`; clippy-pedantic clean, `unsafe_code` forbidden). `strata run` and `strata scripts
  build` compile Rust scripts with `cargo build --release` into the `.strata/bin` cache, keyed
  by a source hash, with a shared `.strata/cargo-target/`: about 4 s on the first run, then a
  cache hit. `strata init --profile rust --scripts` writes the Rust lib. The generated
  `.gitignore` block now ignores `.strata/cargo-target/` and `scripts/**/target/`.

## [0.1.20] - 2026-11-30

### Fixed

- **The secrets gate no longer flags Go module checksums.** gitleaks' `generic-api-key` rule
  matched `h1:` hashes in go.sum lines copied into patches and garden run artifacts, which
  blocked commits. `.gitleaks.toml` now allowlists lines in the exact go.sum shape (module,
  version, `h1:` plus 43 base64 characters and `=`); anything else key-like still fires. The
  deprecated `[allowlist]` table is migrated to `[[allowlists]]`.

## [0.1.19] - 2026-11-30

### Fixed

- **Emptied domains no longer leave "0 shards" hubs behind.** When a domain's last shard was
  moved or deleted, `strata hubs` kept `hub-<domain>.md` with an empty block, and the root index
  went on listing it. A hub that is still exactly the generated stub is now removed, and the
  index drops it. A hub with hand-written frontmatter or intro is kept as before.

## [0.1.18] - 2026-11-30

### Fixed

- **New instances' `deps` gate works on Go repos.** The scaffolded security profile pointed
  osv-scanner at `**/go.sum`, which osv-scanner v2 cannot read ("No package sources found",
  exit 128). So every Go repo failed `deps/tool-failed` until someone hand-edited the gate. It
  now targets `**/go.mod`. Existing instances keep their gate config; change `go.sum` to
  `go.mod` in `.strata/gates.toml` by hand.
- **The scaffolded Go exec helper passes the scaffolded SAST gate.** `scripts/lib/go/exec`
  now carries a justified `nosemgrep` for `dangerous-exec-command` (explicit argv, never a
  shell), so a new instance's first commit of the template doesn't block itself.

## [0.1.17] - 2026-11-29

### Fixed

- **A stray quote no longer fails a search.** Natural-language queries with an unmatched `"`
  (`I"ve since…`, a pasted error message) exited 4 with "query parse error: unterminated quote".
  The unmatched quote is now read as a plain character, and the rest of the query searches
  normally. Balanced `"phrases"` and every other parse error are unchanged. Found in the know
  testbed (R-22) on a user's verbatim prompt.

## [0.1.16] - 2026-11-29

### Changed

- **`search.dense` defaults to `"auto"`.** Installing the model (`strata embed install`) is now the
  only opt-in: without it, search is lexical and silent, exactly as before. With it, search fuses
  dense results by rule G5. Measured in know (R-11): no-overlap answer success +0.37 / +0.18, no
  loss on ordinary questions, +8 ms p50. `strata doctor` reports a missing model as info, not a
  warning. A partial or damaged install still warns.
- **Search no longer blocks on a large first embedding.** A search embeds at most 200 missing
  vectors inline. Beyond that it answers lexically with a one-line hint to run
  `strata embed index`. `strata embed install` now prints that next step.

## [0.1.15] - 2026-11-29

### Added

- **Source drift: `reverify-drift` garden tasks.** The plan now flags an active shard whose
  `kind: file` source changed after the source's `at` date (git commit date, or mtime outside
  git) or no longer exists, one task per shard with each drifted source as evidence (class
  validation, risk medium, planned before `reverify-stale`). File refs resolve as an
  instance-relative path, an absolute or `~/` path, or `<dir> <rev>:<path>`, ignoring a trailing
  ` (…)` note, `#anchor` and `:N-M`; globs, brace lists and placeholders are skipped. Measured in
  the know testbed (R-14): 4 of 12 audited repo-sourced shards made a claim their current
  sources contradicted within weeks, and this date check flagged stale shards at precision 0.50
  against 0.17 for unflagged ones. Read-only and plan-only; `[garden] source_drift = false`
  turns it off. Bump a source's `at` when you re-verify against it.

## [0.1.14] - 2026-11-29

### Fixed

- **`strata embed status` and `doctor` reported 0 vectors after 0.1.13.** They counted vectors
  under the bare model id instead of the recipe id that 0.1.13 stores (`bge-small-en-v1.5/doc256`).
  Search was unaffected. `embed.VectorModelID` now names the stored id, and the tests now use
  it instead of the bare id that hid the bug.

## [0.1.13] - 2026-11-29

### Changed

- **Dense retrieval embeds documents at 256 tokens instead of 512.** Indexing is 2.2× faster
  (know: 6.5 s → 3.0 s for 72 shards, about 7–9 minutes for 10k), with no significant change
  in recall (no-overlap answer success −0.014, p = 0.78; ordinary questions +0.010). Queries
  still use the model's full length. The stored model id gains a `/doc256` recipe suffix, so
  existing vectors are re-embedded automatically on the next refresh.

## [0.1.12] - 2026-11-29

### Added

- **Local dense retrieval (opt-in, `[search] dense = "auto"`).** A pure-Go BERT embedder
  (BAAI/bge-small-en-v1.5; NEON assembly on arm64, no cgo) embeds knowledge shards and inbox items
  into the index. Search fuses the vector ranking with the lexical one by rule G5: RRF with k = 5,
  dense weighted 5× when no lexical hit matched every query term. In the know testbed (R-11),
  no-overlap paraphrase success@5 rose from 0.21 to 0.48 (pre-registered validation set) and from
  0.08 to 0.52, with no loss on 98 ordinary queries. Filters apply to dense candidates too.
  `--explain` shows the gate decision, dense rank and cosine. The cost is about 9 ms per search
  (p50 16 vs 7 ms on the know corpus). When the model is missing, search stays lexical and prints
  one advisory line. The default stays `"off"` until a measured PR changes it. See
  `docs/embeddings.md`.
- **`strata embed install | status | index | remove`.** `install` downloads the pinned model
  (~134 MB, sha256-verified, atomic, idempotent) into `${XDG_CACHE_HOME:-~/.cache}/strata/models/`.
  It is strata's only networked command; `--from DIR` installs offline.
- **`strata doctor` embeddings check:** off, model missing, installed but not indexed (`--fix`
  embeds the missing documents), or installed and indexed.

### Changed

- Index schema version 2 (the `vectors` table). The first run after upgrading rebuilds the index.

### Security

- Go toolchain 1.27.3 → 1.27.4 for GO-2026-6859 (net/http, standard library), flagged by govulncheck.

## [0.1.11] - 2026-11-29

### Fixed

- **`relax_gate_df` no longer breaks small corpora.** On a small corpus, the fraction gave a df limit
  of one or two documents. That kept only relaxed candidates holding a near-unique term: on a
  ~100-document knowledge base, answer success fell from 0.97 to 0.45. The gate now engages only
  when its limit is at least 50 documents. Large-corpus behaviour is unchanged: 0.01 gives a
  limit of 100 at 10k documents.

## [0.1.10] - 2026-11-29

### Added

Search changes measured in the know testbed (R-16, R-26). Every new search option is off by
default; enable them in `.strata/config.toml` under `[search]`.

- **`phrase_synonyms`**: multi-word synonym groups match as phrases instead of loose terms.
- **`relax_gate_df`**: the any-term fallback only considers documents holding a rare query term
  (df ≤ this fraction) while still scoring every term. This cuts the fallback's cost on large corpora.
- **`tag_drive`**: a tag filter matching ≤ 100 documents drives the query plan instead of
  filtering after a full FTS scan, which keeps tag-filtered searches fast on large corpora.
- **`skip_counts`**: skips counting the relaxed result total when it is never shown.
- **`fuzzy_ranked`**: typo matching ranks trigram candidates by bm25 before its limit, and scores
  only the words with no index hit. Typo-id recall@1 at 10k rose from 0.07 to 0.89. Results no
  longer depend on how the index was built.
- **`strata show --linked-brief`**: a one-line brief of each linked shard.

### Fixed

- **Corrupt index self-heals**: a search or show that hits "database disk image is malformed"
  rebuilds the index and retries once; `strata doctor --fix` rebuilds it too.

## [0.1.9] - 2026-11-28

### Changed

- **Write-time knowledge, dogfooded in this repository** (spec 14, W-5). The 15 pending inbox
  items were filed with `strata file`: 9 new shards (secrets gate scope, garden worktree
  environment, resolve-conflict false positives, Python scaffold gaps, baseline pruning, coverage
  flake, subagent permissions, OpenSSF Scorecard, cosign-installer) and 1 dropped. The legacy
  `strata-lint` baseline shrinks from 38 to 28 findings. `[garden] write_time_since` is set and
  `.strata/vocabulary.txt` is seeded (#31).

## [0.1.8] - 2026-11-28

### Added

- **Write-time knowledge rules in `strata-lint`** (spec 14, D-034). The session that writes
  knowledge finishes it: `link/orphan` (a shard nothing but hubs links to), `shard/placeholder`
  (`TODO` skeleton or `<!-- fill: … -->` left in a shard), `inbox/unfiled` (an inbox item neither
  filed nor `deferred:`) and `hubs/stale` (a hub that differs from its regenerated form). Their
  severity depends on the stage: edits never block on completeness; `stop` blocks the session's own
  work and advises for the rest; `commit` blocks staged files (for the inbox, newly added items);
  `ci` blocks stale hubs and placeholders and warns about legacy orphans and inbox items.
- **Own-work set.** The post-edit and post-bash hooks record the knowledge files a session writes in
  `.strata/session/<id>.json`; the stop stage scopes the new rules to them, so parallel sessions in
  one tree do not block each other. Without session state, the uncommitted files count as own work.
- `strata lint --stage edit|stop|commit|ci` (default `ci`), and the optional inbox key
  `deferred: <reason>`.
- **`strata file <inbox-item>`** (D-035) files a capture in one call: `--into <id>` (after merging
  it into a shard this session edited; `--note-only` records only its sources) appends the item's
  sources and bumps `updated`; `--new <domain>/<topic>/<id>` creates the shard from its template,
  prefilled with the item's text, sources and tags; `--defer "<reason>"` sets `deferred:`;
  `--drop "<reason>"` deletes the item and logs the reason to telemetry. Hubs regenerate in the
  same call; `--format json` is supported.
- **Typed shard templates** (D-036) for every shard type and playbooks, with the type's required
  sections and explicit `<!-- fill: … -->` placeholders. Override one with
  `.strata/templates/shard/<type>.md`; `strata doctor` validates overrides.
- **`dup/candidate`**: a shard whose title (trigram Dice ≥ 0.8, or an alias collision) or body
  (MinHash ≥ 0.6) likely duplicates another live shard blocks the session's own work at `stop` and
  staged shards at `commit` (a warning otherwise). Record a reviewed non-duplicate with the new
  `distinct_from: [id]` key, which the gardener's `merge-duplicates` honors too.
- **`tag/new`**: a warning at `stop` and `commit` for a tag no other shard or playbook uses, naming
  the nearest existing tags. Tags meant to be new go in `.strata/vocabulary.txt`, one per line.
- **`expires: YYYY-MM-DD`** shard key for claims that lapse on a date (a price, a snapshot);
  distinct from `review_after`. Expired shards rank like deprecated ones and are marked
  `(expired …)` in search and `[expired …]` in `show`.
- **Retirement garden tasks** (D-037): `archive-expired`, `archive-superseded` (after
  `[garden] superseded_grace_days`, default 30) archive with `strata archive`, user-stated shards
  included and listed in the digest; `aging-draft` and `aging-deprecated` (older than
  `[garden] aging_days`, default 90) become questions.
- **Task classes and write-time lapses** (D-038): every plan task has a `class`; `file-inbox`,
  `fix-orphan` and `split-oversize` are lapses. When the stop hook's loop guard gives up with
  write-time findings, the session is recorded in `.strata/garden/lapses.jsonl`; garden debt counts
  unresolved lapses, and the digest gains **Retired** and **Write-time lapses (target 0)** sections.
- **`[garden] local_merge = "ff"`** (D-039, default off): without an `origin` remote,
  `strata garden finish` fast-forwards the default branch to the garden branch when it still points
  at the run's base, refusing rather than overwriting local changes; outcome `local-ff`.
- `[garden] write_time_since`: the date an instance adopted write-time completeness. `strata init`
  sets it; shards created since then get `fix-orphan` without D-033's age gate.
- **`/file`** plugin command: `/file <inbox-item> --into <id> | --new <domain>/<topic>/<id> |
  --defer "<reason>" | --drop "<reason>"`, a thin caller of `strata file`.
- **Write-time protocol evals**: `file-at-write`, `link-new-shard`, `defer-with-reason` and
  `no-duplicate-on-create` in the standard suite, with two new assertions, `no_file_created: glob`
  and `knowledge_complete: true` (the run's knowledge files pass `strata lint --stage commit`).
  Scenario files are validated when loaded.

### Changed

- **`strata file` and `strata new shard` are always allowed** (owner decision, 2026-11-28; spec 08
  §7, spec 14 §10 note 23). `strata perms sync` now adds `Bash(strata file:*)` (every outcome,
  `--drop` included) and `Bash(strata new shard:*)`, so the filing step that stop and commit
  require no longer prompts. `strata new script` and `strata new playbook` stay unlisted.

- **The protocol block and the instruction surfaces say the session finishes its own knowledge**
  (spec 14 §7). CLAUDE.md §3 is now "Capture and file" (file each capture with `strata file`
  before stopping; fill the template; link the new shard; extend a likely duplicate or pass
  `--distinct-from`), and §7 calls `/garden` a maintenance pass. `strata upgrade` refreshes the
  block (51 → 57 lines). The `strata-capture` skill carries the filing recipe and link-placement
  heuristic; `strata-project` has the closing session distill its lessons; `strata-garden`
  frames the run as maintenance and asks for a finding per write-time lapse; the `scribe` agent
  is for any session's bulk filing; the stop hook's knowledge nudge names `strata file`.

- **Hubs regenerate themselves.** `strata new shard`, `file`, `mv`, `supersede` and `archive` regenerate the
  affected hubs in the same call (`mv`, `supersede` and `archive` list them among the changed
  paths), and the stop hook regenerates them for the session's own shards before its gates.
- The `edit` stage never shrinks a baseline: its cheaper variants report a subset of the findings.
- **`strata new shard` writes `status: active`** from the type template and first checks for likely
  duplicates: they are listed on stderr and block the create (exit 2) unless each is covered by
  `--distinct-from <id>` or `--force` is given.
- **`strata capture`** prints up to three related shards and the reminder to file the item before
  stopping, after the item path (still the first line); it gains `--format json`.
- `inbox/unfiled` suggests `strata file`; `compatible_with` ids are now checked for unresolved
  references, like `distinct_from`.
- **`fix-orphan` counts links as `link/orphan` does:** inbox items, questions and other
  frontmatter references (`supersedes`) no longer make a shard reachable, so the gardener and the
  lint rule agree. Both count a playbook's, project.md's and script manifest's `shards:` list as
  inbound links (one shared rule, `corpus.Reach`).
- **The only live public shard is exempt from `link/orphan` and `fix-orphan`**: a fresh
  instance's first shard has nothing that could link to it. The exemption ends when a second
  live public shard exists; private, archived and retired shards do not end it.
- **`distill-project` skips a done project already distilled at close**: when its project.md
  `shards:` list is non-empty and every entry resolves to a shard (by id or alias, either tier).
  An empty list or an unresolved entry keeps the task, whose evidence lists the
  `unresolved_shards`.
- `strata capture`'s related shards must share at least two distinctive words with the capture.
- Existing instances: upgrade the `strata` binary first (an older engine ratchets the new baseline
  entries away), then run `strata hubs`, add `baseline = ".strata/baselines/strata-lint.json"` to the
  `strata-lint` gate and run `strata gates baseline strata-lint --accept` to baseline legacy orphans
  and inbox items (D-025).

### Fixed

- **Engine tests no longer act on the enclosing repository when run from a git hook.** The
  `strata check --staged` pre-commit hook ran the go-test gate with git's `GIT_DIR` and
  `GIT_INDEX_FILE` set, and tests that create temp repositories committed fixtures onto the current
  branch and set `core.bare = true` in the real repository's config. `testutil` drops git's hook
  variables in every test binary, and the engine's own child processes in other repositories (the
  protocol eval's fixture, the garden worktree's supervisor, the perf bench) drop them too
  (`internal/gitenv`).

## [0.1.7] - 2026-11-22

### Security

- **Releases are built, signed and attested in CI.** `just release` now only checks and pushes the
  tags; `.github/workflows/release.yml` runs goreleaser, signs `checksums.txt` with cosign
  (keyless, GitHub OIDC) and attaches SLSA build provenance to a draft release. Verify downloads
  with `gh attestation verify` or `cosign verify-blob` (see the README).
- **Repository hardening for OpenSSF Scorecard.** `SECURITY.md` with private vulnerability
  reporting, Dependabot for Go, npm and Actions, every Action pinned to a commit SHA, CodeQL for Go
  and TypeScript, a Scorecard workflow and badge, and a branch ruleset on `main` (PR, review and
  green checks required). `minimatch` in the plugin's dev dependencies is lifted past its ReDoS
  advisories.

### Changed

- Dependencies: `golang.org/x/sys` 0.50.0; plugin dev tooling on TypeScript 6 and
  eslint-plugin-sonarjs 4; GitHub Actions on their current major versions.
- `just release-snapshot` works again (it picked up the `engine/v*` tag and failed).

## [0.1.6] - 2026-11-21

### Fixed

- **The `deps` gate works inside a garden worktree.** It now passes the lockfiles to osv-scanner by
  name. Before, it walked the repository, and osv-scanner obeyed the main checkout's ignore rule
  over `.strata/worktrees/`, found no packages and failed the gate, so a headless garden run ended
  as `failed-verify` with nothing wrong. Existing instances: in `.strata/gates.toml`, drop
  `scope = "repo"` and `"-r"` from the `deps` gate.
- **`strata garden finish` reads the pull request's address from tea's output.** tea wraps it in a
  terminal hyperlink; before, `finish` created the PR, then failed with "no pull request URL" and
  left the run's lease and worktree behind.

## [0.1.5] - 2026-11-15

### Added

- **`compatible_with` shard key.** A `resolve-conflict` false positive can now stay resolved: list
  each shard in the other's `compatible_with` and the gardener stops raising the pair. Before, skipping
  the task did not persist, so the same pairs came back on every plan.

### Fixed

- **The ratchet no longer shrinks a baseline on a degraded run.** A gate run that produced new
  findings leaves its baseline alone. Before, running `strata check` where pyright could not see the
  project's virtualenv turned 711 baselined type errors into import errors, and the ratchet deleted
  the 711 entries as "fixed".
- **`strata garden finish` works in repositories without a remote.** It keeps the branch for local
  review, saves the digest beside the run's plan and records the new outcome `local`. Before, it
  failed at the push and left the lease held. `garden start` no longer queries the forge without a
  remote.
- **`garden finish` and `garden abort` work from inside the garden worktree.** Before, they reported
  "no /garden run is active".
- **The typos gate skips `.strata/baselines/`**, whose hex fingerprints read as misspellings.
- **`[scripts] default_runtime` is honored.** The runtime-justification lint and the CLAUDE.md
  protocol block used to hardcode Go; both now follow the configured default, so a Python
  repository can set `default_runtime = "python"` without every script needing a "why not Go".
- **Garden supervisor tests pass under the pre-commit gate.** Their git helper now drops the
  `GIT_*` variables a hook exports, as `garden` already does.
- **The plugin no longer contradicts the engine's hint.** On a not-an-instance error it suggested
  `strata init` even when the engine's hint named the actual fix (for example, committing
  `.strata/config.toml` on the default branch before `/garden`).

## [0.1.4] - 2026-11-14

### Added

- **The gardener can run on its own (D-031).** With `[garden] auto_launch = "on"` (opt-in per
  repository), session start launches a detached, headless garden run when garden debt is due: the
  oldest inbox item is 3 or more days old, the plan has 10 or more actionable tasks, or the last run
  was 7 or more days ago with work waiting. It launches at most once a day and waits while a garden PR
  awaits review. The run's result is still a pull request you review; the gardener never merges.
- **`strata garden launch`** starts a supervisor that runs `claude -p` on Opus at medium effort
  (D-032) in the garden worktree. It uses `acceptEdits` and a minimal allowlist: no push, no forge
  CLI, and no garden finish/abort/resume. The supervisor kills a hung agent, verifies with
  `check --all` and `bench retrieval`, and opens the PR only when both pass.
- **Garden runs survive being lost.** The run marker becomes a lease with an owner, a heartbeat, a
  30-minute expiry and a fence. A gardener that lost its lease is refused with the new exit code 7,
  including at commit time. `strata garden resume` takes over a lost run, salvages its uncommitted
  work, and escalates a task that crashed the run twice. A run is marked stuck after 3 attempts.
- **`strata garden status`** shows the lease, progress, recent history and garden debt.
  **`strata garden task start|done|skip|escalate`** records progress, and the engine renders the PR
  digest from it.
- **Garden debt** appears in `strata status` (`garden_debt`), in the status line (`garden due`,
  `garden lost`) and at session start.

### Changed

- **`fix-orphan` skips shards younger than 30 days** (`[garden] orphan_min_age_days`, D-033). Before
  this, every shard in a young knowledge base was flagged as an orphan.
- The plugin's gardener agent is pinned to `model: opus` instead of inheriting the session's model.
- `strata doctor --fix` no longer deletes a garden run that can be resumed.

## [0.1.3] - 2026-11-13

### Documentation

- **Project records specified (not yet implemented):** `docs/spec/05-projects.md` now defines the
  standard file family every project carries — `request` (verbatim ask), `requirements` (stories with
  nested acceptance criteria), `spec`, `test-plan`, `decisions` (attributed, with ratification of key
  Claude decisions), `findings`, `sources` and `outcome`, alongside the existing `project`, `plan`,
  `log` and `handoff` — with per-file structure, mutation rules and validation, plus profiles
  (`feature`, `bugfix`, `audit`, `research`, `initiative`). Decisions D-026–D-030.
- **`projects/` version control becomes a per-instance choice** (`local`, `records` or `all`, asked
  at `strata init`); this supersedes D-013 in the spec. The engine still behaves as `local` until
  the implementation lands.

## [0.1.2] - 2026-11-13

### Fixed

- **Capture filenames no longer split words:** `Slugify` cut slugs at exactly 40 characters, so a
  capture filename could end mid-word ("checker" lost its last letter), and spell-check gates then flagged the
  name. It now cuts at the word break nearest the limit, before or after it, and still cuts at the limit
  when the text has no break. Question ids get the same fix. A slug can now run a few characters past 40.

## [0.1.1] - 2026-11-08

Fixes found by installing 0.1.0 into a fresh repository through the public path.

### Fixed

- **Plugin:** `session.start` threw because `/resume` is a Claude Code built-in, and the refusal
  aborted every registration after it (`/project`, `/strata`, the status line, the
  `strata_search`/`strata_show` tools, the version check). Resume is now `/strata resume [slug]`.
  Each command and tool registers on its own, so a refused name is logged and skipped.
- **Gates fail closed:** a tool that exits non-zero without reporting a finding is now a blocking
  `tool-failed` error, not a pass. Before this, semgrep's exit 7 on a missing `--config` path (it
  still prints valid, empty SARIF) made the `sast` gate pass everything.
- **`strata init`** creates `.strata/semgrep/rules.yml` (empty starter rules) for the security
  profile's `sast` gate, and `strata upgrade` restores it when gates.toml reads the directory
  and it is missing.
- **Gate cache:** `config_files` entries may name directories (every file under them is
  hashed). The security profile's `sast` gate declares `.strata/semgrep/`, so rule changes
  invalidate cached results.
- **Version:** `doctor`, `init`/`upgrade` and `bench protocol` report the module version for
  `go install …@vX.Y.Z` builds, as `strata version` already did, instead of `0.1.0-dev`.

### Added

- `strata doctor` checks that the Claude Code plugin is installed and matches the engine
  (warning only: the hooks enforce without it), as docs/spec/09-cli.md §4 specifies.
- Quickstart: the trust-dialog step (Claude Code ignores `.claude/settings.json` permissions in
  untrusted workspaces) and the macOS quarantine note for browser-downloaded binaries.

## [0.1.0] - 2026-11-08

First release: the full v1 design in `docs/spec/` (Phases 0–12 of the build plan).

### Added

- **Knowledge base** (`knowledge/`): Markdown + YAML frontmatter shards with a schema, size
  limits, trust levels and lifecycle; `strata new shard|playbook`, `capture` (inbox; `--type correction` records corrections),
  `mv`, `supersede`, `archive`, generated hubs, and `questions ask|answer|apply|list|show` for
  escalations to a human. `strata lint [--fix]` validates everything.
- **Retrieval**: SQLite FTS5 index refreshed incrementally on every call (p95 ≈ 11 ms freshness
  check at 10k documents); `strata search` (BM25 with field weights, synonyms, trigram/edit
  fuzzy matching, any-term relaxation for natural-language questions, filters such as
  `kind:` `tag:` `domain:` `stale:`), `strata show` (many ids, one call, in order), `context`,
  `related`, `map`, fleet search across repositories.
- **Scriptorium** (`scripts/`): manifest-described Go and Python scripts with declared side
  effects, built and cached, run through `strata run` (policy-enforced: read-only scripts may
  not write); generated catalogs; shared libraries.
- **Projects** (`projects/`, local-only): chronicle logs with typed entries, handoffs,
  `strata resume`, and opt-in tracking of selected files via a managed `.gitignore` block.
- **Gates**: a language-aware gate runner (Go, Python, TypeScript, Rust, shell, docs, security)
  with output parsers, fix-mode gates, results cache, baselines with a ratchet, suppression
  rules, and per-module runs; `strata check [--changed|--staged|--all]`, `strata gates`.
- **Claude Code hooks** (`strata hook …`, wired by `strata init`): session-start orientation,
  pre-edit guards for generated files and managed blocks plus a once-per-file advisory,
  post-edit gates that block on findings, a bounded Stop gate with a once-per-session knowledge
  checkpoint, pre-compact handoff reminders. Hooks fail open.
- **Gardener**: `strata garden` (deterministic fixes and a plan of 16 task types) and
  `strata garden start|finish|abort` for `/garden`: a worktree, the `strata:gardener` agent,
  verification, then a draft → ready pull request through `gh` or `tea`. It never merges.
- **Plugin** (`plugin/`): `/garden`, `/capture`, `/promote`, `/bench`, `/resume`, `/project`,
  `/strata` (pane); status line; `strata_search`/`strata_show` model tools; agents (gardener,
  scout, scribe, scriptsmith, verifier) and skills.
- **Lifecycle**: `strata init` (idempotent, `--dry-run`, profile detection), `upgrade`,
  `doctor [--fix]`, `perms sync`, `status`, telemetry (`telemetry stats|prune`, local only).
- **Evals**: `strata bench retrieval` (recall@k, MRR, nDCG, latency, output size vs baseline),
  `strata bench protocol` (headless Claude Code sessions scored on tool-call traces; 12-scenario
  standard suite), `strata bench perf` (budgets from the spec).

### Measured at release

- Performance (10k-document corpus, Apple M-series): version 3.4 ms · freshness 10.9 ms ·
  search 18.8 ms · show ×10 17.0 ms · refresh after 10 edits 34.5 ms · rebuild 1.6 s ·
  hook post-edit 8.1 ms · hook session-start 25 ms · garden plan 2.2 s — all within budget.
- Retrieval bench (engine repo, 34 queries): MRR 0.944, recall@5 0.956, nDCG@10 0.947.
- Protocol suite (claude-opus-5-5, 3 runs each): 12/12 scenarios pass (11 at 3/3).

[Unreleased]: https://github.com/zbmowrey/strata/compare/v0.3.0...HEAD
[0.3.0]: https://github.com/zbmowrey/strata/compare/v0.2.0...v0.3.0
[0.1.9]: https://github.com/zbmowrey/strata/compare/v0.1.8...v0.1.9
[0.1.8]: https://github.com/zbmowrey/strata/compare/v0.1.7...v0.1.8
[0.1.7]: https://github.com/zbmowrey/strata/compare/v0.1.6...v0.1.7
[0.1.6]: https://github.com/zbmowrey/strata/compare/v0.1.5...v0.1.6
[0.1.5]: https://github.com/zbmowrey/strata/compare/v0.1.4...v0.1.5
[0.1.4]: https://github.com/zbmowrey/strata/compare/v0.1.3...v0.1.4
[0.1.3]: https://github.com/zbmowrey/strata/compare/v0.1.2...v0.1.3
[0.1.2]: https://github.com/zbmowrey/strata/compare/v0.1.1...v0.1.2
[0.1.1]: https://github.com/zbmowrey/strata/compare/v0.1.0...v0.1.1
[0.1.0]: https://github.com/zbmowrey/strata/releases/tag/v0.1.0
