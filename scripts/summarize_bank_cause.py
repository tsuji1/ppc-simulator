"""#169: set_concentration_explore -cause の CSV から、今の VPC のミスの原因と、そのうち bank 共有方式で hit になった分の表を作る。

原因は上から順に 1 つだけ割り当てる（cause.go の bit）。
  避けられない: 入れない packet、初めて来た経路
  重複格納:     同じ経路が別の set にある、または上位 L_i bit がその値の packet が初めて
  同一入力衝突: set が無限にあっても（上位 L_i bit ごとに専用の 16 way があっても）ミスする
  別入力の衝突: 上のどれでもなく、同じ entry 数の fully associative LRU なら hit する
  容量不足:     fully associative LRU でもミスする
値はどれも trace 11 本の単純平均。--ref は bank16 の run の CSV で、今の VPC・bank 共有方式のミス数を照合する。
"""
import argparse
import csv
import pathlib
import sys
from collections import defaultdict

NOSTORE, COLD, DUP, FIRST, SAME, FA = (1 << i for i in range(6))
CLASSES = ["避けられない", "重複格納", "同一入力衝突", "別入力の衝突", "容量不足"]
OTHERS = ["skew-vpcL", "skew", "bank4"]

ap = argparse.ArgumentParser()
ap.add_argument("--csv", required=True, type=pathlib.Path)
ap.add_argument("--ref", required=True, type=pathlib.Path)
ap.add_argument("--out", required=True, type=pathlib.Path)
a = ap.parse_args()


def classify(m):
    if m & (NOSTORE | COLD):
        return CLASSES[0]
    if m & (DUP | FIRST):
        return CLASSES[1]
    if m & SAME:
        return CLASSES[2]
    return CLASSES[4] if m & FA else CLASSES[3]


rows = defaultdict(list)
for f in sorted(a.csv.glob("*.csv")):
    for r in csv.DictReader(f.open()):
        rows[r["trace"], int(r["capacity"]), r["kind"]].append((r["k1"], r["k2"], r["k3"], int(r["value"])))
traces = sorted({k[0] for k in rows})
caps = sorted({k[1] for k in rows})
assert len(traces) == 11, traces
packets = {(t, c): rows[t, c, "packets"][0][3] for t in traces for c in caps}
miss = {(t, c, r[0]): (r[1], r[3]) for t in traces for c in caps for r in rows[t, c, "misses"]}

bad = n = 0
for f in sorted(a.ref.glob("*.csv")):
    for r in csv.DictReader(f.open()):
        g = {"1x16-same-lru": "vpc", "4x4-same-lru": "bank4"}.get(r["config"])
        if g:
            n += 1
            bad += miss[r["trace"], int(r["capacity"]), g][1] != int(r["misses"])
lines = [f"bank16 の run との照合 {n} 件、不一致 {bad} 件"]
if bad or n != 110:
    print(lines[0])
    sys.exit(1)

# val[t, c][原因][方式] = VPC がミスし、その方式が hit した packet の割合 [%]。方式 "" は VPC のミス全部
val = {}
new = {}
fa_same = {}
for t in traces:
    for c in caps:
        v = {k: defaultdict(float) for k in CLASSES}
        both = 0
        for m, hb, _, x in rows[t, c, "cause"]:
            m, hb, x = int(m), int(hb), 100 * x / packets[t, c]
            k = classify(m)
            v[k][""] += x
            if k == "同一入力衝突" and m & FA:
                both += x
            for i, o in enumerate(OTHERS):
                if hb >> i & 1:
                    v[k][o] += x
        val[t, c] = v
        fa_same[t, c] = both
        new[t, c] = {o: sum(100 * x / packets[t, c] for hb, _, _, x in rows[t, c, "vpchit"] if not int(hb) >> i & 1)
                     for i, o in enumerate(OTHERS)}
        for o in OTHERS:  # 突き合わせの収支がミス率に一致する
            got = sum(v[k][""] - v[k][o] for k in CLASSES) + new[t, c][o]
            assert abs(got - 100 * miss[t, c, o][1] / packets[t, c]) < 1e-9, (t, c, o)


def mean(fn):
    return sum(fn(t) for t in traces) / len(traces)


def rate(t, c, g):
    return 100 * miss[t, c, g][1] / packets[t, c]


def table(title, head, body):
    lines.extend(["", f"## {title}", "", "| " + " | ".join(head) + " |", "|---|" + "---:|" * (len(head) - 1)])
    lines.extend("| " + " | ".join(r) + " |" for r in body)


def share(x, s):
    return f"{x:.4f}（{100 * x / s if s else 0:.0f}%）"


