# Discovery fixture

This directory is a small, dependency-free Bzlmod workspace for Phase 1
discovery checks. It is intentionally separate from Keystone's own Git history:
`init.sh` copies the readable source trees into a new directory and creates a
deterministic two-commit repository there.

## Create a fixture repository

From the Keystone checkout, pass a destination that does not already exist:

```sh
destination=$(mktemp -d "${TMPDIR:-/tmp}/keystone-discovery.XXXXXX")
rmdir "$destination"
testdata/discovery/init.sh "$destination"
```

The helper prints the resolved commit IDs after success:

```text
fixture-base <base commit SHA>
fixture-head <head commit SHA>
```

The destination is detached at `fixture-head`, has a single parent from
`fixture-base`, contains no remote, and is clean. The helper rejects an
existing destination without changing it. A copy, Git, or checkout failure
returns nonzero; a partial destination is left for inspection or disposal by
the caller, and no successful revision pair is printed.

The head changes exactly these four paths:

```text
cases/direct.txt
cases/transitive.txt
cases/generator.txt
cases/selected.txt
```

The generated files under Bazel's output tree are ignored and are never part of
either commit.

### Configuration flavors

Pass `changed` or `default` as a second argument to commit a `keystone.yaml`
for that flavor at the base. The file is copied from `keystone/changed.yaml` or
`keystone/default.yaml`, so `keystone discover --validate-only` can read the
fixture:

```sh
testdata/discovery/init.sh "$destination" changed
```

The file is identical at both revisions, so the head still changes exactly the
four paths above. Without the argument, the commits contain no configuration
file and their SHAs are unchanged. An unknown flavor exits with status 2 before
any directory is created.

## Graph and expected labels

The discovery scope is `//cases:all`, Bazel's package-wide target pattern. The
scope contains the seven native `genrule` targets in `cases/`; the source files
and generated output files are dependency nodes, not labels in the top-level
scope.

| Edited input | Dependency path | Expected affected labels |
| --- | --- | --- |
| `direct.txt` | direct input of `//cases:direct` | `//cases:direct` |
| `transitive.txt` | rule label `//cases:transitive_bridge` → `//cases:transitive` | `//cases:transitive`, `//cases:transitive_bridge` |
| `generator.txt` | `//cases:generate` → `generated.txt` → `//cases:generated_consumer` | `//cases:generate`, `//cases:generated_consumer` |
| `selected.txt` | active only through the changed `select()` branch of `//cases:configured` | `//cases:configured` when changed is active |

`//cases:unrelated` consumes the stable `unrelated.txt` and must not be
selected. `default.txt` is also stable. The `config` package owns the
`fixture_flavor=changed` `config_setting`, keeping the configuration edge
explicit and outside the `cases` target scope.

`expected.json` records two complete, sorted, duplicate-free sets:

* `--define=fixture_flavor=changed` selects
  `//cases:configured`, `//cases:direct`, `//cases:generate`,
  `//cases:generated_consumer`, `//cases:transitive`, and
  `//cases:transitive_bridge`.
* `--define=fixture_flavor=default` selects the same set without
  `//cases:configured`, because the changed `selected.txt` branch is inactive.

`scope_labels` lists the seven labels in the compatible scope, including
`//cases:unrelated`. The certifier reads this list instead of deriving it, and
it rejects a list that is unsorted, duplicated, missing an expected label or
missing `//cases:unrelated`.

The `--ignore_all_rc_files` startup flag and the host platform recorded in the
JSON are controls for the later comparison. The same startup flags,
configuration flags and platform must be applied at both revisions.

## Local inspection

After materialization, verify the history and exact file diff with Git:

```sh
git -C "$destination" show-ref --verify --quiet refs/heads/fixture-base
git -C "$destination" show-ref --verify --quiet refs/heads/fixture-head
git -C "$destination" diff --name-status fixture-base fixture-head
git -C "$destination" status --short
git -C "$destination" remote
```

The name-status diff should contain four `M` entries for the paths listed
above; status and remote should be empty.

Run the focused Git-environment regression from the Keystone checkout:

```sh
testdata/discovery/regression.sh
```

