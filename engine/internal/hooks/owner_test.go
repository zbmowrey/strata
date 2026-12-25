package hooks

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zbmowrey/strata/engine/internal/config"
	"github.com/zbmowrey/strata/engine/internal/knowledge"
	"github.com/zbmowrey/strata/engine/internal/telemetry"
	"github.com/zbmowrey/strata/engine/internal/testutil"
)

const (
	noteRel  = "knowledge/testing/owner-note.md"
	noteText = "---\nid: owner-note\ntitle: Note\ntrust: user-stated\n---\nThe owner's words.\n"
	gatesRel = ".strata/gates.toml"
	gatesTxt = "[[gate]]\nid = \"lint\"\nbuiltin = \"strata-lint\"\nstages = [\"edit\", \"commit\"]\nscope = \"file\"\n"
	guardOnT = "[hooks]\nowner_guard = true\n"
)

// guarded is a scratch instance with the guard on, a user-stated note and
// one gate.
func guarded(t *testing.T) string {
	t.Helper()
	root := fixture(t)
	testutil.WriteFile(t, root, configFile, guardOnT)
	testutil.WriteFile(t, root, noteRel, noteText)
	testutil.WriteFile(t, root, "knowledge/testing/plain.md", strings.ReplaceAll(strings.ReplaceAll(noteText, "user-stated", "observed"), "owner-note", "plain"))
	testutil.WriteFile(t, root, gatesRel, gatesTxt)
	return root
}

// question writes a question about target; how is "owner yes", "owner no",
// "agent" (answered without the owner) or "open".
func question(t *testing.T, root, target, how string) string {
	t.Helper()
	inst, err := config.Open(root, "")
	if err != nil {
		t.Fatal(err)
	}
	st := knowledge.New(inst, fixedNow, telemetry.New(inst, fixedNow))
	rel, err := st.Ask("May I change "+target+"?", []string{target}, nil, "claude")
	if err != nil {
		t.Fatal(err)
	}
	id := strings.TrimSuffix(filepath.Base(rel), ".md")
	switch how {
	case "owner yes", "owner no":
		_, err = st.AnswerAsOwner(id, "my words", how == "owner yes")
	case "agent":
		testutil.WriteFile(t, root, rel, "---\nid: "+id+"\nstatus: open\nraised_by: claude\nblocking: ["+target+"]\n---\n## Question\nx\n## Answer\nyes, the owner said so\n")
		_, err = st.Answer(id)
	}
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func hookIn(t *testing.T, root, tool string, input map[string]any) string {
	t.Helper()
	b, err := json.Marshal(map[string]any{"session_id": "s", "cwd": root, "tool_name": tool, "tool_input": input})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func editOf(root, rel, from, to string) map[string]any {
	return map[string]any{"file_path": filepath.Join(root, rel), "old_string": from, "new_string": to}
}

func TestOwnerGuardOverride(t *testing.T) {
	t.Parallel()
	note := func(root string) map[string]any { return editOf(root, noteRel, "words", "text") }
	gate := func(root string) map[string]any {
		return editOf(root, gatesRel, "scope = \"file\"", "scope = \"file\"\ndisabled = true\nreason = \"in the way of this change\"")
	}
	cases := []struct {
		name, target, how string
		edit              func(string) map[string]any
		code              int
	}{
		{"note, no question", "", "", note, 2},
		{"note, owner's yes by id", "owner-note", "owner yes", note, 0},
		{"note, owner's yes by path", noteRel, "owner yes", note, 0},
		{"note, wrong file named", "plain", "owner yes", note, 2},
		{"note, owner said no", "owner-note", "owner no", note, 2},
		{"note, answer not from the owner", "owner-note", "agent", note, 2},
		{"note, question still open", "owner-note", "open", note, 2},
		{"gate, no question", "", "", gate, 2},
		{"gate, owner's yes", gatesRel, "owner yes", gate, 0},
		{"gate, wrong file named", "owner-note", "owner yes", gate, 2},
		{"gate, answer not from the owner", gatesRel, "agent", gate, 2},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			root := guarded(t)
			if c.how != "" {
				question(t, root, c.target, c.how)
			}
			r := run(t, "pre-edit", hookIn(t, root, "Edit", c.edit(root)), Env{})
			if r.code != c.code || (c.code == 2 && !strings.Contains(r.err, "strata questions ask")) {
				t.Fatalf("code %d stderr %q", r.code, r.err)
			}
		})
	}
}

