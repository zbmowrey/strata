// Package gitenv scrubs the variables git exports to its hooks from a child
// process environment. A strata command run from a git hook (the pre-commit
// hook runs `strata check --staged`) inherits GIT_DIR, GIT_INDEX_FILE and
// friends; a git child started in another repository (a garden worktree,
// a temporary eval fixture) would otherwise act on the hook's repository
// (knowledge: git-hook-env-leaks).
package gitenv

import "strings"

// Vars lists the repository-locating variables git exports to hooks.
var Vars = []string{"GIT_DIR", "GIT_INDEX_FILE", "GIT_WORK_TREE", "GIT_PREFIX", "GIT_OBJECT_DIRECTORY", "GIT_COMMON_DIR"}

// Clean returns env without Vars. The input is not modified.
func Clean(env []string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		k, _, _ := strings.Cut(kv, "=")
		if !isVar(k) {
			out = append(out, kv)
		}
	}
	return out
}

func isVar(k string) bool {
	for _, v := range Vars {
		if k == v {
			return true
		}
	}
	return false
}
