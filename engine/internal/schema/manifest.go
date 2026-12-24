package schema

import (
	"fmt"
	"path"

	"github.com/zbmowrey/strata/engine/internal/doc"
	"github.com/zbmowrey/strata/engine/internal/finding"
)

// Script vocabularies (docs/spec/04-scriptorium.md §3–§5).
var (
	Runtimes      = []string{"go", "python", "rust", "typescript", "bash"}
	SideEffects   = []string{"read-only", "writes-local", SideNetwork, sideDestructive}
	ScriptStatus  = []string{"draft", "active", "deprecated"}
	ScriptOwners  = []string{"gardener", "user"}
	BuildModes    = []string{"auto", "pinned"} // "pinned": run and build never compile the script; only `scripts install` replaces its binary
	ScriptKeys    = []string{"id", "summary", "description", "status", "replaced_by", "runtime", "runtime_justification", "entry", "usage", "examples", "inputs", "outputs", "exit_codes", "side_effect", "writes", SideNetwork, "idempotent", "deterministic", "requires", "env", "timeout", "build", KeyTags, KeyAliases, "applies_to", "shards", "tests", "owner"}
	scriptKnown   = set(ScriptKeys...)
	minJustifyLen = 40
)

const sideDestructive = "destructive"

// Script manifest rules.
const (
	RulePlaceholder = "script/placeholder"
	RuleJustify     = "script/runtime-justification"
	RuleWrites      = "script/writes"
	RuleNetwork     = "script/network"
	RuleDeprecated  = "script/replaced-by"
)

// Placeholder marks scaffolded manifest values that must be filled in.
const Placeholder = "TODO"

// Manifest validates a script.yaml. file is the instance-relative path;
// defaultRuntime is the instance's [scripts] default_runtime ("" means go).
func Manifest(file string, meta *doc.Meta, parseErr error, maxSummary int, defaultRuntime string) []finding.Finding {
	c := newChecker(file, nil, meta)
	if parseErr != nil {
		frontmatter(c, parseErr, true)
		return c.out
	}
	c.required("id", "summary", "runtime", "entry", "usage", "side_effect", "status", "timeout", "owner")
	id := c.str("id")
	c.idFormat(id, "id")
	if dir := path.Base(path.Dir(file)); id != "" && id != dir {
		c.at(finding.Error, RuleIDMismatch, "id", "", "script id %q does not match its directory %q", id, dir)
	}
	if n := len([]rune(c.str("summary"))); n > maxSummary {
		c.at(finding.Error, RuleSummary, "summary", "", "summary has %d chars > %d", n, maxSummary)
	}
	rt := c.enum("runtime", Runtimes...)
	side := c.enum("side_effect", SideEffects...)
	status := c.enum("status", ScriptStatus...)
	c.enum("owner", ScriptOwners...)
	c.enum("build", BuildModes...)
	c.duration("timeout")
	for _, k := range []string{"writes", SideNetwork, "requires", "env", KeyTags, KeyAliases, "shards", "tests"} {
		c.list(k)
	}
	c.globs("applies_to")
	c.globs("writes")
	manifestPolicy(c, rt, side, status, defaultRuntime)
	placeholders(c)
	c.unknown(scriptKnown)
	return c.out
}

// manifestPolicy checks runtime justification and side-effect declarations.
// Runtimes are chosen by purpose (D-041): a script in the instance's default
// runtime needs no justification; any other runtime names the purpose it
// serves (latency/resources → Rust, analysis/ML → Python, fast development,
// concurrency or orchestration → Go).
func manifestPolicy(c *checker, rt, side, status, defaultRuntime string) {
	if defaultRuntime == "" {
		defaultRuntime = "go"
	}
	if rt != "" && rt != defaultRuntime && len([]rune(c.str("runtime_justification"))) < minJustifyLen {
		c.at(finding.Error, RuleJustify, "runtime", fmt.Sprintf("name the purpose %s serves here (≥ 40 chars): %s", RuntimeTitle(rt), RuntimePurpose(rt)), "runtime %q requires runtime_justification of at least %d chars", rt, minJustifyLen)
	}
	if needsWrites(side, c.meta.Strings(SideNetwork)) && len(c.meta.Strings("writes")) == 0 {
		hint := "list the globs it may write in writes:"
		if side == sideDestructive {
			hint = "list the globs it may write in writes:, or the remote hosts it changes in network:"
		}
		c.at(finding.Error, RuleWrites, "side_effect", hint, "side_effect %q requires writes globs", side)
	}
	if side == SideNetwork && len(c.meta.Strings(SideNetwork)) == 0 {
		c.at(finding.Error, RuleNetwork, "side_effect", "list hosts in network:", "side_effect network requires network hosts")
	}
	if status == "deprecated" && c.str("replaced_by") == "" {
		c.at(finding.Warning, RuleDeprecated, "status", "set replaced_by: <id>", "deprecated script has no replaced_by")
	}
}

// needsWrites reports whether a side-effect class must declare writes globs. A
// destructive script that declares network hosts may change only remote data.
func needsWrites(side string, hosts []string) bool {
	switch side {
	case "", "read-only", SideNetwork:
		return false
	case sideDestructive:
		return len(hosts) == 0
	}
	return true
}

// placeholders flags scaffold TODO values left in the manifest.
func placeholders(c *checker) {
	for _, k := range c.meta.Keys() {
		v, _ := c.meta.Get(k)
		if containsPlaceholder(v) {
			c.at(finding.Error, RulePlaceholder, k, "replace the TODO with a real value", "%s still contains a %s placeholder", k, Placeholder)
		}
	}
}

func containsPlaceholder(v any) bool {
	switch x := v.(type) {
	case string:
		return len(x) >= len(Placeholder) && x[:len(Placeholder)] == Placeholder
	case []any:
		for _, it := range x {
			if containsPlaceholder(it) {
				return true
			}
		}
	case map[string]any:
		for _, it := range x {
			if containsPlaceholder(it) {
				return true
			}
		}
	}
	return false
}

// RuntimePurpose is the purpose a runtime is chosen for (D-041).
func RuntimePurpose(rt string) string {
	if p, ok := map[string]string{
		"go":         "fast development, flexibility, concurrency, orchestrating other scripts",
		"python":     "data science, analysis, ML, or a Python-only library",
		"rust":       "low latency or low resource use is the priority",
		"typescript": "only a JS ecosystem will do",
		"bash":       "≤ 40 lines of command sequencing",
	}[rt]; ok {
		return p
	}
	return "why this runtime fits the job"
}

// RuntimeTitle is how hints and the protocol block name a runtime ("" is go).
func RuntimeTitle(rt string) string {
	if t, ok := map[string]string{"": "Go", "go": "Go", "python": "Python", "rust": "Rust", "typescript": "TypeScript", "bash": "Bash"}[rt]; ok {
		return t
	}
	return rt
}
