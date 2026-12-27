# 03 — Search and Index

Retrieval is the most frequently exercised path in Strata. It must be fast enough to be reflexive, accurate enough to trust, and frugal with context.

## 1. Retrieval ladder (how Claude is expected to use it)

Each rung costs roughly 5–10× the one above it. Stop at the first rung that answers the question.

1. `strata search <query>` → ranked one-line results (~60–120 tokens per hit).
2. `strata show <id> [<id>…]` → full content of exactly the shards needed, **all in one call, in the order given**.
3. `strata show <id>#<heading>` → just one section when the shard is long.
4. `strata show <ids> --links 1 --budget 4000` → the shards plus their 1-hop neighborhood, within a token budget.
5. `strata related <id>` / `strata map <domain>` → when you don't know what exists.
6. Outside sources (code, web) — and then **capture** what was learned.

## 2. Indexed corpora

| `kind` | Source | Title / summary from |
|---|---|---|
| `shard` | `knowledge/**/*.md` excluding `_inbox`, `_questions`, `_hubs` | frontmatter |
| `hub` | `knowledge/_hubs/*.md` | frontmatter |
| `inbox` | `knowledge/_inbox/*.md` | first line / frontmatter |
| `question` | `knowledge/_questions/*.md` | `## Question` first line |
| `script` | `scripts/**/script.yaml` (+ source docstring) | manifest `name`, `summary` |
| `playbook` | `*/SKILL.md` in each `[paths] skills` folder (default `.claude/skills`); plugin skills are not indexed | skill `name`, `description` |
| `project` | `projects/*/project.md`, `plan.md`, `handoff.md`, `log.md` entries (each dated log entry indexed as its own document `project:<slug>/log#<date>`) | project frontmatter / entry heading |
| `private` | `knowledge/_private/**` | frontmatter; never leaves the machine (see 11) |

Default search scope: all kinds except `archived` status and `private` (`--private` includes it).

## 3. Index schema (SQLite, WAL)

```sql
CREATE TABLE files (path TEXT PRIMARY KEY, size INT, mtime_ns INT, hash BLOB, kind TEXT);
CREATE TABLE docs (
  rowid INTEGER PRIMARY KEY,
  id TEXT UNIQUE NOT NULL,          -- shard id / script id / playbook name / project slug / composite
  kind TEXT NOT NULL, path TEXT NOT NULL, src TEXT NOT NULL, anchor TEXT,  -- src: source file (one file may yield many docs)
  domain TEXT, topic TEXT, type TEXT, status TEXT, trust TEXT,
  title TEXT NOT NULL, summary TEXT, created TEXT, updated TEXT, verified_at TEXT, review_after_days INT,
  side_effect TEXT, runtime TEXT,   -- scripts
  bytes INT, lines INT, tokens_est INT, private INT NOT NULL DEFAULT 0,
  meta_json TEXT                    -- full frontmatter for --meta and filters on arbitrary keys
);
CREATE VIRTUAL TABLE docs_fts USING fts5(
  title, aliases, summary, tags, headings, body,
  content='', contentless_delete=1, tokenize='porter unicode61 remove_diacritics 2');  -- contentless_delete: needed for incremental refresh
CREATE VIRTUAL TABLE names_tri USING fts5(name, tokenize='trigram');  -- ids, titles, aliases: fuzzy/substring
CREATE TABLE tags (doc INT, tag TEXT);              CREATE INDEX tags_tag ON tags(tag);
CREATE TABLE aliases (alias TEXT NOT NULL, doc INT NOT NULL, PRIMARY KEY (alias, doc));  -- every declaration, keyed by schema.AliasKey (lowercased, trimmed)
CREATE VIEW alias_owner(alias, doc) AS …;  -- the one document each alias names (rule below)
CREATE TABLE links (src INT, dst_id TEXT, anchor TEXT, kind TEXT);  -- kind: wikilink|related|supersedes|scripts|gates|verify
CREATE INDEX links_dst ON links(dst_id);
CREATE TABLE sections (doc INT, ord INT, heading TEXT, slug TEXT, start_byte INT, end_byte INT);
CREATE TABLE applies_to (doc INT, glob TEXT);
CREATE TABLE meta (key TEXT PRIMARY KEY, value TEXT);  -- schema version, corpus stats, last refresh
CREATE TABLE vectors (doc INTEGER PRIMARY KEY, model TEXT NOT NULL, dim INT NOT NULL, vec BLOB NOT NULL);
  -- dense retrieval (§4 step 7): one little-endian float32 vector per shard/inbox doc; filled only
  -- when search.dense = "auto" and the model is installed; deleted with its doc; other models' rows dropped
CREATE TABLE departures (src INT, dst_id TEXT, reason TEXT, what TEXT);  -- departs_from edges (02 §2.4); shown, never searched or ranked
CREATE INDEX departures_dst ON departures(dst_id);
```

