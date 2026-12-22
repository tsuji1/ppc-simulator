#!/usr/bin/env python3
"""#171: run_miss_attribution.sh の結果から、ミスの原因の分け方が正しいかを表にする（標準ライブラリだけ）。

trace・総 entry 数・ハッシュごとに、VPC のミスに対する割合 [%] を出す。
差し引き（スライドの方法）: 消す 2 通りの順の減りの平均。それ以外 = Oracle のミス
突き合わせ: VPC のミス 1 回ずつを、同じ packet がほかの 3 方式で hit になるかで分ける
  conc_only  set 集中を消したときだけ hit（両方なしでも hit）
  dup_only   重複格納を消したときだけ hit（同上）
  either     どちらか片方を消すだけで hit
  pair       両方を消して初めて hit
  remain     Oracle でもミス（必ず起きる分 = 初回参照・挿入しない packet と、それ以外に分ける）
  new        VPC では hit なのに Oracle ではミス（差し引きでは減りと打ち消し合う分）
突き合わせの原因の割合は、either と pair を 2 つの原因に半分ずつ分ける。
"""
import argparse
import csv
import json
import statistics as st
from pathlib import Path

REF_COLS = {"miss_vpc": "VPC", "miss_no_dup": "NoDup", "miss_no_conc": "NoConc", "miss_both": "Both"}


def load(path: Path) -> dict:
    j = json.loads(path.read_text())
    slug, cap, _ = path.stem.rsplit("_", 2)
    total = lambda f: sum(x["packets"] for x in j["joint"] if f(x))
    miss = {k: total(lambda x: not x[c]) for k, c in
            (("VPC", "vpc"), ("NoDup", "no_dup"), ("NoConc", "no_conc"), ("Both", "both"))}
    m = miss["VPC"]
    pick = lambda nd, nc: total(lambda x: not x["vpc"] and x["both"] and x["no_dup"] == nd and x["no_conc"] == nc)
    dup1, dup2 = m - miss["NoDup"], miss["NoConc"] - miss["Both"]
    conc1, conc2 = m - miss["NoConc"], miss["NoDup"] - miss["Both"]
    raw = dict(conc_only=pick(False, True), dup_only=pick(True, False), either=pick(True, True), pair=pick(False, False),
               must=total(lambda x: x["state"] in ("uncached", "first")),
               remain=total(lambda x: not x["vpc"] and not x["both"]), new=total(lambda x: x["vpc"] and not x["both"]),
               shap_conc=(conc1 + conc2) / 2, shap_dup=(dup1 + dup2) / 2, shap_other=miss["Both"],
               conc_lo=min(conc1, conc2), conc_hi=max(conc1, conc2), dup_lo=min(dup1, dup2), dup_hi=max(dup1, dup2))
    r = {k: 100 * v / m for k, v in raw.items()}
    shared = (r["either"] + r["pair"]) / 2
    r["direct_conc"], r["direct_dup"], r["direct_other"] = r["conc_only"] + shared, r["dup_only"] + shared, r["remain"]
    assert abs(r["shap_conc"] + r["shap_dup"] + r["shap_other"] - 100) < 1e-6
    assert abs(r["direct_conc"] + r["direct_dup"] + r["direct_other"] - 100) < 1e-6
    return dict(trace=slug, capacity=int(cap), hash=j["set_hash"], packets=j["packets"],
                **{f"miss_{k}": v for k, v in miss.items()}, **r)


def table(title, head, rows):
    return [f"## {title}", "", "| " + " | ".join(head) + " |", "|" + "---:|" * len(head)] + \
           ["| " + " | ".join(x if isinstance(x, str) else f"{x:.1f}" for x in r) + " |" for r in rows] + [""]


