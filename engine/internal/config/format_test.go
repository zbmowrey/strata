package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zbmowrey/strata/engine/internal/fail"
	"github.com/zbmowrey/strata/engine/internal/testutil"
)

func TestFormat(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		content *string
		want    string // in the message; "" when the instance opens
	}{
		"no file":       {},
		"one":           {content: ptr("1\n")},
		"newer":         {content: ptr("2\n"), want: "format 2 (.strata/format), but strata "},
		"much newer":    {content: ptr("17"), want: "only up to format 1: a newer release is needed"},
		"empty":         {content: ptr(""), want: "damaged"},
		"blank":         {content: ptr("\n"), want: "damaged"},
		"word":          {content: ptr("two\n"), want: "damaged"},
		"zero":          {content: ptr("0\n"), want: "damaged"},
		"negative":      {content: ptr("-1\n"), want: "damaged"},
		"signed":        {content: ptr("+1\n"), want: "damaged"},
		"leading zero":  {content: ptr("01\n"), want: "damaged"},
		"merge markers": {content: ptr("<<<<<<< HEAD\n1\n=======\n2\n"), want: "damaged"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			testutil.WriteFile(t, dir, ".strata/config.toml", "")
			if tc.content != nil {
				testutil.WriteFile(t, dir, ".strata/format", *tc.content)
			}
			checkFormat(t, dir, tc.want)
		})
	}
}

func checkFormat(t *testing.T, dir, want string) {
	t.Helper()
	_, err := Open(dir, "")
	inst, anyErr := OpenAnyFormat(dir, "")
	if anyErr != nil {
		t.Fatal(anyErr)
	}
	if want == "" {
		if err != nil || inst.FormatErr != nil {
			t.Fatalf("Open = %v, FormatErr = %v", err, inst.FormatErr)
		}
		return
	}
	if fail.CodeOf(err) != fail.Format || !strings.Contains(err.Error(), want) || fail.HintOf(err) == "" {
		t.Fatalf("Open = %v (code %d, hint %q), want %q", err, fail.CodeOf(err), fail.HintOf(err), want)
	}
	if fail.CodeOf(inst.FormatErr) != fail.Format {
		t.Fatalf("FormatErr = %v", inst.FormatErr)
	}
}

func TestFormatUnreadable(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	testutil.WriteFile(t, dir, ".strata/config.toml", "")
	p := filepath.Join(dir, Dir, FormatFile)
	if err := os.Symlink("nowhere", p); err != nil {
		t.Fatal(err)
	}
	checkFormat(t, dir, "read .strata/format")
	if err := errors.Join(os.Remove(p), os.Mkdir(p, 0o750)); err != nil {
		t.Fatal(err)
	}
	checkFormat(t, dir, "read .strata/format")
}

// A newer format may bring settings this release rejects: the format is the
// error to show, not the setting.
func TestFormatBeforeConfig(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	testutil.WriteFile(t, dir, ".strata/config.toml", "[search]\ndense = \"later\"\n")
	testutil.WriteFile(t, dir, ".strata/format", "2\n")
	if _, err := Open(dir, ""); fail.CodeOf(err) != fail.Format {
		t.Fatalf("Open = %v", err)
	}
	if _, err := OpenAnyFormat(dir, ""); fail.CodeOf(err) != fail.Format {
		t.Fatalf("OpenAnyFormat = %v", err)
	}
}

func ptr(s string) *string { return &s }
