package garden

import (
	"os"
	"sync"
	"time"

	"github.com/zbmowrey/strata/engine/internal/doc"
	"github.com/zbmowrey/strata/engine/internal/srcref"
)

// Source drift (docs/spec/07-gardener.md §2, reverify-drift): a `kind: file`
// source whose file changed since the source was recorded, or no longer
// exists, is concrete evidence that the claim it backs may be stale. A
// source with a `hash` drifts when the file's content hash differs (exact:
// a same-day change counts, a touch does not); one without drifts when the
// file changed after its `at` date (day precision). For a markdown file
// the hash covers the body only, and a change confined to the frontmatter
// (found in the file's git history) is not drift. The check is read-only
// (stat, read, `git log`, `git cat-file`) and runs in the garden plan only.

const (
	viaGit     = srcref.ViaGit
	viaMtime   = srcref.ViaMtime
	viaMissing = srcref.ViaMissing
	viaHash    = srcref.ViaHash
	viaDir     = srcref.ViaDirectory

	driftWorkers = 8
	// driftNames bounds the changed files that one glob source's evidence names.
	driftNames = 10
	evRef      = "ref"
	evVia      = "via"
)

// driftSource is one file source of one shard. hash is its recorded
// content hash ("" = none or malformed: the date rule applies).
type driftSource struct {
	ref, at, hash string
	file          srcref.Ref
	pattern       *patternDrift // a glob or brace list, judged as a set
	ok            bool
	versioned     bool // a published package version: cannot drift, not checked
}

// patternDrift is the verdict on a source whose ref names several files.
type patternDrift struct {
	evidence map[string]any // nil: not drifted
	resolved bool
}

// driftShard is an active shard with at least one file source.
type driftShard struct {
	id, path string
	srcs     []driftSource
}

// driftProbe is what was read about one cited file: its content hash when
// a source records one, its last-change date when a source does not.
type driftProbe struct {
	content          srcref.Content
	change           srcref.Change
	file             srcref.Ref // where it was read (srcref.Prober.Locate)
	hashed, hasDates bool
}

const (
	driftAction     = "the cited file changed after this shard was written: have two readers, blind to each other, check every claim in the shard; bump the source's at and verified_at only if both find all of them true, else correct the shard, or raise a question if it is user-stated, and leave both dates"
	driftHashAction = "the cited file's content changed since the source's at (its hash differs): have two readers, blind to each other, check every claim in the shard; record the new hash with `strata sources stamp <id>` and bump verified_at only if both find all of them true, else correct the shard, or raise a question if it is user-stated, and do not stamp it"
	// driftDirNote is added when a source's via is "directory".
	driftDirNote = "; where via is directory, a folder of the same name replaced the cited file: cite the file in it that now holds the content"
)

// drift: active shards citing a file whose content hash differs from the
// source's `hash`, or (no hash) that changed after the source's `at` date
// (day precision; the same day is not drift), or that no longer exists.
func (r *run) drift() error {
	if !r.inst.Config.Garden.SourceDrift {
		return nil
	}
	shards, keys := r.driftSources()
	prober := srcref.NewProber()
	probes := r.probeAll(prober, keys)
	r.probePatterns(prober, shards)
	bodySame := func(s driftSource) bool { return prober.BodyUnchanged(r.ctx, probes[s.file].file, s.hash, s.at) }
	for _, sh := range shards {
		drifted, unresolved := driftEvidence(sh.srcs, probes, bodySame)
		if len(drifted) == 0 {
			continue
		}
		ev := map[string]any{evPath: sh.path, "sources": drifted}
		if len(unresolved) > 0 {
			ev["unresolved"] = unresolved
		}
		action, note := driftAction, ""
		for _, d := range drifted {
			switch d[evVia] {
			case viaHash:
				action = driftHashAction
			case viaDir:
				note = driftDirNote
			}
		}
		r.add(newTask(ReverifyDrift, Medium, action+note, []string{sh.id}, ev))
	}
	return nil
}

