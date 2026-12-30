# 15 — Modules: another repository's notes, read-only (2026-12-24)

**Status: opt-in, off unless declared** (owner, 2026-12-25). The measurements and the designs
compared are in the `know` repository, `projects/strata-cross-repo/modules/design.md` (ERG-2203).

For local stores you own and trust, `strata modules register pool ../pool --direct`
sets both `live = true` and `direct = true`. Search and qualified show use the app's
own index and working tree, with the same level of access as local commands.
This includes unexported records. Ordinary searches exclude private and archived
notes by default. Explicit ID reads behave like local show. Direct access cannot
be combined with include filters. By default, index refreshes happen in the app. Its own
modules are never traversed. Only enable this in trusted consumer configurations.

### Private module indexes for sandboxed search

Set `STRATA_MODULE_INDEX_DIR` to an absolute, private directory outside the
checkouts (mode 0700, no `?`, `#` or `%`). Unset or empty keeps the defaults.
Search and qualified show put persistent module databases, SQLite sidecars
and writer locks there. The local index stays local. Source paths, permissions
and export checks stay the same. Export-only live searches stay in memory.

For a direct module the subdirectory is `direct-<sha256>`, using lowercase
hex over the cleaned absolute provider root in UTF-8, without a trailing
newline or symlink resolution. A snapshot uses `snapshot-<sha256>-<sha256>`
over the absolute copy root and the exact bytes of its `.strata/module.json`
respectively, so changed pins or export rules cannot reuse an old index.

Give each worker a fresh directory. Before launch, use SQLite online backup
on each existing root's `.strata/index.db` into its subdirectory as `index.db`.
Open the source with normal WAL access and query-only mode. Close both
connections before handing off. Never copy a live database file or its locks.
A normal search refreshes each copy from source and builds missing indexes.
Seed before using `--no-refresh`. Copies can contain unexported text, so
remove the entire private directory when the worker exits.

### Module access

For a direct registration, use `strata capture --module pool "finding"` and
`strata file --module pool <item> --new <domain>/<topic>/<id>`. The item comes
from capture and is relative to the selected store. The filing reminder includes
the destination. `lint` and `hubs` also accept one direct module. Omitting the
flag keeps the command local. Unknown, missing, and read-only destinations fail
before the operation. The target's normal permissions and validation apply.

For live access limited to exported notes, use `strata modules register pool ../pool --live`
or set `live = true` under its `[[modules]]` entry. Search and qualified show read the current
working tree, including uncommitted edits on any branch. The provider's current
export rules, consumer path filters and sensitive note exclusions all apply.
Only eligible notes enter a request-local lexical index in memory. No copy or pin
persists. Search does
not traverse the target's own modules. An unavailable source is skipped with a warning
in automatic search. Use `modules status` to check availability. Switching an old
snapshot to live makes its copy obsolete and the next sync removes it.

The rest of the snapshot rules apply to registrations without `live = true`.

A **snapshot module** is a set of notes that another Strata repository (the *provider*) chooses to export,
copied into this one (the *consumer*) at a pinned commit. The consumer can search and show them. It
cannot change them, run their scripts, or be changed by them.

## 1. Two declarations, both tracked by git

`strata modules list` (also `strata modules`) prints registered names and optional descriptions
in declaration order, including unsynced modules. It reads only the consumer configuration.
Use `--format json` for a versioned list or `modules status` for pin and provider details.

`strata modules register pool ../pool --description "Hockey pool rules and scoring"`
appends a validated declaration to the consumer configuration. Repeat `--include` to narrow
the export to specific globs. Duplicate names are refused. No provider access or sync occurs
during registration. Review the declaration and run `strata modules sync pool` to pin the notes.

The consumer names the module; the provider allows it. Either alone does nothing.

```toml
# consumer: .strata/config.toml
[[modules]]
name = "pool"                    # [a-z0-9][a-z0-9_-]*, not local or all
description = "Hockey pool rules and scoring"  # optional, local to this consumer
path = "~/code/pool"             # a local git repository: absolute, ~/ or relative to this root
paths = []                       # keep only exported files matching these globs (default: all)

# provider: .strata/config.toml
[export]
paths = ["knowledge/models/**"]  # globs under paths.knowledge; empty (the default) refuses everyone
```

`.strata/modules.lock` in the consumer records each module's path, commit and date. Commit it. A pin
counts only for the path it was made from: a module pointed at another repository is pinned anew, and
`sync` deletes the copy and pin of a module that is no longer declared. An entry whose name is not a
module name is an error, and nothing is deleted.

## 2. What is copied

`strata modules sync` reads the provider's **git objects** (never its working tree) and writes
`.strata/cache/modules/<name>/`, which is git-ignored and can be deleted at any time. It writes and
deletes copies nowhere else: a link in place of `.strata`, `cache` or `modules` is refused, and a link
inside the cache is deleted, never followed.

- Only regular `.md` files under the provider's knowledge directory that an export glob matches.
- Never a path with a component that starts with `_` (`_private`, `_inbox`, `_questions`, `_hubs`,
  `_archive`), whatever the globs say. Never a symlink or a submodule.
- Never a note whose frontmatter has a `sensitive` key, at any depth and in any letter case, with any
  value but `false`; nor a note without readable frontmatter that has the word anywhere. Lint keeps such notes in
  `_private`; this holds when a commit got past lint. Marking a note withdraws it from older pins too.
