---
id: secrets-gate-scans-ignored-files
title: "The secrets gate scans gitignored files"
summary: "gitleaks dir . walks the whole working tree, gitignored paths included: slow on big trees and false positives from local-only files."
type: gotcha
tags: [engine, gates, gitleaks, secrets]
status: active
trust: observed
created: 2026-11-28
updated: 2026-12-02
sources:
  - { kind: session, ref: "a097b4df-26bb-4df3-b101-cb4e18673675", at: 2026-11-15 }
  - { kind: file, ref: "engine/internal/scaffold/templates/gates/security.toml", at: 2026-11-28 }
  - { kind: file, ref: ".strata/garden/runs/20261122-1033/salvage-a3.patch", at: 2026-11-28 }
---
## Symptom
- hockey-pool (2026-11-15): the gate took 3m43s over `.venv` and data dirs and timed out.
- strata (2026-11-28): `secrets/generic-api-key` blocked commits in the main checkout. It flagged
  a `go.sum` hash inside the gitignored salvage patch of a lost garden run
  (`.strata/garden/runs/*/salvage-*.patch`). CI and clean worktrees passed.
## Cause
The scaffolded gate runs `gitleaks dir {targets}` with `scope = "repo"`, which walks the working
tree and ignores `.gitignore`.
## Fix
- Now: commit from a clean worktree, or allowlist the paths in `.gitleaks.toml`.
- Engine: scan only `git ls-files -co --exclude-standard`, or generate the allowlist from
  `.gitignore`.
- Engine (v0.1.22): the results-cache key of repo-scope gates now covers ignored files too (a
  stale cached secrets result replayed findings for a removed `.env` in know, 2026-12-02), and
  findings under strata's derived data (every path of the generated `strata:local` `.gitignore`
  block: `.strata/cache/`, `telemetry/`, `index.db*`, `session/`, `garden/`, `bin/`,
  `cargo-target/`, `worktrees/`, the locks, `scripts/.venv/`, `scripts/**/target/`) are
  dropped. User files such as `.env` and `knowledge/_private/` are still scanned. Repo-scope
  findings in files outside the gate's `applies_to`/`exclude` are dropped as well.

See also [[gitleaks-report-path-dash]].
