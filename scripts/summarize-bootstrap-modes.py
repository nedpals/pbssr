#!/usr/bin/env python3
"""Summarize matched bootstrap mode benchmark outputs.

Usage: python3 scripts/summarize-bootstrap-modes.py <raw-dir>
"""

import json
import re
import statistics
import sys
from pathlib import Path


BOOTSTRAP_MODES = ("legacy", "escape", "raw", "combined")


def load_json(path):
    if not path.exists():
        raise SystemExit(f"missing raw file: {path}")
    return json.loads(path.read_text(encoding="utf-8"))


def parse_metrics(fields):
    metrics = {}
    for i in range(1, len(fields) - 1):
        try:
            metrics[fields[i + 1]] = float(fields[i])
        except ValueError:
            pass
    return metrics


def parse_go_bench(text):
    samples = {}
    for line in text.splitlines():
        if not line.startswith("BenchmarkMatchedBootstrapModes/"):
            continue
        fields = line.split()
        if len(fields) < 4:
            continue
        name = re.sub(r"-\d+$", "", fields[0])
        parts = name.split("/")
        if len(parts) != 4:
            continue
        _, variant, charset, mode = parts
        metrics = parse_metrics(fields)
        if "ns/op" not in metrics:
            continue
        entry = samples.setdefault(
            (variant, charset, mode),
            {"ns": [], "bop": [], "allocs": [], "page_b": [], "bootstrap_b": []},
        )
        entry["ns"].append(metrics["ns/op"])
        if "B/op" in metrics:
            entry["bop"].append(metrics["B/op"])
        if "allocs/op" in metrics:
            entry["allocs"].append(metrics["allocs/op"])
        if "page-B" in metrics:
            entry["page_b"].append(metrics["page-B"])
        if "bootstrap-B" in metrics:
            entry["bootstrap_b"].append(metrics["bootstrap-B"])
    return samples


def median_text(values):
    if not values:
        return "n/a"
    return f"{statistics.median(values):.3f}"


def runs_text(values):
    return "|".join(f"{value:.3f}" for value in values)


