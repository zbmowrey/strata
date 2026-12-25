package hooks

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// shellCommand is one simple command: its words with quotes removed, and
// the files its redirects write. nest marks a subshell's start (1) and end
// (-1) instead.
type shellCommand struct {
	words  []string
	writes []string
	nest   int
}

// shellCommands splits a command line into simple commands. It knows
// quotes, escapes, comments, here-documents, separators, subshells and
// output redirects; expansions stay as written.
func shellCommands(line string) []shellCommand {
	l := lexer{s: []rune(line)}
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
	heredocs []string // delimiters whose bodies start on the next line
	i        int
	inWord   bool
	redirect bool // the next word is a redirect's target
	heredoc  bool // the next word is a here-document's delimiter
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
	case '<':
		l.input()
	case '#':
		if l.inWord {
			l.add(c)
		} else {
			l.skipTo("\n")
		}
	case '(', ')':
		l.paren(c)
	case ';', '|':
		l.endCommand()
	case '\n':
		l.endCommand()
		l.skipHeredocs()
	default:
		l.add(c)
	}
}

// skipTo moves to just before the next end, or to the end of the text.
func (l *lexer) skipTo(end string) {
	if n := strings.Index(string(l.s[l.i:]), end); n >= 0 {
		l.i += len([]rune(string(l.s[l.i:])[:n])) - 1
	} else {
		l.i = len(l.s)
	}
}

// input reads < and its forms; only << starts a here-document.
func (l *lexer) input() {
	l.endWord()
	n := 1
	for l.peek("<") {
		l.i++
		n++
	}
	if n == 2 {
		if l.peek("-") {
			l.i++
		}
		l.heredoc = true
	}
}

// skipHeredocs drops the bodies of the here-documents the last line opened:
// they are data, not commands.
func (l *lexer) skipHeredocs() {
	for _, end := range l.heredocs {
		for l.i+1 < len(l.s) {
			start := l.i + 1
			l.i++
			for l.i < len(l.s) && l.s[l.i] != '\n' {
				l.i++
			}
			if strings.TrimSpace(string(l.s[start:l.i])) == end {
				break
			}
		}
	}
	l.heredocs = nil
}

// paren reads a subshell's bounds, and skips arithmetic: ((…)).
func (l *lexer) paren(c rune) {
	if c == '(' && l.peek("(") && strings.Contains(string(l.s[l.i:]), "))") {
		l.skipTo("))")
		l.i += 2
		return
	}
	l.endCommand()
	nest := 1
	if c == ')' {
		nest = -1
	}
	l.out = append(l.out, shellCommand{nest: nest})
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
	switch {
	case l.heredoc:
		l.heredocs = append(l.heredocs, l.word.String())
	case l.redirect:
		l.cur.writes = append(l.cur.writes, l.word.String())
	default:
		l.cur.words = append(l.cur.words, l.word.String())
	}
	l.word.Reset()
	l.inWord, l.redirect, l.heredoc = false, false, false
}

func (l *lexer) endCommand() {
	l.endWord()
	l.redirect, l.heredoc = false, false
	if len(l.cur.words) > 0 || len(l.cur.writes) > 0 {
		l.out = append(l.out, l.cur)
	}
	l.cur = shellCommand{}
}

// wrappers run the command that follows them.
var wrappers = []string{"sudo", "command", "env", "time", "nohup", "exec", "then", "do", "else", "{", "!"}

// writeTargets returns the absolute paths the commands write, replace or
// remove, following `cd` from cwd. After a `cd` it cannot read, it tries
// both cwd and the instance root.
func writeTargets(cmds []shellCommand, cwd, root string) []string {
	var out []string
	dirs := []string{cwd}
	var outer [][]string // the directories to return to after each subshell
	for _, c := range cmds {
		if c.nest > 0 {
			outer = append(outer, dirs)
		}
		if n := len(outer); c.nest < 0 && n > 0 {
			dirs, outer = outer[n-1], outer[:n-1]
		}
		words := c.words
		for len(words) > 0 && (slices.Contains(wrappers, words[0]) || reAssign.MatchString(words[0])) {
			words = words[1:]
		}
		if len(words) > 1 && words[0] == "cd" {
			dirs = changeDir(dirs, words[len(words)-1], cwd, root)
		}
		for _, d := range dirs {
			out = append(out, targetsFrom(d, root, words, c.writes)...)
		}
	}
	return out
}

