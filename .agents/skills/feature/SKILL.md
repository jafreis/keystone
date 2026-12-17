---
name: feature
description: Implement a scoped Keystone capability from its product contract through proportionate local verification.
---

# Feature development

Use this workflow for a new capability or substantial behavior change. Identify
the affected phase, owning section of [`docs/SPEC.md`](../../../docs/SPEC.md)
and delivery stage in [`docs/PLAN.md`](../../../docs/PLAN.md) before choosing
files or commands.

1. Read `AGENTS.md`, the relevant product sections, the current diff and the
   actual manifests. Separate selected requirements from proposed paths,
   pilot values, acceptance command shapes and unresolved prerequisites.
2. Define observable acceptance criteria and the smallest boundary. When a
   product contract or phase gate is affected, load
   `../keystone-validation/SKILL.md` and only the matching scenario sections.
3. Map inputs, evidence identity, dependencies, failure and cancellation
   behavior, privacy, resource bounds and side effects. Record consequential
   product choices as prerequisites instead of silently selecting them.
4. For testable behavior, write a focused failing acceptance check when
   practical, implement the smallest authorized change, then rerun it and
   refactor while it remains green. Documentation-only Harness edits use
   structural assertions and do not need artificial application scaffolding.
5. Exercise relevant boundary and recovery behavior. Run checks selected from
   real manifests and the delivery stage, then inspect the final diff for
   scope, redaction, external effects and evidence quality.

Report the behavior delivered, files changed, acceptance evidence, checks and
results, unavailable checks and remaining decisions. Do not claim that
proposed packages, commands, integrations or pilot behavior exist before they
are present and checked.
