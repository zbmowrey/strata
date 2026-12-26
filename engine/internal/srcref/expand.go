package srcref

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/bmatcuk/doublestar/v4"
)

// MaxSetFiles bounds how many files one glob or brace-list ref may name. A
// ref that names more says little about which file backs the claim, and
// nearly any commit would flag it.
const MaxSetFiles = 64

// Why Expand cannot name a ref's files.
var (
	ErrUnresolvable = errors.New("the ref names no file that can be found")
	ErrTooMany      = errors.New("the ref names too many files")
)

// maxOpens bounds how many directories a glob read from disk may open.
const maxOpens = 2000

// Member is one file of a Set. Name is how it is shown and hashed. It follows
// the ref's own spelling (relative to the instance root for a relative ref,
// else with "~/" for home), so that it is the same on every machine and in
// every work tree of the instance.
type Member struct {
	Name string
	Ref  Ref
}

// Set is the files that a glob or brace-list source ref names now.
type Set struct {
	Members []Member
	Gone    []string // globs that match nothing now but did in git history
	globs   []fileGlob
	root    string
	home    string
}

// fileGlob is a pattern with "*" below dir, as of rev ("" = the work tree);
// with a rev, repo is the repository as the ref names it. git is false when
// dir lies outside a git work tree.
type fileGlob struct {
	dir, repo, rev, pattern string
	git, relative           bool // relative: the ref is a path under the root
}

// SetChange is how a Set changed since a date. Via is missing when a file or
// all matches of a glob are gone, else git or mtime; empty means unchanged.
// Date is the latest change. Files names what changed.
type SetChange struct {
	Date, Via  string
	Files      []string
	Unresolved bool // a member could not be read
}

// globEscaper makes every pattern character but "*" literal: file names hold
// brackets ("[id].tsx") more often than refs hold character classes.
var globEscaper = strings.NewReplacer("\\", "\\\\", "[", "\\[", "]", "\\]", "?", "\\?", "{", "\\{", "}", "\\}")

// IsPattern reports whether ref is a glob or a brace list: a ref that Parse
// refuses and Expand may resolve.
func IsPattern(ref string) bool {
	s := stripAnnotation(ref)
	return strings.ContainsAny(s, "*{") && !strings.Contains(s, "<")
}

// Expand resolves a glob or brace-list ref to the files it names now
// (docs/spec/02-knowledge.md §2.1). Brace lists expand first, as in a shell;
// each result is then read as Parse reads a ref. "*" matches within one path
// segment and "**" across segments. In a git work tree, and at a rev, a glob
// matches tracked files; files on disk count only when it matches no tracked
// one, or outside git, and that walk is bounded (maxOpens). The error is ErrUnresolvable or ErrTooMany.
func (p *Prober) Expand(ctx context.Context, ref, root, home string) (Set, error) {
	set := Set{root: root, home: home}
	if !IsPattern(ref) {
		return set, ErrUnresolvable
	}
	alts, err := expandBraces(stripAnnotation(ref))
	if err != nil {
		return set, err
	}
	seen := map[Ref]bool{}
	for _, alt := range alts {
		r, ok := parse(alt, root, home)
		if !ok || r.Versioned() || strings.Contains(r.Repo+r.Rev, "*") {
			return set, ErrUnresolvable
		}
		refs, relative := []Ref{r}, !strings.HasPrefix(alt, "~") && !filepath.IsAbs(alt)
		if strings.Contains(r.Path, "*") {
			if refs, err = p.glob(ctx, r, relative, &set); err != nil {
				return set, err
			}
		}
		for _, m := range refs {
			if !seen[m] {
				seen[m] = true
				set.Members = append(set.Members, Member{Name: set.name(m, relative), Ref: m})
			}
		}
		if len(set.Members) > MaxSetFiles {
			return set, ErrTooMany
		}
	}
	slices.SortFunc(set.Members, func(a, b Member) int { return strings.Compare(a.Name, b.Name) })
	return set, nil
}

// expandBraces expands comma lists in braces, nested ones included. A brace
// that is not part of a list ("${VAR}", "{a}", an open one) is refused.
func expandBraces(s string) ([]string, error) {
	open := strings.IndexByte(s, '{')
	if open < 0 {
		return []string{s}, nil
	}
	depth, start := 0, open+1
	var items []string
	for i := open; i < len(s); i++ {
		switch c := s[i]; {
		case c == '{':
			depth++
		case c == ',' && depth == 1:
			items = append(items, s[start:i])
			start = i + 1
		case c == '}':
			depth--
		}
		if depth > 0 {
			continue
		}
		if len(items) == 0 {
			return nil, ErrUnresolvable
		}
		items = append(items, s[start:i])
		var out []string
		for _, it := range items {
			more, err := expandBraces(s[:open] + strings.TrimSpace(it) + s[i+1:])
			if err != nil {
				return nil, err
			}
			if out = append(out, more...); len(out) > MaxSetFiles {
				return nil, ErrTooMany
			}
		}
		return out, nil
	}
	return nil, ErrUnresolvable
}

