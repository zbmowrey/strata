---
id: garden-worktree-missing-env
title: "Garden worktrees lack the project's tool environment"
summary: "A fresh garden worktree has no .venv or node_modules, so env-dependent gates (pyright, osv-scanner) report noise there."
type: gotcha
tags: [engine, garden, gates, python]
status: active
trust: observed
created: 2026-11-28
updated: 2026-11-28
sources:
  - { kind: session, ref: "a097b4df-26bb-4df3-b101-cb4e18673675", at: 2026-11-15 }
---
## Symptom
Seen in hockey-pool's first `/garden` (2026-11-15):
- pyright reports import errors instead of real findings.
- osv-scanner (the deps gate) says "No package sources found", although it passes in the main
  checkout.
## Cause
- `.venv` is gitignored, so `git worktree add` doesn't create it.
- osv-scanner appears to honor the main repo's `.gitignore`, which ignores `.strata/worktrees/`.
## Fix
- Now: run `uv sync` (or `pnpm install`) in the worktree before verifying, or treat those gates'
  results there as unreliable.
- Engine: have `garden start` run the profile's environment setup, or run the gates with the main
  tree's environment.

See also [[garden-flow-engine-helpers]], [[python-scaffold-gaps]].
