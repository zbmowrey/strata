package cli

import (
	"bufio"
	"context"
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/zbmowrey/strata/engine/internal/config"
	"github.com/zbmowrey/strata/engine/internal/fail"
	"github.com/zbmowrey/strata/engine/internal/knowledge"
	"github.com/zbmowrey/strata/engine/internal/render"
	"github.com/zbmowrey/strata/engine/internal/search"
	"github.com/zbmowrey/strata/engine/internal/telemetry"
)

func init() {
	registerNew(newShardCmd)
	registerNew(newPlaybookCmd)
	register(newCaptureCmd)
	register(newMvCmd)
	register(newSupersedeCmd)
	register(newArchiveCmd)
	register(newHubsCmd)
	register(newQuestionsCmd)
}

// store opens the instance's knowledge store.
func (a *app) store() (*knowledge.Store, error) {
	inst, err := a.instance()
	if err != nil {
		return nil, err
	}
	return knowledge.New(inst, a.now, a.tel(inst)), nil
}

// printPaths prints one path per line (the mutating-command contract).
func (a *app) printPaths(paths ...string) error {
	for _, p := range paths {
		if err := a.printf("%s\n", p); err != nil {
			return err
		}
	}
	return nil
}

// printWithHubs regenerates the hubs the changed paths affect (docs/spec/14
// §5) and prints every changed path, hubs included, sorted.
func (a *app) printWithHubs(ctx context.Context, st *knowledge.Store, changed []string) error {
	written, err := st.RefreshHubs(ctx, changed)
	if err != nil {
		return err
	}
	all := append(slices.Clone(changed), written...)
	slices.Sort(all)
	return a.printPaths(slices.Compact(all)...)
}

