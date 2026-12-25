package bench

import (
	"bufio"
	"bytes"
	"encoding/json"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// Call is one tool use in a session (main loop or subagent).
type Call struct {
	Input map[string]any
	Name  string
	Sub   bool // issued by a subagent
}

// Trace is what a headless session did, parsed from stream-json.
type Trace struct {
	Model   string
	Answer  string
	Result  string // result subtype (success, error_max_turns, …)
	Calls   []Call
	CostUSD float64
	Turns   int
	IsError bool
}

type streamEvent struct {
	Type    string  `json:"type"`
	Subtype string  `json:"subtype"`
	Model   string  `json:"model"`
	Result  string  `json:"result"`
	Parent  *string `json:"parent_tool_use_id"`
	Message struct {
		Model   string `json:"model"`
		Content []struct {
			Input map[string]any `json:"input"`
			Type  string         `json:"type"`
			Name  string         `json:"name"`
			Text  string         `json:"text"`
		} `json:"content"`
	} `json:"message"`
	Cost    float64 `json:"total_cost_usd"`
	Turns   int     `json:"num_turns"`
	IsError bool    `json:"is_error"`
}

// ParseTrace decodes a stream-json transcript; malformed lines are skipped.
func ParseTrace(raw []byte) *Trace {
	t := &Trace{}
	sc := bufio.NewScanner(bytes.NewReader(raw))
	sc.Buffer(make([]byte, 64<<10), 16<<20)
	lastText := ""
	for sc.Scan() {
		var ev streamEvent
		if json.Unmarshal(sc.Bytes(), &ev) != nil {
			continue
		}
		switch ev.Type {
		case "system":
			if ev.Subtype == "init" && ev.Model != "" {
				t.Model = ev.Model
			}
		case "assistant":
			if text := t.addAssistant(&ev); text != "" {
				lastText = text
			}
		case "result":
			t.Answer, t.Result, t.CostUSD, t.Turns, t.IsError = ev.Result, ev.Subtype, ev.Cost, ev.Turns, ev.IsError
		}
	}
	if t.Answer == "" {
		t.Answer = lastText
	}
	return t
}

// addAssistant records an assistant message's tool calls and returns its
// last main-loop text.
func (t *Trace) addAssistant(ev *streamEvent) string {
	sub := ev.Parent != nil && *ev.Parent != ""
	if t.Model == "" && ev.Message.Model != "" && !sub {
		t.Model = ev.Message.Model
	}
	text := ""
	for _, c := range ev.Message.Content {
		switch {
		case c.Type == "tool_use":
			t.Calls = append(t.Calls, Call{Name: c.Name, Input: c.Input, Sub: sub})
		case c.Type == "text" && !sub:
			text = c.Text
		}
	}
	return text
}

// toolPattern is `Name` or `Name(arg glob)`.
type toolPattern struct {
	arg  *regexp.Regexp
	name string
}

func parsePattern(p string) toolPattern {
	name, arg, ok := strings.Cut(p, "(")
	tp := toolPattern{name: strings.TrimSpace(name)}
	if ok {
		tp.arg = globRegexp(strings.TrimSuffix(arg, ")"))
	}
	return tp
}

// globRegexp turns a `*`/`?` glob into an anchored regular expression.
func globRegexp(g string) *regexp.Regexp {
	var b strings.Builder
	b.WriteString("(?s)^")
	for _, r := range g {
		switch r {
		case '*':
			b.WriteString(".*")
		case '?':
			b.WriteString(".")
		default:
			b.WriteString(regexp.QuoteMeta(string(r)))
		}
	}
	b.WriteString("$")
	return regexp.MustCompile(b.String())
}

// nameMatches compares tool names; a plugin model tool (`strata_search`)
// also matches its MCP name (`mcp__strata__strata_search`).
func nameMatches(want, got string) bool {
	return want == got || (strings.HasPrefix(want, "strata_") && strings.HasSuffix(got, "__"+want))
}

func (tp toolPattern) matches(c Call) bool { return tp.index(c) >= 0 }

// index returns which of the call's arguments (for Bash, which simple
// command) the pattern matches first, or -1.
func (tp toolPattern) index(c Call) int {
	if tp.name == shellRead {
		if c.Name != "Bash" {
			return -1
		}
		return slices.IndexFunc(bashCommands(c), shellCmd.reads)
	}
	if !nameMatches(tp.name, c.Name) {
		return -1
	}
	if tp.arg == nil {
		return 0
	}
	return slices.IndexFunc(callArgs(c), tp.arg.MatchString)
}

// shellRead is the pattern for a shell command that reads files as Read, Grep
// and Glob do. A command fed by a pipe (`strata show x | head`) is no read.
const shellRead = "ShellRead"

// shellReaders matches a program that reads files, with its path if it has one.
const shellReaders = `(?:[^\s()]*/)?(?:cat|bat|head|tail|less|more|nl|sed|awk|grep|egrep|fgrep|rg|ag|find|fd|tree|git\s+(?:-C\s+\S+\s+|-\S+\s+)*grep)(?:\s|$)`

var (
	reShellReader = regexp.MustCompile(`^` + shellReaders)
	reSubstReader = regexp.MustCompile(`\$\(\s*` + shellReaders)
	// reQuoted is what reSubstReader must not look at: splitCommands takes the
	// substitutions out of double quotes, and the rest is plain text.
	reQuoted = regexp.MustCompile(`(?s)\\.|'[^']*'|"(?:\\.|[^"\\])*"`)
	// reShellLead is what may stand before the program: a group or loop
	// keyword, an assignment, or a wrapper.
	reShellLead = regexp.MustCompile(`^(?:[({\s]+|(?:!|do|then|else|if|elif|while|until|time|command|sudo|env)\s+|timeout\s+(?:-\S+\s+)*\S+\s+|[A-Za-z_]\w*=(?:"[^"]*"|'[^']*'|\S*)\s+)+`)
	reXargs     = regexp.MustCompile(`^xargs\s+(?:-\S+\s+(?:\d+\s+|\{\}\s+)?)*`)
)

// shellCmd is one simple command of a shell line; piped means its input is
// the output of the command before it.
type shellCmd struct {
	text  string
	piped bool
}

func (c shellCmd) reads() bool {
	if strings.Contains(c.text, "<<") {
		return false // a heredoc is input written in the line itself
	}
	text := reShellLead.ReplaceAllString(c.text, "")
	if arg := reXargs.ReplaceAllString(text, ""); arg != text {
		return reShellReader.MatchString(arg)
	}
	return !c.piped && reShellReader.MatchString(text) || reSubstReader.MatchString(reQuoted.ReplaceAllString(c.text, ""))
}

// reShellToken matches one piece of a shell line: an escaped character, a
// quoted string (an unclosed one runs to the end; a substitution in double
// quotes may hold quotes of its own), a comment, a word, or a
// single operator or space.
var reShellToken = regexp.MustCompile(`(?s)\\.|'[^']*'?|"(?:\\.|\$\((?:[^()]|\([^()]*\))*\)|[^"\\])*"?|#[^\n]*|[^\s;&|()'"\\]+|&&|\|\||.`)

// splitCommands splits a shell line into its simple commands at `&&`, `||`,
// `;`, `|` and newlines, as the shell does: an operator that is quoted,
// escaped, in a comment or in a heredoc body does not split. The commands of a
// substitution in double quotes come before the command that holds it, as
// they run.
func splitCommands(line string) []shellCmd {
	var out []shellCmd
	var b strings.Builder
	piped := false
	line = dropHeredocs(line)
	for _, tok := range reShellToken.FindAllString(line, -1) {
		switch {
		case tok == "\n" && piped && strings.TrimSpace(b.String()) == "":
			// the pipe goes on in the next line
		case tok == "&&" || tok == "||" || tok == ";" || tok == "|" || tok == "\n":
			out = append(out, shellCmd{b.String(), piped})
			b.Reset()
			piped = tok == "|"
		case tok[0] != '#':
			b.WriteString(tok)
			if _, sub, ok := strings.Cut(strings.ReplaceAll(tok, `\$(`, ""), "$("); ok && tok[0] == '"' {
				if end := strings.LastIndexByte(sub, ')'); end >= 0 {
					out = append(out, splitCommands(sub[:end])...)
				}
			}
		}
	}
	return append(out, shellCmd{b.String(), piped})
}

// bashCommands returns the non-empty simple commands of a Bash call, a path to
// the strata binary normalized to `strata`.
func bashCommands(c Call) []shellCmd {
	line, _ := c.Input["command"].(string)
	var out []shellCmd
	for _, cmd := range splitCommands(line) {
		cmd.text = strings.TrimSpace(cmd.text)
		if f := strings.Fields(cmd.text); len(f) > 0 && filepath.Base(f[0]) == "strata" {
			cmd.text = "strata" + strings.TrimPrefix(cmd.text, f[0])
		}
		if cmd.text != "" {
			out = append(out, cmd)
		}
	}
	return out
}

var reHeredoc = regexp.MustCompile(`<<-?[ \t]*['"]?([A-Za-z_]\w*)['"]?[^\n]*\n`)

// dropHeredocs removes heredoc bodies with their closing line: they are data,
// and a quote in one would hide the commands after it. A `<<` with no closing
// line is kept as it is.
func dropHeredocs(line string) string {
	var b strings.Builder
	for m := reHeredoc.FindStringSubmatchIndex(line); m != nil; m = reHeredoc.FindStringSubmatchIndex(line) {
		end := regexp.MustCompile(`(?m)^\t*` + line[m[2]:m[3]] + `$\n?`).FindStringIndex(line[m[1]:])
		b.WriteString(line[:m[1]])
		line = line[m[1]:]
		if end != nil {
			line = line[end[1]:]
		}
	}
	return b.String() + line
}

// callArgs returns the strings a pattern's argument glob is matched
// against: each simple command of a Bash line (a path to the strata binary
// normalized to `strata`), else the tool's primary input.
func callArgs(c Call) []string {
	str := func(k string) string { s, _ := c.Input[k].(string); return s }
	switch c.Name {
	case "Bash":
		cmds := bashCommands(c)
		out := make([]string, 0, len(cmds))
		for _, cmd := range cmds {
			out = append(out, cmd.text)
		}
		return out
	case "Read", "Write", "Edit", "MultiEdit":
		return []string{str("file_path")}
	case "NotebookEdit":
		return []string{str("notebook_path")}
	case "Grep", "Glob":
		return []string{str("pattern")}
	}
	if q := str("query"); q != "" {
		return []string{q}
	}
	b, _ := json.Marshal(c.Input)
	return []string{string(b)}
}

// count returns how many calls match any of the patterns, and the index of
// the first one (-1 when none).
func (t *Trace) count(patterns []string) (n, first int) {
	ps := make([]toolPattern, 0, len(patterns))
	for _, p := range patterns {
		ps = append(ps, parsePattern(p))
	}
	first = -1
	for i, c := range t.Calls {
		for _, p := range ps {
			if p.matches(c) {
				n++
				if first < 0 {
					first = i
				}
				break
			}
		}
	}
	return n, first
}

// cameBefore reports whether call i matches one of a in an earlier simple
// command than any of b: one shell line can both read a file and search.
func (t *Trace) cameBefore(i int, a, b []string) bool {
	first := func(patterns []string) int {
		at := -1
		for _, p := range patterns {
			if n := parsePattern(p).index(t.Calls[i]); n >= 0 && (at < 0 || n < at) {
				at = n
			}
		}
		return at
	}
	x, y := first(a), first(b)
	return x >= 0 && (y < 0 || x < y)
}

// countAnywhere counts the calls that match a pattern that must not occur. For
// Bash it also looks at the whole command text, heredoc bodies included.
func (t *Trace) countAnywhere(pattern string) int {
	p, n := parsePattern(pattern), 0
	for _, c := range t.Calls {
		raw, _ := c.Input["command"].(string)
		if p.matches(c) || (c.Name == "Bash" && nameMatches(p.name, c.Name) && p.arg != nil && p.arg.MatchString(raw)) {
			n++
		}
	}
	return n
}
