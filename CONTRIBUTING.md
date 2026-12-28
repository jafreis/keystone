# Contributing to Keystone

This guide covers the local checks that run on each commit, the commit message
format that CI enforces, and how to fix common hook failures. Keystone has no
README, so this file is the contributor guide.

## Prerequisites

Install these tools and put them on `PATH` in the shell that makes commits:

- Python 3. CI uses Python 3.13.
- pre-commit 3.2.0 or later. CI uses 4.3.0.
- Node.js 22.12 or later, for the commitlint environment.
- Go 1.27.1, the version in `go.mod`.

## Install the hooks

Run this once in your clone, from the repository root:

```sh
pre-commit install --allow-missing-config --hook-type pre-commit --hook-type commit-msg
```

- `--hook-type` installs both stages, even on a branch without
  `.pre-commit-config.yaml`. With `--allow-missing-config` alone, pre-commit
  installs both stages when the config is present, because it reads
  `default_install_hook_types` from it. On a branch without the config it
  installs only the `pre-commit` stage, so commit messages are not checked
  locally.
- `--allow-missing-config` keeps commits working on branches that do not have
  `.pre-commit-config.yaml` yet. Git worktrees share one hooks directory, so
  without the flag a commit on such a branch fails.

## What runs on each commit

The `pre-commit` stage runs file hygiene checks, `gofmt`, `go vet`, `go test`
and the commit message guard tests. Hooks run only when the staged files match
their pattern, so a commit that does not touch Go files skips the Go checks.
A `go test` run on a cold cache took about 9 seconds on the development
machine.

The `commit-msg` stage runs commitlint, which checks the commit header, and
rejects empty messages and messages that contain only comment lines.

## Commit messages

Use the Conventional Commits format, which follows the Angular convention:

```text
type(scope): subject
```

The scope is optional.

- `type` is lowercase and is one of `build`, `chore`, `ci`, `docs`, `feat`,
  `fix`, `perf`, `refactor`, `revert`, `style` or `test`.
- The subject is not empty, does not end with a period, and is not in sentence
  case, start case, pascal case or upper case. Write it in lowercase words.
- The header is 100 characters or fewer. Body and footer lines are also 100
  characters or fewer.
- Mark a breaking change with `!` after the type or scope, such as
  `feat!: replace the baseline field`, or with a `BREAKING CHANGE:` footer.
- Merge, revert, fixup and squash messages that Git or GitHub generates are
  accepted.

Valid examples:

```text
feat(discovery): resolve pinned revision baselines
fix: handle an empty revision list
test(discovery): isolate Git helpers from inherited variables
chore: update the pre-commit revisions
feat!: replace the baseline field
```

Invalid examples:

| Message | Why it fails |
| --- | --- |
| `update some files` | No type |
| `testdata: add fixture` | `testdata` is not a type. Use `test:` instead. |
| `feat: Add thing` | The subject is in sentence case. Use `feat: add thing`. |
| `fix: handle the error.` | The subject ends with a period. |
| An empty message, or only comment lines | The local guard rejects it. commitlint skips empty input, so it cannot. |

Earlier commits that use `testdata:` are not rechecked. The rules apply to new
commits.

## Run the checks yourself

From the repository root:

```sh
pre-commit run --all-files
python3 hooks/test_check_nonempty_commit_message.py
python3 hooks/test_check_commit_messages.py
python3 hooks/test_commitlint_policy.py
./hooks/check_commit_messages.sh origin/main HEAD
```

`test_commitlint_policy.py` is skipped when pre-commit is not installed. The
last command needs `origin/main` to be fetched, and it checks every commit
message in the range.

## Pull requests and CI

The `Commit validation` workflow runs on each pull request and each push to
`main`. It runs the hook tests, every configured hook on every file, and the
commit message check on every commit in the range.

`git commit --no-verify` skips the local hooks, but it does not skip CI. A
commit with a bad message fails the pull request.

Pull request titles are not checked. Keystone's squash merges can use the pull
request title as the commit header, so a bad title is caught by the check on
the push to `main`, after the merge.

## Troubleshooting

- **`go: command not found` during a commit.** Go is not on `PATH` in that
  shell. This happens with agent and GUI tools that do not load your login
  shell. Add Go 1.27.1 to `PATH` in that environment, then commit again.
- **A commit fails on a branch without `.pre-commit-config.yaml`.** Reinstall
  the hooks with the command in [Install the hooks](#install-the-hooks),
  including `--allow-missing-config`.
- **commitlint does not run locally.** Reinstall the hooks with both
  `--hook-type` flags.
- **`pre-commit: command not found`.** Install pre-commit 3.2.0 or later and
  make sure it is on `PATH`.
- **The first commit is slow or fails to download.** pre-commit creates the
  commitlint environment on first use, which needs network access and Node.js.