func newShardCmd(a *app) *cobra.Command {
	var in knowledge.NewShardInput
	cmd := &cobra.Command{
		Use:   "shard <domain>/<topic>/<id>",
		Short: "Scaffold a shard from its type template (one idea per shard)",
		Long: `Scaffold a shard from its type template (status active, trust inferred).
Fill every <!-- fill: … --> marker and link the shard from a related one before you stop.
A likely duplicate (title Dice ≥ 0.8, an alias collision, body MinHash ≥ 0.6, or, with the
embedding model installed and indexed, embedding cosine ≥ [dupes] dense_threshold) is listed
on stderr and blocks the create: extend that shard instead, or pass --distinct-from <id>
after review (recorded as distinct_from), or --force. Below that threshold the nearest
shards at embedding cosine ≥ [dupes] dense_advisory are listed as "related:" to check;
they do not block.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			inst, err := a.instance()
			if err != nil {
				return err
			}
			dense := a.dupeDense(cmd.Context(), inst)
			defer dense.close()
			st := knowledge.New(inst, a.now, a.tel(inst)).WithDense(dense.store())
			in.Path = args[0]
			rel, cands, err := st.NewShard(in)
			a.reportCandidates(cands, err == nil)
			if err != nil {
				return err
			}
			// The hubs follow in the same call (docs/spec/14 §5); stdout stays
			// the scaffolded path alone (09 §3).
			if _, err := st.RefreshHubs(cmd.Context(), []string{rel}); err != nil {
				return err
			}
			return a.printPaths(rel)
		},
	}
	shardFlags(cmd, &in)
	cmd.Flags().StringVar(&in.Type, "type", "", "shard type (required): fact|gotcha|howto|decision|standard|reference|glossary|correction")
	_ = cmd.MarkFlagRequired("type")
	return cmd
}

// shardFlags registers the flags `new shard` and `file --new` share.
func shardFlags(cmd *cobra.Command, in *knowledge.NewShardInput) {
	f := cmd.Flags()
	f.StringVar(&in.Title, "title", "", "title (≤ 80 chars)")
	f.StringVar(&in.Summary, "summary", "", "one-line summary (≤ 160 chars)")
	f.StringSliceVar(&in.DistinctFrom, "distinct-from", nil, "a likely duplicate reviewed and found distinct (recorded as distinct_from; repeatable)")
	f.BoolVar(&in.Force, "force", false, "create despite likely duplicates")
}

// relatedHint follows the related shards a create lists.
const relatedHint = "check the related shards: if one already states this, merge it there (strata file <item> --into <id>, or edit that shard) and keep one copy"

// reportCandidates lists likely duplicates on stderr: the reason a create
// was blocked, or (created with --force) a warning. Related shards
// (`[dupes] dense_advisory`) follow with one hint; they never block.
func (a *app) reportCandidates(cands []knowledge.Candidate, created bool) {
	related := false
	for _, c := range cands {
		switch {
		case c.Related:
			related = true
			_, _ = fmt.Fprintf(a.io.Err, "strata: related: %s  %s\n", c.Describe(), render.OneLine(c.Title))
		case created:
			a.warnf("likely duplicate: %s", c.Describe())
		default:
			_, _ = fmt.Fprintf(a.io.Err, "strata: likely duplicate: %s\n", c.Describe())
		}
	}
	if related {
		_, _ = fmt.Fprintf(a.io.Err, "strata: %s\n", relatedHint)
	}
}

// addNearest adds the capture's nearest embedding neighbours to its related
// shards when the model and stored vectors are available (silently lexical
// otherwise): the cosine of each listed shard, then up to captureNearest
// closer shards the lexical query missed. Shards at or above the duplicate
// threshold come first.
func (a *app) addNearest(ctx context.Context, inst *config.Instance, text string, related []relatedShard) []relatedShard {
	dense := a.dupeDense(ctx, inst)
	if dense == nil {
		return related
	}
	defer dense.close()
	if dense.threshold <= 0 {
		return related // dense_threshold = 0 keeps capture's list lexical, as before dense_advisory
	}
	near := dense.nearest(text)
	listed := map[string]int{}
	for i, r := range related {
		listed[r.ID] = i
	}
	added := 0
	for _, n := range near {
		cos := math.Round(n.cosine*100) / 100
		if i, ok := listed[n.ID]; ok {
			related[i].Cosine, related[i].Duplicate = cos, n.cosine >= dense.threshold
			continue
		}
		if added < captureNearest && n.cosine >= captureNearestFloor {
			added++
			related = append(related, relatedShard{ID: n.ID, Type: n.Type, Title: n.Title, Path: n.Path, Cosine: cos, Duplicate: n.cosine >= dense.threshold})
		}
	}
	slices.SortStableFunc(related, func(x, y relatedShard) int { return boolRank(y.Duplicate) - boolRank(x.Duplicate) })
	return related
}

func boolRank(b bool) int {
	if b {
		return 1
	}
	return 0
}

func newPlaybookCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "playbook <name>",
		Short: "Scaffold a playbook (a Claude Code skill indexed as kind:playbook)",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			st, err := a.store()
			if err != nil {
				return err
			}
			rel, err := st.NewPlaybook(args[0])
			if err != nil {
				return err
			}
			return a.printPaths(rel)
		},
	}
}

func newCaptureCmd(a *app) *cobra.Command {
	var in knowledge.CaptureInput
	cmd := &cobra.Command{
		Use:   `capture "<text>"`,
		Short: "Capture something non-obvious into the inbox (searchable immediately)",
		Long: `Capture something non-obvious into the inbox (searchable immediately). Prints the item's
path, then up to three related shards (a merge target for ` + "`strata file --into`" + `) and the reminder
to file the item before the session stops.`,
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			format, err := a.formatOr("line", "line", fmtJSON)
			if err != nil {
				return err
			}
			st, err := a.store()
			if err != nil {
				return err
			}
			in.Text = strings.Join(args, " ")
			in.Session = sessionID()
			rel, err := st.Capture(in)
			if err != nil {
				return err
			}
			return a.printCapture(cmd.Context(), rel, in.Text, format)
		},
	}
	f := cmd.Flags()
	f.StringVar(&in.Type, "type", "fact", "fact|gotcha|howto|decision|standard|reference|glossary|correction")
	f.StringSliceVar(&in.Tags, "tags", nil, "comma-separated tags")
	f.StringVar(&in.Source, "source", "", "evidence as kind:ref (user, url, file, commit, session, script, doc)")
	f.StringVar(&in.Project, "project", "", "project slug (default _adhoc)")
	f.StringVar(&in.Shard, "shard", "", "with --type correction: the shard being corrected (increments occurrences)")
	return cmd
}

// relatedShard is one related shard in capture's output.
type relatedShard struct {
	ID     string  `json:"id"`                // local filing target for --into
	ShowID string  `json:"show_id,omitempty"` // qualified for show from the calling store
	Type   string  `json:"type,omitempty"`
	Title  string  `json:"title"`
	Path   string  `json:"path"`
	Score  float64 `json:"score"`
	// Cosine is the embedding similarity of the capture to the shard, when
	// the model and the shard's vector are available.
	Cosine float64 `json:"cosine,omitempty"`
	// Duplicate marks a shard at or above `[dupes] dense_threshold`: the
	// capture likely restates it (file it with --into).
	Duplicate bool `json:"duplicate,omitempty"`
}

// captureRelated is how many related shards capture prints from the lexical
// query; captureNearest is how many more it adds from the embedding
// neighbours, which must reach captureNearestFloor (the 99.5th percentile of
// shard-pair cosines measured on a 700-shard instance is about 0.75).
const (
	captureRelated      = 3
	captureNearest      = 2
	captureNearestFloor = 0.75
)

// printCapture prints the item path first (the mutating-command contract,
// which callers parse), then the related shards and the filing reminder
// (docs/spec/14 §3). A failed search only warns: capture must stay cheap.
func (a *app) printCapture(ctx context.Context, rel, text, format string) error {
	related := []relatedShard{}
	if inst, ix, err := a.openIndex(ctx); err != nil {
		a.warnf("related shards unavailable: %v", err)
	} else {
		hits, err := search.New(ix).Related(ctx, text, captureRelated, a.now())
		_ = ix.Close()
		if err != nil {
			a.warnf("related shards unavailable: %v", err)
		}
		for _, h := range hits {
			related = append(related, relatedShard{ID: h.ID, Type: h.Type, Title: h.Title, Path: h.Path, Score: h.Score})
		}
		related = a.addNearest(ctx, inst, text, related)
	}
	next := "strata file " + rel
	if a.g.targetModule != "" {
		next += " --module " + a.g.targetModule
		for i := range related {
			related[i].ShowID = a.g.targetModule + ":" + related[i].ID
		}
	}
	if format == fmtJSON {
		return render.JSON(a.io.Out, map[string]any{"v": 1, "path": rel, "related": related, "file": next})
	}
	if err := a.printPaths(rel); err != nil {
		return err
	}
	width := a.width()
	for _, r := range related {
		id := r.ShowID
		if id == "" {
			id = r.ID
		}
		line := "related: " + id + "  " + render.OneLine(r.Title)
		if r.Duplicate {
			line = fmt.Sprintf("related: %s  (likely duplicate, cosine %.2f)  %s", id, r.Cosine, render.OneLine(r.Title))
		}
		if err := a.printf("%s\n", render.Truncate(line, width)); err != nil {
			return err
		}
	}
	return a.printf("file before you stop: %s --into <id> | --new <domain>/<topic>/<id> | --defer \"<reason>\"\n", next)
}

// sessionID returns the current Claude session id from the environment.
func sessionID() string {
	for _, k := range telemetry.SessionEnv {
		if v := getenv(k); v != "" {
			return v
		}
	}
	return ""
}

func newMvCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "mv <old-id> <new-id>",
		Short: "Rename a shard id, rewriting every inbound link (old id becomes an alias)",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			st, err := a.store()
			if err != nil {
				return err
			}
			changed, err := st.Move(args[0], args[1])
			if err != nil {
				return err
			}
			return a.printWithHubs(cmd.Context(), st, changed)
		},
	}
}

func newSupersedeCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "supersede <old-id> <new-id>",
		Short: "Mark old as superseded by new (linked both ways)",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			st, err := a.store()
			if err != nil {
				return err
			}
			changed, err := st.Supersede(args[0], args[1])
			if err != nil {
				return err
			}
			return a.printWithHubs(cmd.Context(), st, changed)
		},
	}
}

func newArchiveCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "archive <id>…",
		Short: "Move shards to knowledge/_archive/ (ids and links keep working)",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			st, err := a.store()
			if err != nil {
				return err
			}
			moved, err := st.Archive(args)
			if err != nil {
				return err
			}
			return a.printWithHubs(cmd.Context(), st, moved)
		},
	}
}

func newHubsCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "hubs",
		Short: "Regenerate knowledge/_hubs/ (hand-written intros are preserved)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			st, err := a.store()
			if err != nil {
				return err
			}
			written, err := st.Hubs(cmd.Context())
			if err != nil {
				return err
			}
			return a.printPaths(written...)
		},
	}
}

func newQuestionsCmd(a *app) *cobra.Command {
	cmd := &cobra.Command{Use: "questions", Short: "Escalations awaiting a human answer"}
	cmd.AddCommand(questionsListCmd(a), questionsShowCmd(a), questionsAskCmd(a), questionsAnswerCmd(a), questionsApplyCmd(a))
	return cmd
}

func questionsListCmd(a *app) *cobra.Command {
	var all bool
	list := &cobra.Command{
		Use: cmdList, Short: "List open questions", Args: cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			format, err := a.formatOr("line", "line", fmtJSON)
			if err != nil {
				return err
			}
			st, err := a.store()
			if err != nil {
				return err
			}
			qs, err := st.Questions(all)
			if err != nil {
				return err
			}
			if format == fmtJSON {
				return render.JSON(a.io.Out, map[string]any{"v": 1, "questions": nonNil(qs)})
			}
			for _, q := range qs {
				line := fmt.Sprintf("%s  %-8s  %s", q.ID, q.Status, render.OneLine(q.Question))
				if err := a.printf("%s\n", render.Truncate(line, a.width())); err != nil {
					return err
				}
			}
			return nil
		},
	}
	list.Flags().BoolVar(&all, "all", false, "include answered and withdrawn questions")
	return list
}

func questionsShowCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use: "show <id>", Short: "Print a question", Args: cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			st, err := a.store()
			if err != nil {
				return err
			}
			text, err := st.ShowQuestion(args[0])
			if err != nil {
				return err
			}
			return a.printf("%s", text)
		},
	}
}

func questionsAskCmd(a *app) *cobra.Command {
	var blocking, options []string
	ask := &cobra.Command{
		Use: `ask "<question>"`, Short: "Raise a question for the human", Args: cobra.MinimumNArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			st, err := a.store()
			if err != nil {
				return err
			}
			rel, err := st.Ask(strings.Join(args, " "), blocking, options, "claude")
			if err != nil {
				return err
			}
			return a.printPaths(rel)
		},
	}
	ask.Flags().StringSliceVar(&blocking, "blocking", nil, "ids waiting on the answer")
	ask.Flags().StringArrayVar(&options, "option", nil, "a choice for the human, listed under ## Options (repeat for each)")
	return ask
}

func questionsAnswerCmd(a *app) *cobra.Command {
	var owner bool
	answer := &cobra.Command{
		Use: "answer <id>", Short: "Mark a question answered (after writing under ## Answer)", Args: cobra.ExactArgs(1),
		Long: `Mark a question answered once its ## Answer section has text.

With --owner, the owner types the answer here instead, in their own terminal, and says whether agents
may change the files the question names under blocking until it is applied. Only such an answer lets an
edit past [hooks] owner_guard. It is refused without a terminal and inside a coding agent's session.`,
		RunE: func(_ *cobra.Command, args []string) error {
			st, err := a.store()
			if err != nil {
				return err
			}
			var rel string
			if owner {
				rel, err = a.answerAsOwner(st, args[0])
			} else {
				rel, err = st.Answer(args[0])
			}
			if err != nil {
				return err
			}
			return a.printPaths(rel)
		},
	}
	answer.Flags().BoolVar(&owner, "owner", false, "type the answer yourself, at a terminal (the owner only)")
	return answer
}

