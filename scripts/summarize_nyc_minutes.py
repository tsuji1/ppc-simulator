#!/usr/bin/env python3
"""run_nyc_minutes.sh の出力を集計する。

ヒット率（hitrate.csv）: 先頭 10M packet の、MPC（/24+/18、CRC32 index）と VPC（L は先頭 1M packet で選ぶ）。
比較する trace の値は、同じ条件で回した過去の run の hitrate/ から読む。
局所性（features.csv）: analyze_cache_key_locality の値を trace ごとに 1 行にする。
"""
import argparse
import csv
import re
from pathlib import Path

TRAIN, TOTAL = 1_000_000, 10_000_000
FEATURES = [
    "packets", "distinct_dst", "distinct_lpm_prefixes", "distinct_ltpc_keys", "distinct_mp18_keys", "distinct_mp24_keys",
    "dst_run_avg", "ltpc_run_avg", "matched_len_avg", "leaf_len_avg", "leaf_le16_share", "mp_uncacheable_share",
    "ltpc_lru_hit", "mp_lru_hit", "ltpc_cold_miss", "mp_cold_miss",
    "dst_reuse_p50", "dst_reuse_p90", "ltpc_reuse_p50", "ltpc_reuse_p90", "ltpc_reuse_p99",
]


def summarize(rows):
    """1 つの trace・容量の CSV の行から MPC・VPC のヒット率と、VPC で選んだ L を返す。"""
    train, total = {}, {}
    for r in rows:
        if int(r["window_index"]) != 0:
            continue
        size = int(r["window_size"])
        if size == TRAIN:
            train[r["config_id"]] = int(r["hits"])
        elif size == TOTAL:
            total[r["config_id"]] = (int(r["hits"]), int(r["packets"]))
    # -ps-index-types の 108..124（direct）・40008..40024（CRC32）が L=8..24。1 つの掃引はどちらか片方
    direct = {}
    for cid, hits in train.items():
        m = re.match(r"ps-index(?:1|400)(\d\d)-", cid)
        if m:
            direct[int(m[1])] = (hits, cid)
    best = max(direct, key=lambda length: (direct[length][0], -length))
    mpc = [c for c in total if c.startswith("mp-24-18-") and not c.endswith("-direct")]
    if len(mpc) != 1:
        raise ValueError(f"MPC CRC の構成が 1 つに決まらない: {mpc}")
    hits_m, packets = total[mpc[0]]
    hits_v, _ = total[direct[best][1]]
    return {"mpc": hits_m / packets, "vpc": hits_v / packets, "vpc_l": best, "packets": packets}


def load_sweep(directory):
    out = []
    for line in (directory / "labels.tsv").read_text().splitlines():
        name, label, cap = line.split("\t")
        with open(directory / name, newline="") as f:
            out.append((label, int(cap), summarize(csv.DictReader(f))))
    return out


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--input-dir", type=Path, required=True)
    ap.add_argument("--other-hitrate", type=Path, help="比較する trace の hitrate directory（省略可）")
    ap.add_argument("--output-dir", type=Path, required=True)
    a = ap.parse_args()
    a.output_dir.mkdir(parents=True, exist_ok=True)

    sweep = load_sweep(a.input_dir / "sweep" / "hitrate")
    caps = {c for _, c, _ in sweep}
    if a.other_hitrate:
        sweep += [x for x in load_sweep(a.other_hitrate) if x[1] in caps]
    with open(a.output_dir / "hitrate.csv", "w", newline="") as f:
        w = csv.writer(f)
        w.writerow(["trace", "capacity", "packets", "mpc_hit_pct", "vpc_hit_pct", "vpc_l"])
        for label, cap, s in sorted(sweep, key=lambda x: (x[1], x[0])):
            w.writerow([label, cap, s["packets"], f"{s['mpc'] * 100:.3f}", f"{s['vpc'] * 100:.3f}", s["vpc_l"]])

    with open(a.output_dir / "features.csv", "w", newline="") as f:
        w = csv.writer(f)
        w.writerow(["trace", *FEATURES])
        for path in sorted((a.input_dir / "features").glob("*.csv")):
            with open(path, newline="") as g:
                d = {r[0]: r[1] for r in csv.reader(g)}
            w.writerow([d["label"], *(d[k] for k in FEATURES)])
    for name in ("hitrate.csv", "features.csv"):
        print((a.output_dir / name).read_text())


if __name__ == "__main__":
    main()
