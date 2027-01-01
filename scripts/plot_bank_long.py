#!/usr/bin/env python3
"""#169: 長い経路・短い経路に分けて、長い L_i・短い L_i がない場合のミス率を並べた図を描く。

入力は summarize_bank_long.py の miss_by_length.csv。値は trace 11 本の算術平均。
長い経路は、今の VPC の L_i で見て、上位 L_i bit が同じ経路が 17 本以上（16 way に入りきらない）ある組の /17〜/24。
左右でミス率の大きさが違うので、横軸の範囲は左右で違う。
"""
import argparse
import csv
import pathlib

import matplotlib

matplotlib.use("Agg")
import matplotlib.pyplot as plt  # noqa: E402

INK, INK2, GRID = "#0b0b0b", "#52514e", "#e4e3df"
GRAY, BLUE, PURPLE = "#8b8a84", "#2a78d6", "#7a5ad6"
ITEMS = [("bank4", "bank 共有方式", PURPLE), ("no-short-same", "短い L$_i$ なし", GRAY),
         ("no-long-same", "長い L$_i$ なし", GRAY), ("vpc", "どちらもなし\n（今の VPC と同じ）", BLUE)]
PANELS = [("うち、上位 L_i bit が同じ経路が 17 本以上", "長い経路（同じ set に 17 本以上）", 4.6, [0, 1, 2, 3, 4], 2),
          ("短い経路（/1〜/16）", "短い経路（/1〜/16）", 0.175, [0, 0.05, 0.10, 0.15], 3)]

ap = argparse.ArgumentParser()
ap.add_argument("--csv", required=True, type=pathlib.Path)
ap.add_argument("--out", required=True, type=pathlib.Path)
a = ap.parse_args()
a.out.mkdir(parents=True, exist_ok=True)
mean = {(r["config"], int(r["capacity"]), r["group"]): float(r["mean_miss_pct"]) for r in csv.DictReader(a.csv.open())}

plt.rcParams.update({
    "font.family": "Noto Sans CJK JP", "font.size": 18, "savefig.dpi": 150, "pdf.fonttype": 42,
    "axes.edgecolor": INK2, "axes.labelcolor": INK, "xtick.color": INK, "ytick.color": INK, "text.color": INK,
    "axes.spines.top": False, "axes.spines.right": False, "axes.axisbelow": True, "grid.color": GRID, "grid.linewidth": 0.8,
})
for c in (16384, 65536):
    fig, axes = plt.subplots(1, 2, figsize=(12.2, 4.3), layout="constrained", sharey=True)
    for ax, (group, title, xmax, ticks, nd) in zip(axes, PANELS):
        for i, (k, _, col) in enumerate(ITEMS):
            v = mean[k, c, group]
            assert v < xmax
            main = k == "bank4"
            ax.barh(i, v, 0.66, color=col)
            ax.text(v + xmax * 0.012, i, f"{v:.{nd}f}%", va="center", fontsize=22 if main else 19, fontweight="bold" if main else "normal")
        ax.set_yticks(range(len(ITEMS)), [lab for _, lab, _ in ITEMS])
        ax.tick_params(axis="y", length=0)
        ax.set_title(title, fontsize=20, fontweight="bold")
        ax.set(xlim=(0, xmax), xticks=ticks, xlabel="その経路に行く packet のミス率 [%]")
        ax.grid(axis="x")
    axes[0].invert_yaxis()
    for ext in ("pdf", "png"):
        fig.savefig(a.out / f"D_length_{c // 1024}K.{ext}")
    plt.close(fig)
