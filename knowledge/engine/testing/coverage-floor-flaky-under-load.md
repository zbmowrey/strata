---
id: coverage-floor-flaky-under-load
title: "Per-package coverage can dip below 80% under load"
summary: "covercheck failed once in a goreleaser before-hook, then passed 5 standalone runs; index, corpus and cli sit near the floor."
type: gotcha
tags: [engine, testing, coverage, release]
status: active
trust: observed
created: 2026-11-28
updated: 2026-11-28
sources:
  - { kind: session, ref: "17c2c802-c35e-441e-b738-5a19d648a2dc", at: 2026-11-14 }
  - { kind: file, ref: "engine/tools/covercheck/main.go", at: 2026-11-28 }
---
## Symptom
On 2026-11-14, the v0.1.4 goreleaser before-hook (`just check`, then `just test`) failed covercheck
once. Five standalone runs passed, and rerunning goreleaser on the same tag passed. The failing
package wasn't recorded.
## Cause
Unconfirmed: probably load-dependent test paths. The packages nearest the floor were `index`
(80.7%), `corpus` (81.4%) and `cli` (81.5%).
## Fix
- Raise those packages' margins. covercheck prints each package's percentage, so keep the full log
  of a release run.
- Recovery when the tags are already pushed:
  `GITHUB_TOKEN=$(gh auth token) GORELEASER_CURRENT_TAG=vX goreleaser release --clean`.

See also [[bench-tests-load-independent]].