Schema version 2 added `vectors`, version 3 `departures`, version 4 keyed `aliases` on (alias, document) and added `alias_owner`; as with every schema change, a version mismatch rebuilds the index. With `--no-refresh` nothing would fill the rebuilt index, so a mismatch is refused instead: exit 1 with both versions named, and the index left as it is.

**Alias ownership.** `aliases` keeps every (alias, document) pair the corpus declares. When several documents declare the same alias, the one it names is chosen on read by a fixed rule, never by the order the index saw the files in: an exact id match wins first (a document whose id is the string beats any alias); among the declarers, the best kind by the id-collision rank (shard, hub, question, script, playbook, inbox, project) wins, then the lowest id in byte order. `alias_owner` applies the rule; `show` resolution, the exact short-circuit (§4) and link resolution in the graph read it, so a link to a shared alias is an edge to its owner only. Fuzzy matching (§4 step 3) compares each document's own declared aliases. Deleting the owner, or editing it to drop the alias, hands the alias to the next declarer at once, and an incrementally refreshed index answers exactly as a cold rebuild (a replay of 50 git-history checkouts on the testbed instance found 29 differing before this rule). Two documents declaring one alias is still ambiguous for the reader; give each alias to one document.

One table sits outside the versioned schema and is created on first use: `source_stat2 (path TEXT PRIMARY KEY, size INT, mtime_ns INT, hash TEXT, full TEXT)`, the cache behind the drift marker (§6.1). It holds the source hash ([02](02-knowledge.md) §2.1) and the raw-bytes hash of each cited file that a search or show had to read, with the size and mtime it was read at. Like the rest of the index it is disposable.

Body text is stored contentless in FTS (files are the source of truth); `show` reads files directly, using `sections` offsets for `#heading` slices. Hash + mtime guarantee `show` never serves content that differs from disk.

## 4. Ranking

Deterministic, explainable (`--explain` prints the score breakdown per hit).

1. **Exact short-circuit.** If the whole query equals an id or alias (case-insensitive), that document ranks first with score ∞. A shared alias matches only its owner (§3, alias ownership).
2. **Lexical.** FTS5 `bm25()` with column weights (configurable): `title 10, aliases 8, summary 5, tags 4, headings 3, body 1`.
3. **Fuzzy assist.** If lexical results < `limit`, or the query contains a token with no FTS hits, trigram matches over `names_tri` are merged with a discounted score (0.5×) — catches typos and partial ids.
3a. **Relaxation.** If the strict query (all terms, `AND`) yields fewer than `limit` candidates and it has ≥ 2 meaningful terms, the terms are `OR`ed (stopwords such as *how, the, is, after* dropped) and the extra matches merged at 0.6× — keeping only those within 30% of the best relaxed BM25 score. Natural-language questions ("keep claude working after stop") then find the shard that matches most of their words. (Added during dogfooding: MRR on the engine bench 0.57 → 0.94.)
4. **Synonym expansion.** Query tokens are expanded via `.strata/synonyms.txt` (`k8s, kubernetes`, `pg, postgres, postgresql`) as FTS `OR` groups, original token weighted 1.0, synonyms 0.7.
5. **Multipliers** (applied to the normalized lexical score):

