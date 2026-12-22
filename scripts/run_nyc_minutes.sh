#!/usr/bin/env bash
# New York（equinix-nyc 2019-01-17）の別の時刻・逆方向でも、評価に使っている dirB 13:59 と同じくらいヒット率が低いかを調べる。
#
# 使い方: run_nyc_minutes.sh OTHER_TRACE_LIST OUT_DIR [JOBS]
#   OTHER_TRACE_LIST  局所性を比べる trace の一覧（label、trace、rule の TSV）。ヒット率は回さない
#   OUT_DIR           出力先。sweep/（run_final_entry_sweep.sh の出力）、features/<slug>.csv、traces.tsv、sha256.tsv、windows/
# 環境変数: SKIP_FEATURES（1 で局所性を測らない）、NYC_SRC（1 分ごとの .pcap.gz の directory）、NYC_RULE、MINUTES、DIRS、CUT_DUR、
#           WAY・TAG_LENGTH・IDEAL_TYPE・CAPACITIES は run_final_entry_sweep.sh にそのまま渡る
# 各 1 分ファイルの先頭 CUT_DUR だけを一時 directory に展開する（先頭 10M packet しか使わないため）。終わったら消す。
set -euo pipefail

other_list=$(realpath "$1")
out_dir=$2
jobs=${3:-8}
src=${NYC_SRC:?}
rule=${NYC_RULE:?}
minutes=${MINUTES:-"1300 1310 1320 1330 1340 1350 1359"}
dirs=${DIRS:-"A B"}
dur=${CUT_DUR:-26s}
packets=10000000
repo_dir=$(cd "$(dirname "$0")/.." && pwd)

mkdir -p "$out_dir"/{features,windows,logs}
out_dir=$(cd "$out_dir" && pwd)
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
for cmd in cut_pcap_windows analyze_cache_key_locality; do
  (cd "$repo_dir" && "${GO:-go}" build -o "$tmp/$cmd" "./cmd/$cmd")
done

: > "$out_dir/traces.tsv"
: > "$out_dir/sha256.tsv"
for d in $dirs; do
  for m in $minutes; do
    name=equinix-nyc.dir$d.20190117-${m}00.UTC.anon
    # ファイルの最初の packet から取るため、窓は分の 1 秒前から始める（1 分前を基準に offset 59 秒）
    start=$(date -u -d "2019-01-17T${m:0:2}:${m:2:2}:00Z" +%s)
    base=$(date -u -d "@$((start - 60))" +%Y-%m-%dT%H:%M:%SZ)
    # 窓の終わりで読むのをやめると pigz は SIGPIPE で終わるので、成否は出力ファイルで見る
    (set +o pipefail; pigz -dc "$src/$name.pcap.gz" 2> /dev/null |
      "$tmp/cut_pcap_windows" -base "$base" -offsets 59s -dur "$dur" -out "$tmp" -prefix "$name") 2> "$out_dir/logs/$name.cut.log"
    [[ -s $tmp/$name.t59s.pcap ]] || { echo "切り出しに失敗: $name" >&2; exit 1; }
    cp "$tmp/$name.windows.tsv" "$out_dir/windows/"
    (cd "$tmp" && sha256sum "$name.t59s.pcap") >> "$out_dir/sha256.tsv"
    printf 'NY %s %s:%s\t%s\t%s\n' "$d" "${m:0:2}" "${m:2:2}" "$tmp/$name.t59s.pcap" "$rule" >> "$out_dir/traces.tsv"
    echo "cut $name"
  done
done

# 参照の局所性: New York の各窓と、比較する trace
features() {
  local slug
  slug=$(printf '%s' "$1" | tr -c 'A-Za-z0-9.-' '_')
  "$tmp/analyze_cache_key_locality" -rulefile "$3" -trace "$2" -label "$1" -max "$packets" \
    -output "$out_dir/features/$slug.csv" > "$out_dir/logs/$slug.features.log" 2>&1
  echo "features $1"
}
export -f features
export tmp out_dir packets
[[ ${SKIP_FEATURES:-0} == 1 ]] || { cat "$out_dir/traces.tsv"; grep -v '^#' "$other_list"; } | tr '\t\n' '\0\0' |
  xargs -0 -n 3 -P "$jobs" bash -c 'features "$@"' _

# ヒット率: 最終比較と同じスクリプト・条件（FlowBench は回さない。第 2・第 3 引数は FlowBench 用で使われない）
FB_SEEDS="" RESULT_JSON=0 PACKETS=$packets \
  bash "$repo_dir/scripts/run_final_entry_sweep.sh" "$out_dir/traces.tsv" "$repo_dir" "$rule" "$out_dir/sweep" "$jobs"
