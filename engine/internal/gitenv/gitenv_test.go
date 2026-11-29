package gitenv

import (
	"slices"
	"testing"
)

func TestClean(t *testing.T) {
	t.Parallel()
	in := []string{"PATH=/bin", "GIT_DIR=/repo/.git", "GIT_INDEX_FILE=/repo/.git/index", "GIT_AUTHOR_NAME=a", "GIT_WORK_TREE=/repo", "HOME=/h", "GIT_COMMON_DIR=x", "GIT_PREFIX=", "GIT_OBJECT_DIRECTORY=o"}
	orig := slices.Clone(in)
	got := Clean(in)
	want := []string{"PATH=/bin", "GIT_AUTHOR_NAME=a", "HOME=/h"}
	if !slices.Equal(got, want) {
		t.Fatalf("Clean = %v, want %v", got, want)
	}
	if !slices.Equal(in, orig) {
		t.Fatal("Clean modified its input")
	}
}