It injects an outside `GIT_DIR`, template directory and config override,
then verifies that the generated destination owns its history and the outside
repository remains unchanged. It also checks both flavor arguments and rejects
an unknown flavor before any directory is created.

## Selection comparison

`cmd/keystone/fixture_test.go` runs `keystone discover` on a generated fixture
and compares the written manifest with `expected.json`. Both lanes run the same
cases: the two flavors, three malformed Target Determinator outputs, missing
history, and two unreadable heads.

The fake lane runs on every host:

```sh
go test -count=1 -v -run '^TestFixtureSelectionFakeTools$' ./cmd/keystone/
```

It checks the fixture, configuration, revision, fallback and manifest wiring.
It is **not** evidence that Bazel selects the right labels.

The pinned lane runs the real pinned tools. It is skipped unless both variables
are set, and it fails when only one is set. The pins are for Linux amd64 only:

```sh
KEYSTONE_TEST_BAZEL=/absolute/path/to/bazel-9.3.3-linux-x86_64 \
KEYSTONE_TEST_TARGET_DETERMINATOR=/absolute/path/to/target-determinator.linux.amd64 \
go test -count=1 -v -run '^TestFixtureSelectionPinnedTools$' ./cmd/keystone/
```

The malformed-output cases keep the real Bazel, so it resolves the full scope,
and replace only Target Determinator with a fake that injects the fault. The
pinned lane cannot observe whether the real Target Determinator starts in the
missing-history case, because the binary cannot log. The fake lane checks that
it does not run.

The `Discovery fixture` workflow (`.github/workflows/discovery-fixture.yml`)
downloads both binaries from `toolchain.json`, checks their SHA-256 digests, and
runs this lane alongside `certify.py`. It is not a required check.

## Toolchain certification

`toolchain.json` pins the active Bazel LTS lane and the exact Target
Determinator release. The verifier is intentionally local-only: it accepts
staged binary paths, checks both SHA-256 digests before invoking either binary,
requires Linux amd64, and writes separate stdout/stderr files plus
`summary.json` to an evidence directory. It uses fresh temporary fixture and
Bazel output locations, sanitizes Git environment overrides for every nested
Git call, and contains timed-out process groups before reaping them.

The pinned assets are:

| Tool | Release and commit | Asset | SHA-256 |
| --- | --- | --- | --- |
| Bazel | 9.3.3 / `b592da4fc035ac04d163aa8700b594793edadba5` | `bazel-9.3.3-linux-x86_64` | `24f30faa845410547a4fdeaa8d083e2eb9e95438b996ca76a0102ff8ef171334` |
| Target Determinator | v0.1.11 / `cd8c7d7dd61d7c573063146bcc33e69df7457bb9` | `target-determinator.linux.amd64` | `2d79303c325159f066df9e609559611cf7da211cc9e2d09b9c1ac941a28b0696` |

The release pages and expanded asset digest pages are recorded in
`toolchain.json`. On Linux amd64, stage the exact versioned assets and verify
them before running the verifier:

```sh
artifact_dir=$(mktemp -d "${TMPDIR:-/tmp}/keystone-discovery-assets.XXXXXX")
curl --fail --location --retry 2 --connect-timeout 15 --max-time 300 \
  --output "$artifact_dir/bazel-9.3.3-linux-x86_64" \
  https://github.com/bazelbuild/bazel/releases/download/9.3.3/bazel-9.3.3-linux-x86_64
curl --fail --location --retry 2 --connect-timeout 15 --max-time 300 \
  --output "$artifact_dir/target-determinator.linux.amd64" \
  https://github.com/spotify/target-determinator/releases/download/v0.1.11/target-determinator.linux.amd64
printf '%s  %s\n' \
  24f30faa845410547a4fdeaa8d083e2eb9e95438b996ca76a0102ff8ef171334 \
  "$artifact_dir/bazel-9.3.3-linux-x86_64" | sha256sum -c -
printf '%s  %s\n' \
  2d79303c325159f066df9e609559611cf7da211cc9e2d09b9c1ac941a28b0696 \
  "$artifact_dir/target-determinator.linux.amd64" | sha256sum -c -
chmod 755 "$artifact_dir/bazel-9.3.3-linux-x86_64" \
  "$artifact_dir/target-determinator.linux.amd64"
```

