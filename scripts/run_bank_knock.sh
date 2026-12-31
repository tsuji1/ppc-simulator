#!/usr/bin/env bash
# #169: bank 共有方式から L_i の長い bank・短い bank を外し、どの原因のミスが戻るかを測る。researchctl run から実行する。
# 使い方: run_bank_knock.sh DSTLEAF_DIR CAUSE_CSV_DIR OUT_DIR（L_i は CAUSE_CSV_DIR のものを使う）
set -euo pipefail
in=$(realpath "$1"); ref=$(realpath "$2"); out=$3
mkdir -p "$out"/{csv,bin}
"${GO:-go}" build -o "$out/bin/set_concentration_explore" ./cmd/set_concentration_explore
for f in "$in"/*.dstleaf; do
  slug=$(basename "$f" .dstleaf)
  nice -n 10 "$out/bin/set_concentration_explore" -trace "$f" -name "$slug" -jobs "${JOBS:-12}" \
    -knock "$out/csv/$slug.csv" -knock-ref "$ref/$slug.csv"
  echo "done $slug"
done
python3 scripts/summarize_bank_knock.py --csv "$out/csv" --out "$out"