| Signal | Multiplier |
|---|---|
| status `active` / `draft` / `deprecated` / `superseded` | 1.0 / 0.8 / 0.5 / 0.3 |
| trust `user-stated` / `verified` / `observed` / `inferred` | 1.15 / 1.1 / 1.0 / 0.9 |
| stale | 0.85 |
| expired (`today > expires`, [02](02-knowledge.md) §7) | status multiplier capped at the deprecated 0.5 |
| kind boost (config; default `shard 1.0, playbook 1.0, script 1.0, hub 0.6, project 0.9, inbox 0.8, question 0.7`) | as configured |
| filter-target kind (when `--kind` given) | n/a (filtered) |

6. **Tie-break:** score desc, then `updated` desc, then id asc. Every list cut by a limit (the dense top 50, the typo candidates of step 3) also breaks ties by id, never by rowid, which records the order the index saw the files in. Output is fully deterministic for a given corpus and query, whatever the index's history.
7. **Dense fusion (`search.dense = "auto"`, the default; active once the model is installed; [embeddings](../embeddings.md)).** When the model is installed and the index has vectors, and the query has free-text terms:
   - The lexical stages above run with a limit of at least 50, so relaxation behaves as in the measurement. The lexical list is the top 50 after multipliers.
   - The query's positive terms, prefixed with bge's retrieval instruction, are embedded once. Exact cosine ranks every stored vector whose document passes the same filters (kind, tag, type, status, path, private, archived, exclusions). The dense list is its top 50.
   - **Fusion:** reciprocal rank with k = 5 and equal weights. Through 0.1.44, rule G5 (know R-11) gave the dense list weight 5 when no lexical hit matched every query term. One page that lists everything, such as a generated hub or a project handoff, could flip that weight for every other document (know ERG-1882), and the weight buried good lexical hits (know L-188). Exempting those pages from the test ranked worse than equal weights (know ERG-1907). A document's fused score is Σ wᵢ / (k + rankᵢ) over the lists it appears in. The dense term is multiplied by the document's status multiplier (table above, expired capped at 0.5); the lexical rank already reflects it. Without this, a superseded near-duplicate of the current shard took dense rank 2 and fused into the top 3 (know L-012/R-30: 31 of 49 affected questions listed a superseded twin in the top 5; 3 with the fix). Scaling the cosine instead over-demotes drafts, because cosines sit in a narrow band.
   - **Named projects (know L-190).** Project records have no vectors, so shards that have one outrank them however well they match (know L-187: the right record was in the top 20 for 0 of 40 questions). When the query names a project, the first 3 of its records in lexical order are a third fused list with the dense list's weight and the same status multiplier. A query names a project when it holds the slug's words as consecutive tokens (split and plural-folded as in §4a, so `ci-flake` and `ci flake` both count); a slug that is also the name of something else counts only beside the word `project` (`tube project`): a one-word slug, or one that is also the id of a document that is not a project record (`hockey-pool`, when a shard has that id). Those are mostly apps that shards describe, and lifting their project records pushes those shards out. Measured on know: right record in the top 5 for 36 of 40 questions that name the project (0 before), gate suite unchanged (nDCG@10 +0.0004, p = 1.00). Rejected there: vectors for project records (nDCG@10 −0.045), a reserved fifth place for the best project record (recall@5 −0.047), and one-word slugs without `project` (nDCG@10 −0.008). A query that names no project ranks as before; use `--kind project` or `--project`.
   - **The script that fits (know ERG-2949).** Notes outnumber scripts, so the right script was in the first five for 21 of 89 everyday requests, against 84 of 89 when only scripts were searched. Scripts have vectors, but they are kept out of the notes' dense list. A script fits when its cosine is at least 0.61 and at most 0.08 below the best note's, and its BM25 score is at least 0.4 of the best. Of those that fit, the one with the best fused rank among the scripts gets a dense term at the rank its cosine would take. It is listed as **one extra row**, at its own rank but no lower than row 5 (last when the limit is below 4), so `--limit N` can return N + 1 rows. The notes keep their rows and order. A script that does not fit and matches only some of the query's words is dropped; one that holds every word, matches exactly, or has no vector yet ranks as before. When the filters leave no shard or inbox item with a vector (`--kind script`), scripts are fused like any other list, with no extra row. The limits were chosen on half of the requests and of know's judged questions. Result: 30 of 44 there and 36 of 45 on the held-out half (before: 7 and 14), and a script shown for 1 of 60 requests that none serves (before: 2). On 428 judged questions no note left the listing or changed order. The fifth note moves to row 6 when a script is added below row 4, so recall@5 by position falls (0.436 → 0.426). Rejected: a fifth place taken from the notes, a second script row (no more right scripts on the tuning half), and looser limits (up to 5 more of 44, with a wrong script for up to 7 of 30 requests).
   - Exact id/alias matches stay first. The rest sort by fused score, then by first appearance (lexical order, then dense order). Printed scores are fused ÷ best fused.
   - Measured with equal weights, against rule G5 on know's 428 judged queries: nDCG@10 0.555 to 0.576. On 190 sealed queries: 0.524 to 0.600 (know ERG-1907).
   - `--explain` prints whether some lexical hit matched every term (`gate=strict`) or none did (`gate=relaxed`), which changes no rank, and, per hit, its lexical rank, dense rank, cosine, rank among the named projects' records (if any) and fused score. `json` adds `"dense": {model, gate, k, lexical_weight, dense_weight, lexical, candidates, embed_ms}`.
   - Missing vectors are added before the search: at most 200, and none started after 10 s. If some are still missing, a warning on stderr counts them and the next search continues. The dense list is fused only while at least 75% of the eligible documents have a vector; below that search is lexical, because a half-filled dense list ranks worse than none ([embeddings](../embeddings.md)). `strata bench retrieval` adds all vectors, without a limit.
   - If the model is missing or the index has no vectors, search is lexical and prints one advisory line on stderr, never an error.

