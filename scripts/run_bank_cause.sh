#!/usr/bin/env bash
# #169: 今の VPC のミスを 1 回ごとに原因で分け、同じ packet が bank 共有方式で hit したかを突き合わせる。researchctl run から実行する。
# 使い方: run_bank_cause.sh DSTLEAF_DIR REF_BANK16_CSV_DIR OUT_DIR
set -euo pipefail
in=$(realpath "$1"); ref=$(realpath "$2"); out=$3
mkdir -p "$out"/{csv,bin}
"${GO:-go}" build -o "$out/bin/set_concentration_explore" ./cmd/set_concentration_explore
for f in "$in"/*.dstleaf; do
  slug=$(basename "$f" .dstleaf)
  nice -n 10 "$out/bin/set_concentration_explore" -trace "$f" -name "$slug" -jobs "${JOBS:-14}" -cause "$out/csv/$slug.csv"
  echo "done $slug"
done
python3 scripts/summarize_bank_cause.py --csv "$out/csv" --ref "$ref" --out "$out"
