#!/usr/bin/env bash
# #165: 修論 6.3 節の 4 構成（VPC・重複格納なし・同一入力衝突なし・両方なし）のミス数を、trace の全区間で数える。
# 構成は run_miss_attribution.sh の ieee（CRC32）と同じ。ミス 1 回ごとの突き合わせ（-match-joint）はしない（図に使わない）。
#
# 使い方: run_miss_four.sh TRACE_LIST CHOSEN_L OUT_DIR [PARALLEL]
#   TRACE_LIST  label <TAB> trace <TAB> rule（FlowBench は含めない）
#   CHOSEN_L    label <TAB> 総 entry 数 <TAB> L
# 環境変数: CAPACITIES、PACKETS（既定 0 = trace の終わりまで）、GO
# 出力: csv/<slug>_<総 entry 数>.csv（1M packet ごとの window と全体）、csv/labels.tsv（file・label・総 entry 数・L）
set -euo pipefail
list=$(realpath "$1"); chosen=$(realpath "$2"); out=$3; par=${4:-14}
caps=${CAPACITIES:-4096 8192 16384 32768 65536}
packets=${PACKETS:-0}
whole=$packets; [[ $packets == 0 ]] && whole=1000000000000
repo=$(cd "$(dirname "$0")/.." && pwd)
mkdir -p "$out"/{csv,logs,bin}; out=$(realpath "$out")
(cd "$repo" && "${GO:-go}" build -o "$out/bin/windowed_hitrate" ./cmd/windowed_hitrate)
echo "simulator $(git -C "$repo" rev-parse HEAD)" > "$out/versions.txt"
tag=$(printf '1-24,%.0s' $(seq 16)); tag=${tag%,}

one() {
  local label=$1 trace=$2 rule=$3 cap=$4 l name
  name=$(printf '%s' "$label" | tr -c 'A-Za-z0-9.-' '_')_$cap
  l=$(awk -F'\t' -v t="$label" -v c="$cap" '$1 == t && $2 == c {print $3}' "$chosen")
  [[ $l =~ ^[0-9]+$ ]] || { echo "$label $cap の L が 1 つだけ無い（$l）" >&2; exit 255; }
  "$out/bin/windowed_hitrate" -rulefile "$rule" -trace "$trace" -max "$packets" -windows 1000000,"$whole" -progress-interval 0 \
    -way 16 -cache-tag-length "$tag" -mp-configs none -ps-capacity "$cap" \
    -ps-index-types "$((1500 + l)),$((1300 + l)),$((1400 + l)),50" \
    -output-dir "$out/csv" -output-csv "$out/csv/$name.csv" > "$out/logs/$name.log" 2>&1 || {
    echo "失敗 $name" >&2; tail -3 "$out/logs/$name.log" >&2; exit 255; }
  printf '%s\t%s\t%s\t%s\n' "$name.csv" "$label" "$cap" "$l" >> "$out/csv/labels.tsv"
  echo "done $label $cap L=$l"
}
export -f one
export out packets whole tag chosen

: > "$out/csv/labels.tsv"
grep -v '^#' "$list" | while IFS=$'\t' read -r label trace rule; do
  for cap in $caps; do printf '%s\0%s\0%s\0%s\0' "$label" "$trace" "$rule" "$cap"; done
done | xargs -0 -n 4 -P "$par" bash -c 'one "$@"' _
