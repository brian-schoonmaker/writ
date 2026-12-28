#!/usr/bin/env bash
# Build what a release has to download, into dist/:
#
#   make dist VERSION=0.1.0
#
# - an archive for each platform: writ, the policies and scenarios to start
#   from, and the licenses
# - the Kubernetes manifests, pointing at the release's image
# - checksums
#
# Files other than writ come from the last commit, not from local edits. The
# console has to be built first (make dist does).

set -euo pipefail
cd "$(dirname "$0")/.."

version=${1:?which version? For example: make dist VERSION=0.1.0}
[[ $version =~ ^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.]+)?$ ]] || { echo "$version: want a version like 0.1.0" >&2; exit 1; }
[[ -f internal/labui/dist/index.html ]] || { echo "build the lab console first: make lab-ui" >&2; exit 1; }
image=ghcr.io/brian-schoonmaker/writ:$version

rm -rf dist
mkdir dist
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
go run ./tools/notices > "$work/THIRD_PARTY_LICENSES"

for platform in linux/amd64 linux/arm64 darwin/amd64 darwin/arm64; do
  os=${platform%/*} arch=${platform#*/}
  name=writ_${version}_${os}_${arch}
  mkdir "$work/$name"
  CGO_ENABLED=0 GOOS=$os GOARCH=$arch go build -trimpath \
    -ldflags "-s -w -X github.com/brian-schoonmaker/writ/internal/version.release=$version" \
    -o "$work/$name/" ./cmd/writ
  git archive HEAD LICENSE NOTICE policies scenarios ':!policies/embed.go' | tar -x -C "$work/$name"
  cp "$work/THIRD_PARTY_LICENSES" "$work/$name/"
  tar -czf "dist/$name.tar.gz" -C "$work" "$name"
  echo "dist/$name.tar.gz"
done

for part in controller:deploy/k8s approvals:deploy/k8s/approvals; do
  file=dist/writ-${part%%:*}.yaml
  kubectl kustomize "${part#*:}" | sed "s|writ:dev|$image|g" > "$file"
  grep -q "$image" "$file" || { echo "$file doesn't use $image" >&2; exit 1; }
  echo "$file"
done

cd dist
if command -v sha256sum > /dev/null; then sha256sum -- * > "$work/sums"; else shasum -a 256 -- * > "$work/sums"; fi
mv "$work/sums" SHA256SUMS
