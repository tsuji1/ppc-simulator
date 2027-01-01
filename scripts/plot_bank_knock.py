#!/usr/bin/env python3
"""#169: bank 共有方式の長い L_i・短い L_i を、今の VPC と同じ L_i に置き換えたときの図を描く。

入力は set_concentration_explore -knock の CSV（trace 11 本の directory）。原因の割り当ては summarize_bank_knock.py と同じ。
大きさと文字は plot_bank_cause.py の図にそろえる（幅 12.2 inch、文字 18pt 以上）。

出力（--out の下）: 7_knock.pdf・7_knock.png と、描いた値の knock_values.csv
"""
import argparse
import csv
import pathlib
from collections import defaultdict

import matplotlib

matplotlib.use("Agg")
import matplotlib.pyplot as plt  # noqa: E402

INK, INK2, GRID = "#0b0b0b", "#52514e", "#e4e3df"
NOSTORE, COLD, DUP, FIRST, SAME, FA = (1 << i for i in range(6))
NAMES = ["hash-only", "all4", "no-long", "no-short", "bank4"]  # knock.go の knockNames と同じ順
SHOW = [("all4", "L$_i$ が 4 種類", "#7a5ad6", ""), ("no-long", "長い L$_i$ を置き換え", "#eb6834", "//"),
        ("no-short", "短い L$_i$ を置き換え", "#1baf7a", "\\\\")]
CAUSES = ["同一入力衝突", "重複格納", "普通の衝突"]

ap = argparse.ArgumentParser()
ap.add_argument("--csv", required=True, type=pathlib.Path)
ap.add_argument("--out", required=True, type=pathlib.Path)
a = ap.parse_args()
a.out.mkdir(parents=True, exist_ok=True)


def classify(m):
    if m & (NOSTORE | COLD):
        return "避けられない"
    if m & (DUP | FIRST):
        return "重複格納"
    if m & SAME:
        return "同一入力衝突"
    return "容量不足" if m & FA else "普通の衝突"


files = sorted(a.csv.glob("*.csv"))
assert len(files) == 11, files
before, gone = defaultdict(float), defaultdict(float)
for f in files:
    rows = list(csv.DictReader(f.open()))
    packets = {r["capacity"]: int(r["value"]) for r in rows if r["kind"] == "packets"}
    for r in rows:
        if r["kind"] != "cause":
            continue
        c, k, x = r["capacity"], classify(int(r["k1"])), int(r["value"]) / packets[r["capacity"]]
        before[c, k] += x
        for i, n in enumerate(NAMES):
            if int(r["k2"]) >> i & 1:
                gone[c, n, k] += x

plt.rcParams.update({
    "font.family": "Noto Sans CJK JP", "font.size": 18, "savefig.dpi": 150, "pdf.fonttype": 42,
    "axes.edgecolor": INK2, "axes.labelcolor": INK, "xtick.color": INK, "ytick.color": INK, "text.color": INK,
    "axes.spines.top": False, "axes.spines.right": False, "axes.axisbelow": True,
    "grid.color": GRID, "grid.linewidth": 0.8, "legend.frameon": False, "legend.handlelength": 1.3, "hatch.linewidth": 1.5,
})
fig, axes = plt.subplots(1, 2, figsize=(12.2, 4.6), layout="constrained", sharey=True)
vals = []
for ax, c in zip(axes, ("16384", "65536")):
    for j, (n, lab, col, hatch) in enumerate(SHOW):
        for i, k in enumerate(CAUSES):
            v = 100 * gone[c, n, k] / before[c, k]
            x = i + (j - 1) * 0.28
            hot = (n, k) in (("no-long", "同一入力衝突"), ("no-short", "重複格納"))
            ax.bar(x, v, 0.25, color=col, hatch=hatch, edgecolor="white", linewidth=0, label=lab if i == 0 else None)
            ax.text(x, v + 1.5, f"{v:.0f}", ha="center", va="bottom", fontsize=24 if hot else 18,
                    fontweight="bold" if hot else "normal", color="#c81e1e" if hot else INK)
            vals.append((f"{int(c) // 1024}K", n, k, f"{v:.4f}"))
    ax.set_xticks(range(len(CAUSES)), CAUSES)
    ax.set_title(f"{int(c) // 1024}K", fontsize=20, fontweight="bold")
    ax.set(ylim=(0, 114), yticks=[0, 50, 100])
    ax.grid(axis="y")
    ax.tick_params(axis="x", length=0)
axes[0].set_ylabel("消えたミスの割合 [%]")
fig.legend(*axes[0].get_legend_handles_labels(), loc="outside upper center", ncols=3)
for ext in ("pdf", "png"):
    fig.savefig(a.out / f"7_knock.{ext}")
with (a.out / "knock_values.csv").open("w") as f:
    w = csv.writer(f)
    w.writerow(["capacity", "config", "cause", "gone_pct"])
    w.writerows(vals)
print((a.out / "knock_values.csv").read_text())
