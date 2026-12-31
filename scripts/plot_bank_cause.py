#!/usr/bin/env python3
"""#169: bank 共有方式でなぜミスが減るかを説明するスライドの図を描く。

入力は set_concentration_explore -cause の CSV（--csv は trace 11 本の directory、--group は組ごとの
今の VPC のミス数も入った Chicago の CSV）。原因の割り当ては summarize_bank_cause.py と同じ。
スライドに 1:1（幅 12.2 inch）で貼ると、図の中の文字がすべて 18pt 以上になる大きさで描く。

出力（--out の下、PDF と PNG）:
  1_vpc_causes     今の VPC のミスの原因（4K〜64K、平均）
  2_before_after   原因ごとのミス、今の VPC と bank 共有方式（16K・64K、平均）
  3_hash_vs_bank   原因ごとの消えた割合、hash だけ変えた場合と bank 共有方式（16K・64K）
  4_group205       実 trace（Chicago、16K）で同一入力衝突が最も多い組の、置ける場所の数とミス
  5_ordinary       普通の衝突の説明用の例
  6_duplicate      重複格納の説明用の例
  values.csv       1〜4 に描いた値
"""
import argparse
import csv
import pathlib
from collections import defaultdict

import matplotlib

matplotlib.use("Agg")
import matplotlib.pyplot as plt  # noqa: E402
from matplotlib.patches import Rectangle  # noqa: E402

INK, INK2, GRID = "#0b0b0b", "#52514e", "#e4e3df"
ORANGE, BLUE, GREEN, PURPLE = "#eb6834", "#2a78d6", "#1baf7a", "#7a5ad6"
PALE = "#e3defa"
NOSTORE, COLD, DUP, FIRST, SAME, FA = (1 << i for i in range(6))
UNAVOID, CAPACITY, ORDINARY, SAMEIN, DUPST, NEW = "避けられない", "容量不足", "普通の衝突", "同一入力衝突", "重複格納", "新しく増えたミス"
STYLE = {UNAVOID: ("#d9d8d3", ""), CAPACITY: ("#a5a49e", ""), ORDINARY: (BLUE, ""), SAMEIN: (ORANGE, ""),
         DUPST: (GREEN, ""), NEW: ("#ffffff", "///")}
ORDER = [UNAVOID, CAPACITY, SAMEIN, ORDINARY, DUPST, NEW]
OTHERS = ["skew-vpcL", "skew", "bank4"]
W = 12.2


def classify(m):
    if m & (NOSTORE | COLD):
        return UNAVOID
    if m & (DUP | FIRST):
        return DUPST
    if m & SAME:
        return SAMEIN
    return CAPACITY if m & FA else ORDINARY


def load(d):
    """平均ミス率 [%] を返す。before[容量][原因]、gone[方式][容量][原因]（hit に変わった分）、new[方式][容量]。"""
    files = sorted(d.glob("*.csv"))
    assert len(files) == 11, files
    before = defaultdict(lambda: defaultdict(float))
    gone = {o: defaultdict(lambda: defaultdict(float)) for o in OTHERS}
    new = {o: defaultdict(float) for o in OTHERS}
    for f in files:
        rows = list(csv.DictReader(f.open()))
        packets = {int(r["capacity"]): int(r["value"]) for r in rows if r["kind"] == "packets"}
        for r in rows:
            c = int(r["capacity"])
            x = 100 * int(r["value"]) / packets[c] / len(files)
            if r["kind"] == "cause":
                k = classify(int(r["k1"]))
                before[c][k] += x
                for i, o in enumerate(OTHERS):
                    if int(r["k2"]) >> i & 1:
                        gone[o][c][k] += x
            elif r["kind"] == "vpchit":
                for i, o in enumerate(OTHERS):
                    if not int(r["k1"]) >> i & 1:
                        new[o][c] += x
    return before, gone, new


def style():
    plt.rcParams.update({
        "font.family": "Noto Sans CJK JP", "font.size": 18, "savefig.dpi": 150, "pdf.fonttype": 42,
        "axes.edgecolor": INK2, "axes.labelcolor": INK, "xtick.color": INK, "ytick.color": INK, "text.color": INK,
        "axes.spines.top": False, "axes.spines.right": False, "axes.axisbelow": True,
        "grid.color": GRID, "grid.linewidth": 0.8, "legend.frameon": False, "hatch.linewidth": 1.2,
        "legend.handlelength": 1.1, "legend.columnspacing": 1.2, "legend.handletextpad": 0.5,
    })


def save(fig, out, name):
    for ext in ("pdf", "png"):
        fig.savefig(out / f"{name}.{ext}")
    plt.close(fig)


