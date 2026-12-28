#!/bin/sh

set -eu

if [ "$#" -lt 1 ] || [ "$#" -gt 2 ]; then
    echo "usage: $0 DESTINATION [changed|default]" >&2
    exit 2
fi

destination=$1
flavor=
if [ "$#" -eq 2 ]; then
    case "$2" in
    changed | default)
        flavor=$2
        ;;
    *)
        echo "unknown configuration flavor: $2" >&2
        echo "usage: $0 DESTINATION [changed|default]" >&2
        exit 2
        ;;
    esac
fi

if [ -e "$destination" ] || [ -L "$destination" ]; then
    echo "refusing to overwrite existing destination: $destination" >&2
    exit 1
fi

script_dir=$(CDPATH= cd "$(dirname "$0")" && pwd)
git_bin=$(command -v git)
destination_parent=$(CDPATH= cd "$(dirname "$destination")" && pwd -P)
destination="$destination_parent/$(basename "$destination")"
mkdir "$destination"
init_template="$destination/.git-template"
mkdir "$init_template"

git_fixture() {
    env -i \
        HOME="$destination" \
        TMPDIR="$destination" \
        GIT_CONFIG_NOSYSTEM=1 \
        GIT_CONFIG_SYSTEM=/dev/null \
        GIT_CONFIG_GLOBAL=/dev/null \
        GIT_AUTHOR_NAME="${GIT_AUTHOR_NAME-}" \
        GIT_AUTHOR_EMAIL="${GIT_AUTHOR_EMAIL-}" \
        GIT_AUTHOR_DATE="${GIT_AUTHOR_DATE-}" \
        GIT_COMMITTER_NAME="${GIT_COMMITTER_NAME-}" \
        GIT_COMMITTER_EMAIL="${GIT_COMMITTER_EMAIL-}" \
        GIT_COMMITTER_DATE="${GIT_COMMITTER_DATE-}" \
        "$git_bin" -C "$destination" \
        -c core.autocrlf=false \
        -c core.eol=lf \
        -c core.hooksPath=/dev/null \
        -c commit.gpgSign=false \
        -c tag.gpgSign=false \
        "$@"
}

cp -R "$script_dir/base/." "$destination/"
if [ -n "$flavor" ]; then
    cp "$script_dir/keystone/$flavor.yaml" "$destination/keystone.yaml"
fi

git_fixture init --quiet --template="$init_template" --object-format=sha1
rmdir "$init_template"
git_fixture config user.name "Keystone Fixture"
git_fixture config user.email "keystone-fixture@example.invalid"

export GIT_AUTHOR_NAME="Keystone Fixture"
export GIT_AUTHOR_EMAIL="keystone-fixture@example.invalid"
export GIT_COMMITTER_NAME="Keystone Fixture"
export GIT_COMMITTER_EMAIL="keystone-fixture@example.invalid"
export GIT_AUTHOR_DATE="2024-01-01T00:00:00Z"
export GIT_COMMITTER_DATE="2024-01-01T00:00:00Z"

git_fixture add --all
git_fixture commit --quiet --no-gpg-sign --no-verify -m "fixture base"
base_sha=$(git_fixture rev-parse HEAD)

for relative_path in \
    cases/direct.txt \
    cases/transitive.txt \
    cases/generator.txt \
    cases/selected.txt
do
    cp "$script_dir/head/$relative_path" "$destination/$relative_path"
done

export GIT_AUTHOR_DATE="2024-01-01T00:00:01Z"
export GIT_COMMITTER_DATE="2024-01-01T00:00:01Z"

git_fixture add --all
git_fixture commit --quiet --no-gpg-sign --no-verify -m "fixture head"
head_sha=$(git_fixture rev-parse HEAD)

git_fixture update-ref refs/heads/fixture-base "$base_sha"
git_fixture update-ref refs/heads/fixture-head "$head_sha"
git_fixture checkout --quiet --detach "$head_sha"

printf 'fixture-base %s\nfixture-head %s\n' "$base_sha" "$head_sha"
