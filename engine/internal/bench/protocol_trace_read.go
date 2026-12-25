package bench

import (
	"path"
	"regexp"
	"slices"
	"strings"
)

// This file decides whether a simple command reads files (the pattern
// ShellRead). It looks at the words of the command, so quoting, options and
// wrappers before the program do not hide it.

// shellReaders are the programs that read files. `ls` is left out on purpose:
// it names files and does not show what is in them.
var shellReaders = []string{
	"cat", "bat", "head", "tail", "less", "more", "nl", "sed", "awk",
	"grep", "egrep", "fgrep", "rg", "ag", "find", "fd", "tree",
}

// shellKeywords may stand before a program and take no options that matter
// here. `command -v cat` only looks cat up: its program is then `-v`.
var shellKeywords = []string{"{", "!", "do", "then", "else", "if", "elif", "while", "until", "command"}

// shellWrappers run the program named after their options. The value lists the
// options whose value is the next word.
var shellWrappers = map[string][]string{
	"env":     {"-u", "-C", "-P", "--unset", "--chdir"},
	"nice":    {"-n", "--adjustment"},
	"nohup":   nil,
	"sudo":    {"-u", "-g", "-h", "-p", "-C", "-D", "-R", "-T", "--user", "--group"},
	"time":    {"-f", "-o"},
	"timeout": {"-k", "-s", "--kill-after", "--signal"},
}

// The same for the programs that readsFiles looks into.
var (
	xargsValues = []string{
		"-a", "-d", "-E", "-I", "-J", "-L", "-n", "-P", "-R", "-s",
		"--arg-file", "--delimiter", "--max-args", "--max-chars", "--max-lines", "--max-procs",
	}
	gitValues = []string{"-C", "-c", "--git-dir", "--work-tree", "--namespace"}
)

var (
	reAssignment = regexp.MustCompile(`^[A-Za-z_]\w*\+?=`)
	rePython     = regexp.MustCompile(`^python[\d.]*$`)
	// rePyOpen finds a file that Python code opens; group 1 is what follows
	// `open(`, up to its closing bracket.
	rePyOpen = regexp.MustCompile(`\bopen\(((?:[^()]|\([^()]*\))*)|\.read_(?:text|bytes)\(`)
	// rePyNoRead is an `open(` that reads no file: standard input, or a mode
	// that only writes.
	rePyNoRead = regexp.MustCompile(`^\s*0\s*(?:,|$)|(?:^|,\s*|mode\s*=\s*)['"][wax][bt]*['"]\s*(?:,|$)`)
	reUnquote  = regexp.MustCompile("\\\\([\"\\\\$`])")
)

// shellWords are the words of one program run. fed means that its input is
// another command's output or a heredoc.
type shellWords struct {
	words []string
	fed   bool
}

// reads reports whether the command, or a substitution in it, reads files.
func (c shellCmd) reads() bool {
	lists := commandWords(c.text)
	lists[0].fed = lists[0].fed || c.piped
	return slices.ContainsFunc(lists, func(l shellWords) bool { return readsFiles(l.words, l.fed) })
}

// commandWords returns the words of a simple command without their quotes and
// heredoc markers, then those of each unquoted `$(…)` or `<(…)` in it.
// (splitCommands has taken the substitutions out of double quotes.)
func commandWords(text string) []shellWords {
	lists, at, outer := []shellWords{{}}, 0, []int(nil)
	word, open, marker := "", false, false
	end := func() {
		if open && !marker {
			lists[at].words = append(lists[at].words, word)
		}
		word, marker = "", marker && !open // `<< EOF`: the marker is still to come
		open = false
	}
	for _, tok := range reShellToken.FindAllString(text, -1) {
		before, after, heredoc := strings.Cut(tok, "<<")
		switch {
		case strings.TrimSpace(tok) == "":
			end()
		case tok == "(":
			outer = append(outer, at)
			subst := strings.HasSuffix(word, "$") || strings.HasSuffix(word, "<")
			end()
			if subst {
				lists = append(lists, shellWords{})
				at = len(lists) - 1
			}
		case tok == ")":
			end()
			if n := len(outer); n > 0 {
				at, outer = outer[n-1], outer[:n-1]
			}
		case heredoc && !strings.ContainsAny(tok[:1], "'\"\\"):
			word, open = word+before, open || before != ""
			end()
			lists[at].fed, marker, open = true, true, strings.Trim(after, "<-") != ""
		default:
			word, open = word+unquote(tok), true
		}
	}
	end()
	return lists
}

// unquote returns the text that one piece of a shell line stands for.
func unquote(tok string) string {
	switch tok[0] {
	case '\'':
		return strings.Trim(tok, "'")
	case '"':
		return reUnquote.ReplaceAllString(strings.TrimSuffix(tok[1:], "\""), "$1")
	case '\\':
		return tok[1:]
	}
	return tok
}

// readsFiles reports whether the command reads files. A reader that is fed
// reads its input instead.
func readsFiles(words []string, fed bool) bool {
	words = skipLead(words)
	if len(words) == 0 {
		return false
	}
	args := words[1:]
	switch prog := path.Base(words[0]); {
	case prog == "xargs":
		// Its input holds the names of the files.
		return readsFiles(skipOptions(args, xargsValues), false)
	case prog == "git":
		args = skipOptions(args, gitValues)
		return !fed && len(args) > 0 && args[0] == "grep"
	case rePython.MatchString(prog):
		return pythonOpens(args)
	default:
		return !fed && slices.Contains(shellReaders, prog)
	}
}

// skipLead drops what stands before the program: keywords, assignments and
// wrappers with their options.
func skipLead(words []string) []string {
	for len(words) > 0 {
		prog := path.Base(words[0])
		values, wrapper := shellWrappers[prog]
		switch {
		case slices.Contains(shellKeywords, words[0]) || reAssignment.MatchString(words[0]):
			words = words[1:]
		case wrapper:
			words = skipOptions(words[1:], values)
			if prog == "timeout" && len(words) > 0 {
				words = words[1:] // the duration
			}
		default:
			return words
		}
	}
	return nil
}

// skipOptions drops the options at the start of args; values are those whose
// value is the next word, unless it is attached (`-n1`, `--signal=KILL`).
func skipOptions(args, values []string) []string {
	for len(args) > 0 && len(args[0]) > 1 && args[0][0] == '-' {
		opt := args[0]
		args = args[1:]
		if opt == "--" {
			break
		}
		if takesNext(opt, values) && len(args) > 0 {
			args = args[1:]
		}
	}
	return args
}

// takesNext reports whether the value of opt is the next word. In a group of
// short options (`-0n 1`) that is so when the last one is the first to take a
// value.
func takesNext(opt string, values []string) bool {
	if strings.HasPrefix(opt, "--") {
		return slices.Contains(values, opt)
	}
	for i := 1; i < len(opt); i++ {
		if slices.Contains(values, "-"+opt[i:i+1]) {
			return i == len(opt)-1
		}
	}
	return false
}

// pythonOpens reports whether the code of `python -c` opens a file to read it.
func pythonOpens(args []string) bool {
	for i, w := range args {
		if !strings.HasPrefix(w, "-") {
			return false
		}
		if !strings.HasPrefix(w, "--") && strings.HasSuffix(w, "c") && i+1 < len(args) {
			return slices.ContainsFunc(rePyOpen.FindAllStringSubmatch(args[i+1], -1), func(m []string) bool {
				return !rePyNoRead.MatchString(m[1])
			})
		}
	}
	return false
}