def seg(k):
    color, hatch = STYLE[k]
    return dict(color=color, hatch=hatch, edgecolor=INK2 if hatch else "white", linewidth=1)


def causes(out, before, vals):
    fig, ax = plt.subplots(figsize=(W, 5.0), layout="constrained")
    caps = sorted(before)
    base = [0.0] * len(caps)
    for k in ORDER[:-1]:
        y = [before[c][k] for c in caps]
        ax.bar(range(len(caps)), y, 0.62, bottom=base, label=k, **seg(k))
        for i, (b, v) in enumerate(zip(base, y)):
            if v >= 0.095:
                ax.text(i, b + v / 2, f"{v:.2f}", ha="center", va="center",
                        color="white" if k in (SAMEIN, ORDINARY, DUPST) else INK)
        for c, v in zip(caps, y):
            vals.append(("1_vpc_causes", f"{c // 1024}K", "今の VPC", k, v))
        base = [b + v for b, v in zip(base, y)]
    for i, b in enumerate(base):
        ax.text(i, b + 0.02, f"{b:.3f}", ha="center", va="bottom", fontweight="bold")
    ax.set_xticks(range(len(caps)), [f"{c // 1024}K" for c in caps])
    ax.set(xlabel="総 entry 数", ylabel="ミス率 [%]", ylim=(0, 1.6), yticks=[0, 0.5, 1.0, 1.5])
    ax.grid(axis="y")
    h, lab = ax.get_legend_handles_labels()
    ax.legend(h[::-1], lab[::-1], loc="center left", bbox_to_anchor=(1.0, 0.5), title="ミスの原因", alignment="left")
    save(fig, out, "1_vpc_causes")


def before_after(out, before, gone, new, vals):
    fig, ax = plt.subplots(figsize=(W, 5.0), layout="constrained")
    ys, names = [], []
    y = 0.0
    seen = set()
    for c in (16384, 65536):
        for who in ("今の VPC", "bank 共有方式"):
            left = 0.0
            for k in ORDER:
                v = before[c][k] if who == "今の VPC" else (new["bank4"][c] if k == NEW else before[c][k] - gone["bank4"][c][k])
                if k == NEW and who == "今の VPC":
                    v = 0.0
                if v == 0:
                    continue
                ax.barh(y, v, 0.74, left=left, label=None if k in seen else k, **seg(k))
                seen.add(k)
                if v >= 0.045:
                    ax.text(left + v / 2, y, f"{v:.3f}", ha="center", va="center",
                            color="white" if k in (SAMEIN, ORDINARY, DUPST) else INK, fontsize=18)
                vals.append(("2_before_after", f"{c // 1024}K", who, k, v))
                left += v
            ax.text(left + 0.006, y, f"合計 {left:.3f}%", va="center", fontweight="bold")
            ys.append(y)
            names.append(who)
            y += 0.9
        y += 0.5
    ax.set_yticks(ys, names)
    ax.tick_params(axis="y", length=0)
    for i, t in enumerate(("16K", "64K")):
        ax.text(-0.215, (ys[2 * i] + ys[2 * i + 1]) / 2, t, transform=ax.get_yaxis_transform(), ha="center", va="center",
                fontsize=22, fontweight="bold")
    ax.invert_yaxis()
    ax.set(xlabel="ミス率 [%]", xlim=(0, 0.6), xticks=[0, 0.1, 0.2, 0.3, 0.4, 0.5])
    ax.grid(axis="x")
    fig.legend(loc="outside upper center", ncols=6, fontsize=18)
    save(fig, out, "2_before_after")


def hash_vs_bank(out, before, gone, vals):
    fig, axes = plt.subplots(1, 2, figsize=(W, 4.6), layout="constrained", sharey=True)
    ks = [ORDINARY, SAMEIN, DUPST]
    for ax, c in zip(axes, (16384, 65536)):
        for j, (o, lab, col) in enumerate((("skew-vpcL", "hash だけ変える", "#a5a49e"), ("bank4", "bank 共有方式（L$_i$ を変える）", PURPLE))):
            for i, k in enumerate(ks):
                v = 100 * gone[o][c][k] / before[c][k]
                ax.bar(i + (j - 0.5) * 0.4, v, 0.36, color=col, label=lab if i == 0 else None)
                hot = k == SAMEIN
                ax.text(i + (j - 0.5) * 0.4, v + 1.5, f"{v:.0f}%", ha="center", va="bottom",
                        fontweight="bold" if hot else "normal", fontsize=22 if hot else 18)
                vals.append(("3_hash_vs_bank", f"{c // 1024}K", lab.replace("$_i$", "_i"), k, v))
        ax.set_xticks(range(len(ks)), ks)
        ax.set_title(f"{c // 1024}K", fontsize=20, fontweight="bold")
        ax.set(ylim=(0, 112), yticks=[0, 50, 100])
        ax.grid(axis="y")
        ax.tick_params(axis="x", length=0)
    axes[0].set_ylabel("消えたミスの割合 [%]")
    fig.legend(*axes[0].get_legend_handles_labels(), loc="outside upper center", ncols=2)
    save(fig, out, "3_hash_vs_bank")


