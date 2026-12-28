#!/bin/sh
# Replaces a copy of the mcf-spec conformance corpus with that of one commit and
# records the commit in its file SOURCE. testdata/spec holds the corpus of MCF
# 1.0 and 1.1, testdata/spec-1.2 that of the 1.2 release candidate.
#
#   scripts/update-corpus.sh [--candidate] MCF_SPEC_CHECKOUT [COMMIT]
#   scripts/update-corpus.sh [--candidate] --check MCF_SPEC_CHECKOUT
#
# COMMIT defaults to the recorded one. --check changes nothing and fails when
# the copy differs from the recorded commit.
set -eu
cd "$(dirname "$0")/.."
candidate= check=
while :; do
	case "${1:-}" in
	--candidate) candidate=1 ;;
	--check) check=1 ;;
	*) break ;;
	esac
	shift
done
target=testdata/spec
if [ -n "$candidate" ]; then target=testdata/spec-1.2; fi
spec=${1:?usage: update-corpus.sh [--candidate] [--check] MCF_SPEC_CHECKOUT [COMMIT]}
commit=${2:-$(sed -n 's/^commit: //p' $target/SOURCE)}
commit=$(git -C "$spec" rev-parse --verify "$commit^{commit}")

if [ -n "$candidate" ]; then
	name="MCF 1.2-rc.1"
	paths="LICENSE CONTENT-LICENSE.md schemas/1.2 conformance/1.2 fixtures/1.2 courses/interactive-showcase"
else
	name="MCF 1.0 and 1.1"
	paths="LICENSE CONTENT-LICENSE.md schemas/1.0 schemas/1.1 fixtures courses/minimal courses/feature-showcase courses/calculus-i"
	paths="$paths $(git -C "$spec" ls-tree --name-only "$commit" conformance/ | grep '\.yaml$')"
fi
copy=$(mktemp -d)
trap 'rm -rf "$copy"' EXIT
# shellcheck disable=SC2086
git -C "$spec" archive "$commit" -- $paths | tar -x -C "$copy"
if [ -z "$candidate" ]; then rm -rf "$copy/fixtures/1.2"; fi # belongs to a later version
cat > "$copy/SOURCE" <<EOF
The $name conformance corpus, copied by scripts/update-corpus.sh. Do not edit.
repository: https://github.com/apv022/mcf-spec
commit: $commit
EOF
if [ -n "$check" ]; then
	diff -r "$copy" $target && echo "$target matches $commit"
	exit
fi
rm -rf $target
mv "$copy" $target
mkdir "$copy"
chmod 755 $target
echo "copied $(find $target -type f | wc -l) files of $commit"
if [ -n "$candidate" ]; then cp $target/schemas/1.2/* schemas/1.2/; fi
