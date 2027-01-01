#!/usr/bin/env bash
# #169: 経路の長さごとに、ミス・挿入・hit を構成ごと・bank ごとに数える。researchctl run から実行する。
# 使い方: run_bank_long.sh DSTLEAF_DIR CAUSE_CSV_DIR OUT_DIR（L_i は CAUSE_CSV_DIR のものを使う）
set -euo pipefail
in=$(realpath "$1"); ref=$(realpath "$2"); out=$3
mkdir -p "$out"/{csv,bin}
"${GO:-go}" build -o "$out/bin/set_concentration_explore" ./cmd/set_concentration_explore
export in ref out
# trace どうしは独立なので、PAR 本ずつ同時に回す
printf '%s\n' "$in"/*.dstleaf | xargs -P "${PAR:-2}" -I{} bash -c '
  set -euo pipefail
  slug=$(basename "$1" .dstleaf)
  nice -n 10 "$out/bin/set_concentration_explore" -trace "$1" -name "$slug" -jobs "${JOBS:-5}" \
    -long "$out/csv/$slug.csv" -knock-ref "$ref/$slug.csv"
  echo "done $slug"' _ {}
