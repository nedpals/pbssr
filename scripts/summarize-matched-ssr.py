#!/usr/bin/env python3
"""Summarize raw matched Goja/Node benchmark outputs.

Usage: python3 scripts/summarize-matched-ssr.py <raw-dir>
"""

import json
import re
import statistics
import sys
from pathlib import Path


def load_json(path):
    if not path.exists():
        return None
    return json.loads(path.read_text(encoding="utf-8"))


def median(values):
    return statistics.median(values) if values else 0.0


def round3(value):
    return f"{value:.3f}"


def parse_metric_fields(fields):
    metrics = {}
    for i in range(1, len(fields) - 1):
        value = fields[i]
        unit = fields[i + 1]
        if unit in ("ns/op", "B/op", "allocs/op", "page-B"):
            try:
                metrics[unit] = float(value)
            except ValueError:
                pass
    return metrics


def parse_go_bench(text):
    samples = {}
    for line in text.splitlines():
        if not line.startswith("BenchmarkMatchedEngine/"):
            continue
        fields = line.split()
        if len(fields) < 4:
            continue
        name = re.sub(r"-\d+$", "", fields[0])
        parts = name.split("/")
        if len(parts) != 4:
            continue
        _, variant, case, charset = parts
        metrics = parse_metric_fields(fields)
        if "ns/op" not in metrics:
            continue
        entry = samples.setdefault(
            (variant, case, charset),
            {"ns": [], "bop": [], "allocs": []},
        )
        entry["ns"].append(metrics["ns/op"])
        if "B/op" in metrics:
            entry["bop"].append(metrics["B/op"])
        if "allocs/op" in metrics:
            entry["allocs"].append(metrics["allocs/op"])
    return samples


def summarize_engine(go_profile, node_engine, go_bench):
    print("## In-process matched engine")
    print()
    print("Each cell is the shared fixture bundle's in-process fetch/parse/render/bootstrap pipeline")
    print("with full body drain. Go p50 comes from the phase profile; Node p50 is the median across")
    print("repeated runs. Render/serialize are bundle Server-Timing phases; allocations are reported")
    print("for Go only.")
    print()
    if not go_profile or not node_engine:
        print("(engine profile or Node engine data missing)")
        return
    go_cells = {}
    for cell in go_profile.get("cells", []):
        go_cells[(cell["variant"], cell["case"], cell["charset"])] = cell
    node_groups = {}
    for cell in node_engine.get("cells", []):
        key = (cell["variant"], cell["case"], cell["charset"])
        node_groups.setdefault(key, []).append(cell)

    go_payloads = {p["key"]: (p["bytes"], p["sha256"]) for p in go_profile.get("payloads", [])}
    node_payloads = {p["key"]: (p["bytes"], p["sha256"]) for p in node_engine.get("payloads", [])}
    payload_match = go_payloads == node_payloads
    print(f"Payload bytes/sha match Go engine and Node engine input tables: {payload_match}")
    if not payload_match:
        print(f"  go={go_payloads}")
        print(f"  node={node_payloads}")
    print()
    print(
        "variant\tcase\tcharset\tbody_bytes\tpayload_bytes\tgo_wall_p50_ms\tnode_wall_p50_ms\t"
        "node_to_go_wall\tgo_render_p50_ms\tnode_render_p50_ms\tgo_serialize_p50_ms\t"
        "node_serialize_p50_ms\tgo_bench_median_ms\tgo_B_per_op\tgo_allocs_per_op"
    )
    for key in sorted(go_cells, key=lambda item: (item[0], item[1], item[2])):
        go_cell = go_cells[key]
        nodes = node_groups.get(key, [])
        go_wall = go_cell["wall_ms"]["p50_ms"]
        go_render = go_cell["phases_ms"].get("render", {}).get("p50_ms", 0.0)
        go_serialize = go_cell["phases_ms"].get("serialize", {}).get("p50_ms", 0.0)
        bench = go_bench.get(key, {})
        go_bench_ms = median(bench.get("ns", [])) / 1e6 if bench.get("ns") else 0.0
        if nodes:
            node_wall_p50 = median([cell["wall_ms"]["p50_ms"] for cell in nodes])
            node_render = median(
                [cell["phases_ms"].get("render", {}).get("p50_ms", 0.0) for cell in nodes]
            )
            node_serialize = median(
                [cell["phases_ms"].get("serialize", {}).get("p50_ms", 0.0) for cell in nodes]
            )
            ratio = node_wall_p50 / go_wall if go_wall else 0.0
            node_wall_text = round3(node_wall_p50)
            ratio_text = f"{ratio:.3f}"
            node_render_text = round3(node_render)
            node_serialize_text = round3(node_serialize)
        else:
            node_wall_text = ratio_text = node_render_text = node_serialize_text = "n/a"
        print(
            f"{key[0]}\t{key[1]}\t{key[2]}\t{go_cell['body_bytes']}\t{go_cell['payload_bytes']}\t"
            f"{round3(go_wall)}\t{node_wall_text}\t{ratio_text}\t"
            f"{round3(go_render)}\t{node_render_text}\t{round3(go_serialize)}\t{node_serialize_text}\t"
            f"{round3(go_bench_ms)}\t{median(bench.get('bop', [])):.0f}\t"
            f"{median(bench.get('allocs', [])):.0f}"
        )


