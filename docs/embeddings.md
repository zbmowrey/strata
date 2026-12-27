# Dense search (local embeddings)

Strata's search is lexical: BM25 over titles, aliases, summaries, tags, headings and bodies,
plus synonyms, relaxation and typo matching ([spec 03](spec/03-search.md)). Lexical search
fails when a question shares no words with the note that answers it. For example, "undo a bad
ship" will not find a shard titled *Rollback procedure*. Dense search closes that gap. A small
embedding model runs **locally, inside the `strata` binary**, turns the query and every
knowledge shard into vectors, and fuses vector similarity with the lexical ranking.

Dense search is **on wherever the model is installed** (`search.dense = "auto"`, the default
since 0.1.16). Installing the model is the opt-in: without it, search is lexical exactly as
before and prints nothing. To enable it, run `strata embed install` once per machine and
`strata embed index` once per knowledge base. To keep lexical-only search with the model
installed, set `dense = "off"`.

## Why: measured results

These were measured in the know testbed (R-11): 72 real shards, bge-small-en-v1.5, fusion rule
G5 ([spec 03 §4 step 7](spec/03-search.md)). The engine implementation reproduces the offline
experiment exactly:

| query set | lexical success@5 | lexical + dense (G5) |
|---|---|---|
| no-overlap paraphrases, terse (73, pre-registered validation set) | 0.205 | **0.479** |
| no-overlap paraphrases, questions (73) | 0.082 | **0.521** |
| ordinary queries (98: real-user, held-out, seed-blind) | 0.980 | 0.990 |

The no-overlap sets rewrite each question so that it shares no content word with its answer.
On ordinary queries there is no loss: two queries gained and one was lost (net +1; p = 1.0 in R-11).

## Turning it on

```sh
strata embed install          # one-time download, ~134 MB (see below)
```

```toml
# .strata/config.toml
[search]
dense = "auto"                # "auto": use dense when the model is installed; "off": never
```

Run `strata embed index` once after installing. After that, only new and changed documents need a
vector, and searches add those on demand. `strata embed index` does the same work explicitly.

One search adds at most 200 vectors and starts no new one after 10 seconds, so that it never blocks for
minutes; the next search continues. While some are missing, each search prints a warning on stderr with the count, and the
plugin's `strata_search` tool shows it under the results. When a search embeds 10 or more, it also prints one line. What the
results are meanwhile depends on how many documents have a vector:

| Documents with a vector | Results |
|---|---|
| three quarters or more | lexical and dense, fused; a document without a vector is found by its words only |
| fewer | lexical only |

- **Why three quarters:** fusion lifts what has a vector over what has none. On know's 428 judged questions
  (1,377 documents, ERG-2536) nDCG@10 was 0.518 with lexical search alone, and with fusion 0.392, 0.411, 0.457,
  0.501, 0.528, 0.543 and 0.566 when 6, 20, 50, 70, 77, 85 and 100% of the documents had a vector.
- **Why 10 seconds:** on a busy M4 Max a document took 55 to 184 ms, so 200 of them took 11 to 37 s, and the plugin's search
  tool gives up after 30 s. After a merge that changed 315 of know's documents, search was complete again after three
  searches: 10.6 s, 10.1 s and 0.9 s (load about 20).
- **At the same time:** one search embeds, the others answer at once from the vectors that are there.
- `strata bench retrieval` has no limit: it embeds everything first, so that it never compares a half-filled index.

With no model installed, search stays lexical and prints nothing. A partial or damaged
install prints one advisory line on stderr. Search never fails. `strata doctor` reports the state and the fix (below).

## What gets downloaded

`strata embed install` is the **only** strata command that uses the network. It downloads four
files of [BAAI/bge-small-en-v1.5](https://huggingface.co/BAAI/bge-small-en-v1.5) (MIT license,
33M parameters, 384 dimensions). The files are pinned to Hugging Face revision
`5c38ec7c405ec4b44b94cc5a9bb96e735b38267a`:

| file | size | purpose |
|---|---|---|
| `model.safetensors` | 133.5 MB | fp32 weights (memory-mapped at search time) |
| `vocab.txt` | 231.5 KB | WordPiece vocabulary |
| `config.json` | 743 B | layer sizes, checked against the weights |
| `tokenizer_config.json` | 366 B | tokenizer settings (kept for provenance) |

The sha256 of each file is compiled into the binary (`engine/internal/embed/install.go`). Each
download is written to a temporary name, hashed, and renamed into place only if the hash
matches. A failed or tampered download is discarded. Re-running `install` keeps verified files
and repairs missing or corrupt ones. Nothing else is fetched: no native runtime, no second
binary, no telemetry. Inference is pure Go, with a NEON kernel in Go assembly on arm64 and no
cgo.

## Where it lives

```
${XDG_CACHE_HOME:-~/.cache}/strata/models/bge-small-en-v1.5/
```

The model is shared by every Strata instance on the machine. `STRATA_MODEL_DIR` overrides the
whole path. The vectors live in each instance's index (`.strata/index.db`, table `vectors`, one
384 × float32 row per document). The index is disposable like the rest: a rebuild re-embeds.

`strata embed status` shows whether the model is installed, its path and size, the model id,
the instance's `search.dense` setting, and how many documents have vectors.