// driftSources collects the file sources of active shards and, per distinct
// ref, what to read (the content hash, the last-change date, or both).
func (r *run) driftSources() ([]driftShard, map[srcref.Ref]driftProbe) {
	home, _ := os.UserHomeDir()
	var shards []driftShard
	keys := map[srcref.Ref]driftProbe{}
	for _, rec := range r.data.shards {
		if rec.Status != "active" {
			continue
		}
		sh := driftShard{id: rec.ID, path: rec.Src}
		for _, s := range metaSources(rec.Meta) {
			if s["kind"] != srcref.KindFile {
				continue
			}
			ds := r.driftSource(s, home)
			if ds.versioned {
				continue
			}
			if ds.ok {
				k := keys[ds.file]
				k.hashed = k.hashed || ds.hash != ""
				k.hasDates = k.hasDates || ds.hash == ""
				keys[ds.file] = k
			}
			sh.srcs = append(sh.srcs, ds)
		}
		if len(sh.srcs) > 0 {
			shards = append(shards, sh)
		}
	}
	return shards, keys
}

// driftSource resolves one file source. It can be checked when its ref
// names one file, or is a glob or brace list (probePatterns), and it has a
// valid hash or a valid at date.
func (r *run) driftSource(s map[string]string, home string) driftSource {
	ds := driftSource{ref: s[evRef], at: dateOnly(s["at"])}
	if srcref.ValidHash(s["hash"]) {
		ds.hash = s["hash"]
	}
	_, err := time.Parse(time.DateOnly, ds.at)
	checkable := err == nil || ds.hash != ""
	if checkable && srcref.IsPattern(ds.ref) {
		ds.pattern = &patternDrift{}
		return ds
	}
	file, ok := srcref.Parse(ds.ref, r.inst.Root, home)
	if ok && file.Versioned() {
		ds.versioned = true
		return ds
	}
	if checkable {
		ds.file, ds.ok = file, ok
	}
	return ds
}

// driftEvidence lists a shard's drifted sources and its unresolvable refs.
// bodySame vetoes a changed (not missing) source whose cited markdown file
// changed only in its frontmatter (srcref.Prober.BodyUnchanged).
func driftEvidence(srcs []driftSource, probes map[srcref.Ref]driftProbe, bodySame func(driftSource) bool) ([]map[string]any, []string) {
	var drifted []map[string]any
	var unresolved []string
	for _, s := range srcs {
		e, resolved := sourceEvidence(s, probes, bodySame)
		if !resolved {
			unresolved = append(unresolved, s.ref)
		}
		if e != nil {
			drifted = append(drifted, e)
		}
	}
	return drifted, unresolved
}

// sourceEvidence judges one source: its evidence when it drifted, and
// whether its ref could be read.
func sourceEvidence(s driftSource, probes map[srcref.Ref]driftProbe, bodySame func(driftSource) bool) (e map[string]any, resolved bool) {
	if s.pattern != nil {
		return s.pattern.evidence, s.pattern.resolved
	}
	p, probed := probes[s.file]
	if !s.ok || !probed {
		return nil, false
	}
	if s.hash != "" {
		e, resolved = hashDrift(s, p.content)
	} else {
		e, resolved = dateDrift(s, p.change)
	}
	if e == nil {
		return nil, resolved
	}
	if p.file != s.file {
		e["read"] = p.file.String()
	}
	if e[evVia] != viaMissing && bodySame != nil && bodySame(s) {
		return nil, resolved
	}
	return e, resolved
}

