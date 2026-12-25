#!/usr/bin/env bash
# #169: bank 共有方式の時刻の細かさと bit 数を変えて実 trace 11 本で測る。researchctl run から実行する。
# 使い方: run_bank_clock.sh DSTLEAF_DIR REF_BY_TRACE_CSV OUT_DIR
set -euo pipefail
in=$(realpath "$1"); ref=$(realpath "$2"); out=$3
mkdir -p "$out"/{csv,bin}
"${GO:-go}" build -o "$out/bin/set_concentration_explore" ./cmd/set_concentration_explore
for f in "$in"/*.dstleaf; do
  slug=$(basename "$f" .dstleaf)
  "$out/bin/set_concentration_explore" -trace "$f" -name "$slug" -jobs "${JOBS:-14}" -clock "$out/csv/$slug.csv"
  echo "done $slug"
done
python3 scripts/summarize_bank_clock.py --csv "$out/csv" --ref "$ref" --out "$out"
