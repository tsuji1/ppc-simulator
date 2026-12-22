#!/usr/bin/env bash
# trace の宛先に Crypto-PAn（prefix-preserving 匿名化）を鍵を変えて掛け、ヒット率と参照の局所性がどう変わるかを測る（#170）。
#
# 使い方: run_reanonymize.sh SPEC_LIST OUT_DIR [JOBS]
#   SPEC_LIST  TSV: label <TAB> trace <TAB> rule <TAB> 鍵の seed（空白区切り。0 は宛先を変えない確認用）
#   OUT_DIR    出力先。sweep/（run_final_entry_sweep.sh の出力）、features/<slug>.csv、traces.tsv、logs/
# 変換した trace の label は「<label> k<seed>」。非匿名 trace の宛先を含むので、一時 directory に置いて終わったら消す。
# 環境変数 SKIP_FEATURES=1 で局所性を測らない。WAY・TAG_LENGTH・IDEAL_TYPE・CAPACITIES は run_final_entry_sweep.sh にそのまま渡る。
set -euo pipefail

spec_list=$(realpath "$1")
out_dir=$2
jobs=${3:-8}
packets=10000000
repo_dir=$(cd "$(dirname "$0")/.." && pwd)

mkdir -p "$out_dir"/{features,logs}
out_dir=$(cd "$out_dir" && pwd)
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
for cmd in remap_trace_fib analyze_cache_key_locality; do
  (cd "$repo_dir" && "${GO:-go}" build -o "$tmp/$cmd" "./cmd/$cmd")
done

# 変換して、局所性を測る
prepare() {
  local label=$1 trace=$2 rule=$3 seed=$4 file=$5
  local method=cryptopan slug
  [[ $seed == 0 ]] && method=identity
  slug=$(basename "$file" .txt)
  if [[ $trace == *.gz ]]; then # remap は trace を 2 回読むので、pipe でなくファイルに展開する
    pigz -dc "$trace" > "${file%.txt}.pcap"
    trace=${file%.txt}.pcap
  fi
  "$tmp/remap_trace_fib" remap -rulefile "$rule" -input-trace "$trace" -output-trace "$file" \
    -method "$method" -seed "$seed" -max "$packets" > "$out_dir/logs/$slug.remap.log" 2>&1
  [[ ${SKIP_FEATURES:-0} == 1 ]] || "$tmp/analyze_cache_key_locality" -rulefile "$rule" -trace "$file" -label "$label k$seed" -max "$packets" \
    -output "$out_dir/features/$slug.csv" > "$out_dir/logs/$slug.features.log" 2>&1
  rm -f "${file%.txt}.pcap"
  echo "prepared $label k$seed"
}
export -f prepare
export tmp out_dir packets

: > "$out_dir/traces.tsv"
while IFS=$'\t' read -r label trace rule seeds; do
  [[ -z $label || $label == \#* ]] && continue
  for seed in $seeds; do
    file=$tmp/$(printf '%s' "$label k$seed" | tr -c 'A-Za-z0-9.-' '_').txt
    printf '%s k%s\t%s\t%s\n' "$label" "$seed" "$file" "$rule" >> "$out_dir/traces.tsv"
    printf '%s\0%s\0%s\0%s\0%s\0' "$label" "$trace" "$rule" "$seed" "$file"
  done
done < "$spec_list" | xargs -0 -n 5 -P "$jobs" bash -c 'prepare "$@"' _

FB_SEEDS="" RESULT_JSON=0 PACKETS=$packets \
  bash "$repo_dir/scripts/run_final_entry_sweep.sh" "$out_dir/traces.tsv" "$repo_dir" \
  "$(head -1 "$out_dir/traces.tsv" | cut -f3)" "$out_dir/sweep" "$jobs"
