package bench

import (
	"reflect"
	"testing"
)

// The forms that hid a read before (ERG-2494), and near misses that read
// nothing.
func TestShellReadSeesHiddenReads(t *testing.T) {
	t.Parallel()
	pattern := parsePattern(shellRead)
	for line, want := range map[string]bool{
		// python -c
		`python -c "print(open('a.py').read())"`:                             true,
		`python3 -I -c 'import json; print(json.load(open("a.json")))'`:      true,
		`uvx x; /usr/bin/python3.12 -Ic "print(open(\"a.py\").read())"`:      true,
		`python -c "from pathlib import Path; print(Path('a').read_text())"`: true,
		`ls | python3 -c "print(open('a.py').read())"`:                       true,
		`python -c "s = open('a.py').read(); open('b.py', 'w').write(s)"`:    true,
		`python -c "print(1 + 1)"`:                                           false,
		`python -c "import json, sys; json.load(sys.stdin)"`:                 false,
		`python -c "print(open(0).read())"`:                                  false,
		`python -c "open('b.py', 'w').write('x')"`:                           false,
		`python -c "open(os.path.join(d, 'b'), mode='wb').write(b'')"`:       false,
		`python -c "Path('b').open('a').write('x')"`:                         false,
		`python scripts/tidy.py -c "open('a')"`:                              false,
		`python -m pytest -q`:                                                false,
		`python`:                                                             false,

		// timeout, env and other wrappers with options
		"timeout -k 5 10 cat a.py":                    true,
		"timeout -s KILL 10s cat a.py":                true,
		"timeout --signal=KILL --foreground 9 cat a":  true,
		"timeout --kill-after 5 10 env -i cat a.py":   true,
		"env -u HOME cat a.py":                        true,
		"env --unset HOME LC_ALL=C grep -n pool a.py": true,
		"nohup nice -n 5 cat a.py":                    true,
		"timeout -k 5 10 make test":                   false,
		"timeout 5":                                   false,
		"env -u cat make":                             false,
		"env":                                         false,
		"command cat a.py":                            true,
		"command -v cat":                              false,

		// git
		"git -c color.ui=never grep pool":        true,
		"git --no-pager -C . -c a.b=c grep pool": true,
		"git --git-dir .git grep pool":           true,
		"'git' 'grep' pool":                      true,
		"git -c user.name=x commit -m grep":      false,
		"git -c x=y commit":                      false,
		"git -C grep status":                     false,
		"git":                                    false,

		// xargs: its input names the files, a heredoc too
		"xargs cat <<EOF\na.py\nEOF":               true,
		"xargs -0n 1 -I {} cat {} <<'EOF'\na\nEOF": true,
		"ls *.py | xargs -n1 timeout -k 1 5 cat":   true,
		"xargs <<EOF cat\na.py\nEOF":               true,
		"xargs cat<<EOF\na.py\nEOF":                true,
		"cat<<EOF\nx\nEOF":                         false,
		"cat << EOF\nx\nEOF":                       false,
		"xargs rm <<EOF\ncat a.py\nEOF":            false,
		"ls | xargs":                               false,

		// quoting, substitutions, heredocs, pipes
		`grep -c '<<<<' a.py`:                        true,
		`\cat a.py`:                                  true,
		"diff <(cat a.py) b.py":                      true,
		"echo $(ls) $(cat a.py)":                     true,
		"T=$(cmux tree --json)":                      false,
		"cat <<EOF\nx\nEOF":                          false,
		"git commit -m \"$(cat <<'EOF'\nx\nEOF\n)\"": false,
		"strata show x | (head -5)":                  false,
		"echo cat a.py":                              false,
		"echo '$(cat a.py)'":                         false,

		// ls names files and shows nothing of them
		"ls -la src": false,
	} {
		c := Call{Name: "Bash", Input: map[string]any{"command": line}}
		if got := pattern.matches(c); got != want {
			t.Errorf("%q: read = %v, want %v", line, got, want)
		}
	}
}

func TestCommandWords(t *testing.T) {
	t.Parallel()
	got := commandWords(`a=$(cat 'b c' "d\"e" ) f\ g "" (h) <(i) << 'EOF' '<<j' k<<-X l`)
	want := []shellWords{
		{words: []string{"a=$", "f g", "", "h", "<", "<<j", "k", "l"}, fed: true},
		{words: []string{"cat", "b c", `d"e`}},
		{words: []string{"i"}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%+v, want %+v", got, want)
	}
}
