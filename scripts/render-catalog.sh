#!/usr/bin/env bash
# Regenerate internal/render/catalog.json from the Render MCP server's source.
#
#   make render-catalog                          # pinned commit (RENDER_MCP_COMMIT)
#   make render-catalog RENDER_MCP_COMMIT=main   # latest
#
# Downloads the source via the GitHub API, unpacks its packages into a temp
# directory, parses them with tools/rendercatalog, and never builds or runs
# Render's code. Requires: gh (authenticated), go.

set -euo pipefail
cd "$(dirname "$0")/.."

repo=render-oss/render-mcp-server
ref=${1:-main}
sha=$(gh api "repos/$repo/commits/$ref" --jq .sha)
short=${sha:0:12}

src=$(mktemp -d)
trap 'rm -rf "$src"' EXIT

echo "fetching tool definitions from $repo@$short"
gh api "repos/$repo/tarball/$sha" | tar -xzf - -C "$src" --strip-components=1 --exclude='*_test.go' --exclude='*_gen.go' '*/pkg'

go run ./tools/rendercatalog -src "$src" -commit "$short" -out internal/render/catalog.json
git --no-pager diff --stat -- internal/render/catalog.json || true
