#!/usr/bin/env bash
set -euo pipefail

pbssr_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
revision="${1:-HEAD}"
tmp_dir="$(mktemp -d)"
trap 'rm -rf "$tmp_dir"' EXIT

git -C "$pbssr_root/.." archive "$revision" pbssr | tar -x -C "$tmp_dir"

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
	if err := zip.CreateFromDir(os.Stdout, candidate, "pbssr"); err != nil {
		log.Fatal(err)
	}
}
EOF

module=github.com/nedpals/playground/pbssr
version=v0.0.0
archive="$tmp_dir/pbssr.zip"
(cd "$tmp_dir" && GOWORK=off go run -mod=mod main.go "$module" "$version") > "$archive"

for asset in polyfill.js LICENSE; do
  path="runtime/shims/third_party/web-streams-polyfill/$asset"
  unzip -p "$archive" "$module@$version/$path" > "$tmp_dir/asset"
  cmp "$tmp_dir/pbssr/$path" "$tmp_dir/asset"
  printf 'Verified %s\n' "$path"
done
