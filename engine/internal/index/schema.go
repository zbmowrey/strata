// Package index maintains the SQLite FTS5 index over an instance's corpus
// (docs/spec/03-search.md §3): schema, incremental refresh, locking, and
// corruption recovery. The index is disposable; markdown is the truth.
package index

import (
	"strconv"
	"strings"

	"github.com/zbmowrey/strata/engine/internal/corpus"
)

// SchemaVersion is stored in PRAGMA user_version; a mismatch rebuilds.
// 2: the vectors table (dense retrieval, docs/embeddings.md).
// 3: the departures table (departs_from edges, docs/spec/02-knowledge.md §2.4).
// 4: aliases keyed on (alias, doc), owner chosen on read by alias_owner.
const SchemaVersion = 4

// kindRankSQL is corpus.OwnerRank as an SQL expression over a kind column.
func kindRankSQL(col string) string {
	var b strings.Builder
	b.WriteString("CASE " + col)
	last := len(corpus.OwnerOrder) - 1
	for i, k := range corpus.OwnerOrder[:last] {
		b.WriteString(" WHEN '" + string(k) + "' THEN " + strconv.Itoa(i))
	}
	b.WriteString(" ELSE " + strconv.Itoa(last) + " END")
	return b.String()
}

// FTSColumns is the FTS column order; bm25 weights are passed in this order.
var FTSColumns = []string{"title", "aliases", "summary", "tags", "headings", "body"}

var schemaSQL = []string{
	`CREATE TABLE files (path TEXT PRIMARY KEY, size INT, mtime_ns INT, hash BLOB, kind TEXT) WITHOUT ROWID`,
	`CREATE TABLE docs (
		rowid INTEGER PRIMARY KEY,
		id TEXT UNIQUE NOT NULL,
		kind TEXT NOT NULL, path TEXT NOT NULL, src TEXT NOT NULL, anchor TEXT,
		domain TEXT, topic TEXT, type TEXT, status TEXT, trust TEXT,
		title TEXT NOT NULL, summary TEXT, created TEXT, updated TEXT, verified_at TEXT, review_after_days INT,
		side_effect TEXT, runtime TEXT,
		bytes INT, lines INT, tokens_est INT,
		private INT NOT NULL DEFAULT 0,
		meta_json TEXT)`,
	`CREATE INDEX docs_src ON docs(src)`,
	`CREATE INDEX docs_kind ON docs(kind)`,
	`CREATE VIRTUAL TABLE docs_fts USING fts5(title, aliases, summary, tags, headings, body,
		content='', contentless_delete=1, tokenize='porter unicode61 remove_diacritics 2')`,
	`CREATE VIRTUAL TABLE names_tri USING fts5(name, content='', contentless_delete=1, tokenize='trigram')`,
	`CREATE TABLE tags (doc INT, tag TEXT)`,
	`CREATE INDEX tags_tag ON tags(tag)`,
	`CREATE INDEX tags_doc ON tags(doc)`,
	// Every (alias, document) declaration is kept; alias_owner picks the one
	// document an alias names by a fixed rule (kind rank, then id), so the
	// answer never depends on the order the index saw the files in.
	`CREATE TABLE aliases (alias TEXT NOT NULL, doc INT NOT NULL, PRIMARY KEY (alias, doc)) WITHOUT ROWID`,
	`CREATE INDEX aliases_doc ON aliases(doc)`,
	`CREATE VIEW alias_owner(alias, doc) AS SELECT a.alias, a.doc FROM aliases a
		WHERE a.doc = (SELECT o.doc FROM aliases o JOIN docs d ON d.rowid = o.doc WHERE o.alias = a.alias
			ORDER BY ` + kindRankSQL("d.kind") + `, d.id LIMIT 1)`,
	`CREATE TABLE links (src INT, dst_id TEXT, anchor TEXT, kind TEXT)`,
	`CREATE INDEX links_dst ON links(dst_id)`,
	`CREATE INDEX links_src ON links(src)`,
	`CREATE TABLE sections (doc INT, ord INT, heading TEXT, slug TEXT, start_byte INT, end_byte INT)`,
	`CREATE INDEX sections_doc ON sections(doc)`,
	`CREATE TABLE applies_to (doc INT, glob TEXT)`,
	`CREATE INDEX applies_doc ON applies_to(doc)`,
	`CREATE TABLE meta (key TEXT PRIMARY KEY, value TEXT) WITHOUT ROWID`,
	// One embedding per document (little-endian float32 × dim), tagged with
	// the model that produced it; filled only when dense search is enabled.
	`CREATE TABLE vectors (doc INTEGER PRIMARY KEY, model TEXT NOT NULL, dim INT NOT NULL, vec BLOB NOT NULL)`,
	// departs_from edges: src (a shard's rowid) breaks dst_id on purpose.
	// Shown with dst_id, never searched or ranked.
	`CREATE TABLE departures (src INT, dst_id TEXT, reason TEXT, what TEXT)`,
	`CREATE INDEX departures_dst ON departures(dst_id)`,
	`CREATE INDEX departures_src ON departures(src)`,
}
