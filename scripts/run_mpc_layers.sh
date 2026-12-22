#!/usr/bin/env bash
# #169: MPC の層（1 つ短い層 lo、自分の長さ l）ごとの hit 数を実 trace 11 本で測る。researchctl run から実行する。
# 使い方: run_mpc_layers.sh DSTLEAF_DIR OUT_DIR
set -euo pipefail
in=$(realpath "$1"); out=$2
mkdir -p "$out"/{csv,bin}
"${GO:-go}" build -o "$out/bin/set_concentration_explore" ./cmd/set_concentration_explore
for f in "$in"/*.dstleaf; do
  slug=$(basename "$f" .dstleaf)
  "$out/bin/set_concentration_explore" -trace "$f" -name "$slug" -jobs "${JOBS:-14}" -mpc-layers "$out/csv/$slug.csv"
  echo "done $slug"
done
