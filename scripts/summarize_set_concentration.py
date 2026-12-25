#!/usr/bin/env python3
"""#163: set_concentration_explore の CSV を本体と照合し、方式ごとのミス率をまとめる。

構成（L など）の選び方は 3 通り出す。
  first1m: trace ごとに、先頭 1M packet のミスが最小の構成（今の VPC の選び方と同じ）
  common:  ほかの 10 本で平均ミス率が最小の構成を、残り 1 本に使う（leave-one-out。trace ごとの調整なし）
  best:    trace ごとに全 packet のミスが最小の構成（後から選ぶので参考）
"""
import argparse
import collections
import csv
import pathlib
import sys

ap = argparse.ArgumentParser()
ap.add_argument("--csv", required=True, type=pathlib.Path)
ap.add_argument("--main", required=True, type=pathlib.Path)
ap.add_argument("--out", required=True, type=pathlib.Path)
a = ap.parse_args()

# (family, cap, trace) -> {config: (ミス率 %, 先頭 1M の hit 数, 先頭 1M より後のミス率 %)}
data = collections.defaultdict(dict)
raw = {}
dup = {}  # bank 方式: ミスのうち重複格納による割合 %, 最後に残った entry のうち重複の割合 %, 挿入のうち最も多い bank の割合 %
for f in sorted(a.csv.glob("*.csv")):
    for r in csv.DictReader(f.open()):
        n, h, tn, th = (int(r[k]) for k in ("packets", "hits", "train_packets", "train_hits"))
        key = (r["trace"], int(r["capacity"]), r["family"], r["config"])
        raw[key] = (th, h)
        if r["family"].startswith("bank"):
            dup[key] = (100 * int(r["dup_inserts"]) / (n - h), 100 * int(r["dup_lines_end"]) / int(r["lines_end"]),
                        100 * int(r["top_bank_inserts"]) / int(r["inserts"]))
        after = 100 * ((n - tn) - (h - th)) / (n - tn)
        data[r["family"], key[1], r["trace"]][r["config"]] = (100 * (n - h) / n, th, after)
traces = sorted({k[0] for k in raw})
caps = sorted({k[1] for k in raw})
families = list(dict.fromkeys(k[2] for k in raw))
assert len(traces) == 11, traces

# 本体（windowed_hitrate）との照合。窓は先頭 1M と全体
checked, bad = 0, []
for t in traces:
    for f in sorted((a.main / t).glob("phase[12]/*_crc.csv")):
        for r in csv.DictReader(f.open()):
            ty, w, i = int(r["cache_index_type"]), int(r["window_size"]), int(r["window_index"])
            if i != 0 or w not in (1_000_000, 10_000_000):
                continue
            fam = {15: "vpc", 13: "nodup", 14: "noconc"}.get(ty // 100)
            if ty == 50:
                key = (t, int(r["total_capacity_entries"]), "oracle", "p")
            elif fam:
                key = (t, int(r["total_capacity_entries"]), fam, f"L={ty % 100}")
            else:
                continue
            checked += 1
            got = raw[key][0 if w == 1_000_000 else 1]
            if got != int(r["hits"]):
                bad.append(f"{key} window={w}: 本体 {r['hits']} 軽量 {got}")
(a.out / "parity.txt").write_text(f"照合 {checked} 件、不一致 {len(bad)} 件\n" + "\n".join(bad) + "\n")
print(f"本体との照合 {checked} 件、不一致 {len(bad)} 件")
if bad or not checked:
    print("\n".join(bad[:20]))
    sys.exit(1)


def choose(fam, cap, t, how):
    d = data[fam, cap, t]
    if how == "first1m":
        return max(d, key=lambda c: d[c][1])
    if how == "best":
        return min(d, key=lambda c: d[c][0])
    others = [o for o in traces if o != t]
    return min(d, key=lambda c: sum(data[fam, cap, o][c][0] for o in others))


rows, picked = [], {}
for how in ("first1m", "common", "best"):
    for cap in caps:
        # 比べる相手はどの選び方でも、今の VPC（先頭 1M で選ぶ）
        ref = {t: data["vpc", cap, t][choose("vpc", cap, t, "first1m")] for t in traces}
        base = sum(v[0] for v in ref.values()) / len(traces)
        fa = sum(data["fa", cap, t]["fa"][0] for t in traces) / len(traces)
        for fam in families:
            # 比較用（nodup・noconc）は今の VPC が選んだ L で見る
            src = "vpc" if fam in ("nodup", "noconc") else fam
            cfg = {t: choose(src, cap, t, "first1m" if src != fam else how) for t in traces}
            m = {t: data[fam, cap, t][cfg[t]] for t in traces}
            picked[how, cap, fam] = cfg
            mean = sum(v[0] for v in m.values()) / len(traces)
            ds = [dup[t, cap, fam, cfg[t]] for t in traces] if fam.startswith("bank") else []
            rows.append({
                "select": how, "capacity": cap, "family": fam, "miss_pct": f"{mean:.4f}",
                "vs_vpc_pct": f"{100 * (mean / base - 1):+.1f}",
                "gap_to_fa_closed_pct": f"{100 * (base - mean) / (base - fa):.1f}",
                "better_traces": sum(m[t][0] < ref[t][0] for t in traces),
                "worst_vs_vpc_pct": f"{max(100 * (m[t][0] / ref[t][0] - 1) for t in traces):+.1f}",
                "after_1m_miss_pct": f"{sum(v[2] for v in m.values()) / len(traces):.4f}",
                "dup_miss_share_pct": f"{sum(d[0] for d in ds) / len(ds):.1f}" if ds else "",
                "dup_lines_share_pct": f"{sum(d[1] for d in ds) / len(ds):.1f}" if ds else "",
                "top_bank_share_pct": f"{sum(d[2] for d in ds) / len(ds):.1f}" if ds else "",
                "configs": " ".join(f"{c}x{n}" for c, n in collections.Counter(cfg.values()).most_common(4)),
            })
with (a.out / "summary.csv").open("w", newline="") as f:
    w = csv.DictWriter(f, rows[0])
    w.writeheader()
    w.writerows(rows)
with (a.out / "by_trace.csv").open("w", newline="") as f:
    w = csv.writer(f)
    w.writerow(["select", "capacity", "family", "trace", "config", "miss_pct"])
    for (how, cap, fam), cfg in picked.items():
        for t in traces:
            w.writerow([how, cap, fam, t, cfg[t], f"{data[fam, cap, t][cfg[t]][0]:.4f}"])

with (a.out / "summary.md").open("w") as f:
    for how in ("first1m", "common", "best"):
        f.write(f"\n## 選び方 {how}：平均ミス率 [%]（今の VPC 比、今の VPC より良い trace 数）\n\n")
        f.write("| 方式 | " + " | ".join(f"{c // 1024}K" for c in caps) + " |\n|---|" + "---:|" * len(caps) + "\n")
        for fam in families:
            rs = [r for r in rows if r["select"] == how and r["family"] == fam]
            cells = [f"{r['miss_pct']}（{r['vs_vpc_pct']}%、{r['better_traces']}/11）" for r in rs]
            f.write(f"| {fam} | " + " | ".join(cells) + " |\n")
print((a.out / "summary.md").read_text())
