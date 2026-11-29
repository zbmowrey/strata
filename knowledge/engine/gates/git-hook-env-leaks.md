---
id: git-hook-env-leaks
title: "Git hooks export GIT_INDEX_FILE to child processes"
summary: "Commands run from a git hook inherit GIT_DIR/GIT_INDEX_FILE; git calls on other repos must drop them."
type: gotcha
tags: [engine, git, gates]
status: active
trust: verified
created: 2026-11-08
updated: 2026-11-28
sources:
  - { kind: file, ref: "engine/internal/garden/session.go", at: 2026-11-08 }
  - { kind: file, ref: "engine/internal/testutil/gitenv.go", at: 2026-11-28 }
applies_to: ["engine/internal/garden/**", "engine/internal/testutil/**"]
---
## Symptom
Garden tests failed only under the pre-commit hook: `fatal: .git/index: index file open failed: Not a directory`.
## Cause
The hook's `GIT_INDEX_FILE` leaked into `git worktree add` in a temp repo. With the
`strata check --staged` pre-commit hook, the go-test gate ran every package's tests with the hook's
`GIT_DIR` set: helpers that `git init`/`git commit` in temp dirs set `core.bare = true` in the real
repository's config and committed fixtures onto the current branch (2026-11-28).
## Fix
`cleanGitEnv` strips GIT_DIR, GIT_INDEX_FILE, GIT_WORK_TREE, GIT_PREFIX, GIT_OBJECT_DIRECTORY, GIT_COMMON_DIR.
Test binaries: `testutil`'s `init` unsets the same variables, so every package whose tests import it
is safe. A cached gate result from a leaked run replays until `.strata/cache/gates/` is cleared.