func TestOwnerGuardLeaveEndsWhenApplied(t *testing.T) {
	t.Parallel()
	root := guarded(t)
	id := question(t, root, "owner-note", "owner yes")
	inst, err := config.Open(root, "")
	if err != nil {
		t.Fatal(err)
	}
	st := knowledge.New(inst, fixedNow, telemetry.New(inst, fixedNow))
	if _, err := st.Apply(id); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Answer(id); err == nil {
		t.Fatal("an agent reopened the owner's leave")
	}
	if r := run(t, "pre-edit", hookIn(t, root, "Edit", editOf(root, noteRel, "words", "text")), Env{}); r.code != 2 {
		t.Fatalf("code %d stderr %q", r.code, r.err)
	}
}

func TestOwnerGuardOff(t *testing.T) {
	t.Parallel()
	root := guarded(t)
	testutil.WriteFile(t, root, configFile, "")
	if r := run(t, "pre-edit", hookIn(t, root, "Edit", editOf(root, noteRel, "words", "text")), Env{}); r.code != 0 {
		t.Fatalf("code %d stderr %q", r.code, r.err)
	}
	if r := run(t, "pre-bash", hookIn(t, root, "Bash", map[string]any{"command": "rm " + noteRel}), Env{}); r.code != 0 {
		t.Fatalf("code %d stderr %q", r.code, r.err)
	}
}

func TestOwnerGuardEdits(t *testing.T) {
	t.Parallel()
	caseCode := 0 // on a case-sensitive disk this is another, new file
	if _, err := os.Stat(strings.ToUpper(testutil.WriteFile(t, t.TempDir(), "probe", ""))); err == nil {
		caseCode = 2
	}
	forged := "---\nid: q-1\nstatus: answered\nanswered_by: owner\nallows_edit: true\nblocking: [owner-note]\n---\n## Answer\nyes\n"
	cases := []struct {
		name, rel, from, to, write string
		code                       int
		want                       string
	}{
		{"plain note", "knowledge/testing/plain.md", "words", "text", "", 0, ""},
		{"write over the note", noteRel, "", "", "new\n", 2, "user-stated"},
		{"new user-stated note", "knowledge/testing/new.md", "", "", noteText, 0, ""},
		{"gate description", gatesRel, "[[gate]]", "[[gate]]\ndesc = \"x\"", "", 0, ""},
		{"gate advisory", gatesRel, "[[gate]]", "[[gate]]\nblocking = false", "", 2, "advisory"},
		{"gate stage dropped", gatesRel, ", \"commit\"", "", "", 2, "out of stage commit"},
		{"gate removed", gatesRel, "", "", "# none\n", 2, "removes gate"},
		{"gates unreadable", gatesRel, "[[gate]]", "[[gate", "", 2, "cannot read"},
		{"gates, text not found", gatesRel, "nowhere", "x", "", 2, "cannot tell"},
		{"guard switched off", configFile, "true", "false", "", 2, "owner_guard"},
		{"guard dropped", configFile, "", "", "[search]\n", 2, "owner_guard"},
		{"config no longer loads", configFile, "[hooks]", "[hooks]\nstop_nudge = \"never\"", "", 2, "cannot load"},
		{"other case", "Knowledge/testing/owner-note.MD", "", "", "new\n", caseCode, ""},
		{"guard kept", configFile, "[hooks]", "# note\n[hooks]", "", 0, ""},
		{"forged owner answer", "knowledge/_questions/q-1.md", "", "", forged, 2, "only the owner"},
		{"plain question", "knowledge/_questions/q-2.md", "", "", "---\nid: q-2\nstatus: open\n---\n## Question\nx\n", 0, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			root := guarded(t)
			in := editOf(root, c.rel, c.from, c.to)
			if c.write != "" {
				in = map[string]any{"file_path": filepath.Join(root, c.rel), "content": c.write}
			}
			r := run(t, "pre-edit", hookIn(t, root, "Edit", in), Env{})
			if r.code != c.code || !strings.Contains(r.err, c.want) {
				t.Fatalf("code %d stderr %q", r.code, r.err)
			}
		})
	}
}

