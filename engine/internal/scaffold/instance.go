// Package scaffold holds the go:embed templates used by init, upgrade and
// the scaffolding commands (docs/spec/01-architecture.md §2).
package scaffold

import (
	"bytes"
	"embed"
	"fmt"
	"regexp"
	"strings"
	"text/template"

	"github.com/zbmowrey/strata/engine/internal/config"
	"github.com/zbmowrey/strata/engine/internal/fsutil"
	"github.com/zbmowrey/strata/engine/internal/schema"
)

//go:embed all:templates/instance
var instanceTemplates embed.FS

// ClaudeBlockVersion is bumped when the protocol block changes; `strata
// upgrade` and doctor compare it.
const ClaudeBlockVersion = "v1"

// ClaudeMarkers delimit the managed block in CLAUDE.md (docs/spec/08 §2).
var ClaudeMarkers = fsutil.Markers{
	Begin:       "<!-- strata:begin " + ClaudeBlockVersion + " — managed by `strata upgrade`; edit outside these markers -->",
	End:         "<!-- strata:end -->",
	BeginPrefix: "<!-- strata:begin",
}

// LocalMarkers delimit the .gitignore block for Strata's machine-local state.
var LocalMarkers = fsutil.Markers{
	Begin:       "# >>> strata:local (GENERATED — machine-local state; see docs/spec/01-architecture.md §3)",
	End:         "# <<< strata:local",
	BeginPrefix: "# >>> strata:local",
}

// LocalIgnores are the gitignored machine-local paths of an instance.
func LocalIgnores(p config.Paths) string {
	return "/.strata/index.db*\n/.strata/index.lock\n/.strata/knowledge.lock\n/.strata/garden.lock\n/.strata/garden.lock.mu\n/.strata/telemetry/\n/.strata/session/\n" +
		"/.strata/cache/\n/.strata/bin/\n/.strata/cargo-target/\n/.strata/garden/\n/.strata/worktrees/\n/" + p.Knowledge + "/_private/\n" +
		"/" + p.Scripts + "/.venv/\n/" + p.Scripts + "/**/target/\n"
}

// DerivedPaths lists strata's own derived, machine-local data: every path of
// LocalIgnores except the user-owned <knowledge>/_private/, repo-relative
// and without the leading slash. dirs are directories whose whole subtree is
// derived (trailing slash dropped, e.g. ".strata/cache", "scripts/**/target");
// files are single-file globs (".strata/index.db*", ".strata/index.lock").
// Repo-scope gate cache keys skip these paths (docs/spec/06-gates.md §8), so
// a repo-scope tool must be configured not to read them either.
func DerivedPaths(p config.Paths) (dirs, files []string) {
	private := p.Knowledge + "/_private"
	for _, line := range strings.Split(LocalIgnores(p), "\n") {
		line = strings.TrimPrefix(strings.TrimSpace(line), "/")
		switch dir, isDir := strings.CutSuffix(line, "/"); {
		case line == "" || dir == private:
		case isDir:
			dirs = append(dirs, dir)
		default:
			files = append(files, line)
		}
	}
	return dirs, files
}

// GitleaksMarkers delimit the managed allowlist block in .gitleaks.toml.
var GitleaksMarkers = fsutil.Markers{
	Begin:       "# >>> strata:derived (GENERATED — strata's derived data, which gitleaks must not read; see docs/spec/06-gates.md §8)",
	End:         "# <<< strata:derived",
	BeginPrefix: "# >>> strata:derived",
}

// GitleaksHeader starts a .gitleaks.toml that strata creates: without
// [extend] useDefault, a config file replaces gitleaks' default rules.
const GitleaksHeader = "[extend]\nuseDefault = true\n\n"

// GitleaksAllowlist renders the managed .gitleaks.toml block: one
// [[allowlists]] entry whose paths are DerivedPaths as regexes anchored at
// the scan target (gitleaks dir . reports paths relative to it). User files
// such as .env and <knowledge>/_private/ are never on it. The regexes
// assume the gate scans "." from the repository root: a gitleaks gate with
// an absolute repo_target or a non-empty workdir reports other paths, which
// the block does not cover (docs/spec/06-gates.md §8).
func GitleaksAllowlist(p config.Paths) string {
	dirs, files := DerivedPaths(p)
	var b strings.Builder
	b.WriteString("# Paths are relative to the repository root: this assumes the gate runs `gitleaks dir .`\n")
	b.WriteString("# from there (an absolute repo_target or a non-empty workdir is not covered).\n")
	b.WriteString("[[allowlists]]\n")
	b.WriteString("description = \"strata's derived data (the strata:local .gitignore block, user-owned paths left out), which repo-scope cache keys skip\"\n")
	b.WriteString("paths = [\n")
	for _, d := range dirs {
		b.WriteString("  '''" + globRegex(d) + "/''',\n")
	}
	for _, f := range files {
		b.WriteString("  '''" + globRegex(f) + "$''',\n")
	}
	b.WriteString("]\n")
	return b.String()
}

// globRegex turns a .gitignore-style glob into a Go regexp anchored at the
// scan target: "**/" matches zero or more directories, "*" and "?" stay
// within one path segment.
func globRegex(glob string) string {
	var b strings.Builder
	b.WriteString(`^(?:\./)?`)
	for i := 0; i < len(glob); i++ {
		switch {
		case strings.HasPrefix(glob[i:], "**/"):
			b.WriteString(`(?:.*/)?`)
			i += 2
		case glob[i] == '*':
			b.WriteString(`[^/]*`)
		case glob[i] == '?':
			b.WriteString(`[^/]`)
		default:
			b.WriteString(regexp.QuoteMeta(glob[i : i+1]))
		}
	}
	return b.String()
}

// Vars are the values substituted into instance templates.
type Vars struct {
	Knowledge  string
	Scripts    string
	Projects   string
	MinVersion string
	Version    string
	Runtime    string // [scripts] default_runtime, shown in the protocol block
	Today      string // YYYY-MM-DD: init's [garden] write_time_since
	NoHooks    bool   // init --no-hooks: config.toml stores [hooks] wire = false
}

// VarsFor derives template values from a configuration.
func VarsFor(cfg config.Config, engineVersion string) Vars {
	return Vars{Knowledge: cfg.Paths.Knowledge, Scripts: cfg.Paths.Scripts, Projects: cfg.Paths.Projects, MinVersion: cfg.Engine.MinVersion, Version: engineVersion, Runtime: schema.RuntimeTitle(cfg.Scripts.DefaultRuntime)}
}

// Render executes the named instance template.
func Render(name string, v Vars) (string, error) {
	raw, err := instanceTemplates.ReadFile("templates/instance/" + name + ".tmpl")
	if err != nil {
		return "", fmt.Errorf("template %s: %w", name, err)
	}
	t, err := template.New(name).Option("missingkey=error").Parse(string(raw))
	if err != nil {
		return "", fmt.Errorf("template %s: %w", name, err)
	}
	var b bytes.Buffer
	if err := t.Execute(&b, v); err != nil {
		return "", fmt.Errorf("template %s: %w", name, err)
	}
	return b.String(), nil
}

// ClaudeBlock renders the CLAUDE.md protocol block body.
func ClaudeBlock(v Vars) (string, error) { return Render("claude-block.md", v) }