def canvas(h):
    fig = plt.figure(figsize=(W, h))
    ax = fig.add_axes([0, 0, 1, 1])
    ax.set(xlim=(0, W), ylim=(0, h))
    ax.axis("off")
    return fig, ax


def group(out, path, vals):
    d, l_vpc, l_bank = {}, None, None
    for r in csv.DictReader(path.open()):
        if r["capacity"] == "16384":
            if r["kind"] == "group" and r["k1"] == "0":
                d[r["k2"], r["k3"]] = int(r["value"])
            elif r["kind"] == "misses" and r["k1"] == "vpc":
                l_vpc = int(r["k2"])
            elif r["kind"] == "misses" and r["k1"] == "bank4":
                l_bank = [int(x) for x in r["k2"].split("+")]
    routes = d["routes", "0"]
    inputs = [d["inputs", str(x)] for x in l_bank]
    assert l_vpc == 16 and sum(1 for x in l_bank if d["inputs", str(x)] > 16) == 1
    fig, ax = canvas(5.9)
    s = 0.125  # 1 entry の大きさ。3 つの方式で同じ
    x0 = 3.3

    def cells(x, ytop, rows, cols, color):
        for r in range(rows):
            for q in range(cols):
                ax.add_patch(Rectangle((x + q * s, ytop - (r + 1) * s), s, s, facecolor=color, edgecolor="white", linewidth=0.8))

    ax.text(0.3, 5.5, f"Chicago（16K）：上位 16 bit が同じ {routes} 経路を置ける場所（1 マスが 1 entry）", fontsize=18, va="center")
    ax.text(W - 0.3, 5.5, "ミス（初回を除く）", fontsize=18, va="center", ha="right")
    line = [(4.75, "今の VPC", "vpc", [(f"/{l_vpc}", 1, 16)], BLUE),
            (3.65, "hash だけ変える", "skew-vpcL", [(f"/{l_vpc}", 1, 4)] * 4, "#8b8a84"),
            (2.2, "bank 共有方式", "bank4", [(f"/{x}", n, 4) for x, n in zip(l_bank, inputs)], PURPLE)]
    for y, name, key, parts, col in line:
        places = sum(n * w for _, n, w in parts)
        miss = d["miss", key] - routes
        ax.text(0.3, y, name, fontsize=20, fontweight="bold", va="center")
        ax.text(0.3, y - 0.38, f"{'最大 ' if key == 'bank4' else ''}{places} 個", fontsize=20, va="center", color=col, fontweight="bold")
        x = x0
        for lab, n, w in parts:
            blocks = 1 if n <= 16 else -(-n // 16)
            width = max(blocks * (w * s + 0.12) - 0.12, 0.55)
            ax.text(x, y + 0.2, lab, fontsize=18, va="bottom")
            for b in range(blocks):
                cells(x + b * (w * s + 0.12), y + 0.12, min(n - 16 * b, 16), w, col)
            x += width + 0.45
        ax.text(W - 0.3, y - 0.1, f"{miss:,} 回", fontsize=26 if key == "bank4" else 22, fontweight="bold", va="center", ha="right",
                color="#c81e1e" if key == "bank4" else INK)
        vals += [("4_group205", "16K", name, "置ける場所（最大）", places), ("4_group205", "16K", name, "初回を除くミス", miss)]
    vals.append(("4_group205", "16K", "Chicago", "経路数", routes))
    for y in (4.2, 3.05):
        ax.plot([0.3, W - 0.3], [y, y], color=GRID, linewidth=1.5)
    save(fig, out, "4_group205")


def grid(ax, x, y, rows, cols, text, hot, cw=0.72, ch=0.46):
    """左上 (x, y) から rows × cols の表。text[(r, c)] = 文字（無ければ「古」）、hot は色を付ける行。"""
    for r in range(rows):
        for c in range(cols):
            t = text.get((r, c))
            ax.add_patch(Rectangle((x + c * cw, y - (r + 1) * ch), cw, ch, facecolor=PALE if r in hot else "white",
                                   edgecolor=INK2, linewidth=1))
            ax.text(x + (c + 0.5) * cw, y - (r + 0.5) * ch, t or "古", ha="center", va="center", fontsize=18,
                    color=INK if t else "#a5a49e", fontweight="bold" if t else "normal")


def example(out, name, head, left, right, note):
    """左に今の VPC（4-way）、右に 1-way × 4 bank。left・right は (見出し, 表の指定, 結論, 補足)。"""
    fig, ax = canvas(5.8)
    ax.text(0.3, 0.3, note, fontsize=18, va="center", color=INK2)
    for i, t in enumerate(head):
        ax.text(0.3, 5.5 - 0.4 * i, t, fontsize=18, va="center")
    title, text, hot, concl, sub = left
    ax.text(0.3, 4.45, title, fontsize=20, fontweight="bold", va="center")
    grid(ax, 1.0, 3.7, 4, 4, text, hot)
    ax.text(0.3, 1.42, concl, fontsize=20, fontweight="bold", va="center")
    ax.text(0.3, 0.95, sub, fontsize=18, va="center")
    title, ls, text, hot, concl, sub = right
    ax.text(6.3, 4.45, title, fontsize=20, fontweight="bold", va="center")
    for b, l in enumerate(ls):
        x = 6.6 + b * 1.4
        ax.text(x + 0.36, 3.93, l, fontsize=18, ha="center", va="center")
        grid(ax, x, 3.7, 4, 1, {(r, 0): t for (bb, r), t in text.items() if bb == b}, hot[b])
    ax.text(6.3, 1.42, concl, fontsize=20, fontweight="bold", va="center", color="#c81e1e")
    ax.text(6.3, 0.95, sub, fontsize=18, va="center")
    save(fig, out, name)


ap = argparse.ArgumentParser()
ap.add_argument("--csv", required=True, type=pathlib.Path)
ap.add_argument("--group", required=True, type=pathlib.Path)
ap.add_argument("--out", required=True, type=pathlib.Path)
a = ap.parse_args()
a.out.mkdir(parents=True, exist_ok=True)
style()
before, gone, new = load(a.csv)
vals = []
causes(a.out, before, vals)
before_after(a.out, before, gone, new, vals)
hash_vs_bank(a.out, before, gone, vals)
group(a.out, a.group, vals)
LS = ["/12", "/16", "/18", "/22"]
example(a.out, "5_ordinary",
        ["経路 X と、よく使う経路 P・Q・R・S が順に繰り返し来る。上位 bit は 5 つとも違う",
         "今の VPC では、hash の結果がたまたま 5 つとも同じ set になった"],
        ("今の VPC（4-way）", {(2, 0): "P→X", (2, 1): "Q", (2, 2): "R", (2, 3): "S"}, {2},
         "行き先は 1 つだけ → 毎回ミス", "ほかの set が空いていても使えない"),
        ("bank 共有方式（1-way × 4 bank）", LS, {(0, 2): "P", (1, 0): "X", (2, 3): "R", (3, 1): "S", (0, 0): "Q"},
         [{2}, {0}, {1}, {2}],
         "行き先は 4 つ → 2 周目から hit", "1 つの set が混んでも、ほかの bank に入れる"),
        "色つき：経路 X を置ける場所　　古：しばらく使われていない entry")
example(a.out, "6_duplicate",
        ["/16 の経路 Y 1 本に、いろいろな宛先のパケットが来る", "今の VPC は L$_i$ = 22 とする（宛先の上位 22 bit で set を選ぶ）"],
        ("今の VPC（L$_i$ = 22、4-way）", {(0, 0): "Y", (1, 0): "Y", (2, 0): "Y", (3, 0): "Y"}, {0, 1, 2, 3},
         "宛先ごとに別の set → そのたびにミス", "同じ経路 Y で何個も場所を使う"),
        ("bank 共有方式（1-way × 4 bank）", LS, {(0, 1): "Y"}, [{1}, {2}, {0, 3}, {0, 1, 2, 3}],
         "/12 の bank に 1 個あれば、どの宛先でも hit", "宛先が違っても、いつも同じ set を見る"),
        "色つき：経路 Y を置ける場所　　古：しばらく使われていない entry")
with (a.out / "values.csv").open("w") as f:
    w = csv.writer(f)
    w.writerow(["figure", "capacity", "config", "item", "value"])
    w.writerows((*v[:4], f"{v[4]:.4f}" if isinstance(v[4], float) else v[4]) for v in vals)
print((a.out / "values.csv").read_text())
