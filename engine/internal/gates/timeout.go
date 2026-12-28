package gates

import (
	"errors"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/zbmowrey/strata/engine/internal/finding"
)

// A gate with timeout_blocks set does not pass when it ran out of time: a
// check that did not finish says nothing about what it did not reach.

func (g *Gate) validateTimeoutBlocks() []error {
	if g.TimeoutBlocks && (!g.IsBlocking() || g.Builtin != "") {
		return []error{errors.New("timeout_blocks needs a blocking gate with a cmd")}
	}
	return nil
}

// timeoutMessage says how a run ended; early is an end by Request.Deadline or HookLimit.
func (g *Gate) timeoutMessage(early bool) string {
	switch {
	case !early:
		return "gate timed out after " + g.Timeout
	case g.TimeoutBlocks:
		return "gate stopped early, before the Stop hook itself runs out of time"
	}
	return "scan stopped early, so that the findings already known are reported in time"
}

// cutShort reports a secret scan that reached a time limit which does not
// block. A timeout that blocks says itself what was not checked.
func (g *Gate) cutShort(fs []finding.Finding) bool {
	return g.Parser == ParserGitleaks && g.IsBlocking() && !g.TimeoutBlocks &&
		slices.ContainsFunc(fs, func(f finding.Finding) bool { return f.Rule == ruleTimeout })
}

// splitTimeouts takes the timeouts that block out of fs. A baseline must not
// absorb them.
func (g *Gate) splitTimeouts(fs []finding.Finding) (rest, timeouts []finding.Finding) {
	if !g.TimeoutBlocks {
		return fs, nil
	}
	rest = fs[:0:0]
	for _, f := range fs {
		if f.Rule == ruleTimeout {
			timeouts = append(timeouts, f)
		} else {
			rest = append(rest, f)
		}
	}
	return rest, timeouts
}

// explainTimeouts keeps one of each timeout that blocks and says in it what
// happened and how to go on.
func (g *Gate) explainTimeouts(req Request, files []string, fs []finding.Finding) []finding.Finding {
	fs, timeouts := g.splitTimeouts(fs)
	for _, f := range addNew(nil, timeouts) {
		f.Severity = finding.Error
		f.Message += ", so the check did not finish and what it did not reach is unchecked; this gate blocks on a timeout (timeout_blocks)"
		f.FixHint = g.timeoutHint(req, files)
		fs = append(fs, f)
	}
	return fs
}

// maxHintTargets is the longest list of files a hint spells out, in bytes.
const maxHintTargets = 600

// timeoutHint says how to repeat the check over files and how to run its tool
// by hand, without a time limit.
func (g *Gate) timeoutHint(req Request, files []string) string {
	again := "strata check "
	switch req.Stage {
	case StageCommit:
		again += "--staged"
	case StageCI:
		again += "--all"
	case StageStop:
		again += "--changed"
	default:
		again += "--changed --stage " + req.Stage
	}
	hint := "try again when the machine is less busy: `" + again + " --gate " + g.ID + "`. By hand, with no time limit: `" + g.manualCommand(req, files) + "`"
	switch {
	case g.Module != "":
		hint += " in each folder with a " + g.Module
	case g.Workdir != "":
		hint += " in " + g.Workdir
	default:
		hint += " in the repository's top folder"
	}
	if g.scansStaged(req) {
		hint += ", which reads the working tree and not what is staged"
	}
	return hint + " (this shows what the tool finds; only a check that finishes lifts the block)"
}

// manualCommand is the gate's command for a shell. A list of files that is
// too long, or differs by module, becomes a placeholder that no shell accepts:
// a tool given a name that does not exist may well report nothing.
func (g *Gate) manualCommand(req Request, files []string) string {
	targets := shellWords(g.Targets(files))
	if g.Module != "" && g.Scope != ScopeRepo || len(targets) > maxHintTargets || strings.ContainsFunc(targets, hidden) {
		targets = "(<the files to check>)"
	}
	var out []string
	for _, a := range g.command(req) {
		if a == "{targets}" {
			out = append(out, targets)
		} else {
			out = append(out, shellWords([]string{a}))
		}
	}
	return strings.Join(out, " ")
}

// hidden reports a character that a terminal does not show as it is: a control
// or format character, or a byte that is not UTF-8.
func hidden(r rune) bool { return r == unicode.ReplacementChar || !unicode.IsPrint(r) }

// plainWord needs no quotes. zsh replaces a word that starts with "=".
var plainWord = regexp.MustCompile(`^[A-Za-z0-9_@%+:,./-][A-Za-z0-9_@%+=:,./-]*$`)

// shellWords quotes words for a POSIX shell and joins them.
func shellWords(words []string) string {
	out := make([]string, len(words))
	for i, w := range words {
		if !plainWord.MatchString(w) {
			w = "'" + strings.ReplaceAll(w, "'", `'\''`) + "'"
		}
		out[i] = w
	}
	return strings.Join(out, " ")
}