// glob lists the files that r, a ref with "*" in its path, matches, and
// records the glob in set.
func (p *Prober) glob(ctx context.Context, r Ref, relative bool, set *Set) ([]Ref, error) {
	g, ok := p.fileGlob(ctx, r)
	if !ok {
		return nil, ErrUnresolvable
	}
	g.relative = relative
	set.globs = append(set.globs, g)
	refs, state, err := p.inGit(ctx, g)
	if err != nil {
		return nil, err
	}
	diskErr := error(nil)
	if len(refs) == 0 && g.rev == "" {
		refs, diskErr = p.onDisk(ctx, g)
	}
	if len(refs) > MaxSetFiles {
		return nil, ErrTooMany
	}
	if len(refs) > 0 {
		return refs, nil
	}
	// Known deletions count even when the search on disk hit its limit.
	gone := state == allDeleted
	if state == noneTracked && g.git {
		gone, refs = p.everRemoved(ctx, g)
	}
	switch {
	case len(refs) > MaxSetFiles:
		return nil, ErrTooMany
	case len(refs) > 0:
		return refs, nil
	case gone:
		set.Gone = append(set.Gone, set.name(r, relative))
		return nil, nil
	}
	if diskErr != nil {
		return nil, diskErr
	}
	return nil, ErrUnresolvable
}

// What a glob matches among the tracked files.
type trackedState int

const (
	noneTracked trackedState = iota // nothing, or outside git
	someTracked                     // files that are there
	allDeleted                      // every match deleted but not committed
	onlyDirs                        // what is left is links to directories or submodules, which cannot be read
)

// inGit lists the tracked files g matches; outside git there are none.
func (p *Prober) inGit(ctx context.Context, g fileGlob) ([]Ref, trackedState, error) {
	if !g.git {
		return nil, noneTracked, nil
	}
	names, err := p.tracked(ctx, g)
	if err != nil || len(names) == 0 {
		return nil, noneTracked, err
	}
	if refs := g.present(names); len(refs) > 0 {
		return refs, someTracked, nil
	}
	if g.rev != "" || slices.ContainsFunc(names, func(n string) bool { return exists(g.ref(n).Path) }) {
		return nil, onlyDirs, nil
	}
	return nil, allDeleted, nil
}

// present turns tracked names into refs. In the work tree it leaves out a
// file that is deleted but not committed, and a link to a directory or a
// submodule, which has no content of its own.
func (g fileGlob) present(names []string) []Ref {
	var refs []Ref
	for _, n := range names {
		r := g.ref(n)
		if g.rev == "" {
			if fi, err := os.Stat(r.Path); err != nil || fi.IsDir() {
				continue
			}
		}
		refs = append(refs, r)
	}
	return refs
}

// onDisk lists the files g matches on disk, tracked or not: in its own
// directory and, for a linked work tree, the untracked ones of the main work
// tree, which Locate reads.
func (p *Prober) onDisk(ctx context.Context, g fileGlob) ([]Ref, error) {
	names, err := globDir(ctx, g.dir, g.pattern)
	if err != nil {
		return nil, err
	}
	refs := g.present(names)
	dir, ok := p.mainDir(ctx, g)
	if !ok {
		return refs, nil
	}
	if names, err = globDir(ctx, dir, g.pattern); err != nil {
		return nil, err
	}
	if len(names) > MaxSetFiles {
		return nil, ErrTooMany
	}
	for _, n := range names {
		if r := g.ref(n); p.Locate(ctx, r) != r {
			refs = append(refs, r)
		}
	}
	return refs, nil
}

// mainDir is g's directory in the main work tree, when g reads a linked one
// and the main one has that directory.
func (p *Prober) mainDir(ctx context.Context, g fileGlob) (string, bool) {
	if !g.git {
		return "", false
	}
	root, ok := p.mainWorkTree(ctx, p.top(ctx, g.dir))
	if !ok {
		return "", false
	}
	dir := filepath.Join(root, filepath.FromSlash(p.place(ctx, g.dir).prefix))
	return dir, exists(dir)
}

