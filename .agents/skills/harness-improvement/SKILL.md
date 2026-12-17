---
name: harness-improvement
description: Maintain Keystone Harness routing, references, role ownership and host-adapter parity.
---

# Harness improvement

Use this workflow for changes to `AGENTS.md`, `.agents/`, `.augment/agents/`,
`.github/agents/` or `docs/ai-harness/`.

1. Read `AGENTS.md`, the relevant sections of
   [`docs/SPEC.md`](../../../docs/SPEC.md) and [`docs/PLAN.md`](../../../docs/PLAN.md),
   the current diff and actual tracked and untracked files.
2. Locate the authoritative owner: shared constraints in `AGENTS.md`, workflow
   behavior in a skill, contract cases in
   `keystone-validation/references/scenarios.md`, review output in
   `.agents/REVIEW_GUIDELINES.md`, role text in `.agents/agent-templates/`, and
   usage limits in `docs/ai-harness/README.md`.
3. Check routing coverage, distinct skill triggers, local reference resolution,
   current-state claims, authority boundaries, proposed-path labeling and
   absence of private endpoints, personal paths, secrets or foreign identifiers.
4. For a role change, edit the canonical template first and compare shared
   frontmatter, name, description and Markdown body with every supported
   adapter. Keep only documented host metadata in adapters.
5. Run frontmatter, link, parity, whitespace and diff checks. Do not add
   application scaffolding, hosted automation or provider access to solve a
   Harness documentation gap.

Report the owner found, files changed, parity and routing evidence, checks,
unavailable host checks and remaining maintenance risks.
