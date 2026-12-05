package garden

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/zbmowrey/strata/engine/internal/doc"
)

// Source drift (docs/spec/07-gardener.md §2, reverify-drift): a `kind: file`
// source whose file changed after the source's `at` date, or no longer
// exists, is concrete evidence that the claim it backs may be stale. The
// check is read-only (stat and `git log`) and runs in the garden plan only.

const (
	viaGit     = "git"
	viaMtime   = "mtime"
	viaMissing = "missing"

	driftGitTimeout = 10 * time.Second
	driftWorkers    = 8
)

// fileRef is a resolved `kind: file` source reference. Repo and Rev are set
// for the "<dir> <rev>:<path>" form (Path is then relative to the repo's
// top level); otherwise Path is absolute and the working tree is read.
type fileRef struct {
	Repo, Rev, Path string
}

var (
	lineSuffix = regexp.MustCompile(`:\d+(-\d+)?$`)
	// shaRev is a commit sha used as a rev ("<dir>@<sha>:<path>" or
	// "<dir> <sha>:<path>"). A pinned commit says nothing about whether the
	// claim still holds, so such a ref reads the working-tree file instead.
	shaRev = regexp.MustCompile(`^[0-9a-f]{7,40}$`)
	atSha  = regexp.MustCompile(`^([^@\s]+)@([0-9a-f]{7,40}):(.+)$`)
)

// parseFileRef resolves a file source ref (docs/spec/02-knowledge.md §2.1):
// a path relative to root, an absolute or "~/" path, or "<dir> <rev>:<path>".
// A commit sha as the rev ("<dir> <sha>:<path>", or the legacy
// "<dir>@<sha>:<path>") is ignored: the working-tree file at <dir>/<path> is read.
// A trailing " (…)" annotation, a "#anchor" and a ":N"/":N-M" line suffix
// are stripped. ok is false for refs it cannot resolve to one file: globs,
// brace lists, placeholders and free text.
func parseFileRef(ref, root, home string) (fileRef, bool) {
	s := strings.TrimSpace(ref)
	if strings.HasSuffix(s, ")") {
		if i := strings.LastIndex(s, " ("); i > 0 {
			s = strings.TrimSpace(s[:i])
		}
	}
	if s == "" || strings.ContainsAny(s, "*{<") {
		return fileRef{}, false
	}
	if m := atSha.FindStringSubmatch(s); m != nil {
		return workTreeRef(m[1], m[3], root, home)
	}
	if dir, rest, spaced := strings.Cut(s, " "); spaced {
		return parseRevRef(dir, rest, root, home)
	}
	p := stripLocator(s)
	if p == "" {
		return fileRef{}, false
	}
	abs, ok := expandPath(p, root, home)
	return fileRef{Path: abs}, ok
}

// parseRevRef parses the "<dir> <rev>:<path>" form.
func parseRevRef(dir, rest, root, home string) (fileRef, bool) {
	rev, p, hasRev := strings.Cut(strings.TrimSpace(rest), ":")
	p = strings.TrimPrefix(stripLocator(p), "./")
	if !hasRev || rev == "" || p == "" || strings.ContainsAny(rev+p, " \t") {
		return fileRef{}, false
	}
	if shaRev.MatchString(rev) {
		return workTreeRef(dir, p, root, home)
	}
	repo, ok := expandPath(dir, root, home)
	if !ok {
		return fileRef{}, false
	}
	return fileRef{Repo: repo, Rev: rev, Path: filepath.ToSlash(filepath.Clean(p))}, true
}

// workTreeRef resolves <dir>/<path> in the working tree.
func workTreeRef(dir, p, root, home string) (fileRef, bool) {
	p = strings.TrimPrefix(stripLocator(p), "./")
	if p == "" {
		return fileRef{}, false
	}
	repo, ok := expandPath(dir, root, home)
	if !ok {
		return fileRef{}, false
	}
	return fileRef{Path: filepath.Join(repo, p)}, true
}

