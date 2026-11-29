package lint

import (
	"slices"

	"github.com/zbmowrey/strata/engine/internal/finding"
)

// Stages at which the write-time completeness rules run. They match the
// gate stages (docs/spec/06-gates.md §2); an empty Options.Stage runs none
// of the stage-aware rules (structural lint only, as before spec 14).
const (
	StageEdit   = "edit"
	StageStop   = "stop"
	StageCommit = "commit"
	StageCI     = "ci"
)

// Write-time completeness rules (docs/spec/14-write-time-knowledge.md §2).
const (
	RuleOrphan       = "link/orphan"
	RulePlaceholder  = "shard/placeholder"
	RuleUnfiled      = "inbox/unfiled"
	RuleHubsStale    = "hubs/stale"
	RuleDupCandidate = "dup/candidate"
	RuleTagNew       = "tag/new"
)

// severity is a rule's severity for own work and for other work at a stage.
type severity struct{ own, other string }

// stageSeverity is spec 14 §2's table. A stage missing from a rule's row
// means the rule does not run there. "Own" is the session's own work at
// stop, every staged file at commit (for inbox/unfiled: newly added inbox
// files), and nothing at ci, where every finding is legacy.
var stageSeverity = map[string]map[string]severity{
	RuleOrphan: {
		StageStop:   {finding.Error, finding.Warning},
		StageCommit: {finding.Error, finding.Error},
		StageCI:     {finding.Warning, finding.Warning},
	},
	RulePlaceholder: {
		StageEdit:   {finding.Warning, finding.Warning},
		StageStop:   {finding.Error, finding.Warning},
		StageCommit: {finding.Error, finding.Error},
		StageCI:     {finding.Error, finding.Error},
	},
	RuleUnfiled: {
		StageStop:   {finding.Error, finding.Warning},
		StageCommit: {finding.Error, finding.Warning},
		StageCI:     {finding.Warning, finding.Warning},
	},
	RuleDupCandidate: {
		StageStop:   {finding.Error, finding.Warning},
		StageCommit: {finding.Error, finding.Error},
		StageCI:     {finding.Warning, finding.Warning},
	},
	RuleTagNew: {
		StageStop:   {finding.Warning, finding.Warning},
		StageCommit: {finding.Warning, finding.Warning},
	},
	RuleHubsStale: {
		StageStop:   {finding.Warning, finding.Warning}, // the stop hook regenerates hubs first
		StageCommit: {finding.Error, finding.Error},
		StageCI:     {finding.Error, finding.Error},
	},
}

// IsWriteTime reports whether rule is one of the write-time completeness
// rules (docs/spec/14 §2).
func IsWriteTime(rule string) bool {
	_, ok := stageSeverity[rule]
	return ok
}

// StageSeverity returns a write-time rule's severity at stage for own or
// other work; ok is false when the rule does not run at that stage.
func StageSeverity(rule, stage string, own bool) (string, bool) {
	s, ok := stageSeverity[rule][stage]
	if !ok {
		return "", false
	}
	if own {
		return s.own, true
	}
	return s.other, true
}

// Scope tells the stage-aware rules whose work a run covers.
type Scope struct {
	// Session is the current Claude session id ("" when unknown). An inbox
	// item whose session: key equals it is this session's capture.
	Session string
	// Own lists the knowledge paths the session wrote, from its hook state
	// (.strata/session/). It is consulted only when OwnKnown is set;
	// otherwise every selected file counts as own work (the uncommitted
	// files fallback: the stop stage selects only changed files).
	Own      []string
	OwnKnown bool
	// Added lists files newly added in the commit (git status A). It is
	// consulted only when AddedKnown is set; otherwise every selected
	// inbox file counts as added.
	Added      []string
	AddedKnown bool
}

// own reports whether rel is the session's own work.
func (s Scope) own(rel string) bool { return !s.OwnKnown || slices.Contains(s.Own, rel) }

// added reports whether rel is newly added at the commit stage.
func (s Scope) added(rel string) bool { return !s.AddedKnown || slices.Contains(s.Added, rel) }

// ownAt reports whether rel counts as own work for rule at stage.
func (s Scope) ownAt(stage, rel string) bool {
	switch stage {
	case StageStop:
		return s.own(rel)
	case StageCommit:
		return true
	default:
		return false
	}
}
