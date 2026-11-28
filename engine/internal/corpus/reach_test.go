package corpus

import "testing"

func TestReach(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		kind       Kind
		role       string
		wiki, refs bool
	}{
		{Shard, "", true, false},
		{Playbook, "", true, true},
		{Project, "project", true, true},
		{Project, "plan", true, false},
		{Script, "", false, true},
		{Hub, "", false, false},
		{Inbox, "", false, false},
		{Question, "", false, false},
	} {
		if w, r := Reach(tc.kind, tc.role); w != tc.wiki || r != tc.refs {
			t.Errorf("%s/%s: (%v, %v), want (%v, %v)", tc.kind, tc.role, w, r, tc.wiki, tc.refs)
		}
	}
}
