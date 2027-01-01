#!/usr/bin/env python3
"""#169: 「これがない場合のミス率」を並べて、bank 共有方式でミス率が下がる要因を示す図を描く。

ミスを原因の割合には分けず、構成ごとのミス率（trace 11 本の算術平均）だけを描く。
入力は set_concentration_explore -knock の CSV（--knock）と、重複格納・同一入力衝突をなくした構成の
trace ごとのミス率（--four、run 20261231-211611-efc37a の miss_four_configs_per_trace.csv）。

出力（--out の下、PDF と PNG。幅 12.2 inch、文字 18pt 以上）:
  A_phenomena  重複格納・同一入力衝突がない場合（比較用、作れない）と bank 共有方式
  B_factors    L_i は 1 種類のまま hash だけ bank ごとに変えた場合と bank 共有方式
  C_li         長い L_i・短い L_i がない場合（hash は同じで L_i だけ変える）
  without.csv・without.md  全容量の値
"""
import argparse
import csv
import pathlib
from collections import defaultdict

import matplotlib

matplotlib.use("Agg")
import matplotlib.pyplot as plt  # noqa: E402

INK, INK2, GRID = "#0b0b0b", "#52514e", "#e4e3df"
GRAY, LIGHT, BLUE, PURPLE = "#8b8a84", "#c9c8c2", "#2a78d6", "#7a5ad6"
KNOCK = ["hash-only", "all4", "no-long", "no-short", "bank4", "no-long-same", "no-short-same"]  # knock.go と同じ順
CAPS = [4096, 8192, 16384, 32768, 65536]
LABEL = {"vpc": "今の VPC", "nodup": "重複格納なし", "nosame": "同一入力衝突なし", "oracle": "両方なし（VPC-Oracle）",
         "bank4": "bank 共有方式", "hash-only": "hash だけ bank ごとに変える（L_i は 1 種類）",
         "no-long-same": "長い L_i なし（L_i だけ変える）", "no-short-same": "短い L_i なし（L_i だけ変える）",
         "all4": "L_i 4 種類（hash も bank ごとに変える）", "no-long": "長い L_i なし（hash も bank ごとに変える）",
         "no-short": "短い L_i なし（hash も bank ごとに変える）"}

ap = argparse.ArgumentParser()
ap.add_argument("--knock", required=True, type=pathlib.Path)
ap.add_argument("--four", required=True, type=pathlib.Path)
ap.add_argument("--out", required=True, type=pathlib.Path)
a = ap.parse_args()
a.out.mkdir(parents=True, exist_ok=True)

rate = defaultdict(dict)  # rate[構成, 容量][trace]
files = sorted(a.knock.glob("*.csv"))
assert len(files) == 11, files
for f in files:
    rows = list(csv.DictReader(f.open()))
    packets = {int(r["capacity"]): int(r["value"]) for r in rows if r["kind"] == "packets"}
    miss = defaultdict(int)
    for r in rows:
        c, n = int(r["capacity"]), int(r["value"])
        if r["kind"] == "misses":
            miss["vpc", c] = n
        elif r["kind"] in ("cause", "vpchit"):
            hit = int(r["k2"] if r["kind"] == "cause" else r["k1"])
            for i, name in enumerate(KNOCK):
                if not hit >> i & 1:
                    miss[name, c] += n
    for (name, c), n in miss.items():
        rate[name, c][f.stem] = 100 * n / packets[c]
for r in csv.DictReader(a.four.open()):
    c = int(r["capacity"])
    if c not in CAPS:
        continue
    for col, name in (("miss_NoDup", "nodup"), ("miss_NoConc", "nosame"), ("miss_Both", "oracle")):
        rate[name, c][r["trace"]] = float(r[col])
    assert abs(float(r["miss_VPC"]) - rate["vpc", c][r["trace"]]) < 1e-6, ("今の VPC が 2 つの run で違う", r)
for k, v in rate.items():
    assert len(v) == 11, (k, len(v))
