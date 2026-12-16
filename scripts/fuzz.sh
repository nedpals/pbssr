#!/usr/bin/env bash
set -euo pipefail

cd "$(dirname "${BASH_SOURCE[0]}")/.."
fuzz_time="${1:-3s}"
# Fuzz targets cover both canonical per-target manifest loading (LoadTargetManifest)
# and path containment for the shared v2 descriptor schema.

run_fuzz() {
  local package="$1"
  local target="$2"
  local out
  out="$(go test "$package" -run '^$' -fuzz "^${target}$" -fuzztime "$fuzz_time" -parallel 2 2>&1)"
  printf '%s\n' "$out"
  if grep -q 'no fuzz tests to fuzz' <<< "$out"; then
    echo "ERROR: fuzz target ${package} ${target} matched no fuzz tests" >&2
    return 1
  fi
}

run_fuzz . FuzzLoadBuildManifestRawJSON
run_fuzz . FuzzLoadSSRManifestPaths
run_fuzz . FuzzSiteMountPaths
run_fuzz . FuzzCopyPageHeaders
run_fuzz . FuzzCacheKeyAndPartition
run_fuzz ./fetch FuzzNormalizeFetchURL
run_fuzz ./fetch FuzzExtractHeadersAndBody
run_fuzz ./runtime FuzzURLResolution
run_fuzz ./runtime FuzzParseAndStringifyJSON
run_fuzz ./runtime FuzzNativeArgConversion