// hashDrift is the rule for a source with a recorded hash: the file is
// gone, a directory took its place (a hash is only ever recorded for files), or
// its content hash differs. resolved is false when the content could not be
// read.
func hashDrift(s driftSource, c srcref.Content) (e map[string]any, resolved bool) {
	switch {
	case c.Unresolved:
		return nil, false
	case c.Dir:
		return map[string]any{evRef: s.ref, "at": s.at, evVia: viaDir}, true
	case c.Missing:
		return map[string]any{evRef: s.ref, "at": s.at, evVia: viaMissing}, true
	case c.Matches(s.hash):
		return nil, true
	}
	return map[string]any{evRef: s.ref, "at": s.at, evVia: viaHash, "hash": s.hash, "current": c.Hash}, true
}

// dateDrift is the rule for a source without a hash: the file is gone, or
// changed on a later day than `at`.
func dateDrift(s driftSource, c srcref.Change) (e map[string]any, resolved bool) {
	if c.Unresolved {
		return nil, false
	}
	if c.Via != viaMissing && c.Date <= s.at {
		return nil, true
	}
	e = map[string]any{evRef: s.ref, "at": s.at, evVia: c.Via}
	if c.Date != "" {
		e["last_change"] = c.Date
	}
	return e, true
}

// probePatterns judges every glob or brace-list source with a bounded worker
// pool.
func (r *run) probePatterns(p *srcref.Prober, shards []driftShard) {
	home, _ := os.UserHomeDir()
	var wg sync.WaitGroup
	sem := make(chan struct{}, driftWorkers)
	for _, sh := range shards {
		for _, s := range sh.srcs {
			if s.pattern == nil {
				continue
			}
			wg.Add(1)
			sem <- struct{}{}
			go func() {
				defer func() { <-sem; wg.Done() }()
				set, err := p.Expand(r.ctx, s.ref, r.inst.Root, home)
				if err == nil {
					s.pattern.evidence, s.pattern.resolved = r.setDrift(p, s, set)
				}
			}()
		}
	}
	wg.Wait()
}

// setDrift applies the hash or the date rule to the files of one source.
func (r *run) setDrift(p *srcref.Prober, s driftSource, set srcref.Set) (e map[string]any, resolved bool) {
	if s.hash != "" {
		if e, resolved = hashDrift(s, p.SetContent(r.ctx, set)); e == nil {
			return nil, resolved
		}
	}
	// With a hash this only names files: a change on the at day has no date
	// evidence, so the list may be empty or short.
	ch := p.SetChanged(r.ctx, set, s.at)
	if s.hash == "" {
		resolved = !ch.Unresolved
		if ch.Via == "" {
			return nil, resolved
		}
		e, _ = dateDrift(s, srcref.Change{Date: ch.Date, Via: ch.Via})
	}
	e["files"] = len(set.Members)
	if len(ch.Files) > 0 {
		e["changed"] = ch.Files[:min(len(ch.Files), driftNames)]
	}
	return e, resolved
}

// probeAll reads every distinct ref with a bounded worker pool.
func (r *run) probeAll(p *srcref.Prober, keys map[srcref.Ref]driftProbe) map[srcref.Ref]driftProbe {
	out := make(map[srcref.Ref]driftProbe, len(keys))
	var mu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, driftWorkers)
	for k, want := range keys {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer func() { <-sem; wg.Done() }()
			want.file = p.Locate(r.ctx, k)
			if want.hashed {
				want.content = p.Content(r.ctx, want.file)
			}
			if want.hasDates {
				want.change = p.LastChange(r.ctx, want.file)
			}
			mu.Lock()
			out[k] = want
			mu.Unlock()
		}()
	}
	wg.Wait()
	return out
}

// metaSources returns a record's sources as kind/ref/at/hash strings.
func metaSources(meta map[string]any) []map[string]string {
	items, _ := meta["sources"].([]any)
	out := make([]map[string]string, 0, len(items))
	for _, it := range items {
		m, ok := it.(map[string]any)
		if !ok {
			continue
		}
		out = append(out, map[string]string{"kind": doc.Scalar(m["kind"]), evRef: doc.Scalar(m[evRef]), "at": doc.Scalar(m["at"]), "hash": doc.Scalar(m["hash"])})
	}
	return out
}
