package setup

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"

	"github.com/pelletier/go-toml/v2"

	"github.com/zbmowrey/strata/engine/internal/fsutil"
	"github.com/zbmowrey/strata/engine/internal/gates"
	"github.com/zbmowrey/strata/engine/internal/scaffold"
)

// GitleaksConfig is the gitleaks config gitleaks dir finds in its target.
const GitleaksConfig = ".gitleaks.toml"

// gitleaksConfig keeps the managed strata:derived allowlist in the config
// file of every repo-scope gitleaks gate in gates.toml. Repo-scope cache
// keys skip strata's derived data, so the secrets gate must not read it
// either, or a cached result could go stale (docs/spec/06-gates.md §8). A
// missing file is created extending gitleaks' default rules; an existing
// one gets the block, after its legacy [allowlist] table (if any) is
// migrated to [[allowlists]], since gitleaks refuses a config that has both.
// rendered stands in for gates.toml when it does not exist yet.
func (r *run) gitleaksConfig(rendered []byte) error {
	raw, err := os.ReadFile(r.inst.Path(filepath.FromSlash(gates.File)))
	if err != nil {
		raw = rendered
	}
	cfg, perr := gates.Parse(raw)
	if perr != nil {
		r.res.Warnings = append(r.res.Warnings, "gitleaks: "+gates.File+" does not parse, so the strata:derived allowlist was not checked: "+perr.Error())
		cfg = &gates.Config{}
	}
	files, warnings := gitleaksConfigs(r.inst.Root, cfg)
	r.res.Warnings = append(r.res.Warnings, warnings...)
	block := scaffold.GitleaksAllowlist(r.inst.Config.Paths)
	for _, rel := range files {
		if err := r.gitleaksFile(rel, block); err != nil {
			return err
		}
	}
	return nil
}

// gitleaksConfigs lists the repo-relative config files that the enabled
// repo-scope gitleaks gates read: the file a gate names with --config (or
// -c), resolved from its workdir, else .gitleaks.toml. A config outside
// the repository is not edited; it is reported as a warning instead.
func gitleaksConfigs(root string, cfg *gates.Config) (files, warnings []string) {
	for i := range cfg.Gates {
		g := &cfg.Gates[i]
		if g.Disabled || g.Scope != gates.ScopeRepo {
			continue
		}
		for _, cmd := range [][]string{g.Cmd, g.CheckCmd, g.EditCmd} {
			if len(cmd) == 0 || filepath.Base(cmd[0]) != "gitleaks" {
				continue
			}
			rel, named, ok := gitleaksConfigFile(root, g.Workdir, cmd)
			if !ok {
				warnings = append(warnings, fmt.Sprintf("gitleaks: gate %q reads %s, outside the repository; strata does not edit it, so add the strata:derived allowlist (strata init writes it to .gitleaks.toml) to it by hand, or its cached result can go stale (docs/spec/06-gates.md §8)", g.ID, named))
			} else if !slices.Contains(files, rel) {
				files = append(files, rel)
			}
		}
	}
	return files, warnings
}

// gitleaksConfigFile resolves the config a gitleaks argv reads to a
// repo-relative slash path; ok is false (named is the path as given) when
// it lies outside root.
func gitleaksConfigFile(root, workdir string, cmd []string) (rel, named string, ok bool) {
	named, flagged := configFlag(cmd)
	switch {
	case !flagged:
		named = GitleaksConfig
	case !filepath.IsAbs(named):
		named = filepath.Join(workdir, named)
	}
	abs := named
	if !filepath.IsAbs(abs) {
		abs = filepath.Join(root, filepath.FromSlash(named))
	}
	rel, err := filepath.Rel(root, abs)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", named, false
	}
	return filepath.ToSlash(rel), named, true
}

// configFlag returns the value of gitleaks' --config/-c flag in cmd.
func configFlag(cmd []string) (string, bool) {
	for i, a := range cmd[1:] {
		switch {
		case (a == "--config" || a == "-c") && i+2 < len(cmd):
			return cmd[i+2], true
		case strings.HasPrefix(a, "--config="):
			return strings.TrimPrefix(a, "--config="), true
		case strings.HasPrefix(a, "-c="):
			return strings.TrimPrefix(a, "-c="), true
		}
	}
	return "", false
}

