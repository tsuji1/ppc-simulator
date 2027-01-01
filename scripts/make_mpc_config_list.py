#!/usr/bin/env python3
"""MPC（2 層）の構成一覧を、run_mplc_config_sweep.sh の CONFIG_LIST の形式で作る（#113、#165）。

run_mplc_config_sweep.sh の既定の掃引は「総 entry 数を 1/8 刻みで /24 層と /n 層に分ける」形で、p1 は 24 に固定。
このスクリプトは次の 2 つの掃引のために、各層の entry 数を 2 の冪に限り、p1 も動かせるようにする。
- 2 の冪の非対称な組（8K+16K など）: 各層の set 数が 2 の冪なので、index は CRC32 の下位 bit を取るだけで済む
- p1・p2（p1 > p2）の全部の組

層の順は検索の順で、1 層目が /p1（長いほう）、2 層目が /p2。

出力: TSV（trace の label <TAB> 総 entry 数 <TAB> -mp-configs の値）。全 trace に同じ構成を並べる。
標準出力に、総 entry 数ごとの構成数を出す。

--capacities は掃引の CAPACITIES と同じ値を渡す。一覧の総 entry 数と 1 つでも食い違えば exit 1
（run_mplc_config_sweep.sh は CAPACITIES に無い総 entry 数を黙って回さないため）。
"""

from __future__ import annotations

import argparse
import sys
from pathlib import Path


def parse_range(text: str) -> list[int]:
    """"8-23" か "24" を整数の一覧にする。"""
    lo, _, hi = text.partition("-")
    a, b = int(lo), int(hi or lo)
    if not 1 <= a <= b <= 32:
        raise argparse.ArgumentTypeError(f"範囲が正しくない: {text}")
    return list(range(a, b + 1))


def make_configs(p1s: list[int], p2s: list[int], layers: list[int], ratios: list[int], total_min: int = 0) -> dict[int, list[str]]:
    """総 entry 数 → 構成の一覧。ratios は大きい層 / 小さい層の比で、1 は等分。"""
    for n in layers:
        if n <= 0 or n & (n - 1):
            raise ValueError(f"層の entry 数が 2 の冪でない: {n}")
    out: dict[int, list[str]] = {}
    for c1 in layers:
        for c2 in layers:
            if c1 + c2 < total_min or max(c1, c2) // min(c1, c2) not in ratios:
                continue
            for p1 in p1s:
                for p2 in p2s:
                    if p2 < p1:
                        out.setdefault(c1 + c2, []).append(f"{p1}:{c1},{p2}:{c2}")
    return dict(sorted(out.items()))


def read_labels(path: Path) -> list[str]:
    rows = [line.split("\t") for line in path.read_text().splitlines() if line and not line.startswith("#")]
    return [r[0] for r in rows if len(r) >= 3]


def main() -> None:
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("--traces", type=Path, required=True, help="掃引に渡す trace の一覧（TSV）")
    ap.add_argument("--p1", type=parse_range, required=True)
    ap.add_argument("--p2", type=parse_range, required=True)
    ap.add_argument("--layers", type=int, nargs="+", required=True, help="1 層の entry 数（2 の冪）")
    ap.add_argument("--ratios", type=int, nargs="+", required=True, help="大きい層 / 小さい層の比（1 は等分）")
    ap.add_argument("--total-min", type=int, default=0, help="総 entry 数の下限（これ未満の組は入れない）")
    ap.add_argument("--capacities", required=True, help="掃引の CAPACITIES と同じ値（空白区切り）")
    ap.add_argument("--out", type=Path, required=True)
    a = ap.parse_args()

    labels = read_labels(a.traces)
    configs = make_configs(a.p1, a.p2, a.layers, a.ratios, a.total_min)
    want = sorted(int(c) for c in a.capacities.split())
    if want != list(configs):
        sys.exit(f"総 entry 数が CAPACITIES と違う: 一覧 {list(configs)}、CAPACITIES {want}")
    if not labels:
        sys.exit(f"trace が 1 本も無い: {a.traces}")
    a.out.parent.mkdir(parents=True, exist_ok=True)
    a.out.write_text("".join(f"{t}\t{n}\t{';'.join(c)}\n" for t in labels for n, c in configs.items()))
    for n, c in configs.items():
        print(f"{n}\t{len(c)} 構成")
    print(f"trace {len(labels)} 本、1 trace あたり {sum(map(len, configs.values()))} 構成 → {a.out}")


if __name__ == "__main__":
    main()