Run the repeatable certification from the Keystone checkout. Use a new empty
evidence directory for every attempt:

```sh
evidence_dir=$(mktemp -d "${TMPDIR:-/tmp}/keystone-discovery-evidence.XXXXXX")
python3 testdata/discovery/certify.py \
  --bazel "$artifact_dir/bazel-9.3.3-linux-x86_64" \
  --target-determinator "$artifact_dir/target-determinator.linux.amd64" \
  --evidence-dir "$evidence_dir"
```

The verifier materializes a detached, clean fixture, resolves and records both
Git SHAs, checks the exact four-path diff, and runs the same Bzlmod cquery
scope at base and head for both `--define=fixture_flavor=changed` and
`--define=fixture_flavor=default`. At head the compatible scope must contain
all seven rule labels. It then checks the selected `srcs` branch, builds
`//cases:generate` and `//cases:generated_consumer` in both configurations,
and compares both generated output files byte-for-byte with head's
`cases/generator.txt`.

Bazel 9.3.3's default cquery label formatter appends a configuration suffix.
The direct verifier queries therefore request label-only Starlark output with
`--output=starlark --starlark:expr=target.label`; the strict newline and
in-scope parser is still applied to Target Determinator stdout independently.

The exact Target Determinator argument vector is constructed as an argument
array and recorded in `summary.json`; its shape is:

```text
target-determinator -working-directory <absolute-fixture> \
  -bazel <verified-bazel> -targets //cases:all -nocache_results \
  -before-query-error-behavior fatal \
  -bazel-startup-opts --ignore_all_rc_files \
  -bazel-startup-opts --output_user_root=<fresh-scratch-root> \
  -bazel-opts --define=fixture_flavor=<changed-or-default> \
  <full-fixture-base-sha>
```

The final positional argument is the sole comparison operand. Successful
stdout must be complete, newline-delimited, in-scope labels. The verifier
normalizes only canonical main-repository spellings (`@@//...`, `@//...` or
`@_main//...`) and requires exact sets: six labels for `changed` and five for
`default`; `//cases:configured` is present only for `changed`, and
`//cases:unrelated` is absent from both. Bazel server mode is retained so
Target Determinator can query configuration state after cquery; the verifier
shuts the bounded server down after each comparison.

The focused verifier tests exercise a wrong checksum (the binary is not
executed), canonical-label normalization, malformed output, and a fake
comparison that emits a plausible label before exiting nonzero:

```sh
python3 -m unittest discover -s testdata/discovery -p 'certify_test.py' -v
testdata/discovery/regression.sh
```

### Certification record

The pin was recorded on 2026-12-18 after checking the Bazel support matrix and
the tagged Target Determinator release. `git ls-remote` resolved Bazel tag
`9.3.3` and Target Determinator tag `v0.1.11` to the full commits recorded in
`toolchain.json`. Both official Linux amd64 assets were
downloaded into isolated temporary space and their observed SHA-256 values
matched `toolchain.json`; `file` identified both as x86-64 Linux ELF files.
The host for this session is Darwin arm64. Its existing Podman VM exited before
exposing a Linux socket, so the pinned binaries could not be invoked here.
Consequently, the two workspace rows remain **uncertified/unavailable**: no
Bazel query, build, or Target Determinator result is recorded, and the Phase 1
toolchain checkbox in `docs/PLAN.md` is intentionally not marked complete.

The local structural evidence that did pass was the eight-test verifier suite,
`testdata/discovery/regression.sh` (including ambient-Git isolation), Python
bytecode compilation, and the published asset digest checks above. A fresh
Linux amd64 rerun is still required before using this pair as discovery
evidence; the Phase 1 checkbox remains open until both configuration rows have
actual query, build and comparison results recorded here.

The missing-history and malformed-output cases in `fixture_test.go` do not
change this canonical two-commit fixture. The test injects their faults: a
shallow clone for missing history, and a fake Target Determinator for malformed
output. Deletion and head-vs-head checks still need separate fixtures or tests.
The JSON is fixture expectation data, not the production selection-manifest
contract.
