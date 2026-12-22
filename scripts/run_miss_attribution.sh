#!/usr/bin/env bash
# #171: VPC のミスの原因の分け方が正しいかを、ミス 1 回ごとの突き合わせ（-match-joint）とハッシュの変更（-set-hash）で確かめる。
#
# 使い方: run_miss_attribution.sh TRACE_LIST CHOSEN_ROOT OUT_DIR [PARALLEL]
#   TRACE_LIST   final_entry_sweep_traces.tsv（label <TAB> trace <TAB> rule）
#   CHOSEN_ROOT  <slug>/chosen_l.tsv が並ぶディレクトリ（スライド・修論の内訳と同じ L を使う）
#   PARALLEL     同時に回す数（既定 14）
# 環境変数: CAPACITIES・HASHES・PACKETS・LABELS（カンマ区切り。既定は一覧のすべて）
set -euo pipefail
list=$(realpath "$1"); chosen=$(realpath "$2"); out=$3; par=${4:-14}
caps=${CAPACITIES:-4096 8192 16384 32768 65536}
hashes=${HASHES:-ieee castagnoli mix1 mix2}
packets=${PACKETS:-10000000}
labels=${LABELS:-}
go=${GO:-go}
repo=$(cd "$(dirname "$0")/.." && pwd)
mkdir -p "$out"/{json,csv,logs,bin}; out=$(realpath "$out")
(cd "$repo" && "$go" build -o "$out/bin/windowed_hitrate" ./cmd/windowed_hitrate)
echo "simulator $(git -C "$repo" rev-parse HEAD)" > "$out/versions.txt"
tag=$(printf '1-24,%.0s' $(seq 16)); tag=${tag%,}

one() {
  IFS=$'\t' read -r slug trace rule cap hash l <<< "$1"
  local name=${slug}_${cap}_${hash}
  "$out/bin/windowed_hitrate" -rulefile "$rule" -trace "$trace" -max "$packets" -windows "$packets" -progress-interval 0 \
    -way 16 -cache-tag-length "$tag" -mp-configs none -ps-capacity "$cap" \
    -ps-index-types "$((1500 + l)),$((1300 + l)),$((1400 + l)),50" -set-hash "$hash" \
    -output-dir "$out/csv" -output-csv "$out/csv/$name.csv" -breakdown-json "$out/json/$name.json" -match-joint \
    > "$out/logs/$name.log" 2>&1 || { echo "失敗 $name"; tail -3 "$out/logs/$name.log"; return 1; }
  echo "done $name L=$l"
}
export -f one
export out packets tag

jobs=()
for hash in $hashes; do for cap in $caps; do
  while IFS=$'\t' read -r label trace rule; do
    [[ -z $label || $label == \#* || $label == FlowBench* ]] && continue
    [[ -n $labels && ",$labels," != *",$label,"* ]] && continue
    slug=$(printf '%s' "$label" | tr -c 'A-Za-z0-9.-' '_')
    [[ -f $chosen/$slug/chosen_l.tsv ]] || continue
    l=$(awk -F'\t' -v c="$cap" '$1 == c && $2 == "crc" {print $3}' "$chosen/$slug/chosen_l.tsv")
    [[ -n $l ]] || { echo "$slug $cap の L が無い" >&2; exit 1; }
    jobs+=("$slug"$'\t'"$trace"$'\t'"$rule"$'\t'"$cap"$'\t'"$hash"$'\t'"$l")
  done < "$list"
done; done
echo "${#jobs[@]} 本"
printf '%s\0' "${jobs[@]}" | xargs -0 -P "$par" -I{} bash -c 'one "$1"' _ {}
