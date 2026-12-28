package gates

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/zbmowrey/strata/engine/internal/config"
	"github.com/zbmowrey/strata/engine/internal/finding"
	"github.com/zbmowrey/strata/engine/internal/lint"
	"github.com/zbmowrey/strata/engine/internal/telemetry"
)

// Gate run statuses.
const (
	StatusPass    = "pass"
	StatusFail    = "fail"
	StatusError   = "error"
	StatusSkipped = "skipped"
	StatusCached  = "cached"
	StatusMissing = "missing"
	StatusTimeout = "timeout"
	StatusFixed   = "fixed"
)

// Runner executes gates for one instance.
type Runner struct {
	Inst    *config.Instance
	Cfg     *Config
	Tel     *telemetry.Writer
	Now     func() time.Time
	Ratchet bool // shrink baselines when baselined findings disappear
	NoCache bool

	scanLock string    // overrides userScanLock, so that tests wait for no real scan
	tmp      string    // overrides os.TempDir for the staged copies, for tests
	tree     treeCache // per-Run snapshot of the working tree (tree.go)
}

// Request selects what to run.
type Request struct {
	Stage string
	Files []string   // repo-relative slash paths
	Gates []string   // optional gate-id filter
	Scope lint.Scope // whose work strata-lint's write-time rules cover
	Fix   bool       // run fix-mode gates' cmd (else their check_cmd, if any)

	// Deadline, when set, ends a secrets scan that has a known finding to
	// report: one that blocks and is not in a file of NotYours (file → session).
	Deadline time.Time
	NotYours map[string]string
	// HookLimit, when set, ends every gate whose timeout blocks, before the
	// hook that runs it is killed.
	HookLimit time.Time
}

// GateResult is one gate's outcome.
type GateResult struct {
	ID        string            `json:"id"`
	Status    string            `json:"status"`
	Findings  []finding.Finding `json:"findings"`
	Files     int               `json:"files"`
	Baselined int               `json:"baselined"`
	MS        int64             `json:"ms"`
	Blocking  int               `json:"blocking"`
	// ToolFailed is set when a tool was killed or a baseline could not be used,
	// which the status may not show. It only affects the human summary.
	ToolFailed bool `json:"-"`
	// cutScan is set when a secret scan reached a time limit that does not
	// block, which the blocking findings alone would not show.
	cutScan bool
}

// Report is the outcome of a stage run.
type Report struct {
	Stage     string            `json:"stage"`
	Gates     []GateResult      `json:"gates"`
	Blocking  []finding.Finding `json:"blocking"`
	Advisory  []finding.Finding `json:"advisory"`
	Baselined int               `json:"baselined"`
}

// Blocked reports whether any finding blocks.
func (r *Report) Blocked() bool { return len(r.Blocking) > 0 }

// Run executes the stage: fix-mode gates first (sequentially, they modify
// files), then check-mode gates in parallel bounded by CPU count. Results
// are collated deterministically by gate id.
func (r *Runner) Run(ctx context.Context, req Request) (*Report, error) {
	if !slices.Contains(Stages, req.Stage) {
		return nil, fmt.Errorf("unknown stage %q", req.Stage)
	}
	var fixes, checks []*Gate
	for i := range r.Cfg.Gates {
		g := &r.Cfg.Gates[i]
		if g.Disabled || !g.InStage(req.Stage) || (len(req.Gates) > 0 && !slices.Contains(req.Gates, g.ID)) {
			continue
		}
		if g.Mode == ModeFix {
			fixes = append(fixes, g)
		} else {
			checks = append(checks, g)
		}
	}
	slices.SortFunc(fixes, func(a, b *Gate) int { return cmp.Compare(a.ID, b.ID) })
	results := make([]GateResult, 0, len(fixes)+len(checks))
	r.tree.reset()
	for _, g := range fixes {
		results = append(results, r.runGate(ctx, g, req))
		r.tree.reset() // a fix gate may have rewritten files
	}
	checkResults := make([]GateResult, len(checks))
	sem := make(chan struct{}, max(1, runtime.NumCPU()))
	var wg sync.WaitGroup
	for i, g := range checks {
		wg.Go(func() {
			sem <- struct{}{}
			defer func() { <-sem }()
			checkResults[i] = r.runGate(ctx, g, req)
		})
	}
	wg.Wait()
	results = append(results, checkResults...)
	return r.collate(req.Stage, results), nil
}