// stripLocator drops a "#anchor" and a ":N" / ":N-M" line suffix.
func stripLocator(p string) string {
	if i := strings.IndexByte(p, '#'); i >= 0 {
		p = p[:i]
	}
	return lineSuffix.ReplaceAllString(p, "")
}

// expandPath makes p absolute: "~/" is home, a relative path is under root.
func expandPath(p, root, home string) (string, bool) {
	switch {
	case p == "~" || strings.HasPrefix(p, "~/"):
		if home == "" {
			return "", false
		}
		return filepath.Join(home, strings.TrimPrefix(p, "~")), true
	case filepath.IsAbs(p):
		return filepath.Clean(p), true
	case strings.HasPrefix(p, "~"): // ~user is not supported
		return "", false
	}
	return filepath.Join(root, p), true
}

// change is when a cited file last changed. Via is git, mtime or missing;
// Date is empty when missing. Unresolved means it could not be determined
// (not a git repo for a rev ref, an unknown rev, a git failure).
type change struct {
	Date, Via  string
	Unresolved bool
}

// prober finds last-change dates, caching per (repo, rev, path) and per
// directory's git top level. Safe for concurrent use.
type prober struct {
	ctx  context.Context
	mu   sync.Mutex
	tops map[string]string // dir → top level ("" = not in a git work tree)
	revs map[string]bool   // repo+"\x00"+rev → resolves to a commit
}

func newProber(ctx context.Context) *prober {
	return &prober{ctx: ctx, tops: map[string]string{}, revs: map[string]bool{}}
}

func (p *prober) git(dir string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(p.ctx, driftGitTimeout)
	defer cancel()
	return git(ctx, dir, args...)
}

// top returns dir's git top level, or "" when dir is not in a work tree.
func (p *prober) top(dir string) string {
	p.mu.Lock()
	t, ok := p.tops[dir]
	p.mu.Unlock()
	if ok {
		return t
	}
	t, err := p.git(dir, "rev-parse", "--show-toplevel")
	if err != nil {
		t = ""
	}
	p.mu.Lock()
	p.tops[dir] = t
	p.mu.Unlock()
	return t
}

func (p *prober) revOK(repo, rev string) bool {
	k := repo + "\x00" + rev
	p.mu.Lock()
	ok, seen := p.revs[k]
	p.mu.Unlock()
	if seen {
		return ok
	}
	_, err := p.git(repo, "rev-parse", "--verify", "--quiet", rev+"^{commit}")
	ok = err == nil
	p.mu.Lock()
	p.revs[k] = ok
	p.mu.Unlock()
	return ok
}

// lastChange reports when ref's file last changed.
func (p *prober) lastChange(ref fileRef) change {
	if ref.Rev != "" {
		return p.atRev(ref)
	}
	fi, err := os.Stat(ref.Path)
	if err != nil {
		if os.IsNotExist(err) {
			return change{Via: viaMissing}
		}
		return change{Unresolved: true}
	}
	dir, name := filepath.Dir(ref.Path), filepath.Base(ref.Path)
	if fi.IsDir() {
		dir, name = ref.Path, "."
	}
	if p.top(dir) != "" {
		// Untracked or ignored files have no history: fall back to mtime.
		if out, err := p.git(dir, "log", "-1", "--format=%cs", "--", name); err == nil && out != "" {
			return change{Date: out, Via: viaGit}
		}
	}
	return change{Date: fi.ModTime().Local().Format(time.DateOnly), Via: viaMtime}
}

// atRev reports when ref.Path last changed as of ref.Rev in ref.Repo.
func (p *prober) atRev(ref fileRef) change {
	if fi, err := os.Stat(ref.Repo); err != nil || !fi.IsDir() {
		return change{Unresolved: true}
	}
	top := p.top(ref.Repo)
	if top == "" || !p.revOK(top, ref.Rev) {
		return change{Unresolved: true}
	}
	if _, err := p.git(top, "cat-file", "-e", ref.Rev+":"+ref.Path); err != nil {
		return change{Via: viaMissing}
	}
	out, err := p.git(top, "log", "-1", "--format=%cs", ref.Rev, "--", ref.Path)
	if err != nil || out == "" {
		return change{Unresolved: true}
	}
	return change{Date: out, Via: viaGit}
}

