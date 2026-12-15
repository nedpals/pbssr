#!/usr/bin/env bash
set -euo pipefail

cd "$(dirname "${BASH_SOURCE[0]}")/.."
fuzz_time="${1:-3s}"

run_fuzz() {
  local package="$1"
  local target="$2"
  go test "$package" -run '^$' -fuzz "^${target}$" -fuzztime "$fuzz_time" -parallel 2
}

run_fuzz . FuzzLoadBuildManifestRawJSON
run_fuzz . FuzzLoadBuildManifestPaths
run_fuzz . FuzzSiteMountPaths
run_fuzz . FuzzCopyPageHeaders
run_fuzz . FuzzCacheKeyAndPartition
run_fuzz ./fetch FuzzNormalizeFetchURL
run_fuzz ./fetch FuzzExtractHeadersAndBody
run_fuzz ./runtime FuzzURLResolution
run_fuzz ./runtime FuzzParseAndStringifyJSON
