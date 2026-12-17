# Keystone validation scenarios

Use only the sections matching the changed contract. These are criteria
derived from [`docs/SPEC.md`](../../../../docs/SPEC.md) and the delivery phases
in [`docs/PLAN.md`](../../../../docs/PLAN.md); they do not claim that planned
packages, commands or integrations exist.

## Phase 1 — Discovery fallback and invalid results

The discovery boundary must record the pinned head, comparison base and
selection reason before execution. Exercise a pull-request merge base, a
protected-branch released ancestor, missing history, rewritten history,
configuration changes, an unreadable head and an unresolvable full scope.

For a successful tool result, capture stdout separately from diagnostics,
accept only newline-delimited Bazel labels compatible with the configured head
scope, sort and deduplicate them, and persist the selection manifest. Exercise
malformed output, a failed comparison, invalid labels and partial stdout. Any
invalid or unavailable result selects the full configured scope only when that
scope resolves; an unreadable head or unresolvable full scope fails discovery.
Never use shell expansion for labels.

Keep the proposed invocation, pinned Bazel and Target Determinator versions,
checksums, flags and workspace modes tied to the Phase 1 items in
[`docs/PLAN.md`](../../../../docs/PLAN.md). They are evidence only after the
fixture and command exist and pass.

## Phase 2 — Complete output collection and sealed freight

Build only compatible selected labels with the pinned configuration and bind
successful outputs to declared output groups. Exercise cache-hit and clean
builds, test-only changes, failed builds, missing declared outputs,
interrupted uploads and byte mismatch on retrieval.

The collector verifies every required output, records producer label, media
type, size and digest, uploads complete bytes to private content-addressed
storage and seals the freight only after all checks pass. A successful test-only
build may seal an explicit empty artifact list. No failed build or incomplete
upload may produce a sealed freight.

Keep the proposed OCI fixture, rules version, platform and output-group
mapping tied to Phase 2 of [`docs/PLAN.md`](../../../../docs/PLAN.md). Use
synthetic storage only when the collector exists.

## Phase 3 — Durable scheduling and access controls

Exercise one transactional state transition with its next durable job,
PostgreSQL reopen and controller restart, typed leases, renewal, expiry,
fencing tokens, bounded deadlines, cancellation and retention. A stale token
cannot commit; a recoverable expired lease retains evidence and unfinished
work; cleanup cannot remove active references or retry-eligible freight.

Check authenticated project, run, job, aggregate and evidence reads for
viewer, developer and maintainer roles. Exercise tenant and project isolation,
unmapped-user denial, ownership rules, origin and CSRF checks, idempotency-key
replay and stale state-version conflicts. Browser and CLI commands must use
the same controller authority, and logs or reports must remain redacted and
bounded.

Tie concurrency, lease, retry, retention, identity-provider and dashboard
settings to the Phase 3 items and pilot decisions in
[`docs/PLAN.md`](../../../../docs/PLAN.md). Do not treat Keycloak, PostgreSQL
or a web manifest as available until the checkout contains them.

## Phases 3–4 — Required/advisory gates and frozen retries

Validate category references, affected versus always selection and empty
affected intersections. Reject a category listed in both groups at one stage.
Distinct suites may overlap, with a test selected as required taking
precedence. Keep operator-mandated artifact acceptance tests required and
always selected. Reject a missing required suite, then freeze the effective
stage order and gate assignments at submission.

A confirmed required failure stops the gate and run, cancels remaining stage
work, retains produced evidence and prevents downstream scheduling. Advisory
failures remain warnings and cannot mask a required result. A missing required
result blocks advancement. A policy skip for a required category is allowed
only for a verified empty affected intersection. Retry resumes the failed
operation with frozen inputs and prior-output verification; it cannot weaken
gates or adopt changed configuration.

Exercise a three-stage run, middle-stage required failure, advisory-only
failure, competing workers and stale browser/CLI actions. Tie the labels,
stage order and gate policy to the configurable-gates items in
[`docs/SPEC.md`](../../../../docs/SPEC.md) and Phases 3–4 of
[`docs/PLAN.md`](../../../../docs/PLAN.md).

## Phase 5 — Authorized publication and digest receipts

Exercise final-gate success, protected-ref provenance, release authorization,
denied pull-request credentials, manually submitted SHAs, partial transfer,
network interruption after a successful push, duplicate jobs and retry
reconciliation. The publisher job input is only the controller-authorized
freight digest and destination policy ID. The publisher is isolated from build
workers and obtains a short-lived, repository-scoped credential through
workload identity. Build workers have no registry write identity; neither the
job payload nor a build worker carries the registry credential, and the worker
never chooses a credential or registry from artifact contents.

Verify artifact bytes and manifest before transfer, compare the remote digest
with the sealed manifest, persist one receipt per freight/artifact/destination,
check existing digests before retry and fail closed on mismatch. Publication
is complete only after every receipt verifies; cancellation preserves receipts
for completed external effects.

Tie the OCI adapter, trust policy, registry scope and receipt UI to Phase 5 of
[`docs/PLAN.md`](../../../../docs/PLAN.md). Do not use real registry access
without explicit authorization.

## Phase 6 — Selective/full compatibility and recovery

Replay representative historical changes in selective and full modes,
including toolchain, module, platform and runtime-data changes. Compare
selected labels with known required coverage. A missed required label is a
release blocker for selective mode and keeps that repository on full selection
until resolved.

Exercise controller, worker and storage interruption, restart, expired
evidence, retained freight through the retry window, cleanup grace periods,
browser reconnects, stale responses, keyboard paths, bounded reports and
dashboard statistics against recorded histories. Verify that changing
operator settings does not invalidate active leases or shorten promised retry
and retention windows.

Tie the compatibility matrix, recovery procedure, pilot repositories, load
profiles, tool versions and adjustable targets to Phase 6 and the pilot
decisions in [`docs/PLAN.md`](../../../../docs/PLAN.md). Report host, network,
registry, identity-provider and application checks as unavailable when their
manifests or authorized environments are absent.

## Cross-cutting security and resource cases

Use adversarial labels, paths, output, reports, error bodies and secret
canaries. Reject unknown or duplicate configuration, escaping paths,
non-finite values, unapproved options, wrong-scope evidence and credential
choices from repository content. Confirm redaction before persistence,
diagnostics, browser display and external requests.

Bound subprocesses, worker queues, claims, retries, request bytes, deadlines,
storage, report pages and shutdown. Treat unknown, partial, unavailable and
ambiguous outcomes as visible states. A live provider or hosted check requires
separate authorization and evidence.