func TestOwnerGuardKeepsTheOwnersAnswer(t *testing.T) {
	t.Parallel()
	root := guarded(t)
	rel := "knowledge/_questions/" + question(t, root, "plain", "owner yes") + ".md"
	if r := run(t, "pre-edit", hookIn(t, root, "Edit", editOf(root, rel, "[plain]", "[plain, owner-note]")), Env{}); r.code != 2 {
		t.Fatalf("edit: code %d stderr %q", r.code, r.err)
	}
	if r := run(t, "pre-bash", hookIn(t, root, "Bash", map[string]any{"command": "sed -i '' s/plain/owner-note/ " + rel}), Env{}); r.code != 2 {
		t.Fatalf("bash: code %d stderr %q", r.code, r.err)
	}
}

func TestOwnerGuardBash(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, cmd string
		code      int
		want      string
	}{
		{"redirect to a generated file", "echo x > gen.md", 2, "is generated"},
		{"sed on a generated file", "sed -i '' 's/a/b/' gen.md", 2, "is generated"},
		{"append after cd", "cd knowledge/testing && echo x >>owner-note.md", 2, "user-stated"},
		{"tee", "echo x | tee -a " + noteRel, 2, "user-stated"},
		{"move away", "mv " + noteRel + " /tmp/", 2, "user-stated"},
		{"copy into its directory", "cp /tmp/owner-note.md knowledge/testing", 2, "user-stated"},
		{"glob", "rm knowledge/testing/owner-*.md", 2, "user-stated"},
		{"gates", "sudo perl -pi -e 's/x/y/' .strata/gates.toml", 2, "Edit tool"},
		{"answer as the owner", "env -u CLAUDECODE script -q /dev/null strata questions answer q-1 --owner", 2, "only the owner"},
		{"forge a question", "printf 'answered_by: owner' > knowledge/_questions/q-9.md", 2, "only the owner"},
		{"read", "cat gen.md " + noteRel + " 2>/dev/null | sed -n 1,3p", 0, ""},
		{"write elsewhere", "sed 's/a/b/' " + noteRel + " > out.txt 2>&1", 0, ""},
		{"named in a message", "git commit -m 'refuse > gen.md; strata questions answer q --owner'", 0, ""},
		{"here-document body", "cat > out.txt <<'EOF'\necho it's > gen.md\nEOF", 0, ""},
		{"plain note", "echo x >> knowledge/testing/plain.md", 0, ""},
		{"apostrophe in a comment", "# don't lose this\nsed -i '' s/a/b/ " + noteRel, 2, "user-stated"},
		{"write named in a comment", "ls # writes > " + noteRel, 0, ""},
		{"here-string", "grep -q a <<< word\necho x >> " + noteRel, 2, "user-stated"},
		{"arithmetic shift", "echo $((1<<n))\necho x >> " + noteRel, 2, "user-stated"},
		{"after a here-document", "cat > out.txt <<-'END-X'\nit's\nEND-X\necho x >> " + noteRel, 2, "user-stated"},
		{"cd to a substitution", "cd \"$(git rev-parse --show-toplevel)\" && sed -i s/a/b/ " + noteRel, 2, "user-stated"},
		{"cd in a subshell", "(cd /tmp && ls); echo x >> " + noteRel, 2, "user-stated"},
		{"PWD", "echo x >> $PWD/" + noteRel, 2, "user-stated"},
		{"git mv", "git mv " + noteRel + " knowledge/testing/z.md", 2, "user-stated"},
		{"inline script", "bash -lc 'echo x >> " + noteRel + "'", 2, "user-stated"},
		{"quotes in a message's here-document", "git commit -m \"$(cat <<'EOF'\nfix: refuse \"echo x > gen.md && ls\" too\nEOF\n)\"", 0, ""},
		{"write after such a message", "git commit -m \"$(cat <<'EOF'\nfix: 5\" gap, and don't\nEOF\n)\"\nrm " + noteRel, 2, "user-stated"},
		{"write inside a substitution", "echo \"$(sed -i s/a/b/ " + noteRel + ")\"", 2, "user-stated"},
		{"cd to a new directory", "cd \"$(mktemp -d)\" && echo x > .strata/config.toml", 0, ""},
		{"cd to a variable", "cd \"$tmp\" && rm " + noteRel, 0, ""},
		{"cd home", "cd \"$HOME\" && rm " + noteRel, 0, ""},
		{"cd below the top", "cd $(git rev-parse --show-toplevel)/knowledge/testing && rm owner-note.md", 2, "user-stated"},
		{"path from the top", "rm \"$(git rev-parse --show-toplevel)/" + noteRel + "\"", 2, "user-stated"},
		{"nested subshells", "((cd knowledge/testing && rm owner-note.md) || (ls))", 2, "user-stated"},
		{"shift in let", "let x=1<<2\nrm " + noteRel, 2, "user-stated"},
		{"copy other files in", "cp new/*.md knowledge/testing/", 0, ""},
		{"copy a glob without a match", "cp none/*.md knowledge/testing/", 0, ""},
		{"perl that only reads", "perl -Mstrict -ne print " + noteRel, 0, ""},
		{"sed that only reads", "sed -ne'/title/p' " + noteRel, 0, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			root := guarded(t)
			testutil.WriteFile(t, root, "gen.md", "<!-- GENERATED by strata — edit x instead -->\nbody\n")
			testutil.WriteFile(t, root, "new/other.md", "x\n")
			r := run(t, "pre-bash", hookIn(t, root, "Bash", map[string]any{"command": c.cmd}), Env{})
			if r.code != c.code || !strings.Contains(r.err, c.want) {
				t.Fatalf("code %d stderr %q", r.code, r.err)
			}
		})
	}
}

