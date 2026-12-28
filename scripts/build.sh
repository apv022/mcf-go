#!/bin/sh
# Builds release binaries into dist/, the same bytes for the same commit and Go
# version wherever it runs.
#
#   scripts/build.sh [OS/ARCH...]
set -eu
cd "$(dirname "$0")/.."
targets=${*:-linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64 windows/arm64 android/arm64}
commit=$(git rev-parse HEAD)
[ -z "$(git status --porcelain --untracked-files=no)" ] || commit="$commit+changes"
mkdir -p dist
rm -f dist/mcf-go-* dist/SHA256SUMS
for target in $targets; do
	os=${target%/*} arch=${target#*/}
	suffix=
	[ "$os" = windows ] && suffix=.exe
	CGO_ENABLED=0 GOFLAGS= GOOS=$os GOARCH=$arch go build -trimpath -buildvcs=false \
		-ldflags "-s -w -X main.commit=$commit" -o "dist/mcf-go-$os-$arch$suffix" ./cmd/mcf-go
done
cp LICENSE THIRD_PARTY_LICENSES.txt dist/
cd dist
sha256sum mcf-go-* > SHA256SUMS
cat SHA256SUMS
