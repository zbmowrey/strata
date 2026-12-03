package gates

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"hash"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/bmatcuk/doublestar/v4"

	"github.com/zbmowrey/strata/engine/internal/config"
	"github.com/zbmowrey/strata/engine/internal/finding"
	"github.com/zbmowrey/strata/engine/internal/fsutil"
	"github.com/zbmowrey/strata/engine/internal/scaffold"
)

// CacheDir holds cached gate results (docs/spec/06-gates.md §8).
const CacheDir = ".strata/cache/gates"

// cacheKey hashes (gate config, argv, tool identity, config files, target
// contents). The tool's identity is its resolved path, size and mtime —
// a cheap stand-in for its version that changes whenever it is upgraded.
func (r *Runner) cacheKey(ctx context.Context, g *Gate, argv, files []string) string {
	h := sha256.New()
	gj, _ := json.Marshal(g)
	writeField(h, "gate", string(gj))
	writeField(h, "argv", fmt.Sprint(argv))
	if p, err := exec.LookPath(argv[0]); err == nil {
		if fi, err := os.Stat(p); err == nil {
			writeField(h, "tool", fmt.Sprintf("%s %d %d", p, fi.Size(), fi.ModTime().UnixNano()))
		}
	}
	for _, c := range g.ConfigFiles {
		hashFile(h, r.Inst.Root, c)
	}
	if g.Scope == ScopeRepo {
		tracked, ignored := r.repoContent(ctx, g)
		for _, f := range tracked {
			hashFile(h, r.Inst.Root, f)
		}
		for _, f := range ignored {
			writeField(h, "stat", fmt.Sprintf("%s %d %d", f.rel, f.size, f.mtime))
		}
	} else {
		for _, f := range r.contentSet(g, files) {
			hashFile(h, r.Inst.Root, f)
		}
	}
	return g.ID + "-" + hex.EncodeToString(h.Sum(nil))[:32]
}

// contentSet lists every file whose content a file- or package-scope gate
// may read: the files themselves (file scope) or every matched file in their
// directories (package scope). Repo scope uses repoContent.
func (r *Runner) contentSet(g *Gate, files []string) []string {
	switch g.Scope {
	case ScopePackage:
		dirs := map[string]bool{}
		for _, f := range files {
			dirs[path.Dir(f)] = true
		}
		var out []string
		for _, d := range sortedKeys(dirs) {
			entries, err := os.ReadDir(filepath.Join(r.Inst.Root, filepath.FromSlash(d)))
			if err != nil {
				continue
			}
			for _, e := range entries {
				if p := path.Join(d, e.Name()); e.Type().IsRegular() && g.Matches(p) {
					out = append(out, p)
				}
			}
		}
		slices.Sort(out)
		return out
	default:
		return files
	}
}

// derived matches strata's own machine-local, gitignored data: the paths
// scaffold.LocalIgnores writes to .gitignore (gate cache, telemetry, search
// index, hook session state, garden lapses, built script binaries and
// venvs, worktrees) minus the user-owned knowledge/_private/. A repo-scope
// tool that walks the working tree (gitleaks dir .) reads them, but nothing
// in them is the user's to fix, and strata rewrites several of them during
// every hook-driven gate cycle (telemetry on every command, session state on
// every Stop and strata Bash command, garden lapses). Repo-scope gates drop
// findings under these paths and the cache key skips them, so the key stays
// stable across strata's own writes. User files (.env, knowledge/_private/,
// ...) are never on this list.
type derived []string

// derivedFor builds the matcher from the instance's LocalIgnores block.
func derivedFor(p config.Paths) derived {
	private := p.Knowledge + "/_private/"
	var out derived
	for _, line := range strings.Split(scaffold.LocalIgnores(p), "\n") {
		line = strings.TrimPrefix(strings.TrimSpace(line), "/")
		if line == "" || line == private {
			continue
		}
		if strings.HasSuffix(line, "/") {
			line += "**"
		}
		out = append(out, line)
	}
	return out
}

// has reports whether rel (repo-relative, slash-separated) is derived data.
func (d derived) has(rel string) bool {
	for _, p := range d {
		if ok, _ := doublestar.Match(p, rel); ok {
			return true
		}
	}
	return false
}

// hasDir reports whether everything under directory rel is derived data.
func (d derived) hasDir(rel string) bool { return d.has(rel + "/\x00") }

// ignoredFile is a gitignored file keyed by path, size and mtime.
type ignoredFile struct {
	rel   string
	size  int64
	mtime int64
}

