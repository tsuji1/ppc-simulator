#!/usr/bin/env python3
"""#171: VPC のミスを、ほかの 3 つのキャッシュの hit / miss の 8 通りに分けた表を出す（標準ライブラリだけ）。

入力は run_miss_attribution.sh の結果の json/*_ieee.json。桁は左から 重複格納を消す・同一入力衝突を消す・両方消す（1 = hit）。
000 は、初回参照・挿入しない packet（どのキャッシュでも必ずミス）と、それ以外に分ける。
割合は VPC のミスに対する %、trace の算術平均。最大は trace 1 本での最大。
"""
import argparse
import json
import statistics as st
from pathlib import Path

ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
ap.add_argument("--dir", type=Path, required=True)
ap.add_argument("--traces", type=int, default=11)
a = ap.parse_args()

KEYS = ["000 必ずミス", "000 ほか", "001", "010", "011", "100", "101", "110", "111"]
rows = {}
for p in sorted((a.dir / "json").glob("*_ieee.json")):
    slug, cap, _ = p.stem.rsplit("_", 2)
    n = dict.fromkeys(KEYS, 0)
    for x in json.loads(p.read_text())["joint"]:
        if x["vpc"]:
            continue
        k = "".join(str(int(x[c])) for c in ("no_dup", "no_conc", "both"))
        if x["state"] in ("uncached", "first"):
            assert k == "000", (p.name, x)
        if k == "000":
            k += " 必ずミス" if x["state"] in ("uncached", "first") else " ほか"
        n[k] += x["packets"]
    m = sum(n.values())
    rows.setdefault(int(cap), {})[slug] = {k: 100 * v / m for k, v in n.items()}
for what, f in (("平均", st.mean), ("最大（trace 1 本）", max)):
    print(f"## {what}\n\n| 総 entry 数 | " + " | ".join(KEYS) + " |\n|" + "---:|" * (len(KEYS) + 1))
    for cap, t in sorted(rows.items()):
        assert len(t) == a.traces, (cap, len(t))
        print(f"| {cap // 1024}K | " + " | ".join(f"{f(r[k] for r in t.values()):.2f}" for k in KEYS) + " |")
    print()
