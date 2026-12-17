---
name: keystone-validation
description: Select phase-linked Keystone contract scenarios and turn them into bounded local acceptance evidence.
---

# Keystone validation

Use this workflow when a change affects a product contract, phase boundary or
delivery acceptance condition. Read the relevant sections of
[`docs/SPEC.md`](../../../docs/SPEC.md) and [`docs/PLAN.md`](../../../docs/PLAN.md),
then select only the matching sections of
[`references/scenarios.md`](references/scenarios.md). The scenarios are design
and test criteria; they do not prove that proposed packages, commands or
integrations exist.

| Case | Specification link | Delivery phase |
| --- | --- | --- |
| Discovery fallback and invalid results | [SPEC.md](../../../docs/SPEC.md) — Pipeline contracts, Find targets | [PLAN.md](../../../docs/PLAN.md) — Phase 1 |
| Complete output collection and sealed freight | [SPEC.md](../../../docs/SPEC.md) — Pipeline contracts, Build | [PLAN.md](../../../docs/PLAN.md) — Phase 2 |
| Durable scheduling and access controls | [SPEC.md](../../../docs/SPEC.md) — Components, Operator settings, Access and authority | [PLAN.md](../../../docs/PLAN.md) — Phase 3 |
| Required/advisory gates and frozen retries | [SPEC.md](../../../docs/SPEC.md) — Configurable test gates | [PLAN.md](../../../docs/PLAN.md) — Phases 3–4 |
| Authorized publication and digest receipts | [SPEC.md](../../../docs/SPEC.md) — Pipeline contracts, Publish | [PLAN.md](../../../docs/PLAN.md) — Phase 5 |
| Selective/full compatibility and recovery | [SPEC.md](../../../docs/SPEC.md) — Domain and execution model, Pipeline contracts | [PLAN.md](../../../docs/PLAN.md) — Phase 6 |

For each selected case:

1. State the contract, phase, fixture or evidence identity and expected
   outcome. Keep proposed paths, tool versions and pilot values tied to the
   corresponding delivery-plan item.
2. Cover success, invalid or partial input, failure, cancellation, retry and
   restart behavior that the selected contract requires.
3. Use synthetic fixtures only when the relevant implementation exists. Until
   then, validate the Harness structure and report application checks as
   unavailable.
4. Preserve explicit skipped, empty, unavailable and ambiguous results. Do not
   infer compatibility, authority, publication or recovery from a file path or
   a planned command.

Return selected cases, commands or fixtures, observed results, unavailable
checks and remaining risks. This workflow does not create application
scaffolding, access credentials, external resources or hosted runs.
