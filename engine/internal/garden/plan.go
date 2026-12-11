// Package garden is the deterministic phase of the gardener
// (docs/spec/07-gardener.md §2): mechanical fixes applied directly, and
// analyses that produce a plan of judgment tasks (.strata/garden/plan.json).
// It never calls a model and never reads knowledge/_private/.
package garden

import (
	"cmp"
	"encoding/json"
	"slices"
	"strings"

	"github.com/zbmowrey/strata/engine/internal/fsutil"
)

// PlanFile is where the plan is written.
const PlanFile = ".strata/garden/plan.json"

// Risk levels; Question means the task becomes a question for a human.
const (
	Low      = "low"
	Medium   = "medium"
	High     = "high"
	Question = "question"
)

// Task types in plan order (docs/spec/07-gardener.md §2).
const (
	FileInbox         = "file-inbox"
	MergeDuplicates   = "merge-duplicates"
	SplitOversize     = "split-oversize"
	FixOrphan         = "fix-orphan"
	ReverifyDrift     = "reverify-drift"
	ReverifyStale     = "reverify-stale"
	ReviewFlag        = "review-flag"
	InstanceCheck     = "instance-check"
	ArchiveCold       = "archive-cold"
	ArchiveExpired    = "archive-expired"
	ArchiveSuperseded = "archive-superseded"
	AgingDraft        = "aging-draft"
	AgingDeprecated   = "aging-deprecated"
	FillGap           = "fill-gap"
	DistillProject    = "distill-project"
	Promote           = "promote"
	Scriptify         = "scriptify"
	FixBrokenLink     = "fix-broken-link"
	ResolveConflict   = "resolve-conflict"
	ApplyAnswer       = "apply-answer"
	StaleProject      = "stale-project"
	DeprecatedScript  = "deprecated-script-removal"
	BenchGrow         = "bench-grow"
)

// TaskTypes lists every task type in plan order.
var TaskTypes = []string{
	FileInbox, MergeDuplicates, SplitOversize, FixOrphan, ReverifyDrift, ReverifyStale, ReviewFlag, InstanceCheck, ArchiveCold,
	ArchiveExpired, ArchiveSuperseded, AgingDraft, AgingDeprecated, FillGap, DistillProject,
	Promote, Scriptify, FixBrokenLink, ResolveConflict, ApplyAnswer, StaleProject, DeprecatedScript, BenchGrow,
}

// Task classes (docs/spec/14 §6): what kind of maintenance a task is. Lapses
// are write-time work a session left unfinished; their target is zero.
const (
	ClassRetirement     = "retirement"
	ClassValidation     = "validation"
	ClassReconciliation = "reconciliation"
	ClassPatterns       = "patterns"
	ClassHousekeeping   = "housekeeping"
	ClassLapse          = "lapse"
)

// Classes lists the classes in digest order.
var Classes = []string{ClassRetirement, ClassValidation, ClassReconciliation, ClassPatterns, ClassHousekeeping, ClassLapse}

// taskClass maps every task type to its class.
var taskClass = map[string]string{
	ArchiveExpired: ClassRetirement, ArchiveSuperseded: ClassRetirement, AgingDraft: ClassRetirement, AgingDeprecated: ClassRetirement,
	ReverifyDrift: ClassValidation, ReverifyStale: ClassValidation, ReviewFlag: ClassValidation, InstanceCheck: ClassValidation, ResolveConflict: ClassValidation, FixBrokenLink: ClassValidation,
	MergeDuplicates: ClassReconciliation, ApplyAnswer: ClassReconciliation,
	Promote: ClassPatterns, Scriptify: ClassPatterns, FillGap: ClassPatterns, BenchGrow: ClassPatterns, ArchiveCold: ClassPatterns,
	StaleProject: ClassHousekeeping, DeprecatedScript: ClassHousekeeping, DistillProject: ClassHousekeeping,
	FileInbox: ClassLapse, FixOrphan: ClassLapse, SplitOversize: ClassLapse,
}

