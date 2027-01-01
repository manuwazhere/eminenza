#!/bin/bash
# build.sh COMMIT OUT: the binary to deploy (amd64), from the files of the
# commit and nothing else. Two builds of a commit are the same file.
# build.sh --release COMMIT DIR: the files of a release, in a folder that is
# new or empty: eminenza-linux-amd64, eminenza-linux-arm64, the two scripts of
# the installation, the licenses and the SHA256SUMS of all of them (the names
# scripts/install looks for).
set -euo pipefail
usage() { echo "usage: build.sh COMMIT OUT | build.sh --release COMMIT DIR" >&2; exit 2; }
release=
if [ "${1:-}" = --release ]; then release=1; shift; fi
[ $# = 2 ] || usage
out=$(realpath -m "$2")
cd "$(git rev-parse --show-toplevel)"
c=$(git rev-parse --verify "$1^{commit}"); day=$(git show -s --format=%cs "$c")
if [ -n "$release" ] && [ -d "$out" ] && [ -n "$(ls -A "$out")" ]; then echo "build.sh: $out is not empty" >&2; exit 2; fi
d=$(mktemp -d); trap 'rm -rf "$d"' EXIT
git archive "$c" | tar -xf - -C "$d"
p=github.com/manuwazhere/eminenza/internal/build
cd "$d"
# The Go that builds is the one of go.mod: the licenses name it, and another one
# makes another file.
want=go$(sed -n 's/^go //p' go.mod); have=$(go env GOVERSION)
if [ "$have" != "$want" ]; then echo "build.sh: go.mod says $want, and this is $have" >&2; exit 1; fi
# build ARCH FILE
build() { CGO_ENABLED=0 GOOS=linux GOARCH=$1 go build -tags nowebtorrent -trimpath -ldflags="-s -w -X $p.Commit=$c -X $p.Date=$day" -o "$2" ./cmd/eminenza; }
if [ -z "$release" ]; then
	build amd64 "$out"
	sha256sum "$out"
	exit
fi
mkdir -p "$out"
build amd64 "$out/eminenza-linux-amd64" & one=$!
build arm64 "$out/eminenza-linux-arm64" & two=$!
wait "$one" && wait "$two" || { echo "build.sh: a build failed" >&2; exit 1; }
cd "$out"
install -m 0755 "$d"/scripts/install/eminenza-{install,proxmox}.sh .
install -m 0644 "$d"/{LICENSE,THIRD_PARTY_LICENSES} .
sha256sum eminenza-linux-amd64 eminenza-linux-arm64 eminenza-install.sh eminenza-proxmox.sh LICENSE THIRD_PARTY_LICENSES >SHA256SUMS
cat SHA256SUMS
