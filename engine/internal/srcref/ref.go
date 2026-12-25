// Package srcref resolves the `kind: file` source references of a shard
// (docs/spec/02-knowledge.md §2.1) to files, hashes their content, and
// reports when they last changed. It is read-only: stat, read and
// `git log` / `git cat-file`.
package srcref

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// KindFile is the only source kind whose ref resolves to a file.
const KindFile = "file"

// Ref is a resolved `kind: file` source reference. Repo and Rev are set
// for the "<dir> <rev>:<path>" form (Path is then relative to the repo's
// top level); otherwise Path is absolute and the working tree is read.
// Pkg is set ("<name>@<version>") for a file in a published package
// version: Path is then relative to the package, nothing is read, and the
// source cannot drift (see Versioned).
type Ref struct {
	Repo, Rev, Path, Pkg string
}

// String is r as a source ref: a path, or "<dir> <rev>:<path>".
func (r Ref) String() string {
	switch {
	case r.Versioned():
		return r.Pkg + ":" + r.Path
	case r.Rev != "":
		return r.Repo + " " + r.Rev + ":" + r.Path
	}
	return r.Path
}

// Versioned reports whether r names a file in a published package version
// ("<name>@<semver>:<path>"). Such a file never changes, so it has no
// content hash to record and is never drifted or missing.
func (r Ref) Versioned() bool { return r.Pkg != "" }

var (
	lineSuffix = regexp.MustCompile(`:\d+(-\d+)?$`)
	// shaRev is a commit sha used as a rev ("<dir>@<sha>:<path>" or
	// "<dir> <sha>:<path>"). A pinned commit says nothing about whether the
	// claim still holds, so such a ref reads the working-tree file instead.
	shaRev = regexp.MustCompile(`^[0-9a-f]{7,40}$`)
	atSha  = regexp.MustCompile(`^([^@\s]+)@([0-9a-f]{7,40}):(.+)$`)
	// pathAtSha is "<path>@<sha>": a path inside a git checkout, pinned to
	// a commit, with no colon.
	pathAtSha = regexp.MustCompile(`^(.+)@([0-9a-f]{7,40})$`)
	// issueNumber is an anchor that opens with a bare number: "12 merged",
	// but not "6. Books" or "2026-11-16: notes".
	issueNumber = regexp.MustCompile(`^\d+([\s,:;)]|$)`)
	// pkgVersion is "<name>@<semver>:<path>": the name holds no path
	// separator, the version is MAJOR.MINOR.PATCH with an optional
	// pre-release or build suffix.
	pkgVersion = regexp.MustCompile(`^([A-Za-z0-9][A-Za-z0-9_.-]*@\d+\.\d+\.\d+(?:[-+][0-9A-Za-z.+-]+)?):(.+)$`)
)

// Parse resolves a file source ref (docs/spec/02-knowledge.md §2.1):
// a path relative to root, an absolute or "~/" path, or "<dir> <rev>:<path>".
// A commit sha as the rev ("<dir> <sha>:<path>", or the legacy
// "<dir>@<sha>:<path>") is ignored: the working-tree file at <dir>/<path> is read.
// "<path>@<sha>" is read the same way when <path> lies inside a git work
// tree and no file is literally named so. "<name>@<semver>:<path>" is a
// file in a published package version (Ref.Pkg) unless a directory of that
// name exists under root. A plain path that holds a space ("<path>" or
// "<path>@<sha>") resolves only when a file of that name exists. Those three
// forms, and an anchor with a space, stat the file system; nothing else here
// does.
// A trailing " (…)" annotation, a "#anchor" (which may hold spaces) and a
// ":N"/":N-M" line suffix are stripped. ok is false for refs it cannot resolve to one file: globs
// and brace lists (see Prober.Expand), placeholders and free text.
func Parse(ref, root, home string) (Ref, bool) {
	s := stripAnnotation(ref)
	if s == "" || strings.ContainsAny(s, "*{<") {
		return Ref{}, false
	}
	return parse(s, root, home)
}

// stripAnnotation drops surrounding space and a trailing " (…)".
func stripAnnotation(ref string) string {
	s := strings.TrimSpace(ref)
	if strings.HasSuffix(s, ")") {
		if i := strings.LastIndex(s, " ("); i > 0 {
			s = strings.TrimSpace(s[:i])
		}
	}
	return s
}

