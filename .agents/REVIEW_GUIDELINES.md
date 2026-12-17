# Review guidelines

Review the requested application or Harness change against the actual
repository state, affected phase and supplied diff. Inspect `git status
--short`, the relevant diff and changed files with their callers, tests,
manifests and owning requirements. A reviewer without a patch, base or
necessary context reports that gap instead of claiming a complete review.

## Findings

Use these categories:

- `BUG`: incorrect behavior, data loss or a broken lifecycle.
- `SECURITY`: unsafe authority, secret exposure, injection or privacy failure.
- `CONTRACT`: violation of [`docs/SPEC.md`](../docs/SPEC.md),
  [`docs/PLAN.md`](../docs/PLAN.md) or a documented interface or acceptance
  condition.
- `RESOURCE`: unbounded work, deadline, storage, retry or concurrency risk.
- `MAINTAINABILITY`: concrete drift, unreachable behavior or misleading
  guidance supported by the changed scope.

Each finding needs `path:line`, triggering state, consequence, severity and a
concrete remedy. Use `blocker` for correctness or security failures and
`suggestion` for an optional improvement. Skip formatter-owned issues,
unrelated pre-existing defects and unresolved product choices unless the
change incorrectly presents one as decided. Distinguish a confirmed defect
from missing evidence or an open decision.

## Review output

Automated or standalone reviews report only high-confidence defects introduced
or exposed by the change, with a demonstrable consequence and an actionable
fix. Omit style preferences, speculation, praise, change inventories,
duplicate root causes and issues already caught by standard tooling. A
suggestion still needs a meaningful defect; no minimum number of findings is
required.

Use this local format:

`path/to/file:line - [CATEGORY] [blocker|suggestion] Trigger, consequence and remedy.`

Finish with blocker and suggestion counts, a verdict (`ready`, `ready with
suggestions` or `blocked`) and the checks performed or unavailable. A no-change
review reports no supported findings and any missing context. A clean diff is
valid review input; report that no changed behavior was available to assess.

For a supplied patch or branch review, anchor a finding to the exact changed
path and head-side line. If a path, line or base cannot be resolved, report the
finding as unanchored and retain it as a coverage limitation rather than moving
it to a nearby line.

## Harness contracts

- Skills have distinct triggers, useful output and resolvable references.
- Root guidance owns shared constraints; skills own workflows; validation
  scenarios own conditional product detail; this file owns review output.
- Canonical roles are synchronized with every supported host adapter. Host-only
  metadata is allowed only when documented in `docs/ai-harness/README.md`.
- Review and verification report evidence and gaps. They do not edit, publish,
  approve, merge, push, deploy, call live providers or create resources
  implicitly.

Documentation-only Harness changes need structural and reference checks rather
than product test scaffolding. Report unavailable module, application, host
and network checks explicitly.
