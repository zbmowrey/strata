package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zbmowrey/strata/engine/internal/fail"
	"github.com/zbmowrey/strata/engine/internal/testutil"
)

// scopedInstance is a copy of instance-basic whose deploy shards form a
// search scope (lexical search only).
func scopedInstance(t *testing.T) string {
	t.Helper()
	dir := testutil.CopyFixture(t, "instance-basic")
	p := filepath.Join(dir, ".strata", "config.toml")
	raw, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	extra := "\n[search]\ndense = \"off\"\n[[search.scopes]]\nname = \"deploy\"\npaths = [\"knowledge/infra/deploy/**\"]\nterms = [\"rollout\"]\n"
	if err := os.WriteFile(p, append(raw, []byte(extra)...), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func firstID(out string) string {
	id, _, _ := strings.Cut(out, " ")
	return id
}

func TestSearchScopeDemotionAndFlag(t *testing.T) {
	t.Parallel()
	dir := scopedInstance(t)
	out, _, code := run(t, "--root", dir, "search", "deploy", "--explain")
	if code != 0 || firstID(out) != "migrations-run-before-deploy" || !strings.Contains(out, "    scope × 0.50 (deploy inactive)\n") || strings.Contains(out, "scopes active") {
		t.Fatalf("demoted: code=%d\n%s", code, out)
	}
	for _, args := range [][]string{
		{"search", "deploy", "--scope", "deploy"},
		{"search", "deploy", "--scope", "all"},
		{"search", "deploy", "--scope", "local,deploy"},
		{"search", "deploy", "--also", "rollout steps"},
		{"search", "deploy", "--path", "knowledge/infra/deploy/**"},
	} {
		out, errOut, code := run(t, append(append([]string{"--root", dir}, args...), "--explain")...)
		if code != 0 || !strings.HasPrefix(out, "scopes active: deploy\ndeploy-freeze-window ") || !strings.Contains(out, "    scope × 1.00 (deploy active: ") {
			t.Errorf("%v: code=%d %s\n%s", args, code, errOut, out)
		}
	}
	if out, _, _ := run(t, "--root", dir, "search", "deploy", "--scope", "none", "--also", "rollout steps"); firstID(out) != "migrations-run-before-deploy" {
		t.Errorf("--scope none: %s", out)
	}
	_, errOut, code := run(t, "--root", dir, "search", "deploy", "--scope", "galaxy")
	if code != int(fail.Usage) || !strings.Contains(errOut, `unknown scope "galaxy"`) || !strings.Contains(errOut, "all, none, deploy") {
		t.Errorf("unknown scope: code=%d %s", code, errOut)
	}
}

func TestSearchScopeJSONAndHint(t *testing.T) {
	t.Parallel()
	dir := scopedInstance(t)
	type result struct {
		ActiveScopes  []string `json:"active_scopes"`
		DemotedScopes []struct {
			Name string `json:"name"`
			Hits int    `json:"hits"`
		} `json:"demoted_scopes"`
		Results []struct {
			ID     string   `json:"id"`
			Scopes []string `json:"scopes"`
		} `json:"results"`
	}
	var r result
	out, _, code := run(t, "--root", dir, "--format", "json", "search", "deploy rollout")
	if code != 0 || json.Unmarshal([]byte(out), &r) != nil || len(r.ActiveScopes) != 1 || r.ActiveScopes[0] != "deploy" || len(r.Results) == 0 || len(r.Results[0].Scopes) != 1 {
		t.Fatalf("json: code=%d %s", code, out)
	}
	r = result{}
	out, _, code = run(t, "--root", dir, "--format", "json", "search", "deploy", "--limit", "2")
	if code != 0 || json.Unmarshal([]byte(out), &r) != nil || r.ActiveScopes != nil || len(r.DemotedScopes) != 1 || r.DemotedScopes[0].Name != "deploy" || r.Results[0].Scopes != nil {
		t.Fatalf("json hint: code=%d %s", code, out)
	}
	out, _, _ = run(t, "--root", dir, "search", "deploy", "--limit", "2")
	if !strings.Contains(out, "\nscope deploy demoted ") || !strings.HasSuffix(out, " hits: add --scope deploy or name it in the query\n") {
		t.Errorf("hint line: %s", out)
	}
	// An instance without scopes prints nothing about them and only knows all/none.
	out, _, code = run(t, "--root", fixtureRoot, "--format", "json", "search", "deploy", "--scope", "all")
	if code != 0 || strings.Contains(out, "scope") {
		t.Errorf("unscoped instance: code=%d %s", code, out)
	}
	if _, _, code = run(t, "--root", fixtureRoot, "search", "deploy", "--scope", "deploy"); code != int(fail.Usage) {
		t.Errorf("scope name without configuration: code=%d", code)
	}
}

func TestSplitScope(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"local": "", "": "", "tube": "tube", "local, tube,shelf": "tube,shelf", "all,local": "all", "none": "none",
	} {
		names, err := splitScope(in)
		if got := strings.Join(names, ","); err != nil || got != want {
			t.Errorf("splitScope(%q) = %q, %v, want %q", in, got, err, want)
		}
	}
}

// The removed fleet search ends with a usage error that names modules.
func TestScopeFleetRemoved(t *testing.T) {
	t.Parallel()
	for _, scope := range []string{"fleet", "tube, fleet"} {
		out, errOut, code := run(t, "--root", fixtureRoot, "search", "deploy", "--scope", scope)
		if code != int(fail.Usage) || out != "" || !strings.Contains(errOut, "--scope fleet was removed") || !strings.Contains(errOut, "[[modules]]") {
			t.Errorf("--scope %q: code=%d out=%q stderr=%q", scope, code, out, errOut)
		}
	}
}

// An old config with [federation] keeps working: one warning, also when the
// command opens the instance twice, none with --quiet, results unchanged.
func TestFederationConfigWarnsOnce(t *testing.T) {
	t.Parallel()
	root := testutil.CopyFixture(t, "instance-basic")
	args := []string{"--root", root, "search", "deploy", "--format", "json"}
	want := hitIDs(mustRun(t, args...))
	raw, err := os.ReadFile(filepath.Join(root, ".strata", "config.toml"))
	if err != nil {
		t.Fatal(err)
	}
	testutil.WriteFile(t, root, ".strata/config.toml", string(raw)+"\n[federation]\nmembers = [{ name = \"api\", path = \"/nonexistent\" }]\n")
	for flag, n := range map[string]int{"": 1, "--verbose": 1, "--quiet": 0} {
		withFlag := args
		if flag != "" {
			withFlag = append([]string{flag}, args...)
		}
		out, errOut, code := run(t, withFlag...)
		if code != 0 || hitIDs(out) != want || strings.Count(errOut, "[federation] was removed") != n {
			t.Errorf("%q: code=%d hits=%s want=%s stderr=%q", flag, code, hitIDs(out), want, errOut)
		}
	}
}
