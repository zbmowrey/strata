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
		"local": "local|", "fleet": "fleet|", "": "local|", "tube": "local|tube", "fleet, tube,shelf": "fleet|tube,shelf", "all,local": "local|all",
	} {
		where, names := splitScope(in)
		if got := where + "|" + strings.Join(names, ","); got != want {
			t.Errorf("splitScope(%q) = %q, want %q", in, got, want)
		}
	}
}