func (r *Runner) collate(stage string, results []GateResult) *Report {
	slices.SortStableFunc(results, func(a, b GateResult) int { return cmp.Compare(a.ID, b.ID) })
	rep := &Report{Stage: stage, Gates: results}
	for _, res := range results {
		g, _ := r.Cfg.Get(res.ID)
		rep.Baselined += res.Baselined
		for _, f := range res.Findings {
			if g.blocks(f) {
				rep.Blocking = append(rep.Blocking, f)
			} else {
				rep.Advisory = append(rep.Advisory, f)
			}
		}
	}
	sortBySeverity(rep.Blocking)
	sortBySeverity(rep.Advisory)
	return rep
}

func sortBySeverity(fs []finding.Finding) {
	finding.Sort(fs)
	slices.SortStableFunc(fs, func(a, b finding.Finding) int { return cmp.Compare(finding.Rank(a.Severity), finding.Rank(b.Severity)) })
}

// blocks reports whether f blocks: the gate is blocking and f's severity is
// error (or warning, for gates other than strata-lint).
func (g *Gate) blocks(f finding.Finding) bool {
	if !g.IsBlocking() || f.Rule == ruleToolMissing || f.Rule == ruleTimeout && !g.TimeoutBlocks {
		return false
	}
	threshold := finding.Warning
	if g.Builtin == BuiltinLint {
		threshold = finding.Error
	}
	return finding.Rank(f.Severity) <= finding.Rank(threshold)
}

// Internal finding rules for gate infrastructure problems.
const (
	ruleToolMissing = "tool-missing"
	ruleTimeout     = "timeout"
	ruleCrashed     = "tool-failed"
)

const builtinCrashedHint = "the built-in check did not run; fix the error it reports, then run `strata check`"

// baselineHint is the fix for a baseline file that cannot be read or saved.
func baselineHint(g *Gate) string {
	return "restore the " + g.ID + " baseline file from git, or make it readable and writable; do not record it again to get past this"
}

// crashedHint is the fix for a gate whose tool failed without findings.
func crashedHint(g *Gate) string {
	return "the gate failed with no finding to read; fix what its output reports, or its tool or configuration (`strata gates explain " + g.ID + "` describes the gate)"
}

// runGate runs one gate over the request's files.
func (r *Runner) runGate(ctx context.Context, g *Gate, req Request) GateResult {
	start := time.Now()
	run := *g
	run.failed = new(atomic.Bool)
	g = &run
	if g.TimeoutBlocks && !req.HookLimit.IsZero() {
		// A killed hook reports nothing, so end in time to block.
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, req.HookLimit)
		defer cancel()
	}
	files := g.Select(req.Files)
	staged, stagedErr := r.stagedFiles(ctx, g, req)
	res := GateResult{ID: g.ID, Status: StatusSkipped, Files: max(len(files), len(staged))}
	if res.Files == 0 && stagedErr == nil {
		return res
	}
	var fs []finding.Finding
	if len(files) > 0 {
		var cached bool // some of fs is a replayed result
		if g.Module != "" {
			res.Status, cached, fs = r.perModule(ctx, g, req, files)
		} else {
			res.Status, fs = r.executeIn(ctx, g, req, files)
			cached = res.Status == StatusCached
		}
		g.label(fs)
		res.cutScan = g.cutShort(fs) // A baseline can absorb the timeout, but the scan still ended early.
		fs, res.Baselined = r.baseline(g, files, fs, r.Ratchet && !cached && g.shrinks(req.Stage))
	}
	// After the tree: what it found clean need not be scanned again.
	if stagedErr != nil {
		res.Status, fs = StatusError, append(fs, stagedError(stagedErr))
	} else if len(staged) > 0 {
		status, more := r.scanStaged(ctx, g, req, staged)
		res.Status, fs = worseStatus(res.Status, status), addNew(fs, more)
	}
	fs = g.explainTimeouts(req, files, fs)
	g.label(fs)
	res.Findings, res.ToolFailed = fs, g.hasFailed()
	res.cutScan = res.cutScan || g.cutShort(fs)
	res.Blocking = g.countBlocking(fs)
	if res.Status == StatusPass && len(fs) > 0 {
		res.Status = StatusFail
	}
	res.MS = time.Since(start).Milliseconds()
	r.emit(g, req.Stage, res)
	return res
}

