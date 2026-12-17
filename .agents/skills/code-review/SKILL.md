---
name: code-review
description: Review a local Keystone application or Harness diff for correctness, security and maintainability without editing or publishing.
---

# Code review

Use this workflow for a standalone requested review. Read
[`REVIEW_GUIDELINES.md`](../../REVIEW_GUIDELINES.md). Determine whether the
scope is unstaged, staged, a branch diff or a supplied patch. Include
untracked files only when they belong to the requested change, and derive the
base ref instead of assuming a branch name.

Read changed files with callers, tests, manifests and owning requirements. For
product behavior, read `../keystone-validation/SKILL.md` and only the affected
scenario sections. For Harness changes, check routing, authority, reference
resolution, current-state claims and canonical role/adapter parity.

Report only high-confidence findings with category, severity, trigger,
consequence and remedy. Include no-change behavior, missing patch/base
context and unavailable tools when they affect the verdict. Do not silently
fix files, post comments, approve, merge, push, publish a review or call live
providers as part of this workflow.
