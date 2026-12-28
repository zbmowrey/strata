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
	"time"

	"github.com/zbmowrey/strata/engine/internal/finding"
	"github.com/zbmowrey/strata/engine/internal/fsutil"
)

// CacheDir holds cached gate results (docs/spec/06-gates.md §8).
const CacheDir = ".strata/cache/gates"

// cacheKey hashes (gate config, argv, tool identity, config files, target
// contents). The tool's identity is its resolved path, size and mtime —
// a cheap stand-in for its version that changes whenever it is upgraded.
// It returns "" (do not cache) when a repo-scope gate's tree snapshot is
// incomplete because git could not list the files.
func (r *Runner) cacheKey(ctx context.Context, g *Gate, argv, files []string) string {
	h := sha256.New()
	// Unversioned entries can contain partial findings from a killed
	// tool or a false pass from a malformed report.
	writeField(h, "outcome-version", "1")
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
		tree := r.repoContent(ctx, g)
		if tree.err != nil {
			return ""
		}
		writeField(h, "tracked", tree.trackedDigest)
		writeField(h, "ignored", tree.digest)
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

// cacheGet returns the cached findings for key. A non-zero maxAge (the
// gate's cache_max_age) makes an entry older than that a miss, so a gate
// whose answer depends on outside data (an advisory database) re-runs.
func (r *Runner) cacheGet(key string, maxAge time.Duration) ([]finding.Finding, bool) {
	p := r.cachePath(key)
	if maxAge > 0 {
		fi, err := os.Stat(p)
		if err != nil {
			return nil, false
		}
		now := time.Now()
		if r.Now != nil {
			now = r.Now()
		}
		if now.Sub(fi.ModTime()) > maxAge {
			return nil, false
		}
	}
	raw, err := os.ReadFile(p) //nolint:gosec // G304: cache file under the instance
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