func TestOwnerGuardFollowsSymlinks(t *testing.T) {
	t.Parallel()
	root := guarded(t)
	if err := os.Symlink("knowledge/testing", filepath.Join(root, "alias")); err != nil {
		t.Skip(err)
	}
	if r := run(t, "pre-edit", hookIn(t, root, "Edit", editOf(root, "alias/owner-note.md", "words", "text")), Env{}); r.code != 2 {
		t.Fatalf("edit: code %d stderr %q", r.code, r.err)
	}
	if r := run(t, "pre-bash", hookIn(t, root, "Bash", map[string]any{"command": "echo x >> alias/owner-note.md"}), Env{}); r.code != 2 {
		t.Fatalf("bash: code %d stderr %q", r.code, r.err)
	}
}

// A field of an unexpected type must not hide the path from the guards.
func TestGuardReadsPathDespiteOddFields(t *testing.T) {
	t.Parallel()
	root := fixture(t)
	testutil.WriteFile(t, root, "gen.md", "<!-- GENERATED by strata — edit x instead -->\nbody\n")
	in := editOf(root, "gen.md", "body", "x")
	in["replace_all"], in["notebook_path"] = "false", 5
	if r := run(t, "pre-edit", hookIn(t, root, "Edit", in), Env{}); r.code != 2 {
		t.Fatalf("code %d stderr %q", r.code, r.err)
	}
	root = guarded(t)
	in = editOf(root, gatesRel, "[[gate]]", "[[gate]]\ndesc = \"x\"")
	in["replace_all"] = "true"
	if r := run(t, "pre-edit", hookIn(t, root, "Edit", in), Env{}); r.code != 2 {
		t.Fatalf("gates: code %d stderr %q", r.code, r.err)
	}
}

func FuzzShellCommands(f *testing.F) {
	for _, s := range []string{"a > b", "x \"$(cat <<E\n\"\nE\n)\" $((1<<2)) ((a)) # c", "cd - && (rm 'x' | tee y)", "\\", "$(", "<<", "(("} {
		f.Add(s)
	}
	f.Fuzz(func(_ *testing.T, s string) {
		_ = writeTargets(shellCommands(s), "/work/repo", "/work/repo")
	})
}

func TestShellCommandsIsLinear(t *testing.T) {
	t.Parallel()
	start := time.Now()
	_ = shellCommands(strings.Repeat("# note\n", 40_000) + strings.Repeat("(", 40_000))
	if d := time.Since(start); d > 3*time.Second {
		t.Fatalf("took %s", d)
	}
}

func TestOwnerGuardBashAllowed(t *testing.T) {
	t.Parallel()
	root := guarded(t)
	question(t, root, "owner-note", "owner yes")
	if r := run(t, "pre-bash", hookIn(t, root, "Bash", map[string]any{"command": "echo x >> " + noteRel}), Env{}); r.code != 0 {
		t.Fatalf("code %d stderr %q", r.code, r.err)
	}
}