func (g *Gate) countBlocking(fs []finding.Finding) int {
	count := 0
	for _, f := range fs {
		if g.blocks(f) {
			count++
		}
	}
	return count
}

// label names the gate, and its docs where a finding has none.
func (g *Gate) label(fs []finding.Finding) {
	for i := range fs {
		fs[i].Gate = g.ID
		if fs[i].Docs == "" && g.Docs != "" {
			fs[i].Docs = g.Docs
		}
	}
}

// builtin runs a built-in gate. strata-lint runs its write-time rules at
// the request's stage over the request's scope (docs/spec/14 §2).
func (r *Runner) builtin(g *Gate, req Request, files []string) (string, []finding.Finding) {
	if g.Builtin == BuiltinSuppressions {
		return StatusPass, CheckSuppressions(r.Inst.Root, files)
	}
	rep, err := lint.Run(r.Inst, lint.Options{Paths: files, Stage: req.Stage, Scope: req.Scope})
	if err != nil {
		return StatusError, []finding.Finding{{Rule: ruleCrashed, Severity: finding.Error, Message: err.Error(), FixHint: builtinCrashedHint}}
	}
	return StatusPass, rep.Findings
}

// command picks the argv template for a request: a fix gate without --fix
// runs its check_cmd (nil when it has none); the edit stage prefers edit_cmd.
func (g *Gate) command(req Request) []string {
	switch {
	case g.Mode == ModeFix && !req.Fix:
		if len(g.CheckCmd) == 0 {
			return nil
		}
		return g.CheckCmd
	case req.Stage == StageEdit && len(g.EditCmd) > 0:
		return g.EditCmd
	}
	return g.Cmd
}

// execute dispatches builtins, fix commands, cache lookups and tool runs.
func (r *Runner) execute(ctx context.Context, g *Gate, req Request, files []string) (string, []finding.Finding) {
	if g.Builtin != "" {
		return r.builtin(g, req, files)
	}
	cmd := g.command(req)
	if cmd == nil {
		return StatusSkipped, nil
	}
	fixing := g.Mode == ModeFix && req.Fix
	argv := Argv(cmd, g.Targets(files))
	if !fixing && g.scansRepoForSecrets() {
		return r.scanRepo(ctx, g, req, argv)
	}
	var key string
	if !fixing && !r.NoCache {
		key = r.cacheKey(ctx, g, argv, files) // "" = uncacheable this run
		if c, ok := r.cacheGet(key, g.cacheMaxAge()); key != "" && ok {
			return StatusCached, c
		}
	}
	status, fs := r.runBatched(ctx, g, cmd, files, argv)
	if fixing && status == StatusPass {
		status = StatusFixed
	}
	if key != "" && g.cacheable(status) {
		r.cachePut(key, fs)
	}
	return status, fs
}

// child says how to start a gate's tool. The zero value is the gate's own
// workdir, strata's environment and normal priority.
type child struct {
	dir      string        // absolute working directory
	throttle bool          // low priority and a bounded number of threads
	stderr   *bytes.Buffer // when set, also receives the tool's stderr
}

