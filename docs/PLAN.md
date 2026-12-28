# Keystone delivery plan

The [architecture and specification](SPEC.md) defines the four-step pipeline, the web UI and the contracts shared by the controller, workers and clients.

## Milestones and acceptance checks

### Phase 1 — Discovery CLI

Depends on a two-revision Bazel fixture, Git history and pinned binaries. Produce an inspectable selection manifest. Verify direct and transitive edits, deletion, empty diff, missing base, malformed output and full-scope fallback. Compare results with known affected labels, including select branches and generated inputs. Record exact Bazel/TD versions, CLI syntax and workspace modes that passed.

- [ ] Create a Git fixture in `testdata/` with two revisions and expected affected labels for direct, transitive, generated and `select()` inputs.
- [ ] Resolve the latest active Bazel LTS and pin it with Target Determinator for the Bzlmod fixture. Record versions, checksums, invocation and passing workspace modes.
- [x] Add the discovery command in `cmd/keystone/` and validate the workspace root, platform, analysis flags and target scope from `keystone.yaml`. Local validation, focused/full Go checks, vet, CLI smoke for both fixture flags and diff checks pass; Bazel/Target Determinator execution remains deferred.
- [x] Resolve the head, PR merge base or last released ancestor in `internal/discovery/`. Bound history fetches and record why a baseline is unavailable.
- [ ] Run Target Determinator in a detached head checkout. Validate, sort and deduplicate labels before writing a manifest with both revisions, tool versions and selection reason. Progress: `keystone discover` runs the pinned tools in a scratch checkout, validates labels and writes the manifest, with fake-tool tests and the Linux amd64 digests compiled in. The item stays open because Bazel 9.3.3 and Target Determinator v0.1.11 have not run on a Linux amd64 host.
- [ ] Compare fixture manifests with expected labels. Inject malformed output and missing history to verify full selection, then break head resolution to verify discovery fails.

### Phase 2 — Build to private freight

Depends on phase 1, an OCI-producing fixture and private blob storage. Build selected targets and inspect the sealed manifest by digest. Verify cache-hit and clean builds, test-only changes, missing outputs, interrupted uploads and byte-for-byte retrieval. A failed build must never seal freight.

- [ ] Add `testdata/oci-pilot/` with `rules_oci` 2.3.5 and `//app:image` for `linux/amd64`. Declare the output group, media type and logical destination.
- [ ] Implement selected builds in `internal/bazel/` using the discovery platform and flags. Map successful build events to declared output groups.
- [ ] Collect artifacts in `internal/freight/`, calculate sizes and digests, and upload bytes to private content-addressed storage.
- [ ] Seal the freight manifest only after verifying all required outputs. Represent a successful test-only build with an empty artifact list.
- [ ] Retrieve freight by digest and compare bytes from clean and cached builds. Inject build, output and upload failures and assert that no incomplete freight is sealed.

### Phase 3 — Durable runs, first gate and usable web UI

Depends on phase 2, PostgreSQL and a test identity provider. Persist timing and attempt history. Deliver the shared API, project dashboard, run and job lists, basic statistics, evidence viewer and trigger, retry and cancel forms. Submit via browser and inspect the same run via CLI after controller restart. Verify affected and mandatory suites, failures, duplicate clicks, lost responses, cancellation and expired worker leases. Test viewer restrictions, cross-project isolation and rejected forged browser requests. Check statistics against fixture histories with retries, cancellations, no-ops, empty windows and bucket boundaries.

- [ ] Add `db/migrations/` for frozen runs, steps, jobs, attempts, stage executions, freight references and command idempotency. Record enqueue, start and finish times.
- [ ] Validate `keystone-server.yaml` and apply configurable concurrency, leases, deadlines and retention. Test omitted values and reject inconsistent limits.
- [ ] Implement transactional scheduling in `internal/runs/`. Exercise lease expiry, stale worker results, cancellation and controller restart against PostgreSQL.
- [ ] Run affected and always-run suites in `cmd/worker/`. Separate required failures from advisory warnings and block incomplete gate results in `internal/runs/`. Persist Bazel reports, skip reasons and failures against the pinned revision and freight.
- [ ] Define run commands, detail responses and evidence access in `api/openapi.yaml`. Connect `internal/httpapi/` and `cmd/keystone/` to the same controller operations.
- [ ] Add OpenID Connect sign-in, project roles, browser request protection and command auditing. Use Keycloak to test run ownership, denied actions and cross-project reads, including logs and aggregates.
- [ ] Implement paginated lists and statistics in `internal/reporting/`. Check outcome counts, success rates, duration percentiles and queue waits against fixed histories in `testdata/`.
- [ ] Build the dashboard, filtered run and job lists, attempt details and redacted evidence viewer in `web/src/`. Read polling and range settings from `GET /v1/dashboard/settings`. Show refresh time, empty results and stale data.
- [ ] Add trigger, retry and cancel forms with idempotency keys and state version checks. Cover duplicate clicks, lost responses and browser-to-CLI recovery in `web/tests/`.

