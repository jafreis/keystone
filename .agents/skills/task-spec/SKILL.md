---
name: task-spec
description: Turn an accepted Keystone goal into ordered tasks with prerequisites, dependencies and observable acceptance checks.
---

# Task specification

Use this workflow when the requested outcome needs an ordered implementation
breakdown rather than immediate code changes.

1. Read `AGENTS.md`, the relevant product contracts in
   [`docs/SPEC.md`](../../../docs/SPEC.md), the phase sequence in
   [`docs/PLAN.md`](../../../docs/PLAN.md), the current diff and actual
   manifests.
2. State the boundary, affected phase, user-visible outcome and evidence that
   will prove completion. Keep proposed paths and pilot values visibly tied to
   the delivery plan.
3. List prerequisite decisions, external dependencies, data or identity
   assumptions, migration and recovery concerns, authority boundaries and
   resource limits. Do not turn an unresolved choice into an implicit task
   default.
4. Order the smallest tasks by dependency. Each task names its owning path or
   contract, inputs and outputs, failure behavior, regression evidence and an
   acceptance check that can be observed in the real checkout.
5. Identify unavailable tooling and checks separately from tasks. A plan does
   not imply that a package, command, fixture or host integration already
   exists.

Return a concise task sequence with prerequisites, dependencies, acceptance
checks, risks and open decisions. This workflow plans work; it does not edit
files, create resources or delegate implementation.