mean = {k: sum(v.values()) / 11 for k, v in rate.items()}

plt.rcParams.update({
    "font.family": "Noto Sans CJK JP", "font.size": 18, "savefig.dpi": 150, "pdf.fonttype": 42,
    "axes.edgecolor": INK2, "axes.labelcolor": INK, "xtick.color": INK, "ytick.color": INK, "text.color": INK,
    "axes.spines.top": False, "axes.spines.right": False, "axes.axisbelow": True, "grid.color": GRID, "grid.linewidth": 0.8,
})


def figure(name, items):
    """items は (構成, 図の中の名前, 色)。16K と 64K を左右に並べる。横軸は全部の図で同じ。"""
    fig, axes = plt.subplots(1, 2, figsize=(12.2, 0.72 * len(items) + 1.35), layout="constrained", sharey=True)
    for ax, c in zip(axes, (16384, 65536)):
        for i, (k, _, col) in enumerate(items):
            v = mean[k, c]
            main = k == "bank4"
            ax.barh(i, v, 0.66, color=col)
            ax.text(v + 0.008, i, f"{v:.3f}%", va="center", fontsize=22 if main else 19, fontweight="bold" if main else "normal")
        ax.set_yticks(range(len(items)), [lab for _, lab, _ in items])
        ax.tick_params(axis="y", length=0)
        ax.set_title(f"{c // 1024}K", fontsize=20, fontweight="bold")
        ax.set(xlim=(0, 0.62), xticks=[0, 0.2, 0.4, 0.6], xlabel="ミス率 [%]")
        ax.grid(axis="x")
    axes[0].invert_yaxis()
    for ext in ("pdf", "png"):
        fig.savefig(a.out / f"{name}.{ext}")
    plt.close(fig)


figure("A_phenomena", [("vpc", "今の VPC", BLUE), ("nodup", "重複格納なし", LIGHT), ("nosame", "同一入力衝突なし", LIGHT),
                       ("oracle", "両方なし", LIGHT), ("bank4", "bank 共有方式", PURPLE)])
figure("B_factors", [("vpc", "今の VPC\n（L$_i$ は 1 種類）", BLUE), ("hash-only", "hash だけ変える\n（L$_i$ は 1 種類）", GRAY),
                     ("bank4", "bank 共有方式\n（L$_i$ は 4 種類）", PURPLE)])
figure("C_li", [("bank4", "bank 共有方式", PURPLE), ("no-short-same", "短い L$_i$ なし", GRAY), ("no-long-same", "長い L$_i$ なし", GRAY),
                ("vpc", "どちらもなし\n（今の VPC と同じ）", BLUE)])

lines = ["| 構成 | " + " | ".join(f"{c // 1024}K" for c in CAPS) + " |", "|---|" + "---:|" * len(CAPS)]
with (a.out / "without.csv").open("w") as f:
    w = csv.writer(f)
    w.writerow(["config", "capacity", "mean_miss_pct", "traces_lower_than_vpc", "traces_higher_than_bank4"])
    for k in LABEL:
        lines.append(f"| {LABEL[k]} | " + " | ".join(f"{mean[k, c]:.4f}" for c in CAPS) + " |")
        for c in CAPS:
            low = sum(rate[k, c][t] < rate["vpc", c][t] for t in rate["vpc", c])
            high = sum(rate[k, c][t] > rate["bank4", c][t] for t in rate["vpc", c])
            w.writerow([k, c, f"{mean[k, c]:.6f}", low, high])
lines += ["", "bank 共有方式よりミス率が高い trace の数（11 本中）", "", lines[0], lines[1]]
for k in LABEL:
    lines.append(f"| {LABEL[k]} | " + " | ".join(str(sum(rate[k, c][t] > rate["bank4", c][t] for t in rate["vpc", c])) for c in CAPS) + " |")
(a.out / "without.md").write_text("\n".join(lines) + "\n")
print("\n".join(lines))