### Phase 4 — Ordered promotion

Depends on durable execution. Exercise a three-stage run with different suites, failure in the middle and retry. Verify identical freight digests throughout, zero downstream executions before predecessor success and exactly one admission under competing workers. Extend the UI with the stage timeline, promotion evidence and job trends by stage. Retry the failed operation from its job page and verify history retains both attempts while the dashboard counts one logical job. Race a stale browser action against a CLI state change and verify the UI refreshes without scheduling duplicate work.

- [ ] Validate ordered stages and category references in `keystone.yaml`. At submission, freeze the stage order and each category’s gate status. Reject conflicting assignments and attempts to weaken protected gates.
- [ ] Add promotion records and a unique key per run and stage. Lock the run, check predecessor evidence and enqueue the next stage in one transaction.
- [ ] Pass the original freight digest and revision to each stage. On retry, verify prior outputs and resume the failed operation with a new attempt.
- [ ] Expose gate status, blocking categories, advisory warnings and promotion history in the API. Add the stage timeline, job retry action and stage-level trends to the UI.
- [ ] Run a three-stage fixture with a middle-stage failure. Verify a failed required test stops the run before downstream work. Retry with frozen gates and verify automatic promotion with unchanged freight. Repeat with only an advisory failure and verify continuation with a warning.
- [ ] Run competing workers and submit conflicting browser and CLI commands. Verify a single admission and one logical job with both attempts.

### Phase 5 — OCI release

Depends on phase 4, registry access and an operator trust policy. Verify remote digest equality, denied PR credentials, partial publication, network interruption after a successful push and repeat delivery of the publisher job. Accept only a complete receipt set. Link the manifest and per-destination receipts from the run page. Check partial and reconciled publication in the UI and prove a manual trigger cannot grant release rights.

- [ ] Automatically authorize publication only after the final gate and protected-ref checks. Verify a failed final gate never enqueues publication. Test untrusted PRs and manually submitted SHAs against operator policy.
- [ ] Isolate `cmd/publisher/` from build workers and obtain short-lived credentials scoped to the approved registry repository.
- [ ] Implement the OCI adapter in `internal/publish/`. Verify the stored layout, transfer the sealed bytes and compare the registry digest with the manifest.
- [ ] Persist a unique receipt per freight, artifact and destination. Reconcile existing remote digests on retry and fail on mismatches.
- [ ] Display the manifest and destination receipts on the run page. Simulate partial delivery, a lost push response and duplicate jobs to verify publication requires all receipts.

### Phase 6 — Compatibility and pilot

Depends on the end-to-end path and representative repositories. Compare selective and full runs on historical changes including toolchain, module, platform and runtime-data changes. Treat missed required labels as release blockers for that repository’s selective mode. Exercise full-scope recovery, artifact retention and recovery from service interruption before widening the supported matrix. Run browser tests for keyboard navigation, stale responses, expired evidence and reconnects. Compare dashboard totals and percentiles with recorded histories. Load-test concurrent polling and bounded reports while monitoring lease and scheduling latency before setting production refresh limits.

- [ ] Choose pilot repositories and record their Bazel versions, workspace modes, platforms, OCI rules and required suites.
- [ ] Replay historical changes in selective and full modes. Investigate missed required labels and keep affected repositories on full selection until the gaps are resolved.
- [ ] Exercise controller, worker and storage interruptions. Verify resumed runs retain evidence and referenced freight survives cleanup through the retry window.
- [ ] Run keyboard, reconnect, stale-response and expired-evidence scenarios in `web/tests/`. Reconcile dashboard counts and percentiles with recorded histories.
- [ ] Run the pilot load profile and a second profile with different traffic and dashboard targets. Measure scheduling, freshness and query latency against each profile.
- [ ] Change retention, concurrency, lease timing, dashboard windows and refresh intervals without rebuilding. Verify API and UI limits agree, active leases remain valid and cleanup preserves existing retry windows.
- [ ] Document the verified compatibility matrix, known selection limits and full-scope recovery procedure. Record a rollout decision for each pilot repository.

## Pilot decisions

These decisions set the pilot defaults. Phase 1 verifies the toolchain. Phase 6 measures capacity and dashboard performance before wider rollout.

### 1. Latest active Bazel LTS

