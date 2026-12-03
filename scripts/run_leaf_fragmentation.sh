#!/usr/bin/env bash
# 実 trace ごとに analyze_leaf_fragmentation を回し、CSV を 1 つにまとめる（#151）。
#
# 使い方: run_leaf_fragmentation.sh TRACE_LIST OUT_DIR [JOBS]
#   TRACE_LIST  TSV: label <TAB> trace path <TAB> rule path（# で始まる行は無視。run_final_entry_sweep.sh と同じ形式）
#   OUT_DIR     per-trace/<slug>/ に各 trace の出力、直下に全 trace をまとめた CSV を作る
#   JOBS        同時に動かす数（既定 4）
# 環境変数: PACKETS（既定 10000000）、MIN_LEN（既定 1）、MAX_LEN（既定 24）、GO
set -euo pipefail

trace_list=$(realpath "$1")
out_dir=$2
jobs=${3:-4}
packets=${PACKETS:-10000000}
min_len=${MIN_LEN:-1}
max_len=${MAX_LEN:-24}
repo_dir=$(cd "$(dirname "$0")/.." && pwd)

mkdir -p "$out_dir/per-trace" "$out_dir/logs"
out_dir=$(cd "$out_dir" && pwd)
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
(cd "$repo_dir" && "${GO:-go}" build -o "$tmp/analyze_leaf_fragmentation" ./cmd/analyze_leaf_fragmentation)
echo "simulator $(git -C "$repo_dir" rev-parse HEAD) packets $packets len $min_len-$max_len" > "$out_dir/versions.txt"

grep -v '^#' "$trace_list" | awk -F'\t' 'NF >= 3' > "$tmp/list.tsv"
export tmp out_dir packets min_len max_len
run_one() {
  local label=$1 trace=$2 rule=$3
  local slug=${label// /_}
  "$tmp/analyze_leaf_fragmentation" -rulefile "$rule" -trace "$trace" -label "$label" \
    -output-dir "$out_dir/per-trace/$slug" -max "$packets" -min-len "$min_len" -max-len "$max_len" \
    -progress-interval 0 > "$out_dir/logs/$slug.log" 2>&1
  echo "done: $label"
}
export -f run_one
tr '\t' '\0' < "$tmp/list.tsv" | tr '\n' '\0' | xargs -0 -n 3 -P "$jobs" bash -c 'run_one "$@"' _

for name in rule_pieces_by_length rule_pieces_hist trace_by_owner_length trace_pieces_hist trace_summary; do
  first=1
  while IFS=$'\t' read -r label _ _; do
    file=$out_dir/per-trace/${label// /_}/$name.csv
    if [[ $first == 1 ]]; then cat "$file"; first=0; else tail -n +2 "$file"; fi
  done < "$tmp/list.tsv" > "$out_dir/$name.csv"
done
cat "$out_dir/trace_summary.csv"
