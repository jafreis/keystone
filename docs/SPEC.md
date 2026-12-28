# Keystone architecture and specification

## Scope

Keystone takes a Git revision through affected-target discovery, Bazel build, stage-specific Bazel tests and final artifact publication. Its release unit is one immutable set of built artifacts. Kargo supplies the vocabulary of freight, stages and promotions. Keystone owns the upstream build and the evidence required to advance. Cluster deployment, arbitrary shell pipelines, branching stage graphs and non-Bazel builds are outside v1. [Kargo concepts](https://docs.kargo.io/user-guide/core-concepts)

The web UI is part of v1. Engineers can monitor pipelines, diagnose jobs and control runs from the same API as the CLI. The [delivery plan](PLAN.md) defines milestones, dependencies and acceptance checks.

## Domain and execution model

A **run** snapshots one repository, head SHA, comparison base, configuration digest, platform and tool versions. A **step** records one logical operation, its inputs, attempts, outputs and outcome. Each run has four logical steps. Find and Build run once, Test spans an ordered sequence of stage executions, and Publish runs once after the terminal test gate. A **freight** is sealed after Build. Its manifest records the source revision and each releasable output’s producer label, media type, size and digest. A **stage** names a position in the frozen sequence and its required and advisory test categories. A **promotion** records a single freight’s admission to the immediately following stage, with the successful predecessor execution as evidence. First-stage admission requires a successful build.

For example, dev runs affected integration tests, staging runs a required functional suite, and prod runs smoke tests against the staged image digest. Every required category must satisfy its declared selection policy. A required test failure stops the run. Advisory failures remain visible. Publication requires both a successful final gate and release authorization. A run with tests but no releasable artifacts can pass with an explicit empty publish result. A verified empty selection completes as a no-op only if there are also no mandatory suites or artifacts. Record the reason for every skipped operation.

## Components and contracts

- The CLI and web UI submit and inspect runs through a versioned HTTP API. The Go controller validates requests, snapshots policy, resolves revisions and owns all state transitions. Each transition and its next durable job commit in one PostgreSQL transaction.
- Isolated workers lease a typed job carrying run, step, stage, attempt, input digests, deadline and fencing token. The result carries status, output digests and evidence references. A stale token cannot commit. Expired leases can be retried. Terminal failures retain evidence. Request cancellation fences further scheduling and records any external effects already committed.
- A discovery adapter owns Git and Target Determinator invocation. A Bazel adapter executes builds and tests. A collector uploads output bytes to private content-addressed storage and emits the freight manifest. Test workers receive read-only freight plus the pinned source checkout. Artifact-level suites receive the exact digest or local layout as a declared test input.
- A separate publisher accepts only a controller-authorized freight digest and destination policy ID. Each media-type adapter validates the artifact, transfers bytes and returns a receipt with destination and observed digest. Start with OCI images. The worker never chooses a credential or registry from artifact contents.

## Pipeline contracts

1. **Find targets.** Resolve pull-request base to the merge base of the event’s pinned destination SHA and head. For protected branch releases use the last successfully released ancestor for the same branch and configuration, covering accumulated failures. Record both SHAs and the selection reason before execution. Fetch missing history within a bounded budget. First runs, rewritten history, configuration changes or unavailable baselines select the entire configured head scope. An unreadable head or unresolvable full scope fails discovery.

   Use a clean detached checkout at head. Proposed invocation is `target-determinator -working-directory <checkout> -bazel <pinned-bazel> -targets <scope> -nocache_results -before-query-error-behavior fatal <base-sha>`. Pass the same analysis flags and platform as the build. Capture stdout separately from diagnostics. Accept successful output as newline-delimited Bazel labels, validate against the compatible head scope, sort and deduplicate, then persist the selection manifest. Invalid output, a failed comparison or an unresolvable label triggers audited full selection. Never use partial stdout. Pass labels as arguments, without shell expansion.

   Spotify documents the checked-out comparison endpoint, query scope (default `//...`), Bazel override and one target per output line. Its documented range starts at 4.0.0 and extends through the latest LTS. Upstream describes exhaustive coverage for the latest LTS and limited smoke coverage at the floor. Confirm the positional invocation and exact tool/version pair against a pinned revision in phase 1. [Spotify tool contract](https://github.com/spotify/target-determinator#target-determinator-binary) · [Version policy](https://github.com/spotify/target-determinator#supported-bazel-versions)
2. **Build.** Execute `bazel build` on selected compatible build labels at head with the pinned configuration. Use build events to associate successful targets with declared output groups. Validate configured artifact mappings, hash and upload complete outputs before sealing freight. Missing declared outputs or a failed build prevent admission. Output is build evidence plus a manifest, including an empty artifact list for test-only projects.
3. **Test.** For each stage resolve named categories to Bazel test labels at head. An affected category intersects its resolved test set with the selection manifest. An always-run category executes its entire resolved set. Fail configuration if a required suite resolves to no tests. Record a valid empty intersection as skipped by policy. Invoke `bazel test` with explicit labels, collect exit status and per-test build events, and bind results to freight and stage. Record each attempt separately. Evaluate required results separately from advisory results for this execution.
4. **Publish.** After the final gate passes, automatically check release policy and protected-ref provenance. Only authorized runs enter the publisher queue. Verify manifest and bytes, copy the exact OCI layout to an approved registry, check remote digest and persist one receipt per artifact and destination. Retry by checking existing digests first. A mismatch fails closed. Multi-image publication can be partially visible. Mark the freight published only after all receipts verify. Use digest references as release identifiers in v1.

## Configuration and public surface

Versioned keystone.yaml declares apiVersion, repository-relative workspace root, Bazel version/platform/options, discovery scope, artifact mappings (producer label, output group, media type, logical destination), named test categories (suite labels, affected or always), and an ordered stages array (name, required categories and optional advisory categories). For example, an OCI mapping for `//app:image` can target the logical destination `app-release`, with integration in dev and always-run smoke in prod. Reject unknown versions, duplicate stages, unknown categories, escaping paths and unapproved options. Resolve publication destinations and authorization from operator-managed policy. Snapshot effective configuration so a retry cannot adopt changed gates.

### Phase 1 discovery configuration

The Phase 1 local validator reads exactly `<repository>/keystone.yaml` and
accepts this initial discovery projection:

```yaml
apiVersion: keystone/v1alpha1
workspaceRoot: .
bazel:
  version: 9.3.3
  platform: host
  analysisFlags:
    - --define=fixture_flavor=changed
discovery:
  scope: //cases:all
```

`workspaceRoot` is a normalized repository-relative path. It may be `.` or a
nested directory, but may not be absolute, volume-qualified, backslash-based,
or contain parent traversal. The resolved workspace must remain inside the
repository and contain a regular `MODULE.bazel` marker. The configuration is a
single YAML document no larger than 256 KiB; unknown fields, duplicate keys,
aliases, merges, unsupported versions and wrong scalar or sequence types are
invalid. A failed validation produces no usable configuration.

`bazel.version` uses an explicit `major.minor.patch` release form. `platform`
is either `host` or one explicit absolute Bazel label in the main or an
apparent external repository. The initial analysis policy allows at most one
of `--define=fixture_flavor=changed` and
`--define=fixture_flavor=default`; omitted or empty `analysisFlags` is an
explicit empty list. `discovery.scope` accepts one main-repository label,
package rule scope such as `//cases:all`, or recursive scope `//...` or
`//pkg/...`. Exclusions, external roots, wildcards, query expressions and
malformed labels are rejected. Label existence and compatible-scope
resolution belong to the later Bazel adapter.

`keystone discover --validate-only` performs only this local validation and
returns the effective version, workspace path, Bazel settings and scope as
one JSON object. It invokes no Git, Bazel or Target Determinator and emits no
manifest. Execution is described in
[Phase 1 selection execution](#phase-1-selection-execution).

### Phase 1 selection execution

`keystone discover` without `--validate-only` takes `--repo`, `--head`,
`--destination`, `--bazel`, `--target-determinator`, `--manifest` and optional
`--repository-id` (default `local`). The manifest path must not exist. Only the
pull-request comparison is available from the CLI. Protected-branch evidence is
outside this phase.

Execution follows this order:

1. Resolve the head and destination with the revision resolver. A failed or
   canceled resolution writes no manifest. Before any tool runs, stderr reports
   the resolved head, base and reason.
2. Verify the Bazel and Target Determinator binaries. Each binary's SHA-256 is
   checked before it runs, and its version output must match the pinned
   release. Pins are compiled in for Linux amd64 only, so other hosts fail
   without executing a tool.
3. Create a scratch repository that borrows the source objects through Git
   alternates. It fetches a missing head or base from the approved history
   source, detaches at head and verifies a clean worktree. The source Git
   directory, refs, index, configuration and worktree are only read.
4. Load `keystone.yaml` from the head checkout with the validator used by
   `--validate-only`. Uncommitted edits in the caller's worktree are ignored.
   The configured Bazel version must match the pinned version.
5. Compute the compatible head scope. Two cqueries mirror Target Determinator:
   one for non-alias targets and one for aliases. Incompatible targets are
   dropped and an alias keeps its own label. A query error, a malformed line or
   an empty scope fails without a manifest.
6. Choose the baseline. A usable base is used only when `keystone.yaml` is
   identical at base and head and neither revision has `.gitmodules`. The
   scratch checkout is then reset to head, and Target Determinator runs with
   the base SHA.
7. Accept Target Determinator stdout only after a clean exit and a restored
   head. The output must be newline-terminated labels, each inside the
   compatible scope. One invalid line rejects the whole output. Labels are
   sorted and deduplicated. An empty output is a valid empty selection.
8. Stop Bazel on every path that started it, using `bazel shutdown` with the
   same output user root. Then remove the scratch tree, including read-only
   Bazel directories. Only then write the manifest. A failed shutdown or
   removal is a cleanup warning: stderr reports its sanitized cause, and the
   manifest is still written. A cancel that arrives during cleanup still
   writes no manifest.

Stdout carries one JSON receipt: the manifest path, its SHA-256, the mode,
the reason and the label count. Exit codes are 0 for a written manifest, 1
for a failed or canceled discovery, and 2 for a usage error. Cancellation
from a signal follows the same path.

Stderr carries, in order, the resolved line, a `keystone: full scope` line
when a full selection has a diagnostic, and any `keystone: warning:` cleanup
lines. Diagnostics are sanitized and capped at 256 bytes. For Bazel and Target
Determinator failures, the diagnostic is the last `ERROR:` line of stderr,
because their progress output comes first. None of these lines enters the
manifest or the receipt.

The argument vector is built without a shell:

```text
target-determinator -working-directory <checkout>/<workspaceRoot> \
  -bazel <bazel> -targets <scope> -nocache_results \
  -before-query-error-behavior fatal \
  -bazel-startup-opts --ignore_all_rc_files \
  -bazel-startup-opts --output_user_root=<scratch>/bazel \
  [-bazel-opts --platforms=<label>] [-bazel-opts <analysis flag>]... \
  <base SHA>
```

The argument shape was checked against the pinned Target Determinator v0.1.11
source (commit `cd8c7d7d`). Real Bazel 9.3.3 and Target Determinator runs have
not been performed on a Linux amd64 host, so the pinned pair remains
unverified until that run passes.

#### Manifest contract

The manifest is canonical JSON, indented with two spaces and ending in a
newline. It contains no timestamps, scratch paths or raw tool output, so equal
inputs give identical bytes.

```json
{
  "apiVersion": "keystone/v1alpha1",
  "kind": "SelectionManifest",
  "repositoryId": "local",
  "comparison": "pull_request",
  "headSha": "<40 or 64 lowercase hex>",
  "baseSha": "<revision>" or null,
  "baseline": {"outcome": "usable_base" or "full_scope", "reason": "<reason>", "candidateSha": null},
  "configuration": {"sha256": "<keystone.yaml digest at head>", "workspaceRoot": ".", "platform": "host", "analysisFlags": [], "scope": "//cases:all"},
  "tools": {"bazel": {"version": "9.3.3", "sha256": "<digest>"}, "targetDeterminator": {"version": "v0.1.11", "sha256": "<digest>"}},
  "selection": {"mode": "affected" or "full", "reason": "<reason>", "scopeCount": 3, "labels": ["//cases:direct"]}
}
```

Labels are canonical main-repository labels, `//pkg:name`, sorted by bytes and
unique. A full selection lists the whole compatible scope. `scopeCount` is at
least 1, because an empty scope fails discovery. The manifest is written by
linking a fully synced temporary file, so an existing manifest is never
replaced and a failed write leaves no file.

#### Selection reasons

| Condition | Mode | Reason |
| --- | --- | --- |
| Target Determinator succeeded | `affected` | the resolver's reason, such as `pr_merge_base` or `equal_revision` |
| Resolver chose full scope | `full` | the resolver's reason, such as `pr_no_common_ancestor` |
| Base cannot be made available in the scratch checkout | `full` | `base_unavailable` |
| `keystone.yaml` is missing or different at base | `full` | `configuration_changed` |
| `.gitmodules` exists at base or head | `full` | `submodules_unsupported` |
| Nonzero exit, a moved head or a failed reset | `full` | `comparison_failed` |
| Deadline exceeded | `full` | `comparison_timeout` |
| Malformed, truncated or out-of-scope output | `full` | `comparison_output_invalid` |

These fail discovery with no manifest: an unreadable head, a failed tool
digest or version check, invalid head configuration, a Bazel version that
differs from the pin, a failed or empty scope query, and a canceled run.

Submodule repositories are not supported for selection. Target Determinator
runs `git submodule update --init --recursive`, which would fetch
repository-controlled URLs, so Keystone selects the full scope instead.

Proposed limits, to be tuned later: checkout 5 minutes, scope query 10
minutes, Target Determinator 30 minutes, Bazel shutdown 30 seconds, label
output 16 MiB, reachable-history listing 16 MiB, and comparison stderr 64 KiB
of head plus 4 KiB of tail. The checkout limit covers the repository lookup,
revision resolution, head checkout and base preparation. A deadline in the
repository lookup or revision resolution fails the run with no manifest. A
deadline in base preparation falls back to full scope as `base_unavailable`
or `comparison_failed`. The Target Determinator limit also covers the head
check after the run, and a deadline there is `comparison_timeout`. Bazel and Target Determinator receive a
scratch `HOME`, so private registry credentials and user Git configuration
are unavailable and a private module fetch fails the scope query. LFS
pointers and partial clones are unsupported.

### Configurable test gates

Project owners choose which tests block each stage in `keystone.yaml`. Each stage lists `required` categories and may list `advisory` categories. A category can contain a single Bazel test label or a suite. For example, dev can require integration tests and report experimental tests as advisory, while prod requires a smoke test against the sealed image. A category’s `affected` or `always` selection policy controls when it runs. Its stage assignment controls what happens on failure.

- Validate references and reject a category listed in both groups at one stage. If suites overlap, a test selected as required takes precedence. Keep operator-mandated artifact acceptance tests required and always selected. Freeze the effective assignments for the run and its retries.
- On a confirmed required failure, fail the gate job and run, stop scheduling work for that run and request cancellation of remaining stage tests. Retain reports already produced. A missing required result blocks advancement. Only a verified empty affected intersection may satisfy a requirement by policy skip.
- Record advisory failures as warnings with test evidence. Keep their results separate from required outcomes so a combined Bazel exit code cannot mask a gate failure. After the stage finishes with all requirements satisfied, automatically enqueue the next stage or evaluate publication eligibility. No human approval is needed.

### Operator settings

Load versioned deployment settings from `keystone-server.yaml` in `cmd/controller/`, separate from repository configuration. Apply documented defaults for omitted values. Operators can adjust them by changing configuration and restarting the controller without rebuilding Keystone.

- **Execution and storage.** Configure maximum concurrent jobs, lease duration, renewal interval, job deadlines, retry window, freight and evidence retention, history retention and orphan cleanup grace period. Apply concurrency changes to new leases. Preserve active lease terms and previously promised retry and retention windows. Protect active references and supported releases during cleanup.
- **Dashboard.** Configure the initial history range, maximum query span, browsable history and active and summary polling intervals. Return effective public values via authenticated `GET /v1/dashboard/settings`. The client uses these values and `internal/reporting/` enforces query limits independently.
- **Validation.** Reject nonpositive limits, renewal intervals at least as long as leases, freight retention shorter than retry eligibility, and dashboard windows exceeding their query or retained history bounds. Record the effective settings version. Keep daily load, storage capacity, viewer count, latency and freshness targets in a configurable pilot load profile for phase 6. These guide sizing and testing without imposing submission or viewer quotas.

Expose POST /v1/runs, GET /v1/runs/{id}, GET /v1/runs/{id}/steps, GET /v1/freights/{id}, POST /v1/runs/{id}/retry and POST /v1/runs/{id}/cancel. CLI equivalents are keystone run, status, steps, freight, retry and cancel, with JSON output. Submission accepts project, revision and comparison context, returning a run ID. Mutations accept idempotency keys, reused keys with changed payload return conflict. Status includes current stage, promotion history, selection reason, failure details and evidence links. Retry resumes the failed operation with frozen inputs and verified prior outputs. A changed input requires a new run.

## Web UI and reporting

### User journeys

A pipeline is a project's configured workflow. Its history spans configuration revisions, with the frozen digest visible on each run. A **job** is a scheduled unit of work within a step and optional stage. Its attempts record individual executions, including infrastructure retries. Group attempts under the same logical job across retries. A Bazel test case belongs to a report and does not count as a separate worker job.

- **Pipelines.** Start with accessible projects, latest run and active counts. Open a project to see run volume and outcomes over time, success rate, median and p95 elapsed time, and the jobs with the most failures or longest waits. Show sample sizes and a filterable run history with revision, ref, actor, progress and duration. Link each breakdown to the matching runs or jobs. Keep filters and date range in the URL.
- **Run detail.** Show the pinned head and base, selection reason, affected target counts and a Find → Build → Test → Publish timeline. Expand Test into ordered stages with required and advisory categories, warnings, skipped reasons, predecessor evidence and the gate blocking advancement. Link the sealed freight digest to its manifest and show verified, pending or failed destinations. Preserve completed receipts on cancellation.
- **Jobs.** Browse across runs by step, stage and outcome. Open an attempt to see queue wait, execution time, worker result, failed Bazel labels, redacted logs and test reports. Link back to its run and earlier attempts. Distinguish a missing or expired report from a passing suite.
- **Manage runs.** Trigger from a project by choosing a ref or SHA and comparison context. Show the resolved revision on the resulting run. Offer retry on an eligible failure, including from the failed job page, with the operation and frozen inputs shown. Cancel an active run after confirming its ID, revision and any publication already underway. Display cancellation pending until the controller settles the outcome. A fresh trigger starts a new run. There is no independent job launch, gate override or direct publish control. Workflow edits go through the repository.

### Read and command contracts

The Go service serves a same-origin browser client. Both clients use the controller's versioned JSON API. A read-only query layer reads committed PostgreSQL state. Workers never report directly to the browser. Evidence downloads go through an authorized handler that resolves opaque IDs to private objects.

- `GET /v1/projects` returns authorized project IDs, names, latest run summaries, active counts and permitted actions. `GET /v1/runs` and `GET /v1/jobs` return project-scoped summaries with stable IDs, timestamps, state, related IDs and an opaque next cursor ordered by creation time and ID. Filter by project, ref, time range and outcome. Job queries also accept run ID, step and stage.
- `GET /v1/jobs/{id}` returns ordered attempts, timing, outcome, failure summary and evidence IDs. `GET /v1/evidence/{id}` rechecks access and returns bounded redacted log pages or a report download. Display logs as plain text and serve untrusted files as attachments.
- `GET /v1/stats` requires a project, a runs or jobs scope and a bounded UTC interval. Support the same relevant filters as the lists, hourly or daily buckets and job grouping by step and stage. Return the effective filters, observation time, counts by state, rate numerators and denominators, timing percentiles in milliseconds and sample sizes. Group by stable names across runs and allow filtering by configuration digest when definitions change.
- Run detail includes a monotonically increasing state version and allowed actions. Trigger, retry and cancel reuse the existing POST routes. Use one idempotency key per user intent across transport retries. On retry or cancel include the observed version. Resolve an already accepted key before checking that version. Under the run lock reject stale or ineligible commands with a conflict, refresh the page data and explain the current state. Accepted responses identify the run so the client can follow progress. Never infer success from a button click.

### Statistics and refresh

Use the creation timestamp of a run or logical job to select its bucket in the half-open interval from the inclusive start to the exclusive end. Count each ID once by its latest committed state at observation time. A retry can change an older bucket. Show attempts and retries separately. Calculate success rate as succeeded divided by succeeded plus failed. Show active, canceled, skipped and no-op counts separately. Display unavailable for empty denominators and missing timing samples.

Measure terminal run elapsed time from submission to final completion, including waits and retries. For job duration use total execution time across completed attempts per terminal job. Report attempt queue wait separately from enqueue to start for started attempts. Keep live timers out of completed duration distributions. Measure from controller timestamps and persist attempt boundaries and terminal reasons with state changes.

Start with indexed PostgreSQL queries by tenant, project and creation time, with run and job IDs for drill-down. Limit time ranges and page sizes. Use one consistent read snapshot per stats response. Use the configured polling intervals, initially five seconds for visible active runs and thirty seconds for summaries. Pause hidden tabs, back off on failures and stop active polling on completion. Show last refresh, stale data, loading, empty and error states. Use text labels alongside color and make the controls and trend data accessible by keyboard.

### Access and authority

Use organizational OpenID Connect sign-in with a server-managed session and Keycloak for local testing or standalone use. Map groups to project roles. Viewers can inspect runs and evidence. Developers can also trigger runs and retry or cancel their own eligible runs. Maintainers can manage eligible runs across their project. Deny unmapped users by default. Check tenant and project permissions on every list, aggregate, detail, evidence read and command. Separate view, trigger, retry and cancel permissions. Protect browser writes with origin and CSRF checks. Record actor, target, request ID, time and decision for each command. The controller resolves ref provenance and enforces operator policy even for manually entered SHAs. Recheck release authority before publication. A retry cannot use changed policy to relax frozen gates. The UI never holds worker tokens or registry credentials.

## Persistence, credentials and trade-offs

PostgreSQL stores runs, step attempts, stage executions, promotions, jobs, freight manifests and publish receipts. Unique constraints cover admission per run/stage and receipt per freight/destination/artifact. Check predecessor success while locking the run row. Object storage holds immutable artifact blobs, selection manifests, logs and test reports. Verify digests on reads. Retain referenced artifacts through the retry window and garbage-collect unreferenced uploads after a grace period.

Use isolated ephemeral build workers with no registry write identity. Only trusted protected-ref runs can enter the publisher queue. The publisher executes trusted adapter code in a separate environment, obtaining short-lived repository-scoped credentials through workload identity. Apply destination allowlists, tenant-scoped reads, redacted logs and an audit record of actor, digest and destination. Pull-request YAML cannot grant release rights or weaken protected release policy.

Go and a subprocess adapter allow independent tool pinning and isolate upstream CLI changes. PostgreSQL adds a service dependency but provides transactional gates and leases across workers. An object store keeps large build outputs out of those transactions. Automatic linear promotions simplify recovery and make predecessor evidence explicit. Rebuilding at each stage could support different build platforms but would change the artifact under verification.

Serving the UI alongside the API simplifies sessions and deployment but couples their releases. A separately hosted UI would allow independent releases at the cost of another deployment and cross-origin configuration. Polling and querying durable state keep restart and retry behavior simple. The cost is refresh lag and read load on the scheduling database. Measure both in the pilot before introducing event streaming or precomputed aggregates. Any later rollup must account for corrections when a failed run resumes.

## Proposed file structure

- `cmd/keystone/`, `cmd/controller/`, `cmd/worker/` and `cmd/publisher/` contain the CLI and service entry points.
- `api/openapi.yaml` describes shared request and response types. `internal/httpapi/` handles sessions, access checks and HTTP routes. `internal/runs/` owns transitions and `internal/reporting/` owns list, detail and statistics queries.
- `internal/discovery/`, `internal/bazel/`, `internal/freight/` and `internal/publish/` contain execution adapters. `db/migrations/` defines durable state and reporting indexes.
- `web/src/` contains the API client, pipeline dashboard, run timeline, job views and action forms. `web/tests/` covers browser flows. `testdata/` holds Bazel fixtures and deterministic run histories for reporting tests.

## Assumptions and risks

Keystone uses Go, PostgreSQL and private S3-compatible storage. Each run targets one platform and advances through linear stages automatically. The first release publishes OCI images by digest. Projects own their test categories and choose which ones gate each stage. Required artifact acceptance suites always run. Full-scope selection trades compute for coverage when graph inputs are uncertain. Dynamic runtime dependencies can escape Bazel analysis even when the tool succeeds. Such repositories need declared inputs, mandatory suites or full-scope policy.

See the [pilot decisions](PLAN.md#pilot-decisions) for the toolchain, OCI fixture, adjustable operating defaults and validation targets.
