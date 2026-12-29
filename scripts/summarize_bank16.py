"""#169: set_concentration_explore -bank16 の CSV から、L_i の種類・hash・追い出し方の比較の表を作る。

平均は trace 11 本の単純平均。--ref は 4 bank の追い出し方を比べた run の by_trace.csv で、
vpc・bank4-any・bank4-anyrand とミス率が一致するか照合する。
"""
import argparse
import csv
import pathlib
import sys

ap = argparse.ArgumentParser()
ap.add_argument("--csv", required=True, type=pathlib.Path)
ap.add_argument("--ref", required=True, type=pathlib.Path)
ap.add_argument("--out", required=True, type=pathlib.Path)
a = ap.parse_args()

d = {}
for f in sorted(a.csv.glob("*.csv")):
    for r in csv.DictReader(f.open()):
        d[r["config"], int(r["capacity"]), r["trace"]] = r
configs = list(dict.fromkeys(k[0] for k in d))
caps = sorted({k[1] for k in d})
traces = sorted({k[2] for k in d})
assert len(traces) == 11, traces


def pct(g, c, t, col="misses"):
    r = d[g, c, t]
    return 100 * int(r[col]) / int(r["packets"])


names = {"vpc": "1x16-same-lru", "bank4-any": "4x4-same-lru", "bank4-anyrand": "4x4-bankrand"}
bad = n = 0
for r in csv.DictReader(a.ref.open()):
    if r["select"] == "first1m" and r["family"] in names:
        k = (names[r["family"]], int(r["capacity"]), r["trace"])
        n += 1
        if f"{pct(*k):.4f}" != r["miss_pct"]:
            bad += 1
            print("不一致", k, pct(*k), r["miss_pct"])
lines = [f"過去の run との照合 {n} 件、不一致 {bad} 件"]
if bad or n != 3 * 55:
    print(lines[0])
    sys.exit(1)


def table(title, head, rows):
    lines.extend(["", f"## {title}", "", "| " + " | ".join(head) + " |", "|---|" + "---:|" * (len(head) - 1)])
    lines.extend("| " + " | ".join(r) + " |" for r in rows)


ks = [f"{c // 1024}K" for c in caps]
for title, col in (("平均ミス率", "misses"), ("うち重複格納", "dup")):
    table(f"{title} [%]", ["構成"] + ks,
          [[g] + [f"{sum(pct(g, c, t, col) for t in traces) / 11:.4f}" for c in caps] for g in configs])
table("今の VPC よりミス率が低い trace の数（11 本中）", ["構成"] + ks,
      [[g] + [str(sum(pct(g, c, t) < pct("1x16-same-lru", c, t) for t in traces)) for c in caps] for g in configs])
for c in caps:
    table(f"{c // 1024}K：trace ごとのミス率 [%]", ["trace"] + configs,
          [[t] + [f"{pct(g, c, t):.4f}" for g in configs] for t in traces])
text = "\n".join(lines) + "\n"
(a.out / "summary.md").write_text(text)
print(text)
