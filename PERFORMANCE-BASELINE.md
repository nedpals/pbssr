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
The expanded baseline below adds matched workloads, direct runtime calls, email
and retained memory.

## Expanded runtime baseline

Measured 2026-12-15 on the #140 branch based on `20028feb`. The machine was
an Apple M3 with eight physical and logical CPUs running Darwin 23.6.0.
Go 1.27.4 ran with four logical processors for each benchmark. The
shared host reported load averages of 10.06, 8.56 and 5.49 immediately before
the run. Treat the observed variation as part of the baseline.

Run from `pbssr/`:

```sh
GOTOOLCHAIN=go1.27.4 go test -run '^$' -bench . -benchmem -benchtime=500ms -count=3 -cpu=4 . ./email ./runtime/runtimetest
GOTOOLCHAIN=go1.27.4 go test -run '^$' -bench '^BenchmarkRetainedHeap' -benchmem -benchtime=4096x -count=3 -cpu=4 .
```

Each row uses the median of three time samples with allocations from that
sample. Cold compile and VM initialization include the initial request and
teardown. The matched SSR workloads use the same handler and request.
Buffered and streaming `ServeFetch` deliver the same HTML, with the streaming
case using a zero-delay timer. These measure completion to a discard writer.
The parallel results measure throughput. The raw pooled email benchmark
uses the underlying runtime on the same fixture with explicit pooling.

| Benchmark | Median ns/op (range) | B/op | allocs/op |
| --- | ---: | ---: | ---: |
| `BenchmarkRenderWarmPool` | 72,282 (71,689–74,144) | 101,811 | 1,507 |
| `BenchmarkFetchDocumentWarmPool` | 93,895 (93,007–97,064) | 111,190 | 1,625 |
| `BenchmarkFetchStreamingResponse` | 144,740 (140,232–154,136) | 155,465 | 2,158 |
| `BenchmarkColdVMInit` | 491,637 (476,536–557,387) | 863,530 | 11,091 |
| `BenchmarkRenderParallel` | 39,310 (38,205–42,709) | 99,107 | 1,485 |
| `BenchmarkFetchParallelSubrequests` | 178,943 (164,363–192,393) | 209,780 | 2,926 |
| `BenchmarkServeFetchStreaming` | 150,566 (148,288–152,980) | 155,384 | 2,158 |
| `BenchmarkColdCompileAndVMInit` | 538,037 (528,824–538,502) | 882,372 | 11,331 |
| `BenchmarkSSRMatchedFresh` | 543,064 (505,670–548,910) | 870,498 | 11,153 |
| `BenchmarkSSRMatchedPooled` | 74,555 (71,756–84,023) | 102,198 | 1,510 |
| `BenchmarkServeFetchBuffered` | 56,656 (54,076–59,799) | 70,600 | 1,099 |
| `BenchmarkRuntimeCallPooled` | 11,707 (11,702–13,016) | 12,552 | 366 |
| `BenchmarkRuntimeCallFresh` | 471,322 (445,012–483,992) | 729,013 | 11,069 |
| `BenchmarkRuntimeCallBytesPooled` | 12,345 (12,309–12,640) | 12,141 | 371 |
| `BenchmarkRuntimeCallBytesFresh` | 482,629 (476,522–483,548) | 727,963 | 11,091 |
| `BenchmarkEmailRenderFresh` | 363,743 (362,707–447,503) | 686,921 | 9,016 |
| `BenchmarkEmailTemplateRenderFresh` | 380,245 (369,997–390,954) | 686,873 | 9,016 |
| `BenchmarkEmailRawPooledCall` | 13,734 (13,585–13,974) | 15,499 | 412 |
| `BenchmarkEmailRenderFreshParallel` | 408,273 (251,117–484,384) | 685,998 | 9,014 |
| `BenchmarkEmailRawPooledCallParallel` | 8,736 (8,074–13,306) | 15,475 | 413 |
| `BenchmarkCallPooled` | 15,235 (14,996–15,377) | 16,130 | 417 |
| `BenchmarkCallFresh` | 386,735 (379,032–448,183) | 690,510 | 9,058 |

### Retained heap after 4,096 renders

The pooled case warms one VM and uses the default recycling policy. The fresh
case compiles before timing and keeps no idle VM. The benchmark forces GC
twice before and after each measured run and reads process-wide `HeapAlloc`.
The delta includes Go runtime state and test-process noise. These are
before-and-after samples for a bounded workload.

| Mode | Median ns/op (range) | B/op | allocs/op | Post-GC live heap range | Post-GC heap delta range | Idle VMs |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| Pooled | 74,231 (71,766–74,436) | 102,468 | 1,513 | 2,131–2,137 KiB | +16,744 to +18,008 B | 1 |
| Fresh | 501,582 (494,914–521,085) | 870,474 | 11,153 | 1,531–1,542 KiB | +1,680 to +8,176 B | 0 |

## Consumer resource limits

Measured on `74660773` with Go 1.27.4 (darwin/arm64), Node 24.18.0, and each
project's pinned pnpm version. Both web apps used frozen lockfiles and built
their production client, SSR and email outputs.

| Consumer | SSR entry bytes | Email entry bytes | Largest external map bytes |
| --- | ---: | ---: | ---: |
| Place App | 2,005,525 | 954,165 | 14,992,668 |
| WebDavao | 480,173 | 967,162 | 2,795,828 |

| Consumer fixture workload | Responses | Largest HTTP response bytes | Max Fetch attempts | Max simultaneous Fetch calls per render | Max combined Fetch body bytes per render |
| --- | ---: | ---: | ---: | ---: | ---: |
| Place App end-to-end SSR scenarios | 36 | 46,334 | 2 | 1 | 912 |
| WebDavao seeded content pages | 50 | 54,734 | 2 | 1 | 3,442 |

The Place workload repeats `TestSSREndToEnd` three times with its built
frontend. The WebDavao workload seeds a fresh local PocketBase database for
each of ten repetitions and requests the home page, events index, sample
event, newsletter index and sample newsletter issue via its Go router.
Both run without the race detector. A temporary Go test overlay records
Place response Content-Length and WebDavao recorder body size. It uses the
existing Fetch ledger to record admission count, maximum active calls, and
the difference between initial and remaining body allowance at run end.
Only nine Place renders entered Fetch. Several scenarios intentionally served
a shell, redirect, or error. All fifty WebDavao pages rendered successfully.
The overlay records counts and sizes only. It changes no configured limits.

The measured entries fit the fixed 16 MiB cap. Place's SSR map is already
about 89% of its separate 16 MiB allowance, so reducing the map ceiling would
leave little room for growth. The largest measured HTTP response was below
1% of the 8 MiB SSR ceiling. Keep the current defaults for these workloads.
In particular, avoid lowering the per-call or aggregate Fetch limits based on
small fixtures alone.

These are bounded local reads against fixture data. They do not measure upload
sizes, live traffic, slow peers, production concurrency, or retained heap.
The results do not justify adding a shared application limiter. Revisit
admission, timeout, and byte defaults with representative large payloads and
sustained concurrent traffic before calling #127 fully calibrated.