// gateCommand starts from the instance's configured executable, including
// when probing that same tool for its version.
func gateCommand(ctx context.Context, argv []string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...) //nolint:gosec // G204: argv comes from the instance's own gates.toml
	isolateGate(cmd)
	cmd.WaitDelay = time.Second
	return cmd
}

// invoke runs the tool and parses its output.
func (r *Runner) invoke(ctx context.Context, g *Gate, argv []string, how child) (string, []finding.Finding) {
	if _, err := exec.LookPath(argv[0]); err != nil {
		return StatusMissing, []finding.Finding{{
			Rule: ruleToolMissing, Severity: finding.Warning,
			Message: argv[0] + " not found on PATH; gate skipped", FixHint: "install it (strata doctor prints install commands)",
		}}
	}
	timeout, _ := config.ParseDuration(g.Timeout)
	cctx, cancel := context.WithTimeout(ctx, timeout.D())
	defer cancel()
	if how.throttle {
		argv = lowPriority(argv)
	}
	cmd := gateCommand(cctx, argv)
	cmd.Dir = filepath.Join(r.Inst.Root, filepath.FromSlash(g.Workdir))
	if how.dir != "" {
		cmd.Dir = how.dir
	}
	if how.throttle {
		cmd.Env = boundedThreads(os.Environ())
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	if how.stderr != nil {
		how.stderr.Write(stderr.Bytes())
	}
	if cctx.Err() != nil && errors.Is(cctx.Err(), context.DeadlineExceeded) {
		return StatusTimeout, []finding.Finding{{Rule: ruleTimeout, Severity: finding.Warning, Message: g.timeoutMessage(ctx.Err() != nil)}}
	}
	out := Output{Stdout: stdout.Bytes(), Stderr: stderr.Bytes()}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		out.Exit = ee.ExitCode()
	} else if err != nil {
		return StatusError, []finding.Finding{{Rule: ruleCrashed, Severity: finding.Error, Message: err.Error(), FixHint: crashedHint(g)}}
	}
	return g.parseResult(out)
}

// parseResult distinguishes tool failures from successful reports with findings.
func (g *Gate) parseResult(out Output) (string, []finding.Finding) {
	fs, perr := ParseOutput(g.Parser, out, g)
	// A quiet golangci run can succeed. A broken report cannot establish
	// a clean result, and the decoder error may contain tool output.
	if out.Exit == 0 && g.Parser == ParserGolangci && perr != nil && !errors.Is(perr, errNoJSON) {
		return StatusError, []finding.Finding{{
			Rule: ruleCrashed, Severity: finding.Error, Message: "invalid golangci JSON report",
			FixHint: "check for truncated output and configure golangci-lint with --output.json.path=stdout --output.text.path=stderr --show-stats=false",
		}}
	}
	// A non-zero exit that explains itself with no finding is a tool failure
	// (e.g. semgrep's exit 7 on a bad --config still prints valid, empty
	// SARIF): fail closed rather than report a pass.
	if out.Exit != 0 && (perr != nil || (len(fs) == 0 && g.Parser != ParserExitcode)) {
		o, _ := parseExitcode(out, g)
		o[0].Rule, o[0].Severity, o[0].FixHint = ruleCrashed, finding.Error, crashedHint(g)
		return StatusError, o
	}
	g.noteKilled(out.Exit)
	return StatusPass, fs
}

// cacheable reports whether a result may be replayed. A replay would not know
// that the tool was killed.
func (g *Gate) cacheable(status string) bool {
	return !g.hasFailed() && (status == StatusPass || status == StatusFail)
}

// noteKilled records a tool that a signal killed (exit -1): its findings may be
// partial.
func (g *Gate) noteKilled(exit int) {
	if exit < 0 {
		g.markFailed()
	}
}