// globDir lists the files under dir that match pattern. It stops with
// ErrTooMany after maxOpens directories, and when ctx ends. Below dir it skips
// .git and node_modules, and a pattern with "**" follows no link to a
// directory, which could loop.
func globDir(ctx context.Context, dir, pattern string) ([]string, error) {
	fsys := &boundedFS{ctx: ctx, dir: dir}
	opts := []doublestar.GlobOption{doublestar.WithFilesOnly()}
	if strings.Contains(pattern, "**") {
		opts = append(opts, doublestar.WithNoFollow())
	}
	names, err := doublestar.Glob(fsys, pattern, opts...)
	switch {
	case fsys.err != nil:
		return nil, fsys.err
	case err != nil:
		return nil, ErrUnresolvable
	}
	return names, nil
}

// boundedFS is os.DirFS(dir) with a limit on reads; err is why it stopped.
type boundedFS struct {
	ctx   context.Context //nolint:containedctx // lives for one glob call; fs.FS has no ctx parameter
	err   error
	dir   string
	opens int
}

func (b *boundedFS) Open(name string) (fs.File, error) {
	if b := path.Base(name); b == ".git" || b == "node_modules" { // never what a claim rests on
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
	}
	b.opens++
	switch {
	case b.err != nil:
	case b.ctx.Err() != nil:
		b.err = ErrUnresolvable
	case b.opens > maxOpens:
		b.err = ErrTooMany
	}
	if b.err != nil {
		return nil, &fs.PathError{Op: "open", Path: name, Err: b.err}
	}
	return os.DirFS(b.dir).Open(name) //nolint:wrapcheck // fs.FS contract: the caller expects a *fs.PathError
}

func (b *boundedFS) Stat(name string) (fs.FileInfo, error) {
	return fs.Stat(os.DirFS(b.dir), name) //nolint:wrapcheck // fs.StatFS contract, as Open
}

func (p *Prober) fileGlob(ctx context.Context, r Ref) (fileGlob, bool) {
	if r.Rev != "" {
		top, ok := p.revTop(ctx, r)
		return fileGlob{dir: top, repo: r.Repo, rev: r.Rev, pattern: globEscaper.Replace(r.Path), git: true}, ok
	}
	dir := existingDir(r.Path[:strings.IndexByte(r.Path, '*')] + "x")
	rel, err := filepath.Rel(dir, r.Path)
	if err != nil {
		return fileGlob{}, false
	}
	return fileGlob{dir: dir, pattern: globEscaper.Replace(filepath.ToSlash(rel)), git: p.top(ctx, dir) != ""}, true
}

// ref is the file name, relative to g.dir, as a Ref.
func (g fileGlob) ref(name string) Ref {
	if g.rev != "" {
		return Ref{Repo: g.repo, Rev: g.rev, Path: name}
	}
	return Ref{Path: filepath.Join(g.dir, filepath.FromSlash(name))}
}

func (g fileGlob) match(name string) bool {
	ok, _ := doublestar.Match(g.pattern, name)
	return ok
}

// tracked lists the files g matches in the index, or in the tree at its rev.
func (p *Prober) tracked(ctx context.Context, g fileGlob) ([]string, error) {
	args := []string{"ls-files", "-z", "--", ":(glob)" + g.pattern}
	if g.rev != "" {
		args = []string{"ls-tree", "-r", "-z", "--name-only", g.rev}
		if below := path.Dir(g.pattern[:strings.IndexByte(g.pattern, '*')] + "x"); below != "." && !strings.Contains(below, "\\") {
			args = append(args, "--", below+"/")
		}
	}
	out, err := p.gitRaw(ctx, g.dir, args...)
	if err != nil {
		return nil, ErrUnresolvable
	}
	var names []string
	for n := range strings.SplitSeq(string(out), "\x00") {
		if n != "" && g.match(n) {
			names = append(names, n)
		}
	}
	return names, nil
}

// removedFile is a file a commit deleted (or renamed away) on a day.
type removedFile struct {
	name, date string
	ref        Ref
}

// everRemoved reports whether git history had matches of g and none of them is
// left. In the work tree a file can outlive its removal from git (untracked
// and ignored since), here or in the main work tree. A copy that the main work
// tree still tracks does not count: it has not seen the commit yet. back lists
// the matches that the default branch has again (Locate).
func (p *Prober) everRemoved(ctx context.Context, g fileGlob) (all bool, back []Ref) {
	gone, err := p.removed(ctx, g, "")
	if err != nil || len(gone) == 0 {
		return false, nil
	}
	if g.rev != "" {
		return true, nil
	}
	main, linked := p.mainDir(ctx, g)
	for _, f := range gone {
		at := p.Locate(ctx, f.ref)
		if exists(f.ref.Path) || linked && at.Rev == "" && at != f.ref && exists(filepath.Join(main, filepath.FromSlash(f.name))) {
			return false, nil
		}
		if at.Rev != "" && !slices.Contains(back, f.ref) {
			back = append(back, f.ref)
		}
	}
	return len(back) == 0, back
}

