#!/usr/bin/env python3
"""#169: set_concentration_explore -long の CSV から、経路の長さごとのミス率と、bank ごとの挿入・hit の回数の表を作る。

ミス率は「その長さの経路に行く packet のうちミスした割合」で、trace 11 本の算術平均。
bank ごとの回数は trace 11 本の合計で、割合もその合計から出す。
"""
import argparse
import csv
import pathlib
from collections import defaultdict

CONFIGS = {"vpc": "今の VPC", "hash-only": "hash だけ変える", "no-long-same": "長い L_i なし",
           "no-short-same": "短い L_i なし", "bank4": "bank 共有方式", "bank4-bankrand": "bank を乱数で選ぶ"}
# 名前: (L_p と crowded から、入れるかを決める)
GROUPS = {"短い経路（/1〜/16）": lambda p, c: 1 <= p <= 16, "長い経路（/17〜/24）": lambda p, c: p >= 17,
          "うち、上位 L_i bit が同じ経路が 17 本以上": lambda p, c: p >= 17 and c,
          "うち、16 本以下": lambda p, c: p >= 17 and not c}

ap = argparse.ArgumentParser()
ap.add_argument("--csv", required=True, type=pathlib.Path)
ap.add_argument("--out", required=True, type=pathlib.Path)
a = ap.parse_args()
files = sorted(a.csv.glob("*.csv"))
assert len(files) == 11, files

n = defaultdict(int)  # n[trace, 容量, 構成, 種類, bank, 組]
for f in files:
    for r in csv.DictReader(f.open()):
        for g, ok in GROUPS.items():
            if ok(int(r["p"]), r["crowded"] == "1"):
                n[f.stem, int(r["capacity"]), r["config"], r["kind"], int(r["bank"]), g] += int(r["value"])
        n[f.stem, int(r["capacity"]), r["config"], r["kind"], int(r["bank"]), "全部"] += int(r["value"])
traces = [f.stem for f in files]
caps = sorted({k[1] for k in n})
groups = [*GROUPS, "全部"]

lines, rows = [], []
for g in groups:
    lines += ["", f"## {g}：その経路に行く packet のミス率 [%]（11 本の平均）", "",
              "| 構成 | " + " | ".join(f"{c // 1024}K" for c in caps) + " |", "|---|" + "---:|" * len(caps)]
    for k, lab in CONFIGS.items():
        cells = []
        for c in caps:
            rate = {t: 100 * n[t, c, k, "misses", 0, g] / n[t, c, k, "packets", 0, g] for t in traces if n[t, c, k, "packets", 0, g]}
            base = {t: 100 * n[t, c, "bank4", "misses", 0, g] / n[t, c, "bank4", "packets", 0, g] for t in rate}
            total = sum(n[t, c, k, "misses", 0, g] for t in traces)
            high = sum(rate[t] > base[t] for t in rate)
            cells.append(f"{sum(rate.values()) / len(rate):.4f}（{total:,} 回、{high}/{len(rate)}）")
            rows.append([k, c, g, f"{sum(rate.values()) / len(rate):.6f}", total, sum(n[t, c, k, "packets", 0, g] for t in traces), high, len(rate)])
        lines.append(f"| {lab} | " + " | ".join(cells) + " |")
lines += ["", "かっこ内は、11 本の合計のミス回数と、bank 共有方式よりミス率が高い trace の数。"]
with (a.out / "miss_by_length.csv").open("w") as f:
    w = csv.writer(f)
    w.writerow(["config", "capacity", "group", "mean_miss_pct", "misses_total", "packets_total", "traces_higher_than_bank4", "traces"])
    w.writerows(rows)

rows = []
for c in caps:
    for k in ("bank4-bankrand", "bank4"):
        lines += ["", f"## {c // 1024}K {CONFIGS[k]}：bank ごとの挿入・hit の回数（11 本の合計）", "",
                  "| 経路 | 種類 | bank 1（L_i 最短） | bank 2 | bank 3 | bank 4（L_i 最長） | 合計 |", "|---|---|" + "---:|" * 5]
        for g in groups:
            per = {}
            for kind in ("inserts", "hits"):
                v = [sum(n[t, c, k, kind, b, g] for t in traces) for b in range(1, 5)]
                per[kind] = v
                lines.append(f"| {g} | {'入れた' if kind == 'inserts' else 'hit'} | " + " | ".join(f"{100 * x / sum(v):.1f}%（{x:,}）" for x in v) + f" | {sum(v):,} |")
                rows += [[c, k, g, kind, b + 1, x, f"{100 * x / sum(v):.4f}"] for b, x in enumerate(v)]
            lines.append(f"| {g} | 1 回入れるごとの hit | " + " | ".join(f"{h / i:.1f}" for h, i in zip(per["hits"], per["inserts"])) + f" | {sum(per['hits']) / sum(per['inserts']):.1f} |")
with (a.out / "bank_by_length.csv").open("w") as f:
    w = csv.writer(f)
    w.writerow(["capacity", "config", "group", "kind", "bank", "count", "share_pct"])
    w.writerows(rows)
text = "\n".join(lines).lstrip() + "\n"
(a.out / "summary.md").write_text(text)
print(text)