// ClassOf returns a task type's class ("" for an unknown type).
func ClassOf(typ string) string { return taskClass[typ] }

// alwaysEscalate lists types that are questions whatever [garden] escalate
// says: aging drafts and deprecations need the owner's call (docs/spec/14 §6).
var alwaysEscalate = []string{AgingDraft, AgingDeprecated}

// Task is one unit of judgment work.
type Task struct {
	Evidence        map[string]any `json:"evidence"`
	ID              string         `json:"id"`
	Type            string         `json:"type"`
	Class           string         `json:"class"`
	Risk            string         `json:"risk"`
	SuggestedAction string         `json:"suggested_action"`
	Targets         []string       `json:"targets"`
	// Rank orders the tasks of one type, highest first (ties by id): the
	// duplicate signal and cosine, or a scriptify candidate's sessions × repeats.
	Rank     float64 `json:"rank,omitempty"`
	Escalate bool    `json:"escalate,omitempty"` // [garden] escalate lists this type
}

// Fix is one applied (or, with --plan, pending) mechanical fix.
type Fix struct {
	Kind  string   `json:"kind"`
	Note  string   `json:"note,omitempty"`
	Paths []string `json:"paths,omitempty"`
}

// Plan is the deterministic phase's output contract.
type Plan struct {
	Counts    map[string]int `json:"counts"`
	Classes   map[string]int `json:"classes"`   // tasks per class (docs/spec/14 §6)
	Generated string         `json:"generated"` // YYYY-MM-DD
	Fixes     []Fix          `json:"fixes"`
	Tasks     []Task         `json:"tasks"`
	Checks    []CheckResult  `json:"checks,omitempty"` // [[garden.checks]] outcomes (07 §2)
	Warnings  []string       `json:"warnings,omitempty"`
	V         int            `json:"v"`
	Applied   bool           `json:"applied"` // fixes were applied (false: reported only)
}

// newTask builds a task with a stable id: `<type>:<targets joined by +>`.
func newTask(typ, risk, action string, targets []string, evidence map[string]any) Task {
	if evidence == nil {
		evidence = map[string]any{}
	}
	return Task{ID: typ + ":" + strings.Join(targets, "+"), Type: typ, Class: ClassOf(typ), Risk: risk, SuggestedAction: action, Targets: targets, Evidence: evidence}
}

// withID qualifies a task id (several tasks of one type on one target).
func (t Task) withID(qualifier string) Task {
	t.ID += "#" + qualifier
	return t
}

// finish sorts tasks deterministically (type, then rank, then id), de-duplicates ids, applies the
// escalate list and fills counts.
func (p *Plan) finish(escalate []string) {
	order := map[string]int{}
	for i, t := range TaskTypes {
		order[t] = i
	}
	slices.SortStableFunc(p.Tasks, func(a, b Task) int {
		return cmp.Or(cmp.Compare(order[a.Type], order[b.Type]), cmp.Compare(b.Rank, a.Rank), cmp.Compare(a.ID, b.ID))
	})
	p.Tasks = slices.CompactFunc(p.Tasks, func(a, b Task) bool { return a.ID == b.ID })
	p.Counts, p.Classes = map[string]int{}, map[string]int{}
	for i := range p.Tasks {
		t := &p.Tasks[i]
		if slices.Contains(escalate, t.Type) || slices.Contains(alwaysEscalate, t.Type) {
			t.Escalate = true
			t.Risk = Question
		}
		t.Class = ClassOf(t.Type)
		p.Counts[t.Type]++
		p.Classes[t.Class]++
	}
	if p.Fixes == nil {
		p.Fixes = []Fix{}
	}
	if p.Tasks == nil {
		p.Tasks = []Task{}
	}
}

// write stores the plan as indented JSON.
func (p *Plan) write(path string) error {
	b, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return err //nolint:wrapcheck // marshal of a plain struct cannot fail in practice
	}
	return fsutil.WriteAtomic(path, append(b, '\n'), 0o644)
}
