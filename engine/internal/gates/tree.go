package gates

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/bmatcuk/doublestar/v4"

	"github.com/zbmowrey/strata/engine/internal/config"
	"github.com/zbmowrey/strata/engine/internal/corpus"
	"github.com/zbmowrey/strata/engine/internal/finding"
	"github.com/zbmowrey/strata/engine/internal/scaffold"
)

// derived matches strata's own machine-local, gitignored data: the paths
// scaffold.LocalIgnores writes to .gitignore (search index and locks,
// telemetry, hook session state, gate cache, built script binaries,
// cargo target, garden lapses, worktrees, the scripts venv and Rust
// targets) minus the user-owned <knowledge>/_private/. A repo-scope tool
// that walks the working tree (gitleaks dir .) reads them, but nothing in
// them is the user's to fix, and strata rewrites several of them during
// every hook-driven gate cycle. The cache key skips them, so it stays
// stable across strata's own writes, and invoke drops findings in them
// without ever turning a failing tool run into a pass. User files (.env,
// knowledge/_private/, ...) are never on this list.
type derived struct {
	dirs  []string // directories whose whole subtree is derived, e.g. ".strata/cache", "scripts/**/target"
	files []string // single-file globs, e.g. ".strata/index.db*", ".strata/index.lock"
}

// derivedFor builds the matcher from the instance's LocalIgnores block.
func derivedFor(p config.Paths) derived {
	private := p.Knowledge + "/_private"
	var d derived
	for _, line := range strings.Split(scaffold.LocalIgnores(p), "\n") {
		line = strings.TrimPrefix(strings.TrimSpace(line), "/")
		switch dir, isDir := strings.CutSuffix(line, "/"); {
		case line == "" || dir == private:
		case isDir:
			d.dirs = append(d.dirs, dir)
		default:
			d.files = append(d.files, line)
		}
	}
	return d
}

// derived returns the instance's derived-data matcher, built once per Runner.
func (r *Runner) derived() derived {
	r.derivedOnce.Do(func() { r.derivedSet = derivedFor(r.Inst.Config.Paths) })
	return r.derivedSet
}

// isDir reports whether directory rel (repo-relative, slash-separated) is
// the root of a derived subtree. The walk prunes such directories.
func (d derived) isDir(rel string) bool {
	for _, p := range d.dirs {
		if p == rel {
			return true
		}
		if hasMeta(p) {
			if ok, _ := doublestar.Match(p, rel); ok {
				return true
			}
		}
	}
	return false
}

// isFile reports whether rel matches one of the single-file globs.
func (d derived) isFile(rel string) bool {
	for _, p := range d.files {
		if ok, _ := doublestar.Match(p, rel); ok {
			return true
		}
	}
	return false
}

// has reports whether file rel is derived data: it matches a file glob or
// lies under a derived directory (a plain prefix check for literal
// directories, an ancestor match for globbed ones such as scripts/**/target).
func (d derived) has(rel string) bool {
	if d.isFile(rel) {
		return true
	}
	globbed := false
	for _, p := range d.dirs {
		if hasMeta(p) {
			globbed = true
		} else if strings.HasPrefix(rel, p+"/") {
			return true
		}
	}
	if globbed {
		for dir := path.Dir(rel); dir != "." && dir != "/"; dir = path.Dir(dir) {
			if d.isDir(dir) {
				return true
			}
		}
	}
	return false
}

func hasMeta(p string) bool { return strings.ContainsAny(p, "*?[{") }

// dropDerived removes findings in strata's derived data from a repo-scope
// tool's output and reports how many it removed. A relative path is the
// tool's, so it resolves against the gate's workdir (where the tool ran),
// never the repository root: <workdir>/.strata/cache/x is a user file even
// when the root also has .strata/cache/x.
func (r *Runner) dropDerived(g *Gate, fs []finding.Finding) ([]finding.Finding, int) {
	der := r.derived()
	n := len(fs)
	fs = slices.DeleteFunc(fs, func(f finding.Finding) bool {
		return f.File != "" && der.has(r.workdirRel(g, f.File))
	})
	return fs, n - len(fs)
}

// workdirRel makes a tool-reported path repo-relative, resolving a relative
// path against the gate's workdir.
func (r *Runner) workdirRel(g *Gate, p string) string {
	if filepath.IsAbs(filepath.FromSlash(p)) {
		return r.normalize(g, p)
	}
	return path.Join(g.Workdir, filepath.ToSlash(p))
}

// diskFile is a file on disk keyed by path, size and mtime.
type diskFile struct {
	rel   string
	size  int64
	mtime int64
}

// treeCache snapshots the working tree for repo-scope cache keys, shared
// by every repo-scope gate of a Run: git's file list once, and per workdir
// one walk plus the digest of its ignored files. Run resets it at the start
// and after each fix gate (which may rewrite files).
type treeCache struct {
	mu    sync.Mutex
	git   *gitSnapshot
	walks map[string]*walkSnapshot
}

type gitSnapshot struct {
	once  sync.Once
	files []string
	set   map[string]bool
}

type walkSnapshot struct {
	once          sync.Once
	tracked       []string   // files under the workdir that git lists, derived data skipped
	trackedDigest string     // hash of tracked contents, for the cache key
	ignored       []diskFile // files under the workdir that git does not list
	digest        string     // hash of ignored (path, size, mtime), for the cache key
}

func (t *treeCache) reset() {
	t.mu.Lock()
	t.git, t.walks = nil, nil
	t.mu.Unlock()
}

