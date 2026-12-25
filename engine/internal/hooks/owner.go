package hooks

import (
	"bytes"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/pelletier/go-toml/v2"

	"github.com/zbmowrey/strata/engine/internal/config"
	"github.com/zbmowrey/strata/engine/internal/doc"
	"github.com/zbmowrey/strata/engine/internal/gates"
	"github.com/zbmowrey/strata/engine/internal/knowledge"
)

// configFile is the instance configuration, which holds the guard's switch.
const configFile = ".strata/config.toml"

// ownerGuard refuses, with [hooks] owner_guard on, an edit to a user-stated
// document and one that switches off a gate or this guard, unless the owner
// answered a question that names the file (docs/spec/08 §4.2). cur is nil
// for a new file. It returns a block message, or "".
func (h *handler) ownerGuard(rel string, cur []byte) string {
	if !h.inst.Config.Hooks.OwnerGuard {
		return ""
	}
	next, sure := applyEdit(cur, h.in.Edit())
	switch {
	case h.isQuestion(rel):
		if ownerAnswered(rel, cur) || ownerAnswered(rel, next) {
			return fmt.Sprintf("strata: %s: only the owner writes or changes an owner's answer — leave it, or raise a new question with `strata questions ask`", rel)
		}
	case rel == gates.File && cur != nil:
		if why := gatesOff(cur, next, sure); why != "" {
			return h.unlessAllowed(rel, "", why+", and gates are never weakened to pass — fix the cause")
		}
	case rel == configFile && cur != nil:
		if !sure || !guardOn(next) {
			return h.unlessAllowed(rel, "", "this edit switches off [hooks] owner_guard, or strata cannot tell that it does not")
		}
	default:
		if id, ok := h.userStated(rel, cur); ok {
			return h.unlessAllowed(rel, id, "it is trust: user-stated, the owner's own words")
		}
	}
	return ""
}

// unlessAllowed returns the block message, or "" when an answered question
// of the owner names the file by its path or id.
func (h *handler) unlessAllowed(rel, id, why string) string {
	_, ok, err := knowledge.New(h.inst, h.env.Now, h.tel).OwnerAllows(rel, id)
	if ok {
		return ""
	}
	if id == "" {
		id = rel
	}
	msg := fmt.Sprintf("strata: %s: %s. Only an answered question of the owner that names the file allows it: `strata questions ask \"<what to change and why>\" --blocking %s`, then tell the owner; they answer in their own terminal with `strata questions answer <id> --owner`", rel, why, id)
	if err != nil {
		msg += fmt.Sprintf(" (the questions could not be read: %v)", err)
	}
	return msg
}

// userStated reports a knowledge document with trust: user-stated, and its id.
func (h *handler) userStated(rel string, raw []byte) (string, bool) {
	if !h.isKnowledge(rel) || path.Ext(rel) != ".md" || raw == nil {
		return "", false
	}
	d, _ := doc.Parse(rel, raw)
	return d.Meta.String("id"), d.Meta.String("trust") == "user-stated"
}

func (h *handler) isQuestion(rel string) bool {
	return strings.HasPrefix(rel, h.inst.Config.Paths.Knowledge+"/_questions/")
}

// ownerAnswered reports a question file that claims an owner's answer.
func ownerAnswered(rel string, raw []byte) bool {
	d, _ := doc.Parse(rel, raw)
	return d.Meta.String(knowledge.KeyAnsweredBy) == knowledge.ByOwner || d.Meta.String(knowledge.KeyAllowsEdit) == "true"
}

// gatesOff says how an edit to gates.toml switches off a gate ("" if it
// does not). A file that is already broken may be repaired freely.
func gatesOff(cur, next []byte, sure bool) string {
	before, err := gates.Parse(cur)
	if err != nil {
		return ""
	}
	if !sure {
		return "strata cannot tell what this edit does to the gates (old_string not found as written)"
	}
	after, err := gates.Parse(next)
	if err != nil {
		return "this edit leaves a file strata cannot read, which switches off every gate"
	}
	if off := gates.SwitchedOff(before, after); len(off) > 0 {
		return "this edit " + strings.Join(off, ", ")
	}
	return ""
}

