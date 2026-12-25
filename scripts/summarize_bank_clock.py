#!/usr/bin/env python3
"""#169: set_concentration_explore -clock の CSV から、時刻の細かさと bit 数の比較の表を作る。

平均は trace 11 本の単純平均（trace ごとの割合を出してから平均する）。追い出しに対する割合は、追い出しのない trace を除く。
--ref は 4 bank の追い出し方を比べた run の by_trace.csv。bank4-any・bank4-t4x1 とミス率・L が一致するか照合する。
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

d = collections.defaultdict(dict)  # (config, cap, trace) -> {(stat, key): 値}
ls = {}
for f in sorted(a.csv.glob("*.csv")):
    for r in csv.DictReader(f.open()):
        k = (r["config"], int(r["capacity"]), r["trace"])
        d[k][r["stat"], int(r["key"])] = int(r["value"])
        ls[k] = r["L"]
configs = list(dict.fromkeys(k[0] for k in d))
caps = sorted({k[1] for k in d})
traces = sorted({k[2] for k in d})
assert len(traces) == 11, traces


def miss(cfg, cap, t):
    x = d[cfg, cap, t]
    return 100 * x["misses", 0] / x["packets", 0]


names = {"bank4-any": "lru", "bank4-t4x1": "4bit-coarse-own"}
bad = n = 0
for r in csv.DictReader(a.ref.open()):
    if r["select"] != "first1m" or r["family"] not in names:
        continue
    k = (names[r["family"]], int(r["capacity"]), r["trace"])
    n += 1
    if f"{miss(*k):.4f}" != r["miss_pct"] or ls[k] != r["config"]:
        bad += 1
        print("不一致", k, miss(*k), r["miss_pct"], ls[k], r["config"])
lines = [f"過去の run との照合 {n} 件、不一致 {bad} 件"]
print(lines[0])
if bad or n != 2 * 55:
    sys.exit(1)


def head(title, cols):
    lines.extend(["", f"## {title}", "", "| " + " | ".join(cols) + " |", "|---|" + "---:|" * (len(cols) - 1)])


def row(name, vals, fmt):
    lines.append("| " + " | ".join([name] + [format(v, fmt) for v in vals]) + " |")


def mean(vals):
    vals = list(vals)
    return sum(vals) / len(vals) if vals else float("nan")


def ratio(cfg, cap, num, den, scale=100.0):
    """trace ごとの num / den の平均。den が 0 の trace は除く。"""
    v = [(num(d[cfg, cap, t]), den(d[cfg, cap, t])) for t in traces]
    return mean(scale * x / y for x, y in v if y)


kcaps = [f"{c // 1024}K" for c in caps]
head("平均ヒット率 [%]", ["時刻"] + kcaps)
for c in configs:
    row(c, [100 - mean(miss(c, cap, t) for t in traces) for cap in caps], ".4f")
head("平均ミス率 [%]", ["時刻"] + kcaps)
for c in configs:
    row(c, [mean(miss(c, cap, t) for t in traces) for cap in caps], ".4f")
for cap in caps:
    head(f"{cap // 1024}K：trace ごとのミス率 [%]", ["trace"] + configs)
    for t in traces:
        row(t, [miss(c, cap, t) for c in configs], ".4f")

full = lambda x: x["full", 0]  # noqa: E731
differ = lambda x: x["differ", 0]  # noqa: E731
for cap in caps:
    head(f"{cap // 1024}K：追い出しの中身",
         ["時刻", "同点あり [% 追い出し]", "同点の候補の数", "最古と違う entry [% 追い出し]", "違うときの古さの差 [ミス]",
          "差が 1 目盛り以上 [% 違う]", "一周より古い候補あり [% 追い出し]",
          "得（後に使う）[% 違う]", "損（先に使う）[% 違う]", "どちらも使わない [% 違う]"])
    for c in configs:
        if c == "lru":
            continue
        lines.append("| " + " | ".join([
            c, f"{ratio(c, cap, lambda x: x['tied', 0], full):.1f}", f"{ratio(c, cap, lambda x: x['tie_sum', 0], full, 1):.2f}",
            f"{ratio(c, cap, differ, full):.1f}", f"{ratio(c, cap, lambda x: x['gap_sum', 0], differ, 1):.0f}",
            f"{ratio(c, cap, lambda x: x['gap_over', 0], differ):.1f}", f"{ratio(c, cap, lambda x: x['wrapped', 0], full):.2f}",
            *(f"{ratio(c, cap, lambda x, s=s: x[s, 0], differ):.1f}" for s in ("better", "worse", "never"))]) + " |")

bins = ["<1", "1〜2", "2〜4", "4〜8", "8〜16", "16〜32", "32〜64", "64〜"]
for stat, title in (("hit_age", "hit した entry の、前に使ってからのミス回数（hit に対する %）"),
                    ("old_age", "追い出すときの、最古の entry の古さ（追い出しに対する %）")):
    head(f"正確な LRU：{title}。単位は容量/16 回のミス = 粗い時刻の 1 目盛り", ["容量"] + bins)
    for cap in caps:
        tot = lambda x: sum(x[stat, b] for b in range(8))  # noqa: E731
        row(f"{cap // 1024}K", [ratio("lru", cap, lambda x, b=b: x[stat, b], tot) for b in range(8)], ".3f")

(a.out / "summary.md").write_text("\n".join(lines) + "\n")
print("\n".join(lines))
