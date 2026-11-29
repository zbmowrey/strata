---
id: baseline-keeps-deleted-files
title: "The baseline ratchet keeps entries for deleted files"
summary: "Baseline pruning only covers files a run touched, so entries for deleted files linger; a repo-scope check should drop them."
type: gotcha
tags: [engine, gates, baseline]
status: active
trust: observed
created: 2026-11-28
updated: 2026-11-28
sources:
  - { kind: session, ref: "a097b4df-26bb-4df3-b101-cb4e18673675", at: 2026-11-15 }
---
## Symptom
In hockey-pool (2026-11-15), baseline entries for deleted files (`hockeypool/wiki.py`,
`scripts/relay_server.py`) never went away.
## Cause
The ratchet prunes entries only for files the run covered. A deleted file is never covered.
## Fix
Engine: in a repo-scope check (`--all`), drop entries whose file no longer exists.

See also [[python-scaffold-gaps]].
