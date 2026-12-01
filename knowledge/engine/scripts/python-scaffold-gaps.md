---
id: python-scaffold-gaps
title: "Python script scaffold gaps (seen on 0.1.5)"
summary: "Python-profile scaffolds fail their own gates: pytest name collisions, unformatted lib, no py-types module (the needless justification TODO is fixed in 0.1.21)."
type: gotcha
tags: [engine, scripts, python, scaffold]
status: active
trust: observed
created: 2026-11-28
updated: 2026-12-01
sources:
  - { kind: session, ref: "a097b4df-26bb-4df3-b101-cb4e18673675", at: 2026-11-15 }
  - { kind: file, ref: "engine/internal/scaffold/templates/scripts/python/script.yaml.tmpl", at: 2026-11-28 }
  - { kind: file, ref: "engine/internal/scaffold/templates/gates/python.toml", at: 2026-11-28 }
  - { kind: file, ref: "engine/internal/scripts/scaffold.go", at: 2026-12-01 }
---
## Symptom
hockey-pool on 0.1.5 (2026-11-15). Each of these was still open on main on 2026-11-28:
- **pytest collisions.** Every Python script is `<dir>/main.py` plus `<dir>/test_main.py`. Once
  there are two scripts, a single pytest run over `scripts/` fails at collection.
- **A needless TODO (fixed in 0.1.21).** `script.yaml.tmpl` always wrote a `runtime_justification`
  TODO, even when `[scripts] default_runtime = "python"`. Every runtime's scaffold now writes it
  only when the runtime differs from the default (D-041).
- **Unformatted lib.** The generated `scripts/lib/py/strata_lib` files (`cli.py`, `out.py`,
  `proc.py`) aren't ruff-formatted, so `py-fmt` fails on fresh code.
- **No module for py-types.** The gate has no `module = "pyproject.toml"`, so `scripts/`, which is
  its own uv module, is checked with the root config. `strata_lib` and `pytest` don't resolve.
## Fix
- **What hockey-pool did:**
  - pytest: `--import-mode=importlib` plus a conftest that points `main` at each test's directory.
  - py-types: added `module`.
- **Engine:**
  - Ship that conftest.
  - Ruff-format the lib templates.
  - Add `module` to py-types.

See also [[garden-worktree-missing-env]], [[baseline-keeps-deleted-files]].
