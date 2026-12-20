#!/usr/bin/env bash
set -euo pipefail

# Run a command in a repository module. Released optional modules have no local
# replace directives, so they use a temporary Go workspace containing the core
# module and that optional module. The core module and runnable examples use
# their own module metadata (and local replacement directives, for examples).
usage() {
  printf 'usage: %s <module-dir> <command> [args...]\n' "$0" >&2
  exit 2
}

[[ $# -ge 2 ]] || usage
module_dir="$1"
shift

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd -P)"
case "$module_dir" in
  .)
    module_path="$repo_root"
    ;;
  nodejs|pocketbase|cache/redis)
    module_path="$repo_root/$module_dir"
    ;;
  examples/*)
    module_path="$repo_root/$module_dir"
    ;;
  *)
    printf 'unsupported module directory: %s\n' "$module_dir" >&2
    usage
    ;;
esac

case "$module_dir" in
  nodejs|pocketbase|cache/redis)
    work_dir="$(mktemp -d)"
    trap 'rm -rf "$work_dir"' EXIT
    core_version="$(awk '$1 == "github.com/nedpals/pbssr" { print $2; exit }' "$module_path/go.mod")"
    if [[ -z "$core_version" ]]; then
      core_version="v0.1.0"
    fi
    cat > "$work_dir/go.work" <<EOF
go 1.27.0

use (
	$module_path
)

replace github.com/nedpals/pbssr $core_version => $repo_root
EOF
    export GOWORK="$work_dir/go.work"
    ;;
  *)
    export GOWORK=off
    ;;
esac

cd "$module_path"
"$@"
