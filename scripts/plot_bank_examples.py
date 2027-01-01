#!/usr/bin/env python3
"""#169: bank 共有方式の説明に使う例の図を描く（plot_bank_cause.py の図 4〜6 の描き直し）。

前の図は、置ける場所の合計（280 個）が何の数か分からない、4-way と 1-way の違いが見えない、と言われた。
ここでは「何個の set に分かれるか」を並べ、キャッシュは実際と同じ 16-way と 4-way × 4 bank で描く。

入力は Chicago の測定 CSV（run 20261231-224201-5e8857 の Chicago.csv）。使うのは E1 だけで、E2・E3 は説明用の例。
出力（--out の下、PDF と PNG。幅 12.2 inch、文字 18pt 以上）:
  E1_sets205    上位 16 bit が同じ 205 経路が、各 bank で何個の set に分かれるか（実 trace、16K）
  E2_duplicate  短い経路の行き先が、L_i の長さで変わること（説明用の例。set は 4 個だけ描く）
  E3_partner    同じ set に集まる相手が bank ごとに変わること（説明用の例。set は 4 個だけ描く）
"""
import argparse
import csv
import pathlib

import matplotlib

matplotlib.use("Agg")
import matplotlib.pyplot as plt  # noqa: E402
from matplotlib.patches import Rectangle  # noqa: E402

INK, INK2, LINE, RED = "#0b0b0b", "#52514e", "#8b8a84", "#c81e1e"
BLUE, PURPLE, USED, HOT = "#2a78d6", "#7a5ad6", "#b9b8b2", "#ddd4f7"
W = 12.2
CW, CH, GAP = 0.46, 0.3, 0.3  # E2・E3 の 1 way の幅、1 set の高さ、bank の間
X0 = 3.1

ap = argparse.ArgumentParser()
ap.add_argument("--chicago", required=True, type=pathlib.Path)
ap.add_argument("--out", required=True, type=pathlib.Path)
a = ap.parse_args()
a.out.mkdir(parents=True, exist_ok=True)
plt.rcParams.update({"font.family": "Noto Sans CJK JP", "font.size": 18, "savefig.dpi": 150, "pdf.fonttype": 42, "text.color": INK})


def canvas(h):
    fig = plt.figure(figsize=(W, h))
    ax = fig.add_axes((0, 0, 1, 1))
    ax.set(xlim=(0, W), ylim=(0, h))
    ax.axis("off")
    return fig, ax


def save(fig, name):
    for ext in ("pdf", "png"):
        fig.savefig(a.out / f"{name}.{ext}")
    plt.close(fig)


def text(ax, x, y, s, **kw):
    ax.text(x, y, s, **{"fontsize": 18, "va": "center", **kw})


def cells(ax, x, y, n, w, h, color):
    """way を n 個持つ set を 1 個描く。左上が (x, y)。太い枠が 1 つの set。"""
    for i in range(n):
        ax.add_patch(Rectangle((x + i * w, y - h), w, h, facecolor=color, edgecolor="white", linewidth=1.2))
    ax.add_patch(Rectangle((x, y - h), n * w, h, facecolor="none", edgecolor=INK, linewidth=1.6))


def sets205():
    d = {}
    for r in csv.DictReader(a.chicago.open()):
        if r["trace"] == "Chicago" and r["capacity"] == "16384":
            d[r["kind"], r["k1"], r["k2"], r["k3"]] = int(r["value"])
    routes = d["group", "0", "routes", "0"]
    inputs = sorted((int(k[3]), v) for k, v in d.items() if k[:3] == ("group", "0", "inputs"))
    l_vpc = next(int(k[2]) for k in d if k[:2] == ("misses", "vpc"))
    assert (routes, l_vpc, [x for x, _ in inputs]) == (205, 16, [12, 16, 18, 22]), (routes, l_vpc, inputs)
    print("経路", routes, "L_i ごとの set の数（最大）", inputs)

    fig, ax = canvas(4.75)
    ax.set_ylim(0.3, 5.05)
    w, h, gap = 0.25, 0.34, 0.16
    c1, c2 = 8.75, 10.95
    text(ax, X0, 4.4, "太い枠 = 1 個の set、1 マス = 1 way", color=INK2)
    text(ax, c1, 4.4, f"{routes} 経路が\n分かれる set の数", ha="center", color=INK2, linespacing=1.15)
    text(ax, c2, 4.4, "1 個の set に\n集まる経路", ha="center", color=INK2, linespacing=1.15)
    rows = [(3.65, "今の VPC", f"/{l_vpc}", 1, 16, BLUE)]
    rows += [(2.72 - 0.66 * i, f"bank {i + 1}", f"/{x}", n, 4, PURPLE) for i, (x, n) in enumerate(inputs)]
    ax.plot([0.2, W - 0.2], [3.12, 3.12], color=LINE, linewidth=1)
    for y, name, li, n, way, color in rows:
        text(ax, 0.3, y, name, fontweight="bold", color=color)
        text(ax, 1.5, y, f"{li}・{way} way")
        block = way * w
        if n <= 4:
            for i in range(n):
                cells(ax, X0 + i * (block + gap), y + h / 2, way, w, h, color)
        else:
            for i in range(4):
                cells(ax, X0 + i * (block + gap) + (0.35 if i == 3 else 0), y + h / 2, way, w, h, color)
            text(ax, X0 + 3 * (block + gap) + 0.1, y, "…", ha="center")
        per = routes / n
        good = per <= way
        text(ax, c1, y, f"{n} 個" if n <= 4 else f"最大 {n} 個", ha="center", fontsize=20, fontweight="bold" if good else "normal")
        text(ax, c2, y, f"{routes} 経路" if n == 1 else f"平均 約 {per:.0f} 経路", ha="center", fontsize=20,
             fontweight="bold" if good else "normal", color=RED if good else INK)
    save(fig, "E1_sets205")


