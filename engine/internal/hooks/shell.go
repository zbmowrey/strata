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

// lexer is the state of shellCommands.
type lexer struct {
	word     strings.Builder
	cur      shellCommand
	s        []rune
	out      []shellCommand
	heredocs []string // delimiters whose bodies start on the next line
	i        int
	depth    int  // open subshells
	inner    bool // reading $(…), up to its closing parenthesis
	closed   bool // that parenthesis was read
	inWord   bool
	redirect bool // the next word is a redirect's target
	heredoc  bool // the next word is a here-document's delimiter
}

// shellCommands splits a command line into simple commands. It knows
// quotes, escapes, comments, here-documents, separators, subshells and
// output redirects; expansions stay as written.
func shellCommands(line string) []shellCommand {
	l := lexer{s: []rune(line)}
	l.run()
	return l.out
}

func (l *lexer) run() {
	for ; l.i < len(l.s) && !l.closed; l.i++ {
		l.step(l.s[l.i])
	}
	l.endCommand()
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
		l.escaped()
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
	case '$':
		if l.peek("(") {
			l.substitution()
		} else {
			l.add(c)
		}
	case '<':
		l.input()
	case '#':
		l.hash()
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

// escaped reads a backslash and the rune after it.
func (l *lexer) escaped() {
	l.i++
	if l.i < len(l.s) && l.s[l.i] != '\n' {
		l.add(l.s[l.i])
	}
}

// hash reads # inside a word, or skips the comment it starts.
func (l *lexer) hash() {
	if l.inWord {
		l.add('#')
		return
	}
	for l.i+1 < len(l.s) && l.s[l.i+1] != '\n' {
		l.i++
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
	if c == '(' {
		if end := l.arithmetic(); end > 0 {
			l.i = end
			return
		}
		l.endCommand()
		l.depth++
		l.out = append(l.out, shellCommand{nest: 1})
		return
	}
	if l.inner && l.depth == 0 {
		l.closed = true
		return
	}
	l.endCommand()
	l.depth--
	l.out = append(l.out, shellCommand{nest: -1})
}

// maxArithmetic bounds the look-ahead for the end of ((…)).
const maxArithmetic = 1000

// arithmetic returns the index of the last parenthesis of the ((…)) that
// starts here, or 0 when this is a subshell.
func (l *lexer) arithmetic() int {
	if !l.peek("(") {
		return 0
	}
	depth := 0
	for i := l.i; i < min(len(l.s), l.i+maxArithmetic); i++ {
		switch l.s[i] {
		case '(':
			depth++
		case ')':
			depth--
		}
		if depth == 1 && i > l.i { // the inner pair closed
			if i+1 < len(l.s) && l.s[i+1] == ')' {
				return i + 1
			}
			return 0
		}
	}
	return 0
}

// substitution reads $(…): its commands on their own, its text as part of
// the word.
func (l *lexer) substitution() {
	start := l.i
	l.i++
	if end := l.arithmetic(); end > 0 {
		l.i = end
	} else {
		sub := lexer{s: l.s, i: l.i + 1, inner: true}
		sub.run()
		l.out = append(l.out, shellCommand{nest: 1})
		l.out = append(l.out, sub.out...)
		l.out = append(l.out, shellCommand{nest: -1})
		l.i = min(sub.i, len(l.s)) - 1
	}
	l.word.WriteString(string(l.s[start : l.i+1]))
	l.inWord = true
}

// quoted reads up to the closing quote q.
func (l *lexer) quoted(q rune) {
	l.inWord = true
	for l.i++; l.i < len(l.s) && l.s[l.i] != q; l.i++ {
		if q == '"' && l.s[l.i] == '$' && l.peek("(") {
			l.substitution()
			continue
		}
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
		if w := l.word.String(); strings.Trim(w, "0123456789") != "" { // 1<<2 is a shift
			l.heredocs = append(l.heredocs, w)
		}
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
// remove, following `cd` from cwd.
func writeTargets(cmds []shellCommand, cwd, root string) []string {
	out := make([]string, 0, len(cmds))
	dir := cwd
	var outer []string // the directories to return to after each subshell
	for _, c := range cmds {
		if c.nest > 0 {
			outer = append(outer, dir)
		}
		if n := len(outer); c.nest < 0 && n > 0 {
			dir, outer = outer[n-1], outer[:n-1]
		}
		words := c.words
		for len(words) > 0 && (slices.Contains(wrappers, words[0]) || reAssign.MatchString(words[0])) {
			words = words[1:]
		}
		if len(words) > 1 && words[0] == "cd" {
			dir = changeDir(dir, words[len(words)-1], cwd, root)
		}
		out = append(out, targetsFrom(dir, root, words, c.writes)...)
	}
	return out
}

// targetsFrom returns the paths one command writes when run in dir.
func targetsFrom(dir, root string, words, redirects []string) []string {
	targets := append(slices.Clone(redirects), commandWrites(words, dir)...)
	out := make([]string, 0, len(targets))
	for _, t := range targets {
		out = append(out, expand(dir, fromTop(t, dir, root))...)
	}
	if inner := inlineScript(words); inner != "" {
		out = append(out, writeTargets(shellCommands(inner), dir, root)...)
	}
	return out
}

// unknownDir stands for a directory only the shell knows: a relative path
// from it is outside every instance.
const unknownDir = "/dev/null"

func changeDir(dir, to, cwd, root string) string {
	if to == "-" {
		return cwd
	}
	to = fromTop(to, dir, root)
	abs := absFrom(dir, to)
	if strings.Contains(abs, "$") {
		return unknownDir
	}
	return abs
}

// fromTop resolves a leading $(git rev-parse --show-toplevel) inside the
// instance.
func fromTop(word, dir, root string) string {
	rest, ok := strings.CutPrefix(word, "$(git rev-parse --show-toplevel)")
	if _, in := within(root, dir); ok && in {
		return root + rest
	}
	return word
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