// removed lists files matching g that commits after the since day deleted
// (since "": ever), newest first.
func (p *Prober) removed(ctx context.Context, g fileGlob, since string) ([]removedFile, error) {
	args := []string{"log", "--diff-filter=D", "--no-renames", "--relative", "--name-only", "-z", "--format=%x01%cs"}
	if since != "" {
		args = append(args, "--since="+since+"T00:00:00")
	}
	rev := g.rev
	if rev == "" {
		rev = "HEAD"
	}
	out, err := p.gitRaw(ctx, g.dir, append(args, rev, "--", ":(glob)"+g.pattern)...)
	if err != nil {
		return nil, err
	}
	var gone []removedFile
	date := ""
	for f := range strings.FieldsFuncSeq(string(out), func(r rune) bool { return r == 0 || r == '\n' }) {
		if d, ok := strings.CutPrefix(f, "\x01"); ok {
			date = d
		} else if g.match(f) && date > since {
			gone = append(gone, removedFile{name: f, date: date, ref: g.ref(f)})
		}
	}
	return gone, nil
}

// name is r as Member.Name; relative says how its ref is spelled.
func (s *Set) name(r Ref, relative bool) string {
	if r.Rev != "" {
		r.Repo = s.short(r.Repo, relative)
	} else {
		r.Path = s.short(r.Path, relative)
	}
	return r.String()
}

func (s *Set) short(p string, relative bool) string {
	if relative {
		if rel, err := filepath.Rel(s.root, p); err == nil {
			return filepath.ToSlash(rel)
		}
	}
	if s.home != "" {
		if rel, err := filepath.Rel(s.home, p); err == nil && filepath.IsLocal(rel) {
			return "~/" + filepath.ToSlash(rel)
		}
	}
	return p
}

// SetContent hashes a set as one content: the names of its files and the
// source hash of each, so a changed, added, removed or renamed file changes
// it. Missing, Dir and Unresolved hold when they do for any member.
func (p *Prober) SetContent(ctx context.Context, set Set) Content {
	if len(set.Gone) > 0 {
		return Content{Missing: true}
	}
	var all Content
	var b strings.Builder
	for _, m := range set.Members {
		c := p.Content(ctx, p.Locate(ctx, m.Ref))
		all.Missing = all.Missing || c.Missing
		all.Dir = all.Dir || c.Dir
		all.Unresolved = all.Unresolved || c.Unresolved
		b.WriteString(c.Hash + "  " + m.Name + "\n")
	}
	switch {
	case all.Missing:
		return Content{Missing: true}
	case all.Unresolved:
		return Content{Unresolved: true}
	case all.Dir:
		return Content{Dir: true}
	}
	h := HashBytes([]byte(b.String()))
	return Content{Hash: h, Full: h}
}

// SetChanged reports what changed in a set after the at day: a member that
// changed (a frontmatter-only change of a markdown file does not count) or is
// gone, a new match of a glob, or a match that a commit removed.
func (p *Prober) SetChanged(ctx context.Context, set Set, at string) SetChange {
	var ch SetChange
	missing := slices.Clone(set.Gone)
	note := func(name, date, via string) {
		if !slices.Contains(ch.Files, name) {
			ch.Files = append(ch.Files, name)
		}
		if date > ch.Date {
			ch.Date, ch.Via = date, via
		}
	}
	present := map[Ref]bool{}
	for _, m := range set.Members {
		present[m.Ref] = true
		file := p.Locate(ctx, m.Ref)
		switch c := p.LastChange(ctx, file); {
		case c.Unresolved:
			ch.Unresolved = true
		case c.Via == ViaMissing:
			missing = append(missing, m.Name)
		case c.Date > at && !p.BodyUnchanged(ctx, file, "", at):
			note(m.Name, c.Date, c.Via)
		}
	}
	if len(missing) > 0 {
		return SetChange{Via: ViaMissing, Files: missing, Unresolved: ch.Unresolved}
	}
	gone, err := p.setRemoved(ctx, set, at)
	ch.Unresolved = ch.Unresolved || err != nil
	for _, f := range gone {
		if !present[f.ref] {
			note(f.name, f.date, ViaGit)
		}
	}
	return ch
}

// setRemoved lists the files that commits after the at day removed from the
// set's globs.
func (p *Prober) setRemoved(ctx context.Context, set Set, at string) ([]removedFile, error) {
	var out []removedFile
	for _, g := range set.globs {
		if !g.git || g.rev == "" && !p.revOK(ctx, g.dir, "HEAD") {
			continue // no history: outside git, or no commit yet
		}
		gone, err := p.removed(ctx, g, at)
		if err != nil {
			return out, err
		}
		for _, f := range gone {
			f.name = set.name(f.ref, g.relative)
			out = append(out, f)
		}
	}
	return out, nil
}
