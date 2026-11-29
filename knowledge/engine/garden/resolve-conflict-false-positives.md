---
id: resolve-conflict-false-positives
title: "resolve-conflict flags complementary question shards"
summary: "The conflict heuristic matches shared tags plus question titles, so complementary analysis shards become false contradictions."
type: gotcha
tags: [engine, garden, conflicts]
status: active
trust: observed
created: 2026-11-28
updated: 2026-11-28
sources:
  - { kind: session, ref: "a097b4df-26bb-4df3-b101-cb4e18673675", at: 2026-11-15 }
---
## Symptom
hockey-pool (2026-11-15) got 7 `resolve-conflict` tasks among Kucherov analysis shards ("Is X
fair?" vs "Is Y more than chance?"). All of them were complementary, with matching figures.
## Cause
The heuristic fires on shared tags plus question-style titles. The task evidence carried only the
titles.
## Fix
- Now: mark each pair `compatible_with` so it stays resolved.
- Engine: require a shared numeric or entity claim with opposing values.

See also [[garden-flow-engine-helpers]].
