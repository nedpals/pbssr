#!/usr/bin/env bash
set -euo pipefail

pbssr_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd -P)"
repo_root="$(git -C "$pbssr_root" rev-parse --show-toplevel)"
revision="${1:-HEAD}"
tmp_dir="$(mktemp -d)"
trap 'rm -rf "$tmp_dir"' EXIT

if [[ "$pbssr_root" == "$repo_root" ]]; then
  archive_path=""
  module_source="."
  module_dir="pbssr"
else
  archive_path="${pbssr_root#"$repo_root"/}"
  module_source="$archive_path"
  module_dir="$module_source"
fi

module_line="$(git -C "$repo_root" show "$revision:$module_source/go.mod" | awk '$1 == "module" { print $2; exit }')"
if [[ -z "$module_line" ]]; then
  printf 'Could not read module path from %s/go.mod at %s\n' "$module_source" "$revision" >&2
  exit 1
fi

mkdir -p "$tmp_dir/$module_dir"
if [[ -n "$archive_path" ]]; then
  git -C "$repo_root" archive "$revision" "$archive_path" | tar -x -C "$tmp_dir"
else
  git -C "$repo_root" archive "$revision" | tar -x -C "$tmp_dir/$module_dir"
fi

# Pin the ZIP builder in a temporary module to keep it out of PBSSR's dependencies.
cat > "$tmp_dir/go.mod" <<'EOF'
module example.com/pbssr-zip-check

go 1.27.0

require golang.org/x/mod v0.42.0
EOF

cat > "$tmp_dir/main.go" <<'EOF'
package main

import (
	"log"
	"os"

	"golang.org/x/mod/module"
	"golang.org/x/mod/zip"
)

func main() {
	candidate := module.Version{Path: os.Args[1], Version: os.Args[2]}
	if err := zip.CreateFromDir(os.Stdout, candidate, os.Args[3]); err != nil {
		log.Fatal(err)
	}
}
EOF

version=v0.0.0
archive="$tmp_dir/pbssr.zip"
(cd "$tmp_dir" && GOWORK=off go run -mod=mod main.go "$module_line" "$version" "$module_dir") > "$archive"

for asset in polyfill.js LICENSE; do
  path="runtime/shims/third_party/web-streams-polyfill/$asset"
  unzip -p "$archive" "$module_line@$version/$path" > "$tmp_dir/asset"
  cmp "$tmp_dir/$module_dir/$path" "$tmp_dir/asset"
  printf 'Verified %s\n' "$path"
done
