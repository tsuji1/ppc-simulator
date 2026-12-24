#!/usr/bin/env python3
"""#169: set_concentration_explore -why の CSV から、4 bank でミスが減る理由の表を作る。

平均は trace 11 本の単純平均（trace ごとの割合を出してから平均する）。古さと混んだ bank の表は、追い出しのない trace を除く。
--ref は 4 bank の追い出し方を比べた run の by_trace.csv。vpc・bank4-any・bank4-anyrand とミス率・L が一致するか照合する。
"""
import argparse
import collections
import csv
import pathlib
import sys

ap = argparse.ArgumentParser()
ap.add_argument("--csv", required=True, type=pathlib.Path)
ap.add_argument("--ref", required=True, type=pathlib.Path)
ap.add_argument("--out", required=True, type=pathlib.Path)
a = ap.parse_args()

d = collections.defaultdict(lambda: collections.defaultdict(int))  # (config, cap, trace) -> {(stat, k1, k2): 値}
ls = {}
for f in sorted(a.csv.glob("*.csv")):
    for r in csv.DictReader(f.open()):
        key = (r["config"], int(r["capacity"]), r["trace"])
        d[key][r["stat"], int(r["key1"]), int(r["key2"])] += int(r["value"])
        ls[key] = r["L"]
configs = list(dict.fromkeys(k[0] for k in d))
caps = sorted({k[1] for k in d})
traces = sorted({k[2] for k in d})
assert len(traces) == 11, traces

names = {"vpc": "vpc", "bank4-any": "bank4", "bank4-anyrand": "bank4-bankrand-own"}
bad = n = 0
for r in csv.DictReader(a.ref.open()):
    if r["select"] != "first1m" or r["family"] not in names:
        continue
    key = (names[r["family"]], int(r["capacity"]), r["trace"])
    miss = f"{100 * d[key]['misses', 0, 0] / d[key]['packets', 0, 0]:.4f}"
    cfg = r["config"] if r["family"] != "vpc" else "+".join([r["config"]] + [r["config"][2:]] * 3)
    n += 1
    if miss != r["miss_pct"] or ls[key] != cfg:
        bad += 1
        print("不一致", key, miss, r["miss_pct"], ls[key], cfg)
print(f"過去の run との照合 {n} 件、不一致 {bad} 件")
if bad or n != 3 * 55:
    sys.exit(1)

lines = [f"過去の run との照合 {n} 件、不一致 {bad} 件"]


def mean(fn, cfg, cap):
    return sum(fn(d[cfg, cap, t]) for t in traces) / len(traces)


def mean_full(fn, cfg, cap, base):
    """base（追い出しの回数など）が 0 の trace を除いた平均。"""
    v = [fn(d[cfg, cap, t]) for t in traces if base(d[cfg, cap, t])]
    return sum(v) / len(v) if v else float("nan")


def n_crowded(x):
    return sum(x["crowded", b, 0] for b in range(5))


def table(title, head, rows):
    lines.extend(["", f"## {title}", "", "| " + " | ".join(head) + " |", "|---|" + "---:|" * (len(head) - 1)])
    lines.extend("| " + " | ".join(r) + " |" for r in rows)


def pct(v, x):
    return 100 * v / x["packets", 0, 0]


def by_bank(x, stat, b, lo, hi):
    return sum(v for (k, _, p), v in x.items() if k == f"{stat}{b}" and lo <= p <= hi)


table("平均ミス率 [%]", ["構成"] + [f"{c // 1024}K" for c in caps],
      [[g] + [f"{mean(lambda x: pct(x['misses', 0, 0], x), g, c):.4f}" for c in caps] for g in configs])

parts = {
    "ミス": lambda x: x["misses", 0, 0],
    "初めての経路": lambda x: x["cold", 0, 0],
    "重複格納": lambda x: x["dup", 0, 0],
    "再ミス（古さ1/4未満で追い出し）": lambda x: x["again", 0, 0] + x["again", 1, 0],
    "再ミス（1/4〜1）": lambda x: x["again", 2, 0] + x["again", 3, 0],
    "再ミス（1以上）": lambda x: x["again", 4, 0] + x["again", 5, 0],
    "入れない packet": lambda x: x["nostore", 0, 0],
    "（内数）もっと古い候補があったのに追い出した分": lambda x: x["early", 0, 0],
}
for c in caps:
    k = f"{c // 1024}K"
    table(f"{k}：ミスの中身（packet に対する %）", ["構成"] + list(parts),
          [[g] + [f"{mean(lambda x: pct(fn(x), x), g, c):.4f}" for fn in parts.values()] for g in configs])
    table(f"{k}：追い出した entry の古さ（追い出しに対する %。最後に使ってからのミス回数 / 容量）",
          ["構成", "<1/8", "1/8〜1/4", "1/4〜1/2", "1/2〜1", "1〜2", "2〜"],
          [[g] + [f"{mean_full(lambda x: 100 * x['victim', b, 0] / x['full', 0, 0], g, c, lambda x: x['full', 0, 0]):.1f}" for b in range(6)]
           for g in configs])
    table(f"{k}：追い出すとき、最古でも古さ 1/4 未満の（混んだ）bank の数（満杯のときのミスに対する %）",
          ["構成", "0", "1", "2", "3", "4", "平均の数"],
          [[g] + [f"{mean_full(lambda x: 100 * x['crowded', b, 0] / n_crowded(x), g, c, n_crowded):.1f}" for b in range(5)]
           + [f"{mean_full(lambda x: sum(b * x['crowded', b, 0] for b in range(5)) / n_crowded(x), g, c, n_crowded):.2f}"]
           for g in configs if g != "vpc-bankrand" and g != "vpc-wayrand"])
    for g in ("bank4", "bank4-bankrand"):
        rows = []
        for label, lo, hi in (("L_p ≤ 16", 1, 16), ("17〜20", 17, 20), ("21〜23", 21, 23), ("24", 24, 24), ("全部", 1, 24)):
            cells = []
            for b in range(4):
                def share(x, stat):
                    return 100 * by_bank(x, stat, b, lo, hi) / max(1, sum(by_bank(x, stat, i, lo, hi) for i in range(4)))

                def rel(x):
                    ins, hit = share(x, "inserts"), share(x, "hits")
                    return hit / ins if ins else 0.0
                cells.append(f"{mean(lambda x: share(x, 'inserts'), g, c):.0f} / {mean(lambda x: share(x, 'hits'), g, c):.0f}"
                             f" / {mean(rel, g, c):.2f}")
            rows.append([label] + cells)
        table(f"{k} {g}：bank ごとの 挿入の割合 % / hit の割合 % / 1 挿入あたりの hit（同じ長さの全 bank の平均を 1 とする）",
              ["経路の長さ", "bank 1（L 最短）", "bank 2", "bank 3", "bank 4（L 最長）"], rows)

for c in (16384, 65536):
    k = f"{c // 1024}K"
    table(f"{k}：trace ごとのミス率 [%]", ["trace"] + configs,
          [[t] + [f"{pct(d[g, c, t]['misses', 0, 0], d[g, c, t]):.4f}" for g in configs] for t in traces])
    table(f"{k}：選んだ L", ["trace"] + configs, [[t] + [ls[g, c, t] for g in configs] for t in traces])
text = "\n".join(lines) + "\n"
(a.out / "summary.md").write_text(text)
print(text)
