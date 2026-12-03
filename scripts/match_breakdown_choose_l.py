#!/usr/bin/env python3
"""#163: phase1 の windowed_hitrate の CSV から、(容量, index) ごとに先頭 TRAIN packet でミスが最小の L を選ぶ。

L の構成は direct が CacheIndexType=100+L、crc が 1500+L。同じミス数なら短い L（本番の評価と同じ）。
--ref を付けると、direct の CSV（100+L と 50）の hit 数を、本体の掃引（#152 の hitrate/<slug>_<容量>.csv）と
cache_index_type・window ごとに照合し、--parity に書く。1 つでも違えば exit 1。
"""

import argparse
import csv
import sys
from pathlib import Path


def read_rows(path):
    with open(path, newline="") as f:
        return [r for r in csv.DictReader(f) if r["family"] == "Prefix-Shared-Cache"]


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--phase1", required=True)
    ap.add_argument("--slug", required=True)
    ap.add_argument("--train", type=int, required=True)
    ap.add_argument("--packets", type=int, required=True)
    ap.add_argument("--out", required=True)
    ap.add_argument("--ref")
    ap.add_argument("--parity")
    a = ap.parse_args()

    bases = {"direct": 100, "crc": 1500}
    chosen = []
    bad = 0
    parity_lines = []
    files = sorted(Path(a.phase1).glob(f"{a.slug}_*_*.csv"))
    if not files:
        sys.exit(f"phase1 の CSV が無い: {a.phase1}")
    for path in files:
        cap, idx = path.stem[len(a.slug) + 1:].split("_")
        rows = read_rows(path)
        base = bases[idx]
        train = {}
        for r in rows:
            t = int(r["cache_index_type"])
            if base < t <= base + 32 and int(r["window_size"]) == a.train and int(r["window_index"]) == 0:
                train[t - base] = int(r["hits"])
        if not train:
            sys.exit(f"{path}: 先頭 {a.train} packet の行が無い")
        best = max(train.values())
        l = min(l for l, h in train.items() if h == best)
        chosen.append((int(cap), idx, l))

        if a.ref and idx == "direct":
            ref_path = Path(a.ref) / f"{a.slug}_{cap}.csv"
            ref = {}
            for r in read_rows(ref_path):
                ref[(r["cache_index_type"], r["window_size"], r["window_index"])] = r["hits"]
            for r in rows:
                key = (r["cache_index_type"], r["window_size"], r["window_index"])
                if int(r["window_size"]) not in (a.train, a.packets):
                    continue
                if key not in ref:
                    parity_lines.append(f"missing cap={cap} type={key[0]} window={key[1]}#{key[2]}")
                    bad += 1
                elif ref[key] != r["hits"]:
                    parity_lines.append(f"differ cap={cap} type={key[0]} window={key[1]}#{key[2]} ref={ref[key]} now={r['hits']}")
                    bad += 1
                else:
                    parity_lines.append(f"ok cap={cap} type={key[0]} window={key[1]}#{key[2]} hits={r['hits']}")

    chosen.sort()
    with open(a.out, "w") as f:
        f.write("capacity\tindex\tl\n")
        for cap, idx, l in chosen:
            f.write(f"{cap}\t{idx}\t{l}\n")
            print(f"capacity {cap} {idx}: L={l}")
    if a.parity:
        n_ok = sum(1 for s in parity_lines if s.startswith("ok"))
        with open(a.parity, "w") as f:
            f.write("\n".join(parity_lines) + "\n")
            f.write(f"compared {len(parity_lines)} rows, {n_ok} ok, {bad} mismatches\n")
        print(f"parity: {len(parity_lines)} rows, {bad} mismatches")
    sys.exit(1 if bad else 0)


if __name__ == "__main__":
    main()