- The copy is an instance with a configuration of its own: telemetry off, no gates, hooks or modules.
  The provider's configuration is read for its exports and knowledge directory only and never applied; an
  error does not quote it. Modules do not chain. `search.dense` is the consumer's, and drift is not
  checked, because a note's sources are in the provider.
- Git reads the objects as committed: replace refs and grafts are ignored, and no program that the
  provider's git configuration names is run.
- Nothing is written in the provider: no index, no telemetry, no cache.

**Consent.** A file is copied only when the provider's configuration exports it **twice**: at the tip of
its `main` branch, so that a withdrawal counts for a consumer pinned to an older commit, and at the
pinned commit, so that no pin reaches text that was cleaned up before the export was granted. The tip
must also still have the file under the same path: a note deleted there, or moved to `_private` or out
of the export, is withdrawn. A renamed note is therefore missing from an older pin until `--update`.
The pin must be in `main`'s history. The branch is fixed: a consumer that could name another ref could pick an
old commit that still grants what was withdrawn.

When the export is withdrawn, or `main` was rewritten without the pinned commit, the next sync deletes
the copy with its index and fails. When the exports, the declared `paths` or the provider's knowledge
directory change, or a note was removed or edited, the copy is rebuilt from nothing, so no text of a
withdrawn note stays in the index. Until that sync the copy stays readable. `strata modules exports`, run in the provider, lists what it
would hand out (from the branch `main`; `--ref` previews another commit). Exports that are
not globs under the knowledge directory are invalid, and an invalid one refuses everyone.

A pin gives the text as it was at that commit. Consent goes by path, not by content: text that was
edited out of a note after the export was granted stays reachable from an older pin while the note's path
is still exported, also when another note now has that path. To pull such text back, stop exporting the
path or rewrite `main`'s history.

Exported text can still name what is not exported (a `[[link]]`, a path, a person). Check the notes
before exporting them.

## 3. Pins and staleness

A plain `sync` restores the pinned commit; only `sync --update` moves a pin. A
pin is a full commit id: a branch name in the lock is an error. `strata modules status`
shows how many commits the pin is behind, whether the provider changed its exports or removed a copied
note, and whether its `main` still has the pin. One module that cannot be synced or opened does not stop the others. Listings and
`show` print the pinned commit and its date. `search` and `show` never contact the provider.

## 4. Search and show

- By default `strata search` stays local. Consumers may set `module_limit = 2` under
  `[search]` to search every registered store automatically. Keep the full local listing,
  then append up to that many lexical hits per module (at most the requested limit per
  module). A relaxed any-term match needs two substantive words in the ID, title
  or summary (one if the query has just one). Strict matches can come from the body.
  Automatic listings skip typo expansion. Omit modules without a hit. Explicit `--module` always
  wins, including `--module local`. Searching never syncs or writes to providers.
  When a module has a hit, this repository heads the listing even with none, and telemetry records the search as one of
  its own notes. Each header gives its store's full count; `total` counts every local match but only the module hits
  listed, because `--limit` brings no more of them (`--module <name>` does).
  A module without a readable copy is left out with a warning that names the sync command (or, for a missing
  live checkout, `strata modules status`). JSON output lists it in `skipped` as `{module, reason}`, the reason being
  `not_synced` or `unavailable`. The exit code stays 0. Automatic listings carry no suggestions.
  `strata modules list --format json` includes each declared path for local authoring.
  Session start names the modules only when automatic search is enabled: those a search includes, and
  apart from them those without a readable copy. A standalone instance has no extra messaging.
- `--module pool` searches that module only, with its own index and the full pipeline (03 §4).
- `--module local,pool` lists this repository's hits, then the module's, each under a header line.
  `--limit` is split between the stores, with at least one hit each. Scores of two stores are not comparable, so they are never
  merged. `all` stands for every declared module.
- When some of several selected stores fail, the others' hits are still listed and the command exits 3; JSON output adds
  `error` with `message`, `hint`, `code` and `modules` (the stores that failed). When none can be searched, or the one
  selected store fails, there is no listing. A search of one store without a hit keeps its suggestions, with ids as `pool:<id>`.
- When another process is refreshing a module's index, `search` and `show` say on stderr which module may be slightly stale.
- Hits print as `pool:<id>`; `strata show pool:<id>` reads one. An id of this instance always wins.
  `--budget` covers all documents of the call together, whichever store they come from. An id that cannot be read costs
  only itself: JSON output is one object with `docs`, `missing` and `error`, and the exit code is that of the error.
- `show` marks a module's note: it informs here, and its decisions and standards bind only work in
  the provider. Its trust level is printed as the provider set it. `--brief` says so once per module.
- The query and the ids shown are recorded in the consumer's telemetry, never in the provider's. The gardener does
  not count a search of modules alone as a gap in this instance's notes.

**Why automatic search has a separate budget.** On know's 428 judged questions a grouped listing of 5
lost 0.074 nDCG@5 to the plain one, and one listing merged by score, which 01 §10 removed, lost 0.150.

## 5. Scripts

Modules do not carry scripts. A script needs its own repository's data, tools, lockfile and
side-effect policy, so `strata run pool:<id>` refuses and prints the command that runs it there:
`strata --root <path> run <id> -- …`.
