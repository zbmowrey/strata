package hooks

import (
	"fmt"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/zeebo/xxh3"
)

var (
	reQuoted = regexp.MustCompile(`"(?:[^"\\]|\\.)*"|'[^']*'`)
	reNumber = regexp.MustCompile(`\b\d+(?:\.\d+)*\b`)
	rePath   = regexp.MustCompile(`(?:~|\.{1,2})?(?:/[^\s/'"|;&<>()]+)+/?|\b[^\s/'"|;&<>()]+(?:/[^\s/'"|;&<>()]+)+/?`)
	reSpace  = regexp.MustCompile(`\s+`)
	reAssign = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*=`)
	reStrata = regexp.MustCompile(`(?:^|[\s;&|(])(?:\S*/)?strata\s+(capture|file|search|run|project\s+(?:log|handoff)|correct|supersede|new|mv|archive)\b`)
)

// NormalizeCommand replaces quoted strings, paths and numbers with
// placeholders so repeated commands hash alike (docs/spec/01 §8).
func NormalizeCommand(cmd string) string {
	s := reQuoted.ReplaceAllString(cmd, "S")
	s = rePath.ReplaceAllString(s, "P")
	s = reNumber.ReplaceAllString(s, "N")
	return strings.TrimSpace(reSpace.ReplaceAllString(s, " "))
}

// CommandHash is the 16-hex-digit hash of the normalized command.
func CommandHash(cmd string) string {
	return fmt.Sprintf("%016x", xxh3.HashString(NormalizeCommand(cmd)))
}

// FirstToken returns the program name: the first word after environment
// assignments, without its directory.
func FirstToken(cmd string) string {
	for _, f := range strings.Fields(cmd) {
		if reAssign.MatchString(f) {
			continue
		}
		return filepath.Base(strings.Trim(f, `"'(`))
	}
	return ""
}

// writesKnowledge are the strata subcommands whose stdout lists the
// knowledge files they wrote (the mutating-command contract, 09 §2).
var writesKnowledge = []string{"new", "capture", "file", "mv", "supersede", "archive"}

// postBash records a `bash` telemetry event and Strata usage counts, adds
// the knowledge files strata commands wrote to the own-work set, and claims
// the files the command changed (the pre-bash snapshot's delta).
func (h *handler) postBash() (outcome, error) {
	cmd := h.in.BashCommand()
	if cmd == "" {
		return outcome{label: "empty"}, nil
	}
	_ = h.tel.Emit("bash", map[string]any{"first_token": FirstToken(cmd), "normalized_hash": CommandHash(cmd), "length": len(cmd)})
	changed := h.bashChanges()
	uses := reStrata.FindAllStringSubmatch(cmd, -1)
	if len(uses) == 0 && len(changed) == 0 {
		return outcome{label: "ok"}, nil
	}
	wrote := false
	err := update(h.inst.Root, h.in.SessionID, func(s *State) {
		for rel, fp := range changed {
			s.claim(rel, fp, ViaBash)
		}
		for _, u := range uses {
			sub := strings.Fields(u[1])[0]
			wrote = wrote || slices.Contains(writesKnowledge, sub)
			switch sub {
			case "search":
				s.StrataSearch++
			case "run":
				s.StrataRun++
			case "mv", "archive":
			case "correct", "supersede":
				s.Corrections = true
				s.Captured = true
			default: // capture, file, new, project log|handoff
				s.Captured = true
			}
		}
		if wrote {
			s.markKnowledge(h.printedKnowledge()...)
		}
	})
	return outcome{label: "ok"}, err
}

// printedKnowledge returns the own-work paths a strata command printed: one
// instance-relative knowledge markdown path per stdout line.
func (h *handler) printedKnowledge() []string {
	var out []string
	for _, l := range strings.Split(h.in.BashStdout(), "\n") {
		l = strings.TrimSpace(l)
		if l != "" && !strings.ContainsAny(l, " \t") && path.Clean(l) == l && h.ownPath(l) {
			out = append(out, l)
		}
	}
	return out
}