// targetsFrom returns the paths one command writes when run in dir.
func targetsFrom(dir, root string, words, redirects []string) []string {
	var out []string
	for _, t := range append(slices.Clone(redirects), commandWrites(words, dir)...) {
		out = append(out, expand(dir, t)...)
	}
	if inner := inlineScript(words); inner != "" {
		out = append(out, writeTargets(shellCommands(inner), dir, root)...)
	}
	return out
}

func changeDir(dirs []string, to, cwd, root string) []string {
	if to == "-" || (strings.Contains(to, "$") && absFrom(cwd, to) == filepath.Join(cwd, to)) {
		return []string{cwd, root}
	}
	var out []string
	for _, d := range dirs {
		out = append(out, absFrom(d, to))
	}
	return out
}

// expand resolves a shell word from dir, and a glob to the files it matches.
func expand(dir, word string) []string {
	abs := absFrom(dir, word)
	if found, err := filepath.Glob(abs); err == nil && len(found) > 0 {
		return found
	}
	return []string{abs}
}

// inlineScript returns the script of `sh -c '…'` ("" for other commands).
func inlineScript(words []string) string {
	if len(words) < 3 || !slices.Contains([]string{"sh", "bash", "zsh"}, filepath.Base(words[0])) {
		return ""
	}
	for i, w := range words[1 : len(words)-1] {
		if w[:min(1, len(w))] == "-" && !strings.HasPrefix(w, "--") && strings.HasSuffix(w, "c") {
			return words[i+2]
		}
	}
	return ""
}

// The flags that make sed and perl (or ruby) edit in place, alone or after
// flags that take no value.
var (
	reSedInPlace  = regexp.MustCompile(`^(-[nErsuz]*[iI]|--in-place)`)
	rePerlInPlace = regexp.MustCompile(`^-[pnlaswWtTuUcv0-9]*i`)
)

var inPlace = map[string]*regexp.Regexp{
	"sed": reSedInPlace, "gsed": reSedInPlace, "perl": rePerlInPlace, "ruby": rePerlInPlace,
}

// commandWrites returns the operands a known file-writing command changes.
func commandWrites(words []string, dir string) []string {
	if len(words) > 2 && words[0] == "git" && (words[1] == "mv" || words[1] == "rm") {
		words = words[1:]
	}
	if len(words) < 2 {
		return nil
	}
	name, args := filepath.Base(words[0]), words[1:]
	var files []string
	for _, a := range args {
		if len(a) < 2 || a[0] != '-' {
			files = append(files, a)
		}
	}
	switch name {
	case "tee", "rm", "unlink", "truncate", "shred":
		return files
	case "sed", "gsed", "perl", "ruby":
		if slices.ContainsFunc(args, inPlace[name].MatchString) {
			return files
		}
	case "dd":
		return ddWrites(args)
	case "mv":
		return append(copyWrites(files, dir), files...)
	case "cp", "install", "ln", "rsync":
		return copyWrites(files, dir)
	}
	return nil
}

// ddWrites returns dd's output file.
func ddWrites(args []string) []string {
	for _, a := range args {
		if f, ok := strings.CutPrefix(a, "of="); ok {
			return []string{f}
		}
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
		for _, f := range expand(dir, s) {
			if !strings.ContainsAny(filepath.Base(f), "*?[") { // a glob without a match copies nothing
				out = append(out, filepath.Join(dst, filepath.Base(f)))
			}
		}
	}
	return out
}
