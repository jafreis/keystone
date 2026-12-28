#!/bin/sh

set -eu

script_dir=$(CDPATH= cd "$(dirname "$0")" && pwd)
git_bin=$(command -v git)
root=$(mktemp -d "${TMPDIR:-/tmp}/keystone-discovery-regression.XXXXXX")
trap 'rm -rf "$root"' 0 1 2 3 15

other="$root/other"
destination="$root/destination"
template="$root/template"
empty_template="$root/empty-template"
mkdir "$other" "$template" "$empty_template"
printf 'ambient template marker\n' >"$template/ambient-marker"

git_clean() {
    repository=$1
    shift
    env -i \
        HOME="$root" \
        TMPDIR="$root" \
        GIT_CONFIG_NOSYSTEM=1 \
        GIT_CONFIG_SYSTEM=/dev/null \
        GIT_CONFIG_GLOBAL=/dev/null \
        "$git_bin" -C "$repository" "$@"
}

git_clean "$other" init --quiet --template="$empty_template" --object-format=sha1
git_clean "$other" config user.name "Outside"
git_clean "$other" config user.email "outside@example.invalid"
printf 'outside\n' >"$other/sentinel"
git_clean "$other" add sentinel
git_clean "$other" -c commit.gpgSign=false commit --quiet -m outside

before_head=$(git_clean "$other" rev-parse HEAD)
before_refs=$(git_clean "$other" show-ref)
before_config=$(git_clean "$other" config --local --list)

GIT_DIR="$other/.git" \
GIT_TEMPLATE_DIR="$template" \
GIT_CONFIG_COUNT=1 \
GIT_CONFIG_KEY_0=user.name \
GIT_CONFIG_VALUE_0="Inherited Override" \
    "$script_dir/init.sh" "$destination" >"$root/output"

test -d "$destination/.git"
test "$(git_clean "$destination" rev-parse HEAD)" = "$(sed -n 's/^fixture-head //p' "$root/output")"
test "$(git_clean "$destination" rev-parse fixture-base)" = "$(sed -n 's/^fixture-base //p' "$root/output")"
test "$(git_clean "$destination" config --local user.name)" = "Keystone Fixture"
test ! -e "$destination/ambient-marker"

relative_workdir="$root/relative-workdir"
relative_destination="$relative_workdir/relative-destination"
relative_output="$root/relative-output"
relative_error="$root/relative-error"
mkdir "$relative_workdir"
(
    cd "$relative_workdir"
    GIT_DIR="$other/.git" \
    GIT_TEMPLATE_DIR="$template" \
    GIT_CONFIG_COUNT=1 \
    GIT_CONFIG_KEY_0=user.name \
    GIT_CONFIG_VALUE_0="Inherited Override" \
        "$script_dir/init.sh" relative-destination >"$relative_output" 2>"$relative_error"
)
test ! -s "$relative_error"
test -d "$relative_destination/.git"
test "$(git_clean "$relative_destination" rev-parse HEAD)" = "$(sed -n 's/^fixture-head //p' "$relative_output")"
test "$(git_clean "$relative_destination" rev-parse fixture-base)" = "$(sed -n 's/^fixture-base //p' "$relative_output")"
test "$(git_clean "$relative_destination" rev-list --count --all)" = 2
test -z "$(git_clean "$relative_destination" status --porcelain)"
test ! -e "$relative_destination/ambient-marker"

expected_paths=$(printf 'cases/direct.txt\ncases/generator.txt\ncases/selected.txt\ncases/transitive.txt')
for flavor in changed default; do
    flavor_destination="$root/flavor-$flavor"
    flavor_output="$root/flavor-$flavor-output"
    GIT_DIR="$other/.git" \
    GIT_TEMPLATE_DIR="$template" \
    GIT_CONFIG_COUNT=1 \
    GIT_CONFIG_KEY_0=user.name \
    GIT_CONFIG_VALUE_0="Inherited Override" \
        "$script_dir/init.sh" "$flavor_destination" "$flavor" >"$flavor_output"
    test "$(git_clean "$flavor_destination" rev-list --count --all)" = 2
    test -z "$(git_clean "$flavor_destination" status --porcelain)"
    test "$(git_clean "$flavor_destination" diff --name-only fixture-base fixture-head)" = "$expected_paths"
    expected_config=$(cat "$script_dir/keystone/$flavor.yaml")
    test "$(git_clean "$flavor_destination" show fixture-base:keystone.yaml)" = "$expected_config"
    test "$(git_clean "$flavor_destination" show fixture-head:keystone.yaml)" = "$expected_config"
    test "$(git_clean "$flavor_destination" rev-parse HEAD)" = "$(sed -n 's/^fixture-head //p' "$flavor_output")"
    test "$(git_clean "$flavor_destination" rev-parse fixture-base)" = "$(sed -n 's/^fixture-base //p' "$flavor_output")"
done

unknown_destination="$root/unknown-flavor"
unknown_output="$root/unknown-output"
unknown_error="$root/unknown-error"
if "$script_dir/init.sh" "$unknown_destination" bogus >"$unknown_output" 2>"$unknown_error"; then
    exit 1
fi
test ! -e "$unknown_destination"
test ! -s "$unknown_output"
grep -q 'unknown configuration flavor: bogus' "$unknown_error"
if "$script_dir/init.sh" "$root/extra-argument" changed extra >/dev/null 2>&1; then
    exit 1
fi
test ! -e "$root/extra-argument"

test "$(git_clean "$other" rev-parse HEAD)" = "$before_head"
test "$(git_clean "$other" show-ref)" = "$before_refs"
test "$(git_clean "$other" config --local --list)" = "$before_config"
if git_clean "$other" show-ref --verify --quiet refs/heads/fixture-base; then
    exit 1
fi
if git_clean "$other" show-ref --verify --quiet refs/heads/fixture-head; then
    exit 1
fi

GIT_DIR="$other/.git" \
GIT_WORK_TREE="$other" \
GIT_TEMPLATE_DIR="$template" \
GIT_CONFIG_COUNT=1 \
GIT_CONFIG_KEY_0=user.name \
GIT_CONFIG_VALUE_0="Inherited Override" \
PYTHONDONTWRITEBYTECODE=1 \
    python3 -B -m unittest discover -s "$script_dir" -p 'certify_test.py'
