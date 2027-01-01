"""#169: set_concentration_explore -knock の CSV から、L_i の長い bank・短い bank を外したときに戻るミスの表を作る。

原因の割り当ては summarize_bank_cause.py と同じ。値は trace 11 本の単純平均。
"""
import argparse
import csv
import pathlib
from collections import defaultdict

NOSTORE, COLD, DUP, FIRST, SAME, FA = (1 << i for i in range(6))
CLASSES = ["避けられない", "容量不足", "同一入力衝突", "普通の衝突", "重複格納"]
NAMES = ["hash-only", "all4", "no-long", "no-short", "bank4", "no-long-same", "no-short-same"]
LABEL = {"hash-only": "L_i は 1 種（hash だけ変える）", "all4": "L_i 4 種（hash も bank ごとに変える）",
         "no-long": "4 種から長い L_i を外す", "no-short": "4 種から短い L_i を外す", "bank4": "bank 共有方式",
         "no-long-same": "bank 共有方式から長い L_i を外す（hash は同じ）", "no-short-same": "bank 共有方式から短い L_i を外す（hash は同じ）"}

ap = argparse.ArgumentParser()
ap.add_argument("--csv", required=True, type=pathlib.Path)
ap.add_argument("--out", required=True, type=pathlib.Path)
a = ap.parse_args()


def classify(m):
    if m & (NOSTORE | COLD):
        return CLASSES[0]
    if m & (DUP | FIRST):
        return CLASSES[4]
    if m & SAME:
        return CLASSES[2]
    return CLASSES[1] if m & FA else CLASSES[3]


files = sorted(a.csv.glob("*.csv"))
assert len(files) == 11, files
before = defaultdict(float)
left = defaultdict(float)
new = defaultdict(float)
per = {}
for f in files:
    rows = list(csv.DictReader(f.open()))
    packets = {r["capacity"]: int(r["value"]) for r in rows if r["kind"] == "packets"}
    one = defaultdict(float)
    for r in rows:
        c = r["capacity"]
        x = 100 * int(r["value"]) / packets[c]
        if r["kind"] == "cause":
            k = classify(int(r["k1"]))
            before[c, k] += x / 11
            one[c, "vpc", k] += x
            for i, n in enumerate(NAMES):
                if not int(r["k2"]) >> i & 1:
                    left[c, n, k] += x / 11
                    one[c, n, k] += x
        elif r["kind"] == "vpchit":
            for i, n in enumerate(NAMES):
                if not int(r["k1"]) >> i & 1:
                    new[c, n] += x / 11
    per[f.stem] = one
lines = []
for c in sorted({c for c, _ in before}, key=int):
    lines += ["", f"## {int(c) // 1024}K：平均ミス率 [%]（かっこ内は、今の VPC のその原因のミスのうち消えた割合）", "",
              "| 構成 | 合計 | " + " | ".join(CLASSES) + " | 新しく増えたミス |", "|---|" + "---:|" * (len(CLASSES) + 2),
              f"| 今の VPC | {sum(before[c, k] for k in CLASSES):.4f} | " + " | ".join(f"{before[c, k]:.4f}" for k in CLASSES) + " | |"]
    for n in NAMES:
        t = sum(left[c, n, k] for k in CLASSES) + new[c, n]
        cells = [f"{left[c, n, k]:.4f}（{100 * (1 - left[c, n, k] / before[c, k]) if before[c, k] else 0:.0f}%）" for k in CLASSES]
        lines.append(f"| {LABEL[n]} | {t:.4f} | " + " | ".join(cells) + f" | {new[c, n]:.4f} |")
    n_long = sum(per[t][c, "no-long", "同一入力衝突"] > per[t][c, "all4", "同一入力衝突"] for t in per)
    n_short = sum(per[t][c, "no-short", "重複格納"] > per[t][c, "all4", "重複格納"] for t in per)
    lines.append(f"\n長い L_i を外すと同一入力衝突が増えた trace {n_long} / 11、短い L_i を外すと重複格納が増えた trace {n_short} / 11")
text = "\n".join(lines).lstrip() + "\n"
(a.out / "summary.md").write_text(text)
print(text)
