#!/usr/bin/env bash
set -euo pipefail

pbssr_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd -P)"
repo_root="$(git -C "$pbssr_root" rev-parse --show-toplevel)"
revision="${1:-HEAD}"
version="${2:-v0.1.0}"
tmp_dir="$(mktemp -d)"
trap 'rm -rf "$tmp_dir"' EXIT

if [[ "$pbssr_root" == "$repo_root" ]]; then
  source_prefix=""
else
  source_prefix="${pbssr_root#"$repo_root"/}"
fi

mkdir -p "$tmp_dir/src" "$tmp_dir/zipcheck"
git -C "$repo_root" archive "$revision" | tar -x -C "$tmp_dir/src"

# Pin the ZIP builder in a temporary module to keep it out of PBSSR's dependencies.
cat > "$tmp_dir/zipcheck/go.mod" <<'EOF'
module example.com/pbssr-zip-check

go 1.27.0

require golang.org/x/mod v0.42.0
EOF

cat > "$tmp_dir/zipcheck/main.go" <<'EOF'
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

verify_module() {
  local module_dir="$1" expected_path="$2"
  shift 2

  local source_dir="$module_dir"
  if [[ -n "$source_prefix" ]]; then
    if [[ "$module_dir" == "." ]]; then
      source_dir="$source_prefix"
    else
      source_dir="$source_prefix/$module_dir"
    fi
  fi
  local module_src="$tmp_dir/src/$source_dir"

  local module_path
  module_path="$(awk '$1 == "module" { print $2; exit }' "$module_src/go.mod")"
  if [[ "$module_path" != "$expected_path" ]]; then
    printf 'ERROR: %s/go.mod declares module %s, expected %s\n' "$module_dir" "$module_path" "$expected_path" >&2
    exit 1
  fi
  if grep -Eq '^[[:space:]]*replace[[:space:]]' "$module_src/go.mod"; then
    printf 'ERROR: %s/go.mod contains a local replace directive\n' "$module_dir" >&2
    exit 1
  fi

  local archive="$tmp_dir/$(printf '%s' "$module_path" | tr '/' '_').zip"
  (cd "$tmp_dir/zipcheck" && GOWORK=off go run -mod=mod main.go "$module_path" "$version" "$module_src") > "$archive"

  local entries prefix
  entries="$(unzip -Z1 "$archive")"
  prefix="$module_path@$version/"
  if [[ -n "$(grep -vF "$prefix" <<< "$entries")" ]]; then
    printf 'ERROR: module ZIP %s contains entries outside %s\n' "$module_path" "$prefix" >&2
    exit 1
  fi

  for asset in "$@"; do
    local out="$tmp_dir/asset"
    if ! unzip -p "$archive" "$prefix$asset" > "$out"; then
      printf 'ERROR: missing %s in %s module ZIP\n' "$asset" "$module_path" >&2
      exit 1
    fi
    cmp "$module_src/$asset" "$out"
  done

  local zip_gomod
  if ! zip_gomod="$(unzip -p "$archive" "${prefix}go.mod")"; then
    printf 'ERROR: missing go.mod in %s module ZIP\n' "$module_path" >&2
    exit 1
  fi
  if grep -Eq '^[[:space:]]*replace[[:space:]]' <<< "$zip_gomod"; then
    printf 'ERROR: module ZIP %s contains a replace directive\n' "$module_path" >&2
    exit 1
  fi

  if [[ "$module_dir" == "." ]]; then
    if [[ -n "$(grep -E "^${prefix}(nodejs|pocketbase|cache/redis)/" <<< "$entries")" ]]; then
      printf 'ERROR: root module ZIP %s includes nested module files\n' "$module_path" >&2
      exit 1
    fi
  fi

  printf 'Verified %s module ZIP (%s files)\n' "$module_path" "$(wc -l <<< "$entries" | tr -d ' ')"
}

verify_module . github.com/nedpals/pbssr \
  LICENSE \
  runtime/shims/third_party/web-streams-polyfill/polyfill.js \
  runtime/shims/third_party/web-streams-polyfill/LICENSE
verify_module nodejs github.com/nedpals/pbssr/nodejs LICENSE go.mod nodejs.go
verify_module pocketbase github.com/nedpals/pbssr/pocketbase LICENSE go.mod adapter.go
verify_module cache/redis github.com/nedpals/pbssr/cache/redis LICENSE go.mod go.sum store.go
