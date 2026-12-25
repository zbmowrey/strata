package knowledge

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/zbmowrey/strata/engine/internal/srcref"
	"github.com/zbmowrey/strata/engine/internal/testutil"
)

// TestStampPatterns: a glob or brace list gets one hash over the files it
// names; --all leaves one alone when a file already changed.
func TestStampPatterns(t *testing.T) {
	t.Parallel()
	s, dir := newStore(t)
	for name, day := range map[string]int{"notes/a.yaml": 1, "notes/b.yaml": 1, "late/a.yaml": 1, "late/b.yaml": 20} {
		at := time.Date(2026, 10, day, 12, 0, 0, 0, time.Local)
		if err := os.Chtimes(testutil.WriteFile(t, dir, name, name+"\n"), at, at); err != nil {
			t.Fatal(err)
		}
	}
	for i := range srcref.MaxSetFiles + 1 {
		testutil.WriteFile(t, dir, fmt.Sprintf("many/%d.txt", i), "x\n")
	}
	rel := stampDoc(t, dir, "stamp-sets", "sources:\n"+
		"  - { kind: file, ref: \"notes/*.yaml\", at: 2026-10-05 }\n"+
		"  - { kind: file, ref: \"notes/{a,b}.yaml\", at: 2026-10-05 }\n"+
		"  - { kind: file, ref: \"late/*.yaml\", at: 2026-10-05 }\n"+
		"  - { kind: file, ref: \"notes/{a,gone}.yaml\", at: 2026-10-05 }\n"+
		"  - { kind: file, ref: \"many/*.txt\", at: 2026-10-05 }\n")
	res := stamp(t, s, StampInput{All: true, KeepDates: true})
	reasons := map[string]string{}
	for _, d := range res.Details {
		if d.Shard == "stamp-sets" {
			reasons[d.Ref] = d.Reason
		}
	}
	if diff := cmp.Diff(map[string]string{"late/*.yaml": SkipDrifted, "notes/{a,gone}.yaml": SkipMissing, "many/*.txt": SkipTooMany}, reasons); diff != "" {
		t.Fatalf("--all skips (-want +got):\n%s", diff)
	}
	got := read(t, dir, rel)
	want := srcref.HashBytes([]byte(srcref.HashBytes([]byte("notes/a.yaml\n")) + "  notes/a.yaml\n" + srcref.HashBytes([]byte("notes/b.yaml\n")) + "  notes/b.yaml\n"))
	if strings.Count(got, want) != 2 || strings.Count(got, "xxh3:") != 2 {
		t.Errorf("want %s on both notes refs only:\n%s", want, got)
	}
	testutil.WriteFile(t, dir, "notes/c.yaml", "new\n")
	if res := stamp(t, s, StampInput{All: true, MissingOnly: false, KeepDates: true}); res.Skipped[SkipDrifted] != 2 || res.Stamped != 0 {
		t.Errorf("a new match of a hashed glob is drift: %+v", res)
	}
	if res := stamp(t, s, StampInput{IDs: []string{"stamp-sets"}}); res.Stamped != 3 {
		t.Errorf("by id: %+v", res)
	}
}
