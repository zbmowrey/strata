package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zbmowrey/strata/engine/internal/fail"
	"github.com/zbmowrey/strata/engine/internal/testutil"
)

func flagInstance(t *testing.T, config string) string {
	t.Helper()
	dir := t.TempDir()
	testutil.WriteFile(t, dir, ".strata/config.toml", config)
	testutil.WriteFile(t, dir, "knowledge/api/auth/jwt-clock-skew.md",
		"---\nid: jwt-clock-skew\ntitle: JWT clock skew\nsummary: Allow 30 s of leeway.\ntype: fact\ntags: [auth]\nstatus: active\ntrust: observed\ncreated: 2026-10-01\nupdated: 2026-10-01\n---\nAllow 30 s of leeway when validating exp and nbf.\n")
	return dir
}

func TestFlagRecordsATelemetryEvent(t *testing.T) {
	t.Parallel()
	dir := flagInstance(t, "")
	out, _, code := run(t, "--root", dir, "flag", "jwt-clock-skew", "unclear", "says", "both 30 s", "and 60 s")
	if code != 0 || !strings.Contains(out, "flagged jwt-clock-skew (unclear)") {
		t.Fatalf("flag: %d\n%s", code, out)
	}
	out, _, code = run(t, "--root", dir, "flag", "jwt-clock-skew", "resolved", "body corrected", "--format", "json")
	if code != 0 || !strings.Contains(out, `"kind":"resolved"`) {
		t.Fatalf("resolved: %d\n%s", code, out)
	}
	files, _ := filepath.Glob(filepath.Join(dir, ".strata", "telemetry", "*.jsonl"))
	if len(files) != 1 {
		t.Fatalf("telemetry files: %v", files)
	}
	raw, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"event":"flag"`, `"id":"jwt-clock-skew"`, `"kind":"unclear"`, `"why":"says both 30 s and 60 s"`, `"kind":"resolved"`} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("telemetry lacks %s:\n%s", want, raw)
		}
	}
}

func TestFlagRefusesBadInput(t *testing.T) {
	t.Parallel()
	dir := flagInstance(t, "")
	for name, args := range map[string][]string{
		"unknown kind": {"flag", "jwt-clock-skew", "wrong", "why"},
		"unknown id":   {"flag", "no-such-shard", "stale", "why"},
		"blank reason": {"flag", "jwt-clock-skew", "stale", "  "},
		"no reason":    {"flag", "jwt-clock-skew", "stale"},
	} {
		if _, _, code := run(t, append([]string{"--root", dir}, args...)...); code != fail.Usage {
			t.Errorf("%s: code %d, want usage", name, code)
		}
	}
	off := flagInstance(t, "[telemetry]\nenabled = false\n")
	if _, errOut, code := run(t, "--root", off, "flag", "jwt-clock-skew", "stale", "old"); code != fail.Runtime || !strings.Contains(errOut, "telemetry is off") {
		t.Errorf("telemetry off: code %d\n%s", code, errOut)
	}
}
