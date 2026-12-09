// Package srcref resolves the `kind: file` source references of a shard
// (docs/spec/02-knowledge.md §2.1) to files, hashes their content, and
// reports when they last changed. It is read-only: stat, read and
// `git log` / `git cat-file`.
package srcref

import (
	"path/filepath"
	"regexp"
	"strings"
)

// KindFile is the only source kind whose ref resolves to a file.
const KindFile = "file"

// Ref is a resolved `kind: file` source reference. Repo and Rev are set
// for the "<dir> <rev>:<path>" form (Path is then relative to the repo's
// top level); otherwise Path is absolute and the working tree is read.
type Ref struct {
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

// Parse resolves a file source ref (docs/spec/02-knowledge.md §2.1):
// a path relative to root, an absolute or "~/" path, or "<dir> <rev>:<path>".
// A commit sha as the rev ("<dir> <sha>:<path>", or the legacy
// "<dir>@<sha>:<path>") is ignored: the working-tree file at <dir>/<path> is read.
// A trailing " (…)" annotation, a "#anchor" and a ":N"/":N-M" line suffix
// are stripped. ok is false for refs it cannot resolve to one file: globs,
// brace lists, placeholders and free text.
func Parse(ref, root, home string) (Ref, bool) {
	s := strings.TrimSpace(ref)
	if strings.HasSuffix(s, ")") {
		if i := strings.LastIndex(s, " ("); i > 0 {
			s = strings.TrimSpace(s[:i])
		}
	}
	if s == "" || strings.ContainsAny(s, "*{<") {
		return Ref{}, false
	}
	if m := atSha.FindStringSubmatch(s); m != nil {
		return workTreeRef(m[1], m[3], root, home)
	}
	if dir, rest, spaced := strings.Cut(s, " "); spaced {
		return parseRevRef(dir, rest, root, home)
	}
	p := stripLocator(s)
	if p == "" {
		return Ref{}, false
	}
	abs, ok := expandPath(p, root, home)
	return Ref{Path: abs}, ok
}

// parseRevRef parses the "<dir> <rev>:<path>" form.
func parseRevRef(dir, rest, root, home string) (Ref, bool) {
	rev, p, hasRev := strings.Cut(strings.TrimSpace(rest), ":")
	p = strings.TrimPrefix(stripLocator(p), "./")
	if !hasRev || rev == "" || p == "" || strings.ContainsAny(rev+p, " \t") {
		return Ref{}, false
	}
	if shaRev.MatchString(rev) {
		return workTreeRef(dir, p, root, home)
	}
	repo, ok := expandPath(dir, root, home)
	if !ok {
		return Ref{}, false
	}
	return Ref{Repo: repo, Rev: rev, Path: filepath.ToSlash(filepath.Clean(p))}, true
}

// workTreeRef resolves <dir>/<path> in the working tree.
func workTreeRef(dir, p, root, home string) (Ref, bool) {
	p = strings.TrimPrefix(stripLocator(p), "./")
	if p == "" {
		return Ref{}, false
	}
	repo, ok := expandPath(dir, root, home)
	if !ok {
		return Ref{}, false
	}
	return Ref{Path: filepath.Join(repo, p)}, true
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
