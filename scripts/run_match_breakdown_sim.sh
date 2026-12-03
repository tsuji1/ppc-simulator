#!/usr/bin/env bash
# #163: VPC の set 集中・重複格納がミスをどれだけ増やしているかを、本体（windowed_hitrate、UnifiedCache）で測る。
#
# 使い方: run_match_breakdown_sim.sh TRACE_LIST LABEL OUT_DIR [PARALLEL] [REF_HITRATE_DIR]
#   TRACE_LIST       final_entry_sweep_traces.tsv（label <TAB> trace <TAB> rule）
#   LABEL            回す trace の label（例: "New York"）
#   OUT_DIR          phase1/・phase2/・logs/・bin/・chosen_l.tsv・parity.txt・summary.md を作る
#   PARALLEL         同時に回す windowed_hitrate の数（既定 10）
#   REF_HITRATE_DIR  照合する本体の掃引の hitrate/（#152 の run 20261202-122945-95e497 など）。省略すると照合しない
# 環境変数: CAPACITIES（既定 "4096 8192 16384 32768 65536"）、PACKETS（既定 10000000）、WAY（既定 16）、
#           TAG_LENGTH（既定 1-24）、LMIN・LMAX（L の候補、既定 8・24。本体の掃引と同じ）、TRAIN（L を選ぶ packet 数、既定 1000000）
#
# 1. phase1: index ごと（direct・crc）に、L = LMIN..LMAX の VPC と Oracle を全 packet 流す
#    - direct: CacheIndexType=100+L と 50（Oracle、CRC32）。#152 の掃引と同じ構成なので値を照合する
#    - crc:    CacheIndexType=1500+L（上位 L bit を CRC32）と 51（entry の長さで direct）
# 2. 先頭 TRAIN packet でミスが最小の L を (容量, index) ごとに選ぶ（scripts/match_breakdown_choose_l.py）
# 3. phase2: 選んだ L で、VPC・重複格納なし・set 集中なし・両方なしを -match-breakdown 付きで流す
#    - direct: 100+L、1100+L、1200+L、51
#    - crc:    1500+L、1300+L、1400+L、50
# 4. 表にまとめる（scripts/match_breakdown_summary.py）
set -euo pipefail

list=$(realpath "$1")
label=$2
out=$3
par=${4:-10}
ref=${5:-}
caps=${CAPACITIES:-4096 8192 16384 32768 65536}
packets=${PACKETS:-10000000}
way=${WAY:-16}
tag_range=${TAG_LENGTH:-1-24}
lmin=${LMIN:-8}
lmax=${LMAX:-24}
train=${TRAIN:-1000000}
go=${GO:-go}
script_dir=$(cd "$(dirname "$0")" && pwd)
repo_dir=$(cd "$script_dir/.." && pwd)

row=$(grep -v '^#' "$list" | awk -F'\t' -v l="$label" '$1 == l')
if [[ -z $row ]]; then
  echo "$label が $list に無い" >&2
  exit 1
fi
trace=$(printf '%s' "$row" | cut -f2)
rule=$(printf '%s' "$row" | cut -f3)
slug=$(printf '%s' "$label" | tr -c 'A-Za-z0-9.-' '_')
tag_length=$(printf "$tag_range,%.0s" $(seq "$way")); tag_length=${tag_length%,}

mkdir -p "$out"/{phase1,phase2,logs,bin}
out=$(realpath "$out")
(cd "$repo_dir" && "$go" build -o "$out/bin/windowed_hitrate" ./cmd/windowed_hitrate)
{
  echo "simulator $(git -C "$repo_dir" rev-parse HEAD)"
  echo "trace $label $trace"
  echo "rule $rule"
  echo "capacities $caps"
  echo "packets $packets train $train"
  echo "way $way tag-length $tag_range L $lmin..$lmax"
} > "$out/versions.txt"

# 1 回の windowed_hitrate。引数: 段階 容量 index 構成（カンマ区切り） [追加の引数...]
one() {
  local phase=$1 cap=$2 idx=$3 types=$4
  shift 4
  "$out/bin/windowed_hitrate" -rulefile "$rule" -trace "$trace" -max "$packets" \
    -windows "$train,$packets" -progress-interval 0 -way "$way" -cache-tag-length "$tag_length" \
    -mp-configs none -ps-capacity "$cap" -ps-index-types "$types" \
    -output-dir "$out/$phase" -output-csv "$out/$phase/${slug}_${cap}_${idx}.csv" "$@" \
    > "$out/logs/${phase}_${cap}_${idx}.log" 2>&1
  echo "done $phase $cap $idx"
}
export -f one
export out rule trace packets train way tag_length slug

# 1. phase1
jobs=()
for cap in $caps; do
  jobs+=("phase1 $cap direct $(seq -s, $((100 + lmin)) $((100 + lmax))),50")
  jobs+=("phase1 $cap crc $(seq -s, $((1500 + lmin)) $((1500 + lmax))),51")
done
printf '%s\n' "${jobs[@]}" | xargs -P "$par" -I{} bash -c 'one {}'

# 2. L を選ぶ（と照合）
choose=(python3 "$script_dir/match_breakdown_choose_l.py" --phase1 "$out/phase1" --slug "$slug" --train "$train" --packets "$packets" --out "$out/chosen_l.tsv")
if [[ -n $ref ]]; then
  choose+=(--ref "$ref" --parity "$out/parity.txt")
fi
"${choose[@]}"

# 3. phase2
jobs=()
while IFS=$'\t' read -r cap idx l; do
  [[ $cap == capacity ]] && continue
  if [[ $idx == direct ]]; then
    types="$((100 + l)),$((1100 + l)),$((1200 + l)),51"
  else
    types="$((1500 + l)),$((1300 + l)),$((1400 + l)),50"
  fi
  jobs+=("phase2 $cap $idx $types -breakdown-json $out/phase2/${slug}_${cap}_${idx}.json -match-breakdown")
done < "$out/chosen_l.tsv"
printf '%s\n' "${jobs[@]}" | xargs -P "$par" -I{} bash -c 'one {}'

# 4. まとめ
python3 "$script_dir/match_breakdown_summary.py" --phase2 "$out/phase2" --slug "$slug" --chosen "$out/chosen_l.tsv" \
  --label "$label" --out "$out/summary.md" --csv "$out/summary.csv"