def cache(ax, top, name, sub, heads, hot, mark, used=()):
    """キャッシュを 1 つ描く。heads は bank の見出し（空なら way の数だけ書く）、hot は色をつける (bank, set)、mark は {(bank, set, way): 文字}。"""
    ways = 16 // len(heads)
    grid = top - (0.74 if heads[0] else 0.4)  # 表の上端
    text(ax, 0.3, grid - CH, name, fontsize=20, fontweight="bold", color=BLUE if len(heads) == 1 else PURPLE)
    text(ax, 0.3, grid - 2.35 * CH, sub)
    for s in range(4):
        text(ax, X0 - 0.12, grid - (s + 0.5) * CH, f"set {s}", ha="right", fontsize=16, color=INK2)
    for b, head in enumerate(heads):
        x = X0 + b * (ways * CW + GAP)
        if head:
            text(ax, x + ways * CW / 2, top - 0.17, head, ha="center")
        ax.annotate("", (x, grid + 0.19), (x + ways * CW, grid + 0.19), arrowprops={"arrowstyle": "<->", "color": INK2, "linewidth": 1.2})
        text(ax, x + ways * CW / 2, grid + 0.19, f"{ways} way", ha="center", bbox={"facecolor": "white", "edgecolor": "none", "pad": 2})
        for s in range(4):
            for q in range(ways):
                m = mark.get((b, s, q))
                face = PURPLE if m else USED if (b, s, q) in used else HOT if (b, s) in hot else "white"
                y = grid - (s + 1) * CH
                ax.add_patch(Rectangle((x + q * CW, y), CW, CH, facecolor=face, edgecolor=LINE, linewidth=0.8))
                if m:
                    text(ax, x + (q + 0.5) * CW, y + CH / 2, m, ha="center", fontweight="bold", color="white")
            if (b, s) in hot:
                ax.add_patch(Rectangle((x, grid - (s + 1) * CH), ways * CW, CH, facecolor="none", edgecolor=PURPLE, linewidth=2.6, zorder=3))
        ax.add_patch(Rectangle((x, grid - 4 * CH), ways * CW, 4 * CH, facecolor="none", edgecolor=INK, linewidth=1.6))


def legend(ax, y, items):
    x = 0.3
    for face, edge, s, width in items:
        ax.add_patch(Rectangle((x, y - 0.13), 0.4, 0.26, facecolor=face, edgecolor=edge, linewidth=2 if edge == PURPLE else 0.8))
        text(ax, x + 0.52, y, s, color=INK2)
        x += width


BANKS = [f"bank {i + 1}（/{x}）" for i, x in enumerate((12, 16, 18, 22))]
H = 4.75
TOP2 = H - 2.05  # bank 共有方式の上端


def duplicate():
    fig, ax = canvas(H)
    cache(ax, H, "今の VPC", "L$_i$ = 22", [""], {(0, s) for s in range(4)}, {(0, 0, 3): "Y", (0, 1, 9): "Y", (0, 2, 6): "Y", (0, 3, 12): "Y"})
    text(ax, X0, H - 0.4 - 4 * CH - 0.23, "宛先ごとに違う set を引く → 同じ経路 Y を、set ごとに入れ直す")
    cache(ax, TOP2, "bank 共有方式", "L$_i$ = 12〜22", BANKS, {(0, 1), (1, 2), (2, 0), (2, 3)} | {(3, s) for s in range(4)}, {(0, 1, 2): "Y"})
    text(ax, X0, TOP2 - 0.74 - 4 * CH - 0.23, "bank 1 に入れば、どの宛先でも同じ set → 1 個で hit する", fontweight="bold", color=RED)
    legend(ax, 0.22, [(HOT, PURPLE, "/16 の経路 Y の宛先が引く set（宛先によって、このどれか）", 8)])
    save(fig, "E2_duplicate")


def partner():
    fig, ax = canvas(H)
    cache(ax, H, "今の VPC", "L$_i$ = 16", [""], {(0, 1)}, {}, {(0, 1, q) for q in range(16)})
    text(ax, X0, H - 0.4 - 4 * CH - 0.23, "X の行き先は、よく使う 16 経路で埋まっている → 追い出し合う")
    # bank 2 は L_i も hash も今の VPC と同じなので、17 経路とも同じ set 1 を引く
    used = {(1, 1, q) for q in range(4)} | {(0, 0, 1), (0, 1, 0), (0, 2, 2), (0, 3, 0), (0, 3, 3)}
    used |= {(2, 0, 2), (2, 1, 1), (2, 2, 0), (2, 3, 3)} | {(3, 0, 0), (3, 1, 2), (3, 2, 3)}
    assert len(used) == 16
    cache(ax, TOP2, "bank 共有方式", "L$_i$ = 12〜22", BANKS, {(0, 3), (1, 1), (2, 2), (3, 0)}, {(3, 0, 2): "X"}, used)
    text(ax, X0, TOP2 - 0.74 - 4 * CH - 0.23, "bank 2 では同じ set でも、ほかの bank では別の set に分かれる", fontweight="bold", color=RED)
    legend(ax, 0.22, [(HOT, PURPLE, "経路 X の行き先", 2.9), (USED, LINE, "よく使う 16 経路", 3.0), ("white", LINE, "しばらく使われていない entry", 4)])
    save(fig, "E3_partner")


sets205()
duplicate()
partner()