### 4a. Search scopes (`[[search.scopes]]`, off unless configured)

An instance can hold many notes about one subject (an app, a client) that generic questions do not concern. In know, 145 app shards added to about 700 put an app shard in the top 5 of 77 of the 90 generic queries that got worse. A **scope** names such a set; a hit that belongs to a scope is demoted unless the scope is **active** for the request.

- **Membership.** A document belongs to a scope when its root-relative path matches one of the scope's `paths` globs or its `topic` is in `topics`, and its path matches none of `exempt` (hubs, overviews). Globs are compiled once per process; a `dir/**` glob is a prefix test. No corpus scan: membership is tested on the ranked candidates only. Tags do not select members (they are not on the candidate row).
- **Activation.** A scope is active when any of these holds: (a) the query, or any `--also` wording, contains one of its `terms` (whole tokens, lowercased, split as the index tokenizer splits, plural `-s` folded; a multi-word or hyphenated term must appear as adjacent tokens; prefix terms and `-excluded` terms do not count); (b) the process's working directory is inside one of its `repos` (`~/` expanded, symlinks resolved); (c) `--scope <name>` names it, or `--scope all` activates every scope; (d) a `topic:` filter names one of its topics, or a `path:` filter's fixed prefix lies inside one of its `dir/**` paths, so demotion is moot. `--scope none` deactivates every scope whatever (a), (b) and (d) say.
- **Factor.** A member of only inactive scopes gets the scope's `demote` (default `search.scope_demote`, 0.5); with several inactive scopes, the gentlest. A member of any active scope, and an exact id/alias match, gets 1.
- **Where it applies.** Once, to the final ranking score. Without dense fusion that is the lexical score after the step 5 multipliers. With dense fusion the lexical list keeps its unscoped order and the fused score Σ wᵢ / (k + rankᵢ) is multiplied by the factor. A factor on one list's scores would be lost: reciprocal ranks only see order, so a demoted hit that still leads its list would keep its full contribution, and a factor on both the list and the fused score would count twice.
- **Output.** `json` hits carry `scopes` (the scopes they belong to); the result carries `active_scopes`. `--explain` prints `scopes active: …` and, under each member hit, `scope × 0.50 (tube inactive)` or `scope × 1.00 (tube active: term "yt-dlp")`. When an inactive scope has no hit in the listing and one of its demoted hits would have ranked in the top 3, the result carries `demoted_scopes` (`name`, `hits`) and the line formats end with `scope tube demoted N hits: add --scope tube or name it in the query`.
- The full-scan fallback (no index) does not apply the scopes.