def main():
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("--dir", type=Path, required=True, action="append", help="結果のディレクトリ（複数可。表は --out に書く）")
    ap.add_argument("--out", type=Path, required=True)
    ap.add_argument("--ref-root", type=Path, required=True, help="元の run の <slug>/summary.csv（ieee のミス数を照合する）")
    ap.add_argument("--expect", type=int, required=True, help="あるはずの結果の数")
    a = ap.parse_args()
    recs = [load(p) for d in a.dir for p in sorted((d / "json").glob("*.json"))]
    if len(recs) != a.expect:
        raise SystemExit(f"結果が {len(recs)} 個（{a.expect} 個のはず）")
    a.out.mkdir(parents=True, exist_ok=True)
    checked = 0
    for r in recs:
        if r["hash"] != "ieee":
            continue
        with open(a.ref_root / r["trace"] / "summary.csv") as f:
            ref = next(x for x in csv.DictReader(f) if x["index"] == "crc" and int(x["capacity"]) == r["capacity"])
        for c, k in REF_COLS.items():
            if int(ref[c]) != r[f"miss_{k}"]:
                raise SystemExit(f"元の run と違う: {r['trace']} {r['capacity']} {c} {ref[c]} と {r[f'miss_{k}']}")
            checked += 1
    with open(a.out / "attribution.csv", "w", newline="") as f:
        w = csv.DictWriter(f, fieldnames=list(recs[0]))
        w.writeheader()
        w.writerows(recs)

    caps = sorted({r["capacity"] for r in recs})
    traces = sorted({r["trace"] for r in recs})
    hashes = [h for h in ("ieee", "castagnoli", "mix1", "mix2") if any(r["hash"] == h for r in recs)]
    get = {(r["trace"], r["capacity"], r["hash"]): r for r in recs}
    mean = lambda c, h, k: st.mean(get[t, c, h][k] for t in traces)
    k_ = lambda c: f"{c // 1024}K"
    out = [f"# #171 ミスの原因の分け方の確認（実 trace {len(traces)} 本）", "",
           f"元の run とのミス数の照合: {checked} 個すべて一致", "", "割合は VPC のミスに対する %、trace の算術平均。", ""]
    out += table("1. 差し引き（スライドの方法）と、ミス 1 回ごとの突き合わせ（ieee）",
                 ["総 entry", "集中 差し引き", "集中 突き合わせ", "重複 差し引き", "重複 突き合わせ", "それ以外 差し引き", "それ以外 突き合わせ"],
                 [[k_(c)] + [mean(c, "ieee", k) for k in ("shap_conc", "direct_conc", "shap_dup", "direct_dup", "shap_other", "direct_other")] for c in caps])
    out += table("2. VPC のミスの行き先（ieee）",
                 ["総 entry", "集中だけ", "重複だけ", "どちらでも", "両方で初めて", "Oracle でもミス", "うち必ず起きる分", "新しく増えたミス"],
                 [[k_(c)] + [mean(c, "ieee", k) for k in ("conc_only", "dup_only", "either", "pair", "remain", "must", "new")] for c in caps])
    out += table("3. 消す順番による幅（ieee、trace 平均と最大の幅）",
                 ["総 entry", "集中 小", "集中 大", "重複 小", "重複 大", "幅の最大", "最大の trace"],
                 [[k_(c)] + [mean(c, "ieee", k) for k in ("conc_lo", "conc_hi", "dup_lo", "dup_hi")]
                  + list(max((get[t, c, "ieee"]["dup_hi"] - get[t, c, "ieee"]["dup_lo"], t) for t in traces)) for c in caps])
    for key, name in (("shap_conc", "set 集中"), ("shap_dup", "重複格納"), ("shap_other", "それ以外")):
        rows = []
        for c in caps:
            v = [mean(c, h, key) for h in hashes]
            spread = max((max(get[t, c, h][key] for h in hashes) - min(get[t, c, h][key] for h in hashes), t) for t in traces)
            rows.append([k_(c)] + v + [max(v) - min(v), *spread])
        out += table(f"4. ハッシュを変えたときの{name}（差し引き）", ["総 entry"] + hashes + ["平均の幅", "trace 別の幅の最大", "最大の trace"], rows)
    rows = []
    for t in traces:
        for c in caps:
            r = get[t, c, "ieee"]
            rows.append([t, k_(c)] + [r[k] for k in ("shap_conc", "direct_conc", "conc_lo", "conc_hi", "shap_dup", "direct_dup", "dup_lo", "dup_hi", "shap_other", "direct_other", "new")])
    out += table("5. trace 別（ieee）", ["trace", "総 entry", "集中 差", "集中 突", "集中 小", "集中 大", "重複 差", "重複 突", "重複 小", "重複 大", "他 差", "他 突", "新規"], rows)
    larger = [(r["trace"], r["capacity"], r["hash"]) for r in recs if (r["shap_conc"] > r["shap_dup"]) != (r["direct_conc"] > r["direct_dup"])]
    out += [f"集中と重複の大小が 2 つの方法で逆になる条件: {len(larger)} / {len(recs)} {larger}", ""]
    out += ["平均で集中 > 重複か: " + "、".join(f"{h} {k_(c)} {'はい' if mean(c, h, 'shap_conc') > mean(c, h, 'shap_dup') else 'いいえ'}" for h in hashes for c in caps), ""]
    (a.out / "summary.md").write_text("\n".join(out))
    print("\n".join(out))


if __name__ == "__main__":
    main()
