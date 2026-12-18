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
repository remains unchanged.

When a pinned Bazel lane is available, load the scope in both revisions and
both configurations, confirm the configured dependency edge, and build the
producer and consumer:

```sh
(
  cd "$destination"
  bazel --ignore_all_rc_files build \
    --define=fixture_flavor=changed \
    //cases:generate //cases:generated_consumer
)
```

Compare `bazel-bin/cases/generated.txt` with the head `generator.txt` bytes.
Run the same command with `fixture_flavor=default` and query both historical
revisions before relying on the expected labels.

## Toolchain certification handoff

This fixture does not pin or download Bazel or Target Determinator. The next
Phase 1 item owns the exact Bazel LTS and Target Determinator versions,
checksums, supported Linux platform, workspace mode, analysis flags and
invocation. Certification should materialize the head, pass the resolved
`fixture-base` SHA to the pinned comparison while the checkout is at head, and
compare complete validated output sets against both configuration entries in
`expected.json`. A failed comparison or invalid output is unavailable evidence
until the later discovery fallback implementation handles it.

Keep missing-history, malformed-output, deletion, fallback and head-vs-head
checks separate from this canonical two-commit fixture. The JSON is fixture
expectation data, not the production selection-manifest contract.