// guardOn reports whether config text keeps owner_guard on.
func guardOn(raw []byte) bool {
	c := config.Default()
	return toml.Unmarshal(raw, &c) == nil && c.Hooks.OwnerGuard
}

// applyEdit returns the file as the edit tool would leave it; ok is false
// when an old_string is not in the file as written.
func applyEdit(cur []byte, e EditInput) (next []byte, ok bool) {
	if e.isWrite() {
		return []byte(e.Content), true
	}
	next, ok = bytes.Clone(cur), true
	steps := e.Edits
	if len(steps) == 0 {
		steps = []EditStep{e.EditStep}
	}
	for _, s := range steps {
		if s.OldString == "" || !bytes.Contains(next, []byte(s.OldString)) {
			ok = false
			continue
		}
		n := 1
		if s.ReplaceAll {
			n = -1
		}
		next = bytes.Replace(next, []byte(s.OldString), []byte(s.NewString), n)
	}
	return next, ok
}

// bashGuard refuses, with [hooks] owner_guard on, a Bash command that
// visibly writes a file pre-edit would guard. It reads the command text
// (redirects, tee, sed -i, cp, mv, rm, …): a script that opens the file
// itself is not seen.
func (h *handler) bashGuard() string {
	if !h.inst.Config.Hooks.OwnerGuard {
		return ""
	}
	cmds := shellCommands(h.in.BashCommand())
	for _, c := range cmds {
		if answersAsOwner(c.words) {
			return "strata: only the owner runs `strata questions answer --owner`, in their own terminal — tell them the question id and stop there"
		}
	}
	for _, abs := range writeTargets(cmds, h.in.CWD) {
		rel, ok := h.rel(abs)
		if !ok {
			continue
		}
		if msg := h.bashWrite(abs, rel); msg != "" {
			return msg
		}
	}
	return ""
}

// bashWrite returns the block message for a Bash write to one file.
func (h *handler) bashWrite(abs, rel string) string {
	if fi, err := os.Stat(abs); err != nil || !fi.Mode().IsRegular() {
		if h.isQuestion(rel) && strings.Contains(h.in.BashCommand(), knowledge.KeyAnsweredBy) {
			return fmt.Sprintf("strata: %s: only the owner writes an owner's answer — raise the question with `strata questions ask`", rel)
		}
		return ""
	}
	cur, err := os.ReadFile(abs) //nolint:gosec // G304: a file the command names, inside the instance
	if err != nil {
		return ""
	}
	if msg := generatedMessage(rel, cur); msg != "" {
		return msg
	}
	if h.isQuestion(rel) {
		if ownerAnswered(rel, cur) || strings.Contains(h.in.BashCommand(), knowledge.KeyAnsweredBy) {
			return fmt.Sprintf("strata: %s: only the owner writes or changes an owner's answer — leave it, or raise a new question with `strata questions ask`", rel)
		}
		return ""
	}
	if rel == gates.File || rel == configFile {
		return h.unlessAllowed(rel, "", "strata cannot check a Bash write to this file for a gate switched off; make the change with the Edit tool")
	}
	if id, ok := h.userStated(rel, cur); ok {
		return h.unlessAllowed(rel, id, "it is trust: user-stated, the owner's own words")
	}
	return ""
}

// answersAsOwner reports `strata questions answer … --owner` in a command,
// behind any wrapper.
func answersAsOwner(words []string) bool {
	for i := 0; i+1 < len(words); i++ {
		if words[i] != "questions" || words[i+1] != "answer" {
			continue
		}
		for _, w := range words[i+2:] {
			if w == "--owner" || strings.HasPrefix(w, "--owner=") {
				return true
			}
		}
	}
	return false
}

// absFrom resolves a shell word to a path from dir.
func absFrom(dir, word string) string {
	if rest, ok := strings.CutPrefix(word, "~/"); ok {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, rest)
		}
	}
	if filepath.IsAbs(word) {
		return filepath.Clean(word)
	}
	return filepath.Join(dir, word)
}