def summarize_load_file(path, title):
    report = load_json(path)
    if not report:
        return
    print()
    print(f"## {title}")
    print()
    rows = report.get("aggregate", [])
    print(
        "mode\tvariant\tcase\tcharset\truns\trate_rps\tscheduled\tsucceeded\terrors\ttimeouts\t"
        "achieved_rps\tbody_bytes\tp50_ms\tp95_ms\tp99_ms\tmax_ms\tttfb_p50_ms\tttfb_p95_ms\t"
        "ttfb_p99_ms\tcpu_avg_cores\tcpu_total_ms\tidle_rss_mb\tpeak_rss_mb_median\tpeak_rss_mb_max"
    )
    for row in rows:
        print(
            f"{row['mode']}\t{row['variant']}\t{row['case']}\t{row['charset']}\t{row['runs']}\t"
            f"{row['rate_rps']:.0f}\t{row['scheduled']}\t{row['succeeded']}\t{row['errors']}\t"
            f"{row['timeouts']}\t{row['achieved_rps']:.3f}\t{row['body_bytes']}\t"
            f"{round3(row['latency_ms']['p50_ms'])}\t{round3(row['latency_ms']['p95_ms'])}\t"
            f"{round3(row['latency_ms']['p99_ms'])}\t{round3(row['latency_ms']['max_ms'])}\t"
            f"{round3(row['ttfb_ms']['p50_ms'])}\t{round3(row['ttfb_ms']['p95_ms'])}\t"
            f"{round3(row['ttfb_ms']['p99_ms'])}\t{row['cpu_avg_cores_median']:.3f}\t"
            f"{row['cpu_total_ms_median']:.3f}\t{row['idle_rss_kb_median']/1024.0:.1f}\t"
            f"{row['peak_rss_kb_median']/1024.0:.1f}\t{row['peak_rss_kb_max']/1024.0:.1f}"
        )


def parse_cache_bench(text):
    rows = {}
    for line in text.splitlines():
        if not line.startswith(("BenchmarkResponseCacheLarge", "BenchmarkLargeCacheDocument")):
            continue
        fields = line.split()
        if len(fields) < 4:
            continue
        name = re.sub(r"-\d+$", "", fields[0])
        metrics = parse_metric_fields(fields)
        if "ns/op" not in metrics:
            continue
        entry = rows.setdefault(name, {"ns": [], "bop": [], "allocs": [], "page_b": []})
        entry["ns"].append(metrics["ns/op"])
        if "B/op" in metrics:
            entry["bop"].append(metrics["B/op"])
        if "allocs/op" in metrics:
            entry["allocs"].append(metrics["allocs/op"])
        if "page-B" in metrics:
            entry["page_b"].append(int(metrics["page-B"]))
    return rows


