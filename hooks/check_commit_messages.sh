#!/usr/bin/env bash
# SPDX-License-Identifier: MPL-2.0

set -euo pipefail

usage() {
  printf 'Usage: %s BASE_REF HEAD_REF\n' "$0" >&2
}

if (( $# != 2 )); then
  usage
  exit 2
fi

base_ref=$1
head_ref=$2

# A zero object ID is 40 hex digits in SHA-1 repositories and 64 in SHA-256.
is_zero_object_id() {
  [[ $1 =~ ^(0{40}|0{64})$ ]]
}

if [[ -z $base_ref || -z $head_ref ]]; then
  printf 'error: both BASE_REF and HEAD_REF are required\n' >&2
  usage
  exit 2
fi

if is_zero_object_id "$base_ref" || is_zero_object_id "$head_ref"; then
  printf 'error: zero object IDs are not valid commit range refs\n' >&2
  exit 1
fi

if ! repo_root=$(git rev-parse --show-toplevel 2>/dev/null); then
  printf 'error: run this script inside a Git worktree\n' >&2
  exit 1
fi

if ! base_commit=$(git -C "$repo_root" rev-parse --verify --end-of-options "${base_ref}^{commit}" 2>/dev/null); then
  printf 'error: cannot resolve base ref %s\n' "$base_ref" >&2
  exit 1
fi

if ! head_commit=$(git -C "$repo_root" rev-parse --verify --end-of-options "${head_ref}^{commit}" 2>/dev/null); then
  printf 'error: cannot resolve head ref %s\n' "$head_ref" >&2
  exit 1
fi

# A pull request head may contain commits that are not descendants of the
# base tip. A common ancestor still proves that the refs belong to one history
# and lets rev-list select only commits reachable from the head but not base.
if ! merge_base=$(git -C "$repo_root" merge-base "$base_commit" "$head_commit" 2>/dev/null); then
  printf 'error: base ref %s and head ref %s have no common history\n' "$base_ref" "$head_ref" >&2
  exit 1
fi

if ! pre_commit_bin=$(command -v pre-commit); then
  printf 'error: pre-commit is required to validate commit messages\n' >&2
  exit 127
fi

tmp_dir=$(mktemp -d "${TMPDIR:-/tmp}/keystone-commit-messages.XXXXXX")
cleanup() {
  rm -rf -- "$tmp_dir"
}
trap cleanup EXIT HUP INT TERM

commit_list=$tmp_dir/commits
if ! git -C "$repo_root" rev-list --reverse --topo-order "${base_commit}..${head_commit}" > "$commit_list"; then
  printf 'error: cannot enumerate commits from %s to %s\n' "$base_ref" "$head_ref" >&2
  exit 1
fi

failed=0
while IFS= read -r commit; do
  [[ -z $commit ]] && continue
  message_file=$tmp_dir/$commit.message

  if ! git -C "$repo_root" show --quiet --format=%B "$commit" > "$message_file"; then
    printf 'error: cannot read commit message for %s\n' "$commit" >&2
    failed=1
    continue
  fi

  printf 'Checking commit %s\n' "$commit"
  if ! (
    cd "$repo_root"
    unset GIT_DIR GIT_WORK_TREE
    # No hook id: run the whole commit-msg stage, so the non-empty guard
    # runs alongside commitlint.
    "$pre_commit_bin" run \
      --hook-stage commit-msg \
      --commit-msg-filename "$message_file"
  ); then
    printf 'error: commit %s has an invalid commit message\n' "$commit" >&2
    failed=1
  fi
done < "$commit_list"

if (( failed != 0 )); then
  printf 'error: commit-message validation failed for %s..%s\n' "$base_ref" "$head_ref" >&2
  exit 1
fi

if [[ -n $merge_base ]]; then
  printf 'Commit-message validation passed for %s..%s\n' "$base_ref" "$head_ref"
fi