// gitleaksFile creates rel with the managed block or refreshes the block
// in it, migrating a legacy [allowlist] table first. A file that does not
// parse, or whose [allowlist] cannot be migrated safely, is left untouched
// and reported: adding [[allowlists]] next to [allowlist] would make
// gitleaks refuse the config and the secrets gate stop scanning.
func (r *run) gitleaksFile(rel, block string) error {
	p := r.inst.Path(filepath.FromSlash(rel))
	raw, err := os.ReadFile(p) //nolint:gosec // G304: the instance's gitleaks config
	if errors.Is(err, os.ErrNotExist) {
		out, _ := fsutil.ReplaceBlock([]byte(scaffold.GitleaksHeader), scaffold.GitleaksMarkers, block)
		return r.createFile(rel, out)
	}
	if err != nil {
		return fmt.Errorf("read %s: %w", rel, err)
	}
	migrated, didMigrate, err := migrateLegacyAllowlist(raw)
	if err != nil {
		r.res.Warnings = append(r.res.Warnings, fmt.Sprintf("gitleaks: %s: %v; left untouched, so the strata:derived allowlist was not added and the secrets gate's cached result can go stale. Convert [allowlist] to [[allowlists]] by hand (gitleaks refuses both in one file), then run strata upgrade", rel, err))
		r.note(rel, Skip, "strata:derived allowlist not added (see warnings)")
		return nil
	}
	out, changed := fsutil.ReplaceBlock(migrated, scaffold.GitleaksMarkers, block)
	if !didMigrate && !changed {
		r.note(rel, Skip, "strata:derived allowlist current")
		return nil
	}
	what := "strata:derived allowlist"
	if didMigrate {
		what = "migrated legacy [allowlist] to [[allowlists]]; " + what
	}
	r.note(rel, Update, what)
	if r.opt.DryRun {
		return nil
	}
	return fsutil.WriteAtomic(p, out, 0o644)
}

// legacyAllowlistKeys are the keys of gitleaks' legacy top-level
// [allowlist] table, all of which [[allowlists]] accepts unchanged.
var legacyAllowlistKeys = []string{"description", "paths", "regexes", "commits", "stopwords", "regexTarget"}

// legacyHeader matches a [allowlist] table header line (indent and a
// trailing comment kept).
var legacyHeader = regexp.MustCompile(`(?m)^([ \t]*)\[[ \t]*allowlist[ \t]*\]([ \t]*(?:#.*)?)\r?$`)

// migrationNote precedes a migrated [allowlist] header.
const migrationNote = "# Migrated by strata from the legacy [allowlist] table: gitleaks refuses [allowlist] alongside [[allowlists]]."

// migrateLegacyAllowlist rewrites a gitleaks config's legacy top-level
// [allowlist] table header as [[allowlists]] (the keys under it carry
// over unchanged) and reports whether it did. It refuses, with an error
// and no output, a file that does not parse, an [allowlist] with keys
// other than legacyAllowlistKeys, one not written as a single [allowlist]
// header (dotted keys, an inline table), and any rewrite whose parsed
// result is not exactly the original with the table moved into
// [[allowlists]].
func migrateLegacyAllowlist(raw []byte) ([]byte, bool, error) {
	var before map[string]any
	if err := toml.Unmarshal(raw, &before); err != nil {
		return nil, false, fmt.Errorf("does not parse as TOML: %w", err)
	}
	legacy, ok := before["allowlist"]
	if !ok {
		return raw, false, nil
	}
	table, ok := legacy.(map[string]any)
	if !ok {
		return nil, false, errors.New("its top-level allowlist is not a table")
	}
	for k := range table {
		if !slices.Contains(legacyAllowlistKeys, k) {
			return nil, false, fmt.Errorf("its [allowlist] has key %q, which strata does not migrate", k)
		}
	}
	if n := len(legacyHeader.FindAllIndex(raw, -1)); n != 1 {
		return nil, false, fmt.Errorf("its allowlist is not one [allowlist] table header (%d found)", n)
	}
	out := legacyHeader.ReplaceAll(raw, []byte("${1}"+migrationNote+"\n${1}[[allowlists]]${2}"))
	var after map[string]any
	if err := toml.Unmarshal(out, &after); err != nil {
		return nil, false, fmt.Errorf("its [allowlist] could not be rewritten cleanly: %w", err)
	}
	if !sameMigration(before, after, table) {
		return nil, false, errors.New("its [allowlist] could not be rewritten cleanly (the result differs)")
	}
	return out, true, nil
}

// sameMigration reports whether after is before with the allowlist table
// moved into the allowlists array and nothing else changed.
func sameMigration(before, after, table map[string]any) bool {
	if _, ok := after["allowlist"]; ok {
		return false
	}
	oldList, _ := before["allowlists"].([]any)
	newList, _ := after["allowlists"].([]any)
	if len(newList) != len(oldList)+1 || !slices.ContainsFunc(newList, func(e any) bool { return reflect.DeepEqual(e, table) }) {
		return false
	}
	rest := func(m map[string]any) map[string]any {
		c := make(map[string]any, len(m))
		for k, v := range m {
			if k != "allowlist" && k != "allowlists" {
				c[k] = v
			}
		}
		return c
	}
	return reflect.DeepEqual(rest(before), rest(after))
}