// normalize makes a tool-reported path repo-relative.
func (r *Runner) normalize(g *Gate, p string) string {
	if p == "" {
		return p
	}
	p = filepath.FromSlash(strings.TrimPrefix(p, "./"))
	if filepath.IsAbs(p) {
		for _, root := range []string{r.Inst.Root, realPath(r.Inst.Root)} {
			if rel, err := filepath.Rel(root, p); err == nil && !strings.HasPrefix(rel, "..") {
				return filepath.ToSlash(rel)
			}
		}
		if rel, err := filepath.Rel(realPath(r.Inst.Root), realPath(p)); err == nil && !strings.HasPrefix(rel, "..") {
			return filepath.ToSlash(rel)
		}
		return filepath.ToSlash(p)
	}
	if g.Workdir != "" {
		if _, err := os.Stat(filepath.Join(r.Inst.Root, p)); err != nil {
			return filepath.ToSlash(filepath.Join(g.Workdir, p))
		}
	}
	return filepath.ToSlash(filepath.Clean(p))
}

var moduleRE = regexp.MustCompile(`(?m)^module\s+(\S+)`)

// goPackagePaths rewrites `go test -json` locations from import paths
// (module/pkg/file.go) to paths relative to the gate's workdir, using the
// module path in <workdir>/go.mod.
func (r *Runner) goPackagePaths(g *Gate, fs []finding.Finding) {
	raw, err := os.ReadFile(filepath.Join(r.Inst.Root, filepath.FromSlash(g.Workdir), "go.mod"))
	if err != nil {
		return
	}
	m := moduleRE.FindSubmatch(raw)
	if m == nil {
		return
	}
	mod := string(m[1])
	for i := range fs {
		switch {
		case fs[i].File == mod:
			fs[i].File = "."
		case strings.HasPrefix(fs[i].File, mod+"/"):
			fs[i].File = strings.TrimPrefix(fs[i].File, mod+"/")
		}
	}
}

func realPath(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return p
}

// shrinks reports whether a run of stage may ratchet a baseline down. The
// edit stage may not: it runs cheaper variants (edit_cmd, strata-lint without
// its stop-stage rules) that report a subset of the findings, so a missing
// finding there is not a fixed one. The commit stage may only for a built-in
// gate, which reads nothing but the repository: an external tool in a degraded
// environment can miss findings that still exist, and a commit hook is no
// place to conclude that they were fixed.
func (g *Gate) shrinks(stage string) bool {
	return stage != StageEdit && (stage != StageCommit || g.Builtin != "")
}

// baseline separates baselined findings and, when shrink is set, ratchets the
// baseline down. The caller clears shrink for a replayed result: the cache key
// does not cover the tool's environment (a virtualenv, a sandbox), so a cached
// result can lack findings that a run would report now.
func (r *Runner) baseline(g *Gate, files []string, fs []finding.Finding, shrink bool) ([]finding.Finding, int) {
	if g.Baseline == "" {
		return fs, 0
	}
	bpath := r.Inst.Path(filepath.FromSlash(g.Baseline))
	b, err := LoadBaseline(bpath, g.ID)
	if err != nil {
		g.markFailed()
		return append(fs, finding.Finding{Gate: g.ID, Rule: "baseline", Severity: finding.Warning, File: g.Baseline, Message: err.Error(), FixHint: baselineHint(g)}), 0
	}
	covered := coverage(g, files)
	fs, timeouts := g.splitTimeouts(fs)
	fresh, n, stale := b.apply(fs, NewFingerprinter(r.Inst.Root), covered)
	fresh = append(fresh, timeouts...)
	// Shrink only on an otherwise clean run. Baselined findings that vanish while new
	// ones appear usually mean the tool's environment degraded (a missing virtualenv
	// turns pyright's type errors into import errors), not that the debt was paid.
	if shrink && len(fresh) == 0 && b.shrink(stale) {
		if err := b.Save(bpath); err != nil {
			g.markFailed()
			fresh = append(fresh, finding.Finding{Gate: g.ID, Rule: "baseline", Severity: finding.Warning, File: g.Baseline, Message: err.Error(), FixHint: baselineHint(g)})
		}
	}
	return fresh, n
}

