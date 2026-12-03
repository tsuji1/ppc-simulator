#!/usr/bin/env python3
"""#163: phase2 の -breakdown-json（-match-breakdown）を表にまとめる。

(容量, index) ごとに次を出す。
- 4 構成と FA LRU のミス率。VPC・重複格納なし・set 集中なし・両方なし
- 2 つの効果（ミス数の差）。消す順の 2 通りと、その平均（Shapley 値）。Shapley の 2 つの和は VPC − 両方なし
- VPC のミスの内訳（uncached・first・dup_first・conflict・capacity）
- VPC の conflict・capacity のミスを、最後に追い出されたときの原因（none・conc・dup・both）で分けたもの
"""

import argparse
import csv
import json
from pathlib import Path

GROUPS = ["lt", "eq", "gt", "na"]
CATS = ["uncached", "first", "dup_first", "conflict", "capacity"]
CAUSES = ["none", "conc", "dup", "both"]


def variant_of(t, idx):
    if idx == "direct":
        if 100 < t <= 132:
            return "vpc"
        if t == 51:
            return "both"
        base = {1100: "no_dup", 1200: "no_conc"}
    else:
        if 1500 < t <= 1532:
            return "vpc"
        if t == 50:
            return "both"
        base = {1300: "no_dup", 1400: "no_conc"}
    for b, name in base.items():
        if b < t <= b + 32:
            return name
    raise ValueError(f"unknown type {t} for {idx}")


def pct(x, total):
    return 100.0 * x / total if total else 0.0


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--phase2", required=True)
    ap.add_argument("--slug", required=True)
    ap.add_argument("--chosen", required=True)
    ap.add_argument("--label", required=True)
    ap.add_argument("--out", required=True)
    ap.add_argument("--csv", required=True)
    a = ap.parse_args()

    chosen = []
    with open(a.chosen) as f:
        for r in csv.DictReader(f, delimiter="\t"):
            chosen.append((int(r["capacity"]), r["index"], int(r["l"])))

    recs = []
    for cap, idx, l in chosen:
        j = json.loads((Path(a.phase2) / f"{a.slug}_{cap}_{idx}.json").read_text())
        n = j["packets"]
        miss = {"fa": j["fa_lru_misses"]}
        obs = {}
        for o in j["match_observers"]:
            v = variant_of(o["cache_index_type"], idx)
            miss[v] = n - o["hits"]
            obs[v] = o
        vpc = obs["vpc"]
        cat = {c: sum(vpc["misses"][g][c] for g in GROUPS) for c in CATS}
        cat_g = {(g, c): vpc["misses"][g][c] for g in GROUPS for c in CATS}
        cause = {k: sum(vpc["cause_misses"][g][c][k] for g in GROUPS for c in ["conflict", "capacity"]) for k in CAUSES}
        cause_conf = {k: sum(vpc["cause_misses"][g]["conflict"][k] for g in GROUPS) for k in CAUSES}
        dup_a = miss["vpc"] - miss["no_dup"]
        dup_b = miss["no_conc"] - miss["both"]
        conc_a = miss["vpc"] - miss["no_conc"]
        conc_b = miss["no_dup"] - miss["both"]
        recs.append(dict(
            capacity=cap, index=idx, l=l, packets=n,
            miss_vpc=miss["vpc"], miss_no_dup=miss["no_dup"], miss_no_conc=miss["no_conc"], miss_both=miss["both"], miss_fa=miss["fa"],
            dup_effect_first=dup_a, dup_effect_second=dup_b, dup_shapley=(dup_a + dup_b) / 2,
            conc_effect_first=conc_a, conc_effect_second=conc_b, conc_shapley=(conc_a + conc_b) / 2,
            total_effect=miss["vpc"] - miss["both"],
            **{f"vpc_{c}": cat[c] for c in CATS},
            **{f"vpc_{g}_{c}": cat_g[(g, c)] for g in GROUPS for c in CATS},
            **{f"cause_{k}": cause[k] for k in CAUSES},
            **{f"cause_conflict_{k}": cause_conf[k] for k in CAUSES},
            evictions=json.dumps(vpc["evictions"]),
        ))

    with open(a.csv, "w", newline="") as f:
        w = csv.DictWriter(f, fieldnames=list(recs[0].keys()))
        w.writeheader()
        w.writerows(recs)

    lines = [f"# #163 set 集中・重複格納（{a.label}、本体 windowed_hitrate）", ""]
    lines += ["## ミス率 [%]", "",
              "| index | 総 entry 数 | L | VPC | 重複格納なし | set 集中なし | 両方なし | FA |",
              "|---|---:|---:|---:|---:|---:|---:|---:|"]
    for r in recs:
        n = r["packets"]
        lines.append(f"| {r['index']} | {r['capacity']} | /{r['l']} | {pct(r['miss_vpc'], n):.3f} | {pct(r['miss_no_dup'], n):.3f} | "
                     f"{pct(r['miss_no_conc'], n):.3f} | {pct(r['miss_both'], n):.3f} | {pct(r['miss_fa'], n):.3f} |")
    lines += ["", "## 2 つの効果（VPC のミスに対する割合 [%]）", "",
              "消す順で 2 通り（先に消す・後に消す）と、その平均（Shapley）。Shapley の和 = VPC − 両方なし。", "",
              "| index | 総 entry 数 | 重複格納 先 / 後 / Shapley | set 集中 先 / 後 / Shapley | 合計（VPC − 両方なし） |",
              "|---|---:|---:|---:|---:|"]
    for r in recs:
        m = r["miss_vpc"]
        lines.append(f"| {r['index']} | {r['capacity']} | {pct(r['dup_effect_first'], m):.1f} / {pct(r['dup_effect_second'], m):.1f} / **{pct(r['dup_shapley'], m):.1f}** | "
                     f"{pct(r['conc_effect_first'], m):.1f} / {pct(r['conc_effect_second'], m):.1f} / **{pct(r['conc_shapley'], m):.1f}** | {pct(r['total_effect'], m):.1f} |")
    lines += ["", "## VPC のミスの内訳と追い出しの原因（VPC のミスに対する割合 [%]）", "",
              "conflict・capacity は、その entry がその set から最後に追い出されたときの原因で分けた（none・set 集中・重複格納・両方）。", "",
              "| index | 総 entry 数 | 対象外 | 初回 | 重複の初回 | conflict | capacity | 原因: set 集中 | 原因: 重複格納 | 原因: 両方 | 原因: なし |",
              "|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|"]
    for r in recs:
        m = r["miss_vpc"]
        lines.append(f"| {r['index']} | {r['capacity']} | {pct(r['vpc_uncached'], m):.1f} | {pct(r['vpc_first'], m):.1f} | {pct(r['vpc_dup_first'], m):.1f} | "
                     f"{pct(r['vpc_conflict'], m):.1f} | {pct(r['vpc_capacity'], m):.1f} | {pct(r['cause_conc'], m):.1f} | {pct(r['cause_dup'], m):.1f} | "
                     f"{pct(r['cause_both'], m):.1f} | {pct(r['cause_none'], m):.1f} |")
    Path(a.out).write_text("\n".join(lines) + "\n")
    print("\n".join(lines))


if __name__ == "__main__":
    main()
