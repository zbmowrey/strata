package testutil

import "os"

// GitHookEnv lists the variables git exports to hooks. A test that runs git
// in a temporary repository while `go test` runs from a git hook (the
// engine's pre-commit hook runs `strata check --staged`, whose go-test
// gate runs `go test`) would otherwise point git at the repository being
// committed: `git init` there flips core.bare and `git commit` lands
// fixture commits on the current branch (knowledge: git-hook-env-leaks).
var GitHookEnv = []string{"GIT_DIR", "GIT_INDEX_FILE", "GIT_WORK_TREE", "GIT_PREFIX", "GIT_OBJECT_DIRECTORY", "GIT_COMMON_DIR"}

// Every test binary that uses testutil drops git's hook environment before
// any test runs, so no helper can leak it into git.
func init() {
	for _, k := range GitHookEnv {
		_ = os.Unsetenv(k)
	}
}