## Offline install

Copy the model directory from a machine that has it (any transport), then:

```sh
strata embed install --from /path/to/bge-small-en-v1.5
```

`--from` verifies the same pinned hashes and makes no network request. Copying the directory
straight into the location above also works. `strata embed status` checks names and sizes,
and `install --from` checks hashes.

## Removal

```sh
strata embed remove           # deletes the model directory
```

Set `dense = "off"`, or leave `"auto"`, which falls back to lexical search silently once the
model is gone.
Stored vectors are harmless; a rebuild (`strata doctor --fix` on a damaged index, or a schema
upgrade) drops them. `remove` refuses a directory that holds anything other than model files.

## What is embedded

- **Documents:** knowledge shards, inbox items and scripts. Playbooks, hubs, questions and
  project records stay lexical-only. Shards and inbox items are what the R-11 measurements covered;
  scripts are ranked apart from them, as one extra row ([spec 03 §4 step 7](spec/03-search.md)).
  Vectors for project records were measured and rejected (know L-190: gate suite nDCG@10
  −0.045); a query that names a project lifts its records instead ([spec 03 §4 step 7](spec/03-search.md)).
- **Script text:** the id as words, the summary and the aliases. Adding the usage and examples made the right script
  fit fewer requests (know ERG-2949).
- **Document text:** title, summary and aliases, then the body, truncated at 256 tokens (the
  model allows 512). Long shards are represented by their beginning. know measured 256 against
  512 tokens: no significant recall change on no-overlap queries (−0.014, p = 0.78) for half
  the indexing time.
- **Query text:** the query's free-text terms (not its filters), prefixed with bge's retrieval
  instruction, `Represent this sentence for searching relevant passages: `.
- **Similarity:** exact cosine over every stored vector that passes the search's filters
  (kind, tag, type, status, path, private, archived…). The top 50 are fused.

`strata search --explain` prints whether a lexical hit matched every query word and each hit's lexical rank, dense rank,
cosine and fused score. `--format json` adds a `dense` object.

## CPU, memory and latency

Measured on an Apple M4 Max (arm64, NEON kernel) on the know corpus (72 shards), with
`strata search --no-refresh`, 30 runs, wall time per process:

| | p50 | p95 | max RSS | peak footprint |
|---|---|---|---|---|
| dense off | 6.7 ms | 7.1 ms | 20 MB | 7 MB |
| dense on | 16.0 ms | 18.3 ms | 111 MB | 13 MB |

- **Per search:** dense adds about 9 ms. That covers mapping the weights (about 0.3 ms),
  loading the vocabulary (about 1 ms), and embedding the query (about 4–7 ms on the first call,
  which includes page faults).
- **Memory:** most of the RSS is clean, shared, file-backed pages of the mapped weights, and
  the OS can drop them. The process's own memory grows by about 6 MB.
- **Indexing:** a 256-token document takes about 40 ms on all performance cores. The 72 know
  shards took 3.0 s once (6.5 s at 512 tokens); after that, only changed documents are
  embedded. First-time indexing grows linearly: expect roughly 7–9 minutes for 10,000 shards
  and over an hour for 100,000. Run `strata embed index` once, ahead of time, on a large knowledge base.
  Shorter documents embed faster.
- **Scale:** cosine cost grows linearly with corpus size, at about 1.5 KB of vector per
  document.
- **Other platforms:** amd64 and others use the pure-Go kernel. Under Rosetta on the same
  machine, a warm query embedding took 18.6 ms instead of 5.4 ms; native amd64 is unmeasured.
  Windows reads the weights into memory instead of mapping them, which costs about 134 MB of
  heap.

## Duplicate detection

The stored vectors also feed duplicate detection ([spec 07](spec/07-gardener.md) §2): two live shards
whose cosine is at or above `[dupes] dense_threshold` (default 0.88; 0 turns it off) are duplicate
candidates in the garden plan, `strata new shard` and `strata file --new` refuse a new shard that
close to an existing one (suggesting `--into <id>` or `--distinct-from <id>`), and `strata capture`
lists the nearest shards. Below the refusal line, `strata new shard` and `strata file --new` also print up to 5
shards at cosine ≥ `[dupes] dense_advisory` (default 0.75; 0 turns it off) as "related:" lines to check before
keeping a second copy; they never block. Only the write-time commands load the model, to embed the new text (about
30 ms on a warm cache); the garden plan reads stored vectors and embeds nothing. Without the model
or vectors all of this falls back to the lexical rules without a message.

## Limits and known gaps

- English-centred model. Accent stripping and CJK splitting follow BERT's tokenizer, but
  quality outside English is unmeasured.
- The table above was measured with rule G5, which gave the dense list weight 5 when no lexical hit matched
  every query term. The weights are now equal (spec 03 §4 step 7): better on know's 428 judged questions, but
  the first no-overlap set loses a little (nDCG@10 0.146 to 0.122, 64 questions).
- Fusion was first validated on one corpus of 72 shards (know R-11). The default became
  `"auto"` in 0.1.16, and installing the model is the opt-in. Re-validate on larger corpora.
- No quantized (int8) weights yet. That could shrink the download to about 35 MB.
