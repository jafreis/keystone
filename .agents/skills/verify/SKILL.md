---
name: verify
description: Verify a requested Keystone application or Harness change and report exact evidence, unavailable checks and remaining risk.
---

# Verification

Inspect unstaged, staged and relevant untracked changes first and use the
requested scope. Identify commands from manifests and repository documents; do
not claim application checks passed when no module, target or test suite
exists.

## Application changes

When a Go module, Bazel workspace, web manifest or test runner exists, use its
declared toolchain and run focused formatting, tests, static checks and
concurrency checks for affected paths where supported. Read
`../keystone-validation/SKILL.md` for affected product contracts and use
synthetic fixtures, fake transports and deterministic clocks unless an
explicitly authorized live check is in scope. Report every command, result and
contract covered. Commands that modify files are implementation work rather
than a read-only shortcut.

## Harness changes

- Validate frontmatter, nonempty names and descriptions, name/directory
  agreement and distinct triggers for all eight skills.
- Resolve actual relative Markdown links and root-relative Harness references;
  label proposed application paths instead of treating them as existing files.
- Compare canonical role bodies and shared metadata with every supported
  adapter; check documented host-only metadata and orphaned files.
- Review routing, authority boundaries, context size, clean/no-change behavior,
  missing context and unavailable-check reporting.
- Run `git diff --check` and inspect the complete tracked and untracked diff.

These checks establish local consistency, not editor discovery, host schema
support, account access, model behavior or runtime safety. Do not install
tools, hooks, generators or product scaffolding; rerun CI; push, publish,
deploy or access external systems implicitly. End with passed checks, failures
or unavailable checks and remaining risks.