// repoContent lists every file a repo-scope gate's tool may read, split by
// how the cache key covers it. A tool that walks the working tree (gitleaks
// dir .) reads gitignored files too, so git's file list alone would let an
// ignored .env change (or appear, or vanish) without invalidating a cached
// result. tracked (tracked or untracked-not-ignored, content-hashed) comes
// from git; ignored (everything else on disk, keyed by path, size and mtime:
// cheap enough for large ignored trees such as .venv and node_modules) from
// a walk that skips .git and strata's derived data. Both honour the gate's
// applies_to/exclude/workdir; the walk prunes directories outside the
// workdir and directories an exclude glob rules out entirely. runGate drops
// repo-scope findings in files the gate does not match, so an excluded file
// the tool still reads can neither change the key nor surface a finding. A same-size
// rewrite of an ignored file that also keeps its mtime (cp -p, touch -r,
// rsync -t) is not seen: a documented trade-off for the walk's cost.
func (r *Runner) repoContent(ctx context.Context, g *Gate) (tracked []string, ignored []ignoredFile) {
	der := r.derived()
	known := map[string]bool{}
	if all, err := Files(ctx, r.Inst.Root, SelectAll, nil); err == nil {
		for _, f := range g.Select(all) {
			if !der.has(f) {
				tracked = append(tracked, f)
				known[f] = true
			}
		}
	}
	ignored = walkIgnored(r.Inst.Root, g, der, known)
	slices.Sort(tracked)
	return tracked, ignored
}

// walkIgnored lists the regular files under root that git does not report
// (not in known), are not derived data and that the gate matches.
func walkIgnored(root string, g *Gate, der derived, known map[string]bool) []ignoredFile {
	var out []ignoredFile
	_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return nil //nolint:nilerr // an unreadable entry is one the tool cannot read either
		}
		rel, ok := relSlash(root, p)
		if !ok || rel == "." {
			return nil
		}
		if d.IsDir() {
			if d.Name() == ".git" || der.hasDir(rel) || g.prunes(rel) {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() || known[rel] || der.has(rel) || !g.Matches(rel) {
			return nil
		}
		if fi, err := d.Info(); err == nil {
			out = append(out, ignoredFile{rel, fi.Size(), fi.ModTime().UnixNano()})
		}
		return nil
	})
	return out
}

// prunes reports whether no file under directory rel can match the gate:
// the directory lies outside its workdir, or an exclude glob of the form
// "<dir-glob>/**" covers it.
func (g *Gate) prunes(rel string) bool {
	if g.Workdir != "" && !strings.HasPrefix(rel+"/", g.Workdir+"/") && !strings.HasPrefix(g.Workdir+"/", rel+"/") {
		return true
	}
	for _, p := range g.Exclude {
		if dir, ok := strings.CutSuffix(p, "/**"); ok {
			if m, _ := doublestar.Match(dir, rel); m {
				return true
			}
		}
	}
	return false
}

// relSlash makes p root-relative and slash-separated.
func relSlash(root, p string) (string, bool) {
	rel, err := filepath.Rel(root, p)
	return filepath.ToSlash(rel), err == nil
}

func writeField(h hash.Hash, k, v string) {
	_, _ = fmt.Fprintf(h, "%s=%d:%s\n", k, len(v), v)
}

// hashFile hashes one file, or every regular file under a directory (so a
// config_files entry such as ".strata/semgrep/" covers a rules directory).
func hashFile(h hash.Hash, root, rel string) {
	abs := filepath.Join(root, filepath.FromSlash(rel))
	if fi, err := os.Stat(abs); err == nil && fi.IsDir() {
		var files []string
		_ = filepath.WalkDir(abs, func(p string, d os.DirEntry, err error) error {
			if err == nil && d.Type().IsRegular() {
				if r, rerr := filepath.Rel(root, p); rerr == nil {
					files = append(files, filepath.ToSlash(r))
				}
			}
			return nil
		})
		slices.Sort(files)
		writeField(h, "dir", rel)
		for _, f := range files {
			hashFile(h, root, f)
		}
		return
	}
	raw, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel))) //nolint:gosec // G304: repo files selected by the gate
	if err != nil {
		writeField(h, "missing", rel)
		return
	}
	sum := sha256.Sum256(raw)
	writeField(h, "file", rel+" "+hex.EncodeToString(sum[:]))
}

func (r *Runner) cachePath(key string) string {
	return r.Inst.Path(filepath.FromSlash(CacheDir), key+".json")
}

func (r *Runner) cacheGet(key string) ([]finding.Finding, bool) {
	raw, err := os.ReadFile(r.cachePath(key))
	if err != nil {
		return nil, false
	}
	var fs []finding.Finding
	if json.Unmarshal(raw, &fs) != nil {
		return nil, false
	}
	return fs, true
}

func (r *Runner) cachePut(key string, fs []finding.Finding) {
	if fs == nil {
		fs = []finding.Finding{}
	}
	raw, err := json.Marshal(fs)
	if err == nil {
		_ = fsutil.WriteAtomic(r.cachePath(key), raw, 0o600)
	}
}