// answerAsOwner shows the question and reads the owner's answer and leave
// from the terminal.
func (a *app) answerAsOwner(st *knowledge.Store, id string) (string, error) {
	const hint = "the owner runs this in a terminal of their own, outside any agent session"
	if k := knowledge.AgentSession(); k != "" {
		return "", fail.New(fail.Usage, hint, "an agent cannot answer for the owner (%s is set)", k)
	}
	if !a.io.InTTY || !a.io.OutTTY {
		return "", fail.New(fail.Usage, hint, "--owner needs a terminal")
	}
	text, err := st.ShowQuestion(id)
	if err != nil {
		return "", err
	}
	in := bufio.NewReader(a.io.In)
	ask := func(prompt string) (string, error) {
		_, _ = fmt.Fprint(a.io.Err, prompt)
		l, err := in.ReadString('\n')
		if err != nil {
			return "", fail.Wrap(fail.Usage, "answer both prompts; nothing was saved", err)
		}
		return strings.TrimSpace(l), nil
	}
	answer, err := ask(text + "\nYour answer, on one line: ")
	if err != nil {
		return "", err
	}
	leave, err := ask("May agents change the files listed under blocking, until this question is applied? Type yes or no: ")
	if err != nil {
		return "", err
	}
	return st.AnswerAsOwner(id, answer, strings.EqualFold(leave, "yes"))
}

func questionsApplyCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use: "apply <id>", Short: "Mark an answered question applied (gardener apply-answer done)", Args: cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			st, err := a.store()
			if err != nil {
				return err
			}
			rel, err := st.Apply(args[0])
			if err != nil {
				return err
			}
			return a.printPaths(rel)
		},
	}
}
