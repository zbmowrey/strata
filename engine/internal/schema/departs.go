package schema

import (
	"sort"
	"strings"

	"github.com/zbmowrey/strata/engine/internal/doc"
	"github.com/zbmowrey/strata/engine/internal/finding"
)

// KeyDepartsFrom maps the general shards a specific shard deliberately
// breaks to why and what (docs/spec/02-knowledge.md §2.4). Only the specific
// shard records it; the inverse is derived at index time (D-007).
const KeyDepartsFrom = "departs_from"

// MaxDepartureWhat is the longest a departure's `what` may be, in characters.
const MaxDepartureWhat = 120

// Departure rule ids (all errors).
const (
	RuleDepartsShape  = "departs/shape"
	RuleDepartsTarget = "departs/unknown-target"
	RuleDepartsReason = "departs/reason"
	RuleDepartsWhat   = "departs/what"
	RuleDepartsSelf   = "departs/self"
)

// departsHint is the shape of one departs_from entry.
const departsHint = "departs_from: { <id>: { reason: <reason>, what: \"<the part of <id> that does not hold>\" } }"

// Departure is one departs_from entry: this shard breaks Target on purpose.
type Departure struct {
	Target string
	Reason string
	What   string
}

// Departures returns the departs_from entries whose value is a mapping,
// sorted by target. Their reason and what may still be invalid; lint says so.
func Departures(meta *doc.Meta) []Departure {
	v, _ := meta.Get(KeyDepartsFrom)
	m, _ := v.(map[string]any)
	out := make([]Departure, 0, len(m))
	for target, raw := range m {
		val, ok := raw.(map[string]any)
		if !ok || target == "" {
			continue
		}
		out = append(out, Departure{Target: target, Reason: doc.Scalar(val["reason"]), What: doc.Scalar(val["what"])})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Target < out[j].Target })
	return out
}

// checkDepartures validates the shape and values of departs_from. Whether
// each target exists is a corpus-level check (lint's id table).
func checkDepartures(c *checker, id string, reasons []string) {
	v, ok := c.meta.Get(KeyDepartsFrom)
	if !ok || v == nil {
		return
	}
	m, isMap := v.(map[string]any)
	if !isMap {
		c.at(finding.Error, RuleDepartsShape, KeyDepartsFrom, departsHint, "departs_from must be a mapping of shard id to { reason, what }")
		return
	}
	targets := make([]string, 0, len(m))
	for t := range m {
		targets = append(targets, t)
	}
	sort.Strings(targets)
	for _, t := range targets {
		checkDeparture(c, id, t, m[t], reasons)
	}
}

func checkDeparture(c *checker, id, target string, raw any, reasons []string) {
	val, isMap := raw.(map[string]any)
	if !isMap {
		c.at(finding.Error, RuleDepartsShape, KeyDepartsFrom, departsHint, "departs_from.%s must be a mapping { reason, what }", target)
		return
	}
	for _, k := range sortedKeys(val) {
		if k != "reason" && k != "what" {
			c.at(finding.Error, RuleDepartsShape, KeyDepartsFrom, "keep only reason and what", "departs_from.%s: unknown key %q", target, k)
		}
	}
	if target == id {
		c.at(finding.Error, RuleDepartsSelf, KeyDepartsFrom, "remove the entry; a shard cannot break itself", "departs_from names the shard itself")
	}
	reason, okR := scalarValue(val["reason"])
	what, okW := scalarValue(val["what"])
	if !okR || !okW {
		c.at(finding.Error, RuleDepartsShape, KeyDepartsFrom, departsHint, "departs_from.%s: reason and what must be plain text", target)
		return
	}
	checkReason(c, target, reason, reasons)
	checkWhat(c, target, what)
}

func checkReason(c *checker, target, reason string, reasons []string) {
	switch {
	case strings.TrimSpace(reason) == "":
		c.at(finding.Error, RuleDepartsReason, KeyDepartsFrom, reasonHint(reasons), "departs_from.%s: reason is missing", target)
	case len(reasons) > 0 && !contains(reasons, reason):
		c.at(finding.Error, RuleDepartsReason, KeyDepartsFrom, reasonHint(reasons), "departs_from.%s: reason %q is not in [knowledge] departure_reasons", target, reason)
	}
}

func reasonHint(reasons []string) string {
	if len(reasons) == 0 {
		return "say why in a word, e.g. reason: contract"
	}
	return "one of: " + strings.Join(reasons, ", ")
}

func checkWhat(c *checker, target, what string) {
	const hint = "one clause naming the part of the target that does not hold"
	switch n := len([]rune(what)); {
	case strings.TrimSpace(what) == "":
		c.at(finding.Error, RuleDepartsWhat, KeyDepartsFrom, hint, "departs_from.%s: what is missing", target)
	case n > MaxDepartureWhat:
		c.at(finding.Error, RuleDepartsWhat, KeyDepartsFrom, hint, "departs_from.%s: what has %d chars > %d", target, n, MaxDepartureWhat)
	case strings.Contains(what, "\n"):
		c.at(finding.Error, RuleDepartsWhat, KeyDepartsFrom, hint, "departs_from.%s: what must be one line", target)
	}
}

// scalarValue returns v as text; false for a list or mapping.
func scalarValue(v any) (string, bool) {
	switch v.(type) {
	case []any, map[string]any:
		return "", false
	}
	return doc.Scalar(v), true
}

func sortedKeys(m map[string]any) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