def main():
    if len(sys.argv) != 2:
        raise SystemExit("usage: summarize-bootstrap-modes.py <raw-dir>")
    out_dir = Path(sys.argv[1])
    go = load_json(out_dir / "engine-go-profile.json")
    node = load_json(out_dir / "engine-node.json")
    go_bench = parse_go_bench((out_dir / "engine-go-bench.txt").read_text(encoding="utf-8"))

    errors = []
    print("## Inputs and correctness")
    print()
    go_payloads = {item["key"]: item for item in go.get("payloads", [])}
    node_payloads = {item["key"]: item for item in node.get("payloads", [])}
    payload_match = set(go_payloads) == set(node_payloads) and all(
        go_payloads[key]["bytes"] == node_payloads[key]["bytes"]
        and go_payloads[key]["sha256"] == node_payloads[key]["sha256"]
        for key in go_payloads
    )
    if not payload_match:
        errors.append("Goja and Node input payload tables differ")
    print(f"payload_inputs_match={str(payload_match).lower()}")
    for key in sorted(go_payloads):
        item = go_payloads[key]
        print(
            f"payload key={key} bytes={item['bytes']} sha256={item['sha256']} "
            f"raw_reuse_eligible={str(item['raw_reuse_eligible']).lower()} "
            f"scope={item['raw_reuse_scope']}"
        )

    go_cells = go.get("cells", [])
    node_cells = node.get("cells", [])
    if not go.get("all_verified") or not go.get("all_mode_equal"):
        errors.append("Goja profile did not report verified mode equality")
    if len(go_cells) == 0:
        errors.append("Goja profile has no cells")

    groups = {}
    for cell in go_cells:
        key = (cell["variant"], cell["charset"])
        groups.setdefault(key, []).append(cell)
    mode_coverage_ok = True
    output_identity_ok = True
    for key, cells in sorted(groups.items()):
        modes = {cell["bootstrap"] for cell in cells}
        if modes != set(BOOTSTRAP_MODES):
            mode_coverage_ok = False
        if len({cell["body_sha256"] for cell in cells}) != 1:
            output_identity_ok = False
        if len({cell["bootstrap_sha256"] for cell in cells}) != 1:
            output_identity_ok = False
        if len({cell["body_bytes"] for cell in cells}) != 1:
            output_identity_ok = False
    if not mode_coverage_ok:
        errors.append("Goja profile is missing a bootstrap mode for a variant/charset group")
    if not output_identity_ok:
        errors.append("Goja bootstrap modes produced different output for a variant/charset")
    print(
        f"goja_groups={len(groups)} mode_coverage={str(mode_coverage_ok).lower()} "
        f"all_mode_outputs_equal={str(output_identity_ok).lower()} "
        f"go_bench_cells={len(go_bench)}"
    )

    go_outputs = {}
    for cell in go_cells:
        key = (cell["variant"], cell["charset"], cell["bootstrap"])
        go_outputs.setdefault(key, set()).add((cell["body_bytes"], cell["body_sha256"]))
    node_matches = 0
    node_mismatches = 0
    for cell in node_cells:
        key = (cell["variant"], cell["charset"], cell["bootstrap"])
        expected = go_outputs.get(key)
        if expected is not None and (cell["body_bytes"], cell["body_sha256"]) in expected:
            node_matches += 1
        else:
            node_mismatches += 1
    if node_mismatches:
        errors.append(f"Node outputs differ from Goja in {node_mismatches} cells")
    print(
        f"node_body_matches_goja={node_matches}/{len(node_cells)} "
        f"node_body_mismatches={node_mismatches}"
    )
    print()
    print("variant\tcharset\tbody_bytes\tbody_sha256\tbootstrap_bytes\tbootstrap_sha256\tdom_sha256")
    for key in sorted(groups):
        cell = groups[key][0]
        print(
            f"{key[0]}\t{key[1]}\t{cell['body_bytes']}\t{cell['body_sha256']}\t"
            f"{cell['bootstrap_bytes']}\t{cell['bootstrap_sha256']}\t{cell['dom_sha256']}"
        )

    print()
    print("## Goja bootstrap modes")
    print()
    print(
        "variant\tcharset\tbootstrap\twall_p50_ms\twall_runs_ms\trender_p50_ms\t"
        "render_runs_ms\tserialize_p50_ms\tserialize_runs_ms\tbody_bytes\tbootstrap_bytes\truns\titerations"
    )
    go_groups = {}
    for cell in go_cells:
        key = (cell["variant"], cell["charset"], cell["bootstrap"])
        go_groups.setdefault(key, []).append(cell)
    for key in sorted(go_groups):
        cells = sorted(go_groups[key], key=lambda item: item["run"])
        wall = [cell["wall_ms"]["p50_ms"] for cell in cells]
        render = [cell["phases_ms"]["render"]["p50_ms"] for cell in cells]
        serialize = [cell["phases_ms"]["serialize"]["p50_ms"] for cell in cells]
        first = cells[0]
        print(
            f"{key[0]}\t{key[1]}\t{key[2]}\t{median_text(wall)}\t{runs_text(wall)}\t"
            f"{median_text(render)}\t{runs_text(render)}\t{median_text(serialize)}\t"
            f"{runs_text(serialize)}\t{first['body_bytes']}\t{first['bootstrap_bytes']}\t"
            f"{len(cells)}\t{first['iterations']}"
        )

    print()
    print("## Goja allocations (BenchmarkMatchedBootstrapModes)")
    print()
    print(
        "variant\tcharset\tbootstrap\truns\tmedian_ms_per_op\tmedian_ns_per_op\t"
        "median_B_per_op\tmedian_allocs_per_op\tpage_bytes\tbootstrap_bytes"
    )
    for key in sorted(go_bench):
        entry = go_bench[key]
        ns = statistics.median(entry["ns"])
        print(
            f"{key[0]}\t{key[1]}\t{key[2]}\t{len(entry['ns'])}\t{ns / 1e6:.3f}\t{ns:.0f}\t"
            f"{statistics.median(entry['bop']):.0f}\t{statistics.median(entry['allocs']):.0f}\t"
            f"{statistics.median(entry['page_b']):.0f}\t{statistics.median(entry['bootstrap_b']):.0f}"
        )

    print()
    print("## Node bootstrap modes")
    print()
    print(
        "variant\tcharset\tbootstrap\twall_p50_ms\twall_runs_ms\trender_p50_ms\t"
        "render_runs_ms\tserialize_p50_ms\tserialize_runs_ms\tbody_bytes\truns\titerations"
    )
    node_groups = {}
    for cell in node_cells:
        key = (cell["variant"], cell["charset"], cell["bootstrap"])
        node_groups.setdefault(key, []).append(cell)
    for key in sorted(node_groups):
        cells = sorted(node_groups[key], key=lambda item: item["run"])
        wall = [cell["wall_ms"]["p50_ms"] for cell in cells]
        render = [cell["phases_ms"]["render"]["p50_ms"] for cell in cells]
        serialize = [cell["phases_ms"]["serialize"]["p50_ms"] for cell in cells]
        first = cells[0]
        print(
            f"{key[0]}\t{key[1]}\t{key[2]}\t{median_text(wall)}\t{runs_text(wall)}\t"
            f"{median_text(render)}\t{runs_text(render)}\t{median_text(serialize)}\t"
            f"{runs_text(serialize)}\t{first['body_bytes']}\t{len(cells)}\t{first['iterations']}"
        )

    print()
    if errors:
        for error in errors:
            print(f"ERROR: {error}")
        raise SystemExit(1)
    print("summary_status=ok")


if __name__ == "__main__":
    main()