ks = [f"{c // 1024}K" for c in caps]
table("平均ミス率 [%]", ["方式"] + ks,
      [[g] + [f"{mean(lambda t: rate(t, c, g)):.4f}" for c in caps] for g in ["vpc"] + OTHERS])
table("今の VPC のミスの原因 [ポイント]（かっこ内は VPC のミスに占める割合）", ["原因"] + ks,
      [[k] + [share(mean(lambda t: val[t, c][k][""]), mean(lambda t: rate(t, c, "vpc"))) for c in caps] for k in CLASSES])
for o in OTHERS:
    tot = {c: sum(mean(lambda t: val[t, c][k][o]) for k in CLASSES) for c in caps}
    body = [[k] + [share(mean(lambda t: val[t, c][k][o]), mean(lambda t: val[t, c][k][""])) for c in caps] for k in CLASSES]
    body.append(["hit に変わった合計"] + [f"{tot[c]:.4f}" for c in caps])
    body.append(["新しく増えたミス"] + [f"{mean(lambda t: new[t, c][o]):.4f}" for c in caps])
    body.append(["差し引き"] + [f"{tot[c] - mean(lambda t: new[t, c][o]):.4f}" for c in caps])
    table(f"{o}：VPC のミスのうち hit に変わった分 [ポイント]（かっこ内は、その原因のミスのうち消えた割合）", ["原因"] + ks, body)
    table(f"{o}：hit に変わった分の原因の割合 [%]", ["原因"] + ks,
          [[k] + [f"{100 * mean(lambda t: val[t, c][k][o]) / tot[c]:.0f}" for c in caps] for k in CLASSES])
table("同一入力衝突のうち、fully associative でもミスする分 [ポイント]", [""] + ks,
      [["平均"] + [f"{mean(lambda t: fa_same[t, c]):.4f}" for c in caps]])


def younger(t, c, fn):
    s = sum(r[3] for r in rows[t, c, "younger"])
    return sum(fn(int(r[0])) * r[3] for r in rows[t, c, "younger"]) / s if s else 0


table("初回・重複格納以外のミスで、追い出したあとの set の 16 個のうち、上位 L_i bit が同じ entry", ["指標"] + ks, [
    ["平均の割合 [%]"] + [f"{100 * mean(lambda t: younger(t, c, lambda n: n / 16)):.1f}" for c in caps],
    ["半分以上が同じだったミスの割合 [%]"] + [f"{100 * mean(lambda t: younger(t, c, lambda n: n >= 8)):.1f}" for c in caps],
    ["1 つも同じでなかったミスの割合 [%]"] + [f"{100 * mean(lambda t: younger(t, c, lambda n: n == 0)):.1f}" for c in caps],
])
for c in caps:
    body = []
    for t in traces:
        v = val[t, c]
        body.append([t, miss[t, c, "vpc"][0], miss[t, c, "bank4"][0]]
                    + [f"{rate(t, c, g):.3f}" for g in ("vpc", "skew-vpcL", "bank4")]
                    + [f"{v[k]['']:.3f}→{v[k][''] - v[k]['bank4']:.3f}" for k in CLASSES] + [f"{new[t, c]['bank4']:.3f}"])
    table(f"{c // 1024}K：trace ごと [%]（原因ごとに、VPC のミス → bank 共有方式でもミスのまま）",
          ["trace", "VPC の L_i", "bank の L_i", "VPC", "hash だけ", "bank 共有"] + CLASSES + ["新しく増えたミス"], body)
for c in (16384, 65536):
    body = []
    for t in traces:
        g = defaultdict(dict)
        for r, k, x, v in rows[t, c, "group"]:
            g[int(r)][k, x] = v
        total = val[t, c]["同一入力衝突"][""] * packets[t, c] / 100
        for r in sorted(g)[:3]:
            d = g[r]
            ins = " / ".join(f"/{x}: {v}" for (k, x), v in d.items() if k == "inputs")
            body.append([t, miss[t, c, "vpc"][0], str(r + 1), str(d["routes", "0"]), str(d["packets", "0"]), str(d["same", "0"]),
                         f"{100 * d['same', '0'] / total:.0f}", str(d["miss", "skew-vpcL"]), str(d["miss", "bank4"]), ins])
    table(f"{c // 1024}K：同一入力衝突のミスが多い組（上位 L_i bit が同じ経路の集まり）の上位 3 つ",
          ["trace", "VPC の L_i", "順位", "経路数", "packet 数", "同一入力衝突のミス", "全体に占める %", "hash だけのミス（全原因）",
           "bank 共有のミス（全原因）", "bank ごとの hash 入力の種類"], body)
text = "\n".join(lines) + "\n"
(a.out / "summary.md").write_text(text)
print(text)
