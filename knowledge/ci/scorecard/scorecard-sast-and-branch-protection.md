---
id: scorecard-sast-and-branch-protection
title: "OpenSSF Scorecard: SAST credit and branch-protection tiers"
summary: "Scorecard credits SAST only as GitHub checks (not semgrep in just check); branch protection scores by tiers, stopping at the first gap."
type: gotcha
tags: [ci, scorecard, security, github]
status: active
trust: observed
created: 2026-11-28
updated: 2026-11-28
sources:
  - { kind: session, ref: "203e40da-0b46-4730-812b-229400a5d05e", at: 2026-11-22 }
  - { kind: url, ref: "https://github.com/ossf/scorecard/blob/v5.7.0/checks/evaluation/branch_protection.go", at: 2026-11-22 }
---
## SAST
Scorecard credits only recognised SAST tools that run as GitHub check runs or workflows, such as
CodeQL or the semgrep action uploading SARIF. Semgrep inside `just check` gated every commit, yet
the baseline scored 0/30 commits. Adding `.github/workflows/codeql.yml` fixed it (PR #18).
## Branch protection
Scoring is tiered and stops at the first incomplete tier:
- **Tier 2:** at least 1 review, PRs required, up-to-date branches, and approval of the last push.
- **Tier 4:** at least 2 reviews, plus code-owner review.
- **Tier 5:** the only tier that checks that admins can't bypass.

Bypass actors cost only tier 5. Scorecard merges all rulesets, so a solo maintainer can reach 9
with two rulesets: a review ruleset admins can bypass, and a CI ruleset with no bypass. That is
the `just merge` split (`--admin`). Source: `checks/evaluation/branch_protection.go` and
`clients/githubrepo/branches.go` (v5.7.0).

See also [[cosign-installer-v4-for-cosign-v3]].