Normalization: BM25 scores are normalized within the candidate set (top 200) by dividing by the best score, so scores lie in (0, 1] before multipliers and multipliers have consistent effect. (Min-max was replaced during the build: it pins the weakest candidate to 0.) Scores printed are rounded to 2 decimals.

## 5. Query language

Free text plus inline filters; every inline filter has an equivalent flag.

```
strata search 'fixture teardown kind:shard type:gotcha tag:pytest -tag:legacy updated:>2026-01-01'
strata search '"connection leak" OR hang  domain:testing  trust:>=verified'
strata search 'deploy  kind:script  side:read-only'
strata search 'path:knowledge/infra/**  status:any'
```

| Filter | Values | Flag |
|---|---|---|
| `kind:` | shard, hub, script, playbook, project, inbox, question (repeatable = OR) | `--kind` |
| `type:` | shard types | `--type` |
| `tag:` / `-tag:` | any tag (repeatable = AND) | `--tag`, `--not-tag` |
| `domain:` / `topic:` | path-derived | `--domain`, `--topic` |
| `status:` | lifecycle value, or `any` | `--status` |
| `trust:` | value or `>=value` | `--trust` |
| `side:` | side-effect class or `<=class` (scripts) | `--side` |
| `runtime:` | go, python, … (scripts) | `--runtime` |
| `updated:` / `created:` / `verified:` | `>DATE`, `<DATE`, `DATE..DATE`, `>30d` | `--updated` … |
| `stale:` | true/false | `--stale` |
| `path:` | doublestar glob | `--path` |
| `project:` | slug (project docs) | `--project` |
| `meta.<key>:` | arbitrary frontmatter key equality (or list membership); a dotted key reaches into a mapping: `meta.departs_from.<id>.reason:contract` | `--meta key=value` |

Syntax: whitespace = AND; `OR` (uppercase) between terms; `"…"` phrases; `-term` excludes; `term*` prefix. Parse errors exit 4 with a caret-pointed message.

## 6. Commands

### 6.1 `strata search <query…>`

Flags: `--limit N` (default 10, max 200), `--also '<wording>'` (repeatable, max 4; below), `--format line|table|json|jsonl|md`, `--explain`, `--private`, `--archived`, `--scope` with the search scopes to activate, comma-separated (`--scope tube`, `--scope tube,shelf`, `--scope all`, `--scope none`; the default `local` names none; §4a), `--no-refresh`, `--strict-fresh`.

Default `line` format (one hit per line, terminal-width aware; never wraps):

```
pytest-fixture-teardown   shard/gotcha   0.94  DB fixtures need explicit teardown — Session-scoped DB fixtures leak…
find-leaked-fixtures      script/ro      0.81  Detect pytest fixtures without teardown across tests/
debug-hanging-tests       playbook       0.66  Procedure for diagnosing a test suite that hangs at exit
ci-flake:log#2026-11-07   project        0.52  tried: pytest -x --timeout … failed: …
⚠ 1 stale · 3 more results (use --limit)
```

Script rows show the side-effect class abbreviation (`ro`, `wl`, `net`, `DESTR`). Normative shards with insufficient trust show `[proposed]`; expired shards show `(expired YYYY-MM-DD)` (and `show` marks them `[expired YYYY-MM-DD]`).

`json` emits `{"query":…, "results":[{"id","kind","type","score","title","summary","path","status","trust","stale","side_effect","expires","expired","drifted","drifted_sources","departures"}], "total":N, "ms":N}`.

**Departure line.** A hit that live shards break on purpose ([02](02-knowledge.md) §2.4) gets a continuation line directly under its hit line, `  ↳ departed by: <src1>, <src2> +N` (at most two source ids, by id, then the count of the rest), in the `line`, `table` and `md` formats. The hit line itself is unchanged, and the continuation line is never truncated, so the ids stay readable however long the title is. In `json` (and `jsonl`) the hit carries `"departures": ["<src>", …]`, absent otherwise. Read the departing shard before following the general one in its context. Like the drift marker, only the hits returned are looked up (one indexed query), and nothing changes a score or the order.

