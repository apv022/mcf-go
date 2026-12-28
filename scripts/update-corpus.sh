#!/bin/sh
# Replaces testdata/spec with the MCF 1.0 and 1.1 conformance corpus of one
# mcf-spec commit and records that commit in testdata/spec/SOURCE.
#
#   scripts/update-corpus.sh MCF_SPEC_CHECKOUT [COMMIT]
#   scripts/update-corpus.sh --check MCF_SPEC_CHECKOUT
#
# COMMIT defaults to the recorded one. --check changes nothing and fails when
# the copy differs from the recorded commit.
set -eu
cd "$(dirname "$0")/.."
target=testdata/spec
paths="LICENSE CONTENT-LICENSE.md schemas/1.0 schemas/1.1 fixtures courses/minimal courses/feature-showcase courses/calculus-i"

check=
if [ "${1:-}" = --check ]; then check=1; shift; fi
spec=${1:?usage: update-corpus.sh [--check] MCF_SPEC_CHECKOUT [COMMIT]}
commit=${2:-$(sed -n 's/^commit: //p' $target/SOURCE)}
commit=$(git -C "$spec" rev-parse --verify "$commit^{commit}")

copy=$(mktemp -d)
trap 'rm -rf "$copy"' EXIT
cases=$(git -C "$spec" ls-tree --name-only "$commit" conformance/ | grep '\.yaml$')
# shellcheck disable=SC2086
git -C "$spec" archive "$commit" -- $paths $cases | tar -x -C "$copy"
rm -rf "$copy/fixtures/1.2" # belongs to a later version
cat > "$copy/SOURCE" <<EOF
The MCF 1.0 and 1.1 conformance corpus, copied by scripts/update-corpus.sh. Do not edit.
repository: https://github.com/apv022/mcf-spec
commit: $commit
EOF
if [ -n "$check" ]; then
	diff -r "$copy" $target && echo "testdata/spec matches $commit"
	exit
fi
rm -rf $target
mv "$copy" $target
mkdir "$copy"
chmod 755 $target
echo "copied $(find $target -type f | wc -l) files of $commit"
