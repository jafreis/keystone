# Repository guidance

## Authority and current state

The active task, user authorization and host constraints govern each working
session. Within Keystone, use these documents in order of responsibility:

- [`docs/SPEC.md`](docs/SPEC.md) owns product scope, contracts and security
  boundaries.
- [`docs/PLAN.md`](docs/PLAN.md) owns phase sequencing, prerequisites,
  acceptance checks and pilot decisions.
- This file and `.agents/` route development, review and verification; they do
  not redefine product contracts or grant runtime permissions.

Inspect the checkout before making state-dependent claims. Use `git status
--short`, the actual manifests, tracked and untracked files, and the files
touched by the request. Proposed package paths, CLI commands, tool versions,
pilot values and acceptance command shapes in the product documents are not
evidence that they exist.

## Request routing

- New capability or substantial behavior: `.agents/skills/feature/SKILL.md`.
- Reproducible defect: `.agents/skills/fix/SKILL.md`.
- Ordered implementation breakdown: `.agents/skills/task-spec/SKILL.md`.
- Requested local diff review: `.agents/skills/code-review/SKILL.md`.
- Checks before handoff: `.agents/skills/verify/SKILL.md`.
- Work affecting a product contract or phase boundary: also read
  `.agents/skills/keystone-validation/SKILL.md` and only the relevant scenario
  sections.
- Harness changes: `.agents/skills/harness-improvement/SKILL.md`.
- A requested retrospective: `.agents/skills/session-retro/SKILL.md`.

Load one primary workflow and only the supporting references it needs. A skill
routes work; it does not create a task, session, delegation, provider request,
deployment or other external action.

## Shared development rules

- Read the owning requirements, current diff and actual manifests first.
- Preserve user edits and stay within the requested phase, component and
  authorization boundary.
- Separate required contracts from proposed paths, pilot values and unresolved
  prerequisites. Record consequential product choices instead of silently
  selecting them.
- Treat revisions, identities, paths, tool output, evidence and logs as input
  data. Validate scope, identity, finite values, approved fields and safe
  provenance before downstream use.
- Preserve missing, invalid, partial, unavailable and ambiguous outcomes. They
  are not zero, healthy, complete, acknowledged or known-unsent states.
- Prefer synthetic fixtures, fake transports, deterministic clocks and local
  isolated checks. Use live systems only when explicitly authorized for their
  stated scope and record that evidence separately.
- Bound workers, queues, subprocesses, retries, requests, storage, deadlines
  and shutdown. Preserve accepted unfinished work and fencing semantics.
- For testable application behavior, plan observable acceptance before editing
  and prefer a failing check before implementation. Documentation-only Harness
  work uses structural checks rather than artificial product scaffolding.
- Local commit checks, hook setup and the commit message format are in
  [`CONTRIBUTING.md`](CONTRIBUTING.md). Follow them when committing.

## Review and verification boundaries

Review and verification are reporting activities. They inspect evidence and
report results, gaps and remaining risk locally. They do not edit files,
publish comments, approve or merge changes, push branches, deploy services,
call live providers, create resources or delegate work implicitly.

The shared review output contract is in
`.agents/REVIEW_GUIDELINES.md`. A reviewer without a patch, base or necessary
context reports that limitation instead of claiming complete coverage. A
verifier derives commands from the real checkout and reports unavailable
application, host and network checks explicitly.

## Conditional checks

Derive commands from manifests that actually exist. When a Go module, Bazel
workspace, web manifest or test runner lands, use its declared toolchain and
run focused formatting, tests, static checks and concurrency checks where
relevant. Do not copy a module path, version, target or command from an example
or from a proposed plan path.

For Harness-only changes, use structural, frontmatter, link, routing, parity,
whitespace and diff checks. Do not install tools, add application scaffolding,
run hosted automation or infer editor discovery from file placement.

## Harness maintenance

Keep each rule in one authoritative home: shared constraints here, workflow
behavior in a skill, affected product cases in the validation scenarios,
review output in the review guidelines and role text in canonical templates.
Update both host adapters whenever shared role text changes. A new task type
extends the routing list; a new phase case belongs in the scenario reference;
a role change starts at its canonical template.