**Drift marker.** A shard hit with a `kind: file` source whose recorded `hash` ([02](02-knowledge.md) §2.1) no longer matches the cited file shows `(drifted)` before its title, and the footer counts them (`2 drifted (a cited file changed; `strata show` names it)`). In `json` (and `jsonl`) such a hit carries `"drifted": true` and `"drifted_sources": ["<ref>", …]`, the refs of the sources that changed, exactly as the shard writes them and in the order it lists them; both keys are absent otherwise. The marker never changes a score or the order. It is cheap by construction: only the hits being returned are checked (at most `--limit` per wording), their sources come from the index, and each cited file costs one `stat` while its size and mtime match `source_stat2` (§3); a recorded hash matches when it equals either the source hash or the raw-bytes hash (hashes recorded before v0.1.42); a file is read and hashed again only when either changed. The cache row is written under the index writer lock if it is free, and skipped otherwise, so a search never waits for a refresh. Not checked here, and left to the gardener's `reverify-drift`: sources without a hash, `<dir> <rev>:<path>` refs (they need git), globs and brace lists (they need a listing), and missing files (which may only mean another machine). The no-index fallback scan does not mark. `[search] drift_check = false` turns the marker off. Measured on a 811-file instance with 996 hashed sources: p50 wall time of `strata search --no-refresh` 54.8 ms off, 53.8 ms on (240 runs each; in-process p50 35 ms both).

`--also` runs other wordings of the same question in the same process and index handle (D-043). Every wording gets the flag filters and the first query's inline filters. The rankings interleave round-robin, the first query first, without duplicates, and the merged list is cut to `--limit`. Each hit keeps its own score; in `json` it carries `via` (the wording that found it first) and the result carries `also`. `--explain` prints `via "…"` under each hit. Telemetry records `n_also` (and the wordings when queries are stored).

Zero results print suggestions (nearest ids by trigram, and "try removing filter X") and log a `zero` telemetry event (gap tracking).

### 6.2 `strata show <id> [<id>…]`

`--links N --linked-brief` renders appended linked documents brief (summary and first paragraph) while requested documents stay in their chosen mode. Measured in know (R-13): it solves 1-hop answers at 2.35× a plain show on a real corpus, against 5.08× for `--links 1` alone.

