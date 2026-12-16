#!/usr/bin/env bash
# #163: セット集中を減らす index の案を実 trace 11 本で比べる。researchctl run から実行する。
# 使い方: run_set_concentration.sh DSTLEAF_DIR FIB_TABLE_DIR MAIN_SIM_DIR OUT_DIR
#   DSTLEAF_DIR    #124 の run 20261113-114416-30d4a9 の private/（*.dstleaf）
#   FIB_TABLE_DIR  #124 の run 20261113-142436-f1f28f の private/（領域表）
#   MAIN_SIM_DIR   本体で測った run 20261205-221917-b48322 の出力（hit 数の照合に使う）
#   環境変数 ONLY  回す family の正規表現（空なら全部）
set -euo pipefail
in=$(realpath "$1"); fib=$(realpath "$2"); main=$(realpath "$3"); out=$4
mkdir -p "$out"/{csv,bin}
"${GO:-go}" build -o "$out/bin/set_concentration_explore" ./cmd/set_concentration_explore
for f in "$in"/*.dstleaf; do
  slug=$(basename "$f" .dstleaf)
  "$out/bin/set_concentration_explore" -trace "$f" -name "$slug" -fib-dir "$fib/$slug" -only "${ONLY:-}" \
    -jobs "${JOBS:-14}" -out "$out/csv/$slug.csv"
  echo "done $slug"
done
python3 scripts/summarize_set_concentration.py --csv "$out/csv" --main "$main" --out "$out"
