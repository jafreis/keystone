# AI Harness

This Harness is a repository guidance layer for Keystone development. It
routes work, records evidence expectations and keeps product requirements
separate from proposed implementation paths. It does not implement the
application, grant runtime permissions, create provider access or authorize
delegation.

## Authority and current checkout

Read the [Keystone specification](../SPEC.md) for product scope, pipeline
contracts and security boundaries, the [delivery plan](../PLAN.md) for phase
sequencing and acceptance, and the [root guidance](../../AGENTS.md) for shared
constraints and routing. The documents report requirements and proposed work;
inspect the checkout before making claims about what is implemented.

At the baseline where this Harness is introduced, the checkout contains the
license and the two product documents but no Go module, Bazel workspace, web
manifest, test runner, application sources, CI workflow or live integration.
That is a dated baseline, not a permanent rule. Recheck tracked and untracked
files and manifests before every state-dependent claim.

## Layout and routing

- [`AGENTS.md`](../../AGENTS.md) owns authority, scope, privacy, failure and
  authorization boundaries.
- `.agents/skills/` contains the eight workflow skills.
- [`REVIEW_GUIDELINES.md`](../../.agents/REVIEW_GUIDELINES.md) owns review
  categories, severity, verdicts and evidence requirements.
- `.agents/agent-templates/` contains canonical `code-review` and `verify`
  role bodies.
- `.augment/agents/` contains Augment adapters.
- `.github/agents/` contains repository GitHub Copilot adapters.
- `keystone-validation/references/scenarios.md` contains phase-linked product
  validation cases.

Use `feature` for a new capability, `fix` for a reproducible defect,
`task-spec` for an ordered breakdown, `code-review` for a requested local
review, and `verify` for checks. Add `keystone-validation` only for an
affected product contract or phase boundary. Use `harness-improvement` for
Harness changes and `session-retro` only when a retrospective is requested.

Load one primary workflow and only the relevant supporting references. A route
does not create a task or session, delegate work, grant credentials, call a
provider, publish a review or authorize deployment.

## Roles and host limits

The canonical roles are `code-review` and `verify`. Their shared name,
description and Markdown body match every supported adapter. Host metadata may
differ:

- Augment reviewers declare `read`, `grep` and `find`; Augment verifiers add
  `bash` and use the corresponding role color.
- GitHub Copilot reviewers declare `read` and `search`; verifiers add
  `execute`. Both adapters disable model invocation so an explicit host action
  starts them.

The reviewer role has no execution tool. The verifier may run an authorized
local check, but still reports unavailable application, host and network checks
and does not publish, deploy, call providers or create external state. Host
sandbox, permissions, tool names and defaults remain authoritative; file
placement does not prove editor discovery or host schema support.

## Supplying review context without diff access

The reviewer adapters are intentionally shell-free. When the host does not
expose the requested diff, the invoking session must provide the scoped patch,
the status of each path (`staged`, `unstaged` or `untracked`), and the base and
head or revision IDs. Include the relevant requirements and any necessary
context with the request. A reviewer that cannot verify a patch or base must
report incomplete coverage rather than infer a clean review.

Example staged-review request:

```text
Review the staged patch from base `main` to head `<revision-id>`.
Status: `src/example.go` staged, `docs/example.md` staged.
Scope: <paste the scoped patch here>
Use the repository review contract and report incomplete coverage if the
provided patch or revision cannot be verified.
```

The example supplies evidence to a read-only reviewer; it does not authorize
editing, shell execution, publication or other external action.

## Repeatable local validation

From the repository root:

1. Inspect `git status --short --untracked-files=all`, the complete diff and
   every new Harness path. Confirm the product documents are unchanged by the
   Harness task.
2. Parse the delimited YAML frontmatter in all eight
   `.agents/skills/*/SKILL.md` files and all six role files with Ruby `Psych`.
   Require mapping metadata, nonempty names and descriptions, unique skill and
   role names, and skill name/directory agreement.
3. Check role parity: compare each canonical role's shared name, description
   and Markdown body with its Augment and GitHub adapters. Verify only the
   documented host metadata and tool lists differ.
4. Resolve repository-local Markdown links case-sensitively. Check root-relative
   paths, scenario references, routing coverage and the authority/phase
   boundaries. Walk through a Phase 1 planning request, a review without a
   patch or base, verification with no application manifest, and a Harness-only
   edit.
5. Run `git diff --check` and an equivalent whitespace check that includes
   untracked additions. Scan Keystone paths and contents case-insensitively for
   source-project names, foreign paths, personal directories, private
   endpoints, credentials and secret canaries, excluding Git metadata.
6. Report passed checks, failures, unavailable checks and remaining risk. Do
   not turn a planned command, tool version or host adapter into runtime
   evidence merely because it appears in documentation.

These checks establish repository consistency. They do not establish
application behavior, editor discovery, hosted publication, live provider
compatibility, deployment safety or model behavior.

## Deliberate scope and maintenance

This change includes root routing, review criteria, eight workflows, one
phase-linked scenario reference, two canonical roles, four host adapters and
this usage guide. It intentionally excludes provenance and rule-assessment
records, pull-request review automation, PR templates and merge statuses,
model evaluations, application scaffolding, provider credentials and hosted
publication. Local commit hooks and the commit-validation workflow are separate
repository checks, documented in [`CONTRIBUTING.md`](../../CONTRIBUTING.md).

Keep each rule in one authoritative home: shared constraints in
[`AGENTS.md`](../../AGENTS.md), workflow behavior in a skill, affected product
cases in the scenario reference, review output in
[`REVIEW_GUIDELINES.md`](../../.agents/REVIEW_GUIDELINES.md) and role text in
the canonical templates. Update both host adapters whenever shared role text
changes. A new task type extends the root routing list; a new phase case
belongs in the scenario reference; a role change starts at its canonical
template.