// coverage reports which files a run of g over files speaks for.
func coverage(g *Gate, files []string) func(string) bool {
	set := map[string]bool{}
	for _, f := range files {
		switch g.Scope {
		case ScopePackage:
			set[filepath.ToSlash(filepath.Dir(f))] = true
		default:
			set[f] = true
		}
	}
	return func(file string) bool {
		switch {
		case g.Builtin != "": // checks exactly the files it is given, whatever its scope
			return slices.Contains(files, file)
		case g.Scope == ScopeRepo:
			return true
		case g.Scope == ScopePackage:
			return set[filepath.ToSlash(filepath.Dir(file))]
		default:
			return set[file]
		}
	}
}

func (r *Runner) emit(g *Gate, stage string, res GateResult) {
	if r.Tel == nil {
		return
	}
	counts := map[string]int{}
	for _, f := range res.Findings {
		counts[f.Rule]++
	}
	rules := make([]map[string]any, 0, len(counts))
	for _, id := range sortedKeys(counts) {
		rules = append(rules, map[string]any{"id": id, "count": counts[id]})
	}
	_ = r.Tel.Emit("gate", map[string]any{"gate": g.ID, "stage": stage, "files_n": res.Files, "result": res.Status, "rules": rules, "ms": res.MS})
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

// executeIn runs the gate and makes finding paths repo-relative.
func (r *Runner) executeIn(ctx context.Context, g *Gate, req Request, files []string) (string, []finding.Finding) {
	status, fs := r.execute(ctx, g, req, files)
	if g.Parser == ParserGoTest {
		r.goPackagePaths(g, fs)
	}
	for i := range fs {
		fs[i].File = r.normalize(g, fs[i].File)
	}
	return status, fs
}

// perModule runs a module-aware gate once per nearest module root (the
// directory holding g.Module, e.g. go.mod), with that root as workdir.
// Files outside any module are skipped. cached reports whether any module's
// result came from the cache, which the merged status can hide.
func (r *Runner) perModule(ctx context.Context, g *Gate, req Request, files []string) (status string, cached bool, all []finding.Finding) {
	groups := map[string][]string{}
	for _, f := range files {
		if dir, ok := r.moduleRoot(path.Dir(f), g.Module); ok {
			groups[dir] = append(groups[dir], f)
		}
	}
	dirs := make([]string, 0, len(groups))
	for d := range groups {
		dirs = append(dirs, d)
	}
	slices.Sort(dirs)
	status = StatusSkipped
	for _, d := range dirs {
		gc := *g
		gc.Workdir, gc.Module = d, ""
		st, fs := r.executeIn(ctx, &gc, req, groups[d])
		status = worseStatus(status, st)
		cached = cached || st == StatusCached
		all = append(all, fs...)
	}
	return status, cached, all
}

// moduleRoot finds the nearest ancestor of dir (repo-relative) containing
// file; "" denotes the repository root.
func (r *Runner) moduleRoot(dir, file string) (string, bool) {
	for {
		d := dir
		if d == "." {
			d = ""
		}
		if _, err := os.Stat(filepath.Join(r.Inst.Root, filepath.FromSlash(d), file)); err == nil {
			return d, true
		}
		if d == "" {
			return "", false
		}
		dir = path.Dir(dir)
	}
}

// statusRank orders statuses for merging per-module runs (higher = worse).
var statusRank = map[string]int{StatusSkipped: 0, StatusCached: 1, StatusPass: 2, StatusFixed: 3, StatusMissing: 4, StatusFail: 5, StatusTimeout: 6, StatusError: 7}

func worseStatus(a, b string) string {
	if statusRank[b] > statusRank[a] {
		return b
	}
	return a
}
