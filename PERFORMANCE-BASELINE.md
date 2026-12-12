# PBSSR performance baseline

Measured 2026-12-12 on a clean checkout of `origin/master` at
`c9960b4e42759c921a0f2797d4d6b585b08046f9`, before documentation edits.
Remote `master` was checked against that SHA. This is a baseline for #140,
not a release gate or a performance budget.

Environment: Go `go1.27.4 darwin/arm64` (the module-selected toolchain),
macOS Darwin 23.6.0, Apple M3, 8 physical and 8 logical CPUs; default
`GOMAXPROCS` (benchmark suffix `-8`). The host was shared: load averages were
about 2 before the run, and Paseo, its daemon, Firefox and other processes were
active during it. Scheduling and resource contention can affect these numbers;
compare changes on the same host under quieter, comparable conditions.

From `pbssr/`, with no source changes:

```sh
go version
go env GOOS GOARCH GOMAXPROCS
sysctl -n machdep.cpu.brand_string hw.logicalcpu hw.physicalcpu
uptime
ps -A -o %cpu=,comm= | sort -nr | head -10
go test -run '^$' -bench '^(BenchmarkColdVMInit|BenchmarkRenderWarmPool|BenchmarkRenderParallel|BenchmarkFetchDocumentWarmPool|BenchmarkFetchParallelSubrequests|BenchmarkFetchStreamingResponse|BenchmarkServeFetchStreaming)$' -benchmem -benchtime=1s -count=3 .
```

All seven benchmarks passed. Each row reports the median time of three runs,
with allocation figures from that same run; the time range shows run-to-run
variation. Times for parallel rendering are throughput-normalized ns/op, not
individual request latency.

| Existing benchmark | Workload | Median ns/op (range) | B/op | allocs/op |
| --- | --- | ---: | ---: | ---: |
| `BenchmarkColdVMInit` | Fresh VM per Fetch | 452,519 (451,953–465,507) | 868,018 | 11,148 |
| `BenchmarkRenderWarmPool` | Minimal render, pool of 4 | 69,503 (66,745–70,843) | 104,676 | 1,540 |
| `BenchmarkRenderParallel` | Parallel minimal renders, pool of 8 | 28,382 (27,850–32,806) | 101,730 | 1,518 |
| `BenchmarkFetchDocumentWarmPool` | Render with one in-process Fetch, pool of 4 | 86,527 (86,425–87,415) | 111,264 | 1,625 |
| `BenchmarkFetchParallelSubrequests` | Three concurrent in-process Fetch subrequests, pool of 4 | 175,614 (168,508–206,679) | 205,654 | 2,870 |
| `BenchmarkFetchStreamingResponse` | Consume a streamed Fetch response, pool of 4 | 133,838 (131,539–138,475) | 154,893 | 2,248 |
| `BenchmarkServeFetchStreaming` | Serve a stream to a discard/flush writer, pool of 4 | 144,696 (144,441–154,562) | 148,747 | 2,082 |

These synthetic benchmarks include request creation and response consumption;
warmup is outside the timed loop. The cold and pooled cases use different
bundles, so they are not a controlled fresh-versus-pooled comparison. Streaming
measures completion, not time to first byte or network delivery. Allocation
metrics are Go allocations per operation, not retained memory.

This root-package selection omits the existing React 19 and Preact fixture
benchmarks in `examples/ssr-fixtures` (including cached and streaming variants).
It also does not establish the full release benchmark coverage in #140: cold
compile, matched pooled versus fresh workloads, email, retained memory, and
native/binary calls remain to be measured. No claim is made about those cases.
