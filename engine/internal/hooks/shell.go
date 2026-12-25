package hooks

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// shellCommand is one simple command: its words with quotes removed, and
// the files its redirects write.
type shellCommand struct {
	words  []string
	writes []string
}

var reHeredoc = regexp.MustCompile("<<-?\\s*[\"'\\\\]?([A-Za-z_][A-Za-z0-9_]*)")

// dropHeredocs removes here-document bodies, which are data, not commands.
func dropHeredocs(s string) string {
	var out []string
	var ends []string
	for _, l := range strings.Split(s, "\n") {
		if len(ends) > 0 {
			if strings.TrimSpace(l) == ends[0] {
				ends = ends[1:]
			}
			continue
		}
		out = append(out, l)
		for _, m := range reHeredoc.FindAllStringSubmatch(l, -1) {
			ends = append(ends, m[1])
		}
	}
	return strings.Join(out, "\n")
}

// shellCommands splits a command line into simple commands. It knows
// quotes, escapes, separators and output redirects; expansions stay as
// written.
func shellCommands(line string) []shellCommand {
	l := lexer{s: []rune(dropHeredocs(line))}
	for ; l.i < len(l.s); l.i++ {
		l.step(l.s[l.i])
	}
	l.endCommand()
	return l.out
}

// lexer is the state of shellCommands.
type lexer struct {
	word     strings.Builder
	cur      shellCommand
	s        []rune
	out      []shellCommand
	i        int
	inWord   bool
	redirect bool // the next word is a redirect's target
}

// peek reports whether the next rune is one of set.
func (l *lexer) peek(set string) bool {
	return l.i+1 < len(l.s) && strings.ContainsRune(set, l.s[l.i+1])
}

func (l *lexer) add(c rune) {
	l.word.WriteRune(c)
	l.inWord = true
}

func (l *lexer) step(c rune) {
	switch c {
	case '\\':
		l.i++
		if l.i < len(l.s) && l.s[l.i] != '\n' {
			l.add(l.s[l.i])
		}
	case '\'', '"':
		l.quoted(c)
	case ' ', '\t':
		l.endWord()
	case '>':
		l.startRedirect()
	case '&':
		if l.peek(">") {
			l.endWord()
		} else {
			l.endCommand()
		}
	case '\n', ';', '|', '(', ')':
		l.endCommand()
	default:
		l.add(c)
	}
}

// quoted reads up to the closing quote q.
func (l *lexer) quoted(q rune) {
	l.inWord = true
	for l.i++; l.i < len(l.s) && l.s[l.i] != q; l.i++ {
		if q == '"' && l.s[l.i] == '\\' && l.i+1 < len(l.s) {
			l.i++
		}
		l.word.WriteRune(l.s[l.i])
	}
}

// startRedirect reads >, >>, >| or >&; digits before it are a descriptor.
func (l *lexer) startRedirect() {
	if strings.Trim(l.word.String(), "0123456789") == "" {
		l.word.Reset()
		l.inWord = false
	}
	l.endWord()
	for l.peek(">|&") {
		l.i++
	}
	l.redirect = true
}

func (l *lexer) endWord() {
	if !l.inWord {
		return
	}
	if l.redirect {
		l.cur.writes = append(l.cur.writes, l.word.String())
	} else {
		l.cur.words = append(l.cur.words, l.word.String())
	}
	l.word.Reset()
	l.inWord, l.redirect = false, false
}

func (l *lexer) endCommand() {
	l.endWord()
	l.redirect = false
	if len(l.cur.words) > 0 || len(l.cur.writes) > 0 {
		l.out = append(l.out, l.cur)
	}
	l.cur = shellCommand{}
}

// wrappers run the command that follows them.
var wrappers = []string{"sudo", "command", "env", "time", "nohup", "exec", "then", "do", "else", "{", "!"}

// writeTargets returns the absolute paths the commands write, replace or
// remove, following `cd` from cwd.
func writeTargets(cmds []shellCommand, cwd string) []string {
	var out []string
	dir := cwd
	for _, c := range cmds {
		words := c.words
		for len(words) > 0 && (slices.Contains(wrappers, words[0]) || reAssign.MatchString(words[0])) {
			words = words[1:]
		}
		targets := slices.Clone(c.writes)
		if len(words) > 0 {
			name, args := filepath.Base(words[0]), words[1:]
			if name == "cd" && len(args) > 0 {
				dir = absFrom(dir, args[len(args)-1])
			}
			targets = append(targets, commandWrites(name, args, dir)...)
		}
		for _, t := range targets {
			abs := absFrom(dir, t)
			if found, err := filepath.Glob(abs); err == nil && len(found) > 0 {
				out = append(out, found...)
				continue
			}
			out = append(out, abs)
		}
	}
	return out
}

// commandWrites returns the operands a known file-writing command changes.
func commandWrites(name string, args []string, dir string) []string {
	var files []string
	inPlace := false
	for _, a := range args {
		if len(a) < 2 || a[0] != '-' {
			files = append(files, a)
			continue
		}
		short := a[1] != '-' && strings.Contains(a, "i")
		inPlace = inPlace || short || strings.HasPrefix(a, "--in-place")
	}
	switch name {
	case "tee", "rm", "unlink", "truncate", "shred":
		return files
	case "sed", "gsed", "perl", "ruby":
		if inPlace {
			return files
		}
	case "dd":
		for _, a := range args {
			if f, ok := strings.CutPrefix(a, "of="); ok {
				return []string{f}
			}
		}
	case "mv":
		return append(copyWrites(files, dir), files...)
	case "cp", "install", "ln", "rsync":
		return copyWrites(files, dir)
	}
	return nil
}

// copyWrites returns the files a copy to the last operand writes.
func copyWrites(files []string, dir string) []string {
	if len(files) < 2 {
		return nil
	}
	src, dst := files[:len(files)-1], files[len(files)-1]
	if fi, err := os.Stat(absFrom(dir, dst)); err != nil || !fi.IsDir() {
		return []string{dst}
	}
	var out []string
	for _, s := range src {
		out = append(out, filepath.Join(dst, filepath.Base(s)))
	}
	return out
}