- Accepts any number of ids (also via `--stdin`, one per line). Returns **all of them in one response, in the order given**, deduplicated (first occurrence wins).
- `id#heading-slug` returns only that section (plus the shard's title line).
- Composite ids from search (`project-slug:log#date`) are accepted verbatim.
- An id is matched exactly first, then as an alias (case-insensitive); an alias several documents declare opens its owner (§3, alias ownership).
- Missing ids: found documents are still printed; missing ones are reported at the end and on stderr with did-you-mean suggestions; exit code 3.
- `--links N` (0–2): after the requested documents, append the BFS neighborhood (outbound wikilinks, then inbound, ordered by link count then rank) — deduplicated against what was already printed.
- `--budget TOKENS`: hard cap on total output (tokens ≈ bytes/4). Requested ids always print (truncated at a section boundary if needed, with a `… [truncated: N more tokens — show <id>#<section>]` marker); linked documents are dropped from the tail first.
- `--meta` (frontmatter only), `--body` (body only), `--brief` (title + summary + first paragraph).
- `--format md|json`. Default `md`:

```
═══ pytest-fixture-teardown · shard/gotcha · knowledge/testing/pytest/pytest-fixture-teardown.md
trust: observed · updated 2026-11-07 · verified 2026-11-07 · links: 3 out / 5 in
<body>

═══ find-leaked-fixtures · script/read-only · scripts/testing/find-leaked-fixtures/
<rendered manifest: summary, usage, examples, side effects>
```

A shard with a drifted hashed source (§6.1) gets one line under the metadata line, naming each changed ref: `⚠ drifted: <ref>[; <ref>…] changed since this shard was checked against it: read the file before relying on this, then fix the shard and `strata sources stamp <id>``. In `json` the document carries `"drifted": true` and `"drifted_sources": […]`. `show` reads the sources from the file on disk, so a fresh stamp clears the line at once.

A document that live shards break on purpose ([02](02-knowledge.md) §2.4) gets a derived section after its body in full mode, one line per departing shard, by id:

```
## Departures (derived: shards that break this on purpose)
- sonarr-rust-outbound-notifications (contract): no outbox, retries or signatures; a failed send is dropped
```

An `id#section` show and `--body` add nothing; `--meta` and `--brief` (and `--linked-brief` neighbours) add one line under the metadata line instead, `departures: 2 (a, b)` (at most three ids, then `+N`). In `json` the document carries `"departures": [{"id","reason","what"}]`, absent when there are none; `content` stays the file's own text. The departing shard itself gets nothing derived: its frontmatter states the relation.

### 6.3 `strata related <id> [--depth 1|2] [--limit N]`

Neighbors in the link graph (outbound, inbound, shared tags weighted by IDF), as `line` rows with the relationship (`→`, `←`, `#tag`).

**`strata related --suggest [--limit N]`** takes no id and lists pairs of notes that should probably be linked, best first (default 15; 0 or less lists every ranked pair). It only lists: about half of the suggestions deserve a link (know R-33: a blind judge accepted 26 of 50), so an agent reads both notes and decides. It never writes a link and embeds nothing.

- **Compared:** live public shards (status active, draft or unset). A pair joined by any indexed link or `departs_from`, in either direction or through an alias, is never listed.
- **Ranking:** two lists of unlinked pairs, each cut at 5,000, joined by reciprocal rank (`1 / (60 + rank)`, summed). One is Adamic-Adar over wikilinks and tags: each shared neighbor or tag adds `1 / ln(its number of neighbors)`. The other is the cosine of the stored embeddings. Only positive values enter a list, and ties go by the two ids. **Siblings are skipped** after ranking: two ids that are equal once one or two leading words are dropped from each (`python-security`, `rust-security`) treat one subject for two languages or apps.
- **Missing embeddings:** a shard without a stored vector is ranked by links and tags alone, and a warning on stderr counts such shards; `strata embed index` fills them.
- **Output:** two rows per pair, `<score>  <id> — <title>` and the other note under it. `json`: `{"v": 1, "without_vector": N, "suggestions": [{"a", "a_title", "b", "b_title", "score"}]}`; `jsonl`: one suggestion per line.
- **Turned down:** `link_declined: [<id>]` in the frontmatter of either note says that somebody read both and wants no link. The pair is dropped after ranking, so the other pairs keep their scores and their order, and it comes back when the key goes. (As after any edit, the note ranks by links and tags alone until the next search or `strata embed index` stores its vector again.) An old id that is now an alias still counts. Lint reports an id that no document has, and the shard's own, as `ref/unresolved` (a warning). The key changes nothing else: not search, not the duplicate or conflict checks. `distinct_from` (not a duplicate) and `compatible_with` (no contradiction) do not say that a link is unwanted, so they hide nothing here.

### 6.4 `strata context <path…>`

Documents whose `applies_to` globs match the given code paths, plus scripts whose manifest `applies_to` match, ranked by glob specificity. A path inside the instance is matched instance-relative; a path outside it stays absolute and is matched by globs that start with `~/` (expanded to the home directory), so a decision recorded in one repository about another is found. The pre-edit advisory does the same for files outside the instance. Used by the pre-edit advisory hook ([08](08-claude-integration.md) §4.2) and directly by Claude before working in an unfamiliar area.

### 6.5 `strata map [domain] [--depth N]`

Tree of domains → topics → counts (and, at depth 3, shard ids with summaries). Equivalent to reading hubs without opening files.

## 7. Output budgets (measured by the bench)

| Command | Target output |
|---|---|
| `search` (10 hits, line) | ≤ 1,500 bytes |
| `show` 1 typical shard | ≤ 3,500 bytes |
| `map` (depth 2) | ≤ 2,500 bytes for a 1k-shard corpus |
| `context` (typical) | ≤ 800 bytes |

The bench records bytes per command; regressions > 20% fail CI.

## 8. Correctness requirements

- Results must never include a document whose file no longer exists (freshness check guarantees this; tests assert it).
- `show` output must equal the file's current content byte-for-byte for the body region (no stale index content).
- Ranking is deterministic: golden tests pin result order for a fixture corpus across platforms.
- The query parser is fuzz-tested (`go test -fuzz`) — it must never panic and must round-trip `String()`.