// parse is Parse for a ref without its annotation; it takes "*" as any
// other character.
func parse(s, root, home string) (Ref, bool) {
	if m := atSha.FindStringSubmatch(s); m != nil {
		return workTreeRef(m[1], m[3], root, home)
	}
	if dir, rest, spaced := strings.Cut(s, " "); spaced && !spacedAnchor(s, root, home) {
		if r, ok := spacedPath(s, root, home); ok {
			return r, true
		}
		return parseRevRef(dir, rest, root, home)
	}
	if r, ok := pkgRef(s, root); ok {
		return r, true
	}
	p := stripLocator(s)
	if p == "" {
		return Ref{}, false
	}
	abs, ok := expandPath(p, root, home)
	if !ok {
		return Ref{}, false
	}
	if m := pathAtSha.FindStringSubmatch(p); m != nil && !exists(abs) {
		if left, ok := expandPath(m[1], root, home); ok && inWorkTree(left) {
			return Ref{Path: left}, true
		}
	}
	return Ref{Path: abs}, true
}

// spacedAnchor reports whether the first space of s lies in its "#anchor"
// ("docs/a.md#Some heading"). The text before the "#" must then be a path: it
// holds no space, and it names a file on disk or has a file extension, so that
// a deleted file is still reported. The extension is not enough before a bare
// number, which is an issue or pull request ("next.js#12 merged").
func spacedAnchor(s, root, home string) bool {
	head, anchor, ok := strings.Cut(s, "#")
	if !ok || strings.ContainsAny(head, " \t") || strings.Contains(head, "://") {
		return false
	}
	dir, _, _ := strings.Cut(s, " ")
	if abs, ok := expandPath(dir, root, home); ok && isDir(abs) {
		return false // "<dir> <rev>:<path>" with a "#" in the directory's name
	}
	p := stripLocator(head)
	if m := pathAtSha.FindStringSubmatch(p); m != nil {
		p = m[1]
	}
	if filepath.Ext(p) != "" && !issueNumber.MatchString(anchor) {
		return true
	}
	abs, ok := expandPath(p, root, home)
	return ok && isFile(abs)
}

// spacedPath resolves a path that holds a space only when a file of that name
// exists: otherwise nothing tells it from free text.
func spacedPath(s, root, home string) (Ref, bool) {
	p := stripLocator(s)
	if abs, ok := expandPath(p, root, home); ok && isFile(abs) {
		return Ref{Path: abs}, true
	}
	if m := pathAtSha.FindStringSubmatch(p); m != nil {
		if abs, ok := expandPath(m[1], root, home); ok && isFile(abs) && inWorkTree(abs) {
			return Ref{Path: abs}, true
		}
	}
	return Ref{}, false
}

func isDir(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.IsDir()
}

func isFile(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.Mode().IsRegular()
}

// pkgRef reads "<name>@<semver>:<path>" as a file in a published package
// version. A directory named "<name>@<semver>" under root wins: the ref is
// then a path inside the instance, as it always was.
func pkgRef(s, root string) (Ref, bool) {
	m := pkgVersion.FindStringSubmatch(s)
	if m == nil {
		return Ref{}, false
	}
	p := strings.TrimPrefix(stripLocator(m[2]), "./")
	if p == "" || strings.ContainsAny(p, " \t") {
		return Ref{}, false
	}
	if fi, err := os.Stat(filepath.Join(root, m[1])); err == nil && fi.IsDir() {
		return Ref{}, false
	}
	return Ref{Pkg: m[1], Path: filepath.ToSlash(filepath.Clean(p))}, true
}

func exists(p string) bool {
	_, err := os.Lstat(p)
	return err == nil
}

// inWorkTree reports whether p lies inside a git work tree: p or one of
// its parents holds a ".git" entry (a directory, or the file of a linked
// work tree or submodule). p itself need not exist.
func inWorkTree(p string) bool {
	for d := filepath.Clean(p); ; d = filepath.Dir(d) {
		if exists(filepath.Join(d, ".git")) {
			return true
		}
		if d == filepath.Dir(d) {
			return false
		}
	}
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