def summarize_cache(out_dir):
    print()
    print("## Fully drained large cache hits")
    print()
    print("benchmark\truns\tpage_bytes\tmedian_ns_per_op\tmedian_ms_per_op\tmedian_B_per_op\tmedian_allocs_per_op")
    for label, filename in (
        ("local", "cache-local.txt"),
        ("redis-replica", "cache-redis.txt"),
    ):
        path = out_dir / filename
        if not path.exists():
            continue
        rows = parse_cache_bench(path.read_text(encoding="utf-8"))
        for name, data in sorted(rows.items()):
            ns = median(data["ns"])
            print(
                f"{label}/{name}\t{len(data['ns'])}\t{int(median(data['page_b']))}\t"
                f"{ns:.0f}\t{ns/1e6:.4f}\t{median(data['bop']):.0f}\t{median(data['allocs']):.0f}"
            )


def main():
    if len(sys.argv) != 2:
        raise SystemExit("usage: summarize-matched-ssr.py <raw-dir>")
    out_dir = Path(sys.argv[1])
    verify = load_json(out_dir / "verify.json")
    if verify:
        records = verify.get("records", [])
        print(f"## Equivalence verification ({len(records)} records)")
        print()
        print(
            f"all_equivalent={verify.get('all_equivalent')} "
            f"bytes_equal={sum(1 for r in records if r['bytes_equal'])}/{len(records)} "
            f"dom_equal={sum(1 for r in records if r['dom_equal'])}/{len(records)} "
            f"bootstrap_equal={sum(1 for r in records if r['bootstrap_equal'])}/{len(records)} "
            f"elapsed_ms={verify.get('elapsed_ms')}"
        )
        template_by_case = {}
        for record in records:
            if record.get('go_template'):
                template_by_case[(record['case'], record['charset'])] = record['go_template']
        template_records = list(template_by_case.values())
        if template_records:
            print(
                f"go_template: cases={len(template_records)} "
                f"dom_equal={sum(1 for r in template_records if r['dom_equal'])}/{len(template_records)} "
                f"bootstrap_equal={sum(1 for r in template_records if r['bootstrap_equal'])}/{len(template_records)} "
                f"bytes_equal={sum(1 for r in template_records if r['bytes_equal'])}/{len(template_records)}"
            )
        stream_records = [r for r in records if r.get('pbssr_stream')]
        if stream_records:
            print(
                f"stream_semantics: checks={len(stream_records)} "
                f"chunked={sum(1 for r in stream_records if r['pbssr_stream']['chunked'] and r['node_stream']['chunked'])}/{len(stream_records)} "
                f"min_chunks={min(min(r['pbssr_stream']['chunks'], r['node_stream']['chunks']) for r in stream_records)}"
            )
        print()
    go_profile = load_json(out_dir / "engine-go-profile.json")
    node_engine = load_json(out_dir / "engine-node.json")
    go_bench_path = out_dir / "engine-go-bench.txt"
    go_bench = parse_go_bench(go_bench_path.read_text(encoding="utf-8")) if go_bench_path.exists() else {}
    summarize_engine(go_profile, node_engine, go_bench)
    summarize_load_file(out_dir / "load-main.json", "Sustained open-arrival load: pooled PBSSR vs Node sidecar")
    summarize_load_file(out_dir / "load-cache.json", "Sustained open-arrival load: warm cache hits (1,000-item page)")
    summarize_load_file(out_dir / "load-fresh.json", "Sustained open-arrival load: PBSSR pooled vs fresh VMs")
    summarize_load_file(out_dir / "load-stream.json", "Sustained open-arrival load: streaming TTFB")
    summarize_load_file(out_dir / "load-template.json", "Native Go html/template HTTP load")
    summarize_cache(out_dir)


if __name__ == "__main__":
    main()