Select the latest active Bazel LTS patch at certification time. The initial candidate is **Bazel 9.3.3 with Bzlmod and Target Determinator v0.1.11** on Linux amd64. Spotify focuses exhaustive testing on the latest LTS. Use the latest active LTS to choose an upgrade candidate, then pin exact versions and binary checksums for reproducible runs. Keep rolling releases out of the pilot. [Bazel release tracks](https://bazel.build/release) · [Bzlmod migration](https://bazel.build/external/migration) · [Spotify support policy](https://github.com/spotify/target-determinator#supported-bazel-versions) · [Target Determinator releases](https://github.com/spotify/target-determinator/releases)

In phase 1, record the resolved commit, flags and expected labels in `testdata/`. Re-run the discovery and full-selection comparisons before accepting upgrades. Add Bazel 8.9.0 as a second test lane only if a pilot repository needs it. Keep selective mode disabled for any repository with missed required targets.

### 2. Pilot repository and OCI contract

Start in this repository with a self-contained Bazel workspace at `testdata/oci-pilot/`. Give it a small Go service, a shared library, an unrelated target and a smoke test against the built image. Generate a temporary Git repository with known base and head commits from the fixture. This gives discovery an exact expected target set and keeps the first release test independent of production access.

Pin [rules_oci 2.3.5](https://registry.bazel.build/modules/rules_oci/2.3.5) and build `//app:image` with `oci_image` for `linux/amd64`. In phase 2, verify the default output contains one [OCI image layout](https://github.com/opencontainers/image-spec/blob/main/image-layout.md). Have `internal/freight/` verify the referenced blobs and record the image manifest digest separately from the Keystone freight digest. In phase 5, compare the remote manifest digest with the one tested. In phase 6, repeat this on a low-risk team-owned Bazel service with representative history before enabling real releases.

### 3. Adjustable capacity and retention defaults

Operators set concurrency, timing and retention in `keystone-server.yaml`. The initial concurrency limit is 10 jobs. Adjust storage provisioning and the phase 6 load profile independently as traffic changes.

- **Throughput.** Test 100 runs per day, bursts of 10 submissions in one minute and 10 concurrent worker jobs. Measure queue delay separately from execution time. With idle workers, target p95 enqueue-to-lease time under 5 seconds.
- **Retention.** Allow retries for 7 days after a terminal result. Retain private freight through that window, logs and test reports for 30 days, and searchable run history for 90 days. Protect active references and keep the last released baseline, release manifests and receipts while their releases are supported. Keep registry cleanup separate. Give unreferenced uploads a 24-hour grace period.
- **Storage.** Budget 250 GiB of private object storage initially. At 100 runs per day, 200 MiB of new freight per run for 7 days plus 10 MiB of evidence per run for 30 days totals about 166 GiB. The balance covers bursts and cleanup lag. Measure actual unique bytes and pinned data weekly. Size PostgreSQL, registry storage and backups separately.
- **Leases.** Start with a 60-second lease renewed every 15 seconds. Fence expired attempts before reassignment. Use a separate job deadline, initially 60 minutes for builds and tests. In phase 6, simulate missed renewals and long builds, then tune the lease from heartbeat delays and the deadline from job durations.

### 4. Configurable test gates and automatic promotion

In `keystone.yaml`, assign test labels or suites to named categories and list them as `required` or `advisory` per stage. A required failure stops the gate job and the pipeline. An advisory failure produces a warning. A successful stage advances automatically without human sign-off. Freeze these choices for retries.

Publish only for trusted protected refs after every required gate passes. Ship one `linux/amd64` image first. Add a multi-platform index when consumers also need another architecture, such as `linux/arm64`, and each image can be tested independently.

### 5. OpenID Connect and project roles

Use the organization's existing OpenID Connect provider. Use [Keycloak](https://www.keycloak.org/securing-apps/oidc-layers) for local integration tests or as the pilot provider if there is no existing issuer. Map trusted groups to roles per project in operator-managed configuration. Start with three cumulative roles.

- **Viewer** can inspect project statistics, runs and redacted evidence.
- **Developer** can also trigger runs and retry or cancel their own eligible runs.
- **Maintainer** can also retry or cancel any eligible run in that project.

Enforce access in `internal/httpapi/` for both CLI and browser requests. Deny unmapped users by default and test ownership and project boundaries in phase 3. No human role grants registry credentials or bypasses a gate. Only the publisher workload can write approved destinations. [OWASP authorization guidance](https://cheatsheetseries.owasp.org/cheatsheets/Authorization_Cheat_Sheet.html)

### 6. Adjustable dashboard defaults and performance targets

Operators tune dashboard windows and polling in `keystone-server.yaml`. Adjust viewer load, freshness and latency targets in the phase 6 load profile. The API and web UI share the effective settings.

Show 7 days by default, allow up to 30 days per statistics query and make 90 days of history browsable in pages. Poll visible active runs every 5 seconds and summaries every 30 seconds. Measure freshness from controller commit to visible update. Target p95 within 10 seconds for active runs and 45 seconds for summaries.

In phase 6, simulate 50 simultaneous viewers split equally between active runs and dashboards alongside 10 worker jobs. Target p95 read latency under 1 second for run detail and 2 seconds for statistics. Verify scheduling still meets the idle-worker target and no lease expires because of reporting load. Measure before adding caches or streaming.
