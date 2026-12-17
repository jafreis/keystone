---
name: fix
description: Diagnose and repair a reproducible Keystone defect with proportionate regression evidence.
---

# Defect repair

Use this workflow for a reproducible defect or failed acceptance condition.

1. Read `AGENTS.md`, the relevant sections of
   [`docs/SPEC.md`](../../../docs/SPEC.md) and [`docs/PLAN.md`](../../../docs/PLAN.md),
   the current diff and the actual manifests.
2. Capture the smallest reproducible input, observed result, expected result
   and affected phase. Distinguish an implementation defect from missing
   evidence, an unavailable dependency or an unresolved product decision.
3. Trace the boundary that owns the failure, including identity, persistence,
   retries, cancellation, authority and resource limits. Load
   `../keystone-validation/SKILL.md` only for the affected product cases.
4. Write a focused failing regression check when practical, make the smallest
   authorized fix, rerun the regression and then run nearby checks. Preserve
   partial, invalid, unavailable and ambiguous outcomes rather than collapsing
   them into success or empty results.
5. Inspect the final diff for unrelated edits, secret exposure, changed
   contracts and durable recovery behavior.

Report reproduction, root cause, fix, regression evidence, checks, unavailable
checks and remaining risk. Do not broaden a defect into a feature or silently
choose a product policy.
