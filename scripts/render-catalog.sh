#!/usr/bin/env bash
# Regenerate internal/render/catalog.json from the Render MCP server's source.
#
#   make render-catalog                          # pinned commit (RENDER_MCP_COMMIT)
#   make render-catalog RENDER_MCP_COMMIT=main   # latest
#
# Downloads only the tool-definition files via the GitHub API into a temp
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
gh api "repos/$repo/git/trees/$sha?recursive=1" --jq '.tree[].path' |
	grep -E '^pkg/.*tools\.go$' |
	while read -r path; do
		mkdir -p "$src/$(dirname "$path")"
		gh api "repos/$repo/contents/$path?ref=$sha" -H 'Accept: application/vnd.github.raw' >"$src/$path"
		echo "  $path"
	done

go run ./tools/rendercatalog -src "$src" -commit "$short" -out internal/render/catalog.json
git --no-pager diff --stat -- internal/render/catalog.json || true
