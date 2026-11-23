"""Analyze a week 4 controller matrix (after scripts/aggregate.py).

Usage:
    python scripts/analyze_controller.py results/week4-controller

Writes to the results directory:
    controller_table.csv   median p99, drops, memory, assists per workload/config
    controller_overhead.csv  controller statistics from the summary JSONs
    ctrl_timeline.png      rep 1 timeline: memory limit, total memory and p99
"""
import json
import sys
from pathlib import Path

import matplotlib.pyplot as plt
import pandas as pd

COLS = ["p99_ms", "p999_ms", "dropped", "peak_mem_total_mib", "mean_mem_total_mib",
        "assist_busy_frac", "gc_demand_frac", "demand_cpu_ms_per_request"]
TIMELINE = ["off-lim1.2", "off-lim1.5", "off-lim1.8", "v1-1.2", "v1-1.5", "v2-1.2", "v2-1.5"]


def main():
    root = Path(sys.argv[1] if len(sys.argv) > 1 else "results/week4-controller")
    s = pd.read_csv(root / "summary.csv")
    t = s[s.metric.isin(COLS)].pivot_table(index=["workload", "config"], columns="metric", values="median")
    t = t[[c for c in COLS if c in t.columns]].round(3)
    t.to_csv(root / "controller_table.csv")
    print(t.to_string())

    rows = []
    for f in sorted(root.glob("*/*/rep*.json")):
        c = json.loads(f.read_text()).get("controller")
        if c:
            rows.append({"workload": f.parent.parent.name, "config": f.parent.name, "rep": f.stem, **c})
    ov = pd.DataFrame(rows)
    if not ov.empty:
        ov["busy_us_per_decision"] = 1000 * ov.busy_ms / ov.decisions.clip(lower=1)
        ov.to_csv(root / "controller_overhead.csv", index=False)
        g = ov.groupby(["workload", "config"])
        print(g[["hooks", "decisions", "changes", "busy_ms", "max_busy_ms",
                 "busy_us_per_decision", "peak_limit_mib"]].median().round(3).to_string())

    loads = sorted(d.name for d in root.iterdir() if d.is_dir())
    fig, axes = plt.subplots(3, len(loads), figsize=(5 * len(loads), 9), sharex="col", squeeze=False)
    for j, w in enumerate(loads):
        for c in TIMELINE:
            f = root / w / c / "rep1.csv"
            if not f.exists():
                continue
            d = pd.read_csv(f)
            lim = pd.to_numeric(d.memlimit_mib, errors="coerce")
            (line,) = axes[0][j].plot(d.t_sec, lim, label=c)
            axes[1][j].plot(d.t_sec, d.mem_total_mib, color=line.get_color(), label=c)
            axes[2][j].plot(d.t_sec, d.p99_ms, color=line.get_color(), label=c)
        axes[0][j].set(title=w, ylabel="memory limit, MiB")
        axes[1][j].set(ylabel="total memory, MiB")
        axes[2][j].set(ylabel="interval p99, ms (log)", yscale="log", xlabel="time, s")
        for ax in axes[:, j]:
            ax.grid(alpha=0.3)
    axes[0][0].legend(fontsize=8)
    fig.tight_layout()
    fig.savefig(root / "ctrl_timeline.png", dpi=130)
    print(f"wrote controller_table.csv, controller_overhead.csv, ctrl_timeline.png in {root}")


if __name__ == "__main__":
    main()