// gitFiles returns git's tracked and untracked-not-ignored files.
func (r *Runner) gitFiles(ctx context.Context) *gitSnapshot {
	r.tree.mu.Lock()
	if r.tree.git == nil {
		r.tree.git = &gitSnapshot{}
	}
	s := r.tree.git
	r.tree.mu.Unlock()
	s.once.Do(func() {
		s.files, _ = Files(ctx, r.Inst.Root, SelectAll, nil)
		s.set = make(map[string]bool, len(s.files))
		for _, f := range s.files {
			s.set[f] = true
		}
	})
	return s
}

// workdirFiles snapshots workdir once per Run: the files git lists there and
// their content digest, then a walk for the regular files git does not list
// (skipping .git and strata's derived data) and their digest. Every
// repo-scope gate with that workdir shares it, so each file is read once.
func (r *Runner) workdirFiles(ctx context.Context, workdir string) *walkSnapshot {
	r.tree.mu.Lock()
	if r.tree.walks == nil {
		r.tree.walks = map[string]*walkSnapshot{}
	}
	s := r.tree.walks[workdir]
	if s == nil {
		s = &walkSnapshot{}
		r.tree.walks[workdir] = s
	}
	r.tree.mu.Unlock()
	s.once.Do(func() {
		git := r.gitFiles(ctx)
		der := r.derived()
		th := sha256.New()
		for _, f := range git.files { // sorted
			if (workdir == "" || strings.HasPrefix(f, workdir+"/")) && !der.has(f) {
				s.tracked = append(s.tracked, f)
				hashFile(th, r.Inst.Root, f)
			}
		}
		s.trackedDigest = hex.EncodeToString(th.Sum(nil))
		h := sha256.New()
		for _, f := range walkTree(r.Inst.Root, workdir, r.derived()) {
			if !git.set[f.rel] {
				s.ignored = append(s.ignored, f)
				_, _ = fmt.Fprintf(h, "%s\x00%d\x00%d\n", f.rel, f.size, f.mtime)
			}
		}
		s.digest = hex.EncodeToString(h.Sum(nil))
	})
	return s
}

// walkWorkers bounds the walk's directory readers. Measured on a 225k-file
// tree on APFS: 4 workers ~0.40 s, 2 ~0.67 s, 14 ~0.9 s (more workers
// contend on per-directory metadata; see apfs-parallel-lstat-serializes).
const walkWorkers = 4

// walkTree lists the regular files under root/workdir (repo-relative,
// sorted), skipping .git and derived data. A small fixed pool of workers
// reads directories with corpus.ReadDirStat (getattrlistbulk on darwin: a
// per-file lstat dominates on large trees and serializes on APFS).
func walkTree(root, workdir string, der derived) []diskFile {
	var (
		mu     sync.Mutex
		cond   = sync.NewCond(&mu)
		queue  = []string{workdir} // repo-relative directories still to read
		active int
		out    []diskFile
		wg     sync.WaitGroup
	)
	for range walkWorkers {
		wg.Go(func() {
			for {
				mu.Lock()
				for len(queue) == 0 && active > 0 {
					cond.Wait()
				}
				if len(queue) == 0 {
					mu.Unlock()
					return
				}
				dir := queue[len(queue)-1]
				queue = queue[:len(queue)-1]
				active++
				mu.Unlock()
				files, dirs := readDir(root, dir, der)
				mu.Lock()
				out = append(out, files...)
				queue = append(queue, dirs...)
				active--
				cond.Broadcast()
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	slices.SortFunc(out, func(a, b diskFile) int { return strings.Compare(a.rel, b.rel) })
	return out
}

// readDir reads one repo-relative directory: its regular files with size
// and mtime, and the subdirectories still to walk.
func readDir(root, dir string, der derived) (files []diskFile, dirs []string) {
	entries, err := corpus.ReadDirStat(filepath.Join(root, filepath.FromSlash(dir)))
	if err != nil {
		return nil, nil // an unreadable directory is one the tool cannot read either
	}
	for _, e := range entries {
		rel := e.Name
		if dir != "" {
			rel = dir + "/" + rel
		}
		switch {
		case e.IsDir:
			if e.Name != ".git" && !der.isDir(rel) {
				dirs = append(dirs, rel)
			}
		case e.Regular && !der.isFile(rel):
			files = append(files, diskFile{rel, e.Size, e.ModNS})
		}
	}
	return files, dirs
}

// repoContent lists every file a repo-scope gate's tool may read, split by
// how the cache key covers it. tracked: every file git lists (tracked or
// untracked-not-ignored) under the gate's workdir, content-hashed. ignored:
// every other regular file under the workdir, keyed by path, size and mtime
// (cheap enough for large ignored trees such as .venv and node_modules).
// The tool runs in its workdir and reads everything there, so neither list
// honours applies_to or exclude: those choose when the gate runs, not what
// the tool reads. An excluded vendor/ or a .txt file next to a gate that
// applies to **/*.go still keys the result, because the tool still reports
// what it finds there. Only .git/ and strata's derived data are skipped.
// Symlinks are neither followed nor keyed. Both lists and their digests are
// computed once per workdir per Run and shared by every repo-scope gate. A same-size rewrite of an ignored file that also keeps
// its mtime (cp -p, touch -r, rsync -t) is not seen: a documented trade-off
// for the walk's cost.
func (r *Runner) repoContent(ctx context.Context, g *Gate) *walkSnapshot {
	return r.workdirFiles(ctx, g.Workdir)
}