// driftSource is one file source of one shard.
type driftSource struct {
	ref, at string
	file    fileRef
	ok      bool
}

// driftShard is an active shard with at least one file source.
type driftShard struct {
	id, path string
	srcs     []driftSource
}

const driftAction = "the cited file changed after this shard was written: re-check the claims it backs; correct them or bump the source's at"

// drift: active shards citing a file that changed after the source's `at`
// date (day precision; the same day is not drift) or that no longer exists.
func (r *run) drift() error {
	if !r.inst.Config.Garden.SourceDrift {
		return nil
	}
	shards, keys := r.driftSources()
	changes := r.probeAll(keys)
	for _, sh := range shards {
		drifted, unresolved := driftEvidence(sh.srcs, changes)
		if len(drifted) == 0 {
			continue
		}
		ev := map[string]any{evPath: sh.path, "sources": drifted}
		if len(unresolved) > 0 {
			ev["unresolved"] = unresolved
		}
		r.add(newTask(ReverifyDrift, Medium, driftAction, []string{sh.id}, ev))
	}
	return nil
}

// driftSources collects the file sources of active shards and the distinct
// refs to probe.
func (r *run) driftSources() ([]driftShard, map[fileRef]bool) {
	home, _ := os.UserHomeDir()
	var shards []driftShard
	keys := map[fileRef]bool{}
	for _, rec := range r.data.shards {
		if rec.Status != "active" {
			continue
		}
		sh := driftShard{id: rec.ID, path: rec.Src}
		for _, s := range metaSources(rec.Meta) {
			if s["kind"] != "file" {
				continue
			}
			ds := driftSource{ref: s["ref"], at: dateOnly(s["at"])}
			if _, err := time.Parse(time.DateOnly, ds.at); err == nil {
				ds.file, ds.ok = parseFileRef(ds.ref, r.inst.Root, home)
			}
			if ds.ok {
				keys[ds.file] = true
			}
			sh.srcs = append(sh.srcs, ds)
		}
		if len(sh.srcs) > 0 {
			shards = append(shards, sh)
		}
	}
	return shards, keys
}

// driftEvidence lists a shard's drifted sources and its unresolvable refs.
func driftEvidence(srcs []driftSource, changes map[fileRef]change) ([]map[string]any, []string) {
	var drifted []map[string]any
	var unresolved []string
	for _, s := range srcs {
		c, probed := changes[s.file]
		if !s.ok || !probed || c.Unresolved {
			unresolved = append(unresolved, s.ref)
			continue
		}
		if c.Via != viaMissing && c.Date <= s.at {
			continue
		}
		e := map[string]any{"ref": s.ref, "at": s.at, "via": c.Via}
		if c.Date != "" {
			e["last_change"] = c.Date
		}
		drifted = append(drifted, e)
	}
	return drifted, unresolved
}

// probeAll resolves every distinct ref with a bounded worker pool.
func (r *run) probeAll(keys map[fileRef]bool) map[fileRef]change {
	p := newProber(r.ctx)
	out := make(map[fileRef]change, len(keys))
	var mu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, driftWorkers)
	for k := range keys {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer func() { <-sem; wg.Done() }()
			c := p.lastChange(k)
			mu.Lock()
			out[k] = c
			mu.Unlock()
		}()
	}
	wg.Wait()
	return out
}

// metaSources returns a record's sources as kind/ref/at strings.
func metaSources(meta map[string]any) []map[string]string {
	items, _ := meta["sources"].([]any)
	out := make([]map[string]string, 0, len(items))
	for _, it := range items {
		m, ok := it.(map[string]any)
		if !ok {
			continue
		}
		out = append(out, map[string]string{"kind": doc.Scalar(m["kind"]), "ref": doc.Scalar(m["ref"]), "at": doc.Scalar(m["at"])})
	}
	return out
}
