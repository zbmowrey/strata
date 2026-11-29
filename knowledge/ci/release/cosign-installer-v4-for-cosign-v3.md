---
id: cosign-installer-v4-for-cosign-v3
title: "cosign v3 needs cosign-installer v4+"
summary: "sigstore/cosign-installer v3.x fetches a .sig asset cosign v3 no longer publishes (curl exit 22); use installer v4+."
type: gotcha
tags: [ci, release, sigstore, cosign]
status: active
trust: observed
created: 2026-11-28
updated: 2026-11-28
sources:
  - { kind: session, ref: "203e40da-0b46-4730-812b-229400a5d05e", at: 2026-11-22 }
  - { kind: file, ref: ".github/workflows/release.yml", at: 2026-11-22 }
---
## Symptom
The first v0.1.7 release run failed while installing cosign, with curl exit 22.
## Cause
`sigstore/cosign-installer` v3.x downloads a detached `.sig` asset, and cosign v3 releases no
longer publish it.
## Fix
Use cosign-installer v4 or later: v4.1.3 installs cosign v3.1.4 (`release.yml`, PR #26).

See also [[scorecard-sast-and-branch-protection]].
