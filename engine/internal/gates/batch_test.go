package gates

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/zbmowrey/strata/engine/internal/telemetry"
)

// 6,000 names of about 210 bytes are more than any ARG_MAX of 1 MiB.
func TestFileGateChecksAListLongerThanArgMax(t *testing.T) {
	t.Parallel()
	const count = 6000
	content := map[string]string{}
	var files []string
	for i := range count {
		name := fmt.Sprintf("%s%05d.txt", strings.Repeat("n", 200), i)
		content[name] = "ok\n"
		files = append(files, name)
	}
	last := files[count-1]
	content[last] = "BAD thing\n"
	inst, _ := repo(t, content)
	bin, counter := countingGrep(t, "BAD")
	cfg := cfgOf(t, `
[[gate]]
id = "bad"
stages = ["stop"]
cmd = ["`+bin+`", "{targets}"]
parser = "lines"
`)
	r := &Runner{Inst: inst, Cfg: cfg, Tel: telemetry.New(inst, nil)}
	rep, err := r.Run(context.Background(), Request{Stage: StageStop, Files: files})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Blocking) != 1 || rep.Blocking[0].File != last {
		t.Fatalf("blocking = %+v, advisory = %+v", rep.Blocking, rep.Advisory)
	}
	if n := runs(t, counter); n < 2 {
		t.Errorf("tool ran %d times, want several batches", n)
	}
}

// longNames makes n files whose names together need several batches, with the
// given names sorted among them, and returns every name.
func longNames(content map[string]string, n int) []string {
	for i := range n {
		content[fmt.Sprintf("m%s%04d.txt", strings.Repeat("n", 200), i)] = "ok\n"
	}
	return sortedKeys(content)
}

func TestBatchesHandOverOddNamesUnchanged(t *testing.T) {
	t.Parallel()
	odd := []string{"-dash.txt", "--flag", "a b.txt", "new\nline.txt", "z trailing\n", "z$(x)`'\".txt", "z*.txt", "zé漢.txt"}
	content := map[string]string{}
	for _, name := range odd {
		content[name] = "ok\n"
	}
	files := longNames(content, 1500)
	inst, _ := repo(t, content)
	seen := filepath.Join(t.TempDir(), "seen")
	cfg := cfgOf(t, `
[[gate]]
id = "names"
stages = ["stop"]
cmd = ["`+tool(t, "names", `printf '%s\0' "$@" >> '`+seen+`'`)+`", "{targets}"]
`)
	r := &Runner{Inst: inst, Cfg: cfg, Tel: telemetry.New(inst, nil)}
	if rep, err := r.Run(context.Background(), Request{Stage: StageStop, Files: files}); err != nil || rep.Blocked() {
		t.Fatalf("report = %+v, err = %v", rep, err)
	}
	raw, err := os.ReadFile(seen)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Split(strings.TrimSuffix(string(raw), "\x00"), "\x00"); !slices.Equal(got, files) {
		t.Errorf("the tool got %d names, want the %d selected ones unchanged", len(got), len(files))
	}
}

// One bad batch decides the status, keeps the other batches' findings and is
// never cached.
func TestOneBadBatchIsNotAPass(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct{ bad, status string }{
		"crash":   {"exit 3", StatusError},
		"killed":  {"kill -9 $$", StatusError},
		"timeout": {"exec sleep 30", StatusTimeout},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			content := map[string]string{"a-first.txt": "ok\n", "z-last.txt": "BAD thing\n"}
			files := longNames(content, 1500)
			inst, _ := repo(t, content)
			counter := filepath.Join(t.TempDir(), "count")
			bin := tool(t, "check", "echo run >> '"+counter+"'\ncase \"$1\" in a-first.txt) "+tc.bad+";; esac\ngrep -Hn BAD \"$@\"\nexit 0")
			cfg := cfgOf(t, `
[[gate]]
id = "bad"
stages = ["stop"]
cmd = ["`+bin+`", "{targets}"]
parser = "lines"
timeout = "5s"
`)
			r := &Runner{Inst: inst, Cfg: cfg, Tel: telemetry.New(inst, nil)}
			var before int
			for range 2 {
				rep, err := r.Run(context.Background(), Request{Stage: StageStop, Files: files})
				if err != nil {
					t.Fatal(err)
				}
				if got := rep.Gates[0].Status; got != tc.status {
					t.Errorf("status = %s, want %s", got, tc.status)
				}
				if !slices.ContainsFunc(rep.Blocking, func(f findingT) bool { return f.File == "z-last.txt" }) {
					t.Errorf("the last batch's finding is missing: %+v", rep.Blocking)
				}
				n := runs(t, counter)
				if n-before < 2 {
					t.Errorf("tool ran %d times, want every batch and no cached result", n-before)
				}
				before = n
			}
		})
	}
}

func TestBatchesKeepEveryTargetInOrder(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("x", 50)
	in := []string{"a", "b", long, "c", "d"}
	got := batches(in, 20)
	if want := 3; len(got) != want {
		t.Fatalf("batches = %d, want %d: %q", len(got), want, got)
	}
	if !slices.Equal(slices.Concat(got...), in) {
		t.Errorf("targets changed: %q", got)
	}
}
